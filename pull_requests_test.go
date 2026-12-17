package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLegacyPRCacheInfersBranchFromGitCache(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path := "/repo"
	if err := saveGitStatusCache(map[string]item{path: {cwd: path, branch: "feature", gitLoaded: true}}); err != nil {
		t.Fatal(err)
	}
	cachePath, err := prStatusCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := atomicWrite(cachePath, []byte(`{"/repo":{"number":23,"state":"OPEN"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	model := newDashboardForLaunch(path, "")
	if got := model.agentGit[path]; got.branch != "feature" || got.prNumber != 23 {
		t.Fatalf("legacy PR cache was not migrated: %#v", got)
	}
	if got := model.prCache[path].branch; got != "feature" {
		t.Fatalf("migrated cache branch = %q", got)
	}
	if err := savePRStatusCache(model.prCache); err != nil {
		t.Fatal(err)
	}
	if got := loadPRStatusCache()[path].branch; got != "feature" {
		t.Fatalf("saved migrated cache branch = %q", got)
	}
}

func TestPullRequestSelectionAvoidsForeignFork(t *testing.T) {
	for remote, want := range map[string]string{
		"git@github.com:owner/repo.git":       "owner/repo",
		"https://github.com/owner/repo.git":   "owner/repo",
		"ssh://git@github.com/owner/repo.git": "owner/repo",
		"https://example.com/owner/repo.git":  "",
	} {
		if got := githubRepository(remote); got != want {
			t.Fatalf("githubRepository(%q) = %q, want %q", remote, got, want)
		}
	}
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "feature"}, {"config", "user.name", "Test"}, {"config", "user.email", "test@example.com"}, {"commit", "--allow-empty", "-qm", "base"}} {
		if output, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	oidOutput, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"remote", "add", "fork", "git@github.com:owner/fork.git"}, {"config", "branch.feature.remote", "fork"}} {
		if output, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	foreign, local := true, false
	matchingOID := strings.TrimSpace(string(oidOutput))
	candidates := []pullRequest{
		{Number: 1, State: "OPEN", HeadRefOID: matchingOID, HeadRepository: pullRequestRepository{NameWithOwner: "other/fork"}, IsCrossRepository: &foreign},
		{Number: 2, State: "OPEN", HeadRefOID: matchingOID, HeadRepository: pullRequestRepository{NameWithOwner: "owner/fork"}, IsCrossRepository: &foreign},
	}
	if got, ok := pullRequestForBranch(repo, "feature", candidates); !ok || got.Number != 2 {
		t.Fatalf("tracked fork did not win: %#v, %v", got, ok)
	}
	if _, ok := pullRequestForBranch(repo, "feature", []pullRequest{{Number: 1, State: "OPEN", HeadRefOID: matchingOID, HeadRepository: pullRequestRepository{NameWithOwner: "other/fork"}, IsCrossRepository: &foreign}}); ok {
		t.Fatal("foreign matching OID was selected")
	}
	if got, ok := pullRequestForBranch(repo, "feature", []pullRequest{{Number: 3, State: "OPEN", IsCrossRepository: &local}}); !ok || got.Number != 3 {
		t.Fatalf("unique same-repository fallback = %#v, %v", got, ok)
	}
	if got, ok := pullRequestForBranch(repo, "feature", []pullRequest{{Number: 4, State: "MERGED", IsCrossRepository: &local}, {Number: 5, State: "OPEN", IsCrossRepository: &local}}); !ok || got.Number != 5 {
		t.Fatalf("open PR did not beat merged history: %#v, %v", got, ok)
	}
	if got, ok := pullRequestForBranch("/missing", "feature", []pullRequest{{Number: 6, State: "OPEN"}}); !ok || got.Number != 6 {
		t.Fatalf("legacy unique fallback = %#v, %v", got, ok)
	}
}

func TestLegacyPullRequestFallbackAndEmptyCandidates(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(`#!/bin/sh
case "$*" in
  *headRefOid*) exit 1 ;;
esac
printf '%s\n' '[{"number":7,"state":"OPEN","isDraft":false,"headRefName":"feature"}]'
`), 0o755); err != nil {
		t.Fatal(err)
	}
	gitLog := filepath.Join(t.TempDir(), "git.log")
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho called >>\"$GIT_LOG\"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_LOG", gitLog)
	pullRequestMemory.Lock()
	pullRequestMemory.values = nil
	pullRequestMemory.Unlock()
	repo := t.TempDir()
	listed, loaded := listPullRequests(repo)
	if !loaded || len(listed["feature"]) != 1 || listed["feature"][0].IdentityAvailable {
		t.Fatalf("legacy PR lookup = %#v, loaded=%v", listed, loaded)
	}
	if got, ok := pullRequestForBranch(repo, "feature", listed["feature"]); !ok || got.Number != 7 {
		t.Fatalf("legacy PR selection = %#v, %v", got, ok)
	}
	if _, ok := pullRequestForBranch(repo, "feature", nil); ok {
		t.Fatal("empty candidate list selected a PR")
	}
	if _, err := os.Stat(gitLog); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty or legacy PR selection invoked Git: %v", err)
	}
}

func TestPullRequestFallbackGetsFreshTimeout(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "gh.log")
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(`#!/bin/sh
if [ ! -s "$GH_LOG" ]; then
  echo "$*" >>"$GH_LOG"
  sleep 4
  exit 1
fi
echo "$*" >>"$GH_LOG"
printf '%s\n' '[{"number":7,"state":"OPEN","isDraft":false,"headRefName":"feature"}]'
`), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_LOG", log)
	pullRequestMemory.Lock()
	pullRequestMemory.values = nil
	pullRequestMemory.Unlock()

	listed, loaded := listPullRequests(t.TempDir())
	if !loaded || len(listed["feature"]) != 1 {
		t.Fatalf("fallback PR lookup = %#v, loaded=%v", listed, loaded)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(calls) != 2 {
		t.Fatalf("gh calls = %d, want 2:\n%s", len(calls), data)
	}
	if strings.Contains(calls[1], "statusCheckRollup") {
		t.Fatalf("timed-out check rollup was retried:\n%s", data)
	}
}

func TestPullRequestFailureIsCached(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "gh.log")
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho \"$*\" >>\"$GH_LOG\"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_LOG", log)
	pullRequestMemory.Lock()
	pullRequestMemory.values = nil
	pullRequestMemory.Unlock()
	repo := t.TempDir()

	if _, loaded := listPullRequests(repo); loaded {
		t.Fatal("failed PR lookup reported loaded")
	}
	if _, loaded := listPullRequests(repo); loaded {
		t.Fatal("cached failed PR lookup reported loaded")
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(strings.TrimSpace(string(data)), "\n") + 1; got != 4 {
		t.Fatalf("gh calls = %d, want 4:\n%s", got, data)
	}
}

func TestMalformedPullRequestOutputIsCachedAsFailure(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "gh.log")
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho called >>\"$GH_LOG\"\nprintf 'not json\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_LOG", log)
	pullRequestMemory.Lock()
	pullRequestMemory.values = nil
	pullRequestMemory.Unlock()
	repo := t.TempDir()

	if listed, loaded := listPullRequests(repo); loaded || listed != nil {
		t.Fatalf("malformed PR lookup = %#v, loaded=%v", listed, loaded)
	}
	if _, loaded := listPullRequests(repo); loaded {
		t.Fatal("cached malformed PR lookup reported loaded")
	}
	data, err := os.ReadFile(log)
	if err != nil || strings.Count(strings.TrimSpace(string(data)), "called") != 1 {
		t.Fatalf("malformed PR lookup calls = %q, %v", data, err)
	}
}

func TestPullRequestMemoryFinishSafelyReleasesWaiters(t *testing.T) {
	key := t.Name()
	pullRequestMemory.Lock()
	pullRequestMemory.values = map[string]pullRequestMemoryEntry{}
	pullRequestMemory.Unlock()

	pullRequestMemoryFinish(key, nil, pullRequestRetryPeriod)
	pullRequestMemory.Lock()
	entry := pullRequestMemory.values[key]
	entry.expires = time.Time{}
	pullRequestMemory.values[key] = entry
	pullRequestMemory.Unlock()

	if _, cached, ready := pullRequestMemoryStart(key); cached || ready != nil {
		t.Fatalf("started cache entry = cached:%v ready:%v", cached, ready)
	}
	_, cached, ready := pullRequestMemoryStart(key)
	if cached || ready == nil {
		t.Fatalf("waiting cache entry = cached:%v ready:%v", cached, ready)
	}
	values := map[string][]pullRequest{"feature": {{Number: 1}}}
	pullRequestMemoryFinish(key, values, time.Minute)
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("waiter was not released")
	}
	got, cached, ready := pullRequestMemoryStart(key)
	if !cached || ready != nil || got["feature"][0].Number != 1 {
		t.Fatalf("completed cache entry = %#v, cached:%v ready:%v", got, cached, ready)
	}
}

func TestPullRequestMemoryUsesGitCommonDir(t *testing.T) {
	parent := t.TempDir()
	repo, sibling := filepath.Join(parent, "repo"), filepath.Join(parent, "sibling")
	for _, args := range [][]string{{"init", "-q", "-b", "main", repo}, {"-C", repo, "config", "user.name", "Test"}, {"-C", repo, "config", "user.email", "test@example.com"}, {"-C", repo, "commit", "--allow-empty", "-qm", "base"}, {"-C", repo, "worktree", "add", "-qb", "feature", sibling}} {
		if output, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "gh.log")
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho called >>\"$GH_LOG\"\nsleep 1\nprintf '%s\\n' '[]'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_LOG", log)
	pullRequestMemory.Lock()
	pullRequestMemory.values = nil
	pullRequestMemory.Unlock()
	var calls sync.WaitGroup
	loaded := make(chan bool, 2)
	for _, worktree := range []string{repo, sibling} {
		calls.Add(1)
		go func() {
			defer calls.Done()
			_, ok := listPullRequests(worktree)
			loaded <- ok
		}()
	}
	calls.Wait()
	close(loaded)
	for ok := range loaded {
		if !ok {
			t.Fatal("sibling worktree PR lookup did not load")
		}
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if calls := strings.Count(strings.TrimSpace(string(data)), "called"); calls != 1 {
		t.Fatalf("gh calls = %d, want 1:\n%s", calls, data)
	}
	pullRequestMemory.Lock()
	entries := len(pullRequestMemory.values)
	pullRequestMemory.Unlock()
	if entries != 1 {
		t.Fatalf("PR cache entries = %d, want 1", entries)
	}
}

func TestAgentPRStatusOutsideLaunchRepo(t *testing.T) {
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "feature"}, {"config", "user.name", "Test"}, {"config", "user.email", "test@example.com"}, {"commit", "--allow-empty", "-qm", "base"}} {
		if output, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(`#!/bin/sh
echo "$*" >> "`+calls+`"
printf '%s\n' '[{"number":23,"state":"OPEN","isDraft":true,"headRefName":"feature","isCrossRepository":false,"statusCheckRollup":[{"status":"COMPLETED","conclusion":"FAILURE"}]}]'
`), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	pullRequestMemory.Lock()
	pullRequestMemory.values = nil
	pullRequestMemory.Unlock()

	// Git alone never asks GitHub, so its cells never wait for it.
	if details := agentGitDetails([]item{{cwd: repo}}, false); len(details) != 1 || !details[0].gitLoaded || details[0].prLoaded || details[0].prNumber != 0 {
		t.Fatalf("Git-only agent details = %#v", details)
	}
	if _, err := os.Stat(calls); err == nil {
		t.Fatal("a Git-only refresh ran gh")
	}
	details := agentGitDetails([]item{{cwd: repo}}, true)
	if len(details) != 1 || details[0].prNumber != 23 || details[0].prCheck != checkFailure {
		t.Fatalf("cross-repository agent PR details = %#v", details)
	}
	// An agent asks only for its own branch's pull requests.
	if data, err := os.ReadFile(calls); err != nil || !strings.Contains(string(data), "--head feature") || !strings.Contains(string(data), "--limit 20") {
		t.Fatalf("gh calls = %q, %v", data, err)
	}
}

func TestAgentGitStatusStopsLoadingWithoutCurrentRepoWorktree(t *testing.T) {
	nonGit := t.TempDir()
	details := agentGitDetails([]item{{cwd: nonGit}, {cwd: nonGit}}, true)
	if len(details) != 1 || !details[0].gitLoaded {
		t.Fatalf("non-Git agent details = %#v", details)
	}

	model := newDashboard("/current-repo")
	agent := item{kind: "session", target: "%7", cwd: "/other-repo"}
	updated, command := model.Update(dashboardDataMsg(dashboardData{agents: []item{agent}}))
	model = updated.(dashboardModel)
	if command == nil || !model.agentGitInFlight {
		t.Fatal("agent Git refresh was not started")
	}
	if got := gitStatusText(model.gitItem(agent), model.now); got != spinnerFrame(model.now) {
		t.Fatalf("initial agent Git status = %q", got)
	}

	updated, _ = model.Update(agentGitMsg{{cwd: agent.cwd, gitLoaded: true, prLoaded: true, prNumber: 23, prState: "OPEN", prDraft: true, prCheck: checkFailure}})
	model = updated.(dashboardModel)
	if got := gitStatusText(model.gitItem(agent), model.now); got != "-" {
		t.Fatalf("loaded agent Git status = %q", got)
	}
	if got := prText(model.gitItem(agent), model.now); got != "#23 "+dashboardIcon(prDraftIcon, "D")+" "+dashboardIcon(checkFailureIcon, "x") {
		t.Fatalf("cross-repository agent PR status = %q", got)
	}

	updated, _ = model.Update(agentGitMsg{{cwd: agent.cwd, gitLoaded: true, dirty: true, added: 3}})
	model = updated.(dashboardModel)
	if got := gitStatusText(model.gitItem(agent), model.now); !strings.Contains(got, "+3") {
		t.Fatalf("dirty agent Git status = %q", got)
	}
	if got := prText(model.gitItem(agent), model.now); got != "#23 "+dashboardIcon(prDraftIcon, "D")+" "+dashboardIcon(checkFailureIcon, "x") {
		t.Fatalf("cached PR lost after failed refresh = %q", got)
	}
}

func TestPRCacheMatchesLoadedBranch(t *testing.T) {
	cacheRoot := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheRoot)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path := "/repo"
	if err := saveGitStatusCache(map[string]item{path: {cwd: path, branch: "feature", gitLoaded: true}}); err != nil {
		t.Fatal(err)
	}
	if err := savePRStatusCache(map[string]item{path: {cwd: path, branch: "feature", prLoaded: true, prNumber: 23, prState: "OPEN"}}); err != nil {
		t.Fatal(err)
	}
	model := newDashboardForLaunch(path, "")
	updated, _ := model.Update(worktreeDataMsg{stage: worktreeListStage, generation: model.worktreeGeneration, worktrees: []item{{kind: "worktree", target: path, cwd: path, branch: "feature"}}})
	if got := updated.(dashboardModel).worktrees[0].prNumber; got != 23 {
		t.Fatalf("matching cached PR = %d", got)
	}
	model = newDashboardForLaunch(path, "")
	updated, _ = model.Update(worktreeDataMsg{stage: worktreeListStage, generation: model.worktreeGeneration, worktrees: []item{{kind: "worktree", target: path, cwd: path, branch: "other"}}})
	if got := updated.(dashboardModel).worktrees[0].prNumber; got != 0 {
		t.Fatalf("stale cached PR applied to another branch: %d", got)
	}
	model = newDashboardForLaunch(path, "")
	model.allAgents = []item{{kind: "session", cwd: path}}
	updated, _ = model.Update(agentGitMsg{{cwd: path, branch: "other", gitLoaded: true}})
	if got := updated.(dashboardModel).agentGit[path].prNumber; got != 0 {
		t.Fatalf("failed refresh retained PR on another branch: %d", got)
	}
}

func TestFullPullRequestPageAlsoListsOpenPullRequests(t *testing.T) {
	repo := t.TempDir()
	if output, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, output)
	}
	var page []string
	for number := 200; number > 100; number-- {
		page = append(page, fmt.Sprintf(`{"number":%d,"state":"MERGED","headRefName":"done-%d"}`, number, number))
	}
	bin := t.TempDir()
	script := "#!/bin/sh\necho \"$4\" >>\"$GH_LOG\"\ncase \"$4\" in\nopen) printf '%s\\n' '[{\"number\":12,\"state\":\"OPEN\",\"headRefName\":\"old-open\"},{\"number\":200,\"state\":\"MERGED\",\"headRefName\":\"done-200\"}]' ;;\n*) printf '%s\\n' '[" + strings.Join(page, ",") + "]' ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "gh.log")
	t.Setenv("GH_LOG", log)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	pullRequestMemory.Lock()
	pullRequestMemory.values = nil
	pullRequestMemory.Unlock()

	listed, loaded := listPullRequests(repo)
	if !loaded || len(listed["old-open"]) != 1 || listed["old-open"][0].Number != 12 || len(listed["done-200"]) != 1 || len(listed) != 101 {
		t.Fatalf("listed = %d branches, old-open %#v, done-200 %#v", len(listed), listed["old-open"], listed["done-200"])
	}
	if calls, err := os.ReadFile(log); err != nil || string(calls) != "all\nopen\n" {
		t.Fatalf("gh states = %q, %v", calls, err)
	}

	if got := string(mergePullRequestLists([]byte(`[{"number":1}]`), []byte("not json"))); got != "not json" {
		t.Fatalf("malformed list merged as %q", got)
	}
}

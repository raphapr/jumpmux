package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestGitDetailsMatchDashboard(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		command := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
		}
	}
	run("init", "-q", "-b", "main")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-qm", "base")
	run("checkout", "-qb", "feature")
	if err := os.WriteFile(filepath.Join(dir, "committed.txt"), []byte("a\nb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-qm", "feature")
	if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("x\ny\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := loadGitDetails(item{kind: "worktree", cwd: dir, branch: "feature"}, "main")
	if !got.gitLoaded || !got.dirty || got.branch != "feature" || got.baseBranch != "main" {
		t.Fatalf("Git identity = %#v", got)
	}
	if got.committedAdded != 2 || got.committedRemoved != 0 || got.added != 3 || got.removed != 0 || got.untracked != 1 {
		t.Fatalf("Git stats = %#v", got)
	}

	run("checkout", "-q", "--detach")
	detached := loadGitDetails(item{kind: "worktree", target: dir, cwd: dir, branch: "detached"}, "main")
	if !detached.gitLoaded || detached.branch != "detached" {
		t.Fatalf("detached Git status = %#v", detached)
	}
	merged := mergeWorktreeData([]item{{target: dir, branch: "detached"}}, []item{detached}, worktreeGitStage)
	if !merged[0].gitLoaded {
		t.Fatal("detached Git details were not merged")
	}
}

func TestGitStatusCacheHydratesFirstFrame(t *testing.T) {
	cacheRoot := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheRoot)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path := "/repo"
	cached := item{cwd: path, target: path, branch: "feature", gitLoaded: true, dirty: true, added: 7, removed: 2, ahead: 1}
	if err := saveGitStatusCache(map[string]item{path: cached}); err != nil {
		t.Fatal(err)
	}
	if err := savePRStatusCache(map[string]item{path: {cwd: path, branch: "feature", prLoaded: true, prNumber: 23, prState: "OPEN", prDraft: true, prCheck: checkFailure}}); err != nil {
		t.Fatal(err)
	}
	cachePath, err := gitStatusCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(cachePath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("cache mode: info=%v err=%v", info, err)
	}
	prCachePath, err := prStatusCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(prCachePath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("PR cache mode: info=%v err=%v", info, err)
	}

	model := newDashboardForLaunch(path, "")
	agent := item{kind: "session", cwd: path}
	if got := gitStatusText(model.gitItem(agent), model.now); !strings.Contains(got, "+7") || !strings.Contains(got, "↑1") {
		t.Fatalf("cached agent Git status = %q", got)
	}
	if got := prText(model.gitItem(agent), model.now); got != "#23 "+dashboardIcon(prDraftIcon, "D")+" "+dashboardIcon(checkFailureIcon, "x") {
		t.Fatalf("cached agent PR status = %q", got)
	}
	updated, _ := model.Update(worktreeDataMsg{
		stage: worktreeListStage, generation: model.worktreeGeneration,
		worktrees: []item{{kind: "worktree", target: path, cwd: path, branch: "feature"}},
	})
	worktree := updated.(dashboardModel).worktrees[0]
	if !worktree.gitLoaded || worktree.added != 7 || worktree.removed != 2 {
		t.Fatalf("cached worktree Git status = %#v", worktree)
	}
	if worktree.prNumber != 23 || worktree.prCheck != checkFailure {
		t.Fatalf("cached worktree PR status = %#v", worktree)
	}

	if err := os.WriteFile(cachePath, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadGitStatusCache(); len(got) != 0 {
		t.Fatalf("malformed cache loaded: %#v", got)
	}
	if err := os.WriteFile(prCachePath, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadPRStatusCache(); len(got) != 0 {
		t.Fatalf("malformed PR cache loaded: %#v", got)
	}
}

func TestBranchChangeClearsMetadata(t *testing.T) {
	current := []item{{target: "/repo", branch: "old", gitLoaded: true, dirty: true, baseBranch: "main", committedAdded: 3, added: 2, ahead: 1, hasConflict: true, prNumber: 4}}
	got := mergeWorktreeData(current, []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "new"}}, worktreeListStage)
	if got[0].gitLoaded || got[0].dirty || got[0].baseBranch != "" || got[0].committedAdded != 0 || got[0].added != 0 || got[0].ahead != 0 || got[0].hasConflict || got[0].prNumber != 0 {
		t.Fatalf("branch metadata leaked: %#v", got[0])
	}
}

func TestGitFailuresAreNotRenderedAsClean(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nprintf '\\033[31mfailed\\033[0m\\n' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	item := item{kind: "worktree", target: "/repo", cwd: "/repo"}
	status := loadWorktreeStatus(item, 1)().(worktreeStatusMsg)
	log := loadWorktreeLog(item, 1)().(worktreeLogMsg)
	if status.err == nil || log.err == nil || strings.Contains(status.err.Error(), "\x1b") || strings.Contains(log.err.Error(), "\x1b") {
		t.Fatalf("preview Git failures were not sanitized: status=%v log=%v", status.err, log.err)
	}
	diff := loadDiff(item, 1, false)().(diffMsg)
	if len(diff.lines) != 1 || strings.Contains(diff.lines[0], "\x1b") || !strings.Contains(diff.lines[0], "Git unavailable") {
		t.Fatalf("diff hid Git failure: %#v", diff)
	}
}

func TestGitDetailsWithoutDefaultBranchReportNoConflict(t *testing.T) {
	parent := t.TempDir()
	repo, feature := filepath.Join(parent, "repo"), filepath.Join(parent, "feature")
	for _, args := range [][]string{{"init", "-q", "-b", "trunk", repo}, {"-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-qm", "base"}, {"-C", repo, "worktree", "add", "-qb", "feature", feature}} {
		if output, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	items, err := listWorktreeItems(repo)
	if err != nil {
		t.Fatal(err)
	}
	// Without origin/HEAD, main, or master there is no base to conflict with.
	for _, detail := range worktreeGitDetails(items) {
		if !detail.gitLoaded || detail.baseBranch != "" || detail.hasConflict {
			t.Fatalf("no default branch = %#v", detail)
		}
	}
}

// The last run's worktree list shows on the first frame; the first listing replaces it.
func TestWorktreeListCacheShowsOnFirstFrame(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	rows := []item{
		{kind: "worktree", target: "/src/api", cwd: "/src/api", repo: "/src/api", branch: "main", primary: true},
		{kind: "worktree", target: "/src/api-fix", cwd: "/src/api-fix", repo: "/src/api", branch: "fix", locked: true},
		{kind: "worktree", target: "/src/web", cwd: "/src/web", repo: "/src/web", branch: "main", primary: true},
	}
	if err := saveWorktreeListCache("/src/api", true, rows); err != nil {
		t.Fatal(err)
	}
	if err := saveGitStatusCache(map[string]item{"/src/api-fix": {cwd: "/src/api-fix", branch: "fix", gitLoaded: true, added: 4}}); err != nil {
		t.Fatal(err)
	}
	path, err := worktreeListCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("cache mode: info=%v err=%v", info, err)
	}

	// The cache applies only to the scope it was listed for.
	if got := loadWorktreeListCache("/src/api", false); got != nil {
		t.Fatalf("all-repos cache loaded for one repository: %#v", got)
	}
	if got := loadWorktreeListCache("/src/other", true); len(got) != 3 || !got[1].locked || got[1].title != "fix" || got[0].kind != "worktree" {
		t.Fatalf("all-repos cache from another folder = %#v", got)
	}
	if err := saveSettings(dashboardSettings{PreviewSize: defaultPreviewSize}); err != nil {
		t.Fatal(err)
	}
	if model := newDashboardForLaunch("/src/api", ""); len(model.worktrees) != 0 || len(model.cachedRoots) != 0 {
		t.Fatalf("one-repository launch showed the all-repos cache: %#v", model.worktrees)
	}

	if err := saveSettings(dashboardSettings{PreviewSize: defaultPreviewSize, AllRepos: true, ByActivity: true}); err != nil {
		t.Fatal(err)
	}
	model := newDashboardForLaunch("/src/api", "")
	if len(model.worktrees) != 3 || model.worktrees[1].added != 4 || !model.worktrees[1].gitLoaded || model.worktreesLoaded {
		t.Fatalf("launch worktrees = %#v", model.worktrees)
	}
	// The first listing asks for the cached repositories, so it is complete.
	roots := []string{"/src/api", "/src/web"}
	if !slices.Equal(model.worktreeRoots(), roots) || !slices.Equal(model.listedRoots, roots) {
		t.Fatalf("launch roots = %v, listed %v", model.worktreeRoots(), model.listedRoots)
	}

	// An untouched cursor stays on the first row, though the agent's project moves above it.
	model.tab = tabTree
	agent := item{kind: "session", target: "%1", cwd: "/src/web", title: "ship it", status: "question", updated: time.Now()}
	updated, _ := model.Update(dashboardDataMsg(dashboardData{agents: []item{agent}}))
	model = updated.(dashboardModel)
	if model.index != 0 {
		t.Fatalf("cursor after the first agents = %d", model.index)
	}
	// The cached repositories still stand in while sessions load: no relist.
	if model.worktreeGeneration != 1 {
		t.Fatalf("relisted before the scope changed: generation %d", model.worktreeGeneration)
	}
	// Once sessions load, the scope is the agents' repositories: it changed, so list at once.
	updated, cmd := model.Update(sessionDataMsg{generation: model.sessionGeneration, sessions: []item{}})
	model = updated.(dashboardModel)
	if cmd == nil || model.worktreeGeneration != 2 || !model.worktreesInFlight || !slices.Equal(model.listedRoots, []string{"/src/web"}) {
		t.Fatalf("scope change did not relist: generation %d, listed %v", model.worktreeGeneration, model.listedRoots)
	}
	// The same scope again does not relist.
	updated, _ = model.Update(dashboardDataMsg(dashboardData{agents: []item{agent}}))
	model = updated.(dashboardModel)
	if model.worktreeGeneration != 2 {
		t.Fatalf("unchanged scope relisted: generation %d", model.worktreeGeneration)
	}

	// The fresh listing replaces the cached rows: a removed worktree goes.
	updated, _ = model.Update(worktreeDataMsg{stage: worktreeListStage, generation: model.worktreeGeneration, worktrees: rows[2:]})
	model = updated.(dashboardModel)
	if len(model.worktrees) != 1 || model.worktrees[0].target != "/src/web" || !model.worktreesLoaded {
		t.Fatalf("worktrees after the fresh listing = %#v", model.worktrees)
	}

	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadWorktreeListCache("/src/api", true); got != nil {
		t.Fatalf("malformed cache loaded: %#v", got)
	}
}

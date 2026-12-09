package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func writeFakeGH(t *testing.T, script string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestParseRepositoryKeepsNamesInsideTheRoot(t *testing.T) {
	t.Setenv("GH_HOST", "")
	for value, want := range map[string]string{
		"loadsmart/api":                "github.com/loadsmart/api",
		" a-b/c.d_e ":                  "github.com/a-b/c.d_e",
		"owner/repo.git":               "github.com/owner/repo",
		"GitHub.example.com/team/tool": "github.example.com/team/tool",
	} {
		ref, err := parseRepository(value)
		if err != nil || ref.String() != want {
			t.Errorf("parseRepository(%q) = %q, %v; want %q", value, ref, err, want)
		}
	}
	for _, value := range []string{"", "api", "owner/", "/repo", "owner/..", "owner/.", "../repo", "a/b/c/d", "-owner/repo", "localhost/a/b", "../owner/repo", "https://github.com/a/b", "git@github.com:a/b", "owner/re po", "owner/x\x1b"} {
		if _, err := parseRepository(value); err == nil {
			t.Errorf("parseRepository(%q) accepted", value)
		}
	}
	ref, err := repositoryFromURL("https://github.com/Loadsmart/API\n")
	if err != nil || ref.String() != "github.com/Loadsmart/API" || ref.title() != "Loadsmart/API" || ref.path("/src") != "/src/github.com/Loadsmart/API" {
		t.Fatalf("repositoryFromURL = %#v, %v", ref, err)
	}
	if ref, err = repositoryFromClonePath("/src/ghe.example.com/team/tool"); err != nil || ref.title() != "ghe.example.com/team/tool" {
		t.Fatalf("repositoryFromClonePath = %#v, %v", ref, err)
	}
	// gh's GH_HOST changes the host of a short name.
	t.Setenv("GH_HOST", "ghe.example.com")
	if ref, err = parseRepository("team/tool"); err != nil || ref.String() != "ghe.example.com/team/tool" || ref.title() != "team/tool" {
		t.Fatalf("GH_HOST name = %#v, %v", ref, err)
	}
}

func TestCloneConfigIsValidated(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", "/home/tester")
	writeSessionsConfig(t, "[sessions]\nclone_root = \"~/repos\"\n")
	config, err := loadSessionsConfig()
	if err != nil || config.cloneRoot != "/home/tester/repos" {
		t.Fatalf("clone config = %#v, %v", config, err)
	}
	for data, want := range map[string]string{
		"[sessions]\nclone_root = \"repos\"\n":                                "clone_root must be an absolute path",
		"[sessions]\nclone_root = \"/src\"\nclone_owners = [\"loadsmart\"]\n": `unsupported "clone_owners"`,
	} {
		writeSessionsConfig(t, data)
		if _, err := loadSessionsConfig(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q error = %v, want %q", data, err, want)
		}
	}
}

func TestCloneRepositoryOnlyRemovesWhatItCreated(t *testing.T) {
	root := t.TempDir()
	log := filepath.Join(t.TempDir(), "gh.log")
	t.Setenv("GH_LOG", log)
	t.Setenv("GH_HOST", "")
	ref := func(name string) repositoryRef {
		parsed, err := parseRepository(name)
		if err != nil {
			t.Fatal(err)
		}
		return parsed
	}
	// $3 is the repository and $4 the target directory of `gh repo clone`.
	writeFakeGH(t, `echo "$*" >>"$GH_LOG"
case "$3" in
github.com/ok/*) git init -q "$4" ;;
github.com/fail/*) touch "$4/partial"; echo "fatal: repository not found" >&2; exit 1 ;;
github.com/slow/*) touch "$4/partial"; sleep 5 ;;
esac
`)

	path := ref("ok/api").path(root)
	if err := cloneRepository(context.Background(), ref("ok/api"), path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		t.Fatalf("clone missing: %v", err)
	}
	// An existing clone is reused without calling gh again.
	if err := cloneRepository(context.Background(), ref("ok/api"), path); err != nil {
		t.Fatalf("existing clone = %v", err)
	}
	if data, _ := os.ReadFile(log); strings.Count(string(data), "repo clone") != 1 {
		t.Fatalf("gh calls = %q", data)
	}

	// A failed clone removes the directory it created, and names gh's error.
	failed := ref("fail/api").path(root)
	if err := cloneRepository(context.Background(), ref("fail/api"), failed); err == nil || !strings.Contains(err.Error(), "clone fail/api: fatal: repository not found") {
		t.Fatalf("failed clone = %v", err)
	}
	if _, err := os.Stat(failed); !os.IsNotExist(err) {
		t.Fatalf("failed clone left %s: %v", failed, err)
	}

	// A directory that is not the clone is refused and left untouched.
	mine := ref("ok/mine").path(root)
	if err := os.MkdirAll(mine, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mine, "notes.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cloneRepository(context.Background(), ref("ok/mine"), mine); err == nil || !strings.Contains(err.Error(), "exists and is not a clone") {
		t.Fatalf("existing directory = %v", err)
	}
	if _, err := os.Stat(filepath.Join(mine, "notes.txt")); err != nil {
		t.Fatalf("user file removed: %v", err)
	}

	// Cancelling stops gh and removes the partial clone.
	slow := ref("slow/api").path(root)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := cloneRepository(ctx, ref("slow/api"), slow); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("cancelled clone = %v", err)
	}
	if _, err := os.Stat(slow); !os.IsNotExist(err) {
		t.Fatalf("cancelled clone left %s: %v", slow, err)
	}
}

func TestClonedSessionReusesDiscoveryNames(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writeFakeTmux(t, "exit 0\n")
	root := t.TempDir()
	other, clone := filepath.Join(root, "other", "api"), filepath.Join(root, "loadsmart", "api")
	for _, dir := range []string{other, clone} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A configured session already uses the name api for another path.
	writeSessionsConfig(t, "[[sessions.entries]]\nname = \"api\"\npath = \""+other+"\"\n")
	session, err := clonedSession(clone)
	if err != nil || session.target != "loadsmart-api" || session.cwd != clone || session.sessionSource == "" {
		t.Fatalf("cloned session = %#v, %v", session, err)
	}
	// A clone that is already a configured session opens that session.
	if session, err = clonedSession(other); err != nil || session.target != "api" || session.sessionSource != "config" {
		t.Fatalf("configured clone session = %#v, %v", session, err)
	}
}

func resetRemoteRepositories(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("GH_HOST", "")
	state := &remoteRepositories
	state.Lock()
	state.loaded, state.cache, state.refreshing, state.retryAfter, state.err = false, remoteRepositoryCache{}, false, time.Time{}, nil
	state.Unlock()
}

// fakeGHAccount answers the gh calls that list the account, its organizations,
// and their repositories; ORG_LIST and ORG_FAIL change the answers per test.
func fakeGHAccount(t *testing.T) {
	t.Helper()
	writeFakeGH(t, `[ -n "$GH_LOG" ] && echo "$*" >>"$GH_LOG"
case "$1 $2" in
"api user") echo raphapr ;;
"org list") printf '%s\n' $ORG_LIST ;;
"repo list")
  if [ "$3" = "$ORG_FAIL" ]; then echo "HTTP 403: SSO required" >&2; exit 1; fi
  printf 'https://github.com/%s/api\nhttps://github.com/%s/web\nnot a url\n' "$3" "$3" ;;
esac
`)
}

func TestRemoteRepositoriesFollowTheGHAccount(t *testing.T) {
	resetRemoteRepositories(t)
	fakeGHAccount(t)
	t.Setenv("ORG_LIST", "loadsmart")
	refreshRemoteRepositories()
	names, status := remoteRepositoryNames()
	if status.err != nil || status.fetching || strings.Join(names, ",") != "github.com/loadsmart/api,github.com/loadsmart/web,github.com/raphapr/api,github.com/raphapr/web" {
		t.Fatalf("names = %q, %+v", names, status)
	}
	path, _ := remoteRepositoriesPath()
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("cache file = %v, %v", info, err)
	}

	// Only stale owners are listed again; a failure keeps the last list, saves
	// the owners that did list, and waits before retrying.
	t.Setenv("ORG_LIST", "loadsmart labs")
	t.Setenv("ORG_FAIL", "labs")
	log := filepath.Join(t.TempDir(), "gh.log")
	t.Setenv("GH_LOG", log)
	fakeGHAccount(t)
	remoteRepositories.Lock()
	remoteRepositories.cache.Updated = time.Time{}
	remoteRepositories.Unlock()
	refreshRemoteRepositories()
	names, status = remoteRepositoryNames()
	if status.err == nil || !strings.Contains(status.err.Error(), "list labs repositories: HTTP 403: SSO required") || len(names) != 4 || status.fetching {
		t.Fatalf("after failure = %q, %+v", names, status)
	}
	if calls, _ := os.ReadFile(log); strings.Count(string(calls), "repo list") != 1 {
		t.Fatalf("fresh owners were listed again: %q", calls)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "loadsmart/web") {
		t.Fatalf("saved cache = %q, %v", data, err)
	}

	// An owner that was never listed, as after a fetch cut short, is stale
	// even when the account list is fresh.
	remoteRepositories.Lock()
	delete(remoteRepositories.cache.Owners, "loadsmart")
	remoteRepositories.retryAfter = time.Time{}
	remoteRepositories.Unlock()
	if _, status := remoteRepositoryNames(); !status.fetching {
		t.Fatal("a missing owner started no refresh")
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, status := remoteRepositoryNames(); !status.fetching {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("refresh never finished")
		}
	}

	// Leaving an organization drops its repositories.
	t.Setenv("ORG_FAIL", "")
	t.Setenv("ORG_LIST", "")
	refreshRemoteRepositories()
	if names, status = remoteRepositoryNames(); status.err != nil || strings.Join(names, ",") != "github.com/raphapr/api,github.com/raphapr/web" {
		t.Fatalf("after leaving = %q, %+v", names, status)
	}

	// A cache file without the account list is refetched.
	resetRemoteRepositories(t)
	cachePath, _ := remoteRepositoriesPath()
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"updated":"` + time.Now().Format(time.RFC3339) + `","owners":{"raphapr":{"updated":"` + time.Now().Format(time.RFC3339) + `","repositories":["github.com/raphapr/api"]}}}`
	if err := os.WriteFile(cachePath, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if names, status := remoteRepositoryNames(); len(names) != 1 || !status.fetching {
		t.Fatalf("old cache = %q, %+v", names, status)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, status := remoteRepositoryNames(); !status.fetching {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("refresh never finished")
		}
	}

	// The first listing runs in the background and says so.
	resetRemoteRepositories(t)
	if names, status := remoteRepositoryNames(); len(names) != 0 || !status.fetching {
		t.Fatalf("before the first listing = %q, %+v", names, status)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if names, status := remoteRepositoryNames(); len(names) == 2 && !status.fetching {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background listing never landed")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestRemoteSessionsSkipClonedExcludedAndKnownPaths(t *testing.T) {
	resetRemoteRepositories(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	writeSessionsConfig(t, "[sessions]\nexclude = ['^legacy$', '^recruiting/']\nclone_root = \""+root+"\"\n")
	state := &remoteRepositories
	state.Lock()
	state.loaded = true
	list := func(names ...string) remoteOwnerList {
		return remoteOwnerList{Updated: time.Now(), Repositories: names}
	}
	state.cache = remoteRepositoryCache{Updated: time.Now(), Accounts: []string{"loadsmart", "recruiting", "team"}, Owners: map[string]remoteOwnerList{
		"loadsmart":  list("github.com/loadsmart/api", "github.com/loadsmart/cloned", "github.com/loadsmart/legacy", "github.com/loadsmart/known", "github.com/loadsmart/.github"),
		"recruiting": list("github.com/recruiting/challenge"),
		"team":       list("ghe.example.com/team/tool"),
	}}
	state.Unlock()
	if err := os.MkdirAll(filepath.Join(root, "github.com", "loadsmart", "cloned"), 0o755); err != nil {
		t.Fatal(err)
	}
	existing := []item{{kind: "tmux-session", target: "known", cwd: filepath.Join(root, "github.com", "loadsmart", "known")}}
	rows, status := remoteSessions(existing)
	if status.err != nil || status.fetching {
		t.Fatalf("status = %+v", status)
	}
	var got []string
	for _, row := range rows {
		got = append(got, row.title+" "+strings.TrimPrefix(row.cwd, root))
		if row.sessionSource != "remote" || row.target != row.cwd {
			t.Errorf("remote row = %#v", row)
		}
	}
	want := "loadsmart/api /github.com/loadsmart/api,loadsmart/.github /github.com/loadsmart/.github,ghe.example.com/team/tool /ghe.example.com/team/tool"
	if strings.Join(got, ",") != want {
		t.Fatalf("remote rows = %q", got)
	}
}

func TestSessionsSearchOffersToCloneRemoteRows(t *testing.T) {
	local := item{kind: "tmux-session", target: "api", title: "api", cwd: "/src/api", sessionSource: "discovered"}
	remote := item{kind: "tmux-session", target: "/src/github.com/loadsmart/api-gateway", title: "loadsmart/api-gateway", cwd: "/src/github.com/loadsmart/api-gateway", sessionSource: "remote"}
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 100, 24, tabSessions
	model.sessions, model.sessionsLoaded = []item{remote, local}, true

	// Without a search, remote rows are hidden and not counted.
	if rows := model.rows(); len(rows) != 1 || rows[0].target != "api" {
		t.Fatalf("rows without search = %#v", rows)
	}
	if labels := model.tabLabels(); !strings.Contains(labels[tabSessions], "0/1") {
		t.Fatalf("sessions label = %q", labels[tabSessions])
	}
	// A search lists them below local rows, even with a closer match.
	model.query = "api-gateway"
	if rows := model.rows(); len(rows) != 1 || rows[0].sessionSource != "remote" {
		t.Fatalf("remote search = %#v", rows)
	}
	model.query = "api"
	rows := model.rows()
	if len(rows) != 2 || rows[0].target != "api" || rows[1].sessionSource != "remote" {
		t.Fatalf("mixed search = %#v", rows)
	}
	// A remote name containing the query beats a loose fuzzy match of a local row.
	saved := model.sessions
	model.sessions = []item{
		{kind: "tmux-session", target: "ai-connectors", title: "ai-connectors", cwd: "/src/github.com/loadsmart/ai-connectors", sessionSource: "discovered"},
		{kind: "tmux-session", target: "/src/github.com/loadsmart/arachne", title: "loadsmart/arachne", cwd: "/src/github.com/loadsmart/arachne", sessionSource: "remote"},
	}
	model.query = "arachne"
	if rows := model.rows(); len(rows) != 2 || rows[0].title != "loadsmart/arachne" {
		t.Fatalf("exact remote below loose local = %#v", rows)
	}
	model.sessions = saved
	model.query = "api"
	rows = model.rows()
	if line := ansi.Strip(model.tableRow(rows[1], 1, 100, model.columns(100, rows))); !strings.Contains(line, "loadsmart/api-gateway") || !strings.Contains(line, "remote, not cloned") {
		t.Fatalf("remote row = %q", line)
	}

	// Enter asks first; a second Enter starts the clone.
	model.index = 1
	updated, command := model.executeAction(menuOpen)
	model = updated.(dashboardModel)
	if model.action != actionCloneRepository || command != nil || model.actionTarget.title != "loadsmart/api-gateway" {
		t.Fatalf("Enter on remote row = action %d, command %v", model.action, command != nil)
	}
	if prompt := strings.Join(model.promptLines(false), "\n"); !strings.Contains(prompt, "Will clone loadsmart/api-gateway from GitHub into /src/github.com/loadsmart/api-gateway.") {
		t.Fatalf("clone prompt = %q", prompt)
	}
	if footer := ansi.Strip(model.renderFooter(100)); !strings.Contains(footer, "Clone loadsmart/api-gateway?") {
		t.Fatalf("clone footer = %q", footer)
	}
	start := func(model dashboardModel) dashboardModel {
		t.Helper()
		model.action, model.actionTarget = actionCloneRepository, remote
		updated, command := model.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
		next := updated.(dashboardModel)
		if next.action != actionCloning || command == nil || next.cloneCancel == nil {
			t.Fatalf("confirm = action %d", next.action)
		}
		return next
	}
	cloning := start(model)
	if footer := ansi.Strip(cloning.renderFooter(100)); !strings.Contains(footer, "Cloning loadsmart/api-gateway…") {
		t.Fatalf("cloning footer = %q", footer)
	}

	// The clock keeps running while cloning, so the elapsed time moves.
	updated, _ = cloning.Update(clockMsg(cloning.cloneStarted.Add(83 * time.Second)))
	if footer := ansi.Strip(updated.(dashboardModel).renderFooter(100)); !strings.Contains(footer, "Cloning loadsmart/api-gateway… 1:23") {
		t.Fatalf("elapsed footer = %q", footer)
	}
	if footer := ansi.Strip(cloning.renderFooter(30)); ansi.StringWidth(footer) != 30 || !strings.Contains(footer, "Esc Cancel") {
		t.Fatalf("narrow cloning footer = %q", footer)
	}

	// Esc waits for the clone to remove its partial directory, then resumes.
	updated, _ = cloning.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	stopping := updated.(dashboardModel)
	if stopping.action != actionCloning || !stopping.cloneStopping || !strings.Contains(ansi.Strip(stopping.renderFooter(100)), "Stopping the clone…") {
		t.Fatalf("Esc = action %d, stopping %t", stopping.action, stopping.cloneStopping)
	}
	updated, _ = stopping.Update(cloneDoneMsg{request: stopping.cloneRequest, err: errors.New("stopped")})
	stopped := updated.(dashboardModel)
	if stopped.action != actionNone || stopped.err != nil || stopped.notice != "Clone cancelled" || !stopped.now.Before(stopped.noticeUntil) {
		t.Fatalf("stopped = action %d, err %v, notice %q", stopped.action, stopped.err, stopped.notice)
	}
	// A result that arrives after the clone ended is ignored.
	updated, command = stopped.Update(cloneDoneMsg{request: stopping.cloneRequest, err: errors.New("late")})
	if next := updated.(dashboardModel); next.err != nil || command != nil {
		t.Fatalf("late result applied: %v", next.err)
	}

	// A failed clone shows its error and resumes.
	cloning = start(stopped)
	updated, _ = cloning.Update(cloneDoneMsg{request: cloning.cloneRequest - 1, err: errors.New("old")})
	if updated.(dashboardModel).action != actionCloning {
		t.Fatal("a replaced clone's result ended the current clone")
	}
	updated, _ = cloning.Update(cloneDoneMsg{request: cloning.cloneRequest, err: errors.New("clone loadsmart/api-gateway: denied")})
	failed := updated.(dashboardModel)
	if failed.action != actionNone || failed.err == nil {
		t.Fatalf("failed clone = action %d, err %v", failed.action, failed.err)
	}
	// In search mode, the first Esc dismisses the error and keeps the search.
	failed.filter = true
	updated, _ = failed.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	if next := updated.(dashboardModel); next.err != nil || next.query != "api" || !next.filter {
		t.Fatalf("Esc after failure = err %v, query %q, filter %t", next.err, next.query, next.filter)
	}

	// Ctrl+C waits for the clone to stop, then quits.
	cloning = start(stopped)
	updated, command = cloning.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
	waiting := updated.(dashboardModel)
	if command != nil || !waiting.cloneQuit {
		t.Fatal("Ctrl+C quit before the clone stopped")
	}
	if _, command = waiting.Update(cloneDoneMsg{request: waiting.cloneRequest, err: errors.New("stopped")}); command == nil {
		t.Fatal("no quit after the clone stopped")
	} else if _, ok := command().(tea.QuitMsg); !ok {
		t.Fatal("clone result did not quit")
	}
}

func TestRemoteStatusShowsOnlyWhileSearching(t *testing.T) {
	local := item{kind: "tmux-session", target: "api", title: "api", cwd: "/src/api", sessionSource: "discovered"}
	remote := item{kind: "tmux-session", target: "/src/github.com/loadsmart/web", title: "loadsmart/web", cwd: "/src/github.com/loadsmart/web", sessionSource: "remote"}
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 100, 24, tabSessions
	model.sessionGeneration = 1
	updated, _ := model.Update(sessionDataMsg{generation: 1, sessions: []item{local, remote}, remote: remoteStatus{err: errors.New("read the gh account: gh auth login required")}})
	model = updated.(dashboardModel)

	// A gh failure is not a sessions error: the tab is not stale and the search box stays.
	if model.sessionsErr != nil || model.refreshState() == "stale" {
		t.Fatalf("remote failure became a sessions error: %v, %q", model.sessionsErr, model.refreshState())
	}
	model.filter, model.query = true, "zzz"
	model.filterInputs[tabSessions].SetValue("zzz")
	view := ansi.Strip(model.View())
	if !strings.Contains(view, "search: zzz") || !strings.Contains(view, "GitHub repositories unavailable: Read the gh account: gh auth login required") || !strings.Contains(view, "repos unavailable") {
		t.Fatalf("search with a gh failure:\n%s", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if ansi.StringWidth(line) > 100 {
			t.Fatalf("line width = %d: %q", ansi.StringWidth(line), line)
		}
	}
	// Without a search, or under a filter that hides remote rows, nothing is said.
	model.sessionFilter = sessionFilterLive
	if note := model.remoteNote(); note != "" {
		t.Fatalf("Live filter note = %q", note)
	}
	model.sessionFilter, model.query = sessionFilterAll, ""
	if note := model.remoteNote(); note != "" || model.refreshState() == "repos unavailable" {
		t.Fatalf("note without a search = %q", note)
	}
	model.query, model.remote = "zzz", remoteStatus{fetching: true}
	if model.remoteNote() != "Fetching GitHub repositories…" || model.refreshState() != "fetching repos" {
		t.Fatalf("fetching = %q, %q", model.remoteNote(), model.refreshState())
	}

	// Enter's label follows the selected row.
	model.query, model.filter = "", false
	if footer := ansi.Strip(model.renderFooter(140)); !strings.Contains(footer, "↵ Open") {
		t.Fatalf("local footer = %q", footer)
	}
	model.query = "web"
	model.index = slices.IndexFunc(model.rows(), func(row item) bool { return row.sessionSource == "remote" })
	if footer := ansi.Strip(model.renderFooter(140)); !strings.Contains(footer, "↵ Clone") || strings.Contains(footer, "↵ Open") {
		t.Fatalf("remote footer = %q", footer)
	}
	if entries := model.actionMenuEntries(); entries[0].label != "Clone" {
		t.Fatalf("action menu = %#v", entries)
	}
}

func TestAgentPreviewTitleMatchesTheRow(t *testing.T) {
	t.Setenv("HOME", "/home/tester")
	model := newDashboard("/repo")
	inRepo := item{kind: "session", target: "%1", cwd: "/src/labs__worktrees/feat-x", title: "fix it"}
	inHome := item{kind: "session", target: "%2", cwd: "/home/tester", title: "notes"}
	model.agentGit[inRepo.cwd] = item{gitLoaded: true, branch: "feat/x"}
	for agent, want := range map[*item]string{&inRepo: "Preview: labs · feat/x", &inHome: "Preview: ~"} {
		if got := model.previewLabel(*agent, "Preview: feat-x"); got != want {
			t.Errorf("previewLabel(%s) = %q, want %q", agent.cwd, got, want)
		}
	}
	if got := model.previewLabel(item{kind: "worktree", cwd: "/repo"}, "Preview: repo"); got != "Preview: repo" {
		t.Fatalf("worktree label = %q", got)
	}
}

func TestSearchCursorStaysOnTheBestMatchWhenRemoteRowsLand(t *testing.T) {
	loose := item{kind: "tmux-session", target: "ai-connectors", title: "ai-connectors", cwd: "/src/github.com/loadsmart/ai-connectors", sessionSource: "discovered"}
	other := item{kind: "tmux-session", target: "arachnid-tools", title: "arachnid-tools", cwd: "/src/arachnid-tools", sessionSource: "discovered"}
	remote := item{kind: "tmux-session", target: "/src/github.com/loadsmart/arachne", title: "loadsmart/arachne", cwd: "/src/github.com/loadsmart/arachne", sessionSource: "remote"}
	model := newDashboard("/repo")
	model.tab, model.query, model.sessionGeneration = tabSessions, "arachne", 1
	model.sessions = []item{loose}

	updated, _ := model.Update(sessionDataMsg{generation: 1, sessions: []item{loose, remote}})
	model = updated.(dashboardModel)
	if selected, _ := model.selected(); selected.target != remote.target {
		t.Fatalf("cursor stayed on %q after a better match landed", selected.target)
	}
	// A cursor the user moved off the top keeps following its row.
	model.sessions, model.query, model.index = []item{loose, other}, "a", 1
	target := model.selectedTarget()
	if target == "" {
		t.Fatal("no second row to select")
	}
	updated, _ = model.Update(sessionDataMsg{generation: 1, sessions: []item{loose, other, remote}})
	if got := updated.(dashboardModel).selectedTarget(); got != target {
		t.Fatalf("moved cursor jumped from %q to %q", target, got)
	}
}

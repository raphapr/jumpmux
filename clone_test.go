package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
	for value, want := range map[string]string{"loadsmart/api": "loadsmart/api", " a-b/c.d_e ": "a-b/c.d_e", "owner/repo.git": "owner/repo"} {
		owner, repo, err := parseRepository(value)
		if err != nil || owner+"/"+repo != want {
			t.Errorf("parseRepository(%q) = %q/%q, %v; want %q", value, owner, repo, err, want)
		}
	}
	for _, value := range []string{"", "api", "owner/", "/repo", "owner/..", "owner/.", "../repo", "owner/a/b", "-owner/repo", "https://github.com/a/b", "git@github.com:a/b", "owner/re po", "owner/x\x1b"} {
		if _, _, err := parseRepository(value); err == nil {
			t.Errorf("parseRepository(%q) accepted", value)
		}
	}
	if got := clonePath("/src", "loadsmart", "api"); got != "/src/github.com/loadsmart/api" {
		t.Fatalf("clonePath = %q", got)
	}
}

func TestCloneConfigIsValidated(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", "/home/tester")
	writeSessionsConfig(t, "[sessions]\nclone_owners = [\"loadsmart\", \"raphapr\"]\nclone_root = \"~/repos\"\n")
	config, err := loadSessionsConfig()
	if err != nil || config.cloneRoot != "/home/tester/repos" || strings.Join(config.cloneOwners, ",") != "loadsmart,raphapr" {
		t.Fatalf("clone config = %#v, %v", config, err)
	}
	for data, want := range map[string]string{
		"[sessions]\nclone_owners = [\"loadsmart\"]\n":                     "needs sessions.clone_root",
		"[sessions]\nclone_owners = [\"../etc\"]\nclone_root = \"/src\"\n": `invalid owner "../etc"`,
		"[sessions]\nclone_root = \"repos\"\n":                             "clone_root must be an absolute path",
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
	// $3 is the repository and $4 the target directory of `gh repo clone`.
	writeFakeGH(t, `echo "$*" >>"$GH_LOG"
case "$3" in
ok/*) git init -q "$4" ;;
fail/*) touch "$4/partial"; echo "fatal: repository not found" >&2; exit 1 ;;
slow/*) touch "$4/partial"; sleep 5 ;;
esac
`)

	path := clonePath(root, "ok", "api")
	if err := cloneRepository(context.Background(), "ok/api", path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		t.Fatalf("clone missing: %v", err)
	}
	// An existing clone is reused without calling gh again.
	if err := cloneRepository(context.Background(), "ok/api", path); err != nil {
		t.Fatalf("existing clone = %v", err)
	}
	if data, _ := os.ReadFile(log); strings.Count(string(data), "repo clone") != 1 {
		t.Fatalf("gh calls = %q", data)
	}

	// A failed clone removes the directory it created, and names gh's error.
	failed := clonePath(root, "fail", "api")
	if err := cloneRepository(context.Background(), "fail/api", failed); err == nil || !strings.Contains(err.Error(), "clone fail/api: fatal: repository not found") {
		t.Fatalf("failed clone = %v", err)
	}
	if _, err := os.Stat(failed); !os.IsNotExist(err) {
		t.Fatalf("failed clone left %s: %v", failed, err)
	}

	// A directory that is not the clone is refused and left untouched.
	mine := clonePath(root, "ok", "mine")
	if err := os.MkdirAll(mine, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mine, "notes.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cloneRepository(context.Background(), "ok/mine", mine); err == nil || !strings.Contains(err.Error(), "exists and is not a clone") {
		t.Fatalf("existing directory = %v", err)
	}
	if _, err := os.Stat(filepath.Join(mine, "notes.txt")); err != nil {
		t.Fatalf("user file removed: %v", err)
	}

	// Cancelling stops gh and removes the partial clone.
	slow := clonePath(root, "slow", "api")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := cloneRepository(ctx, "slow/api", slow); err == nil || !strings.Contains(err.Error(), "stopped") {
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
	cache := &remoteRepositories
	cache.Lock()
	cache.loaded, cache.owners, cache.refreshing, cache.retryAfter, cache.err = false, nil, false, time.Time{}, nil
	cache.Unlock()
}

func TestRemoteRepositoriesAreCachedAndRetried(t *testing.T) {
	resetRemoteRepositories(t)
	writeFakeGH(t, `case "$3" in
loadsmart) printf 'loadsmart/api\nloadsmart/web\nnot a name\n' ;;
*) echo "HTTP 403: SSO required" >&2; exit 1 ;;
esac
`)
	refreshRemoteRepositories([]string{"loadsmart"})
	names, err := remoteRepositoryNames([]string{"Loadsmart"})
	if err != nil || strings.Join(names, ",") != "loadsmart/api,loadsmart/web" {
		t.Fatalf("names = %q, %v", names, err)
	}
	// A fresh list starts no refresh, and the file is private.
	if remoteRepositories.refreshing {
		t.Fatal("fresh list started a refresh")
	}
	path, _ := remoteRepositoriesPath()
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("cache file = %v, %v", info, err)
	}

	// A failed owner keeps the other lists, reports gh's error, and waits before retrying.
	refreshRemoteRepositories([]string{"loadsmart", "private-org"})
	names, err = remoteRepositoryNames([]string{"loadsmart", "private-org"})
	if err == nil || !strings.Contains(err.Error(), "list private-org repositories: HTTP 403: SSO required") || len(names) != 2 {
		t.Fatalf("after failure = %q, %v", names, err)
	}
	if remoteRepositories.refreshing {
		t.Fatal("failed listing retried at once")
	}

	// A new process reads the file, and a missing owner refreshes in the background.
	resetRemoteRepositories(t)
	if names, _ := remoteRepositoryNames([]string{"loadsmart"}); len(names) != 0 {
		t.Fatalf("names before the first listing = %q", names)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if names, _ := remoteRepositoryNames([]string{"loadsmart"}); len(names) == 2 {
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
	writeSessionsConfig(t, "[sessions]\nexclude = ['^legacy$']\nclone_root = \""+root+"\"\nclone_owners = [\"loadsmart\"]\n")
	cache := &remoteRepositories
	cache.Lock()
	cache.loaded = true
	cache.owners = map[string]remoteOwnerList{"loadsmart": {Updated: time.Now(), Repositories: []string{"loadsmart/api", "loadsmart/cloned", "loadsmart/legacy", "loadsmart/known", "loadsmart/.github"}}}
	cache.Unlock()
	if err := os.MkdirAll(clonePath(root, "loadsmart", "cloned"), 0o755); err != nil {
		t.Fatal(err)
	}
	existing := []item{{kind: "tmux-session", target: "known", cwd: clonePath(root, "loadsmart", "known")}}
	rows, err := remoteSessions(existing)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, row := range rows {
		got = append(got, row.title)
		if row.sessionSource != "remote" || row.target != row.cwd || row.cwd != clonePath(root, "loadsmart", strings.TrimPrefix(row.title, "loadsmart/")) {
			t.Errorf("remote row = %#v", row)
		}
	}
	if strings.Join(got, ",") != "loadsmart/api,loadsmart/.github" {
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

	// Esc stops the clone, and its late result is ignored.
	updated, _ = cloning.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	stopped := updated.(dashboardModel)
	if stopped.action != actionNone || stopped.notice != "Clone cancelled" {
		t.Fatalf("Esc = action %d, notice %q", stopped.action, stopped.notice)
	}
	updated, command = stopped.Update(cloneDoneMsg{request: cloning.cloneRequest, err: errors.New("stopped")})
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
	if next := updated.(dashboardModel); next.action != actionNone || next.err == nil {
		t.Fatalf("failed clone = action %d, err %v", next.action, next.err)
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

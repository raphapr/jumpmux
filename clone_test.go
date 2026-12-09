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
	writeFakeGH(t, `case "$1 $2" in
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
	names, err := remoteRepositoryNames()
	if err != nil || strings.Join(names, ",") != "github.com/loadsmart/api,github.com/loadsmart/web,github.com/raphapr/api,github.com/raphapr/web" {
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

	// A failed owner keeps its last list, reports gh's error, and waits before retrying.
	t.Setenv("ORG_FAIL", "loadsmart")
	refreshRemoteRepositories()
	names, err = remoteRepositoryNames()
	if err == nil || !strings.Contains(err.Error(), "list loadsmart repositories: HTTP 403: SSO required") || len(names) != 4 {
		t.Fatalf("after failure = %q, %v", names, err)
	}
	if remoteRepositories.refreshing {
		t.Fatal("failed listing retried at once")
	}

	// Leaving an organization drops its repositories.
	t.Setenv("ORG_FAIL", "")
	t.Setenv("ORG_LIST", "")
	refreshRemoteRepositories()
	if names, err = remoteRepositoryNames(); err != nil || strings.Join(names, ",") != "github.com/raphapr/api,github.com/raphapr/web" {
		t.Fatalf("after leaving = %q, %v", names, err)
	}

	// A new process reads nothing stale, and the first listing lands in the background.
	resetRemoteRepositories(t)
	if names, _ := remoteRepositoryNames(); len(names) != 0 {
		t.Fatalf("names before the first listing = %q", names)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if names, _ := remoteRepositoryNames(); len(names) == 2 {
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
	state.cache = remoteRepositoryCache{Updated: time.Now(), Owners: map[string][]string{"loadsmart": {
		"github.com/loadsmart/api", "github.com/loadsmart/cloned", "github.com/loadsmart/legacy", "github.com/loadsmart/known", "github.com/loadsmart/.github",
	}, "recruiting": {"github.com/recruiting/challenge"}, "team": {"ghe.example.com/team/tool"}}}
	state.Unlock()
	if err := os.MkdirAll(filepath.Join(root, "github.com", "loadsmart", "cloned"), 0o755); err != nil {
		t.Fatal(err)
	}
	existing := []item{{kind: "tmux-session", target: "known", cwd: filepath.Join(root, "github.com", "loadsmart", "known")}}
	rows, err := remoteSessions(existing)
	if err != nil {
		t.Fatal(err)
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

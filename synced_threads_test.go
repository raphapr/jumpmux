package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const syncedID = "cccc3333-0000"

// useFakeAtuin replaces atuin with a script and forgets the cached list.
func useFakeAtuin(t *testing.T, script string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "atuin")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	reset := func(binary string) {
		waitSyncedThreads()
		atuinBinary = binary
		syncedThreads.Lock()
		syncedThreads.read, syncedThreads.items, syncedThreads.err = time.Time{}, nil, nil
		syncedThreads.Unlock()
	}
	previous := atuinBinary
	reset(path)
	t.Cleanup(func() { reset(previous) })
}

const syncedList = `cat <<'EOF'
{"harness":"pi","session_id":"aaaa1111-0000","cwd":"/src/api","updated_at":"2026-01-03T00:00:00Z","message_count":9,"preview":"local copy"}
{"harness":"pi","session_id":"cccc3333-0000","cwd":"/src/web","updated_at":"2026-01-02T00:00:00Z","message_count":4,"title":"web fix","preview":"fix the page\nplease","last_reply":"The  page\nworks.","parent":{"harness":"pi","session_id":"x"},"parent_kind":"fork"}
{"harness":"pi","session_id":"release_4.2","cwd":"/src/api","updated_at":"2026-01-01T00:00:00Z","message_count":4,"preview":"custom id"}
{"harness":"pi","session_id":"release_4.2","cwd":"/src/api","updated_at":"2026-01-01T00:00:00Z","message_count":4,"preview":"listed twice"}
{"harness":"pi","session_id":"abcd7777-0000","cwd":".","updated_at":"2026-01-02T00:00:00Z","message_count":4,"preview":"relative folder"}
{"harness":"pi","session_id":"dddd4444-0000","cwd":"/src/web","updated_at":"2026-01-02T00:00:00Z","message_count":4,"preview":"helper","parent_kind":"subagent"}
{"harness":"pi","session_id":"eeee5555-0000","cwd":"/src/web","updated_at":"2026-01-02T00:00:00Z","message_count":1,"preview":"no answer"}
{"harness":"claude-code","session_id":"ffff6666-0000","cwd":"/src/web","updated_at":"2026-01-02T00:00:00Z","message_count":4,"preview":"not pi"}
{"harness":"pi","session_id":"--in","cwd":"/src/web","updated_at":"2026-01-02T00:00:00Z","message_count":4,"preview":"bad id"}
{"harness":"pi","session_id":"../x","cwd":"/src/web","updated_at":"2026-01-02T00:00:00Z","message_count":4,"preview":"bad id"}
not json
EOF
`

// writeSynced is a fake restore that writes the file atuin would.
const writeSynced = `[ "$*" = "threads resume --print cccc3333-0000" ] || exit 3
mkdir -p "$PI_CODING_AGENT_SESSION_DIR/--project--"
echo '{"type":"session","id":"cccc3333-0000"}' >"$PI_CODING_AGENT_SESSION_DIR/--project--/2026_cccc3333-0000.jsonl"
`

func syncedThread(cwd string) item {
	return threadItem(syncedTarget(syncedID), threadRecord{ID: syncedID, Cwd: cwd, Name: "web fix", Modified: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), synced: true})
}

func TestListThreadsAddsSyncedOnes(t *testing.T) {
	sessions := resetThreadIndex(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path := writeThread(t, sessions, "aaaa1111-0000", "/src/api", threadMessage("user", "local"), threadMessage("assistant", "ok"))
	useFakeAtuin(t, syncedList)

	threads := waitForThreadIndex(t)
	if len(threads) != 3 {
		t.Fatalf("threads = %#v", threads)
	}
	var synced item
	for _, thread := range threads {
		if thread.agentSessionID == "aaaa1111-0000" && (thread.target != path || thread.thread.synced) {
			t.Fatalf("the local file lost to its synced copy: %#v", thread)
		}
		if thread.agentSessionID == syncedID {
			synced = thread
		}
	}
	if record := synced.thread; !record.synced || synced.title != "web fix" || record.Prompt != "fix the page" || record.Reply != "The page works." || synced.cwd != "/src/web" || threadState(synced) != "sync" {
		t.Fatalf("synced thread = %#v", synced)
	}
	preview := ansi.Strip(strings.Join(threadPreviewLines(synced, 120), "\n"))
	if !strings.Contains(preview, "synced by atuin · folder not on this machine · /src/web") {
		t.Fatalf("preview:\n%s", preview)
	}
	model := dashboardModel{width: 100}
	model.index = 1
	if row := ansi.Strip(model.threadRow(synced, 0, 100, 10)); !strings.Contains(row, dashboardIcon("\uf0ed", "+")+" web fix") {
		t.Fatalf("row = %q", row)
	}

	writeSessionsConfig(t, "[history]\nexclude = ['^/src/web$']\n")
	if threads = waitForThreadIndex(t); len(threads) != 2 {
		t.Fatalf("exclude kept a synced thread: %#v", threads)
	}
}

func TestSlowAtuinDoesNotHoldBackLocalThreads(t *testing.T) {
	sessions := resetThreadIndex(t)
	writeThread(t, sessions, "aaaa1111-0000", "/src/api", threadMessage("user", "local"), threadMessage("assistant", "ok"))
	release := filepath.Join(t.TempDir(), "release")
	t.Setenv("RELEASE", release)
	useFakeAtuin(t, `while [ ! -e "$RELEASE" ]; do sleep 0.01; done`+"\n"+syncedList)
	threads, indexing, err := listThreads()
	if err != nil || len(threads) != 1 || !indexing {
		t.Fatalf("while atuin reads: %d threads, indexing %t, %v", len(threads), indexing, err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitSyncedThreads()
	if threads = waitForThreadIndex(t); len(threads) != 3 {
		t.Fatalf("after atuin answered: %d threads", len(threads))
	}
}

func TestSyncedThreadsReportFailures(t *testing.T) {
	list := func() int {
		listSyncedThreads()
		waitSyncedThreads()
		threads, _ := listSyncedThreads()
		return len(threads)
	}
	useFakeAtuin(t, syncedList)
	if got := list(); got != 4 || syncedThreadsError() != nil {
		t.Fatalf("synced threads = %d, %v", got, syncedThreadsError())
	}
	if err := os.WriteFile(atuinBinary, []byte("#!/bin/sh\necho 'database is locked' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	syncedThreads.Lock()
	syncedThreads.read = time.Now().Add(-2 * syncedThreadsPeriod)
	syncedThreads.Unlock()
	if got, err := list(), syncedThreadsError(); got != 4 || err == nil || !strings.Contains(err.Error(), "database is locked") {
		t.Fatalf("after a failed read = %d, %v", got, err)
	}
	if state := (dashboardModel{tab: tabThreads, threadsLoaded: true, syncedErr: syncedThreadsError()}).refreshState(); state != "atuin unavailable" {
		t.Fatalf("header state = %q", state)
	}

	// An atuin without the threads command is not a failure.
	useFakeAtuin(t, "echo \"error: unrecognized subcommand 'threads'\" >&2\nexit 2\n")
	if got, err := list(), syncedThreadsError(); got != 0 || err != nil {
		t.Fatalf("old atuin = %d, %v", got, err)
	}
	// Any other usage error is: a later atuin may drop the output format.
	useFakeAtuin(t, "echo \"error: invalid value 'ndjson' for '--style <STYLE>'\" >&2\nexit 2\n")
	if list(); syncedThreadsError() == nil {
		t.Fatal("a rejected output format was read as no threads")
	}
}

func TestRestoreSyncedThread(t *testing.T) {
	sessions := resetThreadIndex(t)
	project := t.TempDir()
	thread := syncedThread(project)

	useFakeAtuin(t, "echo 'atuin: went on separately' >&2\nexit 1\n")
	if _, err := restoreSyncedThread(context.Background(), thread); err == nil || !strings.Contains(err.Error(), "went on separately") {
		t.Fatalf("failed restore = %v", err)
	}
	gone := syncedThread("/missing\x1b[2J\a")
	if _, err := restoreSyncedThread(context.Background(), gone); err == nil || !strings.Contains(err.Error(), "is not on this machine") || strings.ContainsAny(err.Error(), "\x1b\a") {
		t.Fatalf("missing folder = %q", err)
	}

	// Neither a file cut short nor one of a session whose ID ends the same is used.
	dir := filepath.Join(sessions, "--project--")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"2026_" + syncedID: `{"type":"session","id":`, "2025_deploy_" + syncedID: `{"type":"session","id":"deploy_cccc3333-0000"}`} {
		if err := os.WriteFile(filepath.Join(dir, name+".jsonl"), []byte(content+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	useFakeAtuin(t, writeSynced)
	restored, err := restoreSyncedThread(context.Background(), thread)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "2026_"+syncedID+".jsonl"); restored.target != want || restored.thread.synced {
		t.Fatalf("restored = %q, synced %t", restored.target, restored.thread.synced)
	}
	// The file keeps the session's age, so History does not sort it as new.
	if info, err := os.Stat(restored.target); err != nil || !info.ModTime().Equal(thread.updated) {
		t.Fatalf("restored file = %v, %v", info.ModTime(), err)
	}
	// A second restore finds the file and leaves atuin alone.
	useFakeAtuin(t, "exit 1\n")
	if again, err := restoreSyncedThread(context.Background(), thread); err != nil || again.target != restored.target {
		t.Fatalf("second restore = %q, %v", again.target, err)
	}
}

// Where the user chose the sessions folder, Pi and atuin write files in it directly.
func TestThreadsInAChosenSessionsFolder(t *testing.T) {
	resetThreadIndex(t)
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	agent, chosen := t.TempDir(), t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	settings, _ := json.Marshal(map[string]string{"sessionDir": chosen})
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), settings, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(chosen, "2026_"+syncedID+".jsonl")
	header := `{"type":"session","id":"cccc3333-0000","cwd":"/src/web"}` + "\n"
	if err := os.WriteFile(path, []byte(header+threadMessage("user", "hi")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if threads := waitForThreadIndex(t); len(threads) != 1 || threads[0].target != path || threads[0].thread.synced {
		t.Fatalf("threads = %#v", threads)
	}
}

func TestSelectionFollowsARestoredThread(t *testing.T) {
	first := testThread("aaaa1111-0000", "first", "/src/api", threadRecord{Messages: 2, Modified: time.Now()})
	synced := syncedThread("/src/web")
	model := dashboardModel{tab: tabThreads, threads: []item{synced, first}, threadGeneration: 1, now: time.Now()}
	restored := synced
	restored.target, restored.thread.synced = "/sessions/2026_"+syncedID+".jsonl", false
	updated, _ := model.Update(threadDataMsg{generation: 1, threads: []item{first, restored}})
	if got := updated.(dashboardModel); got.selectedTarget() != restored.target {
		t.Fatalf("selection = %q", got.selectedTarget())
	}
}

func TestDashboardRestoreCanBeCancelled(t *testing.T) {
	resetThreadIndex(t)
	useFakeAtuin(t, "exec sleep 30\n")
	model := dashboardModel{tab: tabThreads, threads: []item{syncedThread(t.TempDir())}, width: 100, height: 30, now: time.Now()}
	updated, command := model.executeAction(menuOpen)
	restoring := updated.(dashboardModel)
	if restoring.action != actionCloning || command == nil || !strings.Contains(ansi.Strip(restoring.renderFooter(100)), "Restoring web fix…") {
		t.Fatalf("footer = %q", ansi.Strip(restoring.renderFooter(100)))
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- command() }()
	updated, _ = restoring.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	select {
	case msg := <-done:
		updated, _ = updated.(dashboardModel).Update(msg)
	case <-time.After(10 * time.Second):
		t.Fatal("Esc did not stop atuin")
	}
	if got := updated.(dashboardModel); got.action != actionNone || got.err != nil || got.notice != "Restore cancelled" {
		t.Fatalf("cancelled = action %d, err %v, notice %q", got.action, got.err, got.notice)
	}
}

// historyOpen runs jumpmux history open against a fake tmux and returns the
// tmux commands and the launch files.
func historyOpen(t *testing.T, project string) (calls string, launches []string, err error) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("TMUX", "/tmp/tmux-test,1,0")
	t.Setenv("PROJECT", project)
	t.Setenv("LIVE", filepath.Join(t.TempDir(), "live"))
	log := writeFakeTmux(t, `echo "$1" >>"$TMUX_LOG"
case "$1" in
list-panes) [ ! -e "$LIVE" ] || printf '%%9\03742\037%s\037Pi\037$3\037project\037@5\037w\037pi\037\0371\0370\036' "$PROJECT" ;;
display-message) [ "$3" != -t ] || echo "$4" ;;
list-sessions) printf '$3\037project\037%s\n' "$PROJECT" ;;
new-window) printf '@5\t%%9\n' ;;
show-options) echo /bin/sh ;;
esac
`)
	t.Setenv("TMUX_LOG", log)
	path, pathErr := agentStatePath("%9")
	if pathErr != nil {
		t.Fatal(pathErr)
	}
	state, _ := json.Marshal(agentState{Pane: "%9", PanePID: "42", PaneCommand: "pi", SessionID: syncedID, Status: "working", Cwd: project})
	if err := atomicWrite(path, state, 0o600); err != nil {
		t.Fatal(err)
	}
	invalidateTmuxPaneCache()
	err = runThreadCommand([]string{"open", "cccc"})
	data, _ := os.ReadFile(log)
	dir, _ := jumpmuxStateDir()
	launches, _ = filepath.Glob(filepath.Join(dir, "launches", "*.json"))
	return string(data), launches, err
}

func TestHistoryOpenRestoresASyncedThread(t *testing.T) {
	sessions, project := resetThreadIndex(t), t.TempDir()
	list := strings.ReplaceAll(syncedList, "/src/web", project)
	useFakeAtuin(t, `if [ "$2" = list ]; then `+list+"exit 0\nfi\n"+writeSynced)
	_, launches, err := historyOpen(t, project)
	if err != nil || len(launches) != 1 {
		t.Fatalf("open = %v, launches %v", err, launches)
	}
	file := filepath.Join(sessions, "--project--", "2026_"+syncedID+".jsonl")
	if data, _ := os.ReadFile(launches[0]); !strings.Contains(string(data), `"pi","--session","`+file+`"`) {
		t.Fatalf("launch = %s", data)
	}
}

// A session that goes live while atuin writes its file must not get a second Pi.
func TestHistoryOpenJumpsToAThreadThatWentLiveDuringRestore(t *testing.T) {
	resetThreadIndex(t)
	project := t.TempDir()
	list := strings.ReplaceAll(syncedList, "/src/web", project)
	useFakeAtuin(t, `if [ "$2" = list ]; then `+list+"exit 0\nfi\n"+writeSynced+": >\"$LIVE\"\n")
	calls, launches, err := historyOpen(t, project)
	if err != nil || len(launches) != 0 || strings.Contains(calls, "new-window") || !strings.Contains(calls, "select-pane") {
		t.Fatalf("open = %v, launches %v, tmux:\n%s", err, launches, calls)
	}
}

// atuin opens its picker when it has a terminal, and would then wait for keys.
func TestRestoreRunsWithoutATerminal(t *testing.T) {
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("needs ps")
	}
	resetThreadIndex(t)
	useFakeAtuin(t, `[ $(ps -o sess= -p $$) = $$ ] && echo own session >&2`+"\nexit 1\n")
	_, err := restoreSyncedThread(context.Background(), syncedThread(t.TempDir()))
	if err == nil || !strings.Contains(err.Error(), "own session") {
		t.Fatalf("atuin shares jumpmux's terminal session: %v", err)
	}
}

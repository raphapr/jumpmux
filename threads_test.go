package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func resetThreadIndex(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	sessions := t.TempDir()
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", sessions)
	threadIndex.Lock()
	threadIndex.loaded, threadIndex.records, threadIndex.indexing, threadIndex.dirty = false, nil, false, false
	threadIndex.Unlock()
	return sessions
}

func writeThread(t *testing.T, dir, id, cwd string, lines ...string) string {
	t.Helper()
	path := filepath.Join(dir, "--project--", "2026-01-01T00-00-00-000Z_"+id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	header := fmt.Sprintf(`{"type":"session","version":3,"id":%q,"timestamp":"2026-01-01T00:00:00.000Z","cwd":%q}`, id, cwd)
	if err := os.WriteFile(path, []byte(strings.Join(append([]string{header}, lines...), "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func threadMessage(role, text string) string {
	return fmt.Sprintf(`{"type":"message","id":"a","parentId":null,"timestamp":"2026-01-01T00:00:01.000Z","message":{"role":%q,"content":[{"type":"text","text":%q}]}}`, role, text)
}

func waitForThreadIndex(t *testing.T) []item {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		threads, indexing, err := listThreads()
		if err != nil {
			t.Fatal(err)
		}
		if !indexing {
			return threads
		}
		if time.Now().After(deadline) {
			t.Fatal("thread index never finished")
		}
	}
}

func TestThreadIndexReadsNamesRepliesAndGrowth(t *testing.T) {
	sessions := resetThreadIndex(t)
	path := writeThread(t, sessions, "aaaa1111-0000", "/src/api",
		`{"type":"model_change","id":"m","modelId":"model-one"}`,
		threadMessage("user", "fix the flaky test\nwith details"),
		`{"type":"message","id":"b","message":{"role":"assistant","content":[{"type":"thinking","thinking":"hidden"},{"type":"toolCall","name":"bash"}]}}`,
		`{"type":"message","id":"c","message":{"role":"toolResult","content":[{"type":"text","text":"{\"message\":{\"role\":\"user\"}} noise"}]}}`,
		threadMessage("assistant", "The   test now\npasses."),
		`{"type":"session_info","id":"n","name":"flaky fix"}`,
	)
	writeThread(t, sessions, "bbbb2222-0000", "/src/web", `not json`, threadMessage("user", "second thread"))
	if err := os.WriteFile(filepath.Join(sessions, "--project--", "empty.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// The first listing already has the header and first prompt.
	threads, _, err := listThreads()
	if err != nil || len(threads) != 2 {
		t.Fatalf("first listing = %d threads, %v", len(threads), err)
	}
	threads = waitForThreadIndex(t)
	var named item
	for _, thread := range threads {
		if thread.agentSessionID == "aaaa1111-0000" {
			named = thread
		}
	}
	record := named.thread
	if named.title != "flaky fix" || named.cwd != "/src/api" || record.Prompt != "fix the flaky test" || record.Reply != "The test now passes." || record.Model != "model-one" || record.Messages != 3 || !record.Full {
		t.Fatalf("indexed thread = %q, %#v", named.title, record)
	}
	cache, _ := threadIndexPath()
	if info, err := os.Stat(cache); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("index file = %v, %v", info, err)
	}

	// A file that grew is read from where the last read stopped; a line still
	// being written waits for its newline.
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(threadMessage("user", "one more thing") + "\n" + threadMessage("assistant", "Done with it.") + "\n" + `{"type":"session_info","name":"half wri`); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	offset := record.Offset
	for _, thread := range waitForThreadIndex(t) {
		if thread.agentSessionID != "aaaa1111-0000" {
			continue
		}
		record = thread.thread
		if thread.title != "flaky fix" || record.Reply != "Done with it." || record.Messages != 5 || record.Prompt != "fix the flaky test" || record.Offset <= offset {
			t.Fatalf("grown thread = %q, %#v", thread.title, record)
		}
	}

	// history.exclude hides sessions by folder or by title.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for pattern, want := range map[string]string{`^/src/web$`: "aaaa1111-0000", `^flaky`: "bbbb2222-0000"} {
		writeSessionsConfig(t, "[history]\nexclude = ['"+pattern+"']\n")
		if threads = waitForThreadIndex(t); len(threads) != 1 || threads[0].agentSessionID != want {
			t.Fatalf("exclude %q = %#v", pattern, threads)
		}
	}
	writeSessionsConfig(t, "[history]\nexclude = ['(']\n")
	if _, _, err := listThreads(); err == nil || !strings.Contains(err.Error(), "history.exclude has an invalid pattern") {
		t.Fatalf("invalid exclude = %v", err)
	}
	writeSessionsConfig(t, "")

	// A deleted file leaves the list, and a new process reads the saved index.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if threads = waitForThreadIndex(t); len(threads) != 1 || threads[0].title != "second thread" {
		t.Fatalf("after removal = %#v", threads)
	}
	threadIndex.Lock()
	threadIndex.loaded, threadIndex.records = false, nil
	threadIndex.Unlock()
	if threads, indexing, _ := listThreads(); len(threads) != 1 || indexing {
		t.Fatalf("reloaded index = %d threads, indexing %t", len(threads), indexing)
	}
}

func testThread(id, title, cwd string, record threadRecord) item {
	record.ID, record.Cwd = id, cwd
	thread := threadItem("/sessions/"+id+".jsonl", record)
	if thread.title == "" {
		thread.title = title
	}
	return thread
}

func TestThreadsTabSearchFiltersAndScope(t *testing.T) {
	t.Setenv("HOME", "/home/tester")
	now := time.Now()
	threads := []item{
		testThread("a1", "", "/repo", threadRecord{Prompt: "review the queue code", Reply: "The SQS visibility timeout is 30 seconds.", Modified: now, Full: true, Messages: 12}),
		testThread("b2", "", "/repo__worktrees/feat", threadRecord{Name: "queue timeout fix", Prompt: "fix it", Modified: now.Add(-time.Hour), Parent: "/sessions/a1.jsonl", Full: true}),
		testThread("c3", "", "/other", threadRecord{Prompt: "unrelated work", Modified: now.Add(-2 * time.Hour), Full: true}),
		testThread("d4", "", "/home/tester", threadRecord{Modified: now.Add(-3 * time.Hour)}),
	}
	attachLiveThreads(threads, []item{{kind: "session", agentSessionID: "c3", pane: "%7", status: "question", muxSessionName: "other", muxWindowIndex: "2"}})
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 110, 24, tabThreads
	model.threads, model.threadsLoaded = threads, true

	titles := func() string {
		var got []string
		for _, row := range model.rows() {
			got = append(got, row.agentSessionID)
		}
		return strings.Join(got, ",")
	}
	// Closed is the default: the live thread is on the Agents tab already.
	if got := titles(); got != "a1,b2,d4" {
		t.Fatalf("default threads = %q", got)
	}
	model.threadFilter = threadFilterAll
	if got := titles(); got != "a1,b2,c3,d4" {
		t.Fatalf("all threads = %q", got)
	}
	// Every word must match; a title match sorts above a reply match.
	model.query = "queue timeout"
	if got := titles(); got != "b2,a1" {
		t.Fatalf("search = %q", got)
	}
	model.threadSortRecent = true
	if got := titles(); got != "a1,b2" {
		t.Fatalf("newest-first search = %q", got)
	}
	model.threadSortRecent, model.query = false, "SQS"
	if got := titles(); got != "a1" {
		t.Fatalf("reply search = %q", got)
	}
	model.query = ""
	for filter, want := range map[threadFilter]string{threadFilterLive: "c3", threadFilterClosed: "a1,b2,d4", threadFilterNamed: "b2", threadFilterAll: "a1,b2,c3,d4"} {
		model.threadFilter = filter
		if got := titles(); got != want {
			t.Errorf("%s filter = %q, want %q", filter.label(), got, want)
		}
	}
	// This project includes its worktrees.
	model.threadFilter, model.threadProject = threadFilterAll, true
	if got := titles(); got != "a1,b2" {
		t.Fatalf("project scope = %q", got)
	}
	model.threadProject = false

	// Other tabs show the count under the current filter, whatever they search for.
	model.tab, model.query = tabAgents, "zzz"
	if labels := model.tabLabels(); labels[tabThreads] != "History 4" {
		t.Fatalf("unselected label = %q", labels[tabThreads])
	}
	model.threadsLoaded = false
	if labels := model.tabLabels(); labels[tabThreads] != "History" {
		t.Fatalf("label before loading = %q", labels[tabThreads])
	}
	model.tab, model.query, model.threadsLoaded = tabThreads, "", true

	view := ansi.Strip(model.View())
	for _, want := range []string{"[History 4 · All · All projects]", "State Title", "Updated", "Msgs", "fork  queue timeout fix", "ask   unrelated work", "-     (no prompt yet)", "~", "↵ Resume", "^o Fork"} {
		if !strings.Contains(view, want) {
			t.Fatalf("threads view missing %q:\n%s", want, view)
		}
	}
	for _, width := range []int{50, 64, 110, 160} {
		model.width = width
		for _, line := range strings.Split(ansi.Strip(model.View()), "\n") {
			if got := ansi.StringWidth(line); got != width {
				t.Fatalf("view line width at %d = %d: %q", width, got, line)
			}
		}
	}
	model.width = 110

	// Typing searches at once; the keys change filter and scope while searching.
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	model = updated.(dashboardModel)
	if !model.filter || model.query != "q" {
		t.Fatalf("typing = filter %t, query %q", model.filter, model.query)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlF})
	if model = updated.(dashboardModel); model.threadFilter != threadFilterLive || model.query != "q" || model.notice != "History: Live" {
		t.Fatalf("Ctrl+f = filter %d, query %q", model.threadFilter, model.query)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	if model = updated.(dashboardModel); !model.threadProject {
		t.Fatal("Ctrl+a did not change the scope")
	}

	// The preview says where the work stopped, and Enter's verb follows the row.
	preview := ansi.Strip(strings.Join(threadPreviewLines(threads[0], 80), "\n"))
	for _, want := range []string{"First   review the queue code", "Last    The SQS visibility timeout is 30 seconds.", "Where   /repo (folder no longer exists)", "12 messages", "Resume  cd /repo && pi --session a1"} {
		if !strings.Contains(preview, want) {
			t.Fatalf("preview missing %q:\n%s", want, preview)
		}
	}
	if live := ansi.Strip(strings.Join(threadPreviewLines(threads[2], 80), "\n")); !strings.Contains(live, "Where   other:2 · /other") {
		t.Fatalf("live preview = %q", live)
	}
	model.query, model.filter, model.threadFilter, model.threadProject, model.index = "", false, threadFilterAll, false, 2
	if verb := model.openVerb(); verb != "Jump" {
		t.Fatalf("live verb = %q", verb)
	}
}

func TestThreadDataKeepsSelectionAndRejectsStaleResults(t *testing.T) {
	model := newDashboard("/repo")
	model.tab, model.threadGeneration = tabThreads, 2
	first, second := testThread("a1", "one", "/a", threadRecord{Prompt: "one"}), testThread("b2", "two", "/b", threadRecord{Prompt: "two"})
	model.threads, model.index = []item{first, second}, 1

	updated, _ := model.Update(threadDataMsg{generation: 1, threads: []item{first}})
	if got := updated.(dashboardModel); len(got.threads) != 2 {
		t.Fatal("a stale listing replaced the threads")
	}
	newer := testThread("c3", "three", "/c", threadRecord{Prompt: "three"})
	updated, _ = model.Update(threadDataMsg{generation: 2, threads: []item{newer, first, second}, indexing: true})
	got := updated.(dashboardModel)
	if got.selectedTarget() != second.target || !got.threadsIndexing || got.refreshState() != "indexing" {
		t.Fatalf("selection = %q, indexing %t", got.selectedTarget(), got.threadsIndexing)
	}
}

func TestOpenThreadResumesInTheProjectSession(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("JUMPMUX_STATE_DIR", t.TempDir())
	t.Setenv("TMUX", "/tmp/tmux-test,1,0")
	project := t.TempDir()
	file := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(file, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	log := writeFakeTmux(t, `echo "$*" >>"$TMUX_LOG"
case "$1" in
list-sessions) printf '$3\x1fproject\x1f%s\n' "$PROJECT" ;;
new-window) printf '@5\t%%9\n' ;;
show-options) echo /bin/sh ;;
esac
`)
	t.Setenv("TMUX_LOG", log)
	t.Setenv("PROJECT", project)
	invalidateTmuxPaneCache()
	thread := testThread("abcd1234-0000", "fix the build", project, threadRecord{Prompt: "fix the build"})
	thread.target = file

	for flag, fork := range map[string]bool{"--session": false, "--fork": true} {
		if err := os.WriteFile(log, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := openThread(thread, fork); err != nil {
			t.Fatalf("openThread(fork=%t) = %v", fork, err)
		}
		calls, _ := os.ReadFile(log)
		if !strings.Contains(string(calls), "new-window -d -P -F #{window_id}\t#{pane_id} -t $3: -n fix the build -c "+project) {
			t.Fatalf("tmux calls:\n%s", calls)
		}
		state, _ := jumpmuxStateDir()
		launches, _ := filepath.Glob(filepath.Join(state, "launches", "*.json"))
		if len(launches) == 0 {
			t.Fatal("no launch file")
		}
		data, _ := os.ReadFile(launches[len(launches)-1])
		if !strings.Contains(string(data), `"pi","`+flag+`","`+file+`"`) {
			t.Fatalf("launch for %s = %s", flag, data)
		}
		for _, launch := range launches {
			_ = os.Remove(launch)
		}
	}

	// A missing folder or session file is refused with the reason.
	gone := thread
	gone.cwd = filepath.Join(project, "missing")
	if err := openThread(gone, false); err == nil || !strings.Contains(err.Error(), "no longer exists") {
		t.Fatalf("missing folder = %v", err)
	}
	gone = thread
	gone.target = file + ".gone"
	if err := openThread(gone, false); err == nil || !strings.Contains(err.Error(), "session file is gone") {
		t.Fatalf("missing file = %v", err)
	}
	if _, err := findThread([]item{thread, testThread("abcd9999", "x", "/x", threadRecord{})}, "abcd"); err == nil || !strings.Contains(err.Error(), "matches 2 sessions") {
		t.Fatalf("ambiguous ID = %v", err)
	}
	if found, err := findThread([]item{thread}, "abcd12"); err != nil || found.target != file {
		t.Fatalf("ID prefix = %#v, %v", found, err)
	}
}

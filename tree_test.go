package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// treeModel lists, in Tree order: the primary worktree /src/api, the asking
// agent %1 hosted in the fix worktree (both project api, the launch project),
// the working agent %3 (project me), and the idle agent %2 (project web).
func treeModel() dashboardModel {
	model := newDashboard("/src/api")
	model.tab, model.width, model.height = tabTree, 120, 30
	model.agentsLoaded, model.worktreesLoaded = true, true
	asking := item{kind: "session", target: "%1", pane: "%1", cwd: "/src/api__worktrees/fix", title: "fix the cache", status: "question", agentSessionID: "s1", muxSessionName: "api", muxWindowIndex: "2"}
	idle := item{kind: "session", target: "%2", pane: "%2", cwd: "/src/web", title: "tidy the styles", status: "done", seen: true, agentSessionID: "s2", muxSessionName: "web", muxWindowIndex: "1"}
	working := item{kind: "session", target: "%3", pane: "%3", cwd: "/work/me", title: "notes", status: "working", agentSessionID: "s3", muxSessionName: "scratch", muxWindowIndex: "4"}
	model.allAgents = []item{asking, working, idle}
	model.agents = model.allAgents
	model.worktrees = []item{
		{kind: "worktree", target: "/src/api", cwd: "/src/api", repo: "/src/api", branch: "main", primary: true},
		{kind: "worktree", target: "/src/api__worktrees/fix", cwd: "/src/api__worktrees/fix", repo: "/src/api", branch: "fix"},
	}
	attachAgentsToWorktrees(model.worktrees, model.allAgents)
	model.threads = []item{
		{kind: "thread", target: "/sessions/a.jsonl", cwd: "/src/api__worktrees/fix", title: "find the race", agentSessionID: "aaaaaaaa-1"},
		{kind: "thread", target: "/sessions/live.jsonl", cwd: "/src/api__worktrees/fix", title: "fix the cache", agentSessionID: "s1", pane: "%1", thread: threadRecord{Tokens: 212060, Reply: "Which layout?"}},
		{kind: "thread", target: "/sessions/b.jsonl", cwd: "/elsewhere", title: "unrelated", agentSessionID: "bbbbbbbb-1"},
	}
	return model
}

// Folded rows are named by project root: the test projects api, web, and me.
const (
	foldAPI = treeGroupKind + ":/src/api"
	foldWeb = treeGroupKind + ":/src/web"
	foldMe  = treeGroupKind + ":/work/me"
)

func rowTargets(rows []item) string {
	targets := make([]string, len(rows))
	for index, row := range rows {
		targets[index] = row.target
	}
	return strings.Join(targets, " ")
}

func keyPress(key string) tea.KeyMsg {
	switch key {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "space":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "ctrl+l":
		return tea.KeyMsg{Type: tea.KeyCtrlL}
	case "ctrl+t":
		return tea.KeyMsg{Type: tea.KeyCtrlT}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
}

func TestTreeGroupsRowsByProjectAndFolds(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	model := treeModel()
	// The launch project leads; a worktree with an agent shows as the agent;
	// no header or past-session rows.
	if got := rowTargets(model.rows()); got != "/src/api %1 %3 %2" {
		t.Fatalf("tree rows = %q", got)
	}
	for index, want := range []string{"api", "api", "me", "web"} {
		if got := model.rows()[index].group; got != want {
			t.Fatalf("row %d group = %q, want %q", index, got, want)
		}
	}

	// ← folds the project into one row, most urgent member first, and saves it.
	model.index = 1
	updated, _ := model.Update(keyPress("left"))
	model = updated.(dashboardModel)
	if got := rowTargets(model.rows()); got != foldAPI+" %3 %2" || model.selectedTarget() != foldAPI {
		t.Fatalf("folded rows = %q, selected %q", got, model.selectedTarget())
	}
	if fold := model.rows()[0]; fold.kind != treeGroupKind || rowTargets(fold.agents) != "%1 /src/api" || fold.cwd != "/src/api" {
		t.Fatalf("folded project row = %#v", fold)
	}
	if folded := loadSettings().Folded; !slices.Equal(folded, []string{foldAPI}) {
		t.Fatalf("saved folds = %v", folded)
	}
	if model.rowActions() != actionsProject {
		t.Fatalf("folded row actions = %d", model.rowActions())
	}

	// → opens it and puts the cursor on the project's first row.
	updated, _ = model.Update(keyPress("right"))
	opened := updated.(dashboardModel)
	if got := rowTargets(opened.rows()); got != "/src/api %1 %3 %2" || opened.selectedTarget() != "/src/api" {
		t.Fatalf("→ rows = %q, selected %q", got, opened.selectedTarget())
	}
	if folded := loadSettings().Folded; len(folded) != 0 {
		t.Fatalf("saved folds after → = %v", folded)
	}

	// Enter on a folded project jumps to its most urgent agent.
	updated, command := model.Update(keyPress("enter"))
	if got := updated.(dashboardModel); command == nil || got.action != actionRunning {
		t.Fatalf("Enter on a folded project: action %d, command %v", got.action, command != nil)
	}
	// Without an agent, Enter opens the project instead.
	idle := treeModel()
	idle.allAgents, idle.agents = nil, nil
	attachAgentsToWorktrees(idle.worktrees, nil)
	idle.treeClosed = map[string]bool{foldAPI: true}
	updated, _ = idle.Update(keyPress("enter"))
	if got := updated.(dashboardModel); got.action != actionNone || rowTargets(got.rows()) != "/src/api /src/api__worktrees/fix" || got.selectedTarget() != "/src/api" {
		t.Fatalf("Enter on a project without agents: rows %q, action %d, cursor %q", rowTargets(got.rows()), got.action, got.selectedTarget())
	}
}

// Unfolding every project should leave the cursor in the project it was on.
func TestUnfoldAllKeepsCursorInItsProject(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	model := treeModel()
	model.index = 3 // %2, under web
	for range 2 {
		updated, _ := model.Update(keyPress("z"))
		model = updated.(dashboardModel)
	}
	if selected, _ := model.selected(); selected.group != "web" {
		t.Fatalf("after z z the cursor is on %q in project %q", selected.target, selected.group)
	}
}

func TestTreeLensFilterAndBoard(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	model := treeModel()
	model.index = 2
	updated, _ := model.Update(keyPress("f"))
	model = updated.(dashboardModel)
	if got := rowTargets(model.rows()); got != "%1" || model.selectedTarget() != "%1" {
		t.Fatalf("needs-you rows = %q, selected %q", got, model.selectedTarget())
	}
	if loadSettings().Filter != lensNeeds {
		t.Fatal("the filter was not saved")
	}
	// A folded project still shows a waiting agent under the filter.
	model.treeClosed = map[string]bool{foldAPI: true}
	if got := rowTargets(model.rows()); got != "%1" {
		t.Fatalf("filter hid a waiting agent of a folded project: %q", got)
	}
	model.treeLens, model.treeClosed, model.query = lensAll, nil, "notes"
	if got := rowTargets(model.rows()); got != "%3" {
		t.Fatalf("searched rows = %q", got)
	}

	// v b turns on the board: its rows are the agents in attention order.
	model.query = ""
	for _, key := range []string{"v", "b"} {
		updated, _ = model.Update(keyPress(key))
		model = updated.(dashboardModel)
	}
	if got := rowTargets(model.rows()); !model.treeBoard || got != "%1 %3 %2" || !loadSettings().Board {
		t.Fatalf("board rows = %q, saved %v", got, loadSettings().Board)
	}
	// → moves a column at a time: needs you, working, idle.
	model.index = 0
	for _, want := range []string{"%3", "%2", "%2"} {
		updated, _ = model.Update(keyPress("right"))
		model = updated.(dashboardModel)
		if got := model.selectedTarget(); got != want {
			t.Fatalf("board → selected %q, want %q", got, want)
		}
	}
	view := ansi.Strip(model.View())
	for _, want := range []string{"needs you 1", "working 1", "idle 1", " board ", "tidy the styles"} {
		if !strings.Contains(view, want) {
			t.Fatalf("board view lacks %q:\n%s", want, view)
		}
	}
	// Line 0 of the list is the column titles; line 1 is the first card.
	if index := model.treeRowAt(model.width-1, 1); index != 2 {
		t.Fatalf("click on the idle column = row %d, want 2", index)
	}
	if index := model.treeRowAt(0, 0); index != -1 {
		t.Fatalf("click on the column titles = row %d", index)
	}
}

func TestTreeRowActionSets(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-test,1,0")
	model := treeModel()
	entriesAt := func(index int) (direct, menu string) {
		model.index = index
		var directKeys, menuKeys []string
		seen := map[string]bool{}
		for _, entry := range model.actionMenuEntries() {
			if seen[entry.key] {
				t.Fatalf("row %d binds %q twice", index, entry.key)
			}
			seen[entry.key] = true
			if entry.menuOnly {
				menuKeys = append(menuKeys, entry.key)
			} else {
				directKeys = append(directKeys, entry.key)
			}
		}
		return strings.Join(directKeys, " "), strings.Join(menuKeys, " ")
	}
	// The primary worktree cannot be removed, rebased, or merged.
	if direct, menu := entriesAt(0); model.rowActions() != actionsWorktree || direct != "enter n d c a v :" || menu != "h s" {
		t.Fatalf("worktree row keys = %q / %q", direct, menu)
	}
	// An agent in a worktree also stands for it: shell, sync, rebase, merge.
	if direct, menu := entriesAt(1); model.rowActions() != actionsAgent || direct != "enter n i y x d c a v :" || menu != "o h s r m" {
		t.Fatalf("hosted agent row keys = %q / %q", direct, menu)
	}
	// An agent outside the listed worktrees has no worktree to act on.
	if direct, menu := entriesAt(2); direct != "enter n i y x d c a v :" || menu != "h" {
		t.Fatalf("agent row keys = %q / %q", direct, menu)
	}
	model.treeClosed = map[string]bool{foldAPI: true}
	if direct, menu := entriesAt(0); model.rowActions() != actionsProject || direct != "enter n c a v :" || menu != "" {
		t.Fatalf("project row keys = %q / %q", direct, menu)
	}

	// A new worktree or agent from a row of another repository targets it.
	other := newAgentTestRepo(t)
	scratch := t.TempDir()
	model = treeModel()
	model.allAgents = append(model.allAgents,
		item{kind: "session", target: "%9", pane: "%9", cwd: other, status: "working"},
		item{kind: "session", target: "%8", pane: "%8", cwd: scratch, status: "working"})
	model.agents = model.allAgents
	pick := func(target string) {
		model.index = slices.IndexFunc(model.rows(), func(row item) bool { return row.target == target })
	}
	pick("%9")
	if got, err := model.actionRepo(); got != other || err != nil {
		t.Fatalf("other project repo = %q, %v; want %q", got, err, other)
	}
	// A folder outside Git is an error too, never the launch repository.
	pick("%8")
	if got, err := model.actionRepo(); err == nil || got != "" || !strings.Contains(err.Error(), "not in a Git repository") {
		t.Fatalf("folder outside Git repo = %q, %v; want an error", got, err)
	}
	// A gone folder is an error, never a quiet switch to the launch repository.
	pick("%2")
	if got, err := model.actionRepo(); err == nil || got != "" {
		t.Fatalf("missing folder repo = %q, %v; want an error", got, err)
	}
}

func TestTreeDirectKeysSkipMenuOnlyActions(t *testing.T) {
	model := treeModel()
	model.index = 1 // %1, hosted in the fix worktree
	press := func(model dashboardModel, keys ...string) dashboardModel {
		t.Helper()
		for _, key := range keys {
			updated, _ := model.Update(keyPress(key))
			model = updated.(dashboardModel)
		}
		return model
	}
	// x closes the agent, after a confirmation.
	if got := press(model, "x"); got.action != actionRemoveAgent || got.actionTarget.target != "%1" {
		t.Fatalf("x on an agent row: action %d target %q", got.action, got.actionTarget.target)
	}
	// r and m are menu-only: alone they do nothing, in the Space card they
	// rebase or merge the worktree the agent runs in, after a confirmation.
	for _, key := range []string{"r", "m", "o", "s", "h"} {
		if got := press(model, key); got.action != actionNone || got.actionMenu || got.tab != tabTree {
			t.Fatalf("%s alone acted: action %d, menu %v, tab %d", key, got.action, got.actionMenu, got.tab)
		}
	}
	card := press(model, "space")
	if !card.actionMenu || card.menu != menuKindActions {
		t.Fatal("Space did not open the actions card")
	}
	for key, want := range map[string]dashboardAction{"r": actionRebaseWorktree, "m": actionMergeWorktree} {
		got := press(card, key)
		if got.actionMenu || got.action != want || got.actionTarget.kind != "worktree" || got.actionTarget.branch != "fix" {
			t.Fatalf("Space %s: action %d target %#v", key, got.action, got.actionTarget)
		}
		if footer := ansi.Strip(got.renderFooter(got.width)); !strings.Contains(footer, "esc cancel") {
			t.Fatalf("Space %s footer = %q", key, footer)
		}
	}
	// Esc closes the card without acting.
	if got := press(card, "esc"); got.actionMenu || got.action != actionNone {
		t.Fatal("Esc did not close the actions card")
	}
	// h in the card opens History searching the row's project.
	if got := press(card, "h"); got.tab != tabThreads || got.query != "@api " || got.threadFilter != threadFilterAll {
		t.Fatalf("Space h: tab %d, query %q", got.tab, got.query)
	}
	// A digit with no numbered agent does nothing.
	updated, command := model.Update(keyPress("1"))
	if got := updated.(dashboardModel); command != nil || got.action != actionNone {
		t.Fatal("a digit acted without a numbered agent")
	}
}

func TestCommandPaletteRunsActionsByName(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	model := treeModel()
	model.index = 2
	updated, _ := model.Update(keyPress(":"))
	model = updated.(dashboardModel)
	if model.action != actionPalette {
		t.Fatalf(": opened action %d", model.action)
	}
	if view := ansi.Strip(model.View()); !strings.Contains(view, "command") || !strings.Contains(view, "type to find an action") {
		t.Fatalf("palette view:\n%s", view)
	}
	for _, letter := range "board" {
		updated, _ = model.Update(keyPress(string(letter)))
		model = updated.(dashboardModel)
	}
	if matches := model.paletteMatches(); len(matches) == 0 || matches[0].action != menuBoard {
		t.Fatalf("palette matches for board = %#v", matches)
	}
	updated, _ = model.Update(keyPress("enter"))
	model = updated.(dashboardModel)
	if model.action != actionNone || !model.treeBoard || !loadSettings().Board {
		t.Fatalf("palette Enter: action %d, board %v", model.action, model.treeBoard)
	}
	// Esc closes the palette without running anything.
	updated, _ = model.Update(keyPress(":"))
	updated, _ = updated.(dashboardModel).Update(keyPress("esc"))
	if got := updated.(dashboardModel); got.action != actionNone || got.treeBoard != model.treeBoard {
		t.Fatal("Esc ran a palette action")
	}
	// A menu-only action shows its Space prefix; one with no match says so.
	model = treeModel()
	model.index = 1
	model.action = actionPalette
	model.actionTextInput.SetValue("rebase")
	if view := ansi.Strip(model.View()); !strings.Contains(view, "rebase onto default") || !strings.Contains(view, "␣ r") {
		t.Fatalf("palette menu-only key:\n%s", view)
	}
	model.actionTextInput.SetValue("zzzzqq")
	if view := ansi.Strip(model.View()); !strings.Contains(view, "No action matches.") {
		t.Fatalf("palette without matches:\n%s", view)
	}
}

func TestViewMenuTogglesPersist(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	defer func() { glyphMode = glyphsUnicode }()
	model := treeModel()
	press := func(keys ...string) {
		t.Helper()
		for _, key := range keys {
			updated, _ := model.Update(keyPress(key))
			model = updated.(dashboardModel)
		}
	}
	press("v")
	if !model.actionMenu || model.menu != menuKindView || !strings.Contains(ansi.Strip(model.View()), "d comfortable") {
		t.Fatalf("v card:\n%s", ansi.Strip(model.View()))
	}
	press("d")
	if model.actionMenu || !model.treeComfy || !loadSettings().Comfortable {
		t.Fatal("v d did not turn on and save comfortable rows")
	}
	press("v", "b")
	if !model.treeBoard || !loadSettings().Board || !loadSettings().Comfortable {
		t.Fatalf("v b settings = %#v", loadSettings())
	}
	press("v", "b")
	if model.treeBoard || loadSettings().Board {
		t.Fatal("v b did not turn the board off")
	}
	// The next launch restores the saved view.
	restored := newDashboardForLaunch("/src/api", "")
	if !restored.treeComfy || restored.treeBoard {
		t.Fatalf("restored view: comfortable %v board %v", restored.treeComfy, restored.treeBoard)
	}
	// v g cycles the glyphs and saves the choice to the config.
	press("v", "g")
	if config, err := loadConfig(); err != nil || glyphMode != glyphsNerd || config.glyphs != glyphsNerd {
		t.Fatalf("v g: glyphs %q, config %v, %v", glyphMode.label(), config.glyphs.label(), err)
	}
	// v p unpins the preview, as Ctrl+t does.
	press("v", "p")
	if model.previewPinned() {
		t.Fatal("v p did not hide the preview")
	}
}

func TestTreeRendersEveryModeAtEveryWidth(t *testing.T) {
	for _, plain := range []string{"", "1"} {
		t.Setenv("JUMPMUX_PLAIN", plain)
		for _, width := range []int{40, 59, 80, 120, 170} {
			for mode := 0; mode < 4; mode++ {
				model := treeModel()
				model.width, model.treeComfy, model.treeBoard = width, mode == 1, mode == 2
				if mode == 3 {
					model.treeClosed = map[string]bool{foldAPI: true}
				}
				for index := range model.rows() {
					model.index = index
					for _, line := range strings.Split(model.View(), "\n") {
						if got := ansi.StringWidth(line); got > width {
							t.Fatalf("width %d mode %d row %d: line is %d wide: %q", width, mode, index, got, ansi.Strip(line))
						}
					}
				}
			}
		}
	}
	t.Setenv("JUMPMUX_PLAIN", "1")
	model := treeModel()
	model.treeComfy = true
	view := ansi.Strip(model.View())
	// Plain mode marks states with text; the detail line reads the session file record.
	for _, want := range []string{"jumpmux  Tree  Sessions  History", "? 1", "- api", "Which layout? · ctx 212k", "no agent", " all ", "␣ actions"} {
		if !strings.Contains(view, want) {
			t.Fatalf("plain tree lacks %q:\n%s", want, view)
		}
	}
	model.treeClosed = map[string]bool{foldAPI: true}
	if view := ansi.Strip(model.View()); !strings.Contains(view, "+ 2 items") {
		t.Fatalf("plain folded project:\n%s", view)
	}
	model.treeClosed = nil
	model.treeLens, model.allAgents, model.agents = lensNeeds, nil, nil
	attachAgentsToWorktrees(model.worktrees, nil)
	if view := ansi.Strip(model.View()); !strings.Contains(view, "No agent waits for you. f changes the filter, Esc clears it.") {
		t.Fatalf("empty filter state:\n%s", view)
	}
	// A comfortable agent row is two lines tall, so a click on its second line selects it.
	model = treeModel()
	model.treeComfy = true
	if got := []int{model.treeRowAt(0, 0), model.treeRowAt(0, 1), model.treeRowAt(0, 2), model.treeRowAt(0, 3)}; !slices.Equal(got, []int{0, 1, 1, 2}) {
		t.Fatalf("clicks on two-line rows = %v", got)
	}
}

func TestAttentionWalksBackwardAndCounts(t *testing.T) {
	t.Setenv("JUMPMUX_PLAIN", "1")
	question := item{target: "%1", status: "question"}
	unseen := item{target: "%2", status: "done"}
	working := item{target: "%3", status: "working"}
	seen := item{target: "%4", status: "done", seen: true}
	agents := []item{question, unseen, working, seen}
	if previous, ok := attentionAgent(agents, -1); !ok || previous.target != "%2" {
		t.Fatalf("prev from outside the waiting agents = %#v, %v", previous, ok)
	}
	agents[0].current = true
	if previous, ok := attentionAgent(agents, -1); !ok || previous.target != "%2" {
		t.Fatalf("prev did not wrap: %#v, %v", previous, ok)
	}
	agents[0].current, agents[1].current = false, true
	if previous, ok := attentionAgent(agents, -1); !ok || previous.target != "%1" {
		t.Fatalf("prev = %#v, %v", previous, ok)
	}
	if got := agentCountsText(agents); got != "?1 *1 W1" {
		t.Fatalf("counts = %q", got)
	}
	if got := agentCountsText([]item{seen}); got != "" {
		t.Fatalf("idle agents were counted: %q", got)
	}
}

func TestDiffLineRefAndReviewPrompt(t *testing.T) {
	lines := strings.Split(`diff --git a/cli.go b/cli.go
index 2cfdfdc..3278308 100644
--- a/cli.go
+++ b/cli.go
@@ -42,4 +42,5 @@ func contextCommand
`+" \tcase \"session\":"+`
-	old()
+	new()
+	more()
`+" \tcase \"history\":"+`
\ No newline at end of file
diff --git a/gone.go b/gone.go
--- a/gone.go
+++ /dev/null
@@ -1,2 +0,0 @@
-package gone
--- not a header
Untracked files:
? notes.txt`, "\n")
	for index, want := range map[int]string{
		0: "", 3: "", 4: "", 5: "cli.go:42", 6: "cli.go:43 removed", 7: "cli.go:43", 8: "cli.go:44", 9: "cli.go:45",
		15: "gone.go:1 removed", 16: "gone.go:2 removed", 17: "", 18: "", 99: "", -1: "",
	} {
		file, line, removed, ok := diffLineRef(lines, index)
		got := ""
		if ok {
			got = file + ":" + strings.TrimSpace(strconv.Itoa(line)+" "+map[bool]string{true: "removed"}[removed])
		}
		if got != want {
			t.Errorf("line %d (%q) = %q, want %q", index, lines[max(0, min(index, len(lines)-1))], got, want)
		}
	}
	prompt := reviewPrompt([]reviewComment{{file: "cli.go", line: 43, text: "keep\nthe old call"}, {file: "gone.go", line: 1, removed: true, text: "why?"}})
	if strings.Contains(prompt, "\n") || !strings.Contains(prompt, "(1) cli.go:43: keep the old call (2) gone.go:1 (removed line): why?") {
		t.Fatalf("review prompt = %q", prompt)
	}
}

func TestReviewCommentsAreChosenSavedAndKeptPerRow(t *testing.T) {
	model := treeModel()
	model.index = 1
	updated, _ := model.Update(keyPress("d"))
	model = updated.(dashboardModel)
	updated, _ = model.Update(diffMsg{request: model.diffRequest, target: "%1", title: "WIP", lines: []string{"diff --git a/a.go b/a.go", "--- a/a.go", "+++ b/a.go", "@@ -1,1 +1,2 @@", " package a", "+var x = 1"}})
	model = updated.(dashboardModel)
	press := func(msg tea.KeyMsg) {
		t.Helper()
		updated, _ := model.Update(msg)
		model = updated.(dashboardModel)
	}
	// C without comments says what to do and sends nothing.
	press(keyPress("C"))
	if model.err == nil || model.action != actionNone {
		t.Fatalf("C without comments: err %v action %d", model.err, model.action)
	}
	press(keyPress("c"))
	// Enter on a header does nothing; the footer says there is no file line.
	press(keyPress("enter"))
	if model.action != actionNone || !strings.Contains(ansi.Strip(model.View()), "no file line here") {
		t.Fatalf("a header line took a comment:\n%s", ansi.Strip(model.View()))
	}
	press(keyPress("G"))
	if view := ansi.Strip(model.View()); !strings.Contains(view, "> +var x = 1") || !strings.Contains(view, "a.go:2") {
		t.Fatalf("the chosen line is not marked:\n%s", view)
	}
	press(keyPress("enter"))
	for _, letter := range "why" {
		press(keyPress(string(letter)))
	}
	press(keyPress("enter"))
	if len(model.reviewComments) != 1 || model.reviewComments[0] != (reviewComment{file: "a.go", line: 2, text: "why"}) || model.reviewPick || model.action != actionNone {
		t.Fatalf("saved comments = %#v, pick %v, action %d", model.reviewComments, model.reviewPick, model.action)
	}
	if view := ansi.Strip(model.View()); !strings.Contains(view, "· 1 comment ") || !strings.Contains(view, "C send 1") && !strings.Contains(view, "Comment 1 saved") {
		t.Fatalf("diff view does not show the saved comment:\n%s", view)
	}
	// The comments survive closing the diff and opening it on the same row, and
	// go when another row's diff opens. A sent review clears them.
	press(keyPress("esc"))
	press(keyPress("d"))
	if len(model.reviewComments) != 1 {
		t.Fatal("reopening the diff dropped the comments")
	}
	updated, _ = model.Update(worktreeActionMsg{action: actionReviewComment})
	if len(updated.(dashboardModel).reviewComments) != 0 {
		t.Fatal("a sent review kept its comments")
	}
	press(keyPress("esc"))
	model.index = 0
	press(keyPress("d"))
	if len(model.reviewComments) != 0 || model.reviewTarget != "/src/api" {
		t.Fatalf("another row's diff kept the comments: %#v", model.reviewComments)
	}
	// A worktree without an agent has nobody to send the review to.
	if _, ok := reviewAgent(model.rows()[0]); ok {
		t.Fatal("a worktree without an agent got a review target")
	}
}

func TestQuickPromptAndCopyMenu(t *testing.T) {
	model := treeModel()
	model.index = 1 // the agent with an open question
	updated, _ := model.Update(keyPress("i"))
	if got := updated.(dashboardModel); got.action != actionNone || got.err != errAgentAsking {
		t.Fatalf("a question took a message: action %d err %v", got.action, got.err)
	}
	model.index = 2
	updated, _ = model.Update(keyPress("i"))
	model = updated.(dashboardModel)
	if model.action != actionQuickPrompt || model.actionTarget.target != "%3" {
		t.Fatalf("i: action %d target %q", model.action, model.actionTarget.target)
	}
	// Letters are text here, not commands; an empty message is not sent.
	updated, command := model.Update(keyPress("enter"))
	if command != nil || updated.(dashboardModel).action != actionQuickPrompt {
		t.Fatal("an empty message was sent")
	}
	updated, _ = model.Update(keyPress("q"))
	model = updated.(dashboardModel)
	if footer := ansi.Strip(model.renderFooter(model.width)); model.actionTextInput.Value() != "q" || !strings.Contains(footer, " reply ") || !strings.Contains(footer, "scratch:4") || !strings.Contains(footer, "↵ send") {
		t.Fatalf("message prompt footer = %q", footer)
	}
	updated, _ = model.Update(keyPress("esc"))
	model = updated.(dashboardModel)
	if model.action != actionNone || model.actionTextInput.Value() != "" {
		t.Fatal("Esc did not cancel the message")
	}

	updated, _ = model.Update(keyPress("y"))
	model = updated.(dashboardModel)
	if view := ansi.Strip(model.View()); model.action != actionCopy || !strings.Contains(view, "y last reply") || !strings.Contains(view, "b branch") {
		t.Fatalf("copy menu:\n%s", view)
	}
	// Any other key closes the menu and copies nothing.
	updated, command = model.Update(keyPress("x"))
	if got := updated.(dashboardModel); got.action != actionNone {
		t.Fatalf("x in the copy menu: action %d, command %v", got.action, command != nil)
	}
	if err := sendAgentPrompt(item{pane: "%1"}, " \n "); err == nil {
		t.Fatal("an empty message reached tmux")
	}
	if err := copyToTmux(" "); err == nil {
		t.Fatal("an empty value was copied")
	}
}

func TestPreviewToggleIsSaved(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path, err := configPath()
	if err != nil {
		t.Fatal(err)
	}
	write := func(content string) {
		t.Helper()
		if err := atomicWrite(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	press := func(model dashboardModel) dashboardModel {
		updated, _ := model.Update(keyPress("ctrl+t"))
		return updated.(dashboardModel)
	}

	// Plain v opens the view card; it no longer toggles the preview.
	write("theme = \"default\"\n")
	if updated, _ := treeModel().Update(keyPress("v")); !updated.(dashboardModel).previewShown() || read() != "theme = \"default\"\n" {
		t.Fatal("v toggled the preview")
	}
	// Ctrl+t hides the Tree preview and writes it under the existing table, leaving the rest alone.
	write("theme = \"default\"\n[preview]\nagents = true # old\nsessions = false\n[sessions]\nexclude = []\n")
	model := press(treeModel())
	if want := "theme = \"default\"\n[preview]\ntree = false\nagents = true # old\nsessions = false\n[sessions]\nexclude = []\n"; model.err != nil || model.previewShown() || read() != want {
		t.Fatalf("hide: err %v, shown %v, config:\n%s", model.err, model.previewShown(), read())
	}
	// The next launch reads the saved choice; Ctrl+t again shows it and rewrites the same line.
	if config, err := loadConfig(); err != nil || config.preview[tabTree] || config.preview[tabSessions] {
		t.Fatalf("saved config = %v, %v", config.preview, err)
	}
	model = press(model)
	if model.err != nil || !model.previewShown() || !strings.Contains(read(), "[preview]\ntree = true\nagents") || strings.Count(read(), "tree =") != 1 {
		t.Fatalf("show: err %v, config:\n%s", model.err, read())
	}
	// A file without the table gets one at its end.
	write("theme = \"default\"\n")
	if model = press(treeModel()); model.err != nil || read() != "theme = \"default\"\n\n[preview]\ntree = false\n" {
		t.Fatalf("new table: err %v, config:\n%s", model.err, read())
	}
	// An inline table cannot take the line: the toggle still works and the file stays.
	write("preview = { sessions = false }\n")
	if model = press(treeModel()); model.err == nil || model.previewShown() || read() != "preview = { sessions = false }\n" {
		t.Fatalf("inline table: err %v, shown %v, config:\n%s", model.err, model.previewShown(), read())
	}
	// A tab without a [preview] key saves nothing.
	if err := savePreviewEnabled(tabCount, false); err != nil || read() != "preview = { sessions = false }\n" {
		t.Fatalf("tab without a key: %v", err)
	}
}

func TestTreeFilterCycleFoldAllAndBoardKeys(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	model := treeModel()
	// %2 finished and was seen two days ago; a fourth agent was seen an hour ago.
	model.allAgents[2].updated = model.now.Add(-48 * time.Hour)
	model.allAgents = append(model.allAgents, item{kind: "session", target: "%4", pane: "%4", cwd: "/src/web", title: "lint", status: "done", seen: true, updated: model.now.Add(-time.Hour), muxSessionName: "web", muxWindowIndex: "2"})
	model.agents = model.allAgents
	press := func(key string) {
		t.Helper()
		updated, command := model.Update(keyPress(key))
		if command != nil {
			if _, quit := command().(tea.QuitMsg); quit {
				t.Fatalf("%s quit the dashboard", key)
			}
		}
		model = updated.(dashboardModel)
	}

	// f cycles: agents that need you, then also the working ones, then every
	// agent, then every row again.
	for _, want := range []string{"%1", "%1 %3", "%1 %3 %2 %4", "/src/api %1 %3 %2 %4"} {
		press("f")
		if got := rowTargets(model.rows()); got != want {
			t.Fatalf("filter %q rows = %q, want %q", model.treeLens.label(), got, want)
		}
	}
	// Esc drops a filter instead of quitting, and the status bar names the filter.
	press("f")
	press("f")
	model.notice = "" // the filter notice covers the hints for a moment
	if footer := ansi.Strip(model.renderFooter(model.width)); !strings.Contains(footer, " active ") {
		t.Fatalf("filter is not named: %q", footer)
	}
	press("esc")
	if model.treeLens != lensAll || loadSettings().Filter != lensAll {
		t.Fatalf("Esc kept the filter %q", model.treeLens.label())
	}

	// z closes every project and puts the cursor on the project of the row it
	// was on; z again opens them all.
	model.index = 3 // %2, under web
	press("z")
	if got := rowTargets(model.rows()); got != foldAPI+" "+foldMe+" "+foldWeb || model.selectedTarget() != foldWeb {
		t.Fatalf("z rows = %q, selected %q", got, model.selectedTarget())
	}
	press("z")
	if got := rowTargets(model.rows()); got != "/src/api %1 %3 %2 %4" {
		t.Fatalf("second z rows = %q", got)
	}
	// With one project already closed, z closes the rest.
	model.treeClosed = map[string]bool{foldMe: true}
	press("z")
	if got := rowTargets(model.rows()); got != foldAPI+" "+foldMe+" "+foldWeb {
		t.Fatalf("z with one closed project = %q", got)
	}
	if folded := loadSettings().Folded; !slices.Equal(folded, []string{foldAPI, foldWeb, foldMe}) {
		t.Fatalf("saved folds = %v", folded)
	}

	// Board rows are %1 | %3 | %2 %4. j and k stay in a column; h and l
	// change column and stop at the edges. Ctrl+l is not bound.
	press("v")
	press("b")
	model.index = 0
	for _, step := range []struct{ key, want string }{
		{"j", "%1"}, {"ctrl+l", "%1"}, {"l", "%3"}, {"j", "%3"}, {"l", "%2"}, {"j", "%4"}, {"j", "%4"}, {"l", "%4"},
		{"h", "%3"}, {"h", "%1"}, {"h", "%1"}, {"k", "%1"},
	} {
		press(step.key)
		if got := model.selectedTarget(); got != step.want {
			t.Fatalf("board %s selected %q, want %q", step.key, got, step.want)
		}
	}
	// An empty column is skipped.
	model.allAgents = slices.DeleteFunc(model.allAgents, func(agent item) bool { return agent.target == "%3" })
	model.agents = model.allAgents
	model.index = 0
	if press("l"); model.selectedTarget() != "%2" {
		t.Fatalf("l over an empty column selected %q", model.selectedTarget())
	}
}

func TestThreadRecordKeepsContextSize(t *testing.T) {
	var record threadRecord
	record.apply([]byte(`{"type":"message","message":{"role":"assistant","content":[{"type":"toolCall","name":"x","arguments":{"totalTokens":7}}],"usage":{"input":2,"totalTokens":212060,"cost":{"total":0.1}}}}`))
	if record.Tokens != 212060 || record.Messages != 1 {
		t.Fatalf("record = %#v", record)
	}
	// A reply without usage keeps the last known size.
	record.apply([]byte(`{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`))
	if record.Tokens != 212060 || record.Reply != "done" {
		t.Fatalf("record after a reply without usage = %#v", record)
	}
	for tokens, want := range map[int]string{0: "", 812: "812", 1499: "1k", 212060: "212k"} {
		if got := contextText(item{thread: threadRecord{Tokens: tokens}}); got != want {
			t.Errorf("contextText(%d) = %q, want %q", tokens, got, want)
		}
	}
	for tokens, want := range map[int]string{200_000: "200k", 1_000_000: "1M", 1_050_000: "1.1M"} {
		if got := compactTokens(tokens); got != want {
			t.Errorf("compactTokens(%d) = %q, want %q", tokens, got, want)
		}
	}
}

func TestTreeReplacesAgentsAndWorktreesTabs(t *testing.T) {
	t.Setenv("TMUX", "/tmp/tmux-test,1,0")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	model := treeModel()
	model.launchSessionID = "$1"
	for index := range model.allAgents {
		model.allAgents[index].muxSessionID = map[string]string{"%1": "$1"}[model.allAgents[index].target]
	}
	model.applyAgentScope()
	attachAgentsToWorktrees(model.worktrees, model.allAgents)

	// The bar holds Tree, Sessions, and History; Tab never lands on a replaced tab.
	if header := ansi.Strip(model.renderHeader(model.width)); !strings.Contains(header, " jumpmux  Tree  Sessions  History") || strings.Contains(header, "Agents") || strings.Contains(header, "Worktrees") {
		t.Fatalf("header = %q", header)
	}
	for name, want := range map[string]int{"agents": tabTree, "worktrees": tabTree, "tree": tabTree, "sessions": tabSessions, "history": tabThreads} {
		if got, err := dashboardTab(name); err != nil || got != want {
			t.Errorf("dashboardTab(%q) = %d, %v", name, got, err)
		}
	}
	if _, err := dashboardTab("board"); err == nil || !strings.Contains(err.Error(), "want tree, sessions, or history") {
		t.Errorf("dashboardTab(board) error = %v", err)
	}
	seen := []int{}
	walk := model
	for range 3 {
		updated, _ := walk.Update(tea.KeyMsg{Type: tea.KeyTab})
		walk = updated.(dashboardModel)
		seen = append(seen, walk.tab)
	}
	if !slices.Equal(seen, []int{tabSessions, tabThreads, tabTree}) {
		t.Fatalf("Tab visited %v", seen)
	}

	// Each agent keeps its digit, worktrees get none; pressing it opens that agent.
	for index, want := range []int{0, 1, 2, 3} {
		if got := model.jumpNumber(model.rows()[index], index); got != want {
			t.Fatalf("row %s number = %d, want %d", model.rows()[index].target, got, want)
		}
	}
	for _, line := range strings.Split(ansi.Strip(model.View()), "\n") {
		if strings.Contains(line, "notes") && !strings.HasPrefix(line, "  2 ") {
			t.Fatalf("the notes row lacks its number: %q", line)
		}
	}
	updated, command := model.Update(keyPress("2"))
	if got := updated.(dashboardModel); command == nil || got.selectedTarget() != "%3" || got.action != actionRunning {
		t.Fatalf("2 selected %q, action %d", got.selectedTarget(), got.action)
	}

	// v s narrows the agents to this tmux session; worktrees stay.
	press := func(model dashboardModel, keys ...string) (dashboardModel, tea.Cmd) {
		var command tea.Cmd
		for _, key := range keys {
			var updated tea.Model
			updated, command = model.Update(keyPress(key))
			model = updated.(dashboardModel)
		}
		return model, command
	}
	scoped, _ := press(model, "v", "s")
	if got := rowTargets(scoped.rows()); scoped.scope != scopeSession || got != "/src/api %1" {
		t.Fatalf("session scope rows = %q", got)
	}
	if config, err := loadConfig(); err != nil || config.defaultScope != scopeSession {
		t.Fatalf("saved scope = %v, %v", config.defaultScope, err)
	}
	if header := ansi.Strip(scoped.renderHeader(scoped.width)); !strings.Contains(header, "this session") {
		t.Fatalf("scoped header = %q", header)
	}
	// v r adds the worktrees of other repositories and leaves the agent scope alone.
	generation := model.worktreeGeneration
	allRepos, command := press(model, "v", "r")
	if command == nil || !allRepos.worktreeScopeAll || allRepos.worktreeGeneration == generation || allRepos.scope != model.scope {
		t.Fatalf("v r: all repos %v, scope %v", allRepos.worktreeScopeAll, allRepos.scope)
	}
	// A stale result for the old scope is ignored.
	updated, _ = allRepos.Update(worktreeDataMsg{stage: worktreeListStage, generation: generation, worktrees: nil})
	if got := updated.(dashboardModel); len(got.worktrees) != 2 {
		t.Fatalf("a stale worktree list replaced the rows: %d", len(got.worktrees))
	}
}

func TestModelWindowReadsPiModelsStore(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	// The catalog is read once per run; start over and leave it unread for others.
	modelWindows.Once, modelWindows.byModel = sync.Once{}, nil
	t.Cleanup(func() { modelWindows.Once, modelWindows.byModel = sync.Once{}, nil })
	store := `{"anthropic":{"models":[{"id":"claude-x","contextWindow":200000},{"id":"claude-y","contextWindow":400000}]},"proxy":{"models":[{"id":"claude-x","contextWindow":1000000},{"id":"claude-y","contextWindow":400000},{"id":"none"}]}}`
	if err := os.WriteFile(filepath.Join(dir, "models-store.json"), []byte(store), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		provider, id string
		want         int
	}{{"anthropic", "claude-x", 200000}, {"proxy", "claude-x", 1000000}, {"other", "none", 0}, {"other", "missing", 0}} {
		if got := modelWindow(test.provider, test.id); got != test.want {
			t.Errorf("modelWindow(%q, %q) = %d, want %d", test.provider, test.id, got, test.want)
		}
	}
	// An unknown provider falls back to the ID only when every provider agrees,
	// so the answer never depends on map order.
	if got := modelWindow("other", "claude-y"); got != 400000 {
		t.Errorf("agreed fallback window = %d", got)
	}
	if got := modelWindow("other", "claude-x"); got != 0 {
		t.Errorf("ambiguous fallback window = %d, want 0", got)
	}
}

func TestAttachSubagentsUsesDeepestWorktree(t *testing.T) {
	items := []item{{kind: "worktree", cwd: "/src/api"}, {kind: "worktree", cwd: "/src/api/nested"}, {kind: "worktree", cwd: "/src/apix"}}
	attachSubagents(items, []subagent{
		{agent: "deep", cwd: "/src/api/nested/pkg"},
		{agent: "sibling", cwd: "/src/apix"},
		{agent: "root", cwd: "/src/api"},
		{agent: "prefix", cwd: "/src/apixyz"},
		{agent: "outside", cwd: "/elsewhere"},
	})
	got := make([]string, len(items))
	for index, worktree := range items {
		for _, child := range worktree.subagents {
			got[index] += child.agent
		}
	}
	if strings.Join(got, " ") != "root deep sibling" {
		t.Fatalf("subagents by worktree = %q", got)
	}
	attachSubagents(items, nil)
	if len(items[0].subagents)+len(items[1].subagents)+len(items[2].subagents) != 0 {
		t.Fatal("ended subagents stayed on their worktrees")
	}
}

func TestSubagentsAnnotateWorktreeRowsOnly(t *testing.T) {
	model := treeModel()
	started := time.Now().Add(-12 * time.Minute)
	reviewer := subagent{agent: "reviewer", cwd: "/src/api/internal", started: started}
	worker := subagent{agent: "worker", cwd: "/src/api", started: started}
	// A subagent where an agent runs leaves the agent's row as it is.
	scout := subagent{agent: "scout", cwd: "/src/api__worktrees/fix", started: started}
	load := func(subagents ...subagent) []item {
		updated, _ := model.Update(dashboardDataMsg(dashboardData{agents: model.allAgents, subagents: subagents}))
		model = updated.(dashboardModel)
		return model.rows()
	}
	line := func(rows []item, target string) string {
		at := slices.IndexFunc(rows, func(row item) bool { return row.target == target })
		return ansi.Strip(treeLine(model, rows[at], at, 120))
	}

	rows := load(reviewer, scout)
	if row := line(rows, "/src/api"); !strings.Contains(row, "subagent reviewer") || strings.Contains(row, "no agent") {
		t.Fatalf("worktree row with a subagent = %q", row)
	}
	if row := line(rows, "%1"); strings.Contains(row, "subagent") || !strings.Contains(row, "fix the cache") {
		t.Fatalf("agent row changed: %q", row)
	}
	if rowTargets(rows) != "/src/api %1 %3 %2" {
		t.Fatalf("subagents changed the rows: %q", rowTargets(rows))
	}
	preview := ansi.Strip(strings.Join(worktreePreview(rows[0], 1).lines, "\n"))
	if !strings.Contains(preview, "Subagents  reviewer · 12m") {
		t.Fatalf("worktree preview lacks its subagent:\n%s", preview)
	}

	// A worktree listed after the subagents load gets its subagent too.
	load(subagent{agent: "planner", cwd: "/src/api__worktrees/new"})
	listed := append(slices.Clone(model.worktrees), item{kind: "worktree", target: "/src/api__worktrees/new", cwd: "/src/api__worktrees/new", repo: "/src/api", branch: "new"})
	updated, _ := model.Update(worktreeDataMsg{stage: worktreeListStage, generation: model.worktreeGeneration, worktrees: listed})
	model = updated.(dashboardModel)
	if row := line(model.rows(), "/src/api__worktrees/new"); !strings.Contains(row, "subagent planner") {
		t.Fatalf("newly listed worktree row = %q", row)
	}

	rows = load(reviewer, worker)
	if row := line(rows, "/src/api"); !strings.Contains(row, "2 subagents: reviewer, worker") {
		t.Fatalf("worktree row with two subagents = %q", row)
	}
	model.treeClosed = map[string]bool{foldAPI: true}
	if fold := ansi.Strip(strings.Join(model.treePreview(model.rows()[0], 80), "\n")); !strings.Contains(fold, "main · 2 subagents: reviewer, worker") {
		t.Fatalf("folded project preview = %q", fold)
	}
	model.treeClosed = nil

	// The no-agent filter, a cleanup view, leaves out a worktree in use.
	model.treeLens = lensNoAgent
	if got := rowTargets(model.rows()); got != "/src/api__worktrees/new" {
		t.Fatalf("no-agent rows with a subagent = %q", got)
	}
	if got := rowTargets(load()); got != "/src/api /src/api__worktrees/new" {
		t.Fatalf("no-agent rows after the subagent ended = %q", got)
	}
	if row := line(model.rows(), "/src/api"); !strings.Contains(row, "no agent") {
		t.Fatalf("worktree row after the subagent ended = %q", row)
	}
}

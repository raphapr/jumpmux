package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func press(t *testing.T, model dashboardModel, keys ...string) dashboardModel {
	t.Helper()
	for _, key := range keys {
		updated, _ := model.Update(keyPress(key))
		model = updated.(dashboardModel)
	}
	return model
}

// After the v card closes, its letters act on the row again.
func TestClosedViewCardLeavesRowKeys(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	model := treeModel()
	model.restoreSelection("%1")
	model = press(t, model, "v", "esc", "d")
	if model.treeComfy || !model.diff {
		t.Fatalf("d after a closed v card: comfortable %v, diff %v", model.treeComfy, model.diff)
	}
}

func TestSpaceOnEmptyHistoryOpensNothing(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab, model.threadsLoaded = 100, 24, tabThreads, true
	model = press(t, model, "space")
	if model.actionMenu {
		t.Fatal("an empty History row opened the actions card")
	}
	_ = model.View()
}

// Comments never go to a row the cursor landed on after a refresh.
func TestReviewRefusesARowOtherThanTheReviewedOne(t *testing.T) {
	model := treeModel()
	model.restoreSelection("%1")
	model.reviewComments, model.reviewTarget = []reviewComment{{file: "a.go", line: 1, text: "why"}}, "%9"
	updated, command := model.sendReview()
	if got := updated.(dashboardModel); command != nil || got.err == nil || !strings.Contains(got.err.Error(), "gone") || len(got.reviewComments) != 1 {
		t.Fatalf("sent to another row: err %v, command %v", got.err, command != nil)
	}
}

func TestBoardScrollsToTheSelectedCard(t *testing.T) {
	model := treeModel()
	model.treeBoard, model.height = true, 14
	model.agents = nil
	for index := range 12 {
		model.agents = append(model.agents, item{kind: "session", target: fmt.Sprintf("%%%d", index), pane: fmt.Sprintf("%%%d", index), cwd: "/src/api", title: fmt.Sprintf("task-%02d", index), status: "working"})
	}
	model.index = 11
	view := ansi.Strip(model.View())
	if !strings.Contains(view, "task-11") || strings.Contains(view, "task-00") || !strings.Contains(view, "↑") {
		t.Fatalf("board did not scroll to the selected card:\n%s", view)
	}
	// A click lands on the card drawn there, scrolled or not.
	for line := 1; line < model.tableHeight(); line++ {
		if index := model.treeRowAt(model.listWidth()/2, line); index == 11 {
			return
		}
	}
	t.Fatal("no click reaches the selected card")
}

func TestBoardHonorsFilterAndSearch(t *testing.T) {
	model := treeModel()
	model.treeBoard, model.query = true, "notes"
	if got := rowTargets(model.rows()); got != "%3" {
		t.Fatalf("board search rows = %q", got)
	}
	model.query, model.treeLens = "", lensNeeds
	if got := rowTargets(model.rows()); got != "%1" {
		t.Fatalf("board filter rows = %q", got)
	}
}

func TestSessionPreviewStripsControlCharacters(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 100, 24, tabSessions
	model.sessionsLoaded = true
	model.sessions = []item{{kind: "tmux-session", target: "dev", title: "dev", cwd: "/tmp/a\x1b]0;owned\x07b"}}
	if view := model.View(); strings.Contains(view, "\x1b]0;owned") {
		t.Fatal("a control sequence in a path reached the terminal")
	}
}

func TestPreviewSaveUpdatesQuotedKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	path := filepath.Join(dir, "jumpmux", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("[preview]\n\"tree\" = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := savePreviewEnabled(tabTree, false); err != nil {
		t.Fatal(err)
	}
	config, err := loadConfig()
	if err != nil || config.preview[tabTree] {
		t.Fatalf("quoted key: load error %v, tree preview %v", err, config.preview[tabTree])
	}
}

func TestWriteConfigRefusesABrokenResult(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := writeConfigLines(path, []string{"tree = true", "tree = false"}); err == nil {
		t.Fatal("a duplicate key was written")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the broken result reached the file")
	}
}

// A worktree whose agents are out of scope looks agentless and acts so.
func TestOutOfScopeAgentsLeaveTheWorktreeRow(t *testing.T) {
	model := treeModel()
	model.agents = nil
	rows := model.rows()
	for _, row := range rows {
		if row.target == "/src/api__worktrees/fix" {
			if len(row.agents) != 0 || row.pane != "" || row.sessionTitle != "" {
				t.Fatalf("hidden agent leaked into the row: %#v", row)
			}
			return
		}
	}
	t.Fatalf("worktree row missing: %s", rowTargets(rows))
}

// The cursor stays on its agent when a new worktree list re-hosts it.
func TestWorktreeListKeepsTheSelectedAgent(t *testing.T) {
	model := treeModel()
	model.worktrees = model.worktrees[:1]
	attachAgentsToWorktrees(model.worktrees, model.allAgents)
	model.restoreSelection("%1")
	model.worktreesInFlight = true
	updated, _ := model.Update(worktreeDataMsg{stage: worktreeListStage, generation: model.worktreeGeneration, worktrees: []item{
		{kind: "worktree", target: "/src/api", cwd: "/src/api", repo: "/src/api", branch: "main", primary: true},
		{kind: "worktree", target: "/src/api__worktrees/fix", cwd: "/src/api__worktrees/fix", repo: "/src/api", branch: "fix"},
	}})
	if got := updated.(dashboardModel).selectedTarget(); got != "%1" {
		t.Fatalf("cursor moved to %q", got)
	}
}

func TestPreviewScrollsToRecentCommits(t *testing.T) {
	model := treeModel()
	model.height = 24
	model.restoreSelection("/src/api")
	model.preview = previewData{target: "/src/api", kind: "worktree", lines: []string{"status"}, rightLines: []string{"c1", "c2", "c3", "c4", "c5", "c6", "c7", "c8", "c9", "c10", "c11", "c12", "c13", "c14", "c15", "c16", "c17", "c18", "c19", "c20"}}
	if shown, raw := model.clampPreviewOffset(1000, model.shownLines()), model.clampPreviewOffset(1000, model.preview.lines); shown <= raw {
		t.Fatalf("commits are not scrollable: shown %d, raw %d", shown, raw)
	}
}

func TestCardsMarkTheChosenEntryWithoutColor(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	model := treeModel()
	model.restoreSelection("%1")
	for _, keys := range [][]string{{"space"}, {":"}} {
		view := ansi.Strip(press(t, model, keys...).View())
		if !strings.Contains(view, cursorGlyph()+"↵") && !strings.Contains(view, cursorGlyph()+" ") {
			t.Fatalf("%v card has no chosen-entry mark:\n%s", keys, view)
		}
	}
}

func TestSameNamedRepositoriesStayApart(t *testing.T) {
	model := treeModel()
	model.agents, model.allAgents = nil, nil
	model.worktrees = []item{
		{kind: "worktree", target: "/a/api", cwd: "/a/api", repo: "/a/api", branch: "main"},
		{kind: "worktree", target: "/b/api", cwd: "/b/api", repo: "/b/api", branch: "main"},
	}
	groups := map[string]bool{}
	for _, row := range model.rows() {
		groups[row.group] = true
	}
	if !groups["a/api"] || !groups["b/api"] {
		t.Fatalf("same-named repositories merged: %v", groups)
	}
	// An agent in another checkout's worktree is labeled by that checkout.
	model.agents = []item{{kind: "session", target: "%7", pane: "%7", cwd: "/c/api__worktrees/feat", title: "elsewhere"}}
	for _, row := range model.rows() {
		if row.target == "%7" && row.group != "c/api" {
			t.Fatalf("agent labeled %q, want c/api", row.group)
		}
	}
}

// The Tree view a run leaves is the view the next run opens with.
func TestTreeViewPersistsAcrossRuns(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TMUX", "")
	model := treeModel()
	model.restoreSelection("%2")
	model = press(t, model, "h", "f", "f", "v", "d", "v", "r", "v", "b")
	next := newDashboardForLaunch("/src/api", "")
	if !next.treeBoard || !next.treeComfy || next.treeLens != lensActive || !next.worktreeScopeAll || !next.treeClosed[foldWeb] {
		t.Fatalf("next run: board %v, comfortable %v, filter %v, all repos %v, folds %v", next.treeBoard, next.treeComfy, next.treeLens, next.worktreeScopeAll, next.treeClosed)
	}
	// The restored filter is named, so a short board is explained.
	if pill := ansi.Strip(next.modePill()); !strings.Contains(pill, "board") || !strings.Contains(pill, "active") {
		t.Fatalf("pill = %q", pill)
	}
	// Turning each back off is kept too.
	model = press(t, model, "v", "b", "v", "d", "v", "r", "esc", "z", "z")
	next = newDashboardForLaunch("/src/api", "")
	if next.treeBoard || next.treeComfy || next.treeLens != lensAll || next.worktreeScopeAll || len(next.treeClosed) != 0 {
		t.Fatalf("reset run: board %v, comfortable %v, filter %v, all repos %v, folds %v", next.treeBoard, next.treeComfy, next.treeLens, next.worktreeScopeAll, next.treeClosed)
	}
}

// Agent Git and pull requests load apart: Git shows at once, and the PR lands
// later without being undone by a Git result that arrives after it.
func TestAgentGitAndPullRequestsLoadApart(t *testing.T) {
	model := newDashboard("/current-repo")
	agent := item{kind: "session", target: "%7", cwd: "/other-repo"}
	updated, _ := model.Update(dashboardDataMsg(dashboardData{agents: []item{agent}}))
	model = updated.(dashboardModel)
	if !model.agentGitInFlight || !model.agentPRInFlight {
		t.Fatalf("refresh started Git %v, PR %v", model.agentGitInFlight, model.agentPRInFlight)
	}
	updated, _ = model.Update(agentGitMsg{{cwd: agent.cwd, branch: "feature", gitLoaded: true, added: 3, dirty: true}})
	model = updated.(dashboardModel)
	if got := model.gitItem(agent); !got.gitLoaded || got.prLoaded || !model.agentPRInFlight {
		t.Fatalf("Git did not show before the PR: %#v", got)
	}
	updated, _ = model.Update(agentPRMsg{{cwd: agent.cwd, branch: "feature", gitLoaded: true, prLoaded: true, prNumber: 23, prState: "OPEN"}})
	model = updated.(dashboardModel)
	if got := model.gitItem(agent); got.prNumber != 23 || model.agentPRInFlight {
		t.Fatalf("PR did not land: %#v", got)
	}
	// A later Git-only result for the same branch keeps the PR.
	updated, _ = model.Update(agentGitMsg{{cwd: agent.cwd, branch: "feature", gitLoaded: true}})
	if got := updated.(dashboardModel).gitItem(agent); got.prNumber != 23 {
		t.Fatalf("Git-only result dropped the PR: %#v", got)
	}
}

// A PR result carries a Git snapshot taken before a slow gh call: it adds its
// PR to newer Git details, and a result for a branch left since is dropped.
func TestLatePullRequestKeepsNewerGit(t *testing.T) {
	model := newDashboard("/current-repo")
	agent := item{kind: "session", target: "%7", cwd: "/other-repo"}
	updated, _ := model.Update(dashboardDataMsg(dashboardData{agents: []item{agent}}))
	model = updated.(dashboardModel)
	updated, _ = model.Update(agentGitMsg{{cwd: agent.cwd, branch: "feature", gitLoaded: true, added: 9, dirty: true}})
	model = updated.(dashboardModel)
	updated, _ = model.Update(agentPRMsg{{cwd: agent.cwd, branch: "feature", gitLoaded: true, added: 1, prLoaded: true, prNumber: 23, prState: "OPEN"}})
	model = updated.(dashboardModel)
	if got := model.gitItem(agent); got.added != 9 || !got.dirty || got.prNumber != 23 {
		t.Fatalf("PR result undid newer Git details or lost its PR: %#v", got)
	}
	updated, _ = model.Update(agentGitMsg{{cwd: agent.cwd, branch: "other", gitLoaded: true}})
	model = updated.(dashboardModel)
	updated, _ = model.Update(agentPRMsg{{cwd: agent.cwd, branch: "feature", gitLoaded: true, prLoaded: true, prNumber: 23, prState: "OPEN"}})
	if got := updated.(dashboardModel).gitItem(agent); got.branch != "other" || got.prNumber == 23 {
		t.Fatalf("PR of the old branch came back: %#v", got)
	}
}

// Space does nothing in the diff view, which would draw over the card and its
// confirmation: Space, x, Enter must not close the agent unseen.
func TestSpaceInDiffViewOpensNothing(t *testing.T) {
	model := treeModel()
	model.restoreSelection("%1")
	model.diff = true
	model = press(t, model, " ", "x")
	if model.actionMenu || model.action != actionNone {
		t.Fatalf("diff view opened menu %v, action %v", model.actionMenu, model.action)
	}
}

// z needs every project in view; on the board or under a filter or search it
// keeps the saved folds and says why.
func TestFoldAllKeepsFoldsItCannotSee(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	saved := map[string]bool{foldAPI: true, foldWeb: true}
	for name, setup := range map[string]func(*dashboardModel){
		"board":  func(m *dashboardModel) { m.treeBoard = true },
		"filter": func(m *dashboardModel) { m.treeLens = lensNeeds },
		"search": func(m *dashboardModel) { m.query = "cache" },
	} {
		model := treeModel()
		model.treeClosed = maps.Clone(saved)
		setup(&model)
		updated, _ := model.executeViewAction(menuFoldAll)
		model = updated.(dashboardModel)
		if !maps.Equal(model.treeClosed, saved) || !strings.Contains(model.notice, "clear the filter") {
			t.Fatalf("%s: folds %v, notice %q", name, model.treeClosed, model.notice)
		}
	}
}

// The review belongs to the Pi session that was shown, not only to its pane.
func TestReviewRefusesASwitchedPiSession(t *testing.T) {
	model := treeModel()
	model.restoreSelection("%1")
	updated, _ := model.executeAction(menuDiff)
	model = updated.(dashboardModel)
	if model.reviewSession != "s1" {
		t.Fatalf("review session = %q, want s1", model.reviewSession)
	}
	model.reviewComments = []reviewComment{{file: "a.go", line: 1, text: "why"}}
	// The same pane now runs another Pi session.
	model.agents[0].agentSessionID = "s9"
	model.allAgents = model.agents
	for index := range model.worktrees {
		model.worktrees[index].agents = nil
	}
	attachAgentsToWorktrees(model.worktrees, model.allAgents)
	if selected, _ := model.selected(); selected.target != "%1" || selected.agentSessionID != "s9" {
		t.Fatalf("selected %q in session %q", selected.target, selected.agentSessionID)
	}
	updated, command := model.sendReview()
	if got := updated.(dashboardModel); command != nil || got.err == nil || !strings.Contains(got.err.Error(), "another Pi session") || len(got.reviewComments) != 1 {
		t.Fatalf("sent to a switched session: err %v, command %v", got.err, command != nil)
	}
}

// A session ID read from a file reaches the screen without control characters.
func TestShortSessionIDIsSafe(t *testing.T) {
	if got := threadShortID(item{agentSessionID: "\x1b]0;x\x07abcdef"}); strings.ContainsAny(got, "\x1b\x07") || ansi.StringWidth(got) > 8 {
		t.Fatalf("short ID = %q", got)
	}
	if got := threadShortID(item{agentSessionID: "0123456789"}); got != "01234567" {
		t.Fatalf("short ID = %q, want the first 8 characters", got)
	}
}

// A folded project with only worktrees offers open, not jump, as Enter does.
func TestFoldedWorktreeProjectOffersOpen(t *testing.T) {
	model := treeModel()
	model.agents, model.allAgents = nil, nil
	for index := range model.worktrees {
		model.worktrees[index].agents = nil
	}
	model.treeClosed = map[string]bool{foldAPI: true}
	model.restoreSelection(foldAPI)
	if selected, _ := model.selected(); selected.kind != treeGroupKind {
		t.Fatalf("selected %q, want the folded project", selected.target)
	}
	hints := ansi.Strip(strings.Join(model.rowHints(), " "))
	if !strings.Contains(hints, "open") || strings.Contains(hints, "jump") {
		t.Fatalf("hints = %q", hints)
	}
	for _, entry := range model.actionMenuEntries() {
		if entry.action == menuOpen && entry.label != "open project" {
			t.Fatalf("card says %q", entry.label)
		}
	}
}

// The "+N more" line stands for no row, so a click there selects nothing.
func TestOverflowLineIsNotARow(t *testing.T) {
	model := treeModel()
	model.agents, model.allAgents = nil, nil
	model.worktrees = nil
	for index := range 30 {
		model.worktrees = append(model.worktrees, item{kind: "worktree", target: fmt.Sprintf("/src/api__worktrees/b%02d", index), cwd: fmt.Sprintf("/src/api__worktrees/b%02d", index), repo: "/src/api", branch: fmt.Sprintf("b%02d", index)})
	}
	model.height = 14
	height := model.tableHeight()
	if last := treeLines(model, 120)[height-1]; !strings.Contains(last, "more") {
		t.Fatalf("last line = %q, want the overflow count", last)
	}
	if index := model.treeRowAt(10, height-1); index != -1 {
		t.Fatalf("click on +N more selected row %d", index)
	}
	if index := model.treeRowAt(10, height-2); index < 0 {
		t.Fatal("the line above +N more is not a row")
	}
}

// Within a search, a session whose name holds the query leads, then uncloned
// repositories that hold it, then loose matches, each keeping fuzzy order.
func TestSessionSearchTiersKeepOrder(t *testing.T) {
	model := newDashboard("/repo")
	model.tab, model.query = tabSessions, "api"
	model.sessions = []item{
		{kind: "tmux-session", target: "a-p-i", title: "a-p-i", cwd: "/x/a-p-i"},
		{kind: "tmux-session", target: "org/api-remote", title: "org/api-remote", sessionSource: "remote"},
		{kind: "tmux-session", target: "api", title: "api", cwd: "/x/api"},
	}
	if got := rowTargets(model.rows()); got != "api org/api-remote a-p-i" {
		t.Fatalf("search order = %q", got)
	}
	// A frame reads the same rows as a fresh computation.
	if view := model.View(); !strings.Contains(ansi.Strip(view), "org/api-remote") {
		t.Fatalf("view lost a row:\n%s", view)
	}
}

// treeLines renders the Tree list and returns its plain lines.
func treeLines(model dashboardModel, width int) []string {
	model.width = width
	return strings.Split(ansi.Strip(strings.Join(model.renderTree(width, model.tableHeight()), "\n")), "\n")
}

// cellOf is the terminal column where text starts in line, or -1.
func cellOf(line, text string) int {
	index := strings.Index(line, text)
	if index < 0 {
		return -1
	}
	return ansi.StringWidth(line[:index])
}

// lineOf returns the line that holds text, or "".
func lineOf(lines []string, text string) string {
	for _, line := range lines {
		if strings.Contains(line, text) {
			return line
		}
	}
	return ""
}

// Rows after a project's first carry a guide in the project column: ├─ while
// more rows follow and └─ on the last, with no extra rows or shifted columns.
func TestTreeGuidesTieRowsToTheirProject(t *testing.T) {
	t.Setenv("JUMPMUX_PLAIN", "")
	model := treeModel()
	model.worktrees = append(model.worktrees, item{kind: "worktree", target: "/src/api__worktrees/docs", cwd: "/src/api__worktrees/docs", repo: "/src/api", branch: "docs"})
	attachAgentsToWorktrees(model.worktrees, model.allAgents)
	if got := rowTargets(model.rows()); got != "/src/api %1 /src/api__worktrees/docs %3 %2" {
		t.Fatalf("rows = %q", got)
	}
	lines := treeLines(model, 120)
	first, middle, last := lineOf(lines, "main"), lineOf(lines, "fix the cache"), lineOf(lines, "docs")
	if !strings.Contains(first, "api") || strings.Contains(first, "├─") || strings.Contains(first, "└─") {
		t.Fatalf("first row should name the project:\n%s", first)
	}
	guide := cellOf(middle, "├─")
	if guide < 0 || cellOf(last, "└─") != guide {
		t.Fatalf("guides missing or misaligned:\n%s\n%s", middle, last)
	}
	// The guide sits where the project name starts, so every column stays put.
	if name := cellOf(first, "api"); name != guide {
		t.Fatalf("guide at %d, project name at %d:\n%s\n%s", guide, name, first, middle)
	}
	// A project with one row has no guide.
	if single := lineOf(lines, "notes"); strings.ContainsAny(single, "├└") {
		t.Fatalf("single-row project drew a guide:\n%s", single)
	}
	for _, line := range lines {
		if ansi.StringWidth(line) != 120 {
			t.Fatalf("line is %d cells wide, want 120: %q", ansi.StringWidth(line), line)
		}
	}
	// ASCII draws |- and `-, still two cells.
	t.Setenv("JUMPMUX_PLAIN", "1")
	ascii := treeLines(model, 120)
	if !strings.Contains(lineOf(ascii, "fix the cache"), "|-") || !strings.Contains(lineOf(ascii, "docs"), "`-") {
		t.Fatalf("ASCII guides missing:\n%s", strings.Join(ascii, "\n"))
	}
	t.Setenv("JUMPMUX_PLAIN", "")
	// From 52 to 71 columns the project column is gone; the guide starts the title.
	narrow := treeLines(model, 60)
	if !strings.Contains(lineOf(narrow, "fix the cache"), "├─ fix the cache") {
		t.Fatalf("narrow guide missing:\n%s", strings.Join(narrow, "\n"))
	}
	// Below 52 columns there is no room for one.
	if tiny := treeLines(model, 48); strings.ContainsAny(strings.Join(tiny, ""), "├└") {
		t.Fatalf("tiny list drew a guide:\n%s", strings.Join(tiny, "\n"))
	}
	// A search that leaves one row of the project shows no guide.
	model.query = "cache"
	if got := strings.Join(treeLines(model, 120), "\n"); strings.ContainsAny(got, "├└") {
		t.Fatalf("one match drew a guide:\n%s", got)
	}
	model.query = ""
	// Comfortable rows carry a rail down to the next row of the project.
	model.treeComfy = true
	comfy := treeLines(model, 120)
	for index, line := range comfy {
		if strings.Contains(line, "fix the cache") {
			if rail := comfy[index+1]; cellOf(rail, "│") != guide {
				t.Fatalf("no rail under a middle row:\n%s\n%s", line, rail)
			}
		}
	}
}

// Scrolled past a project's first row, the top line still names the project.
func TestTreeTopLineNamesItsProjectWhenScrolled(t *testing.T) {
	model := treeModel()
	model.agents, model.allAgents = nil, nil
	model.worktrees = nil
	for index := range 30 {
		model.worktrees = append(model.worktrees, item{kind: "worktree", target: fmt.Sprintf("/src/api__worktrees/b%02d", index), cwd: fmt.Sprintf("/src/api__worktrees/b%02d", index), repo: "/src/api", branch: fmt.Sprintf("b%02d", index)})
	}
	model.height = 14
	model.index = 29
	lines := treeLines(model, 120)
	if !strings.Contains(lines[0], "api") || strings.ContainsAny(lines[0], "├└") {
		t.Fatalf("top line of a scrolled project = %q", lines[0])
	}
}

// The status bar offers h only where the row's project has rows to fold.
func TestFoldHintOnlyForProjectsThatFold(t *testing.T) {
	model := treeModel()
	model.restoreSelection("%1")
	if hints := strings.Join(model.rowHints(), " "); !strings.Contains(ansi.Strip(hints), "h fold") {
		t.Fatalf("two-row project hints = %q", ansi.Strip(hints))
	}
	model.restoreSelection("%3")
	if hints := strings.Join(model.rowHints(), " "); strings.Contains(ansi.Strip(hints), "h fold") {
		t.Fatalf("single-row project offered h: %q", ansi.Strip(hints))
	}
	model.restoreSelection("%1")
	model.treeLens = lensNeeds
	if hints := strings.Join(model.rowHints(), " "); strings.Contains(ansi.Strip(hints), "h fold") {
		t.Fatalf("filtered list offered h, which does nothing there: %q", ansi.Strip(hints))
	}
}

// The agents filter keeps every agent in any state; the no-agent filter keeps
// only worktrees no agent runs in, and both survive a restart.
func TestTreeAgentAndNoAgentFilters(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	model := treeModel()
	model.treeLens = lensAgents
	if got := rowTargets(model.rows()); got != "%1 %3 %2" {
		t.Fatalf("agents filter rows = %q", got)
	}
	model.treeLens = lensNoAgent
	if got := rowTargets(model.rows()); got != "/src/api" {
		t.Fatalf("no-agent filter rows = %q", got)
	}
	if pill := ansi.Strip(model.modePill()); !strings.Contains(pill, "no agent") {
		t.Fatalf("pill = %q", pill)
	}
	// A worktree whose agent is outside the session scope counts as agentless.
	model.agents = nil
	if got := rowTargets(model.rows()); got != "/src/api /src/api__worktrees/fix" {
		t.Fatalf("no-agent filter in a narrowed scope = %q", got)
	}
	model.agents = model.allAgents
	// The board holds agents only, so it says why it is empty.
	model.treeBoard = true
	if got := rowTargets(model.rows()); got != "" {
		t.Fatalf("board under the no-agent filter = %q", got)
	}
	if message := model.treeEmptyMessage(); !strings.Contains(message, "board shows agents only") {
		t.Fatalf("empty board message = %q", message)
	}
	model.treeBoard = false
	// No agent is outside the f cycle: the palette opens it, and f leaves it for all.
	model.treeLens = lensAll
	for lens := lensAll; ; {
		if lens = lens.next(); lens == lensAll {
			break
		} else if lens == lensNoAgent {
			t.Fatal("f reaches the no-agent filter")
		}
	}
	model.actionTextInput.SetValue("no agent")
	if matches := model.paletteMatches(); len(matches) == 0 || matches[0].action != menuNoAgent {
		t.Fatalf("palette does not offer the no-agent filter: %+v", matches)
	}
	updated, _ := model.executeViewAction(menuNoAgent)
	model = updated.(dashboardModel)
	if model.treeLens != lensNoAgent {
		t.Fatalf("palette entry set %q", model.treeLens.label())
	}
	if model.treeLens.next() != lensAll {
		t.Fatalf("f from no agent goes to %q, want all", model.treeLens.next().label())
	}
	if err := model.saveView(); err != nil {
		t.Fatal(err)
	}
	if got := loadSettings().Filter; got != lensNoAgent {
		t.Fatalf("saved filter = %v, want no agent", got)
	}
}

// The retired recent filter, saved as 3, loads as active; an unknown number
// loads as all, and the agents and no-agent filters keep their numbers.
func TestSavedFilterNumbersKeepTheirMeaning(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for saved, want := range map[int]treeLens{0: lensAll, 1: lensNeeds, 2: lensActive, 3: lensActive, 4: lensAgents, 5: lensNoAgent, 9: lensAll} {
		if err := saveSettings(dashboardSettings{PreviewSize: defaultPreviewSize, Filter: treeLens(saved)}); err != nil {
			t.Fatal(err)
		}
		if got := loadSettings().Filter; got != want {
			t.Fatalf("saved %d loads as %q, want %q", saved, got.label(), want.label())
		}
	}
}

// b switches the Tree between list and board, and saves the choice; on a
// search-first tab it is text.
func TestBSwitchesListAndBoard(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	model := press(t, treeModel(), "b")
	if !model.treeBoard || !loadSettings().Board {
		t.Fatalf("b did not open and save the board: board=%v saved=%v", model.treeBoard, loadSettings().Board)
	}
	if model = press(t, model, "b"); model.treeBoard || loadSettings().Board {
		t.Fatal("b on the board did not return to the list")
	}
	model = press(t, model, "tab")
	if model.tab != tabSessions {
		t.Fatalf("tab = %d, want Sessions", model.tab)
	}
	if model = press(t, model, "b"); model.treeBoard || model.query != "b" {
		t.Fatalf("b on Sessions: board=%v query=%q, want a search for b", model.treeBoard, model.query)
	}
}

// A notice such as "Filter: active" stays for 1.2 seconds, then leaves the bar.
func TestNoticeClearsAfterAMoment(t *testing.T) {
	model := treeModel()
	start := model.now
	model.setNotice("Filter: active")
	for _, step := range []struct {
		after time.Duration
		shown bool
	}{{time.Second, true}, {1300 * time.Millisecond, false}} {
		updated, _ := model.Update(clockMsg(start.Add(step.after)))
		if shown := updated.(dashboardModel).notice != ""; shown != step.shown {
			t.Fatalf("after %v notice shown = %v, want %v", step.after, shown, step.shown)
		}
	}
}

// Text for an agent goes to tmux on stdin, never in a command's arguments,
// and the buffer it passes through is deleted, also when pasting fails.
func TestTypeIntoPaneKeepsTextOutOfArguments(t *testing.T) {
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "tmux.log")
	script := "#!/bin/sh\necho \"$*\" >>\"$TMUX_LOG\"\ncase \"$1\" in\n load-buffer) echo \"stdin: $(cat)\" >>\"$TMUX_LOG\" ;;\n paste-buffer) test -z \"$TMUX_FAIL\" || exit 1 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TMUX_LOG", log)
	secret := "fix the token leak in auth.go"
	if err := typeIntoPane("%7", secret); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(log)
	calls := strings.Split(strings.TrimSpace(string(data)), "\n")
	buffer := fmt.Sprintf("jumpmux-%d-7", os.Getpid())
	want := []string{"load-buffer -b " + buffer + " -", "stdin: " + secret, "paste-buffer -d -b " + buffer + " -t %7"}
	if !slices.Equal(calls, want) {
		t.Fatalf("tmux calls:\n%s\nwant:\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
	_ = os.Remove(log)
	t.Setenv("TMUX_FAIL", "1")
	if err := typeIntoPane("%7", secret); err == nil {
		t.Fatal("a failed paste reported success")
	}
	if data, _ := os.ReadFile(log); !strings.Contains(string(data), "delete-buffer -b "+buffer) {
		t.Fatalf("a failed paste left the buffer:\n%s", data)
	}
}

// Projects are told apart by root folder: two checkouts whose folder and
// parent share names get their whole paths as labels and fold one at a time.
func TestSameLabelProjectsFoldApart(t *testing.T) {
	model := treeModel()
	model.agents = []item{
		{kind: "session", target: "%5", pane: "%5", cwd: "/one/team/api", title: "first", status: "working"},
		{kind: "session", target: "%6", pane: "%6", cwd: "/two/team/api", title: "second", status: "working"},
	}
	model.allAgents, model.worktrees = model.agents, nil
	labels := map[string]bool{}
	for _, row := range model.rows() {
		labels[row.group] = true
	}
	if len(labels) != 2 || !labels["/one/team/api"] || !labels["/two/team/api"] {
		t.Fatalf("labels = %v", labels)
	}
	model.restoreSelection("%5")
	model = press(t, model, "h")
	if got := rowTargets(model.rows()); got != foldTarget("/one/team/api")+" %6" {
		t.Fatalf("folding one project gave %q", got)
	}
}

// A removed line names the old file, and Git's quoted and space-ended names
// read as plain paths.
func TestDiffLineRefReadsRenamesAndQuotedNames(t *testing.T) {
	lines := []string{
		`diff --git "a/caf\303\251.go" "b/renamed \303\251.go"`,
		`--- "a/caf\303\251.go"`,
		"+++ \"b/renamed \\303\\251.go\"\t",
		"@@ -1,2 +1,1 @@",
		" a",
		"-b",
		"diff --git a/my file.go b/my file.go",
		"--- a/my file.go\t",
		"+++ b/my file.go\t",
		"@@ -1 +1 @@",
		"+y",
	}
	for index, want := range map[int]string{4: "renamed é.go:1", 5: "café.go:2", 10: "my file.go:1"} {
		file, line, _, ok := diffLineRef(lines, index)
		if got := fmt.Sprintf("%s:%d", file, line); !ok || got != want {
			t.Fatalf("line %d = %q (%v), want %q", index, got, ok, want)
		}
	}
}

// A record indexed before Tokens and Provider existed is read again once, so
// its context size shows without waiting for the session to change.
func TestOldIndexRecordsAreReadAgain(t *testing.T) {
	sessions := resetThreadIndex(t)
	path := writeThread(t, sessions, "cccc3333-0000", "/src/api",
		`{"type":"model_change","id":"m","provider":"anthropic","modelId":"model-one"}`,
		threadMessage("user", "measure it"),
		`{"type":"message","id":"r","message":{"role":"assistant","content":[{"type":"text","text":"done"}],"usage":{"totalTokens":4242}}}`,
	)
	waitForThreadIndex(t)
	threadIndex.Lock()
	old := threadIndex.records[path]
	if old.Tokens != 4242 || old.Provider != "anthropic" || old.Schema != threadSchema {
		threadIndex.Unlock()
		t.Fatalf("fresh record: tokens %d, provider %q, schema %d", old.Tokens, old.Provider, old.Schema)
	}
	// As written by a version without the fields: same file, nothing to re-read by size.
	old.Tokens, old.Provider, old.Schema = 0, "", 0
	threadIndex.records[path] = old
	threadIndex.Unlock()
	for _, thread := range waitForThreadIndex(t) {
		if thread.target == path && (thread.thread.Tokens != 4242 || thread.thread.Provider != "anthropic") {
			t.Fatalf("old record not read again: tokens %d, provider %q", thread.thread.Tokens, thread.thread.Provider)
		}
	}
}

// v h adds a header naming the columns that fit, each over its own cells,
// with an arrow on the sorted one;
// clicks below it still land on the right row, and the next run keeps it.
func TestTreeColumnHeader(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("JUMPMUX_PLAIN", "")
	model := press(t, treeModel(), "v", "h")
	if !model.treeHeader {
		t.Fatal("v h did not turn the header on")
	}
	lines := treeLines(model, 140)
	header, first := lines[0], lines[1]
	for _, name := range []string{"PROJECT ", "BRANCH ", "TITLE ", "GIT ", "PR ", " AGE"} {
		if !strings.Contains(header, name) {
			t.Fatalf("header lacks %q: %q", name, header)
		}
	}
	// Each name starts where its cell does on the rows: api, then main.
	if cellOf(header, "PROJECT") != cellOf(first, "api") || cellOf(header, "BRANCH") != cellOf(first, "main") {
		t.Fatalf("header misaligned:\n%s\n%s", header, first)
	}
	if ansi.StringWidth(header) != 140 {
		t.Fatalf("header is %d cells, want 140", ansi.StringWidth(header))
	}
	// A narrow list drops git and pr from the header with their columns.
	if narrow := treeLines(model, 80)[0]; strings.Contains(narrow, "GIT") || !strings.Contains(narrow, " PR ") {
		t.Fatalf("80-column header = %q", narrow)
	}
	// The sorted column carries the arrow: project by name, age by activity,
	// and the top line then leaves "by activity" to the header.
	if !strings.Contains(header, "PROJECT ↑") || strings.Contains(header, "↓") {
		t.Fatalf("by name header = %q", header)
	}
	// Labels are bold, so they stand apart from idle rows in any theme; the
	// sorted one is also in the text color.
	c := model.ledgerLayout(140, model.rows())
	raw := model.ledgerHeader(140, c)
	if !strings.Contains(raw, paint(mutedStyle.Bold(true), cell("BRANCH", c.branch))) || !strings.Contains(raw, paint(textStyle.Bold(true), cell("PROJECT ↑", c.project))) {
		t.Fatalf("header labels are not bold: %q", raw)
	}
	if narrow := treeLines(model, 64)[0]; !strings.Contains(narrow, "PROJECT ↑ · TITLE") || ansi.StringWidth(narrow) != 64 {
		t.Fatalf("64-column header = %q", narrow)
	}
	model.treeByActivity = true
	if byActivity := treeLines(model, 140)[0]; !strings.HasSuffix(byActivity, "AGE↓ ") || strings.Contains(byActivity, "↑") || ansi.StringWidth(byActivity) != 140 {
		t.Fatalf("by activity header = %q", byActivity)
	}
	if top := ansi.Strip(model.renderHeader(140)); strings.Contains(top, "by activity") {
		t.Fatalf("top line repeats the order: %q", top)
	}
	t.Setenv("JUMPMUX_PLAIN", "1")
	if ascii := treeLines(model, 140)[0]; !strings.HasSuffix(ascii, "AGEv ") {
		t.Fatalf("ASCII header = %q", ascii)
	}
	t.Setenv("JUMPMUX_PLAIN", "")
	model.treeByActivity = false
	if index := model.treeRowAt(10, 0); index != -1 {
		t.Fatalf("click on the header selected row %d", index)
	}
	if index := model.treeRowAt(10, 1); index != 0 {
		t.Fatalf("click on the first row selected %d", index)
	}
	if !newDashboardForLaunch("/src/api", "").treeHeader {
		t.Fatal("the header was not kept for the next run")
	}
	// The board names its columns, so it has no header row.
	model.treeBoard = true
	if model.treeHeaderShown() {
		t.Fatal("the board shows the list header")
	}
}

// v o orders projects and their rows by last change, newest first, with
// agentless worktrees last; the header says so, and the next run keeps it.
func TestTreeOrdersByActivity(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	model := treeModel()
	// By name, the launch project api leads: its worktree, then %1; then me (%3), then web (%2).
	if got := rowTargets(model.rows()); got != "/src/api %1 %3 %2" {
		t.Fatalf("by name = %q", got)
	}
	for index, ago := range map[int]time.Duration{0: 3 * time.Hour, 1: time.Hour, 2: time.Minute} {
		model.allAgents[index].updated = model.now.Add(-ago)
	}
	model.agents = model.allAgents
	for index := range model.worktrees {
		model.worktrees[index].agents = nil
	}
	attachAgentsToWorktrees(model.worktrees, model.allAgents)
	model = press(t, model, "v", "o")
	// web changed a minute ago, me an hour ago, api three hours ago; in api
	// the agent leads the worktree that has none.
	if got := rowTargets(model.rows()); got != "%2 %3 %1 /src/api" {
		t.Fatalf("by activity = %q", got)
	}
	if header := ansi.Strip(model.renderHeader(model.width)); !strings.Contains(header, "by activity") {
		t.Fatalf("header = %q", header)
	}
	if next := newDashboardForLaunch("/src/api", ""); !next.treeByActivity {
		t.Fatal("order by activity was not kept for the next run")
	}
	if model = press(t, model, "v", "o"); model.treeByActivity || rowTargets(model.rows()) != "/src/api %1 %3 %2" {
		t.Fatalf("back by name = %q", rowTargets(model.rows()))
	}
}

// Started in a folder outside Git, such as the home folder, the Tree lists
// agents without a Git error, and offers no worktree or new agent of its own.
func TestLaunchOutsideGitIsNoError(t *testing.T) {
	plain, repo := t.TempDir(), newAgentTestRepo(t)
	if insideGitRepo(plain) || !insideGitRepo(filepath.Join(repo, "sub", "dir")) {
		t.Fatalf("insideGitRepo: plain %v, repo %v", insideGitRepo(plain), insideGitRepo(repo))
	}
	if _, err := listRepositoryWorktrees(plain, nil); !errors.Is(err, errOutsideGit) {
		t.Fatalf("outside Git err = %v", err)
	}
	if items, err := listRepositoryWorktrees(plain, []string{repo}); err != nil || len(items) != 1 {
		t.Fatalf("other repositories: %d items, %v", len(items), err)
	}
	model := newDashboard(plain)
	model.tab, model.width, model.height, model.agentsLoaded = tabTree, 120, 30, true
	updated, _ := model.Update(worktreeDataMsg{stage: worktreeListStage, generation: model.worktreeGeneration, err: errOutsideGit})
	model = updated.(dashboardModel)
	if model.worktreeErr != nil || !model.launchOutsideGit || !model.worktreesLoaded {
		t.Fatalf("worktree error %v, outside %v, loaded %v", model.worktreeErr, model.launchOutsideGit, model.worktreesLoaded)
	}
	view := ansi.Strip(model.View())
	if strings.Contains(view, "error") || !strings.Contains(view, "not a Git repository") {
		t.Fatalf("view:\n%s", view)
	}
	if hints := ansi.Strip(strings.Join(model.rowHints(), " ")); strings.Contains(hints, "new agent") || strings.Contains(hints, "add worktree") {
		t.Fatalf("hints = %q", hints)
	}
	for _, entry := range model.actionMenuEntries() {
		if entry.action == menuNewAgent || entry.action == menuAddWorktree {
			t.Fatalf("card offers %q", entry.label)
		}
	}
}

// Git details mark a folder in no repository, and only that.
func TestAgentGitDetailsMarkFoldersOutsideGit(t *testing.T) {
	plain, repo := t.TempDir(), newAgentTestRepo(t)
	details := agentGitDetails([]item{{cwd: plain}, {cwd: repo}}, false)
	if len(details) != 2 || !details[0].outsideGit || details[1].outsideGit {
		t.Fatalf("outside Git: plain %v, repo %v", details[0].outsideGit, details[1].outsideGit)
	}
}

// An agent outside Git offers no diff, new agent, or worktree, and those keys
// say why instead of acting on the launch repository.
func TestAgentOutsideGitHasNoGitActions(t *testing.T) {
	model := treeModel()
	model.agentGit = map[string]item{"/work/me": {cwd: "/work/me", gitLoaded: true, outsideGit: true}}
	model.restoreSelection("%3")
	for _, entry := range model.actionMenuEntries() {
		if entry.action == menuDiff || entry.action == menuNewAgent || entry.action == menuAddWorktree {
			t.Fatalf("outside Git the card offers %q", entry.label)
		}
	}
	if hints := ansi.Strip(strings.Join(model.rowHints(), " ")); strings.Contains(hints, "diff") {
		t.Fatalf("hints = %q", hints)
	}
	for _, key := range []string{"d", "a", "c"} {
		next := press(t, model, key)
		if next.diff || next.action != actionNone || next.err == nil || !strings.Contains(next.err.Error(), "not in a Git repository") {
			t.Fatalf("%s: diff %v, action %v, err %v", key, next.diff, next.action, next.err)
		}
	}
	// A folded project of such agents drops new agent and add worktree too.
	model.treeClosed = map[string]bool{foldTarget("/work/me"): true}
	model.restoreSelection(foldTarget("/work/me"))
	for _, entry := range model.actionMenuEntries() {
		if entry.action == menuNewAgent || entry.action == menuAddWorktree {
			t.Fatalf("folded project outside Git offers %q", entry.label)
		}
	}
	// An agent in a repository keeps them.
	model.restoreSelection("%1")
	if !slices.ContainsFunc(model.actionMenuEntries(), func(entry actionMenuEntry) bool { return entry.action == menuDiff }) {
		t.Fatal("an agent in Git lost its diff")
	}
}

func TestLineTotalTokensReadsTheReplyUsage(t *testing.T) {
	line := []byte(`{"message":{"content":[{"type":"toolCall","arguments":{"totalTokens":5}}],"usage":{"input":1,"totalTokens": 212060}}}`)
	if got := lineTotalTokens(line); got != 212060 {
		t.Fatalf("tokens = %d", got)
	}
	if got := lineTotalTokens([]byte(`{"arguments":{"totalTokens":5}}`)); got != 0 {
		t.Fatalf("tokens without usage = %d", got)
	}
}

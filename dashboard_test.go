package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func TestTreeShowsWorktreeListError(t *testing.T) {
	cwd := t.TempDir()
	_, err := listWorktreeItems(cwd)
	if err == nil {
		t.Fatal("listing worktrees outside a repository succeeded")
	}
	model := newDashboard(cwd)
	model.width, model.height, model.tab = 100, 20, tabTree
	model.agentsLoaded, model.worktreesLoaded, model.worktreeErr = true, true, err
	view := ansi.Strip(model.View())
	want := ansi.Truncate(dashboardErrorText(err), 40, "")
	if !strings.Contains(view, " error ") || !strings.Contains(view, want) || model.refreshState() != "stale" {
		t.Fatalf("worktree error state:\n%s", view)
	}
}

// Outside a repository the empty Tree should not suggest adding a worktree.
func TestTreeEmptyStateAfterWorktreeErrorOffersNoWorktree(t *testing.T) {
	cwd := t.TempDir()
	_, err := listWorktreeItems(cwd)
	model := newDashboard(cwd)
	model.width, model.height, model.tab = 100, 20, tabTree
	model.agentsLoaded, model.worktreesLoaded, model.worktreeErr = true, true, err
	if view := ansi.Strip(model.View()); strings.Contains(view, "a to add a worktree") {
		t.Fatalf("empty state offers a worktree outside a repository:\n%s", view)
	}
}

func TestDashboardRefreshIsIncremental(t *testing.T) {
	model := newDashboard("/repo")
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo"}}

	updated, _ := model.Update(dashboardDataMsg(dashboardData{
		agents: []item{{kind: "session", target: "%7", cwd: "/repo"}},
	}))
	got := updated.(dashboardModel)
	if len(got.agents) != 1 || len(got.worktrees) != 1 {
		t.Fatalf("agent refresh replaced unrelated data: %#v", got)
	}

	updated, command := got.Update(worktreeDataMsg{
		stage:      worktreeListStage,
		generation: got.worktreeGeneration,
		worktrees:  []item{{kind: "worktree", target: "/other", cwd: "/other", branch: "feature"}},
	})
	got = updated.(dashboardModel)
	if command == nil || len(got.agents) != 1 || len(got.worktrees) != 1 || got.worktrees[0].target != "/other" {
		t.Fatalf("worktree list did not render incrementally: %#v", got)
	}

	updated, _ = got.Update(worktreeDataMsg{
		stage:      worktreeGitStage,
		generation: got.worktreeGeneration,
		worktrees:  []item{{target: "/other", dirty: true, gitLoaded: true, added: 12, removed: 3}},
	})
	got = updated.(dashboardModel)
	updated, _ = got.Update(worktreeDataMsg{
		stage:      worktreePRStage,
		generation: got.worktreeGeneration,
		worktrees:  []item{{target: "/other", branch: "feature", prLoaded: true, prNumber: 42, prState: "OPEN", prCheck: checkFailure}},
	})
	got = updated.(dashboardModel)
	if got.worktrees[0].added != 12 || got.worktrees[0].prNumber != 42 || got.worktrees[0].prCheck != checkFailure || len(got.agents) != 1 {
		t.Fatalf("worktree details did not merge: %#v", got.worktrees)
	}

	updated, _ = got.Update(worktreeDataMsg{
		stage:      worktreeListStage,
		generation: got.worktreeGeneration - 1,
		worktrees:  []item{{target: "/stale", cwd: "/stale"}},
	})
	if stale := updated.(dashboardModel); stale.worktrees[0].target != "/other" {
		t.Fatalf("stale worktree list was applied: %#v", stale.worktrees)
	}
}

func TestWorktreeCurrentMarkerWaitsForTmuxRefresh(t *testing.T) {
	current := []item{
		{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main"},
		{kind: "worktree", target: "/repo/nested", cwd: "/repo/nested", branch: "nested", current: true},
	}
	fresh := []item{
		{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main", current: true},
		{kind: "worktree", target: "/repo/nested", cwd: "/repo/nested", branch: "nested"},
	}
	merged := mergeWorktreeData(current, fresh, worktreeListStage)
	if merged[0].current || !merged[1].current {
		t.Fatalf("worktree list moved the current marker before tmux refresh: %#v", merged)
	}
	merged = mergeWorktreeData(merged, fresh, worktreeMuxStage)
	if !merged[0].current || merged[1].current {
		t.Fatalf("tmux refresh did not replace the current marker: %#v", merged)
	}

	writeFakeTmux(t, "echo 'server exited unexpectedly' >&2\nexit 1\n")
	invalidateTmuxPaneCache()
	message := refreshWorktreeMux(fresh, 1)().(worktreeDataMsg)
	if message.err == nil || slices.ContainsFunc(message.worktrees, func(item item) bool { return item.current }) {
		t.Fatalf("failed tmux refresh restored a Git current marker: %#v, %v", message.worktrees, message.err)
	}
	// Without tmux there are no panes: the stage succeeds and still marks nothing current.
	t.Setenv("PATH", t.TempDir())
	invalidateTmuxPaneCache()
	message = refreshWorktreeMux(fresh, 1)().(worktreeDataMsg)
	if message.err != nil || slices.ContainsFunc(message.worktrees, func(item item) bool { return item.current }) {
		t.Fatalf("missing tmux = %#v, %v", message.worktrees, message.err)
	}

	attachAgentsToWorktrees(merged, []item{{cwd: "/repo/nested", current: true, title: "agent"}})
	if merged[0].sessionTitle != "" || merged[1].sessionTitle != "agent" || merged[1].current {
		t.Fatalf("nested agent was not attached only to its deepest worktree: %#v", merged)
	}
}

func TestWorktreeRepresentativeAgentPriority(t *testing.T) {
	now := time.Now()
	items := []item{{kind: "worktree", cwd: "/repo"}}
	attachAgentsToWorktrees(items, []item{
		{cwd: "/repo", title: "older working", status: "working", updated: now.Add(-time.Minute)},
		{cwd: "/repo", title: "newer done", status: "done", updated: now},
	})
	if items[0].sessionTitle != "older working" {
		t.Fatalf("done agent replaced working representative: %#v", items[0])
	}
	attachAgentsToWorktrees(items, []item{
		{cwd: "/repo", title: "working", status: "working", updated: now},
		{cwd: "/repo", title: "current done", status: "done", current: true, updated: now.Add(-time.Hour)},
	})
	if items[0].sessionTitle != "current done" {
		t.Fatalf("current agent did not win representative priority: %#v", items[0])
	}
	attachAgentsToWorktrees(items, []item{
		{cwd: "/repo", title: "working", status: "working", current: true, updated: now},
		{cwd: "/repo", title: "question", status: "question", updated: now.Add(-time.Hour)},
	})
	if items[0].sessionTitle != "question" || items[0].status != "question" {
		t.Fatalf("question agent did not win representative priority: %#v", items[0])
	}
}

func TestWorktreeAgentRefreshPreservesErrorsAndClearsSuccessfulEmptyResults(t *testing.T) {
	now := time.Now()
	winner := item{
		kind: "session", cwd: "/repo", title: "winner", status: "working", updated: now,
		pane: "%2", muxSessionID: "$2", muxSessionName: "dev", muxWindowID: "@2", muxWindowName: "code",
	}
	model := newDashboard("/repo")
	model.tab, model.width, model.height = tabTree, 100, 20
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main"}}
	updated, _ := model.Update(dashboardDataMsg(dashboardData{agents: []item{
		{kind: "session", cwd: "/repo", title: "newer done", status: "done", updated: now.Add(time.Minute), pane: "%1"},
		winner,
	}}))
	model = updated.(dashboardModel)
	got := model.worktrees[0]
	if got.sessionTitle != winner.title || got.status != winner.status || !got.updated.Equal(winner.updated) || got.pane != winner.pane || got.muxSessionID != winner.muxSessionID || got.muxSessionName != winner.muxSessionName || got.muxWindowID != winner.muxWindowID || got.muxWindowName != winner.muxWindowName {
		t.Fatalf("representative fields came from different agents: %#v", got)
	}

	updated, _ = model.Update(dashboardDataMsg(dashboardData{err: errors.New("agents unavailable")}))
	model = updated.(dashboardModel)
	if got := model.worktrees[0]; got.sessionTitle != winner.title || got.pane != winner.pane {
		t.Fatalf("transient agent error cleared representative: %#v", got)
	}
	// The error shows in the status bar, and the agents count as stale.
	if footer := ansi.Strip(model.renderFooter(model.width)); !strings.Contains(footer, "Agents unavailable") || model.refreshState() != "stale" {
		t.Fatalf("agent error footer = %q, state %q", footer, model.refreshState())
	}

	updated, _ = model.Update(dashboardDataMsg(dashboardData{}))
	got = updated.(dashboardModel).worktrees[0]
	if got.sessionTitle != "" || got.status != "" || !got.updated.IsZero() || got.pane != "" || got.muxSessionID != "" || got.muxSessionName != "" || got.muxWindowID != "" || got.muxWindowName != "" {
		t.Fatalf("successful empty agent refresh retained stale fields: %#v", got)
	}
}

func TestWorktreeGitRefreshStreamsRows(t *testing.T) {
	worktrees := []item{{target: "/repo", cwd: "/repo"}, {target: "/feature", cwd: "/feature"}}
	message := refreshWorktreeGit(worktrees, 1, true)()
	if batch, ok := message.(tea.BatchMsg); !ok || len(batch) != 2 {
		t.Fatalf("cold worktree Git refresh = %#v, want one command per row", message)
	}
	// With every row cached, one message updates all rows and redraws once.
	message = refreshWorktreeGit(worktrees, 1, false)()
	if data, ok := message.(worktreeDataMsg); !ok || len(data.worktrees) != 2 {
		t.Fatalf("warm worktree Git refresh = %#v, want one message", message)
	}
}

func TestWorktreeGitRefreshIsThrottled(t *testing.T) {
	model := newDashboard("/repo")
	model.tab = tabTree
	worktrees := []item{{kind: "worktree", target: "/repo", cwd: "/repo"}}
	updated, command := model.Update(worktreeDataMsg{stage: worktreeListStage, generation: model.worktreeGeneration, worktrees: worktrees})
	model = updated.(dashboardModel)
	// PR, mux, Git, and the selected row's preview.
	if batch, ok := command().(tea.BatchMsg); !ok || len(batch) != 4 {
		t.Fatalf("initial worktree detail commands = %#v", command())
	}
	model.worktreeGeneration++
	_, command = model.Update(worktreeDataMsg{stage: worktreeListStage, generation: model.worktreeGeneration, worktrees: worktrees})
	if batch, ok := command().(tea.BatchMsg); !ok || len(batch) != 2 {
		t.Fatalf("throttled worktree detail commands = %#v", command())
	}
}

func TestWorktreePreviewRendersMetadataBeforeGitCommands(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 100, 30, tabTree
	updated, command := model.Update(worktreeDataMsg{
		stage:      worktreeListStage,
		generation: model.worktreeGeneration,
		worktrees:  []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main"}, {kind: "worktree", target: "/feature", cwd: "/feature", branch: "feature"}},
	})
	model = updated.(dashboardModel)
	if command == nil || model.preview.target != "/repo" || model.preview.title != "repo" || model.preview.rightTitle != "Git Log" || len(model.preview.lines) != model.preview.metadataRows || model.preview.metadataRows != 7 {
		t.Fatalf("worktree metadata was not rendered immediately: %#v", model.preview)
	}
	if model.worktreePending != 4 {
		t.Fatalf("worktree refresh pending count = %d, want 4", model.worktreePending)
	}

	updated, command = model.Update(worktreeDataMsg{
		stage:      worktreeGitStage,
		generation: model.worktreeGeneration,
		worktrees:  []item{{target: "/feature", cwd: "/feature", branch: "feature", gitLoaded: true}},
	})
	if command != nil {
		t.Fatal("unselected worktree Git update refreshed the preview")
	}
	model = updated.(dashboardModel)
	updated, _ = model.Update(worktreeStatusMsg{request: model.previewRequest, target: "/repo", status: " M changed.go"})
	model = updated.(dashboardModel)
	updated, _ = model.Update(worktreeLogMsg{request: model.previewRequest, target: "/repo", log: "abc123\t1 minute ago\tmessage"})
	preview := updated.(dashboardModel).preview
	if !strings.Contains(strings.Join(preview.lines, "\n"), "M changed.go") || len(preview.rightLines) != 1 || preview.rightLines[0] != "abc123\t1 minute ago\tmessage" {
		t.Fatalf("worktree preview did not apply independent Git results: %#v", preview)
	}
}

func TestDashboardLayout(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height = 100, 30
	model.agents = []item{
		{kind: "session", target: "current", cwd: "/repo", title: "Current project", updated: time.Now(), current: true},
		{kind: "session", target: "selected", cwd: "/other", title: "Selected agent", updated: time.Now()},
	}
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main", dirty: true, gitLoaded: true, added: 12, removed: 3, untracked: 2, prNumber: 42, prState: "OPEN", prCheck: checkFailure}}
	// Rows: the worktree and the current agent (project repo, the launch
	// project), then the selected agent (project other).
	model.index = 2
	model.preview = previewData{target: "selected", title: "Preview: repo", lines: []string{"Recent session output"}}

	view := model.View()
	plain := ansi.Strip(view)
	for _, expected := range []string{" jumpmux  Tree  Sessions  History", "Current project", "Selected agent", "no agent", "#42", "── other › other ", "Recent session output", "↵ jump", "i reply", "␣ actions", "? keys"} {
		if !strings.Contains(plain, expected) {
			t.Fatalf("dashboard missing %q:\n%s", expected, plain)
		}
	}
	// No column header rows.
	if strings.Contains(plain, "# Project") || strings.Contains(plain, "Branch") {
		t.Fatalf("dashboard kept a column header:\n%s", plain)
	}
	lines := strings.Split(view, "\n")
	for _, line := range lines {
		if strings.Contains(ansi.Strip(line), "Current project") && !strings.HasPrefix(ansi.Strip(line), hereGlyph()) {
			t.Fatalf("current project row is missing its marker: %q", line)
		}
	}
	if len(lines) != model.height {
		t.Fatalf("dashboard height = %d, want %d", len(lines), model.height)
	}
	for index, line := range lines {
		if width := ansi.StringWidth(line); width > model.width {
			t.Fatalf("line %d width = %d, want <= %d", index, width, model.width)
		}
	}
}

// treeLine draws one Tree row as the list does.
func treeLine(model dashboardModel, row item, index, width int) string {
	rows := model.rows()
	// Rows take their project from the list.
	if at := slices.IndexFunc(rows, func(listed item) bool { return listed.target == row.target }); at >= 0 {
		row.group = rows[at].group
	}
	return model.ledgerRow(row, index, true, true, width, model.ledgerLayout(width, rows))[0]
}

func TestCurrentRowsUseMarkerUnlessSelected(t *testing.T) {
	model := newDashboard("/repo")
	model.tab, model.width, model.height, model.index = tabTree, 100, 20, 1
	base := item{kind: "session", target: "%1", cwd: "/repo", title: "row", status: "done", seen: true}
	model.agents = []item{base}
	model.agentGit[base.cwd] = item{gitLoaded: true, branch: "main"}
	ordinary := []rune(ansi.Strip(treeLine(model, base, 0, model.width)))
	base.current = true
	current := []rune(ansi.Strip(treeLine(model, base, 0, model.width)))
	// Only the gutter's first cell changes.
	if string(current[0]) != hereGlyph() || string(current[1:]) != string(ordinary[1:]) || ordinary[0] != ' ' {
		t.Fatalf("current row changed beyond its marker: ordinary=%q current=%q", string(ordinary), string(current))
	}
	model.index = 0
	selected := []rune(ansi.Strip(treeLine(model, base, 0, model.width)))
	if string(selected[0]) != hereGlyph() || string(selected[1]) != cursorGlyph() {
		t.Fatalf("selected current row lost a marker: %q", string(selected))
	}
	base.current = false
	if selected := []rune(ansi.Strip(treeLine(model, base, 0, model.width))); selected[0] != ' ' || string(selected[1]) != cursorGlyph() {
		t.Fatalf("selected row lacks its cursor: %q", string(selected))
	}
	// Sessions rows share the cursor column.
	model.tab = tabSessions
	model.sessions = []item{{kind: "tmux-session", target: "dev", title: "dev", muxSessionID: "$1"}}
	if row := []rune(ansi.Strip(model.sessionRow(model.sessions[0], 0, model.width, sessionNameWidth(model.sessions)))); string(row[1]) != cursorGlyph() {
		t.Fatalf("selected session row lacks its cursor: %q", string(row))
	}
}

func TestTreeRowsRenderCompactGitPR(t *testing.T) {
	previousGlyphs, previousProfile := glyphMode, lipgloss.ColorProfile()
	defer func() {
		glyphMode = previousGlyphs
		lipgloss.SetColorProfile(previousProfile)
	}()
	glyphMode = glyphsASCII
	t.Setenv("JUMPMUX_PLAIN", "1")
	lipgloss.SetColorProfile(0)

	now := time.Now()
	git := item{gitLoaded: true, baseBranch: "release", committedAdded: 5, committedRemoved: 2, dirty: true, added: 3, removed: 1, hasConflict: true, isRebasing: true, ahead: 2, behind: 1, prNumber: 42, prState: "OPEN", prCheck: checkFailure}
	for _, test := range []struct {
		item item
		want string
	}{
		{item{}, "-"},
		{item{prNumber: 1, prState: "OPEN"}, "#1"},
		{item{prNumber: 2, prState: "OPEN", prCheck: checkFailure}, "#2 x"},
		{item{prNumber: 3, prDraft: true, prCheck: checkSuccess}, "#3 D +"},
		{item{prNumber: 4, prState: "MERGED", prCheck: checkFailure}, "#4 M"},
		{item{prNumber: 5, prState: "CLOSED", prCheck: checkFailure}, "#5 X"},
	} {
		if got := compactPRText(test.item, now); got != test.want {
			t.Errorf("compactPRText(%#v) = %q, want %q", test.item, got, test.want)
		}
	}

	// Agent and worktree rows share the compact Git and PR cells.
	agentModel := newDashboard("/repo")
	agentModel.width, agentModel.height = 140, 20
	agent := item{kind: "session", target: "%1", cwd: "/repo", title: "agent"}
	agentModel.agents = []item{agent}
	agentModel.agentGit[agent.cwd] = git
	agentPlain := ansi.Strip(treeLine(agentModel, agent, 1, agentModel.width))

	worktreeModel := newDashboard("/repo")
	worktreeModel.width, worktreeModel.height = 140, 20
	worktree := git
	worktree.kind, worktree.target, worktree.cwd, worktree.branch = "worktree", "/repo", "/repo", "feature"
	worktreeModel.worktrees = []item{worktree}
	worktreePlain := ansi.Strip(treeLine(worktreeModel, worktree, 1, worktreeModel.width))

	for name, row := range map[string]string{"agent": agentPlain, "worktree": worktreePlain} {
		for _, expected := range []string{"R", "*", "+3", "-1", "#42 x"} {
			if !strings.Contains(row, expected) {
				t.Errorf("%s row missing compact detail %q: %q", name, expected, row)
			}
		}
		for _, unexpected := range []string{"→release", "#42 O"} {
			if strings.Contains(row, unexpected) {
				t.Errorf("%s row kept rich detail %q: %q", name, unexpected, row)
			}
		}
		if ansi.StringWidth(row) != 140 {
			t.Errorf("%s row width = %d", name, ansi.StringWidth(row))
		}
	}

	failureModel := newDashboard("/repo")
	failureModel.width, failureModel.height = 140, 20
	failureModel.agents = []item{agent}
	failureModel.agentGit[agent.cwd] = item{gitLoaded: true, prNumber: 42, prState: "OPEN", prCheck: checkFailure}
	failureRow := treeLine(failureModel, agent, 1, failureModel.width)
	failureToken := dangerStyle.Render(dashboardIcon(checkFailureIcon, "x"))
	if strings.Count(failureRow, failureToken) != 1 || strings.Contains(failureRow, dangerStyle.Render("#42")) {
		t.Fatalf("failed CI danger styling was not confined to its PR token: %q", failureRow)
	}
}

func TestWorktreeAgentCellStatesAndPlainIcons(t *testing.T) {
	previous := glyphMode
	defer func() { glyphMode = previous }()
	glyphMode = glyphsNerd
	t.Setenv("JUMPMUX_PLAIN", "1")
	now := time.Now()
	for _, test := range []struct {
		name   string
		item   item
		loaded bool
		err    error
		want   string
	}{
		{name: "loading", want: spinnerFrame(now)},
		{name: "error", loaded: true, err: errors.New("unavailable"), want: "!"},
		{name: "empty", loaded: true, want: "-"},
		{name: "working", item: item{sessionTitle: "agent", status: "working", updated: now}, loaded: true, want: "W " + spinnerFrame(now) + " agent"},
		{name: "question", item: item{sessionTitle: "agent", status: "question", updated: now}, loaded: true, want: "? agent"},
		{name: "unseen", item: item{sessionTitle: "agent", status: "done", updated: now}, loaded: true, want: "D U agent"},
		{name: "seen", item: item{sessionTitle: "agent", status: "done", seen: true, updated: now}, loaded: true, want: "D agent"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := ansi.Strip(agentSummaryCell(test.item, 20, now, nil, test.loaded, test.err))
			if !strings.Contains(got, test.want) {
				t.Fatalf("Agent cell = %q, want %q", got, test.want)
			}
		})
	}
}

func TestAgentRowsFitNarrowWidthsWithNerdAndPlainIcons(t *testing.T) {
	previous := glyphMode
	defer func() { glyphMode = previous }()
	for _, test := range []struct {
		name  string
		plain string
	}{
		{name: "nerd"},
		{name: "plain", plain: "1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			glyphMode = glyphsNerd
			t.Setenv("JUMPMUX_PLAIN", test.plain)
			model := newDashboard("/repo")
			glyphMode = glyphsNerd
			model.width, model.height = 40, 12
			agent := item{kind: "session", target: "%1", cwd: "/repo", title: "agent"}
			model.agents = []item{agent}
			model.agentGit[agent.cwd] = item{gitLoaded: true, dirty: true, added: 1, prNumber: 42, prState: "OPEN", prCheck: checkFailure}
			for _, line := range model.renderTree(model.width, 3) {
				if got := ansi.StringWidth(line); got != model.width {
					t.Fatalf("narrow %s line width = %d, want %d: %q", test.name, got, model.width, line)
				}
			}
		})
	}
}

func TestAgentFilterAndPreviewIncludeSessionMetadata(t *testing.T) {
	model := newDashboard("/repo")
	model.agents = []item{{kind: "session", target: "%1", cwd: "/repo", title: "keep title", muxSessionName: "dev"}}
	model.query = "dev"
	if rows := model.rows(); len(rows) != 1 || rows[0].title != "keep title" {
		t.Fatalf("agent session filter changed Title or excluded row: %#v", rows)
	}
	writeFakeTmux(t, "printf '1\\t1\\noutput\\n'")
	preview := loadAgentPreview(model.agents[0], 1)().(previewMsg)
	if plain := ansi.Strip(strings.Join(preview.lines, "\n")); !strings.Contains(plain, "Pane dev") || strings.Contains(preview.title, "dev") {
		t.Fatalf("agent preview session metadata = title %q lines %q", preview.title, plain)
	}
}

func TestSelectedRowsPreserveGitStyle(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height = 120, 30
	worktree := item{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main", gitLoaded: true, dirty: true, added: 2}
	model.worktrees = []item{worktree}
	plainCell := compactGitStatusCell(worktree, 12, model.now, nil)
	for _, rows := range [][]item{nil, {{kind: "session", target: "%1", cwd: "/repo"}}} {
		model.agents = rows
		attachAgentsToWorktrees(model.worktrees, rows)
		row := treeLine(model, model.rows()[0], 0, model.width)
		// The Git cell keeps its own colors under the selection background.
		for _, span := range gitStatusSpans(worktree, model.now, true) {
			if styled := paint(span.style, span.text); styled != span.text && !strings.Contains(row, styled) {
				t.Fatalf("selected %s row lost Git styling %q: %q", model.rows()[0].kind, styled, row)
			}
		}
		if !strings.Contains(ansi.Strip(row), strings.TrimSpace(ansi.Strip(plainCell))) {
			t.Fatalf("selected row lacks the Git cell: %q", ansi.Strip(row))
		}
		backgroundPrefix := strings.SplitN(paint(lipgloss.NewStyle().Background(selectedColor), "probe"), "probe", 2)[0]
		if backgroundPrefix != "" && strings.Count(row, backgroundPrefix) < 3 {
			t.Fatalf("selected background is not continuous: %q", row)
		}
	}
}

func TestAgentJumpNumbersStopAtNineAndStayWithTheAgent(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height = 140, 35
	for index := range 11 {
		model.allAgents = append(model.allAgents, item{kind: "session", target: fmt.Sprintf("%%%d", index), cwd: fmt.Sprintf("/repo/%d", index), gitLoaded: true})
	}
	model.applyAgentScope()
	numbers := func() map[string]int {
		got := map[string]int{}
		for index, row := range model.rows() {
			got[row.target] = model.jumpNumber(row, index)
		}
		return got
	}
	got := numbers()
	for index := range 11 {
		want := index + 1
		if index >= 9 {
			want = 0
		}
		if number := got[fmt.Sprintf("%%%d", index)]; number != want {
			t.Fatalf("agent %d number = %d, want %d", index, number, want)
		}
	}
	// The ninth agent's row shows its digit in the gutter.
	for index, row := range model.rows() {
		if row.target == "%8" {
			if line := ansi.Strip(treeLine(model, row, index, model.width)); !strings.HasPrefix(line, "  9 ") && !strings.HasPrefix(line, " "+cursorGlyph()+"9 ") {
				t.Fatalf("ninth jump key = %q", line[:min(len(line), 8)])
			}
		}
	}
	// A closed agent frees its number for the next new agent; the others keep theirs.
	model.allAgents = append(slices.Clone(model.allAgents[1:]), item{kind: "session", target: "%new", cwd: "/repo/new"})
	model.applyAgentScope()
	// The freed number goes to the first agent without one.
	if got := numbers(); got["%1"] != 2 || got["%8"] != 9 || got["%9"] != 1 || got["%10"] != 0 || got["%new"] != 0 {
		t.Fatalf("numbers after a change = %v", got)
	}
}

func TestMouseClickChoosesRow(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height = 100, 30
	model.agents = []item{
		{kind: "session", target: "first", cwd: "/repo"},
		{kind: "session", target: "second", cwd: "/repo"},
	}
	// The list starts on line 1, under the header band.
	click := tea.MouseMsg{X: 5, Y: 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress}
	updated, cmd := model.Update(click)
	got := updated.(dashboardModel)
	if got.index != 1 || cmd == nil {
		t.Fatalf("single click did not select second row: %#v", got)
	}
	updated, cmd = got.Update(click)
	got = updated.(dashboardModel)
	if got.action != actionRunning || cmd == nil {
		t.Fatalf("double click did not start opening second row: %#v", got)
	}
	updated, cmd = got.Update(worktreeActionMsg{quit: true})
	if cmd == nil || updated.(dashboardModel).action != actionNone {
		t.Fatalf("successful double-click open did not quit: %#v", updated)
	}
}

func TestPreviewCommandsReturnUnstyledData(t *testing.T) {
	defer applyColorScheme(schemeDefault)
	applyColorScheme(schemeEmberforge)
	writeFakeTmux(t, "exit 1")
	agent := loadAgentPreview(item{kind: "session", target: "%1", pane: "%1", muxSessionName: "dev", prCheck: checkFailure, prFailedChecks: []string{"unit"}}, 1)().(previewMsg)
	for _, line := range agent.lines {
		if ansi.Strip(line) != line {
			t.Fatalf("agent preview command styled %q", line)
		}
	}
	for _, preview := range []previewData{
		sessionPreview(item{kind: "tmux-session", title: "inactive"}, 1),
		sessionPreview(item{kind: "tmux-session", title: "live", muxSessionID: "$1"}, 1),
	} {
		for _, line := range preview.lines {
			if ansi.Strip(line) != line {
				t.Fatalf("session preview command styled %q", line)
			}
		}
	}
}

func TestHiddenPreviewMouseDoesNotFocusPreview(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.previewOverride[tabTree] = 100, 30, -1
	footerY := 1 + model.tableHeight()
	for _, mouse := range []tea.MouseMsg{
		{X: 5, Y: footerY, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress},
		{X: 5, Y: footerY, Button: tea.MouseButtonWheelDown},
	} {
		updated, _ := model.Update(mouse)
		model = updated.(dashboardModel)
		if model.previewFocused || model.previewOverride[tabTree] != -1 {
			t.Fatalf("hidden preview handled footer mouse: %#v", model)
		}
	}
}

func TestWidePreviewClampXUsesSplitWidth(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 160, 24, tabTree
	line := strings.Repeat("x", 197) + "END"
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo"}}
	model.preview = previewData{target: "/repo", kind: "worktree", rightTitle: "Git Log", lines: []string{line}}
	// The preview gets the 45% beside the list: 72 columns, 69 inside its border.
	if got, want := model.clampX(1000), 200-69+1; !model.wideLayout() || model.previewRenderWidth() != 72 || got != want {
		t.Fatalf("wide preview clamp = %d, want %d", got, want)
	}
}

// The preview beside the list should pan far enough to show a long line's end.
func TestWidePreviewPansToLineEnd(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 160, 24, tabTree
	line := strings.Repeat("x", 197) + "END"
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo"}}
	model.preview = previewData{target: "/repo", kind: "worktree", lines: []string{line}}
	model.xOffset = model.clampX(1000)
	if preview := ansi.Strip(strings.Join(model.renderPreviewLines(model.previewRenderWidth(), model.contentHeight(), true), "\n")); !strings.Contains(preview, "END") {
		t.Fatalf("wide preview could not pan to end:\n%s", preview)
	}
}

func TestAsyncResultsStayInTheirView(t *testing.T) {
	model := newDashboard("/repo")
	model.agents = []item{{kind: "session", target: "agent", cwd: "/repo"}}
	model.previewRequest = 2
	updated, _ := model.Update(previewMsg(previewData{request: 1, target: "agent", title: "stale"}))
	model = updated.(dashboardModel)
	if model.preview.title == "stale" {
		t.Fatal("stale preview request was applied")
	}

	model.diff, model.diffRequest = true, 2
	updated, _ = model.Update(previewMsg(previewData{request: 2, target: "agent", title: "normal"}))
	model = updated.(dashboardModel)
	updated, _ = model.Update(diffMsg{request: 1, target: "agent", title: "stale diff"})
	model = updated.(dashboardModel)
	if model.preview.title != "" {
		t.Fatalf("wrong-mode async result was applied: %#v", model.preview)
	}
	updated, _ = model.Update(diffMsg{request: 2, target: "agent", title: "current diff"})
	if got := updated.(dashboardModel).preview.title; got != "current diff" {
		t.Fatalf("current diff = %q", got)
	}
}

func TestSmallTerminalAndFilterState(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height = 30, 5
	view := model.View()
	lines := strings.Split(view, "\n")
	if len(lines) != model.height {
		t.Fatalf("small view height = %d", len(lines))
	}
	for _, line := range lines {
		if width := ansi.StringWidth(line); width != model.width {
			t.Fatalf("small view width = %d", width)
		}
	}
	model.agents = []item{{kind: "session", target: "hidden", cwd: "/repo"}}
	updated, command := model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if command != nil || updated.(dashboardModel).action == actionRunning {
		t.Fatal("tiny terminal activated a hidden row")
	}

	model.width, model.height = 40, 10
	model.agents = []item{{kind: "session", target: "agent", cwd: "/repo", title: "Agent"}}
	for _, line := range strings.Split(model.View(), "\n") {
		if width := ansi.StringWidth(line); width > model.width {
			t.Fatalf("compact view width = %d", width)
		}
	}

	model.width, model.height = 100, 30
	model.query, model.queries[0] = "agent", "agent"
	updated, _ = model.switchTab(1)
	model = updated.(dashboardModel)
	if model.query != "" {
		t.Fatalf("Tree filter leaked to Sessions: %q", model.query)
	}
	updated, _ = model.switchTab(0)
	model = updated.(dashboardModel)
	if model.query != "agent" {
		t.Fatalf("agent filter was not restored: %q", model.query)
	}

	model.filter = true
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyTab})
	model = updated.(dashboardModel)
	if model.tab != tabSessions || model.filter {
		t.Fatalf("Tab did not leave Tree filtering for Sessions: tab %d filter %v", model.tab, model.filter)
	}
	model.filter = true
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyTab})
	model = updated.(dashboardModel)
	if model.tab != tabThreads || model.filter {
		t.Fatalf("Tab did not leave Sessions search for History: tab %d filter %v", model.tab, model.filter)
	}
}

func TestPreviewRefreshPreservesScroll(t *testing.T) {
	model := newDashboard("/repo")
	model.agents = []item{{kind: "session", target: "agent", cwd: "/repo"}}
	lines := make([]string, 60)
	model.preview = previewData{target: "agent", lines: lines}
	model.previewOffset, model.previewRequest = 4, 2
	updated, _ := model.Update(previewMsg(previewData{request: 2, target: "agent", lines: lines}))
	if got := updated.(dashboardModel).previewOffset; got != 4 {
		t.Fatalf("preview refresh reset offset to %d", got)
	}
}

func TestDashboardEmptyAndErrorStates(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height = 80, 24
	if view := ansi.Strip(model.View()); !strings.Contains(view, "Loading agents and worktrees") {
		t.Fatalf("missing loading state:\n%s", view)
	}
	model.agentsLoaded, model.worktreesLoaded = true, true
	if view := ansi.Strip(model.View()); !strings.Contains(view, "No agents or worktrees. Press c to start an agent") || strings.Contains(view, "Loading") {
		t.Fatalf("missing loaded-empty state:\n%s", view)
	}
	model.treeBoard = true
	if view := ansi.Strip(model.View()); !strings.Contains(view, "No live agents. Press v b to show the list.") {
		t.Fatalf("missing empty board state:\n%s", view)
	}
	model.scope = scopeSession
	if view := ansi.Strip(model.View()); !strings.Contains(view, "No agents in this tmux session. Press v s to show all.") {
		t.Fatalf("missing session-scoped empty state:\n%s", view)
	}
	model.scope, model.treeBoard = scopeAll, false
	model.query = "missing"
	if view := ansi.Strip(model.View()); !strings.Contains(view, "No matches for /missing. Esc clears search.") || !strings.Contains(view, "/missing  ") {
		t.Fatalf("missing filtered-empty state:\n%s", view)
	}
	model.agentErr = errors.New("tmux unavailable")
	if view := ansi.Strip(model.View()); !strings.Contains(view, "tmux unavailable") {
		t.Fatalf("missing source error:\n%s", view)
	}
}

func TestDashboardTextInputsAndGlobalQuit(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height = 40, 10
	model.agents = []item{{kind: "session", target: "one", cwd: "/repo"}, {kind: "session", target: "two", cwd: "/other"}}
	updated, command := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	model = updated.(dashboardModel)
	if !model.filter || !model.filterInputs[0].Focused() || command == nil {
		t.Fatalf("filter input was not focused: %#v", model.filterInputs[0])
	}
	updated, _ = model.Update(cursor.Blink())
	model = updated.(dashboardModel)
	if !model.filterInputs[0].Focused() {
		t.Fatal("text input did not receive its cursor message")
	}
	for _, key := range []tea.KeyMsg{{Type: tea.KeyRunes, Runes: []rune("éab")}, {Type: tea.KeyLeft}, {Type: tea.KeyDelete}} {
		updated, _ = model.Update(key)
		model = updated.(dashboardModel)
	}
	if model.query != "éa" || model.filterInputs[0].Position() != 2 {
		t.Fatalf("text input did not handle Unicode cursor/delete: %q at %d", model.query, model.filterInputs[0].Position())
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(dashboardModel)
	if model.filter || model.filterInputs[0].Focused() || model.queries[0] != "éa" {
		t.Fatalf("filter did not blur and persist: %#v", model)
	}

	for _, state := range []func(*dashboardModel){
		func(m *dashboardModel) { m.help = true },
		func(m *dashboardModel) { m.filter = true },
		func(m *dashboardModel) { m.action = actionRunning },
		func(m *dashboardModel) { m.diff = true },
	} {
		candidate := model
		state(&candidate)
		_, command = candidate.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		if command == nil {
			t.Fatal("Ctrl+C was not handled globally")
		}
	}
}

func TestDashboardOpenQuitsOnlyAfterSuccessfulJump(t *testing.T) {
	for _, test := range []struct {
		name string
		tab  int
		item item
	}{
		{"agent", tabTree, item{kind: "session", target: "%1", pane: "%1"}},
		{"worktree", tabTree, item{kind: "worktree", target: "/repo", cwd: "/repo"}},
		{"session", tabSessions, item{kind: "tmux-session", target: "dev"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			model := newDashboard("/repo")
			model.tab = test.tab
			switch test.item.kind {
			case "session":
				model.agents = []item{test.item}
			case "worktree":
				model.worktrees = []item{test.item}
			default:
				model.sessions = []item{test.item}
			}
			updated, command := model.executeAction(menuOpen)
			model = updated.(dashboardModel)
			if model.action != actionRunning || command == nil {
				t.Fatalf("open did not start asynchronously: %#v", model)
			}
			updated, quit := model.Update(worktreeActionMsg{quit: true, err: errors.New("stale target")})
			model = updated.(dashboardModel)
			if quit != nil || model.action != actionNone || model.err == nil {
				t.Fatalf("failed open closed dashboard: %#v", model)
			}

			model.action, model.err = actionRunning, nil
			updated, quit = model.Update(worktreeActionMsg{quit: true})
			if quit == nil || updated.(dashboardModel).action != actionNone {
				t.Fatalf("successful open did not quit: %#v", updated)
			}
		})
	}
}

func TestDashboardClipboardPasteRefreshesFilterPreview(t *testing.T) {
	previous, _ := clipboard.ReadAll()
	defer func() { _ = clipboard.WriteAll(previous) }()
	if err := clipboard.WriteAll("two"); err != nil {
		t.Skipf("clipboard unavailable: %v", err)
	}
	model := newDashboard("/repo")
	model.width, model.height, model.filter = 100, 30, true
	model.agents = []item{{kind: "session", target: "one", title: "one", cwd: "/repo"}, {kind: "session", target: "two", title: "two", cwd: "/repo"}}
	model.preview = previewData{target: "one", lines: []string{"old"}}
	model.filterInputs[0].SetValue("")
	model.filterInputs[0].Focus()
	updated, command := model.Update(textinput.Paste())
	model = updated.(dashboardModel)
	if model.query != "two" || model.index != 0 || !model.loading || model.previewRequest == 0 || command == nil {
		t.Fatalf("pasted filter did not refresh selection: query=%q index=%d loading=%v request=%d", model.query, model.index, model.loading, model.previewRequest)
	}
}

func TestDashboardBlocksNonSearchModalMouseAndClearsDoubleClick(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height = 100, 30
	model.agents = []item{{kind: "session", target: "one", cwd: "/repo"}, {kind: "session", target: "two", cwd: "/other"}}
	click := tea.MouseMsg{X: 5, Y: 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress}
	for _, state := range []func(*dashboardModel){
		func(m *dashboardModel) { m.help = true },
		func(m *dashboardModel) { m.action = actionRunning },
	} {
		candidate := model
		state(&candidate)
		updated, _ := candidate.Update(click)
		if got := updated.(dashboardModel).index; got != 0 {
			t.Fatalf("modal mouse changed selection to %d", got)
		}
	}
	model.agents = nil
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main"}, {kind: "worktree", target: "/feature", cwd: "/feature", branch: "feature"}}
	model.index, model.lastClickTarget, model.lastClickAt = 1, "/feature", time.Now()
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	model = updated.(dashboardModel)
	if model.lastClickTarget != "" || !model.lastClickAt.IsZero() {
		t.Fatal("opening removal confirmation retained double-click state")
	}
}

func TestDashboardPanelFocusAndHelpScroll(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 120, 20, tabTree
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main"}}
	// Outside the diff view the preview is one panel.
	model.preview = previewData{target: "/repo", title: "Status", lines: make([]string, 30), rightTitle: "Git Log", rightLines: make([]string, 30)}
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyShiftRight})
	if got := updated.(dashboardModel); got.panelFocus != panelLeft || got.hasRightPanel() {
		t.Fatal("Shift+→ focused a right panel outside the diff view")
	}
	model.diff, model.preview = true, previewData{target: "/repo", title: "WIP", lines: make([]string, 30), rightLines: make([]string, 30)}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyShiftRight})
	model = updated.(dashboardModel)
	if model.panelFocus != panelRight || !strings.Contains(ansi.Strip(model.View()), "▶ Files (30)") {
		t.Fatalf("diff Files panel was not focused: %d", model.panelFocus)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	model = updated.(dashboardModel)
	if model.rightOffset != 1 || model.diffOff != 0 {
		t.Fatalf("diff Files panel shared the left offset: %#v", model)
	}
	updated, _ = model.Update(tea.MouseMsg{X: 119, Y: 4, Button: tea.MouseButtonWheelDown})
	model = updated.(dashboardModel)
	if model.panelFocus != panelRight || model.rightOffset < 4 {
		t.Fatalf("mouse wheel did not choose right panel: %#v", model)
	}
	updated, _ = model.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	if got := updated.(dashboardModel).panelFocus; got != panelLeft {
		t.Fatalf("narrow layout focus = %d", got)
	}

	model = newDashboard("/repo")
	model.width, model.height, model.help = 40, 10, true
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	model = updated.(dashboardModel)
	if model.helpOffset == 0 || !strings.Contains(ansi.Strip(model.View()), "Help · Keys (") || !strings.Contains(ansi.Strip(model.View()), "j/k scroll") || !strings.Contains(ansi.Strip(model.View()), "q quit") {
		t.Fatalf("small help did not scroll with close guidance: %#v\n%s", model, model.View())
	}
	updated, _ = model.Update(tea.MouseMsg{X: 5, Y: 4, Button: tea.MouseButtonWheelDown})
	if got := updated.(dashboardModel).helpOffset; got <= model.helpOffset {
		t.Fatalf("help mouse wheel did not scroll: %d", got)
	}
}

func TestDashboardDiffOffsetsAndMinimumLayout(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.previewSize = 40, 10, 10
	model.agentsLoaded = true
	if lines := strings.Split(model.View(), "\n"); len(lines) != 10 {
		t.Fatalf("40x10 view rendered %d lines", len(lines))
	}

	model.width, model.height, model.diff = 100, 20, true
	model.preview = previewData{target: "/repo", lines: make([]string, 30)}
	model.scrollFocusedPanel(100)
	if model.diffOff != 13 {
		t.Fatalf("diff offset = %d, want 13", model.diffOff)
	}
	model.scrollFocusedPanel(-1)
	if model.diffOff != 12 {
		t.Fatalf("diff upward scroll stalled at %d", model.diffOff)
	}

	model.width, model.height, model.diff, model.action = 40, 10, false, actionAddWorktree
	footer := ansi.Strip(model.renderFooter(40))
	if !strings.Contains(footer, "↵ create") || !strings.Contains(footer, "esc cancel") || ansi.StringWidth(footer) != 40 {
		t.Fatalf("minimum-width add footer = %q", footer)
	}

	for _, test := range []struct {
		action dashboardAction
		want   []string
	}{
		{actionRemoveWorktree, []string{" No uncommitted changes", "The branch stays.", "↵ remove  esc cancel"}},
		{actionRemoveSession, []string{"Will kill tmux session dev.", "Configured entry stays in config.toml.", "↵ kill  esc cancel"}},
		{actionCleanupWorktree, []string{"Will remove stale record /feature.", "Other worktrees and the branch stay.", "↵ erase  esc cancel"}},
		{actionRemoveAgent, []string{"Will close Pi in tmux pane %7.", "Other panes and the worktree stay.", "close agent", "↵ close  esc cancel"}},
		{actionRebaseWorktree, []string{"Will rebase feature", "Commits may be rewritten.", "↵ rebase  esc cancel"}},
		{actionMergeWorktree, []string{"Will merge feature", "Needs clean worktrees; keeps it.", "↵ merge  esc cancel"}},
	} {
		model.action, model.actionTarget = test.action, item{branch: "feature", cwd: "/feature", title: "dev", pane: "%7"}
		model.removeChanges = &worktreeChanges{}
		view := ansi.Strip(model.View())
		for _, want := range test.want {
			if !strings.Contains(view, want) {
				t.Fatalf("40x10 %d confirmation omitted %q:\n%s", test.action, want, view)
			}
		}
		for _, line := range strings.Split(view, "\n") {
			if got := ansi.StringWidth(line); got != 40 {
				t.Fatalf("40x10 %d confirmation width = %d: %q", test.action, got, line)
			}
		}
		if got := len(strings.Split(view, "\n")); got != 10 {
			t.Fatalf("40x10 %d confirmation height = %d", test.action, got)
		}
	}

	model.width, model.action = 80, actionRemoveSession
	if view := ansi.Strip(model.View()); !strings.Contains(view, "Will kill tmux session dev.") || !strings.Contains(view, "Kill dev?") {
		t.Fatalf("80x10 confirmation remained clipped:\n%s", view)
	}
}

func TestDashboardCyclesSessionsTab(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height = 80, 20
	model.agents = []item{{kind: "session", target: "%1", cwd: "/repo"}}
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo"}}
	model.sessions = []item{{kind: "tmux-session", target: "dev", title: "dev", cwd: "/repo", sessionSource: "config"}, {kind: "tmux-session", target: "ops", title: "ops", cwd: "/ops", sessionSource: "config"}}
	for _, tab := range []int{tabThreads, tabSessions} {
		updated, _ := model.switchTab(tab)
		model = updated.(dashboardModel)
		if model.tab != tab {
			t.Fatalf("tab = %d, want %d", model.tab, tab)
		}
	}
	model.index = 1
	updated, _ := model.switchTab(tabTree)
	model = updated.(dashboardModel)
	updated, _ = model.switchTab(tabSessions)
	model = updated.(dashboardModel)
	if model.index != 1 || model.selectedTarget() != "ops" {
		t.Fatalf("session selection was not restored: index=%d target=%q", model.index, model.selectedTarget())
	}
}

func TestSessionFilters(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 100, 20, tabSessions
	model.sessions = []item{
		{kind: "tmux-session", target: "live", title: "live", muxSessionID: "$1"},
		{kind: "tmux-session", target: "configured", title: "configured", sessionSource: "config"},
		{kind: "tmux-session", target: "discovered", title: "discovered", sessionSource: "discovered"},
	}
	for filter, want := range map[sessionFilter][]string{
		sessionFilterAll:        {"live", "configured", "discovered"},
		sessionFilterLive:       {"live"},
		sessionFilterInactive:   {"configured", "discovered"},
		sessionFilterConfigured: {"configured"},
		sessionFilterDiscovered: {"discovered"},
	} {
		model.sessionFilter = filter
		rows := model.rows()
		got := make([]string, len(rows))
		for index := range rows {
			got[index] = rows[index].target
		}
		if !slices.Equal(got, want) {
			t.Fatalf("filter %s = %v, want %v", filter.label(), got, want)
		}
	}

	model.sessionFilter = sessionFilterAll
	for _, want := range []sessionFilter{sessionFilterLive, sessionFilterInactive, sessionFilterConfigured, sessionFilterDiscovered, sessionFilterAll} {
		updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyCtrlF})
		model = updated.(dashboardModel)
		if model.sessionFilter != want || !strings.Contains(ansi.Strip(model.modePill()), strings.ToLower(want.label())) {
			t.Fatalf("Ctrl+f filter = %s, want %s", model.sessionFilter.label(), want.label())
		}
	}
}

func TestSessionSearchFooterFits(t *testing.T) {
	for _, width := range []int{40, 60, 80, 100} {
		model := newDashboard("/repo")
		model.width, model.height, model.tab, model.filter, model.query = width, 20, tabSessions, true, "x"
		model.filterInputs[tabSessions].SetValue("x")
		model.sessions = []item{{kind: "tmux-session", target: "live", title: "live", muxSessionID: "$1"}}
		footer := ansi.Strip(model.renderFooter(width))
		if ansi.StringWidth(footer) != width || !strings.Contains(footer, " search  x") || !strings.Contains(footer, "esc clear") {
			t.Fatalf("width %d search footer = %q (%d cells)", width, footer, ansi.StringWidth(footer))
		}
		if width >= 60 && !strings.Contains(footer, "0 matches") {
			t.Fatalf("width %d search footer omits the count: %q", width, footer)
		}
	}
}

func TestSessionFootersShowActualBindings(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 180, 20, tabSessions
	model.sessions = []item{{kind: "tmux-session", target: "live", title: "live", muxSessionID: "$1"}}
	footer := ansi.Strip(model.renderFooter(model.width))
	for _, want := range []string{"↵ open", "^f filter", "^g grouped", "^r kill", "␣ actions", "^c quit"} {
		if !strings.Contains(footer, want) {
			t.Fatalf("session footer missing %q: %s", want, footer)
		}
	}
	if strings.Contains(footer, "^d") || strings.Contains(footer, "? keys") {
		t.Fatalf("session footer shows stale bindings: %s", footer)
	}
	// An inactive session cannot be killed, so the hint goes.
	model.sessions[0].muxSessionID = ""
	if footer = ansi.Strip(model.renderFooter(model.width)); strings.Contains(footer, "^r kill") {
		t.Fatalf("inactive session footer offers kill: %s", footer)
	}
}

func TestSearchAcceptsQuestionAndPreviewResizeKeys(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 100, 20, tabSessions
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'+'}})
	model = updated.(dashboardModel)
	if !model.filter || model.query != "+" {
		t.Fatalf("plus did not start Session search: filter=%v query=%q", model.filter, model.query)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	model = updated.(dashboardModel)
	if model.help || model.query != "+?" {
		t.Fatalf("question mark did not continue Session search: help=%v query=%q", model.help, model.query)
	}

	model = newDashboard("/repo")
	model.width, model.height, model.filter = 100, 20, true
	model.filterInputs[tabTree].Focus()
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	model = updated.(dashboardModel)
	if model.help || model.query != "?" {
		t.Fatalf("question mark did not enter filter: help=%v query=%q", model.help, model.query)
	}
}

func TestDashboardNavigationPreviewModesAndWideLayout(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // Ctrl+t saves the preview setting
	model := newDashboard("/repo")
	model.width, model.height = 80, 20
	model.agents = []item{{kind: "session", target: "one", cwd: "/repo"}, {kind: "session", target: "two", cwd: "/two"}}
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	model = updated.(dashboardModel)
	if model.index != 1 {
		t.Fatalf("G index = %d", model.index)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	model = updated.(dashboardModel)
	if model.index != 0 {
		t.Fatalf("g index = %d", model.index)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	if got := updated.(dashboardModel).tab; got != tabThreads {
		t.Fatalf("Shift+Tab tab = %d", got)
	}

	model = newDashboard("/repo")
	model.width, model.height, model.tab = 40, 12, tabSessions
	model.sessions = []item{{kind: "tmux-session", target: "dev", title: "dev", muxSessionID: "$1"}}
	if model.previewShown() || strings.Contains(ansi.Strip(model.View()), "── ") {
		t.Fatal("narrow dashboard showed the default preview")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	model = updated.(dashboardModel)
	if model.previewOverride[tabSessions] != 1 || !strings.Contains(ansi.Strip(model.View()), "── dev ") {
		t.Fatalf("Ctrl+t did not force a narrow preview: %#v\n%s", model.previewOverride, ansi.Strip(model.View()))
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	model = updated.(dashboardModel)
	if !model.actionMenu || model.filter {
		t.Fatalf("Space did not open actions before session search: %#v", model)
	}
	actions := model.actionMenuEntries()
	labels := make([]string, len(actions))
	for index := range actions {
		labels[index] = actions[index].label
	}
	actionLabels := strings.Join(labels, ",")
	if !strings.Contains(actionLabels, "open") || !strings.Contains(actionLabels, "kill session") || strings.Contains(actionLabels, "diff") {
		t.Fatalf("invalid session action menu: %s", actionLabels)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	model = updated.(dashboardModel)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	model = updated.(dashboardModel)
	if !model.filter || model.query != "g" {
		t.Fatalf("Sessions g did not search: %#v", model)
	}
	model.filter, model.query = false, ""
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}})
	model = updated.(dashboardModel)
	if !model.filter || model.query != "o" {
		t.Fatalf("Sessions lowercase o did not search: %#v", model)
	}
	model.filter, model.query = false, ""
	updated, command := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'O'}})
	model = updated.(dashboardModel)
	if model.action != actionRunning || command == nil {
		t.Fatalf("Sessions uppercase O did not start opening: %#v", model)
	}

	model = newDashboard("/repo")
	model.width, model.height, model.tab = 160, 20, tabTree
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main"}}
	model.preview = previewData{target: "/repo", kind: "worktree", title: "repo", lines: []string{"preview"}}
	view := ansi.Strip(model.View())
	if !model.wideLayout() || !strings.Contains(view, "main") || !strings.Contains(view, "│ repo › main") || !strings.Contains(view, "preview") {
		t.Fatalf("wide layout is not readable:\n%s", view)
	}
	// Below 160 columns the preview goes under the list.
	narrow := model
	narrow.width = 159
	if narrow.wideLayout() {
		t.Fatal("159 columns used the wide layout")
	}
	updated, _ = model.Update(tea.MouseMsg{X: 150, Y: 4, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if got := updated.(dashboardModel); !got.previewFocused {
		t.Fatal("wide preview click did not focus the preview")
	}
}

func TestSessionsReservedKeysAndPreviewPaging(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab, model.filter = 80, 20, tabSessions, true
	model.sessions = []item{{kind: "tmux-session", target: "dev", title: "dev", muxSessionID: "$1"}}
	model.filterInputs[tabSessions].Focus()

	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	model = updated.(dashboardModel)
	if model.help || model.query != "?" {
		t.Fatalf("Sessions ? was not inserted into search: %#v", model)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	model = updated.(dashboardModel)
	if model.actionMenu || model.query != "? " {
		t.Fatalf("Sessions Space was not inserted into search: %#v", model)
	}
	model.filter, model.query = false, ""
	model.filterInputs[tabSessions].SetValue("")
	model.preview = previewData{target: "dev", kind: "tmux-session", lines: make([]string, 100)}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	model = updated.(dashboardModel)
	if model.previewOffset != model.previewVisibleHeight() {
		t.Fatalf("PgDn offset = %d, want %d", model.previewOffset, model.previewVisibleHeight())
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	model = updated.(dashboardModel)
	if model.action != actionNone {
		t.Fatalf("Ctrl+D action = %d, want paging only", model.action)
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	model = updated.(dashboardModel)
	if model.action != actionRemoveSession {
		t.Fatalf("Ctrl+r action = %d, want remove session", model.action)
	}
	updated, command := model.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	model = updated.(dashboardModel)
	if model.action != actionRemoveSession || command != nil {
		t.Fatalf("Ctrl+r confirmed Session removal: action=%d command=%v", model.action, command != nil)
	}
	updated, command = model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(dashboardModel)
	if model.action != actionRunning || command == nil {
		t.Fatalf("Enter did not confirm Session removal: action=%d command=%v", model.action, command != nil)
	}
}

func TestSessionSearchClearsActionErrorAndSupportsMouse(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab, model.filter = 80, 20, tabSessions, true
	model.sessions = []item{{kind: "tmux-session", target: "one", title: "one"}, {kind: "tmux-session", target: "two", title: "two"}}
	model.filterInputs[tabSessions].Focus()
	model.err = errors.New("old action failed")

	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")})
	model = updated.(dashboardModel)
	if model.err != nil || model.query != "o" {
		t.Fatalf("search input = query %q, err %v", model.query, model.err)
	}
	updated, _ = model.Update(tea.MouseMsg{X: 3, Y: 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	model = updated.(dashboardModel)
	if model.index != 1 {
		t.Fatalf("search mouse selection index = %d", model.index)
	}
	x := model.tabHitboxes()[tabTree][0]
	updated, _ = model.Update(tea.MouseMsg{X: x, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if got := updated.(dashboardModel); got.tab != tabTree || got.filter {
		t.Fatalf("search tab click did not leave search: tab %d filter %v", got.tab, got.filter)
	}
}

func TestWideWorktreePreviewListsCommitsUnderStatus(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 160, 24, tabTree
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main"}}
	model.preview = previewData{target: "/repo", kind: "worktree", title: "main", lines: []string{"status"}, rightTitle: "Git Log", rightLines: []string{"abc123\t1 minute ago\tcommit"}}
	if !model.wideLayout() || model.hasRightPanel() {
		t.Fatalf("wide worktree preview: wide %v, split %v", model.wideLayout(), model.hasRightPanel())
	}
	if view := ansi.Strip(model.View()); !strings.Contains(view, "status") || !strings.Contains(view, "Recent commits") || !strings.Contains(view, "commit") {
		t.Fatalf("wide worktree preview:\n%s", view)
	}
	updated, _ := model.Update(tea.MouseMsg{X: 150, Y: 4, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	model = updated.(dashboardModel)
	if !model.previewFocused || model.panelFocus != panelLeft {
		t.Fatalf("wide preview focus = preview:%v panel:%d", model.previewFocused, model.panelFocus)
	}
}

func TestDashboardFocusAndReducedMotion(t *testing.T) {
	model := newDashboard("/repo")
	model.agentsInFlight, model.worktreesInFlight, model.sessionsInFlight = false, false, false
	updated, command := model.Update(tea.BlurMsg{})
	model = updated.(dashboardModel)
	if model.focused || command != nil {
		t.Fatalf("blur state = focused:%v command:%v", model.focused, command)
	}
	updated, command = model.Update(tickMsg(time.Now()))
	model = updated.(dashboardModel)
	if model.focused || command == nil || model.agentsInFlight || model.worktreesInFlight || model.sessionsInFlight {
		t.Fatalf("blurred refresh launched work: %#v", model)
	}
	updated, command = model.Update(dashboardDataMsg(dashboardData{agents: []item{{kind: "session", target: "agent", cwd: "/repo"}}}))
	model = updated.(dashboardModel)
	if model.agentGitInFlight || command != nil {
		t.Fatalf("blurred agent update launched Git refresh: %#v", model)
	}
	updated, command = model.Update(worktreeDataMsg{stage: worktreeListStage, generation: model.worktreeGeneration, worktrees: []item{{kind: "worktree", target: "/repo", cwd: "/repo"}}})
	model = updated.(dashboardModel)
	if model.worktreesInFlight || command != nil {
		t.Fatalf("blurred worktree result launched detail refresh: %#v", model)
	}
	updated, command = model.Update(tea.FocusMsg{})
	model = updated.(dashboardModel)
	if !model.focused || command == nil || !model.agentsInFlight || !model.worktreesInFlight || !model.sessionsInFlight {
		t.Fatalf("focus did not refresh immediately: %#v", model)
	}
	t.Setenv("JUMPMUX_REDUCED_MOTION", "1")
	if spinnerFrame(time.Now()) != "·" {
		t.Fatal("reduced motion spinner animates")
	}
}

func TestDashboardWidthAndUnicodeSafety(t *testing.T) {
	for _, width := range []int{40, 60, 80, 100, 140, 160} {
		model := newDashboard("/repo")
		model.width, model.height = width, 18
		model.agents = []item{{kind: "session", target: "one", cwd: "/repo/表", title: "e\u0301 🚀 表", gitLoaded: true}}
		for _, line := range strings.Split(model.View(), "\n") {
			if got := ansi.StringWidth(line); got != width {
				t.Fatalf("width %d line width = %d", width, got)
			}
		}
		footer := ansi.Strip(model.renderFooter(width))
		if ansi.StringWidth(footer) != width || strings.Contains(footer, "BROWSE") {
			t.Fatalf("width %d footer = %q", width, footer)
		}
	}
}

func TestStatusBarPillNamesTheMode(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height = 100, 20
	if footer := ansi.Strip(model.renderFooter(model.width)); !strings.HasPrefix(footer, "  all ") {
		t.Fatalf("default pill: footer=%q", footer)
	}

	if state := model.refreshState(); state != "refreshing" || !strings.Contains(ansi.Strip(model.renderHeader(model.width)), "refreshing") {
		t.Fatalf("initial refresh state = %q", state)
	}
	model.agentsLoaded = true
	model.agentsRefreshed = model.now
	if state := model.refreshState(); state != "" {
		t.Fatalf("background refresh state = %q", state)
	}
	model.agentsInFlight = false
	if header := ansi.Strip(model.renderHeader(model.width)); strings.Contains(header, "updated") || strings.Contains(header, "refreshing") {
		t.Fatalf("healthy refresh rendered: %q", header)
	}
	model.now = model.now.Add(staleThreshold + time.Second)
	if state := model.refreshState(); state != "stale" {
		t.Fatalf("old refresh state = %q", state)
	}

	// The mode is in the status bar, never the header, at every width.
	model.filter = true
	for _, width := range []int{100, 40} {
		if footer, header := ansi.Strip(model.renderFooter(width)), ansi.Strip(model.renderHeader(width)); !strings.HasPrefix(footer, "  / ") || strings.Contains(header, " / ") {
			t.Fatalf("search pill at %d: header=%q footer=%q", width, header, footer)
		}
	}
	model.filter = false
	for pill, set := range map[string]func(*dashboardModel){
		"needs you": func(m *dashboardModel) { m.treeLens = lensNeeds },
		"board":     func(m *dashboardModel) { m.treeBoard = true },
		"error":     func(m *dashboardModel) { m.err = errors.New("boom") },
		"close":     func(m *dashboardModel) { m.action, m.actionTarget = actionRemoveAgent, item{pane: "%1"} },
		"remove": func(m *dashboardModel) {
			m.action, m.actionTarget = actionRemoveWorktree, item{kind: "worktree", branch: "x"}
		},
		"reply": func(m *dashboardModel) { m.action = actionQuickPrompt },
	} {
		candidate := model
		set(&candidate)
		if footer := ansi.Strip(candidate.renderFooter(100)); !strings.HasPrefix(footer, "  "+pill+" ") {
			t.Errorf("pill %q: footer = %q", pill, footer)
		}
	}
}

func TestHelpGroupsKeysAndLeadsWithCurrentTab(t *testing.T) {
	for tab, title := range []string{"Tree tab", "Sessions tab", "History tab"} {
		model := newDashboard("/repo")
		model.width, model.height, model.tab, model.help = 80, 30, tab, true
		lines := model.helpLines()
		if first := ansi.Strip(lines[0]); !strings.Contains(first, title) || !strings.Contains(first, "current tab") {
			t.Fatalf("tab %d help starts with %q", tab, first)
		}
		column := -1
		for _, line := range lines {
			plain := ansi.Strip(line)
			if ansi.StringWidth(plain) > model.width-2 {
				t.Fatalf("help line wider than the panel: %q", plain)
			}
			// Rows indent three spaces; their descriptions share one column.
			if strings.HasPrefix(plain, "   ") {
				start := 3 + strings.Index(plain[3:], "  ")
				description := start + len(plain[start:]) - len(strings.TrimLeft(plain[start:], " "))
				if column >= 0 && ansi.StringWidth(plain[:description]) != column {
					t.Fatalf("misaligned help row %q", plain)
				}
				column = ansi.StringWidth(plain[:description])
			}
		}
	}

	model := newDashboard("/repo")
	model.width, model.height, model.help = 150, 44, true
	view := ansi.Strip(model.View())
	if !strings.Contains(view, "Help · Keys ") || strings.Contains(view, "j/k scroll") {
		t.Fatalf("wide help should fit without scrolling:\n%s", view)
	}
	for _, section := range []string{"Tree tab", "Sessions tab", "History tab", "Everywhere", "Preview and diff", "Mouse"} {
		if !strings.Contains(view, section) {
			t.Fatalf("help lacks the %q section:\n%s", section, view)
		}
	}
	// Sections balance by length, so which one heads the right column may change.
	got := ansi.Strip(model.helpLines()[0])
	right := slices.ContainsFunc([]string{"Sessions tab", "History tab", "Everywhere", "Preview and diff", "Mouse"}, func(title string) bool { return strings.Contains(got, title) })
	if !strings.Contains(got, "Tree tab") || !right {
		t.Fatalf("wide help did not use two columns: %q", got)
	}
}

func TestPreviewToggleKeys(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // the toggle saves the preview setting
	press := func(model dashboardModel, msg tea.KeyMsg) dashboardModel {
		updated, _ := model.Update(msg)
		return updated.(dashboardModel)
	}
	// On Tree, v opens the view card; Ctrl+t toggles the preview.
	model := newDashboard("/repo")
	model.width, model.height = 120, 30
	shown := model.previewShown()
	if viewMenu := press(model, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'v'}}); viewMenu.previewShown() != shown || !viewMenu.actionMenu || viewMenu.menu != menuKindView {
		t.Fatal("v toggled the preview instead of opening the view card")
	}
	if press(model, tea.KeyMsg{Type: tea.KeyCtrlT}).previewShown() == shown {
		t.Fatal("Ctrl+t did not toggle the Tree preview")
	}
	// Ctrl+t toggles while searching, without touching the query.
	for _, tab := range []int{tabTree, tabSessions} {
		model := newDashboard("/repo")
		model.width, model.height, model.tab = 120, 30, tab
		model.filter, model.query = true, "ju"
		model.filterInputs[tab].SetValue("ju")
		model.filterInputs[tab].Focus()
		shown := model.previewShown()
		model = press(model, tea.KeyMsg{Type: tea.KeyCtrlT})
		if model.previewShown() == shown || model.query != "ju" || model.filterInputs[tab].Value() != "ju" {
			t.Fatalf("tab %d: Ctrl+t while searching: preview %v -> %v, query %q", tab, shown, model.previewShown(), model.filterInputs[tab].Value())
		}
	}
	// On Sessions, v is a search letter.
	model = newDashboard("/repo")
	model.width, model.height, model.tab = 120, 30, tabSessions
	shown = model.previewShown()
	if model = press(model, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'v'}}); model.query != "v" || model.previewShown() != shown {
		t.Fatalf("Sessions v: query %q, preview %v -> %v", model.query, shown, model.previewShown())
	}
}

func TestDashboardFooterAndHeaderWidths(t *testing.T) {
	for _, width := range []int{40, 60, 100, 120} {
		model := newDashboard("/repo")
		model.width, model.height, model.tab = width, 20, tabTree
		model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main", prNumber: 42}}
		footer := ansi.Strip(model.renderFooter(width))
		for _, expected := range []string{"␣ actions", "? keys", "↵ open shell"} {
			if !strings.Contains(footer, expected) {
				t.Fatalf("width %d footer missing %q: %s", width, expected, footer)
			}
		}
		if width >= 100 && !strings.Contains(footer, "d diff") {
			t.Fatalf("width %d footer missing d diff: %s", width, footer)
		}
		// The pull request is a Space action, not a hint.
		if strings.Contains(footer, "pull request") || ansi.StringWidth(footer) != width {
			t.Fatalf("width %d footer = %q (%d cells)", width, footer, ansi.StringWidth(footer))
		}
		if header := ansi.Strip(model.renderHeader(width)); ansi.StringWidth(header) != width || !strings.Contains(header, "Tree") {
			t.Fatalf("width %d header = %q", width, header)
		}
		model.err = errors.New("something went wrong")
		footer = ansi.Strip(model.renderFooter(width))
		if !strings.Contains(footer, "Something went w") || !strings.Contains(footer, "esc dismiss") || ansi.StringWidth(footer) != width {
			t.Fatalf("width %d error footer = %q", width, footer)
		}
	}

	model := newDashboard("/repo")
	model.width, model.height = 100, 20
	model.agents = []item{{kind: "session", target: "one", cwd: "/repo"}}
	updated, _ := model.Update(tea.MouseMsg{X: 0, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if updated.(dashboardModel).tab != 0 {
		t.Fatal("blank header space switched tabs")
	}
	// Each tab's hitbox covers its name in the header.
	header := ansi.Strip(model.renderHeader(model.width))
	for tab, box := range model.tabHitboxes() {
		if got := header[box[0]:box[1]]; got != tabNames[tab] {
			t.Fatalf("tab %d hitbox covers %q", tab, got)
		}
	}
	for _, tab := range []int{tabSessions, tabThreads, tabTree} {
		// Labels change width with the selected tab, so read the hitboxes again.
		hitboxes := model.tabHitboxes()
		updated, _ = model.Update(tea.MouseMsg{X: hitboxes[tab][0], Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		model = updated.(dashboardModel)
		if model.tab != tab {
			t.Fatalf("tab %d hitbox did not use rendered label", tab)
		}
	}
}

func TestDiffViewColorsHunksAndListsFiles(t *testing.T) {
	previousProfile := lipgloss.ColorProfile()
	defer func() {
		lipgloss.SetColorProfile(previousProfile)
		applyColorScheme(schemeDefault)
	}()
	lipgloss.SetColorProfile(0)
	applyColorScheme(schemeDefault)
	for line, style := range map[string]lipgloss.Style{"+new": addedStyle, "-old": removedStyle, "+++ b/x": diffHeadStyle, "@@ -1 +1 @@": diffHeadStyle, "context": textStyle} {
		if got := colorDiff(line); got != style.Render(line) {
			t.Fatalf("colorDiff(%q) = %q", line, got)
		}
	}

	model := newDashboard("/repo")
	model.width, model.height, model.diff, model.loading = 100, 20, true, true
	if view := ansi.Strip(model.View()); !strings.Contains(view, "Loading diff…") {
		t.Fatalf("loading diff view:\n%s", view)
	}
	model.loading = false
	model.preview = previewData{target: "/repo", title: "WIP: feature +1 -1", lines: []string{"diff --git a/x b/x", "@@ -1 +1 @@", "-old", "+new\x1b]52;c;evil\a"}, rightLines: []string{" M x"}}
	view := model.View()
	plain := ansi.Strip(view)
	for _, want := range []string{"WIP: feature +1 -1", "-old", "+new", "Files (1)", " M x", "q/Esc close"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("diff view missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(view, "\x1b]52") {
		t.Fatal("diff view passed a terminal control sequence through")
	}
	lines := strings.Split(plain, "\n")
	if len(lines) != 20 {
		t.Fatalf("diff view height = %d", len(lines))
	}
	for _, line := range lines {
		if width := ansi.StringWidth(line); width != 100 {
			t.Fatalf("diff view width = %d: %q", width, line)
		}
	}
}

func TestAgentsSharingAWorktreeAreDistinguishable(t *testing.T) {
	first := item{kind: "session", target: "%1", pane: "%1", cwd: "/repo", title: "π - repo", status: "working", muxSessionName: "dev", muxWindowIndex: "2", muxWindowName: "editor", paneIndex: "0"}
	second := item{kind: "session", target: "%2", pane: "%2", cwd: "/repo", title: "π - repo", status: "done", seen: true, muxSessionName: "dev", muxWindowIndex: "2", muxWindowName: "editor", paneIndex: "1"}
	unique := item{kind: "session", target: "%3", pane: "%3", cwd: "/repo", title: "named", muxSessionName: "dev", muxWindowIndex: "3", paneIndex: "0"}

	model := newDashboard("/repo")
	model.width = 120
	model.agents = []item{first, second, unique}
	// Agents sharing a window add the pane index; an agent alone in its window does not.
	for index, want := range []string{"dev:2.0", "dev:2.1", "dev:3"} {
		if got := model.agentWhere(model.agents[index], true); got != want {
			t.Fatalf("agentWhere(%s) = %q, want %q", model.agents[index].target, got, want)
		}
	}
	// The preview names the pane of the selected agent.
	if meta := ansi.Strip(model.previewMeta(second)); !strings.Contains(meta, "dev:2.1 (editor)") {
		t.Fatalf("agent preview meta has no pane locator: %q", meta)
	}

	// Narrow rows of agents with one title and one state differ by jump number.
	long := []item{first, second}
	for index := range long {
		long[index].title = "π - fix multi agent locator truncation"
		long[index].status, long[index].seen = "done", true
	}
	model.allAgents = long
	model.applyAgentScope()
	model.width = 80
	model.agentGit["/repo"] = item{gitLoaded: true, branch: "feature/multi-agent-locator", committedAdded: 120, committedRemoved: 40, ahead: 2, prNumber: 123}
	firstRow := ansi.Strip(treeLine(model, long[0], 0, model.width))
	secondRow := ansi.Strip(treeLine(model, long[1], 1, model.width))
	if firstRow[2:] == secondRow[2:] || ansi.StringWidth(firstRow) != 80 {
		t.Fatalf("narrow agent rows are indistinguishable:\n%q\n%q", firstRow, secondRow)
	}

	worktrees := []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main", gitLoaded: true}}
	attachAgentsToWorktrees(worktrees, []item{first, second})
	if len(worktrees[0].agents) != 2 || worktrees[0].sessionTitle != first.title {
		t.Fatalf("worktree agents = %#v", worktrees[0])
	}
	for _, width := range []int{9, 40} {
		if cell := ansi.Strip(agentSummaryCell(worktrees[0], width, time.Now(), nil, true, nil)); !strings.Contains(cell, " +1") {
			t.Fatalf("worktree agent cell at width %d hides extra agents: %q", width, cell)
		}
	}
	preview := ansi.Strip(strings.Join(worktreePreview(worktrees[0], 1).lines, "\n"))
	for _, want := range []string{"Agents  2", "· 2.0 (editor)", "· 2.1 (editor)"} {
		if !strings.Contains(preview, want) {
			t.Fatalf("worktree preview missing %q:\n%s", want, preview)
		}
	}

	// Git status must follow all metadata rows, including one line per agent,
	// and refreshing the preview must not drop or duplicate lines.
	worktreeModel := newDashboard("/repo")
	worktreeModel.width, worktreeModel.height, worktreeModel.tab = 100, 30, tabTree
	worktreeModel.worktrees = worktrees
	worktreeModel.requestPreview(worktrees[0])
	updated, _ := worktreeModel.Update(worktreeStatusMsg{request: worktreeModel.previewRequest, target: "/repo", status: " M changed.go"})
	worktreeModel = updated.(dashboardModel)
	worktreeModel.requestPreview(worktrees[0])
	lines := ansi.Strip(strings.Join(worktreeModel.preview.lines, "\n"))
	if !strings.Contains(lines, "State") || !strings.Contains(lines, "Mux") || strings.Count(lines, "M changed.go") != 1 {
		t.Fatalf("multi-agent worktree preview lost or repeated lines:\n%s", lines)
	}

	attachAgentsToWorktrees(worktrees, []item{first})
	if cell := ansi.Strip(agentSummaryCell(worktrees[0], 40, time.Now(), nil, true, nil)); strings.Contains(cell, " +") {
		t.Fatalf("single agent shows an extra count: %q", cell)
	}

	for _, tc := range []struct {
		agent             item
		locator, location string
	}{
		{second, "2.1 (editor)", "dev:2.1 (editor)"},
		{item{pane: "%9", muxWindowName: "editor", muxSessionName: "dev"}, "%9", "dev:%9"},
		{item{muxWindowIndex: "4", muxSessionName: "dev"}, "4", "dev:4"},
		{item{pane: "%9", muxWindowIndex: "4", paneIndex: "2"}, "4.2", ""},
		{item{muxSessionName: "dev"}, "", "dev"},
	} {
		if got := paneLocator(tc.agent); got != tc.locator {
			t.Fatalf("paneLocator(%#v) = %q, want %q", tc.agent, got, tc.locator)
		}
		if got := paneLocation(tc.agent); got != tc.location {
			t.Fatalf("paneLocation(%#v) = %q, want %q", tc.agent, got, tc.location)
		}
	}

	writeFakeTmux(t, "printf '1\\t1\\noutput\\n'")
	agentPreview := loadAgentPreview(second, 1)().(previewMsg)
	if len(agentPreview.lines) == 0 || agentPreview.lines[0] != "Pane dev:2.1 (editor)" {
		t.Fatalf("agent preview pane line = %q", agentPreview.lines)
	}
}

func TestAgentsOutsideTheLaunchSessionShowWhereTheyRun(t *testing.T) {
	// The launch session was renamed after start; its ID still matches.
	home := item{kind: "session", target: "%1", pane: "%1", cwd: "/repo", title: "π - repo", muxSessionID: "$1", muxSessionName: "renamed", muxWindowIndex: "2", paneIndex: "0"}
	away := item{kind: "session", target: "%2", pane: "%2", cwd: "/labs", title: "π - labs", muxSessionID: "$2", muxSessionName: "labs", muxWindowIndex: "4", muxWindowName: "helm", paneIndex: "1"}
	twin := away
	twin.target, twin.pane, twin.paneIndex = "%3", "%3", "2"
	infra := item{kind: "session", target: "%4", pane: "%4", cwd: "/infra", title: "π - infra", muxSessionID: "$3", muxSessionName: "infrastructure-live", muxWindowIndex: "1", paneIndex: "0"}

	model := newDashboard("/repo")
	model.launchSessionID = "$1"
	model.agents = []item{home, away, infra}
	// Every agent shows where it runs, the launch session included.
	for _, tc := range []struct {
		agent item
		want  string
	}{
		{home, "renamed:2"},
		// A session named after the project shows only its window.
		{away, ":4"},
		{infra, "infrastructure-live:1"},
		{item{target: "%9"}, "-"},
		{item{target: "%9", muxSessionName: "dev"}, "dev"},
	} {
		if got := model.agentWhere(tc.agent, true); got != tc.want {
			t.Fatalf("agentWhere(%s) = %q, want %q", tc.agent.target, got, tc.want)
		}
	}
	// Long session names are shortened visibly and keep the window.
	for width, want := range map[int]string{30: "infrastructure-live:1", 12: "infrastru…:1", 2: "…:1"} {
		if got := fitWhere("infrastructure-live:1", width); got != want {
			t.Fatalf("fitWhere(%d) = %q, want %q", width, got, want)
		}
	}

	// Two agents in one window of another session are told apart by pane.
	model.agents = []item{home, away, twin}
	if got := model.agentWhere(twin, true); got != ":4.2" || model.agentWhere(twin, false) != "labs:4.2" {
		t.Fatalf("colliding agent in another session = %q", got)
	}
	// Untrusted session names cannot inject terminal sequences.
	unsafe := away
	unsafe.muxSessionName = "x\x1b]52;c;evil\a"
	if got := model.agentWhere(unsafe, false); strings.Contains(got, "\x1b") {
		t.Fatalf("where passed a control sequence: %q", got)
	}

	// The filter matches the tag as shown.
	model.agents = []item{home, away, infra}
	for query, want := range map[string]int{"@labs": 1, "labs:4": 1, "labs": 1, "@renamed": 1} {
		model.query = query
		if got := len(model.rows()); got != want {
			t.Fatalf("filter /%s = %d rows, want %d", query, got, want)
		}
	}
	model.query = ""

	// Every rendered line keeps the terminal width, with and without the preview.
	model.agentsLoaded, model.height = true, 24
	for _, width := range []int{60, 80, 140, 180} {
		for _, preview := range []bool{true, false} {
			model.width, model.previewEnabled[tabTree] = width, preview
			for _, line := range strings.Split(ansi.Strip(model.View()), "\n") {
				if got := ansi.StringWidth(line); got != width {
					t.Fatalf("view line width at %d (preview %t) = %d: %q", width, preview, got, line)
				}
			}
		}
	}
}

func TestAgentRowsLeadWithTheTitleAndKeepWhere(t *testing.T) {
	home := "/home/tester"
	t.Setenv("HOME", home)
	inHome := item{kind: "session", target: "%1", cwd: home, title: "optimize the skill", muxSessionID: "$1", muxSessionName: "scratch", muxWindowIndex: "2"}
	inRepo := item{kind: "session", target: "%2", cwd: "/src/labs__worktrees/feat-x", title: "a long first prompt that needs more room than a narrow table has", muxSessionID: "$2", muxSessionName: "infrastructure-live", muxWindowIndex: "1"}
	model := newDashboard("/repo")
	model.agents = []item{inHome, inRepo}
	model.agentGit[inRepo.cwd] = item{gitLoaded: true, branch: "feat/x", prNumber: 7, prState: "OPEN", dirty: true, added: 3}
	model.agentGit[home] = item{gitLoaded: true}

	if got := agentProject(inHome) + " " + agentProject(inRepo); got != "~ labs" {
		t.Fatalf("projects = %q", got)
	}
	// The branch is the real one, never the directory name.
	if got := agentBranch(model.gitItem(inHome)) + " " + agentBranch(model.gitItem(inRepo)); got != "- feat/x" {
		t.Fatalf("branches = %q", got)
	}

	// Columns leave in a fixed order as the list narrows: Git below 112, PR
	// below 72, where the project moves into the title; below 52 the title goes.
	for _, tc := range []struct {
		width                   int
		project, git, pr, title bool
		inline                  bool
	}{
		{140, true, true, true, true, false},
		{100, true, false, true, true, false},
		{66, false, false, false, true, true},
		{50, false, false, false, false, false},
		{40, false, false, false, false, false},
	} {
		c := model.ledgerLayout(tc.width, model.rows())
		if (c.project > 0) != tc.project || (c.git > 0) != tc.git || (c.pr > 0) != tc.pr || (c.title > 0) != tc.title || c.inlineProject != tc.inline || c.branch == 0 {
			t.Errorf("layout at %d = %+v", tc.width, c)
		}
		for index, row := range model.rows() {
			line := ansi.Strip(model.ledgerRow(row, index, true, true, tc.width, c)[0])
			if got := ansi.StringWidth(line); got != tc.width {
				t.Errorf("row width at %d = %d: %q", tc.width, got, line)
			}
		}
	}

	// Rows go project, branch, title, Git, PR, age.
	row := ansi.Strip(treeLine(model, inRepo, 0, 140))
	if project, branch, title, pr := strings.Index(row, "labs"), strings.Index(row, "feat/x"), strings.Index(row, "a long first prompt"), strings.Index(row, "#7"); project < 0 || branch < project || title < branch || pr < title {
		t.Fatalf("wide agent row = %q", row)
	}
	if got := fitCell("change-management-app", 12); got != "change-man…" {
		t.Fatalf("cut project = %q", got)
	}
	// A cut title says so, and a narrow row names the project inline.
	if row := ansi.Strip(treeLine(model, inRepo, 0, 60)); !strings.Contains(row, "…") || !strings.Contains(row, "labs · ") {
		t.Fatalf("narrow agent row = %q", row)
	}
	// A long branch keeps its distinct end.
	if got := headEllipsis("feature/very-long-branch-name", 12); got != "…branch-name" {
		t.Fatalf("cut branch = %q", got)
	}
}

func TestSelectionKeepsItsPositionWhenTheSelectedRowCloses(t *testing.T) {
	agent := func(target string) item {
		return item{kind: "session", target: target, pane: target, cwd: "/repo", title: target}
	}
	model := newDashboard("/repo")
	model.agents = []item{agent("%1"), agent("%2"), agent("%3"), agent("%4")}
	model.allAgents = model.agents
	model.index = 2

	updated, _ := model.Update(dashboardDataMsg{agents: []item{agent("%1"), agent("%2"), agent("%4")}})
	if model = updated.(dashboardModel); model.index != 2 || model.agents[model.index].target != "%4" {
		t.Fatalf("closed row moved the cursor to %d", model.index)
	}
	// The last row closing selects the new last row.
	updated, _ = model.Update(dashboardDataMsg{agents: []item{agent("%1"), agent("%2")}})
	if model = updated.(dashboardModel); model.index != 1 {
		t.Fatalf("closed last row moved the cursor to %d", model.index)
	}
	// A row that still exists is followed wherever it moves.
	updated, _ = model.Update(dashboardDataMsg{agents: []item{agent("%2"), agent("%5"), agent("%1")}})
	if model = updated.(dashboardModel); model.agents[model.index].target != "%2" {
		t.Fatalf("cursor left the selected row: %d", model.index)
	}
	updated, _ = model.Update(dashboardDataMsg{})
	if model = updated.(dashboardModel); model.index != 0 {
		t.Fatalf("empty list index = %d", model.index)
	}
}

func TestSessionsTabSkipsWorktreeRefreshes(t *testing.T) {
	model := newDashboard("/repo")
	model.agentsInFlight, model.worktreesInFlight, model.sessionsInFlight = false, false, false
	model.tab = tabSessions
	if commands := model.queueRefreshes(); len(commands) != 2 || model.worktreesInFlight {
		t.Fatalf("Sessions queued %d refreshes, worktrees in flight %t", len(commands), model.worktreesInFlight)
	}
	model.agentsInFlight, model.sessionsInFlight = false, false
	model.tab, model.worktreesInFlight = tabThreads, false
	if model.queueRefreshes(); model.worktreesInFlight {
		t.Fatal("History refreshed worktrees")
	}
	model.tab, model.worktreesInFlight = tabTree, false
	if model.queueRefreshes(); !model.worktreesInFlight || !model.threadsInFlight {
		t.Fatal("Tree did not refresh worktrees and past sessions")
	}
}

func TestAgentRowsShowOnlyWhatSaysSomething(t *testing.T) {
	t.Setenv("HOME", "/home/tester")
	now := time.Date(2026, 8, 10, 12, 0, 0, 0, time.UTC)
	working := item{kind: "session", target: "%1", cwd: "/src/api", title: "fix the build", status: "working", updated: now.Add(-23 * time.Second), muxSessionName: "api", muxWindowIndex: "1"}
	asking := item{kind: "session", target: "%2", cwd: "/src/web", title: "which role?", status: "question", updated: now.Add(-130 * time.Second), muxSessionName: "scratch", muxWindowIndex: "3"}
	unseen := item{kind: "session", target: "%3", cwd: "/src/docs", title: "done", status: "done", updated: now.Add(-15 * time.Minute)}
	idle := item{kind: "session", target: "%4", cwd: "/src/old", title: "long ago", status: "done", seen: true, updated: now.Add(-9 * 24 * time.Hour), muxSessionName: "old", muxWindowIndex: "2"}

	for agent, want := range map[*item]bool{&working: false, &asking: false, &unseen: false, &idle: true} {
		if got := agentIdle(*agent); got != want {
			t.Errorf("agentIdle(%s) = %t", agent.title, got)
		}
	}
	// One cell holds the mark and the age; an idle agent has no mark.
	for agent, want := range map[*item]string{&asking: dashboardIcon(questionIcon, "?") + " 2m", &unseen: dashboardIcon(unseenAgentIcon, "U") + " 15m", &idle: "9d"} {
		if got := agentStatusText(*agent, now); got != want {
			t.Errorf("agentStatusText(%s) = %q, want %q", agent.title, got, want)
		}
	}
	if got := agentStatusText(working, now); !strings.HasSuffix(got, " 23s") || got == "23s" {
		t.Errorf("working status = %q", got)
	}
	for age, want := range map[time.Duration]string{0: "0s", 59 * time.Second: "59s", 61 * time.Second: "1m", 3 * time.Hour: "3h", 40 * 24 * time.Hour: "40d"} {
		if got := shortAge(now.Add(-age), now); got != want {
			t.Errorf("shortAge(%s) = %q, want %q", age, got, want)
		}
	}
	if got := shortAge(time.Time{}, now); got != "" {
		t.Errorf("shortAge(zero) = %q", got)
	}

	model := newDashboard("/repo")
	model.now, model.width, model.height, model.agentsLoaded = now, 120, 24, true
	model.agents = []item{working, asking, unseen, idle}
	for _, agent := range model.agents {
		model.agentGit[agent.cwd] = item{gitLoaded: true, branch: "main"}
	}
	// Tree order: api (working), docs (unseen), old (idle), web (asking).
	indexOf := func(target string) int {
		return slices.IndexFunc(model.rows(), func(row item) bool { return row.target == target })
	}
	// With nothing to report, the Git and PR cells stay blank: no cell holds a dash.
	row := ansi.Strip(treeLine(model, working, indexOf("%1"), 120))
	if strings.Contains(row, " - ") || !strings.Contains(row, "main") || !strings.Contains(row, "23s") || ansi.StringWidth(row) != 120 {
		t.Fatalf("working row = %q", row)
	}
	if row = ansi.Strip(treeLine(model, asking, indexOf("%2"), 120)); !strings.Contains(row, "which role?") || !strings.Contains(row, "2m") {
		t.Fatalf("asking row = %q", row)
	}
	// One agent with Git and PR state shows it; the others stay blank.
	model.agentGit[idle.cwd] = item{gitLoaded: true, branch: "feat/x", prNumber: 7, prState: "OPEN", dirty: true, added: 2}
	if row = ansi.Strip(treeLine(model, working, indexOf("%1"), 120)); strings.Contains(row, " - ") || strings.Contains(row, "#7") || ansi.StringWidth(row) != 120 {
		t.Fatalf("blank cells = %q", row)
	}
	if row = ansi.Strip(treeLine(model, idle, indexOf("%4"), 120)); !strings.Contains(row, "#7") || !strings.Contains(row, "+2") || !strings.Contains(row, "feat/x") {
		t.Fatalf("idle row lost its Git or PR state: %q", row)
	}

	// A working agent with no report for over an hour shows as stuck, without a
	// spinner; reduced motion and plain mode still mark a working agent.
	stuck := working
	stuck.updated = now.Add(-2 * time.Hour)
	if got := agentStatusText(stuck, now); got != dashboardIcon(staleAgentIcon, "old")+" 2h" {
		t.Errorf("stuck status = %q", got)
	}
	t.Setenv("JUMPMUX_REDUCED_MOTION", "1")
	if got := agentStatusText(working, now); got != dashboardIcon(workingIcon, "W")+" 23s" {
		t.Errorf("reduced-motion status = %q", got)
	}
	t.Setenv("JUMPMUX_REDUCED_MOTION", "")
	// Measuring a width draws no spinner, so the clock stays on its slow rate.
	spinnerDrawn.Store(false)
	model.ledgerLayout(120, model.rows())
	if spinnerDrawn.Load() {
		t.Fatal("measuring columns drew a spinner")
	}

	// An idle row recedes, except the selected row and the agent you are in.
	previousProfile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(0) // termenv.TrueColor, so styles emit escape codes
	// The branch names the row: it is in the secondary color on an idle row,
	// which stays readable, and in the text color on the selected row and
	// the agent you are in.
	c := model.ledgerLayout(120, model.rows())
	dimBranch, brightBranch := paint(secondaryStyle, cell("feat/x", c.branch)), paint(textStyle, cell("feat/x", c.branch))
	if dimBranch == brightBranch || dimBranch == paint(mutedStyle, cell("feat/x", c.branch)) {
		t.Fatal("secondary text renders like normal or muted text; the test cannot tell them apart")
	}
	idleIndex := indexOf("%4")
	model.index = 0
	if row := model.ledgerRow(idle, idleIndex, true, true, 120, c)[0]; !strings.Contains(row, dimBranch) {
		t.Fatalf("idle row is not dim: %q", row)
	}
	current := idle
	current.current = true
	if row := model.ledgerRow(current, idleIndex, true, true, 120, c)[0]; !strings.Contains(row, brightBranch) {
		t.Fatalf("current idle row is dim: %q", row)
	}
	model.index = idleIndex
	if row := model.ledgerRow(idle, idleIndex, true, true, 120, c)[0]; strings.Contains(row, dimBranch) || !strings.Contains(row, "feat/x") {
		t.Fatalf("selected idle row is dim: %q", row)
	}
	model.index = 0
	// An active row's title is in the text color, an idle row's is not, and
	// neither is muted.
	titleOf := func(row item, style lipgloss.Style) string { return paint(style, cell(row.title, c.title)) }
	if row := model.ledgerRow(working, indexOf("%1"), true, true, 120, c)[0]; !strings.Contains(row, titleOf(working, textStyle)) {
		t.Fatalf("working row title is not in the text color: %q", row)
	}
	if row := model.ledgerRow(idle, idleIndex, true, true, 120, c)[0]; !strings.Contains(row, titleOf(idle, secondaryStyle)) {
		t.Fatalf("idle row title is not secondary: %q", row)
	}
	// An active row's branch is in the text color, also on main: the tone
	// tells how active the row is, not how much the branch name says.
	if row := model.ledgerRow(working, len(model.rows()), true, true, 120, c)[0]; !strings.Contains(row, paint(textStyle, cell(model.rowBranch(working), c.branch))) {
		t.Fatalf("working row on main has a quiet branch: %q", row)
	}
	// A row that needs you has a bold branch, so it stands out without color.
	boldBranch := func(row item) string {
		return paint(textStyle.Bold(true), cell(headEllipsis(model.rowBranch(row), c.branch-1), c.branch))
	}
	for agent, want := range map[*item]bool{&asking: true, &unseen: true, &working: false} {
		if row := model.ledgerRow(*agent, len(model.rows()), true, true, 120, c)[0]; strings.Contains(row, boldBranch(*agent)) != want {
			t.Errorf("bold branch on %q row = %t: %q", agent.title, !want, row)
		}
	}
	// The selected row's age is not muted: muted is too faint on the selection.
	model.index = idleIndex
	if row := model.ledgerRow(idle, idleIndex, true, true, 120, c)[0]; !strings.Contains(row, paint(textStyle, "  9d")) {
		t.Fatalf("selected row age is muted: %q", row)
	}
	model.index = 0
	// With 16 colors the secondary tier falls back to muted.
	lipgloss.SetColorProfile(2) // termenv.ANSI
	if secondaryTone().GetForeground() != mutedStyle.GetForeground() {
		t.Fatal("secondary text is not muted with 16 colors")
	}
	lipgloss.SetColorProfile(previousProfile)

	// The header, preview title, and status bar say each thing once.
	model.preview = previewData{target: working.target, title: "Preview: api", lines: []string{"output"}}
	view := ansi.Strip(model.View())
	for _, want := range []string{" jumpmux  Tree  Sessions  History", "── api › main ", "↵ jump", "␣ actions", "? keys"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}
	for _, unwanted := range []string{"Preview:", "t Theme", "Tab Worktrees", "Scope", "[Agents", "this session"} {
		if strings.Contains(view, unwanted) {
			t.Fatalf("view kept %q:\n%s", unwanted, view)
		}
	}
	model.scope = scopeSession
	if header := ansi.Strip(model.renderHeader(model.width)); !strings.Contains(header, "this session") {
		t.Fatalf("narrowed scope not shown: %q", header)
	}
}

func TestEmptyStatesSayHowToFixThem(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab, model.agentsLoaded, model.worktreesLoaded, model.agents = 100, 20, tabTree, true, true, nil
	model.extensionMissing = true
	if view := ansi.Strip(model.View()); !strings.Contains(view, "Run jumpmux setup, then start Pi in tmux.") {
		t.Fatalf("missing extension view:\n%s", view)
	}
	model.extensionMissing = false
	if view := ansi.Strip(model.View()); strings.Contains(view, "jumpmux setup") || !strings.Contains(view, "Press c to start an agent") {
		t.Fatalf("installed extension view:\n%s", view)
	}
	// The too-small message keeps the current size readable at 40 columns.
	model.width, model.height = 40, 9
	if view := ansi.Strip(model.View()); !strings.Contains(view, "Need 40×10, have 40×9") {
		t.Fatalf("too-small view:\n%s", view)
	}
}

func TestPIExtensionInstalledFollowsSetup(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	if piExtensionInstalled() {
		t.Fatal("extension reported before setup")
	}
	if _, err := setupPIExtension(); err != nil {
		t.Fatal(err)
	}
	if !piExtensionInstalled() {
		t.Fatal("extension not found after setup")
	}
}

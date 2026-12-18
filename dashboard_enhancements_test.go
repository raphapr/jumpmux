package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestLivePreviewFeedbackResumesFollowing(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height = 80, 20
	model.agents = []item{{kind: "session", target: "%1", cwd: "/repo"}}
	model.preview = previewData{target: "%1", kind: "session", followBottom: true, lines: make([]string, 30)}
	model.previewOffset = model.previewBottomOffset(model.preview.lines)
	if label := model.previewFollowLabel(); label != "" {
		t.Fatalf("following preview label is noisy: %q", label)
	}
	model.scrollFocusedPanel(-1)
	if label := model.previewFollowLabel(); !strings.Contains(label, "PAUSED") || !strings.Contains(label, "/30") || !strings.Contains(ansi.Strip(model.View()), label) {
		t.Fatalf("paused preview label = %q\n%s", label, ansi.Strip(model.View()))
	}
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	model = updated.(dashboardModel)
	if model.previewOffset != model.previewBottomOffset(model.preview.lines) || model.previewFollowLabel() != "" {
		t.Fatalf("G did not resume following: offset %d", model.previewOffset)
	}
	model.scrollFocusedPanel(-1)
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyEnd})
	if got := updated.(dashboardModel).previewOffset; got != model.previewBottomOffset(model.preview.lines) {
		t.Fatalf("End did not resume following: %d", got)
	}
}

func TestSessionsUseSourceActivityLastAndRecentOrder(t *testing.T) {
	defer func() { glyphMode = glyphsUnicode }()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	now := time.Now()
	model := newDashboard("/repo")
	glyphMode = glyphsASCII
	model.tab, model.width, model.height = tabSessions, 100, 20
	model.sessions = []item{
		{kind: "tmux-session", target: "configured", title: "configured", sessionSource: "config", lastAttached: now.Add(-time.Hour)},
		{kind: "tmux-session", target: "current", title: "current", muxSessionID: "$2", current: true, lastAttached: now.Add(-2 * time.Hour)},
		{kind: "tmux-session", target: "live", title: "live", muxSessionID: "$3", lastAttached: now},
	}
	for index, want := range []string{"C", "L", "L"} {
		if got, _ := sessionIcon(model.sessions[index]); got != want {
			t.Fatalf("session %d icon = %q, want %q", index, got, want)
		}
	}
	if view := ansi.Strip(strings.Join(model.renderList(model.width, 5), "\n")); !strings.Contains(view, "C configured") || !strings.Contains(view, "L live") || !strings.Contains(view, relativeAge(now.Add(-time.Hour))) {
		t.Fatalf("session icons or last-attached age missing:\n%s", view)
	}
	model.index = 1
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyCtrlG})
	model = updated.(dashboardModel)
	if rows := model.rows(); rows[0].target != "live" {
		t.Fatalf("recent sessions = %#v", rows)
	}
	if selected, _ := model.selected(); selected.target != "current" {
		t.Fatalf("recent sort changed selection to %#v", selected)
	}
	// The order is kept for the next launch, and so is the change back.
	if !newDashboardForLaunch("/repo", "").sessionSortRecent {
		t.Fatal("recent order was not kept")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyCtrlG})
	if updated.(dashboardModel).sessionSortRecent || newDashboardForLaunch("/repo", "").sessionSortRecent {
		t.Fatal("grouped order was not kept")
	}
}

func TestPreviewFailedChecksAndWorktreeIndicators(t *testing.T) {
	defer func() { glyphMode = glyphsUnicode }()
	glyphMode = glyphsASCII
	prs := parsePullRequests([]byte(`[{"number":42,"state":"OPEN","headRefName":"feature","statusCheckRollup":[{"name":"unit","conclusion":"FAILURE"},{"context":"lint","status":"ERROR"},{"name":"ok","conclusion":"SUCCESS"}]}]`))
	pr := prs["feature"][0]
	if pr.Check != checkFailure || strings.Join(pr.FailedChecks, ",") != "unit,lint" {
		t.Fatalf("failed checks = %#v", pr)
	}
	preview := worktreePreview(item{kind: "worktree", target: "/repo", cwd: "/repo", branch: "feature", prCheck: checkFailure, prFailedChecks: pr.FailedChecks, locked: true, prunable: true}, 1)
	plain := ansi.Strip(strings.Join(preview.lines, "\n"))
	for _, want := range []string{"Failed checks: unit, lint", "LOCK", "PRUNE"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("preview missing %q:\n%s", want, plain)
		}
	}
	if line := preview.lines[len(preview.lines)-1]; !strings.Contains(line, dangerStyle.Render("Failed checks: ")) {
		t.Fatalf("worktree failed-check label is not emphasized: %q", line)
	}

	agent := item{kind: "session", target: "%1", cwd: "/repo", muxSessionName: "dev"}
	model := newDashboard("/repo")
	glyphMode = glyphsASCII
	model.width, model.height = 80, 20
	model.agents = []item{agent}
	model.agentGit[agent.cwd] = item{gitLoaded: true, prCheck: checkFailure, prFailedChecks: pr.FailedChecks}
	model.preview = previewData{target: agent.target, kind: agent.kind, title: "Preview", lines: []string{"Pane dev", failedChecksPreview(pr.FailedChecks), "Pane captured pane output"}}
	raw := strings.Join(model.preview.lines, "\n")
	rendered := strings.Join(model.renderPreviewLines(model.width, model.previewHeight(), false), "\n")
	// The pane moves to the meta line, and the failed checks keep their emphasis.
	if !strings.Contains(rendered, dangerStyle.Render("Failed checks: ")) || strings.Contains(ansi.Strip(rendered), "Pane dev") || !strings.Contains(ansi.Strip(rendered), "dev") {
		t.Fatalf("agent preview:\n%s", rendered)
	}
	if got := strings.Join(model.preview.lines, "\n"); got != raw {
		t.Fatalf("rendering mutated raw preview lines: %q", got)
	}
	writeFakeTmux(t, "printf '1\\t4\\nfirst\\nsecond\\nthird\\nfourth\\n'")
	message := loadAgentPreview(item{kind: "session", target: "%1", pane: "%1", prCheck: checkFailure, prFailedChecks: pr.FailedChecks}, 1)().(previewMsg)
	if !strings.Contains(ansi.Strip(strings.Join(message.lines, "\n")), "Failed checks: unit, lint") {
		t.Fatalf("agent preview omitted failed checks: %#v", message.lines)
	}
}

func TestWhichKeyCardListsActionsByGroupAndTakesClicks(t *testing.T) {
	t.Setenv("TMUX", "/tmp/test,1,0")
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 120, 24, tabTree
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main", primary: true}, {kind: "worktree", target: "/feature", cwd: "/feature", branch: "feature", baseBranch: "main", prNumber: 42, prURL: "https://example.test/pr/42"}}
	model.index = 1
	model.worktreesInFlight = true
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	model = updated.(dashboardModel)
	if !model.actionMenu || model.menu != menuKindActions {
		t.Fatal("Space did not open the actions card")
	}
	view := ansi.Strip(model.View())
	for _, expected := range []string{"feature › feature", "go", "worktree", "new", "↵ open shell", "g pull request", "h past sessions", "d diff", "r rebase onto", "m merge into main", "x remove worktree", "c new agent", "a add worktree", "v view…", ": command…", " actions ", "press a key", "esc close"} {
		if !strings.Contains(view, expected) {
			t.Fatalf("actions card missing %q:\n%s", expected, view)
		}
	}
	for _, removed := range []string{"Copy path", "Copy branch", "refreshing"} {
		if strings.Contains(view, removed) {
			t.Fatalf("actions card still shows %q:\n%s", removed, view)
		}
	}
	// A click on an entry runs it like its key; a click elsewhere does nothing.
	entries := model.actionMenuEntries()
	target := slices.IndexFunc(entries, func(entry actionMenuEntry) bool { return entry.action == menuDiff })
	for y := range model.height {
		for x := range model.width {
			if index, ok := model.actionMenuEntryAt(x, y); ok && index == target {
				updated, command := model.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
				if got := updated.(dashboardModel); got.actionMenu || !got.diff || command == nil {
					t.Fatalf("click on diff at %d,%d: menu %v diff %v", x, y, got.actionMenu, got.diff)
				}
				updated, _ = model.Update(tea.MouseMsg{X: 0, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
				if got := updated.(dashboardModel); !got.actionMenu || got.diff || got.index != 1 {
					t.Fatal("a click outside the card acted")
				}
				return
			}
		}
	}
	t.Fatal("no cell of the card maps to the diff entry")
}

func TestAgentActionMenu(t *testing.T) {
	model := newDashboard("/repo")
	model.tab, model.actionMenu = tabTree, true
	model.agents = []item{{kind: "session", target: "%7", pane: "%7", status: "done", agentSessionID: "session-id"}}
	entries := model.actionMenuEntries()
	index := slices.IndexFunc(entries, func(entry actionMenuEntry) bool { return entry.action == menuMarkAgentSeen })
	if index < 0 || entries[index].label != "mark seen" || entries[index].key != "u" || entries[index].group != "agent" {
		t.Fatalf("agent action menu = %#v", entries)
	}
	for _, entry := range entries {
		if entry.action == menuForkThread {
			t.Fatalf("agent row offers fork: %#v", entry)
		}
	}

	model.actionMenuIndex = index
	updated, command := model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(dashboardModel)
	if command == nil || model.action != actionRunning {
		t.Fatalf("mark-seen action did not start: action=%d command=%v", model.action, command != nil)
	}

	model = newDashboard("/repo")
	model.agents = []item{{kind: "session", target: "%7", pane: "%7", status: "working", agentSessionID: "session-id"}}
	for _, entry := range model.actionMenuEntries() {
		if entry.action == menuMarkAgentSeen || entry.action == menuForkThread {
			t.Fatalf("working agent exposed %#v", entry)
		}
	}
}

func TestDashboardErrorText(t *testing.T) {
	for err, want := range map[string]string{
		"worktree changed; refresh and retry": "Worktree changed; refresh and retry",
		"close tmux pane %7 before removing":  "Close tmux pane %7 before removing",
		"multi\nline\terror":                  "Multi line error",
		"tmux list-panes: failed":             "tmux list-panes: failed",
		"git status: fatal: bad object":       "git status: fatal: bad object",
		"":                                    "Something went wrong",
	} {
		if got := dashboardErrorText(errors.New(err)); got != want {
			t.Fatalf("dashboard error %q = %q, want %q", err, got, want)
		}
	}
}

func TestActionMenuPausesAndResumesRefreshes(t *testing.T) {
	model := newDashboard("/repo")
	model.tab, model.actionMenu = tabTree, true
	model.agentsInFlight, model.worktreesInFlight, model.sessionsInFlight = false, false, false
	model.agents = []item{{target: "old-agent"}}
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main"}}
	model.sessions = []item{{target: "old-session"}}
	model.preview = previewData{request: 1, target: "/repo", kind: "worktree", lines: []string{"old preview"}}
	model.previewRequest = 1

	updated, command := model.Update(tickMsg(time.Now()))
	model = updated.(dashboardModel)
	if command == nil || model.agentsInFlight || model.worktreesInFlight || model.sessionsInFlight {
		t.Fatalf("paused tick launched refreshes: agents=%v worktrees=%v sessions=%v", model.agentsInFlight, model.worktreesInFlight, model.sessionsInFlight)
	}
	if _, command = model.Update(previewTickMsg(model.previewRequest)); command != nil {
		t.Fatal("paused action menu scheduled a live preview capture")
	}
	before := model.now
	updated, command = model.Update(clockMsg(before.Add(time.Second)))
	model = updated.(dashboardModel)
	if command == nil || !model.now.Equal(before) {
		t.Fatalf("paused action menu advanced the dashboard clock: before=%v after=%v", before, model.now)
	}

	updated, _ = model.Update(dashboardDataMsg(dashboardData{agents: []item{{target: "new-agent"}}}))
	model = updated.(dashboardModel)
	updated, _ = model.Update(sessionDataMsg{generation: model.sessionGeneration, sessions: []item{{target: "new-session"}}})
	model = updated.(dashboardModel)
	updated, _ = model.Update(worktreeDataMsg{stage: worktreeListStage, generation: model.worktreeGeneration, worktrees: []item{{target: "/new"}}})
	model = updated.(dashboardModel)
	updated, _ = model.Update(previewMsg(previewData{request: 1, target: "/repo", kind: "worktree", lines: []string{"new preview"}}))
	model = updated.(dashboardModel)
	if model.agents[0].target != "old-agent" || model.sessions[0].target != "old-session" || model.worktrees[0].target != "/repo" || model.preview.lines[0] != "old preview" {
		t.Fatalf("paused refresh mutated dashboard data: %#v", model)
	}

	updated, command = model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	model = updated.(dashboardModel)
	if command == nil || model.actionMenu || !model.agentsInFlight || !model.worktreesInFlight || !model.sessionsInFlight {
		t.Fatalf("closing actions did not resume refreshes: menu=%v agents=%v worktrees=%v sessions=%v", model.actionMenu, model.agentsInFlight, model.worktreesInFlight, model.sessionsInFlight)
	}
}

// keyMsgFor builds the key press an entry's key names.
func keyMsgFor(key string) tea.KeyMsg {
	switch key {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "ctrl+r":
		return tea.KeyMsg{Type: tea.KeyCtrlR}
	case "ctrl+o":
		return tea.KeyMsg{Type: tea.KeyCtrlO}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
}

// Each key keeps one meaning: a direct key does in the list what it does in
// the Space card, and a menu-only key does nothing of its own in the list.
func TestActionMenuKeysAreUniqueAndDispatchDirectlyUnlessMenuOnly(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("TMUX", "/tmp/test,1,0")
	check := func(name string, makeModel func() dashboardModel) {
		t.Helper()
		entries := makeModel().actionMenuEntries()
		keys := map[string]bool{}
		menuOnlyCount := 0
		for _, entry := range entries {
			if entry.key == "" || entry.label == "" || entry.group == "" || keys[entry.key] {
				t.Fatalf("%s action metadata = %#v", name, entries)
			}
			keys[entry.key] = true

			menu := makeModel()
			menu.actionMenu = true
			updated, menuCommand := menu.Update(keyMsgFor(entry.key))
			menu = updated.(dashboardModel)

			direct := makeModel()
			updated, directCommand := direct.Update(keyMsgFor(entry.key))
			direct = updated.(dashboardModel)

			if entry.menuOnly {
				menuOnlyCount++
				if menu.action == actionNone && menuCommand == nil && !menu.diff && menu.tab == tabTree {
					t.Fatalf("%s menu key %q did nothing", name, entry.key)
				}
				if direct.action != actionNone || direct.actionMenu || direct.diff || direct.tab != tabTree || direct.fetching {
					t.Fatalf("%s menu-only key %q acted directly: action %d tab %d", name, entry.key, direct.action, direct.tab)
				}
				continue
			}
			if menu.actionMenu != direct.actionMenu || menu.menu != direct.menu || menu.action != direct.action || menu.diff != direct.diff || menu.tab != direct.tab || (menuCommand == nil) != (directCommand == nil) {
				t.Fatalf("%s key %q diverged: menu action %d/%v, direct action %d/%v", name, entry.key, menu.action, menu.actionMenu, direct.action, direct.actionMenu)
			}
		}
		if strings.HasPrefix(name, "worktree") && menuOnlyCount == 0 {
			t.Fatalf("%s has no menu-only actions", name)
		}
	}
	check("worktree", func() dashboardModel {
		model := newDashboard("/repo")
		model.tab, model.width = tabTree, 40
		model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main", primary: true}, {kind: "worktree", target: "/feature", cwd: "/feature", branch: "feature", prNumber: 1, prURL: "https://example.test/pr/1"}}
		model.index = 1
		return model
	})
	check("worktree, prunable", func() dashboardModel {
		model := newDashboard("/repo")
		model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main", primary: true}, {kind: "worktree", target: "/gone", cwd: "/gone", branch: "gone", prunable: true}}
		model.index = 1
		return model
	})
	check("agent", func() dashboardModel {
		model := newDashboard("/repo")
		agent := item{kind: "session", target: "%1", pane: "%1", cwd: "/feature", status: "done", agentSessionID: "session-id", muxWindowName: "feature"}
		model.agents = []item{agent}
		model.worktrees = []item{{kind: "worktree", target: "/feature", cwd: "/feature", branch: "feature", prNumber: 1}}
		attachAgentsToWorktrees(model.worktrees, model.agents)
		return model
	})
	check("session", func() dashboardModel {
		model := newDashboard("/repo")
		model.tab = tabSessions
		model.sessions = []item{{kind: "tmux-session", target: "dev", title: "dev", muxSessionID: "$1"}}
		return model
	})
	check("empty sessions", func() dashboardModel {
		model := newDashboard("/repo")
		model.tab = tabSessions
		return model
	})
}

func TestSessionActionMenuDefaultsToOpen(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 80, 20, tabSessions
	model.sessions = []item{{kind: "tmux-session", target: "dev", title: "dev", muxSessionID: "$1"}}

	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	model = updated.(dashboardModel)
	if !model.actionMenu || model.actionMenuEntries()[0].action != menuOpen {
		t.Fatalf("Session action menu does not default to Open: %#v", model.actionMenuEntries())
	}
	updated, command := model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(dashboardModel)
	if model.action != actionRunning || command == nil {
		t.Fatalf("Space then Enter did not start opening the selected Session: %#v", model)
	}
	updated, command = model.Update(worktreeActionMsg{quit: true})
	if command == nil || updated.(dashboardModel).action != actionNone {
		t.Fatalf("successful Session open did not quit: %#v", updated)
	}
}

func TestPreviousSessionActionRunsWithoutSelection(t *testing.T) {
	writeFakeTmux(t, `
case "$1" in
  list-sessions) printf '$1\037current\037300\036\n$2\037previous\037200\036\n' ;;
esac
`)
	t.Setenv("TMUX", "/tmp/test,1,0")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	model := newDashboard("/repo")
	model.tab = tabSessions
	updated, command := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'P'}})
	model = updated.(dashboardModel)
	if command == nil || model.action != actionRunning {
		t.Fatalf("previous session action = %#v, command=%v", model, command != nil)
	}
	message, ok := command().(worktreeActionMsg)
	if !ok || message.err != nil || message.notice != "Opened previous session" {
		t.Fatalf("previous session result = %#v", message)
	}
}

func TestPrunableCleanupAndErrorPersistence(t *testing.T) {
	model := newDashboard("/repo")
	model.tab = tabTree
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo", current: true}, {kind: "worktree", target: "/gone", cwd: "/gone", branch: "gone", prunable: true}}
	model.index = 1
	if !slices.ContainsFunc(model.actionMenuEntries(), func(entry actionMenuEntry) bool {
		return entry.action == menuCleanup && entry.key == "e" && entry.menuOnly && entry.label == "erase stale record"
	}) {
		t.Fatalf("prunable worktree has no cleanup action: %#v", model.actionMenuEntries())
	}
	// The current worktree offers neither cleanup nor removal.
	model.index = 0
	for _, entry := range model.actionMenuEntries() {
		if entry.action == menuCleanup || entry.action == menuRemove {
			t.Fatalf("current worktree offers %q", entry.label)
		}
	}
	model.index = 1
	model.err = errors.New("failed action")
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	model = updated.(dashboardModel)
	if model.err == nil {
		t.Fatal("navigation cleared action error")
	}
	if footer := ansi.Strip(model.renderFooter(80)); strings.Contains(footer, "Error:") || !strings.Contains(footer, "Failed action") || !strings.Contains(footer, "esc dismiss") {
		t.Fatalf("persistent error footer = %q", footer)
	}
	updated, command := model.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if updated.(dashboardModel).err != nil || command != nil {
		t.Fatal("Esc did not clear the action error, or quit instead")
	}
}

func TestErrorFooterOffersDismissOnlyWhenEscClears(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab = 100, 24, tabTree
	model.worktreesLoaded, model.worktreeErr = true, errors.New("git rev-parse: fatal: broken")
	// Esc quits on refresh errors, so offering Dismiss would quit the dashboard.
	if footer := ansi.Strip(model.renderFooter(100)); strings.Contains(footer, "dismiss") || !strings.Contains(footer, "git rev-parse: fatal: broken") {
		t.Fatalf("refresh error footer = %q", footer)
	}
	model.err = errors.New("failed action")
	if footer := ansi.Strip(model.renderFooter(100)); !strings.Contains(footer, "esc dismiss") {
		t.Fatalf("action error footer = %q", footer)
	}
}

func TestAgentRemoveActionConfirmsThenRefreshes(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height, model.tab, model.agentsLoaded = 120, 30, tabTree, true
	model.agents = []item{{kind: "session", target: "%7", pane: "%7", title: "π - Fix login", status: "working", agentSessionID: "session-id", muxSessionName: "dev", muxWindowIndex: "1"}}
	if !slices.ContainsFunc(model.actionMenuEntries(), func(entry actionMenuEntry) bool {
		return entry.action == menuRemove && entry.key == "x" && entry.label == "close agent" && !entry.menuOnly
	}) {
		t.Fatalf("agent menu = %#v", model.actionMenuEntries())
	}
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	model = updated.(dashboardModel)
	view := ansi.Strip(model.View())
	if model.action != actionRemoveAgent || model.actionTarget.pane != "%7" || !strings.Contains(view, "Will close Pi in tmux pane %7.") || !strings.Contains(view, "Close dev:1?") {
		t.Fatalf("agent removal confirmation = %d:\n%s", model.action, view)
	}
	// Letters do not confirm.
	if pressed, command := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}}); pressed.(dashboardModel).action != actionRemoveAgent || command != nil {
		t.Fatal("x confirmed agent removal")
	}
	if cancelled, _ := model.Update(tea.KeyMsg{Type: tea.KeyEsc}); cancelled.(dashboardModel).action != actionNone {
		t.Fatal("Esc did not cancel agent removal")
	}
	updated, command := model.Update(tea.KeyMsg{Type: tea.KeyEnter})
	model = updated.(dashboardModel)
	if model.action != actionRunning || command == nil {
		t.Fatalf("Enter did not start agent removal: action=%d", model.action)
	}
	model.agentsInFlight = false
	updated, command = model.Update(worktreeActionMsg{action: actionRemoveAgent, notice: "Removed agent in pane %7"})
	model = updated.(dashboardModel)
	if model.action != actionNone || !model.agentsInFlight || command == nil || model.notice == "" {
		t.Fatalf("agent removal did not refresh agents: action=%d inFlight=%v notice=%q", model.action, model.agentsInFlight, model.notice)
	}
}

func TestConfirmedActionsDispatchToTheirOperation(t *testing.T) {
	// No tmux server and no Git repository, so every operation fails before changing anything.
	writeFakeTmux(t, "echo 'no server running on /tmp/tmux-test' >&2\nexit 1\n")
	invalidateTmuxPaneCache()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TMUX", "")
	dir := t.TempDir()
	for action, want := range map[dashboardAction][2]string{
		actionRemoveSession:   {"Removed session dev", "no server running"},
		actionRemoveAgent:     {"Removed agent in pane %7", "no server running"},
		actionCleanupWorktree: {"Cleaned up stale worktree record", "not a git repository"},
		actionRebaseWorktree:  {"Rebased feature", "not a git repository"},
		actionMergeWorktree:   {"Merged feature", "not a git repository"},
		actionRemoveWorktree:  {"Removed worktree feature", "not a git repository"},
	} {
		model := newDashboard(dir)
		model.action, model.removeChanges = action, &worktreeChanges{}
		model.actionTarget = item{kind: "worktree", target: "dev", title: "dev", cwd: dir, branch: "feature", pane: "%7", muxSessionID: "$1", prunable: true}
		updated, command := model.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if updated.(dashboardModel).action != actionRunning || command == nil {
			t.Fatalf("Enter did not start action %d", action)
		}
		message, ok := command().(worktreeActionMsg)
		if !ok || message.action != action || message.notice != want[0] || message.err == nil || !strings.Contains(strings.ToLower(message.err.Error()), want[1]) {
			t.Fatalf("action %d dispatched %#v", action, message)
		}
	}
}

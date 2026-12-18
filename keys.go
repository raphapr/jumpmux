package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/sahilm/fuzzy"
)

// menuKind is the open which-key card: row actions on Space, view options on v.
type menuKind uint8

const (
	menuKindActions menuKind = iota
	menuKindView
)

// rowActions picks the action set of the selected row.
func (m dashboardModel) rowActions() rowActions {
	selected, ok := m.selected()
	switch {
	case m.tab == tabSessions:
		return map[bool]rowActions{true: actionsSession, false: actionsNone}[ok]
	case m.tab == tabThreads:
		return map[bool]rowActions{true: actionsThread, false: actionsNone}[ok]
	case !ok:
		return actionsNone
	}
	switch selected.kind {
	case "session":
		return actionsAgent
	case "worktree":
		return actionsWorktree
	case treeGroupKind:
		return actionsProject
	}
	return actionsNone
}

// withoutGitEntries drops new agent and add worktree, which need a repository.
func withoutGitEntries(entries []actionMenuEntry) []actionMenuEntry {
	return slices.DeleteFunc(slices.Clone(entries), func(entry actionMenuEntry) bool {
		return entry.action == menuNewAgent || entry.action == menuAddWorktree
	})
}

// foldHasAgent reports whether a folded project holds an agent. Its rows are
// sorted most urgent first, and worktrees rank last.
func foldHasAgent(fold item) bool {
	return len(fold.agents) > 0 && fold.agents[0].kind == "session"
}

func entry(action menuAction, key, label, group string) actionMenuEntry {
	return actionMenuEntry{action: action, key: key, label: label, group: group}
}

func menuOnly(action menuAction, key, label, group string) actionMenuEntry {
	return actionMenuEntry{action: action, key: key, label: label, group: group, menuOnly: true}
}

// actionMenuEntries lists what the selected row can do, in which-key columns:
// go, agent, worktree, and new. Each key keeps one meaning on every row.
func (m dashboardModel) actionMenuEntries() []actionMenuEntry {
	// The view card's keys apply only while it is open; closed, keys act on the row.
	if m.actionMenu && m.menu == menuKindView {
		return m.viewMenuEntries()
	}
	selected, _ := m.selected()
	newEntries := []actionMenuEntry{
		entry(menuNewAgent, "c", "new agent", "new"),
		entry(menuAddWorktree, "a", "add worktree", "new"),
		entry(menuView, "v", "view…", "new"),
		entry(menuPalette, ":", "command…", "new"),
	}
	var entries []actionMenuEntry
	_, waiting := nextAttentionAgent(m.agents)
	switch m.rowActions() {
	case actionsSession:
		entries = append(entries, entry(menuOpen, "O", strings.ToLower(m.openVerb()), "go"))
		if selected.muxSessionID != "" {
			entries = append(entries, entry(menuRemove, "ctrl+r", "kill session", "go"))
		}
		return append(entries, entry(menuPreviousSession, "P", "previous session", "go"))
	case actionsThread:
		return []actionMenuEntry{entry(menuOpen, "enter", strings.ToLower(m.openVerb()), "go"), entry(menuForkThread, "ctrl+o", "fork", "go")}
	case actionsNone:
		if m.tab == tabSessions {
			return []actionMenuEntry{entry(menuPreviousSession, "P", "previous session", "go")}
		}
		if m.tab != tabTree {
			return nil
		}
		if waiting {
			entries = append(entries, entry(menuNextAttention, "n", "next waiting", "go"))
		}
		if m.launchOutsideGit {
			newEntries = withoutGitEntries(newEntries)
		}
		return append(entries, newEntries...)
	case actionsProject:
		if foldHasAgent(selected) && m.gitItem(selected.agents[0]).outsideGit {
			newEntries = withoutGitEntries(newEntries)
		}
		entries = append(entries, entry(menuOpen, "enter", map[bool]string{true: "jump to most urgent", false: "open project"}[foldHasAgent(selected)], "go"))
		if waiting {
			entries = append(entries, entry(menuNextAttention, "n", "next waiting", "go"))
		}
		return append(entries, newEntries...)
	}

	agent := selected.kind == "session"
	worktree, hosted := selected, true
	if agent {
		worktree, hosted = m.matchingWorktree(selected)
	}
	gitItem := m.gitItem(selected)
	// Outside Git there is no diff, and no repository for a worktree or agent.
	outside := agent && gitItem.outsideGit
	if outside {
		newEntries = withoutGitEntries(newEntries)
	}
	if agent {
		entries = append(entries, entry(menuOpen, "enter", "jump to pane", "go"))
	} else {
		entries = append(entries, entry(menuOpen, "enter", "open shell", "go"))
	}
	if agent && hosted {
		entries = append(entries, menuOnly(menuShell, "o", "worktree shell", "go"))
	}
	if gitItem.prNumber != 0 {
		entries = append(entries, menuOnly(menuPR, "g", "pull request", "go"))
	}
	if waiting {
		entries = append(entries, entry(menuNextAttention, "n", "next waiting", "go"))
	}
	entries = append(entries, menuOnly(menuPastSessions, "h", "past sessions", "go"))
	if agent {
		entries = append(entries, entry(menuQuickPrompt, "i", "reply", "agent"), entry(menuCopy, "y", "copy…", "agent"))
		if selected.status == "done" && !selected.seen {
			entries = append(entries, entry(menuMarkAgentSeen, "u", "mark seen", "agent"))
		}
		entries = append(entries, entry(menuRemove, "x", "close agent", "agent"))
	}
	if !outside {
		entries = append(entries, entry(menuDiff, "d", "diff", "worktree"))
	}
	if gitItem.branch != "" && !selected.prunable {
		entries = append(entries, menuOnly(menuFetch, "s", "sync (fetch)", "worktree"))
	}
	if hosted && !worktree.primary && !worktree.prunable && worktree.branch != "" && worktree.branch != "detached" {
		base := cmp.Or(gitItem.baseBranch, "default")
		entries = append(entries, menuOnly(menuRebase, "r", "rebase onto "+base, "worktree"), menuOnly(menuMerge, "m", "merge into "+base, "worktree"))
	}
	if !agent && selected.prunable && !selected.locked && !selected.current {
		entries = append(entries, menuOnly(menuCleanup, "e", "erase stale record", "worktree"))
	}
	if !agent && !selected.current && !selected.primary {
		entries = append(entries, entry(menuRemove, "x", "remove worktree", "worktree"))
	}
	return append(entries, newEntries...)
}

// viewMenuEntries are the v card: layout, scope, and look. Each label says what
// the key turns on next.
func (m dashboardModel) viewMenuEntries() []actionMenuEntry {
	on := func(enabled bool, yes, no string) string {
		if enabled {
			return yes
		}
		return no
	}
	return []actionMenuEntry{
		entry(menuBoard, "b", on(m.treeBoard, "list", "board"), "layout"),
		entry(menuDensity, "d", on(m.treeComfy, "compact rows", "comfortable rows"), "layout"),
		entry(menuOrder, "o", on(m.treeByActivity, "by name", "by activity"), "layout"),
		entry(menuHeader, "h", on(m.treeHeader, "hide header", "column header"), "layout"),
		entry(menuPinPreview, "p", on(m.previewShown(), "hide preview", "pin preview"), "layout"),
		entry(menuScope, "s", on(m.scope == scopeSession, "all sessions", "this session"), "scope"),
		entry(menuAllRepos, "r", on(m.worktreeScopeAll, "this repo", "all repos"), "scope"),
		entry(menuTheme, "t", "theme…", "look"),
		entry(menuGlyphs, "g", "glyphs: "+glyphMode.next().label(), "look"),
	}
}

func (set glyphSet) next() glyphSet { return (set + 1) % glyphSetCount }

// paletteEntries is every action by name: the row's actions, the view options,
// and the actions that have no key of their own.
func (m dashboardModel) paletteEntries() []actionMenuEntry {
	row := m
	row.menu = menuKindActions
	entries := slices.DeleteFunc(row.actionMenuEntries(), func(entry actionMenuEntry) bool {
		return entry.action == menuPalette || entry.action == menuView
	})
	if m.tab == tabTree {
		entries = append(entries, m.viewMenuEntries()...)
		entries = append(entries,
			entry(menuFilter, "f", "filter: "+m.treeLens.next().label(), "view"),
			entry(menuFoldAll, "z", "fold all projects", "view"),
			entry(menuNoAgent, "", "filter: worktrees with no agent", "view"),
			entry(menuPrevAttention, "N", "previous waiting", "go"))
		if count := len(m.mergedWorktrees()); count > 0 {
			entries = append(entries, entry(menuRemoveMerged, "", fmt.Sprintf("remove merged worktrees (%d)", count), "worktree"))
		}
	}
	return append(entries, entry(menuHelp, "?", "keys and help", "help"))
}

// paletteMatches filters the palette by its query, best match first.
func (m dashboardModel) paletteMatches() []actionMenuEntry {
	entries := m.paletteEntries()
	query := strings.TrimSpace(m.actionTextInput.Value())
	if query == "" {
		return entries
	}
	names := make([]string, len(entries))
	for index, entry := range entries {
		names[index] = entry.label + " " + entry.group
	}
	var matched []actionMenuEntry
	for _, match := range fuzzy.Find(query, names) {
		matched = append(matched, entries[match.Index])
	}
	return matched
}

func (m *dashboardModel) beginPalette() tea.Cmd {
	m.action, m.err, m.paletteIndex = actionPalette, nil, 0
	m.actionTextInput.SetValue("")
	return m.actionTextInput.Focus()
}

func (m dashboardModel) handlePaletteKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	matches := m.paletteMatches()
	switch msg.String() {
	case "esc":
		m.action = actionNone
		m.actionTextInput.SetValue("")
		m.actionTextInput.Blur()
		cmd := m.resumeRefreshes()
		return m, cmd
	case "up", "ctrl+k", "ctrl+p":
		m.paletteIndex = max(0, m.paletteIndex-1)
		return m, nil
	case "down", "ctrl+j", "ctrl+n":
		m.paletteIndex = max(0, min(len(matches)-1, m.paletteIndex+1))
		return m, nil
	case "enter":
		if len(matches) == 0 {
			return m, nil
		}
		action := matches[min(m.paletteIndex, len(matches)-1)].action
		m.action = actionNone
		m.actionTextInput.SetValue("")
		m.actionTextInput.Blur()
		return m.executeAction(action)
	}
	var command tea.Cmd
	m.actionTextInput, command = m.actionTextInput.Update(msg)
	m.paletteIndex = 0
	return m, command
}

// executeViewAction runs the actions that change the view, not a row.
func (m dashboardModel) executeViewAction(action menuAction) (tea.Model, tea.Cmd) {
	target := m.selectedTarget()
	switch action {
	case menuView:
		m.actionMenu, m.menu, m.actionMenuIndex = true, menuKindView, 0
		return m, nil
	case menuPalette:
		cmd := m.beginPalette()
		return m, cmd
	case menuHelp:
		m.help, m.helpOffset = true, 0
		return m, nil
	case menuTheme:
		cmd := m.openThemePicker()
		return m, cmd
	case menuPinPreview:
		cmd := m.togglePreview()
		return m, cmd
	case menuGlyphs:
		glyphMode = glyphMode.next()
		m.err = saveConfigValue("glyphs", glyphMode.label())
		m.setNotice("Glyphs: " + glyphMode.label())
	case menuBoard:
		m.treeBoard = !m.treeBoard
		m.setNotice("Tree: " + map[bool]string{true: "board", false: "list"}[m.treeBoard])
	case menuDensity:
		m.treeComfy = !m.treeComfy
		m.setNotice("Tree: " + map[bool]string{true: "comfortable rows", false: "compact rows"}[m.treeComfy])
	case menuOrder:
		m.treeByActivity = !m.treeByActivity
		m.setNotice("Tree: " + map[bool]string{true: "by activity", false: "by name"}[m.treeByActivity])
	case menuHeader:
		m.treeHeader = !m.treeHeader
		m.setNotice("Tree: " + map[bool]string{true: "column header", false: "no header"}[m.treeHeader])
	case menuFilter, menuNoAgent:
		m.treeLens = map[bool]treeLens{true: lensNoAgent, false: m.treeLens.next()}[action == menuNoAgent]
		m.setNotice("Filter: " + strings.ToLower(m.treeLens.label()))
	case menuFoldAll:
		m.foldAll(true)
		target = m.selectedTarget()
	case menuScope:
		m.scope = m.scope.toggle()
		m.err = saveScopeMode(m.scope)
		if m.err == nil {
			m.setNotice("Agents: " + strings.ToLower(m.scope.displayLabel()) + " sessions")
		}
		m.applyAgentScope()
	case menuAllRepos:
		return m.toggleAllRepos()
	case menuPrevAttention:
		if agent, waiting := attentionAgent(m.agents, -1); waiting {
			m.action, m.err = actionRunning, nil
			return m, tea.Exec(dashboardJumpCommand{selected: agent}, func(err error) tea.Msg {
				return worktreeActionMsg{quit: true, err: err}
			})
		}
		return m, nil
	case menuPastSessions:
		selected, ok := m.selected()
		if !ok {
			return m, nil
		}
		// The folder name, as History knows it; a Tree label may add a parent.
		project := agentProject(selected)
		model, cmd := m.switchTab(tabThreads)
		m = model.(dashboardModel)
		// The @project query names the scope, so a this-project limit must not narrow it.
		m.threadFilter, m.threadProject, m.query = threadFilterAll, false, "@"+project+" "
		m.queries[tabThreads] = m.query
		m.filterInputs[tabThreads].SetValue(m.query)
		m.index = 0
		return m, cmd
	}
	if action == menuBoard || action == menuDensity || action == menuOrder || action == menuHeader || action == menuFilter || action == menuNoAgent || action == menuFoldAll {
		m.persistView()
	}
	m.restoreSelection(target)
	if selected, ok := m.selected(); ok {
		cmd := m.requestPreview(selected)
		return m, cmd
	}
	m.preview, m.loading = previewData{}, false
	return m, nil
}

// persistView saves the Tree tab's view; a failure shows but keeps the change.
func (m *dashboardModel) persistView() {
	if err := m.saveView(); err != nil {
		m.err = err
	}
}

// toggleAllRepos adds the worktrees of other repositories, or drops them.
func (m dashboardModel) toggleAllRepos() (tea.Model, tea.Cmd) {
	m.worktreeScopeAll = !m.worktreeScopeAll
	m.setNotice("Worktrees: " + map[bool]string{true: "all repos", false: "this repo"}[m.worktreeScopeAll])
	m.persistView()
	if !m.worktreeScopeAll {
		// Drop other repositories now; a failed listing keeps the last rows.
		target := m.selectedTarget()
		m.worktrees = slices.DeleteFunc(slices.Clone(m.worktrees), func(worktree item) bool { return worktree.repo != m.cwd })
		m.restoreSelection(target)
	}
	// Replace any list still loading for the other scope.
	m.worktreeGitRefreshed, m.worktreeFullRefreshed = time.Time{}, time.Time{}
	m.worktreesInFlight = true
	m.worktreeGeneration++
	return m, m.refreshWorktrees()
}

// handleTreeKey runs the keys only the Tree tab has. It reports false for any
// other key, which then acts as on the other tabs.
func (m dashboardModel) handleTreeKey(key string) (tea.Model, tea.Cmd, bool) {
	rows := m.rows()
	selected, ok := m.selected()
	target := m.selectedTarget()
	previous := m.err
	switch key {
	case "f":
		model, cmd := m.executeViewAction(menuFilter)
		return model, cmd, true
	case "z":
		model, cmd := m.executeViewAction(menuFoldAll)
		return model, cmd, true
	case "b":
		model, cmd := m.executeViewAction(menuBoard)
		return model, cmd, true
	case "v", ":":
		model, cmd := m.executeViewAction(map[string]menuAction{"v": menuView, ":": menuPalette}[key])
		return model, cmd, true
	case "N":
		model, cmd := m.executeViewAction(menuPrevAttention)
		return model, cmd, true
	case "p":
		m.peek = !m.peek
	case "esc":
		// Esc drops a filter or a peek before it quits, as it clears a search.
		switch {
		case m.err != nil || m.query != "":
			return m, nil, false
		case m.peek:
			m.peek = false
		case m.treeLens != lensAll:
			m.treeLens = lensAll
			m.setNotice("Filter: " + strings.ToLower(m.treeLens.label()))
			m.persistView()
		default:
			return m, nil, false
		}
	case "j", "down", "k", "up":
		if !m.treeBoard || !ok {
			return m, nil, false
		}
		m.index = boardMove(rows, m.index, key)
		target = m.selectedTarget()
	case "right", "l", "left", "h":
		forward := key == "right" || key == "l"
		switch {
		case m.previewFocused:
			return m, nil, false
		case !ok:
			return m, nil, true
		case m.treeBoard:
			m.index = boardMove(rows, m.index, key)
			target = m.selectedTarget()
		case forward && selected.kind == treeGroupKind:
			delete(m.treeClosed, selected.target)
			m.persistView()
			target = m.firstInGroup(selected.groupKey)
		case !forward && selected.kind != treeGroupKind && selected.groupKey != "" && m.treeLens == lensAll && m.query == "":
			if m.treeClosed == nil {
				m.treeClosed = map[string]bool{}
			}
			m.treeClosed[foldTarget(selected.groupKey)] = true
			m.persistView()
			target = foldTarget(selected.groupKey)
		default:
			return m, nil, true
		}
	default:
		return m, nil, false
	}
	// A key clears the error it found, never one its own save just set.
	if m.err == previous {
		m.clearActionError()
	}
	m.restoreSelection(target)
	if selected, ok := m.selected(); ok {
		cmd := m.requestPreview(selected)
		return m, cmd, true
	}
	m.preview, m.loading = previewData{}, false
	return m, nil, true
}

// foldAll closes every project, or opens all when none is open, keeping the cursor's project.
func (m *dashboardModel) foldAll(notice bool) {
	// The board and a filtered list show no folds, so z there would rebuild
	// the saved folds from a partial list.
	if m.treeBoard || m.treeLens != lensAll || m.query != "" {
		if notice {
			m.setNotice("Folds: clear the filter and use the list first")
		}
		return
	}
	rows := m.rows()
	closing := false
	for _, row := range rows {
		closing = closing || row.kind != treeGroupKind
	}
	selected, ok := m.selected()
	m.treeClosed = map[string]bool{}
	if closing {
		for _, row := range rows {
			if row.groupKey != "" {
				m.treeClosed[foldTarget(row.groupKey)] = true
			}
		}
	}
	if ok && closing && selected.groupKey != "" {
		m.restoreSelection(foldTarget(selected.groupKey))
	} else if ok && selected.kind == treeGroupKind {
		m.restoreSelection(m.firstInGroup(selected.groupKey))
	} else if ok {
		m.restoreSelection(selected.target)
	}
	if notice {
		m.setNotice("Projects: " + map[bool]string{true: "all closed", false: "all open"}[closing])
	}
}

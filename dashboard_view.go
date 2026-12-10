package main

import (
	"cmp"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func (m dashboardModel) View() string {
	width, height := max(1, m.width), max(1, m.height)
	if width < 40 || height < 10 {
		// Short enough that the current size still shows in 40 columns.
		message := fmt.Sprintf("Need 40×10, have %d×%d", width, height)
		lines := []string{ansi.Truncate(message, width, "…")}
		for len(lines) < height {
			lines = append(lines, "")
		}
		for index := range lines {
			lines[index] = padANSI(lines[index], width)
		}
		return paintDashboardBackground(strings.Join(lines, "\n"))
	}
	if m.help {
		return paintDashboardBackground(m.renderHelp(width))
	}
	if m.diff {
		return paintDashboardBackground(m.renderDiff(width))
	}
	parts := []string{m.renderHeader(width)}
	if m.confirmationNeedsFullHeight() {
		parts = append(parts, m.renderPreview(width))
	} else if m.actionSidebar() {
		sidebarWidth := m.actionSidebarWidth()
		parts = append(parts, lipgloss.JoinHorizontal(lipgloss.Top, m.renderTable(width-sidebarWidth), m.renderActionMenu(sidebarWidth, m.contentHeight()+1)))
	} else if m.wideLayout() {
		leftWidth := m.wideTableWidth()
		parts = append(parts, lipgloss.JoinHorizontal(lipgloss.Top, m.renderTable(leftWidth), m.renderPreview(width-leftWidth)))
	} else {
		parts = append(parts, m.renderTable(width))
		if m.previewShown() {
			parts = append(parts, m.renderPreview(width))
		}
	}
	if !m.actionSidebar() {
		parts = append(parts, m.renderFooter(width))
	}
	return paintDashboardBackground(strings.Join(parts, "\n"))
}

func (m dashboardModel) renderHeader(width int) string {
	labels := m.tabLabels()
	parts := make([]string, tabCount)
	for tab, label := range labels {
		parts[tab] = tabView(label, m.tab == tab)
	}
	header := "  " + strings.Join(parts, borderStyle.Render(" │ "))
	mode, state := m.modeLabel(), m.refreshState()
	if mode != "" {
		status := infoStyle.Render(mode)
		if state != "" {
			fullStatus := status + mutedStyle.Render(" · "+state)
			if ansi.StringWidth(header+"  "+fullStatus) <= width {
				status = fullStatus
			}
		}
		header = ansi.Truncate(header, max(0, width-ansi.StringWidth(status)-2), "")
		header += strings.Repeat(" ", max(2, width-ansi.StringWidth(header)-ansi.StringWidth(status))) + status
	} else if state != "" && ansi.StringWidth(header+"  "+state) <= width {
		header += strings.Repeat(" ", max(2, width-ansi.StringWidth(header)-ansi.StringWidth(state))) + mutedStyle.Render(state)
	}
	return padANSI(header, width) + "\n" + borderStyle.Render(strings.Repeat("─", width))
}

func (m dashboardModel) refreshState() string {
	if m.refreshPaused() {
		return ""
	}
	if m.fetching {
		return "fetching"
	}
	if m.tab == tabThreads && m.threadsIndexing {
		return "indexing"
	}
	if m.remoteSearch() && m.remote.fetching {
		return "fetching repos"
	}
	if m.remoteSearch() && m.remote.err != nil {
		return "repos unavailable"
	}
	inFlight := [...]bool{m.agentsInFlight, m.worktreesInFlight, m.sessionsInFlight, m.threadsInFlight}[m.tab]
	loaded := [...]bool{m.agentsLoaded, m.worktreesLoaded, m.sessionsLoaded, m.threadsLoaded}[m.tab]
	if inFlight && !loaded {
		return "refreshing"
	}
	viewErr := [...]error{m.agentErr, m.worktreeErr, m.sessionsErr, m.threadsErr}[m.tab]
	updated := m.lastRefresh[m.tab]
	if viewErr != nil {
		return "stale"
	}
	if updated.IsZero() {
		if (m.tab == tabAgents || m.tab == tabWorktrees) && len(m.gitCache) > 0 {
			return "cached"
		}
		return "waiting"
	}
	if m.now.Sub(updated) > staleThreshold {
		return "stale"
	}
	return ""
}

func (m dashboardModel) modeLabel() string {
	switch {
	case m.themePicker:
		return "THEME"
	case m.actionMenu:
		return "ACTIONS"
	case m.action == actionRunning || m.action == actionAgentNaming:
		return "WORKING"
	case m.action != actionNone:
		return "CONFIRM"
	case m.filter:
		return "SEARCH"
	case m.previewFocused:
		return "PREVIEW"
	default:
		return ""
	}
}

func (m dashboardModel) tabLabels() [tabCount]string {
	liveSessions, localSessions := 0, 0
	for _, session := range m.sessions {
		if session.muxSessionID != "" {
			liveSessions++
		}
		if session.sessionSource != "remote" {
			localSessions++
		}
	}
	labels := [tabCount]string{
		fmt.Sprintf("Agents %d", len(m.agents)),
		fmt.Sprintf("Worktrees %d", len(m.worktrees)),
		fmt.Sprintf("Sessions %d/%d", liveSessions, localSessions),
		fmt.Sprintf("History %d", len(m.threadRows())),
	}
	if !m.threadsLoaded {
		labels[tabThreads] = "History"
	}
	switch m.tab {
	case tabAgents:
		labels[tabAgents] = fmt.Sprintf("[Agents %d]", len(m.agents))
		if m.scope == scopeSession {
			labels[tabAgents] = fmt.Sprintf("[Agents %d · %s]", len(m.agents), m.scope.displayLabel())
		}
	case tabThreads:
		// The footer names the filter and scope; the label adds only what is not the default.
		label := fmt.Sprintf("History %d", len(m.threadRows()))
		if m.threadFilter != threadFilterClosed {
			label += " · " + m.threadFilter.label()
		}
		if m.threadProject {
			label += " · " + m.threadScopeLabel()
		}
		labels[tabThreads] = "[" + label + "]"
	case tabSessions:
		labels[tabSessions] = fmt.Sprintf("[Sessions %d/%d · %s]", liveSessions, localSessions, m.sessionFilter.label())
	default:
		labels[m.tab] = "[" + labels[m.tab] + "]"
		// Only the wider scope is labeled; one repository is the usual view.
		if m.worktreeScopeAll {
			labels[m.tab] = fmt.Sprintf("[Worktrees %d · All]", len(m.worktrees))
		}
	}
	if 2+ansi.StringWidth(strings.Join(labels[:], " │ ")) > m.width {
		labels[tabAgents] = fmt.Sprintf("Agents %d", len(m.agents))
		if m.tab == tabAgents {
			labels[tabAgents] = "[" + labels[tabAgents] + "]"
		}
		if m.tab == tabWorktrees {
			labels[tabWorktrees] = fmt.Sprintf("[Worktrees %d]", len(m.worktrees))
		}
	}
	if 2+ansi.StringWidth(strings.Join(labels[:], " │ ")) > m.width {
		labels[tabThreads] = "H"
		if m.tab == tabThreads {
			labels = [tabCount]string{fmt.Sprintf("A %d", len(m.agents)), fmt.Sprintf("W %d", len(m.worktrees)), "S", fmt.Sprintf("[H %d %s]", len(m.threadRows()), m.threadFilter.label())}
		}
	}
	if m.tab == tabSessions && 2+ansi.StringWidth(strings.Join(labels[:], " │ ")) > m.width {
		labels[tabAgents] = fmt.Sprintf("A %d", len(m.agents))
		labels[tabWorktrees] = fmt.Sprintf("W %d", len(m.worktrees))
		labels[tabSessions] = fmt.Sprintf("[S %d/%d %s]", liveSessions, localSessions, m.sessionFilter.label())
	}
	return labels
}

func (m dashboardModel) tabHitboxes() [tabCount][2]int {
	labels := m.tabLabels()
	var hitboxes [tabCount][2]int
	start := 2
	for tab, label := range labels {
		end := start + ansi.StringWidth(label)
		hitboxes[tab] = [2]int{start, end}
		start = end + ansi.StringWidth(" │ ")
	}
	return hitboxes
}

func tabView(name string, active bool) string {
	if active {
		return headerStyle.Render(name)
	}
	return mutedStyle.Render(name)
}

func (m dashboardModel) renderTable(width int) string {
	rows := m.rows()
	height := m.tableHeight()
	start := m.visibleRowStart()
	columns := m.columns(width, rows)

	lines := []string{m.tableHeader(width, columns)}
	for index := start; index < len(rows) && len(lines) < height; index++ {
		lines = append(lines, m.tableRow(rows[index], index, width, columns))
	}
	if len(rows) == 0 && len(lines) < height {
		label := "live agents"
		loaded := m.agentsLoaded
		switch m.tab {
		case tabWorktrees:
			label, loaded = "worktrees", m.worktreesLoaded
		case tabSessions:
			label, loaded = "sessions", m.sessionsLoaded
		case tabThreads:
			label, loaded = "past sessions", m.threadsLoaded
		}
		message := "No " + label + "."
		if !loaded {
			message = "Loading " + label + "…"
		} else if m.tab == tabWorktrees && m.worktreeErr != nil && strings.Contains(strings.ToLower(m.worktreeErr.Error()), "not a git repository") {
			message = "Not a Git repo. Run jumpmux in one."
			if !m.worktreeScopeAll {
				message += " s shows all repos."
			}
		} else if m.tab == tabThreads && m.query != "" {
			message = "No past sessions match “" + safeText(m.query) + "”. Esc clears search."
			switch {
			case m.threadFilter == threadFilterClosed && !m.threadProject:
				message = "No closed sessions match “" + safeText(m.query) + "”. Ctrl+f includes live ones."
			case m.threadFilter != threadFilterAll || m.threadProject:
				message = "No " + strings.ToLower(m.threadFilter.label()) + " sessions match in " + strings.ToLower(m.threadScopeLabel()) + ". Ctrl+f and Ctrl+a widen."
			}
		} else if m.tab == tabThreads && (m.threadFilter != threadFilterAll || m.threadProject) {
			message = "No " + strings.ToLower(m.threadFilter.label()) + " sessions in " + strings.ToLower(m.threadScopeLabel()) + ". Ctrl+f changes the filter, Ctrl+a the scope."
		} else if m.tab == tabThreads {
			message = "No Pi sessions found."
		} else if m.query != "" {
			if m.tab == tabSessions {
				message = "No sessions match “" + safeText(m.query) + "”. Esc clears search."
			} else {
				message = "No matches for /" + safeText(m.query) + ". Esc clears search."
			}
		} else if m.tab == tabSessions && m.sessionFilter != sessionFilterAll {
			message = "No " + strings.ToLower(m.sessionFilter.label()) + " sessions. Ctrl+f changes filter."
		} else if m.tab == tabAgents && m.scope == scopeSession {
			message = "No agents in this tmux session. Press s to show all."
		} else {
			switch m.tab {
			case tabSessions:
				message += " Add [sessions.entries] or start tmux."
			case tabWorktrees:
				message += " Press a to add one."
			default:
				if m.extensionMissing {
					message += " Run jumpmux setup, then start Pi in tmux."
				} else {
					message += " Start Pi in tmux."
				}
			}
		}
		lines = append(lines, mutedStyle.Render("  "+message))
	}
	if note := m.remoteNote(); note != "" && len(lines) < height {
		lines = append(lines, padANSI(mutedStyle.Render(ansi.Truncate("  "+note, width, "…")), width))
	}
	for len(lines) < height {
		lines = append(lines, strings.Repeat(" ", width))
	}
	return strings.Join(lines, "\n")
}

// remoteSearch reports whether the Sessions search would list uncloned
// repositories; the Live, Configured, and Discovered filters never do.
func (m dashboardModel) remoteSearch() bool {
	return m.tab == tabSessions && m.query != "" && (m.sessionFilter == sessionFilterAll || m.sessionFilter == sessionFilterInactive)
}

// remoteNote explains missing remote results under a search.
func (m dashboardModel) remoteNote() string {
	switch {
	case !m.remoteSearch():
		return ""
	case m.remote.fetching:
		return "Fetching GitHub repositories…"
	case m.remote.err != nil:
		return "GitHub repositories unavailable: " + dashboardErrorText(m.remote.err)
	}
	return ""
}

type tableColumns struct {
	number, project, worktree, where, git, pr, status, elapsed, tail int
	name, path, agents, windows, last                                int
}

func (m dashboardModel) columns(width int, rows []item) tableColumns {
	if m.tab == tabThreads {
		// Title, Project, Updated. State shows only when live sessions can be
		// listed; among closed ones it would be a column of dashes.
		c := tableColumns{number: 9, elapsed: 9, project: 8}
		if m.threadFilter != threadFilterClosed {
			c.status = 6
		}
		for _, thread := range rows {
			c.project = max(c.project, ansi.StringWidth(agentProject(thread))+2)
		}
		c.project = min(c.project, 24)
		if width < 70 {
			c.number = 0
		}
		if width < 56 {
			c.project = 0
		}
		c.tail = max(1, width-2-c.number-c.status-c.project-c.elapsed)
		return c
	}
	if m.tab == tabSessions {
		name, windows, last := 9, 5, 11
		for _, item := range rows {
			name = min(28, max(name, ansi.StringWidth(item.title)+8))
		}
		agents := 0
		if width >= 80 && len(m.allAgents) > 0 {
			agents = 12
		}
		return tableColumns{name: name, path: max(1, width-2-name-agents-windows-last), agents: agents, windows: windows, last: last}
	}
	if m.tab == tabAgents {
		return m.agentColumns(width, rows)
	}
	project, worktree, git, pr := 8, 9, 5, 4
	for _, item := range rows {
		gitItem := m.gitItem(item)
		gitText, prStatus := gitStatusText(gitItem, m.now), prText(gitItem, m.now)
		project = max(project, ansi.StringWidth(projectName(item.cwd))+2)
		worktree = max(worktree, ansi.StringWidth(m.displayWorktree(item))+1)
		git = max(git, ansi.StringWidth(gitText)+1)
		pr = max(pr, ansi.StringWidth(prStatus))
	}
	project = min(project, 22)
	worktree = min(worktree, 26)
	git = min(git, 30)
	pr = min(pr, 20) + 1
	minimumFullWidth := 4 + 22 + pr + 4 + 5 + 8
	if width < max(60, minimumFullWidth) {
		worktree = min(worktree, 12)
		git = min(git, 12)
		return m.hideColumns(tableColumns{number: 2, worktree: worktree, git: git, status: 4, tail: max(1, width-4-worktree-git-4)})
	}
	reserve := 4 + pr + 4 + 5 + 8
	budget := max(22, width-reserve)
	for project+worktree+git > budget {
		switch {
		case project >= worktree && project >= git && project > 8:
			project--
		case worktree >= git && worktree > 9:
			worktree--
		case git > 5:
			git--
		}
	}
	fixed := 4 + project + worktree + git + pr + 4 + 5
	return m.hideColumns(tableColumns{number: 2, project: project, worktree: worktree, git: git, pr: pr, status: 4, elapsed: 5, tail: max(1, width-fixed)})
}

// columnWidth points at the width of a configurable column of the current tab.
func (c *tableColumns) columnWidth(name string) *int {
	switch name {
	case "number":
		return &c.number
	case "project":
		return &c.project
	case "branch", "worktree":
		return &c.worktree
	case "git":
		return &c.git
	case "pr":
		return &c.pr
	case "where":
		return &c.where
	case "status", "mux":
		return &c.status
	case "age":
		return &c.elapsed
	}
	return &c.tail
}

// hideColumns gives the width of columns left out of the configuration to the
// filling column, Title or Agent; without it, the room stays at the row's end.
func (m dashboardModel) hideColumns(c tableColumns) tableColumns {
	fill := defaultColumns[m.tab][len(defaultColumns[m.tab])-1]
	freed := 0
	for _, name := range defaultColumns[m.tab] {
		if name != fill && !slices.Contains(m.columnOrder[m.tab], name) {
			width := c.columnWidth(name)
			freed, *width = freed+*width, 0
		}
	}
	c.tail += freed
	if !slices.Contains(m.columnOrder[m.tab], fill) {
		c.tail = 0
	}
	return c
}

// agentColumns keeps the title at a third of the row: name columns shrink
// first, then whole columns go, least identifying first. Where always stays.
func (m dashboardModel) agentColumns(width int, rows []item) tableColumns {
	minTitle := max(20, width/3)
	c := tableColumns{number: 2, project: 8, worktree: 7, where: 6, status: 7}
	fullWhere := c.where
	for _, item := range rows {
		gitItem := m.gitItem(item)
		c.project = max(c.project, ansi.StringWidth(agentProject(item))+2)
		c.worktree = max(c.worktree, ansi.StringWidth(agentBranch(gitItem))+2)
		c.where = max(c.where, ansi.StringWidth(m.agentWhere(item, true))+2)
		fullWhere = max(fullWhere, ansi.StringWidth(m.agentWhere(item, false))+2)
		c.status = max(c.status, agentStatusWidth(item, m.now)+2)
		// Git and PR take room only while some agent has something to show there.
		if text := agentGitText(gitItem, m.now); text != "" {
			c.git = max(c.git, 4, ansi.StringWidth(text)+2)
		}
		if text := agentPRText(gitItem, m.now); text != "" {
			c.pr = max(c.pr, 3, ansi.StringWidth(text)+2)
		}
	}
	c.project, c.worktree, c.where, fullWhere = min(c.project, 26), min(c.worktree, 26), min(c.where, 18), min(fullWhere, 18)
	c.git, c.pr, c.status = min(c.git, 30), min(c.pr, 21), min(c.status, 10)
	// Hidden columns take no room, so nothing visible is dropped for them.
	for _, name := range defaultColumns[tabAgents] {
		if !slices.Contains(m.columnOrder[tabAgents], name) {
			*c.columnWidth(name) = 0
		}
	}
	if !slices.Contains(m.columnOrder[tabAgents], "title") {
		minTitle = 0
	}
	natural := c
	for level, dropped := range []*int{nil, &natural.git, &natural.pr, &natural.worktree, &natural.project} {
		if dropped != nil {
			*dropped = 0
		}
		// Without the Project column, Where names the session in full.
		if natural.project == 0 {
			natural.where = fullWhere
		}
		c = natural
		// Git goes before the names are cut short; after that they may shrink further.
		floor := 10
		if level == 0 {
			floor = 16
		}
		title := func() int {
			return width - 2 - c.number - c.status - c.project - c.worktree - c.where - c.git - c.pr
		}
	shrink:
		for title() < minTitle {
			switch {
			case c.git > 14:
				c.git--
			case c.worktree > floor && c.worktree >= c.project:
				c.worktree--
			case c.project > floor:
				c.project--
			case c.where > 8:
				c.where--
			default:
				break shrink
			}
		}
		c.tail = max(1, title())
		if c.tail >= minTitle {
			break
		}
	}
	if minTitle == 0 {
		c.tail = 0
	}
	return c
}

func (m dashboardModel) tableHeader(width int, c tableColumns) string {
	cells := []string{}
	if m.tab == tabThreads {
		cells = append(cells, cell("ID", c.number), cell("State", c.status), cell("Title", c.tail), cell("Project", c.project), cell("Updated", c.elapsed))
		return headerStyle.Render("  " + ansi.Truncate(strings.Join(cells, ""), width-2, ""))
	}
	if m.tab == tabSessions {
		cells = append(cells, cell("Session", c.name), cell("Path", c.path))
		if c.agents > 0 {
			cells = append(cells, cell("Agent", c.agents))
		}
		cells = append(cells, cell("Win", c.windows), cell("Last", c.last))
		return headerStyle.Render("  " + ansi.Truncate(strings.Join(cells, ""), width-2, ""))
	}
	for _, name := range m.columnOrder[m.tab] {
		if size := *c.columnWidth(name); size > 0 {
			cells = append(cells, cell(columnHeaders[name], size))
		}
	}
	return headerStyle.Render("  " + ansi.Truncate(strings.Join(cells, ""), width-2, ""))
}

func (m dashboardModel) tableRow(item item, index, width int, c tableColumns) string {
	var background *lipgloss.AdaptiveColor
	if index == m.index {
		background = &selectedColor
	}
	worktreeStyle := textStyle
	marker := "  "
	if index == m.index {
		marker = "> "
	} else if item.current {
		marker = "▌ "
	}
	prefix := renderCell(textStyle, marker, 2, background)

	line := prefix
	if m.tab == tabThreads {
		state := threadState(item)
		stateStyle := mutedStyle
		if item.pane != "" {
			stateStyle = statusStyle(item, m.now)
		}
		title, titleStyle := item.title, textStyle
		if title == "" {
			title, titleStyle = "(no prompt yet)", mutedStyle
		}
		// The short ID is what jumpmux history open and pi --session take.
		if c.number > 0 {
			line += renderCell(mutedStyle, threadShortID(item), c.number, background)
		}
		if c.status > 0 {
			line += renderCell(stateStyle, state, c.status, background)
		}
		line += renderCell(titleStyle, fitCell(title, c.tail), c.tail, background)
		line += renderCell(mutedStyle, fitCell(agentProject(item), c.project), c.project, background)
		line += renderCell(mutedStyle, threadAge(item.updated), c.elapsed, background)
		return padANSIBackground(line, width, background)
	}
	if m.tab == tabSessions {
		icon, style := sessionIcon(item)
		windows, last := "-", "-"
		if item.muxSessionID != "" {
			windows = strconv.Itoa(item.tmuxWindows)
		}
		if !item.lastAttached.IsZero() {
			last = relativeAge(item.lastAttached)
		}
		name, path := icon+" "+item.title, compactHome(item.cwd)
		if item.sessionSource == "remote" {
			path = "remote, not cloned"
		}
		line += renderCell(style, name, c.name, background) + renderCell(textStyle, path, c.path, background)
		if c.agents > 0 {
			line += sessionAgentsCell(m.sessionAgents(item), c.agents, m.now, background)
		}
		line += renderCell(mutedStyle, windows, c.windows, background) + renderCell(mutedStyle, last, c.last, background)
		return padANSIBackground(line, width, background)
	}
	gitItem := m.gitItem(item)
	jumpKey := ""
	if number := m.jumpNumber(item, index); number > 0 {
		jumpKey = strconv.Itoa(number)
	}
	// An idle agent's row is dim, so the ones that work or need you stand out.
	// The agent you are in and the selected row stay readable: one is where you
	// are, the other is what you are looking at.
	idle := m.tab == tabAgents && agentIdle(item) && !item.current && index != m.index
	agentStyle := textStyle
	if idle {
		agentStyle = mutedStyle
	}
	for _, name := range m.columnOrder[m.tab] {
		size := *c.columnWidth(name)
		if size == 0 {
			continue
		}
		switch name {
		case "number":
			line += renderCell(keycapStyle, jumpKey, size, background)
		case "git":
			if m.tab != tabAgents {
				line += gitStatusCell(gitItem, size, m.now, background)
			} else if agentGitText(gitItem, m.now) == "" {
				line += renderCell(mutedStyle, "", size, background)
			} else {
				line += compactGitStatusCell(gitItem, size, m.now, background)
			}
		case "pr":
			if m.tab != tabAgents {
				line += prCell(gitItem, size, m.now, background)
			} else if agentPRText(gitItem, m.now) == "" {
				line += renderCell(mutedStyle, "", size, background)
			} else {
				line += compactPRCell(gitItem, size, m.now, background)
			}
		case "project":
			if m.tab == tabAgents {
				line += renderCell(agentStyle, fitCell(agentProject(item), size), size, background)
			} else {
				line += renderCell(worktreeStyle, projectName(item.cwd), size, background)
			}
		case "branch":
			branch, style := agentBranch(gitItem), agentStyle
			// The default branch is the usual case; a feature branch is what stands out.
			switch branch {
			case "-":
				branch = ""
			case "main", "master":
				style = mutedStyle
			}
			line += renderCell(style, fitCell(branch, size), size, background)
		case "where":
			style := infoStyle
			if idle {
				style = mutedStyle
			}
			line += dashCell(style, fitWhere(m.agentWhere(item, c.project > 0), size-1), size, background)
		case "status":
			style := statusStyle(item, m.now)
			if idle {
				style = mutedStyle
			}
			line += renderCell(style, agentStatusText(item, m.now), size, background)
		case "title":
			line += renderCell(agentStyle, fitCell(item.title, size), size, background)
		case "worktree":
			line += renderCell(worktreeStyle, m.displayWorktree(item), size, background)
		case "mux":
			line += muxCell(item, size, background)
		case "age":
			age := "-"
			if !item.updated.IsZero() {
				age = relativeAge(item.updated)
			}
			line += renderCell(mutedStyle, age, size, background)
		case "agent":
			line += agentSummaryCell(item, size, m.now, background, m.agentsLoaded, m.agentErr)
		}
	}
	return padANSIBackground(line, width, background)
}

var columnHeaders = map[string]string{
	"number": "#", "project": "Project", "branch": "Branch", "worktree": "Worktree", "git": "Git", "pr": "PR",
	"where": "Where", "status": "Status", "title": "Title", "mux": "Mux", "age": "Age", "agent": "Agent",
}

// sessionAgents lists the agents running in a live tmux session, in attention order.
func (m dashboardModel) sessionAgents(session item) []item {
	var agents []item
	for _, agent := range m.allAgents {
		if agent.muxSessionID == session.muxSessionID {
			agents = append(agents, agent)
		}
	}
	return agents
}

// agentProject shows the home directory as "~", not as a project named after the user.
func agentProject(agent item) string {
	if compactHome(agent.cwd) == "~" {
		return "~"
	}
	return projectName(agent.cwd)
}

// agentBranch is the real Git branch, or "-" outside Git; never the directory name.
func agentBranch(gitItem item) string {
	return cmp.Or(safeText(gitItem.branch), "-")
}

// agentGitText and agentPRText are empty when there is nothing to report, so
// the cell stays blank and an all-blank column is hidden.
func agentGitText(gitItem item, now time.Time) string {
	// Check first: formatting an unloaded state would draw a spinner nobody sees.
	if !gitItem.gitLoaded {
		return ""
	}
	if text := compactGitStatusText(gitItem, now); text != "-" {
		return text
	}
	return ""
}

func agentPRText(gitItem item, now time.Time) string {
	if gitItem.prNumber == 0 {
		return ""
	}
	return compactPRText(gitItem, now)
}

// agentWhere is the tmux session:window, plus the pane index when agents share
// a window. With short, a session named after the project shows as :window;
// that is only clear while the Project column is on the row.
func (m dashboardModel) agentWhere(agent item, short bool) string {
	session, where := safeText(agent.muxSessionName), safeText(agent.muxWindowIndex)
	if session == "" {
		return "-"
	}
	if where == "" {
		return session
	}
	// A session named after the project says nothing new; only the window does.
	if short && session == tmuxSessionName(agentProject(agent)) {
		session = ""
	}
	if agent.paneIndex != "" && slices.ContainsFunc(m.agents, func(other item) bool {
		return other.target != agent.target && other.muxSessionName == agent.muxSessionName && other.muxWindowIndex == agent.muxWindowIndex
	}) {
		where += "." + safeText(agent.paneIndex)
	}
	return session + ":" + where
}

// fitCell marks a value cut to its cell with …; cell() keeps one column as the gap.
func fitCell(value string, width int) string {
	return ansi.Truncate(safeText(value), max(0, width-1), "…")
}

// fitWhere shortens the session name with … so the window stays visible.
func fitWhere(where string, width int) string {
	index := strings.LastIndex(where, ":")
	if ansi.StringWidth(where) <= width || index < 0 {
		return where
	}
	tail := where[index:]
	return ansi.Truncate(where[:index], max(1, width-ansi.StringWidth(tail)), "…") + tail
}

// dashCell mutes the "-" placeholder.
func dashCell(style lipgloss.Style, value string, width int, background *lipgloss.AdaptiveColor) string {
	if value == "-" {
		style = mutedStyle
	}
	return renderCell(style, value, width, background)
}

func (m dashboardModel) displayWorktree(item item) string {
	if item.kind == "worktree" {
		return item.branch
	}
	if wt, ok := m.matchingWorktree(item); ok {
		return wt.branch
	}
	return worktreeName(item.cwd)
}

func (m dashboardModel) gitItem(selected item) item {
	if selected.kind == "worktree" {
		return selected
	}
	worktree, hasWorktree := m.matchingWorktree(selected)
	if hasWorktree && worktree.gitLoaded {
		return worktree
	}
	if detail, ok := m.agentGit[selected.cwd]; ok {
		return detail
	}
	if hasWorktree {
		return worktree
	}
	return item{}
}

func (m dashboardModel) matchingWorktree(session item) (item, bool) {
	best := item{}
	for _, wt := range m.worktrees {
		if pathWithin(session.cwd, wt.cwd) && len(wt.cwd) > len(best.cwd) {
			best = wt
		}
	}
	return best, best.cwd != ""
}

// prompting reports whether the preview panel shows a prompt instead of a preview.
func (m dashboardModel) prompting() bool {
	return m.confirming() || m.action == actionAddWorktree
}

// confirmationNeedsFullHeight takes the table's rows when the full prompt does
// not fit the preview panel; renderPreview falls back to the compact prompt
// only when even the full height is too short.
func (m dashboardModel) confirmationNeedsFullHeight() bool {
	return m.prompting() && m.previewHeight() < len(m.promptLines(false))+2
}

func (m dashboardModel) renderPreview(width int) string {
	height := m.previewHeight()
	if m.confirmationNeedsFullHeight() {
		height = m.contentHeight()
	}
	if m.themePicker {
		return m.renderThemePicker(width, height)
	}
	if m.actionMenu {
		return m.renderActionMenu(width, height)
	}
	if m.prompting() {
		title := "Remove worktree"
		switch m.action {
		case actionAddWorktree:
			title = "Add worktree"
		case actionRemoveSession:
			title = "Remove session"
		case actionCloneRepository:
			title = "Clone repository"
		case actionRemoveAgent:
			title = "Remove agent"
		case actionCleanupWorktree:
			title = "Clean up stale record"
		case actionRebaseWorktree:
			title = "Rebase worktree"
		case actionMergeWorktree:
			title = "Merge worktree"
		case actionRemoveMerged:
			title = "Remove merged worktrees"
		}
		lines := m.promptLines(false)
		if len(lines) > height-2 {
			lines = m.promptLines(true)
		}
		if width >= 60 {
			padded := make([]string, len(lines))
			for index, line := range lines {
				if line != "" {
					padded[index] = " " + line
				}
			}
			lines = padded
		}
		return renderPanel(title, lines, width, height, 0, 0, false, true)
	}
	selected, hasSelection := m.selected()
	if !hasSelection {
		loaded := m.agentsLoaded
		switch m.tab {
		case tabWorktrees:
			loaded = m.worktreesLoaded
		case tabSessions:
			loaded = m.sessionsLoaded
		}
		message := "No selection."
		if !loaded {
			message = "Loading…"
		}
		return renderPanel("Preview", []string{message}, width, height, 0, 0, false, true)
	}
	if m.loading || m.preview.target == "" || m.preview.target != selected.target {
		return renderPanel(m.previewTitle(selected, m.previewLabel(selected, "Preview: "+m.displayWorktree(selected))), []string{"Loading…"}, width, height, 0, 0, false, true)
	}
	title := m.previewTitle(selected, m.previewLabel(selected, m.preview.title))
	lines := m.preview.lines
	if selected.kind == "thread" {
		// The row already shows the title, so the panel names where it ran.
		title = safeText(agentProject(selected))
		if branch := agentBranch(m.gitItem(selected)); branch != "-" {
			title += " · " + branch
		}
		if selected.pane != "" {
			title += " · live"
		}
		lines = threadPreviewLines(selected, width-4)
	}
	if selected.kind == "session" {
		lines = append([]string(nil), lines...)
		index := 0
		if location := paneLocation(selected); location != "" && len(lines) > index && lines[index] == "Pane "+location {
			lines[index] = mutedStyle.Render("Pane ") + textStyle.Render(location)
			index++
		}
		git := m.gitItem(selected)
		if failed := failedChecksPreview(git.prFailedChecks); git.prCheck == checkFailure && failed != "" && len(lines) > index && lines[index] == failed {
			lines[index] = failedChecksPreviewStyled(git.prFailedChecks)
		}
	}
	if m.tab != tabWorktrees || m.preview.rightTitle == "" || width < 60 {
		return renderPanel(title, lines, width, height, m.previewOffset, m.xOffset, false, true)
	}
	leftWidth := min(40, width/2)
	left := renderPanel(title, lines, leftWidth, height, m.previewOffset, m.xOffset, false, m.panelFocus == panelLeft)
	right := renderPanel(m.preview.rightTitle, styleGitLog(m.preview.rightLines), width-leftWidth, height, m.rightOffset, m.xOffset, false, m.panelFocus == panelRight)
	return lipgloss.JoinHorizontal(lipgloss.Top, left, right)
}

// previewLabel names an agent's preview as its row does: project, with ~ for
// home, then the Git branch when there is one.
func (m dashboardModel) previewLabel(selected item, label string) string {
	if selected.kind != "session" {
		return label
	}
	label = safeText(agentProject(selected))
	if branch := agentBranch(m.gitItem(selected)); branch != "-" {
		label += " · " + branch
	}
	return label
}

func (m dashboardModel) previewTitle(selected item, title string) string {
	identity := selected.title
	if identity == "" {
		identity = m.displayWorktree(selected)
	}
	state := "cached"
	switch selected.kind {
	case "thread":
		state = "closed"
		if selected.pane != "" {
			state = "live"
		}
		if selected.thread.Model != "" {
			state += " · " + safeText(selected.thread.Model)
		}
	case "tmux-session":
		if selected.muxSessionID != "" {
			state = "live"
		} else if selected.sessionSource == "config" {
			state = "configured"
		} else if selected.sessionSource == "remote" {
			state = "remote"
		} else {
			state = "discovered"
		}
	case "worktree":
		if selected.gitLoaded {
			state = "clean"
			if selected.dirty {
				state = "dirty"
			}
		}
	}
	feedback := m.previewFollowLabel()
	// An agent's row already shows its title and state, so the panel names only
	// the project and branch.
	if selected.kind == "session" {
		if feedback != "" {
			return title + " · " + feedback
		}
		return title
	}
	if feedback != "" {
		return title + " · " + safeText(identity) + " · " + state + " · " + feedback
	}
	return title + " · " + safeText(identity) + " · " + state
}

func (m dashboardModel) renderActionMenu(width, height int) string {
	lines, _, offset := m.actionMenuLines(width, height)
	if !m.actionSidebar() {
		return renderPanel("Actions", lines, width, height, offset, 0, false, true)
	}
	title := [...]string{"AGENT ACTIONS", "WORKTREE ACTIONS", "SESSION ACTIONS", "HISTORY ACTIONS"}[m.tab]
	return renderActionSidebar(title, lines, width, height, offset)
}

// actionMenuLines builds the menu body, the line of each entry, and the scroll
// offset that keeps the selected entry visible.
func (m dashboardModel) actionMenuLines(width, height int) ([]string, []int, int) {
	lines, entryLines := m.actionMenuBody(width)
	selectedLine := 0
	if len(entryLines) > 0 {
		selectedLine = entryLines[m.actionMenuIndex%len(entryLines)]
	}
	return lines, entryLines, max(0, selectedLine-max(1, height-2)+1)
}

// actionMenuEntryAt maps a click to the menu entry drawn at that cell.
func (m dashboardModel) actionMenuEntryAt(x, y int) (int, bool) {
	left, top, width, height := 0, 2+m.tableHeight(), m.width, max(3, m.previewHeight())
	if m.actionSidebar() {
		width = m.actionSidebarWidth()
		left, top, height = m.width-width, 2, max(6, m.contentHeight()+1)
	}
	lines, entryLines, offset := m.actionMenuLines(width, height)
	inner := height - 2
	offset = min(offset, max(0, len(lines)-inner))
	row := y - top - 1
	if x <= left || x >= left+width-1 || row < 0 || row >= inner {
		return 0, false
	}
	index := slices.Index(entryLines, row+offset)
	return index, index >= 0
}

// actionMenuBody returns the menu lines and, for each entry, the line it is on.
func (m dashboardModel) actionMenuBody(width int) ([]string, []int) {
	entries := m.actionMenuEntries()
	entryLines := make([]int, 0, len(entries))
	selected := 0
	if len(entries) > 0 {
		selected = m.actionMenuIndex % len(entries)
	}
	if !m.actionSidebar() {
		lines := make([]string, 0, len(entries))
		for index, entry := range entries {
			style, marker := textStyle, "  "
			if index == selected {
				style, marker = selectedStyle.Inherit(textStyle), "> "
			}
			entryLines = append(entryLines, len(lines))
			lines = append(lines, style.Render(marker+"["+entry.key+"] "+entry.label))
		}
		if len(lines) == 0 {
			lines = []string{mutedStyle.Render("No actions available.")}
		}
		return lines, entryLines
	}
	lines := make([]string, 0, len(entries)+8)
	selectedItem, _ := m.selected()
	identity := selectedItem.title
	if !m.searchFirst() {
		identity = m.displayWorktree(selectedItem)
	}
	lines = append(lines, headerStyle.Render(truncate(safeText(identity), max(1, width-6))))
	if selectedItem.cwd != "" {
		lines = append(lines, mutedStyle.Render(truncate(safeText(compactHome(selectedItem.cwd)), max(1, width-6))))
	}
	lines = append(lines, "")
	lastGroup := ""
	for index, entry := range entries {
		group := actionMenuGroup(entry.action)
		if group != lastGroup {
			if lastGroup != "" {
				lines = append(lines, "")
			}
			lines = append(lines, mutedStyle.Render(strings.ToUpper(group)))
			lastGroup = group
		}
		line := "  [" + entry.key + "] " + entry.label
		entryLines = append(entryLines, len(lines))
		if index == selected {
			line = selectedStyle.Inherit(textStyle).Width(width - 2).Render("> [" + entry.key + "] " + entry.label)
		} else if entry.action == menuRemove {
			line = dangerStyle.Render(line)
		} else {
			line = textStyle.Render(line)
		}
		lines = append(lines, line)
	}
	if len(entries) == 0 {
		lines = append(lines, mutedStyle.Render("No actions available."))
	}
	return lines, entryLines
}

func renderActionSidebar(title string, lines []string, width, height, offset int) string {
	width, height = max(20, width), max(6, height)
	innerWidth, innerHeight := width-2, height-2
	offset = min(max(0, offset), max(0, len(lines)-innerHeight))
	titleView := headerStyle.Render(" " + title + " ")
	top := activeBorderStyle.Render("┌") + titleView + activeBorderStyle.Render(strings.Repeat("─", max(0, width-ansi.StringWidth(titleView)-2))+"┐")
	out := []string{top}
	for index := 0; index < innerHeight; index++ {
		line := ""
		if lineIndex := offset + index; lineIndex < len(lines) {
			line = clipLine(lines[lineIndex], innerWidth, 0)
		}
		out = append(out, activeBorderStyle.Render("│")+padANSI(line, innerWidth)+activeBorderStyle.Render("│"))
	}
	hint := mutedStyle.Render(" ↑↓ Navigate · key/↵ Run · Esc ")
	out = append(out, activeBorderStyle.Render("└")+hint+activeBorderStyle.Render(strings.Repeat("─", max(0, innerWidth-ansi.StringWidth(hint)))+"┘"))
	return strings.Join(out, "\n")
}

func actionMenuGroup(action menuAction) string {
	switch action {
	case menuOpen, menuDiff, menuPR, menuPreviousSession:
		return "Open"
	case menuAddWorktree:
		return "Create"
	case menuMarkAgentSeen, menuNextAttention:
		return "Attention"
	case menuRebase, menuMerge, menuCleanup, menuFetch:
		return "Manage"
	case menuRemove, menuRemoveMerged:
		return "Danger"
	default:
		return "Actions"
	}
}

// promptOption explains a footer choice; the label matches the footer's, so
// the panel never repeats the keys.
func promptOption(label, note string, noteStyle lipgloss.Style) string {
	return paint(headerStyle, fmt.Sprintf("%-8s", label)) + " " + noteStyle.Render(note)
}

// promptStatus renders a status line whose words carry the meaning; the icon
// and color only reinforce them.
func promptStatus(style lipgloss.Style, nerd, plain, text string) string {
	return style.Render(dashboardIcon(nerd, plain) + " " + text)
}

func promptDetail(text string) string {
	return mutedStyle.Render("  " + text)
}

// worktreePrompt lays out a worktree prompt: branch and path, then the body.
// The keys live in the footer. The compact form drops the heading so the body
// still fits a short panel.
func worktreePrompt(name, path string, body []string, compact bool) []string {
	var lines []string
	if !compact {
		if name != "" {
			lines = append(lines, headerStyle.Render(safeText(name)))
		}
		if path != "" {
			lines = append(lines, mutedStyle.Render(safeText(compactHome(path))))
		}
		if len(lines) > 0 {
			lines = append(lines, "")
		}
	}
	return append(lines, body...)
}

func (m dashboardModel) promptLines(compact bool) []string {
	target := m.actionTarget
	switch m.action {
	case actionAddWorktree:
		return m.addWorktreeLines(compact)
	case actionRemoveWorktree:
		return m.removeWorktreeLines(compact)
	case actionRemoveMerged:
		return m.removeMergedLines(compact)
	case actionRebaseWorktree:
		return worktreePrompt(m.displayWorktree(target), target.cwd, []string{
			textStyle.Render("Will rebase " + safeText(target.branch) + " onto the local default branch."),
			promptDetail("Commits may be rewritten. Conflicts leave the rebase open."),
			promptDetail("This does not fetch or remove the worktree."),
		}, compact)
	case actionMergeWorktree:
		return worktreePrompt(m.displayWorktree(target), target.cwd, []string{
			textStyle.Render("Will merge " + safeText(target.branch) + " into the local default branch."),
			promptDetail("Needs clean worktrees; keeps it."),
			promptDetail("Fast-forward only; commits stay intact."),
		}, compact)
	case actionCleanupWorktree:
		return worktreePrompt("", "", []string{
			textStyle.Render("Will remove stale record " + safeText(compactHome(target.cwd)) + "."),
			promptDetail("Other worktrees and the branch stay."),
		}, compact)
	case actionRemoveAgent:
		return []string{
			"Will close Pi in tmux pane " + safeText(target.pane) + ".",
			"Other panes and the worktree stay.",
		}
	case actionCloneRepository:
		return []string{
			"Will clone " + safeText(target.title) + " from GitHub into " + safeText(compactHome(target.cwd)) + ".",
			"Then opens its tmux session. Esc stops the clone.",
		}
	case actionRemoveSession:
		return []string{
			"Will kill tmux session " + safeText(target.title) + ".",
			"Configured entry stays in config.toml.",
		}
	}
	return nil
}

func (m dashboardModel) addWorktreeLines(compact bool) []string {
	branch := strings.TrimSpace(m.actionTextInput.Value())
	path := ""
	var body []string
	switch {
	case branch == "":
		body = []string{promptDetail("Type a branch name. Existing branches are reused.")}
	case m.branchRefsErr != nil:
		body = []string{promptStatus(dangerStyle, "󰅙", "X", "Could not read branches: "+safeText(m.branchRefsErr.Error()))}
	case m.branchRefs == nil:
		body = []string{promptDetail("Checking branches…")}
	case !validBranchName(branch):
		body = []string{promptStatus(dangerStyle, "󰅙", "X", "Not a valid branch name")}
	default:
		plan := m.branchRefs.plan(branch)
		if m.branchRefs.root != "" {
			path = worktreePath(m.branchRefs.root, branch)
		}
		arrow := func(text string) string { return promptStatus(infoStyle, "→", "->", text) }
		// Enter would fail in these cases, so say why instead of showing a path.
		problem := ""
		switch {
		case plan.source == branchRemoteName:
			problem = remoteNameError(branch, plan.ref).Error()
		case plan.source == branchNew && plan.ref == "":
			problem = "No local default branch; set origin/HEAD or create main"
		case plan.source == branchNew && !m.branchRefs.local[plan.ref]:
			problem = "Default branch " + plan.ref + " is not available locally"
		}
		if problem != "" {
			path, body = "", []string{promptStatus(dangerStyle, "󰅙", "X", safeText(problem))}
			break
		}
		switch plan.source {
		case branchCheckedOut:
			path = plan.ref
			body = []string{arrow("Already checked out here")}
		case branchLocal:
			body = []string{arrow("Uses the existing local branch")}
		case branchRemote:
			body = []string{arrow("Tracks " + safeText(plan.ref)), promptDetail("Creates a local branch from it.")}
		default:
			text := "New branch"
			if plan.ref != "" {
				text += " from " + safeText(plan.ref)
			}
			body = []string{arrow(text)}
		}
	}
	return worktreePrompt(branch, path, body, compact)
}

func (m dashboardModel) removeWorktreeLines(compact bool) []string {
	branchStays := promptDetail("The branch stays.")
	// The footer offers s Stash and F Discard; the panel says what each does.
	// Short or narrow panels skip this, since a clipped note reads worse than
	// none and the footer labels stand alone.
	var options []string
	if !compact && m.width >= 70 {
		options = []string{"",
			promptOption("Stash", "Keeps changes in git stash list", mutedStyle),
			promptOption("Discard", "Deletes changes; cannot be undone", dangerStyle),
		}
	}
	var body []string
	switch {
	case m.removeChanges == nil:
		body = []string{promptDetail("Checking for changes and open panes…")}
	case len(m.removePanes) > 0:
		// Closing panes kills what runs in them, so jumpmux leaves that to you.
		status, next := "Open in 1 tmux pane", "Close it, then press r again."
		if len(m.removePanes) > 1 {
			status, next = fmt.Sprintf("Open in %d tmux panes", len(m.removePanes)), "Close them, then press r again."
		}
		body = []string{promptStatus(dangerStyle, "󰅙", "X", status)}
		for _, location := range paneLocations(m.removePanes) {
			body = append(body, textStyle.Render("  "+location))
		}
		body = append(body, promptDetail(next))
	case m.removeChangesErr != nil:
		body = append([]string{promptStatus(dangerStyle, "󰅙", "X", "Could not check the worktree: "+safeText(m.removeChangesErr.Error())), branchStays}, options...)
	case m.removeChanges.dirty():
		body = append([]string{promptStatus(warningStyle, "\uf071", "!", "Has "+m.removeChanges.String()), branchStays}, options...)
	default:
		body = []string{promptStatus(successStyle, "󰄬", "OK", "No uncommitted changes"), branchStays}
	}
	if m.removeChanges != nil && m.removeChangesErr == nil && len(m.removePanes) == 0 && m.removeChanges.ignored > 0 {
		note := m.removeChanges.ignoredNote()
		body = slices.Insert(body, 1, promptDetail(note))
	}
	return worktreePrompt(m.displayWorktree(m.actionTarget), m.actionTarget.cwd, body, compact)
}

// removeMergedLines lists the merged worktrees with what will happen to each.
// The list is cut to the panel, since any number of pull requests may merge.
func (m dashboardModel) removeMergedLines(compact bool) []string {
	var lines []string
	if m.mergedSkips == nil {
		lines = append(lines, promptDetail("Checking for changes and open panes…"))
	}
	shown := min(len(m.mergedTargets), max(3, m.contentHeight()-8))
	for index, target := range m.mergedTargets[:shown] {
		label := fmt.Sprintf("%s #%d", safeText(target.branch), target.prNumber)
		if m.worktreeScopeAll {
			label = safeText(projectName(target.cwd)) + " " + label
		}
		switch {
		case index >= len(m.mergedSkips):
			lines = append(lines, textStyle.Render("  "+label))
		case m.mergedSkips[index] == "":
			lines = append(lines, promptStatus(successStyle, "󰄬", "OK", label))
		default:
			lines = append(lines, promptStatus(warningStyle, "\uf071", "!", label+": skipped, "+safeText(m.mergedSkips[index])))
		}
	}
	if hidden := len(m.mergedTargets) - shown; hidden > 0 {
		lines = append(lines, promptDetail(fmt.Sprintf("… and %d more", hidden)))
	}
	if m.mergedSkips != nil && len(m.mergedReady()) == 0 {
		return append(lines, "", promptDetail("Nothing to remove. Commit, stash, or close panes first."))
	}
	if compact || m.width < 70 {
		return lines
	}
	return append(lines, "",
		promptOption("Remove", "Removes the worktrees; the branches stay", mutedStyle),
		promptOption("+Branch", "Also deletes each branch that still matches its merged PR", mutedStyle),
	)
}

func (m dashboardModel) renderFooter(width int) string {
	if m.themePicker {
		return m.renderThemePickerFooter(width)
	}
	if m.actionMenu {
		return padANSI("  "+footerCommand("j/k", "Move")+" "+footerCommand("key", "Run")+" "+footerCommand("Enter", "Run")+" "+footerCommand("Esc", "Cancel"), width)
	}
	switch m.action {
	case actionAddWorktree, actionAgentPrompt, actionAgentBranch:
		input := m.actionTextInput
		styleTextInput(&input)
		label, verb := "branch: ", "Create"
		switch {
		case m.action == actionAgentPrompt:
			label, verb = "prompt: ", "Name"
		case m.action == actionAgentBranch && m.agentNameFallback:
			label = "naming failed, branch: "
		}
		if m.action == actionAddWorktree && m.branchRefs != nil && m.branchRefs.plan(strings.TrimSpace(m.actionTextInput.Value())).source == branchCheckedOut {
			verb = "Open"
		}
		prefix := "  " + textStyle.Render(label)
		create := footerCommand("Enter", verb)
		if width < 60 {
			create = footerCommand("↵", verb)
		}
		suffix := "  " + create + " " + footerCommand("Esc", "Cancel")
		input.Width = max(0, width-ansi.StringWidth(prefix)-ansi.StringWidth(suffix)-1)
		input.SetCursor(input.Position())
		return padANSI(prefix+input.View()+suffix, width)
	case actionRunning:
		return padANSI("  "+infoStyle.Render("Working…"), width)
	case actionAgentNaming:
		return padANSI("  "+infoStyle.Render("Naming branch…")+"  "+footerCommand("Esc", "Cancel"), width)
	case actionCloning:
		if m.cloneStopping {
			return padANSI("  "+infoStyle.Render("Stopping the clone…"), width)
		}
		elapsed := m.now.Sub(m.cloneStarted).Truncate(time.Second)
		clock := fmt.Sprintf(" %d:%02d", int(elapsed.Minutes()), int(elapsed.Seconds())%60)
		keys := "  " + footerCommand("Esc", "Cancel")
		room := width - 2 - ansi.StringWidth("Cloning …"+clock+keys)
		name := ansi.Truncate(safeText(m.actionTarget.title), max(1, room), "…")
		return padANSI("  "+infoStyle.Render("Cloning "+name+"…"+clock)+keys, width)
	}
	if m.action == actionRemoveMerged {
		keys, question := footerCommand("Esc", "Cancel"), ""
		if ready := len(m.mergedReady()); ready > 0 {
			keys = footerCommand("Enter", "Remove") + " " + footerCommand("D", "+Branch") + " " + keys
			question = warningStyle.Render(fmt.Sprintf("Remove %d merged?", ready)) + "  "
		}
		if ansi.StringWidth(question+keys)+2 > width {
			question = ""
		}
		return padANSI("  "+question+keys, width)
	}
	if m.confirming() {
		name, verb, key := m.displayWorktree(m.actionTarget), "Remove", "Enter"
		if m.action == actionRemoveSession || m.action == actionRemoveAgent || m.action == actionCloneRepository {
			name = m.actionTarget.title
		}
		switch m.action {
		case actionCloneRepository:
			verb = "Clone"
		case actionCleanupWorktree:
			name, verb = "stale record", "Clean up"
		case actionRebaseWorktree:
			verb = "Rebase"
		case actionMergeWorktree:
			verb = "Merge"
		}
		keys := footerCommand(key, verb) + " "
		if m.action == actionRemoveWorktree {
			keys = ""
			_, clean := m.removeMode("enter")
			switch {
			case clean:
				keys = footerCommand(key, verb) + " "
			case m.removeChanges != nil && len(m.removePanes) == 0:
				keys = footerCommand("s", "Stash") + " " + footerCommand("F", "Discard") + " "
			}
		}
		keys += footerCommand("Esc", "Cancel")
		// The footer is the only place the keys appear, so they win over the
		// question when the line is short; the panel already names the target.
		question := warningStyle.Render(verb+" "+safeText(name)+"?") + "  "
		if ansi.StringWidth(question+keys)+2 > width {
			question = ""
		}
		return padANSI("  "+question+keys, width)
	}

	viewErr := m.agentErr
	switch m.tab {
	case tabWorktrees:
		viewErr = m.worktreeErr
	case tabSessions:
		viewErr = m.sessionsErr
	case tabThreads:
		viewErr = m.threadsErr
	}
	if m.err != nil {
		viewErr = m.err
	}
	if viewErr != nil {
		return m.renderFooterError(width, viewErr)
	}
	if m.notice != "" && m.now.Before(m.noticeUntil) {
		return padANSI("  "+successStyle.Render(dashboardIcon("󰄬", "OK")+" "+safeText(m.notice)), width)
	}
	if m.filter {
		input := m.filterInputs[m.tab]
		styleTextInput(&input)
		if m.searchFirst() {
			separator := borderStyle.Render(" │ ")
			base := []string{footerCommand("Esc", "Clear"), footerCommand("^c", "Quit")}
			optional := []string{footerCommand("^j/k/n/p", "Move"), footerCommand("↵", m.openVerb())}
			// The query needs its room first; key hints fill what is left.
			room := 2
			if m.tab == tabThreads {
				room = max(12, ansi.StringWidth(input.Value())+3)
				optional = []string{footerCommand("↵", m.openVerb()), footerCommand("^o", "Fork"), footerCommand("^f", m.threadFilter.label()), footerCommand("^a", m.threadScopeLabel())}
			} else if selected, ok := m.selected(); ok && selected.muxSessionID != "" {
				optional = append(optional, footerCommand("^r", "Remove"))
			}
			controls := []string{}
			for _, candidate := range optional {
				next := append(append([]string{}, controls...), candidate)
				suffix := "  " + strings.Join(append(next, base...), separator)
				if 2+ansi.StringWidth(input.Prompt)+room+ansi.StringWidth(suffix) <= width {
					controls = next
				}
			}
			controls = append(controls, base...)
			suffix := "  " + strings.Join(controls, separator)
			input.Width = max(1, width-ansi.StringWidth(suffix)-ansi.StringWidth(input.Prompt)-3)
			input.SetCursor(input.Position())
			return padANSI("  "+input.View()+suffix, width)
		}
		input.Width = max(1, width-30)
		input.SetCursor(input.Position())
		return padANSI("  "+input.View()+"  "+footerCommand("Enter", "Accept")+" "+footerCommand("Esc", "Clear"), width)
	}
	filterLabel := "Filter"
	if m.query != "" {
		filterLabel = "Filter:" + truncate(safeText(m.query), 12)
	}
	nextTab := [...]string{"Worktrees", "Sessions", "History", "Agents"}[m.tab]
	if m.tab == tabThreads {
		candidates := []string{footerCommand("↵", m.openVerb()), footerCommand("^o", "Fork"), footerCommand("^f", m.threadFilter.label()), footerCommand("^a", m.threadScopeLabel())}
		if m.query == "" {
			candidates = append(candidates, footerCommand("type", "Search"))
		} else {
			candidates = append(candidates, footerCommand("^g", map[bool]string{true: "Newest", false: "Best match"}[m.threadSortRecent]), footerCommand("Esc", "Clear"))
		}
		return m.prioritizedFooterWithBase(width, candidates, []string{footerCommand("?", "Help"), footerCommand("^c", "Quit")})
	}
	if m.tab == tabSessions {
		sortLabel := "Grouped"
		if m.sessionSortRecent {
			sortLabel = "Recent"
		}
		candidates := []string{footerCommand("^j/k/n/p", "Move"), footerCommand("↵", m.openVerb()), footerCommand("^f", m.sessionFilter.label()), footerCommand("^g", sortLabel)}
		if m.query == "" {
			candidates = append(candidates, footerCommand("type", "Search"))
		} else {
			candidates = append(candidates, footerCommand("Esc", "Clear"))
		}
		for _, entry := range m.actionMenuEntries() {
			key := entry.key
			if entry.action == menuRemove {
				key = "^r"
			}
			candidates = append(candidates, footerCommand(key, entry.footer))
		}
		candidates = append(candidates, footerCommand("Tab", "Next"), footerCommand("Space", "Actions"))
		return m.prioritizedFooterWithBase(width, candidates, []string{footerCommand("?", "Help"), footerCommand("^c", "Quit")})
	}
	if m.tab == tabAgents {
		// A few hints for what you do to an agent; Help lists the rest.
		candidates := []string{footerCommand("↵", "Open")}
		for _, entry := range m.actionMenuEntries() {
			// ↵ already shows Open; f stays in Help. Next and Seen show only when they apply.
			if entry.action != menuOpen && entry.action != menuFetch {
				candidates = append(candidates, footerCommand(entry.key, entry.footer))
			}
		}
		if m.scope == scopeSession {
			candidates = append(candidates, footerToggle("s", "Scope ("+m.scope.displayLabel()+")", true))
		}
		candidates = append(candidates, footerCommand("/", filterLabel))
		return m.prioritizedFooter(width, candidates)
	}
	candidates := []string{footerCommand("↵", "Open")}
	for _, entry := range m.actionMenuEntries() {
		// ↵ already shows Open; o and f stay in Help and the action menu.
		if entry.action != menuOpen && entry.action != menuFetch {
			candidates = append(candidates, footerCommand(entry.key, entry.footer))
		}
	}
	if m.tab == tabWorktrees {
		candidates = append(candidates, footerToggle("s", "Scope ("+map[bool]string{true: "All", false: "Repo"}[m.worktreeScopeAll]+")", m.worktreeScopeAll))
	}
	candidates = append(candidates, footerCommand("/", filterLabel), footerCommand("Tab", nextTab), footerCommand("t", "Theme"), footerCommand("Space", "Actions"))
	return m.prioritizedFooter(width, candidates)
}

func (m dashboardModel) prioritizedFooter(width int, candidates []string) string {
	return m.prioritizedFooterWithBase(width, candidates, []string{footerCommand("?", "Help"), footerCommand("q", "Quit")})
}

func (m dashboardModel) prioritizedFooterWithBase(width int, candidates, base []string) string {
	parts := []string{}
	separator := borderStyle.Render(" │ ")
	for _, candidate := range candidates {
		withCandidate := append(append([]string{}, parts...), candidate)
		if ansi.StringWidth("  "+strings.Join(append(withCandidate, base...), separator)) > width {
			continue
		}
		parts = withCandidate
	}
	return padANSI("  "+strings.Join(append(parts, base...), separator), width)
}

// threadPreviewLines says how a session started, where it stopped, and where
// it ran, in a few lines.
func threadPreviewLines(thread item, width int) []string {
	record := thread.thread
	label := func(name, value string, limit int) []string {
		wrapped := strings.Split(ansi.Wrap(value, max(10, width-8), ""), "\n")
		if len(wrapped) > limit {
			wrapped = wrapped[:limit]
			wrapped[limit-1] = ansi.Truncate(wrapped[limit-1], max(1, width-10), "") + "…"
		}
		lines := make([]string, len(wrapped))
		for index, line := range wrapped {
			prefix := strings.Repeat(" ", 8)
			if index == 0 {
				prefix = fmt.Sprintf("%-8s", name)
			}
			lines[index] = mutedStyle.Render(prefix) + textStyle.Render(line)
		}
		return lines
	}
	lines := label("First", cmp.Or(safeText(record.Prompt), "(no prompt yet)"), 2)
	reply := plainMarkdown(safeText(record.Reply))
	if reply == "" && !record.Full {
		reply = "(reading…)"
	}
	lines = append(lines, label("Last", cmp.Or(reply, "(no reply yet)"), 3)...)
	var facts []string
	if location := paneLocation(thread); location != "" {
		facts = append(facts, location)
	}
	if record.Messages > 0 {
		facts = append(facts, fmt.Sprintf("%d messages", record.Messages))
	}
	facts = append(facts, threadAge(thread.updated))
	if record.Parent != "" {
		facts = append(facts, "fork")
	}
	// The warning comes before the path, which may be cut: it is why Resume fails.
	if info, err := os.Stat(thread.cwd); err != nil || !info.IsDir() {
		facts = append(facts, "folder no longer exists")
	}
	facts = append(facts, safeText(compactHome(thread.cwd)))
	return append(lines, mutedStyle.Render(strings.Repeat(" ", 8)+ansi.Truncate(strings.Join(facts, " · "), max(1, width-8), "…")))
}

var (
	markdownBold    = regexp.MustCompile(`\*\*(\S(?:[^*]*\S)?)\*\*`)
	markdownLeading = regexp.MustCompile(`^(?:#{1,6}|[-*]) +`)
)

// plainMarkdown drops the bold and code marks and a leading list or heading
// mark, which read as noise in a flattened reply. It leaves what may be
// content: identifiers such as __init__, expressions, and flags.
func plainMarkdown(text string) string {
	text = markdownLeading.ReplaceAllString(strings.TrimSpace(text), "")
	return strings.ReplaceAll(markdownBold.ReplaceAllString(text, "$1"), "`", "")
}

// threadAge is relativeAge with a short date for old sessions.
func threadAge(value time.Time) string {
	age := relativeAge(value)
	if !strings.Contains(age, "-") {
		return age
	}
	if value.Year() == time.Now().Year() {
		return value.Format("Jan 2")
	}
	return value.Format("Jan 2006")
}

// openVerb names what Enter does: a remote Sessions row is cloned first.
func (m dashboardModel) openVerb() string {
	if selected, ok := m.selected(); ok && selected.kind == "thread" {
		if selected.pane != "" {
			return "Jump"
		}
		return "Resume"
	}
	if selected, ok := m.selected(); ok && selected.sessionSource == "remote" {
		return "Clone"
	}
	return "Open"
}

func (m dashboardModel) renderFooterError(width int, err error) string {
	helpQuit := []string{footerCommand("?", "Help"), footerCommand("q", "Quit")}
	if m.searchFirst() {
		helpQuit = []string{footerCommand("^c", "Quit")}
	}
	// Esc clears action errors only; refresh errors stay until a refresh succeeds.
	if m.err != nil {
		helpQuit = append([]string{footerCommand("Esc", "Dismiss")}, helpQuit...)
	}
	separator := borderStyle.Render(" │ ")
	available := max(1, width-2-ansi.StringWidth(strings.Join(helpQuit, separator))-ansi.StringWidth(separator))
	prefix := dashboardIcon("󰅙", "!") + " "
	message := dangerStyle.Render(ansi.Truncate(prefix+dashboardErrorText(err), available, "…"))
	return padANSI("  "+strings.Join(append([]string{message}, helpQuit...), separator), width)
}

func dashboardErrorText(err error) string {
	text := safeText(err.Error())
	if text == "" {
		return "Something went wrong"
	}
	// Command errors keep the command name as written.
	if strings.HasPrefix(text, "tmux ") || strings.HasPrefix(text, "git ") || strings.HasPrefix(text, "jumpmux ") {
		return text
	}
	runes := []rune(text)
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

func dashboardIcon(nerd, plain string) string {
	if !nerdFontEnabled || os.Getenv("JUMPMUX_PLAIN") != "" {
		return plain
	}
	return nerd
}

func sessionIcon(session item) (string, lipgloss.Style) {
	switch {
	case session.muxSessionID != "":
		return dashboardIcon("", "L"), infoStyle
	case session.sessionSource == "config":
		return dashboardIcon("", "C"), mutedStyle
	case session.sessionSource == "remote":
		return dashboardIcon("\uf0ed", "+"), mutedStyle
	default:
		return dashboardIcon("", "R"), mutedStyle
	}
}

func footerCommand(key, label string) string {
	return paint(mutedStyle, key) + " " + paint(headerStyle, label)
}

func footerToggle(key, label string, active bool) string {
	if active {
		return mutedStyle.Render(key) + " " + infoStyle.Render(label)
	}
	return footerCommand(key, label)
}

func (m dashboardModel) themePickerLines() ([]string, int) {
	themes := m.themeOptions()
	if len(themes) == 0 {
		return []string{mutedStyle.Render("No themes match \"" + safeText(m.themePickerInput.Value()) + "\".")}, 0
	}
	lines, selectedLine := make([]string, 0, len(themes)), 0
	for index, scheme := range themes {
		if index == m.themePickerIndex {
			selectedLine = len(lines)
			lines = append(lines, selectedStyle.Inherit(textStyle).Render("> "+scheme.slug()))
			continue
		}
		lines = append(lines, "  "+mutedStyle.Render(scheme.slug()))
	}
	return lines, selectedLine
}

func (m dashboardModel) renderThemePicker(width, height int) string {
	lines, _ := m.themePickerLines()
	themes := m.themeOptions()
	title := "Theme"
	if len(themes) > 0 {
		title = fmt.Sprintf("Theme: %s (%d/%d)", m.scheme.slug(), m.themePickerIndex+1, len(themes))
	}
	return renderPanel(title, lines, width, height, m.themePickerOffset, 0, false, true)
}

func (m dashboardModel) renderThemePickerFooter(width int) string {
	input := m.themePickerInput
	styleTextInput(&input)
	apply := footerCommand("Enter", "Apply")
	if width < 60 {
		apply = footerCommand("↵", "Apply")
	}
	suffix := "  " + apply + " " + footerCommand("Esc", "Cancel")
	input.Width = max(0, width-3-ansi.StringWidth(input.Prompt)-ansi.StringWidth(suffix))
	input.SetCursor(input.Position())
	return padANSI("  "+input.View()+suffix, width)
}

func (m dashboardModel) renderHelp(width int) string {
	lines := m.helpLines()
	start := m.helpOffset + 1
	end := min(len(lines), m.helpOffset+m.helpHeight())
	title := "Help · Keys"
	commands := []string{footerCommand("? / Esc", "Close"), footerCommand("q", "Quit")}
	if len(lines) > m.helpHeight() {
		title = fmt.Sprintf("Help · Keys (%d-%d/%d)", start, end, len(lines))
		commands = append([]string{footerCommand("j/k", "Scroll"), footerCommand("PgUp/PgDn", "Page")}, commands...)
	}
	body := renderPanel(title, lines, width, m.height-1, m.helpOffset, 0, false, true)
	return body + "\n" + m.prioritizedFooterWithBase(width, commands[:len(commands)-2], commands[len(commands)-2:])
}

func (m dashboardModel) renderDiff(width int) string {
	height := max(3, m.height-1)
	title := "WIP"
	lines := []string{"Loading diff…"}
	files := []string{}
	if !m.loading && m.preview.target != "" {
		title, lines, files = m.preview.title, m.preview.lines, m.preview.rightLines
	}
	rightWidth := max(24, width/4)
	if rightWidth >= width-20 {
		rightWidth = 0
	}
	leftWidth := width - rightWidth
	body := renderPanel(title, lines, leftWidth, height, m.diffOff, m.xOffset, true, m.panelFocus == panelLeft)
	if rightWidth > 0 {
		body = lipgloss.JoinHorizontal(lipgloss.Top, body, renderPanel(fmt.Sprintf("Files (%d)", len(files)), files, rightWidth, height, m.rightOffset, m.xOffset, false, m.panelFocus == panelRight))
	}
	// b names the diff it switches to.
	other := "Branch diff"
	if m.diffBase {
		other = "WIP diff"
	}
	footer := m.prioritizedFooterWithBase(width,
		[]string{footerCommand("b", other), footerCommand("[/]", "File"), footerCommand("j/k", "Scroll"), footerCommand("PgUp/Dn", "Page"), footerCommand("g/G", "Ends"), footerCommand("Shift+←/→", "Focus")},
		[]string{footerCommand("q/Esc", "Close")},
	)
	return body + "\n" + footer
}

func renderPanel(title string, lines []string, width, height, offset, xOffset int, diff, focused bool) string {
	width, height = max(4, width), max(3, height)
	innerWidth, innerHeight := width-2, height-2
	offset = min(max(0, offset), max(0, len(lines)-innerHeight))

	panelBorderStyle := borderStyle
	if focused {
		title = "▶ " + title
		panelBorderStyle = activeBorderStyle
	}
	title = " " + safeText(title) + " "
	title = ansi.Truncate(title, max(0, innerWidth-1), "")
	topLeft := panelBorderStyle.Render("┌─") + headerStyle.Render(title)
	top := topLeft + panelBorderStyle.Render(strings.Repeat("─", max(0, width-ansi.StringWidth(topLeft)-1))+"┐")
	out := []string{top}
	for index := 0; index < innerHeight; index++ {
		line := ""
		lineIndex := offset + index
		if lineIndex < len(lines) {
			line = lines[lineIndex]
			if diff {
				line = colorDiff(safeLine(line))
			}
			line = clipLine(line, innerWidth, xOffset)
		}
		out = append(out, paint(panelBorderStyle, "│")+padANSI(line, innerWidth)+paint(panelBorderStyle, "│"))
	}
	out = append(out, panelBorderStyle.Render("└"+strings.Repeat("─", innerWidth)+"┘"))
	return strings.Join(out, "\n")
}

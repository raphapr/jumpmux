package main

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/sahilm/fuzzy"
)

// treeGroupKind is the row a folded project shows as.
const (
	treeGroupKind    = "group"
	treeSpareMinimum = 10
)

// treeLens filters the Tree tab's rows; f cycles through lensCycle, whose agent
// lenses widen in order. lensNoAgent, their complement, is a cleanup view the
// palette opens. settings.json saves the number, so a value keeps its meaning.
type treeLens uint8

const (
	lensAll     treeLens = 0
	lensNeeds   treeLens = 1 // asked a question or finished unseen
	lensActive  treeLens = 2 // needs you, or works
	lensRecent  treeLens = 3 // retired: active or changed within a day; loads as lensActive
	lensAgents  treeLens = 4 // every agent, in any state
	lensNoAgent treeLens = 5 // worktrees no agent runs in
)

var lensCycle = []treeLens{lensAll, lensNeeds, lensActive, lensAgents}

// next is the lens f moves to; from lensNoAgent, outside the cycle, it is lensAll.
func (lens treeLens) next() treeLens {
	return lensCycle[(slices.Index(lensCycle, lens)+1)%len(lensCycle)]
}

// validLens maps a saved lens to one f still reaches.
func validLens(lens treeLens) treeLens {
	switch {
	case lens == lensRecent:
		return lensActive
	case lens != lensNoAgent && !slices.Contains(lensCycle, lens):
		return lensAll
	}
	return lens
}

func (lens treeLens) label() string {
	return map[treeLens]string{lensAll: "All", lensNeeds: "Needs you", lensActive: "Active", lensAgents: "Agents", lensNoAgent: "No agent"}[lens]
}

// keepsRow reports whether the lens shows a Tree row: an agent it keeps, or
// for lensNoAgent a worktree without one. A worktree a subagent works in is
// in use, so lensNoAgent leaves it out.
func (lens treeLens) keepsRow(row item, now time.Time) bool {
	switch lens {
	case lensAll:
		return true
	case lensNoAgent:
		return row.kind == "worktree" && len(row.subagents) == 0
	}
	return row.kind == "session" && lens.keeps(row, now)
}

// keeps reports whether the lens shows an agent.
func (lens treeLens) keeps(agent item, now time.Time) bool {
	switch lens {
	case lensNeeds:
		return needsAttention(agent)
	case lensActive:
		return needsAttention(agent) || agent.status == "working"
	}
	return true
}

// treeRows lists the Tree tab: one row per agent and per worktree without an
// agent, grouped by project, the project of the launch directory first. A
// worktree that hosts agents shows as those agents, which take its actions. A
// folded project is one row; the filter and a search show every match.
func (m dashboardModel) treeRows() []item {
	if m.treeBoard {
		// Agents arrive in attention order, which is the board's column order.
		return m.treeFilter(slices.Clone(m.agents), func(row item) string { return agentProject(row) })
	}
	inScope := make(map[string]bool, len(m.agents))
	for _, agent := range m.agents {
		inScope[agent.target] = true
	}
	type group struct {
		key, base, name, dir string
		rows                 []item
	}
	var groups []*group
	byKey := map[string]*group{}
	// Rows group by project folder, so two checkouts that share a folder name
	// stay apart and an agent in a repository's worktree joins that repository.
	add := func(key, name, dir string, row item) {
		entry := byKey[key]
		if entry == nil {
			entry = &group{key: key, base: name, name: name, dir: dir}
			byKey[key] = entry
			groups = append(groups, entry)
		}
		entry.rows = append(entry.rows, row)
	}
	attached := map[string]bool{}
	for _, worktree := range m.worktrees {
		name, dir := projectName(worktree.cwd), cmp.Or(worktree.repo, worktree.cwd)
		hosted := false
		for _, agent := range worktree.agents {
			if inScope[agent.target] {
				attached[agent.target], hosted = true, true
				add(projectRoot(dir), name, dir, agent)
			}
		}
		if !hosted {
			add(projectRoot(dir), name, dir, withoutAgents(worktree))
		}
	}
	for _, agent := range m.agents {
		if !attached[agent.target] {
			add(projectRoot(agent.cwd), agentProject(agent), agent.cwd, agent)
		}
	}
	// A shared folder name is told apart by its parent folder, as in team-a/api.
	names := map[string]int{}
	for _, entry := range groups {
		names[entry.base]++
	}
	for _, entry := range groups {
		if names[entry.base] > 1 {
			entry.name = filepath.Base(filepath.Dir(entry.key)) + "/" + entry.base
		}
	}
	// When parents share a name too, only the whole folder tells them apart.
	labels := map[string]int{}
	for _, entry := range groups {
		labels[entry.name]++
	}
	for _, entry := range groups {
		if labels[entry.name] > 1 {
			entry.name = compactHome(entry.key)
		}
		for index := range entry.rows {
			entry.rows[index].group, entry.rows[index].groupKey = entry.name, entry.key
		}
	}
	current := projectName(m.cwd)
	latest := map[*group]time.Time{}
	if m.treeByActivity {
		// Newest change first; a worktree without an agent has none, so it goes last.
		for _, entry := range groups {
			slices.SortStableFunc(entry.rows, func(a, b item) int { return b.updated.Compare(a.updated) })
			latest[entry] = entry.rows[0].updated
		}
	}
	slices.SortStableFunc(groups, func(a, b *group) int {
		if order := latest[b].Compare(latest[a]); order != 0 {
			return order
		}
		if order := cmp.Compare(btoi(a.base != current), btoi(b.base != current)); order != 0 {
			return order
		}
		return strings.Compare(a.name, b.name)
	})

	filtered := m.treeLens != lensAll || m.query != ""
	var rows []item
	for _, entry := range groups {
		leaves := m.treeFilter(slices.Clone(entry.rows), func(item) string { return entry.name })
		if len(leaves) == 0 {
			continue
		}
		fold := item{kind: treeGroupKind, target: foldTarget(entry.key), title: entry.name, cwd: entry.dir, group: entry.name, groupKey: entry.key}
		if m.treeClosed[fold.target] && !filtered {
			// agents holds the project's rows, most urgent first.
			fold.agents = slices.Clone(entry.rows)
			slices.SortStableFunc(fold.agents, func(a, b item) int { return cmp.Compare(rowRank(a), rowRank(b)) })
			rows = append(rows, fold)
			continue
		}
		rows = append(rows, leaves...)
	}
	return rows
}

// foldTarget names a project's folded row by its root folder, so two projects
// with the same label fold apart and a label change keeps the fold.
func foldTarget(key string) string { return treeGroupKind + ":" + key }

// treeFilter keeps the rows the agent filter and the / search match; project
// names a row's project for the search.
func (m dashboardModel) treeFilter(rows []item, project func(item) string) []item {
	if m.treeLens != lensAll {
		rows = slices.DeleteFunc(rows, func(row item) bool { return !m.treeLens.keepsRow(row, m.now) })
	}
	if m.query == "" {
		return rows
	}
	targets := make([]string, len(rows))
	for index, row := range rows {
		targets[index] = project(row) + " " + row.title + " " + row.cwd + " " + m.gitItem(row).branch + " @" + row.muxSessionName + ":" + row.muxWindowIndex
	}
	matched := make([]item, 0, len(rows))
	for _, match := range fuzzy.Find(m.query, targets) {
		matched = append(matched, rows[match.Index])
	}
	return matched
}

// rowRank orders rows by what they need from you; a worktree without an agent comes last.
func rowRank(row item) int {
	if row.kind != "session" {
		return 4
	}
	return attentionRank(row)
}

func btoi(value bool) int {
	if value {
		return 1
	}
	return 0
}

// boardColumn sorts an agent into Needs you, Working, or Idle.
func boardColumn(agent item) int {
	switch attentionRank(agent) {
	case 0, 1:
		return 0
	case 2:
		return 1
	}
	return 2
}

// boardMove moves the board cursor as in Vim: j and k within a column, h and
// l to the nearest column that has a card, at the same height where there is
// one. It returns the new row index.
func boardMove(rows []item, index int, key string) int {
	var columns [3][]int
	for position, agent := range rows {
		columns[boardColumn(agent)] = append(columns[boardColumn(agent)], position)
	}
	column := boardColumn(rows[index])
	height := slices.Index(columns[column], index)
	switch key {
	case "j", "down":
		return columns[column][min(height+1, len(columns[column])-1)]
	case "k", "up":
		return columns[column][max(height-1, 0)]
	}
	step := 1
	if key == "h" || key == "left" {
		step = -1
	}
	for next := column + step; next >= 0 && next <= 2; next += step {
		if len(columns[next]) > 0 {
			return columns[next][min(height, len(columns[next])-1)]
		}
	}
	return index
}

func (m dashboardModel) treeRowHeight(row item) int {
	switch {
	case m.treeBoard:
		return 3
	case m.treeComfy && row.kind == "session":
		return 2
	}
	return 1
}

// treeHeaderShown reports the column header row above the Tree list, which
// v h turns on; the board names its columns already.
func (m dashboardModel) treeHeaderShown() bool {
	return m.treeHeader && !m.treeBoard && len(m.rows()) > 0
}

// treeLines is how many lines the list takes.
func (m dashboardModel) treeLines() int {
	if m.treeBoard {
		return m.contentHeight()
	}
	lines := btoi(m.treeHeaderShown())
	for _, row := range m.rows() {
		lines += m.treeRowHeight(row)
	}
	return max(1, lines)
}

// treeRowStart is the first row drawn so that the selected row fits whole.
func (m dashboardModel) treeRowStart() int {
	if m.treeBoard {
		return 0
	}
	rows := m.rows()
	visible := max(1, m.tableHeight()-btoi(m.treeHeaderShown()))
	total := 0
	for _, row := range rows {
		total += m.treeRowHeight(row)
	}
	if total <= visible {
		return 0
	}
	start, used := m.index, 0
	for index := min(m.index, len(rows)-1); index >= 0; index-- {
		used += m.treeRowHeight(rows[index])
		if used > visible-1 { // one line stays for "+N more"
			break
		}
		start = index
	}
	return max(0, start)
}

// treeRowAt maps a click, as a column and a line of the list, to a row index, or -1.
func (m dashboardModel) treeRowAt(x, line int) int {
	rows := m.rows()
	if m.treeBoard {
		starts, visible := m.boardWindow(rows, m.tableHeight())
		column, card := min(2, x*3/max(1, m.listWidth())), (line-1)/3
		if line < 1 || card >= visible {
			return -1
		}
		card += starts[column]
		for index, agent := range rows {
			if boardColumn(agent) != column {
				continue
			}
			if card == 0 {
				return index
			}
			card--
		}
		return -1
	}
	// The header row is no row; the rows start below it.
	height := max(1, m.tableHeight())
	if m.treeHeaderShown() && height > 1 {
		if line--; line < 0 {
			return -1
		}
		height--
	}
	// As renderTree does: when rows remain below the screen, the last line
	// shows "+N more" and stands for no row.
	shown, next := 0, m.treeRowStart()
	for ; next < len(rows) && shown < height; next++ {
		shown += m.treeRowHeight(rows[next])
	}
	if next < len(rows) && line == height-1 {
		return -1
	}
	for index := m.treeRowStart(); index < len(rows); index++ {
		if line -= m.treeRowHeight(rows[index]); line < 0 {
			return index
		}
	}
	return -1
}

// agentThread finds the Pi session file record of a live agent.
func (m dashboardModel) agentThread(agent item) (item, bool) {
	if agent.agentSessionID == "" {
		return item{}, false
	}
	for _, thread := range m.threads {
		if thread.agentSessionID == agent.agentSessionID {
			return thread, true
		}
	}
	return item{}, false
}

// pastThreads lists the closed Pi sessions of a directory, newest first.
func (m dashboardModel) pastThreads(dir string) []item {
	var past []item
	for _, thread := range m.threads {
		if thread.pane == "" && thread.cwd == dir {
			past = append(past, thread)
		}
	}
	return past
}

// contextText is the context size of a session's last reply, as in "212k".
func contextText(thread item) string {
	tokens := thread.thread.Tokens
	switch {
	case tokens <= 0:
		return ""
	case tokens < 1000:
		return strconv.Itoa(tokens)
	}
	return fmt.Sprintf("%dk", (tokens+500)/1000)
}

// compactTokens writes a token count as 200k or 1M.
func compactTokens(tokens int) string {
	if tenths := (tokens + 50_000) / 100_000; tokens >= 950_000 && tenths%10 == 0 {
		return fmt.Sprintf("%dM", tenths/10)
	} else if tokens >= 950_000 {
		return fmt.Sprintf("%d.%dM", tenths/10, tenths%10)
	}
	return fmt.Sprintf("%dk", (tokens+500)/1000)
}

// ledgerLayout is the cell width of each list column. Columns leave in a fixed
// order as the list narrows: Git below 112, PR below 72; below 72 the project
// moves into the title cell, and below 52 the title goes.
type ledgerLayout struct {
	project, branch, title, git, pr int
	inlineProject                   bool
}

const ledgerGutter, ledgerAge = 6, 4

func (m dashboardModel) ledgerLayout(width int, rows []item) ledgerLayout {
	var c ledgerLayout
	if width >= 72 {
		c.project = 10
		for _, row := range rows {
			c.project = max(c.project, ansi.StringWidth(cmp.Or(row.group, row.title))+2)
		}
		c.project = min(c.project, 20, max(10, width*16/100))
		c.pr = 9
	} else if width >= 52 {
		c.inlineProject = true
	}
	if width >= 112 {
		c.git = 12
		// Nerd and ASCII put a dirty mark and a space before the counts.
		if activeGlyphs() != glyphsUnicode {
			c.git += 2
		}
	}
	c.branch = 12
	for _, row := range rows {
		c.branch = max(c.branch, ansi.StringWidth(m.rowBranch(row))+2)
	}
	c.branch = min(c.branch, 26, max(14, width*20/100))
	title := func() int { return width - ledgerGutter - c.project - c.branch - c.git - c.pr - ledgerAge - 1 }
	if width < 52 {
		c.branch = max(8, width-ledgerGutter-ledgerAge-1)
		return c
	}
	if title() < 12 {
		c.branch = max(10, c.branch-(12-title()))
	}
	c.title = max(1, title())
	return c
}

// rowBranch is the Git branch, or the folder outside Git.
func (m dashboardModel) rowBranch(row item) string {
	if row.kind == treeGroupKind {
		return ""
	}
	if branch := agentBranch(m.gitItem(row)); branch != "-" {
		return branch
	}
	return worktreeName(row.cwd)
}

// headEllipsis cuts the start of an identifier, keeping its distinct end.
func headEllipsis(value string, width int) string {
	value = safeText(value)
	if ansi.StringWidth(value) <= width || width <= 0 {
		return value
	}
	if index := strings.LastIndex(value, "/"); index >= 0 && ansi.StringWidth(value[index:])+1 <= width {
		return "…" + value[index:]
	}
	return "…" + ansi.TruncateLeft(value, ansi.StringWidth(value)-width+1, "")
}

func (m dashboardModel) renderTree(width, height int) []string {
	rows := m.rows()
	var lines []string
	if m.treeBoard {
		lines = m.boardLines(width, rows, height)
	} else {
		c := m.ledgerLayout(width, rows)
		if m.treeHeaderShown() && height > 1 {
			lines = append(lines, m.ledgerHeader(width, c))
		}
		start := m.treeRowStart()
		index := start
		for ; index < len(rows) && len(lines) < height; index++ {
			// The top line names its project even when scrolled past the first row.
			first := index == start || rows[index-1].groupKey != rows[index].groupKey
			last := index == len(rows)-1 || rows[index+1].groupKey != rows[index].groupKey
			lines = append(lines, m.ledgerRow(rows[index], index, first, last, width, c)...)
		}
		lines = lines[:min(len(lines), height)]
		// Rows that do not fit are counted on the last line, the row it covers included.
		if index < len(rows) && len(lines) > 0 {
			lines[len(lines)-1] = padANSI(mutedStyle.Render(fmt.Sprintf("      +%d more · j scrolls", len(rows)-index+1)), width)
		}
	}
	if len(rows) == 0 && len(lines) < height {
		lines = append(lines, padANSI(mutedStyle.Render("  "+ansi.Truncate(m.treeEmptyMessage(), max(1, width-2), "…")), width))
	}
	for len(lines) < height {
		lines = append(lines, strings.Repeat(" ", width))
	}
	return lines
}

func (m dashboardModel) treeEmptyMessage() string {
	switch {
	case !m.agentsLoaded || !m.worktreesLoaded:
		return "Loading agents and worktrees…"
	case m.query != "":
		return "No matches for /" + safeText(m.query) + ". Esc clears search."
	case m.treeLens != lensAll:
		if m.treeLens == lensNoAgent {
			if m.treeBoard {
				return "The board shows agents only. f changes the filter, Esc clears it, b shows the list."
			}
			return "Every worktree has an agent or a subagent. f changes the filter, Esc clears it."
		}
		message := map[treeLens]string{lensNeeds: "No agent waits for you", lensActive: "No agent works or waits for you", lensAgents: "No agents"}[m.treeLens]
		if m.scope == scopeSession {
			return message + " in this tmux session. f changes the filter, Esc clears it, v s shows all sessions."
		}
		return message + ". f changes the filter, Esc clears it."
	case m.treeBoard && m.extensionMissing:
		return "No live agents. Run jumpmux setup, then start Pi in tmux."
	case m.treeBoard && m.scope == scopeSession:
		return "No agents in this tmux session. Press v s to show all."
	case m.treeBoard:
		return "No live agents. Press v b to show the list."
	case m.extensionMissing:
		return "No agents or worktrees. Run jumpmux setup, then start Pi in tmux."
	case m.launchOutsideGit || m.worktreeErr != nil:
		return "No agents, and no worktrees here: this folder is not a Git repository."
	}
	return "No agents or worktrees. Press c to start an agent, or a to add a worktree."
}

// projectRoot is the project folder of a path, so a worktree under
// <repo>__worktrees counts as <repo>, as projectName names it.
func projectRoot(path string) string {
	path = filepath.Clean(path)
	if parent := filepath.Dir(path); strings.HasSuffix(filepath.Base(parent), "__worktrees") {
		return filepath.Join(filepath.Dir(parent), strings.TrimSuffix(filepath.Base(parent), "__worktrees"))
	}
	return path
}

// withoutAgents drops the agents a worktree row hosts outside the scope, so
// Enter and review comments never reach an agent the list hides. Removal still
// checks tmux for panes in the worktree itself.
func withoutAgents(worktree item) item {
	if len(worktree.agents) == 0 {
		return worktree
	}
	worktree.agents = nil
	if worktree.sessionTitle != "" {
		worktree.pane, worktree.muxSessionID, worktree.muxSessionName, worktree.muxWindowID, worktree.muxWindowName = "", "", "", "", ""
		worktree.sessionTitle, worktree.status, worktree.agentSessionID, worktree.seen, worktree.updated = "", "", "", false, time.Time{}
	}
	return worktree
}

// firstInGroup is the target of the first row of the project with this key.
func (m dashboardModel) firstInGroup(key string) string {
	for _, row := range m.rows() {
		if row.groupKey == key {
			return row.target
		}
	}
	return ""
}

// ledgerHeader names the Tree columns that fit, aligned with ledgerRow's
// cells. Bold capitals set the labels apart from idle rows, which some themes
// draw in nearly the dim color; the sorted column adds an arrow and the text color.
func (m dashboardModel) ledgerHeader(width int, c ledgerLayout) string {
	label, sorted := mutedStyle.Bold(true), textStyle.Bold(true)
	project, age, projectStyle, ageStyle := "PROJECT "+sortArrow(false), "AGE", sorted, label
	if m.treeByActivity {
		project, age, projectStyle, ageStyle = "PROJECT", "AGE"+sortArrow(true), label, sorted
	}
	line := strings.Repeat(" ", ledgerGutter)
	if c.project > 0 {
		line += paint(projectStyle, cell(project, c.project))
	}
	line += paint(label, cell("BRANCH", c.branch))
	switch {
	case c.inlineProject:
		line += paint(projectStyle, project+" ") + paint(label, cell("· TITLE", c.title-ansi.StringWidth(project)-1))
	case c.title > 0:
		line += paint(label, cell("TITLE", c.title))
	}
	if c.git > 0 {
		line += paint(label, cell("GIT", c.git))
	}
	if c.pr > 0 {
		line += paint(label, cell("PR", c.pr))
	}
	cells := width - ledgerAge - 1
	return padANSI(ansi.Truncate(line, cells, ""), cells) + paint(ageStyle, fmt.Sprintf("%*s", ledgerAge, age)) + " "
}

// ledgerRow draws one Tree row. The gutter holds the "you are here" bar, the
// cursor, and the jump digit; then the state mark, the project on a project's
// first row, the branch, the title, Git, PR, and age.
func (m dashboardModel) ledgerRow(row item, index int, first, last bool, width int, c ledgerLayout) []string {
	selected := index == m.index
	gutter := []string{" ", " ", " ", " "}
	if row.kind == "session" && row.current {
		gutter[0] = paint(accentStyle, hereGlyph())
	}
	if selected {
		gutter[1] = paint(accentStyle, cursorGlyph())
	}
	if number := m.jumpNumber(row, index); number > 0 {
		gutter[2] = paint(map[bool]lipgloss.Style{true: accentStyle, false: mutedStyle}[selected], strconv.Itoa(number))
	}
	line := strings.Join(gutter, "")
	finish := func(line string) string {
		if selected {
			return onBackground(line, width, selectedColor)
		}
		return padANSI(line, width)
	}

	if row.kind == treeGroupKind {
		mark, style := worktreeGlyph(), mutedStyle
		if len(row.agents) > 0 && row.agents[0].kind == "session" {
			mark, style = agentGlyph(row.agents[0], m.now)
		}
		line += paint(style, mark) + " " + paint(headerStyle, cell(row.title, max(c.project, ansi.StringWidth(row.title)+2)))
		count := fmt.Sprintf("%s %d", dashboardIcon("▸", "+"), len(row.agents))
		line += paint(secondaryTone(), count+map[bool]string{true: " item  ", false: " items  "}[len(row.agents) == 1])
		for _, member := range row.agents {
			if member.kind == "session" {
				mark, style := agentGlyph(member, m.now)
				line += paint(style, mark)
			} else {
				line += paint(mutedStyle, worktreeGlyph())
			}
		}
		return []string{finish(ansi.Truncate(line, width, ""))}
	}

	agent := row.kind == "session"
	idle := !selected && (!agent || (agentIdle(row) && !row.current))
	// Three tiers: active rows read in the text color, idle rows in the
	// secondary one, and muted is left for guides, age, and "no agent".
	secondary := secondaryTone()
	text, title, project := textStyle, textStyle, headerStyle
	if idle {
		text, title, project = secondary, secondary, secondary
	}
	// Bold marks the cursor and the rows that need you, so both read without color.
	bold := selected || (agent && (boardColumn(row) == 0 || (row.status == "working" && isStale(row, m.now))))
	mark, markStyle := worktreeGlyph(), mutedStyle
	if agent {
		mark, markStyle = agentGlyph(row, m.now)
	} else if len(row.subagents) > 0 {
		markStyle = infoStyle
	}
	line += paint(markStyle, mark) + " "
	if c.project > 0 {
		if first {
			line += paint(project, cell(fitCell(row.group, c.project), c.project))
		} else {
			// The guide is a shape, so it reads without color; it stays muted.
			line += paint(mutedStyle, treeGuide(last)) + strings.Repeat(" ", c.project-2)
		}
	}
	line += paint(text.Bold(bold), cell(headEllipsis(m.rowBranch(row), c.branch-1), c.branch))
	if c.title > 0 {
		value, style := row.title, title
		if !agent {
			value, style = "no agent", mutedStyle.Italic(true)
			if len(row.subagents) > 0 {
				value, style = subagentsText(row.subagents), title
			}
		}
		prefix := ""
		switch {
		case c.inlineProject && first:
			prefix = ansi.Truncate(safeText(row.group), max(4, c.title/3), "…") + " · "
		case c.inlineProject:
			prefix = treeGuide(last) + " "
		}
		line += paint(mutedStyle, prefix) + paint(style, cell(fitCell(value, c.title-ansi.StringWidth(prefix)), c.title-ansi.StringWidth(prefix)))
	}
	gitItem := m.gitItem(row)
	if c.git > 0 {
		if agentGitText(gitItem, m.now) == "" {
			line += strings.Repeat(" ", c.git)
		} else {
			line += compactGitStatusCell(gitItem, c.git, m.now, nil)
		}
	}
	if c.pr > 0 {
		if agentPRText(gitItem, m.now) == "" {
			line += strings.Repeat(" ", c.pr)
		} else {
			line += compactPRCell(gitItem, c.pr, m.now, nil)
		}
	}
	age := shortAge(row.updated, m.now)
	// Muted text is too faint on the selection background.
	ageStyle, detailStyle := mutedStyle, mutedStyle
	switch {
	case selected:
		ageStyle, detailStyle = textStyle, textStyle
	case !idle:
		detailStyle = secondary
	}
	if agent && row.status == "question" {
		ageStyle = warningStyle
	}
	line = padANSI(ansi.Truncate(line, width-ledgerAge-1, ""), width-ledgerAge-1) + paint(ageStyle, fmt.Sprintf("%*s", ledgerAge, age)) + " "
	lines := []string{finish(line)}
	if m.treeComfy && agent {
		// The rail carries the guide down to the project's next row.
		rail := strings.Repeat(" ", c.project)
		if !last && c.project > 0 {
			rail = paint(mutedStyle, treeRail()) + strings.Repeat(" ", c.project-1)
		}
		detail := strings.Repeat(" ", ledgerGutter) + rail + paint(detailStyle.Italic(true), fitCell(m.agentDetail(row), max(1, width-ledgerGutter-c.project)))
		lines = append(lines, finish(detail))
	}
	return lines
}

// subagentsText names the subagents working in a worktree, as in
// "subagent reviewer" or "2 subagents: reviewer, worker".
func subagentsText(subagents []subagent) string {
	names := make([]string, len(subagents))
	for index, child := range subagents {
		names[index] = safeText(child.agent)
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return "subagent " + names[0]
	}
	return fmt.Sprintf("%d subagents: %s", len(names), strings.Join(names, ", "))
}

// agentDetail is the second line of a comfortable row: the start of the last
// reply and the context size, from the agent's session file.
func (m dashboardModel) agentDetail(agent item) string {
	thread, ok := m.agentThread(agent)
	if !ok {
		return "↳ no session file read yet"
	}
	reply := plainMarkdown(thread.thread.Reply)
	if reply == "" {
		reply = "no reply yet"
	}
	if size := contextText(thread); size != "" {
		return "↳ " + reply + " · ctx " + size
	}
	return "↳ " + reply
}

// boardWindow is the first card each board column draws and how many fit in
// height. The cursor's column scrolls so the selected card stays in view.
func (m dashboardModel) boardWindow(rows []item, height int) (starts [3]int, visible int) {
	visible = max(1, (height-1)/3)
	var position [3]int
	for index, agent := range rows {
		column := boardColumn(agent)
		if index == m.index {
			starts[column] = max(0, position[column]-visible+1)
		}
		position[column]++
	}
	return starts, visible
}

// boardLines draws the agents in three columns by what they need from you.
// Each card is the status and the project, then the title.
func (m dashboardModel) boardLines(width int, rows []item, height int) []string {
	titles := [3]string{"needs you", "working", "idle"}
	styles := [3]lipgloss.Style{warningStyle, infoStyle, mutedStyle}
	columnWidth := max(12, width/3)
	var columns [3][]string
	var counts [3]int
	starts, visible := m.boardWindow(rows, height)
	for index, agent := range rows {
		column := boardColumn(agent)
		counts[column]++
		if position := counts[column] - 1; position < starts[column] || position >= starts[column]+visible {
			continue
		}
		selected := index == m.index
		cursor := " "
		if selected {
			cursor = paint(accentStyle, cursorGlyph())
		} else if agent.current {
			cursor = paint(accentStyle, hereGlyph())
		}
		mark, markStyle := agentGlyph(agent, m.now)
		age := shortAge(agent.updated, m.now)
		nameWidth := max(1, columnWidth-6-ansi.StringWidth(age))
		nameStyle := textStyle
		if column == 2 && !selected {
			nameStyle = mutedStyle
		}
		if selected {
			nameStyle = nameStyle.Bold(true)
		}
		first := cursor + paint(markStyle, mark) + " " + paint(nameStyle, cell(fitCell(cmp.Or(agent.group, agentProject(agent)), nameWidth), nameWidth)) + paint(mutedStyle, age)
		second := "   " + paint(mutedStyle, fitCell(agent.title, columnWidth-4))
		if selected {
			first, second = onBackground(first, columnWidth-1, selectedColor), onBackground(second, columnWidth-1, selectedColor)
		}
		columns[column] = append(columns[column], padANSI(first, columnWidth), padANSI(second, columnWidth), strings.Repeat(" ", columnWidth))
	}
	header := ""
	for column, title := range titles {
		// Arrows count the cards scrolled out above and below.
		more := ""
		if starts[column] > 0 {
			more += fmt.Sprintf(" ↑%d", starts[column])
		}
		if below := counts[column] - starts[column] - visible; below > 0 {
			more += fmt.Sprintf(" ↓%d", below)
		}
		header += padANSI(" "+paint(styles[column].Bold(true), fmt.Sprintf("%s %d", title, counts[column]))+paint(mutedStyle, more), columnWidth)
	}
	lines := []string{padANSI(ansi.Truncate(header, width, ""), width)}
	for line := 0; len(lines) < height; line++ {
		row, any := "", false
		for column := range columns {
			if line < len(columns[column]) {
				row, any = row+columns[column][line], true
			} else {
				row += strings.Repeat(" ", columnWidth)
			}
		}
		if !any {
			break
		}
		lines = append(lines, padANSI(ansi.Truncate(row, width, ""), width))
	}
	return lines
}

// treePreview is the preview of a folded project: its agents and worktrees.
func (m dashboardModel) treePreview(row item, width int) []string {
	fit := func(text string) string { return ansi.Truncate(text, max(1, width), "…") }
	lines := []string{paint(mutedStyle, fit(compactHome(safeText(row.cwd)))), ""}
	for _, member := range row.agents {
		if member.kind != "session" {
			lines = append(lines, paint(mutedStyle, fit(worktreeGlyph()+" "+m.rowBranch(member)+" · "+cmp.Or(subagentsText(member.subagents), "no agent"))))
			continue
		}
		mark, style := agentGlyph(member, m.now)
		lines = append(lines, paint(style, mark)+" "+fit(fmt.Sprintf("%-10s %s", m.agentWhere(member, false), safeText(member.title))))
	}
	return lines
}

// previewMeta is the line under the preview title: state, pane, age, context,
// and the past sessions of the directory, which h on Space opens.
func (m dashboardModel) previewMeta(row item) string {
	var parts []string
	if row.kind == "session" {
		mark, style := agentGlyph(row, m.now)
		parts = append(parts, paint(style, mark+" "+stateWord(row, m.now)))
		if location := paneLocation(row); location != "" {
			parts = append(parts, paint(mutedStyle, location))
		}
		if age := shortAge(row.updated, m.now); age != "" {
			parts = append(parts, paint(mutedStyle, age))
		}
		if thread, ok := m.agentThread(row); ok && thread.thread.Tokens > 0 {
			// Without a known window a share would be a guess.
			size := paint(mutedStyle, contextText(thread)+" ctx")
			if window := modelWindow(thread.thread.Provider, thread.thread.Model); window > 0 {
				size = meter(thread.thread.Tokens, window) + " " + paint(mutedStyle, fmt.Sprintf("%s of %s", contextText(thread), compactTokens(window)))
			}
			parts = append(parts, size)
		}
	}
	if past := m.pastThreads(row.cwd); len(past) > 0 {
		label := fmt.Sprintf("↺ %d past", len(past))
		if activeGlyphs() == glyphsASCII {
			label = fmt.Sprintf("%d past", len(past))
		}
		latest := past[0]
		parts = append(parts, paint(mutedStyle, label+" · "+threadShortID(latest)+" "+ansi.Truncate(safeText(latest.title), 32, "…")))
	}
	return strings.Join(parts, paint(mutedStyle, " · "))
}

package main

import (
	"cmp"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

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
	if m.tab == tabThreads && m.syncedErr != nil {
		return "atuin unavailable"
	}
	if m.remoteSearch() && m.remote.fetching {
		return "fetching repos"
	}
	if m.remoteSearch() && m.remote.err != nil {
		return "repos unavailable"
	}
	inFlight := [tabCount]bool{m.agentsInFlight, m.sessionsInFlight, m.threadsInFlight}[m.tab]
	loaded := [tabCount]bool{m.agentsLoaded, m.sessionsLoaded, m.threadsLoaded}[m.tab]
	if inFlight && !loaded {
		return "refreshing"
	}
	viewErr := [tabCount]error{cmp.Or(m.agentErr, m.worktreeErr), m.sessionsErr, m.threadsErr}[m.tab]
	updated := m.lastRefresh[m.tab]
	if m.tab == tabTree {
		updated = m.agentsRefreshed
	}
	if viewErr != nil {
		return "stale"
	}
	if updated.IsZero() {
		if m.tab == tabTree && len(m.gitCache) > 0 {
			return "cached"
		}
		return "waiting"
	}
	if m.now.Sub(updated) > staleThreshold {
		return "stale"
	}
	return ""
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
	case len(m.removeSubagents) > 0:
		body = []string{
			promptStatus(dangerStyle, "󰅙", "X", "Used by "+subagentsText(m.removeSubagents)),
			promptDetail("Wait for " + itOrThem(len(m.removeSubagents)) + " to finish, then press r again."),
		}
	case m.removeChangesErr != nil:
		body = append([]string{promptStatus(dangerStyle, "󰅙", "X", "Could not check the worktree: "+safeText(m.removeChangesErr.Error())), branchStays}, options...)
	case m.removeChanges.dirty():
		body = append([]string{promptStatus(warningStyle, "\uf071", "!", "Has "+m.removeChanges.String()), branchStays}, options...)
	default:
		body = []string{promptStatus(successStyle, "󰄬", "OK", "No uncommitted changes"), branchStays}
	}
	if m.removeChanges != nil && m.removeChangesErr == nil && len(m.removePanes) == 0 && len(m.removeSubagents) == 0 && m.removeChanges.ignored > 0 {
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
	if reply == "" && !record.Full && !record.synced {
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
	if record.synced {
		facts = append(facts, "synced by atuin")
	}
	// The warning comes before the path, which may be cut: it is why Resume fails.
	if info, err := os.Stat(thread.cwd); err != nil || !info.IsDir() {
		facts = append(facts, map[bool]string{true: "folder not on this machine", false: "folder no longer exists"}[record.synced])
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

func (m dashboardModel) renderHelp(width int) string {
	lines := m.helpLines()
	start := m.helpOffset + 1
	end := min(len(lines), m.helpOffset+m.helpHeight())
	title := "Help · Keys"
	commands := []string{footerCommand("? / Esc", "close"), footerCommand("q", "quit")}
	if len(lines) > m.helpHeight() {
		title = fmt.Sprintf("Help · Keys (%d-%d/%d)", start, end, len(lines))
		commands = append([]string{footerCommand("j/k", "scroll"), footerCommand("PgUp/PgDn", "page")}, commands...)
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
	if count := len(m.reviewComments); count == 1 {
		title += " · 1 comment"
	} else if count > 1 {
		title += fmt.Sprintf(" · %d comments", count)
	}
	body := renderPanel(title, lines, leftWidth, height, m.diffOff, m.xOffset, true, m.panelFocus == panelLeft)
	if m.reviewPick && m.reviewCursor < len(lines) {
		// Redraw the chosen line as selected; the mark also shows without color.
		offset := min(max(0, m.diffOff), max(0, len(lines)-(height-2)))
		if rendered, row := strings.Split(body, "\n"), 1+m.reviewCursor-offset; row >= 1 && row < len(rendered)-1 {
			text := clipLine("> "+safeLine(lines[m.reviewCursor]), leftWidth-2, m.xOffset)
			rendered[row] = paint(activeBorderStyle, "│") + selectedStyle.Inherit(textStyle).Render(padANSI(text, leftWidth-2)) + paint(activeBorderStyle, "│")
			body = strings.Join(rendered, "\n")
		}
	}
	if rightWidth > 0 {
		body = lipgloss.JoinHorizontal(lipgloss.Top, body, renderPanel(fmt.Sprintf("Files (%d)", len(files)), files, rightWidth, height, m.rightOffset, m.xOffset, false, m.panelFocus == panelRight))
	}
	// b names the diff it switches to.
	other := "branch diff"
	if m.diffBase {
		other = "WIP diff"
	}
	if footer := m.reviewFooter(width); footer != "" {
		return body + "\n" + footer
	}
	send := footerCommand("c", "comment")
	if count := len(m.reviewComments); count > 0 {
		send += " " + footerCommand("C", fmt.Sprintf("send %d", count))
	}
	footer := m.prioritizedFooterWithBase(width,
		[]string{footerCommand("b", other), send, footerCommand("[/]", "file"), footerCommand("j/k", "scroll"), footerCommand("PgUp/Dn", "page"), footerCommand("g/G", "ends"), footerCommand("Shift+←/→", "focus")},
		[]string{footerCommand("q/Esc", "close")},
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

func (m dashboardModel) View() string {
	frameStep.Store(int64(m.frameInterval()))
	rows := m.computeRows()
	m.frameRows = &rows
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
	body := m.renderBody(width)
	if m.actionMenu {
		card, x, y := m.whichKeyCard(width, len(body))
		body = overlay(body, card, x, y)
	}
	if m.action == actionPalette {
		card, x, y := m.paletteCard(width, len(body))
		body = overlay(body, card, x, y)
	}
	lines := append([]string{m.renderHeader(width)}, body...)
	lines = append(lines, m.renderFooter(width))
	return paintDashboardBackground(strings.Join(lines, "\n"))
}

// renderBody is the list and, when shown, the preview: beside the list from
// 160 columns, below it otherwise.
func (m dashboardModel) renderBody(width int) []string {
	content := m.contentHeight()
	listWidth, listHeight := m.listWidth(), m.tableHeight()
	list := m.renderList(listWidth, listHeight)
	if m.wideLayout() {
		preview := m.renderPreviewLines(width-listWidth, content, true)
		lines := make([]string, content)
		for index := range lines {
			left := strings.Repeat(" ", listWidth)
			if index < len(list) {
				left = padANSI(list[index], listWidth)
			}
			lines[index] = left + preview[index]
		}
		return lines
	}
	if previewHeight := content - listHeight; previewHeight > 0 {
		list = append(list, m.renderPreviewLines(width, previewHeight, false)...)
	}
	return list
}

func (m dashboardModel) renderList(width, height int) []string {
	if m.tab == tabTree {
		return m.renderTree(width, height)
	}
	rows := m.rows()
	// Column widths come from every row, so they are measured once per frame,
	// and only for the tab drawn.
	var nameWidth, projectWidth int
	if m.tab == tabSessions {
		nameWidth = sessionNameWidth(rows)
	} else {
		projectWidth = threadProjectWidth(rows, width)
	}
	var lines []string
	for index := m.visibleRowStart(); index < len(rows) && len(lines) < height; index++ {
		if m.tab == tabSessions {
			lines = append(lines, m.sessionRow(rows[index], index, width, nameWidth))
		} else {
			lines = append(lines, m.threadRow(rows[index], index, width, projectWidth))
		}
	}
	if len(rows) == 0 && len(lines) < height {
		lines = append(lines, padANSI(mutedStyle.Render("  "+ansi.Truncate(m.emptyListMessage(), max(1, width-2), "…")), width))
	}
	if note := m.remoteNote(); note != "" && len(lines) < height {
		lines = append(lines, padANSI(mutedStyle.Render(ansi.Truncate("  "+note, width, "…")), width))
	}
	for len(lines) < height {
		lines = append(lines, strings.Repeat(" ", width))
	}
	return lines
}

func (m dashboardModel) emptyListMessage() string {
	if m.tab == tabSessions {
		switch {
		case !m.sessionsLoaded:
			return "Loading sessions…"
		case m.query != "":
			return "No sessions match “" + safeText(m.query) + "”. Esc clears search."
		case m.sessionFilter != sessionFilterAll:
			return "No " + strings.ToLower(m.sessionFilter.label()) + " sessions. Ctrl+f changes filter."
		}
		return "No sessions. Add [sessions.entries] or start tmux."
	}
	switch {
	case !m.threadsLoaded:
		return "Loading past sessions…"
	case m.query != "" && m.threadFilter == threadFilterClosed && !m.threadProject:
		return "No closed sessions match “" + safeText(m.query) + "”. Ctrl+f includes live ones."
	case m.query != "" && (m.threadFilter != threadFilterAll || m.threadProject):
		return "No " + strings.ToLower(m.threadFilter.label()) + " sessions match in " + strings.ToLower(m.threadScopeLabel()) + ". Ctrl+f and Ctrl+a widen."
	case m.query != "":
		return "No past sessions match “" + safeText(m.query) + "”. Esc clears search."
	case m.threadFilter != threadFilterAll || m.threadProject:
		return "No " + strings.ToLower(m.threadFilter.label()) + " sessions in " + strings.ToLower(m.threadScopeLabel()) + ". Ctrl+f changes the filter, Ctrl+a the scope."
	}
	return "No Pi sessions found."
}

// rowGutter is the cursor column every list shares.
func rowGutter(selected bool) string {
	if selected {
		return " " + paint(accentStyle, cursorGlyph()) + " "
	}
	return "   "
}

// sessionRow is a Sessions row: source mark, name, path, the marks of its
// agents, and when it was last attached.
func (m dashboardModel) sessionRow(session item, index, width, nameWidth int) string {
	selected := index == m.index
	icon, iconStyle := sessionIcon(session)
	nameStyle := mutedStyle
	if session.muxSessionID != "" {
		nameStyle = textStyle
	}
	if selected {
		nameStyle = textStyle.Bold(true)
	}
	last := ""
	if !session.lastAttached.IsZero() {
		last = relativeAge(session.lastAttached)
	}
	marks := ""
	if width >= 80 {
		for _, agent := range m.sessionAgents(session) {
			mark, style := agentGlyph(agent, m.now)
			marks += paint(style, mark)
		}
	}
	path := compactHome(session.cwd)
	if session.sessionSource == "remote" {
		path = "remote, not cloned"
	}
	pathWidth := max(1, width-3-2-nameWidth-10-6)
	line := rowGutter(selected) + paint(iconStyle, icon) + " " + paint(nameStyle, cell(fitCell(session.title, nameWidth), nameWidth)) + paint(mutedStyle, cell(fitCell(path, pathWidth), pathWidth))
	line = padANSI(line, width-16) + padANSI(marks, 10) + paint(mutedStyle, fmt.Sprintf("%5s", last)) + " "
	if selected {
		return onBackground(line, width, selectedColor)
	}
	return padANSI(line, width)
}

// sessionNameWidth is the Sessions name column: 26 cells, up to 28 for longer names.
func sessionNameWidth(rows []item) int {
	nameWidth := 26
	for _, row := range rows {
		nameWidth = max(nameWidth, min(28, ansi.StringWidth(row.title)+2))
	}
	return nameWidth
}

// threadProjectWidth is the History project column, hidden below 56 columns.
func threadProjectWidth(rows []item, width int) int {
	if width < 56 {
		return 0
	}
	projectWidth := 8
	for _, row := range rows {
		projectWidth = max(projectWidth, ansi.StringWidth(threadProject(row))+2)
	}
	return min(projectWidth, 24)
}

// threadRow is a History row: state, title, project, short ID, and age.
func (m dashboardModel) threadRow(thread item, index, width, projectWidth int) string {
	selected := index == m.index
	mark := " "
	switch {
	case thread.pane != "":
		glyph, style := agentGlyph(thread, m.now)
		mark = paint(style, glyph)
	case thread.thread.synced:
		mark = paint(mutedStyle, dashboardIcon("\uf0ed", "+"))
	case thread.thread.Parent != "":
		mark = paint(mutedStyle, map[bool]string{true: "F", false: "⑂"}[activeGlyphs() == glyphsASCII])
	}
	idWidth := 0
	if width >= 70 {
		idWidth = 10
	}
	age := threadAge(thread.updated)
	titleWidth := max(1, width-5-projectWidth-idWidth-7)
	title, titleStyle := cmp.Or(thread.title, "(no prompt yet)"), textStyle
	if thread.title == "" {
		titleStyle = mutedStyle
	}
	if selected {
		titleStyle = titleStyle.Bold(true)
	}
	line := rowGutter(selected) + mark + " " + paint(titleStyle, cell(fitCell(title, titleWidth), titleWidth)) + paint(mutedStyle, cell(fitCell(threadProject(thread), projectWidth), projectWidth))
	if idWidth > 0 {
		line += paint(mutedStyle, cell(threadShortID(thread), idWidth))
	}
	line = padANSI(line, width-7) + paint(mutedStyle, fmt.Sprintf("%6s", age)) + " "
	if selected {
		return onBackground(line, width, selectedColor)
	}
	return padANSI(line, width)
}

// renderPreviewLines draws the preview area with no box: a title rule, a meta
// line, then the content. Beside the list a hairline is its left edge.
func (m dashboardModel) renderPreviewLines(width, height int, side bool) []string {
	inner := width - 2
	if side {
		inner = width - 3
	}
	title, meta, lines, offset, xOffset := m.previewContent(inner)
	label := m.previewFollowLabel()
	var out []string
	if side {
		out = append(out, paint(borderStyle, "│ ")+padANSI(paint(headerStyle, ansi.Truncate(title, max(1, inner-ansi.StringWidth(label)-1), "…"))+" "+paint(warningStyle, label), inner)+" ")
	} else {
		head := paint(borderStyle, "── ") + paint(headerStyle, ansi.Truncate(title, max(1, width-12-ansi.StringWidth(label)), "…")) + " "
		if label != "" {
			head += paint(warningStyle, label) + " "
		}
		out = append(out, head+paint(borderStyle, strings.Repeat("─", max(0, width-ansi.StringWidth(head)))))
	}
	// The meta line stays on top while the content scrolls under it.
	body := lines[min(len(lines), max(0, offset)):]
	if meta != "" {
		body = append([]string{meta}, body...)
	}
	for index := 0; len(out) < height; index++ {
		line := ""
		if index < len(body) {
			line = body[index]
			if index > 0 || meta == "" {
				line = clipLine(line, inner, xOffset)
			}
		}
		if side {
			out = append(out, paint(borderStyle, "│ ")+padANSI(ansi.Truncate(line, inner, ""), inner)+" ")
		} else {
			out = append(out, "  "+padANSI(ansi.Truncate(line, inner, ""), inner))
		}
	}
	return out[:height]
}

// previewContent picks what the preview area shows: a picker or prompt while
// one is open, else the selected row.
func (m dashboardModel) previewContent(width int) (title, meta string, lines []string, offset, xOffset int) {
	if m.themePicker {
		lines, _ = m.themePickerLines()
		title = "theme"
		if themes := m.themeOptions(); len(themes) > 0 {
			title = fmt.Sprintf("theme · %s (%d/%d)", m.scheme.slug(), m.themePickerIndex+1, len(themes))
		}
		return title, "", lines, m.themePickerOffset, 0
	}
	if m.prompting() {
		title = map[dashboardAction]string{
			actionAddWorktree: "add worktree", actionRemoveSession: "kill session", actionCloneRepository: "clone repository",
			actionRemoveAgent: "close agent", actionCleanupWorktree: "erase stale record", actionRebaseWorktree: "rebase worktree",
			actionMergeWorktree: "merge worktree", actionRemoveMerged: "remove merged worktrees", actionRemoveWorktree: "remove worktree",
		}[m.action]
		return title, "", m.promptLines(m.previewHeight() < len(m.promptLines(false))+1), 0, 0
	}
	selected, ok := m.selected()
	switch {
	case !ok:
		loaded := m.agentsLoaded && m.worktreesLoaded
		if m.tab == tabSessions {
			loaded = m.sessionsLoaded
		}
		return "preview", "", []string{map[bool]string{true: "No selection.", false: "Loading…"}[loaded]}, 0, 0
	case selected.kind == treeGroupKind:
		return safeText(selected.title), "", m.treePreview(selected, width), 0, 0
	case selected.kind == "thread":
		title = safeText(agentProject(selected))
		if branch := agentBranch(m.gitItem(selected)); branch != "-" {
			title += " › " + branch
		}
		state := "closed"
		if selected.pane != "" {
			state = "live"
		}
		if selected.thread.Model != "" {
			state += " · " + safeText(selected.thread.Model)
		}
		return title, paint(mutedStyle, state), threadPreviewLines(selected, width), 0, 0
	}
	title = m.previewTitle(selected)
	if m.loading || m.preview.target == "" || m.preview.target != selected.target {
		return title, "", []string{mutedStyle.Render("Loading…")}, 0, 0
	}
	lines = slices.Clone(shownPreviewLines(selected, m.preview))
	switch selected.kind {
	case "session":
		git := m.gitItem(selected)
		if failed := failedChecksPreview(git.prFailedChecks); git.prCheck == checkFailure && failed != "" && len(lines) > 0 && lines[0] == failed {
			lines[0] = failedChecksPreviewStyled(git.prFailedChecks)
		}
		meta = m.previewMeta(selected)
	case "worktree":
		meta = m.previewMeta(selected)
	case "tmux-session":
		state := "discovered"
		switch {
		case selected.muxSessionID != "":
			state = "live"
		case selected.sessionSource == "config":
			state = "configured"
		case selected.sessionSource == "remote":
			state = "remote"
		}
		meta = paint(mutedStyle, state+" · "+safeText(compactHome(selected.cwd)))
	}
	return title, meta, lines, m.previewOffset, m.xOffset
}

// shownPreviewLines is a loaded preview as drawn, so scrolling and drawing
// count the same lines. The meta line names an agent's pane, so the pane's
// first line would repeat it; a worktree's recent commits follow its status.
func shownPreviewLines(selected item, preview previewData) []string {
	lines := preview.lines
	switch selected.kind {
	case "session":
		if location := paneLocation(selected); location != "" && len(lines) > 0 && lines[0] == "Pane "+location {
			lines = lines[1:]
		}
	case "worktree":
		if len(preview.rightLines) > 0 {
			lines = append(append(slices.Clone(lines), "", mutedStyle.Render("Recent commits")), styleGitLog(preview.rightLines)...)
		}
	}
	return lines
}

// previewTitle names a row as project › branch, or a session by its name.
func (m dashboardModel) previewTitle(selected item) string {
	if selected.kind == "tmux-session" {
		return safeText(selected.title)
	}
	title := safeText(cmp.Or(selected.group, agentProject(selected)))
	if branch := m.rowBranch(selected); branch != "" {
		title += " › " + safeText(branch)
	}
	return title
}

// whichKeyColumn is one column of a which-key card: a group and its entries.
type whichKeyColumn struct {
	name    string
	entries []int
}

func (m dashboardModel) whichKeyColumns() ([]actionMenuEntry, []whichKeyColumn) {
	entries := m.actionMenuEntries()
	var columns []whichKeyColumn
	for index, entry := range entries {
		at := slices.IndexFunc(columns, func(column whichKeyColumn) bool { return column.name == entry.group })
		if at < 0 {
			columns = append(columns, whichKeyColumn{name: entry.group})
			at = len(columns) - 1
		}
		columns[at].entries = append(columns[at].entries, index)
	}
	return entries, columns
}

// keyName is how a key reads in a card or the status bar.
func keyName(key string) string {
	switch {
	case key == "enter":
		return "↵"
	case key == "space":
		return "␣"
	case strings.HasPrefix(key, "ctrl+"):
		return "^" + strings.TrimPrefix(key, "ctrl+")
	}
	return key
}

// whichKeyLayout is where the card's columns go: per row of columns, the
// columns it holds, with the card's size.
func (m dashboardModel) whichKeyLayout(width int) (columnWidth, perBand, cardWidth, cardHeight int) {
	_, columns := m.whichKeyColumns()
	columnWidth = 19 // one cell for the chosen-entry mark
	for _, column := range columns {
		columnWidth = max(columnWidth, ansi.StringWidth(column.name)+2)
	}
	perBand = max(1, min(len(columns), (width-6)/columnWidth))
	bands, tallest := (len(columns)+perBand-1)/perBand, 0
	for _, column := range columns {
		tallest = max(tallest, len(column.entries))
	}
	return columnWidth, perBand, perBand*columnWidth + 3, bands*(tallest+2) + 1
}

// whichKeyCard is the Space or v card: the row's actions in columns, each key
// beside what it does. It sits at the bottom right, above the status bar.
func (m dashboardModel) whichKeyCard(width, height int) ([]string, int, int) {
	entries, columns := m.whichKeyColumns()
	columnWidth, perBand, cardWidth, cardHeight := m.whichKeyLayout(width)
	cardHeight = min(cardHeight, height)
	tallest := 0
	for _, column := range columns {
		tallest = max(tallest, len(column.entries))
	}
	inner := make([]string, max(0, cardHeight-2))
	chosen := m.actionMenuIndex % max(1, len(entries))
	shift := whichKeyShift(columns, chosen, perBand, tallest, len(inner))
	for band := 0; band*perBand < len(columns); band++ {
		top := band*(tallest+2) - shift
		for slot := 0; slot < perBand && band*perBand+slot < len(columns); slot++ {
			column := columns[band*perBand+slot]
			put := func(row int, text string) {
				if row >= 0 && row < len(inner) {
					inner[row] = padANSI(inner[row], slot*columnWidth) + padANSI(text, columnWidth)
				}
			}
			put(top, paint(mutedStyle, column.name))
			for line, index := range column.entries {
				entry := entries[index]
				text := paint(accentStyle, keyName(entry.key)) + " " + paint(textStyle, ansi.Truncate(entry.label, columnWidth-ansi.StringWidth(keyName(entry.key))-3, "…"))
				// The mark shows the chosen entry without color too.
				if index == chosen {
					text = onBackground(paint(accentStyle, cursorGlyph())+text, columnWidth-1, selectedColor)
				} else {
					text = " " + text
				}
				put(top+1+line, text)
			}
		}
	}
	title := "view"
	if m.menu == menuKindActions {
		title = "actions"
		if selected, ok := m.selected(); ok {
			title = m.previewTitle(selected)
		}
	}
	card := boxLines(title, inner, cardWidth)
	return card, max(0, width-cardWidth-1), max(0, height-len(card))
}

// paletteCard is the command palette: the query, then the matching actions.
func (m dashboardModel) paletteCard(width, height int) ([]string, int, int) {
	cardWidth := min(64, width-4)
	matches := m.paletteMatches()
	input := m.actionTextInput
	styleTextInput(&input)
	input.Prompt = ""
	input.Width = max(1, cardWidth-6)
	input.SetCursor(input.Position())
	inner := []string{paint(accentStyle, ":") + " " + input.View(), ""}
	visible := min(len(matches), max(1, height-6), 12)
	start := max(0, min(m.paletteIndex-visible+1, len(matches)-visible))
	for index := start; index < start+visible; index++ {
		entry := matches[index]
		key := keyName(entry.key)
		if entry.group != "" && m.menuOnlyKey(entry) {
			key = "␣ " + key
		}
		text := padANSI(paint(textStyle, ansi.Truncate(entry.label, cardWidth-18, "…")), cardWidth-16) + paint(mutedStyle, fmt.Sprintf("%10s", key))
		if index == m.paletteIndex {
			text = onBackground(paint(accentStyle, cursorGlyph())+" "+text, cardWidth-4, selectedColor)
		} else {
			text = "  " + text
		}
		inner = append(inner, text)
	}
	if len(matches) == 0 {
		inner = append(inner, paint(mutedStyle, "No action matches."))
	}
	card := boxLines("command", inner, cardWidth)
	return card, (width - cardWidth) / 2, max(0, min(height/4, height-len(card)))
}

// menuOnlyKey reports a palette entry whose key works only inside the Space
// card, so the palette shows it with the Space prefix.
func (m dashboardModel) menuOnlyKey(entry actionMenuEntry) bool {
	if entry.menuOnly {
		return true
	}
	view := m
	view.menu = menuKindView
	return slices.ContainsFunc(view.viewMenuEntries(), func(candidate actionMenuEntry) bool { return candidate.action == entry.action }) && entry.key != "f" && entry.key != "z" && entry.key != "N"
}

// whichKeyShift is how many rows a card cut short by a small terminal scrolls
// so the chosen entry shows.
func whichKeyShift(columns []whichKeyColumn, chosen, perBand, tallest, rows int) int {
	for position, column := range columns {
		if line := slices.Index(column.entries, chosen); line >= 0 {
			return max(0, (position/max(1, perBand))*(tallest+2)+1+line-rows+1)
		}
	}
	return 0
}

// actionMenuEntryAt maps a click to the card entry drawn at that cell.
func (m dashboardModel) actionMenuEntryAt(x, y int) (int, bool) {
	entries, columns := m.whichKeyColumns()
	columnWidth, perBand, _, _ := m.whichKeyLayout(m.width)
	card, left, top := m.whichKeyCard(m.width, m.contentHeight())
	row, column := y-1-top-1, (x-left-2)/max(1, columnWidth)
	if y-1 < top || y-1 >= top+len(card) || x < left+2 || column >= perBand {
		return 0, false
	}
	tallest := 0
	for _, entry := range columns {
		tallest = max(tallest, len(entry.entries))
	}
	row += whichKeyShift(columns, m.actionMenuIndex%max(1, len(entries)), perBand, tallest, len(card)-2)
	band, line := row/(tallest+2), row%(tallest+2)-1
	at := band*perBand + column
	if line < 0 || at >= len(columns) || line >= len(columns[at].entries) {
		return 0, false
	}
	return slices.Index(entries, entries[columns[at].entries[line]]), true
}

// boxLines frames lines in a rounded card with a title in its top edge.
func boxLines(title string, lines []string, width int) []string {
	inner := width - 4
	head := paint(borderStyle, "╭─ ") + paint(headerStyle, ansi.Truncate(title, max(1, inner-2), "…")) + " "
	out := []string{head + paint(borderStyle, strings.Repeat("─", max(0, width-ansi.StringWidth(head)-1))+"╮")}
	for _, line := range lines {
		out = append(out, paint(borderStyle, "│ ")+padANSI(ansi.Truncate(line, inner, ""), inner)+paint(borderStyle, " │"))
	}
	return append(out, paint(borderStyle, "╰"+strings.Repeat("─", max(0, width-2))+"╯"))
}

// overlay draws card over lines with its top left corner at column x, line y.
func overlay(lines, card []string, x, y int) []string {
	out := slices.Clone(lines)
	for index, row := range card {
		at := y + index
		if at < 0 || at >= len(out) {
			continue
		}
		base := out[at]
		width := ansi.StringWidth(base)
		cardWidth := ansi.StringWidth(row)
		out[at] = padANSI(ansi.Cut(base, 0, x), x) + row + ansi.Cut(base, min(width, x+cardWidth), width)
	}
	return out
}

// onBackground paints a line's background, keeping the colors of its text:
// every reset inside it switches the background back on.
func onBackground(line string, width int, color lipgloss.TerminalColor) string {
	line = padANSI(line, width)
	before, _, ok := strings.Cut(paint(lipgloss.NewStyle().Background(color), "\x00"), "\x00")
	if !ok || before == "" {
		return line
	}
	return before + strings.ReplaceAll(line, "\x1b[0m", "\x1b[0m"+before) + "\x1b[0m"
}

// renderHeader is the header band: the wordmark, the tabs, and on the right
// what the tab counts and any refresh state.
func (m dashboardModel) renderHeader(width int) string {
	line := " " + paint(accentStyle, "jumpmux") + "  "
	for tab, name := range tabNames {
		if width < 60 && tab != m.tab {
			continue
		}
		if tab == m.tab {
			line += paint(headerStyle.Underline(true), name)
		} else {
			line += paint(mutedStyle, name)
		}
		line += "  "
	}
	right := m.headerStatus()
	if state := m.refreshState(); state != "" {
		right = paint(mutedStyle, state) + "  " + right
	}
	room := width - ansi.StringWidth(line) - 1
	if ansi.StringWidth(right) > room {
		right = ansi.TruncateLeft(right, ansi.StringWidth(right)-max(0, room), "")
	}
	line = padANSI(line, width-ansi.StringWidth(right)-1) + right + " "
	return onBackground(line, width, currentRowColor)
}

var tabNames = [tabCount]string{tabTree: "Tree", tabSessions: "Sessions", tabThreads: "History"}

// headerStatus is the header's right side: the agent states on Tree, the
// session counts on Sessions, and the count on History.
func (m dashboardModel) headerStatus() string {
	switch m.tab {
	case tabSessions:
		live, local := 0, 0
		for _, session := range m.sessions {
			if session.muxSessionID != "" {
				live++
			}
			if session.sessionSource != "remote" {
				local++
			}
		}
		return paint(mutedStyle, fmt.Sprintf("%d live · %d local", live, local))
	case tabThreads:
		label := fmt.Sprintf("%d sessions", len(m.threadRows()))
		if m.threadProject {
			label += " · " + strings.ToLower(m.threadScopeLabel())
		}
		return paint(mutedStyle, label)
	}
	var parts []string
	if m.scope == scopeSession {
		parts = append(parts, paint(mutedStyle, "this session"))
	}
	if m.worktreeScopeAll {
		parts = append(parts, paint(mutedStyle, "all repos"))
	}
	// The column header marks the order itself, at the sorted column.
	if m.treeByActivity && !m.treeBoard && !m.treeHeaderShown() {
		parts = append(parts, paint(mutedStyle, "by activity"))
	}
	question, unseen, working := agentCounts(m.agents)
	idle := len(m.agents) - question - unseen - working
	for _, count := range []struct {
		n     int
		agent item
	}{{question, item{status: "question"}}, {unseen, item{status: "done"}}, {working, item{status: "working", updated: m.now}}, {idle, item{status: "done", seen: true}}} {
		if count.n > 0 {
			mark, style := agentGlyph(count.agent, m.now)
			parts = append(parts, paint(style.Bold(true), fmt.Sprintf("%s %d", mark, count.n)))
		}
	}
	return strings.Join(parts, "  ")
}

func (m dashboardModel) tabHitboxes() [tabCount][2]int {
	var hitboxes [tabCount][2]int
	start := 1 + ansi.StringWidth("jumpmux") + 2
	for tab, name := range tabNames {
		if m.width < 60 && tab != m.tab {
			continue
		}
		hitboxes[tab] = [2]int{start, start + ansi.StringWidth(name)}
		start += ansi.StringWidth(name) + 2
	}
	return hitboxes
}

// statusPill is the mode at the left of the status bar.
func statusPill(text string, style lipgloss.Style) string {
	return paint(style.Reverse(true).Bold(true), " "+text+" ")
}

// statusBar draws the status bar: the pill, then body, then right aligned at
// the end, on the band color.
func statusBar(width int, pill, body, right string) string {
	line := " " + pill + " " + body
	room := width - ansi.StringWidth(right) - 2
	line = padANSI(ansi.Truncate(line, max(0, room), "…"), max(0, room)) + " " + right + " "
	return onBackground(ansi.Truncate(line, width, ""), width, currentRowColor)
}

// keyHint is a key and what it does, as the status bar and the diff view show them.
func keyHint(key, label string) string {
	return paint(textStyle.Bold(true), keyName(key)) + " " + paint(mutedStyle, label)
}

// fitHints keeps the hints that fit in width, in order.
func fitHints(width int, hints []string) string {
	line := ""
	for _, hint := range hints {
		next := hint
		if line != "" {
			next = line + "  " + hint
		}
		if ansi.StringWidth(next) > width {
			break
		}
		line = next
	}
	return line
}

func (m dashboardModel) modePill() string {
	switch m.tab {
	case tabSessions:
		return statusPill(strings.ToLower(m.sessionFilter.label()), mutedStyle)
	case tabThreads:
		return statusPill(strings.ToLower(m.threadFilter.label()), mutedStyle)
	}
	switch {
	case m.treeBoard && m.treeLens != lensAll:
		// A filter restored from the last run must show, or the board looks short.
		return statusPill("board · "+strings.ToLower(m.treeLens.label()), warningStyle)
	case m.treeBoard:
		return statusPill("board", infoStyle)
	case m.treeLens != lensAll:
		return statusPill(strings.ToLower(m.treeLens.label()), warningStyle)
	}
	return statusPill("all", mutedStyle)
}

// rowHints are the status bar's keys for the selected row: four, plus h where
// the row's project folds.
func (m dashboardModel) rowHints() []string {
	selected, ok := m.selected()
	_, waiting := nextAttentionAgent(m.agents)
	switch m.tab {
	case tabSessions:
		hints := []string{keyHint("enter", strings.ToLower(m.openVerb())), keyHint("ctrl+f", "filter"), keyHint("ctrl+g", map[bool]string{true: "recent", false: "grouped"}[m.sessionSortRecent])}
		if ok && selected.muxSessionID != "" {
			hints = append(hints, keyHint("ctrl+r", "kill"))
		}
		return hints
	case tabThreads:
		return []string{keyHint("enter", strings.ToLower(m.openVerb())), keyHint("ctrl+o", "fork"), keyHint("ctrl+f", "filter"), keyHint("ctrl+a", strings.ToLower(m.threadScopeLabel()))}
	}
	peek := keyHint("p", map[bool]string{true: "close peek", false: "peek"}[m.peek])
	switch {
	case !ok && m.launchOutsideGit:
		return []string{keyHint("/", "search")}
	case !ok:
		return []string{keyHint("c", "new agent"), keyHint("a", "add worktree"), keyHint("/", "search")}
	case selected.kind == treeGroupKind:
		return []string{keyHint("enter", map[bool]string{true: "jump", false: "open"}[foldHasAgent(selected)]), keyHint("l", "open"), keyHint("z", "open all")}
	case selected.kind == "worktree":
		return append([]string{keyHint("enter", "open shell"), keyHint("c", "new agent"), keyHint("d", "diff"), peek}, m.foldHint(selected)...)
	}
	hints := []string{keyHint("enter", map[bool]string{true: "answer", false: "jump"}[selected.status == "question"]), keyHint("i", "reply"), peek}
	if waiting {
		hints = append(hints, keyHint("n", "next"))
	} else if !m.gitItem(selected).outsideGit {
		hints = append(hints, keyHint("d", "diff"))
	}
	return append(hints, m.foldHint(selected)...)
}

// foldHint offers h on a row of a project with more than one row, where the
// guides show a group that folds. It is last, so a narrow bar drops it first.
func (m dashboardModel) foldHint(selected item) []string {
	if m.tab != tabTree || m.treeBoard || m.treeLens != lensAll || m.query != "" || selected.groupKey == "" {
		return nil
	}
	count := 0
	for _, row := range m.rows() {
		if row.groupKey == selected.groupKey {
			count++
		}
	}
	if count < 2 {
		return nil
	}
	return []string{keyHint("h", "fold")}
}

// renderFooter is the status bar. Its pill names the mode; the rest is the
// input, question, error, or the keys of the selected row.
func (m dashboardModel) renderFooter(width int) string {
	right := keyHint("space", "actions") + "  " + keyHint("?", "keys")
	if m.searchFirst() {
		right = keyHint("space", "actions") + "  " + keyHint("ctrl+c", "quit")
	}
	inputLine := func(pill, label, verb string) string {
		input := m.actionTextInput
		styleTextInput(&input)
		keys := keyHint("enter", verb) + "  " + keyHint("esc", "cancel")
		input.Width = max(1, width-ansi.StringWidth(pill+label+keys)-8)
		input.SetCursor(input.Position())
		return statusBar(width, pill, paint(mutedStyle, label)+input.View(), keys)
	}
	if m.themePicker {
		input := m.themePickerInput
		styleTextInput(&input)
		keys := keyHint("enter", "apply") + "  " + keyHint("esc", "cancel")
		input.Width = max(1, width-ansi.StringWidth(keys)-20)
		input.SetCursor(input.Position())
		return statusBar(width, statusPill("theme", accentStyle), input.View(), keys)
	}
	if m.actionMenu {
		return statusBar(width, statusPill(map[menuKind]string{menuKindActions: "actions", menuKindView: "view"}[m.menu], accentStyle), paint(mutedStyle, "press a key"), keyHint("esc", "close"))
	}
	switch m.action {
	case actionPalette:
		return statusBar(width, statusPill("command", accentStyle), paint(mutedStyle, "type to find an action"), keyHint("enter", "run")+"  "+keyHint("esc", "close"))
	case actionAddWorktree:
		verb := "create"
		if m.branchRefs != nil && m.branchRefs.plan(strings.TrimSpace(m.actionTextInput.Value())).source == branchCheckedOut {
			verb = "open"
		}
		return inputLine(statusPill("add worktree", accentStyle), "branch: ", verb)
	case actionAgentPrompt:
		return inputLine(statusPill("new agent", accentStyle), "prompt: ", "name")
	case actionAgentBranch:
		label := "branch: "
		if m.agentNameFallback {
			label = "naming failed, branch: "
		}
		return inputLine(statusPill("new agent", accentStyle), label, "create")
	case actionQuickPrompt:
		target := ansi.Truncate(cmp.Or(paneLocation(m.actionTarget), m.actionTarget.pane), max(8, width/4), "…")
		return inputLine(statusPill("reply", accentStyle), target+" "+cursorGlyph()+" ", "send")
	case actionCopy:
		var hints []string
		for _, choice := range copyChoices {
			hints = append(hints, keyHint(choice.key, choice.label))
		}
		return statusBar(width, statusPill("copy", accentStyle), fitHints(width-30, hints), keyHint("esc", "cancel"))
	case actionRunning:
		return statusBar(width, statusPill("working", infoStyle), paint(infoStyle, "Working…"), "")
	case actionAgentNaming:
		return statusBar(width, statusPill("new agent", accentStyle), paint(infoStyle, "Naming branch…"), keyHint("esc", "cancel"))
	case actionCloning:
		noun, verb := "clone", "Cloning "
		if m.actionTarget.kind == "thread" {
			noun, verb = "restore", "Restoring "
		}
		if m.cloneStopping {
			return statusBar(width, statusPill(noun, infoStyle), paint(infoStyle, "Stopping the "+noun+"…"), "")
		}
		elapsed := m.now.Sub(m.cloneStarted).Truncate(time.Second)
		clock := fmt.Sprintf(" %d:%02d", int(elapsed.Minutes()), int(elapsed.Seconds())%60)
		name := ansi.Truncate(safeText(m.actionTarget.title), max(1, width-40), "…")
		return statusBar(width, statusPill(noun, infoStyle), paint(infoStyle, verb+name+"…"+clock), keyHint("esc", "cancel"))
	case actionRemoveMerged:
		keys, question := keyHint("esc", "cancel"), "Checking merged worktrees…"
		if ready := len(m.mergedReady()); ready > 0 {
			keys = keyHint("enter", "remove") + "  " + keyHint("D", "+ branches") + "  " + keys
			question = fmt.Sprintf("Remove %d merged worktrees?", ready)
		} else if m.mergedSkips != nil {
			question = "Nothing to remove."
		}
		return statusBar(width, statusPill("remove", dangerStyle), paint(textStyle.Bold(true), question), keys)
	}
	if m.confirming() {
		name, verb, pillStyle := m.displayWorktree(m.actionTarget), "remove", dangerStyle
		if m.action == actionRemoveSession || m.action == actionRemoveAgent || m.action == actionCloneRepository {
			name = m.actionTarget.title
		}
		switch m.action {
		case actionRemoveAgent:
			verb, name = "close", paneLocation(m.actionTarget)
		case actionRemoveSession:
			verb = "kill"
		case actionCloneRepository:
			verb, pillStyle = "clone", accentStyle
		case actionCleanupWorktree:
			name, verb, pillStyle = "stale record", "erase", warningStyle
		case actionRebaseWorktree:
			verb, pillStyle = "rebase", warningStyle
		case actionMergeWorktree:
			verb, pillStyle = "merge", warningStyle
		}
		keys := keyHint("enter", verb) + "  "
		if m.action == actionRemoveWorktree {
			keys = ""
			_, clean := m.removeMode("enter")
			switch {
			case clean:
				keys = keyHint("enter", verb) + "  "
			case m.removeChanges != nil && len(m.removePanes) == 0 && len(m.removeSubagents) == 0:
				keys = keyHint("s", "stash") + "  " + keyHint("F", "discard") + "  "
			}
		}
		keys += keyHint("esc", "cancel")
		question := strings.ToUpper(verb[:1]) + verb[1:] + " " + safeText(name) + "?"
		return statusBar(width, statusPill(verb, pillStyle), paint(textStyle.Bold(true), question), keys)
	}
	viewErr := m.err
	if viewErr == nil {
		viewErr = [tabCount]error{tabTree: cmp.Or(m.agentErr, m.worktreeErr), tabSessions: m.sessionsErr, tabThreads: m.threadsErr}[m.tab]
	}
	if viewErr != nil {
		keys := ""
		if m.err != nil {
			keys = keyHint("esc", "dismiss")
		}
		return statusBar(width, statusPill("error", dangerStyle), paint(dangerStyle, dashboardErrorText(viewErr)), keys)
	}
	if m.filter {
		input := m.filterInputs[m.tab]
		styleTextInput(&input)
		input.Prompt = ""
		count := fmt.Sprintf("%d matches", len(m.rows()))
		if m.tab == tabTree {
			count = fmt.Sprintf("%d rows", len(m.rows()))
		}
		keys := paint(mutedStyle, count) + "  " + keyHint("esc", "clear")
		input.Width = max(1, width-ansi.StringWidth(keys)-14)
		input.SetCursor(input.Position())
		pill := statusPill("/", accentStyle)
		if m.searchFirst() {
			pill = statusPill("search", accentStyle)
		}
		return statusBar(width, pill, input.View(), keys)
	}
	if m.notice != "" && m.now.Before(m.noticeUntil) {
		return statusBar(width, m.modePill(), paint(successStyle, dashboardIcon("󰄬", "OK")+" "+safeText(m.notice)), right)
	}
	body := fitHints(width-ansi.StringWidth(right)-ansi.StringWidth(m.modePill())-6, m.rowHints())
	if m.query != "" {
		body = paint(mutedStyle, "/"+truncate(safeText(m.query), 12)) + "  " + body
	}
	return statusBar(width, m.modePill(), body, right)
}

func (m dashboardModel) prioritizedFooterWithBase(width int, candidates, base []string) string {
	right := strings.Join(base, "  ")
	return statusBar(width, "", fitHints(width-ansi.StringWidth(right)-4, candidates), right)
}

func (m dashboardModel) renderFooterError(width int, err error) string {
	return statusBar(width, statusPill("error", dangerStyle), paint(dangerStyle, dashboardErrorText(err)), keyHint("esc", "dismiss"))
}

func footerCommand(key, label string) string { return keyHint(key, label) }

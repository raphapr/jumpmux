package main

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func paneHistoryLines(output string) []string {
	metadata, capture, ok := strings.Cut(output, "\n")
	if !ok {
		return nil
	}
	fields := strings.Split(strings.TrimSuffix(metadata, "\r"), "\t")
	if len(fields) != 2 {
		return nil
	}
	cursor, cursorErr := strconv.Atoi(fields[0])
	height, heightErr := strconv.Atoi(fields[1])
	if cursorErr != nil || heightErr != nil || cursor < 0 || height < 1 {
		return nil
	}
	capture = strings.TrimSuffix(capture, "\n")
	lines := strings.Split(capture, "\n")
	visibleStart := max(0, len(lines)-height)
	prompt := visibleStart + cursor
	if prompt < visibleStart || prompt >= len(lines) {
		return nil
	}
	return lines[:max(visibleStart, prompt-1)]
}

func sanitizePaneLine(line string) string {
	var output strings.Builder
	hasStyle := false
	for index := 0; index < len(line); {
		if line[index] == '\x1b' {
			next, sgr := paneEscape(line, index)
			if sgr {
				output.WriteString(line[index:next])
				hasStyle = true
			}
			index = next
			continue
		}
		r, size := utf8.DecodeRuneInString(line[index:])
		if r == '\t' || unicode.IsControl(r) {
			output.WriteByte(' ')
		} else {
			output.WriteString(line[index : index+size])
		}
		index += size
	}
	if hasStyle {
		output.WriteString("\x1b[0m")
	}
	return output.String()
}

func paneEscape(line string, start int) (next int, sgr bool) {
	if start+1 >= len(line) {
		return len(line), false
	}
	switch line[start+1] {
	case '[':
		for index := start + 2; index < len(line); index++ {
			if line[index] < 0x40 || line[index] > 0x7e {
				continue
			}
			if line[index] != 'm' {
				return index + 1, false
			}
			for _, parameter := range line[start+2 : index] {
				if (parameter < '0' || parameter > '9') && parameter != ';' && parameter != ':' {
					return index + 1, false
				}
			}
			return index + 1, true
		}
		return len(line), false
	case ']':
		for index := start + 2; index < len(line); index++ {
			if line[index] == '\a' {
				return index + 1, false
			}
			if line[index] == '\x1b' && index+1 < len(line) && line[index+1] == '\\' {
				return index + 2, false
			}
		}
		return len(line), false
	case 'P', 'X', '^', '_':
		for index := start + 2; index+1 < len(line); index++ {
			if line[index] == '\x1b' && line[index+1] == '\\' {
				return index + 2, false
			}
		}
		return len(line), false
	default:
		next := start + 2
		if strings.ContainsRune("()#%*+-./", rune(line[start+1])) && next < len(line) {
			next++
		}
		return next, false
	}
}

func clipLine(value string, width, offset int) string {
	if width <= 0 {
		return ""
	}
	total := ansi.StringWidth(value)
	offset = min(max(0, offset), max(0, total-1))
	left := ""
	available := width
	if offset > 0 {
		left, available = paint(mutedStyle, "‹"), max(0, available-1)
	}
	right := ""
	if total > offset+available {
		right, available = paint(mutedStyle, "…"), max(0, available-1)
	}
	return left + ansi.Cut(value, offset, offset+available) + right
}

func styleGitLog(lines []string) []string {
	styled := make([]string, 0, len(lines))
	for _, line := range lines {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) == 3 {
			styled = append(styled, paint(accentStyle, parts[0])+"  "+paint(mutedStyle, parts[1])+"  "+paint(textStyle, safeText(parts[2])))
		} else {
			styled = append(styled, textStyle.Render(safeText(line)))
		}
	}
	return styled
}

func cell(value string, width int) string {
	return padANSI(ansi.Truncate(safeText(value), max(0, width-1), ""), width)
}

func padANSI(value string, width int) string {
	return padANSIBackground(value, width, nil)
}

type paintKey struct {
	foreground, background                  lipgloss.TerminalColor
	bold, faint, italic, underline, reverse bool
	profile                                 int
	dark                                    bool
}

var paintCache sync.Map

// paint equals style.Render(value) for single-line, tab-free text. Render costs
// about 14 µs per call because lipgloss parses colors every time, so paint caches
// the escape codes around a sample and reuses them; table cells call it per frame.
func paint(style lipgloss.Style, value string) string {
	key := paintKey{style.GetForeground(), style.GetBackground(), style.GetBold(), style.GetFaint(), style.GetItalic(), style.GetUnderline(), style.GetReverse(), int(lipgloss.ColorProfile()), lipgloss.HasDarkBackground()}
	if cached, ok := paintCache.Load(key); ok {
		wrap := cached.([2]string)
		return wrap[0] + value + wrap[1]
	}
	before, after, ok := strings.Cut(style.Render("\x00"), "\x00")
	if !ok {
		return style.Render(value)
	}
	paintCache.Store(key, [2]string{before, after})
	return before + value + after
}

func withBackground(style lipgloss.Style, background *lipgloss.AdaptiveColor) lipgloss.Style {
	if background != nil {
		return style.Foreground(textColor).Background(*background)
	}
	return style
}

func renderCell(style lipgloss.Style, value string, width int, background *lipgloss.AdaptiveColor) string {
	return paint(withBackground(style, background), cell(value, width))
}

func padANSIBackground(value string, width int, background *lipgloss.AdaptiveColor) string {
	value = ansi.Truncate(value, max(0, width), "")
	padding := strings.Repeat(" ", max(0, width-ansi.StringWidth(value)))
	if padding != "" && background != nil {
		padding = paint(withBackground(lipgloss.NewStyle(), background), padding)
	}
	return value + padding
}

func projectName(path string) string {
	path = filepath.Clean(path)
	parent := filepath.Base(filepath.Dir(path))
	if strings.HasSuffix(parent, "__worktrees") {
		return strings.TrimSuffix(parent, "__worktrees")
	}
	return filepath.Base(path)
}

func worktreeName(path string) string { return filepath.Base(filepath.Clean(path)) }

type statusSpan struct {
	text  string
	style lipgloss.Style
}

func prStatusSpans(item item, now time.Time) []statusSpan {
	if item.prNumber == 0 {
		return []statusSpan{{text: "-", style: mutedStyle}}
	}
	icon, style := dashboardIcon(prOpenIcon, "O"), successStyle
	if item.prDraft {
		icon, style = dashboardIcon(prDraftIcon, "D"), mutedStyle
	} else {
		switch item.prState {
		case "MERGED":
			icon, style = dashboardIcon(prMergedIcon, "M"), accentStyle
		case "CLOSED":
			icon, style = dashboardIcon(prClosedIcon, "X"), dangerStyle
		}
	}
	spans := []statusSpan{{text: fmt.Sprintf("#%d", item.prNumber), style: style}, {text: icon, style: style}}
	switch item.prCheck {
	case checkSuccess:
		spans = append(spans, statusSpan{text: dashboardIcon(checkSuccessIcon, "+"), style: successStyle})
	case checkFailure:
		spans = append(spans, statusSpan{text: dashboardIcon(checkFailureIcon, "x"), style: dangerStyle})
	case checkPending:
		spans = append(spans, statusSpan{text: spinnerFrame(now), style: accentStyle})
	}
	return spans
}

func prText(item item, now time.Time) string {
	return statusSpansText(prStatusSpans(item, now))
}

func prCell(item item, width int, now time.Time, background *lipgloss.AdaptiveColor) string {
	return statusSpansCell(prStatusSpans(item, now), width, background)
}

func compactPRText(item item, now time.Time) string {
	return statusSpansText(compactPRStatusSpans(item, now))
}

func compactPRCell(item item, width int, now time.Time, background *lipgloss.AdaptiveColor) string {
	return statusSpansCell(compactPRStatusSpans(item, now), width, background)
}

func compactPRStatusSpans(item item, now time.Time) []statusSpan {
	if item.prNumber == 0 {
		return []statusSpan{{text: "-", style: mutedStyle}}
	}
	spans := []statusSpan{{text: fmt.Sprintf("#%d", item.prNumber), style: successStyle}}
	if item.prDraft {
		spans = append(spans, statusSpan{text: dashboardIcon(prDraftIcon, "D"), style: mutedStyle})
	} else {
		switch item.prState {
		case "MERGED":
			return append(spans, statusSpan{text: dashboardIcon(prMergedIcon, "M"), style: accentStyle})
		case "CLOSED":
			return append(spans, statusSpan{text: dashboardIcon(prClosedIcon, "X"), style: dangerStyle})
		}
	}
	switch item.prCheck {
	case checkSuccess:
		spans = append(spans, statusSpan{text: dashboardIcon(checkSuccessIcon, "+"), style: successStyle})
	case checkFailure:
		spans = append(spans, statusSpan{text: dashboardIcon(checkFailureIcon, "x"), style: dangerStyle})
	case checkPending:
		spans = append(spans, statusSpan{text: spinnerFrame(now), style: accentStyle})
	}
	return spans
}

func statusSpansText(spans []statusSpan) string {
	parts := make([]string, len(spans))
	for index, span := range spans {
		parts[index] = span.text
	}
	return strings.Join(parts, " ")
}

func statusSpansCell(spans []statusSpan, width int, background *lipgloss.AdaptiveColor) string {
	parts := make([]string, len(spans))
	for index, span := range spans {
		parts[index] = paint(withBackground(span.style, background), span.text)
	}
	return padANSIBackground(strings.Join(parts, paint(withBackground(textStyle, background), " ")), width, background)
}

// gitStatusSpans describes a row's Git state. Agent rows use the compact form,
// which leaves out the base branch and committed line counts.
func gitStatusSpans(item item, now time.Time, compact bool) []statusSpan {
	var spans []statusSpan
	add := func(text string, style lipgloss.Style) {
		spans = append(spans, statusSpan{text: text, style: style})
	}
	if item.locked {
		add(dashboardIcon("󰌾", "LOCK"), warningStyle)
	}
	if item.prunable {
		add(dashboardIcon("󰆴", "PRUNE"), dangerStyle)
	}
	if !item.gitLoaded {
		add(spinnerFrame(now), mutedStyle)
		return spans
	}
	if item.isRebasing {
		add(dashboardIcon(gitRebaseIcon, "R"), warningStyle)
	}
	if !compact && item.baseBranch != "" && item.baseBranch != "main" && item.baseBranch != "master" {
		add("→"+item.baseBranch, mutedStyle)
	}

	hasUncommitted := item.dirty || item.added > 0 || item.removed > 0
	allUncommitted := item.added == item.committedAdded && item.removed == item.committedRemoved
	if !compact && (!hasUncommitted || !allUncommitted) {
		if item.committedAdded > 0 {
			add(fmt.Sprintf("+%d", item.committedAdded), successStyle.Faint(true))
		}
		if item.committedRemoved > 0 {
			add(fmt.Sprintf("-%d", item.committedRemoved), dangerStyle.Faint(true))
		}
	}
	if hasUncommitted {
		add(dashboardIcon(gitDiffIcon, "*"), accentStyle)
		if item.added > 0 {
			add(fmt.Sprintf("+%d", item.added), successStyle)
		}
		if item.removed > 0 {
			add(fmt.Sprintf("-%d", item.removed), dangerStyle)
		}
	}
	if item.hasConflict {
		add(dashboardIcon(gitConflictIcon, "!"), dangerStyle)
	}
	if item.ahead > 0 {
		add(fmt.Sprintf("↑%d", item.ahead), infoStyle)
	}
	if item.behind > 0 {
		add(fmt.Sprintf("↓%d", item.behind), warningStyle)
	}
	if len(spans) == 0 {
		add("-", mutedStyle)
	}
	return spans
}

func gitStatusText(item item, now time.Time) string {
	return statusSpansText(gitStatusSpans(item, now, false))
}

func gitStatusCell(item item, width int, now time.Time, background *lipgloss.AdaptiveColor) string {
	return statusSpansCell(gitStatusSpans(item, now, false), width, background)
}

func compactGitStatusText(item item, now time.Time) string {
	return statusSpansText(gitStatusSpans(item, now, true))
}

func compactGitStatusCell(item item, width int, now time.Time, background *lipgloss.AdaptiveColor) string {
	return statusSpansCell(gitStatusSpans(item, now, true), width, background)
}

func gitStatusView(item item) string {
	spans := gitStatusSpans(item, time.Now(), false)
	parts := make([]string, len(spans))
	for index, span := range spans {
		parts[index] = span.style.Render(span.text)
	}
	return strings.Join(parts, " ")
}

func muxCell(item item, width int, background *lipgloss.AdaptiveColor) string {
	if item.muxWindowID == "" {
		return renderCell(mutedStyle, "-", width, background)
	}
	return renderCell(mutedStyle, "●", width, background)
}

func muxView(item item) string {
	if item.muxWindowID == "" {
		return mutedStyle.Render("- none")
	}
	return infoStyle.Render("● ") + textStyle.Render(safeText(item.muxSessionName+":"+item.muxWindowName))
}

// paneLocator names a pane as a tmux window.pane target plus the window name,
// for example "2.1 (editor)". Without indices it falls back to the unique pane ID.
func paneLocator(item item) string {
	if item.muxWindowIndex == "" {
		return safeText(cmp.Or(item.pane, item.muxWindowName))
	}
	locator := item.muxWindowIndex
	if item.paneIndex != "" {
		locator += "." + item.paneIndex
	}
	if item.muxWindowName != "" {
		locator += " (" + item.muxWindowName + ")"
	}
	return safeText(locator)
}

func paneLocation(item item) string {
	if item.muxSessionName == "" {
		return ""
	}
	if locator := paneLocator(item); locator != "" {
		return safeText(item.muxSessionName) + ":" + locator
	}
	return safeText(item.muxSessionName)
}

func statusText(item item, now time.Time) string {
	icon := dashboardIcon(doneIcon, "D")
	switch item.status {
	case "working":
		icon = dashboardIcon(workingIcon, "W")
	case "question":
		icon = dashboardIcon(questionIcon, "?")
	default:
		if !item.seen {
			icon += " " + dashboardIcon(unseenAgentIcon, "U")
		}
	}
	if isStale(item, now) {
		return icon + " " + dashboardIcon(staleAgentIcon, "old")
	}
	if item.status == "working" {
		return icon + " " + spinnerFrame(now)
	}
	return icon
}

// agentIdle reports an agent that finished and whose result was seen: nothing
// there needs the user, so its row steps back.
func agentIdle(agent item) bool {
	return agent.status != "working" && agent.status != "question" && agent.seen
}

// agentStatusText is the Agents tab status: a mark for an agent that works,
// asks, or finished unseen, then how long ago its state changed. An idle agent
// has no mark, which also tells it apart without color.
func agentStatusText(agent item, now time.Time) string {
	return agentStatus(agent, now, func() string { return spinnerFrame(now) })
}

// agentStatusWidth measures the status without drawing a spinner, which would
// keep the clock on its fast rate for a cell that may not be on screen.
func agentStatusWidth(agent item, now time.Time) int {
	return ansi.StringWidth(agentStatus(agent, now, func() string { return "⠋" }))
}

func agentStatus(agent item, now time.Time, frame func() string) string {
	mark := ""
	switch {
	case agent.status == "working" && isStale(agent, now):
		// An hour without a report is not work in progress; show it as stuck.
		mark = dashboardIcon(staleAgentIcon, "old")
	case agent.status == "working" && reducedMotion():
		mark = dashboardIcon(workingIcon, "W")
	case agent.status == "working":
		mark = dashboardIcon("", "W ") + frame()
	case agent.status == "question":
		mark = dashboardIcon(questionIcon, "?")
	case !agent.seen:
		mark = dashboardIcon(unseenAgentIcon, "U")
	}
	age := shortAge(agent.updated, now)
	if mark == "" || age == "" {
		return mark + age
	}
	return mark + " " + age
}

// shortAge is a duration in its largest unit, as in 23s, 14h, or 9d. Only the
// first minute changes every second.
func shortAge(value, now time.Time) string {
	if value.IsZero() {
		return ""
	}
	age := max(0, now.Sub(value))
	switch {
	case age < time.Minute:
		return fmt.Sprintf("%ds", int(age.Seconds()))
	case age < time.Hour:
		return fmt.Sprintf("%dm", int(age.Minutes()))
	case age < 24*time.Hour:
		return fmt.Sprintf("%dh", int(age.Hours()))
	}
	return fmt.Sprintf("%dd", int(age.Hours()/24))
}

func statusStyle(item item, now time.Time) lipgloss.Style {
	switch {
	case item.status == "question":
		return warningStyle
	case isStale(item, now):
		return mutedStyle
	case item.status == "working":
		return infoStyle
	default:
		return successStyle
	}
}

func statusView(item item, now time.Time) string {
	return statusStyle(item, now).Render(statusText(item, now))
}

func agentSummaryCell(item item, width int, now time.Time, background *lipgloss.AdaptiveColor, loaded bool, err error) string {
	if err != nil {
		return renderCell(dangerStyle, dashboardIcon("󰅙", "!"), width, background)
	}
	if item.sessionTitle == "" {
		switch {
		case !loaded:
			return renderCell(mutedStyle, spinnerFrame(now), width, background)
		default:
			return renderCell(mutedStyle, "-", width, background)
		}
	}
	status, extra := statusText(item, now), ""
	if count := len(item.agents) - 1; count > 0 {
		extra = fmt.Sprintf(" +%d", count)
	}
	title := truncate(safeText(item.sessionTitle), 24)
	if extra != "" {
		// Keep "+N" visible in narrow cells by shortening the title instead.
		title = ansi.Truncate(safeText(item.sessionTitle), max(0, min(24, width-ansi.StringWidth(status)-1-ansi.StringWidth(extra))), "…")
	}
	value := withBackground(statusStyle(item, now), background).Render(status) + paint(withBackground(textStyle, background), " "+title) + paint(withBackground(mutedStyle, background), extra)
	return padANSIBackground(value, width, background)
}

// sessionAgentsCell shows the status of the session's agent that most needs
// attention, and "+N" for the others.
func sessionAgentsCell(agents []item, width int, now time.Time, background *lipgloss.AdaptiveColor) string {
	if len(agents) == 0 {
		return renderCell(mutedStyle, "-", width, background)
	}
	value := withBackground(statusStyle(agents[0], now), background).Render(statusText(agents[0], now))
	if extra := len(agents) - 1; extra > 0 {
		value += paint(withBackground(mutedStyle, background), fmt.Sprintf(" +%d", extra))
	}
	return padANSIBackground(value, width, background)
}

func agentSummary(item item, now time.Time) string {
	if item.sessionTitle == "" {
		return mutedStyle.Render("-")
	}
	return statusView(item, now) + " " + textStyle.Render(truncate(safeText(item.sessionTitle), 24))
}

func isStale(item item, now time.Time) bool {
	return !item.updated.IsZero() && now.Sub(item.updated) > staleThreshold
}

func reducedMotion() bool { return os.Getenv("JUMPMUX_REDUCED_MOTION") == "1" }

// spinnerDrawn tells the clock that the screen animates; see nextClock.
var spinnerDrawn atomic.Bool

func spinnerFrame(now time.Time) string {
	if reducedMotion() {
		return "·"
	}
	spinnerDrawn.Store(true)
	index := int(now.UnixNano()/int64(clockInterval)) % len(spinnerFrames)
	if index < 0 {
		index += len(spinnerFrames)
	}
	return spinnerFrames[index]
}

func colorDiff(line string) string {
	switch {
	case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
		return addedStyle.Render(line)
	case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
		return removedStyle.Render(line)
	case strings.HasPrefix(line, "diff "), strings.HasPrefix(line, "@@"), strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"), strings.HasPrefix(line, "Untracked"):
		return diffHeadStyle.Render(line)
	default:
		return textStyle.Render(line)
	}
}

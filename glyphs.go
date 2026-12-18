package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
)

// glyphSet picks how icons draw: Unicode marks that need no special font,
// Nerd Font icons, or ASCII for plain terminals.
type glyphSet uint8

const (
	glyphsUnicode glyphSet = iota
	glyphsNerd
	glyphsASCII
	glyphSetCount
)

var glyphMode = glyphsUnicode

func (set glyphSet) label() string {
	return [glyphSetCount]string{"unicode", "nerd", "ascii"}[set]
}

func glyphSetFromLabel(value string) (glyphSet, error) {
	for set := range glyphSetCount {
		if set.label() == strings.ToLower(value) {
			return set, nil
		}
	}
	return glyphsUnicode, fmt.Errorf("invalid glyphs %q: want unicode, nerd, or ascii", value)
}

// activeGlyphs honors JUMPMUX_PLAIN for one launch over the saved choice.
func activeGlyphs() glyphSet {
	if os.Getenv("JUMPMUX_PLAIN") != "" {
		return glyphsASCII
	}
	return glyphMode
}

// unicodeIcons maps each Nerd Font icon to a mark from common fonts. An icon
// with no entry falls back to its plain text.
var unicodeIcons = map[string]string{
	workingIcon:      "◐",
	questionIcon:     "◆",
	doneIcon:         "○",
	unseenAgentIcon:  "●",
	staleAgentIcon:   "✕",
	gitDiffIcon:      "",
	gitConflictIcon:  "✗",
	gitRebaseIcon:    "↻",
	checkSuccessIcon: "✓",
	checkFailureIcon: "✗",
	prDraftIcon:      "◌",
	"\U000F012C":     "✓",
	"\uebc8":         "●",
	"\ue615":         "○",
	"\uea62":         "·",
	"\uf0ed":         "↓",
	"▾":              "▾",
	"▸":              "▸",
}

func dashboardIcon(nerd, plain string) string {
	switch activeGlyphs() {
	case glyphsNerd:
		return nerd
	case glyphsUnicode:
		if mark, ok := unicodeIcons[nerd]; ok {
			return mark
		}
	}
	return plain
}

var (
	workingMarks      = [...]string{"◐", "◓", "◑", "◒"}
	asciiWorkingMarks = [...]string{"|", "/", "-", "\\"}
)

// agentGlyph is the one-cell mark of an agent's state and its color role. The
// shape alone tells the states apart, so color only confirms it.
func agentGlyph(agent item, now time.Time) (string, lipgloss.Style) {
	switch {
	case agent.status == "working" && isStale(agent, now):
		return dashboardIcon(staleAgentIcon, "x"), dangerStyle
	case agent.status == "working":
		switch {
		case reducedMotion():
			return dashboardIcon(workingIcon, "W"), infoStyle
		case activeGlyphs() == glyphsUnicode:
			return workingMarks[animationFrame(now, len(workingMarks))], infoStyle
		case activeGlyphs() == glyphsASCII:
			return asciiWorkingMarks[animationFrame(now, len(asciiWorkingMarks))], infoStyle
		}
		return spinnerFrame(now), infoStyle
	case agent.status == "question":
		return dashboardIcon(questionIcon, "?"), warningStyle
	case !agent.seen:
		return dashboardIcon(unseenAgentIcon, "*"), successStyle
	}
	return dashboardIcon(doneIcon, "."), mutedStyle
}

// worktreeGlyph marks a worktree with no agent.
func worktreeGlyph() string {
	return map[glyphSet]string{glyphsUnicode: "·", glyphsNerd: "\ue0a0", glyphsASCII: "-"}[activeGlyphs()]
}

// treeGuide ties a row to the project named above it: ├─ when more rows of
// the project follow, └─ on its last row. It is always two cells.
func treeGuide(last bool) string {
	if activeGlyphs() == glyphsASCII {
		return map[bool]string{true: "`-", false: "|-"}[last]
	}
	return map[bool]string{true: "└─", false: "├─"}[last]
}

// treeRail continues a project's guide through a row's second line.
func treeRail() string {
	if activeGlyphs() == glyphsASCII {
		return "|"
	}
	return "│"
}

// sortArrow marks the Tree header's sorted column: up for names from A to Z,
// down for the newest change first.
func sortArrow(down bool) string {
	if activeGlyphs() == glyphsASCII {
		return map[bool]string{true: "v", false: "^"}[down]
	}
	return map[bool]string{true: "↓", false: "↑"}[down]
}

// stateWord names a state in the preview, so it reads without the glyph.
func stateWord(agent item, now time.Time) string {
	switch {
	case agent.status == "working" && isStale(agent, now):
		return "stale"
	case agent.status == "working":
		return "working"
	case agent.status == "question":
		return "asks"
	case !agent.seen:
		return "done"
	}
	return "idle"
}

func cursorGlyph() string {
	if activeGlyphs() == glyphsASCII {
		return ">"
	}
	return "❯"
}

func hereGlyph() string {
	if activeGlyphs() == glyphsASCII {
		return "@"
	}
	return "▍"
}

// meter draws how full a context window is as 8 cells. It is dim below half,
// plain text to 80%, and red above, so state colors stay for state.
func meter(tokens, window int) string {
	const cells = 8
	on := max(1, min(cells, (tokens*cells+window/2)/window))
	style := mutedStyle
	switch {
	case tokens >= window*8/10:
		style = dangerStyle
	case tokens >= window/2:
		style = textStyle
	}
	filled, empty := "▰", "▱"
	if activeGlyphs() == glyphsASCII {
		filled, empty = "#", "-"
	}
	return paint(style, strings.Repeat(filled, on)) + paint(mutedStyle, strings.Repeat(empty, cells-on))
}

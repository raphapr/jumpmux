package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/sahilm/fuzzy"
)

// The tab bar, in order. Tree shows agents and worktrees grouped by project.
const (
	tabTree = iota
	tabSessions
	tabThreads
	tabCount
)

// stepTab is the tab after or before tab, wrapping around.
func stepTab(tab, step int) int {
	return (tab + step + tabCount) % tabCount
}

// rowActions is the action set of the selected row: a Tree row acts by its
// kind, and the Sessions and History rows by their tab.
type rowActions uint8

const (
	actionsNone rowActions = iota
	actionsAgent
	actionsWorktree
	actionsProject
	actionsSession
	actionsThread
)

type threadFilter uint8

// Closed is the default: live sessions are on the Agents tab already.
const (
	threadFilterClosed threadFilter = iota
	threadFilterAll
	threadFilterLive
	threadFilterNamed
	threadFilterCount
)

func (filter threadFilter) label() string {
	return [...]string{"Closed", "All", "Live", "Named"}[filter]
}

type sessionFilter uint8

const (
	sessionFilterAll sessionFilter = iota
	sessionFilterLive
	sessionFilterInactive
	sessionFilterConfigured
	sessionFilterDiscovered
)

var sessionFilters = [...]sessionFilter{sessionFilterAll, sessionFilterLive, sessionFilterInactive, sessionFilterConfigured, sessionFilterDiscovered}

func (filter sessionFilter) label() string {
	return [...]string{"All", "Live", "Inactive", "Configured", "Discovered"}[filter]
}

const (
	refreshInterval  = 2 * time.Second
	gitRefreshPeriod = 5 * time.Second
	// worktreeFullRefreshPeriod bounds how stale an idle, unselected row can get.
	worktreeFullRefreshPeriod = 30 * time.Second
	treeThreadsPeriod         = 30 * time.Second
	previewRefreshPeriod      = 500 * time.Millisecond
	// One animation frame per redraw. Tree draws in under a millisecond, so it
	// animates at 8 fps; the other views cost more per frame and use 4 fps.
	clockInterval     = 250 * time.Millisecond
	treeClockInterval = 125 * time.Millisecond
	staleThreshold    = time.Hour
	maxDiffOutput     = 1 << 20
)

var spinnerFrames = [...]string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

var (
	selectedColor, currentRowColor                     lipgloss.AdaptiveColor
	textColor, dimmedColor, borderColor, headerColor   lipgloss.AdaptiveColor
	keycapColor, infoColor, successColor, warningColor lipgloss.AdaptiveColor
	dangerColor, accentColor                           lipgloss.AdaptiveColor
	dashboardBackgroundColor                           lipgloss.AdaptiveColor
	dashboardBackgroundEnabled                         bool

	textStyle, headerStyle, mutedStyle, borderStyle lipgloss.Style
	secondaryStyle                                  lipgloss.Style
	activeBorderStyle, keycapStyle, cursorStyle     lipgloss.Style
	infoStyle, successStyle                         lipgloss.Style
	warningStyle, dangerStyle, accentStyle          lipgloss.Style
	selectedStyle                                   lipgloss.Style
	addedStyle, removedStyle, diffHeadStyle         lipgloss.Style
)

type dashboardModel struct {
	// extensionMissing means jumpmux setup has not installed the Pi extension,
	// so no agent can ever show; the empty Agents tab says how to fix it.
	extensionMissing                                          bool
	cwd                                                       string
	now                                                       time.Time
	tab, index                                                int
	width, height                                             int
	agents, allAgents                                         []item
	subagents                                                 []subagent
	agentSlots                                                map[string]int // agent target -> jump number, kept while the agent lives
	worktrees, sessions                                       []item
	agentGit, gitCache, prCache                               map[string]item
	scope                                                     scopeMode
	scheme                                                    colorScheme
	launchSessionID                                           string // tmux session the dashboard runs in, as $N
	worktreeGeneration, sessionGeneration                     uint64
	previewRequest, diffRequest                               uint64
	filter, diff, help, themePicker                           bool
	diffBase                                                  bool // the diff view compares with the default branch
	query                                                     string
	queries, tabTargets                                       [tabCount]string
	filterInputs                                              [tabCount]textinput.Model
	sessionSortRecent                                         bool
	themePickerInput                                          textinput.Model
	themePickerIndex, themePickerOffset                       int
	themePickerPrevious                                       colorScheme
	sessionFilter                                             sessionFilter
	actionMenu                                                bool
	actionMenuIndex                                           int
	actionTextInput                                           textinput.Model
	preview                                                   previewData
	previewOffset, diffOff, rightOffset, xOffset, previewSize int
	previewEnabled                                            [tabCount]bool
	previewOverride                                           [tabCount]int8
	panelFocus, helpOffset                                    int
	previewFocused, focused                                   bool
	// hidden is set when the dashboard's tmux window is not on screen. tmux only
	// reports focus changes with focus-events on, so focused alone misses this.
	hidden                                                                bool
	loading                                                               bool
	agentsLoaded, worktreesLoaded, sessionsLoaded                         bool
	lastRefresh                                                           [tabCount]time.Time
	agentsRefreshed, worktreesRefreshed                                   time.Time
	agentsInFlight, agentGitInFlight, worktreesInFlight, sessionsInFlight bool
	agentPRInFlight                                                       bool
	agentGitRefreshed, worktreeGitRefreshed, worktreeFullRefreshed        time.Time
	worktreePending                                                       int
	err, agentErr, worktreeErr, sessionsErr                               error
	launchOutsideGit                                                      bool // jumpmux runs in a folder outside Git
	notice                                                                string
	noticeUntil                                                           time.Time
	lastClickTarget                                                       string
	lastClickAt                                                           time.Time
	action                                                                dashboardAction
	actionTarget                                                          item
	agentPrompt                                                           string
	agentNameRequest                                                      uint64
	agentNameFallback                                                     bool
	branchRefs                                                            *branchRefs
	branchRefsErr                                                         error
	branchRefsRequest                                                     uint64
	removeChanges                                                         *worktreeChanges
	removeChangesErr                                                      error
	removePanes                                                           []tmuxPane
	removeSubagents                                                       []subagent
	removeChangesRequest                                                  uint64
	sessionSelectionAfterRemove                                           string
	restoreSessionSelection                                               bool
	// worktreeScopeAll adds the repositories of agents and configured sessions
	// to the Worktrees tab. It resets when jumpmux exits.
	worktreeScopeAll bool
	// cachedRoots, the last run's repositories, stand in until agents and sessions load.
	cachedRoots []string
	// listedRoots are the repositories the last worktree listing asked for.
	listedRoots []string
	fetching    bool
	// actionDir is the repository an open Add worktree or New agent prompt targets.
	actionDir string
	// mergedSkips is nil until the checks behind the merged-removal prompt finish.
	mergedTargets []item
	mergedSkips   []string
	mergedRequest uint64

	threads                         []item
	threadsLoaded, threadsInFlight  bool
	threadsIndexing                 bool
	threadsErr, syncedErr           error
	threadGeneration                uint64
	threadFilter                    threadFilter
	threadProject, threadSortRecent bool

	// Tree tab state. Folds, filter, board, and density persist via saveView; peek does not.
	treeClosed           map[string]bool
	treeLens             treeLens
	treeBoard, treeComfy bool
	treeByActivity       bool // projects and their rows by last change, not by name
	treeHeader           bool // a row naming the columns above the list
	peek                 bool
	// menu is which which-key card actionMenu shows; paletteIndex is the
	// selected command palette match.
	menu         menuKind
	paletteIndex int
	// reviewComments are the diff notes waiting to go to the agent; reviewPick
	// is true while a diff line is being chosen for a new one.
	reviewComments []reviewComment
	reviewTarget   string // row the comments belong to
	reviewSession  string // Pi session of that row's agent; a pane can switch sessions
	reviewPick     bool
	reviewCursor   int
	// frameRows holds rows() for the length of one View call only. View has a
	// value receiver, so the stored model never keeps it.
	frameRows *[]item

	// cloneCancel stops the clone in flight. cloneStopping waits for it to
	// remove its partial directory; cloneQuit then quits. Restoring a synced
	// thread is the same step for History, so it uses these too.
	cloneCancel   context.CancelFunc
	cloneRequest  uint64
	cloneStarted  time.Time
	cloneStopping bool
	cloneQuit     bool
	// remote reports the GitHub repository list apart from sessionsErr, so a
	// gh failure never hides the Sessions search.
	remote remoteStatus
}

type dashboardData struct {
	agents    []item
	subagents []subagent
	err       error
}

type dashboardDataMsg dashboardData

type agentGitMsg []item

// agentPRMsg is agentGitMsg with pull requests, which arrive seconds later.
type agentPRMsg []item

type sessionDataMsg struct {
	generation uint64
	sessions   []item
	err        error
	remote     remoteStatus
}

type dashboardAction uint8
type menuAction uint8

const (
	panelLeft = iota
	panelRight
)

const (
	actionNone dashboardAction = iota
	actionAddWorktree
	actionAgentPrompt
	actionAgentNaming
	actionAgentBranch
	actionRemoveWorktree
	actionRemoveSession
	actionCleanupWorktree
	actionRebaseWorktree
	actionMergeWorktree
	actionMarkAgentSeen
	actionRemoveAgent
	actionRemoveMerged
	actionCloneRepository
	actionCloning
	actionFetch // tags a fetch result; never a prompt
	actionQuickPrompt
	actionCopy
	actionReviewComment
	actionPalette
	actionRunning
)

const (
	menuOpen menuAction = iota
	menuAddWorktree
	menuNewAgent
	menuDiff
	menuPR
	menuMarkAgentSeen
	menuCleanup
	menuRebase
	menuMerge
	menuRemove
	menuPreviousSession
	menuNextAttention
	menuFetch
	menuRemoveMerged
	menuForkThread
	menuQuickPrompt
	menuCopy
	menuShell
	menuPastSessions
	menuPrevAttention
	menuView
	menuPalette
	menuBoard
	menuDensity
	menuPinPreview
	menuScope
	menuAllRepos
	menuTheme
	menuGlyphs
	menuFoldAll
	menuFilter
	menuHelp
	menuNoAgent
	menuOrder
	menuHeader
)

// actionMenuEntry is one action. group is its column in the which-key card;
// a menuOnly action runs only from a menu, so its letter stays free in the list.
type actionMenuEntry struct {
	action   menuAction
	label    string
	key      string
	group    string
	menuOnly bool
}

// branchRefsMsg carries the snapshot behind the Add worktree panel; request
// rejects lookups from a prompt that was closed or reopened.
type branchRefsMsg struct {
	request uint64
	refs    branchRefs
	err     error
}

// removeChangesMsg carries the changes of a worktree waiting for removal;
// request rejects lookups from an earlier confirmation.
type removeChangesMsg struct {
	request   uint64
	changes   worktreeChanges
	panes     []tmuxPane
	subagents []subagent
	err       error
}

// mergedChecksMsg carries, for each merged worktree waiting for removal, why it
// would be skipped, or "" when it is ready; request rejects an earlier prompt.
type mergedChecksMsg struct {
	request uint64
	skips   []string
}

type threadDataMsg struct {
	generation uint64
	threads    []item
	indexing   bool
	err        error
	// syncedErr is apart from err, so an atuin failure never hides local sessions.
	syncedErr error
}

// cloneDoneMsg ends a clone started from Sessions, or a restore from History;
// request rejects one that was cancelled or replaced.
type cloneDoneMsg struct {
	request uint64
	session item
	fork    bool
	err     error
}

// agentNameMsg carries a branch suggestion; request rejects stale or cancelled lookups.
type agentNameMsg struct {
	request uint64
	branch  string
	warning error
	err     error
}

type worktreeActionMsg struct {
	action     dashboardAction
	notice     string
	quit       bool
	background bool
	err        error
}

// dashboardJumpCommand lets Bubble Tea restore the terminal before tmux takes control.
type dashboardJumpCommand struct {
	selected item
	fork     bool
}

func (command dashboardJumpCommand) Run() error {
	if command.selected.kind == "thread" {
		return openThread(command.selected, command.fork)
	}
	return jump(command.selected)
}
func (dashboardJumpCommand) SetStdin(io.Reader)  {}
func (dashboardJumpCommand) SetStdout(io.Writer) {}
func (dashboardJumpCommand) SetStderr(io.Writer) {}

type worktreeStage uint8

const (
	worktreeListStage worktreeStage = iota
	worktreeGitStage
	worktreePRStage
	worktreeMuxStage
)

type worktreeDataMsg struct {
	stage      worktreeStage
	generation uint64
	worktrees  []item
	err        error
}

type previewData struct {
	request      uint64
	target       string
	kind         string
	updated      time.Time
	title        string
	lines        []string
	rightTitle   string
	rightLines   []string
	followBottom bool
	// metadataRows counts leading worktree metadata lines; Git status follows them.
	metadataRows int
}

type previewMsg previewData

type worktreeStatusMsg struct {
	request uint64
	target  string
	status  string
	err     error
}

type worktreeLogMsg struct {
	request uint64
	target  string
	log     string
	err     error
}

type diffMsg struct {
	request uint64
	target  string
	title   string
	lines   []string
	files   []string
}

type tickMsg time.Time
type clockMsg time.Time
type previewTickMsg uint64

func newDashboard(cwd string) dashboardModel {
	glyphMode = glyphsUnicode
	applyColorScheme(schemeDefault)
	return dashboardModel{cwd: cwd, now: time.Now(), width: 80, height: 24, previewSize: defaultPreviewSize, previewEnabled: [tabCount]bool{true, true, true}, scheme: schemeDefault, focused: true, worktreeGeneration: 1, agentGit: map[string]item{}, gitCache: map[string]item{}, prCache: map[string]item{}, filterInputs: [tabCount]textinput.Model{newTextInput("/"), newTextInput("search: "), newTextInput("search: ")}, themePickerInput: newTextInput("filter: "), actionTextInput: newTextInput(""), agentsInFlight: true, worktreesInFlight: true, sessionsInFlight: true}
}

func newTextInput(prompt string) textinput.Model {
	input := textinput.New()
	input.Prompt = prompt
	input.Width = 40
	return input
}

func styleTextInput(input *textinput.Model) {
	input.PromptStyle = mutedStyle
	input.TextStyle = textStyle
	input.PlaceholderStyle = mutedStyle
	input.CompletionStyle = mutedStyle
	input.Cursor.Style = cursorStyle
}

func (m dashboardModel) themeOptions() []colorScheme {
	query := strings.ToLower(strings.TrimSpace(m.themePickerInput.Value()))
	themes := make([]colorScheme, 0, len(colorSchemes))
	for _, scheme := range colorSchemes {
		if query == "" || strings.Contains(scheme.slug(), query) {
			themes = append(themes, scheme)
		}
	}
	return themes
}

func (m *dashboardModel) selectTheme(index int) {
	themes := m.themeOptions()
	if len(themes) == 0 {
		m.themePickerIndex, m.themePickerOffset = 0, 0
		return
	}
	m.themePickerIndex = (index%len(themes) + len(themes)) % len(themes)
	m.scheme = themes[m.themePickerIndex]
	applyColorScheme(m.scheme)
	m.revealThemeSelection()
}

func (m *dashboardModel) revealThemeSelection() {
	lines, selectedLine := m.themePickerLines()
	visible := max(1, m.previewHeight()-2)
	if selectedLine < m.themePickerOffset {
		m.themePickerOffset = selectedLine
	}
	if selectedLine >= m.themePickerOffset+visible {
		m.themePickerOffset = selectedLine - visible + 1
	}
	m.themePickerOffset = clampLineOffset(m.themePickerOffset, lines, visible)
}

func (m *dashboardModel) openThemePicker() tea.Cmd {
	m.themePicker, m.themePickerPrevious, m.themePickerOffset = true, m.scheme, 0
	m.themePickerInput.SetValue("")
	m.themePickerIndex = max(0, slices.Index(colorSchemes[:], m.scheme))
	m.lastClickTarget, m.lastClickAt = "", time.Time{}
	m.revealThemeSelection()
	return m.themePickerInput.Focus()
}

func (m *dashboardModel) closeThemePicker(save bool) tea.Cmd {
	m.themePicker = false
	m.themePickerInput.Blur()
	if !save {
		m.scheme = m.themePickerPrevious
		applyColorScheme(m.scheme)
	} else {
		m.err = saveColorScheme(m.scheme)
		if m.err == nil {
			m.setNotice("Theme: " + m.scheme.slug())
		}
	}
	if selected, ok := m.selected(); ok {
		return m.requestPreview(selected)
	}
	return nil
}

func (m *dashboardModel) cycleSessionFilter() tea.Cmd {
	target := m.selectedTarget()
	m.sessionFilter = sessionFilters[(int(m.sessionFilter)+1)%len(sessionFilters)]
	m.setNotice("Sessions: " + m.sessionFilter.label())
	m.restoreSelection(target)
	if selected, ok := m.selected(); ok {
		return m.requestPreview(selected)
	}
	m.preview, m.loading = previewData{}, false
	return nil
}

func (m *dashboardModel) setNotice(value string) {
	m.notice, m.noticeUntil = value, m.now.Add(1200*time.Millisecond)
}

func (m *dashboardModel) clearActionError() { m.err = nil }

// togglePreview shows or hides the preview and saves it for the tab; a failed save keeps the toggle.
func (m *dashboardModel) togglePreview() tea.Cmd {
	if m.previewPinned() {
		m.previewOverride[m.tab] = -1
		m.preview, m.loading = previewData{}, false
		m.setNotice("Preview hidden")
		m.err = savePreviewEnabled(m.tab, false)
		return nil
	}
	m.previewOverride[m.tab] = 1
	m.setNotice("Preview shown")
	m.err = savePreviewEnabled(m.tab, true)
	if selected, ok := m.selected(); ok {
		return m.requestPreview(selected)
	}
	return nil
}

// mergedWorktrees lists the shown worktrees whose pull request merged.
func (m dashboardModel) mergedWorktrees() []item {
	var merged []item
	for _, worktree := range m.worktrees {
		if isMergedWorktree(worktree) {
			merged = append(merged, worktree)
		}
	}
	return merged
}

// actionRepo is the repository a new worktree or agent is created in: the
// selected worktree's on the Worktrees tab, which may show other repositories,
// else the one the dashboard runs in.
func (m dashboardModel) actionRepo() (string, error) {
	selected, ok := m.selected()
	if ok && selected.kind == "worktree" && selected.repo != "" {
		return selected.repo, nil
	}
	// A Tree row targets its own project, never quietly the launch repository.
	if ok && m.tab == tabTree && selected.cwd != "" {
		if _, err := os.Stat(selected.cwd); err != nil {
			return "", fmt.Errorf("the project folder %s is unavailable: %w", compactHome(selected.cwd), err)
		}
		if _, err := gitOutput(selected.cwd, "rev-parse", "--show-toplevel"); err != nil {
			return "", fmt.Errorf("%s is not in a Git repository; new agents and worktrees need one", compactHome(selected.cwd))
		}
		return selected.cwd, nil
	}
	return m.cwd, nil
}

// worktreeRoots lists the directories whose repositories join the Worktrees
// tab in the all-repositories scope: agent directories and configured sessions.
func (m dashboardModel) worktreeRoots() []string {
	if !m.worktreeScopeAll {
		return nil
	}
	var roots []string
	if !m.agentsLoaded || !m.sessionsLoaded {
		roots = slices.Clone(m.cachedRoots)
	}
	for _, agent := range m.allAgents {
		roots = append(roots, agent.cwd)
	}
	for _, session := range m.sessions {
		if session.sessionSource == "config" {
			roots = append(roots, session.cwd)
		}
	}
	slices.Sort(roots)
	return slices.DeleteFunc(slices.Compact(roots), func(root string) bool { return root == "" })
}

func (m *dashboardModel) refreshWorktrees() tea.Cmd {
	m.listedRoots = m.worktreeRoots()
	return refreshWorktreeList(m.cwd, m.listedRoots, m.worktreeGeneration)
}

// relistWorktrees lists at once when the repositories in scope changed, not at the next tick.
func (m *dashboardModel) relistWorktrees() tea.Cmd {
	if !m.worktreeScopeAll || !m.active() || m.refreshPaused() || m.searchFirst() || slices.Equal(m.worktreeRoots(), m.listedRoots) {
		return nil
	}
	m.worktreesInFlight = true
	m.worktreeGeneration++
	return m.refreshWorktrees()
}

// applyCachedDetails fills worktree rows with the cached Git and PR status.
func (m *dashboardModel) applyCachedDetails() {
	for _, stage := range []worktreeStage{worktreeGitStage, worktreePRStage} {
		cache := m.gitCache
		if stage == worktreePRStage {
			cache = m.prCache
		}
		cached := make([]item, 0, len(m.worktrees))
		for _, worktree := range m.worktrees {
			if detail, ok := cache[worktree.cwd]; ok {
				cached = append(cached, detail)
			}
		}
		m.worktrees = mergeWorktreeData(m.worktrees, cached, stage)
	}
}

func (m dashboardModel) executeAction(action menuAction) (tea.Model, tea.Cmd) {
	m.clearActionError()
	selected, ok := m.selected()
	switch action {
	case menuView, menuPalette, menuHelp, menuTheme, menuPinPreview, menuGlyphs, menuBoard, menuDensity, menuOrder, menuHeader, menuFilter, menuNoAgent, menuFoldAll, menuScope, menuAllRepos, menuPrevAttention, menuPastSessions:
		return m.executeViewAction(action)
	case menuShell:
		// An agent row opens a new shell window in the worktree it runs in.
		if worktree, hosted := m.matchingWorktree(selected); ok && hosted {
			worktree.pane = ""
			m.action, m.err = actionRunning, nil
			return m, tea.Exec(dashboardJumpCommand{selected: worktree}, func(err error) tea.Msg {
				return worktreeActionMsg{quit: true, err: err}
			})
		}
	case menuAddWorktree:
		cmd := m.beginAddWorktree()
		return m, cmd
	case menuNewAgent:
		cmd := m.beginNewAgent()
		return m, cmd
	case menuPreviousSession:
		m.action, m.err = actionRunning, nil
		return m, func() tea.Msg {
			return worktreeActionMsg{notice: "Opened previous session", quit: true, err: switchToLastTmuxSession()}
		}
	case menuQuickPrompt:
		if ok && selected.kind == "session" {
			cmd := m.beginQuickPrompt(selected)
			return m, cmd
		}
	case menuCopy:
		if ok && selected.kind == "session" {
			m.action, m.actionTarget = actionCopy, selected
		}
	case menuOpen, menuForkThread:
		// A folded project jumps to its most urgent agent; without one it opens.
		if ok && selected.kind == treeGroupKind {
			if !foldHasAgent(selected) {
				delete(m.treeClosed, selected.target)
				m.persistView()
				m.restoreSelection(m.firstInGroup(selected.groupKey))
				if row, ok := m.selected(); ok {
					return m, m.requestPreview(row)
				}
				return m, nil
			}
			selected = selected.agents[0]
		}
		if ok && selected.kind == "thread" {
			fork := action == menuForkThread
			if needsRestore(selected, fork) {
				return m.startRestore(selected, fork)
			}
			m.action, m.err = actionRunning, nil
			return m, tea.Exec(dashboardJumpCommand{selected: selected, fork: fork}, func(err error) tea.Msg {
				return worktreeActionMsg{quit: true, err: err}
			})
		}
		if action == menuForkThread {
			return m, nil
		}
		if ok && selected.sessionSource == "remote" {
			m.action, m.actionTarget = actionCloneRepository, selected
			return m, nil
		}
		if ok {
			m.action, m.err = actionRunning, nil
			return m, tea.Exec(dashboardJumpCommand{selected: selected}, func(err error) tea.Msg {
				return worktreeActionMsg{quit: true, err: err}
			})
		}
	case menuDiff:
		if ok && selected.kind != treeGroupKind {
			// Comments on another row's diff do not belong to this one.
			agent, _ := reviewAgent(selected)
			if selected.target != m.reviewTarget || agent.agentSessionID != m.reviewSession {
				m.reviewComments, m.reviewTarget, m.reviewSession = nil, selected.target, agent.agentSessionID
			}
			m.reviewPick = false
			m.diff, m.diffBase, m.loading, m.panelFocus = true, false, true, panelLeft
			m.diffRequest++
			return m, loadDiff(selected, m.diffRequest, false)
		}
	case menuPR:
		if ok {
			pr := m.gitItem(selected)
			return m, func() tea.Msg {
				return worktreeActionMsg{notice: fmt.Sprintf("Opened PR #%d", pr.prNumber), background: true, err: openPullRequest(selected.cwd, pr.prNumber)}
			}
		}
	case menuMarkAgentSeen:
		if ok {
			cmd := m.beginMarkAgentSeen(selected)
			return m, cmd
		}
	case menuNextAttention:
		if agent, waiting := nextAttentionAgent(m.agents); waiting {
			m.action, m.err = actionRunning, nil
			return m, tea.Exec(dashboardJumpCommand{selected: agent}, func(err error) tea.Msg {
				return worktreeActionMsg{quit: true, err: err}
			})
		}
	case menuFetch:
		// One fetch at a time; the header shows it until the result arrives.
		if ok && !m.fetching {
			m.fetching = true
			dir, name := selected.cwd, projectName(selected.cwd)
			return m, func() tea.Msg {
				return worktreeActionMsg{action: actionFetch, notice: "Fetched " + name, background: true, err: fetchRemote(dir)}
			}
		}
	case menuRemoveMerged:
		cmd := m.beginRemoveMerged()
		return m, cmd
	case menuCleanup:
		if ok {
			m.beginCleanup(selected)
		}
	case menuRebase, menuMerge:
		// An agent row of the Tree tab stands for the worktree it runs in.
		if ok && selected.kind == "session" {
			selected, ok = m.matchingWorktree(selected)
		}
		if ok {
			worktreeAction := actionRebaseWorktree
			if action == menuMerge {
				worktreeAction = actionMergeWorktree
			}
			m.beginWorktreeOperation(selected, worktreeAction)
		}
	case menuRemove:
		if ok {
			m.lastClickTarget, m.lastClickAt = "", time.Time{}
			cmd := m.beginRemove(selected)
			return m, cmd
		}
	}
	return m, nil
}

func (m *dashboardModel) openActionMenu() tea.Cmd {
	m.clearActionError()
	m.actionMenu, m.actionMenuIndex, m.menu = true, 0, menuKindActions
	// A row with nothing to do, such as empty History, opens no card.
	m.actionMenu = len(m.actionMenuEntries()) > 0
	m.lastClickTarget, m.lastClickAt = "", time.Time{}
	return nil
}

func (m *dashboardModel) beginAddWorktree() tea.Cmd {
	if err := requireTmuxWorktreeWindow(); err != nil {
		m.err = err
		return nil
	}
	repo, err := m.actionRepo()
	if err != nil {
		m.err = err
		return nil
	}
	m.actionDir = repo
	m.action, m.err = actionAddWorktree, nil
	m.actionTextInput.SetValue("")
	m.lastClickTarget, m.lastClickAt = "", time.Time{}
	m.branchRefs, m.branchRefsErr = nil, nil
	m.branchRefsRequest++
	request, cwd := m.branchRefsRequest, m.actionDir
	// Load refs once per prompt so the panel matches keystrokes in memory. A
	// failed load is shown; Enter still resolves the branch again.
	load := func() tea.Msg {
		refs, err := loadBranchRefs(cwd)
		return branchRefsMsg{request: request, refs: refs, err: err}
	}
	return tea.Batch(m.actionTextInput.Focus(), load)
}

func (m *dashboardModel) beginNewAgent() tea.Cmd {
	if err := requireTmuxWorktreeWindow(); err != nil {
		m.err = err
		return nil
	}
	// Fail before the prompt is typed, not after naming runs.
	repo, err := m.actionRepo()
	if err != nil {
		m.err = err
		return nil
	}
	if _, err := primaryWorktree(repo); err != nil {
		m.err = err
		return nil
	}
	m.actionDir = repo
	m.action, m.err, m.agentPrompt, m.agentNameFallback = actionAgentPrompt, nil, "", false
	m.actionTextInput.SetValue("")
	m.lastClickTarget, m.lastClickAt = "", time.Time{}
	return m.actionTextInput.Focus()
}

// cancelAgentInput also invalidates a naming lookup that is still running.
func (m dashboardModel) cancelAgentInput() (tea.Model, tea.Cmd) {
	m.action, m.agentPrompt, m.agentNameFallback = actionNone, "", false
	m.agentNameRequest++
	m.actionTextInput.SetValue("")
	m.actionTextInput.Blur()
	cmd := m.resumeRefreshes()
	return m, cmd
}

func (m *dashboardModel) beginMarkAgentSeen(selected item) tea.Cmd {
	m.action, m.actionTarget, m.err = actionRunning, selected, nil
	return func() tea.Msg {
		marked, err := markAgentSeen(selected)
		notice := ""
		if marked {
			id := selected.agentSessionID
			if id == "" {
				id = selected.pane
			}
			notice = "Marked " + id + " seen"
		}
		return worktreeActionMsg{action: actionMarkAgentSeen, notice: notice, err: err}
	}
}

// beginRemoveMerged opens the prompt for every worktree whose pull request
// merged. Like a single removal, it reads tmux and Git again before offering
// keys; removeMergedWorktree repeats the checks when it runs.
func (m *dashboardModel) beginRemoveMerged() tea.Cmd {
	targets := m.mergedWorktrees()
	if m.tab != tabTree || len(targets) == 0 {
		m.err = errors.New("no worktree has a merged pull request")
		return nil
	}
	m.action, m.actionTarget, m.err = actionRemoveMerged, item{}, nil
	m.mergedTargets, m.mergedSkips = targets, nil
	m.lastClickTarget, m.lastClickAt = "", time.Time{}
	m.mergedRequest++
	request := m.mergedRequest
	return func() tea.Msg {
		skips := make([]string, len(targets))
		for index, target := range targets {
			skips[index] = mergedSkipReason(target.cwd)
		}
		return mergedChecksMsg{request: request, skips: skips}
	}
}

// mergedSkipReason says why a merged worktree stays, or "" when it can go: a
// bulk removal never stashes or discards changes, and never closes panes or
// stops subagents.
func mergedSkipReason(path string) string {
	panes, err := worktreePanes(path)
	if err != nil {
		return "could not check tmux panes"
	}
	if len(panes) > 0 {
		return "open in " + describePanes(panes)
	}
	subagents, err := worktreeSubagents(path)
	if err != nil {
		return "could not check for subagents"
	}
	if len(subagents) > 0 {
		return "used by " + subagentsText(subagents)
	}
	ctx, cancel := context.WithTimeout(context.Background(), worktreeActionTimeout)
	defer cancel()
	changes, err := readWorktreeChanges(ctx, path)
	if err != nil {
		return "could not check for changes"
	}
	if changes.dirty() {
		return "has " + changes.String()
	}
	return ""
}

// mergedReady lists the merged worktrees the checks cleared for removal.
func (m dashboardModel) mergedReady() []item {
	var ready []item
	for index, target := range m.mergedTargets {
		if index < len(m.mergedSkips) && m.mergedSkips[index] == "" {
			ready = append(ready, target)
		}
	}
	return ready
}

// removeMergedWorktrees removes each worktree and reports the totals. One
// failure does not stop the rest.
func removeMergedWorktrees(targets []item, deleteBranches bool) worktreeActionMsg {
	removed, deleted := 0, 0
	var failures []error
	for _, target := range targets {
		branchDeleted, err := removeMergedWorktree(target.repo, target, deleteBranches)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", target.branch, err))
			continue
		}
		removed++
		if branchDeleted {
			deleted++
		}
	}
	plural := func(count int, one, many string) string {
		if count == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", count, many)
	}
	notice := "Removed " + plural(removed, "merged worktree", "merged worktrees")
	if deleteBranches {
		notice += " and deleted " + plural(deleted, "branch", "branches")
		if kept := removed - deleted; kept > 0 {
			notice += fmt.Sprintf("; kept %d that changed after merging", kept)
		}
	}
	message := worktreeActionMsg{action: actionRemoveMerged, notice: notice}
	if len(failures) > 0 {
		message.err = fmt.Errorf("removed %d of %d; %w", removed, len(targets), failures[0])
		if extra := len(failures) - 1; extra > 0 {
			message.err = fmt.Errorf("%w (+%d more)", message.err, extra)
		}
	}
	return message
}

func (m *dashboardModel) beginCleanup(selected item) {
	if !selected.prunable || selected.locked || selected.current {
		m.err = errors.New("this worktree cannot be cleaned up")
		return
	}
	m.action, m.actionTarget, m.err = actionCleanupWorktree, selected, nil
}

func (m *dashboardModel) beginWorktreeOperation(selected item, action dashboardAction) {
	if selected.kind != "worktree" || selected.prunable || selected.branch == "" || selected.branch == "detached" || selected.primary {
		m.err = errors.New("this worktree cannot be rebased or merged")
		return
	}
	m.action, m.actionTarget, m.err = action, selected, nil
}

func (m *dashboardModel) beginRemove(selected item) tea.Cmd {
	if m.tab == tabSessions {
		if selected.muxSessionID == "" {
			m.err = errors.New("this session is not running")
			return nil
		}
		rows := m.rows()
		m.sessionSelectionAfterRemove = ""
		switch {
		case m.index+1 < len(rows):
			m.sessionSelectionAfterRemove = rows[m.index+1].target
		case m.index > 0:
			m.sessionSelectionAfterRemove = rows[m.index-1].target
		}
		m.action, m.actionTarget = actionRemoveSession, selected
		return nil
	}
	// selected may be the target of an open prompt, not the row under the cursor.
	if selected.kind == "session" {
		m.action, m.actionTarget, m.err = actionRemoveAgent, selected, nil
		return nil
	}
	if selected.kind != "worktree" {
		return nil
	}
	if selected.current {
		m.err = errors.New("cannot remove the current worktree")
		return nil
	}
	if selected.primary {
		m.err = errors.New("cannot remove the primary worktree")
		return nil
	}
	m.action, m.actionTarget, m.err = actionRemoveWorktree, selected, nil
	// The list's dirty flag may be stale, so the confirmation reads Git, tmux,
	// and subagents again and offers keys only after it knows. removeWorktree
	// repeats the checks, since they can change while it waits.
	m.removeChanges, m.removeChangesErr, m.removePanes, m.removeSubagents = nil, nil, nil, nil
	m.removeChangesRequest++
	request, path := m.removeChangesRequest, selected.cwd
	return func() tea.Msg {
		panes, err := worktreePanes(path)
		if err != nil {
			return removeChangesMsg{request: request, err: err}
		}
		subagents, err := worktreeSubagents(path)
		if err != nil {
			return removeChangesMsg{request: request, err: fmt.Errorf("could not check for subagents: %w", err)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), worktreeActionTimeout)
		defer cancel()
		changes, err := readWorktreeChanges(ctx, path)
		return removeChangesMsg{request: request, changes: changes, panes: panes, subagents: subagents, err: err}
	}
}

// removeMode maps a confirmation key to a removal, if the key applies: Enter
// for a clean worktree, s or F once changes are found or cannot be read, and
// none while a tmux pane is open in the worktree or a subagent works in it.
func (m dashboardModel) removeMode(key string) (removeMode, bool) {
	switch {
	case m.removeChanges == nil || len(m.removePanes) > 0 || len(m.removeSubagents) > 0:
		return 0, false
	case m.removeChangesErr == nil && !m.removeChanges.dirty():
		return removeClean, key == "enter"
	case key == "s":
		return removeStash, true
	case key == "F":
		return removeDiscard, true
	}
	return 0, false
}

func (m *dashboardModel) resizeInputs() {
	width := max(1, m.width-18)
	for index := range m.filterInputs {
		m.filterInputs[index].Width = width
	}
	m.themePickerInput.Width = width
	m.actionTextInput.Width = width
}

func newDashboardForLaunch(cwd, launchSessionID string) dashboardModel {
	model := newDashboard(cwd)
	model.gitCache = loadGitStatusCache()
	model.prCache = loadPRStatusCache()
	model.agentGit = maps.Clone(model.gitCache)
	for path, cached := range model.prCache {
		detail := model.agentGit[path]
		detail.kind, detail.target, detail.cwd = "worktree", path, path
		if cached.branch == "" && detail.branch != "" {
			cached.branch = detail.branch
			model.prCache[path] = cached
		}
		if detail.branch != "" && detail.branch == cached.branch {
			copyPRStatus(&detail, cached)
		}
		model.agentGit[path] = detail
	}
	config, configErr := loadConfig()
	if configErr != nil {
		model.err = configErr
	} else {
		model.scope, model.scheme, model.previewEnabled = config.defaultScope, config.theme, config.preview
	}
	glyphMode = config.glyphs
	model.applyView(loadSettings())
	// The last run's worktrees show at once; the first listing replaces them.
	model.worktrees = loadWorktreeListCache(cwd, model.worktreeScopeAll)
	model.applyCachedDetails()
	for _, worktree := range model.worktrees {
		model.cachedRoots = append(model.cachedRoots, worktree.repo)
	}
	slices.Sort(model.cachedRoots)
	model.cachedRoots = slices.Compact(model.cachedRoots)
	model.listedRoots = model.worktreeRoots()
	applyColorScheme(model.scheme)
	model.launchSessionID = launchSessionID
	model.extensionMissing = !piExtensionInstalled()
	return model
}

func (m dashboardModel) Init() tea.Cmd {
	// History loads once at start so its tab shows a count; after that it
	// refreshes only while its tab is open.
	return tea.Batch(refreshAgents(), m.refreshWorktrees(), refreshSessions(m.sessionGeneration), refreshThreads(m.threadGeneration), nextTick(), nextClockAfter(clockInterval), tea.EnableReportFocus)
}

func nextTick() tea.Cmd {
	return tea.Tick(refreshInterval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

type visibilityMsg struct{ hidden bool }

// checkVisibility asks tmux whether the dashboard's window is the active one
// in an attached session. Errors count as visible, so refreshes never stop by
// mistake.
func checkVisibility() tea.Cmd {
	pane := os.Getenv("TMUX_PANE")
	if !validTmuxPaneID(pane) {
		return nil
	}
	return func() tea.Msg {
		output, err := tmuxOutput("display-message", "-p", "-t", pane, "#{window_active} #{session_attached}")
		active, attached, ok := strings.Cut(strings.TrimSpace(output), " ")
		return visibilityMsg{hidden: err == nil && ok && (active != "1" || attached == "0")}
	}
}

func (m dashboardModel) active() bool { return m.focused && !m.hidden }

// nextClock ticks fast only while the last frame drew a spinner. Otherwise the
// screen only shows second-resolution clocks, and fast ticks just redraw it.
func nextClock(focused bool, frame time.Duration) tea.Cmd {
	return nextClockAfter(clockDelay(focused, frame))
}

func clockDelay(focused bool, frame time.Duration) time.Duration {
	if spinnerDrawn.Swap(false) && focused && !reducedMotion() {
		return frame
	}
	return time.Second
}

// nextClockAfter ticks on wall-clock multiples of interval, unlike tea.Tick,
// which drifts; each tick is then exactly one animation frame later.
func nextClockAfter(interval time.Duration) tea.Cmd {
	return tea.Every(interval, func(t time.Time) tea.Msg { return clockMsg(t) })
}

// frameInterval is how long one animation frame lasts in the current view.
func (m dashboardModel) frameInterval() time.Duration {
	if m.tab == tabTree && !m.help && !m.diff {
		return treeClockInterval
	}
	return clockInterval
}

func nextPreviewTick(request uint64) tea.Cmd {
	return tea.Tick(previewRefreshPeriod, func(time.Time) tea.Msg { return previewTickMsg(request) })
}

func refreshAgents() tea.Cmd {
	return func() tea.Msg {
		agents, err := listLiveAgents()
		if err != nil {
			return dashboardDataMsg(dashboardData{err: err})
		}
		return dashboardDataMsg(dashboardData{agents: agents, subagents: listSubagents()})
	}
}

func refreshAgentGit(agents []item) tea.Cmd {
	return func() tea.Msg { return agentGitMsg(agentGitDetails(agents, false)) }
}

func refreshAgentPR(agents []item) tea.Cmd {
	return func() tea.Msg { return agentPRMsg(agentGitDetails(agents, true)) }
}

func refreshSessions(generation uint64) tea.Cmd {
	return func() tea.Msg {
		sessions, err := listSessions(false)
		var status remoteStatus
		if sessions != nil {
			var remote []item
			remote, status = remoteSessions(sessions)
			sessions = append(sessions, remote...)
		}
		return sessionDataMsg{generation: generation, sessions: sessions, err: err, remote: status}
	}
}

// refreshThreads lists every Pi session and marks the ones a live agent has open.
func refreshThreads(generation uint64) tea.Cmd {
	return func() tea.Msg {
		threads, indexing, err := listThreads()
		if err == nil {
			if agents, agentErr := listLiveAgents(); agentErr == nil {
				attachLiveThreads(threads, agents)
			}
		}
		return threadDataMsg{generation: generation, threads: threads, indexing: indexing, err: err, syncedErr: syncedThreadsError()}
	}
}

func refreshWorktreeList(cwd string, others []string, generation uint64) tea.Cmd {
	return func() tea.Msg {
		items, err := listRepositoryWorktrees(cwd, others)
		return worktreeDataMsg{stage: worktreeListStage, generation: generation, worktrees: items, err: err}
	}
}

func (m dashboardModel) refreshPaused() bool { return m.actionMenu || m.action != actionNone }

func (m *dashboardModel) resumeRefreshes() tea.Cmd {
	commands := m.queueRefreshes()
	if selected, ok := m.selected(); ok && !m.diff {
		commands = append(commands, m.requestPreview(selected))
	}
	return tea.Batch(commands...)
}

func (m *dashboardModel) queueRefreshes() []tea.Cmd {
	commands := []tea.Cmd{}
	if !m.agentsInFlight {
		m.agentsInFlight = true
		commands = append(commands, refreshAgents())
	}
	// Sessions shows no worktree data; switching tabs refreshes it right away.
	if !m.worktreesInFlight && !m.searchFirst() {
		m.worktreesInFlight = true
		m.worktreeGeneration++
		commands = append(commands, m.refreshWorktrees())
	}
	if !m.sessionsInFlight {
		m.sessionsInFlight = true
		m.sessionGeneration++
		commands = append(commands, refreshSessions(m.sessionGeneration))
	}
	// Threads are listed only while a tab that shows them is open. Tree needs
	// them only for context sizes and past-session counts, so it rescans the
	// session files every 30 seconds rather than every cycle.
	treeDue := m.tab == tabTree && (m.threadsIndexing || m.now.Sub(m.lastRefresh[tabThreads]) >= treeThreadsPeriod)
	if (m.tab == tabThreads || treeDue) && !m.threadsInFlight {
		m.threadsInFlight = true
		m.threadGeneration++
		commands = append(commands, refreshThreads(m.threadGeneration))
	}
	return commands
}

// refreshWorktreeGit streams one message per row while some rows have no
// cached Git data, so cells fill in as they load. Once every row is cached it
// sends a single message, which redraws the screen once instead of per row.
func refreshWorktreeGit(items []item, generation uint64, stream bool) tea.Cmd {
	if len(items) == 0 {
		return nil
	}
	if !stream {
		return func() tea.Msg {
			return worktreeDataMsg{stage: worktreeGitStage, generation: generation, worktrees: worktreeGitDetails(items)}
		}
	}
	limit := make(chan struct{}, min(4, len(items)))
	baseBranch := defaultBranchLookup(items[0].cwd)
	commands := make([]tea.Cmd, 0, len(items))
	for _, worktree := range items {
		commands = append(commands, func() tea.Msg {
			limit <- struct{}{}
			defer func() { <-limit }()
			return worktreeDataMsg{stage: worktreeGitStage, generation: generation, worktrees: []item{loadGitDetails(worktree, baseBranch(worktree))}}
		})
	}
	return tea.Batch(commands...)
}

func refreshWorktreePR(cwd string, items []item, generation uint64) tea.Cmd {
	return func() tea.Msg {
		return worktreeDataMsg{stage: worktreePRStage, generation: generation, worktrees: worktreePRDetails(cwd, items)}
	}
}

func refreshWorktreeMux(items []item, generation uint64) tea.Cmd {
	return func() tea.Msg {
		items = append([]item(nil), items...)
		for index := range items {
			items[index].current = false
		}
		err := attachTmuxWorktrees(items)
		return worktreeDataMsg{stage: worktreeMuxStage, generation: generation, worktrees: items, err: err}
	}
}

func loadAgentPreview(item item, request uint64) tea.Cmd {
	return func() tea.Msg {
		preview := previewData{request: request, target: item.target, kind: item.kind, updated: item.updated, title: "Preview: " + worktreeName(item.cwd), followBottom: true}
		if location := paneLocation(item); location != "" {
			preview.lines = append(preview.lines, "Pane "+location)
		}
		if item.prCheck == checkFailure {
			preview.lines = append(preview.lines, failedChecksPreview(item.prFailedChecks))
		}
		output, err := tmuxOutput(
			"display-message", "-p", "-t", item.pane, "#{cursor_y}\t#{pane_height}",
			";", "capture-pane", "-p", "-e", "-S", "-200", "-t", item.pane,
		)
		if err != nil {
			preview.lines = append(preview.lines, "(pane not available)")
			return previewMsg(preview)
		}
		lines := paneHistoryLines(output)
		if len(lines) == 0 {
			preview.lines = append(preview.lines, "(empty output)")
			return previewMsg(preview)
		}
		for _, line := range lines {
			preview.lines = append(preview.lines, sanitizePaneLine(strings.TrimSuffix(line, "\r")))
		}
		if len(preview.lines) == 0 {
			preview.lines = []string{"(empty output)"}
		}
		return previewMsg(preview)
	}
}

func worktreePreview(item item, request uint64) previewData {
	state := "-"
	if item.locked || item.prunable {
		state = ""
	}
	if item.locked {
		state += dashboardIcon("󰌾", "LOCK") + " "
	}
	if item.prunable {
		state += dashboardIcon("󰆴", "PRUNE")
	}
	lines := []string{
		mutedStyle.Render("Branch  ") + textStyle.Render(safeText(item.branch)),
		mutedStyle.Render("Path    ") + textStyle.Render(safeText(compactHome(item.cwd))),
		mutedStyle.Render("Diff    ") + gitStatusView(item),
	}
	if len(item.agents) > 1 {
		now := time.Now()
		lines = append(lines, mutedStyle.Render("Agents  ")+textStyle.Render(strconv.Itoa(len(item.agents))))
		for _, agent := range item.agents {
			lines = append(lines, "  "+statusView(agent, now)+" "+textStyle.Render(truncate(safeText(agent.title), 24))+mutedStyle.Render(" · "+paneLocator(agent)))
		}
	} else {
		lines = append(lines, mutedStyle.Render("Agent   ")+agentSummary(item, time.Now()))
	}
	if len(item.agents) == 0 && len(item.subagents) > 0 {
		names := make([]string, len(item.subagents))
		for index, child := range item.subagents {
			names[index] = safeText(child.agent)
			if !child.started.IsZero() {
				names[index] += " · " + relativeAge(child.started)
			}
		}
		lines = append(lines, mutedStyle.Render("Subagents  ")+textStyle.Render(strings.Join(names, ", ")))
	}
	lines = append(lines,
		mutedStyle.Render("Mux     ")+muxView(item),
		mutedStyle.Render("State   ")+textStyle.Render(state),
		failedChecksPreviewStyled(item.prFailedChecks),
	)
	return previewData{
		request:      request,
		target:       item.target,
		kind:         item.kind,
		updated:      item.updated,
		title:        worktreeName(item.cwd),
		lines:        lines,
		rightTitle:   "Git Log",
		metadataRows: len(lines),
	}
}

func failedChecksPreview(names []string) string {
	if len(names) == 0 {
		return ""
	}
	limit := min(3, len(names))
	value := strings.Join(names[:limit], ", ")
	if len(names) > limit {
		value += fmt.Sprintf(" +%d", len(names)-limit)
	}
	return "Failed checks: " + safeText(value)
}

func failedChecksPreviewStyled(names []string) string {
	line := failedChecksPreview(names)
	if line == "" {
		return ""
	}
	return dangerStyle.Render("Failed checks: ") + textStyle.Render(strings.TrimPrefix(line, "Failed checks: "))
}

func sessionPreview(item item, request uint64) previewData {
	lines := []string{"Inactive (Enter creates it)"}
	switch {
	case item.muxSessionID != "":
		lines = []string{"Loading pane…"}
	case item.sessionSource == "remote":
		lines = []string{"Not cloned. Enter clones " + safeText(item.title), "into " + safeText(compactHome(item.cwd)) + "."}
	}
	return previewData{
		request: request, target: item.target, kind: item.kind,
		title: "Active pane: " + item.title, lines: lines,
	}
}

func loadSessionPreview(item item, request uint64) tea.Cmd {
	return func() tea.Msg {
		preview := sessionPreview(item, request)
		if item.muxSessionID == "" || item.pane == "" {
			return previewMsg(preview)
		}
		preview.lines, preview.followBottom = nil, true
		output, err := tmuxOutput("capture-pane", "-p", "-e", "-t", item.pane)
		if err != nil {
			preview.lines = []string{"(pane not available)"}
			return previewMsg(preview)
		}
		for _, line := range strings.Split(strings.TrimSuffix(output, "\n"), "\n") {
			preview.lines = append(preview.lines, sanitizePaneLine(strings.TrimSuffix(line, "\r")))
		}
		if len(preview.lines) == 0 {
			preview.lines = []string{"(empty output)"}
		}
		return previewMsg(preview)
	}
}

func loadWorktreeStatus(item item, request uint64) tea.Cmd {
	return func() tea.Msg {
		status, err := gitOutput(item.cwd, "status", "--short")
		return worktreeStatusMsg{request: request, target: item.target, status: status, err: err}
	}
}

func loadWorktreeLog(item item, request uint64) tea.Cmd {
	return func() tea.Msg {
		log, err := gitOutput(item.cwd, "log", "--pretty=format:%h%x09%ar%x09%s", "-20")
		return worktreeLogMsg{request: request, target: item.target, log: log, err: err}
	}
}

// loadDiff reads the uncommitted changes of a worktree. With base set it reads
// every change since the branch left the default branch instead, so work an
// agent already committed shows up too.
func loadDiff(item item, request uint64, base bool) tea.Cmd {
	return func() tea.Msg {
		if _, err := gitOutput(item.cwd, "rev-parse", "--is-inside-work-tree"); err != nil {
			return diffMsg{request: request, target: item.target, title: "WIP", lines: []string{gitErrorLine(err)}}
		}
		baseBranch, revision := "", ""
		if base {
			fail := func(line string) tea.Msg {
				return diffMsg{request: request, target: item.target, title: "Branch", lines: []string{line}}
			}
			if baseBranch = localDefaultBranch(item.cwd); baseBranch == "" {
				return fail("No local default branch to compare with.")
			}
			mergeBase, err := gitOutput(item.cwd, "merge-base", "refs/heads/"+baseBranch, "HEAD")
			if err != nil {
				return fail(gitErrorLine(err))
			}
			revision = strings.TrimSpace(mergeBase)
		}
		// The reads are independent, so run them at once; in a large repo this
		// halves the time before the diff opens.
		var unstaged, staged, untracked, status, branch string
		var unstagedTruncated, stagedTruncated bool
		var unstagedErr, stagedErr, untrackedErr, statusErr, branchErr error
		var added, removed int
		var group sync.WaitGroup
		// Fixed prefixes: review comments read file names after a/ and b/,
		// whatever diff.mnemonicPrefix or diff.noprefix say.
		diff := []string{"diff", "--no-ext-diff", "--no-color", "--src-prefix=a/", "--dst-prefix=b/"}
		reads := []func(){
			func() {
				unstaged, unstagedTruncated, unstagedErr = gitOutputLimited(item.cwd, maxDiffOutput, diff...)
			},
			func() {
				staged, stagedTruncated, stagedErr = gitOutputLimited(item.cwd, maxDiffOutput, append(diff, "--cached")...)
			},
			func() { status, statusErr = gitOutput(item.cwd, "status", "--porcelain") },
			func() { added, removed = diffStats(item.cwd) },
		}
		if base {
			// One diff from the merge base to the working tree covers committed,
			// staged, and unstaged changes.
			reads = []func(){
				func() {
					unstaged, unstagedTruncated, unstagedErr = gitOutputLimited(item.cwd, maxDiffOutput, append(diff, revision)...)
				},
				func() { status, statusErr = gitOutput(item.cwd, "diff", "--name-status", revision) },
				func() { added, removed = diffStatsRange(item.cwd, revision) },
			}
		}
		reads = append(reads,
			func() { untracked, untrackedErr = gitOutput(item.cwd, "ls-files", "--others", "--exclude-standard") },
			func() { branch, branchErr = gitOutput(item.cwd, "branch", "--show-current") },
		)
		for _, read := range reads {
			group.Add(1)
			go func() { defer group.Done(); read() }()
		}
		group.Wait()
		var lines []string
		if strings.TrimSpace(unstaged) != "" {
			lines = append(lines, strings.Split(strings.TrimRight(unstaged, "\n"), "\n")...)
		}
		if strings.TrimSpace(staged) != "" {
			if len(lines) > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, strings.Split(strings.TrimRight(staged, "\n"), "\n")...)
		}
		if unstagedTruncated || stagedTruncated {
			lines = append(lines, "", "… diff truncated")
		}
		for _, err := range []error{unstagedErr, stagedErr} {
			if err != nil {
				lines = append(lines, gitErrorLine(err))
			}
		}
		if untrackedErr != nil {
			lines = append(lines, gitErrorLine(untrackedErr))
		} else if strings.TrimSpace(untracked) != "" {
			if len(lines) > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, "Untracked files:")
			for _, name := range strings.Split(strings.TrimSpace(untracked), "\n") {
				lines = append(lines, "? "+safeLine(name))
			}
		}
		if len(lines) == 0 {
			lines = []string{"Working tree is clean."}
			if base {
				lines = []string{"No changes since " + safeLine(baseBranch) + "."}
			}
		}
		var files []string
		switch {
		case statusErr != nil:
			files = append(files, gitErrorLine(statusErr))
		case base:
			// name-status lines are "M\tpath"; untracked files are not in a diff.
			for _, line := range strings.Split(strings.TrimSpace(status), "\n") {
				if code, name, ok := strings.Cut(line, "\t"); ok {
					files = append(files, safeLine(fmt.Sprintf("%-2s %s", code, strings.ReplaceAll(name, "\t", " -> "))))
				}
			}
			if untrackedErr == nil && strings.TrimSpace(untracked) != "" {
				for _, name := range strings.Split(strings.TrimSpace(untracked), "\n") {
					files = append(files, safeLine("?? "+name))
				}
			}
		default:
			// Keep leading spaces: an unstaged change starts with one, and
			// trimming it would shift the first file's name into the status.
			for _, line := range strings.Split(strings.TrimRight(status, "\n"), "\n") {
				if len(line) >= 4 {
					files = append(files, safeLine(line[:2]+" "+line[3:]))
				}
			}
		}
		title := "WIP: " + strings.TrimSpace(branch)
		if branchErr != nil || strings.TrimSpace(branch) == "" {
			title = "WIP"
		}
		if base {
			title = "Branch: " + cmp.Or(strings.TrimSpace(branch), "detached") + " vs " + baseBranch
		}
		if added > 0 {
			title += fmt.Sprintf(" +%d", added)
		}
		if removed > 0 {
			title += fmt.Sprintf(" -%d", removed)
		}
		return diffMsg{request: request, target: item.target, title: title, lines: lines, files: files}
	}
}

// diffFileOffset returns the line where the next or previous file starts in a
// diff, or offset when there is none in that direction.
func diffFileOffset(lines []string, offset int, next bool) int {
	if next {
		for index := offset + 1; index < len(lines); index++ {
			if strings.HasPrefix(lines[index], "diff --git ") {
				return index
			}
		}
		return offset
	}
	for index := min(offset, len(lines)) - 1; index >= 0; index-- {
		if strings.HasPrefix(lines[index], "diff --git ") {
			return index
		}
	}
	return offset
}

func (m *dashboardModel) requestPreview(item item) tea.Cmd {
	if !m.focused || m.refreshPaused() {
		return nil
	}
	if !m.previewShown() {
		m.preview, m.loading = previewData{}, false
		return nil
	}
	m.previewRequest++
	request := m.previewRequest
	changed := m.preview.target != item.target
	if changed {
		m.previewOffset, m.rightOffset, m.xOffset, m.panelFocus = 0, 0, 0, panelLeft
	}
	if item.kind == "session" {
		m.loading = changed
		details := m.gitItem(item)
		item.prCheck, item.prFailedChecks = details.prCheck, details.prFailedChecks
		return loadAgentPreview(item, request)
	}
	if item.kind == "thread" || item.kind == treeGroupKind {
		// The view builds the lines from the row, so there is nothing to load.
		m.preview, m.loading = previewData{request: request, target: item.target, kind: item.kind, title: "History"}, false
		return nil
	}
	if item.kind == "tmux-session" {
		if changed || m.preview.target == "" {
			m.preview = sessionPreview(item, request)
		}
		m.loading = false
		return loadSessionPreview(item, request)
	}

	m.setWorktreeMetadata(item, request, changed)
	return tea.Batch(loadWorktreeStatus(item, request), loadWorktreeLog(item, request))
}

func (m *dashboardModel) setWorktreeMetadata(item item, request uint64, changed bool) {
	preview := worktreePreview(item, request)
	if !changed {
		if m.preview.kind == "worktree" && len(m.preview.lines) > m.preview.metadataRows {
			preview.lines = append(preview.lines, m.preview.lines[m.preview.metadataRows:]...)
		}
		preview.rightLines = m.preview.rightLines
	}
	m.preview, m.loading = preview, false
}

// refreshWorktreePreview reloads the selected worktree's preview only when it
// is new or its Git data changed. Other refresh stages only touch the metadata
// rows, which needs no Git commands.
func (m *dashboardModel) refreshWorktreePreview(item item, gitChanged bool) tea.Cmd {
	if gitChanged || m.preview.target != item.target || m.preview.kind != "worktree" {
		return m.requestPreview(item)
	}
	if m.focused && !m.refreshPaused() && m.previewShown() {
		m.setWorktreeMetadata(item, m.preview.request, false)
	}
	return nil
}

func (m dashboardModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		wasShown := m.previewShown()
		wasPreviewAtBottom := m.previewOffset == m.previewBottomOffset(m.shownLines())
		m.width, m.height = msg.Width, msg.Height
		m.resizeInputs()
		if wasPreviewAtBottom {
			m.previewOffset = m.previewBottomOffset(m.shownLines())
		}
		if !m.hasRightPanel() {
			m.panelFocus = panelLeft
		}
		if !wasShown && m.previewShown() && !m.diff {
			if selected, ok := m.selected(); ok {
				cmd := m.requestPreview(selected)
				return m, cmd
			}
		}
		return m, nil
	case tea.FocusMsg:
		m.focused = true
		if m.refreshPaused() {
			return m, nil
		}
		cmd := m.resumeRefreshes()
		return m, cmd
	case tea.BlurMsg:
		m.focused = false
		return m, nil
	case visibilityMsg:
		wasHidden := m.hidden
		m.hidden = msg.hidden
		if wasHidden && m.active() && !m.refreshPaused() {
			cmd := m.resumeRefreshes()
			return m, cmd
		}
		return m, nil
	case tickMsg:
		commands := []tea.Cmd{nextTick(), checkVisibility()}
		if m.active() && !m.refreshPaused() {
			commands = append(commands, m.queueRefreshes()...)
		}
		return m, tea.Batch(commands...)
	case clockMsg:
		// A clone keeps the clock running so its elapsed time moves.
		if m.refreshPaused() && m.action != actionCloning {
			return m, nextClockAfter(time.Second)
		}
		m.now = time.Time(msg)
		if !m.noticeUntil.IsZero() && !m.now.Before(m.noticeUntil) {
			m.notice, m.noticeUntil = "", time.Time{}
		}
		return m, nextClock(m.active(), m.frameInterval())
	case previewTickMsg:
		if !m.active() || m.refreshPaused() || uint64(msg) != m.previewRequest || m.diff {
			return m, nil
		}
		// The list can fill the screen; skip the capture but keep ticking for when rows free up.
		if m.previewHeight() <= 0 {
			return m, nextPreviewTick(uint64(msg))
		}
		if selected, ok := m.selected(); ok && (selected.kind == "session" || (selected.kind == "tmux-session" && selected.muxSessionID != "")) {
			cmd := m.requestPreview(selected)
			return m, cmd
		}
		return m, nil
	case sessionDataMsg:
		if msg.generation != m.sessionGeneration {
			return m, nil
		}
		if m.refreshPaused() {
			m.sessionsInFlight = false
			return m, nil
		}
		m.sessionsInFlight, m.sessionsLoaded, m.sessionsErr, m.remote = false, true, msg.err, msg.remote
		if msg.err == nil {
			m.lastRefresh[tabSessions] = m.now
		}
		// A discovery error still delivers configured and live rows; other errors keep the last good list.
		if msg.err != nil && msg.sessions == nil {
			return m, nil
		}
		before, hadBefore := m.selected()
		target, index, restoring := m.selectedTarget(), m.index, m.restoreSessionSelection
		if m.restoreSessionSelection {
			target = m.sessionSelectionAfterRemove
			m.restoreSessionSelection, m.sessionSelectionAfterRemove = false, ""
		}
		m.sessions = msg.sessions
		relist := m.relistWorktrees()
		m.restoreSelection(target)
		if selected, ok := m.selected(); hadBefore && target != "" && (!ok || selected.target != target) {
			m.index = min(index, max(0, len(m.rows())-1))
		}
		// A search whose cursor is still on the best match stays on it when new
		// results, such as remote repositories, land above the old first row.
		if m.query != "" && index == 0 && !restoring {
			m.index = 0
		}
		after, hasAfter := m.selected()
		if hasAfter && after.kind == "tmux-session" && !m.diff && !m.refreshPaused() {
			if !hadBefore || before.target != after.target || before.kind != after.kind || m.preview.target != after.target || m.preview.kind != after.kind {
				cmd := m.requestPreview(after)
				return m, tea.Batch(cmd, relist)
			}
		} else if !m.diff && !hasAfter {
			m.preview, m.loading = previewData{}, false
		}
		return m, relist
	case threadDataMsg:
		if msg.generation != m.threadGeneration {
			return m, nil
		}
		m.threadsInFlight = false
		if m.refreshPaused() {
			return m, nil
		}
		m.threadsLoaded, m.threadsErr, m.threadsIndexing, m.syncedErr = true, msg.err, msg.indexing, msg.syncedErr
		if msg.err != nil {
			return m, nil
		}
		m.lastRefresh[tabThreads] = m.now
		if m.tab == tabTree {
			target := m.selectedTarget()
			m.threads = msg.threads
			m.restoreSelection(target)
			return m, nil
		}
		if m.tab != tabThreads {
			m.threads = msg.threads
			return m, nil
		}
		target, index := m.selectedTarget(), m.index
		m.threads = msg.threads
		m.restoreSelection(target)
		// A search whose cursor is on the best match stays on it as results change.
		if m.query != "" && index == 0 {
			m.index = 0
		}
		if selected, ok := m.selected(); ok && !m.diff {
			cmd := m.requestPreview(selected)
			return m, cmd
		}
		m.preview, m.loading = previewData{}, false
		return m, nil
	case dashboardDataMsg:
		if m.refreshPaused() {
			m.agentsInFlight = false
			return m, nil
		}
		firstLoad := !m.agentsLoaded
		m.agentsInFlight, m.agentsLoaded, m.agentErr = false, true, msg.err
		if msg.err == nil {
			m.agentsRefreshed = m.now
		}
		if msg.err != nil {
			return m, nil
		}
		target := m.selectedTarget()
		// An untouched cursor stays on the first row; it does not follow a cached worktree down.
		if firstLoad && m.index == 0 {
			target = ""
		}
		m.allAgents, m.subagents = msg.agents, msg.subagents
		m.applyAgentScope()
		attachAgentsToWorktrees(m.worktrees, m.allAgents)
		attachSubagents(m.worktrees, m.subagents)
		m.restoreSelection(target)
		activePaths := make(map[string]bool, len(m.allAgents))
		for _, agent := range m.allAgents {
			activePaths[agent.cwd] = true
		}
		for path := range m.agentGit {
			if !activePaths[path] {
				delete(m.agentGit, path)
			}
		}
		commands := []tea.Cmd{m.relistWorktrees()}
		// Only the Tree tab shows Git details for agents outside the worktree list.
		// Git and pull requests load apart, so a slow gh never holds back Git.
		if m.tab == tabTree && m.active() && !m.refreshPaused() && len(m.allAgents) > 0 && !m.agentGitInFlight && time.Since(m.agentGitRefreshed) >= gitRefreshPeriod {
			m.agentGitInFlight = true
			m.agentGitRefreshed = time.Now()
			commands = append(commands, refreshAgentGit(m.allAgents))
			if !m.agentPRInFlight {
				m.agentPRInFlight = true
				commands = append(commands, refreshAgentPR(m.allAgents))
			}
		}
		if selected, ok := m.selected(); ok && selected.kind == "session" && !m.diff && !m.refreshPaused() {
			if m.preview.target != selected.target || !m.preview.updated.Equal(selected.updated) {
				commands = append(commands, m.requestPreview(selected))
			}
		} else if ok && selected.kind == "worktree" && !m.diff {
			commands = append(commands, m.refreshWorktreePreview(selected, false))
		} else if !m.diff && !ok {
			m.preview, m.loading = previewData{}, false
		}
		return m, tea.Batch(commands...)
	case agentGitMsg:
		m.agentGitInFlight = false
		return m.applyAgentGit(msg, false)
	case agentPRMsg:
		m.agentPRInFlight = false
		return m.applyAgentGit(agentGitMsg(msg), true)
	case worktreeDataMsg:
		if msg.generation != m.worktreeGeneration {
			return m, nil
		}
		if m.refreshPaused() {
			m.worktreesInFlight, m.worktreePending = false, 0
			return m, nil
		}
		if msg.stage == worktreeListStage {
			// A launch folder outside Git has no worktrees, which is no error.
			m.launchOutsideGit = errors.Is(msg.err, errOutsideGit)
			if m.launchOutsideGit {
				msg.err = nil
			}
			m.worktreesLoaded, m.worktreeErr = true, msg.err
			if msg.err == nil {
				m.worktreesRefreshed = m.now
			}
			if msg.err != nil {
				m.worktreesInFlight = false
				return m, nil
			}
			target := m.selectedTarget()
			m.worktrees = mergeWorktreeData(m.worktrees, msg.worktrees, msg.stage)
			m.applyCachedDetails()
			// Tree rows depend on which worktree hosts each agent.
			attachAgentsToWorktrees(m.worktrees, m.allAgents)
			attachSubagents(m.worktrees, m.subagents)
			m.restoreSelection(target)
			if !m.active() || m.refreshPaused() {
				m.worktreesInFlight = false
				return m, nil
			}
			m.worktreePending = 2
			detailed := m.worktreesNeedingDetails(msg.worktrees)
			listsAll := m.tab == tabTree
			if listsAll && time.Since(m.worktreeFullRefreshed) < worktreeFullRefreshPeriod {
				// Between full refreshes, only rows likely to change refresh every
				// cycle: the selected row, rows with an agent, and rows never loaded.
				selected := m.selectedTarget()
				hosting := map[string]bool{}
				for _, worktree := range m.worktrees {
					hosting[worktree.target] = len(worktree.agents) > 0
				}
				detailed = slices.DeleteFunc(slices.Clone(detailed), func(worktree item) bool {
					_, cached := m.gitCache[worktree.cwd]
					return cached && worktree.target != selected && !hosting[worktree.target]
				})
			} else if listsAll && time.Since(m.worktreeGitRefreshed) >= gitRefreshPeriod {
				m.worktreeFullRefreshed = time.Now()
			}
			commands := []tea.Cmd{
				refreshWorktreePR(m.cwd, detailed, msg.generation),
				refreshWorktreeMux(msg.worktrees, msg.generation),
			}
			if len(detailed) > 0 && time.Since(m.worktreeGitRefreshed) >= gitRefreshPeriod {
				m.worktreeGitRefreshed = time.Now()
				stream := slices.ContainsFunc(detailed, func(worktree item) bool { _, ok := m.gitCache[worktree.cwd]; return !ok })
				if stream {
					m.worktreePending += len(detailed)
				} else {
					m.worktreePending++
				}
				commands = append(commands, refreshWorktreeGit(detailed, msg.generation, stream))
			}
			if selected, ok := m.selected(); ok && selected.kind == "worktree" && !m.diff {
				commands = append(commands, m.refreshWorktreePreview(selected, false))
			}
			return m, tea.Batch(commands...)
		}

		before, hadBefore := m.selected()
		target := m.selectedTarget()
		if msg.err != nil {
			m.worktreeErr = msg.err
		} else {
			m.worktrees = mergeWorktreeData(m.worktrees, msg.worktrees, msg.stage)
			if msg.stage == worktreeGitStage {
				if m.gitCache == nil {
					m.gitCache = map[string]item{}
				}
				for _, detail := range msg.worktrees {
					if detail.gitLoaded {
						m.gitCache[detail.cwd] = detail
					}
				}
			}
			if msg.stage == worktreePRStage {
				if m.prCache == nil {
					m.prCache = map[string]item{}
				}
				for _, detail := range msg.worktrees {
					if !detail.prLoaded {
						continue
					}
					if detail.prNumber == 0 {
						delete(m.prCache, detail.cwd)
					} else {
						m.prCache[detail.cwd] = detail
					}
				}
			}
		}
		m.restoreSelection(target)
		m.worktreePending = max(0, m.worktreePending-1)
		if m.worktreePending == 0 {
			m.worktreesInFlight = false
		}
		after, hasAfter := m.selected()
		changed := !hadBefore || before.target != after.target || before.kind != after.kind
		selectedGitUpdated := hasAfter && msg.stage == worktreeGitStage && slices.ContainsFunc(msg.worktrees, func(item item) bool { return item.target == after.target })
		selectedPRUpdated := hasAfter && msg.stage == worktreePRStage && slices.ContainsFunc(msg.worktrees, func(item item) bool { return item.target == after.target })
		refreshPreview := selectedGitUpdated || selectedPRUpdated || (msg.stage == worktreeMuxStage && changed)
		if msg.err == nil && !m.diff && !m.refreshPaused() && hasAfter && after.kind == "worktree" && refreshPreview {
			cmd := m.refreshWorktreePreview(after, selectedGitUpdated)
			return m, cmd
		}
		return m, nil
	case previewMsg:
		if m.refreshPaused() {
			return m, nil
		}
		if !m.diff && msg.request == m.previewRequest {
			if selected, ok := m.selected(); ok && (msg.kind == "" || selected.kind == msg.kind) && selected.target == msg.target {
				reset := m.preview.target != msg.target
				wasAtBottom := m.previewOffset == m.previewBottomOffset(m.shownLines())
				m.preview = previewData(msg)
				if reset {
					m.previewOffset, m.rightOffset, m.xOffset = 0, 0, 0
				}
				if msg.followBottom && (reset || wasAtBottom) {
					m.previewOffset = m.previewBottomOffset(m.shownLines())
				} else {
					m.previewOffset = m.clampPreviewOffset(m.previewOffset, m.shownLines())
				}
				m.loading = false
				if selected.kind == "session" || (selected.kind == "tmux-session" && selected.muxSessionID != "") {
					return m, nextPreviewTick(msg.request)
				}
				return m, nil
			}
		}
		return m, nil
	case worktreeStatusMsg:
		if m.refreshPaused() {
			return m, nil
		}
		if !m.diff && msg.request == m.previewRequest && m.preview.target == msg.target && m.preview.kind == "worktree" {
			if selected, ok := m.selected(); ok && selected.kind == "worktree" && selected.target == msg.target {
				m.preview.lines = m.preview.lines[:min(m.preview.metadataRows, len(m.preview.lines))]
				if msg.err != nil {
					m.preview.lines = append(m.preview.lines, gitErrorLine(msg.err))
				} else if strings.TrimSpace(msg.status) == "" {
					m.preview.lines = append(m.preview.lines, mutedStyle.Render("clean"))
				} else {
					for _, line := range strings.Split(strings.TrimSpace(msg.status), "\n") {
						m.preview.lines = append(m.preview.lines, safeLine(line))
					}
				}
			}
		}
		return m, nil
	case worktreeLogMsg:
		if m.refreshPaused() {
			return m, nil
		}
		if !m.diff && msg.request == m.previewRequest && m.preview.target == msg.target && m.preview.kind == "worktree" {
			if selected, ok := m.selected(); ok && selected.kind == "worktree" && selected.target == msg.target {
				switch {
				case msg.err != nil:
					m.preview.rightLines = []string{gitErrorLine(msg.err)}
				case strings.TrimSpace(msg.log) == "":
					m.preview.rightLines = []string{"(no commits)"}
				default:
					m.preview.rightLines = strings.Split(strings.TrimSpace(msg.log), "\n")
				}
				m.rightOffset = m.clampPreviewOffset(m.rightOffset, m.preview.rightLines)
			}
		}
		return m, nil
	case diffMsg:
		if m.diff && msg.request == m.diffRequest {
			if selected, ok := m.selected(); ok && selected.target == msg.target {
				m.preview = previewData{target: msg.target, kind: selected.kind, title: msg.title, lines: msg.lines, rightTitle: fmt.Sprintf("Files (%d)", len(msg.files)), rightLines: msg.files}
				m.diffOff, m.rightOffset, m.xOffset, m.panelFocus, m.loading = 0, 0, 0, panelLeft, false
			}
		}
		return m, nil
	case mergedChecksMsg:
		if msg.request == m.mergedRequest && m.action == actionRemoveMerged {
			m.mergedSkips = msg.skips
		}
		return m, nil
	case removeChangesMsg:
		if msg.request == m.removeChangesRequest && m.action == actionRemoveWorktree {
			m.removeChanges, m.removeChangesErr, m.removePanes, m.removeSubagents = &msg.changes, msg.err, msg.panes, msg.subagents
		}
		return m, nil
	case branchRefsMsg:
		if msg.request == m.branchRefsRequest && m.action == actionAddWorktree {
			m.branchRefsErr = msg.err
			if msg.err == nil {
				m.branchRefs = &msg.refs
			}
		}
		return m, nil
	case cloneDoneMsg:
		if m.cloneQuit {
			return m, tea.Quit
		}
		if msg.request != m.cloneRequest || m.action != actionCloning {
			return m, nil
		}
		m.now = time.Now()
		if m.cloneStopping {
			m.action, m.cloneStopping = actionNone, false
			name := map[bool]string{true: "Restore", false: "Clone"}[m.actionTarget.kind == "thread"]
			m.setNotice(name + " cancelled")
			if msg.err == nil {
				m.setNotice(name + " finished before it could stop")
			}
			cmd := m.resumeRefreshes()
			return m, cmd
		}
		if msg.err != nil {
			m.action, m.err = actionNone, msg.err
			cmd := m.resumeRefreshes()
			return m, cmd
		}
		m.action = actionRunning
		return m, tea.Exec(dashboardJumpCommand{selected: msg.session, fork: msg.fork}, func(err error) tea.Msg {
			return worktreeActionMsg{quit: true, err: err}
		})
	case agentNameMsg:
		if msg.request != m.agentNameRequest || m.action != actionAgentNaming {
			return m, nil
		}
		if msg.err != nil {
			m.action, m.err, m.agentPrompt = actionNone, msg.err, ""
			cmd := m.resumeRefreshes()
			return m, cmd
		}
		m.action, m.agentNameFallback = actionAgentBranch, msg.warning != nil
		m.actionTextInput.SetValue(msg.branch)
		m.actionTextInput.CursorEnd()
		return m, m.actionTextInput.Focus()
	case worktreeActionMsg:
		// A background result, such as opening a PR, must not end a prompt or an
		// action the user started while it ran.
		if !msg.background {
			m.action, m.actionTarget = actionNone, item{}
		}
		m.err = msg.err
		if msg.err == nil && msg.quit {
			return m, tea.Quit
		}
		if msg.action == actionAddWorktree {
			if msg.err == nil && msg.notice != "" {
				m.setNotice(msg.notice)
			}
			m.worktreesInFlight = true
			m.worktreeGeneration++
			cmd := tea.Batch(m.refreshWorktrees(), m.resumeRefreshes())
			return m, cmd
		}
		if msg.action == actionRemoveSession {
			m.restoreSessionSelection = msg.err == nil
			if msg.err != nil {
				m.sessionSelectionAfterRemove = ""
			}
		}
		if msg.err == nil && msg.notice != "" {
			m.setNotice(msg.notice)
		}
		if msg.action == actionReviewComment && msg.err == nil {
			m.reviewComments = nil
		}
		if msg.action == actionMarkAgentSeen || msg.action == actionQuickPrompt || msg.action == actionCopy || msg.action == actionReviewComment {
			cmd := m.resumeRefreshes()
			return m, cmd
		}
		if msg.action == actionFetch {
			m.fetching = false
			// Upstream counts changed, so the next refresh reads Git again.
			m.worktreeGitRefreshed, m.worktreeFullRefreshed, m.agentGitRefreshed = time.Time{}, time.Time{}, time.Time{}
			if m.refreshPaused() {
				return m, nil
			}
			return m, tea.Batch(m.queueRefreshes()...)
		}
		// A bulk removal that failed partway still removed worktrees.
		if (msg.err == nil && (msg.action == actionRemoveWorktree || msg.action == actionCleanupWorktree)) || msg.action == actionRebaseWorktree || msg.action == actionMergeWorktree || msg.action == actionRemoveMerged {
			m.worktreesInFlight = true
			m.worktreeGeneration++
			return m, m.refreshWorktrees()
		}
		if msg.err == nil && msg.action == actionRemoveSession {
			m.sessionsInFlight = true
			m.sessionGeneration++
			return m, refreshSessions(m.sessionGeneration)
		}
		if msg.err == nil && msg.action == actionRemoveAgent {
			m.agentsInFlight = true
			return m, refreshAgents()
		}
		return m, nil
	case tea.MouseMsg:
		m.hidden = false // input means the dashboard is on screen
		return m.handleMouse(msg)
	case tea.KeyMsg:
		m.hidden = false
		return m.handleKey(msg)
	}
	if m.themePicker {
		previous := m.themePickerInput.Value()
		var command tea.Cmd
		m.themePickerInput, command = m.themePickerInput.Update(msg)
		if m.themePickerInput.Value() != previous {
			m.selectTheme(0)
		}
		return m, command
	}
	if m.filter {
		previous := m.filterInputs[m.tab].Value()
		var command tea.Cmd
		m.filterInputs[m.tab], command = m.filterInputs[m.tab].Update(msg)
		m.query, m.queries[m.tab] = m.filterInputs[m.tab].Value(), m.filterInputs[m.tab].Value()
		if m.query == previous {
			return m, command
		}
		m.clearActionError()
		m.index = 0
		if selected, ok := m.selected(); ok {
			cmd := tea.Batch(command, m.requestPreview(selected))
			return m, cmd
		}
		m.preview, m.loading = previewData{}, false
		return m, command
	}
	if m.action == actionAddWorktree || m.action == actionAgentPrompt || m.action == actionAgentBranch || m.action == actionQuickPrompt || m.action == actionReviewComment || m.action == actionPalette {
		var command tea.Cmd
		m.actionTextInput, command = m.actionTextInput.Update(msg)
		return m, command
	}
	return m, nil
}

func (m dashboardModel) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.width < 40 || m.height < 10 || msg.X < 0 || msg.X >= m.width {
		return m, nil
	}
	if m.help {
		if msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown {
			delta := 3
			if msg.Button == tea.MouseButtonWheelUp {
				delta = -delta
			}
			m.helpOffset = m.clampHelpOffset(m.helpOffset + delta)
		}
		return m, nil
	}
	// A click runs a menu entry like its key. Confirmations stay keyboard-only,
	// so a stray click cannot remove anything.
	if m.actionMenu && !m.diff && msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress {
		if index, ok := m.actionMenuEntryAt(msg.X, msg.Y); ok {
			m.actionMenuIndex = index
			return m.handleActionMenuKey(tea.KeyMsg{Type: tea.KeyEnter})
		}
		return m, nil
	}
	if m.themePicker || m.actionMenu || m.action != actionNone {
		return m, nil
	}
	if msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown {
		delta := 3
		if msg.Button == tea.MouseButtonWheelUp {
			delta = -delta
		}
		if m.diff {
			m.focusPanelAt(msg.X)
			m.scrollFocusedPanel(delta)
		} else if m.previewShown() && m.wideLayout() && msg.X >= m.wideTableWidth() {
			m.focusPanelAt(msg.X)
			m.scrollFocusedPanel(delta)
		} else if m.previewShown() && msg.Y >= 1+m.tableHeight() {
			m.focusPanelAt(msg.X)
			m.scrollFocusedPanel(delta)
		} else if msg.Y < 1+m.tableHeight() {
			m.move(delta)
			if selected, ok := m.selected(); ok {
				cmd := m.requestPreview(selected)
				return m, cmd
			}
		}
		return m, nil
	}
	if msg.Button != tea.MouseButtonLeft || msg.Action != tea.MouseActionPress {
		return m, nil
	}
	if m.diff {
		m.focusPanelAt(msg.X)
		return m, nil
	}
	if m.previewShown() && m.wideLayout() && msg.X >= m.wideTableWidth() {
		m.focusPanelAt(msg.X)
		return m, nil
	}
	if msg.Y >= 1+m.tableHeight() {
		if m.previewShown() {
			m.focusPanelAt(msg.X)
		}
		return m, nil
	}
	if msg.Y == 0 {
		for tab, hitbox := range m.tabHitboxes() {
			if msg.X >= hitbox[0] && msg.X < hitbox[1] {
				return m.switchTab(tab)
			}
		}
		return m, nil
	}
	row := msg.Y - 1
	if row < 0 || row >= m.tableHeight() {
		return m, nil
	}
	rows := m.rows()
	index := m.visibleRowStart() + row
	if m.tab == tabTree {
		index = m.treeRowAt(msg.X, row)
	}
	if index < 0 || index >= len(rows) {
		return m, nil
	}
	selected := rows[index]
	doubleClick := selected.target == m.lastClickTarget && time.Since(m.lastClickAt) < 400*time.Millisecond
	m.index, m.lastClickTarget, m.lastClickAt = index, selected.target, time.Now()
	if doubleClick {
		return m.executeAction(menuOpen)
	}
	cmd := m.requestPreview(selected)
	return m, cmd
}

func (m dashboardModel) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		// Wait for a clone to stop, so it can remove its partial directory.
		if m.action == actionCloning {
			m.cloneCancel()
			m.cloneQuit = true
			return m, nil
		}
		return m, tea.Quit
	}
	if m.width < 40 || m.height < 10 {
		if key == "q" || key == "esc" {
			return m, tea.Quit
		}
		return m, nil
	}
	if m.help {
		switch key {
		case "q":
			return m, tea.Quit
		case "?", "esc":
			m.help, m.helpOffset = false, 0
		case "k", "up":
			m.helpOffset = m.clampHelpOffset(m.helpOffset - 1)
		case "j", "down":
			m.helpOffset = m.clampHelpOffset(m.helpOffset + 1)
		case "ctrl+u":
			m.helpOffset = m.clampHelpOffset(m.helpOffset - m.helpHeight()/2)
		case "ctrl+d":
			m.helpOffset = m.clampHelpOffset(m.helpOffset + m.helpHeight()/2)
		case "pgup":
			m.helpOffset = m.clampHelpOffset(m.helpOffset - m.helpHeight())
		case "pgdown":
			m.helpOffset = m.clampHelpOffset(m.helpOffset + m.helpHeight())
		case "g", "home":
			m.helpOffset = 0
		case "G", "end":
			m.helpOffset = m.clampHelpOffset(len(m.helpLines()))
		}
		return m, nil
	}
	if m.themePicker {
		return m.handleThemePickerKey(msg)
	}
	if m.actionMenu {
		return m.handleActionMenuKey(msg)
	}
	if m.action != actionNone {
		return m.handleActionKey(msg)
	}
	if key == "?" && !m.filter {
		m.clearActionError()
		m.help, m.helpOffset = true, 0
		return m, nil
	}
	// The diff view draws over the menu and its prompts, so Space waits for the list.
	if key == " " && !m.filter && !m.diff {
		cmd := m.openActionMenu()
		return m, cmd
	}
	if m.livePreviewPaused() && (key == "G" || key == "end") {
		m.clearActionError()
		m.previewOffset = m.previewBottomOffset(m.shownLines())
		m.previewFocused = true
		return m, nil
	}
	if m.tab == tabSessions && key == "ctrl+r" {
		return m.executeAction(menuRemove)
	}
	if m.tab == tabThreads {
		switch key {
		case "ctrl+o":
			return m.executeAction(menuForkThread)
		case "ctrl+f", "ctrl+a", "ctrl+g":
			m.clearActionError()
			target := m.selectedTarget()
			switch key {
			case "ctrl+f":
				m.threadFilter = (m.threadFilter + 1) % threadFilterCount
				m.setNotice("History: " + m.threadFilter.label())
			case "ctrl+a":
				m.threadProject = !m.threadProject
				m.setNotice("History: " + m.threadScopeLabel())
			default:
				m.threadSortRecent = !m.threadSortRecent
				m.setNotice("History: " + map[bool]string{true: "Newest first", false: "Best match first"}[m.threadSortRecent])
			}
			m.restoreSelection(target)
			if selected, ok := m.selected(); ok {
				cmd := m.requestPreview(selected)
				return m, cmd
			}
			m.preview, m.loading = previewData{}, false
			return m, nil
		}
	}
	if m.tab == tabSessions && key == "ctrl+g" {
		m.clearActionError()
		target := m.selectedTarget()
		m.sessionSortRecent = !m.sessionSortRecent
		m.persistView()
		m.setNotice("Sessions: " + map[bool]string{true: "Recent", false: "Grouped"}[m.sessionSortRecent])
		m.restoreSelection(target)
		return m, nil
	}
	if m.searchFirst() && (key == "ctrl+j" || key == "ctrl+k" || key == "ctrl+n" || key == "ctrl+p") {
		delta := 1
		if key == "ctrl+k" || key == "ctrl+p" {
			delta = -1
		}
		m.move(delta)
		if selected, ok := m.selected(); ok {
			cmd := m.requestPreview(selected)
			return m, cmd
		}
		return m, nil
	}
	if m.searchFirst() && (key == "pgup" || key == "pgdown") {
		delta := m.previewVisibleHeight()
		if key == "pgup" {
			delta = -delta
		}
		m.previewFocused = true
		m.scrollFocusedPanel(delta)
		return m, nil
	}
	if m.searchFirst() && (key == "home" || key == "end") {
		if key == "home" {
			m.index = 0
		} else {
			m.index = max(0, len(m.rows())-1)
		}
		if selected, ok := m.selected(); ok {
			cmd := m.requestPreview(selected)
			return m, cmd
		}
		return m, nil
	}
	// Ctrl+t works on every tab, even while searching; Sessions has no free letters.
	if key == "ctrl+t" && !m.diff {
		m.clearActionError()
		cmd := m.togglePreview()
		return m, cmd
	}
	if m.filter {
		switch key {
		case "shift+tab":
			return m.switchTab(stepTab(m.tab, -1))
		case "tab":
			return m.switchTab(stepTab(m.tab, 1))
		case "enter":
			if m.searchFirst() {
				return m.executeAction(menuOpen)
			}
			m.filter = false
			m.filterInputs[m.tab].Blur()
		case "up", "down":
			if m.searchFirst() {
				delta := 1
				if key == "up" {
					delta = -1
				}
				m.move(delta)
				if selected, ok := m.selected(); ok {
					cmd := m.requestPreview(selected)
					return m, cmd
				}
				return m, nil
			}
			var command tea.Cmd
			m.filterInputs[m.tab], command = m.filterInputs[m.tab].Update(msg)
			return m, command
		case "esc":
			// The first Esc dismisses an action error, as outside the search.
			if m.err != nil {
				m.err = nil
				return m, nil
			}
			m.filter, m.query, m.index = false, "", 0
			m.filterInputs[m.tab].SetValue("")
			m.filterInputs[m.tab].Blur()
		default:
			previous := m.filterInputs[m.tab].Value()
			var command tea.Cmd
			m.filterInputs[m.tab], command = m.filterInputs[m.tab].Update(msg)
			m.query, m.index = m.filterInputs[m.tab].Value(), 0
			m.queries[m.tab] = m.query
			if m.query != previous {
				m.clearActionError()
			}
			if selected, ok := m.selected(); ok {
				cmd := tea.Batch(command, m.requestPreview(selected))
				return m, cmd
			}
			m.preview, m.loading = previewData{}, false
			return m, command
		}
		m.queries[m.tab] = m.query
		if selected, ok := m.selected(); ok {
			cmd := m.requestPreview(selected)
			return m, cmd
		}
		m.preview, m.loading = previewData{}, false
		return m, nil
	}
	if key == "shift+left" || key == "shift+right" {
		if m.hasRightPanel() {
			m.previewFocused = true
			m.panelFocus = panelLeft
			if key == "shift+right" {
				m.panelFocus = panelRight
			}
		}
		return m, nil
	}
	if m.diff && m.reviewPick {
		return m.handleReviewPickKey(key)
	}
	if m.diff {
		switch key {
		case "esc", "q":
			m.diff, m.preview, m.panelFocus = false, previewData{}, panelLeft
			if selected, ok := m.selected(); ok {
				cmd := m.requestPreview(selected)
				return m, cmd
			}
		case "k", "up":
			m.scrollFocusedPanel(-1)
		case "j", "down":
			m.scrollFocusedPanel(1)
		case "ctrl+u":
			m.scrollFocusedPanel(-m.diffVisibleHeight() / 2)
		case "ctrl+d":
			m.scrollFocusedPanel(m.diffVisibleHeight() / 2)
		case "pgup":
			m.scrollFocusedPanel(-m.diffVisibleHeight())
		case "pgdown":
			m.scrollFocusedPanel(m.diffVisibleHeight())
		case "g", "home":
			m.diffOff, m.rightOffset = 0, 0
		case "G", "end":
			if m.panelFocus == panelRight && m.hasRightPanel() {
				m.rightOffset = m.clampDiffOffset(len(m.preview.rightLines), m.preview.rightLines)
			} else {
				m.diffOff = m.clampDiffOffset(len(m.preview.lines), m.preview.lines)
			}
		case "h", "left":
			m.xOffset = max(0, m.xOffset-4)
		case "l", "right":
			m.xOffset = m.clampX(m.xOffset + 4)
		case "b":
			if selected, ok := m.selected(); ok {
				m.diffBase, m.loading, m.panelFocus = !m.diffBase, true, panelLeft
				m.diffRequest++
				return m, loadDiff(selected, m.diffRequest, m.diffBase)
			}
		case "]", "[":
			m.panelFocus = panelLeft
			m.diffOff = m.clampDiffOffset(diffFileOffset(m.preview.lines, m.diffOff, key == "]"), m.preview.lines)
		case "c":
			m.beginReviewPick()
		case "C":
			return m.sendReview()
		}
		return m, nil
	}

	if m.tab == tabTree {
		if model, cmd, handled := m.handleTreeKey(key); handled {
			return model, cmd
		}
	}
	for _, entry := range m.actionMenuEntries() {
		if entry.key == key && !entry.menuOnly {
			return m.executeAction(entry.action)
		}
	}
	// Say why a Git key does nothing on a row outside Git.
	if selected, ok := m.selected(); ok && m.tab == tabTree && (key == "d" || key == "a" || key == "c") {
		if selected.kind == treeGroupKind && foldHasAgent(selected) {
			selected = selected.agents[0]
		}
		if selected.kind == "session" && m.gitItem(selected).outsideGit {
			m.err = fmt.Errorf("%s is not in a Git repository", compactHome(selected.cwd))
			return m, nil
		}
	}

	if m.searchFirst() && msg.Type == tea.KeyRunes && len(msg.Runes) > 0 {
		m.clearActionError()
		m.filter = true
		m.filterInputs[m.tab].SetValue(m.query)
		m.filterInputs[m.tab].CursorEnd()
		m.filterInputs[m.tab].Focus()
		var command tea.Cmd
		m.filterInputs[m.tab], command = m.filterInputs[m.tab].Update(msg)
		m.query, m.index = m.filterInputs[m.tab].Value(), 0
		m.queries[m.tab] = m.query
		if selected, ok := m.selected(); ok {
			cmd := tea.Batch(command, m.requestPreview(selected))
			return m, cmd
		}
		m.preview, m.loading = previewData{}, false
		return m, command
	}
	if key == "+" || key == "=" || key == "-" || key == "_" {
		if !m.previewShown() {
			return m, nil
		}
		delta := previewSizeStep
		if key == "-" || key == "_" {
			delta = -delta
		}
		m.resizePreview(delta)
		return m, nil
	}
	if !m.searchFirst() && len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		for index, row := range m.rows() {
			if m.jumpNumber(row, index) == int(key[0]-'0') {
				m.index = index
				return m.executeAction(menuOpen)
			}
		}
	}

	switch key {
	case "q":
		return m, tea.Quit
	case "esc":
		if m.err != nil {
			m.err = nil
			return m, nil
		}
		if m.query != "" {
			m.query, m.queries[m.tab], m.index = "", "", 0
			m.filterInputs[m.tab].SetValue("")
			if selected, ok := m.selected(); ok {
				cmd := m.requestPreview(selected)
				return m, cmd
			}
			return m, nil
		}
		return m, tea.Quit
	case "tab":
		m.clearActionError()
		return m.switchTab(stepTab(m.tab, 1))
	case "shift+tab":
		m.clearActionError()
		return m.switchTab(stepTab(m.tab, -1))
	case "ctrl+f":
		if m.tab == tabSessions {
			m.clearActionError()
			cmd := m.cycleSessionFilter()
			return m, cmd
		}
	case "/":
		m.clearActionError()
		m.filter = true
		m.filterInputs[m.tab].SetValue(m.query)
		cmd := m.filterInputs[m.tab].Focus()
		return m, cmd
	case "enter":
		return m.executeAction(menuOpen)
	case "j", "down":
		m.move(1)
	case "k", "up":
		m.move(-1)
	case "g", "home":
		if !m.searchFirst() {
			m.index = 0
		}
	case "G", "end":
		if !m.searchFirst() {
			m.index = max(0, len(m.rows())-1)
		}
	case "ctrl+u":
		m.scrollFocusedPanel(-m.previewVisibleHeight() / 2)
	case "ctrl+d":
		m.scrollFocusedPanel(m.previewVisibleHeight() / 2)
	case "pgup":
		m.scrollFocusedPanel(-m.previewVisibleHeight())
	case "pgdown":
		m.scrollFocusedPanel(m.previewVisibleHeight())
	case "h", "left":
		m.xOffset = max(0, m.xOffset-4)
	case "l", "right":
		m.xOffset = m.clampX(m.xOffset + 4)
	default:
		return m, nil
	}
	if key == "j" || key == "down" || key == "k" || key == "up" || (!m.searchFirst() && (key == "g" || key == "G" || key == "home" || key == "end")) {
		if selected, ok := m.selected(); ok {
			cmd := m.requestPreview(selected)
			return m, cmd
		}
	}
	return m, nil
}

func (m dashboardModel) handleThemePickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		cmd := m.closeThemePicker(false)
		return m, cmd
	case "enter":
		if len(m.themeOptions()) == 0 {
			return m, nil
		}
		cmd := m.closeThemePicker(true)
		return m, cmd
	case "j", "down":
		m.selectTheme(m.themePickerIndex + 1)
	case "k", "up":
		m.selectTheme(m.themePickerIndex - 1)
	default:
		previous := m.themePickerInput.Value()
		var command tea.Cmd
		m.themePickerInput, command = m.themePickerInput.Update(msg)
		if m.themePickerInput.Value() != previous {
			m.selectTheme(0)
		}
		return m, command
	}
	return m, nil
}

func (m dashboardModel) handleActionMenuKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	entries := m.actionMenuEntries()
	if key != "enter" {
		for index, entry := range entries {
			if key == entry.key {
				m.actionMenuIndex, key = index, "enter"
				break
			}
		}
	}
	switch key {
	case "esc":
		m.actionMenu = false
		cmd := m.resumeRefreshes()
		return m, cmd
	case "j", "down":
		if len(entries) > 0 {
			m.actionMenuIndex = (m.actionMenuIndex + 1) % len(entries)
		}
		return m, nil
	case "k", "up":
		if len(entries) > 0 {
			m.actionMenuIndex = (m.actionMenuIndex - 1 + len(entries)) % len(entries)
		}
		return m, nil
	case "enter":
		if len(entries) == 0 {
			return m, nil
		}
		entry := entries[m.actionMenuIndex%len(entries)]
		m.actionMenu = false
		return m.executeAction(entry.action)
	default:
		return m, nil
	}
}

func (m dashboardModel) handleActionKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.action == actionPalette {
		return m.handlePaletteKey(msg)
	}
	switch m.action {
	case actionAgentNaming:
		if key == "esc" {
			return m.cancelAgentInput()
		}
		return m, nil
	case actionCloning:
		// A clone or restore ends with cloneDoneMsg once it has stopped.
		if key == "esc" && !m.cloneStopping {
			m.cloneCancel()
			m.cloneStopping = true
		}
		return m, nil
	case actionQuickPrompt, actionCopy, actionReviewComment:
		return m.handleAgentActionKey(msg)
	case actionAgentPrompt, actionAgentBranch:
		switch key {
		case "esc":
			return m.cancelAgentInput()
		case "enter":
			value := strings.TrimSpace(m.actionTextInput.Value())
			if value == "" {
				return m, nil
			}
			m.actionTextInput.Blur()
			cwd := m.actionDir
			if m.action == actionAgentPrompt {
				m.action, m.agentPrompt = actionAgentNaming, value
				m.agentNameRequest++
				request := m.agentNameRequest
				return m, func() tea.Msg {
					branch, warning, err := nameAgentBranch(cwd, value)
					return agentNameMsg{request: request, branch: branch, warning: warning, err: err}
				}
			}
			prompt := m.agentPrompt
			m.action, m.err = actionRunning, nil
			return m, func() tea.Msg {
				launch, err := startAgent(cwd, value, prompt)
				if err == nil {
					err = openAgentWindow(launch)
				}
				// actionAddWorktree refreshes the list on failure, since the worktree may exist.
				return worktreeActionMsg{action: actionAddWorktree, notice: "Started agent in " + launch.session + ":" + launch.branch, quit: true, err: err}
			}
		default:
			var command tea.Cmd
			m.actionTextInput, command = m.actionTextInput.Update(msg)
			return m, command
		}
	case actionAddWorktree:
		switch key {
		case "esc":
			m.action = actionNone
			m.actionTextInput.SetValue("")
			m.actionTextInput.Blur()
			cmd := m.resumeRefreshes()
			return m, cmd
		case "enter":
			value := strings.TrimSpace(m.actionTextInput.Value())
			if value == "" {
				return m, nil
			}
			action := m.action
			m.action, m.err = actionRunning, nil
			m.actionTextInput.Blur()
			cwd := m.actionDir
			return m, func() tea.Msg {
				added, plan, err := addWorktree(cwd, value, true)
				if err == nil {
					err = openAddedWorktree(cwd, added, plan)
				}
				return worktreeActionMsg{action: action, notice: plan.notice(value), quit: true, err: err}
			}
		default:
			var command tea.Cmd
			m.actionTextInput, command = m.actionTextInput.Update(msg)
			return m, command
		}
	}
	if m.confirming() {
		if key == "esc" {
			if m.action == actionRemoveSession {
				m.sessionSelectionAfterRemove = ""
			}
			m.action, m.actionTarget = actionNone, item{}
			cmd := m.resumeRefreshes()
			return m, cmd
		}
		if m.action == actionCloneRepository {
			if key != "enter" {
				return m, nil
			}
			return m.startClone()
		}
		// r re-checks changes, panes, and subagents, as the blocked prompt suggests.
		if m.action == actionRemoveWorktree && key == "r" {
			cmd := m.beginRemove(m.actionTarget)
			return m, cmd
		}
		if m.action == actionRemoveMerged {
			ready := m.mergedReady()
			if len(ready) == 0 || (key != "enter" && key != "D") {
				return m, nil
			}
			deleteBranches := key == "D"
			m.action, m.err = actionRunning, nil
			return m, func() tea.Msg { return removeMergedWorktrees(ready, deleteBranches) }
		}
		mode, ok := m.removeMode(key)
		if m.action != actionRemoveWorktree {
			ok = key == "enter"
		}
		if !ok {
			return m, nil
		}
		action, target := m.action, m.actionTarget
		repo := cmp.Or(target.repo, m.cwd)
		m.action, m.err = actionRunning, nil
		return m, func() tea.Msg {
			if action == actionRemoveSession {
				return worktreeActionMsg{action: action, notice: "Removed session " + target.title, err: removeTmuxSession(target)}
			}
			if action == actionRemoveAgent {
				return worktreeActionMsg{action: action, notice: "Removed agent in pane " + target.pane, err: removeAgent(target)}
			}
			if action == actionCleanupWorktree {
				return worktreeActionMsg{action: action, notice: "Cleaned up stale worktree record", err: cleanupPrunableWorktree(repo, target)}
			}
			if action == actionRebaseWorktree || action == actionMergeWorktree {
				operation, notice := "rebase", "Rebased "+target.branch
				if action == actionMergeWorktree {
					operation, notice = "merge", "Merged "+target.branch
				}
				return worktreeActionMsg{action: action, notice: notice, err: updateWorktree(target.cwd, target.branch, operation)}
			}
			notice := "Removed worktree " + m.displayWorktree(target)
			switch mode {
			case removeStash:
				notice += "; any changes are in git stash list"
			case removeDiscard:
				notice += " and discarded its changes"
			}
			err := removeWorktree(repo, target.cwd, mode)
			if dirty := (dirtyWorktreeError{}); errors.As(err, &dirty) {
				err = fmt.Errorf("%w; press r again to stash or discard them", err)
			}
			return worktreeActionMsg{action: action, notice: notice, err: err}
		}
	}
	return m, nil
}

// confirming reports whether a destructive action is waiting for Enter.
func (m dashboardModel) confirming() bool {
	switch m.action {
	case actionRemoveWorktree, actionRemoveSession, actionRemoveAgent, actionCleanupWorktree, actionRebaseWorktree, actionMergeWorktree, actionRemoveMerged, actionCloneRepository:
		return true
	default:
		return false
	}
}

// worktreesNeedingDetails limits Git and PR refreshes, the costliest work, to Tree.
func (m dashboardModel) worktreesNeedingDetails(worktrees []item) []item {
	if m.tab == tabTree {
		return worktrees
	}
	return nil
}

func (m dashboardModel) switchTab(tab int) (tea.Model, tea.Cmd) {
	if tab == m.tab || tab < 0 || tab >= tabCount {
		return m, nil
	}
	// Other tabs refresh fewer worktrees, so the new tab refreshes right away.
	var refresh tea.Cmd
	if tab != tabSessions && tab != tabThreads && !m.worktreesInFlight && !m.refreshPaused() {
		m.worktreeGitRefreshed, m.worktreeFullRefreshed = time.Time{}, time.Time{}
		m.worktreesInFlight = true
		m.worktreeGeneration++
		refresh = m.refreshWorktrees()
	}
	if (tab == tabThreads || tab == tabTree) && !m.threadsInFlight && !m.refreshPaused() {
		m.threadsInFlight = true
		m.threadGeneration++
		refresh = tea.Batch(refresh, refreshThreads(m.threadGeneration))
	}
	m.queries[m.tab], m.tabTargets[m.tab] = m.query, m.selectedTarget()
	m.filterInputs[m.tab].Blur()
	m.filter = false
	m.tab, m.index, m.previewOffset, m.rightOffset, m.xOffset, m.panelFocus, m.previewFocused = tab, 0, 0, 0, 0, panelLeft, false
	m.query = m.queries[m.tab]
	m.filterInputs[m.tab].SetValue(m.query)
	m.restoreSelection(m.tabTargets[m.tab])
	m.preview = previewData{}
	if selected, ok := m.selected(); ok {
		cmd := tea.Batch(refresh, m.requestPreview(selected))
		return m, cmd
	}
	m.loading = false
	return m, refresh
}

func clampLineOffset(offset int, lines []string, visible int) int {
	return max(0, min(offset, max(0, len(lines)-max(1, visible))))
}

func (m dashboardModel) previewVisibleHeight() int { return max(1, m.previewHeight()-2) } // title and meta lines
func (m dashboardModel) diffVisibleHeight() int    { return max(1, m.height-3) }
func (m dashboardModel) clampPreviewOffset(offset int, lines []string) int {
	return clampLineOffset(offset, lines, m.previewVisibleHeight())
}
func (m dashboardModel) previewBottomOffset(lines []string) int {
	return clampLineOffset(len(lines), lines, m.previewVisibleHeight())
}

func (m dashboardModel) livePreviewPaused() bool {
	if !m.preview.followBottom || m.preview.target == "" || m.previewOffset == m.previewBottomOffset(m.shownLines()) {
		return false
	}
	selected, ok := m.selected()
	return ok && (selected.kind == "session" || (selected.kind == "tmux-session" && selected.muxSessionID != ""))
}

func (m dashboardModel) previewFollowLabel() string {
	if !m.livePreviewPaused() {
		return ""
	}
	return fmt.Sprintf("PAUSED %d/%d", min(len(m.preview.lines), m.previewOffset+m.previewVisibleHeight()), len(m.preview.lines))
}
func (m dashboardModel) clampDiffOffset(offset int, lines []string) int {
	return clampLineOffset(offset, lines, m.diffVisibleHeight())
}

func (m dashboardModel) previewRenderWidth() int {
	if m.wideLayout() {
		return m.width - m.wideTableWidth()
	}
	return m.width
}

func (m dashboardModel) hasRightPanel() bool {
	if m.diff {
		rightWidth := max(24, m.width/4)
		return rightWidth < m.width-20
	}
	return false
}

func (m *dashboardModel) focusPanelAt(x int) {
	m.previewFocused = true
	m.panelFocus = panelLeft
	if m.hasRightPanel() {
		leftWidth := m.width
		if m.diff {
			leftWidth -= max(24, m.width/4)
		} else {
			if m.wideLayout() {
				x -= m.wideTableWidth()
			}
			leftWidth = min(40, m.previewRenderWidth()/2)
		}
		if x >= leftWidth {
			m.panelFocus = panelRight
		}
	}
}

func (m *dashboardModel) scrollFocusedPanel(delta int) {
	m.previewFocused = true
	if m.panelFocus == panelRight && m.hasRightPanel() {
		if m.diff {
			m.rightOffset = m.clampDiffOffset(m.rightOffset+delta, m.preview.rightLines)
		} else {
			m.rightOffset = m.clampPreviewOffset(m.rightOffset+delta, m.preview.rightLines)
		}
		return
	}
	if m.diff {
		m.diffOff = m.clampDiffOffset(m.diffOff+delta, m.preview.lines)
		return
	}
	m.previewOffset = m.clampPreviewOffset(m.previewOffset+delta, m.shownLines())
}

// shownLines is the selected row's preview as drawn, the bounds for scrolling it.
func (m dashboardModel) shownLines() []string {
	selected, _ := m.selected()
	return shownPreviewLines(selected, m.preview)
}

func (m dashboardModel) helpHeight() int { return max(1, m.height-3) }

func (m dashboardModel) clampHelpOffset(offset int) int {
	return max(0, min(offset, max(0, len(m.helpLines())-m.helpHeight())))
}

type helpRow struct{ keys, text string }

type helpSection struct {
	title string
	tab   int // tabCount for sections that apply everywhere
	rows  []helpRow
}

func helpSections() []helpSection {
	return []helpSection{
		{"Tree tab", tabTree, []helpRow{
			{"Enter", "Jump to the agent, or open the worktree"},
			{"1–9", "Jump to the agent with that number"},
			{"n / N", "Next / previous agent that needs you"},
			{"h/l, ←/→", "Fold / unfold the project; z: every project"},
			{"f, Esc", "Cycle the agent filter / clear it"},
			{"b", "Switch between list and board"},
			{"p", "Peek: a taller preview of the row"},
			{"i, y, u", "Reply, copy, or mark a finished agent seen"},
			{"d, x", "Diff; close the agent or remove the worktree"},
			{"c, a", "New agent from a prompt / add a worktree"},
			{"Space", "Actions: shell, PR, history, sync, rebase"},
			{"v", "View: board, rows, order, header, scope, theme"},
			{":", "Command palette: every action by name"},
		}},
		{"Sessions tab", tabSessions, []helpRow{
			{"type", "Search (every letter except O, P)"},
			{"Enter", "Open the session; clone a remote one first"},
			{"Esc", "Clear the search"},
			{"Ctrl+j/k", "Move down / up (or Ctrl+n/p)"},
			{"Home/End", "First / last session"},
			{"O", "Open the session, or clone a remote one"},
			{"P", "Switch to the previous session"},
			{"Ctrl+r", "Kill the session (asks first)"},
			{"Ctrl+f", "Cycle the source filter"},
			{"Ctrl+g", "Grouped or recent order"},
			{"icons", dashboardIcon("\uebc8 live  \ue615 configured  \uea62 discovered  \uf0ed remote", "L live  C configured  R discovered  + remote")},
		}},
		{"History tab", tabThreads, []helpRow{
			{"type", "Search text; @name lists one project"},
			{"Enter", "Resume a past session, or jump to a live one"},
			{"Ctrl+o", "Fork into a new session"},
			{"Ctrl+f/a/g", "Filter / project scope / search order"},
			{"icons", map[bool]string{true: "F", false: "⑂"}[activeGlyphs() == glyphsASCII] + " fork  " + dashboardIcon("\uf0ed", "+") + " synced by atuin"},
		}},
		{"Everywhere", tabCount, []helpRow{
			{"j/k, ↓/↑", "Move down / up (Tree)"},
			{"g/G, Home/End", "First / last row"},
			{"Tab/Shift+Tab", "Next / previous tab"},
			{"/", "Fuzzy-filter rows (Tree)"},
			{"Enter/Esc", "Confirm / cancel a prompt"},
			{"?", "Toggle this help"},
			{"q, Ctrl+c", "Quit"},
		}},
		{"Preview and diff", tabCount, []helpRow{
			{"Ctrl+t", "Show or hide the preview, and save it"},
			{"+/-", "Grow / shrink the preview"},
			{"PgUp/PgDn", "Page up / down"},
			{"Ctrl+u/d", "Half page up / down"},
			{"G, End", "Resume a paused live preview"},
			{"b, [ / ]", "Diff: branch or WIP; previous / next file"},
			{"c, C", "Diff: comment a line; send the comments"},
		}},
		{"Mouse", tabCount, []helpRow{
			{"click", "Select a row, or run a menu action"},
			{"double-click", "Open a row"},
			{"wheel", "Scroll the list, preview, or help"},
		}},
	}
}

// helpLines puts the current tab first and flows sections into two columns
// when the terminal is wide enough, so most screens fit without scrolling.
func (m dashboardModel) helpLines() []string {
	sections := helpSections()
	current := slices.IndexFunc(sections, func(section helpSection) bool { return section.tab == m.tab })
	sections = slices.Concat(sections[current:current+1], sections[:current], sections[current+1:])
	keyWidth := 0
	for _, section := range sections {
		for _, row := range section.rows {
			keyWidth = max(keyWidth, ansi.StringWidth(row.keys))
		}
	}
	blocks := make([][]string, 0, len(sections))
	columnWidth, total := 0, 0
	for _, section := range sections {
		title := " " + headerStyle.Render(section.title)
		if section.tab == m.tab {
			title += mutedStyle.Render("  · current tab")
		}
		block := []string{title}
		for _, row := range section.rows {
			keys := row.keys + strings.Repeat(" ", keyWidth-ansi.StringWidth(row.keys))
			block = append(block, "   "+keycapStyle.Render(keys)+"  "+textStyle.Render(row.text))
		}
		for _, line := range block {
			columnWidth = max(columnWidth, ansi.StringWidth(line))
		}
		blocks = append(blocks, append(block, ""))
		total += len(block) + 1
	}

	const gap = 3
	if m.width-2 < 2*columnWidth+gap {
		return slices.Concat(blocks...)
	}
	var left, right []string
	for _, block := range blocks {
		if len(left) < total/2 {
			left = append(left, block...)
		} else {
			right = append(right, block...)
		}
	}
	lines := make([]string, max(len(left), len(right)))
	for index := range lines {
		if index < len(left) {
			lines[index] = padANSI(left[index], columnWidth+gap)
		} else {
			lines[index] = strings.Repeat(" ", columnWidth+gap)
		}
		if index < len(right) {
			lines[index] += right[index]
		}
	}
	// The gap after the last section is not content to scroll to.
	if last := len(lines) - 1; last >= 0 && strings.TrimSpace(lines[last]) == "" {
		lines = lines[:last]
	}
	return lines
}

func (m dashboardModel) clampX(offset int) int {
	width := m.previewRenderWidth()
	leftWidth, rightWidth := width, 0
	if m.diff {
		rightWidth = max(24, width/4)
		if rightWidth >= width-20 {
			rightWidth = 0
		}
		leftWidth -= rightWidth
	} else if m.hasRightPanel() {
		leftWidth = min(40, width/2)
		rightWidth = width - leftWidth
	}
	// The side preview spends a third column on its border.
	gutter := 2
	if m.wideLayout() && rightWidth == 0 {
		gutter = 3
	}
	maxOffset := max(0, longestLineWidth(m.preview.lines)-max(1, leftWidth-gutter)+1)
	if rightWidth > 0 {
		maxOffset = max(maxOffset, max(0, longestLineWidth(m.preview.rightLines)-max(1, rightWidth-2)+1))
	}
	return max(0, min(offset, maxOffset))
}

func longestLineWidth(lines []string) int {
	width := 0
	for _, line := range lines {
		width = max(width, ansi.StringWidth(line))
	}
	return width
}

func (m *dashboardModel) move(delta int) {
	rows := m.rows()
	if len(rows) == 0 {
		m.index = 0
		return
	}
	m.index = max(0, min(len(rows)-1, m.index+delta))
	m.previewOffset, m.rightOffset, m.xOffset, m.panelFocus, m.previewFocused = 0, 0, 0, panelLeft, false
}

// rows is the current tab's visible rows. Within one View call they come from
// frameRows: a frame asks for them several times, and Sessions and History
// filter and sort hundreds of rows each time.
func (m dashboardModel) rows() []item {
	if m.frameRows != nil {
		return *m.frameRows
	}
	return m.computeRows()
}

func (m dashboardModel) computeRows() []item {
	var rows []item
	switch m.tab {
	case tabTree:
		return m.treeRows()
	case tabThreads:
		return m.threadRows()
	case tabSessions:
		rows = slices.DeleteFunc(slices.Clone(m.sessions), func(item item) bool {
			// Uncloned repositories appear only while searching.
			if item.sessionSource == "remote" && m.query == "" {
				return true
			}
			switch m.sessionFilter {
			case sessionFilterLive:
				return item.muxSessionID == ""
			case sessionFilterInactive:
				return item.muxSessionID != ""
			case sessionFilterConfigured:
				return item.sessionSource != "config"
			case sessionFilterDiscovered:
				return item.sessionSource != "discovered"
			}
			return false
		})
	}
	if m.query == "" {
		if m.tab == tabSessions && m.sessionSortRecent {
			sort.SliceStable(rows, func(i, j int) bool {
				if !rows[i].lastAttached.Equal(rows[j].lastAttached) {
					return rows[i].lastAttached.After(rows[j].lastAttached)
				}
				left, right := sessionSortRank(rows[i]), sessionSortRank(rows[j])
				return left < right || (left == right && rows[i].title < rows[j].title)
			})
		}
		return rows
	}
	// Every tab matches fuzzily and sorts by score, so a query behaves the same
	// wherever it is typed.
	targets := make([]string, len(rows))
	for index, item := range rows {
		switch m.tab {
		case tabSessions:
			targets[index] = item.title + " " + compactHome(item.cwd) + " " + item.cwd
		default:
			targets[index] = item.title + " " + item.cwd + " " + item.branch + " " + item.sessionTitle
		}
	}
	matches := fuzzy.Find(m.query, targets)
	filtered := make([]item, 0, len(matches))
	for _, match := range matches {
		filtered = append(filtered, rows[match.Index])
	}
	if m.tab == tabSessions {
		// Tiers are worked out once per row, not in every comparison.
		query := strings.ToLower(m.query)
		tiered := make([][]item, 4)
		for _, row := range filtered {
			tier := sessionSearchTier(row, query)
			tiered[tier] = append(tiered[tier], row)
		}
		return slices.Concat(tiered...)
	}
	return filtered
}

// sessionSearchTier keeps a session whose name contains the query above an
// uncloned repository, and an uncloned repository that contains it above a
// loose fuzzy match. Typing a name you have and pressing Enter never clones.
func sessionSearchTier(session item, query string) int {
	tier := 0
	if !strings.Contains(strings.ToLower(session.title), query) {
		tier = 2
	}
	if session.sessionSource == "remote" {
		tier++
	}
	return tier
}

// beginClone shows the progress of a clone or a restore, which cancel stops.
func (m *dashboardModel) beginClone(cancel context.CancelFunc) uint64 {
	m.cloneRequest++
	m.action, m.cloneCancel, m.cloneStopping, m.err = actionCloning, cancel, false, nil
	m.now = time.Now()
	m.cloneStarted = m.now
	return m.cloneRequest
}

// startRestore has atuin write the file of a synced thread, then opens it. The
// dashboard keeps the terminal meanwhile, so Esc can stop it.
func (m dashboardModel) startRestore(thread item, fork bool) (tea.Model, tea.Cmd) {
	ctx, cancel := context.WithCancel(context.Background())
	m.actionTarget = thread
	request := m.beginClone(cancel)
	return m, func() tea.Msg {
		defer cancel()
		restored, err := restoreSyncedThread(ctx, thread)
		return cloneDoneMsg{request: request, session: restored, fork: fork, err: err}
	}
}

// startClone clones the confirmed remote row, then opens its session.
func (m dashboardModel) startClone() (tea.Model, tea.Cmd) {
	target := m.actionTarget
	ctx, cancel := context.WithTimeout(context.Background(), cloneTimeout)
	request := m.beginClone(cancel)
	return m, func() tea.Msg {
		defer cancel()
		ref, err := repositoryFromClonePath(target.cwd)
		if err == nil {
			err = cloneRepository(ctx, ref, target.cwd)
		}
		var session item
		if err == nil {
			session, err = clonedSession(target.cwd)
		}
		return cloneDoneMsg{request: request, session: session, err: err}
	}
}

func (m dashboardModel) selected() (item, bool) {
	rows := m.rows()
	if m.index < 0 || m.index >= len(rows) {
		return item{}, false
	}
	return rows[m.index], true
}

func (m dashboardModel) selectedTarget() string {
	if item, ok := m.selected(); ok {
		return item.target
	}
	return ""
}

// restoreSelection follows the target row; when it is gone, the cursor keeps
// its position so the next key does not act on the first row instead.
func (m *dashboardModel) restoreSelection(target string) {
	rows := m.rows()
	for index, item := range rows {
		// A synced thread that was restored now has its file as target.
		if item.target == target || syncedTarget(item.agentSessionID) == target {
			m.index = index
			return
		}
	}
	m.index = max(0, min(m.index, len(rows)-1))
}

func (m *dashboardModel) applyAgentScope() {
	m.agents = append(m.agents[:0], m.allAgents...)
	if m.scope == scopeSession {
		m.agents = slices.DeleteFunc(m.agents, func(item item) bool {
			return m.launchSessionID == "" || item.muxSessionID != m.launchSessionID
		})
	}
	m.assignAgentSlots()
}

// assignAgentSlots gives each shown agent a jump number and keeps it for as
// long as the agent lives. Rows re-sort when a status changes, so a number tied
// to the row position could open a different agent than the one it was read
// beside. A freed number goes to the next new agent.
func (m *dashboardModel) assignAgentSlots() {
	slots := make(map[string]int, len(m.allAgents))
	var used [10]bool
	for _, agent := range m.allAgents {
		if slot := m.agentSlots[agent.target]; slot > 0 {
			slots[agent.target], used[slot] = slot, true
		}
	}
	for _, agent := range m.agents {
		if slots[agent.target] > 0 {
			continue
		}
		for slot := 1; slot <= 9; slot++ {
			if !used[slot] {
				slots[agent.target], used[slot] = slot, true
				break
			}
		}
	}
	m.agentSlots = slots
}

// jumpNumber returns the digit that opens a row, or 0 for none. Worktree rows
// keep a stable order and number by position, as agent rows do until the first
// agent refresh assigns their numbers.
func (m dashboardModel) jumpNumber(row item, index int) int {
	// On the Tree tab only agents carry a number: other rows move as folds open
	// and close, and the board has no room for one.
	if m.tab == tabTree {
		if row.kind != "session" || m.treeBoard {
			return 0
		}
		return m.agentSlots[row.target]
	}
	if index < 9 {
		return index + 1
	}
	return 0
}

func mergeWorktreeData(current, incoming []item, stage worktreeStage) []item {
	if stage == worktreeListStage {
		existing := make(map[string]item, len(current))
		for _, item := range current {
			existing[item.target] = item
		}
		result := make([]item, 0, len(incoming))
		for _, fresh := range incoming {
			fresh.current = false // The later tmux stage owns the active-client marker.
			if old, ok := existing[fresh.target]; ok {
				branchChanged := old.branch != fresh.branch
				old.kind, old.cwd, old.repo, old.branch, old.title = fresh.kind, fresh.cwd, fresh.repo, fresh.branch, fresh.title
				old.primary, old.locked, old.prunable = fresh.primary, fresh.locked, fresh.prunable
				if branchChanged {
					old.prNumber, old.prState, old.prDraft, old.prCheck, old.prLoaded = 0, "", false, "", false
					old.prFailedChecks, old.prURL = nil, ""
					old.dirty, old.gitLoaded = false, false
					old.baseBranch = ""
					old.committedAdded, old.committedRemoved = 0, 0
					old.added, old.removed, old.untracked = 0, 0, 0
					old.ahead, old.behind = 0, 0
					old.hasConflict, old.isRebasing = false, false
				}
				fresh = old
			}
			result = append(result, fresh)
		}
		return result
	}

	details := make(map[string]item, len(incoming))
	for _, item := range incoming {
		details[item.target] = item
	}
	for index := range current {
		detail, ok := details[current[index].target]
		if !ok || (stage == worktreePRStage && detail.branch != current[index].branch) || (stage != worktreePRStage && detail.branch != "" && detail.branch != current[index].branch) {
			continue
		}
		switch stage {
		case worktreeGitStage:
			current[index].dirty = detail.dirty
			current[index].gitLoaded = detail.gitLoaded
			current[index].baseBranch = detail.baseBranch
			current[index].committedAdded = detail.committedAdded
			current[index].committedRemoved = detail.committedRemoved
			current[index].added = detail.added
			current[index].removed = detail.removed
			current[index].untracked = detail.untracked
			current[index].ahead = detail.ahead
			current[index].behind = detail.behind
			current[index].hasConflict = detail.hasConflict
			current[index].isRebasing = detail.isRebasing
		case worktreePRStage:
			if detail.prLoaded {
				copyPRStatus(&current[index], detail)
			}
		case worktreeMuxStage:
			current[index].current = detail.current
			if current[index].sessionTitle == "" {
				current[index].pane = detail.pane
				current[index].muxSessionID = detail.muxSessionID
				current[index].muxSessionName = detail.muxSessionName
				current[index].muxWindowID = detail.muxWindowID
				current[index].muxWindowName = detail.muxWindowName
			}
		}
	}
	return current
}

// applyAgentGit stores agent Git details. Details without pull requests keep
// the PR already known for the same branch, so the Git-only and the PR lookups
// can land in either order.
// applyAgentGit stores Git details. A PR result (prOnly) carries a Git
// snapshot taken before a slow gh call, so it adds only its PR fields to
// newer Git details, and is dropped when the branch has changed since.
func (m dashboardModel) applyAgentGit(msg agentGitMsg, prOnly bool) (tea.Model, tea.Cmd) {
	if m.refreshPaused() {
		return m, nil
	}
	if m.agentGit == nil {
		m.agentGit = map[string]item{}
	}
	if m.gitCache == nil {
		m.gitCache = map[string]item{}
	}
	if m.prCache == nil {
		m.prCache = map[string]item{}
	}
	activePaths := make(map[string]bool, len(m.allAgents))
	for _, agent := range m.allAgents {
		activePaths[agent.cwd] = true
	}
	selectedAgentUpdated := false
	selected, hasSelected := m.selected()
	for _, detail := range msg {
		if hasSelected && selected.kind == "session" && detail.cwd == selected.cwd {
			selectedAgentUpdated = true
		}
		if !activePaths[detail.cwd] {
			continue
		}
		cached, known := m.agentGit[detail.cwd]
		switch {
		case prOnly && known && cached.branch != detail.branch:
			continue
		case prOnly && known:
			copyPRStatus(&cached, detail)
			detail = cached
		case !detail.prLoaded && cached.branch == detail.branch:
			copyPRStatus(&detail, cached)
		}
		m.agentGit[detail.cwd] = detail
		m.gitCache[detail.cwd] = detail
		if detail.prLoaded {
			if detail.prNumber == 0 {
				delete(m.prCache, detail.cwd)
			} else {
				m.prCache[detail.cwd] = detail
			}
		}
	}
	if selectedAgentUpdated && !m.diff {
		cmd := m.requestPreview(selected)
		return m, cmd
	}
	return m, nil
}

func copyPRStatus(dst *item, src item) {
	dst.prNumber, dst.prState, dst.prDraft, dst.prCheck, dst.prFailedChecks, dst.prURL, dst.prLoaded = src.prNumber, src.prState, src.prDraft, src.prCheck, src.prFailedChecks, src.prURL, src.prLoaded
}

// contentHeight is the rows between the header band and the status bar.
func (m dashboardModel) contentHeight() int { return max(0, m.height-2) }

// previewPinned is the tab's saved preview setting, or its toggle this run.
func (m dashboardModel) previewPinned() bool {
	return (m.previewOverride[m.tab] == 1 || (m.previewOverride[m.tab] != -1 && m.previewEnabled[m.tab])) && (m.width >= 60 || m.previewOverride[m.tab] == 1)
}

// sheetForced reports content that needs the preview area: a prompt, the
// theme picker, or a peek.
func (m dashboardModel) sheetForced() bool {
	return m.themePicker || m.prompting() || (m.peek && m.tab == tabTree)
}

func (m dashboardModel) previewShown() bool { return m.sheetForced() || m.previewPinned() }

// wideLayout puts the preview beside the list from 160 columns.
func (m dashboardModel) wideLayout() bool {
	return !m.diff && !m.help && m.width >= 160 && m.previewShown()
}

// listWidth is the list's share of the width: 55% beside a preview.
func (m dashboardModel) listWidth() int {
	if m.wideLayout() {
		return m.width * 55 / 100
	}
	return m.width
}

func (m dashboardModel) wideTableWidth() int { return m.listWidth() }

// tableHeight is the rows the list gets. On the Tree tab a pinned preview takes
// only rows the list does not use, from treeSpareMinimum up, so it never pushes
// rows away; a prompt, the theme picker, or a peek takes a sheet.
func (m dashboardModel) tableHeight() int {
	content := m.contentHeight()
	switch {
	case m.wideLayout() || !m.previewShown():
		return content
	case m.sheetForced():
		need := content * m.previewSize / 100
		if m.prompting() {
			need = max(need, len(m.promptLines(false))+1)
		}
		return max(2, content-min(content-2, need))
	case m.tab == tabTree:
		if lines := m.treeLines(); !m.treeBoard && len(m.rows()) > 0 && content-lines-1 > treeSpareMinimum {
			return lines + 1
		}
		return content
	}
	return max(2, min(content-3, content*(100-m.previewSize)/100))
}

func (m dashboardModel) previewHeight() int {
	if m.wideLayout() {
		return m.contentHeight()
	}
	return m.contentHeight() - m.tableHeight()
}

func (m *dashboardModel) resizePreview(delta int) {
	m.previewSize = max(minPreviewSize, min(maxPreviewSize, m.previewSize+delta))
	m.err = savePreviewSize(m.previewSize)
	m.previewOffset = m.clampPreviewOffset(m.previewOffset, m.shownLines())
	m.diffOff = m.clampDiffOffset(m.diffOff, m.preview.lines)
	if m.diff {
		m.rightOffset = m.clampDiffOffset(m.rightOffset, m.preview.rightLines)
	} else {
		m.rightOffset = m.clampPreviewOffset(m.rightOffset, m.preview.rightLines)
	}
}

func (m dashboardModel) visibleRowStart() int {
	if m.tab == tabTree {
		return m.treeRowStart()
	}
	visible := max(0, m.tableHeight())
	if visible > 0 && m.index >= visible {
		return m.index - visible + 1
	}
	return 0
}

// searchFirst reports the tabs where typing searches at once, so letters are
// not commands there.
func (m dashboardModel) searchFirst() bool { return m.tab == tabSessions || m.tab == tabThreads }

func (m dashboardModel) threadScopeLabel() string {
	if m.threadProject {
		return "This project"
	}
	return "All projects"
}

// threadRows applies the scope, the filter, and the search. Every search word
// must appear in the title, first prompt, last reply, or folder; a thread
// whose title has them all sorts first, then the newest. A word that starts
// with @ names the project instead: @api lists only sessions of project api,
// or of projects whose name contains it when none is named exactly so.
func (m dashboardModel) threadRows() []item {
	// Another tab's search must not change what History counts.
	query := m.queries[tabThreads]
	if m.tab == tabThreads {
		query = m.query
	}
	var words, projects []string
	for _, word := range strings.Fields(strings.ToLower(query)) {
		if name, ok := strings.CutPrefix(word, "@"); ok && name != "" {
			projects = append(projects, name)
		} else {
			words = append(words, word)
		}
	}
	eligible := make([]item, 0, len(m.threads))
	for _, thread := range m.threads {
		if m.threadProject && !pathWithin(thread.cwd, m.cwd) && !pathWithin(thread.cwd, m.cwd+"__worktrees") {
			continue
		}
		// A closed session where the agent never answered, not even with a tool
		// call, has nothing to resume.
		if thread.pane == "" && thread.thread.Full && thread.thread.Messages <= 1 {
			continue
		}
		switch m.threadFilter {
		case threadFilterLive:
			if thread.pane == "" {
				continue
			}
		case threadFilterClosed:
			if thread.pane != "" {
				continue
			}
		case threadFilterNamed:
			if thread.thread.Name == "" {
				continue
			}
		}
		eligible = append(eligible, thread)
	}
	if len(words) == 0 && len(projects) == 0 {
		return eligible
	}
	// A project counts as named exactly only among the rows that can show, so a
	// hidden session never blocks the partial matches.
	exact := make([]bool, len(projects))
	if len(projects) > 0 {
		for _, thread := range eligible {
			if index := slices.Index(projects, strings.ToLower(threadProject(thread))); index >= 0 {
				exact[index] = true
			}
		}
	}
	rows := make([]item, 0, len(eligible))
	titled := 0
	for _, thread := range eligible {
		if len(projects) > 0 {
			project := strings.ToLower(threadProject(thread))
			if slices.ContainsFunc(projects, func(name string) bool {
				return project != name && (exact[slices.Index(projects, name)] || !strings.Contains(project, name))
			}) {
				continue
			}
		}
		if len(words) == 0 {
			rows = append(rows, thread)
			continue
		}
		search, title := thread.thread.search, thread.thread.searchTitle
		if title == "" {
			title = strings.ToLower(thread.title)
		}
		inTitle := true
		matched := !slices.ContainsFunc(words, func(word string) bool {
			inTitle = inTitle && strings.Contains(title, word)
			return !strings.Contains(search, word)
		})
		if !matched {
			continue
		}
		if inTitle && !m.threadSortRecent {
			rows = slices.Insert(rows, titled, thread)
			titled++
			continue
		}
		rows = append(rows, thread)
	}
	return rows
}

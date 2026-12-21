package main

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"
)

//go:embed extension/jumpmux-status.ts
var piExtension []byte

const (
	jumpmuxStatusFormat       = "#{?@jumpmux_status, #[nobold]#{@jumpmux_status} #[default],}"
	plainJumpmuxStatusFormat  = "#{?@jumpmux_status, #{@jumpmux_status},}"
	boldJumpmuxStatusFormat   = "#{?@jumpmux_status, #[bold]#{@jumpmux_status}#[default],}"
	narrowJumpmuxStatusFormat = "#{?@jumpmux_status, #[nobold]#{@jumpmux_status}#[default],}"
	jumpmuxSelectPaneHook     = "after-select-pane[987654]"
	jumpmuxSelectWindowHook   = "after-select-window[987654]"
	jumpmuxClientSessionHook  = "client-session-changed[987654]"
	jumpmuxClientFocusHook    = "client-focus-in[987654]"
	tmuxTimeout               = 2 * time.Second
)

var tmuxPaneCache struct {
	sync.Mutex
	at    time.Time
	panes []tmuxPane
	err   error
}

var (
	errAgentChanged          = errors.New("agent changed; refresh and retry")
	errAgentStateUnavailable = errors.New("agent state unavailable")
	errPaneClosed            = errors.New("pane closed; refresh to update")
)

type agentState struct {
	Pane        string    `json:"pane"`
	PanePID     string    `json:"pane_pid"`
	PaneCommand string    `json:"pane_command"`
	SessionID   string    `json:"session_id"`
	SessionFile string    `json:"session_file,omitempty"`
	Cwd         string    `json:"cwd"`
	Title       string    `json:"title,omitempty"`
	Status      string    `json:"status"`
	Seen        bool      `json:"seen,omitempty"`
	Updated     time.Time `json:"updated"`
}

type tmuxPane struct {
	ID             string
	PID            string
	Path           string
	Title          string
	SessionID      string
	SessionName    string
	WindowID       string
	WindowName     string
	CurrentCommand string
	Worktree       string
	WindowIndex    string
	PaneIndex      string
}

func piExtensionPath() (string, error) {
	base := os.Getenv("PI_CODING_AGENT_DIR")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".pi", "agent")
	}
	return filepath.Join(base, "extensions", "jumpmux-status.ts"), nil
}

// piExtensionInstalled reports whether jumpmux setup has run. An unknown home
// counts as installed, so the dashboard never blames setup for it.
func piExtensionInstalled() bool {
	path, err := piExtensionPath()
	if err != nil {
		return true
	}
	_, err = os.Stat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

func setupPIExtension() (string, error) {
	path, err := piExtensionPath()
	if err != nil {
		return "", err
	}
	if err := atomicWrite(path, piExtension, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func setAgentStatus(args []string) error {
	if len(args) != 5 {
		return errors.New("agent-status requires status, session ID, session file, cwd, and title")
	}
	status, sessionID, sessionFile, cwd, title := args[0], args[1], args[2], args[3], args[4]
	if status != "started" && status != "working" && status != "question" && status != "done" && status != "update" && status != "closed" {
		return fmt.Errorf("invalid agent status %q", status)
	}
	pane := os.Getenv("TMUX_PANE")
	if pane == "" {
		return errors.New("live agent tracking requires tmux")
	}
	path, err := agentStatePath(pane)
	if err != nil {
		return err
	}
	focused := false
	if status == "done" {
		visibility, err := tmuxOutput("display-message", "-p", "-t", pane, "#{pane_active}\t#{window_active}\t#{session_attached}")
		fields := strings.Fields(visibility)
		focused = err == nil && len(fields) == 3 && fields[0] == "1" && fields[1] == "1" && fields[2] != "0"
	}
	return withTmuxWindowLock(pane, func() error {
		state := agentState{}
		if data, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(data, &state)
		}
		if status == "closed" {
			if state.SessionID == "" || state.SessionID != sessionID {
				return nil // A previous Pi process must not erase its replacement.
			}
			statusErr := clearTmuxStatusLocked(pane)
			return errors.Join(statusErr, removeAgentState(path))
		}
		newSession := state.SessionID != "" && state.SessionID != sessionID
		if newSession && status != "started" {
			return nil // Late working/done/update events belong to the old process.
		}
		if newSession {
			state = agentState{}
		}
		if status == "started" && (state.SessionID == "" || newSession) {
			// A newly started idle session is not completed work.
			state.Status, state.Seen = "done", true
		} else if status != "started" && status != "update" {
			state.Status, state.Seen = status, status == "done" && focused
		}
		live, err := tmuxOutput("display-message", "-p", "-t", pane, "#{pane_pid}\t#{pane_current_command}")
		if err != nil {
			return err
		}
		paneFields := strings.SplitN(strings.TrimSpace(live), "\t", 2)
		if len(paneFields) != 2 {
			return errors.New("tmux returned incomplete pane identity")
		}
		state.Pane = pane
		state.PanePID = paneFields[0]
		state.PaneCommand = paneFields[1]
		state.SessionID = sessionID
		state.SessionFile = sessionFile
		state.Cwd = cwd
		state.Title = title
		state.Updated = time.Now()
		var statusErr error
		if status == "started" || status == "working" || status == "question" || status == "done" {
			if state.Status == "done" && state.Seen {
				statusErr = clearTmuxStatusLocked(pane)
			} else {
				statusErr = setTmuxStatusLocked(pane, state.Status)
			}
		}
		data, err := json.Marshal(state)
		if err != nil {
			return err
		}
		return errors.Join(statusErr, atomicWrite(path, append(data, '\n'), 0o600))
	})
}

func listLiveAgents() ([]item, error) {
	panes, err := cachedTmuxPanes()
	if err != nil {
		return nil, err
	}
	activePane, _ := activeTmuxContext()
	agents := make([]item, 0, len(panes))
	for _, pane := range panes {
		path, err := agentStatePath(pane.ID)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var state agentState
		if json.Unmarshal(data, &state) != nil || state.Pane != pane.ID || state.PanePID == "" || state.PanePID != pane.PID || state.PaneCommand != pane.CurrentCommand {
			continue
		}
		cwd := state.Cwd
		if cwd == "" {
			cwd = pane.Path
		}
		title := strings.TrimSpace(state.Title)
		if title == "" {
			title = sessionPromptTitle(state.SessionFile)
		}
		if title == "" {
			title = cmp.Or(
				strings.TrimSpace(pane.Title),
				strings.TrimSpace(pane.WindowName),
				strings.TrimSpace(state.SessionID),
				"Pi",
			)
		}
		agents = append(agents, item{
			kind:           "session",
			target:         pane.ID,
			cwd:            cwd,
			title:          title,
			updated:        state.Updated,
			current:        pane.ID == activePane,
			status:         state.Status,
			seen:           state.Seen,
			agentSessionID: state.SessionID,
			pane:           pane.ID,
			muxSessionID:   pane.SessionID,
			muxSessionName: pane.SessionName,
			muxWindowID:    pane.WindowID,
			muxWindowName:  pane.WindowName,
			muxWindowIndex: pane.WindowIndex,
			paneIndex:      pane.PaneIndex,
		})
	}
	sort.Slice(agents, func(i, j int) bool {
		if left, right := attentionRank(agents[i]), attentionRank(agents[j]); left != right {
			return left < right
		}
		return agents[i].updated.After(agents[j].updated)
	})
	return agents, nil
}

// subagent is a live Pi subagent: a child Pi process that the subagent
// extension starts with --session-dir <agent dir>/subagent-runs/<run>/<n>-<agent>.
// It runs in no tmux pane of its own, so tmux discovery never lists it.
type subagent struct {
	agent   string    // <agent> of the <n>-<agent> session folder
	dir     string    // the session folder
	cwd     string    // from the session file header
	started time.Time // header timestamp
}

// listSubagents finds the live Pi subagents for display; an error shows none.
func listSubagents() []subagent {
	subagents, _ := findSubagents()
	return subagents
}

// findSubagents finds the live Pi subagents. A run's roster can still say
// running after its child died, so only a live process counts. A child whose
// session header cannot be read is left out; a failed process listing is an
// error, so removal checks can refuse instead of guessing.
func findSubagents() ([]subagent, error) {
	extension, err := piExtensionPath()
	if err != nil {
		return nil, err
	}
	root := filepath.Join(filepath.Dir(filepath.Dir(extension)), "subagent-runs")
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), metadataTimeout)
	defer cancel()
	output, err := boundedCommand(ctx, "ps", "-ww", "-eo", "pid=,args=").Output()
	if err != nil {
		return nil, fmt.Errorf("list processes: %w", err)
	}
	var subagents []subagent
	for _, child := range parseSubagentProcesses(string(output), root) {
		var ok bool
		if child.cwd, child.started, ok = readSubagentHeader(child.dir); ok {
			subagents = append(subagents, child)
		}
	}
	return subagents, nil
}

// parseSubagentProcesses keeps the `ps -o pid=,args=` lines of processes
// started with --session-dir <root>/<run>/<n>-<agent>, one per session folder.
func parseSubagentProcesses(output, root string) []subagent {
	flag := " --session-dir " + root + "/"
	seen := map[string]bool{}
	var subagents []subagent
	for _, line := range strings.Split(output, "\n") {
		pidText, args, _ := strings.Cut(strings.TrimSpace(line), " ")
		_, err := strconv.Atoi(pidText)
		_, rest, found := strings.Cut(args, flag)
		if err != nil || !found {
			continue
		}
		folder, _, _ := strings.Cut(rest, " ")
		run, task, _ := strings.Cut(folder, "/")
		number, agent, _ := strings.Cut(task, "-")
		if run == "" || strings.Contains(task, "/") || number == "" || strings.Trim(number, "0123456789") != "" || agent == "" {
			continue
		}
		dir := filepath.Join(root, run, task)
		if !seen[dir] {
			seen[dir] = true
			subagents = append(subagents, subagent{agent: agent, dir: dir})
		}
	}
	return subagents
}

// readSubagentHeader reads the folder and start time from the first line of
// the newest session file in dir. A retry adds a file, and names start with
// the time, so the last name is the newest.
func readSubagentHeader(dir string) (cwd string, started time.Time, ok bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", time.Time{}, false
	}
	newest := ""
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".jsonl") && entry.Type().IsRegular() {
			newest = entry.Name()
		}
	}
	if newest == "" {
		return "", time.Time{}, false
	}
	file, err := os.Open(filepath.Join(dir, newest))
	if err != nil {
		return "", time.Time{}, false
	}
	defer func() { _ = file.Close() }()
	line, _ := bufio.NewReader(io.LimitReader(file, 64<<10)).ReadBytes('\n')
	var header threadEntry
	if json.Unmarshal(line, &header) != nil || header.Type != "session" || header.Cwd == "" {
		return "", time.Time{}, false
	}
	return header.Cwd, header.Timestamp, true
}

type promptTitleEntry struct {
	size  int64
	title string
}

var promptTitles = struct {
	sync.Mutex
	entries map[string]promptTitleEntry
}{entries: map[string]promptTitleEntry{}}

var promptURL = regexp.MustCompile(`https?://[^\s<>"']+`)

// sessionPromptTitle names an unnamed agent by the first prompt in its Pi
// session file. A found title is kept; a miss is retried once the file grows.
func sessionPromptTitle(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	promptTitles.Lock()
	defer promptTitles.Unlock()
	if entry, ok := promptTitles.entries[path]; ok && (entry.title != "" || entry.size == info.Size()) {
		return entry.title
	}
	title := readSessionPromptTitle(path)
	promptTitles.entries[path] = promptTitleEntry{size: info.Size(), title: title}
	return title
}

// readSessionPromptTitle reads only the head of the session file: the first
// prompt follows a few short header entries, and later entries can be large.
func readSessionPromptTitle(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()
	reader := bufio.NewReader(io.LimitReader(file, 2<<20))
	for range 64 {
		line, err := reader.ReadBytes('\n')
		var entry struct {
			Type    string `json:"type"`
			Message struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &entry) == nil && entry.Type == "message" && entry.Message.Role == "user" {
			var text string
			var parts []struct {
				Text string `json:"text"`
			}
			if json.Unmarshal(entry.Message.Content, &text) != nil && json.Unmarshal(entry.Message.Content, &parts) == nil {
				for _, part := range parts {
					text += part.Text + "\n"
				}
			}
			if title := promptTitle(text); title != "" {
				return title
			}
		}
		if err != nil {
			break
		}
	}
	return ""
}

// promptTitle shortens a prompt to its first non-empty line, with each URL
// reduced to its last path part so a ticket link reads as the ticket key.
func promptTitle(prompt string) string {
	for _, line := range strings.Split(prompt, "\n") {
		line = promptURL.ReplaceAllStringFunc(line, func(raw string) string {
			trimmed := strings.TrimRight(raw, ".,;:)")
			name := trimmed
			if parsed, err := url.Parse(trimmed); err == nil {
				if name = pathpkg.Base(parsed.Path); name == "." || name == "/" {
					name = parsed.Host
				}
			}
			return name + raw[len(trimmed):]
		})
		if line = strings.Join(strings.Fields(line), " "); line != "" {
			return ansi.Truncate(line, 100, "…")
		}
	}
	return ""
}

// attentionRank orders agents by how much they need the user: an open
// question, then a completion nobody has seen, then work in progress.
func attentionRank(agent item) int {
	switch {
	case agent.status == "question":
		return 0
	case needsAttention(agent):
		return 1
	case agent.status == "working":
		return 2
	}
	return 3
}

// needsAttention reports whether an agent waits on the user: it asked a
// question or finished without being seen.
func needsAttention(agent item) bool {
	return agent.status == "question" || (agent.status == "done" && !agent.seen)
}

// nextAttentionAgent picks the agent to visit next from a list in attention
// order. It skips the focused pane and continues after it, so repeated calls
// walk every waiting agent instead of returning to an unanswered question.
func nextAttentionAgent(agents []item) (item, bool) { return attentionAgent(agents, 1) }

// attentionAgent walks the waiting agents forward with step 1 and backward
// with step -1, starting from the focused pane.
func attentionAgent(agents []item, step int) (item, bool) {
	var waiting []item
	current := -1
	for _, agent := range agents {
		if !needsAttention(agent) {
			continue
		}
		if agent.current {
			current = len(waiting)
		}
		waiting = append(waiting, agent)
	}
	if len(waiting) == 0 || (current >= 0 && len(waiting) == 1) {
		return item{}, false
	}
	if current < 0 && step < 0 {
		return waiting[len(waiting)-1], true
	}
	return waiting[(current+step+len(waiting))%len(waiting)], true
}

// agentCounts is how many agents ask a question, finished unseen, and work.
func agentCounts(agents []item) (question, unseen, working int) {
	for _, agent := range agents {
		switch attentionRank(agent) {
		case 0:
			question++
		case 1:
			unseen++
		case 2:
			working++
		}
	}
	return
}

// agentCountsText is the summary jumpmux status prints, as in "◆1 ●1 ◐2", or
// "?1 *1 W2" in ASCII. A zero count is left out.
func agentCountsText(agents []item) string {
	question, unseen, working := agentCounts(agents)
	var parts []string
	for _, part := range []struct {
		mark  string
		count int
	}{{dashboardIcon(questionIcon, "?"), question}, {dashboardIcon(unseenAgentIcon, "*"), unseen}, {dashboardIcon(workingIcon, "W"), working}} {
		// Nerd icons draw wider than their cell, so they get a space.
		if activeGlyphs() == glyphsNerd {
			part.mark += " "
		}
		if part.count > 0 {
			parts = append(parts, part.mark+strconv.Itoa(part.count))
		}
	}
	return strings.Join(parts, " ")
}

func cachedTmuxPanes() ([]tmuxPane, error) {
	tmuxPaneCache.Lock()
	defer tmuxPaneCache.Unlock()
	if time.Since(tmuxPaneCache.at) < 250*time.Millisecond {
		return append([]tmuxPane(nil), tmuxPaneCache.panes...), tmuxPaneCache.err
	}
	tmuxPaneCache.panes, tmuxPaneCache.err = listTmuxPanes()
	tmuxPaneCache.at = time.Now()
	return append([]tmuxPane(nil), tmuxPaneCache.panes...), tmuxPaneCache.err
}

func invalidateTmuxPaneCache() {
	tmuxPaneCache.Lock()
	tmuxPaneCache.at = time.Time{}
	tmuxPaneCache.Unlock()
}

func listTmuxPanes() ([]tmuxPane, error) {
	const fieldSeparator = "\x1f"
	const recordSeparator = "\x1e"
	const format = "#{pane_id}" + fieldSeparator + "#{pane_pid}" + fieldSeparator + "#{pane_current_path}" + fieldSeparator + "#{pane_title}" + fieldSeparator + "#{session_id}" + fieldSeparator + "#{session_name}" + fieldSeparator + "#{window_id}" + fieldSeparator + "#{window_name}" + fieldSeparator + "#{pane_current_command}" + fieldSeparator + "#{@jumpmux_worktree}" + fieldSeparator + "#{window_index}" + fieldSeparator + "#{pane_index}" + recordSeparator
	output, err := tmuxOutput("list-panes", "-a", "-F", format)
	if err != nil {
		// Without a tmux binary or server there are no panes, which is not an error.
		if tmuxUnavailable(err) {
			return nil, nil
		}
		return nil, err
	}
	var panes []tmuxPane
	for _, record := range strings.Split(output, recordSeparator) {
		record = strings.TrimPrefix(record, "\n")
		record = strings.TrimSuffix(record, "\n")
		if record == "" {
			continue
		}
		parts := strings.Split(record, fieldSeparator)
		if len(parts) != 12 {
			return nil, errors.New("could not read tmux panes: malformed pane record")
		}
		panes = append(panes, tmuxPane{
			ID: parts[0], PID: parts[1], Path: parts[2], Title: parts[3],
			SessionID: parts[4], SessionName: parts[5], WindowID: parts[6],
			WindowName: parts[7], CurrentCommand: parts[8], Worktree: parts[9],
			WindowIndex: parts[10], PaneIndex: parts[11],
		})
	}
	return panes, nil
}

func attachTmuxWorktrees(items []item) error {
	panes, err := cachedTmuxPanes()
	if err != nil {
		return err
	}
	_, currentPath := activeTmuxClientContext()
	setCurrentWorktree(items, currentPath)
	for index := range items {
		if items[index].kind != "worktree" {
			continue
		}
		var chosen tmuxPane
		for _, pane := range panes {
			if pane.Worktree != "" && samePath(pane.Worktree, items[index].cwd) && chosen.ID == "" {
				chosen = pane
			}
		}
		if items[index].pane != "" || chosen.ID == "" {
			continue
		}
		items[index].pane = chosen.ID
		items[index].muxSessionID = chosen.SessionID
		items[index].muxSessionName = chosen.SessionName
		items[index].muxWindowID = chosen.WindowID
		items[index].muxWindowName = chosen.WindowName
	}
	return nil
}

func setCurrentWorktree(items []item, currentPath string) bool {
	current := -1
	for index := range items {
		if items[index].kind == "worktree" && pathWithin(currentPath, items[index].cwd) && (current < 0 || len(items[index].cwd) > len(items[current].cwd)) {
			current = index
		}
	}
	if current < 0 {
		return false
	}
	for index := range items {
		items[index].current = false
	}
	items[current].current = true
	return true
}

func activeTmuxSession() string {
	session, err := tmuxOutput("display-message", "-p", "#{client_session}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(session)
}

// activeTmuxSessionID returns the current session's ID, which, unlike its
// name, survives a rename while the dashboard is open.
func activeTmuxSessionID() string {
	id, err := tmuxOutput("display-message", "-p", "#{session_id}")
	if id = strings.TrimSpace(id); err != nil || !validTmuxSessionID(id) {
		return ""
	}
	return id
}

func activeTmuxClientContext() (string, string) {
	if session := activeTmuxSession(); session != "" {
		// "=name:" forces a session target; a bare "0" would match pane or window 0 first.
		output, err := tmuxOutput("display-message", "-p", "-t", "="+session+":", "#{pane_id}\t#{pane_current_path}")
		if err == nil {
			parts := strings.SplitN(strings.TrimSpace(output), "\t", 2)
			if len(parts) == 2 && parts[0] != "" {
				return parts[0], parts[1]
			}
		}
	}
	return "", ""
}

func activeTmuxContext() (string, string) {
	if pane, path := activeTmuxClientContext(); pane != "" {
		return pane, path
	}
	return os.Getenv("TMUX_PANE"), ""
}

func jumpTmuxPane(selected item) error {
	if os.Getenv("TMUX") == "" {
		return errors.New("run jumpmux inside tmux to jump to a pane")
	}
	// tmux prints an empty line and exits 0 for a closed pane.
	if output, err := tmuxOutput("display-message", "-p", "-t", selected.pane, "#{pane_id}"); err != nil || strings.TrimSpace(output) != selected.pane {
		return errPaneClosed
	}
	return focusTmuxPane(selected)
}

func requireTmuxWorktreeWindow() error {
	if os.Getenv("TMUX") == "" {
		return errors.New("run jumpmux inside tmux to open a worktree window")
	}
	return nil
}

func openTmuxWorktree(selected item) error {
	if err := requireTmuxWorktreeWindow(); err != nil {
		return err
	}
	name := selected.branch
	if name == "" {
		name = worktreeName(selected.cwd)
	}
	output, err := tmuxOutput("new-window", "-d", "-P", "-F", "#{session_id}\t#{window_id}\t#{pane_id}", "-c", tmuxLiteral(selected.cwd), "-n", tmuxLiteral(name))
	if err != nil {
		return err
	}
	parts := strings.Split(strings.TrimSpace(output), "\t")
	if len(parts) != 3 {
		return errors.New("could not create tmux window")
	}
	selected.muxSessionID, selected.muxWindowID, selected.pane = parts[0], parts[1], parts[2]
	if _, err := tmuxOutput("set-option", "-w", "-t", selected.muxWindowID, "@jumpmux_worktree", selected.cwd); err != nil {
		_, _ = tmuxOutput("kill-window", "-t", selected.muxWindowID)
		return err
	}
	invalidateTmuxPaneCache()
	return focusTmuxPane(selected)
}

func focusTmuxPane(selected item) error {
	for _, args := range [][]string{
		{"select-window", "-t", selected.muxWindowID},
		{"select-pane", "-t", selected.pane},
		{"switch-client", "-t", selected.muxSessionID},
	} {
		if _, err := tmuxOutput(args...); err != nil {
			return err
		}
	}
	return nil
}

func withTmuxWindowLock(pane string, action func() error) error {
	window, err := tmuxOutput("display-message", "-p", "-t", pane, "#{window_id}")
	if err != nil {
		return err
	}
	id := strings.TrimPrefix(strings.TrimSpace(window), "@")
	if id == "" || strings.Trim(id, "0123456789") != "" {
		return fmt.Errorf("tmux returned invalid window ID %q", window)
	}
	return withAgentLock("window", id, action)
}

func withAgentLock(kind, suffix string, action func() error) error {
	stateDir, err := agentStateDir()
	if err != nil {
		return err
	}
	server, err := tmuxServerIdentity()
	if err != nil {
		return err
	}
	name := kind + "-" + server
	if suffix != "" {
		name += "-" + suffix
	}
	lock := filepath.Join(stateDir, "locks", name+".lock")
	if err := os.MkdirAll(filepath.Dir(lock), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	deadline := time.Now().Add(tmuxTimeout)
	for {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for tmux %s lock", kind)
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer func() { _ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN) }()
	return action()
}

func setTmuxStatusLocked(pane, status string) error {
	icon := workingIcon
	switch status {
	case "question":
		icon = questionIcon
	case "done":
		icon = doneIcon
	}
	if err := ensureTmuxStatusFormat(pane); err != nil {
		return err
	}
	if _, err := tmuxOutput("set-option", "-p", "-t", pane, "@jumpmux_pane_status", icon); err != nil {
		return err
	}
	return syncTmuxWindowStatus(pane)
}

func clearTmuxStatusLocked(pane string) error {
	if _, err := tmuxOutput("set-option", "-up", "-t", pane, "@jumpmux_pane_status"); err != nil {
		return err
	}
	return syncTmuxWindowStatus(pane)
}

func clearFocusedPaneStatus(pane string) error {
	return withTmuxWindowLock(pane, func() error {
		status, err := tmuxOutput("show-option", "-pv", "-t", pane, "@jumpmux_pane_status")
		if err != nil || strings.TrimSpace(status) != doneIcon {
			return nil
		}
		marked, err := markAgentSeenLocked(pane, "")
		if err == nil && marked {
			return nil
		}
		if err == nil || errors.Is(err, errAgentChanged) || errors.Is(err, errAgentStateUnavailable) {
			return clearTmuxStatusLocked(pane)
		}
		return err
	})
}

// syncTmuxWindowStatus derives a window's marker from its panes. The target is a pane or window ID.
func syncTmuxWindowStatus(target string) error {
	output, err := tmuxOutput("list-panes", "-t", target, "-F", "#{@jumpmux_pane_status}")
	if err != nil {
		return err
	}
	icon := windowStatusIcon(output)
	if icon == "" {
		if _, err = tmuxOutput("set-option", "-uw", "-t", target, "@jumpmux_status"); err != nil {
			return err
		}
	} else if _, err = tmuxOutput("set-option", "-w", "-t", target, "@jumpmux_status", icon); err != nil {
		return err
	}
	return syncTmuxHooks()
}

// syncTmuxHooks keeps the focus hooks installed only while a pane shows an unseen completion.
func syncTmuxHooks() error {
	return withAgentLock("hooks", "", func() error {
		allStatuses, err := tmuxOutput("list-panes", "-a", "-F", "#{@jumpmux_pane_status}")
		if err != nil {
			return err
		}
		return syncTmuxFocusHooks(allStatuses)
	})
}

func syncTmuxFocusHooks(statuses string) error {
	hooks := []string{jumpmuxSelectPaneHook, jumpmuxSelectWindowHook, jumpmuxClientSessionHook, jumpmuxClientFocusHook}
	if strings.Contains(statuses, doneIcon) {
		binary, err := os.Executable()
		if err != nil {
			return err
		}
		stateDir, err := agentStateDir()
		if err != nil {
			return err
		}
		hook := shellArg(binary) + " pane-focused #{pane_id} " + shellArg(stateDir)
		command := fmt.Sprintf("run-shell %q", hook)
		for _, hook := range hooks {
			if _, err := tmuxOutput("set-hook", "-g", hook, command); err != nil {
				return err
			}
		}
		return nil
	}
	for _, hook := range hooks {
		if _, err := tmuxOutput("set-hook", "-gu", hook); err != nil {
			return err
		}
	}
	return nil
}

func shellArg(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func windowStatusIcon(statuses string) string {
	icon := ""
	for _, status := range strings.Split(strings.TrimSpace(statuses), "\n") {
		if status == questionIcon {
			return questionIcon
		}
		if status == workingIcon {
			icon = workingIcon
		} else if status == doneIcon && icon == "" {
			icon = doneIcon
		}
	}
	return icon
}

// ensureTmuxStatusFormat adds the marker to the global window formats, so theme
// reloads keep applying to every window. A window that sets its own format hides
// the global one, so that window gets the marker in its own format instead.
func ensureTmuxStatusFormat(pane string) error {
	for _, option := range []string{"window-status-format", "window-status-current-format"} {
		scope := []string{"-w", "-t", pane}
		format, err := tmuxOutput("show-option", "-wv", "-t", pane, option)
		format = strings.TrimRight(format, "\r\n")
		if err != nil || format == "" {
			scope = []string{"-gw"}
			format, err = tmuxOutput("show-option", "-gv", option)
			format = strings.TrimRight(format, "\r\n")
		}
		if err != nil || format == "" {
			format = "#I:#W#{?window_flags,#{window_flags}, }"
		}
		normalized := injectTmuxStatusFormat(format)
		if normalized == format {
			continue
		}
		args := append(append([]string{"set-option"}, scope...), option, normalized)
		if _, err := tmuxOutput(args...); err != nil {
			return err
		}
	}
	return nil
}

func injectTmuxStatusFormat(format string) string {
	for _, existing := range []string{jumpmuxStatusFormat, plainJumpmuxStatusFormat, boldJumpmuxStatusFormat, narrowJumpmuxStatusFormat} {
		format = strings.ReplaceAll(format, existing, "")
	}
	position := len(format)
	for _, pattern := range []string{"#{window_flags", "#{?window_flags", "#{F}"} {
		if index := strings.Index(format, pattern); index >= 0 && index < position {
			position = index
		}
	}
	return format[:position] + jumpmuxStatusFormat + format[position:]
}

func tmuxOutput(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	output, err := boundedCommand(ctx, "tmux", args...).CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("tmux %s: %w", args[0], ctx.Err())
		}
		if message := strings.TrimSpace(string(output)); message != "" {
			return "", fmt.Errorf("tmux %s: %s", args[0], message)
		}
		return "", fmt.Errorf("tmux %s: %w", args[0], err)
	}
	return string(output), nil
}

func tmuxUnavailable(err error) bool {
	message := strings.ToLower(err.Error())
	return errors.Is(err, exec.ErrNotFound) ||
		strings.Contains(message, "no server running") ||
		strings.Contains(message, "failed to connect") ||
		strings.Contains(message, "error connecting")
}

func agentStateDir() (string, error) {
	dir := os.Getenv("JUMPMUX_STATE_DIR")
	if dir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(cache, "jumpmux", "agents")
	}
	return filepath.Abs(dir)
}

func agentStatePath(pane string) (string, error) {
	id, err := tmuxPaneID(pane)
	if err != nil {
		return "", err
	}
	dir, err := agentStateDir()
	if err != nil {
		return "", err
	}
	server, err := tmuxServerIdentity()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, server, id+".json"), nil
}

func tmuxPaneID(pane string) (string, error) {
	id := strings.TrimPrefix(pane, "%")
	if id == "" || strings.Trim(id, "0123456789") != "" {
		return "", fmt.Errorf("invalid tmux pane ID %q", pane)
	}
	return id, nil
}

func tmuxServerIdentity() (string, error) {
	socket, _, _ := strings.Cut(os.Getenv("TMUX"), ",")
	if socket == "" {
		if output, err := tmuxOutput("display-message", "-p", "#{socket_path}"); err == nil {
			socket = strings.TrimSpace(output)
		}
	}
	if socket == "" {
		return "", errors.New("cannot determine tmux server identity")
	}
	sum := sha256.Sum256([]byte(socket))
	return hex.EncodeToString(sum[:8]), nil
}

func markAgentSeen(agent item) (bool, error) {
	marked := false
	err := withTmuxWindowLock(agent.pane, func() error {
		var err error
		marked, err = markAgentSeenLocked(agent.pane, agent.agentSessionID)
		return err
	})
	return marked, err
}

func markAgentSeenLocked(pane, sessionID string) (bool, error) {
	panes, err := listTmuxPanes()
	if err != nil {
		return false, err
	}
	_, state, path, err := verifiedAgentState(pane, sessionID, panes)
	if err != nil {
		return false, err
	}
	if state.Status != "done" {
		return false, nil
	}
	marked := !state.Seen
	if marked {
		state.Seen = true
		data, err := json.Marshal(state)
		if err != nil {
			return false, err
		}
		if err := atomicWrite(path, append(data, '\n'), 0o600); err != nil {
			return false, err
		}
	}
	return marked, clearTmuxStatusLocked(pane)
}

// removeAgent closes the agent's pane. Splits next to Pi survive, and tmux closes
// the window only when Pi was its last pane.
func removeAgent(agent item) error {
	return withTmuxWindowLock(agent.pane, func() error {
		panes, err := listTmuxPanes()
		if err != nil {
			return err
		}
		current, _, path, err := verifiedAgentState(agent.pane, agent.agentSessionID, panes)
		if err != nil {
			return err
		}
		windowSurvives := slices.ContainsFunc(panes, func(pane tmuxPane) bool {
			return pane.WindowID == current.WindowID && pane.ID != current.ID
		})
		if _, err := tmuxOutput("kill-pane", "-t", current.ID); err != nil {
			return err
		}
		invalidateTmuxPaneCache()
		// A surviving window still shows the removed pane's marker until it is recomputed.
		resync := syncTmuxHooks
		if windowSurvives {
			resync = func() error { return syncTmuxWindowStatus(current.WindowID) }
		}
		return errors.Join(removeAgentState(path), resync())
	})
}

// verifiedAgentState returns the pane and its state only while the pane still runs
// the Pi process that wrote the state, so actions never touch a reused pane.
func verifiedAgentState(pane, sessionID string, panes []tmuxPane) (tmuxPane, agentState, string, error) {
	var current tmuxPane
	for _, candidate := range panes {
		if candidate.ID == pane {
			current = candidate
			break
		}
	}
	if current.ID == "" {
		return tmuxPane{}, agentState{}, "", errPaneClosed
	}
	state, path, err := readAgentState(pane)
	if err != nil {
		return tmuxPane{}, agentState{}, "", fmt.Errorf("%w: %w", errAgentStateUnavailable, err)
	}
	if state.Pane != pane || state.PanePID == "" || state.PanePID != current.PID || state.PaneCommand != current.CurrentCommand || (sessionID != "" && state.SessionID != sessionID) {
		return tmuxPane{}, agentState{}, "", errAgentChanged
	}
	return current, state, path, nil
}

func readAgentState(pane string) (agentState, string, error) {
	path, err := agentStatePath(pane)
	if err != nil {
		return agentState{}, "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return agentState{}, "", err
	}
	var state agentState
	if err := json.Unmarshal(data, &state); err != nil {
		return agentState{}, "", err
	}
	return state, path, nil
}

func removeAgentState(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".jumpmux-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer func() { _ = os.Remove(temporary) }()
	if err := file.Chmod(mode); err != nil {
		return errors.Join(err, file.Close())
	}
	if _, err := file.Write(data); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

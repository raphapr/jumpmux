package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
)

const (
	threadReplyLimit = 600
	threadLineLimit  = 4 << 20
	// threadSchema goes up when a record gains a field that needs a full read;
	// 1 added Tokens and Provider.
	threadSchema = 1
)

// threadRecord is what jumpmux keeps of one Pi session file. Size and Modified
// tell when the file changed; Full means the whole file was read for the name,
// the last reply, and the message count.
type threadRecord struct {
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	ID       string    `json:"id"`
	Cwd      string    `json:"cwd"`
	Parent   string    `json:"parent,omitempty"`
	Started  time.Time `json:"started"`
	Name     string    `json:"name,omitempty"`
	Prompt   string    `json:"prompt,omitempty"`
	Reply    string    `json:"reply,omitempty"`
	Model    string    `json:"model,omitempty"`
	Provider string    `json:"provider,omitempty"`
	Messages int       `json:"messages,omitempty"`
	// Tokens is the context size the last reply reported: what the next turn starts from.
	Tokens int  `json:"tokens,omitempty"`
	Full   bool `json:"full,omitempty"`
	// Offset is how far the full read got, so a file that grew is read from there.
	Offset int64 `json:"offset,omitempty"`
	// Schema is the threadSchema the record was read with; an older record
	// lacks fields added since, so it is read again from the start.
	Schema int `json:"schema,omitempty"`
	// search is the lowercase text a query is matched against, and searchTitle
	// the lowercase title, which ranks a session first when it holds every word.
	// project is the folder's project name, worked out once for every frame.
	search, searchTitle, project string
	// synced marks a thread atuin holds whose session file is not on this machine.
	synced bool
}

var threadIndex struct {
	sync.Mutex
	loaded   bool
	records  map[string]threadRecord
	indexing bool
	dirty    bool
}

// piSessionsDir follows Pi: PI_CODING_AGENT_SESSION_DIR, else sessionDir in
// Pi's settings, else sessions under the agent directory.
func piSessionsDir() (string, error) {
	if dir := os.Getenv("PI_CODING_AGENT_SESSION_DIR"); filepath.IsAbs(dir) {
		return dir, nil
	}
	agentDir := os.Getenv("PI_CODING_AGENT_DIR")
	if !filepath.IsAbs(agentDir) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		agentDir = filepath.Join(home, ".pi", "agent")
	}
	var settings struct {
		SessionDir string `json:"sessionDir"`
	}
	if data, err := os.ReadFile(filepath.Join(agentDir, "settings.json")); err == nil && json.Unmarshal(data, &settings) == nil {
		if dir := expandSessionPath(settings.SessionDir); filepath.IsAbs(dir) {
			return dir, nil
		}
	}
	return filepath.Join(agentDir, "sessions"), nil
}

// threadFiles lists the session files whose name matches pattern. Pi keeps them
// in a folder per project, or in the sessions folder itself when the user chose it.
func threadFiles(pattern string) ([]string, error) {
	dir, err := piSessionsDir()
	if err != nil {
		return nil, err
	}
	nested, err := filepath.Glob(filepath.Join(dir, "*", pattern))
	if err != nil {
		return nil, err
	}
	flat, err := filepath.Glob(filepath.Join(dir, pattern))
	return append(nested, flat...), err
}

func threadIndexPath() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "jumpmux", "history.json"), nil
}

func loadThreadIndexLocked() {
	if threadIndex.loaded {
		return
	}
	threadIndex.loaded, threadIndex.records = true, map[string]threadRecord{}
	if path, err := threadIndexPath(); err == nil {
		if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &threadIndex.records) != nil {
			threadIndex.records = map[string]threadRecord{}
		}
	}
}

// saveThreadIndexLocked writes the index readable only by the user, since it
// holds prompts and replies.
func saveThreadIndexLocked() {
	data, err := json.Marshal(threadIndex.records)
	path, pathErr := threadIndexPath()
	if err != nil || pathErr != nil || os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	_ = atomicWrite(path, data, 0o600)
	threadIndex.dirty = false
}

// listThreads returns every Pi session, newest first, with the ones only atuin
// has. A new or changed file is read at its start at once; the full read runs in
// the background, so indexing reports true until the names, replies, and counts
// are complete.
func listThreads() (threads []item, indexing bool, err error) {
	files, err := threadFiles("*.jsonl")
	if err != nil {
		return nil, false, err
	}
	config, err := loadConfig()
	if err != nil {
		return nil, false, err
	}
	threadIndex.Lock()
	loadThreadIndexLocked()
	seen := make(map[string]bool, len(files))
	var stale []string
	for _, path := range files {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		seen[path] = true
		record, ok := threadIndex.records[path]
		outdated := ok && record.Schema != threadSchema
		if !ok || outdated || record.Size != info.Size() || !record.Modified.Equal(info.ModTime()) {
			// A session file only grows, so a longer one continues from Offset.
			if !ok || outdated || record.Offset == 0 || info.Size() < record.Size {
				record = readThreadStart(path)
			}
			record.Size, record.Modified, record.Full, record.Schema = info.Size(), info.ModTime(), false, threadSchema
			threadIndex.records[path], threadIndex.dirty = record, true
		}
		if !record.Full {
			stale = append(stale, path)
		}
	}
	for path := range threadIndex.records {
		if !seen[path] {
			delete(threadIndex.records, path)
			threadIndex.dirty = true
		}
	}
	if len(stale) > 0 && !threadIndex.indexing {
		threadIndex.indexing = true
		go indexThreads(stale)
	}
	indexing = threadIndex.indexing
	// history.exclude hides sessions by folder or title, such as scheduled bot runs.
	excluded := func(record threadRecord) bool {
		return sessionExcluded(config.historyExclude, record.Cwd) || sessionExcluded(config.historyExclude, cmp.Or(record.Name, record.Prompt))
	}
	threads = make([]item, 0, len(threadIndex.records))
	listed := make(map[string]bool, len(threadIndex.records))
	for path, record := range threadIndex.records {
		listed[record.ID] = true
		if record.ID == "" || excluded(record) {
			continue
		}
		threads = append(threads, threadItem(path, record))
	}
	if threadIndex.dirty && !threadIndex.indexing {
		saveThreadIndexLocked()
	}
	threadIndex.Unlock()
	synced, pending := listSyncedThreads()
	indexing = indexing || pending
	for _, thread := range synced {
		if !listed[thread.agentSessionID] && !excluded(thread.thread) {
			listed[thread.agentSessionID] = true
			threads = append(threads, thread)
		}
	}
	slices.SortFunc(threads, func(a, b item) int {
		if order := b.updated.Compare(a.updated); order != 0 {
			return order
		}
		return strings.Compare(a.target, b.target)
	})
	return threads, indexing, nil
}

// threadProject is a History row's project name, as indexed when it is known.
func threadProject(thread item) string {
	if thread.thread.project != "" && thread.thread.Cwd == thread.cwd {
		return thread.thread.project
	}
	return agentProject(thread)
}

func threadItem(path string, record threadRecord) item {
	title := record.Name
	if title == "" {
		title = record.Prompt
	}
	record.search = strings.ToLower(record.Name + "\n" + record.Prompt + "\n" + record.Reply + "\n" + record.Cwd + "\n" + record.ID)
	record.searchTitle = strings.ToLower(title)
	record.project = agentProject(item{cwd: record.Cwd})
	return item{kind: "thread", target: path, cwd: record.Cwd, title: title, updated: record.Modified, agentSessionID: record.ID, thread: record}
}

// indexThreads reads the stale files in full, newest first, and saves as it
// goes, so a dashboard closed midway keeps what was read.
func indexThreads(paths []string) {
	slices.Sort(paths)
	slices.Reverse(paths)
	for index, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		threadIndex.Lock()
		base := threadIndex.records[path]
		threadIndex.Unlock()
		full := readThreadFull(path, base)
		full.Size, full.Modified, full.Full, full.Schema = info.Size(), info.ModTime(), true, threadSchema
		threadIndex.Lock()
		threadIndex.records[path], threadIndex.dirty = full, true
		if index%50 == 49 {
			saveThreadIndexLocked()
		}
		threadIndex.Unlock()
	}
	threadIndex.Lock()
	saveThreadIndexLocked()
	threadIndex.indexing = false
	threadIndex.Unlock()
}

type threadEntry struct {
	Type          string    `json:"type"`
	ID            string    `json:"id"`
	Cwd           string    `json:"cwd"`
	Timestamp     time.Time `json:"timestamp"`
	ParentSession string    `json:"parentSession"`
	Name          string    `json:"name"`
	ModelID       string    `json:"modelId"`
	Provider      string    `json:"provider"`
	Message       struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// text joins the text parts of a message, leaving out thinking and tool calls.
func (e threadEntry) text() string {
	var text string
	if json.Unmarshal(e.Message.Content, &text) == nil {
		return text
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(e.Message.Content, &parts) != nil {
		return ""
	}
	var texts []string
	for _, part := range parts {
		if part.Type == "text" && strings.TrimSpace(part.Text) != "" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// readThreadStart reads the header and the first prompt, which sit in the
// first lines of a session file.
func readThreadStart(path string) threadRecord {
	var record threadRecord
	file, err := os.Open(path)
	if err != nil {
		return record
	}
	defer func() { _ = file.Close() }()
	reader := bufio.NewReader(io.LimitReader(file, 2<<20))
	for range 64 {
		line, err := reader.ReadBytes('\n')
		record.apply(line)
		if (record.Prompt != "" && record.ID != "") || err != nil {
			break
		}
	}
	record.Messages = 0
	return record
}

// readThreadFull reads a session file line by line, from base.Offset when the
// file grew since the last read. Only lines that can matter are decoded; tool
// results, most of a file, are skipped by their start.
func readThreadFull(path string, base threadRecord) threadRecord {
	record := base
	if record.Offset == 0 {
		record = threadRecord{}
	}
	file, err := os.Open(path)
	if err != nil {
		return record
	}
	defer func() { _ = file.Close() }()
	if _, err := file.Seek(record.Offset, io.SeekStart); err != nil {
		return base
	}
	reader := bufio.NewReaderSize(file, 256<<10)
	var line []byte
	var length int64
	for {
		chunk, err := reader.ReadSlice('\n')
		length += int64(len(chunk))
		if len(line)+len(chunk) <= threadLineLimit {
			line = append(line, chunk...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		// A last line without its newline is still being written; read it next time.
		if err != nil {
			break
		}
		record.apply(line)
		record.Offset += length
		line, length = line[:0], 0
	}
	return record
}

var (
	threadUserRole      = []byte(`"message":{"role":"user"`)
	threadAssistantRole = []byte(`"message":{"role":"assistant"`)
	threadTextPart      = []byte(`"type":"text"`)
)

// apply folds one session line into the record.
func (r *threadRecord) apply(line []byte) {
	head := line[:min(len(line), 400)]
	switch {
	case bytes.HasPrefix(head, []byte(`{"type":"session`)), bytes.HasPrefix(head, []byte(`{"type":"model_change"`)):
	case bytes.Contains(head, threadUserRole):
		r.Messages++
		if r.Prompt != "" {
			return
		}
	case bytes.Contains(head, threadAssistantRole):
		r.Messages++
		if tokens := lineTotalTokens(line); tokens > 0 {
			r.Tokens = tokens
		}
		// A reply with only thinking or tool calls is not where the work stopped.
		if !bytes.Contains(line, threadTextPart) {
			return
		}
	default:
		return
	}
	var entry threadEntry
	if json.Unmarshal(bytes.TrimSpace(line), &entry) != nil {
		return
	}
	switch {
	case entry.Type == "session":
		r.ID, r.Cwd, r.Started, r.Parent = entry.ID, entry.Cwd, entry.Timestamp, entry.ParentSession
	case entry.Type == "session_info":
		r.Name = strings.TrimSpace(entry.Name)
	case entry.Type == "model_change":
		r.Model, r.Provider = entry.ModelID, entry.Provider
	case entry.Type == "message" && entry.Message.Role == "user" && r.Prompt == "":
		r.Prompt = promptTitle(entry.text())
	case entry.Type == "message" && entry.Message.Role == "assistant":
		if reply := strings.Join(strings.Fields(entry.text()), " "); reply != "" {
			r.Reply = ansi.Truncate(reply, threadReplyLimit, "…")
		}
	}
}

var threadUsage, threadTotalTokens = []byte(`"usage":`), []byte(`"totalTokens":`)

// lineTotalTokens reads usage.totalTokens from a reply without decoding its
// content, which may be megabytes of tool calls. Pi writes usage after the
// content, so the last usage object is the reply's own, not a tool argument.
func lineTotalTokens(line []byte) int {
	usage := bytes.LastIndex(line, threadUsage)
	if usage < 0 {
		return 0
	}
	index := bytes.Index(line[usage:], threadTotalTokens)
	if index < 0 {
		return 0
	}
	tokens := 0
	for _, digit := range bytes.TrimLeft(line[usage+index+len(threadTotalTokens):], " \t") {
		if digit < '0' || digit > '9' || tokens > 1<<40 {
			break
		}
		tokens = tokens*10 + int(digit-'0')
	}
	return tokens
}

// attachLiveThreads marks the threads a live agent has open, so opening one
// jumps to its pane and never starts a second copy.
func attachLiveThreads(threads, agents []item) {
	live := make(map[string]item, len(agents))
	for _, agent := range agents {
		if agent.agentSessionID != "" {
			live[agent.agentSessionID] = agent
		}
	}
	for index := range threads {
		agent, ok := live[threads[index].agentSessionID]
		if !ok {
			continue
		}
		thread := &threads[index]
		thread.status, thread.seen, thread.pane = agent.status, agent.seen, agent.pane
		thread.muxSessionID, thread.muxSessionName, thread.muxWindowID = agent.muxSessionID, agent.muxSessionName, agent.muxWindowID
		thread.muxWindowIndex, thread.muxWindowName, thread.paneIndex = agent.muxWindowIndex, agent.muxWindowName, agent.paneIndex
		if agent.updated.After(thread.updated) {
			thread.updated = agent.updated
		}
	}
}

// threadState names a thread's state in a word, so it reads without color.
func threadState(thread item) string {
	switch {
	case thread.pane != "" && thread.status == "question":
		return "ask"
	case thread.pane != "":
		return "live"
	case thread.thread.synced:
		return "sync"
	case thread.thread.Parent != "":
		return "fork"
	}
	return "-"
}

// openThread jumps to the pane of a live thread. A closed one resumes in a new
// window of its project's tmux session, or forks into a new session file. When
// needsRestore says so, restoreSyncedThread comes first.
func openThread(thread item, fork bool) error {
	// Look now: the row may be older than a pane that opened it.
	opened := func() (item, error) {
		if fork {
			return item{}, nil
		}
		return threadPane(thread.agentSessionID)
	}
	if pane, err := opened(); err != nil {
		return err
	} else if pane.pane != "" {
		return jumpTmuxPane(pane)
	}
	if _, err := os.Stat(thread.target); err != nil {
		return errors.New("session file is gone; refresh to update")
	}
	if info, err := os.Stat(thread.cwd); err != nil || !info.IsDir() {
		return fmt.Errorf("%s no longer exists; Pi resumes a session in its folder", safeText(compactHome(thread.cwd)))
	}
	config, err := loadConfig()
	if err != nil {
		return err
	}
	root := thread.cwd
	if primary, err := primaryWorktree(thread.cwd); err == nil {
		root = primary
	}
	launch := agentLaunch{}
	if launch.sessionID, launch.session, err = projectSession(root); err != nil {
		return err
	}
	// Another jumpmux may be opening the same session, so look again and start
	// Pi in one step.
	var pane item
	err = withAgentLock("open", "", func() error {
		if pane, err = opened(); err != nil || pane.pane != "" {
			return err
		}
		return startThread(thread, fork, config.agentCommand[0], &launch)
	})
	if err != nil {
		return err
	}
	if pane.pane != "" {
		return jumpTmuxPane(pane)
	}
	return openAgentWindow(launch)
}

// threadPane finds the pane that has a session open: a live agent, or a pane
// jumpmux opened for it whose Pi has not reported yet. It is empty when none has.
func threadPane(id string) (item, error) {
	if id == "" {
		return item{}, nil
	}
	invalidateTmuxPaneCache()
	agents, err := listLiveAgents()
	if err != nil {
		return item{}, err
	}
	reported := make(map[string]bool, len(agents))
	for _, agent := range agents {
		if agent.agentSessionID == id {
			return agent, nil
		}
		reported[agent.pane] = true
	}
	output, err := tmuxOutput("list-panes", "-a", "-F", strings.Join([]string{"#{pane_id}", "#{window_id}", "#{session_id}", "#{@jumpmux_thread}"}, tmuxFieldSeparator))
	if err != nil && !tmuxUnavailable(err) {
		return item{}, err
	}
	for _, line := range strings.Split(output, "\n") {
		parts := strings.SplitN(line, tmuxFieldSeparator, 4)
		// A Pi that reported another session has moved on from this one.
		if len(parts) == 4 && parts[3] == id && !reported[parts[0]] {
			return item{pane: parts[0], muxWindowID: parts[1], muxSessionID: parts[2]}, nil
		}
	}
	return item{}, nil
}

// startThread opens a window that runs Pi on the thread's file.
func startThread(thread item, fork bool, agent string, launch *agentLaunch) error {
	flag := "--session"
	if fork {
		flag = "--fork"
	}
	id, err := writeAgentLaunch(thread.cwd, []string{agent, flag, thread.target}, "", "", launch.session)
	if err != nil {
		return err
	}
	name := tmuxSessionName(ansi.Truncate(cmp.Or(strings.TrimSpace(safeText(thread.title)), "pi"), 24, ""))
	args := append([]string{"new-window", "-d", "-P", "-F", "#{window_id}\t#{pane_id}", "-t", launch.sessionID + ":", "-n", tmuxLiteral(name), "-c", tmuxLiteral(thread.cwd)}, agentPaneCommand(id)...)
	output, err := tmuxOutput(args...)
	if err != nil {
		removeAgentLaunch(id)
		return err
	}
	parts := strings.Split(strings.TrimSpace(output), "\t")
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "@") || !validTmuxPaneID(parts[1]) {
		return errors.New("tmux returned an invalid window")
	}
	launch.windowID, launch.pane = parts[0], parts[1]
	invalidateTmuxPaneCache()
	if !fork {
		// agentPaneCommand removes the mark when Pi ends. Pi runs without it too.
		_, _ = tmuxOutput("set-option", "-p", "-t", launch.pane, "@jumpmux_thread", thread.agentSessionID)
	}
	return nil
}

// threadShortID is the start of the session ID, enough for jumpmux history
// open and pi --session in most cases.
func threadShortID(thread item) string {
	// The ID comes from a session file, so it may hold control characters.
	return ansi.Truncate(safeText(thread.agentSessionID), 8, "")
}

// findThread picks the thread whose session ID starts with id.
func findThread(threads []item, id string) (item, error) {
	var matches []item
	for _, thread := range threads {
		if id != "" && strings.HasPrefix(thread.agentSessionID, id) {
			matches = append(matches, thread)
		}
	}
	switch len(matches) {
	case 0:
		return item{}, fmt.Errorf("session %q not found", id)
	case 1:
		return matches[0], nil
	}
	return item{}, fmt.Errorf("session ID %q matches %d sessions; use more of the ID", id, len(matches))
}

// runThreadCommand implements jumpmux thread. list prints one line per Pi
// session, newest first; open and fork take a session ID or a prefix of it.
func runThreadCommand(args []string) error {
	usage := errors.New("usage: jumpmux history <list [--json]|open <id>|fork <id>>")
	if len(args) == 0 {
		return usage
	}
	threads, _, err := listThreads()
	if err != nil {
		return err
	}
	// The full ID of a local session needs no answer from atuin.
	if !slices.ContainsFunc(threads, func(thread item) bool {
		return len(args) == 2 && thread.agentSessionID == args[1] && !thread.thread.synced
	}) {
		waitSyncedThreads()
		if err := syncedThreadsError(); err != nil {
			fmt.Fprintln(os.Stderr, "jumpmux: synced sessions are missing:", err)
		}
		if threads, _, err = listThreads(); err != nil {
			return err
		}
	}
	if agents, err := listLiveAgents(); err == nil {
		attachLiveThreads(threads, agents)
	}
	switch {
	case args[0] == "list" && len(args) == 1:
		for _, thread := range threads {
			fmt.Printf("%-8s %-5s %-10s %s  %s\n", threadShortID(thread), threadState(thread), relativeAge(thread.updated), ansi.Truncate(cmp.Or(safeText(thread.title), "(no prompt yet)"), 60, "…"), safeText(compactHome(thread.cwd)))
		}
		return nil
	case args[0] == "list" && len(args) == 2 && args[1] == "--json":
		type entry struct {
			ID       string    `json:"id"`
			Name     string    `json:"name"`
			Path     string    `json:"path"`
			File     string    `json:"file"`
			State    string    `json:"state"`
			Updated  time.Time `json:"updated"`
			Prompt   string    `json:"prompt,omitempty"`
			Reply    string    `json:"last_reply,omitempty"`
			Model    string    `json:"model,omitempty"`
			Messages int       `json:"messages,omitempty"`
			Parent   string    `json:"parent,omitempty"`
			Pane     string    `json:"pane,omitempty"`
		}
		entries := make([]entry, 0, len(threads))
		for _, thread := range threads {
			record, file := thread.thread, thread.target
			if record.synced {
				file = ""
			}
			entries = append(entries, entry{ID: record.ID, Name: thread.title, Path: thread.cwd, File: file, State: threadState(thread), Updated: thread.updated, Prompt: record.Prompt, Reply: record.Reply, Model: record.Model, Messages: record.Messages, Parent: record.Parent, Pane: thread.pane})
		}
		return json.NewEncoder(os.Stdout).Encode(entries)
	case (args[0] == "open" || args[0] == "fork") && len(args) == 2:
		thread, err := findThread(threads, args[1])
		if err != nil {
			return err
		}
		if needsRestore(thread, args[0] == "fork") {
			if thread, err = restoreSyncedThread(context.Background(), thread); err != nil {
				return err
			}
		}
		return openThread(thread, args[0] == "fork")
	}
	return usage
}

var modelWindows struct {
	sync.Once
	byModel map[string]int // "provider/id" and "id"
}

// modelWindow is a model's context window from Pi's model catalog, or 0 when
// the catalog or the model is unknown. The catalog is read once per run.
func modelWindow(provider, id string) int {
	modelWindows.Do(func() {
		modelWindows.byModel = map[string]int{}
		dir := os.Getenv("PI_CODING_AGENT_DIR")
		if !filepath.IsAbs(dir) {
			home, err := os.UserHomeDir()
			if err != nil {
				return
			}
			dir = filepath.Join(home, ".pi", "agent")
		}
		data, err := os.ReadFile(filepath.Join(dir, "models-store.json"))
		if err != nil {
			return
		}
		var store map[string]struct {
			Models []struct {
				ID            string `json:"id"`
				ContextWindow int    `json:"contextWindow"`
			} `json:"models"`
		}
		if json.Unmarshal(data, &store) != nil {
			return
		}
		// An id listed by providers with different windows has no id-only
		// answer; -1 marks it, so the result never depends on map order.
		for name, entry := range store {
			for _, model := range entry.Models {
				if model.ContextWindow <= 0 {
					continue
				}
				modelWindows.byModel[name+"/"+model.ID] = model.ContextWindow
				if known, ok := modelWindows.byModel[model.ID]; !ok {
					modelWindows.byModel[model.ID] = model.ContextWindow
				} else if known != model.ContextWindow {
					modelWindows.byModel[model.ID] = -1
				}
			}
		}
	})
	if window := modelWindows.byModel[provider+"/"+id]; window > 0 {
		return window
	}
	return max(0, modelWindows.byModel[id])
}

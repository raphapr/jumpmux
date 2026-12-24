package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"
)

const (
	syncedThreadsPeriod  = 30 * time.Second
	syncedThreadsTimeout = 5 * time.Second
	// Restoring writes the whole session file, which can be tens of megabytes.
	syncedRestoreTimeout = time.Minute
)

// atuinBinary is a variable so tests never list the user's own threads.
var atuinBinary = "atuin"

// syncedThreadID keeps an ID from a synced record safe as an argument and in a
// glob pattern. It allows what pi --session-id does.
var syncedThreadID = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]*$`)

var syncedThreads struct {
	sync.Mutex
	read  time.Time
	items []item
	err   error
	// loading is closed when the read in progress ends; nil when none is.
	loading chan struct{}
}

type atuinThread struct {
	Harness      string    `json:"harness"`
	SessionID    string    `json:"session_id"`
	Cwd          string    `json:"cwd"`
	Model        string    `json:"model"`
	Updated      time.Time `json:"updated_at"`
	MessageCount int       `json:"message_count"`
	Title        string    `json:"title"`
	Preview      string    `json:"preview"`
	LastReply    string    `json:"last_reply"`
	ParentKind   string    `json:"parent_kind"`
	Parent       struct {
		SessionID string `json:"session_id"`
	} `json:"parent"`
}

// listSyncedThreads returns the Pi threads atuin holds, from every machine it
// syncs, as last read. It never waits: a due read runs in the background, and
// pending reports that the first one has not finished.
func listSyncedThreads() (threads []item, pending bool) {
	syncedThreads.Lock()
	defer syncedThreads.Unlock()
	if syncedThreads.loading == nil && (syncedThreads.read.IsZero() || time.Since(syncedThreads.read) >= syncedThreadsPeriod) {
		done := make(chan struct{})
		syncedThreads.loading = done
		go func() {
			items, err := readSyncedThreads()
			syncedThreads.Lock()
			defer syncedThreads.Unlock()
			// A failed read keeps the last list.
			if err == nil {
				syncedThreads.items = items
			}
			syncedThreads.read, syncedThreads.err, syncedThreads.loading = time.Now(), err, nil
			close(done)
		}()
	}
	return syncedThreads.items, syncedThreads.read.IsZero()
}

// waitSyncedThreads waits for the read in progress, for the CLI, which lists once.
func waitSyncedThreads() {
	syncedThreads.Lock()
	loading := syncedThreads.loading
	syncedThreads.Unlock()
	if loading != nil {
		<-loading
	}
}

// syncedThreadsError is why the last read failed, or nil.
func syncedThreadsError() error {
	syncedThreads.Lock()
	defer syncedThreads.Unlock()
	return syncedThreads.err
}

func readSyncedThreads() ([]item, error) {
	if _, err := exec.LookPath(atuinBinary); err != nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), syncedThreadsTimeout)
	defer cancel()
	output, err := boundedCommand(ctx, atuinBinary, "threads", "list", "--style", "ndjson").Output()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return nil, fmt.Errorf("atuin did not answer within %s", syncedThreadsTimeout)
	case errors.As(err, &exit) && bytes.Contains(exit.Stderr, []byte("unrecognized subcommand")):
		// This atuin is too old to have threads.
		return nil, nil
	case errors.As(err, &exit) && safeText(string(exit.Stderr)) != "":
		return nil, fmt.Errorf("atuin threads list: %s", safeText(string(exit.Stderr)))
	case err != nil:
		return nil, fmt.Errorf("atuin threads list: %w", err)
	}
	return parseSyncedThreads(output), nil
}

func parseSyncedThreads(output []byte) []item {
	var items []item
	for line := range bytes.Lines(output) {
		var thread atuinThread
		if json.Unmarshal(line, &thread) != nil || thread.Harness != "pi" || !syncedThreadID.MatchString(thread.SessionID) || !filepath.IsAbs(thread.Cwd) {
			continue
		}
		// atuin does not resume a subagent, and one message has no answer to resume from.
		if thread.ParentKind == "subagent" || thread.MessageCount <= 1 {
			continue
		}
		items = append(items, threadItem(syncedTarget(thread.SessionID), threadRecord{
			ID:       thread.SessionID,
			Cwd:      thread.Cwd,
			Parent:   thread.Parent.SessionID,
			Modified: thread.Updated,
			Name:     strings.TrimSpace(thread.Title),
			Prompt:   promptTitle(thread.Preview),
			Reply:    ansi.Truncate(strings.Join(strings.Fields(thread.LastReply), " "), threadReplyLimit, "…"),
			Model:    thread.Model,
			synced:   true,
		}))
	}
	return items
}

// syncedTarget is the target of a synced row, which has no file yet.
func syncedTarget(id string) string { return "atuin:" + id }

// needsRestore reports whether opening the thread must write its file first. A
// live one is jumped to instead, unless it is forked.
func needsRestore(thread item, fork bool) bool {
	return thread.thread.synced && (fork || thread.pane == "")
}

// restoreSyncedThread has atuin write the session file of a synced thread and
// returns the thread as a local one. A file that is already here is used as it is.
func restoreSyncedThread(ctx context.Context, thread item) (item, error) {
	if info, err := os.Stat(thread.cwd); err != nil || !info.IsDir() {
		return thread, fmt.Errorf("%s is not on this machine; Pi resumes a session in its folder", safeText(compactHome(thread.cwd)))
	}
	path, err := threadFile(thread.agentSessionID)
	if err != nil {
		return thread, err
	}
	if path == "" {
		if path, err = writeSyncedThread(ctx, thread); err != nil {
			return thread, err
		}
	}
	thread.target, thread.thread.synced = path, false
	return thread, nil
}

func writeSyncedThread(ctx context.Context, thread item) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, syncedRestoreTimeout)
	defer cancel()
	// --print writes the file and prints the command instead of starting Pi.
	command := boundedCommand(ctx, atuinBinary, "threads", "resume", "--print", thread.agentSessionID)
	// Without a terminal atuin fails with the reason where it would open its picker.
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if output, err := command.CombinedOutput(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("atuin did not restore the session within %s", syncedRestoreTimeout)
		}
		if message := safeText(string(output)); message != "" {
			return "", fmt.Errorf("atuin could not restore the session: %s", message)
		}
		return "", fmt.Errorf("atuin could not restore the session: %w", err)
	}
	path, err := threadFile(thread.agentSessionID)
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", errors.New("atuin wrote no session file in Pi's sessions folder")
	}
	// The file's time is the session's age, so it must not read as new.
	if updated := thread.thread.Modified; !updated.IsZero() {
		_ = os.Chtimes(path, updated, updated)
	}
	return path, nil
}

// threadFile finds the session file of id, or "" when it is not on this
// machine. The header decides: a name can end in another session's ID, and a
// file cut short has no header.
func threadFile(id string) (string, error) {
	files, err := threadFiles("*_" + id + ".jsonl")
	for _, path := range files {
		if readThreadStart(path).ID == id {
			return path, nil
		}
	}
	return "", err
}

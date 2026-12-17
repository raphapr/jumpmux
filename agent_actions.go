package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

var errAgentAsking = errors.New("this agent shows a question; press Enter to answer it in its pane")

// reviewComment is a note on one line of the diff view. removed marks a line
// number of the old file.
type reviewComment struct {
	file    string
	line    int
	removed bool
	text    string
}

// beginQuickPrompt opens the one-line message for an agent. An open question
// is refused: its keys belong to the question dialog, not to a new message.
func (m *dashboardModel) beginQuickPrompt(agent item) tea.Cmd {
	if agent.status == "question" {
		m.err = errAgentAsking
		return nil
	}
	m.action, m.actionTarget, m.err = actionQuickPrompt, agent, nil
	m.actionTextInput.SetValue("")
	m.lastClickTarget = ""
	return m.actionTextInput.Focus()
}

// sendAgentPrompt types one line into the agent's Pi and submits it. It reads
// tmux and the agent state again first, so the keys never reach a pane that
// now runs something else or shows a question.
func sendAgentPrompt(agent item, text string) error {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return errors.New("the message is empty")
	}
	return withTmuxWindowLock(agent.pane, func() error {
		panes, err := listTmuxPanes()
		if err != nil {
			return err
		}
		_, state, _, err := verifiedAgentState(agent.pane, agent.agentSessionID, panes)
		if err != nil {
			return err
		}
		if state.Status == "question" {
			return errAgentAsking
		}
		if err := typeIntoPane(agent.pane, text); err != nil {
			return err
		}
		_, err = tmuxOutput("send-keys", "-t", agent.pane, "Enter")
		return err
	})
}

// typeIntoPane types one line into a pane through a tmux buffer fed on stdin,
// so the text never shows in the process list or meets the argument size
// limit. The buffer is named for this process and pane, and deleted after.
func typeIntoPane(pane, text string) error {
	buffer := fmt.Sprintf("jumpmux-%d-%s", os.Getpid(), strings.TrimPrefix(pane, "%"))
	if err := tmuxLoadBuffer(text, "-b", buffer); err != nil {
		return err
	}
	if _, err := tmuxOutput("paste-buffer", "-d", "-b", buffer, "-t", pane); err != nil {
		_, _ = tmuxOutput("delete-buffer", "-b", buffer)
		return err
	}
	return nil
}

// copyToTmux puts text in a tmux buffer and, where tmux can reach it, the system clipboard.
func copyToTmux(text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("nothing to copy")
	}
	// Stdin, not an argument: a reply can pass Linux's 128 KiB argument cap, and
	// arguments show in the process list. -w needs tmux 3.2; older versions
	// still fill the buffer.
	if err := tmuxLoadBuffer(text, "-w"); err != nil {
		return tmuxLoadBuffer(text)
	}
	return nil
}

func tmuxLoadBuffer(text string, flags ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	command := boundedCommand(ctx, "tmux", append(append([]string{"load-buffer"}, flags...), "-")...)
	command.Stdin = strings.NewReader(text)
	if output, err := command.CombinedOutput(); err != nil {
		if message := strings.TrimSpace(string(output)); message != "" {
			return fmt.Errorf("tmux load-buffer: %s", message)
		}
		return fmt.Errorf("tmux load-buffer: %w", err)
	}
	return nil
}

// readLastReply returns the full last reply; the History index keeps only its start.
func readLastReply(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	reader := bufio.NewReaderSize(file, 256<<10)
	reply := ""
	for {
		line, err := reader.ReadBytes('\n')
		if bytes.Contains(line[:min(len(line), 400)], threadAssistantRole) && bytes.Contains(line, threadTextPart) {
			var entry threadEntry
			if json.Unmarshal(bytes.TrimSpace(line), &entry) == nil {
				if text := strings.TrimSpace(entry.text()); text != "" {
					reply = text
				}
			}
		}
		if err != nil {
			break
		}
	}
	if reply == "" {
		return "", errors.New("this session has no reply yet")
	}
	return reply, nil
}

type copyChoice struct{ key, label string }

var copyChoices = []copyChoice{{"y", "last reply"}, {"i", "session ID"}, {"d", "path"}, {"b", "branch"}}

// handleAgentActionKey runs the message prompt, the copy menu, and the review comment prompt.
func (m dashboardModel) handleAgentActionKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	cancel := func() (tea.Model, tea.Cmd) {
		m.action, m.actionTarget = actionNone, item{}
		m.actionTextInput.SetValue("")
		m.actionTextInput.Blur()
		cmd := m.resumeRefreshes()
		return m, cmd
	}
	switch m.action {
	case actionCopy:
		target := m.actionTarget
		var value func() (string, error)
		label := ""
		switch key {
		case "y":
			thread, ok := m.agentThread(target)
			if !ok {
				m.err = errors.New("the session file of this agent is not listed yet")
				return cancel()
			}
			label, value = "the last reply", func() (string, error) { return readLastReply(thread.target) }
		case "i":
			label, value = "the session ID", func() (string, error) { return target.agentSessionID, nil }
		case "d":
			label, value = "the path", func() (string, error) { return target.cwd, nil }
		case "b":
			branch := m.gitItem(target).branch
			label, value = "the branch", func() (string, error) { return branch, nil }
		default:
			return cancel()
		}
		m.action = actionRunning
		return m, func() tea.Msg {
			text, err := value()
			if err == nil {
				err = copyToTmux(text)
			}
			return worktreeActionMsg{action: actionCopy, notice: "Copied " + label, err: err}
		}
	case actionQuickPrompt, actionReviewComment:
		switch key {
		case "esc":
			return cancel()
		case "enter":
			value := strings.TrimSpace(m.actionTextInput.Value())
			if value == "" {
				return m, nil
			}
			if m.action == actionReviewComment {
				if file, line, removed, ok := diffLineRef(m.preview.lines, m.reviewCursor); ok {
					m.reviewComments = append(m.reviewComments, reviewComment{file: file, line: line, removed: removed, text: value})
					m.setNotice(fmt.Sprintf("Comment %d saved; C sends them", len(m.reviewComments)))
				}
				m.reviewPick = false
				return cancel()
			}
			target := m.actionTarget
			m.action = actionRunning
			m.actionTextInput.Blur()
			return m, func() tea.Msg {
				return worktreeActionMsg{action: actionQuickPrompt, notice: "Sent to " + paneLocation(target), err: sendAgentPrompt(target, value)}
			}
		}
		var command tea.Cmd
		m.actionTextInput, command = m.actionTextInput.Update(msg)
		return m, command
	}
	return m, nil
}

// diffPath reads the path of a ---/+++ header. Git C-quotes unusual names,
// as in "b/caf\303\251.go", and ends a name that holds a space with a tab.
func diffPath(header, prefix string) string {
	name := strings.TrimSuffix(header, "\t")
	if strings.HasPrefix(name, `"`) {
		if unquoted, err := strconv.Unquote(name); err == nil {
			name = unquoted
		}
	}
	return strings.TrimPrefix(name, prefix)
}

// diffLineRef names the file and line of a diff line: the new file's line for
// an added or unchanged line, the old file's for a removed one. Headers and
// lines outside a hunk have none.
func diffLineRef(lines []string, index int) (file string, line int, removed, ok bool) {
	if index < 0 || index >= len(lines) {
		return "", 0, false, false
	}
	oldFile, oldLine, newLine, inHunk := "", 0, 0, false
	for position := 0; position <= index; position++ {
		text := lines[position]
		switch {
		case strings.HasPrefix(text, "diff --git "):
			file, oldFile, inHunk = "", "", false
		case !inHunk && strings.HasPrefix(text, "--- "):
			oldFile = diffPath(strings.TrimPrefix(text, "--- "), "a/")
		case !inHunk && strings.HasPrefix(text, "+++ "):
			if file = diffPath(strings.TrimPrefix(text, "+++ "), "b/"); file == "/dev/null" {
				file = oldFile
			}
		case strings.HasPrefix(text, "@@ "):
			// "@@ -12,7 +14,9 @@": the numbers after - and + start the hunk.
			fields := strings.Fields(text)
			if len(fields) < 3 {
				inHunk = false
				continue
			}
			oldStart, oldErr := strconv.Atoi(strings.SplitN(strings.TrimPrefix(fields[1], "-"), ",", 2)[0])
			newStart, newErr := strconv.Atoi(strings.SplitN(strings.TrimPrefix(fields[2], "+"), ",", 2)[0])
			oldLine, newLine, inHunk = oldStart, newStart, oldErr == nil && newErr == nil
		case inHunk && position == index:
			switch {
			case strings.HasPrefix(text, "-"):
				// A removed line's number counts in the old file, which a rename names apart.
				if oldFile != "" && oldFile != "/dev/null" {
					file = oldFile
				}
				return file, oldLine, true, file != ""
			case strings.HasPrefix(text, "+"), strings.HasPrefix(text, " "):
				return file, newLine, false, file != ""
			}
			return "", 0, false, false
		case inHunk && strings.HasPrefix(text, "-"):
			oldLine++
		case inHunk && strings.HasPrefix(text, "+"):
			newLine++
		case inHunk && strings.HasPrefix(text, " "):
			oldLine++
			newLine++
		case inHunk && !strings.HasPrefix(text, `\`):
			// Anything else, such as the "Untracked files:" list, ends the hunk.
			inHunk = false
		}
	}
	return "", 0, false, false
}

// reviewPrompt joins the comments into one line, since a newline typed into
// Pi would submit the message early.
func reviewPrompt(comments []reviewComment) string {
	parts := make([]string, len(comments))
	for index, comment := range comments {
		side := ""
		if comment.removed {
			side = " (removed line)"
		}
		parts[index] = fmt.Sprintf("(%d) %s:%d%s: %s", index+1, comment.file, comment.line, side, strings.Join(strings.Fields(comment.text), " "))
	}
	return "Review comments on your changes. Address each one: " + strings.Join(parts, " ")
}

// beginReviewPick puts a cursor on the first visible diff line for Enter to comment.
func (m *dashboardModel) beginReviewPick() {
	if m.loading || len(m.preview.lines) == 0 {
		return
	}
	m.err = nil
	m.reviewPick, m.panelFocus = true, panelLeft
	m.reviewCursor = max(0, min(len(m.preview.lines)-1, m.clampDiffOffset(m.diffOff, m.preview.lines)))
}

func (m dashboardModel) handleReviewPickKey(key string) (tea.Model, tea.Cmd) {
	move := func(delta int) {
		m.reviewCursor = max(0, min(len(m.preview.lines)-1, m.reviewCursor+delta))
		visible := m.diffVisibleHeight()
		offset := m.clampDiffOffset(m.diffOff, m.preview.lines)
		if m.reviewCursor < offset {
			offset = m.reviewCursor
		} else if m.reviewCursor >= offset+visible {
			offset = m.reviewCursor - visible + 1
		}
		m.diffOff = m.clampDiffOffset(offset, m.preview.lines)
	}
	switch key {
	case "esc", "q", "c":
		m.reviewPick = false
	case "j", "down":
		move(1)
	case "k", "up":
		move(-1)
	case "ctrl+d", "pgdown":
		move(m.diffVisibleHeight() / 2)
	case "ctrl+u", "pgup":
		move(-m.diffVisibleHeight() / 2)
	case "g", "home":
		move(-len(m.preview.lines))
	case "G", "end":
		move(len(m.preview.lines))
	case "enter":
		if _, _, _, ok := diffLineRef(m.preview.lines, m.reviewCursor); !ok {
			return m, nil
		}
		m.action = actionReviewComment
		m.actionTextInput.SetValue("")
		return m, m.actionTextInput.Focus()
	}
	return m, nil
}

// reviewAgent is the selected agent, or the first agent of the selected worktree.
func reviewAgent(selected item) (item, bool) {
	switch {
	case selected.kind == "session":
		return selected, true
	case selected.kind == "worktree" && len(selected.agents) > 0:
		return selected.agents[0], true
	}
	return item{}, false
}

// sendReview sends every saved comment to the agent as one message.
func (m dashboardModel) sendReview() (tea.Model, tea.Cmd) {
	selected, _ := m.selected()
	agent, ok := reviewAgent(selected)
	switch {
	case len(m.reviewComments) == 0:
		m.err = errors.New("no comments yet; press c, choose a line, and press Enter")
		return m, nil
	case selected.target != m.reviewTarget:
		// A refresh moved the cursor off the reviewed row; never send to its neighbor.
		m.err = errors.New("the reviewed row is gone; the comments stay")
		return m, nil
	case !ok:
		m.err = errors.New("no agent runs in this worktree; the comments stay")
		return m, nil
	case agent.agentSessionID != m.reviewSession:
		// The pane now runs another Pi session, which never saw this diff.
		m.err = errors.New("the agent switched to another Pi session; the comments stay")
		return m, nil
	}
	prompt, count := reviewPrompt(m.reviewComments), len(m.reviewComments)
	m.action, m.err = actionRunning, nil
	return m, func() tea.Msg {
		return worktreeActionMsg{action: actionReviewComment, notice: fmt.Sprintf("Sent %d comments to %s", count, paneLocation(agent)), err: sendAgentPrompt(agent, prompt)}
	}
}

// reviewFooter is the diff view's footer while a comment is chosen, typed, or
// sent; it is empty when the usual footer applies.
func (m dashboardModel) reviewFooter(width int) string {
	switch {
	case m.action == actionReviewComment:
		input := m.actionTextInput
		styleTextInput(&input)
		file, line, _, _ := diffLineRef(m.preview.lines, m.reviewCursor)
		prefix := "  " + textStyle.Render(ansi.Truncate(fmt.Sprintf("%s:%d: ", safeText(file), line), max(8, width/3), "…"))
		suffix := "  " + footerCommand("↵", "Save") + " " + footerCommand("Esc", "Cancel")
		input.Width = max(0, width-ansi.StringWidth(prefix)-ansi.StringWidth(suffix)-1)
		input.SetCursor(input.Position())
		return padANSI(prefix+input.View()+suffix, width)
	case m.action == actionRunning:
		return padANSI("  "+infoStyle.Render("Working…"), width)
	case m.reviewPick:
		where := mutedStyle.Render("no file line here")
		if file, line, _, ok := diffLineRef(m.preview.lines, m.reviewCursor); ok {
			where = textStyle.Render(ansi.Truncate(fmt.Sprintf("%s:%d", safeText(file), line), max(8, width/2), "…"))
		}
		return m.prioritizedFooterWithBase(width, []string{where, footerCommand("↵", "Comment"), footerCommand("j/k", "Line")}, []string{footerCommand("Esc", "Back")})
	case m.err != nil:
		return m.renderFooterError(width, m.err)
	case m.notice != "" && m.now.Before(m.noticeUntil):
		return padANSI("  "+successStyle.Render(dashboardIcon("󰄬", "OK")+" "+safeText(m.notice)), width)
	}
	return ""
}

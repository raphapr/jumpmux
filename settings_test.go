package main

import (
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestDashboardScope(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := saveScopeMode(scopeSession); err != nil {
		t.Fatal(err)
	}
	config, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if config.defaultScope != scopeSession {
		t.Fatalf("saved scope = %#v", config)
	}

	model := newDashboardForLaunch("/repo", "$1")
	// Scope follows the session ID, so a renamed launch session keeps its agents.
	model.allAgents = []item{
		{kind: "session", target: "%1", muxSessionID: "$1", muxSessionName: "renamed"},
		{kind: "session", target: "%2", muxSessionID: "$2", muxSessionName: "other"},
	}
	model.applyAgentScope()
	if len(model.agents) != 1 || model.agents[0].target != "%1" {
		t.Fatalf("session scope = %#v", model.agents)
	}

	// s alone no longer changes the scope; it is v s, in the view card.
	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	if got := updated.(dashboardModel); got.scope != scopeSession {
		t.Fatal("s changed the scope directly")
	}
	updated, _ = model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'v'}})
	if menu := updated.(dashboardModel); !menu.actionMenu || menu.menu != menuKindView {
		t.Fatal("v did not open the view card")
	}
	updated, _ = updated.(dashboardModel).Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	got := updated.(dashboardModel)
	config, err = loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got.scope != scopeAll || len(got.agents) != 2 || config.defaultScope != scopeAll {
		t.Fatalf("all scope = %s, agents = %#v", got.scope.label(), got.agents)
	}
}

func TestPerTabPreviewVisibility(t *testing.T) {
	model := newDashboard("/repo")
	model.width, model.height = 80, 20
	model.previewEnabled = [tabCount]bool{true, false, false}
	model.tab = tabTree
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main"}}
	if model.previewHeight() == 0 {
		t.Fatal("enabled Tree preview is hidden")
	}
	for _, tab := range []int{tabSessions, tabThreads} {
		model.tab = tab
		if model.previewHeight() != 0 || model.tableHeight() != model.contentHeight() || strings.Contains(ansi.Strip(model.View()), "── ") {
			t.Fatalf("disabled tab %d still renders a preview", tab)
		}
	}
}

func TestPreviewSize(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	model := newDashboard("/repo")
	model.width, model.height = 80, 33
	// On the Tree tab the size applies to the sheet a peek opens.
	model.worktrees = []item{{kind: "worktree", target: "/repo", cwd: "/repo", branch: "main"}}
	model.peek = true
	if model.previewSize != 50 || model.tableHeight() != 16 || model.previewHeight() != 15 {
		t.Fatalf("default split = %d%%, table=%d preview=%d", model.previewSize, model.tableHeight(), model.previewHeight())
	}

	updated, _ := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'+'}})
	model = updated.(dashboardModel)
	if model.previewSize != 60 || model.tableHeight() != 13 || model.previewHeight() != 18 || loadPreviewSize() != 60 {
		t.Fatalf("grown split = %d%%, table=%d preview=%d", model.previewSize, model.tableHeight(), model.previewHeight())
	}
	path, err := settingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("preview size mode: info=%v err=%v", info, err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{\"preview_size\":60}\n" {
		t.Fatalf("settings file: %q err=%v", data, err)
	}

	loaded := newDashboardForLaunch("/repo", "")
	if loaded.previewSize != 60 {
		t.Fatalf("persisted preview size = %d", loaded.previewSize)
	}
	updated, _ = loaded.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'-'}})
	if got := updated.(dashboardModel).previewSize; got != 50 {
		t.Fatalf("shrunk preview size = %d", got)
	}
}

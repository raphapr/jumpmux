package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
)

const (
	defaultPreviewSize = 50
	minPreviewSize     = 10
	maxPreviewSize     = 90
	previewSizeStep    = 10
)

// dashboardSettings is the view state jumpmux keeps between runs: the preview
// size, the Tree tab's board, density, order, filter, repository scope, and
// folded projects, and whether Sessions sorts by last attached.
type dashboardSettings struct {
	PreviewSize    int      `json:"preview_size"`
	Board          bool     `json:"board,omitempty"`
	Comfortable    bool     `json:"comfortable,omitempty"`
	ByActivity     bool     `json:"by_activity,omitempty"`
	Header         bool     `json:"header,omitempty"`
	Filter         treeLens `json:"filter,omitempty"`
	AllRepos       bool     `json:"all_repos,omitempty"`
	Folded         []string `json:"folded,omitempty"`
	SessionsRecent bool     `json:"sessions_recent,omitempty"`
}

func loadSettings() dashboardSettings {
	settings := dashboardSettings{PreviewSize: defaultPreviewSize}
	path, err := settingsPath()
	if err != nil {
		return settings
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &settings) != nil {
		return dashboardSettings{PreviewSize: defaultPreviewSize}
	}
	if !validPreviewSize(settings.PreviewSize) {
		settings.PreviewSize = defaultPreviewSize
	}
	settings.Filter = validLens(settings.Filter)
	return settings
}

func saveSettings(settings dashboardSettings) error {
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	path, err := settingsPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicWrite(path, append(data, '\n'), 0o600)
}

func loadPreviewSize() int { return loadSettings().PreviewSize }

func savePreviewSize(size int) error {
	settings := loadSettings()
	settings.PreviewSize = size
	return saveSettings(settings)
}

// saveView keeps the Tree tab's view for the next run.
func (m dashboardModel) saveView() error {
	settings := loadSettings()
	settings.Board, settings.Comfortable, settings.Filter, settings.AllRepos, settings.Folded = m.treeBoard, m.treeComfy, m.treeLens, m.worktreeScopeAll, nil
	settings.ByActivity, settings.SessionsRecent, settings.Header = m.treeByActivity, m.sessionSortRecent, m.treeHeader
	for target, closed := range m.treeClosed {
		if closed {
			settings.Folded = append(settings.Folded, target)
		}
	}
	slices.Sort(settings.Folded)
	return saveSettings(settings)
}

// applyView restores the Tree tab's view from the last run.
func (m *dashboardModel) applyView(settings dashboardSettings) {
	m.previewSize, m.treeBoard, m.treeComfy, m.treeLens = settings.PreviewSize, settings.Board, settings.Comfortable, settings.Filter
	m.worktreeScopeAll, m.treeByActivity, m.sessionSortRecent, m.treeHeader = settings.AllRepos, settings.ByActivity, settings.SessionsRecent, settings.Header
	m.treeClosed = map[string]bool{}
	for _, target := range settings.Folded {
		m.treeClosed[target] = true
	}
}

func validPreviewSize(size int) bool {
	return size >= minPreviewSize && size <= maxPreviewSize
}

func settingsPath() (string, error) {
	state, err := jumpmuxStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(state, "settings.json"), nil
}

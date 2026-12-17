package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

type jumpmuxConfig struct {
	theme            colorScheme
	defaultScope     scopeMode
	glyphs           glyphSet
	preview          [tabCount]bool
	agentCommand     []string
	agentNameCommand []string
	historyExclude   []*regexp.Regexp
}

type configFile struct {
	Theme        *string        `toml:"theme"`
	DefaultScope *string        `toml:"default_scope"`
	NerdFont     *bool          `toml:"nerdfont"`
	Glyphs       *string        `toml:"glyphs"`
	Preview      *previewConfig `toml:"preview"`
	Sessions     any            `toml:"sessions"`
	Agent        *agentConfig   `toml:"agent"`
	Columns      *columnsConfig `toml:"columns"`
	History      *historyConfig `toml:"history"`
}

type historyConfig struct {
	Exclude []string `toml:"exclude"`
}

// columnsConfig is still read so an older file loads; the Tree tab has fixed columns.
type columnsConfig struct {
	Agents    *[]string `toml:"agents"`
	Worktrees *[]string `toml:"worktrees"`
}

type agentConfig struct {
	Command     *[]string `toml:"command"`
	NameCommand *[]string `toml:"name_command"`
}

// previewConfig still reads agents and worktrees, the keys of the removed tabs.
type previewConfig struct {
	Agents    *bool `toml:"agents"`
	Worktrees *bool `toml:"worktrees"`
	Sessions  *bool `toml:"sessions"`
	History   *bool `toml:"history"`
	Tree      *bool `toml:"tree"`
}

func loadConfig() (jumpmuxConfig, error) {
	config := jumpmuxConfig{
		preview:          [tabCount]bool{true, true, true},
		agentCommand:     defaultAgentCommand,
		agentNameCommand: defaultAgentNameCommand,
	}
	path, err := configPath()
	if err != nil {
		return config, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, err
	}

	var file configFile
	decoder := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		var unknown *toml.StrictMissingError
		if !errors.As(err, &unknown) {
			// Name the failing line. An unquoted theme or scope otherwise reads as a number error.
			var decodeErr *toml.DecodeError
			if errors.As(err, &decodeErr) {
				row, _ := decodeErr.Position()
				if lines := strings.Split(string(data), "\n"); row >= 1 && row <= len(lines) {
					key, _, _ := strings.Cut(lines[row-1], "=")
					if key = strings.TrimSpace(key); key == "theme" || key == "default_scope" {
						return config, fmt.Errorf("%s:%d: %s must be a quoted TOML string", path, row, key)
					}
				}
				return config, fmt.Errorf("%s:%d: %w", path, row, err)
			}
			return config, fmt.Errorf("%s: %w", path, err)
		}
		for _, detail := range unknown.Errors {
			key := detail.Key()
			if len(key) > 0 && key[0] == "worktree_backend" {
				return config, fmt.Errorf("%s: worktree_backend is no longer supported; remove this setting", path)
			}
			if len(key) == 0 {
				continue
			}
			if key[0] == "agent" || key[0] == "agents" || key[0] == "preview" || key[0] == "columns" || key[0] == "history" {
				return config, fmt.Errorf("%s: %s uses unsupported %q", path, key[0], key[len(key)-1])
			}
			return config, fmt.Errorf("%s: uses unsupported %q", path, key[0])
		}
	}

	if file.Theme != nil {
		config.theme = colorSchemeFromSlug(*file.Theme)
		if config.theme.slug() != strings.ToLower(*file.Theme) {
			return config, fmt.Errorf("invalid theme %q", *file.Theme)
		}
	}
	if file.DefaultScope != nil {
		if *file.DefaultScope != scopeAll.label() && *file.DefaultScope != scopeSession.label() {
			return config, fmt.Errorf("invalid default_scope %q", *file.DefaultScope)
		}
		config.defaultScope = scopeModeFromLabel(*file.DefaultScope)
	}
	// glyphs wins; the older nerdfont key still picks Nerd icons or ASCII.
	switch {
	case file.Glyphs != nil:
		if config.glyphs, err = glyphSetFromLabel(*file.Glyphs); err != nil {
			return config, fmt.Errorf("%s: %w", path, err)
		}
	case file.NerdFont != nil && *file.NerdFont:
		config.glyphs = glyphsNerd
	case file.NerdFont != nil:
		config.glyphs = glyphsASCII
	}
	if file.Preview != nil {
		for tab, enabled := range map[int]*bool{tabTree: file.Preview.Tree, tabSessions: file.Preview.Sessions, tabThreads: file.Preview.History} {
			if enabled != nil {
				config.preview[tab] = *enabled
			}
		}
	}
	if file.History != nil {
		for _, pattern := range file.History.Exclude {
			compiled, err := regexp.Compile(pattern)
			if err != nil {
				return config, fmt.Errorf("%s: history.exclude has an invalid pattern %q: %w", path, pattern, err)
			}
			config.historyExclude = append(config.historyExclude, compiled)
		}
	}
	if file.Agent != nil {
		for _, setting := range []struct {
			key          string
			value        *[]string
			target       *[]string
			placeholders bool
		}{{"command", file.Agent.Command, &config.agentCommand, true}, {"name_command", file.Agent.NameCommand, &config.agentNameCommand, false}} {
			if setting.value == nil {
				continue
			}
			if err := validateAgentCommand(setting.key, *setting.value, setting.placeholders); err != nil {
				return config, fmt.Errorf("%s: %w", path, err)
			}
			command := slices.Clone(*setting.value)
			command[0] = expandSessionPath(command[0])
			*setting.target = command
		}
	}
	return config, nil
}

// configPath follows XDG on every OS, including macOS, where os.UserConfigDir
// would pick ~/Library/Application Support.
func configPath() (string, error) {
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" || !filepath.IsAbs(config) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		config = filepath.Join(home, ".config")
	}
	return filepath.Join(config, "jumpmux", "config.toml"), nil
}

// previewKeys names the [preview] key of each tab in the tab bar.
var previewKeys = map[int]string{tabTree: "tree", tabSessions: "sessions", tabThreads: "history"}

// savePreviewEnabled writes a tab's preview setting to the [preview] table,
// which it adds when the file has none.
func savePreviewEnabled(tab int, enabled bool) error {
	key, ok := previewKeys[tab]
	if !ok {
		return nil
	}
	if _, err := loadConfig(); err != nil {
		return err
	}
	path, err := configPath()
	if err != nil {
		return err
	}
	// Write through a symlink so a dotfiles-managed config stays linked.
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	setting := fmt.Sprintf("%s = %t", key, enabled)
	header, inTable, topLevel := -1, false, true
	for index, line := range lines {
		trimmed := strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
		switch {
		case strings.HasPrefix(trimmed, "["):
			topLevel = false
			table := strings.TrimSuffix(strings.TrimPrefix(trimmed, "["), "]")
			if inTable = !strings.HasPrefix(trimmed, "[[") && tomlName(table) == "preview"; inTable {
				header = index
			}
		case inTable:
			if name, _, ok := strings.Cut(trimmed, "="); ok && tomlName(name) == key {
				lines[index] = setting
				return writeConfigLines(path, lines)
			}
		case topLevel && (strings.HasPrefix(trimmed, "preview.") || strings.HasPrefix(strings.ReplaceAll(trimmed, " ", ""), "preview=")):
			// An inline table or dotted keys cannot take a line under a header.
			return errors.New("cannot save the preview setting: write it as a [preview] table in config.toml")
		}
	}
	if header >= 0 {
		lines = slices.Insert(lines, header+1, setting)
	} else {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, "[preview]", setting)
	}
	return writeConfigLines(path, lines)
}

// tomlName is a bare TOML key or table name with its quotes and spaces removed.
func tomlName(name string) string {
	name = strings.TrimSpace(name)
	if len(name) >= 2 && (name[0] == '"' || name[0] == '\'') && name[len(name)-1] == name[0] {
		return name[1 : len(name)-1]
	}
	return name
}

// writeConfigLines replaces the config file only when the result still parses,
// so a form the line editor misreads can never break the file.
func writeConfigLines(path string, lines []string) error {
	data := []byte(strings.Join(lines, "\n") + "\n")
	var probe map[string]any
	if err := toml.Unmarshal(data, &probe); err != nil {
		return fmt.Errorf("cannot save to config.toml without breaking it, edit it by hand: %w", err)
	}
	return atomicWrite(path, data, 0o600)
}

func saveConfigValue(key, value string) error {
	if _, err := loadConfig(); err != nil {
		return err
	}
	path, err := configPath()
	if err != nil {
		return err
	}
	// Write through a symlink so a dotfiles-managed config stays linked.
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}

	topLevel, insertAt := true, len(lines)
	for index, line := range lines {
		trimmed := strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
		if strings.HasPrefix(trimmed, "[") {
			if topLevel {
				insertAt = index
			}
			topLevel = false
			continue
		}
		name, _, ok := strings.Cut(trimmed, "=")
		if topLevel && ok && tomlName(name) == key {
			lines[index] = fmt.Sprintf("%s = %q", key, value)
			return writeConfigLines(path, lines)
		}
	}
	lines = append(lines[:insertAt], append([]string{fmt.Sprintf("%s = %q", key, value)}, lines[insertAt:]...)...)
	return writeConfigLines(path, lines)
}

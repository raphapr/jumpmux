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
	nerdFont         bool
	preview          [tabCount]bool
	hasNerdFont      bool
	agentCommand     []string
	agentNameCommand []string
	columns          [tabCount][]string
	historyExclude   []*regexp.Regexp
}

// defaultColumns lists each table's columns in display order; Sessions has a fixed layout.
var defaultColumns = [tabCount][]string{
	tabAgents:    {"number", "project", "branch", "git", "pr", "where", "status", "title"},
	tabWorktrees: {"number", "project", "worktree", "git", "pr", "mux", "age", "agent"},
}

type configFile struct {
	Theme        *string        `toml:"theme"`
	DefaultScope *string        `toml:"default_scope"`
	NerdFont     *bool          `toml:"nerdfont"`
	Preview      *previewConfig `toml:"preview"`
	Sessions     any            `toml:"sessions"`
	Agent        *agentConfig   `toml:"agent"`
	Columns      *columnsConfig `toml:"columns"`
	History      *historyConfig `toml:"history"`
}

type historyConfig struct {
	Exclude []string `toml:"exclude"`
}

type columnsConfig struct {
	Agents    *[]string `toml:"agents"`
	Worktrees *[]string `toml:"worktrees"`
}

type agentConfig struct {
	Command     *[]string `toml:"command"`
	NameCommand *[]string `toml:"name_command"`
}

type previewConfig struct {
	Agents    *bool `toml:"agents"`
	Worktrees *bool `toml:"worktrees"`
	Sessions  *bool `toml:"sessions"`
	History   *bool `toml:"history"`
}

func loadConfig() (jumpmuxConfig, error) {
	config := jumpmuxConfig{
		preview:          [tabCount]bool{true, true, true, true},
		agentCommand:     defaultAgentCommand,
		agentNameCommand: defaultAgentNameCommand,
		columns:          defaultColumns,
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
	if file.NerdFont != nil {
		config.nerdFont, config.hasNerdFont = *file.NerdFont, true
	}
	if file.Preview != nil {
		for tab, enabled := range []*bool{file.Preview.Agents, file.Preview.Worktrees, file.Preview.Sessions, file.Preview.History} {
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
	if file.Columns != nil {
		for _, setting := range []struct {
			key   string
			tab   int
			names *[]string
		}{{"agents", tabAgents, file.Columns.Agents}, {"worktrees", tabWorktrees, file.Columns.Worktrees}} {
			if setting.names == nil {
				continue
			}
			names := *setting.names
			// The agent time is part of the status cell now. An older config that
			// lists it keeps its place as status; parseColumns drops the repeat.
			if setting.tab == tabAgents {
				names = slices.Clone(names)
				for index, name := range names {
					if name == "time" {
						names[index] = "status"
					}
				}
			}
			columns, err := parseColumns(names, defaultColumns[setting.tab])
			if err != nil {
				return config, fmt.Errorf("%s: columns.%s: %w", path, setting.key, err)
			}
			config.columns[setting.tab] = columns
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

// parseColumns keeps the configured order, ignores repeats, and treats an empty
// list as the defaults, so a table never renders without columns.
func parseColumns(names, valid []string) ([]string, error) {
	var columns []string
	for _, name := range names {
		if !slices.Contains(valid, name) {
			return nil, fmt.Errorf("unknown column %q; use %s", name, strings.Join(valid, ", "))
		}
		if !slices.Contains(columns, name) {
			columns = append(columns, name)
		}
	}
	if len(columns) == 0 {
		return valid, nil
	}
	return columns, nil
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
		if topLevel && ok && strings.TrimSpace(name) == key {
			lines[index] = fmt.Sprintf("%s = %q", key, value)
			return atomicWrite(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
		}
	}
	lines = append(lines[:insertAt], append([]string{fmt.Sprintf("%s = %q", key, value)}, lines[insertAt:]...)...)
	return atomicWrite(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

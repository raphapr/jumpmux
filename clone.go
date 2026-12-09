package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const cloneTimeout = 10 * time.Minute

var (
	githubOwnerName = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	githubRepoName  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
)

// parseRepository accepts only owner/repo, so a name can never leave the clone root.
func parseRepository(value string) (owner, repo string, err error) {
	owner, repo, ok := strings.Cut(strings.TrimSpace(value), "/")
	repo = strings.TrimSuffix(repo, ".git")
	if !ok || !githubOwnerName.MatchString(owner) || !githubRepoName.MatchString(repo) || repo == "." || repo == ".." {
		return "", "", fmt.Errorf("%q is not an owner/repo name", safeText(value))
	}
	return owner, repo, nil
}

// clonePath follows the ghq layout, so a ghq discovery_command lists new clones.
func clonePath(root, owner, repo string) string {
	return filepath.Join(root, "github.com", owner, repo)
}

// canonicalRepository asks GitHub for the name's exact case; Linux paths are
// case-sensitive, and a different case would make a second tree.
func canonicalRepository(ctx context.Context, name string) (string, error) {
	stderr := &cappedBuffer{limit: 4096}
	command := boundedCommand(ctx, "gh", "repo", "view", name, "--json", "nameWithOwner", "--jq", ".nameWithOwner")
	command.Stderr = stderr
	output, err := command.Output()
	if err != nil {
		return "", commandError("find "+name, stderr.String(), err)
	}
	canonical := strings.TrimSpace(string(output))
	if _, _, err := parseRepository(canonical); err != nil {
		return "", fmt.Errorf("GitHub returned an unexpected name for %s", name)
	}
	return canonical, nil
}

// cloneRepository clones into path. An existing clone counts as done; any
// other existing path is refused. jumpmux removes only a directory it created.
func cloneRepository(ctx context.Context, name, path string) error {
	if _, err := os.Lstat(path); err == nil {
		top, err := gitOutputContext(ctx, path, "rev-parse", "--show-toplevel")
		if err == nil && sameResolvedPath(strings.TrimSpace(top), path) {
			return nil
		}
		return fmt.Errorf("%s exists and is not a clone of %s", compactHome(path), name)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s appeared during the clone; retry", compactHome(path))
		}
		return err
	}
	stderr := &cappedBuffer{limit: 4096}
	command := boundedCommand(ctx, "gh", "repo", "clone", name, path, "--", "--quiet")
	command.Stderr = stderr
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if err := command.Run(); err != nil {
		_ = os.RemoveAll(path)
		if ctx.Err() != nil {
			return fmt.Errorf("clone %s stopped: %w", name, ctx.Err())
		}
		return commandError("clone "+name, stderr.String(), err)
	}
	return nil
}

func sameResolvedPath(a, b string) bool {
	if resolved, err := filepath.EvalSymlinks(a); err == nil {
		a = resolved
	}
	if resolved, err := filepath.EvalSymlinks(b); err == nil {
		b = resolved
	}
	return samePath(a, b)
}

// commandError names the action with the last line gh printed.
func commandError(action, stderr string, err error) error {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	if message := strings.TrimSpace(lines[len(lines)-1]); message != "" {
		return fmt.Errorf("%s: %s", action, truncate(safeText(message), 160))
	}
	return fmt.Errorf("%s: %w", action, err)
}

// clonedSession finds the session row for a new clone, reusing discovery's
// naming and excludes; without one it names a new session after the folder.
func clonedSession(path string) (item, error) {
	clearDiscoveryCache()
	sessions, err := listSessions(true)
	if sessions == nil && err != nil {
		return item{}, err
	}
	names := make(map[string]item, len(sessions))
	for _, session := range sessions {
		if samePath(session.cwd, path) {
			return session, nil
		}
		names[session.target] = session
	}
	name := uniqueDiscoveredSessionName(names, configuredSession{name: tmuxSessionName(filepath.Base(path)), path: path})
	return item{kind: "tmux-session", target: name, title: name, cwd: path, sessionSource: "discovered"}, nil
}

func clearDiscoveryCache() {
	discoveredSessionsCache.Lock()
	discoveredSessionsCache.values = nil
	discoveredSessionsCache.Unlock()
}

// cloneAndOpen implements jumpmux session clone. Ctrl+C stops the clone and
// still removes the partial directory.
func cloneAndOpen(name string) error {
	config, err := loadSessionsConfig()
	if err != nil {
		return err
	}
	if config == nil || config.cloneRoot == "" {
		path, _ := configPath()
		return fmt.Errorf("set sessions.clone_root in %s to clone repositories", compactHome(path))
	}
	if _, _, err := parseRepository(name); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, cloneTimeout)
	defer cancel()
	canonical, err := canonicalRepository(ctx, strings.TrimSuffix(strings.TrimSpace(name), ".git"))
	if err != nil {
		return err
	}
	owner, repo, _ := parseRepository(canonical)
	path := clonePath(config.cloneRoot, owner, repo)
	if err := cloneRepository(ctx, canonical, path); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "jumpmux: %s is in %s\n", canonical, compactHome(path))
	session, err := clonedSession(path)
	if err != nil {
		return err
	}
	return jump(session)
}

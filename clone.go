package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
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

const (
	remoteListTTL     = 6 * time.Hour
	remoteListRetry   = 5 * time.Minute
	remoteListLimit   = 2000
	remoteListTimeout = time.Minute
)

type remoteOwnerList struct {
	Updated      time.Time `json:"updated"`
	Repositories []string  `json:"repositories"`
}

var remoteRepositories struct {
	sync.Mutex
	loaded     bool
	owners     map[string]remoteOwnerList
	refreshing bool
	retryAfter time.Time
	err        error
}

func remoteRepositoriesPath() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "jumpmux", "remote_repositories.json"), nil
}

// remoteRepositoryNames returns the cached owner/repo names at once. A missing
// or stale owner refreshes in the background, so search never waits on GitHub.
func remoteRepositoryNames(owners []string) ([]string, error) {
	cache := &remoteRepositories
	cache.Lock()
	defer cache.Unlock()
	loadRemoteRepositoriesLocked()
	var names []string
	stale := false
	for _, owner := range owners {
		list, ok := cache.owners[strings.ToLower(owner)]
		stale = stale || !ok || time.Since(list.Updated) > remoteListTTL
		names = append(names, list.Repositories...)
	}
	if stale && !cache.refreshing && time.Now().After(cache.retryAfter) {
		cache.refreshing = true
		go refreshRemoteRepositories(slices.Clone(owners))
	}
	return names, cache.err
}

// loadRemoteRepositoriesLocked reads the cache file once per process.
func loadRemoteRepositoriesLocked() {
	cache := &remoteRepositories
	if cache.loaded {
		return
	}
	cache.loaded, cache.owners = true, map[string]remoteOwnerList{}
	if path, err := remoteRepositoriesPath(); err == nil {
		if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &cache.owners) != nil {
			cache.owners = map[string]remoteOwnerList{}
		}
	}
}

// refreshRemoteRepositories keeps the last good list of an owner whose listing
// fails, and waits remoteListRetry before trying again.
func refreshRemoteRepositories(owners []string) {
	lists, err := listRemoteRepositories(owners)
	cache := &remoteRepositories
	cache.Lock()
	loadRemoteRepositoriesLocked()
	maps.Copy(cache.owners, lists)
	cache.err, cache.refreshing = err, false
	if err != nil {
		cache.retryAfter = time.Now().Add(remoteListRetry)
	}
	data, marshalErr := json.Marshal(cache.owners)
	cache.Unlock()
	path, pathErr := remoteRepositoriesPath()
	if marshalErr != nil || pathErr != nil || os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	// The list names private repositories, so only the user may read it.
	_ = atomicWrite(path, data, 0o600)
}

func listRemoteRepositories(owners []string) (map[string]remoteOwnerList, error) {
	lists := make(map[string]remoteOwnerList, len(owners))
	var errs []string
	for _, owner := range owners {
		ctx, cancel := context.WithTimeout(context.Background(), remoteListTimeout)
		stderr := &cappedBuffer{limit: 4096}
		command := boundedCommand(ctx, "gh", "repo", "list", owner, "--no-archived", "--limit", strconv.Itoa(remoteListLimit), "--json", "nameWithOwner", "--jq", ".[].nameWithOwner")
		command.Stderr = stderr
		output, err := command.Output()
		cancel()
		if err != nil {
			errs = append(errs, commandError("list "+owner+" repositories", stderr.String(), err).Error())
			continue
		}
		var names []string
		for _, line := range strings.Split(string(output), "\n") {
			if _, _, err := parseRepository(line); err == nil {
				names = append(names, strings.TrimSpace(line))
			}
		}
		if len(names) >= remoteListLimit {
			errs = append(errs, fmt.Sprintf("%s has over %d repositories; search lists %d", owner, remoteListLimit, remoteListLimit))
		}
		lists[strings.ToLower(owner)] = remoteOwnerList{Updated: time.Now(), Repositories: names}
	}
	if len(errs) > 0 {
		return lists, errors.New(strings.Join(errs, "; "))
	}
	return lists, nil
}

// remoteSessions turns uncloned repositories of the configured owners into
// Sessions rows keyed by clone path. A clone that exists, is already a row, or
// matches sessions.exclude is left out.
func remoteSessions(existing []item) ([]item, error) {
	config, err := loadSessionsConfig()
	if err != nil || config == nil || len(config.cloneOwners) == 0 {
		return nil, nil
	}
	names, err := remoteRepositoryNames(config.cloneOwners)
	local := make(map[string]bool, len(existing))
	for _, session := range existing {
		local[filepath.Clean(session.cwd)] = true
	}
	var rows []item
	for _, name := range names {
		owner, repo, parseErr := parseRepository(name)
		if parseErr != nil {
			continue
		}
		path := clonePath(config.cloneRoot, owner, repo)
		if local[path] || sessionExcluded(config.exclude, tmuxSessionName(repo)) || sessionExcluded(config.exclude, name) || sessionExcluded(config.exclude, path) {
			continue
		}
		if _, statErr := os.Lstat(path); statErr == nil {
			continue
		}
		local[path] = true
		rows = append(rows, item{kind: "tmux-session", target: path, title: name, cwd: path, sessionSource: "remote"})
	}
	return rows, err
}

package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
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
	githubHostName  = regexp.MustCompile(`^[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+(?::[0-9]+)?$`)
	githubOwnerName = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	githubRepoName  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
)

// repositoryRef names a repository as host/owner/repo, the namespace its clone
// path keeps under clone_root, like ghq.
type repositoryRef struct {
	host, owner, name string
}

func (r repositoryRef) String() string { return r.host + "/" + r.owner + "/" + r.name }

// title drops the default host, so GitHub rows read as owner/repo.
func (r repositoryRef) title() string {
	if r.host == defaultGitHubHost() {
		return r.owner + "/" + r.name
	}
	return r.String()
}

func (r repositoryRef) path(root string) string {
	return filepath.Join(root, r.host, r.owner, r.name)
}

// defaultGitHubHost follows gh, which reads GH_HOST before github.com.
func defaultGitHubHost() string {
	return strings.ToLower(cmp.Or(strings.TrimSpace(os.Getenv("GH_HOST")), "github.com"))
}

// parseRepository accepts owner/repo or host/owner/repo and nothing that could
// leave the clone root.
func parseRepository(value string) (repositoryRef, error) {
	parts := strings.Split(strings.TrimSpace(value), "/")
	if len(parts) == 2 {
		parts = append([]string{defaultGitHubHost()}, parts...)
	}
	invalid := fmt.Errorf("%q is not an owner/repo name", safeText(value))
	if len(parts) != 3 {
		return repositoryRef{}, invalid
	}
	ref := repositoryRef{host: strings.ToLower(parts[0]), owner: parts[1], name: strings.TrimSuffix(parts[2], ".git")}
	if !githubHostName.MatchString(ref.host) || !githubOwnerName.MatchString(ref.owner) || !githubRepoName.MatchString(ref.name) || ref.name == "." || ref.name == ".." {
		return repositoryRef{}, invalid
	}
	return ref, nil
}

// repositoryFromURL reads host/owner/repo from a repository URL that gh printed.
func repositoryFromURL(raw string) (repositoryRef, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return repositoryRef{}, fmt.Errorf("%q is not a repository URL", safeText(raw))
	}
	return parseRepository(parsed.Host + strings.TrimSuffix(parsed.Path, "/"))
}

// repositoryFromClonePath recovers the reference from a path under clone_root.
func repositoryFromClonePath(path string) (repositoryRef, error) {
	repo := filepath.Base(path)
	owner := filepath.Base(filepath.Dir(path))
	host := filepath.Base(filepath.Dir(filepath.Dir(path)))
	return parseRepository(host + "/" + owner + "/" + repo)
}

// canonicalRepository asks GitHub for the exact host, owner, and case; Linux
// paths are case-sensitive, and a different case would make a second tree.
func canonicalRepository(ctx context.Context, ref repositoryRef) (repositoryRef, error) {
	stderr := &cappedBuffer{limit: 4096}
	command := boundedCommand(ctx, "gh", "repo", "view", ref.String(), "--json", "url", "--jq", ".url")
	command.Stderr = stderr
	output, err := command.Output()
	if err != nil {
		return repositoryRef{}, commandError("find "+ref.title(), stderr.String(), err)
	}
	canonical, err := repositoryFromURL(string(output))
	if err != nil {
		return repositoryRef{}, fmt.Errorf("GitHub returned an unexpected URL for %s", ref.title())
	}
	return canonical, nil
}

// cloneRepository clones into path. An existing clone counts as done; any
// other existing path is refused. jumpmux removes only a directory it created.
func cloneRepository(ctx context.Context, ref repositoryRef, path string) error {
	if _, err := os.Lstat(path); err == nil {
		top, err := gitOutputContext(ctx, path, "rev-parse", "--show-toplevel")
		if err == nil && sameResolvedPath(strings.TrimSpace(top), path) {
			return nil
		}
		return fmt.Errorf("%s exists and is not a clone of %s", compactHome(path), ref.title())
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
	command := boundedCommand(ctx, "gh", "repo", "clone", ref.String(), path, "--", "--quiet")
	command.Stderr = stderr
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if err := command.Run(); err != nil {
		_ = os.RemoveAll(path)
		if ctx.Err() != nil {
			return fmt.Errorf("clone %s stopped: %w", ref.title(), ctx.Err())
		}
		return commandError("clone "+ref.title(), stderr.String(), err)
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
	ref, err := parseRepository(name)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, cloneTimeout)
	defer cancel()
	if ref, err = canonicalRepository(ctx, ref); err != nil {
		return err
	}
	path := ref.path(config.cloneRoot)
	if err := cloneRepository(ctx, ref, path); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "jumpmux: %s is in %s\n", ref.title(), compactHome(path))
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

// remoteRepositoryCache holds, per owner, the repositories gh listed as
// host/owner/repo. The owners are the gh account and its organizations.
type remoteRepositoryCache struct {
	Updated time.Time           `json:"updated"`
	Owners  map[string][]string `json:"owners"`
}

var remoteRepositories struct {
	sync.Mutex
	loaded     bool
	cache      remoteRepositoryCache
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

// loadRemoteRepositoriesLocked reads the cache file once per process.
func loadRemoteRepositoriesLocked() {
	state := &remoteRepositories
	if state.loaded {
		return
	}
	state.loaded, state.cache = true, remoteRepositoryCache{}
	if path, err := remoteRepositoriesPath(); err == nil {
		if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &state.cache) != nil {
			state.cache = remoteRepositoryCache{}
		}
	}
	if state.cache.Owners == nil {
		state.cache.Owners = map[string][]string{}
	}
}

// remoteRepositoryNames returns the cached host/owner/repo names at once. A
// missing or stale list refreshes in the background, so search never waits on GitHub.
func remoteRepositoryNames() ([]string, error) {
	state := &remoteRepositories
	state.Lock()
	defer state.Unlock()
	loadRemoteRepositoriesLocked()
	var names []string
	for _, owner := range slices.Sorted(maps.Keys(state.cache.Owners)) {
		names = append(names, state.cache.Owners[owner]...)
	}
	stale := time.Since(state.cache.Updated) > remoteListTTL
	if stale && !state.refreshing && time.Now().After(state.retryAfter) {
		state.refreshing = true
		go refreshRemoteRepositories()
	}
	return names, state.err
}

// refreshRemoteRepositories keeps the last good list of an owner whose listing
// fails, and waits remoteListRetry before trying again.
func refreshRemoteRepositories() {
	owners, err := listRemoteOwners()
	lists := map[string][]string{}
	if err == nil {
		lists, err = listRemoteRepositories(owners)
	}
	state := &remoteRepositories
	state.Lock()
	loadRemoteRepositoriesLocked()
	if owners != nil {
		// Drop owners the account no longer belongs to.
		for owner := range state.cache.Owners {
			if !slices.ContainsFunc(owners, func(candidate string) bool { return strings.EqualFold(candidate, owner) }) {
				delete(state.cache.Owners, owner)
			}
		}
	}
	maps.Copy(state.cache.Owners, lists)
	state.err, state.refreshing = err, false
	if err != nil {
		state.retryAfter = time.Now().Add(remoteListRetry)
	} else {
		state.cache.Updated = time.Now()
	}
	data, marshalErr := json.Marshal(state.cache)
	state.Unlock()
	path, pathErr := remoteRepositoriesPath()
	if marshalErr != nil || pathErr != nil || os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	// The list names private repositories, so only the user may read it.
	_ = atomicWrite(path, data, 0o600)
}

// listRemoteOwners returns the gh account and its organizations.
func listRemoteOwners() ([]string, error) {
	run := func(action string, args ...string) ([]string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), remoteListTimeout)
		defer cancel()
		stderr := &cappedBuffer{limit: 4096}
		command := boundedCommand(ctx, "gh", args...)
		command.Stderr = stderr
		output, err := command.Output()
		if err != nil {
			return nil, commandError(action, stderr.String(), err)
		}
		var owners []string
		for _, line := range strings.Split(string(output), "\n") {
			if owner := strings.TrimSpace(line); githubOwnerName.MatchString(owner) {
				owners = append(owners, owner)
			}
		}
		return owners, nil
	}
	user, err := run("read the gh account", "api", "user", "--jq", ".login")
	if err != nil {
		return nil, err
	}
	orgs, err := run("list gh organizations", "org", "list", "--limit", "1000")
	if err != nil {
		return nil, err
	}
	return append(user, orgs...), nil
}

func listRemoteRepositories(owners []string) (map[string][]string, error) {
	lists := make(map[string][]string, len(owners))
	var errs []string
	for _, owner := range owners {
		ctx, cancel := context.WithTimeout(context.Background(), remoteListTimeout)
		stderr := &cappedBuffer{limit: 4096}
		command := boundedCommand(ctx, "gh", "repo", "list", owner, "--no-archived", "--limit", strconv.Itoa(remoteListLimit), "--json", "url", "--jq", ".[].url")
		command.Stderr = stderr
		output, err := command.Output()
		cancel()
		if err != nil {
			errs = append(errs, commandError("list "+owner+" repositories", stderr.String(), err).Error())
			continue
		}
		var names []string
		for _, line := range strings.Split(string(output), "\n") {
			if ref, err := repositoryFromURL(line); err == nil {
				names = append(names, ref.String())
			}
		}
		if len(names) >= remoteListLimit {
			errs = append(errs, fmt.Sprintf("%s has over %d repositories; search lists %d", owner, remoteListLimit, remoteListLimit))
		}
		lists[strings.ToLower(owner)] = names
	}
	if len(errs) > 0 {
		return lists, errors.New(strings.Join(errs, "; "))
	}
	return lists, nil
}

// remoteSessions turns uncloned repositories of the gh account and its
// organizations into Sessions rows keyed by clone path. A clone that exists,
// is already a row, or matches sessions.exclude is left out.
func remoteSessions(existing []item) ([]item, error) {
	config, err := loadSessionsConfig()
	if err != nil || config == nil || config.cloneRoot == "" {
		return nil, nil
	}
	names, err := remoteRepositoryNames()
	local := make(map[string]bool, len(existing))
	for _, session := range existing {
		local[filepath.Clean(session.cwd)] = true
	}
	var rows []item
	for _, name := range names {
		ref, parseErr := parseRepository(name)
		if parseErr != nil {
			continue
		}
		path := ref.path(config.cloneRoot)
		if local[path] || sessionExcluded(config.exclude, tmuxSessionName(ref.name)) || sessionExcluded(config.exclude, ref.title()) || sessionExcluded(config.exclude, path) {
			continue
		}
		if _, statErr := os.Lstat(path); statErr == nil {
			continue
		}
		local[path] = true
		rows = append(rows, item{kind: "tmux-session", target: path, title: ref.title(), cwd: path, sessionSource: "remote"})
	}
	return rows, err
}

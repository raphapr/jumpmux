package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	checkSuccess                 = "success"
	checkFailure                 = "failure"
	checkPending                 = "pending"
	pullRequestRetryPeriod       = 30 * time.Second
	pullRequestUnavailablePeriod = 5 * time.Minute
	pullRequestQueryTimeout      = 3 * time.Second
)

// pullRequestsUnavailable reports failures that retrying soon cannot fix:
// gh is missing, not logged in, or the repository has no GitHub remote.
func pullRequestsUnavailable(err error) bool {
	if errors.Is(err, exec.ErrNotFound) {
		return true
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return false
	}
	message := strings.ToLower(string(exit.Stderr))
	for _, marker := range []string{"gh auth login", "not logged in", "no git remotes", "none of the git remotes", "not a git repository"} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

type pullRequest struct {
	Number              int                   `json:"number"`
	State               string                `json:"state"`
	Draft               bool                  `json:"isDraft"`
	HeadRefName         string                `json:"headRefName"`
	HeadRefOID          string                `json:"headRefOid"`
	HeadRepository      pullRequestRepository `json:"headRepository"`
	HeadRepositoryOwner struct {
		Login string `json:"login"`
	} `json:"headRepositoryOwner"`
	IsCrossRepository *bool             `json:"isCrossRepository"`
	StatusCheckRollup []checkRollupItem `json:"statusCheckRollup"`
	URL               string            `json:"url"`
	Check             string            `json:"-"`
	FailedChecks      []string          `json:"-"`
	IdentityAvailable bool              `json:"-"`
}

type pullRequestRepository struct {
	Name          string `json:"name"`
	NameWithOwner string `json:"nameWithOwner"`
}

type checkRollupItem struct {
	Name       string `json:"name"`
	Context    string `json:"context"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	State      string `json:"state"`
}

type pullRequestMemoryEntry struct {
	expires time.Time
	values  map[string][]pullRequest
	ready   chan struct{}
}

var pullRequestMemory struct {
	sync.Mutex
	values     map[string]pullRequestMemoryEntry
	identities map[string]string
}

// listPullRequests lists a repository's newest pull requests by branch. It
// serves worktree rows, where one call covers every branch.
func listPullRequests(repo string) (map[string][]pullRequest, bool) {
	return listPullRequestsFor(repo, "")
}

// listBranchPullRequests lists the pull requests of one branch. An agent row
// needs only its own, and asking for 100 PRs with their checks per repository
// took seconds and timed out when several ran at once, which dropped the checks.
// A fresh repository-wide list already holds the answer.
func listBranchPullRequests(repo, branch string) (map[string][]pullRequest, bool) {
	if values, ok := pullRequestMemoryPeek(pullRequestCacheKey(repo)); ok {
		return values, true
	}
	return listPullRequestsFor(repo, branch)
}

func listPullRequestsFor(repo, head string) (map[string][]pullRequest, bool) {
	key, limit := pullRequestCacheKey(repo), "100"
	if head != "" {
		key, limit = key+"\x00"+head, "20"
	}
	values, cached, ready := pullRequestMemoryStart(key)
	if ready != nil {
		<-ready
		return listPullRequestsFor(repo, head)
	}
	if cached {
		return values, values != nil
	}
	ttl := pullRequestRetryPeriod
	defer func() {
		pullRequestMemoryFinish(key, values, ttl)
	}()

	run := func(fields string) ([]byte, error, bool) {
		ctx, cancel := context.WithTimeout(context.Background(), pullRequestQueryTimeout)
		defer cancel()
		list := func(state string) ([]byte, error) {
			args := []string{"pr", "list", "--state", state, "--limit", limit, "--json", fields}
			if head != "" {
				args = append(args, "--head", head)
			}
			cmd := boundedCommand(ctx, "gh", args...)
			cmd.Dir = repo
			return cmd.Output()
		}
		all, err := list("all")
		if err != nil {
			return nil, err, ctx.Err() == context.DeadlineExceeded
		}
		// A full page of the newest PRs can leave out an older open one, so open PRs
		// are then listed apart. shortcut: merged PRs older than the newest 100 are missed.
		var page []json.RawMessage
		if head != "" || json.Unmarshal(all, &page) != nil || len(page) < 100 {
			return all, nil, false
		}
		open, err := list("open")
		if err != nil {
			return nil, err, ctx.Err() == context.DeadlineExceeded
		}
		return mergePullRequestLists(open, all), nil, false
	}
	baseFields := "number,state,isDraft,headRefName,headRefOid,headRepository,headRepositoryOwner,isCrossRepository"
	// Older gh versions reject newer fields, so each failure retries with fewer.
	// A timeout skips to the fields without statusCheckRollup, which is the slow
	// part, and a second timeout stops. Only a missing or logged-out gh backs off
	// for minutes; a slow network retries after the usual period.
	attempts := []string{baseFields + ",url,statusCheckRollup", baseFields + ",statusCheckRollup", baseFields, "number,state,isDraft,headRefName"}
	var output []byte
	var err error
	identityAvailable, timedOutOnce := true, false
	for index := 0; index < len(attempts); index++ {
		var timedOut bool
		identityAvailable = index < 3
		if output, err, timedOut = run(attempts[index]); err == nil {
			break
		}
		if pullRequestsUnavailable(err) {
			ttl = pullRequestUnavailablePeriod
			break
		}
		if timedOut && timedOutOnce {
			break
		}
		if timedOut {
			timedOutOnce, index = true, 1
		}
	}
	if err != nil {
		return nil, false
	}

	values = parsePullRequests(output)
	if values == nil {
		return nil, false
	}
	for branch := range values {
		for index := range values[branch] {
			values[branch][index].IdentityAvailable = identityAvailable
		}
	}
	ttl = time.Minute
	return values, true
}

func pullRequestMemoryStart(key string) (map[string][]pullRequest, bool, <-chan struct{}) {
	pullRequestMemory.Lock()
	defer pullRequestMemory.Unlock()
	if pullRequestMemory.values == nil {
		pullRequestMemory.values = map[string]pullRequestMemoryEntry{}
	}
	entry := pullRequestMemory.values[key]
	if entry.ready != nil {
		return nil, false, entry.ready
	}
	if time.Now().Before(entry.expires) {
		return entry.values, true, nil
	}
	entry.ready = make(chan struct{})
	pullRequestMemory.values[key] = entry
	return nil, false, nil
}

// pullRequestMemoryPeek returns a fresh cached list without starting a lookup.
func pullRequestMemoryPeek(key string) (map[string][]pullRequest, bool) {
	pullRequestMemory.Lock()
	defer pullRequestMemory.Unlock()
	entry, ok := pullRequestMemory.values[key]
	return entry.values, ok && entry.values != nil && time.Now().Before(entry.expires)
}

func pullRequestMemoryFinish(key string, values map[string][]pullRequest, ttl time.Duration) {
	pullRequestMemory.Lock()
	entry := pullRequestMemory.values[key]
	ready := entry.ready
	entry.expires, entry.values, entry.ready = time.Now().Add(ttl), values, nil
	pullRequestMemory.values[key] = entry
	pullRequestMemory.Unlock()
	if ready != nil {
		close(ready)
	}
}

func pullRequestCacheKey(repo string) string {
	pullRequestMemory.Lock()
	key := pullRequestMemory.identities[repo]
	pullRequestMemory.Unlock()
	if key != "" {
		return key
	}
	key, err := gitCommonDir(repo)
	if err != nil {
		return repo
	}
	pullRequestMemory.Lock()
	if pullRequestMemory.identities == nil {
		pullRequestMemory.identities = map[string]string{}
	}
	pullRequestMemory.identities[repo] = key
	pullRequestMemory.Unlock()
	return key
}

func gitCommonDir(repo string) (string, error) {
	if _, err := os.Stat(filepath.Join(repo, ".git")); err != nil {
		return "", err
	}
	path, err := gitOutput(repo, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return "", os.ErrNotExist
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(repo, path)
	}
	return filepath.Clean(path), nil
}

// mergePullRequestLists joins two gh JSON lists, keeping each PR number once.
// Output that is not a list is returned as is, so parsing reports it.
func mergePullRequestLists(first, second []byte) []byte {
	var a, b []json.RawMessage
	if json.Unmarshal(first, &a) != nil {
		return first
	}
	if json.Unmarshal(second, &b) != nil {
		return second
	}
	seen := map[int]bool{}
	merged := make([]json.RawMessage, 0, len(a)+len(b))
	for _, raw := range append(a, b...) {
		var pr struct {
			Number int `json:"number"`
		}
		if json.Unmarshal(raw, &pr) == nil && pr.Number != 0 {
			if seen[pr.Number] {
				continue
			}
			seen[pr.Number] = true
		}
		merged = append(merged, raw)
	}
	output, _ := json.Marshal(merged)
	return output
}

func parsePullRequests(output []byte) map[string][]pullRequest {
	var listed []pullRequest
	if json.Unmarshal(output, &listed) != nil {
		return nil
	}
	result := make(map[string][]pullRequest, len(listed))
	for _, pr := range listed {
		if pr.HeadRefName == "" {
			continue
		}
		pr.Check = aggregateCheckState(pr.StatusCheckRollup)
		pr.FailedChecks = failedCheckNames(pr.StatusCheckRollup)
		result[pr.HeadRefName] = append(result[pr.HeadRefName], pr)
	}
	return result
}

func pullRequestForBranch(dir, branch string, candidates []pullRequest) (pullRequest, bool) {
	if branch == "" || len(candidates) == 0 {
		return pullRequest{}, false
	}
	identityAvailable := false
	for _, candidate := range candidates {
		if candidate.IdentityAvailable || candidate.HeadRefOID != "" || candidate.IsCrossRepository != nil || candidate.headRepository() != "" {
			identityAvailable = true
			break
		}
	}
	if !identityAvailable {
		return preferredPullRequest(candidates)
	}

	upstreamRepository := branchUpstreamRepository(dir, branch)
	eligible := make([]pullRequest, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.IsCrossRepository != nil && !*candidate.IsCrossRepository {
			eligible = append(eligible, candidate)
		} else if upstreamRepository != "" && strings.EqualFold(candidate.headRepository(), upstreamRepository) {
			eligible = append(eligible, candidate)
		}
	}
	if preferred, ok := preferredPullRequest(eligible); ok && strings.EqualFold(preferred.State, "OPEN") {
		return preferred, true
	}
	if oid, err := gitOutput(dir, "rev-parse", "refs/heads/"+branch); err == nil {
		oid = strings.TrimSpace(oid)
		matches := make([]pullRequest, 0, len(eligible))
		for _, candidate := range eligible {
			if candidate.HeadRefOID != "" && candidate.HeadRefOID == oid {
				matches = append(matches, candidate)
			}
		}
		if preferred, ok := preferredPullRequest(matches); ok {
			return preferred, true
		}
	}
	return preferredPullRequest(eligible)
}

func preferredPullRequest(candidates []pullRequest) (pullRequest, bool) {
	var open []pullRequest
	for _, candidate := range candidates {
		if strings.EqualFold(candidate.State, "OPEN") {
			open = append(open, candidate)
		}
	}
	if len(open) == 1 {
		return open[0], true
	}
	if len(candidates) == 1 {
		return candidates[0], true
	}
	return pullRequest{}, false
}

func (pr pullRequest) headRepository() string {
	if pr.HeadRepository.NameWithOwner != "" {
		return strings.TrimSuffix(pr.HeadRepository.NameWithOwner, ".git")
	}
	if pr.HeadRepositoryOwner.Login != "" && pr.HeadRepository.Name != "" {
		return pr.HeadRepositoryOwner.Login + "/" + strings.TrimSuffix(pr.HeadRepository.Name, ".git")
	}
	return ""
}

type upstreamEntry struct {
	repository string
	expires    time.Time
}

// upstreamRepositories caches branchUpstreamRepository for as long as listed PRs
// stay cached. PR matching runs every refresh, and the answer only changes when
// someone edits the branch's remote.
var upstreamRepositories sync.Map

func branchUpstreamRepository(dir, branch string) string {
	key := dir + "\x00" + branch
	if cached, ok := upstreamRepositories.Load(key); ok && time.Now().Before(cached.(upstreamEntry).expires) {
		return cached.(upstreamEntry).repository
	}
	repository := lookupBranchUpstreamRepository(dir, branch)
	upstreamRepositories.Store(key, upstreamEntry{repository: repository, expires: time.Now().Add(time.Minute)})
	return repository
}

func lookupBranchUpstreamRepository(dir, branch string) string {
	remote, err := gitOutput(dir, "config", "--get", "branch."+branch+".remote")
	if err != nil {
		return ""
	}
	remote = strings.TrimSpace(remote)
	if remote == "" || remote == "." {
		return ""
	}
	remoteURL, err := gitOutput(dir, "remote", "get-url", remote)
	if err != nil {
		return ""
	}
	return githubRepository(strings.TrimSpace(remoteURL))
}

func githubRepository(remote string) string {
	remote = strings.TrimSuffix(strings.TrimSuffix(remote, "/"), ".git")
	lower := strings.ToLower(remote)
	for _, prefix := range []string{"git@github.com:", "ssh://git@github.com/", "https://github.com/", "http://github.com/", "git://github.com/"} {
		if strings.HasPrefix(lower, prefix) {
			return remote[len(prefix):]
		}
	}
	return ""
}

func aggregateCheckState(checks []checkRollupItem) string {
	result := ""
	for _, check := range checks {
		if failedCheck(check) {
			return checkFailure
		}
		status := strings.ToUpper(check.Status)
		if check.State != "" {
			status = strings.ToUpper(check.State)
		}
		conclusion := strings.ToUpper(check.Conclusion)
		switch {
		case status == "IN_PROGRESS" || status == "QUEUED" || status == "PENDING" || status == "REQUESTED" || status == "WAITING":
			result = checkPending
		case result == "" && (conclusion == "SUCCESS" || conclusion == "NEUTRAL" || conclusion == "SKIPPED" || status == "SUCCESS"):
			result = checkSuccess
		}
	}
	return result
}

func failedCheck(check checkRollupItem) bool {
	status := strings.ToUpper(check.Status)
	if check.State != "" {
		status = strings.ToUpper(check.State)
	}
	switch strings.ToUpper(check.Conclusion) {
	case "FAILURE", "CANCELLED", "TIMED_OUT", "STARTUP_FAILURE", "ACTION_REQUIRED":
		return true
	}
	return status == "FAILURE" || status == "ERROR"
}

func failedCheckNames(checks []checkRollupItem) []string {
	failed := make([]string, 0, len(checks))
	for _, check := range checks {
		name := strings.TrimSpace(check.Name)
		if name == "" {
			name = strings.TrimSpace(check.Context)
		}
		if failedCheck(check) && name != "" {
			failed = append(failed, name)
		}
	}
	return failed
}

type cachedPRStatus struct {
	Branch string `json:"branch"`
	Number int    `json:"number"`
	State  string `json:"state"`
	Draft  bool   `json:"draft,omitempty"`
	Check  string `json:"check,omitempty"`
}

func prStatusCachePath() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "jumpmux", "pr_status_cache.json"), nil
}

func loadPRStatusCache() map[string]item {
	path, err := prStatusCachePath()
	if err != nil {
		return map[string]item{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]item{}
	}
	var cached map[string]cachedPRStatus
	if json.Unmarshal(data, &cached) != nil {
		return map[string]item{}
	}
	items := make(map[string]item, len(cached))
	for path, status := range cached {
		items[path] = item{kind: "worktree", target: path, cwd: path, branch: status.Branch, prLoaded: true, prNumber: status.Number, prState: status.State, prDraft: status.Draft, prCheck: status.Check}
	}
	return items
}

func savePRStatusCache(items map[string]item) error {
	cached := make(map[string]cachedPRStatus, len(items))
	for path, item := range items {
		if item.prLoaded && item.prNumber != 0 && item.branch != "" {
			cached[path] = cachedPRStatus{Branch: item.branch, Number: item.prNumber, State: item.prState, Draft: item.prDraft, Check: item.prCheck}
		}
	}
	data, err := json.Marshal(cached)
	if err != nil {
		return err
	}
	path, err := prStatusCachePath()
	if err != nil {
		return err
	}
	return atomicWrite(path, append(data, '\n'), 0o600)
}

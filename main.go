package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
)

var version = "dev"

const (
	workingIcon      = ""
	questionIcon     = ""
	doneIcon         = ""
	unseenAgentIcon  = ""
	staleAgentIcon   = "󰔛"
	gitDiffIcon      = "󰏫"
	gitConflictIcon  = "󰀪"
	gitRebaseIcon    = ""
	prDraftIcon      = ""
	prOpenIcon       = ""
	prMergedIcon     = ""
	prClosedIcon     = ""
	checkSuccessIcon = "󰄴"
	checkFailureIcon = "󰅙"
	metadataTimeout  = 5 * time.Second
	commandWait      = 250 * time.Millisecond
	maxFileScan      = 8 << 20
)

type item struct {
	kind             string
	target           string
	cwd              string
	title            string
	updated          time.Time
	current          bool
	primary          bool
	dirty            bool
	gitLoaded        bool
	branch           string
	baseBranch       string
	committedAdded   int
	committedRemoved int
	ahead            int
	behind           int
	hasConflict      bool
	isRebasing       bool
	sessionTitle     string
	status           string
	seen             bool
	agentSessionID   string
	pane             string
	muxSessionID     string
	muxSessionName   string
	muxWindowID      string
	muxWindowName    string
	muxWindowIndex   string
	paneIndex        string
	prNumber         int
	prState          string
	prDraft          bool
	prCheck          string
	prFailedChecks   []string
	prURL            string
	prLoaded         bool
	sessionSource    string
	tmuxWindows      int
	lastAttached     time.Time
	locked           bool
	prunable         bool
	added            int
	removed          int
	untracked        int
	// agents lists every live agent in a worktree; the fields above describe the representative.
	agents []item
	// subagents are the live Pi subagents working in a worktree.
	subagents []subagent
	// repo is a directory Git can list a worktree's repository from. Commands that
	// need the repository run there, since a worktree's own directory may be gone.
	repo string
	// thread holds what the Threads tab shows of a Pi session file; target is the file.
	thread threadRecord
	// outsideGit marks an agent folder that is in no Git repository.
	outsideGit bool
	// group is the name of the project a Tree row belongs to; groupKey is the
	// project's root folder, which identifies it in folds and comparisons.
	group, groupKey string
}

type worktree struct {
	path     string
	branch   string
	bare     bool
	locked   bool
	prunable bool
}

var fileLineCache = struct {
	sync.Mutex
	values map[string]fileLineCount
}{values: map[string]fileLineCount{}}

type fileLineCount struct {
	size    int64
	modTime time.Time
	lines   int
}

// executablePaths caches PATH lookups. jumpmux starts git and tmux dozens of
// times per refresh, and each lookup stats every PATH entry until one matches.
// One stat confirms a cached path still exists, for example after a version
// manager removes an old install.
var executablePaths sync.Map

func boundedCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	if !strings.ContainsRune(name, os.PathSeparator) {
		key := name + "\x00" + os.Getenv("PATH")
		if path, ok := executablePaths.Load(key); ok && fileExists(path.(string)) {
			name = path.(string)
		} else if path, err := exec.LookPath(name); err == nil && filepath.IsAbs(path) {
			executablePaths.Store(key, path)
			name = path
		}
	}
	command := exec.CommandContext(ctx, name, args...)
	command.WaitDelay = commandWait
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		if command.Process == nil {
			return os.ErrProcessDone
		}
		if err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL); errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		} else {
			return err
		}
	}
	return command
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func dashboardTab(name string) (int, error) {
	switch name {
	// The Tree tab replaced Agents and Worktrees; their names still open it, so
	// existing key bindings keep working.
	case "tree", "agents", "worktrees":
		return tabTree, nil
	case "sessions":
		return tabSessions, nil
	case "history":
		return tabThreads, nil
	default:
		return 0, fmt.Errorf("invalid tab %q: want tree, sessions, or history", name)
	}
}

func main() {
	if handled, err := contextCommand(os.Args[1:]); handled {
		exitOnError(err)
		return
	}
	initialTab := tabTree
	for index := 1; index < len(os.Args); index++ {
		switch os.Args[index] {
		case "-h", "--help":
			fmt.Print("jumpmux — dashboard for Git worktrees, live Pi agents, tmux sessions, and Pi session history\n\nUsage:\n  jumpmux [-t|--tab <tree|sessions|history>]\n  jumpmux agent <list|open|next|prev> ...\n  jumpmux status\n  jumpmux agent new <prompt> [--branch <name>] [--repo <path>] [--background]\n  jumpmux worktree add <branch> [--detach] [--json]\n  jumpmux worktree <list|open|diff|pr|remove|cleanup|rebase|merge> ...\n  jumpmux session <list|open|last|rename|remove> ...\n  jumpmux session clone <owner/repo>\n  jumpmux history <list|open|fork> ...\n  jumpmux [--list|--version|setup]\n\nResource commands use singular nouns. Destructive commands prompt for confirmation; append --yes for non-interactive use.\n")
			return
		case "-t", "--tab":
			flag := os.Args[index]
			index++
			if index >= len(os.Args) {
				exitOnError(fmt.Errorf("%s requires tree, sessions, or history", flag))
			}
			var err error
			initialTab, err = dashboardTab(os.Args[index])
			exitOnError(err)
		case "setup":
			path, err := setupPIExtension()
			exitOnError(err)
			fmt.Println("Installed Pi extension:", path)
			fmt.Println("Restart Pi or run /reload in existing sessions.")
			return
		case "agent-exec":
			exitOnError(runAgentExec(os.Args[index+1:]))
			return
		case "agent-status":
			exitOnError(setAgentStatus(os.Args[index+1:]))
			return
		case "pane-focused":
			if index+2 >= len(os.Args) {
				exitOnError(errors.New("pane-focused requires a tmux pane ID and state directory"))
			}
			exitOnError(os.Setenv("JUMPMUX_STATE_DIR", os.Args[index+2]))
			exitOnError(clearFocusedPaneStatus(os.Args[index+1]))
			return
		case "-v", "--version":
			fmt.Println("jumpmux " + version)
			return
		case "--list":
			cwd, err := os.Getwd()
			exitOnError(err)
			items, err := collectItemsFor(cwd)
			exitOnError(err)
			for _, item := range items {
				fmt.Println(item.display())
			}
			return
		default:
			exitOnError(fmt.Errorf("unknown argument %q", os.Args[index]))
		}
	}

	cwd, err := os.Getwd()
	exitOnError(err)
	model := newDashboardForLaunch(cwd, activeTmuxSessionID())
	model.tab = initialTab
	result, err := tea.NewProgram(model, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run()
	exitOnError(err)
	model, ok := result.(dashboardModel)
	if !ok {
		return
	}
	_ = saveGitStatusCache(model.gitCache)
	_ = savePRStatusCache(model.prCache)
	// A run that never listed worktrees has nothing newer than the cache.
	if model.worktreesLoaded && model.worktreeErr == nil {
		_ = saveWorktreeListCache(model.cwd, model.worktreeScopeAll, model.worktrees)
	}
}

func collectItemsFor(cwd string) ([]item, error) {
	items, _ := listWorktreeItems(cwd)
	items = worktreeGitDetails(items)
	items = worktreePRDetails(cwd, items)

	agents, err := listLiveAgents()
	if err != nil {
		return nil, err
	}
	attachAgentsToWorktrees(items, agents)
	if err := attachTmuxWorktrees(items); err != nil {
		return nil, err
	}
	return append(items, agents...), nil
}

func listWorktreeItems(cwd string) ([]item, error) {
	worktrees, current, err := listWorktrees(cwd)
	if err != nil {
		return nil, err
	}
	return worktreeItems(worktrees, current, cwd), nil
}

func worktreeItems(worktrees []worktree, current, repo string) []item {
	items := make([]item, 0, len(worktrees))
	for index, wt := range worktrees {
		// A bare repository has no working tree to show or act on.
		if wt.bare {
			continue
		}
		items = append(items, item{
			kind:     "worktree",
			target:   wt.path,
			cwd:      wt.path,
			repo:     repo,
			branch:   wt.branch,
			title:    wt.branch,
			current:  samePath(wt.path, current),
			primary:  index == 0,
			locked:   wt.locked,
			prunable: wt.prunable,
		})
	}
	return items
}

// listRepositoryWorktrees lists the worktrees of cwd's repository, then those
// of the repository behind each directory in others. A directory that is not
// in a repository is skipped, and each worktree is listed once. The error for
// cwd is returned only when no worktree is found anywhere.
// errOutsideGit reports a launch folder in no Git repository, such as the home
// folder: the Tree then lists agents only, and that is not a failure.
var errOutsideGit = errors.New("not in a Git repository")

// insideGitRepo reports whether dir or a parent holds a .git entry, which is
// how a failed listing is told from a folder outside Git.
func insideGitRepo(dir string) bool {
	for dir = filepath.Clean(dir); ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		if parent := filepath.Dir(dir); parent == dir {
			return false
		}
	}
}

func listRepositoryWorktrees(cwd string, others []string) ([]item, error) {
	items, err := listWorktreeItems(cwd)
	if err != nil && !insideGitRepo(cwd) {
		err = errOutsideGit
	}
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		seen[filepath.Clean(item.cwd)] = true
	}
	for _, dir := range others {
		if seen[filepath.Clean(dir)] {
			continue
		}
		worktrees, _, listErr := listWorktrees(dir)
		if listErr != nil || len(worktrees) == 0 {
			continue
		}
		// Prefer the main worktree, which outlives the others. A bare
		// repository cannot report a top-level directory, so keep dir for it.
		repo := dir
		if !worktrees[0].bare {
			repo = worktrees[0].path
		}
		for _, item := range worktreeItems(worktrees, "", repo) {
			if path := filepath.Clean(item.cwd); !seen[path] {
				seen[path] = true
				items = append(items, item)
			}
		}
	}
	if len(items) > 0 {
		return items, nil
	}
	return items, err
}

// defaultBranchLookup resolves the local default branch once per repository.
// Items without a repository share one lookup from fallback.
func defaultBranchLookup(fallback string) func(item) string {
	var mu sync.Mutex
	branches := map[string]string{}
	return func(item item) string {
		mu.Lock()
		defer mu.Unlock()
		branch, ok := branches[item.repo]
		if !ok {
			branch = localDefaultBranch(cmp.Or(item.repo, fallback))
			branches[item.repo] = branch
		}
		return branch
	}
}

func worktreeGitDetails(items []item) []item {
	items = append([]item(nil), items...)
	if len(items) == 0 {
		return items
	}
	baseBranch := defaultBranchLookup(items[0].cwd)
	loadGitDetailsParallel(items, func(item item) item { return loadGitDetails(item, baseBranch(item)) })
	return items
}

// agentGitDetails reads each agent folder's Git state and, with withPR, its
// pull request too. Git takes milliseconds and gh up to seconds, so the
// dashboard asks for each apart and Git cells never wait for GitHub.
func agentGitDetails(agents []item, withPR bool) []item {
	seen := make(map[string]bool, len(agents))
	items := make([]item, 0, len(agents))
	for _, agent := range agents {
		if agent.cwd == "" || seen[agent.cwd] {
			continue
		}
		seen[agent.cwd] = true
		items = append(items, item{kind: "worktree", target: agent.cwd, cwd: agent.cwd})
	}
	loadGitDetailsParallel(items, func(item item) item {
		item = loadGitDetails(item, localDefaultBranch(item.cwd))
		if !item.gitLoaded {
			// Tell a folder outside Git, such as the home folder, from a failed read.
			if _, err := gitOutput(item.cwd, "rev-parse", "--git-dir"); err != nil {
				item.outsideGit = true
			}
			item.gitLoaded = true
			return item
		}
		if !withPR {
			return item
		}
		if item.branch == "main" || item.branch == "master" {
			item.prLoaded = true
			return item
		}
		pullRequests, loaded := listBranchPullRequests(item.cwd, item.branch)
		item.prLoaded = loaded
		if pr, ok := pullRequestForBranch(item.cwd, item.branch, pullRequests[item.branch]); ok {
			item.prNumber, item.prState, item.prDraft, item.prCheck = pr.Number, pr.State, pr.Draft, pr.Check
			item.prFailedChecks, item.prURL = pr.FailedChecks, pr.URL
		}
		return item
	})
	return items
}

func loadGitDetailsParallel(items []item, load func(item) item) {
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(4, len(items)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range jobs {
				items[index] = load(items[index])
			}
		}()
	}
	for index := range items {
		jobs <- index
	}
	close(jobs)
	workers.Wait()
}

func loadGitDetails(item item, baseBranch string) item {
	item.gitLoaded = false
	item.isRebasing = gitRebaseInProgress(item.cwd)
	status, err := gitOutput(item.cwd, "status", "--porcelain=v2", "--branch", "-uall")
	if err != nil {
		return item
	}
	item.gitLoaded = true
	item.branch, item.ahead, item.behind, item.dirty = parseGitStatus(status)
	if item.branch == "(detached)" {
		item.branch = "detached"
	}
	if item.branch == "" || item.branch == "detached" {
		return item
	}

	item.baseBranch = baseBranch
	item.added, item.removed = 0, 0
	if statusHasTracked(status) {
		item.added, item.removed = diffStats(item.cwd)
	}
	untrackedAdded, untracked := untrackedStats(item.cwd, statusUntracked(status))
	item.added += untrackedAdded
	item.untracked = untracked
	item.committedAdded, item.committedRemoved, item.hasConflict = 0, 0, false
	if item.baseBranch != "" && item.branch != item.baseBranch {
		item.committedAdded, item.committedRemoved, item.hasConflict = branchComparison(item.cwd, item.baseBranch, statusHeadOID(status))
	}
	return item
}

type branchComparisonResult struct {
	added, removed int
	conflict       bool
}

// branchComparisons caches the branch diff and conflict check by commit IDs.
// Both depend only on the base and HEAD commits, and merge-tree is the slowest
// per-worktree command; one rev-parse replaces both while nothing moves.
var branchComparisons sync.Map

func branchComparison(dir, base, head string) (int, int, bool) {
	compare := func() branchComparisonResult {
		added, removed := diffStatsRange(dir, base+"...HEAD")
		return branchComparisonResult{added, removed, gitHasConflict(dir, base)}
	}
	baseOID, err := gitOutput(dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+base)
	if err != nil || head == "" {
		result := compare()
		return result.added, result.removed, result.conflict
	}
	key := strings.TrimSpace(baseOID) + "\x00" + head
	cached, ok := branchComparisons.Load(key)
	if !ok {
		cached = compare()
		branchComparisons.Store(key, cached)
	}
	result := cached.(branchComparisonResult)
	return result.added, result.removed, result.conflict
}

func statusHeadOID(status string) string {
	for _, line := range strings.Split(status, "\n") {
		if oid, ok := strings.CutPrefix(line, "# branch.oid "); ok && oid != "(initial)" {
			return strings.TrimSpace(oid)
		}
	}
	return ""
}

func parseGitStatus(output string) (branch string, ahead, behind int, dirty bool) {
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		switch {
		case strings.HasPrefix(line, "# branch.head "):
			branch = strings.TrimPrefix(line, "# branch.head ")
		case strings.HasPrefix(line, "# branch.ab "):
			fields := strings.Fields(line)
			if len(fields) == 4 {
				ahead, _ = strconv.Atoi(strings.TrimPrefix(fields[2], "+"))
				behind, _ = strconv.Atoi(strings.TrimPrefix(fields[3], "-"))
			}
		case line != "" && !strings.HasPrefix(line, "#"):
			dirty = true
		}
	}
	return branch, ahead, behind, dirty
}

// localDefaultBranch returns the default branch when it exists locally, else "".
// Callers resolve it once per refresh and pass it to loadGitDetails.
func localDefaultBranch(dir string) string {
	branch := gitDefaultBranch(dir)
	if branch == "" {
		return ""
	}
	if _, err := gitOutput(dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return ""
	}
	return branch
}

func gitDefaultBranch(dir string) string {
	if head, err := gitOutput(dir, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if _, name, ok := strings.Cut(strings.TrimSpace(head), "/"); ok && name != "" {
			return name
		}
	}
	for _, candidate := range []string{"main", "master"} {
		if _, err := gitOutput(dir, "show-ref", "--verify", "--quiet", "refs/heads/"+candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func requiredDefaultBranch(dir string) (string, error) {
	branch := gitDefaultBranch(dir)
	if branch == "" {
		return "", errors.New("cannot identify a local default branch; set origin/HEAD or create a local main or master branch")
	}
	if _, err := gitOutput(dir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return "", fmt.Errorf("default branch %q is not available locally; check out or fetch that branch before continuing", branch)
	}
	return branch, nil
}

// gitDirCache maps a worktree to its Git directory, which does not change.
var gitDirCache sync.Map

func gitRebaseInProgress(dir string) bool {
	gitDir, cached := gitDirCache.Load(dir)
	if !cached {
		output, err := gitOutput(dir, "rev-parse", "--git-dir")
		if err != nil {
			return false
		}
		gitDir, _ = gitDirCache.LoadOrStore(dir, output)
	}
	path := strings.TrimSpace(gitDir.(string))
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	for _, state := range []string{"rebase-merge", "rebase-apply"} {
		if info, err := os.Stat(filepath.Join(path, state)); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

func gitHasConflict(dir, base string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), metadataTimeout)
	defer cancel()
	cmd := boundedCommand(ctx, "git", "-C", dir, "--no-optional-locks", "merge-tree", "--write-tree", base, "HEAD")
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	err := cmd.Run()
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}

func untrackedStats(dir string, names []string) (lines, files int) {
	for _, name := range names {
		files++
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil {
			continue
		}
		if !info.Mode().IsRegular() {
			lines++
			continue
		}
		lines += countFileLines(path)
	}
	return lines, files
}

func countFileLines(path string) int {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return 0
	}
	file := os.NewFile(uintptr(fd), path)
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	fileLineCache.Lock()
	cached, ok := fileLineCache.values[path]
	fileLineCache.Unlock()
	if ok && cached.size == info.Size() && cached.modTime.Equal(info.ModTime()) {
		return cached.lines
	}

	// ponytail: scan at most 8 MiB per untracked file; raise maxFileScan if exact counts for generated files matter.
	reader := io.LimitReader(file, maxFileScan)
	buffer := make([]byte, 32*1024)
	count, size := 0, 0
	var last byte
	for {
		n, err := reader.Read(buffer)
		if n > 0 {
			count += bytes.Count(buffer[:n], []byte{'\n'})
			size += n
			last = buffer[n-1]
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0
		}
	}
	if size > 0 && last != '\n' {
		count++
	}
	fileLineCache.Lock()
	fileLineCache.values[path] = fileLineCount{size: info.Size(), modTime: info.ModTime(), lines: count}
	fileLineCache.Unlock()
	return count
}

func worktreePRDetails(repo string, items []item) []item {
	items = append([]item(nil), items...)
	if len(items) == 0 {
		return items
	}
	// Worktrees of other repositories carry their own; each is queried once.
	type result struct {
		pullRequests map[string][]pullRequest
		loaded       bool
	}
	results := map[string]*result{}
	for _, item := range items {
		results[cmp.Or(item.repo, repo)] = &result{}
	}
	var group sync.WaitGroup
	limit := make(chan struct{}, 4)
	for dir, result := range results {
		group.Add(1)
		go func() {
			defer group.Done()
			limit <- struct{}{}
			defer func() { <-limit }()
			result.pullRequests, result.loaded = listPullRequests(dir)
		}()
	}
	group.Wait()
	for index := range items {
		result := results[cmp.Or(items[index].repo, repo)]
		pullRequests := result.pullRequests
		items[index].prLoaded = result.loaded
		if items[index].branch == "main" || items[index].branch == "master" {
			continue
		}
		if pr, ok := pullRequestForBranch(items[index].cwd, items[index].branch, pullRequests[items[index].branch]); ok {
			items[index].prNumber = pr.Number
			items[index].prState = pr.State
			items[index].prDraft = pr.Draft
			items[index].prCheck = pr.Check
			items[index].prFailedChecks = pr.FailedChecks
			items[index].prURL = pr.URL
		}
	}
	return items
}

func attachAgentsToWorktrees(items, agents []item) {
	representatives := make([]item, len(items))
	hasRepresentative := make([]bool, len(items))
	grouped := make([][]item, len(items))
	for _, agent := range agents {
		match := deepestWorktree(items, agent.cwd)
		if match >= 0 {
			grouped[match] = append(grouped[match], agent)
		}
		if match >= 0 && (!hasRepresentative[match] || preferAgent(agent, representatives[match])) {
			representatives[match], hasRepresentative[match] = agent, true
		}
	}
	for index := range items {
		if items[index].sessionTitle != "" {
			items[index].pane = ""
			items[index].muxSessionID = ""
			items[index].muxSessionName = ""
			items[index].muxWindowID = ""
			items[index].muxWindowName = ""
		}
		items[index].agents = grouped[index]
		items[index].sessionTitle = ""
		items[index].status = ""
		items[index].seen = false
		items[index].updated = time.Time{}
		if !hasRepresentative[index] {
			continue
		}
		agent := representatives[index]
		items[index].sessionTitle = agent.title
		items[index].updated = agent.updated
		items[index].status = agent.status
		items[index].seen = agent.seen
		items[index].pane = agent.pane
		items[index].muxSessionID = agent.muxSessionID
		items[index].muxSessionName = agent.muxSessionName
		items[index].muxWindowID = agent.muxWindowID
		items[index].muxWindowName = agent.muxWindowName
		items[index].agentSessionID = agent.agentSessionID
	}
}

// deepestWorktree is the index of the item whose folder holds path most
// closely, or -1. /a/b holds /a/b/c but not /a/bc.
func deepestWorktree(items []item, path string) int {
	match := -1
	for index := range items {
		if pathWithin(path, items[index].cwd) && (match < 0 || len(items[index].cwd) > len(items[match].cwd)) {
			match = index
		}
	}
	return match
}

// attachSubagents gives each subagent to the worktree its folder is in, by
// the rule agents follow.
func attachSubagents(items []item, subagents []subagent) {
	for index := range items {
		items[index].subagents = nil
	}
	for _, child := range subagents {
		if match := deepestWorktree(items, child.cwd); match >= 0 {
			items[match].subagents = append(items[match].subagents, child)
		}
	}
}

func preferAgent(candidate, current item) bool {
	if (candidate.status == "question") != (current.status == "question") {
		return candidate.status == "question"
	}
	if candidate.current != current.current {
		return candidate.current
	}
	if (candidate.status == "working") != (current.status == "working") {
		return candidate.status == "working"
	}
	return candidate.updated.After(current.updated)
}

func listWorktrees(cwd string) ([]worktree, string, error) {
	currentOutput, err := gitOutput(cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, "", err
	}
	output, err := gitOutput(cwd, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, "", err
	}
	return parseWorktrees([]byte(output)), strings.TrimSpace(string(currentOutput)), nil
}

func parseWorktrees(output []byte) []worktree {
	var result []worktree
	var current worktree
	appendCurrent := func() {
		if current.path == "" {
			return
		}
		if current.branch == "" {
			current.branch = "detached"
		}
		result = append(result, current)
		current = worktree{}
	}
	for _, field := range bytes.Split(output, []byte{0}) {
		if len(field) == 0 {
			appendCurrent()
			continue
		}
		value := string(field)
		switch {
		case strings.HasPrefix(value, "worktree "):
			current.path = strings.TrimPrefix(value, "worktree ")
		case strings.HasPrefix(value, "branch refs/heads/"):
			current.branch = strings.TrimPrefix(value, "branch refs/heads/")
		case value == "bare":
			current.bare = true
		case strings.HasPrefix(value, "locked"):
			current.locked = true
		case strings.HasPrefix(value, "prunable"):
			current.prunable = true
		}
	}
	appendCurrent()
	return result
}

func gitOutput(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), metadataTimeout)
	defer cancel()
	return gitOutputContext(ctx, dir, args...)
}

// gitOutputContext is gitOutput for callers that need a longer deadline than
// metadataTimeout, such as status before a worktree action.
func gitOutputContext(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := boundedCommand(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	output, err := cmd.Output()
	if err != nil {
		return string(output), gitCommandError(args, output, err)
	}
	return string(output), nil
}

func gitCommandError(args []string, output []byte, err error) error {
	message := strings.TrimSpace(string(output))
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		message = strings.TrimSpace(string(exit.Stderr))
	}
	command := "git"
	if len(args) > 0 {
		command += " " + strings.Join(args, " ")
	}
	if message == "" {
		return fmt.Errorf("%s: %w", command, err)
	}
	return fmt.Errorf("%s: %s", command, truncate(safeText(message), 160))
}

func gitErrorLine(err error) string {
	return "(Git unavailable: " + truncate(safeText(err.Error()), 160) + ")"
}

type cappedBuffer struct {
	bytes.Buffer
	limit     int
	truncated bool
}

func (buffer *cappedBuffer) Write(data []byte) (int, error) {
	length := len(data)
	remaining := max(0, buffer.limit-buffer.Len())
	if remaining < length {
		buffer.truncated = true
		data = data[:remaining]
	}
	_, _ = buffer.Buffer.Write(data)
	return length, nil
}

func gitOutputLimited(dir string, limit int, args ...string) (string, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), metadataTimeout)
	defer cancel()
	cmd := boundedCommand(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	output := cappedBuffer{limit: limit}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &stderr
	err := cmd.Run()
	if err != nil {
		err = gitCommandError(args, stderr.Bytes(), err)
	}
	return output.String(), output.truncated, err
}

func diffStats(dir string) (int, int) {
	output, err := gitOutput(dir, "diff", "--numstat", "HEAD")
	if err != nil {
		staged, _ := gitOutput(dir, "diff", "--numstat", "--cached")
		unstaged, _ := gitOutput(dir, "diff", "--numstat")
		output = staged + "\n" + unstaged
	}
	return parseDiffStats(output)
}

func diffStatsRange(dir, revision string) (int, int) {
	output, _ := gitOutput(dir, "diff", "--numstat", revision)
	return parseDiffStats(output)
}

func parseDiffStats(output string) (int, int) {
	var added, removed int
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		var a, r int
		if _, err := fmt.Sscanf(line, "%d\t%d\t", &a, &r); err == nil {
			added += a
			removed += r
		}
	}
	return added, removed
}

func jump(item item) error {
	switch item.kind {
	case "session":
		return jumpTmuxPane(item)
	case "worktree":
		if item.pane != "" {
			return jumpTmuxPane(item)
		}
		return openTmuxWorktree(item)
	case "tmux-session":
		return jumpTmuxSession(item)
	case "thread":
		return openThread(item, false)
	default:
		return fmt.Errorf("unknown item type %q", item.kind)
	}
}

func (item item) display() string {
	kind, marker := "PI", " "
	if item.current {
		marker = "@"
	}
	if item.kind == "worktree" {
		kind = "WT"
		if item.dirty {
			marker += "*"
		}
	}
	age := ""
	if !item.updated.IsZero() {
		age = relativeAge(item.updated)
	}
	return fmt.Sprintf("%-2s %-2s %-52s  %-45s %s", kind, marker, truncate(safeText(item.title), 52), safeText(compactHome(item.cwd)), age)
}

func compactHome(path string) string {
	home, err := os.UserHomeDir()
	if err == nil && (path == home || strings.HasPrefix(path, home+string(os.PathSeparator))) {
		return "~" + strings.TrimPrefix(path, home)
	}
	return path
}

func samePath(a, b string) bool { return filepath.Clean(a) == filepath.Clean(b) }

func pathWithin(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func safeText(value string) string {
	return strings.Join(strings.Fields(safeLine(value)), " ")
}

func safeLine(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
}

func truncate(value string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	if max == 1 {
		return "…"
	}
	return string(runes[:max-1]) + "…"
}

func relativeAge(value time.Time) string {
	duration := time.Since(value)
	switch {
	case duration < 0:
		return value.Format("2006-01-02")
	case duration < time.Minute:
		return "now"
	case duration < time.Hour:
		return fmt.Sprintf("%dm", int(duration.Minutes()))
	case duration < 24*time.Hour:
		return fmt.Sprintf("%dh", int(duration.Hours()))
	case duration < 30*24*time.Hour:
		return fmt.Sprintf("%dd", int(duration.Hours()/24))
	default:
		return value.Format("2006-01-02")
	}
}

func exitOnError(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "jumpmux:", err)
		os.Exit(1)
	}
}

// statusHasTracked reports tracked changes, so a clean tree skips `git diff`.
func statusHasTracked(status string) bool {
	for _, line := range strings.Split(status, "\n") {
		if line != "" && line[0] != '#' && line[0] != '?' && line[0] != '!' {
			return true
		}
	}
	return false
}

// statusUntracked reads untracked paths from `git status --porcelain=v2 -uall`,
// which replaces a separate `git ls-files --others` scan. Git C-quotes unusual
// names; strconv.Unquote accepts its octal escapes.
func statusUntracked(status string) []string {
	var names []string
	for _, line := range strings.Split(status, "\n") {
		name, ok := strings.CutPrefix(line, "? ")
		if !ok {
			continue
		}
		if strings.HasPrefix(name, "\"") {
			if unquoted, err := strconv.Unquote(name); err == nil {
				name = unquoted
			}
		}
		names = append(names, name)
	}
	return names
}

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type cachedGitStatus struct {
	Branch           string `json:"branch,omitempty"`
	BaseBranch       string `json:"base_branch,omitempty"`
	Dirty            bool   `json:"dirty,omitempty"`
	CommittedAdded   int    `json:"committed_added,omitempty"`
	CommittedRemoved int    `json:"committed_removed,omitempty"`
	Added            int    `json:"added,omitempty"`
	Removed          int    `json:"removed,omitempty"`
	Untracked        int    `json:"untracked,omitempty"`
	Ahead            int    `json:"ahead,omitempty"`
	Behind           int    `json:"behind,omitempty"`
	HasConflict      bool   `json:"has_conflict,omitempty"`
	IsRebasing       bool   `json:"is_rebasing,omitempty"`
}

// cachedWorktreeList is the last run's worktree list, shown before Git answers. It applies
// only to its own scope: the same launch folder, or any folder when all repositories show.
type cachedWorktreeList struct {
	Cwd       string           `json:"cwd"`
	AllRepos  bool             `json:"all_repos,omitempty"`
	Worktrees []cachedWorktree `json:"worktrees"`
}

type cachedWorktree struct {
	Path     string `json:"path"`
	Repo     string `json:"repo"`
	Branch   string `json:"branch,omitempty"`
	Primary  bool   `json:"primary,omitempty"`
	Locked   bool   `json:"locked,omitempty"`
	Prunable bool   `json:"prunable,omitempty"`
}

func worktreeListCachePath() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "jumpmux", "worktree_list_cache.json"), nil
}

func loadWorktreeListCache(cwd string, allRepos bool) []item {
	path, err := worktreeListCachePath()
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var cached cachedWorktreeList
	if json.Unmarshal(data, &cached) != nil || cached.AllRepos != allRepos || (!allRepos && cached.Cwd != cwd) {
		return nil
	}
	items := make([]item, 0, len(cached.Worktrees))
	for _, worktree := range cached.Worktrees {
		items = append(items, item{
			kind: "worktree", target: worktree.Path, cwd: worktree.Path, repo: worktree.Repo,
			branch: worktree.Branch, title: worktree.Branch,
			primary: worktree.Primary, locked: worktree.Locked, prunable: worktree.Prunable,
		})
	}
	return items
}

func saveWorktreeListCache(cwd string, allRepos bool, worktrees []item) error {
	cached := cachedWorktreeList{Cwd: cwd, AllRepos: allRepos, Worktrees: make([]cachedWorktree, 0, len(worktrees))}
	for _, worktree := range worktrees {
		cached.Worktrees = append(cached.Worktrees, cachedWorktree{
			Path: worktree.cwd, Repo: worktree.repo, Branch: worktree.branch,
			Primary: worktree.primary, Locked: worktree.locked, Prunable: worktree.prunable,
		})
	}
	data, err := json.Marshal(cached)
	if err != nil {
		return err
	}
	path, err := worktreeListCachePath()
	if err != nil {
		return err
	}
	return atomicWrite(path, append(data, '\n'), 0o600)
}

func gitStatusCachePath() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "jumpmux", "git_status_cache.json"), nil
}

func loadGitStatusCache() map[string]item {
	path, err := gitStatusCachePath()
	if err != nil {
		return map[string]item{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]item{}
	}
	var cached map[string]cachedGitStatus
	if json.Unmarshal(data, &cached) != nil {
		return map[string]item{}
	}
	items := make(map[string]item, len(cached))
	for path, status := range cached {
		items[path] = status.item(path)
	}
	return items
}

func saveGitStatusCache(items map[string]item) error {
	cached := make(map[string]cachedGitStatus, len(items))
	for path, item := range items {
		if item.gitLoaded {
			cached[path] = cachedGitStatusFrom(item)
		}
	}
	data, err := json.Marshal(cached)
	if err != nil {
		return err
	}
	path, err := gitStatusCachePath()
	if err != nil {
		return err
	}
	return atomicWrite(path, append(data, '\n'), 0o600)
}

func cachedGitStatusFrom(item item) cachedGitStatus {
	return cachedGitStatus{
		Branch: item.branch, BaseBranch: item.baseBranch, Dirty: item.dirty,
		CommittedAdded: item.committedAdded, CommittedRemoved: item.committedRemoved,
		Added: item.added, Removed: item.removed, Untracked: item.untracked,
		Ahead: item.ahead, Behind: item.behind, HasConflict: item.hasConflict,
		IsRebasing: item.isRebasing,
	}
}

func (status cachedGitStatus) item(path string) item {
	return item{
		kind: "worktree", target: path, cwd: path, gitLoaded: true,
		branch: status.Branch, baseBranch: status.BaseBranch, dirty: status.Dirty,
		committedAdded: status.CommittedAdded, committedRemoved: status.CommittedRemoved,
		added: status.Added, removed: status.Removed, untracked: status.Untracked,
		ahead: status.Ahead, behind: status.Behind, hasConflict: status.HasConflict,
		isRebasing: status.IsRebasing,
	}
}

package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

var (
	ErrWorktreeDirty    = errors.New("worktree has uncommitted changes or ignored files")
	ErrDetachedWorktree = errors.New("create a branch for the detached worktree's commits before removing it")
)

type WorktreeIgnoredError struct {
	Count int
}

func (e *WorktreeIgnoredError) Error() string { return ErrWorktreeDirty.Error() }
func (e *WorktreeIgnoredError) Unwrap() error { return ErrWorktreeDirty }

// WorktreeRemoval describes Git's current view of a removal candidate.
type WorktreeRemoval struct {
	Branch         string
	Uncommitted    int
	Ignored        int
	Unmerged       int // -1 if the base could not be compared
	PreserveBranch bool
	DetachedAtRisk bool
	path           string
}

// InspectWorktreeRemoval only accepts a Git-registered linked checkout.
func InspectWorktreeRemoval(ctx context.Context, repoRoot, worktreePath, base string) (WorktreeRemoval, error) {
	root, path := expandHome(repoRoot), expandHome(worktreePath)
	if !filepath.IsAbs(root) || !filepath.IsAbs(path) {
		return WorktreeRemoval{}, errors.New("worktree and repository paths must be absolute")
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return WorktreeRemoval{}, err
	}
	pathInfo, err := os.Stat(path)
	if err != nil {
		return WorktreeRemoval{}, err
	}
	if os.SameFile(rootInfo, pathInfo) {
		return WorktreeRemoval{}, errors.New("cannot remove the repository checkout")
	}
	listed, err := runGit(ctx, root, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return WorktreeRemoval{}, err
	}
	var state WorktreeRemoval
	// Git always lists the main checkout first. Use the registered path and
	// branch so stale metadata cannot delete a different directory or branch.
	_, linked, _ := strings.Cut(listed, "\x00\x00")
	for entry := range strings.SplitSeq(linked, "\x00\x00") {
		line, rest, _ := strings.Cut(entry, "\x00")
		registered, ok := strings.CutPrefix(line, "worktree ")
		if !ok {
			continue
		}
		info, err := os.Stat(registered)
		if err != nil || !os.SameFile(info, pathInfo) {
			continue
		}
		state.path = registered
		for field := range strings.SplitSeq(rest, "\x00") {
			if branch, ok := strings.CutPrefix(field, "branch refs/heads/"); ok {
				state.Branch = branch
			}
		}
		break
	}
	if state.path == "" {
		return WorktreeRemoval{}, errors.New("directory is not a registered linked worktree of this repository")
	}
	status, err := runGit(ctx, state.path, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored=matching", "--no-renames", "--ignore-submodules=none")
	if err != nil {
		return WorktreeRemoval{}, err
	}
	for entry := range strings.SplitSeq(strings.TrimSuffix(status, "\x00"), "\x00") {
		if entry == "" {
			continue
		}
		if name, ignored := strings.CutPrefix(entry, "!! "); ignored {
			// Git removes ignored paths even without --force. MyCode's own setup
			// symlinks are safe to remove because the originals live outside it.
			if !isSetupLink(root, state.path, name) {
				state.Ignored++
			}
		} else {
			state.Uncommitted++
		}
	}
	state.Unmerged = -1
	for _, ref := range []string{"refs/heads/" + base, "refs/remotes/origin/" + base} {
		if base == "" || base == state.Branch {
			break
		}
		out, err := runGit(ctx, state.path, "rev-list", "--count", ref+"..HEAD", "--")
		if err != nil {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimSpace(out)); err == nil {
			state.Unmerged = n
			break
		}
	}
	state.PreserveBranch = state.Branch != "" && state.Unmerged != 0
	state.DetachedAtRisk = state.Branch == "" && state.Unmerged != 0
	return state, nil
}

// RemoveWorktree rechecks the candidate and asks Git to remove it without force.
// A branch with unmerged commits, or without a trustworthy base, is retained.
func RemoveWorktree(ctx context.Context, repoRoot, worktreePath, base string) (WorktreeRemoval, error) {
	return removeWorktree(ctx, repoRoot, worktreePath, base, false)
}

// RemoveWorktreeIncludingIgnored allows removal of a clean checkout containing ignored files.
func RemoveWorktreeIncludingIgnored(ctx context.Context, repoRoot, worktreePath, base string) (WorktreeRemoval, error) {
	return removeWorktree(ctx, repoRoot, worktreePath, base, true)
}

func removeWorktree(ctx context.Context, repoRoot, worktreePath, base string, discardIgnored bool) (WorktreeRemoval, error) {
	state, err := InspectWorktreeRemoval(ctx, repoRoot, worktreePath, base)
	if err != nil {
		return state, err
	}
	if state.Uncommitted > 0 {
		return state, ErrWorktreeDirty
	}
	if state.DetachedAtRisk {
		return state, ErrDetachedWorktree
	}
	if state.Ignored > 0 && !discardIgnored {
		return state, &WorktreeIgnoredError{Count: state.Ignored}
	}
	// Git removes ignored files without --force and still protects local edits,
	// initialized submodules, and locked worktrees.
	root := expandHome(repoRoot)
	if _, err := runGit(ctx, root, "worktree", "remove", "--", state.path); err != nil {
		return state, fmt.Errorf("remove worktree: %w", err)
	}
	if state.Branch != "" && !state.PreserveBranch {
		if _, err := runGit(ctx, root, "branch", "-d", "--", state.Branch); err != nil {
			state.PreserveBranch = true
		}
	}
	return state, nil
}

func isSetupLink(root, worktree, name string) bool {
	if name != ".env" && name != ".env.local" {
		return false
	}
	target, err := os.Readlink(filepath.Join(worktree, name))
	return err == nil && filepath.Clean(target) == filepath.Join(root, name)
}

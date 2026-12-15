package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The caller resolves these four values from the registered project and node
// session. None of them may be supplied by a remote worktree action.
type WorkflowTree struct {
	Root, Path, Branch, Base string
}

type WorkflowTreeRequest struct {
	Action string `json:"action"`
	Index  int    `json:"index,omitempty"`
	Head   string `json:"head,omitempty"`
	Target string `json:"target,omitempty"`
}

type WorkflowTreeResult struct {
	Branch      string `json:"branch"`
	Base        string `json:"base"`
	Head        string `json:"head"`
	Target      string `json:"target"`
	TargetReady bool   `json:"target_ready"`
	Commits     int    `json:"commits"`
	Uncommitted int    `json:"uncommitted"`
	Ignored     int    `json:"ignored"`
	Count       int    `json:"count"`
	Index       int    `json:"index"`
	File        string `json:"file,omitempty"` // Git-relative, never a host path.
	Before      string `json:"before,omitempty"`
	After       string `json:"after,omitempty"`
	Local       bool   `json:"local,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
}

var ErrWorkflowTreeChanged = errors.New("review the current workflow worktree before continuing")
var ErrWorkflowMergeConflict = errors.New("workflow branch could not be merged cleanly")

// Check both the registered worktree and its own view of HEAD. A stale path
// or replaced .git file must never redirect an operation to a parent repo.
func workflowCheckout(ctx context.Context, path, branch, head string) bool {
	root, err := runGit(ctx, path, "rev-parse", "--show-toplevel")
	if err != nil || !sameBinaryPath(path, strings.TrimRight(root, "\r\n")) {
		return false
	}
	ref, err := runGit(ctx, path, "symbolic-ref", "-q", "HEAD")
	return err == nil && strings.TrimSpace(ref) == "refs/heads/"+branch && HeadSHA(ctx, path) == head
}

func workflowGitDir(ctx context.Context, path string) string {
	dir, err := runGit(ctx, path, "rev-parse", "--git-common-dir")
	if err != nil {
		return ""
	}
	dir = strings.TrimRight(dir, "\r\n")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(path, dir)
	}
	return dir
}

// A conflicted cherry-pick, rebase or merge can have a clean index while Git
// still needs that checkout and its per-worktree sequencer state.
func workflowGitIdle(ctx context.Context, path string) bool {
	dir, err := runGit(ctx, path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return false
	}
	dir = strings.TrimRight(dir, "\r\n")
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_START", "rebase-merge", "rebase-apply", "sequencer"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

// Ignore only Git's registered nested checkouts in the main workspace.
// MyCode's default worktree parent is <repo>/.worktrees.
func workflowTargetClean(ctx context.Context, root string) bool {
	entries, err := WorktreeStatus(ctx, root)
	if err != nil {
		return false
	}
	if len(entries) == 0 {
		return true
	}
	trees, err := ListWorktrees(ctx, root)
	if err != nil {
		return false
	}
	for _, e := range entries {
		linked := false
		if e.ChangeKind == "A" && strings.HasSuffix(e.Path, "/") {
			for _, tree := range trees {
				if sameBinaryPath(tree.Path, filepath.Join(root, e.Path)) {
					linked = true
					break
				}
			}
		}
		if !linked {
			return false
		}
	}
	return true
}

func (t WorkflowTree) Apply(ctx context.Context, in WorkflowTreeRequest) (WorkflowTreeResult, error) {
	var out WorkflowTreeResult
	t.Root, t.Path = expandHome(t.Root), expandHome(t.Path)
	state, err := InspectWorktreeRemoval(ctx, t.Root, t.Path, t.Base)
	if err != nil {
		return out, err
	}
	if t.Branch == "" || t.Branch != state.Branch || t.Base == "" || t.Branch == t.Base || state.Unmerged < 0 {
		return out, ErrWorkflowTreeChanged
	}
	// Always compare against a local branch, never a remote tracking ref.
	resolve := func(branch string) string {
		if _, err := runGit(ctx, t.Root, "check-ref-format", "refs/heads/"+branch); err != nil {
			return ""
		}
		sha, err := runGit(ctx, t.Root, "rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
		if err != nil {
			return ""
		}
		return strings.TrimSpace(sha)
	}
	out = WorkflowTreeResult{Branch: t.Branch, Base: t.Base, Commits: state.Unmerged, Uncommitted: state.Uncommitted, Ignored: state.Ignored, Head: resolve(t.Branch), Target: resolve(t.Base)}
	if out.Head == "" || out.Target == "" || !workflowCheckout(ctx, t.Path, t.Branch, out.Head) ||
		!sameBinaryPath(workflowGitDir(ctx, t.Root), workflowGitDir(ctx, t.Path)) ||
		(in.Action != "review" && (in.Head != out.Head || in.Target != out.Target)) {
		return out, ErrWorkflowTreeChanged
	}
	if !workflowGitIdle(ctx, t.Path) {
		return out, ErrWorkflowTreeChanged
	}
	out.TargetReady = workflowCheckout(ctx, t.Root, t.Base, out.Target) && workflowGitIdle(ctx, t.Root) && workflowTargetClean(ctx, t.Root)
	ancestor, err := runGit(ctx, t.Root, "merge-base", out.Head, out.Target)
	if err != nil {
		return out, err
	}
	ancestor = strings.TrimSpace(ancestor)
	switch in.Action {
	case "review", "diff":
		return out.preview(ctx, t.Path, ancestor, in.Index)
	case "cleanup":
		if out.Uncommitted != 0 || out.Ignored != 0 {
			return out, ErrWorktreeDirty
		}
		if ancestor != out.Head || out.Commits != 0 {
			return out, ErrWorkflowTreeChanged
		}
		// Deliberately keep the branch. Git itself rechecks tracked and
		// untracked changes, locks and submodules. Never pass --force.
		latest, err := InspectWorktreeRemoval(ctx, t.Root, t.Path, t.Base)
		if err != nil {
			return out, err
		}
		if latest.Branch != t.Branch || latest.Unmerged != 0 || latest.Uncommitted != 0 || latest.Ignored != 0 || latest.path != state.path {
			return out, ErrWorkflowTreeChanged
		}
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		_, err = runGit(context.WithoutCancel(ctx), t.Root, "worktree", "remove", "--", state.path)
		return out, err
	case "merge":
		if out.Uncommitted != 0 || !out.TargetReady {
			return out, ErrWorktreeDirty
		}
		if ancestor == out.Head {
			return out, ErrWorkflowTreeChanged
		}
		if ancestor != out.Target {
			// Test parallel branches without touching either index or checkout.
			// Older Git versions without merge-tree --write-tree fail closed.
			if _, err := runGit(ctx, t.Root, "merge-tree", "--write-tree", out.Target, out.Head); err != nil {
				return out, ErrWorkflowMergeConflict
			}
		}
		if !workflowCheckout(ctx, t.Root, t.Base, out.Target) || !workflowCheckout(ctx, t.Path, t.Branch, out.Head) {
			return out, ErrWorkflowTreeChanged
		}
		// Merge the reviewed object, never a moving branch. Respect local
		// commit hooks and forbid auto-stashing or overwriting ignored files.
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		// Finish applying the verified merge if the local viewer disconnects.
		mergeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		_, err = runGit(mergeCtx, t.Root, "merge", "--ff", "--no-squash", "--commit", "--no-edit", "--no-autostash", "--no-overwrite-ignore", "-m", fmt.Sprintf("Merge %s into %s", t.Branch, t.Base), "--", out.Head)
		if err == nil && !IsAncestor(mergeCtx, t.Root, out.Head, "refs/heads/"+t.Base) {
			return out, ErrWorkflowTreeChanged
		}
	default:
		err = ErrWorkflowTreeChanged
	}
	return out, err
}

// Page by file, reading only the selected pair of bounded blobs. Include
// pending edits separately so a staged change never hides a committed one.
func (out WorkflowTreeResult) preview(ctx context.Context, path, ancestor string, index int) (WorkflowTreeResult, error) {
	raw, err := runGit(ctx, path, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-status", "-z", ancestor, out.Head, "--")
	if err != nil {
		return out, err
	}
	var kind string
	for raw != "" {
		status, rest, _ := strings.Cut(raw, "\x00")
		var name string
		name, raw, _ = strings.Cut(rest, "\x00")
		if name == "" || !filepath.IsLocal(name) {
			return out, ErrWorkflowTreeChanged
		}
		if out.Count == index {
			kind, out.File = status, name
		}
		out.Count++
	}
	committed := out.Count
	var pending []WorktreeEntry
	if out.Uncommitted > 0 {
		pending, err = WorktreeStatus(ctx, path)
		if err != nil {
			return out, err
		}
		out.Count += len(pending)
	}
	if index < 0 || index >= max(out.Count, 1) {
		return out, ErrWorkflowTreeChanged
	}
	if out.Count == 0 {
		return out, nil
	}
	out.Index = index
	if index >= committed {
		entry := pending[index-committed]
		out.File, out.Local = entry.Path, true
		if entry.blob != "" {
			out.Before, err = readDiffBlob(ctx, path, entry.blob)
		}
		if err == nil && entry.ChangeKind != "D" {
			out.After, err = workflowLocalFile(path, entry.Path)
		}
	} else {
		if kind != "A" {
			out.Before, err = readDiffBlob(ctx, path, ancestor+":"+out.File)
		}
		if err == nil && kind != "D" {
			out.After, err = readDiffBlob(ctx, path, out.Head+":"+out.File)
		}
	}
	if err != nil || out.Before == out.After {
		out.Unavailable = true
	}
	return out, ctx.Err()
}

func workflowLocalFile(dir, path string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", ErrWorkflowTreeChanged
	}
	f, err := root.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", ErrWorkflowTreeChanged
	}
	return readDiffContent(f, info.Size())
}

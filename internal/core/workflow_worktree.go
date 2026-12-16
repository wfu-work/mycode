package core

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/task"
	"mycode/internal/git"
	"mycode/internal/storage"
)

type WorkflowTreeRequest = git.WorkflowTreeRequest
type WorkflowTreeResult = git.WorkflowTreeResult

var workflowBranch = regexp.MustCompile(`^feat/workflow-[0-9a-f]{12}(-[0-9]+)?$`)

// A worktree action only accepts a workflow/node identity and the reviewed
// commit pair. The host supplies its own registered repo and session records.
func (s *WorkflowService) ResolveWorkflowTree(runID, nodeID string, repo Repo, th Thread, action string) (git.WorkflowTree, error) {
	g, err := s.Get(runID)
	if err != nil {
		return git.WorkflowTree{}, err
	}
	if g.FinishedAt.IsZero() || (action == "cleanup" && g.Status != task.Succeeded) {
		return git.WorkflowTree{}, ErrWorktreeBusy
	}
	if g.RepoID == "" || repo.ID != g.RepoID || repo.NonGit || th.ID == "" || th.Workspace != "worktree" || th.RepoID != g.RepoID ||
		!workflowBranch.MatchString(th.Branch) || filepath.Base(th.WorktreePath) != strings.TrimPrefix(th.Branch, "feat/") {
		return git.WorkflowTree{}, ErrWorkflowInvalid
	}
	for _, n := range g.Nodes {
		if n.ID == nodeID && n.ThreadID == th.ID {
			return git.WorkflowTree{Root: repo.Path, Path: th.WorktreePath, Branch: th.Branch, Base: th.BaseBranch}, nil
		}
	}
	return git.WorkflowTree{}, ErrWorkflowNotFound
}

// WorkflowWorktree serves an independent host. Desktop uses the same resolver
// with UI-owned session records and takes its corresponding worktree lock.
func (e *Engine) WorkflowWorktree(ctx context.Context, runID, nodeID string, in WorkflowTreeRequest) (WorkflowTreeResult, error) {
	var out WorkflowTreeResult
	g, err := e.Workflows().Get(runID)
	if err != nil {
		return out, err
	}
	var id string
	for _, n := range g.Nodes {
		if n.ID == nodeID {
			id = n.ThreadID
			break
		}
	}
	if id == "" {
		return out, ErrWorkflowNotFound
	}
	e.mu.Lock()
	th := e.findThreadLocked(id)
	repo, err := e.workspace.Resolve(g.RepoID)
	if th == nil || err != nil || e.closed {
		e.mu.Unlock()
		return out, ErrWorkflowNotFound
	}
	tree, err := e.Workflows().ResolveWorkflowTree(runID, nodeID, repo, *th, in.Action)
	if err != nil {
		e.mu.Unlock()
		return out, err
	}
	source, target := filepath.Clean(tree.Path), filepath.Clean(tree.Root)
	provider := th.Provider
	for _, other := range e.threads {
		path := filepath.Clean(other.WorktreePath)
		if path != source && path != target {
			continue
		}
		if (path == source && other.ID != id && in.Action == "cleanup") || e.activeRuns[other.ID] != nil || other.hasDesktopRun() || len(other.queue) > 0 {
			e.mu.Unlock()
			return out, ErrWorktreeBusy
		}
	}
	if e.removingWorktrees[source] || e.removingWorktrees[target] {
		e.mu.Unlock()
		return out, ErrWorktreeBusy
	}
	e.tryLockWorktreeRemovalLocked(source)
	e.tryLockWorktreeRemovalLocked(target)
	e.mu.Unlock()
	out, err = tree.Apply(ctx, in)
	e.mu.Lock()
	delete(e.removingWorktrees, source)
	delete(e.removingWorktrees, target)
	cleaned := err == nil && in.Action == "cleanup"
	if cleaned {
		// Preserve the transcript but never revive an agent session whose
		// original working directory has been removed.
		th.Workspace, th.WorktreePath, th.RepoID, th.RepoName = "quick", "", "", ""
		th.Branch, th.BaseBranch, th.SessionID = "quick", "", ""
		th.Diffs, th.diffSnapshot, th.Added, th.Deleted = nil, nil, 0, 0
		if pErr := e.persistLocked(); !storage.Committed(pErr) {
			err = pErr
		}
	}
	e.mu.Unlock()
	if cleaned {
		e.WorkflowTreeRemoved(repo, id, provider, tree)
	}
	return out, err
}

func (e *Engine) WorkflowTreeRemoved(repo Repo, id, provider string, tree git.WorkflowTree) {
	e.firePluginHookAsync(plugin.HookRequest{
		Stage: plugin.HookOnWorktreeRemove, RepoID: repo.ID, RepoName: repo.Name, ThreadID: id, Provider: provider,
		WorktreePath: tree.Path, Branch: tree.Branch, BaseBranch: tree.Base,
	})
	e.Events().ThreadUpdated(id)
}

package mycodeui

import (
	"context"
	"errors"

	"mycode/internal/core"
	"mycode/internal/git"
)

func threadWorktreeKey(t *Thread) string {
	return normalizeWorktreeKey(t.RepoID, t.WorktreePath, t.Branch)
}

func (a *App) isRemovingWorktree(t *Thread) bool {
	return t.isWorktree() && a.ensureEngine().IsRemovingWorktree(threadWorktreeKey(t))
}

func worktreeBase(t *Thread, repo *Repo) string {
	if t.BaseBranch != "" {
		return t.BaseBranch
	}
	return repo.BaseBranch
}

func (a *App) inspectWorktreeRemoval(t *Thread) {
	if t == nil || t.IsDemo {
		return
	}
	state := &a.ConfirmDelete
	state.Checking, state.Err = true, nil
	state.Inspection = git.WorktreeRemoval{}
	repo := a.repoByID(t.RepoID)
	if repo == nil {
		state.Checking, state.Err = false, core.ErrRepoNotFound
		return
	}
	root, path, base := repo.Path, t.WorktreePath, worktreeBase(t, repo)
	request := a.nextID("delete")
	state.request = request
	go func() {
		inspection, err := git.InspectWorktreeRemoval(context.Background(), root, path, base)
		a.runOnUI(func() {
			if a.ConfirmDelete.request != request {
				return
			}
			a.ConfirmDelete.Checking = false
			a.ConfirmDelete.Err = err
			a.ConfirmDelete.Inspection = inspection
			a.markOverlays()
		})
	}()
}

// deleteThreadByID starts Git work from the UI thread and delivers its result there.
func (a *App) deleteThreadByID(ctx context.Context, id string, discardIgnored bool, done func(git.WorktreeRemoval, error)) {
	t := a.threadByID(id)
	if err := ctx.Err(); err != nil {
		done(git.WorktreeRemoval{}, err)
		return
	}
	if t == nil {
		done(git.WorktreeRemoval{}, core.ErrThreadNotFound)
		return
	}
	if t.IsDemo || !t.isWorktree() {
		remove := func() {
			a.forgetWorktree(id)
			done(git.WorktreeRemoval{}, nil)
		}
		if !a.stopBackgroundBefore(remove, t) {
			remove()
		}
		return
	}
	repo := a.repoByID(t.RepoID)
	if repo == nil {
		done(git.WorktreeRemoval{}, core.ErrRepoNotFound)
		return
	}
	key := threadWorktreeKey(t)
	eng := a.ensureEngine()
	if eng.IsRemovingWorktree(key) {
		done(git.WorktreeRemoval{}, core.ErrWorktreeBusy)
		return
	}
	for _, sibling := range a.Threads {
		if !sibling.isWorktree() || threadWorktreeKey(sibling) != key {
			continue
		}
		if busy, _ := threadActiveRun(sibling); busy || sibling.WorktreeCreating {
			done(git.WorktreeRemoval{}, core.ErrWorktreeBusy)
			return
		}
	}
	release, ok := eng.BeginWorktreeRemoval(key)
	if !ok {
		done(git.WorktreeRemoval{}, core.ErrWorktreeBusy)
		return
	}
	root, path, base := repo.Path, t.WorktreePath, worktreeBase(t, repo)
	req := core.RemoveWorktreeRequest{
		RepoID:         repo.ID,
		RepoName:       repo.Name,
		RepoPath:       root,
		ThreadID:       id,
		WorktreePath:   path,
		Branch:         t.Branch,
		BaseBranch:     base,
		Provider:       string(t.Provider),
		DiscardIgnored: discardIgnored,
	}
	go func() {
		// Finish reconciling desktop state even if a remote caller disconnects.
		result, err := eng.RemoveWorktree(ctx, req)
		a.runOnUI(func() {
			release()
			// Keep sibling sessions and their history until Git removes the checkout.
			if err == nil && a.threadByID(id) == nil {
				for _, sibling := range a.Threads {
					if sibling.isWorktree() && threadWorktreeKey(sibling) == key {
						id = sibling.ID
						break
					}
				}
			}
			if err == nil {
				a.forgetWorktree(id)
			}
			done(result, err)
		})
	}()
}

func (a *App) confirmWorktreeRemoval(discardIgnored bool) {
	state := &a.ConfirmDelete
	if !state.Open || state.Removing {
		return
	}
	id, request := state.ThreadID, state.request
	state.Removing = true
	a.markOverlays()
	a.deleteThreadByID(context.Background(), id, discardIgnored, func(result git.WorktreeRemoval, err error) {
		if a.ConfirmDelete.ThreadID == id && a.ConfirmDelete.request == request {
			a.ConfirmDelete.Removing = false
			a.ConfirmDelete.Err = err
			a.ConfirmDelete.Open = err != nil && a.ConfirmDelete.Open
		}
		if err == nil && result.PreserveBranch {
			a.toast(a.tf("confirm.worktreeBranchKept", map[string]any{"branch": result.Branch}))
		}
		a.Sync()
	})
}

func (a *App) worktreeRemovalError(err error) string {
	switch {
	case errors.Is(err, core.ErrWorktreeBusy):
		return a.t("confirm.worktreeBusy")
	case errors.Is(err, git.ErrWorktreeDirty):
		return a.t("confirm.worktreeChanged")
	case errors.Is(err, git.ErrDetachedWorktree):
		return a.t("confirm.worktreeDetached")
	default:
		return a.tf("confirm.worktreeError", map[string]any{"error": err.Error()})
	}
}

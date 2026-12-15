package mycodeui

import (
	"context"
	"errors"
	"fmt"
	"time"

	"mycode/internal/components"
	"mycode/internal/contract/task"
	"mycode/internal/core"
	"mycode/internal/core/workflow"
	"mycode/internal/git"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type workflowTreePanel struct {
	rev                *ui.Signal[int]
	profile, run, node string
	background, busy   bool
	confirm, notice    string
	review             core.WorkflowTreeResult
}

func (a *App) renderWorkflowWorktree(pal components.Palette, run workflow.Snapshot, n workflow.NodeState) {
	if run.RepoID == "" || n.ThreadID == "" || run.FinishedAt.IsZero() {
		return
	}
	// A pending confirmation is valid only while this inspector is open.
	ui.OnCleanup(func() { a.workflows.worktree.confirm = "" })
	ui.Dynamic(func() {
		trackRev(&a.workflows.worktree.rev)
		a.renderWorkflowTreeReview(pal, run, n)
	})
}

func (a *App) renderWorkflowTreeReview(pal components.Palette, run workflow.Snapshot, n workflow.NodeState) {
	w := &a.workflows
	p := &w.worktree
	match := p.run == run.ID && p.node == n.ID && p.profile == a.PrefsPath && p.background == w.background
	if !w.background {
		th := a.threadByID(n.ThreadID)
		if th == nil || !th.isWorktree() || th.RepoID != run.RepoID {
			if match && p.notice == "workflow.tree.cleaned" {
				workflowLabel(pal, a.t(p.notice))
			}
			return
		}
	}
	submit := func(action string, index int) {
		if p.busy {
			return
		}
		in := core.WorkflowTreeRequest{Action: action, Index: index}
		if action != "review" {
			if !match {
				return
			}
			in.Head, in.Target = p.review.Head, p.review.Target
		}
		var review core.WorkflowTreeResult
		if match {
			review = p.review
		}
		*p = workflowTreePanel{rev: p.rev, review: review, profile: a.PrefsPath, run: run.ID, node: n.ID, background: w.background, busy: true}
		bumpSig(p.rev)
		a.applyWorkflowTree(run, n, in)
	}
	if match && p.busy && p.review.Head == "" {
		workflowLabel(pal, a.t("confirm.worktreeChecking"))
		return
	}
	if match && p.notice != "" {
		ink := pal.Warning
		if p.notice == "pr.merged" || p.notice == "workflow.tree.cleaned" {
			ink = pal.Success
		}
		ui.Text(a.t(p.notice)).Style(s.FontSize(12), s.TextColor(ink), s.Width(s.Fill))
		if p.notice == "workflow.tree.cleaned" {
			return
		}
	}
	r := p.review
	if !match || r.Head == "" {
		components.SecondaryButton(pal, a.t("workflow.tree.review"), icons.branch).Key("workflow-tree-review").Disabled(p.busy).OnClick(func() { submit("review", 0) })
		return
	}
	components.Inset(pal).Key("workflow-tree").Style(s.Width(s.Fill), s.Gap(10), s.Padding(12)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Icon(icons.branch).Style(s.FontSize(14), s.TextColor(pal.TextSecondary))
			ui.Text(r.Branch+" → "+r.Base).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(12), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(pal.Text)).Tooltip(r.Branch + " → " + r.Base)
			components.IconButton(pal, a.t("confirm.worktreeRefresh"), icons.refresh, false).Key("workflow-tree-refresh").OnClick(func() { submit("review", 0) })
		})
		if r.Count > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(r.File).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(pal.Text), s.SingleLine(true)).Tooltip(r.File)
				if r.Local {
					components.StatusPill(pal.WarningBg, pal.Warning, nil, false, a.t("workflow.tree.local"))
				}
				if r.Count > 1 {
					components.IconButton(pal, a.t("workflow.tree.previous"), icons.arrowLeft, false).Key("workflow-tree-previous").Disabled(r.Index <= 0).OnClick(func() { submit("diff", r.Index-1) })
					workflowLabel(pal, fmt.Sprintf("%d / %d", r.Index+1, r.Count))
					components.IconButton(pal, a.t("workflow.tree.next"), icons.arrowRight, false).Key("workflow-tree-next").Disabled(r.Index+1 >= r.Count).OnClick(func() { submit("diff", r.Index+1) })
				}
			})
			if r.Unavailable {
				workflowLabel(pal, a.t("workflow.tree.noPreview"))
			} else {
				diff := &editor.DiffState{Old: editor.NewBuffer(r.Before), New: editor.NewBuffer(r.After), Layout: editor.DiffUnified, Inline: editor.DiffInlineWordAlt, Indicators: editor.DiffClassic, Wrap: true}
				diff.Font.Family = pal.EffectiveMonoFont()
				editor.DiffView(diff).Key("workflow-tree-diff").Style(s.Height(154), s.Width(s.Fill))
			}
		}
		if p.busy {
			workflowLabel(pal, a.t("confirm.worktreeChecking"))
			return
		}
		warning := func(text string) { ui.Text(text).Style(s.FontSize(12), s.Width(s.Fill), s.TextColor(pal.Warning)) }
		switch {
		case r.Uncommitted > 0:
			warning(a.tf("confirm.worktreeDirty", map[string]any{"count": r.Uncommitted}))
			return
		case r.Commits > 0 && !r.TargetReady:
			warning(a.tf("workflow.tree.target", map[string]any{"base": r.Base}))
			return
		case r.Commits == 0 && r.Ignored > 0:
			warning(a.t("confirm.worktreeChanged"))
			return
		case r.Commits == 0 && run.Status != task.Succeeded:
			workflowLabel(pal, a.t("workflow.tree.retained"))
			return
		}
		action := "merge"
		if r.Commits == 0 {
			action = "cleanup"
		}
		if p.confirm == action {
			if action == "merge" {
				warning(a.tf("workflow.tree.confirmMerge", map[string]any{"head": r.Head[:min(len(r.Head), 10)], "base": r.Base, "count": r.Commits}))
			} else {
				warning(a.t("workflow.tree.confirmCleanup"))
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
				components.SecondaryButton(pal, a.t("rename.cancel"), nil).Key("workflow-tree-cancel").OnClick(func() { p.confirm = ""; bumpSig(p.rev) })
				components.PrimaryButton(pal, a.t("workflow.tree.confirm"), icons.check).Key("workflow-tree-confirm").OnClick(func() { submit(action, 0) })
			})
		} else {
			ask := func() { p.confirm = action; bumpSig(p.rev) }
			if action == "merge" {
				components.SecondaryButton(pal, a.t("workflow.tree.merge"), icons.branch).Key("workflow-tree-merge").OnClick(ask)
			} else {
				components.GhostButton(pal, a.t("workflow.tree.cleanup"), icons.trash, pal.Danger, false).Key("workflow-tree-cleanup").OnClick(ask)
			}
		}
	})
}

func (a *App) applyWorkflowTree(run workflow.Snapshot, n workflow.NodeState, in core.WorkflowTreeRequest) {
	w := &a.workflows
	p := &w.worktree
	profile := p.profile
	done := func(result core.WorkflowTreeResult, err error) {
		p.busy = false
		p.review = core.WorkflowTreeResult{}
		if a.closing.Load() || a.PrefsPath != profile {
			return
		}
		switch {
		case errors.Is(err, core.ErrWorktreeBusy):
			p.notice = "confirm.worktreeBusy"
		case errors.Is(err, git.ErrWorkflowMergeConflict):
			p.notice = "workflow.tree.conflict"
		case err != nil:
			p.notice = "workflow.tree.failed"
		case in.Action == "merge":
			p.notice = "pr.merged"
		case in.Action == "cleanup":
			p.notice = "workflow.tree.cleaned"
		default:
			p.review = result
		}
		bumpSig(p.rev)
	}
	if p.background {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			r, err := a.backgroundWorkflowWorktree(ctx, run.ID, n.ID, in)
			a.postOnUI(func() { done(r, err) })
		}()
		return
	}
	fail := func(err error) { done(core.WorkflowTreeResult{}, err) }
	th, repo := a.threadByID(n.ThreadID), a.repoByID(run.RepoID)
	if th == nil || th.IsDemo || repo == nil || repo.IsDemo {
		fail(core.ErrWorkflowNotFound)
		return
	}
	eng, r := a.ensureEngine(), toCoreRepo(*repo)
	session := core.Thread{ID: th.ID, RepoID: th.RepoID, Provider: string(th.Provider), Workspace: string(th.workspaceMode()), WorktreePath: th.WorktreePath, Branch: th.Branch, BaseBranch: th.BaseBranch}
	tree, err := eng.Workflows().ResolveWorkflowTree(run.ID, n.ID, r, session, in.Action)
	if err != nil {
		fail(err)
		return
	}
	source, target := threadWorktreeKey(th), normalizeWorktreeKey(r.ID, r.Path, r.BaseBranch)
	for _, other := range a.Threads {
		key := threadWorktreeKey(other)
		if key != source && key != target {
			continue
		}
		busy, _ := threadActiveRun(other)
		if busy || other.WorktreeCreating || other.background != nil || other.AgentTerm != nil || len(other.Queue) > 0 || (in.Action == "cleanup" && key == source && (other != th || other.Term != nil)) {
			fail(core.ErrWorktreeBusy)
			return
		}
	}
	unlock, ok := eng.BeginWorktreeRemoval(source)
	if !ok {
		fail(core.ErrWorktreeBusy)
		return
	}
	unlockTarget, ok := eng.BeginWorktreeRemoval(target)
	if !ok {
		unlock()
		fail(core.ErrWorktreeBusy)
		return
	}
	closer, _ := a.Runner.(interface{ CloseThread(string) })
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		result, err := tree.Apply(ctx, in)
		cleaned := err == nil && in.Action == "cleanup"
		if cleaned && closer != nil {
			closer.CloseThread(session.ID)
		}
		a.postOnUI(func() {
			unlock()
			unlockTarget()
			if cleaned && !a.closing.Load() && a.PrefsPath == profile && a.threadByID(session.ID) == th && th.WorktreePath == tree.Path {
				th.Workspace, th.WorktreePath, th.RepoID = WorkspaceQuick, "", ""
				th.Branch, th.BaseBranch, th.SessionID = "quick", "", ""
				th.Files = nil
				a.savePreferences()
				eng.WorkflowTreeRemoved(r, session.ID, session.Provider, tree)
				a.Sync()
			}
			done(result, err)
		})
	}()
}

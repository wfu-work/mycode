package mycodeui

import (
	"context"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core"
	"mycode/internal/git"
)

func toUIHandoffKind(kind core.HandoffKind) handoffKind {
	switch kind {
	case core.HandoffKindReview:
		return handoffReview
	case core.HandoffKindVerify:
		return handoffVerify
	default:
		return handoffContinue
	}
}

func (a *App) isWorkspaceBusyForHandoffLocked(t *Thread) bool {
	if t == nil || a.threadByID(t.ID) != t || a.isRemovingWorktree(t) {
		return true
	}
	for _, other := range a.Threads {
		if other == nil {
			continue
		}
		if other != t && (!t.hasWorkspaceDir() || other.WorktreePath != t.WorktreePath) {
			continue
		}
		busy, _ := threadActiveRun(other)
		if other.AgentTerm != nil {
			select {
			case <-other.AgentTerm.Done():
			default:
				return true
			}
		}
		if busy || other.WorktreeCreating || other.Status != StatusReady || len(other.Queue) > 0 || other.cancelTUIStart != nil {
			return true
		}
	}
	return false
}

type desktopHandoffPrep struct {
	plan   core.HandoffPlan
	input  *handoffInput
	target Provider
}

func (d *desktopRemoteAdapter) prepareDesktopHandoff(ctx context.Context, threadID string, in core.HandoffPreviewInput) (desktopHandoffPrep, error) {
	kind, err := core.NormalizeHandoffKind(in.Kind)
	if err != nil {
		return desktopHandoffPrep{}, err
	}
	uiKind := toUIHandoffKind(kind)

	// Step 1: Capture thread metadata and deferred history handle on the UI thread.
	var prefix core.Thread
	var prefsPath string
	var diffSrc core.DiffSource
	var isDemo bool
	var demoChanges []git.FileChange
	if err := d.withRealThread(ctx, false, threadID, func(th *Thread) error {
		a := d.app
		prefsPath = a.PrefsPath
		isDemo = th.IsDemo
		if th.history != nil {
			prefix.ID, prefix.History = th.ID, th.history
		}
		if kind == core.HandoffKindReview {
			if isDemo {
				for _, f := range th.Files {
					if f == nil || f.PanelDiff == nil || f.PanelDiff.Old == nil || f.PanelDiff.New == nil {
						continue
					}
					demoChanges = append(demoChanges, git.FileChange{
						Path:       f.Path,
						ChangeKind: f.ChangeKind,
						OldContent: f.PanelDiff.Old.String(),
						NewContent: f.PanelDiff.New.String(),
					})
				}
			} else if a.threadHasGitDiffs(th) {
				diffSrc.NonGit, diffSrc.SubRepos = a.threadMultiSubRepos(th)
				diffSrc.Path = expandHome(th.WorktreePath)
				diffSrc.BaseBranch = th.BaseBranch
				diffSrc.IDPrefix = "df"
			}
		}
		return nil
	}); err != nil {
		return desktopHandoffPrep{}, err
	}

	// Step 2: Resolve deferred history & fresh Git changes off the UI thread.
	if prefix.History != nil {
		if err := prefix.ResolveHistory(ctx, prefsPath); err != nil {
			return desktopHandoffPrep{}, err
		}
	}
	var patch string
	var partialPatch bool
	if kind == core.HandoffKindReview {
		var changes []git.FileChange
		if isDemo {
			changes = demoChanges
		} else if diffSrc.Path != "" {
			if c, err := diffSrc.Changes(ctx); err == nil {
				changes = c
			}
		}
		patch, partialPatch = core.BuildHandoffPatch(diffSrc.Path, changes, in.IncludeAdded, isDemo)
	}

	// Step 3: Build preview & handoffInput on the UI thread using live App state.
	var prep desktopHandoffPrep
	if err := d.withRealThread(ctx, false, threadID, func(th *Thread) error {
		a := d.app
		busy := a.isWorkspaceBusyForHandoffLocked(th)

		// Build a non-mutating view of th with any deferred history prepended.
		srcView := th
		if len(prefix.Messages) > 0 && th.history != nil {
			copied := *th
			seen := make(map[string]bool, len(prefix.Messages)+len(th.Messages))
			for _, m := range th.Messages {
				if m != nil {
					seen[m.ID] = true
				}
			}
			repaired := false
			oldMsgs := a.restoreMessages(prefix.Messages, th.Provider, seen, &repaired)
			copied.Messages = append(oldMsgs, th.Messages...)
			copied.history = nil
			srcView = &copied
		}

		var catalog []core.AgentInfo
		for _, opt := range a.selectableAgents() {
			catalog = append(catalog, core.AgentInfo{
				ID: string(opt.Provider), Name: opt.Name, Enabled: true, Installed: true,
				DefaultModel: a.defaultModelIDFor(opt.Provider),
				Permissions:  core.ConvertPermissionChoicesWithRegistry(a.providerRegistry(), agent.Provider(opt.Provider), a.lang(), a.t),
			})
		}
		hasChanges := len(th.Files) > 0
		if kind == core.HandoffKindReview {
			hasChanges = strings.Contains(patch, "@@ ")
		}
		plan, err := core.PlanHandoff(*a.projectHandoffSource(srcView), a.lang(), catalog, a.providerRegistry(), in, patch, partialPatch, hasChanges, busy)
		if err != nil {
			return err
		}
		target := Provider(plan.Preview.TargetProvider)
		h := &handoffInput{
			kind: uiKind, autoNote: plan.AutoNote, goal: plan.Goal, sourceID: th.ID,
			messages: len(th.Messages), from: th.Provider, target: target,
			mode: plan.Preview.PermissionMode, context: plan.Context, snapshot: plan.Preview.PreviewSnapshot,
		}
		prep = desktopHandoffPrep{plan: plan, input: h, target: target}
		return nil
	}); err != nil {
		return desktopHandoffPrep{}, err
	}
	return prep, nil
}

func (d *desktopRemoteAdapter) PreviewHandoff(ctx context.Context, threadID string, in core.HandoffPreviewInput) (core.HandoffPreview, error) {
	prep, err := d.prepareDesktopHandoff(ctx, threadID, in)
	if err != nil {
		return core.HandoffPreview{}, err
	}
	return prep.plan.Preview, nil
}

func (d *desktopRemoteAdapter) CreateHandoff(ctx context.Context, threadID string, in core.HandoffInput) (core.Thread, error) {
	prep, err := d.prepareDesktopHandoff(ctx, threadID, in.PreviewInput())
	if err != nil {
		return core.Thread{}, err
	}
	if err = prep.plan.Validate(in); err != nil {
		return core.Thread{}, err
	}

	var created core.Thread
	if err := d.withRealThread(ctx, true, threadID, func(src *Thread) error {
		a := d.app
		if a.isWorkspaceBusyForHandoffLocked(src) {
			return core.ErrHandoffBusy
		}
		if prep.target == src.Provider || !a.canSelectAgent(prep.target) {
			return core.ErrHandoffUnavailable
		}

		modelID := prep.plan.ModelID
		if src.Provider != prep.input.from || len(src.Messages) != prep.input.messages || modelID != a.defaultModelIDFor(prep.target) || prep.input.mode != a.handoffMode(prep.input.kind, prep.target) {
			return core.ErrPreviewChanged
		}
		effort := a.defaultEffortFor(prep.target)
		displayLabel := a.composerModelLabel(prep.target, modelID, effort, false)
		title := src.displayTitle()
		switch prep.plan.Preview.Kind {
		case core.HandoffKindReview:
			title = a.t("handoff.review") + " · " + title
		case core.HandoffKindVerify:
			title = a.t("handoff.verify") + " · " + title
		}

		targetID, runID := core.ReservedIDs(ctx)
		if targetID == "" {
			targetID = a.nextID("th")
		}
		target := &Thread{
			ID:            targetID,
			RepoID:        src.RepoID,
			Title:         title,
			Branch:        src.Branch,
			BaseBranch:    src.BaseBranch,
			WorktreePath:  src.WorktreePath,
			Workspace:     src.workspaceMode(),
			Provider:      prep.target,
			ModelID:       modelID,
			Effort:        effort,
			ModelLabel:    displayLabel,
			Mode:          prep.input.mode,
			Status:        StatusReady,
			StartedAt:     time.Now(),
			LastActiveAt:  time.Now(),
			IsDemo:        src.IsDemo,
			Files:         cloneHandoffFiles(src),
			HandoffSource: src.ID,
			HandoffGoal:   handoffClip(prep.plan.Goal, 8000),
		}
		a.Threads = append([]*Thread{target}, a.Threads...)
		if a.ActiveThreadID == "" {
			a.selectThread(target.ID)
		}
		a.markSidebar()
		a.markTabs()
		a.saveThreads(target)
		a.events().ThreadCreated(target.ID, nil)
		if !target.IsDemo && a.threadHasGitDiffs(target) {
			a.refreshThreadDiffsAsync(target, nil, false)
		}
		a.dispatchQueuedMessage(nil, target, QueuedMessage{
			ID: runID, Text: prep.plan.DisplayNote,
			handoff: prep.input,
		})
		a.Sync()
		created = d.convertThreadLocked(target, nil, true)
		return nil
	}); err != nil {
		return core.Thread{}, err
	}
	return created, nil
}

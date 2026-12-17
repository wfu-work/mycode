package mycodeui

import (
	"context"
	"fmt"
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
	preview core.HandoffPreview
	input   *handoffInput
	note    string
	goal    string
	target  Provider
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

		selectable := a.selectableAgents()
		eligible := make([]core.HandoffAgentOption, 0, len(selectable))
		defaultIdx := -1
		for _, opt := range selectable {
			if opt.Provider == th.Provider {
				continue
			}
			mode := a.handoffMode(uiKind, opt.Provider)
			permLabel := a.permissionLabel(a.permissionModeOption(opt.Provider, mode))
			modelLabel := a.defaultModelIDFor(opt.Provider)
			if modelLabel == "" {
				modelLabel = a.t("model.default")
			}
			item := core.HandoffAgentOption{
				Provider:        string(opt.Provider),
				Name:            opt.Name,
				DefaultModel:    modelLabel,
				PermissionMode:  mode,
				PermissionLabel: permLabel,
				ReadOnly:        mode == agent.ModeCodexReadOnly,
			}
			if defaultIdx < 0 || opt.Provider == ProviderCodex {
				defaultIdx = len(eligible)
			}
			eligible = append(eligible, item)
		}

		var selectedOpt core.HandoffAgentOption
		requestedTarget := strings.ToLower(strings.TrimSpace(in.TargetProvider))
		if requestedTarget != "" {
			for _, item := range eligible {
				if strings.EqualFold(item.Provider, requestedTarget) {
					selectedOpt = item
					break
				}
			}
		} else if defaultIdx >= 0 {
			selectedOpt = eligible[defaultIdx]
		}

		defaultGoal := handoffGoal(srcView)
		goal := strings.TrimSpace(in.Goal)
		if kind == core.HandoffKindContinue || goal == "" {
			goal = defaultGoal
		}

		targetProv := Provider(selectedOpt.Provider)
		h := a.makeHandoff(srcView, uiKind, targetProv, goal, patch, in.ExtendedHistory)
		note := strings.TrimSpace(in.Instructions)
		if note == "" {
			h.autoNote = true
			switch uiKind {
			case handoffReview:
				note = a.t("handoff.submitReview")
			case handoffVerify:
				note = a.t("handoff.submitVerify")
			default:
				note = a.t("handoff.submit")
			}
		}

		hasChanges := len(th.Files) > 0
		if kind == core.HandoffKindReview {
			hasChanges = strings.Contains(patch, "@@ ")
		}

		busyReason := ""
		if busy {
			busyReason = a.t("handoff.busy")
		}

		prep = desktopHandoffPrep{
			preview: core.HandoffPreview{
				Kind:            kind,
				SourceThreadID:  th.ID,
				SourceProvider:  string(th.Provider),
				SourceTitle:     th.displayTitle(),
				Branch:          th.Branch,
				DefaultGoal:     defaultGoal,
				TargetProvider:  selectedOpt.Provider,
				TargetModel:     selectedOpt.DefaultModel,
				PermissionMode:  selectedOpt.PermissionMode,
				PermissionLabel: selectedOpt.PermissionLabel,
				ReadOnly:        selectedOpt.ReadOnly,
				HasChanges:      hasChanges,
				PartialPatch:    partialPatch,
				PreviewText:     h.prompt(note),
				PreviewSnapshot: h.snapshot,
				Agents:          eligible,
				Busy:            busy,
				BusyReason:      busyReason,
			},
			input:  h,
			note:   note,
			goal:   goal,
			target: targetProv,
		}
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
	return prep.preview, nil
}

func (d *desktopRemoteAdapter) CreateHandoff(ctx context.Context, threadID string, in core.HandoffInput) (core.Thread, error) {
	prep, err := d.prepareDesktopHandoff(ctx, threadID, core.HandoffPreviewInput{
		Kind:            in.Kind,
		TargetProvider:  in.TargetProvider,
		Goal:            in.Goal,
		Instructions:    in.Instructions,
		ExtendedHistory: in.ExtendedHistory,
		IncludeAdded:    in.IncludeAdded,
	})
	if err != nil {
		return core.Thread{}, err
	}
	if prep.preview.Busy {
		return core.Thread{}, core.ErrHandoffBusy
	}
	if len(prep.preview.Agents) == 0 {
		return core.Thread{}, core.ErrHandoffUnavailable
	}
	if prep.target == "" {
		return core.Thread{}, fmt.Errorf("%w: target agent is not available", core.ErrHandoffUnavailable)
	}
	if prep.preview.Kind == core.HandoffKindReview && !prep.preview.HasChanges {
		return core.Thread{}, core.ErrHandoffEmpty
	}
	if prep.preview.Kind != core.HandoffKindContinue && strings.TrimSpace(in.Goal) == "" && strings.TrimSpace(prep.goal) == "" {
		return core.Thread{}, fmt.Errorf("%w: task goal is required", core.ErrHandoffInvalid)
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

		modelID := a.defaultModelIDFor(prep.target)
		effort := a.defaultEffortFor(prep.target)
		displayLabel := a.composerModelLabel(prep.target, modelID, effort, false)
		title := src.displayTitle()
		switch prep.preview.Kind {
		case core.HandoffKindReview:
			title = a.t("handoff.review") + " · " + title
		case core.HandoffKindVerify:
			title = a.t("handoff.verify") + " · " + title
		}

		target := &Thread{
			ID:            a.nextID("th"),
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
			HandoffGoal:   handoffClip(prep.goal, 8000),
		}
		a.Threads = append([]*Thread{target}, a.Threads...)
		if a.ActiveThreadID == "" {
			a.selectThread(target.ID)
		}
		a.markSidebar()
		a.markTabs()
		a.savePreferences()
		a.events().ThreadCreated(target.ID, nil)
		if !target.IsDemo && a.threadHasGitDiffs(target) {
			a.refreshThreadDiffsAsync(target, nil, false)
		}
		a.dispatchQueuedMessage(nil, target, QueuedMessage{
			Text:    prep.note,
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

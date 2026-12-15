package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"mycode/internal/agent"
)

var ErrInvalidWorkspaceMode = errors.New("workspace_mode must be quick, main or worktree")

// ThreadDefaults contains host-specific choices. An embedded host also
// registers new paths in its local repository list.
type ThreadDefaults struct {
	PermissionMode agent.PermissionMode
	BranchSlug     string
	RegisterRepo   func(context.Context, string) (Repo, error)
}

// PrepareThread applies the same workspace, provider, model, permission and
// plugin metadata policy to both hosts. The caller owns ID assignment, storing
// the resulting thread and launching its initial turn.
func (e *Engine) PrepareThread(ctx context.Context, in CreateThreadInput, defaults ThreadDefaults) (*Thread, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = truncate(cmp.Or(strings.Join(strings.Fields(in.Prompt), " "), "新会话"), 44)
	}
	th := &Thread{
		Title:  title,
		Status: "ready", UpdatedAt: time.Now().UTC(),
		SidebarGroup: strings.TrimSpace(in.SidebarGroup), SidebarBadge: strings.TrimSpace(in.SidebarBadge),
		SourcePlugin: strings.TrimSpace(in.SourcePlugin), PersonaEntityID: strings.TrimSpace(in.PersonaEntityID),
		HiddenFromSidebar: in.HiddenFromSidebar,
	}
	e.Agents().ConfigureThread(th, in, defaults.PermissionMode)
	if defaults.RegisterRepo == nil {
		defaults.RegisterRepo = e.RegisterRepo
	}
	e.mu.RLock()
	w, root := e.workspace, strings.TrimSpace(e.prefs.WorktreeRoot)
	e.mu.RUnlock()
	if in.workflowSettings != nil {
		root = strings.TrimSpace(in.workflowSettings.WorktreeRoot)
	}
	plan, err := w.planThread(ctx, th, in, defaults, root)
	if err != nil {
		return nil, err
	}
	if plan != nil {
		if in.workflowSettings != nil {
			plan.RunSetupScript = &in.workflowSettings.RunSetupScript
		}
		th.Branch, th.WorktreePath, _, err = e.CreateWorktree(ctx, *plan)
		if err != nil {
			return nil, fmt.Errorf("create worktree: %w", err)
		}
	}
	return th, nil
}

// HasModelPatch preserves existing model choices during a metadata-only patch.
// An empty standalone model patch deliberately selects the CLI default.
func (in UpdateThreadInput) HasModelPatch() bool {
	return (in.Unread == nil && in.Title == nil && in.Pinned == nil) ||
		strings.TrimSpace(in.ModelID) != "" || strings.TrimSpace(in.ModelLabel) != "" ||
		strings.TrimSpace(in.Effort) != ""
}

package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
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
	mode := cmp.Or(strings.ToLower(strings.TrimSpace(in.WorkspaceMode)), "main")
	switch mode {
	case "quick", "main", "worktree":
	default:
		return nil, ErrInvalidWorkspaceMode
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = truncate(cmp.Or(strings.Join(strings.Fields(in.Prompt), " "), "新会话"), 44)
	}
	modelID := strings.TrimSpace(in.Model)
	if in.ModelID != nil {
		// A present but empty model_id explicitly requests the CLI default.
		modelID = strings.TrimSpace(*in.ModelID)
	}
	provider := NormalizeProvider(in.Provider)
	reg := e.Registry()
	permission := defaults.PermissionMode
	if permission == "" {
		permission = reg.DefaultPermissionMode(provider)
	}
	if raw := strings.TrimSpace(in.PermissionMode); raw != "" {
		permission = reg.NormalizePermissionMode(provider, ParsePermissionMode(raw))
	}
	th := &Thread{
		Title: title, Workspace: mode, Provider: string(provider),
		ModelID: modelID, Model: cmp.Or(strings.TrimSpace(in.ModelLabel), modelID),
		Effort: strings.TrimSpace(in.Effort), PermissionMode: permission,
		Status: "ready", UpdatedAt: time.Now().UTC(),
		SidebarGroup: strings.TrimSpace(in.SidebarGroup), SidebarBadge: strings.TrimSpace(in.SidebarBadge),
		SourcePlugin: strings.TrimSpace(in.SourcePlugin), PersonaEntityID: strings.TrimSpace(in.PersonaEntityID),
		HiddenFromSidebar: in.HiddenFromSidebar,
	}
	if mode == "quick" {
		th.Branch, th.BaseBranch = "quick", "main"
		return th, nil
	}

	repo, err := e.threadRepo(ctx, in, defaults)
	if err != nil {
		return nil, err
	}
	th.RepoID, th.RepoName = repo.ID, repo.Name
	th.BaseBranch = cmp.Or(strings.TrimSpace(in.BaseBranch), repo.BaseBranch)
	if repo.NonGit {
		th.Workspace = "main"
	} else if th.BaseBranch == "" {
		th.BaseBranch = "main"
	}
	if th.Workspace == "main" {
		th.WorktreePath, th.Branch = repo.Path, th.BaseBranch
		return th, nil
	}

	slug := cmp.Or(defaults.BranchSlug, shortSlug(title))
	if slug == "" {
		slug = randomHex(3)
	}
	th.Branch, th.WorktreePath, _, err = e.CreateWorktree(ctx, CreateWorktreeRequest{
		RepoID: repo.ID, RepoName: repo.Name, RepoPath: repo.Path,
		WorktreePath: e.ComputeWorktreePath(repo.Path, repo.Name, slug),
		Branch:       "feat/" + slug, BaseBranch: th.BaseBranch, Provider: th.Provider,
	})
	if err != nil {
		return nil, fmt.Errorf("create worktree: %w", err)
	}
	return th, nil
}

func (e *Engine) threadRepo(ctx context.Context, in CreateThreadInput, defaults ThreadDefaults) (Repo, error) {
	if path := strings.TrimSpace(in.RepoPath); path != "" {
		register := defaults.RegisterRepo
		if register == nil {
			register = e.RegisterRepo
		}
		return register(ctx, expandHomeDir(path))
	}
	name := strings.TrimSpace(in.RepoName)
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, repo := range e.repos {
		if name == "" || repo.ID == name || strings.EqualFold(repo.Name, name) || filepath.Base(repo.Path) == name {
			return repo, nil
		}
	}
	return Repo{}, ErrRepoNotFound
}

// HasModelPatch preserves existing model choices during a metadata-only patch.
// An empty standalone model patch deliberately selects the CLI default.
func (in UpdateThreadInput) HasModelPatch() bool {
	return (in.Unread == nil && in.Title == nil && in.Pinned == nil) ||
		strings.TrimSpace(in.ModelID) != "" || strings.TrimSpace(in.ModelLabel) != "" ||
		strings.TrimSpace(in.Effort) != ""
}

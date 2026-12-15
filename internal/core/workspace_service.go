package core

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"mycode/internal/contract/plugin"
	"mycode/internal/git"
	"mycode/internal/storage"
)

// WorkspaceService owns an ordered, copy-on-write repository catalog. A reader
// can keep a value across a UI callback or Git operation without holding the
// engine lock. Only the engine installs a replacement, with its revision check.
type WorkspaceService struct {
	repos []Repo
}

func detachedRepo(r Repo) Repo {
	r.Branches = slices.Clone(r.Branches)
	r.SubRepos = slices.Clone(r.SubRepos)
	return r
}

func (e *Engine) Workspaces() WorkspaceService {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.workspace
}

func (w WorkspaceService) Repos() []Repo {
	return cloneRepos(w.repos)
}

func cloneRepos(repos []Repo) []Repo {
	out := make([]Repo, len(repos))
	for i, r := range repos {
		out[i] = detachedRepo(r)
	}
	return out
}

func (w WorkspaceService) Snapshot() *plugin.WorkspaceSnapshot {
	repos := make([]plugin.RepoSummary, 0, len(w.repos))
	for _, r := range w.repos {
		repos = append(repos, plugin.RepoSummary{ID: r.ID, Name: r.Name, Path: r.Path, BaseBranch: r.BaseBranch, NonGit: r.NonGit})
	}
	return &plugin.WorkspaceSnapshot{Repos: repos}
}

// Matches compares the order as well: the first repo is the default project.
func (w WorkspaceService) Matches(repos []Repo) bool {
	return slices.EqualFunc(w.repos, repos, func(r, s Repo) bool {
		return r.ID == s.ID && r.Name == s.Name && filepath.Clean(r.Path) == filepath.Clean(s.Path) &&
			r.BaseBranch == s.BaseBranch && r.NonGit == s.NonGit && r.RemoteHost == s.RemoteHost &&
			r.RemoteSlug == s.RemoteSlug && r.AvatarPath == s.AvatarPath && slices.Equal(r.Branches, s.Branches) && slices.Equal(r.SubRepos, s.SubRepos)
	})
}

func (w WorkspaceService) Resolve(name string) (Repo, error) {
	name = strings.TrimSpace(name)
	// An exact ID takes precedence over a different project's display name.
	if name != "" {
		for _, r := range w.repos {
			if r.ID == name {
				return detachedRepo(r), nil
			}
		}
	}
	for _, r := range w.repos {
		if name == "" || strings.EqualFold(r.Name, name) || filepath.Base(r.Path) == name {
			return detachedRepo(r), nil
		}
	}
	return Repo{}, ErrRepoNotFound
}

func (w WorkspaceService) withRepo(info git.RepoInfo, idHint string) (WorkspaceService, Repo, bool) {
	idx := slices.IndexFunc(w.repos, func(r Repo) bool { return filepath.Clean(r.Path) == filepath.Clean(info.Root) })
	r := Repo{ID: strings.TrimSpace(idHint), Path: info.Root}
	if idx >= 0 {
		r = w.repos[idx]
	} else if r.ID == "" || slices.ContainsFunc(w.repos, func(old Repo) bool { return old.ID == r.ID }) {
		r.ID = "repo-" + randomHex(4)
	}
	r.Name, r.BaseBranch, r.NonGit = info.Name, info.BaseBranch, !info.IsGit
	r.Branches = slices.Clone(info.Branches)
	r.SubRepos = subRepoRelPaths(info)
	r.RemoteHost, r.RemoteSlug = info.RemoteHost, info.RemoteSlug
	next := WorkspaceService{repos: slices.Clone(w.repos)}
	if idx < 0 {
		next.repos = append(next.repos, r)
	} else {
		next.repos[idx] = r
	}
	return next, detachedRepo(r), idx < 0
}

func (w WorkspaceService) withoutRepo(id string) (WorkspaceService, bool) {
	i := slices.IndexFunc(w.repos, func(r Repo) bool { return r.ID == id })
	if i < 0 {
		return w, false
	}
	return WorkspaceService{repos: slices.Delete(slices.Clone(w.repos), i, i+1)}, true
}

// Publish catalog changes only after the primary transaction succeeds. A
// pending compatibility mirror does not invalidate a durable revision.
func (e *Engine) installWorkspaceLocked(next WorkspaceService) error {
	prev := e.workspace
	e.workspace = next
	if err := e.persistLocked(); !storage.Committed(err) {
		e.workspace = prev
		return fmt.Errorf("persist repository: %w", err)
	}
	return nil
}

func (e *Engine) WorkspaceSnapshot() *plugin.WorkspaceSnapshot { return e.Workspaces().Snapshot() }
func (e *Engine) Repos() []Repo                                { return e.Workspaces().Repos() }

// SyncRepos imports the desktop-owned catalog without writing the profile.
func (e *Engine) SyncRepos(repos []Repo) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.workspace.Matches(repos) {
		e.workspace = WorkspaceService{repos: cloneRepos(repos)}
	}
}

func (e *Engine) RemoveRepo(repoID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	next, ok := e.workspace.withoutRepo(repoID)
	return ok && e.installWorkspaceLocked(next) == nil
}

func (e *Engine) UpsertRepo(info git.RepoInfo, idHint string) (Repo, bool) {
	r, added, _ := e.upsertRepo(info, idHint)
	return r, added
}

func (e *Engine) upsertRepo(info git.RepoInfo, idHint string) (Repo, bool, error) {
	e.mu.Lock()
	next, r, added := e.workspace.withRepo(info, idHint)
	err := e.installWorkspaceLocked(next)
	e.mu.Unlock()
	if err != nil {
		return Repo{}, false, err
	}
	if added {
		e.Events().Publish("repo.added", detachedRepo(r))
	}
	return r, added, nil
}

func (e *Engine) RegisterRepo(ctx context.Context, dir string) (Repo, error) {
	info, err := git.InspectWorkspace(ctx, dir)
	if err != nil {
		return Repo{}, err
	}
	r, _, err := e.upsertRepo(info, "")
	return r, err
}

// DefaultBranch selects a checkout for new project sessions. A plain folder
// has no Git branch, even if the host has a global Git default.
func (r Repo) DefaultBranch(fallback string) string {
	if r.NonGit {
		return ""
	}
	if r.BaseBranch != "" {
		return r.BaseBranch
	}
	if len(r.Branches) > 0 && r.Branches[0] != "" {
		return r.Branches[0]
	}
	return cmp.Or(fallback, "main")
}

// planThread selects placement from a snapshot. A host registration callback
// may re-enter the engine. Git runs only after this method returns a plan.
func (w WorkspaceService) planThread(ctx context.Context, th *Thread, in CreateThreadInput, defaults ThreadDefaults, root string) (*CreateWorktreeRequest, error) {
	mode := cmp.Or(strings.ToLower(strings.TrimSpace(in.WorkspaceMode)), "main")
	switch mode {
	case "quick":
		th.Workspace, th.Branch, th.BaseBranch = mode, "quick", "main"
		return nil, nil
	case "main", "worktree":
	default:
		return nil, ErrInvalidWorkspaceMode
	}
	var repo Repo
	var err error
	if dir := strings.TrimSpace(in.RepoPath); dir != "" {
		repo, err = defaults.RegisterRepo(ctx, expandHomeDir(dir))
	} else {
		repo, err = w.Resolve(in.RepoName)
	}
	if err != nil {
		return nil, err
	}
	if in.WorkflowNode && (mode != "worktree" || repo.ID != in.RepoName || repo.NonGit) {
		return nil, ErrRepoNotFound
	}
	th.Workspace, th.RepoID, th.RepoName = mode, repo.ID, repo.Name
	th.BaseBranch = cmp.Or(strings.TrimSpace(in.BaseBranch), repo.DefaultBranch(""))
	if repo.NonGit {
		th.Workspace = "main"
	}
	if th.Workspace == "main" {
		th.WorktreePath, th.Branch = repo.Path, th.BaseBranch
		return nil, nil
	}
	slug := cmp.Or(defaults.BranchSlug, shortSlug(th.Title))
	if in.WorkflowNode {
		slug = "workflow-" + randomHex(6)
	}
	if slug == "" {
		slug = randomHex(3)
	}
	return &CreateWorktreeRequest{
		RepoID: repo.ID, RepoName: repo.Name, RepoPath: repo.Path,
		WorktreePath: worktreePath(root, repo.Path, repo.Name, slug),
		Branch:       "feat/" + slug, BaseBranch: th.BaseBranch, Provider: th.Provider,
	}, nil
}

func subRepoRelPaths(info git.RepoInfo) []string {
	if len(info.SubRepos) == 0 {
		return nil
	}
	rels := make([]string, 0, len(info.SubRepos))
	for _, sub := range info.SubRepos {
		if rel := strings.TrimSpace(sub.RelPath); rel != "" {
			rels = append(rels, rel)
		}
	}
	return rels
}

func worktreePath(root, repoPath, repoName, slug string) string {
	if root == "" {
		return filepath.Join(repoPath, ".worktrees", slug)
	}
	expanded := expandHomeDir(root)
	repoDir := filepath.Base(repoPath)
	if repoDir == "" || repoDir == "." || repoDir == "/" {
		repoDir = shortSlug(repoName)
		if repoDir == "" {
			repoDir = "repo"
		}
	}
	return filepath.Join(expanded, repoDir, slug)
}

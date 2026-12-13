package mycodeui

import (
	"context"
	"slices"

	"mycode/internal/contract/plugin"
	"mycode/internal/core"
)

// engineIfInit returns the embedded core.Engine without lazily constructing one.
func (a *App) engineIfInit() *core.Engine {
	if a == nil {
		return nil
	}
	a.engineMu.Lock()
	eng := a.Engine
	a.engineMu.Unlock()
	return eng
}

// ensureEngine returns Desktop MyCode's embedded core.Engine, creating it lazily
// for zero-value &App{} test fixtures and keeping runtime pointers synchronized.
func (a *App) ensureEngine() *core.Engine {
	if a == nil {
		return nil
	}
	a.engineMu.Lock()
	eng := a.Engine
	if eng == nil {
		eng, _ = core.NewEngine(core.Options{
			PrefsPath:            a.PrefsPath,
			HostName:             a.WorkspaceName,
			Version:              a.AppVersion,
			HookPort:             a.HookPort,
			Runner:               a.Runner,
			Registry:             a.Registry,
			PluginManager:        a.Plugins,
			DisableAutoLoad:      true,
			DisableHookServer:    true,
			DisablePersist:       true,
			DisableRegistryWatch: true,
		})
		a.Engine = eng
	}
	a.engineMu.Unlock()
	if eng == nil {
		return nil
	}
	a.syncEngineRuntime(eng)
	return eng
}

func (a *App) syncEngineRuntime(eng *core.Engine) {
	if eng == nil {
		return
	}
	if a.Registry != nil && eng.Registry() != a.Registry {
		eng.SetRegistry(a.Registry)
	}
	if eng.Plugins() != a.Plugins {
		eng.SetPluginManager(a.Plugins)
	}
	eng.SetRunner(a.Runner)
	if eng.HookServer() != a.HookServer {
		eng.SetHookServer(a.HookServer)
	}
	eng.SetWorktreeConfig(a.WorktreeRoot, a.RunSetupScript)
}

func toCoreRepo(r Repo) core.Repo {
	return core.Repo{
		ID:         r.ID,
		Name:       r.Name,
		Path:       r.Path,
		BaseBranch: r.BaseBranch,
		Branches:   slices.Clone(r.Branches),
		NonGit:     r.NonGit,
		SubRepos:   slices.Clone(r.SubRepos),
		RemoteHost: r.RemoteHost,
		RemoteSlug: r.RemoteSlug,
		AvatarPath: r.AvatarPath,
	}
}

// syncEngineRepos mirrors Desktop's non-demo repository entries into the
// embedded core.Engine so PluginHost WorkspaceSnapshot and Engine queries share
// a single repository view.
func (a *App) syncEngineRepos() {
	eng := a.ensureEngine()
	if eng == nil {
		return
	}
	repos := make([]core.Repo, 0, len(a.Repos))
	for _, r := range a.Repos {
		if r.IsDemo {
			continue
		}
		repos = append(repos, toCoreRepo(r))
	}
	eng.SyncRepos(repos)
}

// WorkspaceSnapshot returns a sanitized read-only snapshot of registered repos
// for PluginHost reverse workspace callbacks via the embedded core.Engine.
func (a *App) WorkspaceSnapshot(ctx context.Context) (*plugin.WorkspaceSnapshot, error) {
	if a.Win != nil {
		if err := a.runOnUISync(ctx, false, a.syncEngineRepos); err != nil {
			return nil, err
		}
		return a.ensureEngine().WorkspaceSnapshot(), nil
	}
	a.syncEngineRepos()
	return a.ensureEngine().WorkspaceSnapshot(), nil
}

func (a *App) evaluatePluginHook(ctx context.Context, req plugin.HookRequest) (*plugin.HookDecision, error) {
	if a == nil || a.Plugins == nil {
		return &plugin.HookDecision{Allow: true}, nil
	}
	return a.ensureEngine().EvaluatePluginHook(ctx, req)
}

func (a *App) firePluginHookAsync(req plugin.HookRequest) {
	if a == nil || a.Plugins == nil {
		return
	}
	a.ensureEngine().FirePluginHookAsync(req)
}

func (a *App) computeWorktreePath(repo Repo, slug string) string {
	return a.ensureEngine().ComputeWorktreePath(repo.Path, repo.Name, slug)
}

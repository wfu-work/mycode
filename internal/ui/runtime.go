package mycodeui

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/git"
	"mycode/internal/i18n"
	"mycode/internal/remote"

	"github.com/egoist/mygo"
)

// EnableLiveRuntime attaches the production local CLI runner (claude, codex,
// agy), probes CLI availability on PATH, strips sample demo fixtures so the
// desktop app never shows mock data, discovers real Git worktrees, and starts
// the loopback Hook server. Headless UI tests omit this call.
func (a *App) EnableLiveRuntime() {
	a.clearDemoData()
	eng := a.ensureEngine()
	eng.WatchRegistry()
	a.StartEngineBusSync()
	if a.runner() == nil {
		a.SetRunner(agent.NewExecRunnerWithRegistry(a.providerRegistry()))
	} else if eng.Runner() == nil && a.Runner != nil {
		a.SetRunner(a.Runner)
	}
	a.RefreshCLIStatus()
	if a.tailscaleDetect == nil {
		a.tailscaleDetect = remote.DetectTailscaleSystem
	}
	if a.hookServer() == nil {
		if hs, err := eng.StartHookServer(a.HookPort, a.handleHookEvent); err == nil {
			a.setHookServer(hs)
		}
	}
	a.liveRuntime = true
	for _, r := range a.Repos {
		if !r.IsDemo {
			a.syncRealRepoAsync(r)
		}
	}
	a.ensureVisibleDiffs()
}

// ensureVisibleDiffs refreshes Git diffs lazily only for threads currently
// shown in a pane tab, and releases materialized editor buffers on non-visible
// threads so background sessions stay at compressed snapshot size (~KB).
func (a *App) ensureVisibleDiffs() {
	if a.closing.Load() {
		return
	}
	visible := make(map[string]bool, len(a.Panes))
	for _, pane := range a.Panes {
		if tab := pane.currentTab(); tab != nil && tab.ThreadID != "" {
			visible[tab.ThreadID] = true
		}
	}
	for _, th := range a.Threads {
		if th == nil || visible[th.ID] {
			continue
		}
		releaseOtherPanelDiffs(th.Files, nil)
	}
	if !a.liveRuntime {
		return
	}
	for id := range visible {
		th := a.threadByID(id)
		if th == nil || th.IsDemo || th.diffsLoaded || th.diffsLoading || !a.threadHasGitDiffs(th) {
			continue
		}
		th.diffsLoading = true
		a.refreshThreadDiffsAsync(th, nil, false)
	}
}

// clearDemoData strips any seeded mock repositories and threads so live
// desktop sessions always reflect real local Git state only.
func (a *App) clearDemoData() {
	var realRepos []Repo
	for _, r := range a.Repos {
		if !r.IsDemo {
			realRepos = append(realRepos, r)
		}
	}
	var realThreads []*Thread
	for _, th := range a.Threads {
		if !th.IsDemo {
			realThreads = append(realThreads, th)
		}
	}
	hadDemo := len(realRepos) != len(a.Repos) || len(realThreads) != len(a.Threads)
	if !hadDemo {
		return
	}
	a.Repos = realRepos
	a.Threads = realThreads
	a.syncEngineRepos()
	a.resetChatPanes()
	a.Sync()
}

// syncRealRepoAsync refreshes local branches, workspace metadata (including
// child Git repositories for multi-repo folders), and PR status on disk
// without blocking the UI frame or auto-importing external Git worktrees.
func (a *App) syncRealRepoAsync(repo Repo) {
	hasLegacyWorktrees := false
	for _, th := range a.Threads {
		if th != nil && th.RepoID == repo.ID && !th.IsDemo && th.isWorktree() {
			hasLegacyWorktrees = true
			break
		}
	}
	go func() {
		info, err := git.InspectWorkspace(context.Background(), repo.Path)
		var wts []git.WorktreeInfo
		if err == nil && info.IsGit && hasLegacyWorktrees {
			wts, _ = git.ListWorktrees(context.Background(), repo.Path)
		}
		subRels := repoSubRepoRels(info)
		a.runOnUI(func() {
			metaChanged := false
			if err == nil {
				for i := range a.Repos {
					if a.Repos[i].ID == repo.ID {
						if a.Repos[i].RemoteHost != info.RemoteHost ||
							a.Repos[i].RemoteSlug != info.RemoteSlug ||
							a.Repos[i].NonGit != !info.IsGit ||
							!slices.Equal(a.Repos[i].SubRepos, subRels) {
							metaChanged = true
						}
						oldSlugName := legacyRemoteRepoDisplayName(info.RemoteSlug)
						curName := strings.TrimSpace(a.Repos[i].Name)
						isLegacyPrefixed := curName == "" ||
							(oldSlugName != "" && strings.EqualFold(curName, oldSlugName)) ||
							(strings.Contains(curName, "/") && strings.EqualFold(curName[strings.LastIndex(curName, "/")+1:], info.Name))
						if isLegacyPrefixed && a.Repos[i].Name != info.Name {
							a.Repos[i].Name = info.Name
							metaChanged = true
						}
						a.Repos[i].BaseBranch = info.BaseBranch
						a.Repos[i].Branches = info.Branches
						a.Repos[i].NonGit = !info.IsGit
						a.Repos[i].SubRepos = subRels
						a.Repos[i].RemoteHost = info.RemoteHost
						a.Repos[i].RemoteSlug = info.RemoteSlug
						if !a.Repos[i].IsDemo {
							upsertInfo := info
							upsertInfo.Name = a.Repos[i].Name
							if strings.TrimSpace(upsertInfo.Root) == "" {
								upsertInfo.Root = a.Repos[i].Path
							}
							a.ensureEngine().UpsertRepo(upsertInfo, a.Repos[i].ID)
						}
						break
					}
				}
				if info.IsGit && info.BaseBranch != "" {
					for _, th := range a.Threads {
						if th != nil && th.RepoID == repo.ID && !th.IsDemo && th.isMainRepo() && th.BaseBranch != info.BaseBranch {
							th.BaseBranch = info.BaseBranch
							bumpSig(th.sessionRev)
							metaChanged = true
						}
					}
				}
			}
			if metaChanged {
				a.markChat()
				a.markSidebar()
				a.SaveSettings()
			}
			healed := false
			for _, wt := range wts {
				// Auto-heal any legacy saved worktree thread whose stored WorktreePath is missing
				// when git reports the real directory on disk.
				for _, th := range a.Threads {
					if th.RepoID == repo.ID && th.Branch == wt.Branch && !th.IsDemo && th.isWorktree() {
						cur := expandHome(th.WorktreePath)
						if st, statErr := os.Stat(cur); statErr != nil || !st.IsDir() || !filepath.IsAbs(cur) {
							th.WorktreePath = wt.Path
							healed = true
						}
					}
				}
			}
			if healed {
				a.SaveSettings()
			}
			if err == nil {
				// The upstream default can differ from the checked-out branch.
				if info.IsGit {
					for _, th := range a.Threads {
						if th != nil && th.RepoID == repo.ID && !th.IsDemo && th.isMainRepo() {
							for _, target := range a.branchTargets(th) {
								a.readCheckout(target)
							}
							break
						}
					}
				}
				a.discoverPRs(repo.ID)
			}
		})
	}()
}

// refreshRepoWorktrees rescans branches, linked Git worktrees, child repos, and
// active diffs for a repository or workspace folder on demand from the sidebar header.
func (a *App) refreshRepoWorktrees(repo Repo) {
	if repo.IsDemo {
		return
	}
	a.syncRealRepoAsync(repo)
	visible := make(map[string]bool, len(a.Panes))
	for _, pane := range a.Panes {
		if tab := pane.currentTab(); tab != nil && tab.ThreadID != "" {
			visible[tab.ThreadID] = true
		}
	}
	for _, th := range a.Threads {
		if th.RepoID == repo.ID && !th.IsDemo && a.threadHasGitDiffs(th) && (visible[th.ID] || th.diffsLoaded) {
			a.refreshThreadDiffsAsync(th, nil, false)
		}
	}
}

func (a *App) hasWorktreePath(p string) bool {
	target := filepath.Clean(expandHome(p))
	for _, th := range a.Threads {
		if filepath.Clean(expandHome(th.WorktreePath)) == target {
			return true
		}
	}
	return false
}

type modelCatalogKey struct {
	provider Provider
	workDir  string
}

type modelCatalog struct {
	status agent.CLIStatus
	models []agent.ModelChoice
	probe  *modelProbe
}

// Desktop and remote pickers share one in-flight request per catalog key.
// Only the UI thread updates catalogs. Closing done publishes the result
// to HTTP waiters without blocking a frame or exposing mutable UI state.
type modelProbe struct {
	done   chan struct{}
	models []agent.ModelChoice
	notify bool
}

// RefreshModelCatalogs starts the provider-wide probes once a window can apply their results.
func (a *App) RefreshModelCatalogs() {
	if a.Win == nil {
		return
	}
	for _, option := range a.providerCatalog() {
		a.refreshModelsAsync(option.Provider, "")
	}
}

func (a *App) refreshWorkspaceModelsAsync(p Provider, workDir string) {
	provider := agent.Provider(p)
	if a.providerRegistry().UsesWorkspaceModels(provider) {
		a.refreshModelsAsync(p, workDir)
		return
	}
	// Retry provider-wide probes (e.g. `agy models`) when the picker opens and
	// no live catalog has loaded yet (such as after a startup network timeout).
	if a.Win == nil {
		return
	}
	status := a.CLIStatus[provider]
	catalog := a.modelCatalogs[modelCatalogKey{p, ""}]
	if catalog == nil || catalog.status != status || len(catalog.models) == 0 {
		a.refreshModelsAsync(p, "")
	}
}

func (a *App) refreshModelsAsync(p Provider, workDir string) {
	a.startModelProbe(p, workDir, true)
}

func (a *App) startModelProbe(p Provider, workDir string, notify bool) *modelProbe {
	provider := agent.Provider(p)
	reg := a.providerRegistry()
	status := a.CLIStatus[provider]
	if !status.Installed || status.InWSL() {
		return nil
	}
	workspaceModels := reg.UsesWorkspaceModels(provider)
	if !workspaceModels {
		workDir = ""
	}
	key := modelCatalogKey{p, workDir}
	if a.modelCatalogs == nil {
		a.modelCatalogs = make(map[modelCatalogKey]*modelCatalog)
	}
	catalog := a.modelCatalogs[key]
	if catalog == nil || catalog.status != status {
		catalog = &modelCatalog{status: status}
		a.modelCatalogs[key] = catalog
	}
	if catalog.probe != nil {
		catalog.probe.notify = catalog.probe.notify || notify
		return catalog.probe
	}
	probe := &modelProbe{done: make(chan struct{}), notify: notify}
	catalog.probe = probe
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		models, err := reg.FetchModels(ctx, status, workDir)
		a.runOnUI(func() {
			defer close(probe.done)
			catalog.probe = nil
			if a.CLIStatus[provider] != status || a.modelCatalogs[key] != catalog || a.providerRegistry() != reg {
				return
			}
			probe.models = catalog.models
			if err != nil || len(models) == 0 {
				return
			}
			changed := !reflect.DeepEqual(catalog.models, models)
			catalog.models = models
			probe.models = models
			// Remote requests already return their result. Only desktop-initiated
			// refreshes send hints, so a phone responding to SSE cannot loop.
			if changed && probe.notify {
				a.events().Publish("models.changed", map[string]string{"provider": string(provider)})
			}
			if workDir == "" {
				a.markSettings()
			}
			if a.ModelPicker.Open && a.ModelPicker.Provider == p && a.ModelPicker.workDir == workDir {
				a.ModelPicker.SubmenuIdx = -1
			}
			a.markOverlays()
		})
	}()
	return probe
}

// RefreshCLIStatus scans PATH for claude, codex, and agy binaries.
// When running live in a desktop window, it re-hydrates PATH off the UI thread
// so clicking "Re-detect" picks up CLIs installed after app launch without
// stalling a frame.
func (a *App) RefreshCLIStatus() {
	reg := a.providerRegistry()
	if a.Win != nil {
		go func() {
			agent.HydrateShellPATH()
			status := reg.DetectLocalCLIs(context.Background())
			auth := make(map[agent.Provider]agent.AuthStatus, len(status))
			for prov, st := range status {
				if st.Installed && !st.InWSL() {
					auth[prov] = reg.ProbeAuth(context.Background(), prov)
				}
			}
			a.runOnUI(func() {
				a.CLIAuth = auth
				a.applyCLIStatus(status)
				a.RefreshModelCatalogs()
			})
		}()
		return
	}
	status := reg.DetectLocalCLIs(context.Background())
	a.applyCLIStatus(status)
}

func (a *App) applyCLIStatus(status map[agent.Provider]agent.CLIStatus) {
	firstSetup := a.ShowOnboarding && a.CLIStatus == nil
	a.CLIStatus = status
	// Clear stale install errors once a CLI is detected (e.g. after manual install + Re-detect).
	for provider, cli := range status {
		if cli.Installed {
			if entry := a.AgentUpdates[Provider(provider)]; entry != nil && entry.Phase == AgentUpdateError && entry.CurrentVersion == "" {
				entry.Phase = AgentUpdateIdle
				entry.ErrorMsg = ""
			}
		}
	}
	a.refreshAgentQuotas(false)
	if firstSetup {
		// Seed the wizard once so later detection preserves the user's choices.
		a.EnabledAgents = make(map[Provider]bool, len(status))
		for provider, cli := range status {
			a.EnabledAgents[Provider(provider)] = cli.Installed
		}
	}
	a.markChat()
	a.markSettings()
	a.markOnboarding()
	a.markOverlays()
}

func (a *App) hookPortLabel() string {
	hs := a.hookServer()
	if hs == nil {
		return ""
	}
	raw := strings.TrimPrefix(hs.BaseURL(), "http://")
	if _, port, err := net.SplitHostPort(raw); err == nil {
		return port
	}
	return a.HookPort
}

// runOnUI refreshes the workspace after a general state mutation.
func (a *App) runOnUI(fn func()) {
	a.postOnUI(func() {
		fn()
		a.Sync()
	})
}

// postOnUI lets streaming callbacks update only the signals they own. A full
// Sync remounts unrelated controls and loses clicks between press and release.
func (a *App) postOnUI(fn func()) {
	if a.Win != nil {
		a.Win.Update(fn)
		return
	}
	a.testMu.Lock()
	defer a.testMu.Unlock()
	if a.uiCtx != nil {
		// Even callbacks that only change Go fields can read MyGo signals.
		// Run the whole callback during a tester frame to avoid racing the graph.
		a.uiCtx.Post(fn)
		return
	}
	// Tests without a mounted view have no frame to drain posted callbacks.
	a.deferSignalSync.Store(true)
	defer a.deferSignalSync.Store(false)
	fn()
}

func (a *App) currentLocaleTag() string {
	if a.LocaleOverride != "" {
		return i18n.Normalize(a.LocaleOverride)
	}
	if a.Win != nil {
		return i18n.Normalize(mygo.App.Locale())
	}
	if a.lastLocale != "" {
		return a.lastLocale
	}
	return "en"
}

func repoSubRepoRels(info git.RepoInfo) []string {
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

func (a *App) threadHasGitDiffs(th *Thread) bool {
	if !th.hasWorkspaceDir() {
		return false
	}
	if r := a.repoByID(th.RepoID); r != nil {
		return !r.NonGit || len(r.SubRepos) > 0
	}
	return true
}

func (a *App) threadCanCommit(th *Thread) bool {
	if !th.hasWorkspaceDir() {
		return false
	}
	if r := a.repoByID(th.RepoID); r != nil && r.NonGit {
		return false
	}
	return true
}

func (a *App) threadMultiSubRepos(th *Thread) (bool, []string) {
	if th == nil {
		return false, nil
	}
	if r := a.repoByID(th.RepoID); r != nil && r.isMultiRepo() {
		return true, slices.Clone(r.SubRepos)
	}
	return false, nil
}

// openCreateProjectModal opens the "Create Project" dialog where the user can
// set a project name and pick a local source folder before creating it.
func (a *App) openCreateProjectModal() {
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false
	if a.sig.projectSortOpen != nil {
		a.sig.projectSortOpen.Set(false)
	}
	a.CreateProject = CreateProjectModalState{Open: true}
	if a.sig.createProjectName != nil {
		a.sig.createProjectName.Set("")
	}
	if a.sig.createProjectOpen != nil {
		a.sig.createProjectOpen.Set(true)
	}
	a.markOverlays()
}

// openEditProjectModal opens the project dialog prefilled with an existing
// repository's name and source folder so the user can rename it or change its
// workspace path.
func (a *App) openEditProjectModal(repo Repo) {
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.closeRepoMenu()
	a.SimplePicker.Open = false
	if a.sig.projectSortOpen != nil {
		a.sig.projectSortOpen.Set(false)
	}
	subInfos := make([]git.RepoInfo, len(repo.SubRepos))
	for i, rel := range repo.SubRepos {
		subInfos[i] = git.RepoInfo{
			Root:  filepath.Join(repo.Path, rel),
			Name:  filepath.Base(rel),
			IsGit: true,
		}
	}
	info := git.RepoInfo{
		Root:       repo.Path,
		Name:       filepath.Base(repo.Path),
		IsGit:      !repo.NonGit,
		BaseBranch: repo.BaseBranch,
		Branches:   slices.Clone(repo.Branches),
		SubRepos:   subInfos,
		RemoteHost: repo.RemoteHost,
		RemoteSlug: repo.RemoteSlug,
	}
	a.CreateProject = CreateProjectModalState{
		Open:       true,
		EditRepoID: repo.ID,
		Name:       repo.Name,
		Folder:     repo.Path,
		Info:       &info,
	}
	if a.sig.createProjectName != nil {
		a.sig.createProjectName.Set(repo.Name)
	}
	if a.sig.createProjectOpen != nil {
		a.sig.createProjectOpen.Set(true)
	}
	a.markOverlays()
}

func (a *App) closeCreateProjectModal() {
	a.CreateProject = CreateProjectModalState{}
	if a.sig.createProjectName != nil {
		a.sig.createProjectName.Set("")
	}
	if a.sig.createProjectOpen != nil {
		a.sig.createProjectOpen.Set(false)
	}
	a.markOverlays()
}

func (a *App) applyCreateProjectFolder(info git.RepoInfo, err error) {
	if err != nil {
		a.CreateProject.ErrorMsg = addLocalRepoErrorToast(a.currentLocaleTag(), err)
		a.markOverlays()
		return
	}
	infoCopy := info
	a.CreateProject.Folder = info.Root
	a.CreateProject.Info = &infoCopy
	a.CreateProject.ErrorMsg = ""
	curName := a.CreateProject.Name
	if a.sig.createProjectName != nil {
		curName = a.sig.createProjectName.Peek()
	}
	if strings.TrimSpace(curName) == "" {
		a.CreateProject.Name = info.Name
		if a.sig.createProjectName != nil {
			a.sig.createProjectName.Set(info.Name)
		}
	}
	a.markOverlays()
}

func (a *App) pickFolderForSDUI(title string, onPicked func(path string)) {
	if onPicked == nil {
		return
	}
	if a.pickFolderFunc != nil {
		dir, err := a.pickFolderFunc()
		if err == nil && strings.TrimSpace(dir) != "" {
			onPicked(dir)
		}
		return
	}
	if a.Win == nil {
		return
	}
	dialogTitle := strings.TrimSpace(title)
	if dialogTitle == "" {
		dialogTitle = a.t("sidebar.addRepoTitle")
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    a.Win,
			Title:     dialogTitle,
			Directory: true,
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		chosen := paths[0]
		a.runOnUI(func() {
			onPicked(chosen)
		})
	}()
}

func (a *App) pickCreateProjectFolder() {
	if a.pickFolderFunc != nil {
		dir, err := a.pickFolderFunc()
		if err != nil {
			a.CreateProject.ErrorMsg = addLocalRepoErrorToast(a.currentLocaleTag(), err)
			a.markOverlays()
			return
		}
		if strings.TrimSpace(dir) == "" {
			return
		}
		info, inspectErr := git.InspectWorkspace(context.Background(), dir)
		a.applyCreateProjectFolder(info, inspectErr)
		return
	}
	if a.Win == nil {
		return
	}
	title := a.t("sidebar.addRepoTitle")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    a.Win,
			Title:     title,
			Directory: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		dir := paths[0]
		info, inspectErr := git.InspectWorkspace(context.Background(), dir)
		a.runOnUI(func() {
			if !a.CreateProject.Open {
				return
			}
			a.applyCreateProjectFolder(info, inspectErr)
		})
	}()
}

func (a *App) confirmCreateProject() {
	if !a.CreateProject.Open || strings.TrimSpace(a.CreateProject.Folder) == "" {
		return
	}
	if a.CreateProject.EditRepoID != "" {
		a.confirmEditProject()
		return
	}
	var info git.RepoInfo
	if a.CreateProject.Info != nil {
		info = *a.CreateProject.Info
	} else {
		inspected, err := git.InspectWorkspace(context.Background(), a.CreateProject.Folder)
		if err != nil {
			a.CreateProject.ErrorMsg = addLocalRepoErrorToast(a.currentLocaleTag(), err)
			a.markOverlays()
			return
		}
		info = inspected
	}
	name := a.CreateProject.Name
	if a.sig.createProjectName != nil {
		name = a.sig.createProjectName.Peek()
	}
	if custom := strings.TrimSpace(name); custom != "" {
		info.Name = custom
	}
	a.closeCreateProjectModal()
	a.handlePickedDirectory(info)
	a.Sync()
}

func (a *App) confirmEditProject() {
	repo := a.repoByID(a.CreateProject.EditRepoID)
	if repo == nil {
		a.closeCreateProjectModal()
		return
	}
	folder := strings.TrimSpace(a.CreateProject.Folder)
	if folder == "" {
		return
	}
	name := a.CreateProject.Name
	if a.sig.createProjectName != nil {
		name = a.sig.createProjectName.Peek()
	}
	trimmedName := strings.TrimSpace(name)

	pathChanged := filepath.Clean(folder) != filepath.Clean(repo.Path)
	if !pathChanged {
		if trimmedName == "" {
			trimmedName = filepath.Base(repo.Path)
			if trimmedName == "" || trimmedName == "." || trimmedName == string(filepath.Separator) {
				trimmedName = repo.Name
			}
		}
		repo.Name = trimmedName
		if !repo.IsDemo {
			a.ensureEngine().UpsertRepo(repoToGitInfo(*repo), repo.ID)
			a.SaveSettings()
		}
		a.closeCreateProjectModal()
		a.markSidebar()
		a.markTabs()
		a.markChat()
		a.Sync()
		return
	}

	var info git.RepoInfo
	if a.CreateProject.Info != nil && filepath.Clean(a.CreateProject.Info.Root) == filepath.Clean(folder) {
		info = *a.CreateProject.Info
	} else {
		inspected, err := git.InspectWorkspace(context.Background(), folder)
		if err != nil {
			a.CreateProject.ErrorMsg = addLocalRepoErrorToast(a.currentLocaleTag(), err)
			a.markOverlays()
			return
		}
		info = inspected
	}
	for _, existing := range a.Repos {
		if existing.ID != repo.ID && filepath.Clean(existing.Path) == filepath.Clean(info.Root) {
			a.CreateProject.ErrorMsg = a.t("editProject.duplicateFolder")
			a.markOverlays()
			return
		}
	}
	if trimmedName != "" {
		repo.Name = trimmedName
	} else {
		repo.Name = info.Name
	}
	repo.Path = info.Root
	repo.BaseBranch = info.BaseBranch
	repo.Branches = info.Branches
	repo.NonGit = !info.IsGit
	repo.SubRepos = repoSubRepoRels(info)
	repo.RemoteHost = info.RemoteHost
	repo.RemoteSlug = info.RemoteSlug
	repo.IsDemo = false
	eng := a.ensureEngine()
	eng.RemoveRepo(repo.ID)
	upsertInfo := info
	upsertInfo.Name = repo.Name
	eng.UpsertRepo(upsertInfo, repo.ID)
	a.SaveSettings()
	updated := *repo
	a.closeCreateProjectModal()
	if a.Win != nil && !updated.NonGit {
		a.syncRealRepoAsync(updated)
	}
	a.markSidebar()
	a.markTabs()
	a.markChat()
	a.Sync()
}

// addLocalRepoDialog opens the native OS folder picker and registers a local
// Git repository, a plain non-Git directory, or prompts to open/import when
// the selected folder contains child Git repositories.
func (a *App) addLocalRepoDialog() {
	if a.Win == nil {
		return
	}
	title := a.t("sidebar.addRepoTitle")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    a.Win,
			Title:     title,
			Directory: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		dir := paths[0]
		info, err := git.InspectWorkspace(context.Background(), dir)
		a.runOnUI(func() {
			if err != nil {
				a.pendingToast = addLocalRepoErrorToast(a.currentLocaleTag(), err)
				return
			}
			a.handlePickedDirectory(info)
		})
	}()
}

// OpenLocalFolder inspects dir and either registers it directly (Git repo or
// plain non-Git folder) or opens the multi-repo folder import modal when dir
// is a non-Git parent directory containing child Git repositories.
func (a *App) OpenLocalFolder(dir string) error {
	info, err := git.InspectWorkspace(context.Background(), dir)
	if err != nil {
		return err
	}
	a.handlePickedDirectory(info)
	a.Sync()
	return nil
}

func (a *App) handlePickedDirectory(info git.RepoInfo) {
	if !info.IsGit && len(info.SubRepos) > 0 {
		a.openFolderImportModal(info)
		return
	}
	repo := a.registerRealRepo(info)
	a.SaveSettings()
	// Only scan existing linked worktrees asynchronously in live desktop windows;
	// headless tests have no window loop and would race with subsequent tests' reactive runtime.
	if a.Win != nil && !repo.NonGit {
		a.syncRealRepoAsync(repo)
	}
	tab := a.openOrReuseBlankTab(a.focusedPane())
	tab.NewRepoIdx = a.repoIndexByID(repo.ID)
	tab.NewSessionMode = NewSessionMainRepo
	tab.NewBranchIdx = 0
	tab.clearWorktreeTarget()
}

func (a *App) openFolderImportModal(info git.RepoInfo) {
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false
	sel := make(map[string]bool, len(info.SubRepos))
	for _, sub := range info.SubRepos {
		sel[sub.Root] = true
	}
	a.FolderImport = FolderImportModalState{
		Open:     true,
		Root:     info.Root,
		Name:     info.Name,
		SubRepos: slices.Clone(info.SubRepos),
		Selected: sel,
	}
	a.markOverlays()
}

func (a *App) folderImportSelectedCount() int {
	n := 0
	for _, sub := range a.FolderImport.SubRepos {
		if a.FolderImport.Selected[sub.Root] {
			n++
		}
	}
	return n
}

func (a *App) toggleFolderImportRepo(root string) {
	if a.FolderImport.Selected == nil {
		a.FolderImport.Selected = map[string]bool{}
	}
	a.FolderImport.Selected[root] = !a.FolderImport.Selected[root]
	a.markOverlays()
}

func (a *App) setAllFolderImportRepos(selected bool) {
	if a.FolderImport.Selected == nil {
		a.FolderImport.Selected = map[string]bool{}
	}
	for _, sub := range a.FolderImport.SubRepos {
		a.FolderImport.Selected[sub.Root] = selected
	}
	a.markOverlays()
}

func (a *App) confirmFolderImportAsWorkspace() {
	if !a.FolderImport.Open {
		return
	}
	info := git.RepoInfo{
		Root:     a.FolderImport.Root,
		Name:     a.FolderImport.Name,
		IsGit:    false,
		SubRepos: slices.Clone(a.FolderImport.SubRepos),
	}
	a.FolderImport.Open = false
	repo := a.registerRealRepo(info)
	a.SaveSettings()
	tab := a.openBlankTab(a.focusedPane())
	tab.NewRepoIdx = a.repoIndexByID(repo.ID)
	tab.NewSessionMode = NewSessionMainRepo
	tab.NewBranchIdx = 0
	tab.clearWorktreeTarget()
	a.Sync()
}

func (a *App) confirmFolderImportSubRepos() {
	if !a.FolderImport.Open {
		return
	}
	var chosen []git.RepoInfo
	for _, sub := range a.FolderImport.SubRepos {
		if a.FolderImport.Selected[sub.Root] {
			chosen = append(chosen, sub)
		}
	}
	if len(chosen) == 0 {
		return
	}
	a.FolderImport.Open = false

	// Register in reverse order so the top of a.Repos preserves sorted discovery order.
	var first Repo
	for i := len(chosen) - 1; i >= 0; i-- {
		r := a.registerRealRepo(chosen[i])
		if a.Win != nil {
			a.syncRealRepoAsync(r)
		}
		if i == 0 {
			first = r
		}
	}
	a.SaveSettings()
	tab := a.openOrReuseBlankTab(a.focusedPane())
	tab.NewRepoIdx = a.repoIndexByID(first.ID)
	tab.NewSessionMode = NewSessionMainRepo
	tab.NewBranchIdx = 0
	tab.clearWorktreeTarget()
	a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.importedRepos", map[string]any{"count": len(chosen)})
	a.Sync()
}

func addLocalRepoErrorToast(locale string, err error) string {
	switch {
	case errors.Is(err, git.ErrGitUnavailable):
		return i18n.Tf(locale, "toast.gitUnavailable", map[string]any{"err": err.Error()})
	case errors.Is(err, git.ErrNotGitRepo):
		return i18n.Tf(locale, "toast.repoInvalid", map[string]any{"err": err.Error()})
	default:
		return i18n.Tf(locale, "toast.gitError", map[string]any{"err": err.Error()})
	}
}

// AddLocalRepo inspects dir (Git repository, multi-repo parent folder, or plain
// non-Git directory) and registers it synchronously as a single project entry.
func (a *App) AddLocalRepo(dir string) (*Repo, error) {
	info, err := git.InspectWorkspace(context.Background(), dir)
	if err != nil {
		return nil, err
	}
	repo := a.registerRealRepo(info)
	a.SaveSettings()
	return &repo, nil
}

func legacyRemoteRepoDisplayName(remoteSlug string) string {
	slug := strings.Trim(strings.TrimSpace(remoteSlug), "/")
	if slug == "" {
		return ""
	}
	parts := strings.Split(slug, "/")
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "/" + parts[len(parts)-1]
	}
	return slug
}

func normalizeSavedRepoName(name, path, remoteSlug string) string {
	trimmed := strings.TrimSpace(name)
	base := ""
	if p := strings.TrimSpace(path); p != "" {
		b := filepath.Base(filepath.Clean(p))
		if b != "" && b != "." && b != string(filepath.Separator) {
			base = b
		}
	}
	if trimmed == "" {
		return base
	}
	if oldSlug := legacyRemoteRepoDisplayName(remoteSlug); oldSlug != "" &&
		(strings.EqualFold(trimmed, oldSlug) || strings.EqualFold(trimmed, strings.Trim(strings.TrimSpace(remoteSlug), "/"))) {
		if base != "" {
			return base
		}
		parts := strings.Split(oldSlug, "/")
		return parts[len(parts)-1]
	}
	if strings.Contains(trimmed, "/") && base != "" &&
		strings.EqualFold(trimmed[strings.LastIndex(trimmed, "/")+1:], base) {
		return base
	}
	return trimmed
}

func (a *App) registerRealRepo(info git.RepoInfo) Repo {
	// If the workspace only had seeded preview repos, replace them cleanly once
	// the user attaches their first real repository or folder.
	allDemo := len(a.Repos) > 0
	for _, r := range a.Repos {
		if !r.IsDemo {
			allDemo = false
			break
		}
	}
	if allDemo {
		a.Repos = nil
		a.Threads = nil
		a.ActiveThreadID = ""
	}

	cleanRoot := filepath.Clean(info.Root)
	existingIdx := -1
	idHint := ""
	for i, existing := range a.Repos {
		if filepath.Clean(existing.Path) == cleanRoot {
			existingIdx = i
			idHint = existing.ID
			break
		}
	}
	if idHint == "" {
		idHint = a.nextID("repo")
	}
	coreRepo, _ := a.ensureEngine().UpsertRepo(info, idHint)
	repo := fromCoreRepo(coreRepo)
	if existingIdx >= 0 {
		repo.ProjectMemory = a.Repos[existingIdx].ProjectMemory
		if repo.AvatarPath == "" {
			repo.AvatarPath = a.Repos[existingIdx].AvatarPath
		}
		a.Repos[existingIdx] = repo
		return a.Repos[existingIdx]
	}

	a.Repos = append([]Repo{repo}, a.Repos...)
	if allDemo {
		// Create replacement blank tabs after a.Repos is populated so newBlankTab
		// picks the right default mode and branch for the newly registered project.
		for _, p := range a.Panes {
			p.Tabs = []*ChatTab{a.newBlankTab()}
			p.ActiveTab = 0
		}
	}
	return repo
}

func (a *App) repoIndexByID(id string) int {
	for i, r := range a.Repos {
		if r.ID == id {
			return i
		}
	}
	return 0
}

func (a *App) repoByID(id string) *Repo {
	for i := range a.Repos {
		if a.Repos[i].ID == id {
			return &a.Repos[i]
		}
	}
	return nil
}

func (a *App) repoBranches(r Repo) []string {
	if len(r.Branches) > 0 {
		return r.Branches
	}
	if r.BaseBranch != "" {
		return []string{r.BaseBranch}
	}
	if a.DefaultBaseBranch != "" {
		return []string{a.DefaultBaseBranch}
	}
	return []string{"main"}
}

func (a *App) permissionModeOption(prov Provider, mode agent.PermissionMode) agent.PermissionOption {
	return a.providerRegistry().PermissionOptionFor(agent.Provider(prov), mode)
}

func (a *App) permissionModeLabel(prov Provider, mode agent.PermissionMode) string {
	opt := a.permissionModeOption(prov, mode)
	return a.permissionLabel(opt)
}

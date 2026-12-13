package mycodeui

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/git"
	"mycode/internal/i18n"
	"mycode/internal/process"
	"mycode/internal/remote"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
)

// EnableLiveRuntime attaches the production local CLI runner (claude, codex,
// agy), probes CLI availability on PATH, strips sample demo fixtures so the
// desktop app never shows mock data, discovers real Git worktrees, and starts
// the loopback Hook server. Headless UI tests omit this call.
func (a *App) EnableLiveRuntime() {
	a.clearDemoData()
	if a.Runner == nil {
		a.Runner = agent.NewExecRunnerWithRegistry(a.providerRegistry())
	}
	a.RefreshCLIStatus()
	if a.tailscaleDetect == nil {
		a.tailscaleDetect = remote.DetectTailscaleSystem
	}
	if a.HookServer == nil {
		if hs, err := agent.StartHookServer(a.HookPort, a.handleHookEvent); err == nil {
			a.HookServer = hs
		}
	}
	for _, r := range a.Repos {
		if !r.IsDemo {
			a.syncRealRepoAsync(r)
		}
	}
	for _, th := range a.Threads {
		if !th.IsDemo && a.threadHasGitDiffs(th) {
			a.refreshThreadDiffsAsync(th, nil, false)
		}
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
	a.resetChatPanes()
	a.Sync()
}

// syncRealRepoAsync refreshes local branches and discovers any existing linked
// Git worktrees (or child Git repositories for multi-repo folders) on disk
// without blocking the UI frame.
func (a *App) syncRealRepoAsync(repo Repo) {
	go func() {
		info, err := git.InspectWorkspace(context.Background(), repo.Path)
		var wts []git.WorktreeInfo
		if err == nil && info.IsGit {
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
						a.Repos[i].Name = info.Name
						a.Repos[i].BaseBranch = info.BaseBranch
						a.Repos[i].Branches = info.Branches
						a.Repos[i].NonGit = !info.IsGit
						a.Repos[i].SubRepos = subRels
						a.Repos[i].RemoteHost = info.RemoteHost
						a.Repos[i].RemoteSlug = info.RemoteSlug
						break
					}
				}
			}
			if metaChanged {
				a.markChat()
				a.markSidebar()
				a.savePreferences()
			}
			added := false
			healed := false
			for _, wt := range wts {
				// Auto-heal any saved thread whose stored WorktreePath is missing or relative
				// (e.g. from an earlier worktree path bug) when git reports the real directory.
				for _, th := range a.Threads {
					if th.RepoID == repo.ID && th.Branch == wt.Branch && !th.IsDemo && th.isWorktree() {
						cur := expandHome(th.WorktreePath)
						if st, statErr := os.Stat(cur); statErr != nil || !st.IsDir() || !filepath.IsAbs(cur) {
							th.WorktreePath = wt.Path
							healed = true
						}
					}
				}
				if a.hasWorktreePath(wt.Path) {
					continue
				}
				models := a.enabledModels()
				defModel := models[0]
				th := &Thread{
					ID:           a.nextID("th"),
					RepoID:       repo.ID,
					Title:        wt.Branch,
					Branch:       wt.Branch,
					BaseBranch:   repo.BaseBranch,
					WorktreePath: wt.Path,
					Provider:     defModel.Provider,
					ModelLabel:   defModel.Label,
					Mode:         a.defaultModeFor(defModel.Provider),
					Status:       StatusReady,
					IsDemo:       false,
				}
				a.Threads = append(a.Threads, th)
				a.refreshThreadDiffsAsync(th, nil, false)
				added = true
			}
			if added || healed {
				a.savePreferences()
			}
			if err == nil {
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
	for _, th := range a.Threads {
		if th.RepoID == repo.ID && !th.IsDemo && a.threadHasGitDiffs(th) {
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
	status  agent.CLIStatus
	models  []agent.ModelChoice
	loading bool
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
	if agent.UsesWorkspaceModels(agent.Provider(p)) {
		a.refreshModelsAsync(p, workDir)
	}
}

func (a *App) refreshModelsAsync(p Provider, workDir string) {
	provider := agent.Provider(p)
	status := a.CLIStatus[provider]
	if !status.Installed || status.InWSL() {
		return
	}
	workspaceModels := agent.UsesWorkspaceModels(provider)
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
	if catalog.loading {
		return
	}
	catalog.loading = true
	go func() {
		ctx := context.Background()
		var models []agent.ModelChoice
		var err error
		switch {
		case workspaceModels:
			models, err = agent.FetchWorkspaceModels(ctx, provider, status.Path, workDir)
		case p == ProviderPi:
			models, err = agent.FetchPiModels(ctx, status.Path)
		case p == ProviderAntigravity:
			models, err = agent.FetchAntigravityModels(ctx)
		case p == ProviderHermes:
			models, err = agent.FetchHermesModels()
		case p == ProviderZCode:
			models, err = agent.FetchZCodeModels()
		}
		a.runOnUI(func() {
			catalog.loading = false
			if err != nil || a.CLIStatus[provider] != status || a.modelCatalogs[key] != catalog {
				return
			}
			if len(models) == 0 {
				models = agent.DefaultModels(provider)
			}
			catalog.models = models
			if workDir == "" {
				a.markSettings()
			}
			if a.ModelPicker.Open && a.ModelPicker.Provider == p && a.ModelPicker.workDir == workDir {
				a.ModelPicker.SubmenuIdx = -1
			}
			a.markOverlays()
		})
	}()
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
					if p, ok := reg.Get(prov); ok {
						if as, err := p.ProbeAuth(context.Background()); err == nil {
							auth[prov] = as
							continue
						}
					}
					auth[prov] = agent.ProbeAuthStatus(prov)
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
	if a.HookServer == nil {
		return ""
	}
	raw := strings.TrimPrefix(a.HookServer.BaseURL(), "http://")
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
	a.savePreferences()
	// Only scan existing linked worktrees asynchronously in live desktop windows;
	// headless tests have no window loop and would race with subsequent tests' reactive runtime.
	if a.Win != nil && !repo.NonGit {
		a.syncRealRepoAsync(repo)
	}
	tab := a.openBlankTab(a.focusedPane())
	tab.NewRepoIdx = a.repoIndexByID(repo.ID)
	if repo.NonGit {
		tab.NewSessionMode = NewSessionMainRepo
		tab.NewBranchIdx = 0
		tab.clearWorktreeTarget()
	} else {
		tab.NewSessionMode = NewSessionWorktree
		tab.NewBranchIdx = a.preferredBranchIndex(repo)
	}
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
	a.savePreferences()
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
	a.savePreferences()
	tab := a.openBlankTab(a.focusedPane())
	tab.NewRepoIdx = a.repoIndexByID(first.ID)
	tab.NewSessionMode = NewSessionWorktree
	tab.NewBranchIdx = a.preferredBranchIndex(first)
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
	a.savePreferences()
	return &repo, nil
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

	subRels := repoSubRepoRels(info)
	for i, existing := range a.Repos {
		if existing.Path == info.Root {
			a.Repos[i].Name = info.Name
			a.Repos[i].BaseBranch = info.BaseBranch
			a.Repos[i].Branches = info.Branches
			a.Repos[i].NonGit = !info.IsGit
			a.Repos[i].SubRepos = subRels
			a.Repos[i].RemoteHost = info.RemoteHost
			a.Repos[i].RemoteSlug = info.RemoteSlug
			a.Repos[i].IsDemo = false
			return a.Repos[i]
		}
	}

	repo := Repo{
		ID:         a.nextID("repo"),
		Name:       info.Name,
		Path:       info.Root,
		BaseBranch: info.BaseBranch,
		Branches:   info.Branches,
		NonGit:     !info.IsGit,
		SubRepos:   subRels,
		RemoteHost: info.RemoteHost,
		RemoteSlug: info.RemoteSlug,
		IsDemo:     false,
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

func (a *App) computeWorktreePath(repo Repo, slug string) string {
	root := strings.TrimSpace(a.WorktreeRoot)
	if root == "" {
		return filepath.Join(repo.Path, ".worktrees", slug)
	}
	expanded := expandHome(root)
	repoDir := filepath.Base(repo.Path)
	if repoDir == "" || repoDir == "." || repoDir == "/" {
		repoDir = slugifyBranch(repo.Name)
	}
	return filepath.Join(expanded, repoDir, slug)
}

func (a *App) permissionModeOption(prov Provider, mode agent.PermissionMode) agent.PermissionOption {
	if p, ok := a.providerRegistry().Get(agent.Provider(prov)); ok {
		norm := p.NormalizePermissionMode(mode)
		for _, opt := range p.PermissionChoices() {
			if opt.ID == norm {
				return opt
			}
		}
	}
	return agent.PermissionOptionFor(agent.Provider(prov), mode)
}

func (a *App) permissionModeLabel(prov Provider, mode agent.PermissionMode) string {
	opt := a.permissionModeOption(prov, mode)
	return a.permissionLabel(opt)
}

// createStandaloneWorktreeAsync creates an isolated Git worktree on disk from
// the sidebar repo "+" button without waiting for an initial chat prompt.
// When openInTUI is true (or the user switches the tab to TUI while git runs),
// the interactive agent terminal is launched only after finalWt exists on disk.
func (a *App) createStandaloneWorktreeAsync(repo Repo, th *Thread, openInTUI bool) {
	wtPath := th.WorktreePath
	branch := th.Branch
	baseBranch := th.BaseBranch
	runSetup := a.RunSetupScript
	go func() {
		finalBranch, finalWt, logs, err := git.CreateWorktree(context.Background(), repo.Path, wtPath, branch, baseBranch, runSetup)
		if err == nil {
			a.firePluginHookAsync(plugin.HookRequest{
				Stage:        plugin.HookOnWorktreeCreate,
				RepoID:       repo.ID,
				RepoName:     repo.Name,
				ThreadID:     th.ID,
				WorktreePath: finalWt,
				Branch:       finalBranch,
				BaseBranch:   baseBranch,
				Provider:     string(th.Provider),
			})
		}
		a.runOnUI(func() {
			th.WorktreeCreating = false
			th.TerminalLogs = append(th.TerminalLogs, logs...)
			if err != nil {
				th.AgentTermErr = err.Error()
				th.TerminalLogs = append(th.TerminalLogs, "✕ "+err.Error())
				a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.gitError", map[string]any{"err": err.Error()})
				return
			}
			th.Branch = finalBranch
			th.WorktreePath = finalWt
			th.Title = th.shortBranch()
			a.savePreferences()
			a.refreshThreadDiffsAsync(th, nil, false)

			wantsTUI := openInTUI
			if !wantsTUI {
				for _, p := range a.Panes {
					for _, tab := range p.Tabs {
						if tab.ThreadID == th.ID && tab.ViewMode == 1 {
							wantsTUI = true
							break
						}
					}
				}
			}
			if wantsTUI && a.threadByID(th.ID) == th {
				a.ensureAgentTUI(th, true)
			}
		})
	}()
}

// startRealWorktreeAndAgent creates an isolated Git worktree in the background
// and immediately launches the selected CLI agent inside it.
func (a *App) startRealWorktreeAndAgent(repo Repo, th *Thread, msg *Message, prompt string) {
	a.startRealWorktreeAndAgentWithImages(repo, th, msg, prompt, nil)
}

func (a *App) startRealWorktreeAndAgentWithImages(repo Repo, th *Thread, msg *Message, prompt string, images []string) {
	a.publishRemoteEvent("thread.created", map[string]string{"thread_id": th.ID})
	runSetup := a.RunSetupScript
	go func() {
		finalBranch, finalWt, logs, err := git.CreateWorktree(
			context.Background(),
			repo.Path,
			th.WorktreePath,
			th.Branch,
			th.BaseBranch,
			runSetup,
		)
		if err == nil {
			a.firePluginHookAsync(plugin.HookRequest{
				Stage:        plugin.HookOnWorktreeCreate,
				RepoID:       repo.ID,
				RepoName:     repo.Name,
				ThreadID:     th.ID,
				WorktreePath: finalWt,
				Branch:       finalBranch,
				BaseBranch:   th.BaseBranch,
				Provider:     string(th.Provider),
			})
		}
		a.runOnUI(func() {
			th.TerminalLogs = append(th.TerminalLogs, logs...)
			if err != nil {
				msg.ThinkingLive = false
				msg.Text = i18n.Tf(a.currentLocaleTag(), "reply.worktreeFailed", map[string]any{"err": err.Error()})
				th.Status = StatusReady
				a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.gitError", map[string]any{"err": err.Error()})
				return
			}
			th.Branch = finalBranch
			th.WorktreePath = finalWt
			a.savePreferences()
			a.launchAgentTurnWithImages(th, msg, prompt, images)
		})
	}()
}

// launchAgentTurn starts a streaming CLI turn for th and updates msg live.
func (a *App) launchAgentTurn(th *Thread, msg *Message, prompt string) {
	a.launchAgentTurnWithImages(th, msg, prompt, nil)
}

// effectiveWorkDir returns the directory on disk where th's agent CLI or
// terminal should execute. Quick chats have no repo/worktree path and default
// to the user's home directory so Finder-launched .app bundles never run in "/".
func (a *App) effectiveWorkDir(th *Thread) string {
	if th != nil && strings.TrimSpace(th.WorktreePath) != "" {
		return expandHome(th.WorktreePath)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	return ""
}

func (a *App) launchAgentTurnWithImages(th *Thread, msg *Message, prompt string, images []string, files ...[]string) {
	useBackground := a.BackgroundRuns && a.background.client != nil && !th.IsDemo && a.PrefsPath != ""
	if a.Runner == nil && !useBackground {
		return
	}
	th.cancelTurn()
	terminalDone := th.closeAgentTUI()
	// A preview or failed launch can also hold a now-stale resume command.
	th.AgentTermCmd = ""
	th.AgentTermErr = ""

	th.Status = StatusRunning
	th.StartedAt = time.Now()
	th.resumeOnQuota = false
	th.pendingGoal = th.goalControlKey(prompt)
	th.Elapsed = "0m 00s"
	msg.ThinkingLive = true
	msg.activityComplete = false
	a.publishRemoteEvent("thread.updated", map[string]string{"thread_id": th.ID})

	var filePaths []string
	for _, list := range files {
		filePaths = append(filePaths, list...)
	}
	wtPath := a.effectiveWorkDir(th)
	hasGitDiffs := a.threadHasGitDiffs(th)
	isMultiRepo, multiSubRepos := a.threadMultiSubRepos(th)
	baseBranch := th.BaseBranch
	isDemo := th.IsDemo
	req := agent.RunRequest{
		MonitorTasks: true,
		Provider:     agent.Provider(th.Provider),
		WorktreePath: wtPath,
		Prompt:       slashCommandPrompt(th, prompt),
		Images:       images,
		Files:        filePaths,
		SessionID:    th.SessionID,
		ForkSession:  th.ForkPending && strings.TrimSpace(th.SessionID) != "",
		Model:        th.ModelID,
		Effort:       th.Effort,
		ServiceTier:  th.ServiceTier,
		Mode:         th.Mode,
		ThreadID:     th.ID,

		ContextWindow:          th.ContextWindowID,
		SessionCacheGeneration: a.background.sessionCacheGeneration + th.cacheGeneration,
	}
	if !req.ForkSession && th.SessionID != "" && (th.Provider == ProviderClaude || th.Provider == ProviderCodex && th.pendingGoal != "") {
		req.SessionGoal = th.goal
	}
	// Decorate only the outgoing request. The visible message, retry text
	// and terminal log must never acquire another copy of the transcript.
	if h := msg.handoff; h != nil {
		req.Prompt = h.prompt(req.Prompt)
		req.HandoffSnapshot = h.snapshot
	}
	if a.HookServer != nil {
		req.HookURL = a.HookServer.ThreadURL(th.ID)
	}

	th.TerminalLogs = append(th.TerminalLogs, fmt.Sprintf("$ %s %q", agent.BinaryName(req.Provider), prompt))

	startedAt := th.StartedAt
	captureBaseline := func(ctx context.Context) turnDiffBaseline {
		baseline := turnDiffBaseline{StartedAt: startedAt}
		if !isDemo && hasGitDiffs && wtPath != "" {
			if acquireDiffWorker(ctx) != nil {
				return baseline
			}
			defer releaseDiffWorker()
			if isMultiRepo {
				if changes, err := git.MultiRepoStatusAndDiffs(ctx, wtPath, multiSubRepos); err == nil {
					baseline.Snap = fileChangesSnapshot(changes)
					baseline.Valid = true
				}
			} else {
				baseline.Head = git.HeadSHA(ctx, wtPath)
				baseline.ReflogCount = git.HeadReflogCount(ctx, wtPath)
				if changes, err := git.StatusAndDiffs(ctx, wtPath, baseBranch); err == nil {
					baseline.Snap = fileChangesSnapshot(changes)
					baseline.Valid = true
				}
			}
		}

		return baseline
	}
	if useBackground {
		a.launchBackgroundRun(th, msg, req, terminalDone, captureBaseline)
		return
	}

	// Snapshot the worktree's pre-turn diff strictly before spawning the agent CLI
	// (in the same goroutine to guarantee happens-before ordering without blocking
	// the UI frame). Wrapping cancellation lets Stop abort even during snapshot capture.
	runner := a.Runner
	turnCtx, cancelTurn := context.WithCancel(context.Background())
	turnDone := make(chan struct{})
	var (
		handleMu    sync.Mutex
		childHandle *agent.RunHandle
		cancelled   bool
		closeOnce   sync.Once
	)
	finishTurn := func() {
		closeOnce.Do(func() { close(turnDone) })
	}
	wrapperHandle := agent.NewInteractiveRunHandle(func() {
		handleMu.Lock()
		cancelled = true
		ch := childHandle
		handleMu.Unlock()
		cancelTurn()
		if ch != nil {
			ch.Cancel()
		}
	}, turnDone, func(approvalID string, decision agent.ApprovalDecision) bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		if ch != nil {
			return ch.ResolveApproval(approvalID, decision)
		}
		return false
	}).WithTaskStop(func(id string) bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		return ch.StopTask(id)
	}).WithUserInputResolver(func(questionID string, answer string) bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		if ch != nil {
			return ch.ResolveUserInput(questionID, answer)
		}
		return false
	}).WithSteer(func(steerPrompt string, steerImages []string) bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		if ch != nil {
			return ch.Steer(steerPrompt, steerImages)
		}
		return false
	}).WithSteerCheck(func() bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		return ch != nil && ch.CanSteer()
	})
	th.RunHandle = wrapperHandle
	th.runningMessage = msg

	go func() {
		// The TUI may still be writing its transcript while the PTY shuts down.
		if terminalDone != nil {
			select {
			case <-terminalDone:
			case <-turnCtx.Done():
				finishTurn()
				return
			}
		}
		baseline := captureBaseline(turnCtx)

		handleMu.Lock()
		aborted := cancelled || turnCtx.Err() != nil
		handleMu.Unlock()
		if aborted {
			finishTurn()
			return
		}

		// Stage: pre_prompt (can block or mutate prompt before launching the agent CLI).
		if dec, hErr := a.evaluatePluginHook(turnCtx, plugin.HookRequest{
			Stage:        plugin.HookPrePrompt,
			RepoID:       th.RepoID,
			ThreadID:     req.ThreadID,
			SessionID:    req.SessionID,
			WorktreePath: req.WorktreePath,
			Branch:       th.Branch,
			BaseBranch:   baseBranch,
			Provider:     string(req.Provider),
			Prompt:       req.Prompt,
		}); hErr == nil && dec != nil {
			if !dec.Allow {
				reason := strings.TrimSpace(dec.BlockReason)
				if reason == "" {
					reason = "blocked by workspace plugin hook"
				}
				a.postOnUI(func() {
					if th.RunHandle != wrapperHandle {
						return
					}
					th.finishGoalTurn()
					th.RunHandle = nil
					th.runningMessage = nil
					msg.outcome = agent.TurnFailed
					msg.lastError = reason
					msg.finishStream()
					msg.Text = reason
					th.Status = StatusReady
					a.pendingToast = reason
					a.syncThreadTurn(th)
				})
				finishTurn()
				return
			}
			if strings.TrimSpace(dec.MutatedPrompt) != "" {
				req.Prompt = dec.MutatedPrompt
			}
		}

		handle, err := runner.Start(turnCtx, req, func(ev agent.Event) {
			a.postOnUI(func() {
				targetMsg := th.runningMessage
				if targetMsg == nil {
					targetMsg = msg
				}
				// A cancelled process can still deliver frames after a new turn starts.
				if th.RunHandle == wrapperHandle {
					a.applyAgentEventWithBaseline(th, targetMsg, ev, baseline)
				} else if ev.Kind == agent.EventDone && th.RunHandle == nil &&
					th.StartedAt == startedAt && a.threadByID(th.ID) == th {
					a.refreshThreadDiffsWithBaselineAsync(th, targetMsg, baseline, false)
				}
			})
			// Queue the final update before signaling completion so a caller can
			// drain it with the next frame after RunHandle.Done().
			if ev.Kind == agent.EventDone {
				finishTurn()
			}
		})
		if err != nil {
			a.postOnUI(func() {
				if th.RunHandle != wrapperHandle {
					return
				}
				th.finishGoalTurn()
				th.RunHandle = nil
				th.runningMessage = nil
				msg.outcome = agent.TurnFailed
				msg.lastError = err.Error()
				msg.finishStream()
				msg.Text = i18n.Tf(a.currentLocaleTag(), "reply.agentFailed", map[string]any{"err": msg.lastError})
				th.Status = StatusReady
				a.markThreadUnreadAuto(th, true, true)
				th.TerminalLogs = append(th.TerminalLogs, "✕ "+msg.lastError)
				a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": msg.lastError})
				if a.NotifyComplete {
					a.notifyThreadFailed(th, msg, msg.lastError)
				}
				a.syncThreadTurn(th)
			})
			finishTurn()
			return
		}

		handleMu.Lock()
		childHandle = handle
		abortedAfterStart := cancelled
		handleMu.Unlock()
		if abortedAfterStart && handle != nil {
			handle.Cancel()
		}
	}()
}

type turnDiffBaseline struct {
	Head        string
	ReflogCount int
	StartedAt   time.Time
	Snap        map[string]string
	Valid       bool
}

func (a *App) applyAgentEvent(th *Thread, msg *Message, ev agent.Event, beforeDiffSnap map[string]string, hasDiffBaseline bool) {
	a.applyAgentEventWithBaseline(th, msg, ev, turnDiffBaseline{
		Snap:  beforeDiffSnap,
		Valid: hasDiffBaseline,
	})
}

func (a *App) applyAgentEventWithBaseline(th *Thread, msg *Message, ev agent.Event, baseline turnDiffBaseline) {
	// A follow-up moves runningMessage, but live task events still belong
	// to the original reply. Route before syncing that reply's signals.
	if th != nil && (ev.Kind == agent.EventToolUpdate || ev.Kind == agent.EventToolEnd) {
		for _, task := range th.tasks {
			if matchesTask(ev.ToolID, task) {
				if owner, _ := th.taskTool(task, ev.ToolID); owner != nil {
					msg = owner
				}
				break
			}
		}
	}
	if ev.Kind == agent.EventGoal {
		a.applyGoalReport(th, msg, ev)
		return
	}
	// Claude repeats the session ID on each chunk. A pending fork still
	// needs the acknowledgement even when the ID happens to be unchanged.
	if ev.Kind == agent.EventSession && ev.SessionID == th.SessionID && !th.ForkPending {
		return
	}
	defer func() {
		if th != nil {
			switch ev.Kind {
			case agent.EventText, agent.EventThinking, agent.EventToolUpdate:
				a.publishRemoteDelta(th.ID)
			case agent.EventDone:
				a.publishRemoteEvent("thread.finished", map[string]string{"thread_id": th.ID})
			case agent.EventQuestions:
				a.publishRemoteEvent("question.updated", map[string]string{"thread_id": th.ID})
			case agent.EventApproval:
				a.publishRemoteEvent("approval.requested", map[string]string{"thread_id": th.ID})
			case agent.EventToolStart, agent.EventToolEnd, agent.EventToolDiscard, agent.EventPlan, agent.EventStatus, agent.EventError:
				a.publishRemoteEvent("thread.updated", map[string]string{"thread_id": th.ID})
			}
		}
		a.syncAgentEvent(th, msg, ev.Kind)
	}()
	wasMonitoring := th.monitoringTasks()
	if !th.StartedAt.IsZero() {
		d := time.Since(th.StartedAt).Round(time.Second)
		th.Elapsed = fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
	}

	if msg.retry != nil {
		switch ev.Kind {
		case agent.EventText, agent.EventThinking, agent.EventToolStart, agent.EventTurnCompleted:
			// Pi may stream a partial response before auto_retry_end reports failure.
			if msg.retryNeedsResult {
				break
			}
			a.settleRetry(msg, a.t("chat.retryRecovered"), false)
			if a.canSyncSignals() {
				bumpSig(msg.activityRev)
			}
		case agent.EventError:
			a.settleRetry(msg, ev.Err, true)
		}
	}
	switch ev.Kind {
	case agent.EventSession:
		// Keep a failed fork pending for the next attempt.
		if ev.SessionID != "" {
			th.ForkPending = false
			msg.handoff = nil
		}
		a.setThreadSession(th, ev.SessionID)

	case agent.EventSessionConfig:
		if ev.SessionConfig != nil && ev.SessionID == th.SessionID {
			a.applySessionConfig(th, msg, ev.SessionConfig)
		}

	case agent.EventThinking:
		if ev.BlockID != "" {
			a.applyThinkingBlock(th, msg, ev)
			return
		}
		if strings.TrimSpace(ev.Text) == "" {
			return
		}
		if msg.Reasoning == nil {
			msg.Reasoning = &ReasoningBlock{
				ID:       a.nextID("rs"),
				Duration: "1s",
				Open:     false,
			}
		}
		// Coalesce streaming thinking chunks cleanly while preserving distinct
		// reasoning phases interleaved between tool calls in chronological order.
		if msg.Tools == nil {
			msg.Tools = &ToolCallGroup{
				ID:   a.nextID("tg"),
				Open: true,
			}
		}
		if n := len(msg.Tools.Items); n > 0 && msg.Tools.Items[n-1].Kind == "reasoning" && msg.Tools.Items[n-1].textOffset == len(msg.Text) {
			last := msg.Tools.Items[n-1]
			// Always concatenate contiguous streaming thinking chunks verbatim;
			// separate reasoning phases after tool calls create a new item below.
			last.Detail += ev.Text
			if len(msg.Reasoning.Steps) > 0 {
				msg.Reasoning.Steps[len(msg.Reasoning.Steps)-1] = last.Detail
			} else {
				msg.Reasoning.Steps = append(msg.Reasoning.Steps, last.Detail)
			}
		} else {
			msg.appendActivity(&ToolCallItem{
				ID:     a.nextID("rs"),
				Kind:   "reasoning",
				Label:  "Reasoning",
				Detail: ev.Text,
				Open:   false,
			})
			msg.Reasoning.Steps = append(msg.Reasoning.Steps, ev.Text)
		}
		if !th.StartedAt.IsZero() {
			sec := max(1, int(time.Since(th.StartedAt).Seconds()))
			msg.Reasoning.Duration = fmt.Sprintf("%ds", sec)
		}

	case agent.EventText:
		if ev.BlockID != "" {
			msg.applyTextBlock(ev)
			return
		}
		var items []*ToolCallItem
		if msg.Tools != nil {
			items = msg.Tools.Items
		}
		msg.Text = msg.textStream.Append(msg.Text, ev, len(items), func(i int) (string, *int) {
			return items[i].Kind, &items[i].textOffset
		})

	case agent.EventToolStart, agent.EventToolUpdate, agent.EventToolEnd:
		var target *ToolCallItem
		if msg.Tools != nil {
			for i := len(msg.Tools.Items) - 1; i >= 0; i-- {
				it := msg.Tools.Items[i]
				if (ev.ToolID != "" && it.ID == ev.ToolID) ||
					(ev.ToolID == "" && ev.Kind != agent.EventToolStart && it.Running) {
					target = it
					break
				}
			}
		}
		if target == nil {
			if ev.Kind == agent.EventToolUpdate && ev.ToolKind != "subagent" {
				return
			}
			// Some providers emit a file change only when it completes.
			if msg.Tools == nil {
				msg.Tools = &ToolCallGroup{ID: a.nextID("tg"), Open: true}
			}
			target = &ToolCallItem{
				ID:       ev.ToolID,
				ParentID: ev.ToolParentID,
				Kind:     ev.ToolKind,
				Label:    i18n.T(a.currentLocaleTag(), "chat.toolCall"),
				Meta:     "running",
				Running:  true,
				blockID:  ev.BlockID,
			}
			if target.ID == "" {
				target.ID = a.nextID("tc")
			}
			if target.Kind == "" {
				target.Kind = "file"
			}
			msg.appendActivity(target)
		}
		if ev.ToolKind != "" {
			target.Kind = ev.ToolKind
		}
		if ev.ToolAction != "" {
			target.Action = ev.ToolAction
		}
		if ev.ToolTarget != "" {
			target.Target = ev.ToolTarget
		}
		if ev.ToolSummary != "" {
			target.Summary = ev.ToolSummary
		}
		if ev.ToolCommand != "" {
			target.command = ev.ToolCommand
		}
		if ev.ToolLabel != "" {
			target.Label = ev.ToolLabel
		}
		if ev.ToolHookName != "" {
			target.HookName = ev.ToolHookName
		}
		if ev.ToolParentID != "" {
			target.ParentID = ev.ToolParentID
		}
		if ev.ToolDetail != "" || ev.ToolImages != nil {
			target.Detail = ev.ToolDetail
			target.fullOutput = ev.ToolFullOutput
		}
		if ev.ToolImages != nil {
			target.Images = ev.ToolImages
		}
		if target.Kind == "subagent" && ev.ToolDetail != "" {
			if ev.Kind == agent.EventToolUpdate {
				target.workerText = ev.ToolDetail
			}
			if ev.Kind == agent.EventToolEnd && target.workerText != "" && !strings.Contains(ev.ToolDetail, target.workerText) {
				target.Detail = agent.WorkerPreview(target.workerText + "\n\n" + ev.ToolDetail)
			}
		}
		if ev.Kind == agent.EventToolUpdate && ev.ToolMeta != "" && target.Running {
			target.Meta = ev.ToolMeta
		}
		if ev.Kind == agent.EventToolEnd {
			target.Running = false
			target.Failed = ev.ToolError || (ev.ToolExitCode != nil && *ev.ToolExitCode != 0)
			target.Meta = ev.ToolMeta
			if target.Meta == "" {
				target.Meta = "done"
			}
			if ev.ToolExitCode != nil {
				code := *ev.ToolExitCode
				target.ExitCode = &code
			}
			a.firePluginHookAsync(plugin.HookRequest{
				Stage:        plugin.HookPostToolUse,
				RepoID:       th.RepoID,
				ThreadID:     th.ID,
				SessionID:    th.SessionID,
				WorktreePath: th.WorktreePath,
				Branch:       th.Branch,
				Provider:     string(th.Provider),
				ToolName:     target.Label,
				ToolCommand:  target.command,
				ToolOutput:   ev.ToolDetail,
			})
			if !target.Failed && target.Meta != "denied" && target.Meta != "stopped" {
				if pr := extractCreatedPR(target.command, ev.ToolDetail); pr != nil {
					// A reply can create several PRs. Keep its most recent creation.
					msg.CreatedPR = pr
					if a.canSyncSignals() {
						bumpSig(th.sessionRev)
					}
					a.watchCI(th, msg, pr, "", "")
				} else if r := a.repoByID(th.RepoID); r != nil {
					if branch, oid := pushedBranch(target.command, ev.ToolDetail, r.RemoteSlug); branch != "" {
						a.watchCI(th, msg, nil, branch, oid)
					}
				}
			}
		}
		updateToolGroupLabel(msg.Tools)

	case agent.EventToolDiscard:
		if msg.Tools != nil {
			msg.Tools.Items = slices.DeleteFunc(msg.Tools.Items, func(item *ToolCallItem) bool { return item.ID == ev.ToolID })
			updateToolGroupLabel(msg.Tools)
		}

	case agent.EventPlan:
		if len(ev.PlanSteps) > 0 {
			steps := make([]PlanStep, len(ev.PlanSteps))
			for i, s := range ev.PlanSteps {
				steps[i] = PlanStep{Title: s.Title, Status: s.Status}
			}
			if len(msg.PlanSteps) == 0 {
				msg.PlanOpen = true
			}
			msg.PlanSteps = steps
		}

	case agent.EventQuestions:
		if len(ev.Questions) > 0 {
			card := newQuestionCardState(ev.Questions, true)
			card.QuestionID = ev.QuestionID
			card.toolID = ev.ToolID
			card.offset = len(msg.Text)
			if msg.Tools != nil {
				card.toolIndex = len(msg.Tools.Items)
			}
			if ev.AsyncQuestionID != "" {
				card.ID = "async-" + ev.AsyncQuestionID
				card.ReplyAsMessage = true
				if ev.Text != "" && strings.HasSuffix(msg.Text, ev.Text) {
					card.SourceText = ev.Text
					card.SourceEnd = len(msg.Text)
				}
				msg.LiveQuestions = append(msg.LiveQuestions, card)
			} else if ev.QuestionRequest != nil {
				card.ID = a.nextID("q")
				card.Responder = ev.QuestionRequest
				card.backgroundPending = th.background != nil
				msg.LiveQuestions = append(msg.LiveQuestions, card)
			} else {
				msg.Questions = card
				card.backgroundPending = th.background != nil && ev.QuestionID != ""
			}
			if card.ReplyAsMessage || card.blocking(msg) {
				a.notifyThreadQuestion(th, msg, card)
			}
			a.markThreadUnreadAuto(th, true, false)
		} else {
			for _, card := range msg.LiveQuestions {
				if card.Responder != nil && !card.Responder.Pending() && !card.Submitted {
					a.applyQuestionDecision(th, card, nil, true)
				}
			}
		}
		// Set the state before syncAgentEvent publishes the sidebar signal.
		th.refreshRequestStatus()

	case agent.EventUsage:
		if ev.Usage != nil {
			ctxUsed := ev.Usage.ContextUsed
			ctxWin := ev.Usage.ContextWindow
			if ctxWin == 0 && th.Provider == ProviderCodeBuddy && th.ContextOptions != nil {
				ctxWin = th.ContextWindow
			}
			if msg.Usage != nil {
				if ctxUsed == 0 {
					ctxUsed = msg.Usage.ContextUsed
				}
				if ctxWin == 0 {
					ctxWin = msg.Usage.ContextWindow
				}
			}
			msg.Usage = &MessageUsage{
				InputTokens:    ev.Usage.InputTokens,
				OutputTokens:   ev.Usage.OutputTokens,
				CachedTokens:   ev.Usage.CachedTokens,
				ThinkingTokens: ev.Usage.ThinkingTokens,
				TotalTokens:    ev.Usage.TotalTokens,
				ContextUsed:    ctxUsed,
				ContextWindow:  ctxWin,
				CostUSD:        ev.Usage.CostUSD,
			}
			if ctxUsed > 0 {
				th.ContextUsed = ctxUsed
			}
			if ctxWin > 0 {
				th.ContextWindow = ctxWin
			}
		}

	case agent.EventCommands:
		// A reported empty list differs from a session that has not reported yet.
		th.AvailableCommands = append([]agent.SlashCommand{}, ev.Commands...)
		if th.supportsGoal() {
			th.goalFallback = ""
		} else {
			a.discardGoalControls(th, true)
		}

	case agent.EventSessionInfo:
		if title := ev.TitleForSession(th.SessionID); title != "" && title != th.Title {
			th.Title = title
			if !th.IsDemo {
				a.savePreferences()
			}
			if th.CustomTitle == "" {
				// Session bindings update the labels without replacing a pressed tab.
				if a.CommandPalette.Open {
					a.markOverlays()
				}
				a.publishRemoteEvent("thread.updated", map[string]string{"thread_id": th.ID})
			}
		}

	case agent.EventSuggestions:
		if len(ev.Suggestions) > 0 {
			msg.Suggestions = append([]string(nil), ev.Suggestions...)
		}

	case agent.EventGoalFallback:
		th.goalFallback = ev.Text
		msg.outcome = agent.TurnFailed
		msg.lastError = a.t("goal.tuiOnly")
		msg.Text = msg.lastError
		msg.syncSignals()
	case agent.EventStatus:
		if ev.StatusKey != "" {
			// An explicit Codex action can echo the transition already recorded
			// from the goal notification. Keep the objective-bearing entry.
			if strings.HasPrefix(ev.StatusKey, "goal.") && msg.Tools != nil && len(msg.Tools.Items) > 0 {
				last := msg.Tools.Items[len(msg.Tools.Items)-1]
				if last.Kind == "status" && last.Label == a.t(ev.StatusKey) {
					return
				}
			}
			a.updateStatus(msg, ev)
			return
		}
		a.appendAgentStatus(msg, ev.Text)

	case agent.EventApproval:
		th.Status = StatusWaiting
		var params []ApprovalParam
		for _, p := range ev.ApprovalParams {
			params = append(params, ApprovalParam{Key: p.Key, Value: p.Value})
		}
		msg.Approvals = append(msg.Approvals, &ApprovalCard{
			ID:             a.nextID("ap"),
			HookApprovalID: ev.ApprovalID,
			ToolID:         ev.ToolID,
			Risk:           ev.ApprovalRisk,
			Headline:       ev.ApprovalHeadline,
			Note:           ev.ApprovalNote,
			Params:         params,
			Options:        ev.ApprovalOptions,
			State:          ApprovalPending,
		})
		a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.hookWaiting", map[string]any{"title": th.displayTitle()})
		if a.NotifyApproval {
			a.notifyThreadApproval(th, ev.ApprovalID, ev.ApprovalHeadline, ev.ApprovalNote, params)
		}
		a.markThreadUnreadAuto(th, true, false)

	case agent.EventLog:
		if ev.Text != "" {
			th.TerminalLogs = append(th.TerminalLogs, ev.Text)
			if len(th.TerminalLogs) > 300 {
				th.TerminalLogs = th.TerminalLogs[len(th.TerminalLogs)-300:]
			}
		}

	case agent.EventError:
		if ev.Outcome == agent.TurnInterrupted {
			if msg.outcome == "" {
				msg.outcome = agent.TurnInterrupted
			}
		} else {
			msg.outcome = agent.TurnFailed
		}
		if ev.Err != "" {
			msg.lastError = ev.Err
			if msg.Text != "" {
				msg.Text += "\n\n"
			}
			msg.Text += i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": ev.Err})
			th.TerminalLogs = append(th.TerminalLogs, "✕ "+ev.Err)
			a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": ev.Err})
		}

	case agent.EventBackgroundTasks:
		th.updateTasks(msg, ev.Tasks)
		a.publishRemoteEvent("thread.updated", map[string]string{"thread_id": th.ID})
	case agent.EventTurnCompleted:
		msg.completeActivity()
		a.invalidateLocalImageChecks()

	case agent.EventDone:
		th.tasks = nil
		a.invalidateLocalImageChecks()
		if msg.outcome == "" {
			msg.outcome = ev.Outcome
		}
		if msg.outcome != agent.TurnFailed {
			msg.handoff = nil
		}
		msg.finishStream()
		if len(msg.PlanSteps) > 0 {
			allDone := true
			for _, st := range msg.PlanSteps {
				if st.Status != "done" && st.Status != "skipped" {
					allDone = false
					break
				}
			}
			if allDone {
				msg.PlanOpen = false
			}
		}
		if !th.StartedAt.IsZero() && msg.WorkDuration == "" {
			sec := max(1, int(time.Since(th.StartedAt).Seconds()))
			if sec >= 60 {
				msg.WorkDuration = fmt.Sprintf("%dm %ds", sec/60, sec%60)
			} else {
				msg.WorkDuration = fmt.Sprintf("%ds", sec)
			}
		}
		th.finishGoalTurn()
		th.RunHandle = nil
		th.runningMessage = nil
		th.Status = StatusReady
		if th.pendingApproval() != nil {
			th.Status = StatusWaiting
		}
		locale := a.currentLocaleTag()
		var interruptedReason string
		switch msg.outcome {
		case agent.TurnFailed:
			th.TerminalLogs = append(th.TerminalLogs, "✕ "+i18n.T(locale, "reply.turnFailed"))
		case agent.TurnCancelled, agent.TurnInterrupted:
			key := "reply.turnCancelled"
			if msg.outcome == agent.TurnInterrupted {
				key = "reply.turnInterrupted"
			}
			switch ev.Text {
			case "max_tokens":
				key = "reply.turnTokenLimit"
			case "max_turn_requests":
				key = "reply.turnRequestLimit"
			case "refusal":
				key = "reply.turnRefused"
			}
			status := i18n.T(locale, key)
			interruptedReason = status
			th.TerminalLogs = append(th.TerminalLogs, "■ "+status)
			a.appendAgentStatus(msg, status)
		default:
			th.TerminalLogs = append(th.TerminalLogs, "✓ "+i18n.Tf(locale, "toast.agentFinished", map[string]any{
				"model": th.ModelLabel, "title": th.displayTitle(),
			}))
		}
		// A queued follow-up keeps the session running until its final turn settles.
		// Explicitly cancelled turns should not trigger a new unread indicator.
		if msg.outcome != agent.TurnCancelled &&
			(len(th.Queue) == 0 || msg.outcome != "" || th.pendingApproval() != nil) {
			a.markThreadUnreadAuto(th, false, false)
		}
		if !th.IsDemo {
			a.savePreferences()
			if a.threadHasGitDiffs(th) {
				a.refreshThreadDiffsWithBaselineAsync(th, msg, baseline, false)
			}
		}
		a.firePluginHookAsync(plugin.HookRequest{
			Stage:        plugin.HookOnTurnCompleted,
			RepoID:       th.RepoID,
			ThreadID:     th.ID,
			SessionID:    th.SessionID,
			WorktreePath: th.WorktreePath,
			Branch:       th.Branch,
			Provider:     string(th.Provider),
			Outcome:      string(msg.outcome),
		})
		if len(th.Queue) > 0 && msg.outcome == "" && th.pendingApproval() == nil {
			next := th.Queue[0]
			th.Queue = th.Queue[1:]
			a.dispatchQueuedMessage(nil, th, next)
			return
		}
		// Tool updates and Markdown choices only become interactive after streaming.
		// The transcript resolver also filters out echoes of live questions.
		var question *QuestionCardState
		if msg.outcome == "" {
			_, question = pendingTextQuestion(msg, th)
			if question != nil {
				a.notifyThreadQuestion(th, msg, question)
			}
		}
		if a.NotifyComplete && (question == nil || !a.NotifyApproval) {
			switch msg.outcome {
			case "":
				a.notifyThreadCompleted(th, msg)
			case agent.TurnFailed:
				a.notifyThreadFailed(th, msg, msg.lastError)
			case agent.TurnInterrupted:
				a.notifyThreadInterrupted(th, msg, interruptedReason)
			}
		}
	}
	// Claude may announce tasks before turn completion, Codex after it.
	// Drain exactly one queued prompt when both signals have arrived.
	if !wasMonitoring && th.monitoringTasks() && len(th.Queue) > 0 && msg.outcome == "" {
		if a.continueWithTasks(nil, th, th.Queue[0]) {
			th.Queue = th.Queue[1:]
			a.publishQueue(th)
		}
	}
}

func (a *App) appendAgentStatus(msg *Message, text string) {
	if text = strings.TrimSpace(text); text == "" {
		return
	}
	a.addStatusItem(msg, text, "")
}

func (m *Message) completeActivity() {
	// The provider can finish before its process exits. Preserve any group
	// the user reopens between those two events.
	if m.activityComplete {
		return
	}
	m.activityComplete = true
	if m.Reasoning != nil {
		m.Reasoning.Open = false
	}
	if m.Tools != nil {
		m.Tools.Open = false
		for _, item := range m.Tools.Items {
			item.groupOpen = nil
			if item.Kind == "reasoning" {
				item.Open = false
			}
		}
	}
}

func (m *Message) finishStream() {
	m.finishOutput()
	m.clearAgentRequests()
}

func (m *Message) clearAgentRequests() {
	for _, card := range m.LiveQuestions {
		// Only a successful reply may keep its optional questions actionable.
		if m.outcome != "" && card.ReplyAsMessage && !card.Submitted {
			card.Skipped = true
			clear(card.Answers)
		}
		card.Responder = nil
		card.backgroundPending = false
	}
	if m.Questions != nil {
		m.Questions.backgroundPending = false
	}
	for _, ap := range m.Approvals {
		if ap.State == ApprovalPending {
			ap.State = ApprovalCancelled
		}
	}
}

func (m *Message) finishOutput() {
	m.textBlocks = nil
	m.ThinkingLive = false
	m.completeActivity()
	m.WorkOpen = false
	m.WorkLiveCollapsed = false
	if m.Tools == nil {
		return
	}
	for _, it := range m.Tools.Items {
		if it.Running {
			it.Running = false
			it.Meta = "stopped"
		}
	}
	updateToolGroupLabel(m.Tools)
}

func updateToolGroupLabel(g *ToolCallGroup) {
	if g == nil {
		return
	}
	running := 0
	for _, it := range g.Items {
		if it.Running {
			running++
		}
	}
	n := len(g.Items)
	if running > 0 {
		if n == 1 {
			g.Label = "Using 1 tool"
		} else {
			g.Label = fmt.Sprintf("Using %d tools", n)
		}
		return
	}
	if n == 1 {
		g.Label = "Used 1 tool"
	} else {
		g.Label = fmt.Sprintf("Used %d tools", n)
	}
}

var (
	// shortcut: matches direct gh invocations, including a standard shell wrapper, until a provider reports PR creation explicitly.
	prCreateCommandRe = regexp.MustCompile(`^(?:(?:/[^\s'"]*/)?(?:sh|bash|zsh)[\t ]+-(?:l)?c[\t ]+['"])?(?:/[^\s'"]*/)?gh[\t ]+pr[\t ]+create(?:[\t ]|['"]?$)`)
	prPreviewFlagRe   = regexp.MustCompile(`[\t ]--(?:dry-run|help)(?:[\t =]|['"]?$)`)
	prTitleFlagRe     = regexp.MustCompile(`--title(?:=|\s+)(?:"([^"]+)"|'([^']+)')`)
)

func extractCreatedPR(command, output string) *PRBadge {
	command = strings.TrimSpace(command)
	if !prCreateCommandRe.MatchString(command) || prPreviewFlagRe.MatchString(command) {
		return nil
	}

	// Command output can quote source code or mention an unrelated PR. Only
	// accept the standalone URL returned by the creation command.
	var badge *PRBadge
	for line := range strings.SplitSeq(output, "\n") {
		raw := strings.TrimSpace(line)
		if slug, number, ok := git.ParseGitHubPR(raw); ok {
			if badge != nil && badge.URL != raw {
				return nil
			}
			_, repo, _ := strings.Cut(slug, "/")
			badge = &PRBadge{Repo: repo, Number: number, URL: raw}
		}
	}
	if badge != nil {
		if tm := prTitleFlagRe.FindStringSubmatch(command); tm != nil {
			badge.Title = strings.TrimSpace(tm[1] + tm[2])
		}
	}
	return badge
}

func (th *Thread) cancelTurn() {
	if th.RunHandle == nil {
		return
	}
	th.sessionRelease = th.RunHandle.Done()
	th.RunHandle.Cancel()
	th.tasks = nil
	th.finishGoalTurn()
	th.RunHandle = nil
	if msg := th.runningMessage; msg != nil {
		msg.outcome = agent.TurnCancelled
		msg.finishStream()
		th.runningMessage = nil
	}
	th.Status = StatusReady
}

func (a *App) stopThreadRun(th *Thread, m *Message) {
	if th.background != nil {
		th.RunHandle.Cancel()
		return
	}
	if th.runningMessage != nil {
		m = th.runningMessage
	}
	th.cancelTurn()
	if m != nil {
		m.outcome = agent.TurnCancelled
		m.finishStream()
		a.appendAgentStatus(m, a.t("reply.agentStopped"))
	}
	th.Status = StatusReady
	th.TerminalLogs = append(th.TerminalLogs, "■ "+a.t("reply.agentStopped"))
	if !th.IsDemo {
		a.savePreferences()
	}
}

// refreshThreadDiffsAsync re-reads Git status & diffs for a real worktree and
// updates the right-hand Changes inspector (never attaching an inline card).
func (a *App) refreshThreadDiffsAsync(th *Thread, attachToMsg *Message, notify bool) {
	a.refreshThreadDiffsWithBaselineAsync(th, attachToMsg, turnDiffBaseline{}, notify)
}

// openToolFileInRightPanelAsync resolves a clicked tool-row file off the UI
// thread in priority order:
//  1. Live uncommitted diff via git.StatusAndDiffs -> select in th.Files.
//  2. Committed branch diff via git.FileDiffAgainstBase -> display in PreviewFile.
//  3. Unchanged local file on disk -> read-only syntax-highlighted PreviewFile.
//
// Using previewRequestSeq prevents an older slow git call from overwriting a
// newer file click when the user clicks multiple rows rapidly.
func (a *App) openToolFileInRightPanelAsync(th *Thread, ref toolFileRef) {
	if th == nil || th.IsDemo || !a.threadHasGitDiffs(th) {
		return
	}
	wtPath := th.WorktreePath
	baseBranch := th.BaseBranch
	isMultiRepo, multiSubRepos := a.threadMultiSubRepos(th)
	relPath := ref.RelPath
	a.invalidatePreviewRequest()
	reqSeq := a.previewRequestSeq

	a.diffRefreshWG.Add(1)
	go func() {
		defer a.diffRefreshWG.Done()
		ctx := context.Background()
		if acquireDiffWorker(ctx) != nil {
			return
		}
		defer releaseDiffWorker()

		var (
			changes   []git.FileChange
			statusErr error
		)
		if isMultiRepo {
			changes, statusErr = git.MultiRepoStatusAndDiffs(ctx, wtPath, multiSubRepos)
		} else {
			changes, statusErr = git.StatusAndDiffs(ctx, wtPath, baseBranch)
		}
		var files []*DiffFile
		matchedIdx := -1
		if statusErr == nil {
			files = buildDiffFiles(changes)
			matchedIdx = findDiffFileIndex(files, relPath)
		}

		var fallbackPreview *DiffFile
		if matchedIdx < 0 {
			var branchCh *git.FileChange
			var branchErr error
			if isMultiRepo {
				branchCh, branchErr = git.MultiRepoFileDiffAgainstBase(ctx, wtPath, multiSubRepos, relPath)
			} else {
				branchCh, branchErr = git.FileDiffAgainstBase(ctx, wtPath, baseBranch, relPath)
			}
			if branchErr == nil && branchCh != nil {
				fallbackPreview = newDiffFile(branchCh.Name, branchCh.Path, branchCh.ChangeKind, branchCh.OldContent, branchCh.NewContent)
			} else if absPath := resolveToolFilePath(wtPath, &ref); absPath != "" {
				fallbackPreview = readLocalPreviewFile(absPath, relPath)
			}
		}

		a.runOnUI(func() {
			if statusErr == nil {
				th.Files = files
			}
			if a.ActiveThreadID != th.ID || reqSeq != a.previewRequestSeq {
				a.markDiff()
				return
			}
			if matchedIdx >= 0 {
				a.clearPreviewFile()
				a.ActiveFileIdx = matchedIdx
			} else if fallbackPreview != nil {
				a.setPreviewFile(th.ID, fallbackPreview)
			}
			a.markDiff()
			a.markChat()
		})
	}()
}

// Share a single budget across desktop refreshes, remote requests and
// turn baselines. Only workers may wait for a slot.
var diffWorkers = make(chan struct{}, 4)

func acquireDiffWorker(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case diffWorkers <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseDiffWorker() { <-diffWorkers }

func buildDiffFiles(changes []git.FileChange) []*DiffFile {
	files := make([]*DiffFile, 0, len(changes))
	for _, ch := range changes {
		files = append(files, newDiffFile(ch.Name, ch.Path, ch.ChangeKind, ch.OldContent, ch.NewContent))
	}
	return files
}

// refreshThreadDiffsWithBaselineAsync refreshes th.Files and attaches a
// self-contained changed-files card to attachToMsg whenever files were actually
// modified or locally committed during the turn — ignoring upstream syncs
// (`git pull`, `git merge --ff-only`, `git checkout`, `git reset`, `git rebase`)
// that move HEAD without local file edits.
func (a *App) refreshThreadDiffsWithBaselineAsync(th *Thread, attachToMsg *Message, baseline turnDiffBaseline, notify bool) {
	if th == nil || th.IsDemo || !a.threadHasGitDiffs(th) {
		return
	}
	wtPath := th.WorktreePath
	baseBranch := th.BaseBranch
	isMultiRepo, multiSubRepos := a.threadMultiSubRepos(th)
	a.diffRefreshWG.Add(1)
	go func() {
		defer a.diffRefreshWG.Done()
		ctx := context.Background()
		if acquireDiffWorker(ctx) != nil {
			return
		}
		defer releaseDiffWorker()
		var (
			changes []git.FileChange
			err     error
		)
		if isMultiRepo {
			changes, err = git.MultiRepoStatusAndDiffs(ctx, wtPath, multiSubRepos)
		} else {
			changes, err = git.StatusAndDiffs(ctx, wtPath, baseBranch)
		}
		if err != nil {
			a.postOnUI(func() {
				if notify {
					a.toast(i18n.Tf(a.currentLocaleTag(), "toast.gitError", map[string]any{"err": err.Error()}))
				}
				if a.onDiffRefreshDone != nil {
					a.onDiffRefreshDone()
				}
			})
			return
		}

		var turnChanges []git.FileChange
		if attachToMsg != nil && baseline.Valid {
			if isMultiRepo {
				turnChanges = filterChangedFromBaseline(baseline.Snap, changes)
			} else {
				turnChanges = computeTurnChanges(ctx, wtPath, baseline, changes)
			}
		}

		files := buildDiffFiles(changes)
		snapshot := snapshotChanges(turnChanges, files)
		a.postOnUI(func() {
			th.Files = files
			a.overlaps.nextIdle = time.Time{}
			if snapshot != nil && attachToMsg.InlineDiff == nil {
				attachToMsg.InlineDiff = snapshot
				a.savePreferences()
			}
			if a.canSyncSignals() {
				bumpSig(th.filesRev)
				if th == a.activeThread() && a.shouldShowDiffPanel() {
					a.markDiff()
				}
			}
			if a.onDiffRefreshDone != nil {
				a.onDiffRefreshDone()
			}
			a.publishRemoteEvent("diff.updated", map[string]string{"thread_id": th.ID})
		})
	}()
}

type commitSpan struct {
	from string
	to   string
}

// computeTurnChanges derives the exact file changes produced by a turn.
//
// When HEAD moved during the turn, we inspect HEAD's reflog transitions instead
// of blindly diffing beforeHead..HEAD: fast-forward merges, pulls, checkouts,
// resets, and rebases advance HEAD without local authoring and must not
// attribute upstream commits to the turn's Changed Files card.
func computeTurnChanges(ctx context.Context, wtPath string, base turnDiffBaseline, afterChanges []git.FileChange) []git.FileChange {
	afterHead := git.HeadSHA(ctx, wtPath)
	if afterHead == base.Head {
		return filterChangedFromBaseline(base.Snap, afterChanges)
	}

	afterReflogCount := git.HeadReflogCount(ctx, wtPath)
	if afterReflogCount > base.ReflogCount {
		entries := git.HeadReflogRecent(ctx, wtPath, afterReflogCount-base.ReflogCount)
		if len(entries) > 0 && entries[len(entries)-1].SHA == afterHead {
			spans := extractLocalCommitSpans(base.Head, entries)
			if len(spans) == 0 {
				// HEAD only moved via upstream sync / branch switch / reset / rebase.
				// Still surface any uncommitted edits authored after the sync.
				return filterChangedFromBaseline(base.Snap, afterChanges)
			}
			return diffLocalCommitSpans(ctx, wtPath, spans, afterHead, base.Snap, afterChanges)
		}
	}

	// Fallback when reflogs are disabled (core.logAllRefUpdates=false): avoid
	// attributing pre-existing upstream commits whose committer timestamp
	// predates the turn.
	if afterCT, ok := git.CommitTimestamp(ctx, wtPath, afterHead); ok && !base.StartedAt.IsZero() && afterCT < base.StartedAt.Unix()-1 {
		return filterChangedFromBaseline(base.Snap, afterChanges)
	}
	ref := base.Head
	if ref == "" {
		ref = git.EmptyTreeSHA
	}
	committed, err := git.DiffSinceRef(ctx, wtPath, ref)
	if err != nil {
		return filterChangedFromBaseline(base.Snap, afterChanges)
	}
	return filterUnchangedPreexistingDirty(committed, base.Snap, afterChanges)
}

func extractLocalCommitSpans(beforeHead string, entries []git.ReflogEntry) []commitSpan {
	var spans []commitSpan
	prevSHA := beforeHead
	for _, e := range entries {
		if git.IsLocalCommitReflog(e.Subject) {
			from := prevSHA
			if from == "" {
				from = git.EmptyTreeSHA
			}
			if len(spans) > 0 && spans[len(spans)-1].to == prevSHA {
				spans[len(spans)-1].to = e.SHA
			} else {
				spans = append(spans, commitSpan{from: from, to: e.SHA})
			}
		}
		prevSHA = e.SHA
	}
	return spans
}

func diffLocalCommitSpans(ctx context.Context, wtPath string, spans []commitSpan, afterHead string, beforeSnap map[string]string, afterChanges []git.FileChange) []git.FileChange {
	// Common case: one contiguous local-commit span ending at HEAD (covers
	// single/multi commit, amend, pull-then-commit, and commit+uncommitted edit).
	if len(spans) == 1 && spans[0].to == afterHead {
		committed, err := git.DiffSinceRef(ctx, wtPath, spans[0].from)
		if err != nil {
			return filterChangedFromBaseline(beforeSnap, afterChanges)
		}
		return filterUnchangedPreexistingDirty(committed, beforeSnap, afterChanges)
	}

	// Mixed sequence (e.g. local commit followed by upstream merge/checkout):
	// diff each local span independently so intervening upstream commits stay excluded.
	byPath := make(map[string]git.FileChange)
	var order []string
	upsert := func(list []git.FileChange) {
		for _, ch := range list {
			if _, exists := byPath[ch.Path]; !exists {
				order = append(order, ch.Path)
			}
			byPath[ch.Path] = ch
		}
	}

	endedAtHead := false
	for i, sp := range spans {
		if i == len(spans)-1 && sp.to == afterHead {
			endedAtHead = true
			if committed, err := git.DiffSinceRef(ctx, wtPath, sp.from); err == nil {
				upsert(filterUnchangedPreexistingDirty(committed, beforeSnap, afterChanges))
			}
			continue
		}
		if committed, err := git.DiffBetweenRefs(ctx, wtPath, sp.from, sp.to); err == nil {
			upsert(committed)
		}
	}
	if !endedAtHead {
		upsert(filterChangedFromBaseline(beforeSnap, afterChanges))
	}

	out := make([]git.FileChange, 0, len(order))
	for _, p := range order {
		out = append(out, byPath[p])
	}
	return out
}

func filterChangedFromBaseline(beforeSnap map[string]string, afterChanges []git.FileChange) []git.FileChange {
	changedSet := make(map[string]struct{})
	for _, p := range diffChangedPaths(beforeSnap, afterChanges) {
		changedSet[p] = struct{}{}
	}
	var out []git.FileChange
	for _, ch := range afterChanges {
		if _, ok := changedSet[ch.Path]; ok {
			out = append(out, ch)
		}
	}
	return out
}

// filterUnchangedPreexistingDirty excludes files that were already dirty before
// the turn AND remain uncommitted with the exact same content signature after
// the turn (so unrelated pre-existing edits aren't swept into a committed turn).
func filterUnchangedPreexistingDirty(committed []git.FileChange, beforeSnap map[string]string, afterChanges []git.FileChange) []git.FileChange {
	if len(beforeSnap) == 0 || len(afterChanges) == 0 {
		return committed
	}
	stillUnchanged := make(map[string]struct{})
	for _, ch := range afterChanges {
		if prevSig, existed := beforeSnap[ch.Path]; existed && fileChangeSignature(ch) == prevSig {
			stillUnchanged[ch.Path] = struct{}{}
		}
	}
	if len(stillUnchanged) == 0 {
		return committed
	}
	out := make([]git.FileChange, 0, len(committed))
	for _, ch := range committed {
		if _, skip := stillUnchanged[ch.Path]; !skip {
			out = append(out, ch)
		}
	}
	return out
}

func fileChangeSignature(ch git.FileChange) string {
	h := sha256.New()
	_, _ = h.Write([]byte(ch.ChangeKind))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(ch.OldContent))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(ch.NewContent))
	return hex.EncodeToString(h.Sum(nil))
}

func fileChangesSnapshot(changes []git.FileChange) map[string]string {
	snap := make(map[string]string, len(changes))
	for _, ch := range changes {
		snap[ch.Path] = fileChangeSignature(ch)
	}
	return snap
}

func diffChangedPaths(before map[string]string, after []git.FileChange) []string {
	var changed []string
	for _, ch := range after {
		sig := fileChangeSignature(ch)
		if prev, ok := before[ch.Path]; !ok || prev != sig {
			changed = append(changed, ch.Path)
		}
	}
	return changed
}

func (a *App) commitAndPushThread(th *Thread, message string, push bool) {
	if th == nil || !a.threadCanCommit(th) {
		return
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = th.Title
	}
	if th.IsDemo {
		if push {
			a.toast(a.tf("toast.committed", map[string]any{"branch": th.Branch}))
		} else {
			a.toast(a.tf("toast.committedLocal", map[string]any{"branch": th.Branch}))
		}
		return
	}
	wt := th.WorktreePath
	branch := th.Branch
	repoID := th.RepoID
	threadID := th.ID
	provider := string(th.Provider)
	reply := th.latestReply()
	go func() {
		if dec, hErr := a.evaluatePluginHook(context.Background(), plugin.HookRequest{
			Stage:        plugin.HookPreCommit,
			RepoID:       repoID,
			ThreadID:     threadID,
			WorktreePath: wt,
			Branch:       branch,
			Provider:     provider,
			Meta:         map[string]any{"commit_message": msg, "push": push},
		}); hErr == nil && dec != nil && !dec.Allow {
			reason := strings.TrimSpace(dec.BlockReason)
			if reason == "" {
				reason = "commit blocked by plugin hook"
			}
			a.runOnUI(func() {
				th.TerminalLogs = append(th.TerminalLogs, "✕ "+reason)
				a.pendingToast = reason
			})
			return
		}
		summary, pushed, err := git.CommitWithPushStatus(context.Background(), wt, branch, msg, push)
		a.runOnUI(func() {
			if err != nil {
				th.TerminalLogs = append(th.TerminalLogs, "✕ "+err.Error())
				a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.gitError", map[string]any{"err": err.Error()})
				return
			}
			th.TerminalLogs = append(th.TerminalLogs, "✓ "+summary)
			a.pendingToast = summary
			if pushed {
				a.watchCI(th, reply, nil, branch, "")
			}
			a.refreshThreadDiffsAsync(th, nil, false)
		})
	}()
}

func (a *App) openThreadInIDE(th *Thread) {
	if th == nil || th.IsDemo || !th.hasWorkspaceDir() {
		return
	}
	if err := git.OpenInEditor(a.ExternalEditor, th.WorktreePath); err != nil {
		a.toast(a.tf("toast.editorError", map[string]any{"err": err.Error()}))
	}
}

func (a *App) setThreadSession(th *Thread, sessionID string) {
	if sessionID != "" && sessionID != th.SessionID {
		// Pi and ZCode discover worktree commands before the new session ID.
		if th.SessionID != "" && th.Provider != ProviderPi && th.Provider != ProviderZCode {
			th.AvailableCommands = nil
		}
		if th.SessionID != "" {
			a.discardGoalControls(th, true)
			th.pendingGoal = ""
		}
		th.SessionID = sessionID
		th.goal, th.goalUnsupported, th.resumeOnQuota = nil, false, false
		th.goalFallback = ""
		th.SessionMode = ""
		// A replacement session must report its own capabilities. The explicit
		// choice stays pending until the agent validates it against that list.
		th.ServiceTiers = nil
		th.CurrentTier = ""
		th.ContextOptions = nil
		if th.Provider == ProviderCodeBuddy {
			th.ContextWindow = 0
			th.ContextUsed = 0
		}
		if !th.IsDemo {
			a.savePreferences()
		}
	}
}

func (a *App) evaluatePluginHook(ctx context.Context, req plugin.HookRequest) (*plugin.HookDecision, error) {
	if a == nil || a.Plugins == nil {
		return &plugin.HookDecision{Allow: true}, nil
	}
	hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return a.Plugins.EvaluateHooks(hctx, req)
}

func (a *App) firePluginHookAsync(req plugin.HookRequest) {
	if a == nil || a.Plugins == nil {
		return
	}
	pm := a.Plugins
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = pm.EvaluateHooks(ctx, req)
	}()
}

func (a *App) handleHookEvent(ev agent.HookEvent) {
	// Stage: pre_tool_use runs off the UI thread BEFORE presenting approval cards.
	// Security invariant: plugins may Deny or Annotate risk, never bypass approval.
	var (
		preToolBlocked     bool
		preToolBlockReason string
		preToolAnnotations []string
	)
	if ev.SessionToken == "" && strings.EqualFold(ev.EventName, "PreToolUse") && a.Plugins != nil {
		dec, err := a.evaluatePluginHook(context.Background(), plugin.HookRequest{
			Stage:       plugin.HookPreToolUse,
			ThreadID:    ev.ThreadID,
			SessionID:   ev.SessionID,
			ToolName:    ev.ToolName,
			ToolCommand: ev.Command,
		})
		if err == nil && dec != nil {
			preToolAnnotations = append([]string(nil), dec.Annotations...)
			if !dec.Allow {
				preToolBlocked = true
				preToolBlockReason = strings.TrimSpace(dec.BlockReason)
				if preToolBlockReason == "" {
					preToolBlockReason = "Blocked by workspace security plugin"
				}
				if a.HookServer != nil && ev.ApprovalID != "" {
					a.HookServer.ResolveApproval(ev.ApprovalID, false)
				}
			}
		}
	}

	a.postOnUI(func() {
		th := a.threadByID(ev.ThreadID)
		if ev.SessionToken != "" {
			// A closing terminal can report Stop after a new launch in the same tab.
			if th != nil && th.agentTermToken == ev.SessionToken && strings.EqualFold(ev.EventName, "Stop") {
				a.setThreadSession(th, strings.TrimSpace(ev.SessionID))
			}
			return
		}
		if th == nil {
			th = a.activeThread()
		}
		if th == nil {
			return
		}
		locale := a.currentLocaleTag()

		switch strings.ToLower(ev.EventName) {
		case "pretooluse":
			headline := ev.Command
			if headline == "" {
				headline = "Tool · " + ev.ToolName
			} else {
				headline = "Run " + headline
			}
			note := i18n.T(locale, "reply.hookPushNote")
			if len(preToolAnnotations) > 0 {
				note = strings.Join(preToolAnnotations, " · ") + "\n" + note
			}
			if preToolBlocked {
				card := &ApprovalCard{
					ID:             a.nextID("ap"),
					HookApprovalID: ev.ApprovalID,
					Risk:           "high",
					Headline:       headline,
					Note:           preToolBlockReason,
					Params: []ApprovalParam{
						{Key: "Worktree", Value: th.WorktreePath},
						{Key: "Branch", Value: th.Branch},
						{Key: "Hook", Value: ev.EventName + " · " + ev.ToolName},
					},
					State: ApprovalDenied,
				}
				th.Messages = append(th.Messages, &Message{
					ID:        a.nextID("msg-hook"),
					Text:      preToolBlockReason,
					Approvals: []*ApprovalCard{card},
				})
				a.pendingToast = preToolBlockReason
				a.publishRemoteEvent("hook.blocked", map[string]string{"thread_id": th.ID, "reason": preToolBlockReason})
				a.syncThreadTurn(th)
				return
			}
			th.Status = StatusWaiting
			th.Messages = append(th.Messages, &Message{
				ID:   a.nextID("msg-hook"),
				Text: i18n.T(locale, "reply.hookPushPrompt"),
				Approvals: []*ApprovalCard{{
					ID:             a.nextID("ap"),
					HookApprovalID: ev.ApprovalID,
					Risk:           "high",
					Headline:       headline,
					Note:           note,
					Params: []ApprovalParam{
						{Key: "Worktree", Value: th.WorktreePath},
						{Key: "Branch", Value: th.Branch},
						{Key: "Hook", Value: ev.EventName + " · " + ev.ToolName},
					},
					State: ApprovalPending,
				}},
			})
			a.pendingToast = i18n.Tf(locale, "toast.hookWaiting", map[string]any{"title": th.displayTitle()})
			if a.NotifyApproval {
				a.notifyThreadApproval(th, ev.ApprovalID, headline, ev.Message, nil)
			}
			a.markThreadUnreadAuto(th, true, false)
			a.publishRemoteEvent("approval.requested", map[string]string{"thread_id": th.ID, "id": ev.ApprovalID})
			a.syncThreadTurn(th)

		case "stop":
			// The stream runner owns completion while it still has a live turn.
			if th.RunHandle != nil {
				return
			}
			if th.Status == StatusRunning {
				th.Status = StatusReady
			}
			a.markThreadUnreadAuto(th, true, true)
			a.refreshThreadDiffsAsync(th, nil, false)
			if a.NotifyComplete {
				a.notifyThreadCompleted(th, latestAssistantMessage(th))
			}
			a.publishRemoteEvent("thread.finished", map[string]string{"thread_id": th.ID})
			a.syncThreadTurn(th)

		default:
			msg := ev.Message
			if msg == "" {
				msg = ev.Command
			}
			if msg != "" {
				th.TerminalLogs = append(th.TerminalLogs, "[hook] "+msg)
				a.toast(i18n.Tf(locale, "reply.hookNotification", map[string]any{
					"event": ev.EventName,
					"msg":   msg,
				}))
				if a.canSyncSignals() {
					bumpSig(th.terminalRev)
				}
			}
		}
	})
}

func (a *App) runFallbackShellCommand(th *Thread, cmdLine string) {
	if th == nil {
		return
	}
	th.TerminalLogs = append(th.TerminalLogs, "$ "+cmdLine)
	if th.IsDemo || a.Runner == nil {
		th.TerminalLogs = append(th.TerminalLogs, "✓ exited 0 (in "+th.WorktreePath+")")
		return
	}
	wt := a.effectiveWorkDir(th)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := process.ShellCommand(ctx, cmdLine)
		cmd.Dir = wt
		out, err := cmd.CombinedOutput()
		a.runOnUI(func() {
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if line != "" {
					th.TerminalLogs = append(th.TerminalLogs, line)
				}
			}
			if err != nil {
				th.TerminalLogs = append(th.TerminalLogs, "✕ "+err.Error())
			} else {
				th.TerminalLogs = append(th.TerminalLogs, "✓ exited 0")
			}
			if a.threadHasGitDiffs(th) {
				a.refreshThreadDiffsAsync(th, nil, false)
			}
		})
	}()
}

// isCLIInstalled reports whether provider's binary was found on PATH (defaults
// to true when CLI detection has not been populated in headless tests).
func (a *App) isCLIInstalled(p Provider) (known bool, installed bool) {
	if !a.providerRegistered(p) {
		return true, false
	}
	if len(a.CLIStatus) == 0 {
		return false, true
	}
	st, ok := a.CLIStatus[agent.Provider(p)]
	if !ok {
		return false, true
	}
	return true, st.Installed
}

func (a *App) checkAgentCLI(p Provider) bool {
	if !a.providerRegistered(p) {
		a.toast(a.tf("chat.missingProviderTitle", map[string]any{"agent": a.providerDisplayName(p)}))
		return false
	}
	_, installed := a.isCLIInstalled(p)
	if !installed {
		a.toast(a.agentUnavailableLabel(p))
	}
	return installed
}

// ensureSavedReposRemoved helper used when keeping slices clean.
func removeRepoByID(repos []Repo, id string) []Repo {
	return slices.DeleteFunc(repos, func(r Repo) bool { return r.ID == id })
}

func (th *Thread) closeAgentTUI() <-chan struct{} {
	if th.cancelTUIStart != nil {
		th.cancelTUIStart()
		th.cancelTUIStart = nil
	}
	th.agentTermToken = ""
	if th.AgentTerm == nil {
		return nil
	}
	th.sessionRelease = th.AgentTerm.Done()
	th.AgentTerm.Close()
	th.AgentTerm = nil
	return th.sessionRelease
}

func (th *Thread) needsTUISession() bool {
	return !th.IsDemo && len(th.Messages) > 0 && th.SessionID == ""
}

// ensureAgentTUI launches (or restarts) the interactive CLI TUI inside a
// dedicated libghostty-vt PTY for th, resuming th.SessionID when present.
func (a *App) ensureAgentTUI(th *Thread, restart bool) {
	if th == nil || th.ForkPending || a.isRemovingWorktree(th) {
		return
	}
	if busy, _ := threadActiveRun(th); busy {
		return
	}
	// Only an explicit new-session action may start over an existing chat.
	if !restart && th.needsTUISession() {
		return
	}
	if restart {
		th.closeAgentTUI()
	}
	if th.AgentTerm != nil || th.cancelTUIStart != nil {
		return
	}

	req := agent.RunRequest{
		Provider:     agent.Provider(th.Provider),
		WorktreePath: expandHome(th.WorktreePath),
		SessionID:    th.SessionID,
		Model:        th.ModelID,
		Effort:       th.Effort,
		ServiceTier:  th.ServiceTier,
		Mode:         th.Mode,
		ThreadID:     th.ID,
	}

	// Show the command preview while the background launch resolves any
	// installation-dependent arguments.
	previewSpec, _ := agent.BuildInteractiveCommand(req, false)
	th.AgentTermCmd = previewSpec.Display

	open := a.openAgentTerminal
	if open == nil || th.WorktreeCreating {
		return
	}

	var sessionToken string
	if req.Provider == agent.ProviderClaude && a.HookServer != nil {
		sessionToken = rand.Text()
		req.HookURL = a.HookServer.ThreadURL(th.ID) + "?tui=" + sessionToken
	}
	var env []string
	if a.HookServer != nil {
		env = append(env,
			"MYCODE_HOOK_URL="+a.HookServer.ThreadURL(th.ID),
			"MYCODE_THREAD_ID="+th.ID,
		)
	}
	dir := a.effectiveWorkDir(th)
	cli := a.CLIStatus[req.Provider]
	if cli.InWSL() {
		req.WorktreePath = dir
	}
	ctx, cancel := context.WithCancel(context.Background())
	th.cancelTUIStart = cancel
	th.AgentTermErr = ""
	released := th.sessionRelease

	// CLI lookup and Ghostty library loading can block the window's event loop.
	go func() {
		if released != nil {
			select {
			case <-released:
			case <-ctx.Done():
				return
			}
		}
		spec, err := cli.BuildInteractiveCommand(req)
		if ctx.Err() != nil {
			return
		}
		var term *terminal.Terminal
		var stopClosing func() bool
		if err == nil {
			term, err = open(dir, spec.Command, append(env, spec.Env...))
			if term != nil {
				// The terminal can start before the UI takes ownership. Release it
				// on cancellation even if the window stops processing updates.
				stopClosing = context.AfterFunc(ctx, func() { term.Close() })
			}
		}
		a.runOnUI(func() {
			if ctx.Err() != nil {
				return
			}
			th.cancelTUIStart = nil
			if spec.Display != "" {
				th.AgentTermCmd = spec.Display
			}
			if err != nil {
				cancel()
				th.AgentTermErr = err.Error()
				a.toast(i18n.Tf(a.currentLocaleTag(), "toast.tuiError", map[string]any{"err": err.Error()}))
				return
			}
			if term != nil {
				stopClosing()
				// Font preferences can change while the terminal is opening.
				term.SetFont(terminal.Font{Family: a.EffectiveMonoFont()})
			}
			cancel()
			th.AgentTerm = term
			th.agentTermToken = sessionToken
			th.TerminalLogs = append(th.TerminalLogs, "$ "+spec.Display)
		})
	}()
}

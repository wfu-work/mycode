package mycodeui

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/sdui"
	"mycode/internal/core"
	"mycode/internal/pluginhost"
	"mycode/internal/remote"

	"github.com/egoist/mygo/ui"
)

const (
	minSidebarWidth           = 216
	defaultSidebarWidth       = minSidebarWidth
	maxSidebarWidth           = 420
	minMainAreaWidth          = 420
	sidebarPRModelTagMinWidth = 260
)

var sidebarSplitLimits = ui.SplitLimits{
	FirstMin:  minSidebarWidth,
	FirstMax:  maxSidebarWidth,
	SecondMin: minMainAreaWidth,
}

func clampSidebarWidth(w float32) float32 {
	if w <= 0 {
		return defaultSidebarWidth
	}
	return min(max(w, minSidebarWidth), maxSidebarWidth)
}

// App holds the full UI state of MyCode's pure-Go native workspace.
// All state is decomposed into cohesive embedded domain sub-structs (see app_state.go)
// so promoted field access stays flat while ownership boundaries stay explicit.
type App struct {
	AppFrameState
	AppLayoutState
	AppStoreState
	AppAgentRuntimeState
	AppDiffReviewState
	AppRenderCacheState
	AppPluginState
	AppSettingsUIState
	AppAppearanceState
	AppUpdaterState

	AppModalState
	AppGeneralPrefs
	AppNotificationState
	AppShortcutState
	AppRemoteSyncState
	AppSidebarState
	AppHostHooks
}

// NewApp initializes MyCode with Arc UI Pro sample worktree data and two open
// tabs in the primary chat pane.
func NewApp() *App {
	repos, threads := seedData()
	a := &App{
		AppStoreState: AppStoreState{
			Repos:   repos,
			Threads: threads,
			// Start generated IDs above seeded fixture IDs to avoid key collisions in ui.Context.Key.
			seq: 100,
		},
		AppLayoutState: AppLayoutState{
			ActiveThreadID: threads[0].ID,
			NavHistory:     []string{threads[0].ID},
			NavIdx:         0,
			Panes: []*ChatPane{
				{
					ID: "pane-1",
					Tabs: []*ChatTab{
						{ID: "tab-1", ThreadID: threads[0].ID},
						{ID: "tab-2", ThreadID: threads[1].ID},
					},
					ActiveTab: 0,
				},
			},
			FocusedPane:  0,
			SidebarWidth: defaultSidebarWidth,
			DiffWidth:    410,
		},
		AppDiffReviewState: AppDiffReviewState{
			ShowDiff: false,
		},
		AppAgentRuntimeState: AppAgentRuntimeState{
			EnabledAgents: map[Provider]bool{
				ProviderClaude:      true,
				ProviderCodex:       true,
				ProviderAntigravity: true,
			},
			ProviderModels: map[Provider][]agent.ModelChoice{
				ProviderClaude:      agent.DefaultModels(agent.ProviderClaude),
				ProviderCodex:       agent.DefaultModels(agent.ProviderCodex),
				ProviderAntigravity: agent.DefaultModels(agent.ProviderAntigravity),
			},
			DefaultModels:    map[Provider]string{},
			DefaultEfforts:   map[Provider]string{},
			DefaultModes:     map[Provider]agent.PermissionMode{},
			LastBaseBranches: map[string]string{},
			AgentUpdates:     map[Provider]*AgentUpdateEntry{},
		},
		AppAppearanceState: AppAppearanceState{
			FontSize: config.DefaultFontSize,
		},
		AppSidebarState: AppSidebarState{
			WorktreeCardCollapsed: map[string]bool{},
		},
		AppGeneralPrefs: AppGeneralPrefs{
			WorkspaceName:     "MyCode Workspace",
			WorktreeRoot:      "~/.worktrees",
			DefaultBaseBranch: "main",
			RunSetupScript:    true,
			HookPort:          "54912",
			BackgroundRuns:    true,
			KeepInMenuBar:     true,
			FloatingCanvas:    true,
		},
		AppNotificationState: AppNotificationState{
			NotifyApproval:   true,
			NotifyComplete:   true,
			NotifyError:      true,
			NotifySound:      true,
			NotifyQuietStart: "22:00",
			NotifyQuietEnd:   "08:00",
			DockBadgeEnabled: true,
		},
		AppRemoteSyncState: AppRemoteSyncState{
			MobileSyncEnabled: true,
		},
	}
	a.chatLayout = &paneLayout{pane: a.Panes[0]}
	a.openTerminal = a.defaultOpenTerminal
	a.openAgentTerminal = a.defaultOpenAgentTerminal
	a.ensureEngine()
	return a
}

// applyPortableSettings updates user preferences without rehydrating local
// workspace state. Importing settings can happen in the middle of a live turn.
func (a *App) applyPortableSettings(p config.Preferences) {
	a.LocaleOverride = p.Locale
	a.WorkspaceName = p.WorkspaceName
	a.ExternalEditor = p.ExternalEditor
	a.ExternalEditorID = strings.TrimSpace(p.ExternalEditorID)
	a.CustomEditorCmd = strings.TrimSpace(p.CustomEditorCmd)
	a.TerminalShell = strings.TrimSpace(p.TerminalShell)
	a.customShellSelected = isCustomTerminalShell(a.TerminalShell)
	a.TerminalPosition = config.NormalizeTerminalPosition(p.TerminalPosition)
	a.ExternalTerminal = normalizeExternalTerminal(p.ExternalTerminal)
	a.ThemeMode = p.ThemeMode
	a.MotionMode = config.NormalizeMotionMode(p.MotionMode)
	a.CompactDensity = p.CompactDensity
	a.FloatingCanvas = true
	if p.FloatingCanvas != nil {
		a.FloatingCanvas = *p.FloatingCanvas
	}
	a.DiffLayout = p.DiffLayout
	a.FontSize = config.ClampFontSize(p.FontSize)
	a.UIFont = strings.TrimSpace(p.UIFont)
	a.MonoFont = strings.TrimSpace(p.MonoFont)
	a.WorktreeRoot = p.WorktreeRoot
	a.DefaultBaseBranch = p.BaseBranch
	a.RunSetupScript = p.RunSetupScript
	a.syncEngineWorktreeConfig()
	a.TmuxPersist = p.TmuxPersist
	a.NotifyApproval = p.NotifyApproval
	a.NotifyComplete = p.NotifyComplete
	a.NotifyError = p.NotifyErrorOn()
	a.NotifyOnlyBackground = p.NotifyOnlyBackground
	a.NotifySound = p.NotifySoundOn()
	a.NotifyLevel = normalizeNotifyLevel(p.NotifyLevel)
	a.NotifyHidePreview = p.NotifyHidePreview
	a.NotifyQuietEnabled = p.NotifyQuietEnabled
	a.NotifyQuietStart = normalizeQuietClock(p.NotifyQuietStart, "22:00")
	a.NotifyQuietEnd = normalizeQuietClock(p.NotifyQuietEnd, "08:00")
	a.DockBadgeEnabled = p.DockBadgeOn()
	a.DockBadgeScope = normalizeDockBadgeScope(p.DockBadgeScope)
	a.DockBounce = p.DockBounce
	a.HookPort = p.HookPort
	a.HideHookOutput = p.HideHookOutput
	a.ThinkingDisplayMode = config.NormalizeThinkingDisplayMode(p.ThinkingDisplayMode)
	a.DisableAutoUpdate = p.DisableAutoUpdate
	a.BackgroundRuns = p.BackgroundRuns == nil || *p.BackgroundRuns
	a.RestartRecoveryMode = config.NormalizeRestartRecoveryMode(p.RestartRecoveryMode)
	a.KeepInMenuBar = p.KeepInMenuBarOn()
	a.LaunchAtLogin = p.LaunchAtLogin
	a.PreventSleep = p.PreventSleep
	a.StartupBehavior = normalizeStartupBehavior(p.StartupBehavior)
	a.ConfirmOnQuit = p.ConfirmOnQuit
	a.DisableNextPrompt = p.DisableNextPrompt
	a.ProxyMode = config.NormalizeProxyMode(p.ProxyMode)
	a.ProxyURL = strings.TrimSpace(p.ProxyURL)
	a.NoProxy = strings.TrimSpace(p.NoProxy)
	a.Shortcuts = nil
	if len(p.Shortcuts) > 0 {
		a.Shortcuts = make(map[string]string, len(p.Shortcuts))
		for k, v := range p.Shortcuts {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				a.Shortcuts[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
	}
	a.applyProxyConfigToSubsystems()
	a.markShortcuts()
	a.MobileSyncEnabled = p.MobileSyncOn()
	a.MobileSyncNetwork = normalizeMobileSyncNetwork(p.MobileSyncNetwork)
	if norm, err := remote.NormalizeCustomEndpointURL(p.CustomSyncURL); err == nil {
		a.CustomSyncURL = norm
	} else {
		a.CustomSyncURL = strings.TrimSpace(p.CustomSyncURL)
	}
	a.RelayEnabled = p.RelayEnabled
	a.RelayURL = strings.TrimSpace(p.RelayURL)
	if len(p.EnabledAgents) > 0 {
		a.EnabledAgents = make(map[Provider]bool, len(p.EnabledAgents))
		for _, id := range p.EnabledAgents {
			a.EnabledAgents[Provider(id)] = true
		}
	}
	a.quota.tracked = make(map[Provider]bool, len(p.QuotaAgents))
	reg := a.providerRegistry()
	for _, model := range a.providerCatalog() {
		if slices.Contains(p.QuotaAgents, string(model.Provider)) && reg.SupportsQuota(agent.Provider(model.Provider)) {
			a.quota.tracked[model.Provider] = true
		}
	}
	a.quota.topBarWindows = normalizeQuotaTopBarWindows(p.QuotaTopBarWindows)
	a.quota.topBarWindowsSet = p.QuotaTopBarWindowsSet || len(p.QuotaTopBarWindows) > 0
	a.quota.topBarMetric = normalizeQuotaTopBarMetric(p.QuotaTopBarMetric)
	if p.LastProvider != "" {
		a.LastProvider = Provider(p.LastProvider)
	}
	a.DefaultModels = make(map[Provider]string, len(p.DefaultModels))
	for k, v := range p.DefaultModels {
		if strings.TrimSpace(v) != "" {
			a.DefaultModels[Provider(k)] = strings.TrimSpace(v)
		}
	}
	a.DefaultEfforts = make(map[Provider]string, len(p.DefaultEfforts))
	for k, v := range p.DefaultEfforts {
		if strings.TrimSpace(v) != "" {
			a.DefaultEfforts[Provider(k)] = strings.TrimSpace(v)
		}
	}
	a.DefaultModes = make(map[Provider]agent.PermissionMode, len(p.DefaultModes))
	for k, v := range p.DefaultModes {
		prov := Provider(k)
		if prov != "" && strings.TrimSpace(v) != "" {
			a.DefaultModes[prov] = reg.NormalizePermissionMode(agent.Provider(prov), agent.PermissionMode(v))
		}
	}
	if len(p.LastBaseBranches) > 0 {
		a.LastBaseBranches = make(map[string]string, len(p.LastBaseBranches))
		for k, v := range p.LastBaseBranches {
			if strings.TrimSpace(v) != "" {
				a.LastBaseBranches[k] = strings.TrimSpace(v)
			}
		}
	}
}

// ApplyPreferences loads persisted onboarding/language/agent settings into App.
func (a *App) ApplyPreferences(path string, p config.Preferences) {
	freshWriter := a.workspaceWriter == nil || a.workspaceWriter.Path() != path
	if freshWriter {
		if prev := a.workspaceWriter; prev != nil {
			a.enqueuePersist(func() { _ = prev.Close() })
		}
		a.workspaceWriter = newWorkspaceSaver(path, p.WorkspaceRevision)
	}
	if a.PrefsPath != path && a.workflows.open != nil {
		a.flushWorkflowDraft()
		a.workflows.open.Set(false)
	}
	a.PrefsPath = path
	if freshWriter {
		a.ensureEngine().BindWorkflowHost(&desktopRemoteAdapter{app: a}, path)
	}
	a.ShowOnboarding = !p.Onboarded
	a.OnboardingStep = 0
	a.SidebarHidden = p.Sidebar.Hidden
	a.PinnedSectionCollapsed = p.Sidebar.PinnedCollapsed
	a.ProjectsSectionCollapsed = p.Sidebar.ProjectsCollapsed
	a.ChatsSectionCollapsed = p.Sidebar.ChatsCollapsed
	a.ProjectSort = normalizeProjectSort(p.Sidebar.ProjectSort)
	a.ProjectDisplay = normalizeProjectDisplay(p.Sidebar.ProjectDisplay)
	a.ProjectFilterID = strings.TrimSpace(p.Sidebar.ProjectFilterID)
	// Bulk actions can update these maps before any worktree row has rendered.
	a.RepoCollapsed = make(map[string]bool, len(p.Sidebar.CollapsedRepos))
	maps.Copy(a.RepoCollapsed, p.Sidebar.CollapsedRepos)
	a.WorktreeCardCollapsed = make(map[string]bool, len(p.Sidebar.CollapsedWorktrees))
	maps.Copy(a.WorktreeCardCollapsed, p.Sidebar.CollapsedWorktrees)
	a.PluginSectionCollapsed = make(map[string]bool, len(p.Sidebar.PluginSectionCollapsed))
	maps.Copy(a.PluginSectionCollapsed, p.Sidebar.PluginSectionCollapsed)
	a.SkippedVersion = p.SkippedVersion
	a.RelayHostID = strings.TrimSpace(p.RelayHostID)
	a.PluginMigrationDismissed = p.PluginMigrationDismissed
	if secPath := a.relaySecretPath(); secPath != "" {
		if sec, err := remote.LoadRelaySecret(secPath); err == nil {
			a.RelaySecret = sec
		}
	}
	a.applyPortableSettings(p)
	repairedIDs := false
	if len(p.Repos) > 0 || len(p.Threads) > 0 || p.ChatLayout != nil {
		// Advance a.seq past every persisted numeric ID before allocating any new
		// IDs so newly created repos/threads/messages after restart never collide
		// with restored items (which would cause two sidebar rows to share one ID).
		for _, sr := range p.Repos {
			a.bumpSeqFromID(sr.ID)
		}
		for _, st := range p.Threads {
			a.bumpSeqFromID(st.ID)
			if st.History != nil {
				a.seq = max(a.seq, st.History.MaxSequence)
			}
			for _, note := range st.ReviewNotes {
				a.bumpSeqFromID(note.ID)
			}
			for i := range st.Messages {
				sm := &st.Messages[i]
				a.bumpSeqFromID(sm.ID)
				for j := range sm.Tools {
					a.bumpSeqFromID(sm.Tools[j].ID)
				}
			}
		}

		a.ensureEngine().RestorePreferences(p, func(coreRepos []core.Repo, coreThreads []*core.Thread) {
			a.Repos = make([]Repo, 0, len(coreRepos))
			seenRepoIDs := map[string]bool{}
			for _, cr := range coreRepos {
				if a.appendRestoredRepo(fromCoreRepo(cr), seenRepoIDs) {
					repairedIDs = true
				}
			}
			a.Threads = nil
			a.resetViewStates()
			seenThreadIDs := map[string]bool{}
			for i, ct := range coreThreads {
				if th := a.hydrateUIThreadFromCore(ct, p.Threads[i], seenThreadIDs, &repairedIDs); th != nil {
					a.Threads = append(a.Threads, th)
					if freshWriter && th.ID == p.Threads[i].ID && p.WorkspaceRevision > 0 {
						// Keep the stored transcript until its UI projection actually changes.
						a.workspaceWriter.rememberImport(th)
						th.stagedMessages()
					}
				}
			}
		})
		if a.StartupBehavior == 1 {
			a.resetChatPanesFresh()
		} else if p.ChatLayout == nil {
			a.resetChatPanes()
		} else {
			a.ActiveThreadID = ""
			a.restorePaneLayout(p.ChatLayout)
		}
	}
	// A caller can seed a new workspace with in-memory sessions. Persist
	// their messages before a settings-only edit can save just the index.
	if repairedIDs || (freshWriter && path != "" && p.WorkspaceRevision == 0 && len(p.Threads) > 0) {
		a.savePreferences()
	}
	a.syncEngineRepos()
	a.syncDockBadge()
	a.Sync()
}

// appendRestoredRepo applies the same ID and branch rules at startup and when
// importing a project. It reports whether persisted metadata needed repair.
func (a *App) appendRestoredRepo(r Repo, seenRepoIDs map[string]bool) bool {
	repaired := false
	if !r.NonGit {
		if r.BaseBranch == "" {
			r.BaseBranch = a.DefaultBaseBranch
		}
		r.Branches = []string{r.BaseBranch}
	}
	if r.ID == "" || seenRepoIDs[r.ID] {
		r.ID = a.nextID("repo")
		repaired = true
	}
	seenRepoIDs[r.ID] = true
	repoName := normalizeSavedRepoName(r.Name, r.Path, r.RemoteSlug)
	if repoName != r.Name {
		r.Name = repoName
		repaired = true
	}
	a.Repos = append(a.Repos, r)
	return repaired
}

func (a *App) modelLabelFor(p Provider) string {
	if prov, ok := a.providerRegistry().Get(agent.Provider(p)); ok {
		if lbl := strings.TrimSpace(prov.Descriptor().Label); lbl != "" {
			return lbl
		}
	}
	return modelLabelFor(p)
}

func modelLabelFor(p Provider) string {
	if prov, ok := agent.DefaultRegistry().Get(agent.Provider(p)); ok {
		if lbl := strings.TrimSpace(prov.Descriptor().Label); lbl != "" {
			return lbl
		}
	}
	for _, m := range availableModels {
		if m.Provider == p {
			return m.Label
		}
	}
	if p != "" {
		return string(p)
	}
	return "Claude Code"
}

func (a *App) providerRegistry() *agent.ProviderRegistry {
	// Rendering a local model picker should not need the engine lock.
	if a != nil && a.Registry != nil {
		return a.Registry
	}
	return a.agentService().Registry
}

func (a *App) providerRegistered(p Provider) bool {
	if p == "" {
		return false
	}
	_, ok := a.providerRegistry().Get(agent.Provider(p))
	return ok
}

func (a *App) providerCatalog() []modelOption {
	descs := a.providerRegistry().Descriptors()
	if len(descs) == 0 {
		return availableModels
	}
	lang := a.lang()
	out := make([]modelOption, 0, len(descs))
	for _, d := range descs {
		if d.ID == "universal" {
			d.Name = a.t("universal.name")
			d.Label = d.Name
		}
		out = append(out, modelOption{
			Provider: Provider(d.ID),
			PluginID: d.PluginID,
			BuiltIn:  d.BuiltIn,
			Core:     d.Core,
			Name:     d.Name,
			Label:    d.Label,
			CLI:      d.Binary,
			DescKey:  d.DescKey,
			DescText: d.Description.Resolve(lang, ""),
		})
	}
	return out
}

func (a *App) providerDisplayName(p Provider) string {
	if p == "universal" {
		return a.t("universal.name")
	}
	if prov, ok := a.providerRegistry().Get(agent.Provider(p)); ok {
		if name := strings.TrimSpace(prov.Descriptor().Name); name != "" {
			return name
		}
	}
	return providerDisplayName(p)
}

func (a *App) modelDescText(m modelOption) string {
	if m.DescKey != "" {
		return a.t(m.DescKey)
	}
	return m.DescText
}

func (a *App) permissionLabel(opt agent.PermissionOption) string {
	if opt.LabelKey != "" {
		return a.t(opt.LabelKey)
	}
	if len(opt.LabelText) > 0 {
		return sdui.LocalizedText(opt.LabelText).Resolve(a.lang(), string(opt.ID))
	}
	return string(opt.ID)
}

func (a *App) permissionDesc(opt agent.PermissionOption) string {
	if opt.DescKey != "" {
		return a.t(opt.DescKey)
	}
	if len(opt.DescText) > 0 {
		return sdui.LocalizedText(opt.DescText).Resolve(a.lang(), "")
	}
	return ""
}

// AttachPluginManager binds a desktop PluginHost Manager to this App's
// embedded core.Engine and ProviderRegistry, and reacts to live plugin changes.
func (a *App) AttachPluginManager(mgr *pluginhost.Manager) {
	if a.unsubRegistry != nil {
		a.unsubRegistry()
		a.unsubRegistry = nil
	}
	if a.Registry != nil {
		a.SetRegistry(a.Registry)
	}
	a.setPlugins(mgr)
	a.applyProxyConfigToSubsystems()
	if mgr != nil {
		mgr.SetOnUIDelta(func(pluginID string, delta sdui.NodeDelta) {
			a.handlePluginUIDelta(pluginID, delta)
		})
	}
	reg := a.providerRegistry()
	if eng := a.ensureEngine(); eng != nil {
		eng.WatchRegistry()
	} else if mgr != nil {
		mgr.BindProviderRegistry(reg)
	}
	a.syncCatalogFromRegistry()
	a.RefreshPluginUI()
	a.unsubRegistry = reg.Subscribe(func() {
		a.testMu.Lock()
		hasUI := a.Win != nil || a.uiCtx != nil
		a.testMu.Unlock()
		if hasUI {
			a.runOnUI(func() {
				a.syncCatalogFromRegistry()
				a.RefreshPluginUI()
				if a.Win != nil {
					a.RefreshCLIStatus()
				}
				a.markSettings()
				a.markChat()
				a.markTabs()
				a.markSidebar()
				a.markOverlays()
			})
		} else {
			// Without a window or tester frame, postOnUI runs synchronously while
			// holding a.testMu. Run RefreshPluginUI outside a.testMu so reverse host
			// callbacks during BuildUIManifest (e.g. host.session.info -> runOnUISync)
			// cannot self-deadlock on a.testMu.
			a.runOnUI(func() {
				a.syncCatalogFromRegistry()
				a.markSettings()
				a.markChat()
				a.markTabs()
				a.markSidebar()
				a.markOverlays()
			})
			a.RefreshPluginUI()
		}
		if rc, ok := a.background.client.(interface{ ReloadPlugins(context.Context) error }); ok {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_ = rc.ReloadPlugins(ctx)
			}()
		}
	})
}

func (a *App) syncCatalogFromRegistry() {
	if a.ProviderModels == nil {
		a.ProviderModels = make(map[Provider][]agent.ModelChoice)
	}
	if a.EnabledAgents == nil {
		a.EnabledAgents = make(map[Provider]bool)
	}
	for _, d := range a.providerRegistry().Descriptors() {
		p := Provider(d.ID)
		if _, ok := a.ProviderModels[p]; !ok || !d.BuiltIn {
			a.ProviderModels[p] = d.DefaultModels
		}
		if !d.BuiltIn {
			if _, exists := a.EnabledAgents[p]; !exists {
				a.EnabledAgents[p] = true
			}
		}
	}
}

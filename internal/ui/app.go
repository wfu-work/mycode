package mycodeui

import (
	"context"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/sdui"
	"mycode/internal/core"
	"mycode/internal/git"
	"mycode/internal/pluginhost"
	"mycode/internal/process"
	"mycode/internal/remote"
	"mycode/internal/updater"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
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
type App struct {
	Win          *mygo.Window
	windowActive ui.Reader[bool]

	Repos   []Repo
	Threads []*Thread

	// Panes is the visual order of the leaves in chatLayout.
	Panes       []*ChatPane
	FocusedPane int
	chatLayout  *paneLayout

	// Floating context menus, pickers, modals, preferences, and host seams are
	// grouped into cohesive embedded domain sub-structs (see app_state.go).
	AppModalState
	AppGeneralPrefs
	AppNotificationState
	AppShortcutState
	AppRemoteSyncState
	AppSidebarState
	AppHostHooks

	// Online software updater state and version metadata.
	AppVersion        string
	Updater           *updater.Client
	Update            UpdateState
	DisableAutoUpdate bool
	SkippedVersion    string
	attachmentDir     string

	// OnLocaleChanged notifies the desktop host (e.g. main.go menu bar) when
	// the active UI locale changes from anywhere in the UI.
	OnLocaleChanged       func(locale string)
	OnKeepInMenuBarChange func(bool)

	// Per-provider selectable models (populated with defaults + live `agy models`)
	// and user's last-picked provider, model, thinking effort, permission mode, and per-repo base branch.
	ProviderModels   map[Provider][]agent.ModelChoice
	modelCatalogs    map[modelCatalogKey]*modelCatalog
	LastProvider     Provider
	DefaultModels    map[Provider]string
	DefaultEfforts   map[Provider]string
	DefaultModes     map[Provider]agent.PermissionMode
	LastBaseBranches map[string]string

	// ActiveThreadID tracks the thread reflected in the right Diff panel and
	// highlighted in the sidebar.
	ActiveThreadID    string
	NavHistory        []string
	NavIdx            int
	navigatingHistory bool

	// Layout state for nested ui.Split dividers.
	SidebarWidth   float32
	SidebarHidden  bool
	DiffWidth      float32
	RightPanel     RightPanelState
	BottomTerminal BottomTerminalState
	TaskOverview   taskOverviewState
	voice          voiceInputState
	prs            prState
	overlaps       overlapState
	ShowDiff       bool
	DiffLayout     int // 0 Unified, 1 Split

	// Theme override: 0 follow system, 1 light, 2 dark.
	ThemeMode int

	// Typography preferences: base body size (11..18, default 13) and optional
	// custom primary UI / monospace font families ("" = MyCode defaults).
	FontSize                int
	UIFont                  string
	MonoFont                string
	fontFamiliesMu          sync.Mutex
	fontFamilies            []ui.FontFamily
	fontFamiliesLoaded      bool
	fontFamiliesLoading     bool
	installedEditorsMu      sync.Mutex
	installedEditors        []git.InstalledEditor
	installedEditorsLoaded  bool
	installedEditorsLoading bool
	selectedEditorID        string
	editorIconsMu           sync.Mutex
	editorIcons             map[string]ui.ImageSource

	// LocaleOverride selects a supported BCP 47 language (see i18n.Supported),
	// or "" to follow the system/window locale reported by MyGo.
	LocaleOverride string

	// First-launch onboarding wizard state and enabled local CLI agents.
	ShowOnboarding bool
	OnboardingStep int // 0 language, 1 agents
	EnabledAgents  map[Provider]bool
	PrefsPath      string

	// Settings & Plugin Center navigation and runtime helper state.
	ShowSettings              bool
	ShowPluginCenter          bool
	SettingsSection           int
	SettingsSearch            string
	nextTurnAutoResumeCount   int
	closing                   atomic.Bool
	sleepInhibitor            *process.SleepInhibitor
	cacheSizeBytes            int64
	cacheSizeLoaded           bool
	cliStatus                 process.CLIInstallStatus
	cliStatusLoaded           bool
	PluginMigrationDismissed  bool
	legacyMigrationCandidates []LegacyAgentCandidate

	// Third-Party Licenses settings page interactive state (retained signals).
	licFilterSig   *ui.Signal[int]
	licSearchSig   *ui.Signal[string]
	licExpandedSig *ui.Signal[string]

	// Diff panel selection, file previews kept separate from changed files,
	// image lightbox/cache, and Markdown options.
	ActiveFileIdx         int
	PreviewFile           *DiffFile
	PreviewThreadID       string
	previewRev            uint64
	previewRequestSeq     uint64
	cancelTurnPreview     context.CancelFunc
	mdPreviewOverride     map[string]bool
	review                reviewPanelState
	handoff               *handoffForm
	handoffOpen           *ui.Signal[bool]
	LightboxImagePath     string
	LightboxImages        []string
	LightboxIndex         int
	LightboxZoom          float32 // 0 = fit to viewport; >0 = explicit scale factor (0.25..4.0)
	imageCache            imageCache
	remoteImageCache      imageCache
	repoLogoCache         map[string]*repoLogoCacheEntry
	lightboxImage         *cachedImage
	remoteImageClient     *http.Client
	renderingPane         *ChatPane
	renderingThread       *Thread
	renderingWorktreePath string
	renderingMDOpts       *markdown.Options
	MarkdownOpts          markdown.Options
	ReasoningMDOpts       markdown.Options
	UserMDOpts            markdown.Options
	diagramCache          diagramCacheStore

	// Embedded UI-agnostic domain engine converging desktop & headless runtime
	// infrastructure (EventBus, ProviderRegistry, PluginHost, HookServer, Git ops).
	Engine   *core.Engine
	engineMu sync.Mutex

	// Live local agent runtime & plugin host (nil in deterministic UI-only tests).
	Runner             agent.Runner
	Registry           *agent.ProviderRegistry
	Plugins            *pluginhost.Manager
	pluginUI           pluginUIState
	unsubRegistry      func()
	background         backgroundRuntime
	HookServer         *agent.HookServer
	CLIStatus          map[agent.Provider]agent.CLIStatus
	CLIAuth            map[agent.Provider]agent.AuthStatus
	AgentUpdater       *agent.CLIUpdater
	remote             remoteSyncState
	AgentUpdates       map[Provider]*AgentUpdateEntry
	agentUpdateChecked bool
	quota              quotaState

	// ID generator counter (starts above seeded fixture IDs).
	seq int

	// pendingToast delivers background goroutine feedback on the next frame.
	pendingToast    string
	lastLocale      string
	pendingTabDrop  *tabDropAction
	chatAreaBounds  ui.Rect
	rootEl          ui.Element
	chatWrapEl      ui.Element
	copiedUntil     map[string]time.Time // Key -> expiry for Arc UI inline Copy -> ✓ Copied morph
	confirmUntil    map[string]time.Time // Key -> expiry for Arc UI 2-step Confirm morph
	uiCtx           *ui.Context
	sig             appSignals
	testMu          sync.Mutex
	deferSignalSync atomic.Bool
	persistMu       sync.Mutex
	persistWG       sync.WaitGroup
	diffRefreshWG   sync.WaitGroup
	persistJobs     []func()
}

// NewApp initializes MyCode with Arc UI Pro sample worktree data and two open
// tabs in the primary chat pane.
func NewApp() *App {
	repos, threads := seedData()
	a := &App{
		Repos:          repos,
		Threads:        threads,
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
		ShowDiff:     false,
		// Start generated IDs above seeded fixture IDs to avoid key collisions in ui.Context.Key.
		seq: 100,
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
		FontSize:         config.DefaultFontSize,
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

// ApplyPreferences loads persisted onboarding/language/agent settings into App.
func (a *App) ApplyPreferences(path string, p config.Preferences) {
	a.PrefsPath = path
	a.ShowOnboarding = !p.Onboarded
	a.OnboardingStep = 0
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
	a.DiffLayout = p.DiffLayout
	a.FontSize = config.ClampFontSize(p.FontSize)
	a.UIFont = strings.TrimSpace(p.UIFont)
	a.MonoFont = strings.TrimSpace(p.MonoFont)
	a.WorktreeRoot = p.WorktreeRoot
	a.DefaultBaseBranch = p.BaseBranch
	a.RunSetupScript = p.RunSetupScript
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
	a.DisableAutoUpdate = p.DisableAutoUpdate
	a.SkippedVersion = p.SkippedVersion
	a.BackgroundRuns = p.BackgroundRuns == nil || *p.BackgroundRuns
	a.RestartRecoveryMode = config.NormalizeRestartRecoveryMode(p.RestartRecoveryMode)
	a.KeepInMenuBar = p.KeepInMenuBarOn()
	a.LaunchAtLogin = p.LaunchAtLogin
	a.PreventSleep = p.PreventSleep
	a.StartupBehavior = normalizeStartupBehavior(p.StartupBehavior)
	a.ConfirmOnQuit = p.ConfirmOnQuit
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
	a.RelayHostID = strings.TrimSpace(p.RelayHostID)
	a.SSHServers = slices.Clone(p.SSHServers)
	a.PluginMigrationDismissed = p.PluginMigrationDismissed
	if secPath := a.relaySecretPath(); secPath != "" {
		if sec, err := remote.LoadRelaySecret(secPath); err == nil {
			a.RelaySecret = sec
		}
	}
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
			for _, note := range st.ReviewNotes {
				a.bumpSeqFromID(note.ID)
			}
			for _, sm := range st.Messages {
				a.bumpSeqFromID(sm.ID)
				for _, ti := range sm.Tools {
					a.bumpSeqFromID(ti.ID)
				}
			}
		}

		a.Repos = make([]Repo, 0, len(p.Repos))
		seenRepoIDs := map[string]bool{}
		for _, sr := range p.Repos {
			base := sr.BaseBranch
			var branches []string
			if !sr.NonGit {
				if base == "" {
					base = a.DefaultBaseBranch
				}
				branches = []string{base}
			}
			repoID := sr.ID
			if repoID == "" || seenRepoIDs[repoID] {
				repoID = a.nextID("repo")
				repairedIDs = true
			}
			seenRepoIDs[repoID] = true
			repoName := normalizeSavedRepoName(sr.Name, sr.Path, sr.RemoteSlug)
			if repoName != sr.Name {
				repairedIDs = true
			}
			a.Repos = append(a.Repos, Repo{
				ID:         repoID,
				Name:       repoName,
				Path:       sr.Path,
				BaseBranch: base,
				Branches:   branches,
				NonGit:     sr.NonGit,
				SubRepos:   slices.Clone(sr.SubRepos),
				RemoteHost: sr.RemoteHost,
				RemoteSlug: sr.RemoteSlug,
				AvatarPath: sr.AvatarPath,
				IsDemo:     false,
			})
		}
		a.Threads = nil
		seenThreadIDs := map[string]bool{}
		for _, st := range p.Threads {
			wsMode := WorkspaceMode(st.Workspace)
			if wsMode == "" {
				if st.RepoID == "" && strings.TrimSpace(st.WorktreePath) == "" {
					wsMode = WorkspaceQuick
				} else {
					wsMode = WorkspaceWorktree
				}
			}
			// Quick chats are not bound to a repository directory on disk; only
			// verify directory existence for worktree and main-repo sessions.
			if wsMode != WorkspaceQuick {
				if fi, err := os.Stat(expandHome(st.WorktreePath)); err != nil || !fi.IsDir() {
					continue
				}
			}
			prov := Provider(st.Provider)
			if prov == "" {
				prov = ProviderClaude
			}
			lbl := st.ModelLabel
			if lbl == "" {
				lbl = a.modelLabelFor(prov)
			}
			var restoredMsgs []*Message
			seenMsgIDs := map[string]bool{}
			for _, sm := range st.Messages {
				msgID := sm.ID
				if msgID == "" || seenMsgIDs[msgID] {
					msgID = a.nextID("msg")
					repairedIDs = true
				}
				seenMsgIDs[msgID] = true
				msg := &Message{
					ID:               msgID,
					HandoffFrom:      Provider(sm.HandoffFrom),
					HandoffTo:        Provider(sm.HandoffTo),
					autoHandoff:      sm.AutoHandoff,
					outcome:          agent.TurnOutcome(sm.Outcome),
					IsUser:           sm.IsUser,
					Text:             sm.Text,
					SentAt:           sm.SentAt,
					finishedAt:       sm.FinishedAt,
					WorkDuration:     sm.WorkDuration,
					backgroundRun:    sm.BackgroundRun,
					recovery:         cloneSavedTurnRecovery(sm.Recovery),
					Usage:            (*MessageUsage)(sm.Usage),
					CreatedPR:        (*PRBadge)(sm.CreatedPR),
					CI:               slices.Clone(sm.CI),
					timelineRecorded: sm.TimelineRecorded,
				}
				if len(sm.UsageSteps) > 0 {
					msg.UsageSteps = make([]UsageStep, len(sm.UsageSteps))
					for i, st := range sm.UsageSteps {
						msg.UsageSteps[i] = UsageStep(st)
					}
				}
				msg.restoreQuestions(sm.Questions)
				if len(sm.ChangedFiles) > 0 {
					paths := make([]string, 0, len(sm.ChangedFiles))
					files := make([]*DiffFile, 0, len(sm.ChangedFiles))
					for _, cf := range sm.ChangedFiles {
						paths = append(paths, cf.Path)
						files = append(files, &DiffFile{
							Name:       cf.Name,
							Path:       cf.Path,
							ChangeKind: cf.ChangeKind,
							Added:      cf.Added,
							Deleted:    cf.Deleted,
						})
					}
					msg.InlineDiff = &InlineDiffBlock{Paths: paths, Files: files}
				}
				for _, step := range sm.Plan {
					msg.PlanSteps = append(msg.PlanSteps, PlanStep(step))
				}
				for _, saved := range sm.Approvals {
					var state ApprovalState
					switch saved.Decision {
					case "approved":
						state = ApprovalApproved
					case "denied":
						state = ApprovalDenied
					case "cancelled":
						state = ApprovalCancelled
					default:
						continue
					}
					msg.Approvals = append(msg.Approvals, &ApprovalCard{
						ID: a.nextID("ap"), ToolID: saved.ToolID, Headline: saved.Headline, State: state,
					})
				}
				if len(sm.ReasoningSteps) > 0 {
					dur := sm.ReasoningDuration
					if dur == "" {
						dur = "1s"
					}
					msg.Reasoning = &ReasoningBlock{
						ID:       a.nextID("rs"),
						Duration: dur,
						Steps:    append([]string(nil), sm.ReasoningSteps...),
					}
				}
				if len(sm.Tools) > 0 {
					items := make([]*ToolCallItem, 0, len(sm.Tools))
					for _, ti := range sm.Tools {
						tiID := ti.ID
						if tiID == "" {
							tiID = a.nextID("tc")
							repairedIDs = true
						}
						items = append(items, &ToolCallItem{
							ID:         tiID,
							ParentID:   ti.ParentID,
							Kind:       ti.Kind,
							Action:     agent.ToolAction(ti.Action),
							Target:     ti.Target,
							Summary:    ti.Summary,
							command:    ti.Command,
							Failed:     ti.Failed,
							Approval:   ti.Approval,
							Label:      ti.Label,
							HookName:   ti.HookName,
							Meta:       ti.Meta,
							Detail:     ti.Detail,
							Images:     ti.Images,
							ExitCode:   ti.ExitCode,
							textOffset: ti.TextOffset,
						})
					}
					tg := &ToolCallGroup{
						ID:    a.nextID("tg"),
						Open:  false,
						Items: items,
					}
					updateToolGroupLabel(tg)
					msg.Tools = tg
				}
				// Migrate persisted Codex messages that still contain raw ::browser-complete
				// directives in their saved text into work-log status rows.
				if !msg.IsUser && prov == ProviderCodex && strings.Contains(msg.Text, "::") {
					if clean, dirs := agent.ExtractCodexDirectives(msg.Text); len(dirs) > 0 {
						msg.Text = clean
						for _, d := range dirs {
							if d.Title == "" {
								continue
							}
							if msg.Tools == nil {
								msg.Tools = &ToolCallGroup{ID: a.nextID("tg"), Open: false}
							}
							msg.Tools.Items = append(msg.Tools.Items, &ToolCallItem{
								ID:    a.nextID("st"),
								Kind:  "status",
								Label: d.Title,
							})
						}
						updateToolGroupLabel(msg.Tools)
					}
				}
				restoredMsgs = append(restoredMsgs, msg)
			}
			mode := agent.PermissionMode(st.ModeKey)
			if mode == "" {
				mode = agent.PermissionModeFromLegacyInt(agent.Provider(prov), st.Mode)
			} else {
				mode = reg.NormalizePermissionMode(agent.Provider(prov), mode)
			}
			thID := st.ID
			if thID == "" || seenThreadIDs[thID] {
				thID = a.nextID("th")
				repairedIDs = true
			}
			seenThreadIDs[thID] = true
			th := &Thread{
				ID:           thID,
				RepoID:       st.RepoID,
				Title:        st.Title,
				CustomTitle:  st.CustomTitle,
				Branch:       st.Branch,
				BaseBranch:   st.BaseBranch,
				WorktreePath: st.WorktreePath,
				Workspace:    wsMode,
				Provider:     prov,
				ModelID:      st.ModelID,
				Effort:       st.Effort,
				ServiceTier:  st.ServiceTier,
				ModelLabel:   lbl,
				SessionID:    st.SessionID,
				goal:         (*agent.Goal)(st.Goal),
				Unread:       st.Unread,
				Mode:         mode,
				Status:       StatusReady,
				ReviewNotes:  st.ReviewNotes,
				Pinned:       st.Pinned,
				IsDemo:       false,
				Messages:     restoredMsgs,

				HandoffSource:   st.HandoffSource,
				HandoffGoal:     st.HandoffGoal,
				ContextWindowID: st.ContextWindowID,
			}
			if st.LastActiveUnix > 0 {
				th.LastActiveAt = time.Unix(st.LastActiveUnix, 0)
			}
			if len(restoredMsgs) > 0 {
				if config.HasThreadMessagesFile(path, thID) {
					th.savedMsgFP = threadMessagesFingerprint(th)
				} else {
					// Legacy monolithic preferences.json still held inline messages;
					// trigger a one-time split migration into threads/<id>.json.
					repairedIDs = true
				}
			}
			a.Threads = append(a.Threads, th)
		}
		if a.StartupBehavior == 1 {
			a.resetChatPanesFresh()
		} else if p.ChatLayout == nil {
			a.resetChatPanes()
		} else {
			a.ActiveThreadID = ""
			a.restorePaneLayout(p.ChatLayout)
		}
	}
	if repairedIDs {
		a.savePreferences()
	}
	a.syncEngineRepos()
	a.syncDockBadge()
	a.Sync()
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
	if a != nil && a.Registry != nil {
		return a.Registry
	}
	return agent.DefaultRegistry()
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
	a.Plugins = mgr
	a.applyProxyConfigToSubsystems()
	if mgr != nil {
		mgr.SetOnUIDelta(func(pluginID string, delta sdui.NodeDelta) {
			a.handlePluginUIDelta(pluginID, delta)
		})
	}
	reg := a.providerRegistry()
	eng := a.ensureEngine()
	if eng != nil {
		if a.Registry != nil {
			eng.SetRegistry(a.Registry)
		}
		eng.SetPluginManager(mgr)
		eng.WatchRegistry()
	} else if mgr != nil {
		mgr.BindProviderRegistry(reg)
	}
	a.syncCatalogFromRegistry()
	a.RefreshPluginUI()
	a.unsubRegistry = reg.Subscribe(func() {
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

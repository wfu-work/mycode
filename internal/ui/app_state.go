package mycodeui

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core"
	"mycode/internal/git"
	"mycode/internal/pluginhost"
	"mycode/internal/process"
	"mycode/internal/remote"
	"mycode/internal/updater"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// AppFrameState groups the native MyGo window, reactive signal graph, UI layout
// anchors, transient toast/morph feedback, shutdown flags, and headless test sync.
type AppFrameState struct {
	Win             *mygo.Window
	windowActive    ui.Reader[bool]
	uiCtx           *ui.Context
	sig             appSignals
	viewState       uiViewStateStore
	rootEl          ui.Element
	chatWrapEl      ui.Element
	chatAreaBounds  ui.Rect
	pendingTabDrop  *tabDropAction
	pendingToast    string
	copiedUntil     map[string]time.Time // Key -> expiry for Arc UI inline Copy -> ✓ Copied morph
	confirmUntil    map[string]time.Time // Key -> expiry for Arc UI 2-step Confirm morph
	closing         atomic.Bool
	testMu          sync.Mutex
	deferSignalSync atomic.Bool
}

// AppLayoutState groups split chat panes, active thread navigation history, and
// outer split-panel layout dimensions and states.
type AppLayoutState struct {
	// Panes is the visual order of the leaves in chatLayout.
	Panes       []*ChatPane
	FocusedPane int
	chatLayout  *paneLayout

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
}

// AppStoreState groups domain workspace collections, the embedded core.Engine,
// preference persistence queues, attachment storage, and ID sequencing.
type AppStoreState struct {
	Repos           []Repo
	Threads         []*Thread
	Engine          *core.Engine
	engineMu        sync.Mutex
	engineBusUnsub  func()
	PrefsPath       string
	seq             int // ID generator counter (starts above seeded fixture IDs).
	persistMu       sync.Mutex
	historyCtx      context.Context
	cancelHistory   context.CancelFunc
	historyWG       sync.WaitGroup
	historyTouchSeq uint64
	persistWG       sync.WaitGroup
	persistJobs     []persistJob
	workspaceWriter *workspaceSaver
	attachmentDir   string
}

// AppAgentRuntimeState groups the live agent runner, provider registry, model
// catalogs, CLI/auth/update status, background runs, quota, voice, and sleep lock.
type AppAgentRuntimeState struct {
	Runner                  agent.Runner
	Registry                *agent.ProviderRegistry
	unsubRegistry           func()
	HookServer              *agent.HookServer
	background              backgroundRuntime
	ProviderModels          map[Provider][]agent.ModelChoice
	modelCatalogs           map[modelCatalogKey]*modelCatalog
	LastProvider            Provider
	DefaultModels           map[Provider]string
	DefaultEfforts          map[Provider]string
	DefaultModes            map[Provider]agent.PermissionMode
	LastBaseBranches        map[string]string
	EnabledAgents           map[Provider]bool
	CLIStatus               map[agent.Provider]agent.CLIStatus
	CLIAuth                 map[agent.Provider]agent.AuthStatus
	AgentUpdater            *agent.CLIUpdater
	AgentUpdates            map[Provider]*AgentUpdateEntry
	agentUpdateChecked      bool
	nextTurnAutoResumeCount int
	sleepInhibitor          *process.SleepInhibitor
	quota                   quotaState
	voice                   voiceInputState
}

// AppDiffReviewState groups diff layout, file previews, code review comments,
// pull requests, worktree overlaps, and agent handoff state.
type AppDiffReviewState struct {
	ShowDiff          bool
	DiffLayout        int // 0 Unified, 1 Split
	ActiveFileIdx     int
	PreviewFile       *DiffFile
	PreviewThreadID   string
	previewRev        uint64
	previewRequestSeq uint64
	cancelTurnPreview context.CancelFunc
	mdPreviewOverride map[string]bool
	review            reviewPanelState
	prs               prState
	checkouts         map[string]*checkoutBranches
	overlaps          overlapState
	diffRefreshWG     sync.WaitGroup
	liveRuntime       bool
	turnReview        turnReviewDialog
	rulesDialog       projectRuleDialog
	insights          insightDialog
	handoff           *handoffForm
	handoffOpen       *ui.Signal[bool]
}

// AppRenderCacheState groups the image lightbox, image/diagram/logo caches, and
// Markdown rendering context/options.
type AppRenderCacheState struct {
	LightboxImagePath      string
	viewer                 *imageViewer
	LightboxImages         []string
	LightboxIndex          int
	LightboxZoom           float32 // 0 = fit to viewport; >0 = explicit scale factor (0.25..4.0)
	lightboxImage          *cachedImage
	expandedImageGalleries map[string]bool
	imageCache             imageCache
	remoteImageCache       imageCache
	imagePendingMu         sync.Mutex
	imagePending           []func()
	imageFlushQueued       bool
	localImagesDirty       bool
	repoLogoCache          map[string]*repoLogoCacheEntry
	remoteImageClient      *http.Client
	renderingPane          *ChatPane
	renderingThread        *Thread
	renderingWorktreePath  string
	renderingMDOpts        *markdown.Options
	MarkdownOpts           markdown.Options
	ReasoningMDOpts        markdown.Options
	UserMDOpts             markdown.Options
	diagramCache           diagramCacheStore
}

// AppPluginState groups the PluginHost manager, SDUI state, and legacy migration state.
type AppPluginState struct {
	Plugins                   *pluginhost.Manager
	pluginUI                  pluginUIState
	PluginMigrationDismissed  bool
	legacyMigrationCandidates []LegacyAgentCandidate
}

// AppSettingsUIState groups onboarding, Settings & Plugin Center navigation,
// cached disk/CLI status probes, and Third-Party Licenses page signals.
type AppSettingsUIState struct {
	ShowOnboarding   bool
	OnboardingStep   int // 0 language, 1 agents
	ShowSettings     bool
	ShowPluginCenter bool
	SettingsSection  int
	SettingsSearch   string
	cacheSizeBytes   int64
	cacheSizeLoaded  bool
	cliStatus        process.CLIInstallStatus
	cliStatusLoaded  bool
	licFilterSig     *ui.Signal[int]
	licSearchSig     *ui.Signal[string]
	licExpandedSig   *ui.Signal[string]
}

// AppAppearanceState groups theme, locale, typography, font discovery, and
// installed external editor discovery/icons.
type AppAppearanceState struct {
	ThemeMode               int    // 0 follow system, 1 light, 2 dark
	LocaleOverride          string // BCP 47 tag (see i18n.Supported), or "" for system locale
	lastLocale              string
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
}

// AppUpdaterState groups desktop app version metadata and online updater state.
type AppUpdaterState struct {
	AppVersion        string
	Updater           *updater.Client
	Update            UpdateState
	DisableAutoUpdate bool
	SkippedVersion    string
}

// AppModalState groups floating context menus, pickers, and modal dialogs.
type AppModalState struct {
	CommandPalette  CommandPaletteState
	TabMenu         TabContextMenuState
	TopBarMenu      TopBarMenuState
	UsageModal      UsageModalState
	workflows       workflowPanel
	repoMenu        repoMenuState
	sessionMenu     sessionMenuState
	RenameTab       RenameTabState
	InlineTitleEdit InlineTitleEditState
	ConfirmDelete   ConfirmDeleteState
	CommitModal     CommitModalState
	CreateProject   CreateProjectModalState
	FolderImport    FolderImportModalState
	ModelPicker     ModelPickerState
	SimplePicker    SimplePickerState
	LangPicker      LangPickerState
	FontPicker      FontPickerState
	confirmQuitOpen bool
	forceQuitOnce   bool
}

// AppGeneralPrefs groups general workspace, editor, terminal, system, and proxy preferences.
type AppGeneralPrefs struct {
	WorkspaceName       string
	ExternalEditor      int    // 0 VS Code, 1 Cursor, 2 Zed, 3 Custom, -1 other installed editor
	ExternalEditorID    string // Canonical installed editor ID (e.g. "vscode", "goland", "antigravity", "custom")
	CustomEditorCmd     string
	TerminalShell       string
	TerminalPosition    string // "right" (default) or "bottom"
	ExternalTerminal    string
	MotionMode          int // 0 System, 1 Full, 2 Reduced
	CompactDensity      bool
	FloatingCanvas      bool
	WorktreeRoot        string
	DefaultBaseBranch   string
	RunSetupScript      bool
	TmuxPersist         bool
	HookPort            string
	HideHookOutput      bool
	ThinkingDisplayMode string // "concise" (default), "detailed", or "minimal"
	BackgroundRuns      bool
	RestartRecoveryMode int // 0 prompt, 1 auto-resume (max 1x), 2 off
	KeepInMenuBar       bool
	LaunchAtLogin       bool
	PreventSleep        bool
	StartupBehavior     int // 0 restore last layout, 1 fresh chat
	ConfirmOnQuit       bool
	DisableNextPrompt   bool
	ProxyMode           int // 0 system, 1 direct, 2 custom
	ProxyURL            string
	NoProxy             string
	customShellSelected bool
}

// AppNotificationState groups desktop alert preferences, quiet hours, and Dock badge state.
type AppNotificationState struct {
	NotifyApproval       bool
	NotifyComplete       bool
	NotifyError          bool
	NotifyOnlyBackground bool
	NotifySound          bool
	NotifyLevel          int // 0 Active banner, 1 Passive notification center
	NotifyHidePreview    bool
	NotifyQuietEnabled   bool
	NotifyQuietStart     string
	NotifyQuietEnd       string
	DockBadgeEnabled     bool
	DockBadgeScope       int // 0 unread tasks, 1 waiting approvals/questions, 2 unread+waiting
	DockBounce           bool
	lastDockBadge        string
	dockBadgeSynced      bool
	setDockBadgeFunc     func(string)
	dockBounceFunc       func(bool)
	notifyNowFunc        func() time.Time
	windowActiveOverride *bool
	notifyFunc           func(mygo.NotificationOptions)
}

// AppShortcutState groups customizable keyboard shortcut bindings and live recorder UI state.
type AppShortcutState struct {
	Shortcuts            map[string]string
	OnShortcutsChanged   func()
	shortcutRecordingID  string
	shortcutRecordError  string
	shortcutConflict     *shortcutConflictState
	shortcutCatFilter    int // 0 all, 1..5 category index
	shortcutModifiedOnly bool
}

// AppRemoteSyncState groups mobile LAN/Tailscale/Relay sync state.
type AppRemoteSyncState struct {
	MobileSyncEnabled bool
	// MobileSyncNetwork is "" (auto: relay -> custom -> tailscale -> lan), "relay", "custom", "tailscale", or "lan".
	MobileSyncNetwork string
	MobileQRModalOpen bool
	CustomSyncURL     string
	RelayEnabled      bool
	RelayURL          string
	RelaySecret       string
	RelayHostID       string
	RelayPairCode     string
	RelayOAuthPending bool
	relayOAuthMu      sync.Mutex
	relayOAuthCancel  context.CancelFunc
	remote            remoteSyncState
}

// AppSidebarState groups sidebar search, status filters, sorting, and section collapse state.
type AppSidebarState struct {
	SidebarSearchOpen        bool
	SearchQuery              string
	StatusFilter             int // 0 All, 1 Waiting, 2 Running
	PinnedSectionCollapsed   bool
	ProjectsSectionCollapsed bool
	ChatsSectionCollapsed    bool
	ProjectSort              string // "", "name", "recent"
	ProjectDisplay           string // "", "flat"
	ProjectFilterID          string // "", or specific Repo.ID
	RepoCollapsed            map[string]bool
	WorktreeCardCollapsed    map[string]bool // Collapses a worktree node and its nested agent sessions
	TimeGroupCollapsed       map[string]bool // Collapses date/time buckets in time-sorted sidebar views
	PluginSectionCollapsed   map[string]bool // Collapses plugin-contributed sidebar sections by section ID
	sidebarScroll            *ui.ScrollState
}

// AppHostHooks groups OS/host callbacks and deterministic headless test seams.
type AppHostHooks struct {
	// OnLocaleChanged notifies the desktop host (e.g. main.go menu bar) when
	// the active UI locale changes from anywhere in the UI.
	OnLocaleChanged           func(locale string)
	OnKeepInMenuBarChange     func(bool)
	stageUpdateFunc           func(archivePath, version, execPath string) (*updater.StagedUpdate, error)
	applyUpdateFunc           func(*updater.StagedUpdate) error
	quitAppFunc               func()
	openURLFunc               func(string)
	pickFilesFunc             func() ([]string, error)
	pickFolderAttachmentsFunc func() ([]string, error)
	pickFolderFunc            func() (string, error)
	pickPluginArchiveFunc     func() (string, error)
	saveFileFunc              func(defaultName string) (string, error)
	openExternalTermFunc      func(termID, dir string) error
	setLaunchAtLoginFunc      func(enabled bool) error
	cliInstallStatusFunc      func() process.CLIInstallStatus
	installCLIFunc            func() (string, error)
	uninstallCLIFunc          func() error
	reconcileSessionFunc      func(context.Context, agent.ReconcileRequest) (agent.ReconcileResult, bool)
	detectDevicesFunc         func() []detectedDevice
	listFontFamiliesFunc      func() []ui.FontFamily
	discoverEditorsFunc       func() []git.InstalledEditor
	openInstalledEditorFunc   func(ed git.InstalledEditor, path string) error
	openEditorFileFunc        func(editorIdx int, path string, line, col int)
	revealFileFunc            func(path string)
	nowFunc                   func() time.Time
	// tailscaleDetect probes the system tailscale CLI for the given listen port.
	// Nil in headless tests (EnableLiveRuntime installs the real probe).
	tailscaleDetect func(port string) remote.TailscaleStatus
	// openTerminal and openAgentTerminal create real libghostty-vt PTYs on
	// demand; tests disable both to stay deterministic and headless.
	openTerminal      func(dir string, env []string) (*terminal.Terminal, error)
	openAgentTerminal func(dir string, command []string, env []string) (*terminal.Terminal, error)
	onDiffRefreshDone func()
}

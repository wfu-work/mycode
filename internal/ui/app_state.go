package mycodeui

import (
	"context"
	"sync"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/git"
	"mycode/internal/process"
	"mycode/internal/remote"
	"mycode/internal/sshremote"
	"mycode/internal/updater"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// AppModalState groups floating context menus, pickers, and modal dialogs.
type AppModalState struct {
	CommandPalette  CommandPaletteState
	TabMenu         TabContextMenuState
	TopBarMenu      TopBarMenuState
	UsageModal      UsageModalState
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
	BackgroundRuns      bool
	RestartRecoveryMode int // 0 prompt, 1 auto-resume (max 1x), 2 off
	KeepInMenuBar       bool
	LaunchAtLogin       bool
	PreventSleep        bool
	StartupBehavior     int // 0 restore last layout, 1 fresh chat
	ConfirmOnQuit       bool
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

// AppRemoteSyncState groups mobile LAN/Tailscale/Relay sync and SSH remote server state.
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
	SSHServers        []config.SavedSSHServer
	sshTunnels        *sshremote.TunnelManager
	sshProbeStatus    map[string]string
	sshAddHostInput   string
	sshAddHostSig     *ui.Signal[string]
	sshConfigPath     string
	sshProbeFunc      func(context.Context, sshremote.Server) sshremote.RemoteProbe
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
}

// AppHostHooks groups OS/host callbacks and deterministic headless test seams.
type AppHostHooks struct {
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

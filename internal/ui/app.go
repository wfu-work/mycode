package mycodeui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/git"
	"mycode/internal/i18n"
	"mycode/internal/pluginhost"
	"mycode/internal/remote"
	"mycode/internal/updater"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const defaultSidebarWidth = 260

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

	// Floating right-click context menus, command palette, modals, and composer dropdown pickers.
	CommandPalette    CommandPaletteState
	TabMenu           TabContextMenuState
	repoMenu          repoMenuState
	sessionMenu       sessionMenuState
	RenameTab         RenameTabState
	ConfirmDelete     ConfirmDeleteState
	removingWorktrees map[string]bool
	CommitModal       CommitModalState
	NewWorktree       NewWorktreeModalState
	FolderImport      FolderImportModalState
	ModelPicker       ModelPickerState
	SimplePicker      SimplePickerState
	LangPicker        LangPickerState
	FontPicker        FontPickerState

	// Online software updater state, version metadata, and test hooks.
	AppVersion            string
	Updater               *updater.Client
	Update                UpdateState
	DisableAutoUpdate     bool
	SkippedVersion        string
	stageUpdateFunc       func(archivePath, version, execPath string) (*updater.StagedUpdate, error)
	applyUpdateFunc       func(*updater.StagedUpdate) error
	quitAppFunc           func()
	openURLFunc           func(string)
	attachmentDir         string
	pickFilesFunc         func() ([]string, error)
	pickPluginArchiveFunc func() (string, error)

	// OnLocaleChanged notifies the desktop host (e.g. main.go menu bar) when
	// the active UI locale changes from anywhere in the UI.
	OnLocaleChanged func(locale string)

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
	SidebarWidth  float32
	SidebarHidden bool
	DiffWidth     float32
	prs           prState
	overlaps      overlapState
	ShowDiff      bool
	DiffLayout    int // 0 Unified, 1 Split

	// Theme override: 0 follow system, 1 light, 2 dark.
	ThemeMode int

	// Typography preferences: base body size (11..18, default 13) and optional
	// custom primary UI / monospace font families ("" = MyCode defaults).
	FontSize             int
	UIFont               string
	MonoFont             string
	fontFamiliesMu       sync.Mutex
	fontFamilies         []ui.FontFamily
	fontFamiliesLoaded   bool
	fontFamiliesLoading  bool
	listFontFamiliesFunc func() []ui.FontFamily

	// LocaleOverride selects a supported BCP 47 language (see i18n.Supported),
	// or "" to follow the system/window locale reported by MyGo.
	LocaleOverride string

	// First-launch onboarding wizard state and enabled local CLI agents.
	ShowOnboarding bool
	OnboardingStep int // 0 language, 1 agents
	EnabledAgents  map[Provider]bool
	PrefsPath      string

	// Settings page state & user preferences.
	ShowSettings          bool
	SettingsSection       int
	SettingsSearch        string
	WorkspaceName         string
	ExternalEditor        int // 0 VS Code, 1 Cursor, 2 Zed
	CompactDensity        bool
	WorktreeRoot          string
	DefaultBaseBranch     string
	RunSetupScript        bool
	TmuxPersist           bool
	NotifyApproval        bool
	NotifyComplete        bool
	HookPort              string
	HideHookOutput        bool
	BackgroundRuns        bool
	KeepInMenuBar         bool
	OnKeepInMenuBarChange func(bool)
	MobileSyncEnabled     bool
	// MobileSyncNetwork is "" (auto: relay -> custom -> tailscale -> lan), "relay", "custom", "tailscale", or "lan".
	MobileSyncNetwork         string
	MobileQRModalOpen         bool
	CustomSyncURL             string
	RelayEnabled              bool
	RelayURL                  string
	RelaySecret               string
	RelayHostID               string
	RelayPairCode             string
	RelayOAuthPending         bool
	relayOAuthMu              sync.Mutex
	relayOAuthCancel          context.CancelFunc
	PluginMigrationDismissed  bool
	legacyMigrationCandidates []LegacyAgentCandidate

	// Sidebar filters & per-section / per-repo / per-worktree collapse state.
	SearchQuery              string
	StatusFilter             int // 0 All, 1 Waiting, 2 Running
	PinnedSectionCollapsed   bool
	ProjectsSectionCollapsed bool
	ChatsSectionCollapsed    bool
	RepoCollapsed            map[string]bool
	WorktreeCardCollapsed    map[string]bool // Collapses a worktree node and its nested agent sessions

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
	lightboxImage         *cachedImage
	remoteImageClient     *http.Client
	renderingPane         *ChatPane
	renderingThread       *Thread
	renderingWorktreePath string
	renderingMDOpts       *markdown.Options
	openEditorFileFunc    func(editorIdx int, path string, line, col int)
	revealFileFunc        func(path string)
	notifyFunc            func(mygo.NotificationOptions)
	MarkdownOpts          markdown.Options
	ReasoningMDOpts       markdown.Options
	UserMDOpts            markdown.Options
	diagramCache          diagramCacheStore

	// Live local agent runtime & plugin host (nil in deterministic UI-only tests).
	Runner        agent.Runner
	Registry      *agent.ProviderRegistry
	Plugins       *pluginhost.Manager
	pluginUI      pluginUIState
	unsubRegistry func()
	background    backgroundRuntime
	HookServer    *agent.HookServer
	CLIStatus     map[agent.Provider]agent.CLIStatus
	CLIAuth       map[agent.Provider]agent.AuthStatus
	AgentUpdater  *agent.CLIUpdater
	remote        remoteSyncState
	// tailscaleDetect probes the system tailscale CLI for the given listen
	// port. Nil in headless tests (EnableLiveRuntime installs the real probe)
	// so unit tests never exec external binaries.
	tailscaleDetect    func(port string) remote.TailscaleStatus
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

	// openTerminal and openAgentTerminal create real libghostty-vt PTYs on
	// demand; tests disable both to stay deterministic and headless.
	openTerminal      func(dir string, env []string) (*terminal.Terminal, error)
	openAgentTerminal func(dir string, command []string, env []string) (*terminal.Terminal, error)
	onDiffRefreshDone func()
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
			ProviderOpenCode:    true,
			ProviderHermes:      true,
			ProviderZCode:       true,
			ProviderPi:          true,
			ProviderMiMoCode:    true,
			ProviderKimi:        true,
			ProviderDSH:         true,
			ProviderDroid:       true,
			ProviderOhMyPi:      true,
			ProviderCodeBuddy:   true,
			ProviderCursor:      true,
			ProviderCopilot:     true,
			ProviderQwen:        true,
			ProviderKiro:        true,
			ProviderCline:       true,
		},
		ProviderModels: map[Provider][]agent.ModelChoice{
			ProviderClaude:      agent.DefaultModels(agent.ProviderClaude),
			ProviderCodex:       agent.DefaultModels(agent.ProviderCodex),
			ProviderAntigravity: agent.DefaultModels(agent.ProviderAntigravity),
			ProviderOpenCode:    agent.DefaultModels(agent.ProviderOpenCode),
			ProviderHermes:      agent.DefaultModels(agent.ProviderHermes),
			ProviderZCode:       agent.DefaultModels(agent.ProviderZCode),
			ProviderPi:          agent.DefaultModels(agent.ProviderPi),
			ProviderGrok:        agent.DefaultModels(agent.ProviderGrok),
			ProviderMiMoCode:    agent.DefaultModels(agent.ProviderMiMoCode),
			ProviderKimi:        agent.DefaultModels(agent.ProviderKimi),
			ProviderDSH:         agent.DefaultModels(agent.ProviderDSH),
			ProviderDroid:       agent.DefaultModels(agent.ProviderDroid),
			ProviderOhMyPi:      agent.DefaultModels(agent.ProviderOhMyPi),
			ProviderCodeBuddy:   agent.DefaultModels(agent.ProviderCodeBuddy),
			ProviderCursor:      agent.DefaultModels(agent.ProviderCursor),
			ProviderCopilot:     agent.DefaultModels(agent.ProviderCopilot),
			ProviderQwen:        agent.DefaultModels(agent.ProviderQwen),
			ProviderKiro:        agent.DefaultModels(agent.ProviderKiro),
			ProviderCline:       agent.DefaultModels(agent.ProviderCline),
		},
		DefaultModels:         map[Provider]string{},
		DefaultEfforts:        map[Provider]string{},
		DefaultModes:          map[Provider]agent.PermissionMode{},
		LastBaseBranches:      map[string]string{},
		WorktreeCardCollapsed: map[string]bool{},
		AgentUpdates:          map[Provider]*AgentUpdateEntry{},
		WorkspaceName:         "MyCode Workspace",
		FontSize:              config.DefaultFontSize,
		WorktreeRoot:          "~/.worktrees",
		DefaultBaseBranch:     "main",
		RunSetupScript:        true,
		NotifyApproval:        true,
		NotifyComplete:        true,
		HookPort:              "54912",
		BackgroundRuns:        true,
		KeepInMenuBar:         true,
		MobileSyncEnabled:     true,
	}
	a.chatLayout = &paneLayout{pane: a.Panes[0]}
	a.openTerminal = a.defaultOpenTerminal
	a.openAgentTerminal = a.defaultOpenAgentTerminal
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
	a.ThemeMode = p.ThemeMode
	a.CompactDensity = p.CompactDensity
	a.SidebarHidden = p.Sidebar.Hidden
	a.PinnedSectionCollapsed = p.Sidebar.PinnedCollapsed
	a.ProjectsSectionCollapsed = p.Sidebar.ProjectsCollapsed
	a.ChatsSectionCollapsed = p.Sidebar.ChatsCollapsed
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
	a.HookPort = p.HookPort
	a.HideHookOutput = p.HideHookOutput
	a.DisableAutoUpdate = p.DisableAutoUpdate
	a.SkippedVersion = p.SkippedVersion
	a.BackgroundRuns = p.BackgroundRuns == nil || *p.BackgroundRuns
	a.KeepInMenuBar = p.KeepInMenuBarOn()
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
	for _, model := range a.providerCatalog() {
		if slices.Contains(p.QuotaAgents, string(model.Provider)) && agent.SupportsQuota(agent.Provider(model.Provider)) {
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
			a.DefaultModes[prov] = agent.NormalizePermissionMode(agent.Provider(prov), agent.PermissionMode(v))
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
			a.Repos = append(a.Repos, Repo{
				ID:         repoID,
				Name:       sr.Name,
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
				lbl = modelLabelFor(prov)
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
					WorkDuration:     sm.WorkDuration,
					backgroundRun:    sm.BackgroundRun,
					Usage:            (*MessageUsage)(sm.Usage),
					CreatedPR:        (*PRBadge)(sm.CreatedPR),
					CI:               slices.Clone(sm.CI),
					timelineRecorded: sm.TimelineRecorded,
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
				mode = agent.NormalizePermissionMode(agent.Provider(prov), mode)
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
		if p.ChatLayout == nil {
			a.resetChatPanes()
		} else {
			a.ActiveThreadID = ""
			a.restorePaneLayout(p.ChatLayout)
		}
	}
	if repairedIDs {
		a.savePreferences()
	}
	a.Sync()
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

// WorkspaceSnapshot returns a sanitized read-only snapshot of registered repos
// for PluginHost reverse workspace callbacks without touching UI state off-thread.
func (a *App) WorkspaceSnapshot(ctx context.Context) (*plugin.WorkspaceSnapshot, error) {
	var snap *plugin.WorkspaceSnapshot
	build := func() {
		repos := make([]plugin.RepoSummary, 0, len(a.Repos))
		for _, r := range a.Repos {
			if r.IsDemo {
				continue
			}
			repos = append(repos, plugin.RepoSummary{
				ID:         r.ID,
				Name:       r.Name,
				Path:       r.Path,
				BaseBranch: r.BaseBranch,
				NonGit:     r.NonGit,
			})
		}
		snap = &plugin.WorkspaceSnapshot{Repos: repos}
	}
	if a.Win != nil {
		if err := a.runOnUISync(ctx, false, build); err != nil {
			return nil, err
		}
		return snap, nil
	}
	build()
	return snap, nil
}

// AttachPluginManager binds a desktop PluginHost Manager to this App's
// ProviderRegistry and reacts to live plugin installs/enables/disables/uninstalls.
func (a *App) AttachPluginManager(mgr *pluginhost.Manager) {
	if a.unsubRegistry != nil {
		a.unsubRegistry()
		a.unsubRegistry = nil
	}
	a.Plugins = mgr
	reg := a.providerRegistry()
	if mgr != nil {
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

func (a *App) enqueuePersist(fn func()) {
	if a.Win == nil {
		fn()
		return
	}
	a.persistWG.Add(1)
	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	a.persistJobs = append(a.persistJobs, fn)
	if len(a.persistJobs) == 1 {
		go a.drainPersistence()
	}
}

func (a *App) drainPersistence() {
	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	for len(a.persistJobs) > 0 {
		job := a.persistJobs[0]
		a.persistMu.Unlock()
		job()
		a.persistMu.Lock()
		a.persistJobs[0] = nil
		a.persistJobs = a.persistJobs[1:]
		a.persistWG.Done()
	}
}

func savedMessagesStart(th *Thread) int {
	start := max(0, len(th.Messages)-60)
	for i, message := range th.Messages[:start] {
		if message.backgroundRun != nil {
			return max(0, i-1)
		}
	}
	if start > 0 && th.Messages[start].backgroundRun != nil {
		return start - 1
	}
	return start
}

func buildSavedMessages(th *Thread) []config.SavedMessage {
	if th == nil || len(th.Messages) == 0 {
		return nil
	}
	start := savedMessagesStart(th)
	savedMsgs := make([]config.SavedMessage, 0, len(th.Messages)-start)
	for _, m := range th.Messages[start:] {
		sm := config.SavedMessage{
			ID:               m.ID,
			HandoffFrom:      string(m.HandoffFrom),
			HandoffTo:        string(m.HandoffTo),
			AutoHandoff:      m.autoHandoff,
			Outcome:          string(m.outcome),
			IsUser:           m.IsUser,
			Text:             m.Text,
			WorkDuration:     m.WorkDuration,
			BackgroundRun:    m.backgroundRun,
			Questions:        m.savedQuestions(),
			Usage:            (*config.SavedUsage)(m.Usage),
			CreatedPR:        (*config.SavedPRBadge)(m.CreatedPR),
			CI:               slices.Clone(m.CI),
			TimelineRecorded: m.timelineRecorded,
		}
		if m.InlineDiff != nil {
			for _, f := range inlineDiffFiles(th, m.InlineDiff) {
				sm.ChangedFiles = append(sm.ChangedFiles, config.SavedChangedFile{
					Name:       f.Name,
					Path:       f.Path,
					ChangeKind: f.ChangeKind,
					Added:      f.Added,
					Deleted:    f.Deleted,
				})
			}
		}
		for _, step := range m.PlanSteps {
			sm.Plan = append(sm.Plan, config.SavedPlanStep(step))
		}
		for _, ap := range m.Approvals {
			var decision string
			switch ap.State {
			case ApprovalApproved:
				decision = "approved"
			case ApprovalDenied:
				decision = "denied"
			case ApprovalCancelled:
				decision = "cancelled"
			default:
				continue
			}
			sm.Approvals = append(sm.Approvals, config.SavedApproval{
				ToolID: ap.ToolID, Headline: ap.Headline, Decision: decision,
			})
		}
		if m.Reasoning != nil && len(m.Reasoning.Steps) > 0 {
			sm.ReasoningDuration = m.Reasoning.Duration
			sm.ReasoningSteps = append([]string(nil), m.Reasoning.Steps...)
		}
		if m.Tools != nil && len(m.Tools.Items) > 0 {
			for _, it := range m.Tools.Items {
				sm.Tools = append(sm.Tools, config.SavedToolItem{
					ID:         it.ID,
					ParentID:   it.ParentID,
					Kind:       it.Kind,
					Action:     string(it.Action),
					Target:     it.Target,
					Summary:    it.Summary,
					Command:    it.command,
					Failed:     it.Failed,
					Approval:   it.Approval,
					Label:      it.Label,
					HookName:   it.HookName,
					Meta:       it.Meta,
					Detail:     truncateRunes(it.Detail, 6000),
					Images:     it.Images,
					ExitCode:   it.ExitCode,
					TextOffset: it.textOffset,
				})
			}
		}
		savedMsgs = append(savedMsgs, sm)
	}
	return savedMsgs
}

func threadMessagesFingerprint(th *Thread) string {
	if th == nil || len(th.Messages) == 0 {
		return ""
	}
	h := sha256.New()
	writeSep := func(s string) {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	start := savedMessagesStart(th)
	for _, m := range th.Messages[start:] {
		writeSep(m.ID)
		if m.IsUser {
			writeSep("u")
		} else {
			writeSep("a")
		}
		writeSep(m.Text)
		writeSep(string(m.HandoffFrom))
		writeSep(string(m.HandoffTo))
		if m.autoHandoff {
			writeSep("auto-handoff")
		}
		writeSep(string(m.outcome))
		if data := m.savedQuestions(); len(data) > 0 {
			writeSep(string(data))
		}
		if m.timelineRecorded {
			writeSep("timeline")
		}
		writeSep(m.WorkDuration)
		if m.backgroundRun != nil {
			writeSep(m.backgroundRun.ID)
		}
		if m.Usage != nil {
			writeSep(fmt.Sprintf("%d:%d:%d:%d:%d:%.6f",
				m.Usage.InputTokens, m.Usage.OutputTokens, m.Usage.CachedTokens, m.Usage.ThinkingTokens, m.Usage.TotalTokens, m.Usage.CostUSD))
		}
		for _, check := range m.CI {
			writeSep(strconv.FormatInt(check.Started, 10))
			writeSep(check.Branch)
			writeSep(check.Head)
			writeSep(check.URL)
			writeSep(check.Result)
		}
		if m.CreatedPR != nil {
			writeSep(m.CreatedPR.Repo + "#" + m.CreatedPR.Number + ":" + m.CreatedPR.Title + ":" + m.CreatedPR.URL)
		}
		if m.InlineDiff != nil {
			for _, f := range inlineDiffFiles(th, m.InlineDiff) {
				writeSep(fmt.Sprintf("cf:%s:%s:%d:%d", f.Path, f.ChangeKind, f.Added, f.Deleted))
			}
		}
		for _, step := range m.PlanSteps {
			writeSep("pl:" + step.Title + ":" + step.Status)
		}
		for _, ap := range m.Approvals {
			writeSep(fmt.Sprintf("ap:%s:%s:%d", ap.ToolID, ap.Headline, ap.State))
		}
		if m.Reasoning != nil {
			writeSep(m.Reasoning.Duration)
			for _, st := range m.Reasoning.Steps {
				writeSep(st)
			}
		}
		if m.Tools != nil {
			for _, it := range m.Tools.Items {
				code := ""
				if it.ExitCode != nil {
					code = strconv.Itoa(*it.ExitCode)
				}
				writeSep(fmt.Sprintf("tc:%s:%s:%s:%s:%s:%s:%s:%t:%s:%s:%s:%s:%s:%d",
					it.ID, it.ParentID, it.Kind, it.Action, it.Target, it.Summary, it.command, it.Failed, it.Approval, it.Label, it.Meta, code, truncateRunes(it.Detail, 6000), it.textOffset))
				writeSep(it.HookName)
				for _, path := range it.Images {
					writeSep("img:" + path)
				}
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (a *App) savePreferences() {
	a.savePreferencesAfter(nil)
}

func (a *App) savePreferencesAfter(onSaved func(error)) {
	if a.PrefsPath == "" {
		if onSaved != nil {
			onSaved(errors.New("MyCode preferences path is unavailable"))
		}
		return
	}
	var enabled, quotaAgents []string
	seenEnabled := make(map[string]bool, len(a.EnabledAgents))
	for _, m := range a.providerCatalog() {
		if a.EnabledAgents[m.Provider] {
			id := string(m.Provider)
			enabled = append(enabled, id)
			seenEnabled[id] = true
		}
		if a.quota.tracked[m.Provider] {
			quotaAgents = append(quotaAgents, string(m.Provider))
		}
	}
	// Preserve legacy migrated agent selections even before their plugins are installed.
	for _, mig := range agent.OfficialMigratedAgents() {
		id := string(mig.Provider)
		if !seenEnabled[id] && a.EnabledAgents[Provider(id)] {
			enabled = append(enabled, id)
			seenEnabled[id] = true
		}
	}
	sidebar := config.SavedSidebar{
		Hidden:            a.SidebarHidden,
		PinnedCollapsed:   a.PinnedSectionCollapsed,
		ProjectsCollapsed: a.ProjectsSectionCollapsed,
		ChatsCollapsed:    a.ChatsSectionCollapsed,
	}
	// Snapshot only live groups. The background writer must not share mutable UI maps.
	var savedRepos []config.SavedRepo
	for _, r := range a.Repos {
		if r.IsDemo {
			continue
		}
		if a.RepoCollapsed[r.ID] {
			if sidebar.CollapsedRepos == nil {
				sidebar.CollapsedRepos = make(map[string]bool)
			}
			sidebar.CollapsedRepos[r.ID] = true
		}
		savedRepos = append(savedRepos, config.SavedRepo{
			ID:         r.ID,
			Name:       r.Name,
			Path:       r.Path,
			BaseBranch: r.BaseBranch,
			NonGit:     r.NonGit,
			SubRepos:   slices.Clone(r.SubRepos),
			RemoteHost: r.RemoteHost,
			RemoteSlug: r.RemoteSlug,
			AvatarPath: r.AvatarPath,
		})
	}

	type dirtyThreadWrite struct {
		id   string
		msgs []config.SavedMessage
	}
	var (
		savedThreads []config.SavedThread
		dirtyWrites  []dirtyThreadWrite
		activeIDs    = make(map[string]bool, len(a.Threads))
	)
	for _, th := range a.Threads {
		if th.IsDemo {
			continue
		}
		activeIDs[th.ID] = true
		if len(a.WorktreeCardCollapsed) > 0 && !th.isQuickChat() {
			key := worktreeGroupKey(th)
			if a.WorktreeCardCollapsed[key] {
				if sidebar.CollapsedWorktrees == nil {
					sidebar.CollapsedWorktrees = make(map[string]bool)
				}
				sidebar.CollapsedWorktrees[key] = true
			}
		}
		fp := threadMessagesFingerprint(th)
		if fp != th.savedMsgFP {
			th.savedMsgFP = fp
			dirtyWrites = append(dirtyWrites, dirtyThreadWrite{
				id:   th.ID,
				msgs: buildSavedMessages(th),
			})
		}
		savedThreads = append(savedThreads, config.SavedThread{
			ID:           th.ID,
			RepoID:       th.RepoID,
			Title:        th.Title,
			CustomTitle:  th.CustomTitle,
			Branch:       th.Branch,
			BaseBranch:   th.BaseBranch,
			WorktreePath: th.WorktreePath,
			Workspace:    string(th.workspaceMode()),
			Provider:     string(th.Provider),
			ModelID:      th.ModelID,
			Effort:       th.Effort,
			ServiceTier:  th.ServiceTier,
			ModelLabel:   th.ModelLabel,
			SessionID:    th.SessionID,
			Goal:         (*config.SavedGoal)(th.goal),
			Unread:       th.Unread,
			ModeKey:      string(agent.NormalizePermissionMode(agent.Provider(th.Provider), th.Mode)),
			Pinned:       th.Pinned,
			ReviewNotes:  slices.Clone(th.ReviewNotes),

			HandoffSource:   th.HandoffSource,
			HandoffGoal:     th.HandoffGoal,
			ContextWindowID: th.ContextWindowID,
		})
	}
	var defaultModels map[string]string
	for k, v := range a.DefaultModels {
		if v != "" {
			if defaultModels == nil {
				defaultModels = make(map[string]string, len(a.DefaultModels))
			}
			defaultModels[string(k)] = v
		}
	}
	var defaultEfforts map[string]string
	for k, v := range a.DefaultEfforts {
		if v != "" {
			if defaultEfforts == nil {
				defaultEfforts = make(map[string]string, len(a.DefaultEfforts))
			}
			defaultEfforts[string(k)] = v
		}
	}
	var defaultModes map[string]string
	for k, v := range a.DefaultModes {
		if k != "" && v != "" {
			if defaultModes == nil {
				defaultModes = make(map[string]string, len(a.DefaultModes))
			}
			defaultModes[string(k)] = string(agent.NormalizePermissionMode(agent.Provider(k), v))
		}
	}
	var lastBaseBranches map[string]string
	if len(a.LastBaseBranches) > 0 {
		lastBaseBranches = make(map[string]string, len(a.LastBaseBranches))
		for k, v := range a.LastBaseBranches {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				lastBaseBranches[k] = strings.TrimSpace(v)
			}
		}
	}
	prefsPath := a.PrefsPath
	backgroundRuns := a.BackgroundRuns
	keepInMenuBar := a.KeepInMenuBar
	mobileSyncOn := a.MobileSyncEnabled
	indexPrefs := config.Preferences{
		Onboarded:                !a.ShowOnboarding,
		Locale:                   a.LocaleOverride,
		EnabledAgents:            enabled,
		QuotaAgents:              quotaAgents,
		LastProvider:             string(a.LastProvider),
		DefaultModels:            defaultModels,
		DefaultEfforts:           defaultEfforts,
		DefaultModes:             defaultModes,
		LastBaseBranches:         lastBaseBranches,
		Repos:                    savedRepos,
		Threads:                  savedThreads,
		ChatLayout:               a.savePaneLayout(a.chatLayout, activeIDs),
		Sidebar:                  sidebar,
		WorkspaceName:            a.WorkspaceName,
		ExternalEditor:           a.ExternalEditor,
		ThemeMode:                a.ThemeMode,
		CompactDensity:           a.CompactDensity,
		DiffLayout:               a.DiffLayout,
		FontSize:                 a.EffectiveFontSize(),
		UIFont:                   strings.TrimSpace(a.UIFont),
		MonoFont:                 strings.TrimSpace(a.MonoFont),
		WorktreeRoot:             a.WorktreeRoot,
		BaseBranch:               a.DefaultBaseBranch,
		RunSetupScript:           a.RunSetupScript,
		TmuxPersist:              a.TmuxPersist,
		NotifyApproval:           a.NotifyApproval,
		NotifyComplete:           a.NotifyComplete,
		HookPort:                 a.HookPort,
		HideHookOutput:           a.HideHookOutput,
		DisableAutoUpdate:        a.DisableAutoUpdate,
		SkippedVersion:           a.SkippedVersion,
		BackgroundRuns:           &backgroundRuns,
		KeepInMenuBar:            &keepInMenuBar,
		MobileSyncEnabled:        &mobileSyncOn,
		MobileSyncNetwork:        a.MobileSyncNetwork,
		CustomSyncURL:            strings.TrimSpace(a.CustomSyncURL),
		RelayEnabled:             a.RelayEnabled,
		RelayURL:                 strings.TrimSpace(a.RelayURL),
		RelayHostID:              strings.TrimSpace(a.RelayHostID),
		PluginMigrationDismissed: a.PluginMigrationDismissed,
	}

	a.enqueuePersist(func() {
		// Crash-safe ordering: write dirty thread files first so legacy migration
		// never strips inline messages from preferences.json before threads/<id>.json
		// exists, then update the lightweight index, and prune orphans last.
		var err error
		for _, dw := range dirtyWrites {
			err = errors.Join(err, config.SaveThreadMessages(prefsPath, dw.id, dw.msgs))
		}
		err = errors.Join(err, config.SaveIndex(prefsPath, indexPrefs))
		_ = config.PruneOrphanThreadFiles(prefsPath, activeIDs)
		if onSaved != nil {
			onSaved(err)
		}
	})
}

// SavePreferences persists the current user preferences to disk when configured.
func (a *App) SavePreferences() {
	a.savePreferences()
}

// SetKeepInMenuBar toggles desktop menu bar icon visibility and background
// residency when closing the main window, persisting the choice immediately.
func (a *App) SetKeepInMenuBar(on bool) {
	a.KeepInMenuBar = on
	a.savePreferences()
	if a.OnKeepInMenuBarChange != nil {
		a.OnKeepInMenuBarChange(on)
	}
	a.markSettings()
}

// TraySnapshot summarizes live workspace, agent, and mobile sync status for the
// desktop menu bar flyout and tray context menu.
type TraySnapshot struct {
	WorkspaceName    string
	Locale           string
	ThemeMode        int
	RunningThreads   int
	WaitingApprovals int
	TotalThreads     int
	RemoteRunning    bool
	PairedDevices    int
	PairingURL       string
	PairingCode      string
	RelayEnabled     bool
	RelayStatus      remote.RelayStatus
}

// TrayStats returns a live point-in-time snapshot of MyCode status for the
// desktop tray flyout. Call on the UI thread (inside Win.Update).
func (a *App) TrayStats() TraySnapshot {
	snap := TraySnapshot{
		WorkspaceName: strings.TrimSpace(a.WorkspaceName),
		Locale:        a.LocaleOverride,
		ThemeMode:     a.ThemeMode,
		TotalThreads:  len(a.Threads),
		RemoteRunning: a.RemoteRunning(),
		PairedDevices: a.RemotePairedDeviceCount(),
		PairingURL:    a.RemotePairingURL(),
		PairingCode:   a.RemotePairingCode(),
		RelayEnabled:  a.RelayEnabled,
		RelayStatus:   a.RemoteRelayStatus(),
	}
	if snap.WorkspaceName == "" {
		snap.WorkspaceName = "MyCode"
	}
	for _, th := range a.Threads {
		if th == nil {
			continue
		}
		if th.Status == StatusRunning {
			snap.RunningThreads++
		}
		if th.Status == StatusWaiting {
			snap.WaitingApprovals++
			continue
		}
		hasPending := false
		for _, m := range th.Messages {
			if m == nil {
				continue
			}
			for _, ap := range m.Approvals {
				if ap != nil && ap.State != ApprovalApproved && ap.State != ApprovalDenied && ap.State != ApprovalCancelled {
					hasPending = true
					break
				}
			}
			if hasPending {
				break
			}
		}
		if hasPending {
			snap.WaitingApprovals++
		}
	}
	return snap
}

// OpenSettings toggles or opens the Arc-styled Settings page.
func (a *App) OpenSettings() {
	a.ShowOnboarding = false
	a.LangPicker.Open = false
	a.closeRepoMenu()
	a.closeFontPicker()
	a.closeModelPicker()
	a.ShowSettings = true
	a.Sync()
}

// OpenOnboarding reopens the 2-step setup wizard from step 1.
func (a *App) OpenOnboarding() {
	a.LangPicker.Open = false
	a.closeRepoMenu()
	a.closeFontPicker()
	a.closeModelPicker()
	a.OnboardingStep = 0
	a.ShowOnboarding = true
	a.Sync()
}

// DisableLiveTerminal disables spawning real PTY subprocesses (useful in
// headless tests where only the fallback log view should run).
func (a *App) DisableLiveTerminal() {
	a.openTerminal = nil
	a.openAgentTerminal = nil
}

// NewTab opens a blank "New Chat" tab in the currently focused chat pane.
func (a *App) NewTab() {
	a.openBlankTab(a.focusedPane())
}

// SetLocale switches the active UI language (any supported BCP 47 tag in
// i18n.Supported, or "" to follow the OS locale) and syncs MyGo's native
// application locale and desktop menu bar when running live.
func (a *App) SetLocale(tag string) {
	if tag == "" {
		a.LocaleOverride = ""
	} else {
		a.LocaleOverride = i18n.Normalize(tag)
	}
	effective := a.LocaleOverride
	if a.Win != nil {
		mygo.App.SetLocale(a.LocaleOverride)
		if effective == "" {
			effective = mygo.App.Locale()
		}
	}
	if a.OnLocaleChanged != nil {
		a.OnLocaleChanged(i18n.Normalize(effective))
	}
}

func (a *App) lang() string {
	if a.LocaleOverride != "" {
		return i18n.Normalize(a.LocaleOverride)
	}
	// Never read reactive uiCtx.Locale() from a background goroutine while
	// deferSignalSync is active; fall back to lastLocale captured on the UI thread.
	if a.uiCtx != nil && !a.deferSignalSync.Load() {
		return i18n.Normalize(a.uiCtx.Locale())
	}
	return a.currentLocaleTag()
}

func (a *App) markCopied(key string) {
	c := a.uiCtx
	if a.copiedUntil == nil {
		a.copiedUntil = map[string]time.Time{}
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	expiry := now.Add(1600 * time.Millisecond)
	a.copiedUntil[key] = expiry
	a.markChat()
	a.markSettings()
	if c != nil {
		c.After(1600*time.Millisecond, func() {
			if cur, ok := a.copiedUntil[key]; ok && !cur.After(expiry) {
				delete(a.copiedUntil, key)
				a.markChat()
				a.markSettings()
			}
		})
	}
}

func (a *App) isCopied(key string) bool {
	c := a.uiCtx
	if a.copiedUntil == nil {
		return false
	}
	until, ok := a.copiedUntil[key]
	if !ok {
		return false
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	if until.After(now) {
		return true
	}
	delete(a.copiedUntil, key)
	return false
}

func (a *App) armConfirm(key string) {
	c := a.uiCtx
	if a.confirmUntil == nil {
		a.confirmUntil = map[string]time.Time{}
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	expiry := now.Add(3 * time.Second)
	a.confirmUntil[key] = expiry
	a.markChat()
	a.markSidebar()
	if c != nil {
		c.After(3*time.Second, func() {
			if cur, ok := a.confirmUntil[key]; ok && !cur.After(expiry) {
				delete(a.confirmUntil, key)
				a.markChat()
				a.markSidebar()
			}
		})
	}
}

func (a *App) isConfirmArmed(key string) bool {
	c := a.uiCtx
	if a.confirmUntil == nil {
		return false
	}
	until, ok := a.confirmUntil[key]
	if !ok {
		return false
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	if until.After(now) {
		return true
	}
	delete(a.confirmUntil, key)
	return false
}

func (a *App) clearConfirm(key string) {
	delete(a.confirmUntil, key)
	a.markChat()
	a.markSidebar()
}

func (a *App) toast(msg string) {
	// uiCtx.Toast mutates MyGo's reactive toast signal; defer to pendingToast
	// when called off the UI thread so syncScalarSignals flushes it safely.
	if a.uiCtx != nil && !a.deferSignalSync.Load() {
		a.uiCtx.Toast(msg)
		return
	}
	a.pendingToast = msg
}

func (a *App) t(key string) string {
	return i18n.T(a.lang(), key)
}

func (a *App) tf(key string, args map[string]any) string {
	return i18n.Tf(a.lang(), key, args)
}

func (a *App) toggleLocale() {
	a.SetLocale(i18n.NextLocale(a.lang()))
	a.savePreferences()
}

// ToggleSidebar returns to the workspace and toggles its sidebar.
func (a *App) ToggleSidebar() {
	if a.ShowOnboarding {
		return
	}
	if a.ShowSettings {
		a.closeSettings()
	}
	a.SidebarHidden = !a.SidebarHidden
	a.closeRepoMenu()
	a.closeSessionMenu()
	a.markScreen()
}

// ToggleDiffPanel returns to the workspace and toggles the changes inspector.
func (a *App) ToggleDiffPanel() {
	if a.ShowOnboarding {
		return
	}
	if a.ShowSettings {
		a.closeSettings()
	}
	a.toggleDiffPanel()
	a.markScreen()
	a.markDiff()
}

// ToggleSplit toggles side-by-side 2-pane chat mode.
func (a *App) ToggleSplit() {
	a.toggleSplitPane()
}

// EffectiveFontSize returns the normalized base UI font size in [11, 18].
func (a *App) EffectiveFontSize() int {
	return config.ClampFontSize(a.FontSize)
}

// EffectiveUIFont returns the active UI font stack, preserving CJK/system fallbacks.
func (a *App) EffectiveUIFont() string {
	return components.ComposeFontStack(a.UIFont, components.UIFont)
}

// EffectiveMonoFont returns the active monospace font stack for code, diffs, and terminals.
func (a *App) EffectiveMonoFont() string {
	return components.ComposeFontStack(a.MonoFont, components.MonoFont)
}

// SetFontSize updates the base font size (clamped to [11, 18]) and persists it.
func (a *App) SetFontSize(size int) {
	clamped := config.ClampFontSize(size)
	if a.FontSize == clamped {
		return
	}
	a.FontSize = clamped
	a.savePreferences()
	a.markSettings()
}

// AdjustFontSize shifts the base font size by delta DIPs (e.g. +1 or -1).
func (a *App) AdjustFontSize(delta int) {
	a.SetFontSize(a.EffectiveFontSize() + delta)
}

// ResetFontSize restores the default appearance font size.
func (a *App) ResetFontSize() {
	a.SetFontSize(config.DefaultFontSize)
}

// SetUIFont sets the primary interface font family ("" restores MyCode's default).
func (a *App) SetUIFont(family string) {
	trimmed := strings.TrimSpace(family)
	if a.UIFont == trimmed {
		return
	}
	a.UIFont = trimmed
	a.savePreferences()
	a.Sync()
}

// SetMonoFont sets the primary monospace font family ("" restores MyCode's default)
// and updates any live embedded Ghostty terminals immediately.
func (a *App) SetMonoFont(family string) {
	trimmed := strings.TrimSpace(family)
	if a.MonoFont == trimmed {
		return
	}
	a.MonoFont = trimmed
	a.syncTerminalFonts()
	a.savePreferences()
	a.Sync()
}

func (a *App) syncTerminalFonts() {
	font := terminal.Font{Family: a.EffectiveMonoFont()}
	for _, th := range a.Threads {
		if th.Term != nil {
			th.Term.SetFont(font)
		}
		if th.AgentTerm != nil {
			th.AgentTerm.SetFont(font)
		}
	}
}

func (a *App) handleTerminalZoom(z terminal.Zoom) bool {
	// Route Cmd+=/Cmd+-/Cmd+0 inside a focused terminal to MyCode's global font
	// size setting so terminal text stays in lockstep with c.SetZoom rather than
	// double-scaling or diverging from the rest of the workspace.
	if z.Reset {
		a.ResetFontSize()
	} else if z.Steps != 0 {
		a.AdjustFontSize(z.Steps)
	}
	return true
}

func (a *App) defaultOpenTerminal(dir string, env []string) (*terminal.Terminal, error) {
	workDir := expandHome(dir)
	if strings.TrimSpace(workDir) == "" {
		workDir, _ = os.Getwd()
	} else if st, err := os.Stat(workDir); err != nil || !st.IsDir() {
		// Never silently fall back to MyCode's own process CWD when a worktree path is missing.
		return nil, fmt.Errorf("worktree directory does not exist: %s", workDir)
	}
	return terminal.New(terminal.Options{
		Dir:              workDir,
		Env:              env,
		Font:             terminal.Font{Family: a.EffectiveMonoFont()},
		OnZoom:           a.handleTerminalZoom,
		ShellIntegration: true,
	})
}

func (a *App) defaultOpenAgentTerminal(dir string, command []string, env []string) (*terminal.Terminal, error) {
	workDir := expandHome(dir)
	if strings.TrimSpace(workDir) == "" {
		workDir, _ = os.Getwd()
	} else if st, err := os.Stat(workDir); err != nil || !st.IsDir() {
		// Never silently fall back to MyCode's own process CWD when a worktree path is missing.
		return nil, fmt.Errorf("worktree directory does not exist: %s", workDir)
	}
	return terminal.New(terminal.Options{
		Command:          command,
		Dir:              workDir,
		Env:              env,
		OnZoom:           a.handleTerminalZoom,
		ShellIntegration: true,
	})
}

func expandHome(p string) string {
	if !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return home + p[1:]
}

// Close shuts down active agent processes, Ghostty terminals, the embedded
// remote sync server, and the Hook server.
func (a *App) Close() {
	a.CancelRelayOAuth()
	if a.background.disconnect != nil {
		a.background.disconnect()
	}
	a.StopRemoteServer()
	if a.Update.cancel != nil {
		a.Update.cancel()
		a.Update.cancel = nil
	}
	a.closeAgentUpdates()
	a.closeQuotaPolling()
	a.stopPRPolling()
	a.stopOverlapPolling()
	for _, t := range a.Threads {
		if t.background == nil {
			t.cancelTurn()
		}
		if t.Term != nil {
			t.Term.Close()
			t.Term = nil
		}
		t.closeAgentTUI()
	}
	if a.unsubRegistry != nil {
		a.unsubRegistry()
		a.unsubRegistry = nil
	}
	if a.Plugins != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = a.Plugins.Close(ctx)
		cancel()
		a.Plugins = nil
	}
	if closer, ok := a.Runner.(interface{ Close() }); ok {
		closer.Close()
	}
	if a.HookServer != nil {
		_ = a.HookServer.Close()
		a.HookServer = nil
	}
	// Drain in-flight background diff refreshes before persistence (since a
	// completed refresh may enqueue a preference save) and before exit/cleanup.
	a.diffRefreshWG.Wait()
	a.persistWG.Wait()
	a.savePreferences()
	a.persistWG.Wait()
}

func (a *App) activeThread() *Thread {
	if t := a.threadByID(a.ActiveThreadID); t != nil {
		return t
	}
	if len(a.Threads) > 0 {
		return a.Threads[0]
	}
	return nil
}

// bumpSeqFromID advances a.seq past the numeric suffix of any persisted ID
// (e.g. "th-142", "repo-108") so IDs allocated after restart stay globally unique.
func (a *App) bumpSeqFromID(id string) {
	if i := strings.LastIndexByte(id, '-'); i >= 0 && i+1 < len(id) {
		if n, err := strconv.Atoi(id[i+1:]); err == nil && n > a.seq {
			a.seq = n
		}
	}
}

func (a *App) nextID(prefix string) string {
	a.seq++
	return fmt.Sprintf("%s-%d", prefix, a.seq)
}

func (a *App) resolvePalette() components.Palette {
	c := ui.Current()
	a.applyWindowTheme(c, a.ThemeMode)
	// Scale the entire native UI crisply via MyGo's content zoom so typography,
	// Markdown, DiffView, Ghostty terminals, icons, and fixed-height chrome stay
	// proportionally balanced without text clipping at larger sizes.
	c.SetZoom(float32(a.EffectiveFontSize()) / components.BaseFontSize)

	pal := components.AdaptivePalette()
	pal = a.pluginPatchEngine().ApplyPalette(pal, pal.Dark)
	pal.UIFont = a.EffectiveUIFont()
	pal.MonoFont = a.EffectiveMonoFont()
	lightPal := components.NewPalette(false)
	lightPal.UIFont = pal.UIFont
	lightPal.MonoFont = pal.MonoFont
	uiTheme := components.UITheme(lightPal)
	mdTheme := markdown.DefaultTheme(uiTheme)
	mdTheme.Font = pal.UIFont
	mdTheme.CodeFont = pal.MonoFont
	mdTheme.FontSize = 13.5
	mdTheme.LineHeight = 1.55
	mdTheme.Text = pal.Text
	mdTheme.Muted = pal.TextMuted
	mdTheme.Link = pal.Link
	mdTheme.StrongWeight = components.WeightMedium
	mdTheme.LinkWeight = components.WeightMedium
	for i := range mdTheme.Headings {
		mdTheme.Headings[i].Weight = components.WeightMedium
	}
	a.MarkdownOpts.Theme = mdTheme
	if a.MarkdownOpts.LoadImage == nil {
		a.MarkdownOpts.LoadImage = a.loadMarkdownImage
	}
	if a.MarkdownOpts.Block == nil {
		a.MarkdownOpts.Block = a.renderMarkdownBlock
	}
	if a.MarkdownOpts.OnLink == nil {
		a.MarkdownOpts.OnLink = a.openMarkdownLink
	}
	if a.MarkdownOpts.LinkMenu == nil {
		a.MarkdownOpts.LinkMenu = a.buildMarkdownLinkMenu
	}
	if a.MarkdownOpts.Preview == nil {
		a.MarkdownOpts.Preview = a.buildMarkdownLinkPreview
	}
	if a.MarkdownOpts.LinkIcon == nil {
		a.MarkdownOpts.LinkIcon = a.markdownLinkIcon
	}
	if a.MarkdownOpts.Resolve == nil {
		a.MarkdownOpts.Resolve = a.resolveMarkdownReference
	}
	if a.MarkdownOpts.CodeLink == nil {
		a.MarkdownOpts.CodeLink = a.resolveCodeLink
	}
	a.installMarkdownDiagramHooks(&a.MarkdownOpts)

	rsTheme := markdown.DefaultTheme(uiTheme)
	rsTheme.Font = pal.UIFont
	rsTheme.CodeFont = pal.MonoFont
	rsTheme.FontSize = 12
	rsTheme.LineHeight = 1.55
	rsTheme.Text = pal.TextSecondary
	rsTheme.Muted = pal.TextMuted
	rsTheme.Link = pal.Link
	rsTheme.StrongWeight = components.WeightMedium
	rsTheme.LinkWeight = components.WeightMedium
	for i := range rsTheme.Headings {
		rsTheme.Headings[i].Weight = components.WeightMedium
	}
	a.ReasoningMDOpts.Theme = rsTheme
	if a.ReasoningMDOpts.LoadImage == nil {
		a.ReasoningMDOpts.LoadImage = a.loadMarkdownImage
	}
	if a.ReasoningMDOpts.Block == nil {
		a.ReasoningMDOpts.Block = a.renderMarkdownBlock
	}
	if a.ReasoningMDOpts.OnLink == nil {
		a.ReasoningMDOpts.OnLink = a.openMarkdownLink
	}
	if a.ReasoningMDOpts.LinkMenu == nil {
		a.ReasoningMDOpts.LinkMenu = a.buildMarkdownLinkMenu
	}
	if a.ReasoningMDOpts.Preview == nil {
		a.ReasoningMDOpts.Preview = a.buildMarkdownLinkPreview
	}
	if a.ReasoningMDOpts.LinkIcon == nil {
		a.ReasoningMDOpts.LinkIcon = a.markdownLinkIcon
	}
	if a.ReasoningMDOpts.Resolve == nil {
		a.ReasoningMDOpts.Resolve = a.resolveMarkdownReference
	}
	if a.ReasoningMDOpts.CodeLink == nil {
		a.ReasoningMDOpts.CodeLink = a.resolveCodeLink
	}
	a.installMarkdownDiagramHooks(&a.ReasoningMDOpts)

	userTheme := markdown.DefaultTheme(uiTheme)
	userTheme.Font = pal.UIFont
	userTheme.CodeFont = pal.MonoFont
	userTheme.FontSize = 13
	userTheme.LineHeight = 1.45
	userTheme.Text = pal.Text
	userTheme.Muted = pal.TextMuted
	userTheme.Link = pal.Link
	userTheme.LinkWeight = 500
	a.UserMDOpts.Theme = userTheme
	if a.UserMDOpts.OnLink == nil {
		a.UserMDOpts.OnLink = a.openMarkdownLink
	}
	if a.UserMDOpts.LinkMenu == nil {
		a.UserMDOpts.LinkMenu = a.buildMarkdownLinkMenu
	}
	if a.UserMDOpts.Preview == nil {
		a.UserMDOpts.Preview = a.buildMarkdownLinkPreview
	}
	if a.UserMDOpts.LinkIcon == nil {
		a.UserMDOpts.LinkIcon = a.markdownLinkIcon
	}
	return pal
}

// View is the top-level MyGo 1.0 retained UI entry point. It runs once when
// the window mounts; all reactive updates flow through signals.
func (a *App) View() {
	c := ui.Current()
	a.testMu.Lock()
	a.uiCtx = c
	a.testMu.Unlock()
	a.windowActive = c.WindowActive()
	if loc := strings.TrimSpace(c.Locale()); loc != "" {
		a.lastLocale = i18n.Normalize(loc)
	}
	a.ensureSignals()
	// Push current App fields into signals before binding effects so a View()
	// remount (e.g. on system locale change) never overwrites App fields with
	// stale signal values from before the remount.
	a.syncScalarSignals()
	pal := a.resolvePalette()
	a.bindFieldEffects(c)

	if a.pendingToast != "" {
		msg := a.pendingToast
		a.pendingToast = ""
		c.Toast(msg)
	}

	// Global desktop shortcuts live on the root retained view and check active
	// screen state inside each handler so shortcuts never duplicate or leak.
	ui.Shortcut(ui.Cmd, ui.KeyK, func() {
		if a.ShowOnboarding {
			return
		}
		if a.CommandPalette.Open {
			a.closeCommandPalette()
		} else {
			a.OpenCommandPalette()
		}
		a.markOverlays()
	})
	ui.Shortcut(ui.Cmd, ui.KeyComma, func() {
		if a.ShowOnboarding {
			return
		}
		if a.ShowSettings {
			a.closeSettings()
		} else {
			a.OpenSettings()
		}
		a.markScreen()
	})
	// Global font-size shortcuts work across main workspace and Settings, except
	// while the image lightbox owns zoom gestures.
	zoomIn := func() {
		if a.ShowOnboarding || a.LightboxImagePath != "" {
			return
		}
		a.AdjustFontSize(1)
	}
	ui.Shortcut(ui.Cmd, ui.KeyEqual, zoomIn)
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEqual, zoomIn)
	ui.Shortcut(ui.Cmd, ui.KeyMinus, func() {
		if a.ShowOnboarding || a.LightboxImagePath != "" {
			return
		}
		a.AdjustFontSize(-1)
	})
	ui.Shortcut(ui.Cmd, ui.Key0, func() {
		if a.ShowOnboarding || a.LightboxImagePath != "" {
			return
		}
		a.ResetFontSize()
	})
	ui.Shortcut(0, ui.KeyEscape, func() {
		if a.ShowOnboarding {
			return
		}
		if a.ShowSettings {
			if a.CommandPalette.Open || a.Update.ModalOpen || a.MobileQRModalOpen {
				return
			}
			if a.FontPicker.Open {
				a.closeFontPicker()
				a.markOverlays()
			} else if a.LangPicker.Open {
				a.LangPicker.Open = false
				a.markOverlays()
			} else if a.ModelPicker.Open {
				a.closeModelPicker()
				a.markOverlays()
			} else if strings.TrimSpace(a.SettingsSearch) != "" {
				a.SettingsSearch = ""
				a.markSettings()
			} else {
				a.closeSettings()
				a.markScreen()
			}
			return
		}
		if a.LightboxImagePath != "" {
			a.closeImageLightbox()
			a.markOverlays()
		} else if a.TabMenu.Open {
			a.closeTabContextMenu()
			a.markOverlays()
		} else if a.sessionMenu.threadID != "" {
			a.closeSessionMenu()
		} else if a.repoMenu.id != "" {
			a.closeRepoMenu()
		} else if a.ModelPicker.Open {
			a.closeModelPicker()
			a.markOverlays()
		} else if a.SimplePicker.Open {
			a.SimplePicker.Open = false
			a.markOverlays()
		} else if a.LangPicker.Open {
			a.LangPicker.Open = false
			a.markOverlays()
		} else if tab := a.activeTab(); tab != nil && tab.edit != nil && !a.CommandPalette.Open {
			a.finishMessageEdit(tab)
		}
	})

	ui.Shortcut(ui.Cmd, ui.KeyB, a.ToggleSidebar)
	ui.Shortcut(ui.Cmd, ui.KeyD, a.ToggleDiffPanel)
	openNewTab := func() {
		if a.ShowOnboarding || a.ShowSettings {
			return
		}
		a.openBlankTab(a.focusedPane())
		a.markTabs()
	}
	ui.Shortcut(ui.Cmd, ui.KeyT, openNewTab)
	ui.Shortcut(ui.Cmd, ui.KeyN, openNewTab)
	ui.Shortcut(ui.Cmd, ui.KeyW, func() {
		if a.ShowOnboarding || a.ShowSettings {
			return
		}
		p := a.focusedPane()
		a.closeTab(p, p.ActiveTab)
		a.markPanes()
	})
	ui.Shortcut(ui.Cmd, ui.KeyR, func() {
		if a.ShowOnboarding || a.ShowSettings {
			return
		}
		p := a.focusedPane()
		if tab := p.currentTab(); tab != nil {
			a.startRenameTab(a.lang(), p, tab)
			a.markOverlays()
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyBackslash, func() {
		if a.ShowOnboarding || a.ShowSettings {
			return
		}
		a.toggleSplitPane()
		a.markPanes()
	})
	ui.Shortcut(ui.Cmd, ui.KeyBracketLeft, func() {
		if a.ShowOnboarding || a.ShowSettings || !a.canNavBack() {
			return
		}
		a.navBack()
		a.markTabs()
	})
	ui.Shortcut(ui.Cmd, ui.KeyBracketRight, func() {
		if a.ShowOnboarding || a.ShowSettings || !a.canNavForward() {
			return
		}
		a.navForward()
		a.markTabs()
	})
	tabNumKeys := []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9}
	for i, key := range tabNumKeys {
		idx := i
		ui.Shortcut(ui.Cmd, key, func() {
			if a.ShowOnboarding || a.ShowSettings {
				return
			}
			p := a.focusedPane()
			if len(p.Tabs) > 0 {
				target := idx
				if idx == 8 || target >= len(p.Tabs) {
					target = len(p.Tabs) - 1
				}
				p.ActiveTab = target
				a.focusPane(p)
				a.setThreadUnread(a.threadByID(p.Tabs[target].ThreadID), false)
				a.markTabs()
			}
		})
	}
	ui.Shortcut(ui.Ctrl, ui.KeyBackquote, func() {
		if a.ShowOnboarding || a.ShowSettings {
			return
		}
		if tab := a.activeTab(); tab != nil {
			a.toggleTerminalTrayForTab(tab)
			a.markChat()
		}
	})

	root := ui.Box().Style(
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Background(pal.Background),
		style.Dynamic(func() style.Attr { return style.Font(a.sig.uiFont.Get()) }),
		style.FontWeight(components.WeightRegular),
		style.LetterSpacing(components.TrackingBody),
	)
	a.rootEl = root

	screenMode := func() string {
		loc := a.sig.locale.Get()
		// Read c.Locale() so window locale changes (e.g. Tester.SetLocale) re-render localized text.
		winLoc := c.Locale()
		if trimmed := strings.TrimSpace(winLoc); trimmed != "" {
			a.lastLocale = i18n.Normalize(trimmed)
		}
		if a.sig.showOnboarding.Get() {
			return "onboarding:" + loc + ":" + winLoc
		}
		if a.sig.showSettings.Get() {
			return "settings:" + loc + ":" + winLoc
		}
		return "workspace:" + loc + ":" + winLoc
	}

	fontKey := func() string {
		return a.sig.uiFont.Get() + "\x00" + a.sig.monoFont.Get()
	}

	root.Children(func() {
		ui.DynamicOn(fontKey, func(_ string) {
			activePal := a.resolvePalette()
			ui.DynamicOn(screenMode, func(mode string) {
				switch {
				case strings.HasPrefix(mode, "onboarding:"):
					a.renderOnboarding(activePal)
				case strings.HasPrefix(mode, "settings:"):
					a.renderSettingsPage(activePal)
				default:
					ui.Show(func() bool { return a.sig.sidebarHidden.Get() },
						func() { a.renderMainArea(activePal) },
						func() {
							ui.Split(a.sig.sidebarWidth,
								func() { a.renderSidebar(activePal) },
								func() { a.renderMainArea(activePal) },
							).Gap(0).Reset(defaultSidebarWidth).Style(style.Width(style.Fill), style.Height(style.Fill))
						},
					)
				}
			})

			// Floating overlays, popovers, and modals stay outside the main workspace
			// layout tree and mount/unmount independently via their own signals.
			a.renderTabContextMenu(activePal)
			a.renderRepoMenu(activePal)
			a.renderSessionMenu(activePal)
			a.renderModelPickerPopover(activePal)
			a.renderSimplePickerPopover(activePal)
			a.renderLangPickerPopover(activePal)
			a.renderFontPickerPopover(activePal)
			a.renderUpdateModal(activePal)
			a.renderPluginModals(activePal)
			a.renderImageLightbox(activePal)
			a.renderCommandPalette(activePal)
		})
		a.renderToastViewport(pal)
	})
}

func (a *App) currentWinBounds() ui.Rect {
	if a.rootEl.Valid() {
		if r := a.rootEl.Bounds(); r.W > 0 && r.H > 0 {
			return r
		}
	}
	if a.uiCtx != nil {
		sz := a.uiCtx.Size().Peek()
		return ui.Rect{W: sz.Width, H: sz.Height}
	}
	return ui.Rect{W: 1320, H: 840}
}

// renderToastViewport replaces MyGo's default bottom-of-window toast bar so
// notifications appear at the top-center of the active content pane without
// obscuring the composer or Send button.
func (a *App) renderToastViewport(pal components.Palette) {
	ui.ToastViewportBase(
		func(viewport ui.Element) {
			// PassThrough + absolute inset positioning ensures the toast layer never
			// intercepts pointer hits on the tab bar, subheader, or sidebar behind it.
			viewport.PassThrough(true).Style(
				style.Position(style.Absolute),
				style.Dynamic(func() style.Attr {
					topPad := float32(16)
					var leftPad, rightPad float32
					switch {
					case a.sig.showOnboarding.Get():
						topPad = 18
					case a.sig.showSettings.Get():
						topPad = 18
						leftPad = 240
					default:
						topPad = 96
						_ = a.sig.sidebarHidden.Get()
						_ = a.sig.sidebarWidth.Get()
						_ = a.sig.showDiff.Get()
						_ = a.sig.diffChatPct.Get()
						_ = a.sig.diffRev.Get()
						winBounds := a.currentWinBounds()
						chatBounds := a.chatAreaBounds
						if a.chatWrapEl.Valid() {
							_ = a.chatWrapEl.Size().Get()
							if r := a.chatWrapEl.Bounds(); r.W > 0 {
								chatBounds = r
							}
						}
						if chatBounds.W > 0 && winBounds.W > 0 {
							leftPad = max(0, chatBounds.X)
							rightPad = max(0, winBounds.W-(chatBounds.X+chatBounds.W))
						} else if !a.sig.sidebarHidden.Get() {
							leftPad = a.sig.sidebarWidth.Get()
						}
					}
					return style.Of(style.Top(topPad), style.Left(leftPad), style.Right(rightPad))
				}),
				style.Justify(style.Start),
				style.Align(style.Center),
				style.Gap(8),
			)
		},
		func(toast ui.ToastParts) {
			toast.Root.Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Gap(10),
				style.Padding(8, 14),
				style.Radius(10),
				style.Background(pal.Surface),
				style.BorderWidth(1),
				style.BorderColor(pal.Border),
				style.Shadow(style.BoxShadow{Y: 8, Blur: 24, Color: pal.ShadowSoft}),
				components.ToastTransition,
			).Children(func() {
				ui.Text(toast.Toast.Title).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
				if toast.Toast.Action != "" {
					toast.ActionButton().Label(toast.Toast.Action).Style(
						style.Padding(3, 8),
						style.Radius(6),
						style.Background(pal.PrimaryBg),
						style.Cursor(style.CursorPointer),
					).Children(func() {
						ui.Text(toast.Toast.Action).Style(style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.PrimaryText), style.SingleLine(true))
					})
				}
			})
		},
	)
}

func (a *App) renderMainArea(pal components.Palette) {
	ui.Show(func() bool { return a.sig.showDiff.Get() },
		func() {
			ui.SplitPercent(a.sig.diffChatPct,
				func() { a.renderChatPanes(pal) },
				func() {
					ui.Show(a.sig.showPR.Get, func() { a.renderPRPanel(pal) }, func() { a.renderDiffPanel(pal) })
				},
			).Reset(62).Style(style.Width(style.Fill), style.Height(style.Fill))
		},
		func() {
			a.renderChatPanes(pal)
		},
	)
}

func (a *App) renderChatPanes(pal components.Palette) {
	wrap := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill))
	a.chatWrapEl = wrap
	ui.Effect(func() {
		_ = wrap.Size().Get()
		if r := wrap.Bounds(); r.W > 0 {
			a.chatAreaBounds = r
		}
	})
	wrap.Children(func() {
		ui.DynamicOn(a.sig.chatLayout.Get, func(layout *paneLayout) {
			a.renderPaneLayout(pal, layout, true, true)
		})
	})
}

func (a *App) selectThread(id string) {
	target := a.focusedPane()
	// Saved layouts can already contain duplicates. Prefer the focused pane.
	if len(a.Panes) > 1 && target.threadTabIndex(id) < 0 {
		for _, pane := range a.Panes {
			if pane != target && pane.threadTabIndex(id) >= 0 {
				target = pane
				break
			}
		}
	}
	a.openThreadInPane(target, id)
}

func (a *App) recordNav(threadID string) {
	if a.navigatingHistory || threadID == "" {
		return
	}
	if len(a.NavHistory) > 0 && a.NavIdx >= 0 && a.NavIdx < len(a.NavHistory) {
		if a.NavHistory[a.NavIdx] == threadID {
			return
		}
		a.NavHistory = a.NavHistory[:a.NavIdx+1]
	}
	a.NavHistory = append(a.NavHistory, threadID)
	if len(a.NavHistory) > 50 {
		a.NavHistory = a.NavHistory[len(a.NavHistory)-50:]
	}
	a.NavIdx = len(a.NavHistory) - 1
}

func (a *App) canNavBack() bool {
	for i := a.NavIdx - 1; i >= 0; i-- {
		if a.threadByID(a.NavHistory[i]) != nil {
			return true
		}
	}
	return false
}

func (a *App) canNavForward() bool {
	for i := a.NavIdx + 1; i < len(a.NavHistory); i++ {
		if a.threadByID(a.NavHistory[i]) != nil {
			return true
		}
	}
	return false
}

func (a *App) navBack() {
	for i := a.NavIdx - 1; i >= 0; i-- {
		id := a.NavHistory[i]
		if a.threadByID(id) != nil {
			a.NavIdx = i
			a.navigatingHistory = true
			a.selectThread(id)
			a.navigatingHistory = false
			return
		}
	}
}

func (a *App) navForward() {
	for i := a.NavIdx + 1; i < len(a.NavHistory); i++ {
		id := a.NavHistory[i]
		if a.threadByID(id) != nil {
			a.NavIdx = i
			a.navigatingHistory = true
			a.selectThread(id)
			a.navigatingHistory = false
			return
		}
	}
}

func (a *App) toggleTerminalTrayForTab(tab *ChatTab) {
	tab.ShowTray = !tab.ShowTray
	if !tab.ShowTray || tab.ThreadID == "" {
		return
	}
	t := a.threadByID(tab.ThreadID)
	if t == nil || a.isRemovingWorktree(t) || t.Term != nil || a.openTerminal == nil {
		return
	}
	var termEnv []string
	if a.HookServer != nil {
		termEnv = append(termEnv,
			"MYCODE_HOOK_URL="+a.HookServer.ThreadURL(t.ID),
			"MYCODE_THREAD_ID="+t.ID,
		)
	}
	term, err := a.openTerminal(a.effectiveWorkDir(t), termEnv)
	if err != nil {
		t.TermErr = err.Error()
		a.toast(a.tf("toast.termFallback", map[string]any{"err": err.Error()}))
		return
	}
	t.Term = term
	t.TermErr = ""
}

func (a *App) addQuoteRefToTab(tab *ChatTab, ref string) {
	if tab == nil {
		return
	}
	if !slices.Contains(tab.QuotedRefs, ref) {
		tab.QuotedRefs = append(tab.QuotedRefs, ref)
	}
}

func (a *App) removeQuoteRefFromTab(tab *ChatTab, ref string) {
	if tab == nil {
		return
	}
	tab.QuotedRefs = slices.DeleteFunc(tab.QuotedRefs, func(v string) bool { return v == ref })
}

func threadActiveRun(t *Thread) (busy bool, liveMsg *Message) {
	if t == nil {
		return false, nil
	}
	for i := len(t.Messages) - 1; i >= 0; i-- {
		if t.Messages[i].ThinkingLive {
			liveMsg = t.Messages[i]
			break
		}
	}
	return t.RunHandle != nil || liveMsg != nil, liveMsg
}

func formatPromptDisplay(text string, refs []string) string {
	displayText := strings.TrimSpace(text)
	if len(refs) == 0 {
		return displayText
	}
	tags := make([]string, 0, len(refs))
	for _, r := range refs {
		if strings.TrimSpace(r) != "" {
			tags = append(tags, "@"+strings.TrimSpace(r))
		}
	}
	if len(tags) == 0 {
		return displayText
	}
	if displayText != "" {
		return strings.Join(tags, " ") + " " + displayText
	}
	return strings.Join(tags, " ")
}

func (a *App) sendMessageInTab(pane *ChatPane, tab *ChatTab) {
	text := strings.TrimSpace(tab.ComposerInput)
	atts := cloneAttachments(tab.Attachments)
	refs := append([]string(nil), tab.QuotedRefs...)
	mentions := append([]AttachedMention(nil), tab.MentionChips...)
	if text == "" && len(atts) == 0 && len(mentions) == 0 {
		return
	}
	a.focusPane(pane)
	t := a.threadByID(tab.ThreadID)
	if handled, rewritten := a.tryInvokePluginComposerCommand(tab, t, text); handled {
		a.Sync()
		return
	} else {
		text = rewritten
	}
	if h := tab.pendingSwitch; h != nil {
		if !a.canStartHandoff(t, h) {
			a.toast(a.t("handoff.busy"))
			return
		}
		tab.pendingSwitch = nil
		tab.ComposerInput, tab.QuotedRefs, tab.MentionChips, tab.Attachments = "", nil, nil, nil
		a.switchAgent(t, h)
		a.dispatchQueuedMessage(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, MentionChips: mentions, Attachments: atts, handoff: h})
		a.Sync()
		return
	}
	if t == nil || a.isRemovingWorktree(t) || !a.checkAgentCLI(t.Provider) {
		return
	}
	goalCommand := agent.IsGoalCommand(agent.Provider(t.Provider), text)
	if goalCommand {
		if len(atts) > 0 || len(refs) > 0 {
			a.toast(a.t("goal.textOnly"))
			return
		}
		// Claude reports terminal-only commands after reading its first prompt.
		if t.Provider == ProviderClaude && t.AvailableCommands != nil && !t.supportsGoal() {
			a.toast(a.t("goal.tuiOnly"))
			return
		}
	}
	a.setThreadUnread(t, false)
	if tab.edit != nil {
		a.sendMessageEdit(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, MentionChips: mentions, Attachments: atts})
		return
	}
	tab.ComposerInput = ""
	tab.QuotedRefs = nil
	tab.MentionChips = nil
	tab.Attachments = nil
	if goalCommand && t.Provider == ProviderCodex {
		a.sendGoalCommand(tab, t, text)
		return
	}
	if len(mentions) > 0 {
		a.dispatchQueuedMessage(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, MentionChips: mentions, Attachments: atts})
		return
	}
	a.sendOrQueuePrompt(tab, t, text, refs, atts)
}

func (a *App) sendOrQueuePrompt(tab *ChatTab, t *Thread, text string, refs []string, atts []Attachment) {
	if busy, _ := threadActiveRun(t); busy {
		if t.monitoringTasks() && a.continueWithTasks(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts}) {
			return
		}
		if t.goalActionPending(t.goalControlKey(text)) {
			return
		}
		a.enqueueMessage(t, QueuedMessage{
			ID:          a.nextID("qm"),
			Text:        text,
			QuotedRefs:  refs,
			Attachments: atts,
		})
		a.toast(a.tf("toast.queuedMessage", map[string]any{"pos": len(t.Queue)}))
		return
	}
	a.dispatchPromptToThread(tab, t, text, refs, atts)
}

func (a *App) enqueueMessage(t *Thread, msg QueuedMessage) {
	t.Queue = append(t.Queue, msg)
	a.publishQueue(t)
}

func (a *App) publishQueue(t *Thread) {
	a.publishRemoteEvent("thread.queue", map[string]string{"thread_id": t.ID})
}

// steerMessageInTab interrupts the active turn on tab's thread (when busy) and
// immediately sends the composer draft as the next turn.
func (a *App) steerMessageInTab(pane *ChatPane, tab *ChatTab) {
	t := a.threadByID(tab.ThreadID)
	if tab.pendingSwitch != nil || tab.edit != nil || t != nil && agent.IsGoalCommand(agent.Provider(t.Provider), tab.ComposerInput) {
		a.sendMessageInTab(pane, tab)
		return
	}
	c := a.uiCtx
	text := strings.TrimSpace(tab.ComposerInput)
	atts := cloneAttachments(tab.Attachments)
	refs := append([]string(nil), tab.QuotedRefs...)
	if text == "" && len(atts) == 0 {
		return
	}
	a.focusPane(pane)
	if t == nil || a.isRemovingWorktree(t) || !a.checkAgentCLI(t.Provider) {
		return
	}
	a.setThreadUnread(t, false)
	tab.ComposerInput = ""
	tab.QuotedRefs = nil
	tab.Attachments = nil

	if busy, liveMsg := threadActiveRun(t); busy {
		prompt := QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts}
		if t.background != nil {
			a.steerBackgroundRun(t, prompt)
			return
		}
		if a.trySteerActiveRun(tab, t, liveMsg, prompt) {
			return
		}
		a.cancelActiveTurnForSteer(t, liveMsg)
		if c != nil {
			c.Toast(a.t("toast.steeredMessage"))
		}
	}
	a.dispatchPromptToThread(tab, t, text, refs, atts)
}

func (a *App) steerQueuedMessage(pane *ChatPane, tab *ChatTab, t *Thread, idx int) bool {
	c := a.uiCtx
	if t == nil || idx < 0 || idx >= len(t.Queue) || !a.checkAgentCLI(t.Provider) {
		return false
	}
	if pane != nil {
		a.focusPane(pane)
	}
	a.setThreadUnread(t, false)
	qm := t.Queue[idx]
	busy, liveMsg := threadActiveRun(t)
	if busy && agent.IsGoalCommand(agent.Provider(t.Provider), qm.Text) {
		return false
	}
	t.Queue = slices.Delete(t.Queue, idx, idx+1)
	a.publishQueue(t)
	if busy {
		if t.background != nil {
			a.steerBackgroundRun(t, qm)
			return true
		}
		if (qm.PermissionMode == "" || qm.PermissionMode == t.Mode) && a.trySteerActiveRun(tab, t, liveMsg, qm) {
			return true
		}
		a.cancelActiveTurnForSteer(t, liveMsg)
		if c != nil {
			c.Toast(a.t("toast.steeredMessage"))
		}
	}
	a.dispatchQueuedMessage(tab, t, qm)
	return true
}

func (a *App) moveQueuedMessage(t *Thread, from, to int) {
	if t == nil || from < 0 || from >= len(t.Queue) || to < 0 || to >= len(t.Queue) || from == to {
		return
	}
	qm := t.Queue[from]
	if from < to {
		copy(t.Queue[from:to], t.Queue[from+1:to+1])
	} else {
		copy(t.Queue[to+1:from+1], t.Queue[to:from])
	}
	t.Queue[to] = qm
	a.publishQueue(t)
}

func (a *App) promoteQueuedMessage(t *Thread, idx int) {
	a.moveQueuedMessage(t, idx, 0)
}

func (a *App) editQueuedMessage(tab *ChatTab, t *Thread, idx int) {
	if tab == nil || tab.edit != nil || t == nil || idx < 0 || idx >= len(t.Queue) {
		return
	}
	qm := t.Queue[idx]
	t.Queue = slices.Delete(t.Queue, idx, idx+1)
	a.publishQueue(t)
	tab.ComposerInput = qm.Text
	tab.QuotedRefs = append([]string(nil), qm.QuotedRefs...)
	tab.Attachments = cloneAttachments(qm.Attachments)
	a.Sync()
}

func (a *App) removeQueuedMessage(t *Thread, idx int) {
	if t == nil || idx < 0 || idx >= len(t.Queue) {
		return
	}
	t.Queue = slices.Delete(t.Queue, idx, idx+1)
	a.publishQueue(t)
}

func (a *App) trySteerActiveRun(tab *ChatTab, t *Thread, liveMsg *Message, prompt QueuedMessage) bool {
	if t == nil || t.IsDemo || t.RunHandle == nil || !t.RunHandle.CanSteer() {
		return false
	}
	text := strings.TrimSpace(prompt.Text)
	atts := cloneAttachments(prompt.Attachments)
	if text == "" && len(atts) == 0 {
		return false
	}
	displayText := formatPromptDisplay(text, prompt.QuotedRefs)
	agentPrompt, imagePaths := buildAgentPromptWithAttachments(displayText, atts)
	expectedHandle := t.RunHandle
	monitoring := t.monitoringTasks()

	applySteered := func() {
		if a.threadByID(t.ID) != t {
			return
		}
		id := prompt.ID
		if id == "" {
			id = a.nextID("msg-u")
		}
		userMessage := &Message{
			ID:          id,
			IsUser:      true,
			Text:        displayText,
			Attachments: atts,
		}
		if t.RunHandle == expectedHandle {
			if t.runningMessage != nil {
				liveMsg = t.runningMessage
			}
			if liveMsg != nil {
				liveMsg.finishStream()
			}
			nextReply := &Message{ID: a.nextID("msg-a"), ThinkingLive: true}
			t.Messages = append(t.Messages, userMessage, nextReply)
			t.runningMessage = nextReply
			t.Status = StatusRunning
		} else if idx := slices.Index(t.Messages, liveMsg); idx >= 0 {
			// The CLI accepted the request before the turn ended. Record it next to the
			// original reply without starting a second, unowned assistant response.
			t.Messages = slices.Insert(t.Messages, idx+1, userMessage)
		}
		t.TerminalLogs = append(t.TerminalLogs, fmt.Sprintf("↯ steered active session: %q", agentPrompt))
		if tab != nil {
			tab.ForceScrollBottom = true
		}
		a.savePreferences()
		a.publishRemoteEvent("message.created", map[string]string{"thread_id": t.ID})
		if a.uiCtx != nil && prompt.asyncAnswer == nil {
			a.uiCtx.Toast(a.t("toast.steeredMessage"))
		}
		a.Sync()
	}

	// Never block the desktop UI frame on a stdio RPC round-trip; run Steer off
	// the UI thread when a live window is attached and fall back cleanly if the
	// server rejects or the turn ends before Steer arrives.
	if a.Win != nil {
		go func() {
			ok := expectedHandle.Steer(agentPrompt, imagePaths)
			a.runOnUI(func() {
				if a.threadByID(t.ID) != t {
					return
				}
				if ok {
					applySteered()
					return
				}
				// An async answer may race the end of a turn. Never interrupt
				// ongoing work just to deliver it.
				if monitoring && t.RunHandle == expectedHandle {
					if prompt.ID == "" {
						prompt.ID = a.nextID("qm")
					}
					a.enqueueMessage(t, prompt)
					return
				}
				if prompt.asyncAnswer != nil {
					a.sendOrQueuePrompt(tab, t, text, prompt.QuotedRefs, atts)
					return
				}
				if busy, curLive := threadActiveRun(t); busy {
					if t.RunHandle != expectedHandle {
						if prompt.ID == "" {
							prompt.ID = a.nextID("qm")
						}
						t.Queue = slices.Insert(t.Queue, 0, prompt)
						a.publishQueue(t)
						a.markChat()
						return
					}
					a.cancelActiveTurnForSteer(t, curLive)
				}
				if a.uiCtx != nil {
					a.uiCtx.Toast(a.t("toast.steeredMessage"))
				}
				a.dispatchQueuedMessage(tab, t, prompt)
				a.Sync()
			})
		}()
		return true
	}

	if !expectedHandle.Steer(agentPrompt, imagePaths) {
		return false
	}
	applySteered()
	return true
}

func (a *App) cancelActiveTurnForSteer(t *Thread, liveMsg *Message) {
	if t == nil {
		return
	}
	if t.runningMessage != nil {
		liveMsg = t.runningMessage
	}
	t.cancelTurn()
	if liveMsg != nil {
		liveMsg.outcome = agent.TurnCancelled
		liveMsg.finishStream()
	}
	t.Status = StatusReady
	t.TerminalLogs = append(t.TerminalLogs, "↯ interrupted by steered prompt")
}

func (a *App) dispatchPromptToThread(tab *ChatTab, t *Thread, text string, refs []string, atts []Attachment) {
	a.dispatchQueuedMessage(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts})
}

func (a *App) dispatchQueuedMessage(tab *ChatTab, t *Thread, msg QueuedMessage) {
	c := a.uiCtx
	if t == nil {
		return
	}
	if a.isRemovingWorktree(t) {
		a.toast(a.t("confirm.worktreeBusy"))
		return
	}
	text := strings.TrimSpace(msg.Text)
	atts := cloneAttachments(msg.Attachments)
	if text == "" && len(atts) == 0 {
		return
	}

	if msg.PermissionMode != "" {
		t.Mode = msg.PermissionMode
	}
	displayRefs := append([]string(nil), msg.QuotedRefs...)
	for _, mc := range msg.MentionChips {
		if mc.Token != "" {
			displayRefs = append(displayRefs, mc.Token)
		}
	}
	displayText := formatPromptDisplay(text, displayRefs)
	agentPrompt, imagePaths, filePaths := buildAgentPromptWithFiles(displayText, atts)
	if ctxBlocks := formatMentionContextBlocks(msg.MentionChips); ctxBlocks != "" {
		agentPrompt = ctxBlocks + agentPrompt
	}

	// Upgrade a standalone worktree's placeholder branch title to the user's first prompt.
	if len(t.Messages) == 0 {
		curTitle := strings.TrimSpace(t.Title)
		if curTitle == "" || strings.EqualFold(curTitle, t.Branch) || strings.EqualFold(curTitle, t.shortBranch()) {
			titleSrc := text
			if titleSrc == "" && len(atts) > 0 {
				titleSrc = atts[0].Name
			}
			t.Title = promptTitle(titleSrc)
		}
	}

	if msg.ID == "" {
		msg.ID = a.nextID("msg-u")
	}
	user := &Message{
		ID:          msg.ID,
		IsUser:      true,
		Text:        displayText,
		Attachments: atts,
	}
	if h := msg.handoff; h != nil {
		// Retries reuse the generated caption but must not repeat the switch marker.
		user.autoHandoff = h.autoNote
		if len(t.Messages) == 0 || h.sourceID == t.ID && h.messages == len(t.Messages) {
			user.HandoffFrom = h.from
			user.HandoffTo = h.target
		}
	}
	t.Messages = append(t.Messages, user)
	if tab != nil {
		tab.ForceScrollBottom = true
	} else {
		for _, p := range a.Panes {
			for _, pt := range p.Tabs {
				if pt.ThreadID == t.ID {
					pt.ForceScrollBottom = true
				}
			}
		}
	}

	if a.Runner != nil && !t.IsDemo {
		reply := &Message{
			handoff:      msg.handoff,
			ID:           a.nextID("msg-a"),
			ThinkingLive: true,
		}
		t.Messages = append(t.Messages, reply)
		a.savePreferences()
		a.publishRemoteEvent("message.created", map[string]string{"thread_id": t.ID})
		a.launchAgentTurnWithImages(t, reply, agentPrompt, imagePaths, filePaths)
		return
	}

	t.TerminalLogs = append(t.TerminalLogs, fmt.Sprintf("$ %s %q", t.Provider, text))
	targetFile := "main.go"
	if len(t.Files) > 0 {
		targetFile = t.Files[0].Name
		t.Files[0].Added += 3
	}
	tgID := a.nextID("tg")
	replyText := i18n.Tf(a.currentLocaleTag(), "reply.updatedFile", map[string]any{"file": targetFile})
	if c != nil {
		replyText = a.tf("reply.updatedFile", map[string]any{"file": targetFile})
	}

	t.Messages = append(t.Messages, &Message{
		ID: a.nextID("msg-a"),
		Reasoning: &ReasoningBlock{
			ID:       a.nextID("rs"),
			Duration: "2s",
			Steps: []string{
				"分析补充指令：" + text,
				"更新 " + targetFile + " 并复跑当前 worktree 测试。",
			},
		},
		Text: replyText,
		Tools: &ToolCallGroup{
			ID:    tgID,
			Label: "Used 2 tools",
			Open:  false,
			Items: []*ToolCallItem{
				{ID: tgID + "-1", Kind: "edit", Label: "Edited " + targetFile, Meta: "0.8s", Detail: "Applied follow-up changes in worktree."},
				{ID: tgID + "-2", Kind: "file", Label: "Verified tests in worktree", Meta: "1.1s", Detail: "All checks passed."},
			},
		},
	})
	t.Status = StatusReady
	t.TerminalLogs = append(t.TerminalLogs, "✓ Updated "+targetFile+" and verified tests.")
}

type existingWorktreeOption struct {
	RepoID       string
	Branch       string
	ShortBranch  string
	BaseBranch   string
	WorktreePath string
	IsDemo       bool
}

func (a *App) existingWorktreesForRepo(repoID string) []existingWorktreeOption {
	if repoID == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []existingWorktreeOption
	for _, th := range a.Threads {
		if th.RepoID != repoID || !th.isWorktree() || strings.TrimSpace(th.WorktreePath) == "" {
			continue
		}
		key := normalizeWorktreeKey(repoID, th.WorktreePath, th.Branch)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, existingWorktreeOption{
			RepoID:       repoID,
			Branch:       th.Branch,
			ShortBranch:  th.shortBranch(),
			BaseBranch:   th.BaseBranch,
			WorktreePath: th.WorktreePath,
			IsDemo:       th.IsDemo,
		})
	}
	return out
}

func (a *App) syncExistingWorktreeTarget(tab *ChatTab, repo Repo) {
	if tab == nil {
		return
	}
	opts := a.existingWorktreesForRepo(repo.ID)
	if len(opts) == 0 {
		tab.clearWorktreeTarget()
		return
	}
	if tab.TargetWorktreePath != "" && tab.TargetRepoID == repo.ID {
		curKey := normalizeWorktreeKey(repo.ID, tab.TargetWorktreePath, tab.TargetBranch)
		for _, o := range opts {
			if normalizeWorktreeKey(o.RepoID, o.WorktreePath, o.Branch) == curKey {
				return
			}
		}
	}
	first := opts[0]
	tab.TargetRepoID = first.RepoID
	tab.TargetBranch = first.Branch
	tab.TargetBaseBranch = first.BaseBranch
	tab.TargetWorktreePath = first.WorktreePath
	tab.TargetIsDemo = first.IsDemo
}

func (a *App) hasOnlyDemoRepos() bool {
	if len(a.Repos) == 0 {
		return false
	}
	for _, r := range a.Repos {
		if !r.IsDemo {
			return false
		}
	}
	return true
}

func (a *App) createThreadInTab(pane *ChatPane, tab *ChatTab) {
	prompt := strings.TrimSpace(tab.NewPrompt)
	atts := cloneAttachments(tab.Attachments)
	if prompt == "" && len(atts) == 0 {
		a.toast(a.t("toast.emptyPrompt"))
		return
	}
	model := a.syncBlankAgent(tab)
	if agent.IsGoalCommand(agent.Provider(model.Provider), prompt) && len(atts) > 0 {
		a.toast(a.t("goal.textOnly"))
		return
	}
	if model.Provider == "" {
		a.toast(a.agentUnavailableLabel(""))
		return
	}
	a.focusPane(pane)

	effectiveMode := tab.NewSessionMode
	if len(a.Repos) == 0 {
		effectiveMode = NewSessionQuick
	} else if tab.TargetWorktreePath != "" && effectiveMode == NewSessionWorktree {
		effectiveMode = NewSessionExistingWorktree
	}

	titleSrc := prompt
	if titleSrc == "" && len(atts) > 0 {
		titleSrc = atts[0].Name
	}
	title := promptTitle(titleSrc)
	agentPrompt, imagePaths := buildAgentPromptWithAttachments(prompt, atts)

	id := a.nextID("th")
	modelID := strings.TrimSpace(tab.NewModelID)
	if modelID == "" {
		modelID = a.defaultModelIDFor(model.Provider)
	}
	effort := strings.TrimSpace(tab.NewEffort)
	if effort == "" {
		effort = a.defaultEffortFor(model.Provider)
	}
	displayLabel := a.composerModelLabel(model.Provider, modelID, effort, false)
	mode := agent.NormalizePermissionMode(agent.Provider(model.Provider), tab.NewMode)

	// Case 0: Lightweight conversation without a repository or Git worktree.
	if effectiveMode == NewSessionQuick {
		isDemo := a.Runner == nil && a.hasOnlyDemoRepos()
		a.rememberModelSelection(model.Provider, modelID, effort, !isDemo)
		a.rememberModeSelection(model.Provider, mode, !isDemo)
		reply := &Message{
			ID:           a.nextID("msg-a"),
			ThinkingLive: !isDemo && a.Runner != nil,
		}
		th := &Thread{
			ID:          id,
			Title:       title,
			Workspace:   WorkspaceQuick,
			Provider:    model.Provider,
			ModelID:     modelID,
			Effort:      effort,
			ServiceTier: tab.NewServiceTier,
			ModelLabel:  displayLabel,
			Mode:        mode,
			Status:      StatusRunning,
			Elapsed:     "0m 00s",
			IsDemo:      isDemo,
			Messages: []*Message{
				{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		if th.IsDemo || a.Runner == nil {
			reply.Text = a.tf("reply.startedQuickChat", map[string]any{
				"model": displayLabel,
			})
			th.Status = StatusReady
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		tab.bindThread(th)
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.clearWorktreeTarget()
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		if !th.IsDemo {
			a.savePreferences()
		}
		if !th.IsDemo && a.Runner != nil {
			a.launchAgentTurnWithImages(th, reply, agentPrompt, imagePaths)
		}
		return
	}

	if len(a.Repos) == 0 {
		a.toast(a.t("sidebar.addRepoTitle"))
		return
	}
	repo := a.Repos[tab.NewRepoIdx%len(a.Repos)]
	if repo.NonGit {
		// Non-Git and multi-repo parent folders always launch directly in the folder.
		effectiveMode = NewSessionMainRepo
	}
	bases := a.repoBranches(repo)
	base := ""
	if len(bases) > 0 {
		base = bases[tab.NewBranchIdx%len(bases)]
	}
	slug := a.branchSlugForPrompt(titleSrc)
	branch := "task/" + slug
	if !repo.NonGit {
		a.rememberRepoBranch(repo, base)
	}
	a.rememberModelSelection(model.Provider, modelID, effort, !repo.IsDemo)
	a.rememberModeSelection(model.Provider, mode, !repo.IsDemo)

	// Case 1: Main repository checkout or local folder directory (no new `git worktree add`).
	if effectiveMode == NewSessionMainRepo {
		mainBranch := ""
		if !repo.NonGit {
			mainBranch = repo.BaseBranch
			if mainBranch == "" {
				mainBranch = base
			}
		}
		reply := &Message{
			ID:           a.nextID("msg-a"),
			ThinkingLive: !repo.IsDemo && a.Runner != nil,
		}
		th := &Thread{
			ID:           id,
			RepoID:       repo.ID,
			Title:        title,
			Branch:       mainBranch,
			BaseBranch:   mainBranch,
			WorktreePath: repo.Path,
			Workspace:    WorkspaceMainRepo,
			Provider:     model.Provider,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  tab.NewServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusRunning,
			Elapsed:      "0m 00s",
			IsDemo:       repo.IsDemo,
			Messages: []*Message{
				{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		if th.IsDemo || a.Runner == nil {
			if repo.NonGit {
				reply.Text = a.tf("reply.openedInFolder", map[string]any{
					"folder": repo.Name,
					"model":  displayLabel,
				})
			} else {
				reply.Text = a.tf("reply.openedInMainRepo", map[string]any{
					"repo":   repo.Name,
					"branch": mainBranch,
					"model":  displayLabel,
				})
			}
			th.Status = StatusReady
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		tab.bindThread(th)
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.clearWorktreeTarget()
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		if !th.IsDemo {
			a.savePreferences()
		}
		if !th.IsDemo && a.Runner != nil {
			a.launchAgentTurnWithImages(th, reply, agentPrompt, imagePaths)
			if a.threadHasGitDiffs(th) {
				a.refreshThreadDiffsAsync(th, nil, false)
			}
		}
		return
	}

	// Case 2: Existing linked worktree (chosen from canvas or sidebar "+" button).
	if effectiveMode == NewSessionExistingWorktree {
		if tab.TargetWorktreePath == "" {
			a.syncExistingWorktreeTarget(tab, repo)
		}
		if tab.TargetWorktreePath == "" {
			a.toast(a.t("toast.noExistingWorktree"))
			return
		}
		targetRepoID := tab.TargetRepoID
		if targetRepoID == "" {
			targetRepoID = repo.ID
		}
		targetBranch := tab.TargetBranch
		if targetBranch == "" {
			targetBranch = branch
		}
		targetBase := tab.TargetBaseBranch
		if targetBase == "" {
			targetBase = base
		}
		reply := &Message{
			ID:           a.nextID("msg-a"),
			ThinkingLive: !tab.TargetIsDemo && a.Runner != nil,
		}
		th := &Thread{
			ID:           id,
			RepoID:       targetRepoID,
			Title:        title,
			Branch:       targetBranch,
			BaseBranch:   targetBase,
			WorktreePath: tab.TargetWorktreePath,
			Workspace:    WorkspaceWorktree,
			Provider:     model.Provider,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  tab.NewServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusRunning,
			Elapsed:      "0m 00s",
			IsDemo:       tab.TargetIsDemo,
			Messages: []*Message{
				{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		if th.IsDemo || a.Runner == nil {
			reply.Text = a.tf("reply.openedInWorktree", map[string]any{
				"branch": targetBranch,
				"model":  displayLabel,
			})
			th.Status = StatusReady
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		tab.bindThread(th)
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.clearWorktreeTarget()
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		if !th.IsDemo && a.Runner != nil {
			a.savePreferences()
			a.launchAgentTurnWithImages(th, reply, agentPrompt, imagePaths)
			a.refreshThreadDiffsAsync(th, nil, false)
		}
		return
	}

	a.rememberRepoBranch(repo, base)

	// Case 3: New isolated Git worktree.
	if !repo.IsDemo && a.Runner != nil {
		wt := a.computeWorktreePath(repo, slug)
		reply := &Message{
			ID:           a.nextID("msg-a"),
			ThinkingLive: true,
		}
		th := &Thread{
			ID:           id,
			RepoID:       repo.ID,
			Title:        title,
			Branch:       branch,
			BaseBranch:   base,
			WorktreePath: wt,
			Workspace:    WorkspaceWorktree,
			Provider:     model.Provider,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  tab.NewServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusRunning,
			Elapsed:      "0m 00s",
			IsDemo:       false,
			Messages: []*Message{
				{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
				reply,
			},
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		tab.bindThread(th)
		tab.NewPrompt = ""
		tab.Attachments = nil
		tab.ForceScrollBottom = true
		a.ActiveThreadID = th.ID
		a.ActiveFileIdx = 0
		a.startRealWorktreeAndAgentWithImages(repo, th, reply, agentPrompt, imagePaths)
		return
	}

	wt := repo.Path + "/.worktrees/" + slug
	draft := fmt.Sprintf("package %s\n\nimport \"context\"\n\n// Draft scaffold generated by %s.\nfunc Execute(ctx context.Context) error {\n\treturn nil\n}\n", sanitizePkg(slug), model.CLI)
	th := &Thread{
		ID:           id,
		RepoID:       repo.ID,
		Title:        title,
		Branch:       branch,
		BaseBranch:   base,
		WorktreePath: wt,
		Workspace:    WorkspaceWorktree,
		Provider:     model.Provider,
		ModelID:      modelID,
		Effort:       effort,
		ServiceTier:  tab.NewServiceTier,
		ModelLabel:   displayLabel,
		Mode:         mode,
		Status:       StatusRunning,
		Elapsed:      "0m 02s",
		IsDemo:       true,
		Files: []*DiffFile{
			newDiffFile("handler.go", "internal/"+slug+"/handler.go", "A", "", draft),
		},
		Messages: []*Message{
			{ID: a.nextID("msg-u"), IsUser: true, Text: prompt, Attachments: atts},
			{
				ID:           a.nextID("msg-a"),
				ThinkingLive: true,
				Text: a.tf("reply.startedWorktree", map[string]any{
					"repo":   repo.Name,
					"branch": branch,
					"model":  model.Label,
				}),
				Tools: &ToolCallGroup{
					ID:    a.nextID("tg"),
					Label: "Using 1 tool",
					Open:  true,
					Items: []*ToolCallItem{
						{
							ID:      a.nextID("tc"),
							Kind:    "search",
							Label:   "Scanning " + repo.Name + " worktree",
							Meta:    "running",
							Running: true,
							Detail:  fmt.Sprintf("git worktree add -b %s %s origin/%s", branch, wt, base),
						},
					},
				},
			},
		},
		TerminalLogs: []string{
			fmt.Sprintf("[worktree] git worktree add -b %s %s origin/%s", branch, wt, base),
			fmt.Sprintf("$ %s %q", model.CLI, prompt),
		},
	}

	a.Threads = append([]*Thread{th}, a.Threads...)
	tab.bindThread(th)
	tab.NewPrompt = ""
	tab.Attachments = nil
	tab.ForceScrollBottom = true
	a.ActiveThreadID = th.ID
	a.ActiveFileIdx = 0
}

func (a *App) simulateBackgroundHook() {
	c := a.uiCtx
	var target *Thread
	for _, t := range a.Threads {
		if t.ID != a.ActiveThreadID {
			target = t
			break
		}
	}
	if target == nil {
		target = a.activeThread()
	}
	if target == nil {
		return
	}
	headline := "Run git push -u origin " + target.Branch
	target.Status = StatusWaiting
	target.Messages = append(target.Messages, &Message{
		ID:   a.nextID("msg-hook"),
		Text: a.t("reply.hookPushPrompt"),
		Approvals: []*ApprovalCard{{
			ID:       a.nextID("ap"),
			Risk:     "high",
			Headline: headline,
			Note:     a.t("reply.hookPushNote"),
			Params: []ApprovalParam{
				{Key: "Worktree", Value: target.WorktreePath},
				{Key: "Branch", Value: target.Branch},
			},
			State: ApprovalPending,
		}},
	})
	tid := target.ID
	c.ToastAction(
		a.tf("toast.hookWaiting", map[string]any{"title": target.Title}),
		a.t("toast.hookAction"),
		func() { a.selectThread(tid) },
	)
}

// ConfirmDeleteState guards destructive Git worktree removal with a modal.
type ConfirmDeleteState struct {
	Open         bool
	ThreadID     string
	Branch       string
	WorktreePath string
	Checking     bool
	Removing     bool
	Inspection   git.WorktreeRemoval
	Err          error
	request      string
}

func (a *App) requestDeleteWorktree(t *Thread) {
	// Never offer destructive worktree removal on a main repo checkout or quick chat.
	if t == nil || !t.isWorktree() {
		return
	}
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false
	a.ConfirmDelete = ConfirmDeleteState{
		Open:         true,
		ThreadID:     t.ID,
		Branch:       t.Branch,
		WorktreePath: t.WorktreePath,
	}
	a.inspectWorktreeRemoval(t)
}

func (a *App) openCommitModal(t *Thread) {
	if t == nil {
		return
	}
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false
	msg := strings.TrimSpace(t.Title)
	if msg == "" {
		msg = "chore: update " + t.shortBranch()
	}
	a.CommitModal = CommitModalState{
		Open:      true,
		ThreadID:  t.ID,
		Branch:    t.Branch,
		FileCount: len(t.Files),
		Message:   msg,
		Push:      true,
	}
}

func repoBranchMemoryKey(r Repo) string {
	if p := strings.TrimSpace(r.Path); p != "" {
		return p
	}
	return r.ID
}

func (a *App) rememberRepoBranch(r Repo, branch string) {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return
	}
	key := repoBranchMemoryKey(r)
	if key == "" {
		return
	}
	if a.LastBaseBranches == nil {
		a.LastBaseBranches = map[string]string{}
	}
	if a.LastBaseBranches[key] == branch {
		return
	}
	a.LastBaseBranches[key] = branch
	if !r.IsDemo {
		a.savePreferences()
	}
}

func (a *App) preferredBaseBranch(r Repo) string {
	branches := a.repoBranches(r)
	if key := repoBranchMemoryKey(r); key != "" && a.LastBaseBranches != nil {
		if saved := strings.TrimSpace(a.LastBaseBranches[key]); saved != "" {
			if len(branches) == 0 || slices.Contains(branches, saved) {
				return saved
			}
		}
	}
	if len(branches) > 0 {
		return branches[0]
	}
	return "main"
}

func (a *App) preferredBranchIndex(r Repo) int {
	branches := a.repoBranches(r)
	want := a.preferredBaseBranch(r)
	for i, b := range branches {
		if b == want {
			return i
		}
	}
	return 0
}

func (a *App) rememberModelSelection(prov Provider, modelID, effort string, persist bool) {
	if prov == "" {
		return
	}
	modelID = strings.TrimSpace(modelID)
	effort = strings.TrimSpace(effort)
	if a.DefaultModels == nil {
		a.DefaultModels = map[Provider]string{}
	}
	if a.DefaultEfforts == nil {
		a.DefaultEfforts = map[Provider]string{}
	}
	changed := a.LastProvider != prov || a.DefaultModels[prov] != modelID || a.DefaultEfforts[prov] != effort
	a.LastProvider = prov
	a.DefaultModels[prov] = modelID
	a.DefaultEfforts[prov] = effort
	if persist && changed {
		a.savePreferences()
	}
}

func (a *App) rememberModeSelection(prov Provider, mode agent.PermissionMode, persist bool) {
	if prov == "" {
		return
	}
	norm := agent.NormalizePermissionMode(agent.Provider(prov), mode)
	if a.DefaultModes == nil {
		a.DefaultModes = map[Provider]agent.PermissionMode{}
	}
	changed := a.DefaultModes[prov] != norm
	a.DefaultModes[prov] = norm
	if persist && changed {
		a.savePreferences()
	}
}

func (a *App) openNewWorktreeModal(repo Repo) {
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker.Open = false

	base := ""
	targetMode := 0
	if repo.NonGit {
		targetMode = 1
	} else {
		base = a.preferredBaseBranch(repo)
	}
	prov := a.preferredAgent(a.selectableAgents()).Provider
	a.NewWorktree = NewWorktreeModalState{
		Open:           true,
		RepoID:         repo.ID,
		RepoName:       repo.Name,
		TargetMode:     targetMode,
		BranchName:     "",
		BaseBranch:     base,
		BranchDropOpen: false,
		BranchSearch:   "",
		AgentDropOpen:  false,
		Provider:       prov,
		ModelID:        a.defaultModelIDFor(prov),
		Effort:         a.defaultEffortFor(prov),
		ModelSearch:    "",
	}
}

func (a *App) submitNewWorktreeModal(repo Repo, openInTUI bool) {
	prov := a.NewWorktree.Provider
	if openInTUI && !a.canSelectAgent(prov) {
		a.toast(a.agentUnavailableLabel(""))
		return
	}
	rawBranch := strings.TrimSpace(a.NewWorktree.BranchName)
	baseBranch := strings.TrimSpace(a.NewWorktree.BaseBranch)
	if baseBranch == "" && !repo.NonGit {
		branches := a.repoBranches(repo)
		if len(branches) > 0 {
			baseBranch = branches[0]
		}
	}
	modelID := strings.TrimSpace(a.NewWorktree.ModelID)
	effort := strings.TrimSpace(a.NewWorktree.Effort)
	if prov == "" {
		// Opening the worktree in chat creates only the Git worktree. It can
		// keep a configured agent for when its CLI becomes available.
		prov = a.preferredAgent(a.enabledModels()).Provider
		modelID = a.defaultModelIDFor(prov)
		effort = a.defaultEffortFor(prov)
	}
	targetMode := a.NewWorktree.TargetMode
	if repo.NonGit {
		targetMode = 1
	}
	a.NewWorktree.Open = false
	a.NewWorktree.BranchDropOpen = false
	a.NewWorktree.AgentDropOpen = false

	displayLabel := a.composerModelLabel(prov, modelID, effort, false)
	mode := a.defaultModeFor(prov)
	if a.RepoCollapsed != nil {
		a.RepoCollapsed[repo.ID] = false
	}
	if a.NewWorktree.Provider != "" {
		a.rememberModelSelection(prov, modelID, effort, !repo.IsDemo)
	}

	// Direct Main Directory / Local Folder session: attach to repo.Path without creating a worktree.
	if targetMode == 1 {
		mainBranch := ""
		title := repo.Name
		if !repo.NonGit {
			mainBranch = repo.BaseBranch
			if mainBranch == "" {
				mainBranch = baseBranch
			}
			title = mainBranch
		}
		th := &Thread{
			ID:           a.nextID("th"),
			RepoID:       repo.ID,
			Title:        title,
			Branch:       mainBranch,
			BaseBranch:   mainBranch,
			WorktreePath: repo.Path,
			Workspace:    WorkspaceMainRepo,
			Provider:     prov,
			ModelID:      modelID,
			Effort:       effort,
			ServiceTier:  a.NewWorktree.ServiceTier,
			ModelLabel:   displayLabel,
			Mode:         mode,
			Status:       StatusReady,
			IsDemo:       repo.IsDemo,
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		pane := a.focusedPane()
		a.openThreadInPane(pane, th.ID)
		if openInTUI {
			if tab := pane.currentTab(); tab != nil {
				tab.ViewMode = 1
			}
			a.ensureAgentTUI(th, false)
		}
		if !repo.IsDemo {
			a.savePreferences()
			if a.threadHasGitDiffs(th) {
				a.refreshThreadDiffsAsync(th, nil, false)
			}
		}
		return
	}

	var slug, branch string
	if rawBranch == "" {
		slug = a.nextCodenameSlug()
		branch = "feat/" + slug
	} else if strings.Contains(rawBranch, "/") {
		branch = rawBranch
		slug = slugifyBranch(rawBranch)
	} else {
		slug = slugifyBranch(rawBranch)
		branch = "feat/" + slug
	}

	a.rememberRepoBranch(repo, baseBranch)

	wt := repo.Path + "/.worktrees/" + slug
	if !repo.IsDemo {
		wt = a.computeWorktreePath(repo, slug)
	}
	th := &Thread{
		ID:           a.nextID("th"),
		RepoID:       repo.ID,
		Title:        slug,
		Branch:       branch,
		BaseBranch:   baseBranch,
		WorktreePath: wt,
		Workspace:    WorkspaceWorktree,
		Provider:     prov,
		ModelID:      modelID,
		Effort:       effort,
		ServiceTier:  a.NewWorktree.ServiceTier,
		ModelLabel:   displayLabel,
		Mode:         mode,
		Status:       StatusReady,
		IsDemo:       repo.IsDemo,
	}
	a.Threads = append([]*Thread{th}, a.Threads...)
	pane := a.focusedPane()
	a.openThreadInPane(pane, th.ID)
	if openInTUI {
		if tab := pane.currentTab(); tab != nil {
			tab.ViewMode = 1
		}
	}
	if !repo.IsDemo {
		// Defer launching the interactive TUI until git worktree add has finished
		// creating the directory on disk so the CLI never starts in the wrong CWD.
		th.WorktreeCreating = true
		a.createStandaloneWorktreeAsync(repo, th, openInTUI)
	} else if openInTUI {
		a.ensureAgentTUI(th, false)
	}
}

// deleteSessionOnly removes a single agent conversation inside a multi-session
// worktree without deleting the underlying Git worktree or branch on disk.
func (a *App) togglePinThread(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	t.Pinned = !t.Pinned
	if !t.IsDemo {
		a.savePreferences()
	}
	a.markSidebar()
}

func (a *App) deleteSessionOnly(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	if a.stopBackgroundBefore(func() { a.deleteSessionOnly(id) }, t) {
		return
	}
	a.closeBackgroundThread(t)
	t.cancelTurn()
	if t.Term != nil {
		t.Term.Close()
		t.Term = nil
	}
	t.closeAgentTUI()
	title := t.displayTitle()
	a.Threads = slices.DeleteFunc(a.Threads, func(x *Thread) bool { return x.ID == id })
	a.removeThreadFromTabs(id)
	if len(a.Threads) > 0 && a.threadByID(a.ActiveThreadID) == nil {
		a.ActiveThreadID = a.Threads[0].ID
	} else if len(a.Threads) == 0 {
		a.ActiveThreadID = ""
	}
	a.ActiveFileIdx = 0
	if !t.IsDemo {
		a.savePreferences()
		a.publishRemoteEvent("workspace.updated", map[string]string{"thread_id": id})
	}
	_ = title
}

func (a *App) forgetWorktree(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	// Main-repo and quick-chat sessions do not own an isolated worktree; delete
	// only the single conversation without touching sibling sessions or disk files.
	if !t.isWorktree() {
		a.deleteSessionOnly(id)
		return
	}
	targetKey := threadWorktreeKey(t)
	isDemo := t.IsDemo

	siblings := slices.Collect(func(yield func(*Thread) bool) {
		for _, thread := range a.Threads {
			if thread.isWorktree() && threadWorktreeKey(thread) == targetKey && !yield(thread) {
				return
			}
		}
	})
	if a.stopBackgroundBefore(func() { a.forgetWorktree(id) }, siblings...) {
		return
	}
	// Deleting a worktree removes all sibling sessions sharing that worktree.
	var removedIDs []string
	for _, th := range a.Threads {
		if !th.isWorktree() || threadWorktreeKey(th) != targetKey {
			continue
		}
		a.closeBackgroundThread(th)
		th.cancelTurn()
		if closer, ok := a.Runner.(interface{ CloseThread(string) }); ok {
			closer.CloseThread(th.ID)
		}
		if th.Term != nil {
			th.Term.Close()
			th.Term = nil
		}
		th.closeAgentTUI()
		removedIDs = append(removedIDs, th.ID)
	}
	a.Threads = slices.DeleteFunc(a.Threads, func(x *Thread) bool {
		return x.isWorktree() && threadWorktreeKey(x) == targetKey
	})
	for _, rid := range removedIDs {
		a.removeThreadFromTabs(rid)
	}
	if len(a.Threads) > 0 && a.threadByID(a.ActiveThreadID) == nil {
		a.ActiveThreadID = a.Threads[0].ID
	} else if len(a.Threads) == 0 {
		a.ActiveThreadID = ""
	}
	a.ActiveFileIdx = 0
	if !isDemo {
		a.savePreferences()
		a.publishRemoteEvent("workspace.updated", map[string]string{"thread_id": id})
	}
}

// removeRepo unregisters a repository from MyCode's sidebar and closes its open
// session tabs without deleting any files or Git worktrees on disk.
func (a *App) removeRepo(repoID string) {
	repo := a.repoByID(repoID)
	if repo == nil {
		return
	}
	repoName := repo.Name
	isDemo := repo.IsDemo
	var threads []*Thread
	for _, thread := range a.Threads {
		if thread.RepoID == repoID {
			threads = append(threads, thread)
		}
	}
	if a.stopBackgroundBefore(func() { a.removeRepo(repoID) }, threads...) {
		return
	}

	var removedIDs []string
	for _, th := range a.Threads {
		if th.RepoID != repoID {
			continue
		}
		a.closeBackgroundThread(th)
		th.cancelTurn()
		if closer, ok := a.Runner.(interface{ CloseThread(string) }); ok {
			closer.CloseThread(th.ID)
		}
		if th.Term != nil {
			th.Term.Close()
			th.Term = nil
		}
		th.closeAgentTUI()
		removedIDs = append(removedIDs, th.ID)
	}
	a.Threads = slices.DeleteFunc(a.Threads, func(x *Thread) bool { return x.RepoID == repoID })
	for _, tid := range removedIDs {
		a.removeThreadFromTabs(tid)
	}
	a.Repos = removeRepoByID(a.Repos, repoID)
	if len(a.Threads) > 0 && a.threadByID(a.ActiveThreadID) == nil {
		a.ActiveThreadID = a.Threads[0].ID
	} else if len(a.Threads) == 0 {
		a.ActiveThreadID = ""
	}
	a.ActiveFileIdx = 0
	if !isDemo {
		a.savePreferences()
	}
	_ = repoName
}

var mycodeCodenames = []string{
	"swift-harbor", "calm-reef", "coral-bay", "silver-tide",
	"cobalt-creek", "amber-wave", "clear-inlet", "pine-fjord",
	"bright-pier", "mist-shoal", "cedar-brook", "north-wind",
}

func (a *App) nextCodenameSlug() string {
	used := map[string]bool{}
	for _, th := range a.Threads {
		used[th.shortBranch()] = true
		used[th.Branch] = true
	}
	for i := 0; i < len(mycodeCodenames); i++ {
		cand := mycodeCodenames[(a.seq+i)%len(mycodeCodenames)]
		if !used[cand] && !used["feat/"+cand] {
			return cand
		}
	}
	return fmt.Sprintf("mycode-%d", a.seq+1)
}

func (a *App) branchSlugForPrompt(prompt string) string {
	if s := slugifyBranchRaw(prompt); s != "" {
		return s
	}
	return a.nextCodenameSlug()
}

func slugifyBranch(s string) string {
	if out := slugifyBranchRaw(s); out != "" {
		return out
	}
	return mycodeCodenames[0]
}

func slugifyBranchRaw(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 22 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func sanitizePkg(slug string) string {
	var b strings.Builder
	for _, r := range slug {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "task"
	}
	return b.String()
}

func promptTitle(text string) string {
	return truncateRunes(strings.Join(strings.Fields(text), " "), 44)
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "…"
}

// Package config persists lightweight local user preferences (onboarding
// completion, language preference, and enabled coding agents) as atomic JSON.
package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SavedRepo persists a user-registered local repository or folder across launches.
type SavedRepo struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Path       string   `json:"path"`
	BaseBranch string   `json:"base_branch,omitempty"`
	NonGit     bool     `json:"non_git,omitempty"`
	SubRepos   []string `json:"sub_repos,omitempty"`
	RemoteHost string   `json:"remote_host,omitempty"`
	RemoteSlug string   `json:"remote_slug,omitempty"`
	AvatarPath string   `json:"avatar_path,omitempty"`
}

// SavedToolItem persists one completed tool execution row in a chat turn.
type SavedToolItem struct {
	ID       string   `json:"id"`
	ParentID string   `json:"parent_id,omitempty"`
	Kind     string   `json:"kind"`
	Action   string   `json:"action,omitempty"`
	Target   string   `json:"target,omitempty"`
	Summary  string   `json:"summary,omitempty"`
	Command  string   `json:"command,omitempty"`
	Label    string   `json:"label"`
	HookName string   `json:"hook_name,omitempty"`
	Meta     string   `json:"meta,omitempty"`
	Detail   string   `json:"detail,omitempty"`
	Images   []string `json:"images,omitempty"`
	ExitCode *int     `json:"exit_code,omitempty"`
	Failed   bool     `json:"failed,omitempty"`
	Approval string   `json:"approval,omitempty"`
	// A missing offset in older history places the activity before the reply.
	TextOffset int `json:"text_offset,omitempty"`
}

type SavedPlanStep struct {
	Title  string `json:"title"`
	Status string `json:"status"`
}

type SavedUsage struct {
	InputTokens    int     `json:"input_tokens,omitempty"`
	OutputTokens   int     `json:"output_tokens,omitempty"`
	CachedTokens   int     `json:"cached_tokens,omitempty"`
	ThinkingTokens int     `json:"thinking_tokens,omitempty"`
	TotalTokens    int     `json:"total_tokens,omitempty"`
	ContextUsed    int     `json:"context_used,omitempty"`
	ContextWindow  int     `json:"context_window,omitempty"`
	CostUSD        float64 `json:"cost_usd,omitempty"`
	DurationMs     int64   `json:"duration_ms,omitempty"`
	TTFTMs         int64   `json:"ttft_ms,omitempty"`
	TokensPerSec   float64 `json:"tokens_per_sec,omitempty"`
}

// SavedUsageStep persists one individual LLM API call step inside a turn.
// Field layout must remain identical to mycodeui.UsageStep.
type SavedUsageStep struct {
	StepID         string  `json:"step_id,omitempty"`
	Model          string  `json:"model,omitempty"`
	Effort         string  `json:"effort,omitempty"`
	StartedAtUnix  int64   `json:"started_at_unix,omitempty"`
	DurationMs     int64   `json:"duration_ms,omitempty"`
	TTFTMs         int64   `json:"ttft_ms,omitempty"`
	FirstItemMs    int64   `json:"first_item_ms,omitempty"`
	TokensPerSec   float64 `json:"tokens_per_sec,omitempty"`
	InputTokens    int     `json:"input_tokens,omitempty"`
	OutputTokens   int     `json:"output_tokens,omitempty"`
	CachedTokens   int     `json:"cached_tokens,omitempty"`
	ThinkingTokens int     `json:"thinking_tokens,omitempty"`
	TotalTokens    int     `json:"total_tokens,omitempty"`
	ContextUsed    int     `json:"context_used,omitempty"`
	ContextWindow  int     `json:"context_window,omitempty"`
	CostUSD        float64 `json:"cost_usd,omitempty"`
	IsCompact      bool    `json:"is_compact,omitempty"`
}

type SavedApproval struct {
	ToolID   string `json:"tool_id,omitempty"`
	Headline string `json:"headline"`
	Decision string `json:"decision"`
}

type SavedChangedFile struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	ChangeKind string `json:"change_kind,omitempty"`
	Added      int    `json:"added,omitempty"`
	Deleted    int    `json:"deleted,omitempty"`
}

type SavedPRBadge struct {
	Repo   string `json:"repo"`
	Number string `json:"number"`
	Title  string `json:"title,omitempty"`
	URL    string `json:"url"`
}

// SavedAgentRun links a chat message to its background event journal.
type SavedAgentRun struct {
	ID        string          `json:"id"`
	StartedAt time.Time       `json:"started_at"`
	Request   json.RawMessage `json:"request,omitempty"`
}

// SavedTurnRecovery checkpoints an active or restart-interrupted turn so MyCode
// can reconcile upstream completion or offer 1-click / automatic resumption.
type SavedTurnRecovery struct {
	Prompt          string    `json:"prompt,omitempty"`
	Images          []string  `json:"images,omitempty"`
	Files           []string  `json:"files,omitempty"`
	SessionID       string    `json:"session_id,omitempty"`
	StartedAt       time.Time `json:"started_at,omitempty"`
	InterruptedAt   time.Time `json:"interrupted_at,omitempty"`
	Reason          string    `json:"reason,omitempty"` // "restart", "daemon_lost", "interrupted"
	AutoResumeCount int       `json:"auto_resume_count,omitempty"`
	ManualOnly      bool      `json:"manual_only,omitempty"` // Never replay an orchestration step outside its original graph.
	Pending         bool      `json:"pending,omitempty"`     // true while turn was live when saved
}

// RestartRecoveryMode values controlling how interrupted sessions behave on startup.
const (
	RestartRecoveryPrompt = 0 // Show inline 1-click Recovery Card (default)
	RestartRecoveryAuto   = 1 // Auto-resume interrupted runs on startup (max 1x per turn)
	RestartRecoveryOff    = 2 // Keep partial transcript only
)

// NormalizeRestartRecoveryMode clamps v to a valid RestartRecoveryMode constant.
func NormalizeRestartRecoveryMode(v int) int {
	switch v {
	case RestartRecoveryAuto, RestartRecoveryOff:
		return v
	default:
		return RestartRecoveryPrompt
	}
}

// MotionMode values controlling MyCode's desktop animation intensity.
const (
	MotionModeSystem  = 0 // Follow OS Reduce Motion preference (default)
	MotionModeFull    = 1 // Full smooth desktop animations
	MotionModeReduced = 2 // Reduced motion (opacity fades, no large travel)
)

// NormalizeMotionMode clamps v to a valid MotionMode constant.
func NormalizeMotionMode(v int) int {
	switch v {
	case MotionModeFull, MotionModeReduced:
		return v
	default:
		return MotionModeSystem
	}
}

// SavedCI keeps the initiating turn and its checks together across restarts.
// URL is empty until the pushed branch has an associated PR.
type SavedCI struct {
	Started int64  `json:"started"`
	Branch  string `json:"branch"`
	Head    string `json:"head"`
	URL     string `json:"url,omitempty"`
	Result  string `json:"result,omitempty"`
}

// SavedExecution keeps attempt identity and launch-time routing through
// compaction, retries, provider switches and restarts.
type SavedExecution struct {
	ID       string `json:"id"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	RetryOf  string `json:"retry_of,omitempty"`
}

// SavedQueuedPrompt stores pending drafts in the transcript, without grants,
// plugin content or any attachment paths. Restored drafts require manual send.
type SavedQueuedPrompt struct {
	ID           string    `json:"id"`
	Text         string    `json:"text"`
	SentAt       time.Time `json:"sent_at,omitzero"`
	QuotedFiles  []string  `json:"quoted_files,omitempty"`
	NeedsContext bool      `json:"needs_context,omitempty"`
}

// SavedMessage persists a chat turn (user prompt or assistant reply with
// reasoning and tool summary) so real worktree conversations survive restarts.
type SavedMessage struct {
	Queue             []SavedQueuedPrompt `json:"queue,omitempty"`
	Execution         SavedExecution      `json:"execution,omitzero"`
	StartedAt         time.Time           `json:"started_at,omitzero"`
	HandoffFrom       string              `json:"handoff_from,omitempty"`
	HandoffTo         string              `json:"handoff_to,omitempty"`
	AutoHandoff       bool                `json:"auto_handoff,omitempty"`
	Outcome           string              `json:"outcome,omitempty"`
	ID                string              `json:"id"`
	IsUser            bool                `json:"is_user,omitempty"`
	Text              string              `json:"text,omitempty"`
	SentAt            time.Time           `json:"sent_at,omitzero"`
	FinishedAt        time.Time           `json:"finished_at,omitzero"`
	ReasoningDuration string              `json:"reasoning_duration,omitempty"`
	ReasoningSteps    []string            `json:"reasoning_steps,omitempty"`
	Tools             []SavedToolItem     `json:"tools,omitempty"`
	TimelineRecorded  bool                `json:"timeline_recorded,omitempty"`
	Plan              []SavedPlanStep     `json:"plan,omitempty"`
	Usage             *SavedUsage         `json:"usage,omitempty"`
	UsageSteps        []SavedUsageStep    `json:"usage_steps,omitempty"`
	Questions         json.RawMessage     `json:"questions,omitempty"`
	Approvals         []SavedApproval     `json:"approvals,omitempty"`
	ChangedFiles      []SavedChangedFile  `json:"changed_files,omitempty"`
	CI                []SavedCI           `json:"ci,omitempty"`
	CreatedPR         *SavedPRBadge       `json:"created_pr,omitempty"`
	WorkDuration      string              `json:"work_duration,omitempty"`
	BackgroundRun     *SavedAgentRun      `json:"background_run,omitempty"`
	Recovery          *SavedTurnRecovery  `json:"recovery,omitempty"`
}

// SavedGoal stores the latest session goal without any pending actions.
type SavedGoal struct {
	Objective       string `json:"objective"`
	Status          string `json:"status"`
	ID              string `json:"id,omitempty"`
	TimeUsedSeconds int64  `json:"timeUsedSeconds,omitempty"`
	TokensUsed      int64  `json:"tokensUsed,omitempty"`
	TokenBudget     int64  `json:"tokenBudget,omitempty"`
	Checks          int    `json:"checks,omitempty"`
	LastCheck       string `json:"lastCheck,omitempty"`
}

// DeferredHistory describes an unchanged prefix retained in SQLite. It never
// appears in a JSON export. Usage has no prompts or tool content.
type DeferredHistory struct {
	Count       int
	MaxSequence int
	Usage       []SavedMessageUsage
}

// SavedMessageUsage keeps only the fields needed for totals on inactive tabs.
type SavedMessageUsage struct {
	ID         string           `json:"id"`
	StartedAt  time.Time        `json:"started_at,omitzero"`
	FinishedAt time.Time        `json:"finished_at,omitzero"`
	Usage      *SavedUsage      `json:"usage,omitempty"`
	UsageSteps []SavedUsageStep `json:"usage_steps,omitempty"`
}

// SavedThread persists a conversation and its CLI session ID (isolated Git
// worktree, main repository directory, or lightweight no-repo quick chat).
type SavedThread struct {
	History      *DeferredHistory  `json:"-"`
	Goal         *SavedGoal        `json:"goal,omitempty"`
	Unread       bool              `json:"unread,omitempty"`
	ID           string            `json:"id"`
	RepoID       string            `json:"repo_id,omitempty"`
	Title        string            `json:"title"`
	CustomTitle  string            `json:"custom_title,omitempty"`
	Branch       string            `json:"branch,omitempty"`
	BaseBranch   string            `json:"base_branch,omitempty"`
	WorktreePath string            `json:"worktree_path,omitempty"`
	Workspace    string            `json:"workspace,omitempty"` // "", "worktree", "main", "quick"
	Provider     string            `json:"provider"`
	ModelID      string            `json:"model_id,omitempty"`
	ServiceTier  string            `json:"service_tier,omitempty"`
	Effort       string            `json:"effort,omitempty"`
	ModelLabel   string            `json:"model_label"`
	SessionID    string            `json:"session_id,omitempty"`
	Mode         int               `json:"mode,omitempty"`
	ModeKey      string            `json:"mode_key,omitempty"`
	Pinned       bool              `json:"pinned,omitempty"`
	ReviewNotes  []SavedReviewNote `json:"review_notes,omitempty"`
	Messages     []SavedMessage    `json:"messages,omitempty"`

	HandoffGoal       string `json:"handoff_goal,omitempty"`
	HandoffSource     string `json:"handoff_source,omitempty"`
	ContextWindowID   string `json:"context_window_id,omitempty"`
	LastActiveUnix    int64  `json:"last_active_unix,omitempty"`
	SidebarGroup      string `json:"sidebar_group,omitempty"`
	SidebarBadge      string `json:"sidebar_badge,omitempty"`
	SourcePlugin      string `json:"source_plugin,omitempty"`
	PersonaEntityID   string `json:"persona_entity_id,omitempty"`
	HiddenFromSidebar bool   `json:"hidden_from_sidebar,omitempty"`
}

type SavedReviewNote struct {
	ID       string            `json:"id"`
	Anchor   SavedReviewAnchor `json:"anchor"`
	Text     string            `json:"text"`
	Resolved bool              `json:"resolved,omitempty"`
}

type SavedReviewAnchor struct {
	Path    string   `json:"path"`
	Old     bool     `json:"old,omitempty"`
	Start   int      `json:"start"`
	End     int      `json:"end"`
	Offset  int      `json:"offset"`
	Context []string `json:"context"`
	Digest  string   `json:"digest"`
}

// Typography preference bounds (base body size in DIPs).
const (
	DefaultFontSize = 14
	MinFontSize     = 11
	MaxFontSize     = 18
)

// ClampFontSize normalizes a persisted or user-requested font size into
// [MinFontSize, MaxFontSize], treating non-positive values as DefaultFontSize.
func ClampFontSize(size int) int {
	if size <= 0 {
		return DefaultFontSize
	}
	if size < MinFontSize {
		return MinFontSize
	}
	if size > MaxFontSize {
		return MaxFontSize
	}
	return size
}

// SavedTab stores the identity and display properties of an open chat tab.
type SavedTab struct {
	ThreadID string `json:"thread_id,omitempty"`
	Title    string `json:"title,omitempty"`
	Pinned   bool   `json:"pinned,omitempty"`
	Color    int    `json:"color,omitempty"`
}

// SavedPane stores a tab group or a split with two child panes.
type SavedPane struct {
	First     *SavedPane `json:"first,omitempty"`
	Second    *SavedPane `json:"second,omitempty"`
	Vertical  bool       `json:"vertical,omitempty"`
	Ratio     float32    `json:"ratio,omitempty"`
	Tabs      []SavedTab `json:"tabs,omitempty"`
	ActiveTab int        `json:"active_tab,omitempty"`
	Focused   bool       `json:"focused,omitempty"`
}

// SavedSSHServer persists a remote SSH development machine entry.
type SavedSSHServer struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Host         string `json:"host"`
	User         string `json:"user,omitempty"`
	Port         int    `json:"port,omitempty"`
	Auth         string `json:"auth,omitempty"`
	IdentityFile string `json:"identity_file,omitempty"`
	RemoteDir    string `json:"remote_dir,omitempty"`
	RemotePort   int    `json:"remote_port,omitempty"`
}

// SavedSidebar records the user's folds independently of temporary search results.
type SavedSidebar struct {
	Hidden                 bool            `json:"hidden,omitempty"`
	PinnedCollapsed        bool            `json:"pinned_collapsed,omitempty"`
	ProjectsCollapsed      bool            `json:"projects_collapsed,omitempty"`
	ChatsCollapsed         bool            `json:"chats_collapsed,omitempty"`
	ProjectSort            string          `json:"project_sort,omitempty"`      // "", "name", "recent"
	ProjectDisplay         string          `json:"project_display,omitempty"`   // "", "flat"
	ProjectFilterID        string          `json:"project_filter_id,omitempty"` // "", or specific Repo.ID
	CollapsedRepos         map[string]bool `json:"collapsed_repos,omitempty"`
	CollapsedWorktrees     map[string]bool `json:"collapsed_worktrees,omitempty"`
	PluginSectionCollapsed map[string]bool `json:"plugin_section_collapsed,omitempty"`
}

// Preferences stores MyCode's first-launch and workspace settings.
type Preferences struct {
	// WorkspaceRevision identifies the SQLite commit mirrored by this JSON index.
	WorkspaceRevision     int64             `json:"workspace_revision,omitempty"`
	Onboarded             bool              `json:"onboarded"`
	Locale                string            `json:"locale"` // "" = follow system, "en", "zh-Hans"
	EnabledAgents         []string          `json:"enabled_agents"`
	QuotaAgents           []string          `json:"quota_agents,omitempty"`
	QuotaTopBarWindows    []string          `json:"quota_topbar_windows,omitempty"`     // multi-select period keys: "weekly", "5h", "daily", "monthly"
	QuotaTopBarWindowsSet bool              `json:"quota_topbar_windows_set,omitempty"` // true once user customized selection (allows empty = icon only)
	QuotaTopBarMetric     string            `json:"quota_topbar_metric,omitempty"`      // "remaining" (default) or "used"
	LastProvider          string            `json:"last_provider,omitempty"`
	DefaultModels         map[string]string `json:"default_models,omitempty"`
	DefaultEfforts        map[string]string `json:"default_efforts,omitempty"`
	DefaultModes          map[string]string `json:"default_modes,omitempty"`
	LastBaseBranches      map[string]string `json:"last_base_branches,omitempty"`
	Repos                 []SavedRepo       `json:"repos,omitempty"`
	Threads               []SavedThread     `json:"threads,omitempty"`
	ChatLayout            *SavedPane        `json:"chat_layout,omitempty"`
	Sidebar               SavedSidebar      `json:"sidebar,omitzero"`
	WorkspaceName         string            `json:"workspace_name,omitempty"`
	ExternalEditor        int               `json:"external_editor,omitempty"`    // 0 VS Code, 1 Cursor, 2 Zed, 3 Custom
	ExternalEditorID      string            `json:"external_editor_id,omitempty"` // Canonical installed editor ID (e.g. "vscode", "goland", "antigravity", "custom")
	CustomEditorCmd       string            `json:"custom_editor_cmd,omitempty"`
	TerminalShell         string            `json:"terminal_shell,omitempty"`    // "" follow $SHELL, "zsh", "bash", "fish", or custom path
	TerminalPosition      string            `json:"terminal_position,omitempty"` // "right" (default) or "bottom"
	ExternalTerminal      string            `json:"external_terminal,omitempty"` // "", "terminal", "iterm2", "ghostty", "warp"
	ThemeMode             int               `json:"theme_mode,omitempty"`        // 0 System, 1 Light, 2 Dark
	MotionMode            int               `json:"motion_mode,omitempty"`       // 0 System, 1 Full, 2 Reduced
	CompactDensity        bool              `json:"compact_density,omitempty"`
	FloatingCanvas        *bool             `json:"floating_canvas,omitempty"` // default true: detached topbar outside floating content card
	DiffLayout            int               `json:"diff_layout,omitempty"`     // 0 Unified, 1 Split
	FontSize              int               `json:"font_size,omitempty"`       // base body size in DIPs
	UIFont                string            `json:"ui_font,omitempty"`         // "" = default UI font stack
	MonoFont              string            `json:"mono_font,omitempty"`       // "" = default monospace font stack
	WorktreeRoot          string            `json:"worktree_root,omitempty"`
	BaseBranch            string            `json:"base_branch,omitempty"`
	RunSetupScript        bool              `json:"run_setup_script"`
	TmuxPersist           bool              `json:"tmux_persist"`
	NotifyApproval        bool              `json:"notify_approval"`
	NotifyComplete        bool              `json:"notify_complete"`
	NotifyError           *bool             `json:"notify_error,omitempty"` // default true
	NotifyOnlyBackground  bool              `json:"notify_only_background,omitempty"`
	NotifySound           *bool             `json:"notify_sound,omitempty"` // default true
	NotifyLevel           int               `json:"notify_level,omitempty"` // 0 Active banner, 1 Passive
	NotifyHidePreview     bool              `json:"notify_hide_preview,omitempty"`
	NotifyQuietEnabled    bool              `json:"notify_quiet_enabled,omitempty"`
	NotifyQuietStart      string            `json:"notify_quiet_start,omitempty"` // "HH:MM", default "22:00"
	NotifyQuietEnd        string            `json:"notify_quiet_end,omitempty"`   // "HH:MM", default "08:00"
	DockBadgeEnabled      *bool             `json:"dock_badge_enabled,omitempty"` // default true
	DockBadgeScope        int               `json:"dock_badge_scope,omitempty"`   // 0 unread, 1 waiting, 2 unread+waiting
	DockBounce            bool              `json:"dock_bounce,omitempty"`
	HookPort              string            `json:"hook_port,omitempty"`
	HideHookOutput        bool              `json:"hide_hook_output,omitempty"`
	ThinkingDisplayMode   string            `json:"thinking_display_mode,omitempty"` // "concise" (default), "detailed", or "minimal"
	DisableAutoUpdate     bool              `json:"disable_auto_update,omitempty"`
	SkippedVersion        string            `json:"skipped_version,omitempty"`
	BackgroundRuns        *bool             `json:"background_runs_enabled,omitempty"`
	RestartRecoveryMode   int               `json:"restart_recovery_mode,omitempty"` // 0 prompt, 1 auto-resume, 2 off
	KeepInMenuBar         *bool             `json:"keep_in_menu_bar,omitempty"`
	LaunchAtLogin         bool              `json:"launch_at_login,omitempty"`
	PreventSleep          bool              `json:"prevent_sleep,omitempty"`
	StartupBehavior       int               `json:"startup_behavior,omitempty"` // 0 restore last layout, 1 fresh chat
	ConfirmOnQuit         bool              `json:"confirm_on_quit,omitempty"`
	ProxyMode             int               `json:"proxy_mode,omitempty"` // 0 follow system, 1 direct, 2 custom
	ProxyURL              string            `json:"proxy_url,omitempty"`
	NoProxy               string            `json:"no_proxy,omitempty"`
	Shortcuts             map[string]string `json:"shortcuts,omitempty"` // action ID -> canonical chord (e.g. "Cmd+Shift+B") or "disabled"
	MobileSyncEnabled     *bool             `json:"mobile_sync_enabled,omitempty"`
	// MobileSyncNetwork selects the URL embedded in the pairing QR code:
	// "" auto-prefers Relay -> Custom -> Tailscale -> LAN,
	// "relay", "custom", "tailscale", or "lan" pins the corresponding route.
	MobileSyncNetwork        string           `json:"mobile_sync_network,omitempty"`
	CustomSyncURL            string           `json:"custom_sync_url,omitempty"`
	RelayEnabled             bool             `json:"relay_enabled,omitempty"`
	RelayURL                 string           `json:"relay_url,omitempty"`
	RelayHostID              string           `json:"relay_host_id,omitempty"`
	SSHServers               []SavedSSHServer `json:"ssh_servers,omitempty"`
	PluginMigrationDismissed bool             `json:"plugin_migration_dismissed,omitempty"`
}

// MobileSyncOn reports whether embedded LAN mobile sync should auto-start (default true).
func (p Preferences) MobileSyncOn() bool {
	return p.MobileSyncEnabled == nil || *p.MobileSyncEnabled
}

// KeepInMenuBarOn reports whether MyCode should show a menu bar icon and hide
// to the menu bar when the main window is closed (default true).
func (p Preferences) KeepInMenuBarOn() bool {
	return p.KeepInMenuBar == nil || *p.KeepInMenuBar
}

// NotifyErrorOn reports whether failed/interrupted agent turns should emit desktop alerts (default true).
func (p Preferences) NotifyErrorOn() bool {
	return p.NotifyError == nil || *p.NotifyError
}

// NotifySoundOn reports whether desktop notifications should play the system sound (default true).
func (p Preferences) NotifySoundOn() bool {
	return p.NotifySound == nil || *p.NotifySound
}

// DockBadgeOn reports whether MyCode should display a Dock icon unread/pending badge (default true).
func (p Preferences) DockBadgeOn() bool {
	return p.DockBadgeEnabled == nil || *p.DockBadgeEnabled
}

// Terminal dock positions for the built-in PTY terminal.
const (
	TerminalPositionRight  = "right"
	TerminalPositionBottom = "bottom"
)

// NormalizeTerminalPosition returns "bottom" or "right" (default).
func NormalizeTerminalPosition(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), TerminalPositionBottom) {
		return TerminalPositionBottom
	}
	return TerminalPositionRight
}

// Thinking & activity display modes in the chat timeline.
const (
	ThinkingDisplayConcise  = "concise"
	ThinkingDisplayDetailed = "detailed"
	ThinkingDisplayMinimal  = "minimal"
)

// NormalizeThinkingDisplayMode returns "detailed", "minimal", or "concise" (default).
func NormalizeThinkingDisplayMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ThinkingDisplayDetailed:
		return ThinkingDisplayDetailed
	case ThinkingDisplayMinimal:
		return ThinkingDisplayMinimal
	default:
		return ThinkingDisplayConcise
	}
}

// DefaultPreferences returns initial first-launch defaults (follow system
// language, Core built-in agents pre-selected for quick confirmation).
func DefaultPreferences() Preferences {
	return Preferences{
		Onboarded:        false,
		Locale:           "",
		EnabledAgents:    []string{"claude", "codex", "antigravity"},
		WorkspaceName:    "MyCode Workspace",
		FontSize:         DefaultFontSize,
		WorktreeRoot:     "~/.worktrees",
		BaseBranch:       "main",
		RunSetupScript:   true,
		TmuxPersist:      false,
		NotifyApproval:   true,
		NotifyComplete:   true,
		NotifyQuietStart: "22:00",
		NotifyQuietEnd:   "08:00",
		HookPort:         "54912",
	}
}

// DefaultPath returns the preferences file path inside DataDir().
// Respects MYCODE_HOME and MYCODE_DEV when configured.
func DefaultPath() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "preferences.json"), nil
}

// Load reads preferences from path, falling back to DefaultPreferences when
// the file does not exist yet. For threads whose messages are stored in
// split per-thread files (`threads/<id>.json`), Load hydrates them transparently
// while preserving full compatibility with legacy monolithic preference files.
func Load(path string) (Preferences, error) {
	return load(path, false)
}

// LoadLegacy reads the pre-SQLite layout for migration. Never silently import
// a corrupt split transcript as an empty history.
func LoadLegacy(path string) (Preferences, error) {
	return load(path, true)
}

func load(path string, strict bool) (Preferences, error) {
	def := DefaultPreferences()
	if path == "" {
		return def, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return def, nil
		}
		return def, err
	}
	p, err := DecodeIndex(raw)
	if err != nil {
		return def, err
	}
	for i := range p.Threads {
		th := &p.Threads[i]
		if len(th.Messages) == 0 && th.ID != "" {
			msgs, err := LoadThreadMessages(path, th.ID)
			if err != nil && strict {
				return def, err
			}
			if len(msgs) > 0 {
				th.Messages = msgs
			}
		}
	}
	return p, nil
}

// DecodeIndex applies the same defaults and legacy title migration to both
// JSON and transactional workspace indexes, without reading any transcripts.
func DecodeIndex(raw []byte) (Preferences, error) {
	def := DefaultPreferences()
	var p Preferences
	if err := json.Unmarshal(raw, &p); err != nil {
		return def, err
	}
	if len(p.EnabledAgents) == 0 {
		p.EnabledAgents = def.EnabledAgents
	}
	if p.WorkspaceName == "" {
		p.WorkspaceName = def.WorkspaceName
	}
	if p.WorktreeRoot == "" {
		p.WorktreeRoot = def.WorktreeRoot
	}
	if p.BaseBranch == "" {
		p.BaseBranch = def.BaseBranch
	}
	if p.HookPort == "" {
		p.HookPort = def.HookPort
	}
	p.FontSize = ClampFontSize(p.FontSize)
	p.UIFont = strings.TrimSpace(p.UIFont)
	p.MonoFont = strings.TrimSpace(p.MonoFont)
	tabTitles := make(map[string]string)
	p.ChatLayout.takeTabTitles(tabTitles)
	for i := range p.Threads {
		if p.Threads[i].CustomTitle == "" {
			p.Threads[i].CustomTitle = tabTitles[p.Threads[i].ID]
		}
	}
	return p, nil
}

// Earlier versions stored manual names on tabs. Move them to the session
// for desktop and headless hosts, leaving named blank tabs intact.
func (pane *SavedPane) takeTabTitles(titles map[string]string) {
	if pane == nil {
		return
	}
	for i, tab := range pane.Tabs {
		if tab.ThreadID == "" || tab.Title == "" {
			continue
		}
		if titles[tab.ThreadID] == "" {
			titles[tab.ThreadID] = tab.Title
		}
		pane.Tabs[i].Title = ""
	}
	pane.First.takeTabTitles(titles)
	pane.Second.takeTabTitles(titles)
}

// ThreadsDir returns the directory holding per-thread conversation JSON files
// alongside prefsPath (e.g. `<configDir>/mycode/threads`).
func ThreadsDir(prefsPath string) string {
	if strings.TrimSpace(prefsPath) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(prefsPath), "threads")
}

// ThreadFilePath returns the isolated message log path for threadID, or "" if
// prefsPath is empty or threadID contains path separators / traversal tokens.
func ThreadFilePath(prefsPath, threadID string) string {
	dir := ThreadsDir(prefsPath)
	id := strings.TrimSpace(threadID)
	if dir == "" || id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
		return ""
	}
	return filepath.Join(dir, id+".json")
}

// HasThreadMessagesFile reports whether a split per-thread message file already
// exists on disk for threadID.
func HasThreadMessagesFile(prefsPath, threadID string) bool {
	fp := ThreadFilePath(prefsPath, threadID)
	if fp == "" {
		return false
	}
	st, err := os.Stat(fp)
	return err == nil && !st.IsDir()
}

type threadMessagesFile struct {
	ThreadID string         `json:"thread_id"`
	Messages []SavedMessage `json:"messages,omitempty"`
}

// LoadThreadMessages reads persisted messages for threadID from its isolated
// file under `threads/<threadID>.json`. Missing files return (nil, nil).
func LoadThreadMessages(prefsPath, threadID string) ([]SavedMessage, error) {
	fp := ThreadFilePath(prefsPath, threadID)
	if fp == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(fp)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var doc threadMessagesFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.Messages, nil
}

// SaveThreadMessages atomically writes one thread's message history to
// `threads/<threadID>.json` using compact JSON so updates never rewrite
// unrelated threads or bloat preferences.json.
func SaveThreadMessages(prefsPath, threadID string, msgs []SavedMessage) error {
	fp := ThreadFilePath(prefsPath, threadID)
	if fp == "" {
		return nil
	}
	if len(msgs) == 0 {
		return DeleteThreadMessages(prefsPath, threadID)
	}
	data, err := json.Marshal(threadMessagesFile{
		ThreadID: threadID,
		Messages: msgs,
	})
	if err != nil {
		return err
	}
	return writeFileAtomic(fp, data)
}

// SaveEncodedThreadMessages publishes an ordered list of individually encoded
// database rows without decoding and re-encoding the entire history.
func SaveEncodedThreadMessages(path, id string, records [][]byte) error {
	fp := ThreadFilePath(path, id)
	if fp == "" {
		return os.ErrInvalid
	}
	if len(records) == 0 {
		return DeleteThreadMessages(path, id)
	}
	name, err := json.Marshal(id)
	if err != nil {
		return err
	}
	size := len(records) + len(name) + 32
	for _, raw := range records {
		size += len(raw)
	}
	data := make([]byte, 0, size)
	data = append(data, `{"thread_id":`...)
	data = append(data, name...)
	data = append(data, `,"messages":[`...)
	for i, raw := range records {
		if i > 0 {
			data = append(data, ',')
		}
		data = append(data, raw...)
	}
	data = append(data, ']', '}')
	return writeFileAtomic(fp, data)
}

// DeleteThreadMessages removes the isolated message file for a deleted thread.
func DeleteThreadMessages(prefsPath, threadID string) error {
	fp := ThreadFilePath(prefsPath, threadID)
	if fp == "" {
		return nil
	}
	if err := os.Remove(fp); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// PruneOrphanThreadFiles removes any `threads/*.json` files whose thread ID is
// no longer present in activeIDs.
func PruneOrphanThreadFiles(prefsPath string, activeIDs map[string]bool) error {
	dir := ThreadsDir(prefsPath)
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if !activeIDs[id] {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
	return nil
}

// SaveIndex writes ONLY the lightweight preferences & thread metadata index to
// path (stripping per-thread Messages so preferences.json stays a few KB).
func SaveIndex(path string, p Preferences) error {
	if path == "" {
		return nil
	}
	idx := p
	if len(p.Threads) > 0 {
		idx.Threads = make([]SavedThread, len(p.Threads))
		for i, th := range p.Threads {
			th.Messages = nil
			idx.Threads[i] = th
		}
	}
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

// Save persists preferences with split per-thread conversation files: each
// thread's Messages are written atomically to `threads/<id>.json`, orphan
// thread files are pruned, and `preferences.json` stores only lightweight
// settings and thread metadata.
func Save(path string, p Preferences) error {
	if path == "" {
		return nil
	}
	activeIDs := make(map[string]bool, len(p.Threads))
	for _, th := range p.Threads {
		if th.ID == "" {
			continue
		}
		activeIDs[th.ID] = true
		if len(th.Messages) > 0 {
			if err := SaveThreadMessages(path, th.ID, th.Messages); err != nil {
				return err
			}
		} else {
			_ = DeleteThreadMessages(path, th.ID)
		}
	}
	// Order matters for crash safety: persist per-thread files BEFORE rewriting
	// preferences.json without inline messages, and prune orphans only AFTER the
	// updated index is safely on disk.
	if err := SaveIndex(path, p); err != nil {
		return err
	}
	_ = PruneOrphanThreadFiles(path, activeIDs)
	return nil
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

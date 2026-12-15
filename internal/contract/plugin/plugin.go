// Package plugin defines MyCode's frozen Plugin-First extension contracts for
// L0 In-Process, L1 Wasm (wazero), L2 Sidecar (JSON-RPC 2.0), declarative
// ACP Agent specs (acp_spec), and declarative UI patches (ui_patch).
//
// This package must import ONLY the Go standard library and sibling
// mycode/internal/contract/* packages.
package plugin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"mycode/internal/contract/sdui"
	"mycode/internal/contract/task"
)

// HostRole differentiates MyCode's three execution entrypoints sharing the
// same plugin installation database so they never duplicate cron jobs or
// spawn unnecessary UI sidecars.
type HostRole string

const (
	RoleDesktop          HostRole = "desktop"           // Full desktop GUI (Agents + Hooks + Cron + Arc SDUI)
	RoleHeadlessServe    HostRole = "headless_serve"    // `mycode serve` (Agents + Hooks + Cron, no desktop UI)
	RoleBackgroundWorker HostRole = "background_worker" // `mycode serve --desktop-dir` (lazy Agents + tool hooks only)
)

// RuntimeKind distinguishes how a plugin is hosted by PluginHost.
type RuntimeKind string

const (
	RuntimeInProcess RuntimeKind = "in_process" // L0 first-party Go adapter or deterministic test double
	RuntimeWasm      RuntimeKind = "wasm"       // L1 wazero 32 MiB pure-Go sandbox
	RuntimeSidecar   RuntimeKind = "sidecar"    // L2 supervised out-of-process JSON-RPC 2.0 binary
	RuntimeACPSpec   RuntimeKind = "acp_spec"   // Zero-binary declarative ACP coding agent manifest
	RuntimeUIPatch   RuntimeKind = "ui_patch"   // Zero-binary declarative UI customization manifest
)

// Permission enumerates explicit least-privilege host capabilities reviewed before installation.
type Permission string

const (
	// Domain extension points
	PermAgentProvider  Permission = "agent.provider"
	PermWorkspaceHook  Permission = "workspace.hook"
	PermComposerExt    Permission = "composer.ext"
	PermCommandPalette Permission = "command.palette"

	// Scoped workspace & session access
	PermWorkspaceRead  Permission = "workspace.read"
	PermWorkspaceWrite Permission = "workspace.write"
	PermSessionRead    Permission = "session.read"

	// General host infrastructure
	PermKVStorage    Permission = "kv.storage"
	PermHTTPOutbound Permission = "net.http_outbound"
	PermCronTask     Permission = "task.cron"
	PermNotifySend   Permission = "notify.send"
	PermDeviceBridge Permission = "device.bridge"
	PermRemoteBridge Permission = "remote.bridge"
	PermSSHRemote    Permission = "ssh.remote"

	// Native Arc SDUI extensions
	PermUISlot  Permission = "ui.slot"
	PermUIPatch Permission = "ui.patch"
	PermUITheme Permission = "ui.theme"
)

var validPermissions = map[Permission]bool{
	PermAgentProvider:  true,
	PermWorkspaceHook:  true,
	PermComposerExt:    true,
	PermCommandPalette: true,
	PermWorkspaceRead:  true,
	PermWorkspaceWrite: true,
	PermSessionRead:    true,
	PermKVStorage:      true,
	PermHTTPOutbound:   true,
	PermCronTask:       true,
	PermNotifySend:     true,
	PermDeviceBridge:   true,
	PermRemoteBridge:   true,
	PermSSHRemote:      true,
	PermUISlot:         true,
	PermUIPatch:        true,
	PermUITheme:        true,
}

var highRiskPermissions = map[Permission]bool{
	PermAgentProvider:  true,
	PermWorkspaceHook:  true,
	PermWorkspaceWrite: true,
	PermHTTPOutbound:   true,
	PermDeviceBridge:   true,
	PermRemoteBridge:   true,
	PermSSHRemote:      true,
}

// ValidPermission reports whether p is a recognized MyCode plugin permission.
func ValidPermission(p Permission) bool {
	return validPermissions[p]
}

// IsHighRiskPermission reports whether p should be highlighted during permission review.
func IsHighRiskPermission(p Permission) bool {
	return highRiskPermissions[p]
}

// PluginState reflects the supervised runtime lifecycle status.
type PluginState string

const (
	StateDisabled  PluginState = "disabled"
	StateSleeping  PluginState = "sleeping" // Enabled with lazy activation, not yet spawned
	StateStarting  PluginState = "starting"
	StateRunning   PluginState = "running"
	StateDraining  PluginState = "draining"
	StateCrashloop PluginState = "crashloop"
	StateError     PluginState = "error"
)

// CronDeclaration registers a non-reentrant scheduled task owned by a plugin.
type CronDeclaration struct {
	Name           string `json:"name"`
	Schedule       string `json:"schedule"` // 5-field cron or @every duration
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

// ConfigField declares a plugin setting with optional secret encryption support.
type ConfigField struct {
	Key         string             `json:"key"`
	Label       sdui.LocalizedText `json:"label"`
	Description sdui.LocalizedText `json:"description,omitempty"`
	Type        string             `json:"type"` // "string" | "int" | "bool" | "select"
	Options     []string           `json:"options,omitempty"`
	Secret      bool               `json:"secret,omitempty"`
	Required    bool               `json:"required,omitempty"`
	DefaultVal  any                `json:"default_val,omitempty"`
}

// CommandDeclaration contributes an action to Cmd+K or a workspace context menu.
type CommandDeclaration struct {
	ID       string             `json:"id"`
	Title    sdui.LocalizedText `json:"title"`
	Subtitle sdui.LocalizedText `json:"subtitle,omitempty"`
	Target   string             `json:"target"` // "palette" | "repo" | "worktree" | "session" | "tab" | "diff_file"
	IconSVG  string             `json:"icon_svg,omitempty"`
	Priority int                `json:"priority,omitempty"`
}

// ComposerCommandSpec declares a plugin-provided "/" slash command in the composer menu.
type ComposerCommandSpec struct {
	Name        string             `json:"name"`
	Description sdui.LocalizedText `json:"description"`
	InputHint   string             `json:"input_hint,omitempty"`
}

// MentionProviderSpec declares a plugin-provided "@" mention prefix (e.g. "issue", "pr").
type MentionProviderSpec struct {
	Prefix      string             `json:"prefix"`
	Title       sdui.LocalizedText `json:"title"`
	Description sdui.LocalizedText `json:"description,omitempty"`
}

// ToolRendererSpec registers a custom Arc SDUI renderer for structured agent tool outputs.
type ToolRendererSpec struct {
	ID        string   `json:"id"`
	ToolNames []string `json:"tool_names,omitempty"`
	MimeTypes []string `json:"mime_types,omitempty"`
	Priority  int      `json:"priority,omitempty"`
}

// Manifest is the signed declarative contract bundled at the root of every .mcpkg archive.
type Manifest struct {
	ID              string                           `json:"id"`
	Name            sdui.LocalizedText               `json:"name"`
	Version         string                           `json:"version"`
	Description     sdui.LocalizedText               `json:"description,omitempty"`
	Author          string                           `json:"author,omitempty"`
	Homepage        string                           `json:"homepage,omitempty"`
	MinHostVersion  string                           `json:"min_host_version,omitempty"`
	Runtime         RuntimeKind                      `json:"runtime"`
	Entrypoint      string                           `json:"entrypoint,omitempty"` // .wasm or executable path inside archive
	LazyActivation  bool                             `json:"lazy_activation,omitempty"`
	Permissions     []Permission                     `json:"permissions"`
	FailClosed      bool                             `json:"fail_closed,omitempty"`
	AllowedHosts    []string                         `json:"allowed_hosts,omitempty"`
	Agent           *AgentManifestSpec               `json:"agent,omitempty"`
	Hooks           []HookStage                      `json:"hooks,omitempty"`
	ConfigSchema    []ConfigField                    `json:"config_schema,omitempty"`
	CronTasks       []CronDeclaration                `json:"cron_tasks,omitempty"`
	Commands        []CommandDeclaration             `json:"commands,omitempty"`
	ComposerCmds    []ComposerCommandSpec            `json:"composer_commands,omitempty"`
	MentionSources  []MentionProviderSpec            `json:"mention_providers,omitempty"`
	ToolRenderers   []ToolRendererSpec               `json:"tool_renderers,omitempty"`
	Pages           []sdui.PageDeclaration           `json:"pages,omitempty"`
	InspectorPanels []sdui.InspectorPanelDeclaration `json:"inspector_panels,omitempty"`
	SettingsTabs    []sdui.SettingsTabDeclaration    `json:"settings_tabs,omitempty"`
	SidebarSections []sdui.SidebarSectionDeclaration `json:"sidebar_sections,omitempty"`
	Slots           []sdui.SlotDeclaration           `json:"slots,omitempty"`
	Patches         []sdui.UIPatch                   `json:"patches,omitempty"`
	FilesSHA256     map[string]string                `json:"files_sha256,omitempty"`
	SignatureHex    string                           `json:"signature_hex,omitempty"`
	PublicKeyHex    string                           `json:"public_key_hex,omitempty"`
}

// ValidateManifest enforces structural validity and capability invariants on m.
func ValidateManifest(m Manifest) error {
	id := strings.TrimSpace(m.ID)
	if id == "" {
		return errors.New("plugin: manifest id is required")
	}
	if strings.ContainsAny(id, `/\ `) || strings.Contains(id, "..") {
		return fmt.Errorf("plugin: manifest id %q contains invalid characters", id)
	}
	if strings.TrimSpace(m.Version) == "" {
		return fmt.Errorf("plugin: manifest %q version is required", id)
	}
	switch m.Runtime {
	case RuntimeInProcess, RuntimeWasm, RuntimeSidecar, RuntimeACPSpec, RuntimeUIPatch:
	default:
		return fmt.Errorf("plugin: manifest %q has unsupported runtime %q", id, m.Runtime)
	}
	if (m.Runtime == RuntimeWasm || m.Runtime == RuntimeSidecar) && strings.TrimSpace(m.Entrypoint) == "" {
		return fmt.Errorf("plugin: manifest %q requires entrypoint for runtime %q", id, m.Runtime)
	}
	permSet := make(map[Permission]bool, len(m.Permissions))
	for _, p := range m.Permissions {
		if !ValidPermission(p) {
			return fmt.Errorf("plugin: manifest %q declares unknown permission %q", id, p)
		}
		permSet[p] = true
	}
	if m.Runtime == RuntimeACPSpec {
		if m.Agent == nil {
			return fmt.Errorf("plugin: acp_spec manifest %q must include agent spec", id)
		}
		if !permSet[PermAgentProvider] {
			return fmt.Errorf("plugin: acp_spec manifest %q must declare %s permission", id, PermAgentProvider)
		}
		if err := ValidateAgentSpec(*m.Agent, true); err != nil {
			return fmt.Errorf("plugin: manifest %q: %w", id, err)
		}
	} else if m.Agent != nil {
		if err := ValidateAgentSpec(*m.Agent, false); err != nil {
			return fmt.Errorf("plugin: manifest %q: %w", id, err)
		}
	}
	for _, stage := range m.Hooks {
		if !ValidHookStage(stage) {
			return fmt.Errorf("plugin: manifest %q declares unknown hook stage %q", id, stage)
		}
	}
	for _, patch := range m.Patches {
		if err := sdui.ValidatePatch(patch); err != nil {
			return fmt.Errorf("plugin: manifest %q invalid patch %q: %w", id, patch.ID, err)
		}
	}
	return nil
}

// PluginMetrics holds live telemetry sampled by PluginHost.
type PluginMetrics struct {
	PID          int       `json:"pid,omitempty"`
	RSSBytes     int64     `json:"rss_bytes,omitempty"`
	CPUPercent   float64   `json:"cpu_percent,omitempty"`
	AvgLatencyMs float64   `json:"avg_latency_ms,omitempty"`
	ActiveLeases int       `json:"active_leases,omitempty"`
	Restarts     int       `json:"restarts,omitempty"`
	LastError    string    `json:"last_error,omitempty"`
	SampledAt    time.Time `json:"sampled_at"`
}

// InstalledPlugin persists an installed plugin's state, permissions, and rollback pointers.
type InstalledPlugin struct {
	ID                 string         `json:"id"`
	Enabled            bool           `json:"enabled"`
	Verified           bool           `json:"verified"`
	Source             string         `json:"source"` // "official" | "catalog" | "local_file" | "dev" | "builtin"
	CurrentVersion     string         `json:"current_version"`
	PreviousVersion    string         `json:"previous_version,omitempty"`
	ArchiveDigest      string         `json:"archive_digest,omitempty"`
	ExtractDir         string         `json:"extract_dir,omitempty"`
	Manifest           Manifest       `json:"manifest"`
	ConfigPlain        map[string]any `json:"config_plain,omitempty"`
	EncryptedSecrets   string         `json:"-"`
	GrantedPermissions []Permission   `json:"granted_permissions,omitempty"`
	DisabledPatchIDs   []string       `json:"disabled_patch_ids,omitempty"`
	DisabledSlotIDs    []sdui.SlotID  `json:"disabled_slot_ids,omitempty"`
	State              PluginState    `json:"state"`
	Metrics            PluginMetrics  `json:"metrics"`
	InstalledAt        time.Time      `json:"installed_at"`
	UpdatedAt          time.Time      `json:"updated_at"`
}

// VersionSnapshot preserves an extracted version on disk for 30s upgrade auto-rollback.
type VersionSnapshot struct {
	PluginID      string    `json:"plugin_id"`
	Version       string    `json:"version"`
	ArchiveDigest string    `json:"archive_digest"`
	ExtractDir    string    `json:"extract_dir"`
	Manifest      Manifest  `json:"manifest"`
	Verified      bool      `json:"verified"`
	CreatedAt     time.Time `json:"created_at"`
}

// CatalogEntry describes a discoverable official or local .mcpkg package.
type CatalogEntry struct {
	Manifest        Manifest `json:"manifest"`
	Source          string   `json:"source"` // "official" | "local" | "custom_index"
	ArchiveFilename string   `json:"archive_filename,omitempty"`
	OS              string   `json:"os,omitempty"`
	Arch            string   `json:"arch,omitempty"`
	DownloadURL     string   `json:"download_url,omitempty"`
	LocalPath       string   `json:"local_path,omitempty"`
	ArchiveSHA256   string   `json:"archive_sha256,omitempty"`
	SizeBytes       int64    `json:"size_bytes,omitempty"`
	Verified        bool     `json:"verified"`
	Installed       bool     `json:"installed,omitempty"`
	InstalledVer    string   `json:"installed_version,omitempty"`
}

// LogEntry records one structured line from a plugin's ring buffer.
type LogEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Level     string    `json:"level"` // "debug" | "info" | "warn" | "error"
	Message   string    `json:"message"`
}

// HookStage identifies where a workspace.hook plugin intercepts the workspace lifecycle.
type HookStage string

const (
	HookPrePrompt        HookStage = "pre_prompt"
	HookPreToolUse       HookStage = "pre_tool_use"
	HookPostToolUse      HookStage = "post_tool_use"
	HookOnTurnCompleted  HookStage = "on_turn_completed"
	HookOnWorktreeCreate HookStage = "on_worktree_create"
	HookOnWorktreeRemove HookStage = "on_worktree_remove"
	HookPreCommit        HookStage = "pre_commit"
	HookPreCreatePR      HookStage = "pre_create_pr"
)

var validHookStages = map[HookStage]bool{
	HookPrePrompt:        true,
	HookPreToolUse:       true,
	HookPostToolUse:      true,
	HookOnTurnCompleted:  true,
	HookOnWorktreeCreate: true,
	HookOnWorktreeRemove: true,
	HookPreCommit:        true,
	HookPreCreatePR:      true,
}

// ValidHookStage reports whether s is a supported MyCode workspace hook stage.
func ValidHookStage(s HookStage) bool {
	return validHookStages[s]
}

// HookRequest supplies normalized workspace/agent context to a workspace.hook plugin.
type HookRequest struct {
	Stage        HookStage      `json:"stage"`
	ThreadID     string         `json:"thread_id,omitempty"`
	RepoID       string         `json:"repo_id,omitempty"`
	RepoName     string         `json:"repo_name,omitempty"`
	WorktreePath string         `json:"worktree_path,omitempty"`
	Branch       string         `json:"branch,omitempty"`
	BaseBranch   string         `json:"base_branch,omitempty"`
	Provider     string         `json:"provider,omitempty"`
	SessionID    string         `json:"session_id,omitempty"`
	Prompt       string         `json:"prompt,omitempty"`
	ToolName     string         `json:"tool_name,omitempty"`
	ToolCommand  string         `json:"tool_command,omitempty"`
	ToolOutput   string         `json:"tool_output,omitempty"`
	Outcome      string         `json:"outcome,omitempty"`
	Meta         map[string]any `json:"meta,omitempty"`
}

// HookDecision allows a workspace.hook plugin to allow, block, annotate, or mutate prompts.
// Safety invariant: on HookPreToolUse, Allow=true only passes the hook gate and NEVER
// silently bypasses MyCode's interactive ApprovalGate unless explicitly allowed by host policy.
type HookDecision struct {
	Allow         bool           `json:"allow"`
	BlockCode     string         `json:"block_code,omitempty"`
	BlockReason   string         `json:"block_reason,omitempty"`
	MutatedPrompt string         `json:"mutated_prompt,omitempty"`
	Annotations   []string       `json:"annotations,omitempty"`
	Meta          map[string]any `json:"meta,omitempty"`
}

// AgentModelSummary describes one selectable model exposed by an enabled local coding Agent.
type AgentModelSummary struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// EnabledAgentSummary describes an enabled & available local coding Agent and its selectable models.
type EnabledAgentSummary struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	DefaultModel string              `json:"default_model,omitempty"`
	Models       []AgentModelSummary `json:"models,omitempty"`
}

// WorkspaceSnapshot gives permission-gated plugins read-only context about registered repos/threads
// and locally enabled coding agents.
type WorkspaceSnapshot struct {
	ActiveThreadID     string                `json:"active_thread_id,omitempty"`
	ActiveWorktreePath string                `json:"active_worktree_path,omitempty"`
	ActiveChangedFiles map[string]string     `json:"active_changed_files,omitempty"`
	Repos              []RepoSummary         `json:"repos,omitempty"`
	EnabledAgents      []EnabledAgentSummary `json:"enabled_agents,omitempty"`
}

// WorkspaceDirEntry represents a single child inside a registered workspace directory.
type WorkspaceDirEntry struct {
	Name    string `json:"name"`
	RelPath string `json:"rel_path"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size,omitempty"`
}

// RepoSummary is a minimal sanitized view of a registered workspace repository.
type RepoSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	BaseBranch string `json:"base_branch,omitempty"`
	NonGit     bool   `json:"non_git,omitempty"`
}

// SessionUsageStep captures sanitized per-step/per-turn token, latency, cost, and payload metrics.
type SessionUsageStep struct {
	Index          int     `json:"index"`
	StepID         string  `json:"step_id,omitempty"`
	MessageID      string  `json:"message_id,omitempty"`
	Role           string  `json:"role"`                 // "user" | "assistant"
	AgentRole      string  `json:"agent_role,omitempty"` // "main" | "subagent"
	IsSubStep      bool    `json:"is_sub_step,omitempty"`
	Model          string  `json:"model,omitempty"`
	StartedAtUnix  int64   `json:"started_at_unix,omitempty"`
	DurationMs     int64   `json:"duration_ms,omitempty"`
	TTFTMs         int64   `json:"ttft_ms,omitempty"`
	TokensPerSec   float64 `json:"tokens_per_sec,omitempty"`
	InputTokens    int     `json:"input_tokens,omitempty"`
	OutputTokens   int     `json:"output_tokens,omitempty"`
	CachedTokens   int     `json:"cached_tokens,omitempty"`
	ThinkingTokens int     `json:"thinking_tokens,omitempty"`
	TotalTokens    int     `json:"total_tokens,omitempty"`
	ContextUsed    int     `json:"context_used,omitempty"`
	ContextWindow  int     `json:"context_window,omitempty"`
	CostUSD        float64 `json:"cost_usd,omitempty"`
	TextBytes      int     `json:"text_bytes,omitempty"`
	ThinkingBytes  int     `json:"thinking_bytes,omitempty"`
	ToolBytes      int     `json:"tool_bytes,omitempty"`
	ToolCount      int     `json:"tool_count,omitempty"`
	MCPToolCount   int     `json:"mcp_tool_count,omitempty"`
	SubagentCount  int     `json:"subagent_count,omitempty"`
	SubagentBytes  int     `json:"subagent_bytes,omitempty"`
	IsCompact      bool    `json:"is_compact,omitempty"`
}

// SessionSubagentSummary summarizes one subagent run observed inside a thread.
type SessionSubagentSummary struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Status        string `json:"status"` // "running" | "done" | "error"
	Meta          string `json:"meta,omitempty"`
	OutputBytes   int    `json:"output_bytes,omitempty"`
	ContextUsed   int    `json:"context_used,omitempty"`
	ContextWindow int    `json:"context_window,omitempty"`
}

// SessionSnapshot gives session.read plugins a read-only telemetry snapshot of the
// active (or requested) thread's context window, per-turn token usage, and subagents.
type SessionSnapshot struct {
	Task           *task.Task               `json:"task,omitempty"`
	ThreadID       string                   `json:"thread_id,omitempty"`
	Title          string                   `json:"title,omitempty"`
	Provider       string                   `json:"provider,omitempty"`
	SessionID      string                   `json:"session_id,omitempty"`
	ModelID        string                   `json:"model_id,omitempty"`
	ModelLabel     string                   `json:"model_label,omitempty"`
	WorktreePath   string                   `json:"worktree_path,omitempty"`
	Status         string                   `json:"status,omitempty"` // "ready" | "running" | "waiting"
	ContextUsed    int                      `json:"context_used,omitempty"`
	ContextWindow  int                      `json:"context_window,omitempty"`
	RunningThreads int                      `json:"running_threads,omitempty"`
	Steps          []SessionUsageStep       `json:"steps,omitempty"`
	Subagents      []SessionSubagentSummary `json:"subagents,omitempty"`
}

// LiveSubagentSummary summarizes one subagent observed inside a live session list entry.
type LiveSubagentSummary struct {
	ID         string `json:"id"`
	Index      int    `json:"index"`
	Label      string `json:"label"`
	Role       string `json:"role,omitempty"`
	Status     string `json:"status"` // "running" | "done" | "error"
	Detail     string `json:"detail,omitempty"`
	Meta       string `json:"meta,omitempty"`
	ElapsedSec int64  `json:"elapsed_sec,omitempty"`
}

// LiveSessionSummary gives session.read plugins a sanitized, lightweight view of
// one thread across all workspaces for global live-task monitoring.
type LiveSessionSummary struct {
	ThreadID         string                `json:"thread_id"`
	RepoName         string                `json:"repo_name,omitempty"`
	Title            string                `json:"title"`
	IsActive         bool                  `json:"is_active,omitempty"`
	Provider         string                `json:"provider,omitempty"`
	ModelLabel       string                `json:"model_label,omitempty"`
	Status           string                `json:"status"` // "running" | "waiting" | "ready"
	PendingApprovals int                   `json:"pending_approvals,omitempty"`
	StartedAtUnix    int64                 `json:"started_at_unix,omitempty"`
	UpdatedAtUnix    int64                 `json:"updated_at_unix,omitempty"`
	ElapsedSec       int64                 `json:"elapsed_sec,omitempty"`
	ActivityKind     string                `json:"activity_kind,omitempty"` // "command" | "reasoning" | "tool" | "subagent" | "waiting_approval" | "streaming" | "idle"
	ActivitySummary  string                `json:"activity_summary,omitempty"`
	TokensPerSec     float64               `json:"tokens_per_sec,omitempty"`
	ContextPct       int                   `json:"context_pct,omitempty"`
	Subagents        []LiveSubagentSummary `json:"subagents,omitempty"`
}

// LiveSessionsSnapshot aggregates running, waiting, and recent sessions across
// the entire desktop workspace for real-time task overview plugins.
type LiveSessionsSnapshot struct {
	ActiveThreadID   string               `json:"active_thread_id,omitempty"`
	RunningThreads   int                  `json:"running_threads"`
	WaitingThreads   int                  `json:"waiting_threads"`
	RunningSubagents int                  `json:"running_subagents"`
	TotalSubagents   int                  `json:"total_subagents"`
	Sessions         []LiveSessionSummary `json:"sessions,omitempty"`
}

// RemoteBridgeEndpoint describes the host's private loopback WorkspaceBackend
// endpoint granted exclusively to plugins holding the high-risk remote.bridge permission.
type RemoteBridgeEndpoint struct {
	BaseURL     string `json:"base_url"`
	Token       string `json:"token"`
	HostName    string `json:"host_name,omitempty"`
	Version     string `json:"version,omitempty"`
	DevicesPath string `json:"devices_path,omitempty"`
}

// TaskDispatchRequest describes a scheduled task prompt dispatched by a
// `task.cron`-permitted plugin directly into MyCode's desktop workspace.
type TaskDispatchRequest struct {
	Project           string `json:"project,omitempty"`
	ThreadID          string `json:"thread_id,omitempty"`
	Agent             string `json:"agent,omitempty"`
	Model             string `json:"model,omitempty"`
	Prompt            string `json:"prompt"`
	Title             string `json:"title,omitempty"`
	GroupKey          string `json:"group_key,omitempty"`
	Badge             string `json:"badge,omitempty"`
	SourcePlugin      string `json:"source_plugin,omitempty"`
	PersonaEntityID   string `json:"persona_entity_id,omitempty"`
	HiddenFromSidebar bool   `json:"hidden_from_sidebar,omitempty"`
}

// TaskDispatchResult returns the desktop thread created or continued for a scheduled run.
type TaskDispatchResult struct {
	ThreadID string `json:"thread_id"`
}

// HostCallbacks exposes permission-gated reverse host capabilities to Wasm and Sidecar plugins.
type HostCallbacks interface {
	KVGet(ctx context.Context, pluginID, collection, key string) (value []byte, version int64, found bool, err error)
	KVPut(ctx context.Context, pluginID, collection, key string, value []byte, expectedVer *int64, ttl time.Duration) (int64, error)
	KVDelete(ctx context.Context, pluginID, collection, key string) error
	Notify(ctx context.Context, pluginID, title, body string, tone sdui.Tone) error
	WorkspaceInfo(ctx context.Context, pluginID string) (*WorkspaceSnapshot, error)
	SessionInfo(ctx context.Context, pluginID, threadID string) (*SessionSnapshot, error)
	ListLiveSessions(ctx context.Context, pluginID string) (*LiveSessionsSnapshot, error)
	ReadWorkspaceFile(ctx context.Context, pluginID, repoOrWorktreeRoot, relPath string, maxBytes int64) ([]byte, error)
	ListWorkspaceDir(ctx context.Context, pluginID, repoOrWorktreeRoot, relDir string) ([]WorkspaceDirEntry, error)
	RemoteBridgeEndpoint(ctx context.Context, pluginID string) (*RemoteBridgeEndpoint, error)
	TaskDispatch(ctx context.Context, pluginID string, req TaskDispatchRequest) (*TaskDispatchResult, error)
}

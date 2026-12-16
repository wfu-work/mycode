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
	if !ValidRuntime(m.Runtime) {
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
	Source             string         `json:"source"` // "official" | "catalog" | "github" | "remote_url" | "local_file" | "dev" | "builtin"
	SourceURL          string         `json:"source_url,omitempty"`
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
	Source          string   `json:"source"` // "official" | "local" | "github" | "remote_url" | "custom_index"
	SourceURL       string   `json:"source_url,omitempty"`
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

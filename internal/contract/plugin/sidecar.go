package plugin

import "mycode/internal/contract/task"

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
	Effort         string  `json:"effort,omitempty"`
	StartedAtUnix  int64   `json:"started_at_unix,omitempty"`
	DurationMs     int64   `json:"duration_ms,omitempty"`
	TTFTMs         int64   `json:"ttft_ms,omitempty"`
	FirstItemMs    int64   `json:"first_item_ms,omitempty"` // First item start when no token delta was observed.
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
	Effort         string                   `json:"effort,omitempty"`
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
	ReviewState      string                `json:"review_state,omitempty"`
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

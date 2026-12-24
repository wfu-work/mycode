// Package agentkit defines the provider JSON-RPC payloads shared by the
// host bridge and the independently published Go SDK.
package agentkit

import (
	"net"
	"net/url"

	"mycode/internal/contract/sdui"
)

// APIBaseHost rejects credential-bearing or insecure addresses both before
// host persistence and before connecting. Never echo a rejected URL.
func APIBaseHost(base string) (string, bool) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", false
	}
	local := u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return "", false
	}
	return u.Host, true
}

type EffortOption struct {
	Level   string `json:"level"`
	Label   string `json:"label"`
	ModelID string `json:"model_id,omitempty"`
}

type ModelChoice struct {
	ID              string         `json:"id"`
	Label           string         `json:"label"`
	TokenMultiplier float64        `json:"token_multiplier,omitempty"`
	IconKind        string         `json:"icon_kind,omitempty"`
	DefaultEffort   string         `json:"default_effort,omitempty"`
	Efforts         []EffortOption `json:"efforts,omitempty"`
}

type SlashCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputHint   string `json:"input_hint,omitempty"`
}

type DetectResult struct {
	Installed bool   `json:"installed"`
	Binary    string `json:"binary,omitempty"`
	Path      string `json:"path,omitempty"`
}

type AuthResult struct {
	State  string `json:"state"` // "authenticated" | "unauthenticated" | "unknown"
	Source string `json:"source,omitempty"`
}

type InteractiveRequest struct {
	SessionID    string `json:"session_id,omitempty"`
	Model        string `json:"model,omitempty"`
	Effort       string `json:"effort,omitempty"`
	Mode         string `json:"mode,omitempty"`
	WorktreePath string `json:"worktree_path,omitempty"`
	BinaryPath   string `json:"binary_path,omitempty"`
}

type InteractiveSpec struct {
	Command []string `json:"command"`
	Display string   `json:"display,omitempty"`
	Env     []string `json:"env,omitempty"`
}

type RunRequest struct {
	RunID        string           `json:"run_id"`
	Provider     string           `json:"provider"`
	Prompt       string           `json:"prompt"`
	WorktreePath string           `json:"worktree_path,omitempty"`
	SessionID    string           `json:"session_id,omitempty"`
	ThreadID     string           `json:"thread_id,omitempty"`
	Model        string           `json:"model,omitempty"`
	Effort       string           `json:"effort,omitempty"`
	Mode         string           `json:"mode,omitempty"`
	Images       []string         `json:"images,omitempty"`
	AddDirs      []string         `json:"add_dirs,omitempty"`
	MCPServers   []map[string]any `json:"mcp_servers,omitempty"`
	BinaryPath   string           `json:"binary_path,omitempty"`
}

type PlanStep struct {
	Title  string `json:"title"`
	Status string `json:"status"`
}

type ApprovalParam struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type UsageStats struct {
	InputTokens    int     `json:"input_tokens,omitempty"`
	OutputTokens   int     `json:"output_tokens,omitempty"`
	CachedTokens   int     `json:"cached_tokens,omitempty"`
	ThinkingTokens int     `json:"thinking_tokens,omitempty"`
	TotalTokens    int     `json:"total_tokens,omitempty"`
	ContextUsed    int     `json:"context_used,omitempty"`
	ContextWindow  int     `json:"context_window,omitempty"`
	CostUSD        float64 `json:"cost_usd,omitempty"`
}

type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type QuestionItem struct {
	Header      string           `json:"header,omitempty"`
	Question    string           `json:"question"`
	Options     []QuestionOption `json:"options,omitempty"`
	MultiSelect bool             `json:"multi_select,omitempty"`
}

// Event is the payload of an agent.event notification.
type Event struct {
	Kind             string          `json:"kind"`
	SessionID        string          `json:"session_id,omitempty"`
	SessionTitle     string          `json:"session_title,omitempty"`
	Text             string          `json:"text,omitempty"`
	TextID           string          `json:"text_id,omitempty"`
	BlockID          string          `json:"block_id,omitempty"`
	ReplaceBlock     bool            `json:"replace_block,omitempty"`
	StatusKey        string          `json:"status_key,omitempty"`
	StatusArgs       map[string]any  `json:"status_args,omitempty"`
	ToolID           string          `json:"tool_id,omitempty"`
	ToolParentID     string          `json:"tool_parent_id,omitempty"`
	ToolKind         string          `json:"tool_kind,omitempty"`
	ToolAction       string          `json:"tool_action,omitempty"`
	ToolTarget       string          `json:"tool_target,omitempty"`
	ToolSummary      string          `json:"tool_summary,omitempty"`
	ToolLabel        string          `json:"tool_label,omitempty"`
	ToolMeta         string          `json:"tool_meta,omitempty"`
	ToolDetail       string          `json:"tool_detail,omitempty"`
	ToolFullOutput   string          `json:"tool_full_output,omitempty"`
	ToolCommand      string          `json:"tool_command,omitempty"`
	ToolExitCode     *int            `json:"tool_exit_code,omitempty"`
	ToolError        bool            `json:"tool_error,omitempty"`
	PlanSteps        []PlanStep      `json:"plan_steps,omitempty"`
	QuestionID       string          `json:"question_id,omitempty"`
	Questions        []QuestionItem  `json:"questions,omitempty"`
	Usage            *UsageStats     `json:"usage,omitempty"`
	ApprovalID       string          `json:"approval_id,omitempty"`
	ApprovalHeadline string          `json:"approval_headline,omitempty"`
	ApprovalRisk     string          `json:"approval_risk,omitempty"`
	ApprovalNote     string          `json:"approval_note,omitempty"`
	ApprovalParams   []ApprovalParam `json:"approval_params,omitempty"`
	ApprovalOptions  []string        `json:"approval_options,omitempty"`
	Commands         []SlashCommand  `json:"commands,omitempty"`
	Suggestions      []string        `json:"suggestions,omitempty"`
	Err              string          `json:"err,omitempty"`
	Outcome          string          `json:"outcome,omitempty"`
}

// QuotaWindow represents one rolling quota window reported by a provider.
type QuotaWindow struct {
	Label          string  `json:"label"`
	UsedPercent    float64 `json:"used_percent"`
	ResetAtRFC3339 string  `json:"reset_at,omitempty"`
	Detail         string  `json:"detail,omitempty"`
}

// QuotaSnapshot is a normalized subscription and balance payload.
type QuotaSnapshot struct {
	ProviderID  string        `json:"provider_id"`
	Plan        string        `json:"plan,omitempty"`
	BalanceText string        `json:"balance_text,omitempty"`
	Windows     []QuotaWindow `json:"windows,omitempty"`
	Error       string        `json:"error,omitempty"`
}

type Descriptor struct {
	ProviderID  string             `json:"provider_id"`
	DisplayName string             `json:"display_name"`
	Binary      string             `json:"binary"`
	Description sdui.LocalizedText `json:"description,omitempty"`
}

// Package core implements MyCode's UI-agnostic workspace engine for headless
// daemon execution (`mycode serve`) and shared remote/desktop orchestration.
// It owns repository metadata, worktree threads, live CLI agent runs, loopback
// hook approvals, Git diffs/commits/PRs, and an incremental event ring buffer.
package core

import (
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/turnreview"
)

// HostInfo describes the MyCode host serving remote mobile clients over Tailscale.
type HostInfo struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	TailscaleHost string `json:"tailscale_host"`
	Version       string `json:"version"`
	OS            string `json:"os,omitempty"`
	Online        bool   `json:"online"`
}

// Repo describes a local Git repository or workspace folder registered in MyCode.
type Repo struct {
	ProjectMemory string `json:"-"`
	ID            string `json:"id"`
	Name          string `json:"name"`
	Path          string `json:"path"`
	// Older iOS clients require this key even when the workspace has no Git branch.
	BaseBranch string   `json:"base_branch"`
	Branches   []string `json:"branches,omitempty"`
	NonGit     bool     `json:"non_git,omitempty"`
	SubRepos   []string `json:"sub_repos,omitempty"`
	RemoteHost string   `json:"remote_host,omitempty"`
	RemoteSlug string   `json:"remote_slug,omitempty"`
	AvatarPath string   `json:"avatar_path,omitempty"`
}

// PlanStep represents one checklist item inside an assistant turn.
type PlanStep struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"` // "pending", "in_progress", "done", "failed", "skipped"
}

// ToolCall represents one tool invocation inside an assistant turn.
type ToolCall struct {
	StagePlan      string                 `json:"-"`
	PublicSummary  bool                   `json:"-"`
	SummaryPending bool                   `json:"-"`
	Retry          bool                   `json:"-"`
	Browser        *agent.BrowserActivity `json:"browser,omitempty"`
	ID             string                 `json:"id"`
	Kind           string                 `json:"kind"` // "read", "edit", "command", etc.
	Label          string                 `json:"label"`
	HookName       string                 `json:"hook_name,omitempty"`
	DurationText   string                 `json:"duration_text"`
	IsRunning      bool                   `json:"is_running"`
	Failed         bool                   `json:"failed,omitempty"`
	Output         string                 `json:"output"`
	ImportedOutput string                 `json:"-"` // keep already persisted tool details intact when only the reply changes

	Target     string           `json:"target,omitempty"`
	Summary    string           `json:"summary,omitempty"`
	Command    string           `json:"command,omitempty"`
	WorkerText string           `json:"-"`
	Images     []string         `json:"images,omitempty"`
	ExitCode   *int             `json:"exit_code,omitempty"`
	Approval   string           `json:"approval,omitempty"`
	TextOffset int              `json:"-"`
	Action     agent.ToolAction `json:"action,omitempty"`
	ParentID   string           `json:"-"`
	blockID    string
	afterBlock string
}

// MessageUsage stores token accounting, streaming latency, and optional USD cost
// for an assistant turn. Field layout matches config.SavedUsage.
type MessageUsage struct {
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

// UsageStep records one individual LLM API call step inside an assistant turn.
// Field layout matches config.SavedUsageStep.
type UsageStep struct {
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

// MessageApproval records an inline permission gate attached to a message turn.
type MessageApproval struct {
	ID       string `json:"id,omitempty"`
	ToolID   string `json:"tool_id,omitempty"`
	Headline string `json:"headline"`
	Note     string `json:"note,omitempty"`
	Decision string `json:"decision,omitempty"` // "", "pending", "approved", "denied", "cancelled"
}

// PRBadge summarizes a newly created pull request detected from a turn's output.
// Field layout matches config.SavedPRBadge.
type PRBadge struct {
	Repo   string `json:"repo"`
	Number string `json:"number"`
	Title  string `json:"title,omitempty"`
	URL    string `json:"url"`
}

// MessageImage describes a preview in a mobile chat turn.
type MessageImage struct {
	ID       string `json:"id"`
	Alt      string `json:"alt"`
	URL      string `json:"url,omitempty"`
	Markdown string `json:"markdown,omitempty"`
}

// MessageFile describes a downloadable local file referenced in a chat turn.
type MessageFile struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	MimeType  string `json:"mime_type,omitempty"`
	Ext       string `json:"ext,omitempty"`
	Markdown  string `json:"markdown,omitempty"`
	ModTimeMs int64  `json:"mod_time_ms,omitempty"`
	Featured  bool   `json:"featured,omitempty"`
}

// MessageAsset is positioned by its exact Markdown line within assistant prose.
type MessageAsset struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Markup  string `json:"markup"`
	Title   string `json:"title,omitempty"`
	Mode    string `json:"mode,omitempty"`
	Version string `json:"version,omitempty"`
	Bytes   int    `json:"bytes,omitempty"`
}

// Message represents one user or assistant turn in a thread transcript.
type Message struct {
	Assets           []MessageAsset                `json:"assets,omitempty"`
	ImageAttachments []config.SavedImageAttachment `json:"-"` // User images only, never tool output.

	Submission        *Submission               `json:"submission,omitempty"`
	QueuePaused       bool                      `json:"queue_paused,omitempty"`
	NeedsContext      bool                      `json:"needs_context,omitempty"`
	Execution         config.SavedExecution     `json:"-"`
	ID                string                    `json:"id"`
	Role              string                    `json:"role"` // "user", "assistant"
	Text              string                    `json:"text"`
	SentAt            time.Time                 `json:"sent_at,omitzero"`
	StartedAt         time.Time                 `json:"started_at,omitzero"`
	FinishedAt        time.Time                 `json:"finished_at,omitzero"`
	AttachedSummary   string                    `json:"attached_summary,omitempty"`
	ReasoningDuration string                    `json:"reasoning_duration,omitempty"`
	ReasoningSteps    []string                  `json:"reasoning_steps,omitempty"`
	PlanSteps         []PlanStep                `json:"plan_steps,omitempty"`
	Tools             []ToolCall                `json:"tools,omitempty"`
	Timeline          []TimelineEntry           `json:"timeline,omitempty"`
	IsStreaming       bool                      `json:"is_streaming,omitempty"`
	Questions         []Questionnaire           `json:"questions,omitempty"`
	ChangedFiles      []DiffFile                `json:"changed_files,omitempty"`
	Images            []MessageImage            `json:"images,omitempty"`
	Files             []MessageFile             `json:"files,omitempty"`
	ImageFiles        []string                  `json:"-"` // Host-only attachment paths.
	HandoffFrom       string                    `json:"handoff_from,omitempty"`
	HandoffTo         string                    `json:"handoff_to,omitempty"`
	AutoHandoff       bool                      `json:"auto_handoff,omitempty"`
	Outcome           string                    `json:"outcome,omitempty"`
	WorkDuration      string                    `json:"work_duration,omitempty"`
	Usage             *MessageUsage             `json:"usage,omitempty"`
	UsageSteps        []UsageStep               `json:"usage_steps,omitempty"`
	Approvals         []MessageApproval         `json:"approvals,omitempty"`
	CreatedPR         *PRBadge                  `json:"created_pr,omitempty"`
	CI                []config.SavedCI          `json:"ci,omitempty"`
	BackgroundRun     *config.SavedAgentRun     `json:"background_run,omitempty"`
	Recovery          *config.SavedTurnRecovery `json:"recovery,omitempty"`

	FirstTokenAt     time.Time `json:"-"`
	StepStartedAt    time.Time `json:"-"`
	StepFirstTokenAt time.Time `json:"-"`

	SavedQuestions   []byte            `json:"-"` // Preserve desktop history without reviving its RPC actions.
	pendingApprovals []MessageApproval // Live runner IDs only. Never restore approval prompts from history.
	activities       []ToolCall
	TimelineRecorded bool `json:"-"`
}

// DiffLine is one line in a structured unified diff returned to mobile clients.
type DiffLine struct {
	Kind       string `json:"kind"` // "context", "addition", "deletion"
	LineNumber int    `json:"line_number"`
	Text       string `json:"text"`
}

// DiffFile is a structured per-file unified diff.
type DiffFile struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Path       string     `json:"path"`
	ChangeKind string     `json:"change_kind"` // "A", "M", "D"
	Added      int        `json:"added"`
	Deleted    int        `json:"deleted"`
	HunkHeader string     `json:"hunk_header"`
	Lines      []DiffLine `json:"lines,omitempty"`
	TotalLines int        `json:"total_lines,omitempty"`
	Truncated  bool       `json:"truncated,omitempty"`
}

// Thread is a live or persisted agent conversation attached to a worktree or repo.
type Thread struct {
	ProjectMemory string      `json:"-"`
	ProfilePath   string      `json:"-"` // host-local profile captured with resource reads
	NextPrompt    *NextPrompt `json:"-"`
	// Live engine only. Appends move the queue off the previous last message.
	checkpointPrefix int
	Submission       *Submission             `json:"submission,omitempty"`
	History          *config.DeferredHistory `json:"-"`

	ID                string               `json:"id"`
	RepoID            string               `json:"repo_id,omitempty"`
	RepoName          string               `json:"repo_name"`
	Title             string               `json:"title"`
	Snippet           string               `json:"snippet"`
	Branch            string               `json:"branch"`
	BaseBranch        string               `json:"base_branch"`
	WorktreePath      string               `json:"worktree_path,omitempty"`
	Workspace         string               `json:"workspace,omitempty"` // "worktree", "main", "quick"
	Provider          string               `json:"provider"`
	Model             string               `json:"model"`
	ModelID           string               `json:"model_id,omitempty"`
	Effort            string               `json:"effort,omitempty"`
	SessionID         string               `json:"session_id,omitempty"`
	Unread            bool                 `json:"unread,omitempty"`
	Status            string               `json:"status"` // "waiting", "running", "ready"
	UpdatedAt         time.Time            `json:"updated_at"`
	Added             int                  `json:"added"`
	Deleted           int                  `json:"deleted"`
	PRNumber          string               `json:"pr_number,omitempty"`
	PRURL             string               `json:"pr_url,omitempty"`
	Messages          []Message            `json:"messages,omitempty"`
	TotalMessages     int                  `json:"total_messages,omitempty"`
	HasOlderMessages  bool                 `json:"has_older_messages,omitempty"`
	CanManageQueue    bool                 `json:"can_manage_queue,omitempty"`
	QueuedMessages    []Message            `json:"queued_messages"`
	Diffs             []DiffFile           `json:"diffs,omitempty"`
	PermissionMode    agent.PermissionMode `json:"permission_mode,omitempty"`
	ContextUsed       int                  `json:"context_used,omitempty"`
	ContextWindow     int                  `json:"context_window,omitempty"`
	StartedAt         time.Time            `json:"started_at,omitzero"`
	CustomTitle       string               `json:"custom_title,omitempty"`
	ServiceTier       string               `json:"-"`
	Pinned            bool                 `json:"pinned,omitempty"`
	Goal              *config.SavedGoal    `json:"-"`
	HandoffSource     string               `json:"handoff_source,omitempty"`
	HandoffGoal       string               `json:"-"`
	ContextWindowID   string               `json:"-"`
	LastActiveUnix    int64                `json:"-"`
	SidebarGroup      string               `json:"sidebar_group,omitempty"`
	SidebarBadge      string               `json:"sidebar_badge,omitempty"`
	SourcePlugin      string               `json:"source_plugin,omitempty"`
	PersonaEntityID   string               `json:"persona_entity_id,omitempty"`
	HiddenFromSidebar bool                 `json:"hidden_from_sidebar,omitempty"`
	diffSnapshot      map[string]string    // Last published raw changes, including lines omitted from previews.
	queue             []queuedMessage
	ReviewNotes       []config.SavedReviewNote `json:"-"`
}

// DisplayTitle returns the user's custom title when set, otherwise Title.
func (t *Thread) DisplayTitle() string {
	if t == nil {
		return ""
	}
	if t.CustomTitle != "" {
		return t.CustomTitle
	}
	return t.Title
}

// Approval represents an interactive tool permission gate (PreToolUse hook or ACP).
type Approval struct {
	ID                   string    `json:"id"`
	ThreadID             string    `json:"thread_id"`
	RepoName             string    `json:"repo_name"`
	Branch               string    `json:"branch"`
	WorktreeRelativePath string    `json:"worktree_relative_path"`
	Provider             string    `json:"provider"`
	ToolName             string    `json:"tool_name"`
	Command              string    `json:"command"`
	CreatedAt            time.Time `json:"created_at"`
	Decision             string    `json:"decision,omitempty"` // "", "approved", "always_allowed", "denied"
}

// ModelOption describes one selectable LLM model for a CLI agent provider.
type ModelOption struct {
	ID            string            `json:"id"`
	Label         string            `json:"label"`
	IconKind      string            `json:"icon_kind,omitempty"`
	DefaultEffort string            `json:"default_effort,omitempty"`
	Efforts       []string          `json:"efforts,omitempty"`
	EffortModels  map[string]string `json:"effort_models,omitempty"`
}

// PermissionOption is a provider-native mode and its host-localized label.
type PermissionOption struct {
	ID    agent.PermissionMode `json:"id"`
	Label string               `json:"label"`
}

// AgentInfo describes one CLI coding agent configured on the host.
type AgentInfo struct {
	ID           string             `json:"id"`
	PluginID     string             `json:"plugin_id,omitempty"`
	BuiltIn      bool               `json:"built_in,omitempty"`
	Core         bool               `json:"core,omitempty"`
	Name         string             `json:"name"`
	Label        string             `json:"label"`
	Description  string             `json:"description,omitempty"`
	Enabled      bool               `json:"enabled"`
	Installed    bool               `json:"installed"`
	DefaultModel string             `json:"default_model,omitempty"`
	Models       []ModelOption      `json:"models,omitempty"`
	Permissions  []PermissionOption `json:"permissions,omitempty"`
}

// DirEntry describes one subdirectory or file returned by the host file browser.
type DirEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsDir     bool   `json:"is_dir,omitempty"`
	IsGitRepo bool   `json:"is_git_repo"`
	Size      int64  `json:"size,omitempty"`
}

// DirListing is returned by GET /api/v1/fs/list for remote directory picking.
type DirListing struct {
	CurrentPath string     `json:"current_path"`
	ParentPath  string     `json:"parent_path,omitempty"`
	IsGitRepo   bool       `json:"is_git_repo"`
	Entries     []DirEntry `json:"entries"`
}

// Snapshot is the full workspace state returned by GET /api/v1/snapshot.
// PendingQuestion is the public reference for an actionable structured request.
// Only the authenticated thread detail includes prompts or answer choices.
type PendingQuestion struct {
	ID        string    `json:"id"`
	ThreadID  string    `json:"thread_id"`
	MessageID string    `json:"message_id"`
	CreatedAt time.Time `json:"created_at"`
}

type Snapshot struct {
	Questions       []PendingQuestion `json:"pending_questions"`
	SubmissionIDs   bool              `json:"submission_ids,omitempty"`
	SubmissionScope string            `json:"submission_scope,omitempty"`
	StreamID        string            `json:"stream_id,omitempty"`
	Host            HostInfo          `json:"host"`
	Repos           []Repo            `json:"repos"`
	Agents          []AgentInfo       `json:"agents"`
	Threads         []Thread          `json:"threads"`
	Approvals       []Approval        `json:"approvals"`
	EventSeq        uint64            `json:"event_seq"`
}

// Event is a sequenced incremental update published over SSE.
type Event struct {
	Seq       uint64    `json:"seq"`
	Kind      string    `json:"kind"`
	Timestamp time.Time `json:"timestamp"`
	Payload   any       `json:"payload,omitempty"`
}

// MentionRef represents a plugin @mention item attached to or parsed from a prompt.
type MentionRef struct {
	PluginID        string `json:"plugin_id,omitempty"`
	Prefix          string `json:"prefix,omitempty"`
	ID              string `json:"id,omitempty"`
	Token           string `json:"token"`
	Label           string `json:"label,omitempty"`
	ContextMarkdown string `json:"context_markdown,omitempty"`
}

// CreateThreadInput describes a remote request to launch a new agent task.
type CreateThreadInput struct {
	brief             *briefSource
	transfer          *turnreview.Input
	restored          *turnreview.Fork
	RequestID         string `json:"request_id,omitempty"`
	workflowSettings  *WorkflowDesktopSettings
	WorkflowNode      bool         `json:"-"`
	RepoName          string       `json:"repo_name,omitempty"`
	RepoPath          string       `json:"repo_path,omitempty"`
	WorkspaceMode     string       `json:"workspace_mode"` // "worktree", "main", or "quick"
	BaseBranch        string       `json:"base_branch,omitempty"`
	Provider          string       `json:"provider"`
	Model             string       `json:"model,omitempty"`    // Legacy model field.
	ModelID           *string      `json:"model_id,omitempty"` // An explicit empty ID selects the CLI default.
	ModelLabel        string       `json:"model_label,omitempty"`
	Effort            string       `json:"effort,omitempty"`
	Prompt            string       `json:"prompt"`
	Title             string       `json:"title,omitempty"`
	QuotedFiles       []string     `json:"quoted_files,omitempty"`
	Mentions          []MentionRef `json:"mentions,omitempty"`
	PermissionMode    string       `json:"permission_mode,omitempty"`
	SidebarGroup      string       `json:"sidebar_group,omitempty"`
	SidebarBadge      string       `json:"sidebar_badge,omitempty"`
	SourcePlugin      string       `json:"source_plugin,omitempty"`
	PersonaEntityID   string       `json:"persona_entity_id,omitempty"`
	HiddenFromSidebar bool         `json:"hidden_from_sidebar,omitempty"`
}

// UpdateThreadInput updates thread metadata (unread, custom title, pinned) and/or model settings.
type UpdateThreadInput struct {
	Unread       *bool   `json:"unread,omitempty"`
	Title        *string `json:"title,omitempty"`
	Pinned       *bool   `json:"pinned,omitempty"`
	ModelID      string  `json:"model_id,omitempty"`
	ModelLabel   string  `json:"model_label,omitempty"`
	Effort       string  `json:"effort,omitempty"`
	MetadataOnly bool    `json:"metadata_only,omitempty"`
}

// SendMessageInput describes a follow-up prompt sent to an existing thread.
type SendMessageInput struct {
	RequestID       string             `json:"request_id,omitempty"`
	Workflow        *WorkflowTurn      `json:"-"`
	HandoffPrompt   string             `json:"-"` // Full prompt sent to the agent when different from display Text.
	HandoffSnapshot string             `json:"-"` // Extended omitted history attached via a temporary file.
	HandoffFrom     string             `json:"-"`
	HandoffTo       string             `json:"-"`
	AutoHandoff     bool               `json:"-"`
	RetryOf         string             `json:"retry_of,omitempty"` // Optional predecessor when explicitly retrying a terminal run.
	Attachments     []AttachmentUpload `json:"attachments,omitempty"`
	Text            string             `json:"text"`
	AttachedSummary string             `json:"attached_summary,omitempty"`
	QuotedFiles     []string           `json:"quoted_files,omitempty"`
	Mentions        []MentionRef       `json:"mentions,omitempty"`
	PermissionMode  string             `json:"permission_mode,omitempty"` // "ask", "auto_edit", "plan_only"
}

// HandoffKind selects which handoff workflow to prepare or launch.
type HandoffKind string

const (
	HandoffKindContinue HandoffKind = "continue"
	HandoffKindReview   HandoffKind = "review"
	HandoffKindVerify   HandoffKind = "verify"
)

// HandoffPreviewInput configures a host-computed handoff preview for a source thread.
type HandoffPreviewInput struct {
	Kind            HandoffKind `json:"kind,omitempty"`
	TargetProvider  string      `json:"target_provider,omitempty"`
	Goal            string      `json:"goal,omitempty"`
	Instructions    string      `json:"instructions,omitempty"`
	ExtendedHistory bool        `json:"extended_history,omitempty"`
	IncludeAdded    bool        `json:"include_added,omitempty"`
}

// HandoffAgentOption describes one eligible target agent for a handoff.
type HandoffAgentOption struct {
	Provider        string               `json:"provider"`
	Name            string               `json:"name"`
	DefaultModel    string               `json:"default_model,omitempty"`
	PermissionMode  agent.PermissionMode `json:"permission_mode,omitempty"`
	PermissionLabel string               `json:"permission_label,omitempty"`
	ReadOnly        bool                 `json:"read_only,omitempty"`
}

// HandoffPreview returns selectable target agents, defaults, validation flags, and
// the exact rendered prompt/snapshot that CreateHandoff will send.
type HandoffPreview struct {
	PreviewID       string               `json:"preview_id,omitempty"`
	Kind            HandoffKind          `json:"kind"`
	SourceThreadID  string               `json:"source_thread_id"`
	SourceProvider  string               `json:"source_provider"`
	SourceTitle     string               `json:"source_title"`
	Branch          string               `json:"branch,omitempty"`
	DefaultGoal     string               `json:"default_goal,omitempty"`
	TargetProvider  string               `json:"target_provider,omitempty"`
	TargetModel     string               `json:"target_model,omitempty"`
	PermissionMode  agent.PermissionMode `json:"permission_mode,omitempty"`
	PermissionLabel string               `json:"permission_label,omitempty"`
	ReadOnly        bool                 `json:"read_only,omitempty"`
	HasChanges      bool                 `json:"has_changes,omitempty"`
	PartialPatch    bool                 `json:"partial_patch,omitempty"`
	PreviewText     string               `json:"preview_text,omitempty"`
	PreviewSnapshot string               `json:"preview_snapshot,omitempty"`
	Agents          []HandoffAgentOption `json:"agents"`
	Busy            bool                 `json:"busy,omitempty"`
	BusyReason      string               `json:"busy_reason,omitempty"`
}

// HandoffInput requests creating a new sibling handoff thread in the same workspace.
type HandoffInput struct {
	PreviewID       string      `json:"preview_id,omitempty"`
	RequestID       string      `json:"request_id,omitempty"`
	Kind            HandoffKind `json:"kind,omitempty"`
	TargetProvider  string      `json:"target_provider"`
	Goal            string      `json:"goal,omitempty"`
	Instructions    string      `json:"instructions,omitempty"`
	ExtendedHistory bool        `json:"extended_history,omitempty"`
	IncludeAdded    bool        `json:"include_added,omitempty"`
}

// PRResult reports a newly created GitHub pull request.
type PRResult struct {
	Number string `json:"number"`
	URL    string `json:"url"`
}

// CreateWorktreeRequest describes a workspace worktree creation request shared
// between headless core.Engine and embedded desktop orchestration.
type CreateWorktreeRequest struct {
	RepoID         string
	RepoName       string
	RepoPath       string
	ThreadID       string
	WorktreePath   string
	Branch         string
	BaseBranch     string
	Provider       string
	RunSetupScript *bool // nil uses the Engine's configured preference
}

// RemoveWorktreeRequest describes a worktree removal request shared between
// headless core.Engine and desktop UI.
type RemoveWorktreeRequest struct {
	RepoID         string
	RepoName       string
	RepoPath       string
	ThreadID       string
	WorktreePath   string
	Branch         string
	BaseBranch     string
	Provider       string
	DiscardIgnored bool
}

// CommitWorktreeRequest describes a commit (and optional push) operation gated
// by pre_commit workspace plugin hooks.
type CommitWorktreeRequest struct {
	RepoID       string
	RepoName     string
	ThreadID     string
	WorktreePath string
	Branch       string
	BaseBranch   string
	Provider     string
	Message      string
	Push         bool
}

// CreatePRRequest describes a pull request creation operation gated by
// pre_create_pr workspace plugin hooks.
type CreatePRRequest struct {
	RepoID       string
	RepoName     string
	ThreadID     string
	WorktreePath string
	Branch       string
	BaseBranch   string
	Provider     string
	Title        string
	Body         string
}

// PreToolUseResult reports the outcome of workspace pre_tool_use plugin hooks.
// Security invariant: plugins may Deny or Annotate risk, never bypass approval.
type PreToolUseResult struct {
	Allowed     bool
	BlockCode   string
	BlockReason string
	Annotations []string
}

// Package core implements MyCode's UI-agnostic workspace engine for headless
// daemon execution (`mycode serve`) and shared remote/desktop orchestration.
// It owns repository metadata, worktree threads, live CLI agent runs, loopback
// hook approvals, Git diffs/commits/PRs, and an incremental event ring buffer.
package core

import (
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
)

// HostInfo describes the MyCode host serving remote mobile clients over Tailscale.
type HostInfo struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	TailscaleHost string `json:"tailscale_host"`
	Version       string `json:"version"`
	Online        bool   `json:"online"`
}

// Repo describes a local Git repository or workspace folder registered in MyCode.
type Repo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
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
	ID           string `json:"id"`
	Kind         string `json:"kind"` // "read", "edit", "command", etc.
	Label        string `json:"label"`
	HookName     string `json:"hook_name,omitempty"`
	DurationText string `json:"duration_text"`
	IsRunning    bool   `json:"is_running"`
	Failed       bool   `json:"failed,omitempty"`
	Output       string `json:"output"`

	TextOffset int              `json:"-"`
	Action     agent.ToolAction `json:"-"`
	parentID   string
	blockID    string
	afterBlock string
}

// MessageImage describes a preview in a mobile chat turn.
type MessageImage struct {
	ID       string `json:"id"`
	Alt      string `json:"alt"`
	URL      string `json:"url,omitempty"`
	Markdown string `json:"markdown,omitempty"`
}

// Message represents one user or assistant turn in a thread transcript.
type Message struct {
	ID                string          `json:"id"`
	Role              string          `json:"role"` // "user", "assistant"
	Text              string          `json:"text"`
	SentAt            time.Time       `json:"sent_at,omitzero"`
	FinishedAt        time.Time       `json:"finished_at,omitzero"`
	AttachedSummary   string          `json:"attached_summary,omitempty"`
	ReasoningDuration string          `json:"reasoning_duration,omitempty"`
	ReasoningSteps    []string        `json:"reasoning_steps,omitempty"`
	PlanSteps         []PlanStep      `json:"plan_steps,omitempty"`
	Tools             []ToolCall      `json:"tools,omitempty"`
	Timeline          []TimelineEntry `json:"timeline,omitempty"`
	IsStreaming       bool            `json:"is_streaming,omitempty"`
	Questions         []Questionnaire `json:"questions,omitempty"`
	ChangedFiles      []DiffFile      `json:"changed_files,omitempty"`
	Images            []MessageImage  `json:"images,omitempty"`
	ImageFiles        []string        `json:"-"` // Host-only attachment paths.

	savedQuestions   []byte // Preserve desktop history without reviving its RPC actions.
	activities       []ToolCall
	timelineRecorded bool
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
}

// Thread is a live or persisted agent conversation attached to a worktree or repo.
type Thread struct {
	ID              string               `json:"id"`
	RepoID          string               `json:"repo_id,omitempty"`
	RepoName        string               `json:"repo_name"`
	Title           string               `json:"title"`
	Snippet         string               `json:"snippet"`
	Branch          string               `json:"branch"`
	BaseBranch      string               `json:"base_branch"`
	WorktreePath    string               `json:"worktree_path,omitempty"`
	Workspace       string               `json:"workspace,omitempty"` // "worktree", "main", "quick"
	Provider        string               `json:"provider"`
	Model           string               `json:"model"`
	ModelID         string               `json:"model_id,omitempty"`
	Effort          string               `json:"effort,omitempty"`
	SessionID       string               `json:"session_id,omitempty"`
	Unread          bool                 `json:"unread,omitempty"`
	Status          string               `json:"status"` // "waiting", "running", "ready"
	UpdatedAt       time.Time            `json:"updated_at"`
	Added           int                  `json:"added"`
	Deleted         int                  `json:"deleted"`
	PRNumber        string               `json:"pr_number,omitempty"`
	PRURL           string               `json:"pr_url,omitempty"`
	Messages        []Message            `json:"messages,omitempty"`
	CanManageQueue  bool                 `json:"can_manage_queue,omitempty"`
	QueuedMessages  []Message            `json:"queued_messages"`
	Diffs           []DiffFile           `json:"diffs,omitempty"`
	PermissionMode  agent.PermissionMode `json:"permission_mode,omitempty"`
	customTitle     string
	serviceTier     string
	pinned          bool
	goal            *config.SavedGoal
	handoffSource   string
	handoffGoal     string
	contextWindowID string
	queue           []queuedMessage
	reviewNotes     []config.SavedReviewNote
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
	ID            string   `json:"id"`
	Label         string   `json:"label"`
	DefaultEffort string   `json:"default_effort,omitempty"`
	Efforts       []string `json:"efforts,omitempty"`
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

// DirEntry describes one subdirectory returned by the host directory browser.
type DirEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	IsGitRepo bool   `json:"is_git_repo"`
}

// DirListing is returned by GET /api/v1/fs/list for remote directory picking.
type DirListing struct {
	CurrentPath string     `json:"current_path"`
	ParentPath  string     `json:"parent_path,omitempty"`
	IsGitRepo   bool       `json:"is_git_repo"`
	Entries     []DirEntry `json:"entries"`
}

// Snapshot is the full workspace state returned by GET /api/v1/snapshot.
type Snapshot struct {
	Host      HostInfo    `json:"host"`
	Repos     []Repo      `json:"repos"`
	Agents    []AgentInfo `json:"agents"`
	Threads   []Thread    `json:"threads"`
	Approvals []Approval  `json:"approvals"`
	EventSeq  uint64      `json:"event_seq"`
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
	RepoName       string       `json:"repo_name,omitempty"`
	RepoPath       string       `json:"repo_path,omitempty"`
	WorkspaceMode  string       `json:"workspace_mode"` // "worktree", "main", or "quick"
	BaseBranch     string       `json:"base_branch,omitempty"`
	Provider       string       `json:"provider"`
	Model          string       `json:"model,omitempty"`    // Legacy model field.
	ModelID        *string      `json:"model_id,omitempty"` // An explicit empty ID selects the CLI default.
	ModelLabel     string       `json:"model_label,omitempty"`
	Effort         string       `json:"effort,omitempty"`
	Prompt         string       `json:"prompt"`
	Mentions       []MentionRef `json:"mentions,omitempty"`
	PermissionMode string       `json:"permission_mode,omitempty"`
}

// UpdateThreadInput updates the model settings or the shared unread state.
type UpdateThreadInput struct {
	Unread     *bool  `json:"unread,omitempty"`
	ModelID    string `json:"model_id"`
	ModelLabel string `json:"model_label,omitempty"`
	Effort     string `json:"effort,omitempty"`
}

// SendMessageInput describes a follow-up prompt sent to an existing thread.
type SendMessageInput struct {
	Attachments     []AttachmentUpload `json:"attachments,omitempty"`
	Text            string             `json:"text"`
	AttachedSummary string             `json:"attached_summary,omitempty"`
	QuotedFiles     []string           `json:"quoted_files,omitempty"`
	Mentions        []MentionRef       `json:"mentions,omitempty"`
	PermissionMode  string             `json:"permission_mode,omitempty"` // "ask", "auto_edit", "plan_only"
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

// Package task describes the read-only execution view shared by workspace
// clients and session.read plugins. It never carries prompts or tool output.
package task

import "time"

type Status string

const (
	Ready       Status = "ready"
	Queued      Status = "queued"
	Running     Status = "running"
	Waiting     Status = "waiting"
	Succeeded   Status = "succeeded"
	Failed      Status = "failed"
	Cancelled   Status = "cancelled"
	Interrupted Status = "interrupted"
	Skipped     Status = "skipped"
)

// Task is the retained execution history of a single workspace thread.
type Task struct {
	ID     string `json:"id"`
	Status Status `json:"status"`
	Runs   []Run  `json:"runs"`
	Usage  Usage  `json:"usage"`
}

// Run identifies one queued or dispatched prompt. DependsOn is its serial
// predecessor, and RetryOf explicitly links an attempt to an earlier run.
type Run struct {
	QueuePaused  bool      `json:"queue_paused,omitempty"`
	NeedsContext bool      `json:"needs_context,omitempty"`
	ID           string    `json:"id"`
	AssistantID  string    `json:"assistant_id,omitempty"`
	Provider     string    `json:"provider,omitempty"`
	Model        string    `json:"model,omitempty"`
	Status       Status    `json:"status"`
	StartedAt    time.Time `json:"started_at,omitzero"`
	FinishedAt   time.Time `json:"finished_at,omitzero"`
	DependsOn    string    `json:"depends_on,omitempty"`
	RetryOf      string    `json:"retry_of,omitempty"`
	Steps        []Step    `json:"steps"`
	Usage        Usage     `json:"usage"`
}

// Step IDs are scoped to one run. A tool may name its parent subagent.
type Step struct {
	ID       string `json:"id"`
	ParentID string `json:"parent_id,omitempty"`
	Kind     string `json:"kind"`
	Status   Status `json:"status"`
	Usage    Usage  `json:"usage,omitzero"`
}

// Usage carries provider-reported totals. Cached and reasoning tokens can be
// subsets of the total, and are never added to it a second time.
type Usage struct {
	InputTokens    int     `json:"input_tokens,omitempty"`
	OutputTokens   int     `json:"output_tokens,omitempty"`
	CachedTokens   int     `json:"cached_tokens,omitempty"`
	ThinkingTokens int     `json:"thinking_tokens,omitempty"`
	TotalTokens    int     `json:"total_tokens,omitempty"`
	CostUSD        float64 `json:"cost_usd,omitempty"`
	DurationMs     int64   `json:"duration_ms,omitempty"`
}

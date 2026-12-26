// Package workflow coordinates a bounded graph of independent task sessions.
// The host owns execution, persistence and the lifetime of a graph.
package workflow

import (
	"context"
	"time"

	"mycode/internal/contract/task"
)

type Spec struct {
	Title         string  `json:"title"`
	RepoID        string  `json:"repo_id,omitempty"`  // Empty for quick sessions, otherwise one isolated Git worktree per node.
	Priority      int     `json:"priority,omitempty"` // Higher values start first when the host has capacity.
	Parallelism   int     `json:"parallelism,omitempty"`
	TokenBudget   int     `json:"token_budget,omitempty"`
	CostBudgetUSD float64 `json:"cost_budget_usd,omitempty"`
	Nodes         []Node  `json:"nodes"`
}

type Node struct {
	Stage          string   `json:"stage,omitempty"`
	CodeFrom       string   `json:"code_from,omitempty"`
	Check          string   `json:"check,omitempty"`
	ID             string   `json:"id"`
	Title          string   `json:"title,omitempty"`
	Provider       string   `json:"provider"`
	Model          string   `json:"model,omitempty"`
	Prompt         string   `json:"prompt"`
	DependsOn      []string `json:"depends_on,omitempty"`
	IncludeContext bool     `json:"include_context,omitempty"`
	Retries        int      `json:"retries,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
}

// Snapshot is safe to persist or return to a paired device. Prompts,
// predecessor replies, process diagnostics and paths remain private.
type Snapshot struct {
	ID              string      `json:"id"`
	Title           string      `json:"title"`
	RepoID          string      `json:"repo_id,omitempty"`
	Priority        int         `json:"priority,omitempty"`
	Paused          bool        `json:"paused,omitempty"`
	ResumeAvailable bool        `json:"resume_available,omitempty"`
	Status          task.Status `json:"status"`
	Reason          string      `json:"reason,omitempty"`
	StartedAt       time.Time   `json:"started_at"`
	FinishedAt      time.Time   `json:"finished_at,omitzero"`
	Parallelism     int         `json:"parallelism"`
	TokenBudget     int         `json:"token_budget,omitempty"`
	CostBudgetUSD   float64     `json:"cost_budget_usd,omitempty"`
	Usage           task.Usage  `json:"usage"`
	Nodes           []NodeState `json:"nodes"`
}

type NodeState struct {
	UsedModel      string      `json:"used_model,omitempty"`
	UsedCodeFrom   string      `json:"used_code_from,omitempty"`
	Stage          string      `json:"stage,omitempty"`
	Verdict        string      `json:"verdict,omitempty"`
	CodeFrom       string      `json:"code_from,omitempty"`
	InputVersion   string      `json:"input_version,omitempty"`
	ID             string      `json:"id"`
	Title          string      `json:"title,omitempty"`
	Provider       string      `json:"provider"`
	Model          string      `json:"model,omitempty"`
	DependsOn      []string    `json:"depends_on,omitempty"`
	IncludeContext bool        `json:"include_context,omitempty"`
	Status         task.Status `json:"status"`
	Reason         string      `json:"reason,omitempty"`
	Attempts       int         `json:"attempts"`
	StartedAt      time.Time   `json:"started_at,omitzero"`
	FinishedAt     time.Time   `json:"finished_at,omitzero"`
	Retries        int         `json:"retries,omitempty"`
	TimeoutSeconds int         `json:"timeout_seconds,omitempty"`
	ThreadID       string      `json:"thread_id,omitempty"`
	RunID          string      `json:"run_id,omitempty"`
	Usage          task.Usage  `json:"usage"`
}

type Attempt struct {
	Intermediate                          bool // Cross-review hands only the verified version to the acceptance inbox.
	SourceThread, SourceRun, InputVersion string
	Node                                  Node
	Number                                int    // 1-based.
	Prompt                                string // Includes selected direct predecessor replies.
	ThreadID                              string // Previous attempt's thread, if available.
	RetryOf                               string // Previous attempt's run.
}

type Progress struct {
	InputVersion    string
	ThreadID, RunID string
	Status          task.Status
	Usage           task.Usage // Cumulative for this attempt.
}

type Result struct {
	Progress
	UsedModel string
	Reply     string
	Reason    string // Stable code only. Never include raw provider errors.
	NoRetry   bool
}

type Executor func(context.Context, Attempt, func(Progress)) Result

const (
	DefaultParallelism = 2
	MaxParallelism     = 8
	MinPriority        = -10
	MaxPriority        = 10
	MaxNodes           = 32
	MaxRetries         = 3
	MaxTimeoutSeconds  = 86400
	MaxPromptBytes     = 64 << 10
)

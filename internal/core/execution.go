package core

import (
	"cmp"
	"context"
	"errors"
	"strconv"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/task"
	"mycode/internal/core/lifecycle"
)

// A queued prompt and the eventual attempt retain the same ID. Capture routing
// here since model/provider settings can subsequently change on the thread.
func NewExecution(promptID, provider, modelID, modelLabel, retryOf string) config.SavedExecution {
	return config.SavedExecution{
		ID: promptID, Provider: provider, Model: cmp.Or(modelID, modelLabel), RetryOf: retryOf,
	}
}

// TurnOutcome folds a runner's terminal events. Some providers send an error
// followed by a generic Done. The latter must not clear a failed attempt.
func TurnOutcome(previous agent.TurnOutcome, ev agent.Event) agent.TurnOutcome {
	return lifecycle.Outcome(previous, ev)
}

// CanAdvanceQueue applies the same dependency policy to both runtimes.
func CanAdvanceQueue(outcome agent.TurnOutcome, gated bool) bool {
	return (lifecycle.State{Outcome: outcome, Approval: gated, Queued: true}).Advance()
}

var ErrInvalidRetry = errors.New("retry_of must identify the latest completed run in an idle thread")

// ValidateRetry is called under the host's thread lock or on its UI thread
// immediately before admitting a retry. A duplicate cannot start a second run.
func ValidateRetry(th *Thread, id string) error {
	if id == "" {
		return nil
	}
	if th.Status == "running" || th.Status == "waiting" {
		return ErrInvalidRetry
	}
	view := BuildTask(th)
	for i := len(view.Runs) - 1; i >= 0; i-- {
		r := view.Runs[i]
		if r.Status == task.Queued {
			continue
		}
		if r.ID == id && r.Status != task.Running && r.Status != task.Waiting {
			return nil
		}
		break
	}
	return ErrInvalidRetry
}

// ExecutionTask returns a read-only summary without exposing transcript content.
func (e *Engine) ExecutionTask(ctx context.Context, id string) (task.Task, error) {
	return e.Sessions().ExecutionTask(ctx, id)
}

// BuildTask derives history from the same messages and queue used for dispatch.
// The caller owns or locks th for the duration of this call.
func BuildTask(th *Thread) task.Task {
	out := task.Task{ID: th.ID, Status: task.Ready, Runs: []task.Run{}}
	previous, prompt := "", ""
	for i := range th.Messages {
		m := &th.Messages[i]
		if m.Role == "user" {
			prompt = m.ID
			continue
		}
		id := cmp.Or(m.Execution.ID, prompt, m.ID)
		if id == "" {
			// Legacy entries before stable message IDs.
			id = "legacy-" + strconv.Itoa(i+1)
		}
		prompt = ""
		r := task.Run{
			ID: id, AssistantID: m.ID, DependsOn: previous, RetryOf: m.Execution.RetryOf,
			Provider: m.Execution.Provider, Model: m.Execution.Model,
			StartedAt: m.StartedAt, FinishedAt: m.FinishedAt, Status: runStatus(m, th.Status, i == len(th.Messages)-1),
			Steps: make([]task.Step, 0, len(m.Tools)+len(m.UsageSteps)+len(m.PlanSteps)),
		}
		if m.Execution.ID == "" {
			r.Provider = th.Provider
			r.Model = cmp.Or(th.ModelID, th.Model)
		}
		addSteps(&r, m)
		addUsage(&out.Usage, r.Usage)
		out.Runs = append(out.Runs, r)
		previous = id
		out.Status = r.Status
	}
	if len(out.Runs) == 0 {
		switch th.Status {
		case "waiting":
			out.Status = task.Waiting
		case "running":
			out.Status = task.Running
		}
	}
	enqueue := func(msg Message) {
		out.Runs = append(out.Runs, task.Run{
			ID: msg.ID, Status: task.Queued, QueuePaused: msg.QueuePaused, NeedsContext: msg.NeedsContext, DependsOn: previous, Steps: []task.Step{},
		})
		previous = msg.ID
		if out.Status == task.Ready || out.Status == task.Succeeded {
			out.Status = task.Queued
		}
	}
	for _, q := range th.queue {
		enqueue(q.message)
	}
	for _, q := range th.QueuedMessages {
		enqueue(q)
	}
	return out
}

func runStatus(m *Message, threadStatus string, last bool) task.Status {
	switch agent.TurnOutcome(m.Outcome) {
	case agent.TurnFailed:
		return task.Failed
	case agent.TurnCancelled:
		return task.Cancelled
	case agent.TurnInterrupted:
		return task.Interrupted
	}
	if last && threadStatus == "waiting" {
		return task.Waiting
	}
	if m.IsStreaming || (last && threadStatus == "running" && m.FinishedAt.IsZero()) {
		return task.Running
	}
	if m.Recovery != nil || m.BackgroundRun != nil || (m.Execution.ID != "" && !m.StartedAt.IsZero() && m.FinishedAt.IsZero()) {
		return task.Interrupted
	}
	return task.Succeeded
}

func addSteps(run *task.Run, m *Message) {
	for i, p := range m.PlanSteps {
		status := task.Queued
		switch p.Status {
		case "in_progress", "running":
			status = task.Running
		case "done", "completed":
			status = task.Succeeded
		case "failed":
			status = task.Failed
		case "skipped":
			status = task.Skipped
		}
		if run.Status != task.Running && run.Status != task.Waiting {
			switch status {
			case task.Running:
				status = task.Interrupted
			case task.Queued:
				status = task.Skipped
			}
		}
		run.Steps = append(run.Steps, task.Step{ID: "plan:" + strconv.Itoa(i+1), Kind: "plan", Status: status})
	}
	for i, tool := range m.Tools {
		if tool.Kind == "reasoning" || tool.Kind == "status" {
			continue
		}
		s := task.Step{ID: "tool:" + tool.ID, Kind: "tool", Status: task.Succeeded}
		if tool.ID == "" {
			s.ID = "legacy-tool:" + strconv.Itoa(i+1)
		}
		if tool.ParentID != "" {
			s.ParentID = "tool:" + tool.ParentID
		}
		if tool.Kind == "subagent" {
			s.Kind = "subagent"
		}
		switch {
		case tool.Failed:
			s.Status = task.Failed
		case tool.IsRunning || tool.DurationText == "stopped":
			s.Status = run.Status
			if s.Status == task.Succeeded {
				s.Status = task.Interrupted
			}
		}
		run.Steps = append(run.Steps, s)
	}
	sum := executionUsage(m.Usage, m.UsageSteps, &run.Steps)
	if !run.StartedAt.IsZero() && run.FinishedAt.After(run.StartedAt) {
		sum.DurationMs = run.FinishedAt.Sub(run.StartedAt).Milliseconds()
	}
	run.Usage = sum
}

func executionUsage(total *MessageUsage, steps []UsageStep, out *[]task.Step) task.Usage {
	var sum task.Usage
	for i, u := range steps {
		id := "llm:" + u.StepID
		if strings.TrimSpace(u.StepID) == "" {
			id = "llm-index:" + strconv.Itoa(i+1)
		}
		usage := task.Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CachedTokens: u.CachedTokens, ThinkingTokens: u.ThinkingTokens, TotalTokens: u.TotalTokens, CostUSD: u.CostUSD, DurationMs: u.DurationMs}
		if out != nil {
			*out = append(*out, task.Step{ID: id, Kind: "llm", Status: task.Succeeded, Usage: usage})
		}
		addUsage(&sum, usage)
	}
	if u := total; u != nil {
		// Per-turn totals supersede substeps. Some adapters only report
		// context usage at turn level and currency/tokens at step level.
		sum.InputTokens = cmp.Or(u.InputTokens, sum.InputTokens)
		sum.OutputTokens = cmp.Or(u.OutputTokens, sum.OutputTokens)
		sum.CachedTokens = cmp.Or(u.CachedTokens, sum.CachedTokens)
		sum.ThinkingTokens = cmp.Or(u.ThinkingTokens, sum.ThinkingTokens)
		sum.TotalTokens = cmp.Or(u.TotalTokens, sum.TotalTokens)
		sum.CostUSD = cmp.Or(u.CostUSD, sum.CostUSD)
		sum.DurationMs = cmp.Or(u.DurationMs, sum.DurationMs)
	}
	return sum
}

func addUsage(dst *task.Usage, u task.Usage) {
	dst.InputTokens += u.InputTokens
	dst.OutputTokens += u.OutputTokens
	dst.CachedTokens += u.CachedTokens
	dst.ThinkingTokens += u.ThinkingTokens
	dst.TotalTokens += u.TotalTokens
	dst.CostUSD += u.CostUSD
	dst.DurationMs += u.DurationMs
}

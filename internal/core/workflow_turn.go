package core

import (
	"context"
	"sync"

	"mycode/internal/agent"
	"mycode/internal/contract/task"
	"mycode/internal/core/lifecycle"
	"mycode/internal/core/workflow"
	"mycode/internal/turnreview"
)

// WorkflowTurn observes a single reserved run. Publishing only the latest
// cumulative counters keeps a slow scheduler from blocking the UI/engine.
type WorkflowTurn struct {
	Source        turnreview.Source
	usedModel     string
	Check         string
	ctx           context.Context
	mu            sync.Mutex
	progress      workflow.Progress
	reply         string
	done, noRetry bool
	wake          chan struct{}
}

func (t *WorkflowTurn) Context() context.Context {
	if t == nil {
		return context.Background()
	}
	return t.ctx
}

// Outcome prevents a generic Done racing cancellation, or a provider exiting
// with an open gate, from authorizing the next dependent task.
func (t *WorkflowTurn) Outcome(state lifecycle.State) agent.TurnOutcome {
	if t == nil {
		return state.Outcome
	}
	if t.ctx.Err() != nil {
		return agent.TurnCancelled
	}
	if state.Outcome == "" && (state.Approval || state.Question) {
		return agent.TurnInterrupted
	}
	return state.Outcome
}

func (t *WorkflowTurn) signal() {
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (t *WorkflowTurn) Begin(id string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.progress.RunID = id
	t.signal()
}

func (t *WorkflowTurn) Update(status string, usage *MessageUsage, steps []UsageStep) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return
	}
	t.progress.Status = task.Status(status)
	t.progress.Usage = executionUsage(usage, steps, nil)
	t.signal()
}

func (t *WorkflowTurn) Finish(outcome agent.TurnOutcome, reply string, usage *MessageUsage, steps []UsageStep, noRetry bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return
	}
	t.usedModel = measuredModel(steps)
	t.done, t.noRetry = true, noRetry || outcome == agent.TurnInterrupted
	t.progress.Status = runStatus(&Message{Outcome: string(outcome)}, "ready", true)
	t.progress.Usage = executionUsage(usage, steps, nil)
	if t.progress.Status == task.Succeeded {
		t.reply = reply
	}
	t.signal()
}

func (t *WorkflowTurn) read() (workflow.Result, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	result := workflow.Result{Progress: t.progress, UsedModel: t.usedModel, Reply: t.reply, NoRetry: t.noRetry}
	switch t.progress.Status {
	case task.Failed:
		result.Reason = "agent_failed"
	case task.Interrupted:
		result.Reason = "interrupted"
	}
	return result, t.done
}

func (e *Engine) reportWorkflowLocked(th *Thread) {
	if r := e.activeRuns[th.ID]; r != nil && r.workflow != nil && len(th.Messages) > 0 {
		m := &th.Messages[len(th.Messages)-1]
		r.workflow.Update(th.Status, m.Usage, m.UsageSteps)
	}
}

package core

import (
	"time"

	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"
)

// WorkflowFinished identifies a single terminal transition across devices.
// A resumed workflow can finish again with the same ID and a new timestamp.
type WorkflowFinished struct {
	WorkflowID string      `json:"workflow_id"`
	Status     task.Status `json:"status"`
	Reason     string      `json:"reason,omitempty"`
	FinishedAt time.Time   `json:"finished_at"`
}

// WorkflowNotifier is optional. Implementations must enqueue delivery without
// blocking the scheduler or re-entering the workflow service.
type WorkflowNotifier interface {
	OnWorkflowFinished(WorkflowFinished)
}

func (s *WorkflowService) finished(g workflow.Snapshot) {
	ev := WorkflowFinished{WorkflowID: g.ID, Status: g.Status, Reason: g.Reason, FinishedAt: g.FinishedAt}
	s.events.Publish("workflow.finished", ev)
	if s.notifyFinished != nil {
		s.notifyFinished(ev)
	}
}

func (e *Engine) workflowNotifier() WorkflowNotifier {
	e.mu.RLock()
	defer e.mu.RUnlock()
	n, _ := e.notifier.(WorkflowNotifier)
	return n
}

func (e *Engine) notifyWorkflowFinished(ev WorkflowFinished) {
	if n := e.workflowNotifier(); n != nil {
		n.OnWorkflowFinished(ev)
	}
}

func (e *Engine) WorkflowPushEnabled() bool { return e.workflowNotifier() != nil }

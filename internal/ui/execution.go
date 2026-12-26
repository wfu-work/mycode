package mycodeui

import (
	"context"

	"mycode/internal/agent"
	"mycode/internal/contract/task"
	"mycode/internal/core"
	"mycode/internal/core/lifecycle"
)

func executionID(th *Thread, msg *Message) string {
	if msg.execution.ID != "" {
		return msg.execution.ID
	}
	for i := len(th.Messages) - 1; i > 0; i-- {
		if th.Messages[i] == msg && th.Messages[i-1].IsUser && th.Messages[i-1].ID != "" {
			return th.Messages[i-1].ID
		}
	}
	return msg.ID
}

func (d *desktopRemoteAdapter) validateRetry(th *Thread, id string) error {
	if id == "" {
		return nil
	}
	if busy, _ := threadActiveRun(th); busy {
		return core.ErrInvalidRetry
	}
	ct := d.app.projectUIThreadToCore(th, threadProjectOptions{includeMessages: true, includeActiveRun: true})
	return core.ValidateRetry(&ct, id)
}

func (d *desktopRemoteAdapter) ExecutionTask(ctx context.Context, id string) (task.Task, error) {
	return d.app.sessionService().ExecutionTask(ctx, id)
}

func (t *Thread) taskState() lifecycle.State {
	busy, _ := threadActiveRun(t)
	s := lifecycle.State{Active: busy, Queued: len(t.Queue) > 0}
	if s.Queued {
		s.Paused = t.Queue[0].paused
	}
	for _, m := range t.Messages {
		if m == nil {
			continue
		}
		s.Approval = s.Approval || m.pendingApproval() != nil
		s.Question = s.Question || m.hasPendingQuestionRPC()
	}
	return s
}

func (t *Thread) pauseQueue() {
	for i := range t.Queue {
		t.Queue[i].paused = true
	}
}

func (t *Thread) completion(outcome agent.TurnOutcome, closing bool) lifecycle.Completion {
	state := t.taskState()
	state.Outcome, state.Closing = outcome, closing
	return state.Finish(false)
}

func queueSendError(th *Thread, q QueuedMessage) error {
	s := th.taskState()
	s.Paused = q.paused
	s.Approval = s.Approval || th.Status == StatusWaiting
	return core.CheckQueueSend(s, q.needsContext)
}

// Capture only hook and event fields, without projecting the entire transcript.
func (a *App) reportTurn(t *Thread, m *Message) {
	if m == nil {
		return
	}
	r := core.TurnReport{WorkflowNode: m.workflow != nil, ThreadID: t.ID, RunID: executionID(t, m), SessionID: t.SessionID, RepoID: t.RepoID,
		WorktreePath: t.WorktreePath, Branch: t.Branch, Provider: string(t.Provider), Title: t.displayTitle(),
		Model: t.ModelLabel, SidebarGroup: t.SidebarGroup, SourcePlugin: t.SourcePlugin, PersonaEntityID: t.PersonaEntityID,
		Status: t.Status.Wire(), Outcome: m.outcome}
	core.FinishReview(&a.diffRefreshWG, a.PrefsPath, r, m.Text != "" || m.InlineDiff != nil, a.events())
	a.events().Finish(r)
	m.finishWorkflowTurn()
	if a.pluginManager() != nil {
		if repo := a.repoByID(t.RepoID); repo != nil {
			r.RepoName = repo.Name
		}
		r.Reply = firstNonEmptyStr(m.Text, m.lastError)
		a.firePluginHookAsync(r.Hook())
	}
}

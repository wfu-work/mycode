package mycodeui

import (
	"context"

	"mycode/internal/contract/task"
	"mycode/internal/core"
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
	var out task.Task
	err := d.withRealThread(ctx, false, id, func(th *Thread) error {
		ct := d.app.projectUIThreadToCore(th, threadProjectOptions{includeMessages: true, includeActiveRun: true})
		out = core.BuildTask(&ct)
		return nil
	})
	return out, err
}

func queueSendError(th *Thread, q QueuedMessage) error {
	if q.needsContext {
		return core.ErrQueueContextLost
	}
	if q.paused {
		if busy, _ := threadActiveRun(th); busy || th.Status == StatusWaiting || th.pendingApproval() != nil {
			return core.ErrQueueBusy
		}
	}
	return nil
}

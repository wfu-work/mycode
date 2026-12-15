package core

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"mycode/internal/agent"
	"mycode/internal/core/lifecycle"
)

// TaskService owns the runner protocol for a local attempt. Hosts reserve the
// attempt and checkpoint it before starting. Each attempt gets its own event
// gate so a late callback cannot terminate or mutate the following attempt.
type TaskService struct {
	Runner agent.Runner
}

func (s AgentService) Tasks() TaskService { return TaskService{Runner: s} }

// Reserve installs a stable control handle before persistence or runner startup.
// Cancel during startup reaches the child even if Start returns much later.
func (s TaskService) Reserve(parent context.Context) *TaskRun {
	ctx, cancel := context.WithCancel(parent)
	r := &TaskRun{ctx: ctx, cancel: cancel, runner: s.Runner, done: make(chan struct{})}
	r.Handle = agent.NewInteractiveRunHandle(r.stop, r.done, func(id string, decision agent.ApprovalDecision) bool {
		return r.child.Load().ResolveApproval(id, decision)
	}).WithTaskStop(func(id string) bool {
		return r.child.Load().StopTask(id)
	}).WithUserInputResolver(func(id, answer string) bool {
		return r.child.Load().ResolveUserInput(id, answer)
	}).WithSteer(func(prompt string, images []string) bool {
		return r.child.Load().Steer(prompt, images)
	}).WithSteerCheck(func() bool {
		return r.child.Load().CanSteer()
	})
	return r
}

type TaskRun struct {
	Handle    *agent.RunHandle
	ctx       context.Context
	cancel    context.CancelFunc
	runner    agent.Runner
	started   atomic.Bool
	child     atomic.Pointer[agent.RunHandle]
	stopOnce  sync.Once
	done      chan struct{}
	closeOnce sync.Once

	mu       sync.Mutex
	pending  []agent.Event
	emitting bool
	emit     func(agent.Event)
	outcome  agent.TurnOutcome
}

func (r *TaskRun) Context() context.Context { return r.ctx }

func (r *TaskRun) stop() {
	r.cancel()
	if h := r.child.Load(); h != nil {
		r.stopOnce.Do(h.Cancel)
	}
}

// Release also covers a reservation abandoned during preflight.
func (r *TaskRun) Release() {
	r.cancel()
	r.closeOnce.Do(func() { close(r.done) })
}

// Start is the single-step API for hosts without a preflight stage.
func (s TaskService) Start(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*TaskRun, error) {
	r := s.Reserve(ctx)
	if err := r.Start(req, emit); err != nil {
		return nil, err
	}
	return r, nil
}

// Start a reserved attempt once. Providers can emit synchronous callbacks.
// Keep frames in order until interactive controls are ready to receive replies.
func (r *TaskRun) Start(req agent.RunRequest, emit func(agent.Event)) error {
	if !r.started.CompareAndSwap(false, true) {
		return errors.New("task already started")
	}
	if err := r.ctx.Err(); err != nil {
		r.Release()
		return err
	}
	if emit == nil {
		emit = func(agent.Event) {}
	}
	r.emit = emit
	var err error
	var handle *agent.RunHandle
	if r.runner == nil {
		err = errors.New("agent runner unavailable")
	} else {
		handle, err = r.runner.Start(r.ctx, req, r.accept)
		if err == nil && handle == nil {
			err = errors.New("agent runner returned no handle")
		}
	}
	r.mu.Lock()
	r.child.Store(handle)
	if err != nil {
		// No interactive request can be answered after a startup failure.
		r.pending = []agent.Event{{Kind: agent.EventError, Err: err.Error()}, {Kind: agent.EventDone, Outcome: agent.TurnFailed}}
	}
	r.drainLocked()
	r.mu.Unlock()
	if err != nil || r.ctx.Err() != nil {
		r.stop()
	}
	if err != nil {
		<-r.done
	}
	return err
}

func (r *TaskRun) accept(ev agent.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.emit == nil {
		return
	}
	r.pending = append(r.pending, ev)
	r.drainLocked()
}

// Only one callback drains a run. A reply may synchronously trigger more
// provider events, so never invoke host code while holding the gate lock.
func (r *TaskRun) drainLocked() {
	if r.emitting {
		return
	}
	for len(r.pending) > 0 && r.emit != nil {
		ev := r.pending[0]
		if r.child.Load() == nil && (ev.Kind == agent.EventApproval || ev.Kind == agent.EventQuestions) {
			return // Resume after Start installs the interactive handle.
		}
		r.pending[0] = agent.Event{}
		if len(r.pending) == 1 {
			r.pending = r.pending[:0]
		} else {
			r.pending = r.pending[1:]
		}
		r.outcome = lifecycle.Outcome(r.outcome, ev)
		if ev.Kind == agent.EventDone {
			ev.Outcome = r.outcome
		}
		r.emitting = true
		r.mu.Unlock()
		r.emit(ev)
		r.mu.Lock()
		r.emitting = false
		if ev.Kind == agent.EventDone {
			r.emit = nil
			r.pending = nil
			r.closeOnce.Do(func() { close(r.done) })
		}
	}
}

// Wait accepts both end signals used by existing runners. When a provider
// only closes its handle, deliver the same terminal event to both hosts.
func (r *TaskRun) Wait(ctx context.Context) {
	defer r.Release()
	select {
	case <-r.done:
		return
	case <-r.child.Load().Done():
	case <-r.ctx.Done():
	case <-ctx.Done():
	}
	var outcome agent.TurnOutcome
	if ctx.Err() != nil || r.ctx.Err() != nil {
		outcome = agent.TurnCancelled
		r.stop()
	}
	r.finish(outcome)
}

// WaitForExit keeps ownership of a background worker's journal until the
// provider exits. An incomplete journal must never start the next queued task.
func (r *TaskRun) WaitForExit() {
	defer r.Release()
	<-r.child.Load().Done()
	outcome := agent.TurnInterrupted
	if r.ctx.Err() != nil {
		outcome = agent.TurnCancelled
	}
	r.finish(outcome)
}

func (r *TaskRun) finish(outcome agent.TurnOutcome) {
	r.accept(agent.Event{Kind: agent.EventDone, Outcome: outcome})
	<-r.done
}

// CheckQueueSend keeps restored drafts and missing attachments behind the
// same manual gate in local, remote desktop and standalone dispatch.
func CheckQueueSend(s lifecycle.State, needsContext bool) error {
	if needsContext {
		return ErrQueueContextLost
	}
	if s.Question {
		return ErrQuestionPending
	}
	if s.Paused && (s.Active || s.Approval) {
		return ErrQueueBusy
	}
	return nil
}

func (e *Engine) taskStateLocked(th *Thread) lifecycle.State {
	s := lifecycle.State{Active: e.activeRuns[th.ID] != nil, Approval: e.hasPendingApprovalLocked(th.ID), Queued: len(th.queue) > 0, Closing: e.closed}
	if n := len(th.Messages); n > 0 {
		s.Question = th.Messages[n-1].hasPendingQuestion()
	}
	if s.Queued {
		s.Paused = th.queue[0].message.QueuePaused
	}
	return s
}

func (th *Thread) pauseQueue() {
	for i := range th.queue {
		th.queue[i].message.QueuePaused = true
	}
}

// A terminated process can no longer answer its outstanding gate. Keep the
// historical record but never expose a stale interactive request.
func (e *Engine) expireApprovalsLocked(threadID string) {
	for _, ap := range e.approvals {
		if ap.ThreadID == threadID && ap.Decision == "" {
			ap.Decision = "cancelled"
		}
	}
}

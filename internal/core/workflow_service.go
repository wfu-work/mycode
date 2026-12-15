package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"
)

// WorkflowBackend is optional so older workspace clients can continue to work.
type WorkflowBackend interface{ Workflows() *WorkflowService }

// WorkflowHost reuses the same user-visible sessions, permissions, hooks and
// checkpoints as manual turns. Neither the scheduler nor the transport owns a runner.
type WorkflowHost interface {
	WorkflowTargets(context.Context) (AgentService, WorkspaceService, error)
	CreateThread(context.Context, CreateThreadInput) (Thread, error)
	SendMessage(context.Context, string, SendMessageInput) (Message, error)
}

var (
	ErrWorkflowInvalid  = errors.New("invalid workflow")
	ErrWorkflowBusy     = errors.New("workflow already running")
	ErrWorkflowNotFound = errors.New("workflow not found")
)

const workflowHistoryLimit = 20

type WorkflowService struct {
	mu      sync.Mutex
	host    WorkflowHost
	events  WorkspaceEvents
	history []workflow.Snapshot
	cancel  context.CancelFunc
	closed  bool
	stop    chan struct{}
	wg      sync.WaitGroup
	path    string
	ready   chan struct{}
	saveErr error
}

func (e *Engine) Workflows() *WorkflowService { return e.workflows }

func (e *Engine) WorkflowTargets(ctx context.Context) (AgentService, WorkspaceService, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return AgentService{}, WorkspaceService{}, context.Canceled
	}
	return e.agentsLocked(), e.workspace, ctx.Err()
}

func (s *WorkflowService) List() []workflow.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]workflow.Snapshot, len(s.history))
	for i, g := range s.history {
		out[i] = g.Clone()
	}
	return out
}

func (s *WorkflowService) Get(id string) (workflow.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.history {
		if g.ID == id {
			return g.Clone(), nil
		}
	}
	return workflow.Snapshot{}, ErrWorkflowNotFound
}

func (s *WorkflowService) Cancel(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.history) > 0 && s.history[0].ID == id && s.cancel != nil {
		s.cancel()
		return nil
	}
	for _, g := range s.history {
		if g.ID == id {
			return nil
		}
	}
	return ErrWorkflowNotFound
}

func (s *WorkflowService) Start(ctx context.Context, spec workflow.Spec) (workflow.Snapshot, error) {
	if err := workflow.Validate(spec); err != nil {
		return workflow.Snapshot{}, fmt.Errorf("%w: %w", ErrWorkflowInvalid, err)
	}
	s.mu.Lock()
	host, ready := s.host, s.ready
	closed, busy := s.closed, s.cancel != nil
	s.mu.Unlock()
	if closed {
		return workflow.Snapshot{}, context.Canceled
	}
	if busy {
		return workflow.Snapshot{}, ErrWorkflowBusy
	}
	if ready != nil {
		select {
		case <-ready:
		case <-ctx.Done():
			return workflow.Snapshot{}, ctx.Err()
		}
	}
	agents, workspaces, err := host.WorkflowTargets(ctx)
	if err != nil {
		return workflow.Snapshot{}, err
	}
	if agents.Runner == nil || agents.Registry == nil {
		return workflow.Snapshot{}, fmt.Errorf("%w: no runner", ErrWorkflowInvalid)
	}
	for i, n := range spec.Nodes {
		if _, ok := agents.Registry.Get(NormalizeProvider(n.Provider)); !ok {
			return workflow.Snapshot{}, fmt.Errorf("%w: unknown provider at node %d", ErrWorkflowInvalid, i+1)
		}
	}
	if spec.RepoID != "" {
		r, err := workspaces.Resolve(spec.RepoID)
		if err != nil || r.ID != spec.RepoID || r.NonGit {
			return workflow.Snapshot{}, fmt.Errorf("%w: a registered Git repository is required", ErrWorkflowInvalid)
		}
	}
	spec = spec.Clone()
	initial := workflow.Initial(spec)
	initial.ID = "wf-" + randomHex(10)
	initial.StartedAt = time.Now().UTC()

	s.mu.Lock()
	if s.closed || s.ready != ready || ctx.Err() != nil {
		s.mu.Unlock()
		return workflow.Snapshot{}, context.Canceled
	}
	if s.cancel != nil {
		s.mu.Unlock()
		return workflow.Snapshot{}, ErrWorkflowBusy
	}
	if s.saveErr != nil {
		err := s.saveErr
		s.mu.Unlock()
		return workflow.Snapshot{}, err
	}
	runCtx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	previous := s.history
	s.history = append([]workflow.Snapshot{initial}, previous[:min(len(previous), workflowHistoryLimit-1)]...)
	path, history := s.path, s.history
	s.wg.Add(1)
	s.mu.Unlock()

	// The initial checkpoint precedes any Git operations or agent launches.
	if err := saveWorkflows(path, history); err != nil {
		cancel()
		s.mu.Lock()
		if s.ready == ready {
			s.cancel = nil
			s.history = previous
		}
		s.mu.Unlock()
		s.wg.Done()
		return workflow.Snapshot{}, err
	}
	s.changed(initial.ID)
	go func() {
		defer s.wg.Done()
		defer cancel()
		run := func(ctx context.Context, a workflow.Attempt, progress func(workflow.Progress)) workflow.Result {
			return executeWorkflowTurn(ctx, host, spec.RepoID, a, progress, s.stop)
		}
		update := func(g workflow.Snapshot) {
			// Commit the terminal snapshot once, below.
			if !g.FinishedAt.IsZero() {
				return
			}
			g.ID, g.StartedAt = initial.ID, initial.StartedAt
			s.record(g, false)
		}
		final := workflow.Run(runCtx, spec, run, update)
		final.ID, final.StartedAt = initial.ID, initial.StartedAt
		s.record(final, true)
	}()
	return initial.Clone(), nil
}

func (s *WorkflowService) changed(id string) {
	s.events.Publish("workflow.updated", map[string]string{"workflow_id": id})
}

func (s *WorkflowService) close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	if !s.closed {
		close(s.stop)
	}
	s.closed = true
	s.mu.Unlock()
	s.wg.Wait()
	return s.saveErr
}

// The runner remains attached to a regular thread. Only explicitly shared
// final replies, never tool output or a transcript, reach the next node.
func executeWorkflowTurn(ctx context.Context, host WorkflowHost, repo string, a workflow.Attempt, progress func(workflow.Progress), stop <-chan struct{}) workflow.Result {
	if ctx.Err() != nil {
		return workflow.Result{Progress: workflow.Progress{Status: task.Cancelled}}
	}
	id := a.ThreadID
	if id == "" {
		mode := "quick"
		if repo != "" {
			mode = "worktree"
		}
		in := CreateThreadInput{Title: cmp.Or(a.Node.Title, a.Node.ID), Provider: a.Node.Provider, ModelID: &a.Node.Model,
			RepoName: repo, WorkspaceMode: mode, WorkflowNode: true}
		th, err := host.CreateThread(ctx, in)
		if err != nil {
			return workflow.Result{Progress: workflow.Progress{Status: task.Failed}, NoRetry: true}
		}
		id = th.ID
	}
	p := workflow.Progress{ThreadID: id, Status: task.Running}
	progress(p)
	if ctx.Err() != nil {
		p.Status = task.Cancelled
		return workflow.Result{Progress: p}
	}
	turn := &WorkflowTurn{ctx: ctx, progress: p, wake: make(chan struct{}, 1)}
	in := SendMessageInput{Text: a.Prompt, RetryOf: a.RetryOf, Workflow: turn}
	_, err := host.SendMessage(ctx, id, in)
	if err != nil {
		// A synchronous runner failure has already produced a real run and
		// may be retried. Validation, policy and save failures must not be.
		if result, done := turn.read(); done {
			return result
		}
		p.Status = task.Failed
		return workflow.Result{Progress: p, NoRetry: true}
	}
	for {
		select {
		case <-turn.wake:
			result, done := turn.read()
			if done {
				return result
			}
			progress(result.Progress)
		case <-stop:
			// The attempt's own context stops its reserved handle. Never cancel
			// a session by ID alone: a later manual run may already own it.
			result, done := turn.read()
			if done {
				return result
			}
			result.Status = task.Cancelled
			return result
		}
	}
}

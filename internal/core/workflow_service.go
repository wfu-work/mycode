package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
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
	ErrWorkflowBusy     = errors.New("duplicate workflow or full queue")
	ErrWorkflowPause    = errors.New("workflow cannot be paused")
	ErrWorkflowResume   = errors.New("workflow cannot be resumed")
	ErrWorkflowNotFound = errors.New("workflow not found")
)

const workflowHistoryLimit = 20

type WorkflowService struct {
	write           sync.Mutex // Serializes checkpoint transactions without blocking UI readers.
	mu              sync.Mutex
	jobs            map[string]workflowJob // Entries are immutable after publication.
	active          string
	host            WorkflowHost
	events          WorkspaceEvents
	notifyFinished  func(WorkflowFinished)
	history         []workflow.Snapshot // Immutable once published under mu.
	historyRevision uint64
	cancel          context.CancelFunc
	closed          bool
	stop            chan struct{}
	wg              sync.WaitGroup
	path            string
	ready           chan struct{}
	saveErr         error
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

func (s *WorkflowService) replaceHistoryLocked(history []workflow.Snapshot) {
	s.history = history
	s.historyRevision++
}

func (s *WorkflowService) List() []workflow.Snapshot {
	list, _ := s.ListSince(0)
	return list
}

// ListSince returns an independent copy or nil if the caller has this revision.
// Revisions are local to one service. Zero always requests a complete list.
func (s *WorkflowService) ListSince(previous uint64) ([]workflow.Snapshot, uint64) {
	s.mu.Lock()
	history, revision := s.history, s.historyRevision+1
	s.mu.Unlock()
	if previous == revision {
		return nil, revision
	}
	out := make([]workflow.Snapshot, len(history))
	for i, g := range history {
		out[i] = g.Clone()
	}
	return out, revision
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

// Spec is a local-only copy for editing. Public clients only receive snapshots.
func (s *WorkflowService) Spec(id string) (workflow.Spec, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return workflow.Spec{}, ErrWorkflowNotFound
	}
	return j.Spec.Clone(), nil
}

// WorkflowDesktopSettings belongs to the private worker protocol. Templates
// cannot choose a permission mode, set a worktree root or enable setup hooks.
type WorkflowDesktopSettings struct {
	Modes          map[string]string
	WorktreeRoot   string
	RunSetupScript bool
}

type workflowJob struct {
	Desktop *WorkflowDesktopSettings `json:"desktop,omitempty"`
	Spec    workflow.Spec
	State   workflow.Checkpoint
}

func (s *WorkflowService) Cancel(id string) error {
	s.write.Lock()
	defer s.write.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return context.Canceled
	}
	if s.active == id && s.cancel != nil {
		s.cancel()
		s.mu.Unlock()
		return nil
	}
	job, ok := s.jobs[id]
	if !ok || (job.State.Snapshot.Status != task.Queued && !job.State.Snapshot.Paused) {
		s.mu.Unlock()
		_, err := s.Get(id)
		return err
	}
	ready := s.ready
	s.mu.Unlock()
	job.State = job.State.Clone()
	cancelPendingWorkflow(&job.State)
	return s.commit(ready, job, workflowUpdate)
}

func cancelPendingWorkflow(cp *workflow.Checkpoint) {
	g := &cp.Snapshot
	g.Paused, cp.Continuation = false, nil
	g.Status, g.Reason, g.FinishedAt, g.ResumeAvailable = task.Cancelled, "cancelled", time.Now().UTC(), true
	for i := range g.Nodes {
		n := &g.Nodes[i]
		if n.Status == task.Queued {
			n.Status, n.Reason, n.FinishedAt = task.Cancelled, "cancelled", g.FinishedAt
		}
	}
}

func (s *WorkflowService) Start(ctx context.Context, spec workflow.Spec) (workflow.Snapshot, error) {
	if err := workflow.Validate(spec); err != nil {
		return workflow.Snapshot{}, fmt.Errorf("%w: %w", ErrWorkflowInvalid, err)
	}
	return s.submit(ctx, spec.Clone(), "", nil)
}

// StartDesktop is only for the desktop's private local helper. Provider modes
// are captured on submission, never read from imported or paired-client specs.
func (s *WorkflowService) StartDesktop(ctx context.Context, spec workflow.Spec, desktop WorkflowDesktopSettings) (workflow.Snapshot, error) {
	if workflow.Validate(spec) != nil || desktop.Modes == nil {
		return workflow.Snapshot{}, ErrWorkflowInvalid
	}
	desktop.Modes = maps.Clone(desktop.Modes)
	return s.submit(ctx, spec.Clone(), "", &desktop)
}

// Resume reuses the same identity, completed predecessors, thread links and
// accumulated charges. A simultaneous second request cannot replay the graph.
func (s *WorkflowService) Resume(ctx context.Context, id string) (workflow.Snapshot, error) {
	if id == "" {
		return workflow.Snapshot{}, ErrWorkflowNotFound
	}
	return s.submit(ctx, workflow.Spec{}, id, nil)
}

func (s *WorkflowService) submit(ctx context.Context, spec workflow.Spec, id string, desktop *WorkflowDesktopSettings) (workflow.Snapshot, error) {
	s.mu.Lock()
	generation := s.ready
	s.mu.Unlock()
	if err := s.WaitReady(ctx); err != nil {
		return workflow.Snapshot{}, err
	}
	s.mu.Lock()
	host, ready := s.host, s.ready
	old, ok := s.jobs[id]
	s.mu.Unlock()
	if generation != ready {
		return workflow.Snapshot{}, context.Canceled
	}
	if id != "" {
		if !ok {
			if _, err := s.Get(id); err != nil {
				return workflow.Snapshot{}, err
			}
			return workflow.Snapshot{}, ErrWorkflowResume
		}
		if !old.State.Snapshot.Paused && !old.State.Snapshot.ResumeAvailable {
			return workflow.Snapshot{}, ErrWorkflowResume
		}
		spec, desktop = old.Spec, old.Desktop
	}
	agents, workspaces, err := host.WorkflowTargets(ctx)
	if err != nil {
		return workflow.Snapshot{}, err
	}
	if agents.Runner == nil || agents.Registry == nil {
		return workflow.Snapshot{}, fmt.Errorf("%w: no runner", ErrWorkflowInvalid)
	}
	for i, n := range spec.Nodes {
		provider := NormalizeProvider(n.Provider)
		if desktop != nil {
			mode := desktop.Modes[n.Provider]
			if mode == "" || string(agents.Permission(provider, "", mode)) != mode {
				return workflow.Snapshot{}, ErrWorkflowInvalid
			}
		}
		if _, ok := agents.Registry.Get(provider); !ok {
			return workflow.Snapshot{}, fmt.Errorf("%w: unknown provider at node %d", ErrWorkflowInvalid, i+1)
		}
	}
	if spec.RepoID != "" {
		r, err := workspaces.Resolve(spec.RepoID)
		if err != nil || r.ID != spec.RepoID || r.NonGit {
			return workflow.Snapshot{}, fmt.Errorf("%w: a registered Git repository is required", ErrWorkflowInvalid)
		}
	}

	if id != "" {
		if old.State.Snapshot.Paused {
			// Revalidate the host first, but preserve the live cycle. Only a
			// terminal checkpoint needs reconciliation and a fresh retry cycle.
			return s.setPaused(ctx, ready, id, false)
		}
		old.State, err = reconcileWorkflow(ctx, host, spec, old.State)
		if err != nil {
			return workflow.Snapshot{}, ErrWorkflowResume
		}
	}
	s.write.Lock()
	defer s.write.Unlock()
	s.mu.Lock()
	if s.closed || ready != s.ready || ctx.Err() != nil {
		s.mu.Unlock()
		return workflow.Snapshot{}, context.Canceled
	}
	if s.saveErr != nil {
		err := s.saveErr
		s.mu.Unlock()
		return workflow.Snapshot{}, err
	}
	for _, g := range s.history {
		if g.FinishedAt.IsZero() && reflect.DeepEqual(spec, s.jobs[g.ID].Spec) {
			s.mu.Unlock()
			return workflow.Snapshot{}, ErrWorkflowBusy
		}
	}
	current, exists := s.jobs[id]
	s.mu.Unlock()
	job := workflowJob{Spec: spec, Desktop: desktop}
	if id != "" {
		if !exists || !current.State.Snapshot.ResumeAvailable || current.State.Snapshot.FinishedAt != old.State.Snapshot.FinishedAt {
			return workflow.Snapshot{}, ErrWorkflowResume
		}
		job.State, err = workflow.PrepareResume(spec, old.State)
		if err != nil {
			return workflow.Snapshot{}, ErrWorkflowResume
		}
	} else {
		job.State.Snapshot = workflow.Initial(spec)
		job.State.Snapshot.ID = "wf-" + randomHex(10)
		job.State.Snapshot.StartedAt = time.Now().UTC()
	}
	if err := s.commit(ready, job, workflowAdmit); err != nil {
		return workflow.Snapshot{}, err
	}
	return job.State.Snapshot.Clone(), nil
}

// Only one graph occupies a host at a time. Its node limit bounds total
// concurrency. A higher priority never preempts live turns. Oldest wins ties.
func (s *WorkflowService) dispatchLocked() {
	if s.active != "" || s.closed || s.saveErr != nil {
		return
	}
	var next workflowJob
	for i := len(s.history) - 1; i >= 0; i-- {
		g := s.history[i]
		if !g.Paused && g.Status == task.Queued && (next.State.Snapshot.ID == "" || g.Priority > next.Spec.Priority) {
			next = s.jobs[g.ID]
		}
	}
	if next.State.Snapshot.ID == "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.active, s.cancel = next.State.Snapshot.ID, cancel
	host, ready := s.host, s.ready
	s.wg.Go(func() {
		defer cancel()
		run := func(ctx context.Context, a workflow.Attempt, progress func(workflow.Progress)) workflow.Result {
			return executeWorkflowTurn(ctx, host, next.Spec.RepoID, next.Desktop, a, progress, s.stop)
		}
		id := next.State.Snapshot.ID
		paused := func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return ready == s.ready && s.jobs[id].State.Snapshot.Paused
		}
		result := workflow.RunPausable(ctx, next.Spec, next.State, run, func(cp workflow.Checkpoint) {
			s.write.Lock()
			defer s.write.Unlock()
			// A live executor's progress must not overwrite a concurrent pause.
			cp.Snapshot.Paused = cp.Snapshot.FinishedAt.IsZero() && paused()
			if err := s.commit(ready, workflowJob{Spec: next.Spec, Desktop: next.Desktop, State: cp}, workflowUpdate); err != nil {
				cancel()
			}
		}, paused)
		if result.Snapshot.Paused {
			next.State = result
			s.parkWorkflow(ctx, ready, next)
		}
	})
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
	s.write.Lock()
	defer s.write.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveErr
}

// The runner remains attached to a regular thread. Only explicitly shared
// final replies, never tool output or a transcript, reach the next node.
func executeWorkflowTurn(ctx context.Context, host WorkflowHost, repo string, desktop *WorkflowDesktopSettings, a workflow.Attempt, progress func(workflow.Progress), stop <-chan struct{}) workflow.Result {
	if ctx.Err() != nil {
		return workflow.Result{Progress: workflow.Progress{Status: task.Cancelled}}
	}
	input, err := workflowInput(ctx, host, repo, a)
	if err != nil {
		return workflow.Result{Progress: workflow.Progress{Status: task.Failed}, Reason: "session_changed", NoRetry: true}
	}
	id := a.ThreadID
	if id == "" {
		mode := "quick"
		if repo != "" {
			mode = "worktree"
		}
		in := CreateThreadInput{Title: cmp.Or(a.Node.Title, a.Node.ID), Provider: a.Node.Provider, ModelID: &a.Node.Model,
			RepoName: repo, WorkspaceMode: mode, workflowSettings: desktop, WorkflowNode: true, transfer: input}
		if desktop != nil {
			in.PermissionMode = desktop.Modes[a.Node.Provider]
		}
		th, err := host.CreateThread(ctx, in)
		if err != nil {
			return workflow.Result{Progress: workflow.Progress{Status: task.Failed}, Reason: "prepare_failed", NoRetry: true}
		}
		id = th.ID
	} else {
		// A queued recovery may have waited behind a long graph. An intervening
		// user edit must not silently redirect a retry to another model or repo.
		reader, ok := host.(ThreadPageBackend)
		if !ok {
			return workflow.Result{Progress: workflow.Progress{Status: task.Failed}, Reason: "session_changed", NoRetry: true}
		}
		th, err := reader.ThreadPage(ctx, id, 1, "")
		expected := workflow.NodeState{ThreadID: id, Provider: a.Node.Provider, Model: a.Node.Model}
		if err != nil || input != nil && !input.Matches(ctx, expandHomeDir(th.WorktreePath)) || !matchesWorkflowThread(th, repo, expected) || desktop != nil && string(th.PermissionMode) != desktop.Modes[a.Node.Provider] {
			return workflow.Result{Progress: workflow.Progress{Status: task.Failed}, Reason: "session_changed", NoRetry: true}
		}
	}
	p := workflow.Progress{ThreadID: id, Status: task.Running}
	if input != nil {
		p.InputVersion = input.Version
	}
	progress(p)
	if ctx.Err() != nil {
		p.Status = task.Cancelled
		return workflow.Result{Progress: p}
	}
	turn := &WorkflowTurn{Check: a.Node.Check, ctx: ctx, progress: p, wake: make(chan struct{}, 1)}
	if input != nil {
		turn.Source = input.Source
	}
	turn.Source.Intermediate = a.Intermediate
	in := SendMessageInput{Text: a.Prompt, RetryOf: a.RetryOf, Workflow: turn}
	_, err = host.SendMessage(ctx, id, in)
	if err != nil {
		// A synchronous runner failure has already produced a real run and
		// may be retried. Validation, policy and save failures must not be.
		if result, done := turn.read(); done {
			return validateWorkflowResult(ctx, host, input, a.Node.Check, result)
		}
		p.Status = task.Failed
		return workflow.Result{Progress: p, Reason: "dispatch_failed", NoRetry: true}
	}
	for {
		select {
		case <-turn.wake:
			result, done := turn.read()
			if done {
				return validateWorkflowResult(ctx, host, input, a.Node.Check, result)
			}
			progress(result.Progress)
		case <-stop:
			// The attempt's own context stops its reserved handle. Never cancel
			// a session by ID alone: a later manual run may already own it.
			result, done := turn.read()
			if done {
				return validateWorkflowResult(ctx, host, input, a.Node.Check, result)
			}
			result.Status = task.Cancelled
			return result
		}
	}
}

// Busy prevents the desktop helper from retiring while the scheduler owns work.
func (s *WorkflowService) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active != ""
}

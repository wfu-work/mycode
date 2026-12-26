package workflow

import (
	"cmp"
	"context"
	"slices"
	"time"

	"mycode/internal/contract/task"
)

// Initial maps the submitted graph to a detached, prompt-free queue.
func Initial(spec Spec) Snapshot {
	out := Snapshot{
		Title: spec.Title, RepoID: spec.RepoID, Priority: spec.Priority, Status: task.Queued,
		Parallelism: cmp.Or(spec.Parallelism, DefaultParallelism),
		TokenBudget: spec.TokenBudget, CostBudgetUSD: spec.CostBudgetUSD,
		Nodes: make([]NodeState, len(spec.Nodes)),
	}
	for i, n := range spec.Nodes {
		out.Nodes[i] = NodeState{
			Stage: n.Stage, ID: n.ID, Title: n.Title, Provider: n.Provider, Model: n.Model,
			DependsOn: slices.Clone(n.DependsOn), IncludeContext: n.IncludeContext, CodeFrom: n.CodeFrom,
			Status: task.Queued, Retries: n.Retries, TimeoutSeconds: n.TimeoutSeconds,
		}
	}
	return out
}

// Clone gives the scheduler an independent graph for asynchronous dispatch.
func (s Spec) Clone() Spec {
	s.Nodes = slices.Clone(s.Nodes)
	for i := range s.Nodes {
		s.Nodes[i].DependsOn = slices.Clone(s.Nodes[i].DependsOn)
	}
	return s
}

// Clone separates a published status from later scheduler updates.
func (s Snapshot) Clone() Snapshot {
	s.Nodes = slices.Clone(s.Nodes)
	for i := range s.Nodes {
		s.Nodes[i].DependsOn = slices.Clone(s.Nodes[i].DependsOn)
	}
	return s
}

// Run owns all graph state on the calling goroutine. Executors must honor
// cancellation and return after their task stops. Until then the attempt
// retains its slot, including during timeout or budget cancellation.
func Run(ctx context.Context, spec Spec, execute Executor, notify func(Snapshot)) Snapshot {
	var publish func(Checkpoint)
	if notify != nil {
		publish = func(cp Checkpoint) { notify(cp.Snapshot) }
	}
	return RunCheckpoint(ctx, spec, Checkpoint{Snapshot: Initial(spec)}, execute, publish).Snapshot
}

// RunCheckpoint accepts Initial(spec) or the queued result of PrepareResume.
// A completed attempt is published before another node can act on its output.
// The host can synchronously cancel from notify if its durable write fails.
func RunCheckpoint(ctx context.Context, spec Spec, initial Checkpoint, execute Executor, notify func(Checkpoint)) Checkpoint {
	return RunPausable(ctx, spec, initial, execute, notify, nil)
}

// RunPausable checks the host's pause flag at each dispatch boundary. When a
// paused graph drains, return its private continuation to the host so another
// graph can run. Terminal graphs still publish their final checkpoint normally.
func RunPausable(ctx context.Context, spec Spec, initial Checkpoint, execute Executor, notify func(Checkpoint), paused func() bool) Checkpoint {
	parents, err := dependencies(spec)
	g := initial.Snapshot
	if err != nil || execute == nil || g.Paused || g.Status != task.Queued || !g.FinishedAt.IsZero() ||
		validateState(spec, initial, parents) != nil || !g.canDispatch() {
		return Checkpoint{Snapshot: Snapshot{ID: g.ID, Status: task.Failed, Reason: "failed", FinishedAt: time.Now().UTC()}}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := scheduler{
		ctx: ctx, cancel: cancel, spec: spec.Clone(), state: g.Clone(), parents: parents,
		execute: execute, events: make(chan update), slots: make([]slot, len(spec.Nodes)),
	}
	s.state.Status, s.state.ResumeAvailable = task.Running, false
	if s.state.StartedAt.IsZero() {
		s.state.StartedAt = time.Now().UTC()
	}
	for i, n := range g.Nodes {
		s.slots[i].reply = initial.Replies[n.ID]
		if initial.Continuation != nil {
			retry := initial.Continuation.Retries[n.ID]
			s.slots[i].attempts, s.slots[i].retryAt = retry.Attempts, retry.At
		}
	}
	cancelled := ctx.Done()
	var ack chan struct{}
	for {
		if ctx.Err() != nil {
			s.halt("cancelled")
			cancelled = nil // Drain running executors without spinning on a closed channel.
		}
		wake, blocked := s.schedule(paused)
		if blocked && s.active == 0 {
			cp := s.checkpoint()
			cp.Snapshot.Paused = true
			cp.Continuation = &Continuation{Retries: make(map[string]Retry)}
			for i, n := range s.state.Nodes {
				if slot := s.slots[i]; n.Status == task.Queued && slot.attempts > 0 {
					cp.Continuation.Retries[n.ID] = Retry{Attempts: slot.attempts, At: slot.retryAt}
				}
			}
			return cp
		}
		busy := s.active != 0 || !wake.IsZero()
		if busy && notify != nil {
			notify(s.checkpoint())
		}
		// The executor reports its reserved thread before sending a prompt.
		// A failed checkpoint can still cancel it at that boundary.
		if ack != nil {
			close(ack)
			ack = nil
		}
		if !busy {
			break
		}
		var retry <-chan time.Time
		if !wake.IsZero() {
			retry = time.After(time.Until(wake))
		}
		select {
		case <-cancelled:
			s.halt("cancelled")
		case <-retry:
		case u := <-s.events:
			s.apply(u)
			ack = u.ack
			if ack == nil && notify != nil && slices.ContainsFunc(s.state.Nodes, func(n NodeState) bool { return n.Status == task.Queued }) {
				notify(s.checkpoint())
			}
		}
	}
	s.finish()
	final := s.checkpoint()
	if notify != nil {
		notify(final.Clone())
	}
	return final
}

func (s *scheduler) checkpoint() Checkpoint {
	cp := Checkpoint{Snapshot: s.state.Clone(), Replies: make(map[string]string)}
	for i, n := range s.state.Nodes {
		if n.Status == task.Succeeded {
			cp.Replies[n.ID] = s.slots[i].reply
		}
	}
	return cp
}

type scheduler struct {
	ctx     context.Context
	cancel  context.CancelFunc
	spec    Spec
	state   Snapshot
	parents [][]int
	slots   []slot
	execute Executor
	events  chan update
	active  int
}

type slot struct {
	attempts int // Current dispatch cycle only, for bounded automatic retries.
	reply    string
	retryAt  time.Time
	current  task.Usage
	previous task.Usage // Sum of all completed attempts before this one.
}

type update struct {
	index, number int
	result        Result
	ack           chan struct{} // Progress only. A nil ack marks the final result.
}

// Ready nodes compete for free slots in input order. A delayed retry holds
// no slot. Finishing a blocked branch may also block earlier entries, since
// graph declaration order need not be topological.
func (s *scheduler) schedule(paused func() bool) (wake time.Time, blocked bool) {
	for changed := true; changed; {
		changed = false
		for i := range s.state.Nodes {
			n := &s.state.Nodes[i]
			if n.Status != task.Queued {
				continue
			}
			ready := true
			for _, j := range s.parents[i] {
				if s.state.Nodes[j].omitted() {
					continue
				}
				switch s.state.Nodes[j].Status {
				case task.Succeeded:
					continue
				case task.Queued, task.Running, task.Waiting:
					ready = false
				default:
					n.Status, n.Reason = task.Skipped, "dependency_failed"
					changed, ready = true, false
				}
			}
			if ready && s.skipCleanReview(i) {
				n.Status, n.Reason = task.Skipped, AlreadyPassed
				changed = true
				continue
			}
			if !ready || s.active >= s.state.Parallelism || s.ctx.Err() != nil {
				continue
			}
			if paused != nil && paused() {
				blocked = true
				continue
			}
			if at := s.slots[i].retryAt; at.After(time.Now()) {
				if wake.IsZero() || at.Before(wake) {
					wake = at
				}
				continue
			}
			s.start(i)
		}
	}
	if s.ctx.Err() != nil {
		s.halt("cancelled")
	}
	if s.active == s.state.Parallelism || s.state.Reason != "" {
		return time.Time{}, false
	}
	return wake, blocked
}

func (s *scheduler) start(i int) {
	node := s.spec.Nodes[i]
	node.DependsOn = slices.Clone(node.DependsOn)
	n := &s.state.Nodes[i]
	s.slots[i] = slot{previous: n.Usage, attempts: s.slots[i].attempts + 1}
	s.active++
	n.Attempts++
	if n.StartedAt.IsZero() {
		n.StartedAt = time.Now().UTC()
	}
	a := Attempt{
		Intermediate: s.spec.Nodes[len(s.spec.Nodes)-1].Stage == Verify && node.Stage != Verify,
		Node:         node, Number: n.Attempts, Prompt: s.prompt(i),
		ThreadID: n.ThreadID, RetryOf: n.RunID,
	}
	if node.CodeFrom != "" {
		for _, j := range s.parents[i] {
			src := s.state.Nodes[j]
			if src.ID == node.CodeFrom {
				if src.omitted() && node.Stage == Verify {
					src = s.state.Nodes[i-4]
					n.UsedCodeFrom = src.ID
				}
				a.SourceThread, a.SourceRun, a.InputVersion = src.ThreadID, src.RunID, n.InputVersion
			}
		}
	}
	// Retain the latest known run until the host allocates its successor.
	n.Status, n.Reason = task.Running, ""
	go s.runAttempt(i, a)
}

func (s *scheduler) runAttempt(i int, a Attempt) {
	var ctx context.Context
	var cancel context.CancelFunc
	if a.Node.TimeoutSeconds > 0 {
		ctx, cancel = context.WithTimeout(s.ctx, time.Duration(a.Node.TimeoutSeconds)*time.Second)
	} else {
		ctx, cancel = context.WithCancel(s.ctx)
	}
	defer cancel()
	result := s.execute(ctx, a, func(p Progress) {
		ack := make(chan struct{})
		select {
		case s.events <- update{index: i, number: a.Number, result: Result{Progress: p}, ack: ack}:
			// A report reaching a budget cancels work before the executor resumes.
			<-ack
		case <-ctx.Done():
		}
	})
	if ctx.Err() == context.DeadlineExceeded && s.ctx.Err() == nil {
		result.Status, result.Reason = task.Failed, "timeout"
	}
	s.events <- update{index: i, number: a.Number, result: result}
}

func (s *scheduler) apply(u update) {
	n := &s.state.Nodes[u.index]
	if n.Attempts != u.number || (n.Status != task.Running && n.Status != task.Waiting) {
		return // A late progress callback from a prior attempt.
	}
	r := u.result
	n.InputVersion = cmp.Or(r.InputVersion, n.InputVersion)
	n.ThreadID = cmp.Or(r.ThreadID, n.ThreadID)
	n.RunID = cmp.Or(r.RunID, n.RunID)
	s.account(u.index, r.Usage)
	if u.ack == nil {
		s.active--
		s.complete(u.index, r)
	} else if r.Status == task.Waiting || r.Status == task.Running {
		n.Status = r.Status
	}
	if s.ctx.Err() != nil {
		s.halt("cancelled")
	} else if reason := s.state.budgetReason(); reason != "" {
		s.halt(reason)
	}
}

func (s *scheduler) complete(i int, r Result) {
	n := &s.state.Nodes[i]
	// The dispatch model remains unchanged for resume. Usage may report a
	// resolved CLI default, or different actual models across retries.
	if r.UsedModel != "" && validLabel(r.UsedModel, 512) {
		if n.UsedModel != "" && n.UsedModel != r.UsedModel {
			n.UsedModel = "mixed"
		} else {
			n.UsedModel = r.UsedModel
		}
	}
	if s.ctx.Err() == nil && r.Status == task.Succeeded && (n.Stage == Review || n.Stage == Recheck) {
		n.Verdict, r.Reply = verdict(r.Reply)
		if n.Verdict == "" || n.Stage == Recheck && n.Verdict != Pass {
			r.Status, r.Reason, r.NoRetry = task.Failed, "review_failed", true
		}
	}
	switch {
	case s.ctx.Err() != nil:
		n.Status, n.Reason = task.Cancelled, cmp.Or(s.state.Reason, "cancelled")
	case r.Status == task.Succeeded:
		n.Status = task.Succeeded
		s.slots[i].reply = boundedReply(r.Reply)
	case r.Status == task.Cancelled:
		n.Status, n.Reason = task.Cancelled, "cancelled"
	default:
		n.Status, n.Reason = task.Failed, "failed"
		// Drop raw provider diagnostics, including on paired-device views.
		switch r.Reason {
		case "review_failed", "check_failed", "timeout", "agent_failed", "session_changed", "prepare_failed", "dispatch_failed", "interrupted":
			n.Reason = r.Reason
		}
		if attempts := s.slots[i].attempts; !r.NoRetry && attempts <= n.Retries {
			n.Status = task.Queued
			s.slots[i].retryAt = time.Now().Add((100 * time.Millisecond) << (attempts - 1))
		}
	}
	if n.Status != task.Queued {
		n.FinishedAt = time.Now().UTC()
	}
}

// Keep successes when only the final result reaches the requested budget.
// Stopping a graph never overwrites a previous stop reason.
func (s *scheduler) halt(reason string) {
	if s.state.Reason != "" {
		return
	}
	pending := s.active > 0
	for i := range s.state.Nodes {
		n := &s.state.Nodes[i]
		if n.Status == task.Queued {
			pending = true
			n.Status, n.Reason = task.Cancelled, reason
			if !n.StartedAt.IsZero() {
				n.FinishedAt = time.Now().UTC()
			}
		}
	}
	if pending {
		s.state.Reason = reason
		s.cancel()
	}
}

func (s *scheduler) finish() {
	s.state.FinishedAt = time.Now().UTC()
	s.state.ResumeAvailable = s.state.canDispatch()
	if s.state.Reason != "" {
		s.state.Status = task.Cancelled
		return
	}
	s.state.Status = task.Succeeded
	for _, n := range s.state.Nodes {
		switch n.Status {
		case task.Failed:
			s.state.Status, s.state.Reason = n.Status, n.Reason
			return
		case task.Cancelled:
			s.state.Status, s.state.Reason = n.Status, n.Reason
		}
	}
}

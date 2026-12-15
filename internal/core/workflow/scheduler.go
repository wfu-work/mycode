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
		Title: spec.Title, RepoID: spec.RepoID, Status: task.Queued,
		Parallelism: cmp.Or(spec.Parallelism, DefaultParallelism),
		TokenBudget: spec.TokenBudget, CostBudgetUSD: spec.CostBudgetUSD,
		Nodes: make([]NodeState, len(spec.Nodes)),
	}
	for i, n := range spec.Nodes {
		out.Nodes[i] = NodeState{
			ID: n.ID, Title: n.Title, Provider: n.Provider, Model: n.Model,
			DependsOn: slices.Clone(n.DependsOn), IncludeContext: n.IncludeContext,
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
	parents, err := dependencies(spec)
	if err != nil || execute == nil {
		return Snapshot{Status: task.Failed, Reason: "failed"}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := scheduler{
		ctx: ctx, cancel: cancel, spec: spec.Clone(), state: Initial(spec), parents: parents,
		execute: execute, events: make(chan update), slots: make([]slot, len(spec.Nodes)),
	}
	s.state.Status = task.Running
	s.state.StartedAt = time.Now().UTC()
	cancelled := ctx.Done()
	for {
		if ctx.Err() != nil {
			s.halt("cancelled")
			cancelled = nil // Drain running executors without spinning on a closed channel.
		}
		wake := s.schedule()
		if s.active == 0 && wake.IsZero() {
			break
		}
		if notify != nil {
			notify(s.state.Clone())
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
			if u.ack != nil {
				close(u.ack)
			}
		}
	}
	s.finish()
	if notify != nil {
		notify(s.state.Clone())
	}
	return s.state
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
func (s *scheduler) schedule() time.Time {
	var wake time.Time
	for changed := true; changed; {
		changed = false
		for i := range s.state.Nodes {
			n := &s.state.Nodes[i]
			if n.Status != task.Queued {
				continue
			}
			ready := true
			for _, j := range s.parents[i] {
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
			if !ready || s.active >= s.state.Parallelism || s.ctx.Err() != nil {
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
		return time.Time{}
	}
	return wake
}

func (s *scheduler) start(i int) {
	node := s.spec.Nodes[i]
	node.DependsOn = slices.Clone(node.DependsOn)
	n := &s.state.Nodes[i]
	s.slots[i] = slot{previous: n.Usage}
	s.active++
	n.Attempts++
	a := Attempt{
		Node: node, Number: n.Attempts, Prompt: s.prompt(i),
		ThreadID: n.ThreadID, RetryOf: n.RunID,
	}
	n.Status, n.Reason, n.RunID = task.Running, "", ""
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
	} else if s.state.TokenBudget > 0 && s.state.Usage.TotalTokens >= s.state.TokenBudget {
		s.halt("token_budget")
	} else if costLimitReached(s.state.Usage.CostUSD, s.state.CostBudgetUSD) {
		s.halt("cost_budget")
	}
}

func (s *scheduler) complete(i int, r Result) {
	n := &s.state.Nodes[i]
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
		if r.Reason == "timeout" {
			n.Reason = "timeout"
		}
		if !r.NoRetry && n.Attempts <= n.Retries {
			n.Status = task.Queued
			s.slots[i].retryAt = time.Now().Add((100 * time.Millisecond) << (n.Attempts - 1))
		}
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
		}
	}
	if pending {
		s.state.Reason = reason
		s.cancel()
	}
}

func (s *scheduler) finish() {
	s.state.FinishedAt = time.Now().UTC()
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

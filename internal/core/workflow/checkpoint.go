package workflow

import (
	"cmp"
	"errors"
	"maps"
	"math"
	"slices"
	"time"
	"unicode/utf8"

	"mycode/internal/contract/task"
)

// Checkpoint is private to the host. Only Snapshot may be returned to clients.
// Replies contains bounded final output for completed nodes so a downstream
// prompt can be reconstructed without reading an evolving conversation.
type Checkpoint struct {
	Snapshot     Snapshot          `json:"snapshot"`
	Replies      map[string]string `json:"replies,omitempty"`
	Continuation *Continuation     `json:"continuation,omitempty"`
}

// Continuation exists only after all live turns have drained. An explicit
// unpause must preserve the current automatic retry cycle, even after restart.
type Continuation struct {
	Retries map[string]Retry `json:"retries,omitempty"`
}

type Retry struct {
	Attempts int       `json:"attempts"`
	At       time.Time `json:"at"`
}

func (c Checkpoint) Clone() Checkpoint {
	c.Snapshot = c.Snapshot.Clone()
	c.Replies = maps.Clone(c.Replies)
	if c.Continuation != nil {
		c.Continuation = &Continuation{Retries: maps.Clone(c.Continuation.Retries)}
	}
	return c
}

// ValidateCheckpoint checks the saved state against the original graph before
// any thread can be reused or any predecessor reply shared.
func ValidateCheckpoint(spec Spec, cp Checkpoint) error {
	parents, err := dependencies(spec)
	if err != nil {
		return err
	}
	return validateState(spec, cp, parents)
}

func validateState(spec Spec, cp Checkpoint, parents [][]int) error {
	g := cp.Snapshot
	if g.Title != spec.Title || g.RepoID != spec.RepoID || g.Priority != spec.Priority ||
		g.Parallelism != cmp.Or(spec.Parallelism, DefaultParallelism) ||
		g.TokenBudget != spec.TokenBudget || g.CostBudgetUSD != spec.CostBudgetUSD ||
		len(g.Nodes) != len(spec.Nodes) {
		return errors.New("checkpoint does not match workflow")
	}
	switch g.Status {
	case task.Queued:
		if g.Reason != "" || !g.FinishedAt.IsZero() {
			return errors.New("invalid queued workflow")
		}
	case task.Running, task.Succeeded, task.Cancelled, task.Failed, task.Interrupted:
	default:
		return errors.New("invalid workflow status")
	}
	if g.Paused && (g.Status != task.Queued && g.Status != task.Running || !g.FinishedAt.IsZero() || g.ResumeAvailable) {
		return errors.New("invalid paused workflow")
	}
	if cp.Continuation != nil && (g.Status != task.Queued && (g.Status != task.Running || !g.Paused) || !g.canDispatch()) {
		return errors.New("invalid workflow continuation")
	}
	var total task.Usage
	replies, retries := 0, 0
	for i, n := range g.Nodes {
		def := spec.Nodes[i]
		if n.Stage != def.Stage || n.ID != def.ID || n.Title != def.Title || n.Provider != def.Provider || n.Model != def.Model ||
			!slices.Equal(n.DependsOn, def.DependsOn) || n.IncludeContext != def.IncludeContext || n.CodeFrom != def.CodeFrom ||
			n.TimeoutSeconds != def.TimeoutSeconds || n.Retries != def.Retries {
			return errors.New("checkpoint does not match node")
		}
		if !validReviewState(g.Nodes, i, cp.Replies[n.ID]) {
			return errors.New("invalid review checkpoint")
		}
		if cp.Continuation != nil {
			retry, ok := cp.Continuation.Retries[n.ID]
			if ok != (n.Status == task.Queued && n.Reason != "") {
				return errors.New("inconsistent pending retry")
			}
			if ok {
				if retry.Attempts < 1 || retry.Attempts > n.Retries || retry.Attempts > n.Attempts || retry.At.IsZero() {
					return errors.New("invalid pending retry")
				}
				retries++
			}
		}
		switch n.Status {
		case task.Queued:
			if g.Status != task.Running && g.Status != task.Queued {
				return errors.New("unexpected queued node")
			}
		case task.Running, task.Waiting:
			if g.Status != task.Running || cp.Continuation != nil {
				return errors.New("unexpected active node")
			}
		case task.Succeeded:
			if reply, ok := cp.Replies[n.ID]; ok {
				if len(reply) > maxContextBytes || !utf8.ValidString(reply) {
					return errors.New("invalid checkpoint reply")
				}
				replies++
			}
		case task.Cancelled, task.Failed, task.Interrupted, task.Skipped:
			if g.Status == task.Queued && cp.Continuation == nil && !n.omitted() {
				return errors.New("unexpected terminal node")
			}
		default:
			return errors.New("invalid node status")
		}
		if g.Status == task.Succeeded && n.Status != task.Succeeded && !n.omitted() {
			return errors.New("incomplete workflow")
		}
		if n.Attempts < 0 || (n.Attempts == 0 && (n.Status == task.Succeeded || n.Status == task.Running || n.Status == task.Waiting)) {
			return errors.New("invalid attempt count")
		}
		for _, j := range parents[i] {
			p := g.Nodes[j]
			if p.omitted() {
				continue
			}
			if p.Status != task.Succeeded {
				if n.Attempts > 0 {
					return errors.New("node ran before prerequisite")
				}
			} else if n.IncludeContext && n.Status != task.Succeeded && !n.omitted() {
				if _, ok := cp.Replies[p.ID]; !ok {
					return errors.New("missing predecessor reply")
				}
			}
		}
		u := n.Usage
		if u.InputTokens < 0 || u.OutputTokens < 0 || u.CachedTokens < 0 || u.ThinkingTokens < 0 ||
			u.TotalTokens < 0 || u.DurationMs < 0 || u.CostUSD < 0 || math.IsNaN(u.CostUSD) || math.IsInf(u.CostUSD, 0) {
			return errors.New("invalid checkpoint usage")
		}
		total = combined(total, u)
	}
	if replies != len(cp.Replies) || total != g.Usage || (cp.Continuation != nil && retries != len(cp.Continuation.Retries)) {
		return errors.New("inconsistent checkpoint")
	}
	return nil
}

func (g Snapshot) budgetReason() string {
	switch {
	case g.TokenBudget > 0 && g.Usage.TotalTokens >= g.TokenBudget:
		return "token_budget"
	case costLimitReached(g.Usage.CostUSD, g.CostBudgetUSD):
		return "cost_budget"
	}
	return ""
}

// Reserve enough attempt numbers for one full retry cycle. Manual recovery
// has its own retry cycle, while Attempts and Usage remain lifetime totals.
func (g Snapshot) canDispatch() bool {
	if g.budgetReason() != "" || g.Reason == "token_budget" || g.Reason == "cost_budget" {
		return false
	}
	pending := false
	for _, n := range g.Nodes {
		if n.Status != task.Succeeded && !n.omitted() {
			if n.Attempts > math.MaxInt-1-n.Retries {
				return false
			}
			pending = true
		}
	}
	return pending
}

// PrepareResume is explicit. Loading a checkpoint alone must never replay
// work. Keep the original sessions, last run IDs, charges and completed nodes.
func PrepareResume(spec Spec, prev Checkpoint) (Checkpoint, error) {
	if err := ValidateCheckpoint(spec, prev); err != nil {
		return Checkpoint{}, err
	}
	switch prev.Snapshot.Status {
	case task.Failed, task.Cancelled, task.Interrupted:
	default:
		return Checkpoint{}, errors.New("workflow is not resumable")
	}
	if !prev.Snapshot.canDispatch() {
		return Checkpoint{}, errors.New("workflow exhausted or complete")
	}
	next := prev.Clone()
	g := &next.Snapshot
	g.Status, g.Reason, g.FinishedAt, g.ResumeAvailable = task.Queued, "", time.Time{}, false
	for i := range g.Nodes {
		n := &g.Nodes[i]
		if n.Status != task.Succeeded && !n.omitted() {
			n.Verdict = ""
			n.Status, n.Reason, n.FinishedAt = task.Queued, "", time.Time{}
		}
	}
	return next, nil
}

// RecoverAttempt combines a host-verified final message with an interrupted
// private checkpoint. A single attempt has comparable cumulative counters.
// After retries only aggregate charges are known, so refuse to guess the
// delta for a budgeted workflow or promote an ambiguous success.
func (c *Checkpoint) RecoverAttempt(i int, status task.Status, reply string, finished time.Time, usage task.Usage) bool {
	g := &c.Snapshot
	if i < 0 || i >= len(g.Nodes) {
		return false
	}
	switch status {
	case task.Succeeded:
		if finished.IsZero() {
			return false
		}
	case task.Failed, task.Cancelled, task.Interrupted:
	default:
		return false
	}
	n := &g.Nodes[i]
	if n.Status != task.Interrupted || n.Attempts < 1 {
		return false
	}
	if n.Attempts > 1 {
		return status != task.Succeeded && g.TokenBudget == 0 && g.CostBudgetUSD == 0
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = sum(max(0, usage.InputTokens), max(0, usage.OutputTokens))
	}
	if (g.TokenBudget > 0 && usage.TotalTokens <= 0) ||
		(g.CostBudgetUSD > 0 && (usage.CostUSD <= 0 || math.IsNaN(usage.CostUSD) || math.IsInf(usage.CostUSD, 0))) {
		return false
	}
	keepMaximum(&n.Usage, usage)
	g.recount()
	if status == task.Succeeded {
		n.Status, n.Reason, n.FinishedAt = task.Succeeded, "", finished
		if c.Replies == nil {
			c.Replies = make(map[string]string)
		}
		c.Replies[n.ID] = boundedReply(reply)
	}
	return true
}

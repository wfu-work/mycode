package workflow

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"mycode/internal/contract/task"
)

func TestResumeFromDiskPreservesProgressAndContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		spec := Spec{Priority: MaxPriority, Nodes: []Node{node("source"), node("merge", "source"), node("after", "merge")}}
		spec.Nodes[1].IncludeContext = true
		spec.Nodes[1].Retries = 1
		start := time.Now().UTC()
		initial := Checkpoint{Snapshot: Initial(spec)}
		initial.Snapshot.ID, initial.Snapshot.StartedAt = "wf-example", start
		first := RunCheckpoint(t.Context(), spec, initial, func(ctx context.Context, a Attempt, progress func(Progress)) Result {
			switch a.Node.ID {
			case "source":
				return Result{Progress: Progress{Status: task.Succeeded, Usage: task.Usage{TotalTokens: 5}}, Reply: "private reply"}
			case "merge":
				return Result{Progress: Progress{Status: task.Failed, ThreadID: "thread", RunID: "run", Usage: task.Usage{TotalTokens: 6}}, NoRetry: true}
			default:
				t.Error("executed blocked node")
				return Result{}
			}
		}, nil)
		if first.Snapshot.Status != task.Failed || !first.Snapshot.ResumeAvailable || first.Snapshot.Nodes[2].Status != task.Skipped ||
			first.Snapshot.Priority != MaxPriority || first.Snapshot.Usage.TotalTokens != 11 {
			t.Fatal(first)
		}
		public, err := json.Marshal(first.Snapshot)
		if err != nil || strings.Contains(string(public), "private") {
			t.Fatal("reply in public snapshot", err)
		}
		data, err := json.Marshal(first)
		if err != nil {
			t.Fatal(err)
		}
		var disk Checkpoint
		if err := json.Unmarshal(data, &disk); err != nil {
			t.Fatal(err)
		}
		next, err := PrepareResume(spec, disk)
		if err != nil {
			t.Fatal(err)
		}
		if next.Snapshot.Nodes[1].Status != task.Queued || next.Snapshot.Nodes[2].Status != task.Queued ||
			!next.Snapshot.Nodes[1].FinishedAt.IsZero() || next.Snapshot.ResumeAvailable {
			t.Fatal(next)
		}
		disk.Replies["source"] = "mutated"
		disk.Snapshot.Nodes[1].DependsOn[0] = "mutated"
		<-time.After(time.Second)
		got := RunCheckpoint(t.Context(), spec, next, func(ctx context.Context, a Attempt, progress func(Progress)) Result {
			switch a.Node.ID {
			case "merge":
				if a.ThreadID != "thread" || !strings.Contains(a.Prompt, "private reply") {
					t.Error("lost session or context", a)
				}
				if a.Number == 2 && a.RetryOf == "run" {
					return Result{Progress: Progress{Status: task.Failed, RunID: "run2", Usage: task.Usage{TotalTokens: 2}}}
				}
				if a.Number != 3 || a.RetryOf != "run2" {
					t.Error("unexpected attempt", a)
				}
				return Result{Progress: Progress{Status: task.Succeeded, RunID: "run3", Usage: task.Usage{TotalTokens: 3}}, Reply: "other reply"}
			case "after":
				if a.Number != 1 || a.Prompt != a.Node.Prompt {
					t.Error("unexpected automatic context", a.Prompt)
				}
				return success("done")
			default:
				t.Error("repeated completed work")
				return Result{}
			}
		}, func(c Checkpoint) {
			if err := ValidateCheckpoint(spec, c); err != nil {
				t.Error(err)
			}
			c.Replies["source"] = "changed"
			c.Snapshot.Nodes[1].DependsOn[0] = "changed"
		})
		g := got.Snapshot
		if g.Status != task.Succeeded || g.ResumeAvailable || g.ID != "wf-example" || !g.StartedAt.Equal(start) ||
			g.Nodes[0].Attempts != 1 || !g.Nodes[0].FinishedAt.Equal(start) || g.Nodes[1].Attempts != 3 ||
			g.Nodes[1].RunID != "run3" || g.Usage.TotalTokens != 16 || got.Replies["source"] != "private reply" {
			t.Fatal(g)
		}
		if d := g.Nodes[1].FinishedAt.Sub(g.Nodes[1].StartedAt); d != time.Second+100*time.Millisecond {
			t.Error("incorrect elapsed time across recovery and retry", d)
		}
		if _, err := PrepareResume(spec, got); err == nil {
			t.Error("successful workflow can be replayed")
		}
	})
}

func TestCheckpointBarrierBeforeSubmissionAndDownstream(t *testing.T) {
	for _, boundary := range []string{"reserve", "complete"} {
		t.Run(boundary, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			spec := Spec{Nodes: []Node{node("source"), node("after", "source")}}
			initial := Checkpoint{Snapshot: Initial(spec)}
			result := RunCheckpoint(ctx, spec, initial, func(ctx context.Context, a Attempt, progress func(Progress)) Result {
				if a.Node.ID != "source" {
					t.Error("downstream node started before checkpoint")
				}
				progress(Progress{ThreadID: "reserved"})
				if boundary == "reserve" && ctx.Err() == nil {
					t.Error("submission proceeded before checkpoint")
				}
				return success("result")
			}, func(cp Checkpoint) {
				n := cp.Snapshot.Nodes[0]
				if n.ThreadID != "" && (boundary == "reserve" || n.Status == task.Succeeded) {
					cancel()
				}
			})
			if g := result.Snapshot; g.Status != task.Cancelled || !g.ResumeAvailable || g.Nodes[1].Attempts != 0 {
				t.Fatal(g)
			}
			if _, err := PrepareResume(spec, result); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestResumeCannotResetBudget(t *testing.T) {
	for _, budget := range []string{"token_budget", "cost_budget"} {
		t.Run(budget, func(t *testing.T) {
			spec := Spec{Nodes: []Node{node("task"), node("dependent", "task")}}
			if budget == "token_budget" {
				spec.TokenBudget = 10
			} else {
				spec.CostBudgetUSD = .4
			}
			exec := func(ctx context.Context, a Attempt, progress func(Progress)) Result {
				if a.Node.ID != "task" {
					t.Error("exceeded budget")
				}
				return Result{Progress: Progress{Status: task.Failed, Usage: task.Usage{TotalTokens: 5, CostUSD: .2}}}
			}
			first := RunCheckpoint(t.Context(), spec, Checkpoint{Snapshot: Initial(spec)}, exec, nil)
			next, err := PrepareResume(spec, first)
			if err != nil {
				t.Fatal(err)
			}
			done := RunCheckpoint(t.Context(), spec, next, exec, nil)
			if g := done.Snapshot; g.Status != task.Cancelled || g.Reason != budget || g.ResumeAvailable ||
				g.Usage.TotalTokens != 10 || g.Usage.CostUSD != .4 {
				t.Fatal(g)
			}
			done.Snapshot.Reason = "interrupted"
			done.Snapshot.Status = task.Interrupted
			if _, err := PrepareResume(spec, done); err == nil {
				t.Fatal("exhausted budget reused")
			}
		})
	}
}

func TestResumePreservesHighestReportedTokenCount(t *testing.T) {
	spec := Spec{TokenBudget: 16, Nodes: []Node{node("task")}}
	first := RunCheckpoint(t.Context(), spec, Checkpoint{Snapshot: Initial(spec)}, func(_ context.Context, _ Attempt, p func(Progress)) Result {
		p(Progress{Usage: task.Usage{InputTokens: 10, OutputTokens: 5}})
		return Result{Progress: Progress{Status: task.Failed, Usage: task.Usage{TotalTokens: 3}}}
	}, nil)
	queued, err := PrepareResume(spec, first)
	if err != nil || queued.Snapshot.Usage.TotalTokens != 15 {
		t.Fatalf("lost previously reported tokens: %+v, %v", queued.Snapshot.Usage, err)
	}
}

func TestRejectUnsafeCheckpoint(t *testing.T) {
	spec := Spec{Priority: MinPriority, Nodes: []Node{node("left"), node("right", "left")}}
	spec.Nodes[1].IncludeContext = true
	cp := Checkpoint{Snapshot: Initial(spec), Replies: map[string]string{"left": ""}}
	cp.Snapshot.Status = task.Interrupted
	cp.Snapshot.Nodes[0].Status, cp.Snapshot.Nodes[0].Attempts = task.Succeeded, 1
	cp.Snapshot.Nodes[1].Status, cp.Snapshot.Nodes[1].Attempts = task.Interrupted, 1
	if _, err := PrepareResume(spec, cp); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(*Checkpoint)
	}{
		{"live", func(c *Checkpoint) { c.Snapshot.Status = task.Running }},
		{"active node", func(c *Checkpoint) { c.Snapshot.Nodes[1].Status = task.Waiting }},
		{"changed provider", func(c *Checkpoint) { c.Snapshot.Nodes[1].Provider = "other" }},
		{"changed priority", func(c *Checkpoint) { c.Snapshot.Priority++ }},
		{"changed context", func(c *Checkpoint) { c.Snapshot.Nodes[1].IncludeContext = false }},
		{"missing context", func(c *Checkpoint) { delete(c.Replies, "left") }},
		{"untrusted reply", func(c *Checkpoint) { c.Replies["right"] = "wrong" }},
		{"unbounded reply", func(c *Checkpoint) { c.Replies["left"] = strings.Repeat("a", maxContextBytes+1) }},
		{"inconsistent usage", func(c *Checkpoint) { c.Snapshot.Nodes[0].Usage.TotalTokens = 1 }},
		{"negative usage", func(c *Checkpoint) { c.Snapshot.Nodes[0].Usage.CostUSD = -1 }},
		{"attempt overflow", func(c *Checkpoint) { c.Snapshot.Nodes[1].Attempts = math.MaxInt }},
		{"invalid dependency", func(c *Checkpoint) { c.Snapshot.Nodes[0].Status = task.Failed; c.Replies = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid := cp.Clone()
			tc.edit(&invalid)
			if _, err := PrepareResume(spec, invalid); err == nil {
				t.Error("invalid checkpoint accepted")
			}
			invalid.Snapshot.Status = task.Queued
			result := RunCheckpoint(t.Context(), spec, invalid, func(context.Context, Attempt, func(Progress)) Result {
				t.Error("unsafe dispatch")
				return success("no")
			}, nil)
			if result.Snapshot.Status != task.Failed {
				t.Error("invalid dispatch reported success")
			}
		})
	}
}

func TestBoundedReplyPersistsAsUTF8(t *testing.T) {
	reply := boundedReply(strings.Repeat("\xff字", maxContextBytes))
	if len(reply) > maxContextBytes || !utf8.ValidString(reply) {
		t.Fatal("checkpoint reply cannot be round-tripped")
	}
}

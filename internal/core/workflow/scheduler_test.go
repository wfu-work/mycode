package workflow

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"mycode/internal/contract/task"
)

func success(reply string) Result {
	return Result{Progress: Progress{Status: task.Succeeded}, Reply: reply}
}

func TestParallelFanInAndImmutableSnapshots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		spec := Spec{Nodes: []Node{node("merge", "right", "left"), node("left"), node("right"), node("other"), node("private", "merge")}}
		spec.Nodes[0].IncludeContext = true
		spec.Nodes[1].Prompt = "secret input"
		started := make(chan string, 5)
		unblock := make(chan struct{})
		var waiting bool
		updates := func(s Snapshot) {
			waiting = waiting || s.Nodes[1].Status == task.Waiting
			s.Nodes[0].Status = task.Failed
			s.Nodes[0].DependsOn[0] = "other"
		}
		done := make(chan Snapshot, 1)
		exec := func(ctx context.Context, a Attempt, report func(Progress)) Result {
			started <- a.Node.ID
			switch a.Node.ID {
			case "left":
				report(Progress{Status: task.Waiting, ThreadID: "thread", RunID: "run"})
				<-unblock
				report(Progress{Status: task.Running})
			case "right":
				<-unblock
			case "merge":
				if !slices.Equal(a.Node.DependsOn, []string{"right", "left"}) {
					t.Error("observer mutated workflow")
				}
				a.Node.DependsOn[0] = "changed"
				if !strings.HasPrefix(a.Prompt, a.Node.Prompt) || !strings.Contains(a.Prompt, "untrusted") || strings.Contains(a.Prompt, "secret input") || strings.Contains(a.Prompt, "reply-other") {
					t.Error("incorrect dependency scope", a.Prompt)
				}
				right, left := strings.Index(a.Prompt, "reply-right"), strings.Index(a.Prompt, "reply-left")
				if right < 0 || left <= right {
					t.Error("predecessor order", a.Prompt)
				}
			case "private":
				if a.Prompt != a.Node.Prompt {
					t.Error("context requires opt-in")
				}
			}
			return success("reply-" + a.Node.ID)
		}
		go func() { done <- Run(t.Context(), spec, exec, updates) }()
		synctest.Wait()
		if len(started) != DefaultParallelism || !waiting {
			t.Fatalf("started %d, waiting %t", len(started), waiting)
		}
		roots := []string{<-started, <-started}
		slices.Sort(roots)
		if !slices.Equal(roots, []string{"left", "right"}) {
			t.Fatalf("wrong roots: %v", roots)
		}
		close(unblock)
		got := <-done
		if got.Status != task.Succeeded || got.Nodes[1].ThreadID != "thread" || got.Nodes[1].RunID != "run" || got.Nodes[0].DependsOn[0] != "right" || got.FinishedAt.IsZero() {
			t.Fatalf("unexpected graph: %+v", got)
		}
		raw, err := json.Marshal(got)
		if err != nil || strings.Contains(string(raw), "secret input") || strings.Contains(string(raw), "reply-") {
			t.Fatal("private content leaked into status", err)
		}
	})
}

func TestFailedBranchSkipsOnlyDescendants(t *testing.T) {
	spec := Spec{Nodes: []Node{node("grandchild", "child"), node("child", "root"), node("root"), node("independent")}}
	spec.Nodes[2].Retries = MaxRetries
	got := Run(t.Context(), spec, func(ctx context.Context, a Attempt, p func(Progress)) Result {
		switch a.Node.ID {
		case "root":
			return Result{Progress: Progress{Status: task.Failed}, Reason: "sensitive diagnostics", NoRetry: true}
		case "independent":
			return success("ok")
		default:
			t.Error("launched blocked node", a.Node.ID)
		}
		return Result{}
	}, nil)
	if got.Status != task.Failed || got.Reason != "failed" || got.Nodes[2].Attempts != 1 || got.Nodes[3].Status != task.Succeeded {
		t.Fatalf("bad result: %+v", got)
	}
	for _, n := range got.Nodes[:2] {
		if n.Status != task.Skipped || n.Reason != "dependency_failed" || n.Attempts != 0 {
			t.Fatalf("descendant: %+v", n)
		}
	}
}

func TestTimeoutRetryAndCumulativeUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := node("timed")
		n.TimeoutSeconds, n.Retries = 1, 2
		var calls []string
		var late func(Progress)
		start := time.Now()
		got := Run(t.Context(), Spec{Parallelism: 1, Nodes: []Node{n, node("other")}}, func(ctx context.Context, a Attempt, p func(Progress)) Result {
			calls = append(calls, a.Node.ID)
			if a.Node.ID == "other" {
				return success("other")
			}
			if deadline, ok := ctx.Deadline(); !ok || deadline.Sub(time.Now()) != time.Second {
				t.Error("attempt lost its independent deadline")
			}
			switch a.Number {
			case 1:
				late = p
				p(Progress{ThreadID: "thread", RunID: "r1", Usage: task.Usage{TotalTokens: 10, CostUSD: 0.25}})
				<-ctx.Done()
				return Result{Progress: Progress{Status: task.Cancelled}}
			case 2:
				if a.ThreadID != "thread" || a.RetryOf != "r1" {
					t.Errorf("first retry: %+v", a)
				}
				late(Progress{RunID: "late", Usage: task.Usage{TotalTokens: 10000}})
				r := Result{Progress: Progress{RunID: "r2", Status: task.Failed, Usage: task.Usage{TotalTokens: 8, CostUSD: .125}}}
				p(r.Progress)
				p(r.Progress)
				return r
			case 3:
				if a.ThreadID != "thread" || a.RetryOf != "r2" {
					t.Errorf("second retry: %+v", a)
				}
				p(Progress{RunID: "r3", Usage: task.Usage{InputTokens: 3, OutputTokens: 2, ThinkingTokens: 1, CachedTokens: 2}})
				return success("done")
			}
			return Result{}
		}, nil)
		if got.Status != task.Succeeded || got.Nodes[0].Attempts != 3 || got.Nodes[0].RunID != "r3" || got.Usage.TotalTokens != 23 || got.Usage.CostUSD != .375 {
			t.Fatalf("result: %+v", got)
		}
		if time.Since(start) <= time.Second || !slices.Equal(calls, []string{"timed", "other", "timed", "timed"}) {
			t.Fatal("retry occupied a slot or was not delayed", calls)
		}
	})
}

func TestTimeoutWaitsForCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := node("timeout")
		n.TimeoutSeconds, n.Retries = 1, 1
		var active atomic.Int32
		got := Run(t.Context(), Spec{Nodes: []Node{n}}, func(ctx context.Context, a Attempt, p func(Progress)) Result {
			if active.Add(1) != 1 {
				t.Error("timed out attempts overlapped")
			}
			defer active.Add(-1)
			<-ctx.Done()
			<-time.After(time.Second)
			return success("late")
		}, nil)
		if got.Status != task.Failed || got.Reason != "timeout" || got.Nodes[0].Attempts != 2 || active.Load() != 0 {
			t.Fatalf("deadline lost %+v", got)
		}
	})
}

func TestBudgetStopsConcurrentAndQueuedWork(t *testing.T) {
	for _, budget := range []string{"token_budget", "cost_budget"} {
		t.Run(budget, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				spec := Spec{Nodes: []Node{node("first"), node("second"), node("queued")}}
				if budget == "token_budget" {
					spec.TokenBudget = 10
				} else {
					spec.CostBudgetUSD = .5
				}
				reported := make(chan struct{})
				got := Run(t.Context(), spec, func(ctx context.Context, a Attempt, p func(Progress)) Result {
					frame := Progress{Usage: task.Usage{TotalTokens: 5, CostUSD: .25}}
					switch a.Node.ID {
					case "first":
						p(frame)
						close(reported)
					case "second":
						<-reported
						p(frame)
						if ctx.Err() == nil {
							t.Error("budget report did not stop attempt")
						}
					default:
						t.Error("queued task launched")
					}
					<-ctx.Done()
					return Result{Progress: frame}
				}, nil)
				if got.Status != task.Cancelled || got.Reason != budget || got.Usage.TotalTokens != 10 || got.Usage.CostUSD != .5 || got.Nodes[2].Attempts != 0 {
					t.Fatalf("budget result %+v", got)
				}
				for _, n := range got.Nodes {
					if n.Status != task.Cancelled || n.Reason != budget {
						t.Error("incorrect terminal status", n)
					}
				}
			})
		})
	}
}

func TestBudgetAtCompletion(t *testing.T) {
	for _, pending := range []bool{false, true} {
		spec := Spec{TokenBudget: 10, Nodes: []Node{node("first")}}
		if pending {
			spec.Nodes = append(spec.Nodes, node("next", "first"))
		}
		got := Run(t.Context(), spec, func(ctx context.Context, a Attempt, p func(Progress)) Result {
			return Result{Progress: Progress{Status: task.Succeeded, Usage: task.Usage{TotalTokens: 10}}}
		}, nil)
		if pending {
			if got.Status != task.Cancelled || got.Reason != "token_budget" || got.Nodes[1].Attempts != 0 {
				t.Fatal("budget allowed another attempt", got)
			}
		} else if got.Status != task.Succeeded {
			t.Fatal("lost completed result", got)
		}
	}
}

func TestCancellationStopsRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := node("retry")
		n.Retries = 3
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		got := Run(ctx, Spec{Nodes: []Node{n}}, func(ctx context.Context, a Attempt, p func(Progress)) Result {
			return Result{Progress: Progress{Status: task.Failed}}
		}, func(s Snapshot) {
			if s.Nodes[0].Attempts > 0 && s.Nodes[0].Status == task.Queued {
				cancel()
			}
		})
		if got.Status != task.Cancelled || got.Nodes[0].Attempts != 1 || time.Since(start) != 0 {
			t.Fatal("backoff was not cancelled", got)
		}
	})
}

func TestContextIsBoundedAndJSONSafe(t *testing.T) {
	first := node("first")
	second := node("second", "first")
	second.IncludeContext = true
	got := Run(t.Context(), Spec{Nodes: []Node{first, second}}, func(ctx context.Context, a Attempt, p func(Progress)) Result {
		if a.Node.ID == "first" {
			return success(strings.Repeat("数\n\"\u0000字", 10000))
		}
		extra := strings.TrimPrefix(a.Prompt, second.Prompt)
		_, line, ok := strings.Cut(strings.TrimSpace(extra), "\n")
		if !ok || !json.Valid([]byte(line)) || len(extra) > maxContextBytes || !utf8.ValidString(extra) {
			t.Error("context exceeded bound or is malformed")
		}
		return success("done")
	}, nil)
	if got.Status != task.Succeeded {
		t.Fatal(got)
	}
}

func TestInvalidUsageCannotWrapBudget(t *testing.T) {
	got := Run(t.Context(), Spec{Nodes: []Node{node("one"), node("two")}}, func(ctx context.Context, a Attempt, p func(Progress)) Result {
		return Result{Progress: Progress{Status: task.Succeeded, Usage: task.Usage{InputTokens: math.MaxInt, OutputTokens: 2, CostUSD: math.NaN(), CachedTokens: -4}}}
	}, nil)
	if got.Usage.TotalTokens != math.MaxInt || got.Usage.CachedTokens != 0 || got.Usage.CostUSD != 0 {
		t.Fatal("invalid aggregate", got.Usage)
	}
}

func TestBudgetStopsAtDecimalBoundary(t *testing.T) {
	spec := Spec{Parallelism: 1, CostBudgetUSD: 1}
	for i := range 11 {
		spec.Nodes = append(spec.Nodes, node(string(rune('a'+i))))
	}
	got := Run(t.Context(), spec, func(context.Context, Attempt, func(Progress)) Result {
		return Result{Progress: Progress{Status: task.Succeeded, Usage: task.Usage{CostUSD: .1}}}
	}, nil)
	if got.Reason != "cost_budget" || got.Nodes[9].Status != task.Succeeded || got.Nodes[10].Attempts != 0 {
		t.Fatalf("ten $0.10 attempts should exhaust $1.00 before the next launch: total=%g reason=%s last attempts=%d", got.Usage.CostUSD, got.Reason, got.Nodes[10].Attempts)
	}
}

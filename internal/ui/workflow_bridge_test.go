package mycodeui

import (
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/task"
	"mycode/internal/core"
	"mycode/internal/core/workflow"
)

func awaitWorkflowState(t *testing.T, w core.Workspace, id string, match func(workflow.Snapshot) bool) workflow.Snapshot {
	t.Helper()
	s := w.(core.WorkflowBackend).Workflows()
	cursor := w.Bus().Watch(nil)
	defer cursor.Close()
	deadline := time.After(5 * time.Second)
	for {
		g, err := s.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if match(g) {
			return g
		}
		select {
		case <-cursor.Ready():
			cursor.Read()
		case <-deadline:
			t.Fatalf("workflow stalled: %+v", g)
		}
	}
}

func workflowFinished(g workflow.Snapshot) bool { return !g.FinishedAt.IsZero() }

func receiveWorkflowTask(t *testing.T, r scriptedTaskRunner) *scriptedTurn {
	t.Helper()
	select {
	case turn := <-r:
		t.Cleanup(turn.close)
		return turn
	case <-time.After(5 * time.Second):
		t.Fatal("runner did not start")
		return nil
	}
}

func TestWorkflowBothHosts(t *testing.T) {
	for _, host := range []string{"desktop", "headless"} {
		t.Run(host+"/parallel_join", func(t *testing.T) {
			r := make(scriptedTaskRunner, 5)
			w := taskTestWorkspace(t, host, r)
			s := w.(core.WorkflowBackend).Workflows()
			spec := workflow.Spec{Title: "review", Parallelism: 2, Nodes: []workflow.Node{
				{ID: "a", Provider: taskTestProvider, Prompt: "first", Retries: 1},
				{ID: "b", Provider: taskTestProvider, Prompt: "second"},
				{ID: "c", Provider: taskTestProvider, Prompt: "combine", IncludeContext: true, DependsOn: []string{"a", "b"}},
			}}
			g, err := s.Start(t.Context(), spec)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Start(t.Context(), spec); !errors.Is(err, core.ErrWorkflowBusy) {
				t.Fatalf("second graph: %v", err)
			}
			// Both must start before either one is allowed to finish.
			a, b := receiveWorkflowTask(t, r), receiveWorkflowTask(t, r)
			if a.prompt == "second" {
				a, b = b, a
			}
			if a.prompt != "first" || b.prompt != "second" {
				t.Fatal("unexpected roots")
			}
			b.emit(agent.Event{Kind: agent.EventApproval, ApprovalID: "approval", ApprovalHeadline: "Check"})
			awaitWorkflowState(t, w, g.ID, func(g workflow.Snapshot) bool { return g.Nodes[1].Status == task.Waiting })
			if _, err = w.ResolveApproval("approval", "approved"); err != nil {
				t.Fatal(err)
			}
			awaitWorkflowState(t, w, g.ID, func(g workflow.Snapshot) bool { return g.Nodes[1].Status == task.Running })
			a.emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{TotalTokens: 10}})
			a.emit(agent.Event{Kind: agent.EventError, Err: "private diagnostic"})
			a.emit(agent.Event{Kind: agent.EventDone})
			a.close()
			retry := r.next(t, "first")
			retry.emit(agent.Event{Kind: agent.EventText, Text: "source A"})
			retry.emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{TotalTokens: 7}})
			retry.emit(agent.Event{Kind: agent.EventDone})
			retry.close()
			awaitWorkflowState(t, w, g.ID, func(g workflow.Snapshot) bool { return g.Nodes[0].Status == task.Succeeded })
			if len(r) > 0 {
				t.Fatal("join ran before second root")
			}
			b.emit(agent.Event{Kind: agent.EventText, Text: "source B"})
			b.emit(agent.Event{Kind: agent.EventDone})
			b.close()
			c := receiveWorkflowTask(t, r)
			if !strings.Contains(c.prompt, "source A") || !strings.Contains(c.prompt, "source B") || strings.Contains(c.prompt, "private diagnostic") {
				t.Fatalf("handoff: %q", c.prompt)
			}
			c.emit(agent.Event{Kind: agent.EventDone})
			c.close()
			end := awaitWorkflowState(t, w, g.ID, workflowFinished)
			if end.Status != task.Succeeded || end.Nodes[0].Attempts != 2 || end.Usage.TotalTokens != 17 || end.Nodes[0].ThreadID == end.Nodes[1].ThreadID {
				t.Fatalf("unexpected graph: %+v", end)
			}
			view, err := w.ExecutionTask(t.Context(), end.Nodes[0].ThreadID)
			if err != nil || len(view.Runs) != 2 || view.Runs[1].RetryOf != view.Runs[0].ID || view.Runs[1].ID != end.Nodes[0].RunID {
				t.Fatalf("unlinked retry: %+v, %v", view, err)
			}
		})
		for _, budget := range []string{"token_budget", "cost_budget", "cancelled"} {
			t.Run(host+"/"+budget, func(t *testing.T) {
				r := make(scriptedTaskRunner, 5)
				w := taskTestWorkspace(t, host, r)
				s := w.(core.WorkflowBackend).Workflows()
				spec := workflow.Spec{Parallelism: 1, Nodes: []workflow.Node{
					{ID: "a", Provider: taskTestProvider, Prompt: "first", Retries: 1},
					{ID: "b", Provider: taskTestProvider, Prompt: "never", DependsOn: []string{"a"}},
				}}
				if budget == "cost_budget" {
					spec.CostBudgetUSD = 0.12
				}
				if budget == "token_budget" {
					spec.TokenBudget = 12
				}
				g, err := s.Start(t.Context(), spec)
				if err != nil {
					t.Fatal(err)
				}
				first := r.next(t, "first")
				if budget == "cancelled" {
					if err := s.Cancel(g.ID); err != nil {
						t.Fatal(err)
					}
				} else {
					first.emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{TotalTokens: 12, CostUSD: 0.12}})
				}
				end := awaitWorkflowState(t, w, g.ID, workflowFinished)
				if end.Status != task.Cancelled || end.Reason != budget || end.Nodes[1].Attempts != 0 || len(r) > 0 {
					t.Fatalf("unexpected terminal result: %+v", end)
				}
				view, err := w.ExecutionTask(t.Context(), end.Nodes[0].ThreadID)
				if err != nil || len(view.Runs) != 1 || view.Runs[0].Status != task.Cancelled {
					t.Fatalf("orphan task: %+v %v", view, err)
				}
				first.emit(agent.Event{Kind: agent.EventText, Text: "stale"})
			})
		}
	}
}

func TestWorkflowManualRecoveryOnly(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	runner := make(scriptedTaskRunner, 1)
	a.SetRunner(runner)
	th := &Thread{ID: "t", Provider: ProviderCodex, Status: StatusReady}
	msg := &Message{ID: "m", workflow: &core.WorkflowTurn{}}
	th.Messages = []*Message{msg}
	a.Threads = []*Thread{th}
	a.checkpointTurnStart(th, msg, "manual restart", nil, nil, time.Now())
	if msg.recovery == nil || !msg.recovery.ManualOnly {
		t.Fatal("missing workflow recovery guard")
	}
	msg.workflow = nil
	msg.recovery.Pending = false
	a.RestartRecoveryMode = config.RestartRecoveryAuto
	a.applyRecoveryPolicy(th, msg)
	if len(runner) > 0 || th.RunHandle != nil || msg.recovery == nil {
		t.Fatal("standalone auto-resume bypassed workflow constraints")
	}
}

func TestWorkflowTimeoutAndLostApproval(t *testing.T) {
	for _, host := range []string{"headless", "desktop"} {
		t.Run(host, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := make(scriptedTaskRunner, 4)
				w := taskTestWorkspace(t, host, r)
				s := w.(core.WorkflowBackend).Workflows()
				g, err := s.Start(t.Context(), workflow.Spec{Nodes: []workflow.Node{
					{ID: "timeout", Provider: taskTestProvider, Prompt: "slow", TimeoutSeconds: 1, Retries: 1},
					{ID: "skip", Provider: taskTestProvider, Prompt: "never", DependsOn: []string{"timeout"}},
				}})
				if err != nil {
					t.Fatal(err)
				}
				first := r.next(t, "slow")
				second := r.next(t, "slow")
				first.emit(agent.Event{Kind: agent.EventDone})
				second.emit(agent.Event{Kind: agent.EventApproval, ApprovalID: "waiting", ApprovalHeadline: "pending"})
				second.emit(agent.Event{Kind: agent.EventDone})
				second.close()
				end := awaitWorkflowState(t, w, g.ID, workflowFinished)
				if end.Status != task.Failed || end.Nodes[0].Attempts != 2 || end.Nodes[1].Status != task.Skipped || len(r) > 0 {
					t.Fatalf("gate bypassed: %+v", end)
				}
				view, err := w.ExecutionTask(t.Context(), end.Nodes[0].ThreadID)
				if err != nil || len(view.Runs) != 2 || view.Runs[0].Status != task.Cancelled || view.Runs[1].Status != task.Interrupted || view.Runs[1].RetryOf != view.Runs[0].ID {
					t.Fatalf("lost attempt: %+v %v", view, err)
				}
			})
		})
	}
}

func TestWorkflowExplicitResumeBothHosts(t *testing.T) {
	for _, host := range []string{"desktop", "headless"} {
		t.Run(host, func(t *testing.T) {
			r := make(scriptedTaskRunner, 3)
			w := taskTestWorkspace(t, host, r)
			s := w.(core.WorkflowBackend).Workflows()
			g, err := s.Start(t.Context(), workflow.Spec{Nodes: []workflow.Node{{ID: "check", Provider: taskTestProvider, Prompt: "inspection"}}})
			if err != nil {
				t.Fatal(err)
			}
			initial := r.next(t, "inspection")
			initial.emit(agent.Event{Kind: agent.EventError, Err: "diagnostic"})
			initial.emit(agent.Event{Kind: agent.EventDone})
			initial.close()
			failed := awaitWorkflowState(t, w, g.ID, workflowFinished)
			if !failed.ResumeAvailable {
				t.Fatalf("no recovery %+v", failed)
			}
			if _, err = s.Resume(t.Context(), g.ID); err != nil {
				t.Fatal(err)
			}
			again := r.next(t, "inspection")
			again.emit(agent.Event{Kind: agent.EventDone})
			again.close()
			end := awaitWorkflowState(t, w, g.ID, workflowFinished)
			if end.Status != task.Succeeded || end.Nodes[0].Attempts != 2 || end.Nodes[0].ThreadID != failed.Nodes[0].ThreadID {
				t.Fatalf("wrong result %+v", end)
			}
		})
	}
}

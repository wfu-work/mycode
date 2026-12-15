package core

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"
)

type workflowTurnProbe struct {
	req  agent.RunRequest
	emit func(agent.Event)
}

// Keep the runner open until the test releases a turn via EventDone. This lets
// queue and duplicate-submission checks run at a deterministic boundary.
type workflowProbes chan workflowTurnProbe

func (p workflowProbes) Start(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	context.AfterFunc(ctx, func() { close(done) })
	select {
	case p <- workflowTurnProbe{req, emit}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return agent.NewRunHandle(nil, done), nil
}

func (p workflowProbes) next(t *testing.T) workflowTurnProbe {
	t.Helper()
	select {
	case turn := <-p:
		return turn
	case <-time.After(5 * time.Second):
		t.Fatal("expected a workflow turn")
	}
	return workflowTurnProbe{}
}

func (p workflowProbes) open(t *testing.T, path string) *Engine {
	t.Helper()
	e, err := NewEngine(Options{
		PrefsPath: path, Runner: p, DisableHookServer: true, DisableRegistryWatch: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Workflows().WaitReady(t.Context()); err != nil {
		e.Close()
		t.Fatal(err)
	}
	return e
}

func TestWorkflowResumeAfterRestart(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MYCODE_HOME", dir)
	path := filepath.Join(dir, "preferences.json")
	p := make(workflowProbes, 8)
	e := p.open(t, path)
	defer func() { e.Close() }()
	spec := workflow.Spec{Priority: 2, Nodes: []workflow.Node{
		{ID: "plan", Prompt: "private plan", Provider: "claude"},
		{ID: "review", Prompt: "private analysis", Provider: "codex", DependsOn: []string{"plan"}, IncludeContext: true},
		{ID: "verify", Prompt: "verify", Provider: "claude", DependsOn: []string{"review"}},
	}}
	start, err := e.Workflows().Start(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	first := p.next(t)
	first.emit(agent.Event{Kind: agent.EventText, Text: "private result"})
	first.emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{TotalTokens: 15, CostUSD: .25}})
	first.emit(agent.Event{Kind: agent.EventDone})
	second := p.next(t)
	second.emit(agent.Event{Kind: agent.EventSession, SessionID: "review-session"})
	second.emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{TotalTokens: 10, CostUSD: .125}})
	second.emit(agent.Event{Kind: agent.EventError, Err: "private diagnostic"})
	second.emit(agent.Event{Kind: agent.EventDone})
	end := waitForGraph(t, e, start.ID)
	if end.Status != task.Failed || end.Reason != "agent_failed" || !end.ResumeAvailable || end.Nodes[2].Status != task.Skipped ||
		end.Usage.TotalTokens != 25 || end.Usage.CostUSD != .375 {
		t.Fatalf("failed graph: %+v", end)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	historyPath := path + ".workflows.json"
	raw, err := os.ReadFile(historyPath)
	if err != nil || bytes.Contains(raw, []byte("private")) {
		t.Fatal("public workflow history exposed content or failed to save", err)
	}
	info, err := os.Stat(workflowPrivatePath(historyPath, start.ID))
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		t.Fatal("missing or non-private checkpoint", err)
	}

	e = p.open(t, path)
	service := e.Workflows()
	restored, err := service.Get(start.ID)
	if err != nil || !restored.ResumeAvailable || restored.Status != task.Failed || len(p) != 0 {
		t.Fatalf("unexpected automatic restart: %+v, %v", restored, err)
	}
	copy, err := service.Spec(start.ID)
	if err != nil || copy.Nodes[1].Prompt != spec.Nodes[1].Prompt {
		t.Fatal("cannot copy private spec", err)
	}
	copy.Nodes[1].Prompt = "mutated"
	copy.Nodes[1].DependsOn[0] = "mutated"
	resumed, err := service.Resume(t.Context(), start.ID)
	if err != nil || resumed.ID != start.ID || !resumed.StartedAt.Equal(start.StartedAt) ||
		resumed.Priority != 2 || resumed.Status != task.Queued || resumed.ResumeAvailable {
		t.Fatalf("resume: %+v, %v", resumed, err)
	}
	again := p.next(t)
	if again.req.ThreadID != second.req.ThreadID || again.req.SessionID != "review-session" ||
		again.req.Prompt != second.req.Prompt || !strings.Contains(again.req.Prompt, "private result") ||
		strings.Contains(again.req.Prompt, "private plan") {
		t.Fatal("replayed a completed node, lost session, or shared unintended data")
	}
	if _, err := service.Resume(t.Context(), start.ID); !errors.Is(err, ErrWorkflowResume) {
		t.Fatalf("duplicate resume: %v", err)
	}
	again.emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{TotalTokens: 5, CostUSD: .125}})
	again.emit(agent.Event{Kind: agent.EventText, Text: "private analysis result"})
	again.emit(agent.Event{Kind: agent.EventDone})
	last := p.next(t)
	if last.req.Prompt != "verify" {
		t.Fatal("context shared without opt-in")
	}
	last.emit(agent.Event{Kind: agent.EventDone})
	final := waitForGraph(t, e, start.ID)
	if final.Status != task.Succeeded || final.ResumeAvailable || len(p) != 0 || len(service.List()) != 1 ||
		final.Nodes[0].RunID != end.Nodes[0].RunID || final.Nodes[0].Attempts != 1 || final.Nodes[1].Attempts != 2 ||
		final.Nodes[1].RunID == end.Nodes[1].RunID || final.Usage.TotalTokens != 30 || final.Usage.CostUSD != .5 {
		t.Fatalf("partial run: %+v", final)
	}
	record, err := e.ExecutionTask(t.Context(), again.req.ThreadID)
	if err != nil || len(record.Runs) != 2 || record.Runs[1].RetryOf != end.Nodes[1].RunID {
		t.Fatalf("retry not linked in task: %+v, %v", record, err)
	}
	if _, err := service.Resume(t.Context(), start.ID); !errors.Is(err, ErrWorkflowResume) {
		t.Fatalf("completed workflow replayed: %v", err)
	}
}

func TestWorkflowResumeRespectsTerminalBudget(t *testing.T) {
	for _, limit := range []string{"token_budget", "cost_budget"} {
		t.Run(limit, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("MYCODE_HOME", dir)
			path := filepath.Join(dir, "preferences.json")
			p := make(workflowProbes, 3)
			e := p.open(t, path)
			defer func() { e.Close() }()
			spec := workflow.Spec{Nodes: []workflow.Node{
				{ID: "charge", Provider: "codex", Prompt: "one"},
				{ID: "blocked", Provider: "codex", Prompt: "two", DependsOn: []string{"charge"}},
			}}
			if limit == "cost_budget" {
				spec.CostBudgetUSD = .5
			} else {
				spec.TokenBudget = 15
			}
			start, err := e.Workflows().Start(t.Context(), spec)
			if err != nil {
				t.Fatal(err)
			}
			first := p.next(t)
			first.emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{TotalTokens: 15, CostUSD: .5}})
			first.emit(agent.Event{Kind: agent.EventDone})
			end := waitForGraph(t, e, start.ID)
			if end.Reason != limit || end.ResumeAvailable || end.Nodes[1].Attempts != 0 {
				t.Fatalf("unexpected budget result %+v", end)
			}
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e = p.open(t, path)
			if _, err := e.Workflows().Resume(t.Context(), start.ID); !errors.Is(err, ErrWorkflowResume) || len(p) != 0 {
				t.Fatal("restarted exhausted workflow", err)
			}
		})
	}
}

func TestWorkflowQueuePrioritiesFIFOAndCancellation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MYCODE_HOME", dir)
	p := make(workflowProbes, 8)
	e := p.open(t, filepath.Join(dir, "preferences.json"))
	defer e.Close()
	service := e.Workflows()
	submit := func(title string, priority int) string {
		t.Helper()
		spec := workflow.Spec{Title: title, Priority: priority, Nodes: []workflow.Node{{ID: "one", Provider: "codex", Prompt: title}}}
		g, err := service.Start(t.Context(), spec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := service.Start(t.Context(), spec); !errors.Is(err, ErrWorkflowBusy) {
			t.Fatal("duplicate submission", err)
		}
		return g.ID
	}
	current := submit("active", 0)
	first := p.next(t)
	low := submit("low", workflow.MinPriority)
	cancel := submit("cancel", workflow.MaxPriority)
	high1 := submit("first", 4)
	high2 := submit("second", 4)
	if err := service.Cancel(cancel); err != nil {
		t.Fatal(err)
	}
	if g := waitForGraph(t, e, cancel); g.Status != task.Cancelled || !g.ResumeAvailable || g.Nodes[0].Attempts != 0 {
		t.Fatalf("queued cancellation: %+v", g)
	}
	for _, id := range []string{low, high1, high2} {
		g, err := service.Get(id)
		if err != nil || g.Status != task.Queued || g.Nodes[0].Attempts != 0 {
			t.Fatalf("preempted active graph: %+v, %v", g, err)
		}
	}
	if first.req.Prompt != "active" || len(p) != 0 {
		t.Fatal("unexpected concurrent launch")
	}
	first.emit(agent.Event{Kind: agent.EventDone})
	if g := waitForGraph(t, e, current); g.Status != task.Succeeded {
		t.Fatal(g)
	}
	for _, expect := range []struct{ id, title string }{{high1, "first"}, {high2, "second"}, {low, "low"}} {
		turn := p.next(t)
		if turn.req.Prompt != expect.title || len(p) != 0 {
			t.Fatalf("ran %q, expected %q", turn.req.Prompt, expect.title)
		}
		turn.emit(agent.Event{Kind: agent.EventDone})
		if g := waitForGraph(t, e, expect.id); g.Status != task.Succeeded {
			t.Fatal(g)
		}
	}
	if g, err := service.Resume(t.Context(), cancel); err != nil || g.ID != cancel {
		t.Fatal("explicitly requeue cancelled graph", err)
	}
	turn := p.next(t)
	if turn.req.Prompt != "cancel" {
		t.Fatal("wrong turn after resume")
	}
	turn.emit(agent.Event{Kind: agent.EventDone})
	if g := waitForGraph(t, e, cancel); g.Status != task.Succeeded || g.Nodes[0].Attempts != 1 {
		t.Fatal(g)
	}
}

// Recreate the disk boundary between writing a running private checkpoint and
// refreshing its public summary. A restart must prefer the private state and
// wait for explicit recovery of both active and never-started work.
func TestWorkflowResumeInterruptedPrivateCheckpoint(t *testing.T) {
	t.Run("running", func(t *testing.T) { checkWorkflowInterruptedCheckpoint(t, false) })
	t.Run("paused with a live turn", func(t *testing.T) { checkWorkflowInterruptedCheckpoint(t, true) })
}

func checkWorkflowInterruptedCheckpoint(t *testing.T, pause bool) {
	dir := t.TempDir()
	t.Setenv("MYCODE_HOME", dir)
	path := filepath.Join(dir, "preferences.json")
	history := path + ".workflows.json"
	p := make(workflowProbes, 4)
	e := p.open(t, path)
	defer func() { e.Close() }()
	spec := workflow.Spec{Nodes: []workflow.Node{{ID: "active", Prompt: "resume me", Provider: "codex"}}}
	start, err := e.Workflows().Start(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	active := p.next(t)
	queued, err := e.Workflows().Start(t.Context(), workflow.Spec{Nodes: []workflow.Node{{ID: "queued", Prompt: "wait", Provider: "claude"}}})
	if err != nil {
		t.Fatal(err)
	}
	watch := e.Bus().Watch(nil)
	defer watch.Close()
	active.emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{TotalTokens: 7}})
	deadline := time.After(5 * time.Second)
	for {
		g, err := e.Workflows().Get(start.ID)
		if err != nil {
			t.Fatal(err)
		}
		if g.Usage.TotalTokens == 7 && g.Nodes[0].RunID != "" {
			break
		}
		select {
		case <-watch.Ready():
			watch.Read()
		case <-deadline:
			t.Fatalf("running checkpoint unavailable: %+v", g)
		}
	}
	if pause {
		if g, err := e.Workflows().Pause(t.Context(), start.ID); err != nil || !g.Paused || g.Nodes[0].Status != task.Running {
			t.Fatalf("failed to pause a live turn: %+v, %v", g, err)
		}
	}
	private := workflowPrivatePath(history, start.ID)
	running, err := os.ReadFile(private)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(private, running, 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveWorkflows(history, []workflow.Snapshot{queued, start}); err != nil {
		t.Fatal(err)
	}
	e = p.open(t, path)
	for _, id := range []string{start.ID, queued.ID} {
		g, err := e.Workflows().Get(id)
		if err != nil || g.Status != task.Interrupted || g.Paused || !g.ResumeAvailable || len(p) != 0 {
			t.Fatalf("unexpected recovery: %+v, %v", g, err)
		}
	}
	g, err := e.Workflows().Resume(t.Context(), start.ID)
	if err != nil || g.Usage.TotalTokens != 7 || g.Nodes[0].RunID == "" {
		t.Fatalf("lost in-flight state: %+v, %v", g, err)
	}
	turn := p.next(t)
	if turn.req.ThreadID != active.req.ThreadID || turn.req.Prompt != active.req.Prompt {
		t.Fatal("restarted in a different thread")
	}
	turn.emit(agent.Event{Kind: agent.EventDone})
	if g := waitForGraph(t, e, start.ID); g.Status != task.Succeeded || g.Nodes[0].Attempts != 2 || len(p) != 0 {
		t.Fatalf("unexpected recovery result: %+v", g)
	}
}

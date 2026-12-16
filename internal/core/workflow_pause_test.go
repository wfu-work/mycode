package core

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"
	"mycode/internal/storage"
)

func TestWorkflowPauseDrainsLiveTurnAndReleasesHost(t *testing.T) {
	exerciseWorkflowPauseRestart(t, false)
}

func TestWorkflowResumeAfterOfflineRestore(t *testing.T) {
	exerciseWorkflowPauseRestart(t, true)
}

func exerciseWorkflowPauseRestart(t *testing.T, restore bool) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("MYCODE_HOME", dir)
	path := filepath.Join(dir, "preferences.json")
	p := make(workflowProbes, 8)
	e := p.open(t, path)
	defer func() { e.Close() }()
	s := e.Workflows()
	ctx := t.Context()
	start, err := s.Start(ctx, workflow.Spec{TokenBudget: 35, Nodes: []workflow.Node{
		{ID: "inspect", Prompt: "inspect", Provider: "claude"},
		{ID: "summary", Prompt: "summary", Provider: "codex", DependsOn: []string{"inspect"}, IncludeContext: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	first := p.next(t)
	for range 2 {
		paused, err := s.Pause(ctx, start.ID)
		if err != nil || !paused.Paused || paused.ResumeAvailable || paused.Status != task.Running || !paused.FinishedAt.IsZero() {
			t.Fatalf("unexpected pause: %+v, %v", paused, err)
		}
		paused.Nodes[0].ID = "changed"
	}
	// Pause leaves a live approval gate and its usage updates attached.
	watch := e.Bus().Watch(nil)
	defer watch.Close()
	first.emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{TotalTokens: 15, CostUSD: .25}})
	first.emit(agent.Event{Kind: agent.EventApproval, ApprovalID: "test", ToolLabel: "Read", ToolCommand: "Inspect report"})
	deadline := time.After(5 * time.Second)
	for {
		g, err := s.Get(start.ID)
		if err != nil || !g.Paused || g.Nodes[0].ID != "inspect" {
			t.Fatal("progress lost pause", g, err)
		}
		if g.Nodes[0].Status == task.Waiting && g.Usage.TotalTokens == 15 {
			break
		}
		select {
		case <-watch.Ready():
			watch.Read()
		case <-deadline:
			t.Fatalf("approval not reported: %+v", g)
		}
	}
	if _, err := e.ResolveThreadApproval(first.req.ThreadID, "test", "approved"); err != nil {
		t.Fatal(err)
	}
	queued, err := s.Start(ctx, workflow.Spec{Priority: workflow.MaxPriority, Nodes: []workflow.Node{{ID: "hold", Prompt: "hold", Provider: "codex"}}})
	if err != nil {
		t.Fatal(err)
	}
	if g, err := s.Pause(ctx, queued.ID); err != nil || !g.Paused || g.Status != task.Queued {
		t.Fatal("pause queued", g, err)
	}
	other, err := s.Start(ctx, workflow.Spec{Priority: workflow.MinPriority, Nodes: []workflow.Node{{ID: "other", Prompt: "other", Provider: "codex"}}})
	if err != nil {
		t.Fatal(err)
	}
	first.emit(agent.Event{Kind: agent.EventText, Text: "private reply"})
	first.emit(agent.Event{Kind: agent.EventDone})
	next := p.next(t)
	if next.req.Prompt != "other" {
		t.Fatal("dispatched paused work")
	}
	next.emit(agent.Event{Kind: agent.EventDone})
	if g := waitForGraph(t, e, other.ID); g.Status != task.Succeeded || s.Busy() {
		t.Fatal("paused graphs retained the worker", g)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if restore {
		// The new host must recover the private reply, usage and cursor from
		// the copy alone, without dispatching the completed first node again.
		root := t.TempDir()
		backup, restored := filepath.Join(root, "before"), filepath.Join(root, "restored")
		if err := storage.Backup(path, backup); err != nil {
			t.Fatal(err)
		}
		if err := storage.Restore(backup, restored); err != nil {
			t.Fatal(err)
		}
		t.Setenv("MYCODE_HOME", restored)
		path = filepath.Join(restored, "preferences.json")
	}
	e = p.open(t, path)
	s = e.Workflows()
	for _, id := range []string{queued.ID, start.ID} {
		g, err := s.Get(id)
		if err != nil || !g.Paused || g.ResumeAvailable || !g.FinishedAt.IsZero() || s.Busy() || len(p) != 0 {
			t.Fatal("paused work did not survive restart", g, err)
		}
	}
	if err := s.Cancel(queued.ID); err != nil {
		t.Fatal(err)
	}
	if g := waitForGraph(t, e, queued.ID); g.Status != task.Cancelled || g.Paused || g.Nodes[0].Attempts != 0 {
		t.Fatal("paused queue cancellation", g)
	}
	resumed, err := s.Resume(ctx, start.ID)
	if err != nil || resumed.ID != start.ID || resumed.Paused || !resumed.StartedAt.Equal(start.StartedAt) ||
		resumed.Usage.TotalTokens != 15 || resumed.Nodes[0].Attempts != 1 || resumed.Nodes[1].Attempts != 0 {
		t.Fatalf("lost progress: %+v, %v", resumed, err)
	}
	last := p.next(t)
	if !strings.Contains(last.req.Prompt, "private reply") || !strings.Contains(last.req.Prompt, "summary") {
		t.Fatal("wrong downstream context")
	}
	if _, err := s.Resume(ctx, start.ID); !errors.Is(err, ErrWorkflowResume) {
		t.Fatal("duplicated live continuation", err)
	}
	if _, err := s.Pause(ctx, start.ID); err != nil {
		t.Fatal(err)
	}
	last.emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{TotalTokens: 10, CostUSD: .125}})
	last.emit(agent.Event{Kind: agent.EventDone})
	if g := waitForGraph(t, e, start.ID); g.Status != task.Succeeded || g.Paused || g.Usage.TotalTokens != 25 ||
		g.Usage.CostUSD != .375 || g.Nodes[1].Attempts != 1 || s.Busy() || len(p) != 0 {
		t.Fatalf("bad terminal state: %+v", g)
	}
	if _, err := s.Pause(ctx, start.ID); !errors.Is(err, ErrWorkflowPause) {
		t.Fatal("paused finished graph", err)
	}
	if _, err := s.Pause(ctx, "missing"); !errors.Is(err, ErrWorkflowNotFound) {
		t.Fatal("paused missing graph", err)
	}
}

func TestWorkflowPauseWhileRunningCanResumeOrStop(t *testing.T) {
	for _, action := range []string{"resume", "cancel", "budget"} {
		t.Run(action, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("MYCODE_HOME", dir)
			p := make(workflowProbes, 4)
			e := p.open(t, filepath.Join(dir, "preferences.json"))
			defer e.Close()
			s := e.Workflows()
			g, err := s.Start(t.Context(), workflow.Spec{TokenBudget: 10, Nodes: []workflow.Node{
				{ID: "one", Prompt: "one", Provider: "codex"},
				{ID: "two", Prompt: "two", Provider: "codex", DependsOn: []string{"one"}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			first := p.next(t)
			if _, err := s.Pause(t.Context(), g.ID); err != nil {
				t.Fatal(err)
			}
			switch action {
			case "resume":
				if resumed, err := s.Resume(t.Context(), g.ID); err != nil || resumed.Paused || resumed.Status != task.Running {
					t.Fatal("live continuation", resumed, err)
				}
			case "cancel":
				if err := s.Cancel(g.ID); err != nil {
					t.Fatal(err)
				}
			case "budget":
				first.emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{TotalTokens: 10}})
			}
			first.emit(agent.Event{Kind: agent.EventDone})
			if action == "resume" {
				next := p.next(t)
				if next.req.Prompt != "two" {
					t.Fatal("replayed live node")
				}
				next.emit(agent.Event{Kind: agent.EventDone})
			}
			end := waitForGraph(t, e, g.ID)
			if end.Paused || s.Busy() || end.Nodes[0].Attempts != 1 || len(p) != 0 {
				t.Fatal("stale worker", end)
			}
			switch action {
			case "resume":
				if end.Status != task.Succeeded || end.Nodes[1].Attempts != 1 {
					t.Fatal(end)
				}
			case "budget":
				if end.Reason != "token_budget" || end.ResumeAvailable || end.Nodes[1].Attempts != 0 {
					t.Fatal(end)
				}
			case "cancel":
				if end.Status != task.Cancelled || !end.ResumeAvailable || end.Nodes[1].Attempts != 0 {
					t.Fatal(end)
				}
			}
		})
	}
}

// A desktop target lookup can visit the UI while a cancellation arrives from
// another client. Hold the unpause at that boundary to test both interleavings.
type workflowResumeBarrier struct {
	*Engine
	entered, proceed chan struct{}
}

func (b *workflowResumeBarrier) WorkflowTargets(ctx context.Context) (AgentService, WorkspaceService, error) {
	close(b.entered)
	select {
	case <-b.proceed:
	case <-ctx.Done():
	}
	return b.Engine.WorkflowTargets(ctx)
}

func TestWorkflowPauseConcurrentResumeAndCancel(t *testing.T) {
	for _, when := range []string{"running", "drained"} {
		t.Run(when, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("MYCODE_HOME", dir)
			path := filepath.Join(dir, "preferences.json")
			p := make(workflowProbes, 4)
			e := p.open(t, path)
			defer e.Close()
			s := e.Workflows()
			ctx := t.Context()
			g, err := s.Start(ctx, workflow.Spec{Nodes: []workflow.Node{
				{ID: "one", Prompt: "one", Provider: "codex"},
				{ID: "two", Prompt: "two", Provider: "codex", DependsOn: []string{"one"}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			first := p.next(t)
			if _, err := s.Pause(ctx, g.ID); err != nil {
				t.Fatal(err)
			}
			barrier := &workflowResumeBarrier{Engine: e, entered: make(chan struct{}), proceed: make(chan struct{})}
			e.BindWorkflowHost(barrier, path)
			done := make(chan error, 1)
			go func() {
				_, err := s.Resume(ctx, g.ID)
				done <- err
			}()
			deadline := time.After(5 * time.Second)
			select {
			case <-barrier.entered:
			case <-deadline:
				t.Fatal("resume did not reach host")
			}
			if when == "drained" {
				watch := e.Bus().Watch(nil)
				defer watch.Close()
				first.emit(agent.Event{Kind: agent.EventDone})
				for s.Busy() {
					select {
					case <-watch.Ready():
						watch.Read()
					case <-deadline:
						t.Fatal("paused worker did not drain")
					}
				}
			}
			if err := s.Cancel(g.ID); err != nil {
				t.Fatal(err)
			}
			if when == "running" {
				first.emit(agent.Event{Kind: agent.EventDone})
			}
			if end := waitForGraph(t, e, g.ID); end.Status != task.Cancelled || end.Paused || end.Nodes[1].Attempts != 0 {
				t.Fatal("cancellation lost", end)
			}
			close(barrier.proceed)
			select {
			case err := <-done:
				if !errors.Is(err, ErrWorkflowResume) || s.Busy() || len(p) != 0 {
					t.Fatal("delayed resume replayed a cancelled graph", err)
				}
			case <-deadline:
				t.Fatal("resume deadlocked with cancellation")
			}
		})
	}
}

func TestWorkflowPauseConcurrentResumeAndCompletion(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MYCODE_HOME", dir)
	path := filepath.Join(dir, "preferences.json")
	p := make(workflowProbes, 4)
	e := p.open(t, path)
	defer e.Close()
	s := e.Workflows()
	ctx := t.Context()
	g, err := s.Start(ctx, workflow.Spec{Nodes: []workflow.Node{
		{ID: "only", Prompt: "only", Provider: "codex"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	first := p.next(t)
	if _, err := s.Pause(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	first.emit(agent.Event{Kind: agent.EventDone})
	if end := waitForGraph(t, e, g.ID); end.Status != task.Succeeded || end.Paused {
		t.Fatalf("expected completed graph, got %+v", end)
	}

	// Case 1: unpause reaches setPaused after the job record has been retired to history only.
	s.mu.Lock()
	ready := s.ready
	savedJob := s.jobs[g.ID]
	delete(s.jobs, g.ID)
	s.mu.Unlock()
	if _, err := s.setPaused(ctx, ready, g.ID, false); !errors.Is(err, ErrWorkflowResume) {
		t.Fatalf("expected ErrWorkflowResume for history-only job, got %v", err)
	}

	// Case 2: unpause reaches setPaused when a paused job already has FinishedAt or Reason set.
	savedJob.State.Snapshot.Paused = true
	savedJob.State.Snapshot.Reason = "token_budget"
	s.mu.Lock()
	s.jobs[g.ID] = savedJob
	s.mu.Unlock()
	if _, err := s.setPaused(ctx, ready, g.ID, false); !errors.Is(err, ErrWorkflowResume) {
		t.Fatalf("expected ErrWorkflowResume for finished/reasoned paused job, got %v", err)
	}
}

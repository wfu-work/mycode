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
)

// Model a crash between saving a completed session and committing its
// checkpoint. The original reply and its final charges must precede fan-out.
func TestWorkflowResumeReconcilesCompletedSession(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MYCODE_HOME", dir)
	path := filepath.Join(dir, "preferences.json")
	p := make(workflowProbes, 4)
	e := p.open(t, path)
	defer func() { e.Close() }()
	spec := workflow.Spec{TokenBudget: 25, CostBudgetUSD: 1, Nodes: []workflow.Node{
		{ID: "first", Provider: "codex", Prompt: "upstream", Model: "example"},
		{ID: "last", Provider: "claude", Prompt: "downstream", DependsOn: []string{"first"}, IncludeContext: true},
	}}
	th, err := e.CreateThread(t.Context(), CreateThreadInput{Provider: "codex", Model: "example", WorkspaceMode: "quick", WorkflowNode: true})
	if err != nil {
		t.Fatal(err)
	}
	watch := e.Bus().Watch(nil)
	defer watch.Close()
	start := time.Now().UTC()
	msg, err := e.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "upstream"})
	if err != nil {
		t.Fatal(err)
	}
	turn := p.next(t)
	turn.emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{TotalTokens: 20, CostUSD: .5}})
	turn.emit(agent.Event{Kind: agent.EventText, Text: "previous output"})
	turn.emit(agent.Event{Kind: agent.EventDone})
	deadline := time.After(5 * time.Second)
	for {
		view, err := e.ExecutionTask(t.Context(), th.ID)
		if err != nil {
			t.Fatal(err)
		}
		if view.Status == task.Succeeded {
			break
		}
		select {
		case <-watch.Ready():
			watch.Read()
		case <-deadline:
			t.Fatal("session did not finish")
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	g := workflow.Initial(spec)
	g.ID, g.StartedAt, g.Status = "wf-interrupted", start, task.Running
	n := &g.Nodes[0]
	n.StartedAt, n.Attempts, n.ThreadID, n.RunID, n.Status = start, 1, th.ID, msg.ID, task.Running
	n.Usage = task.Usage{TotalTokens: 10, CostUSD: .25}
	g.Usage = n.Usage
	index := path + ".workflows.json"
	if err := saveWorkflows(index, []workflow.Snapshot{g}); err != nil {
		t.Fatal(err)
	}
	job := workflowJob{Spec: spec, State: workflow.Checkpoint{Snapshot: g}}
	if err := saveWorkflowFile(workflowPrivatePath(index, g.ID), job); err != nil {
		t.Fatal(err)
	}

	e = p.open(t, path)
	resumed, err := e.Workflows().Resume(t.Context(), g.ID)
	if err != nil || resumed.Nodes[0].Status != task.Succeeded || resumed.Usage.TotalTokens != 20 || resumed.Usage.CostUSD != .5 {
		t.Fatalf("reconciled checkpoint: %+v, %v", resumed, err)
	}
	last := p.next(t)
	if last.req.Provider != agent.ProviderClaude || !strings.Contains(last.req.Prompt, "previous output") || strings.Contains(last.req.Prompt, "upstream") {
		t.Fatal("repeated completed side effects or lost the result")
	}
	last.emit(agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{TotalTokens: 3, CostUSD: .25}})
	last.emit(agent.Event{Kind: agent.EventDone})
	done := waitForGraph(t, e, g.ID)
	if done.Status != task.Succeeded || done.Usage.TotalTokens != 23 || done.Usage.CostUSD != .75 || done.Nodes[0].Attempts != 1 {
		t.Fatal(done)
	}
}

type reconcileReader struct {
	WorkflowHost
	thread Thread
}

func (r reconcileReader) ThreadPage(ctx context.Context, id string, limit int, before string) (Thread, error) {
	if limit != 1 || before != "" || id != r.thread.ID {
		return Thread{}, ErrThreadNotFound
	}
	return r.thread, ctx.Err()
}

func TestWorkflowResumeRejectsAmbiguousSessions(t *testing.T) {
	spec := workflow.Spec{TokenBudget: 5, Nodes: []workflow.Node{{ID: "one", Provider: "codex", Prompt: "draft", Model: "example"}}}
	cp := workflow.Checkpoint{Snapshot: workflow.Initial(spec)}
	cp.Snapshot.Status = task.Interrupted
	n := &cp.Snapshot.Nodes[0]
	n.ThreadID, n.RunID, n.Attempts, n.Status = "thread", "last", 1, task.Interrupted
	sample := func() Thread {
		return Thread{
			ID: "thread", Provider: "codex", Workspace: "quick", ModelID: "example", Status: "ready",
			TotalMessages: 12000, HasOlderMessages: true,
			Messages: []Message{{Role: "assistant", Execution: NewExecution("last", "codex", "example", "", ""),
				Outcome: string(agent.TurnFailed), Usage: &MessageUsage{TotalTokens: 5}}},
		}
	}
	got, err := reconcileWorkflow(t.Context(), reconcileReader{thread: sample()}, spec, cp)
	if err != nil || got.Snapshot.Usage.TotalTokens != 5 || cp.Snapshot.Usage.TotalTokens != 0 {
		t.Fatal("failed to reconcile detached copy", err)
	}
	if _, err := workflow.PrepareResume(spec, got); err == nil {
		t.Fatal("recovered charges bypassed budget")
	}
	for _, tc := range []struct {
		name string
		edit func(*Thread, *workflow.NodeState)
	}{
		{"changed provider", func(th *Thread, _ *workflow.NodeState) { th.Provider = "claude" }},
		{"changed model", func(th *Thread, _ *workflow.NodeState) { th.ModelID = "different" }},
		{"changed project", func(th *Thread, _ *workflow.NodeState) { th.RepoID = "new" }},
		{"unrelated run", func(th *Thread, _ *workflow.NodeState) { th.Messages[0].Execution.ID = "another" }},
		{"active thread", func(th *Thread, _ *workflow.NodeState) { th.Status = "running" }},
		{"queue", func(th *Thread, _ *workflow.NodeState) { th.QueuedMessages = []Message{{ID: "manual"}} }},
		{"missing usage", func(th *Thread, _ *workflow.NodeState) { th.Messages[0].Usage = nil }},
		{"uncertain retry cost", func(_ *Thread, n *workflow.NodeState) { n.Attempts = 2 }},
		{"lost run ID", func(_ *Thread, n *workflow.NodeState) { n.RunID = "" }},
		{"late success after timeout", func(th *Thread, n *workflow.NodeState) {
			n.Status, n.Reason = task.Failed, "timeout"
			th.Messages[0].Outcome = ""
			th.Messages[0].FinishedAt = time.Now()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th, prev := sample(), cp.Clone()
			tc.edit(&th, &prev.Snapshot.Nodes[0])
			if _, err := reconcileWorkflow(t.Context(), reconcileReader{thread: th}, spec, prev); !errors.Is(err, ErrWorkflowResume) {
				t.Fatal("unsafe recovery", err)
			}
		})
	}
}

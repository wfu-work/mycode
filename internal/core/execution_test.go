package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/task"
)

func TestExecutionLifecycle(t *testing.T) {
	done := make(chan struct{})
	runner := &fakeRunner{onStart: func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		emit(agent.Event{Kind: agent.EventToolStart, ToolID: "a", ToolKind: "command"})
		return agent.NewRunHandle(func() {}, done), nil
	}}
	e, err := NewEngine(Options{PrefsPath: filepath.Join(t.TempDir(), "preferences.json"), DisableHookServer: true, Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	defer close(done)
	ctx := t.Context()
	res, err := DispatchScheduledTask(ctx, e, plugin.TaskDispatchRequest{Prompt: "secret", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	id := res.ThreadID
	q, err := e.SendMessage(ctx, id, SendMessageInput{Text: "second"})
	if err != nil {
		t.Fatal(err)
	}
	v, err := e.ExecutionTask(ctx, id)
	if err != nil || len(v.Runs) != 2 || v.Status != task.Running || v.Runs[1].Status != task.Queued || v.Runs[1].DependsOn != v.Runs[0].ID || v.Runs[1].ID != q.ID {
		t.Fatalf("queue: %+v, %v", v, err)
	}
	retry := SendMessageInput{Text: "secret", RetryOf: v.Runs[0].ID}
	if _, err := e.SendMessage(ctx, id, retry); !errors.Is(err, ErrInvalidRetry) {
		t.Fatalf("busy retry: %v", err)
	}
	if err := e.CancelThread(id); err != nil {
		t.Fatal(err)
	}
	if view := e.SessionSnapshot(id).Task; view.Status != task.Cancelled || view.Runs[0].FinishedAt.IsZero() {
		t.Fatalf("cancel: %+v", view)
	}
	msg, err := e.SendMessage(ctx, id, retry)
	if err != nil {
		t.Fatal(err)
	}
	view := e.SessionSnapshot(id).Task
	if len(view.Runs) != 3 || view.Runs[1].RetryOf != retry.RetryOf || view.Runs[1].ID != msg.ID || view.Runs[2].DependsOn != msg.ID {
		t.Fatalf("retry: %+v", view)
	}
	if err := e.CancelThread(id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SendMessage(ctx, id, retry); !errors.Is(err, ErrInvalidRetry) {
		t.Fatalf("stale retry: %v", err)
	}
}

func TestExecutionProjection(t *testing.T) {
	start := time.Unix(600, 0)
	th := &Thread{ID: "t", Provider: "new", Messages: []Message{
		{ID: "p", Role: "user", Text: "secret"},
		{ID: "a", Role: "assistant", Execution: NewExecution("p", "original", "model", "", ""), StartedAt: start, FinishedAt: start.Add(time.Second),
			Tools: []ToolCall{{ID: "x", Kind: "subagent"}, {ID: "y", ParentID: "x", Failed: true, Output: "secret"}},
			Usage: &MessageUsage{TotalTokens: 12}, UsageSteps: []UsageStep{{StepID: "z", TotalTokens: 12, CostUSD: 0.01}}},
	}}
	saved := ExportSavedMessages(th)
	th.Messages = []Message{HydrateSavedMessage(saved[1])}
	v := BuildTask(th)
	r := v.Runs[0]
	if v.Status != task.Succeeded || r.ID != "p" || r.Provider != "original" || len(r.Steps) != 3 || r.Steps[1].ParentID != r.Steps[0].ID || r.Steps[1].Status != task.Failed || v.Usage.TotalTokens != 12 || v.Usage.CostUSD != 0.01 || v.Usage.DurationMs != 1000 {
		t.Fatalf("%+v", v)
	}
	if b, err := json.Marshal(v); err != nil || strings.Contains(string(b), "secret") {
		t.Fatalf("unsafe projection %s, %v", b, err)
	}
	th.Messages[0].FinishedAt = time.Time{}
	if got := BuildTask(th).Status; got != task.Interrupted {
		t.Fatal(got)
	}
	th.Status = "waiting"
	if got := BuildTask(th).Status; got != task.Waiting {
		t.Fatal(got)
	}
	failed := TurnOutcome("", agent.Event{Kind: agent.EventError})
	if TurnOutcome(failed, agent.Event{Kind: agent.EventDone}) != agent.TurnFailed || CanAdvanceQueue(failed, false) || CanAdvanceQueue("", true) {
		t.Fatal("failure or pending gate would release queue")
	}
}

// Verify the entire persistence path, including reopening the workspace.
func TestExecutionQueueRestart(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "prefs.json")
	runner := &fakeRunner{onStart: func(_ context.Context, _ agent.RunRequest, _ func(agent.Event)) (*agent.RunHandle, error) {
		done := make(chan struct{})
		return agent.NewRunHandle(func() { close(done) }, done), nil
	}}
	opts := Options{PrefsPath: path, DisableHookServer: true, Runner: runner}
	e, err := NewEngine(opts)
	if err != nil {
		t.Fatal(err)
	}
	th, err := e.CreateThread(ctx, CreateThreadInput{Provider: "codex", WorkspaceMode: "quick", Prompt: "run"})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := e.SendMessage(ctx, th.ID, SendMessageInput{Text: "next", PermissionMode: "auto_edit", QuotedFiles: []string{"sample.go"}})
	if err != nil {
		t.Fatal(err)
	}
	upload, err := e.SendMessage(ctx, th.ID, SendMessageInput{Text: "inspect", Attachments: []AttachmentUpload{{Name: "foo.txt", Data: []byte("sample")}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewEngine(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	view, err := reopened.ExecutionTask(ctx, th.ID)
	if err != nil || len(view.Runs) != 3 || view.Status != task.Interrupted || view.Runs[1].ID != plain.ID || !view.Runs[1].QueuePaused || !view.Runs[2].NeedsContext {
		t.Fatalf("restored: %+v %v", view, err)
	}
	if _, err := reopened.UpdateQueue(ctx, th.ID, upload.ID, "send"); !errors.Is(err, ErrQueueContextLost) {
		t.Fatalf("lost attachments sent: %v", err)
	}
	if ok, err := reopened.UpdateQueue(ctx, th.ID, plain.ID, "send"); !ok || err != nil {
		t.Fatalf("manual send: %v %v", ok, err)
	}
	runner.mu.Lock()
	req := runner.lastReq
	runner.mu.Unlock()
	if !strings.Contains(req.Prompt, "sample.go") || req.Mode == "auto_edit" {
		t.Fatalf("restored request: %+v", req)
	}
	if ok, err := reopened.UpdateQueue(ctx, th.ID, upload.ID, "remove"); !ok || err != nil {
		t.Fatalf("remove: %v %v", ok, err)
	}
}

package mycodeui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core"
)

func TestDesktopRemoteAdapterHandoffContinueAndReview(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	a.PrefsPath = ""
	a.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderClaude: {Installed: true},
		agent.ProviderCodex:  {Installed: true},
	}
	a.EnabledAgents = map[Provider]bool{
		ProviderClaude: true,
		ProviderCodex:  true,
	}

	started := make(chan agent.RunRequest, 1)
	a.Runner = fakeRunnerFunc(func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
		started <- req
		done := make(chan struct{})
		close(done)
		onEvent(agent.Event{Kind: agent.EventText, Text: "done"})
		onEvent(agent.Event{Kind: agent.EventDone})
		return agent.NewRunHandle(func() {}, done), nil
	})

	src := &Thread{
		ID:        "th-src",
		Title:     "Payment flow",
		Provider:  ProviderClaude,
		Status:    StatusReady,
		Workspace: WorkspaceQuick,
		Messages: []*Message{
			{ID: "u1", IsUser: true, Text: "Implement payment retry"},
			{ID: "a1", IsUser: false, Text: "Added exponential backoff in payment.go"},
		},
	}
	a.Threads = []*Thread{src}
	adapter := &desktopRemoteAdapter{app: a}

	preview, err := adapter.PreviewHandoff(context.Background(), src.ID, core.HandoffPreviewInput{
		Kind:         core.HandoffKindContinue,
		Instructions: "Write integration tests",
	})
	if err != nil {
		t.Fatalf("PreviewHandoff: %v", err)
	}
	if preview.TargetProvider != "codex" || !strings.Contains(preview.PreviewText, "Write integration tests") {
		t.Fatalf("unexpected desktop preview: %+v", preview)
	}

	if preview.PreviewID == "" {
		t.Fatal("missing preview id")
	}
	if _, err := adapter.CreateHandoff(t.Context(), src.ID, core.HandoffInput{Kind: core.HandoffKindContinue, TargetProvider: "codex", Instructions: "edited", PreviewID: preview.PreviewID}); !errors.Is(err, core.ErrPreviewChanged) {
		t.Fatalf("edited prompt: %v", err)
	}
	created, err := adapter.CreateHandoff(context.Background(), src.ID, core.HandoffInput{
		PreviewID:      preview.PreviewID,
		Kind:           core.HandoffKindContinue,
		TargetProvider: "codex",
		Instructions:   "Write integration tests",
	})
	if err != nil {
		t.Fatalf("CreateHandoff: %v", err)
	}
	if created.HandoffSource != src.ID || created.Provider != "codex" {
		t.Fatalf("unexpected created desktop handoff thread: %+v", created)
	}
	if len(created.Messages) == 0 || created.Messages[0].HandoffFrom != "claude" || created.Messages[0].HandoffTo != "codex" {
		t.Fatalf("expected handoff_from/handoff_to on first message, got %+v", created.Messages)
	}
	var captured agent.RunRequest
	select {
	case captured = <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for desktop handoff runner")
	}
	if !strings.Contains(captured.Prompt, "Write integration tests") {
		t.Fatalf("expected runner to receive handoff prompt, got %q", captured.Prompt)
	}

	// Verify busy rejection when source thread is running.
	src.Status = StatusRunning
	if _, err := adapter.CreateHandoff(context.Background(), src.ID, core.HandoffInput{
		Kind:           core.HandoffKindContinue,
		TargetProvider: "codex",
	}); !errors.Is(err, core.ErrHandoffBusy) {
		t.Fatalf("expected ErrHandoffBusy, got %v", err)
	}
}

type fakeRunnerFunc func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error)

func (f fakeRunnerFunc) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	return f(ctx, req, onEvent)
}

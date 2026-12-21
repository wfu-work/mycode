package core

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"mycode/internal/config"
)

func TestSessionServiceSelectionAndCancellation(t *testing.T) {
	threads := []*Thread{nil, {ID: "first", Status: "running"}, {ID: "active", Status: "waiting"}, {ID: "requested", Status: "running"}}
	for _, tc := range []struct{ requested, active, want string }{
		{" requested ", "active", "requested"}, {"missing", " active ", "active"}, {"", "missing", "first"},
	} {
		snap := BuildSessionSnapshot(threads, tc.active, tc.requested)
		if snap.ThreadID != tc.want || snap.RunningThreads != 2 {
			t.Fatalf("selection %+v got %+v", tc, snap)
		}
	}
	e := &Engine{threads: threads}
	s := e.Sessions()
	if _, err := s.ThreadPage(t.Context(), "missing", 5, ""); !errors.Is(err, ErrThreadNotFound) {
		t.Fatalf("missing detail selected a different session: %v", err)
	}
	if _, err := s.ExecutionTask(t.Context(), "missing"); !errors.Is(err, ErrThreadNotFound) {
		t.Fatalf("missing task selected a different session: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.Capture = func(context.Context, SessionQuery) (SessionCapture, error) {
		t.Fatal("captured state for a cancelled read")
		return SessionCapture{}, nil
	}
	if _, err := s.Snapshot(ctx, "first"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled snapshot: %v", err)
	}
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	s.Capture = func(ctx context.Context, q SessionQuery) (SessionCapture, error) {
		c, err := e.captureSession(ctx, q)
		cancel()
		return c, err
	}
	if _, err := s.ThreadPage(ctx, "first", 1, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled after capture: %v", err)
	}
}

func TestSessionServiceSeparatesCaptureFromStreaming(t *testing.T) {
	m := Message{ID: "m", Role: "assistant", Usage: &MessageUsage{TotalTokens: 20}, UsageSteps: []UsageStep{{StepID: "s", TotalTokens: 20}},
		Tools:     []ToolCall{{ID: "r", Kind: "reasoning", Output: "plan"}, {ID: "t", Kind: "tool", Output: "read"}},
		PlanSteps: []PlanStep{{Status: "completed"}},
	}
	thread := &Thread{ID: "live", Status: "running", Messages: []Message{m}}
	e := &Engine{threads: []*Thread{thread}}
	s := e.Sessions()
	s.Capture = func(ctx context.Context, q SessionQuery) (SessionCapture, error) {
		c, err := e.captureSession(ctx, q)
		// A runner may update the live turn as soon as the capture releases
		// the host lock, including while the caller is retrieving older rows.
		e.mu.Lock()
		defer e.mu.Unlock()
		m := &thread.Messages[0]
		m.Usage.TotalTokens = 99
		m.UsageSteps[0].TotalTokens = 99
		m.Tools[0].Output = "a much longer plan"
		m.PlanSteps[0].Status = "failed"
		return c, err
	}
	snap, err := s.Snapshot(t.Context(), thread.ID)
	if err != nil || len(snap.Steps) != 1 || snap.Steps[0].ThinkingBytes != 4 || snap.Steps[0].TotalTokens != 20 || snap.Task.Usage.TotalTokens != 20 || snap.Task.Runs[0].Steps[0].Status != "succeeded" {
		t.Fatalf("snapshot changed after capture: %+v err=%v", snap, err)
	}
	page, err := e.ThreadPage(t.Context(), thread.ID, 1, "")
	if err != nil || len(page.Messages) != 1 || len(page.Messages[0].Tools) != 1 || page.Messages[0].Tools[0].Kind != "tool" {
		t.Fatalf("remote page exposed reasoning: %+v err=%v", page, err)
	}
	m.Usage.TotalTokens = 101
	m.UsageSteps[0].TotalTokens = 101
	if page.Messages[0].Usage.TotalTokens != 99 || page.Messages[0].UsageSteps[0].TotalTokens != 99 {
		t.Fatal("remote page aliases mutable usage")
	}
}

func TestSessionServiceUnavailableHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	th := &Thread{ID: "test", History: &config.DeferredHistory{Count: 100}, Messages: []Message{{ID: "latest", Role: "assistant"}}}
	e := &Engine{threads: []*Thread{th}, prefsPath: path}
	// A recent page is available even when the earlier database rows are missing.
	page, err := e.ThreadPage(t.Context(), "test", 1, "")
	if err != nil || page.TotalMessages != 101 || !page.HasOlderMessages || page.Messages[0].ID != "latest" {
		t.Fatalf("recent page: %+v %v", page, err)
	}
	if _, err := e.ExecutionTask(t.Context(), "test"); err == nil {
		t.Fatal("partial task returned as complete")
	}
	if snap, err := e.SessionSnapshotContext(t.Context(), "test"); err == nil || snap != nil {
		t.Fatalf("partial statistics returned as complete: %+v %v", snap, err)
	}
	if snap := e.SessionSnapshot("test"); snap.ThreadID != "test" || len(snap.Steps) != 1 {
		t.Fatal("legacy resident snapshot fallback lost")
	}
	if th.History == nil || th.History.Count != 100 || len(th.Messages) != 1 {
		t.Fatal("read mutated the session")
	}
}

func TestResourceUsesLiveAttachmentWithoutLoadingPrefix(t *testing.T) {
	e := &Engine{threads: []*Thread{{ID: "session", WorktreePath: "/work", History: &config.DeferredHistory{Count: 9999}, Messages: []Message{
		{ID: "same", Text: "older"}, {ID: "same", Text: "latest", Role: "user", ImageFiles: []string{"image.png"}},
	}}}}
	got, err := e.Sessions().MessageByID(t.Context(), "session", "same")
	if err != nil || len(got.Messages) != 1 || got.Messages[0].Text != "latest" || len(got.Messages[0].ImageFiles) != 1 {
		t.Fatalf("resource %+v %v", got, err)
	}
	got.Messages[0].ImageFiles[0] = "edited"
	if e.threads[0].Messages[1].ImageFiles[0] != "image.png" {
		t.Fatal("shared attachment state")
	}
	header, err := e.Sessions().MessageByID(t.Context(), "session", "")
	if err != nil || len(header.Messages) > 0 || header.WorktreePath != "/work" {
		t.Fatal("header read", err)
	}
}

package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/storage"
)

type stubHandoffRunner struct{}

func (stubHandoffRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		onEvent(agent.Event{Kind: agent.EventText, Text: "ok"})
		onEvent(agent.Event{Kind: agent.EventDone})
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func TestRemoteHandoffEndpointsAndCapabilities(t *testing.T) {
	binDir := t.TempDir()
	for _, bin := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(binDir, bin), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	if err := storage.SaveSettings(prefsPath, config.Preferences{
		Locale:        "en",
		EnabledAgents: []string{"claude", "codex"},
	}); err != nil {
		t.Fatal(err)
	}
	eng, err := core.NewEngine(core.Options{
		PrefsPath:            prefsPath,
		Runner:               stubHandoffRunner{},
		DisableHookServer:    true,
		DisableRegistryWatch: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	auth, err := NewAuthStore(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCode(time.Minute)
	_, token, err := auth.ExchangePairingCode(code, "TestPhone")
	if err != nil {
		t.Fatal(err)
	}

	srv := NewServer(eng, auth)

	// 1. Capabilities advertises handoff: true.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/capabilities", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("capabilities status=%d body=%s", rec.Code, rec.Body.String())
	}
	var capsResp struct {
		Capabilities map[string]bool `json:"capabilities"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &capsResp); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"handoff", "handoff_preview_id", "submission_ids", "stream_id"} {
		if !capsResp.Capabilities[k] {
			t.Errorf("missing capability %s", k)
		}
	}

	// 2. Create source thread and call preview + create handoff.
	src, err := eng.CreateThread(context.Background(), core.CreateThreadInput{
		WorkspaceMode: "quick",
		Provider:      "claude",
		Title:         "API task",
	})
	if err != nil {
		t.Fatal(err)
	}

	prevBody, _ := json.Marshal(core.HandoffPreviewInput{
		Kind:         core.HandoffKindContinue,
		Instructions: "Check edge cases",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/threads/"+src.ID+"/handoff/preview", bytes.NewReader(prevBody))
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status=%d body=%s", rec.Code, rec.Body.String())
	}
	var preview core.HandoffPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.PreviewID == "" || preview.TargetProvider != "codex" || len(preview.Agents) == 0 {
		t.Fatalf("unexpected preview: %+v", preview)
	}

	edited, _ := json.Marshal(core.HandoffInput{
		Kind: core.HandoffKindContinue, TargetProvider: "codex", Instructions: "Edited text",
		RequestID: "confirm", PreviewID: preview.PreviewID,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/threads/"+src.ID+"/handoff", bytes.NewReader(edited))
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !bytes.Contains(rec.Body.Bytes(), []byte("handoff_changed")) || len(eng.Snapshot().Threads) != 1 {
		t.Fatalf("stale preview: HTTP %d %s", rec.Code, rec.Body.String())
	}

	// A pre-commit rejection must release its reservation.
	createBody, _ := json.Marshal(core.HandoffInput{
		RequestID: "confirm", PreviewID: preview.PreviewID,
		Kind:           core.HandoffKindContinue,
		TargetProvider: "codex",
		Instructions:   "Check edge cases",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/threads/"+src.ID+"/handoff", bytes.NewReader(createBody))
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create handoff status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created core.Thread
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.HandoffSource != src.ID || created.Provider != "codex" {
		t.Fatalf("unexpected created handoff thread: %+v", created)
	}
	if len(created.Messages) == 0 || created.Messages[0].HandoffFrom != "claude" || created.Messages[0].HandoffTo != "codex" {
		t.Fatalf("expected handoff_from/handoff_to in wire JSON, got %+v", created.Messages)
	}

	// 3. Review on quick thread with no changes returns 400 + code=handoff_empty.
	emptyReview, _ := json.Marshal(core.HandoffInput{
		Kind:           core.HandoffKindReview,
		TargetProvider: "codex",
		Goal:           "Review",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/threads/"+src.ID+"/handoff", bytes.NewReader(emptyReview))
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty review, got %d body=%s", rec.Code, rec.Body.String())
	}
	var errResp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil || errResp["code"] != "handoff_empty" {
		t.Fatalf("expected code=handoff_empty, got %+v", errResp)
	}
}

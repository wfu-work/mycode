package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

type submissionFailRunner struct{ calls int }

func (p *submissionFailRunner) Start(context.Context, agent.RunRequest, func(agent.Event)) (*agent.RunHandle, error) {
	p.calls++
	return nil, errors.New("simulated runner startup failure")
}

func TestSubmissionReplaySurvivesRestartAndLaunchFailure(t *testing.T) {
	binDir := t.TempDir()
	for _, bin := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(binDir, bin), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := t.TempDir()
	prefsPath := filepath.Join(dir, "preferences.json")
	if err := storage.SaveSettings(prefsPath, config.Preferences{Locale: "en", EnabledAgents: []string{"claude", "codex"}}); err != nil {
		t.Fatal(err)
	}
	runner := &submissionFailRunner{}
	open := func() *core.Engine {
		e, err := core.NewEngine(core.Options{PrefsPath: prefsPath, Runner: runner, DisableHookServer: true, DisableRegistryWatch: true})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	eng := open()
	auth, err := NewAuthStore(filepath.Join(dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "test")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(eng, auth)
	src, err := eng.CreateThread(context.Background(), core.CreateThreadInput{WorkspaceMode: "quick", Provider: "claude", Title: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	type response struct {
		ID         string          `json:"id"`
		Submission core.Submission `json:"submission"`
	}
	post := func(path string, data []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/v1/threads"+path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}
	ops := []struct {
		path  string
		code  int
		input any
	}{
		{"", 201, core.CreateThreadInput{RequestID: "same", WorkspaceMode: "quick", Provider: "claude", Prompt: "new task"}},
		{"/" + src.ID + "/handoff", 201, core.HandoffInput{RequestID: "same", Kind: "continue", TargetProvider: "codex", Instructions: "follow up"}},
		{"/" + src.ID + "/messages", 202, core.SendMessageInput{RequestID: "same", Text: "plain text"}},
		{"/" + src.ID + "/messages/attachments", 202, core.SendMessageInput{RequestID: "upload", Text: "test attachment", Attachments: []core.AttachmentUpload{{Name: "sample.txt", Data: []byte("synthetic input")}}}},
	}
	ids := make(map[string]string)
	for pass := 0; pass < 2; pass++ {
		for _, op := range ops {
			data, err := json.Marshal(op.input)
			if err != nil {
				t.Fatal(err)
			}
			results := make(chan *httptest.ResponseRecorder, 4)
			for range cap(results) {
				go func() { results <- post(op.path, data) }()
			}
			originals := 0
			for range cap(results) {
				w := <-results
				var got response
				if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != op.code || got.ID == "" || got.Submission.ThreadID == "" || got.Submission.RunID == "" || got.Submission.State != "start_failed" {
					t.Errorf("%s pass %d: HTTP %d %s", op.path, pass, w.Code, w.Body.String())
					continue
				}
				if !got.Submission.Replayed {
					originals++
				}
				identity := got.ID + "/" + got.Submission.ThreadID + "/" + got.Submission.RunID
				if old, ok := ids[op.path]; ok && old != identity {
					t.Errorf("duplicate: %s vs %s", old, identity)
				}
				ids[op.path] = identity
			}
			if originals != 1-pass {
				t.Errorf("%s pass %d original responses=%d", op.path, pass, originals)
			}
		}
		if pass == 0 {
			if err := eng.Close(); err != nil {
				t.Fatal(err)
			}
			eng = open()
			srv = NewServer(eng, auth)
		}
	}
	defer eng.Close()
	_, other, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "second")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		token string
		code  int
	}{{token, 200}, {other, 404}, {"", 401}} {
		req := httptest.NewRequest("GET", "/api/v1/submissions/message/same", nil)
		req.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != tc.code || w.Code == 200 && (!bytes.Contains(w.Body.Bytes(), []byte("start_failed")) || bytes.Contains(w.Body.Bytes(), []byte("plain text"))) {
			t.Fatalf("receipt %d: %s", w.Code, w.Body.String())
		}
	}
	if w := post("", []byte(`{"request_id":"same","prompt":"different"}`)); w.Code != 409 || !bytes.Contains(w.Body.Bytes(), []byte("request_conflict")) {
		t.Errorf("conflict: %d %s", w.Code, w.Body.String())
	}
	var users, failed int
	for _, summary := range eng.Snapshot().Threads {
		detail, err := eng.ThreadByID(summary.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range detail.Messages {
			if m.Role == "user" {
				users++
			}
			if m.Outcome == "failed" {
				failed++
			}
		}
	}
	if len(eng.Snapshot().Threads) != 3 || users != 4 || failed != 4 || runner.calls != 4 {
		t.Fatalf("after restart: threads=%d user_messages=%d failed_replies=%d launches=%d", len(eng.Snapshot().Threads), users, failed, runner.calls)
	}
}

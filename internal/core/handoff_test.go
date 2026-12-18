package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/git"
	"mycode/internal/storage"
)

type handoffCaptureRunner struct {
	mu       sync.Mutex
	requests []agent.RunRequest
	done     chan struct{}
}

func (r *handoffCaptureRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	r.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		onEvent(agent.Event{Kind: agent.EventText, Text: "received handoff"})
		onEvent(agent.Event{Kind: agent.EventDone})
		if r.done != nil {
			select {
			case <-r.done:
			default:
				close(r.done)
			}
		}
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func newHandoffTestEngine(t *testing.T, runner agent.Runner) *Engine {
	t.Helper()
	binDir := t.TempDir()
	for _, bin := range []string{"claude", "codex"} {
		path := filepath.Join(binDir, bin)
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("write fake cli %s: %v", bin, err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	if err := storage.SaveSettings(prefsPath, config.Preferences{
		Locale:        "en",
		EnabledAgents: []string{"claude", "codex"},
	}); err != nil {
		t.Fatalf("save prefs: %v", err)
	}
	eng, err := NewEngine(Options{
		PrefsPath:            prefsPath,
		Runner:               runner,
		DisableHookServer:    true,
		DisableRegistryWatch: true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return eng
}

func initHandoffGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc hello() string { return \"old\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "initial")
	return dir
}

func TestBuildHandoffPatchFiltersSecretsAddedAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("line1\nline2-new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("SECRET=123\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "added.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	changes := []git.FileChange{
		{Path: "app.go", ChangeKind: "M", OldContent: "line1\nline2\n", NewContent: "line1\nline2-new\n"},
		{Path: ".env", ChangeKind: "M", OldContent: "SECRET=old\n", NewContent: "SECRET=123\n"},
		{Path: "added.go", ChangeKind: "A", OldContent: "", NewContent: "package main\n"},
	}

	patchNoAdded, partial := BuildHandoffPatch(dir, changes, false, false)
	if !partial {
		t.Fatalf("expected partial=true due to omitted .env")
	}
	if !strings.Contains(patchNoAdded, "@@ ") || !strings.Contains(patchNoAdded, "+line2-new") {
		t.Fatalf("expected unified patch for app.go, got:\n%s", patchNoAdded)
	}
	if strings.Contains(patchNoAdded, "SECRET=123") {
		t.Fatalf("secret leaked into patch:\n%s", patchNoAdded)
	}
	if strings.Contains(patchNoAdded, "added.go") {
		t.Fatalf("added file should be excluded when includeAdded=false:\n%s", patchNoAdded)
	}

	patchWithAdded, _ := BuildHandoffPatch(dir, changes, true, false)
	if !strings.Contains(patchWithAdded, "+++ b/added.go") {
		t.Fatalf("expected added.go when includeAdded=true:\n%s", patchWithAdded)
	}
}

func TestEngineHandoffContinueAndExtendedSnapshot(t *testing.T) {
	runner := &handoffCaptureRunner{done: make(chan struct{})}
	eng := newHandoffTestEngine(t, runner)

	src, err := eng.CreateThread(context.Background(), CreateThreadInput{
		WorkspaceMode: "quick",
		Provider:      "claude",
		Title:         "Refactor auth",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}

	longMiddle := strings.Repeat("middle-detail-", 800)
	eng.mu.Lock()
	th := eng.findThreadLocked(src.ID)
	th.Messages = []Message{
		{ID: "u1", Role: "user", Text: "Initial request: " + longMiddle + " closing constraint", SentAt: time.Now().UTC()},
		{ID: "a1", Role: "assistant", Text: "Completed analysis and found root cause in token parser.", SentAt: time.Now().UTC()},
	}
	eng.mu.Unlock()

	preview, err := eng.PreviewHandoff(context.Background(), src.ID, HandoffPreviewInput{
		Kind:            HandoffKindContinue,
		ExtendedHistory: true,
		Instructions:    "Finish unit tests",
	})
	if err != nil {
		t.Fatalf("PreviewHandoff: %v", err)
	}
	if preview.TargetProvider != "codex" {
		t.Fatalf("expected default target codex, got %q", preview.TargetProvider)
	}
	if !strings.Contains(preview.PreviewText, "Finish unit tests") {
		t.Fatalf("expected instructions in preview, got:\n%s", preview.PreviewText)
	}
	if !strings.Contains(preview.PreviewSnapshot, "middle-detail-") {
		t.Fatalf("expected omitted middle in extended snapshot, got %q", preview.PreviewSnapshot)
	}

	created, err := eng.CreateHandoff(context.Background(), src.ID, HandoffInput{
		Kind:            HandoffKindContinue,
		TargetProvider:  "codex",
		ExtendedHistory: true,
		Instructions:    "Finish unit tests",
	})
	if err != nil {
		t.Fatalf("CreateHandoff: %v", err)
	}
	if created.ID == src.ID || created.Provider != "codex" || created.HandoffSource != src.ID {
		t.Fatalf("unexpected handoff thread: %+v", created)
	}
	if len(created.Messages) == 0 || created.Messages[0].HandoffFrom != "claude" || created.Messages[0].HandoffTo != "codex" || created.Messages[0].Text != "Finish unit tests" {
		t.Fatalf("unexpected handoff user message: %+v", created.Messages)
	}

	select {
	case <-runner.done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for runner")
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.requests) != 1 {
		t.Fatalf("expected 1 run request, got %d", len(runner.requests))
	}
	req := runner.requests[0]
	if !strings.Contains(req.Prompt, "Finish unit tests") || !strings.Contains(req.HandoffSnapshot, "middle-detail-") {
		t.Fatalf("expected handoff prompt and snapshot forwarded to agent: prompt=%q snapLen=%d", req.Prompt, len(req.HandoffSnapshot))
	}
}

func TestEngineHandoffReviewReadOnlyAndEmptyValidation(t *testing.T) {
	runner := &handoffCaptureRunner{done: make(chan struct{})}
	eng := newHandoffTestEngine(t, runner)
	repoDir := initHandoffGitRepo(t)

	repo, err := eng.RegisterRepo(context.Background(), repoDir)
	if err != nil {
		t.Fatalf("RegisterRepo: %v", err)
	}
	src, err := eng.CreateThread(context.Background(), CreateThreadInput{
		RepoName:      repo.Name,
		WorkspaceMode: "main",
		Provider:      "claude",
		Title:         "Fix greeting",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}

	// Empty diff must fail with ErrHandoffEmpty.
	if _, err := eng.CreateHandoff(context.Background(), src.ID, HandoffInput{
		Kind:           HandoffKindReview,
		TargetProvider: "codex",
		Goal:           "Fix greeting",
	}); !errors.Is(err, ErrHandoffEmpty) {
		t.Fatalf("expected ErrHandoffEmpty on clean repo, got %v", err)
	}

	// Modify tracked file and verify Codex review uses read-only permission mode.
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n\nfunc hello() string { return \"new\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	preview, err := eng.PreviewHandoff(context.Background(), src.ID, HandoffPreviewInput{
		Kind:           HandoffKindReview,
		TargetProvider: "codex",
	})
	if err != nil {
		t.Fatalf("PreviewHandoff review: %v", err)
	}
	if !preview.HasChanges || !preview.ReadOnly || preview.PermissionMode != agent.ModeCodexReadOnly {
		t.Fatalf("unexpected review preview: %+v", preview)
	}

	if preview.PreviewID == "" {
		t.Fatal("missing preview id")
	}
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n// changed after preview\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CreateHandoff(t.Context(), src.ID, HandoffInput{Kind: HandoffKindReview, TargetProvider: "codex", PreviewID: preview.PreviewID}); !errors.Is(err, ErrPreviewChanged) {
		t.Fatalf("changed patch: %v", err)
	}
	if len(eng.Snapshot().Threads) != 1 {
		t.Fatal("stale preview created a thread")
	}
	preview, err = eng.PreviewHandoff(t.Context(), src.ID, HandoffPreviewInput{Kind: HandoffKindReview, TargetProvider: "codex", Goal: "Fix greeting"})
	if err != nil {
		t.Fatal(err)
	}
	created, err := eng.CreateHandoff(context.Background(), src.ID, HandoffInput{
		PreviewID:      preview.PreviewID,
		Kind:           HandoffKindReview,
		TargetProvider: "codex",
		Goal:           "Fix greeting",
	})
	if err != nil {
		t.Fatalf("CreateHandoff review: %v", err)
	}
	if created.PermissionMode != agent.ModeCodexReadOnly || created.HandoffSource != src.ID || created.WorktreePath != src.WorktreePath {
		t.Fatalf("unexpected review thread: %+v", created)
	}
	if !strings.Contains(created.Title, "Review changes") {
		t.Fatalf("expected Review prefix in title, got %q", created.Title)
	}
}

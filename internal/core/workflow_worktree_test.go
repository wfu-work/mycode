package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"mycode/internal/agent"
	"mycode/internal/core/workflow"
)

func TestWorkflowWorktreeHostProtectsSessionAndTranscript(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	repo := t.TempDir()
	initTempGitRepo(t, repo)
	runner := funcRunner{func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		emit(agent.Event{Kind: agent.EventText, Text: "test summary"})
		emit(agent.Event{Kind: agent.EventDone})
		done := make(chan struct{})
		close(done)
		return agent.NewRunHandle(nil, done), nil
	}}
	opts := Options{Runner: runner, PrefsPath: filepath.Join(t.TempDir(), "prefs.json"), DisableHookServer: true}
	e, err := NewEngine(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e != nil {
			e.Close()
		}
	})
	ctx := t.Context()
	r, err := e.RegisterRepo(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Workflows().Start(ctx, workflow.Spec{RepoID: r.ID, Nodes: []workflow.Node{{ID: "a", Provider: "codex", Prompt: "check"}}})
	if err != nil {
		t.Fatal(err)
	}
	end := waitForGraph(t, e, g.ID)
	id := end.Nodes[0].ThreadID
	th, err := e.ThreadByID(id)
	if err != nil {
		t.Fatal(err)
	}
	bad := th
	bad.Branch = "feat/not-a-workflow"
	if _, err := e.Workflows().ResolveWorkflowTree(g.ID, "a", r, bad, "cleanup"); !errors.Is(err, ErrWorkflowInvalid) {
		t.Fatal("accepted unrelated branch", err)
	}
	if _, err := e.WorkflowWorktree(ctx, g.ID, "other", WorkflowTreeRequest{Action: "review"}); !errors.Is(err, ErrWorkflowNotFound) {
		t.Fatal("wrong node", err)
	}
	result, err := e.WorkflowWorktree(ctx, g.ID, "a", WorkflowTreeRequest{Action: "review"})
	if err != nil || result.Branch != th.Branch || result.Commits != 0 {
		t.Fatalf("review %+v: %v", result, err)
	}
	in := WorkflowTreeRequest{Action: "cleanup", Head: result.Head, Target: result.Target}
	release, ok := e.BeginWorktreeRemoval(th.WorktreePath)
	if !ok {
		t.Fatal("worktree remained locked")
	}
	if _, err := e.WorkflowWorktree(ctx, g.ID, "a", in); !errors.Is(err, ErrWorktreeBusy) {
		t.Fatal("concurrent deletion", err)
	}
	release()
	if _, err := e.WorkflowWorktree(ctx, g.ID, "a", in); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(th.WorktreePath); !os.IsNotExist(err) {
		t.Fatal("worktree still present")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(opts)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.ThreadByID(id)
	if err != nil || got.Workspace != "quick" || got.RepoID != "" || got.WorktreePath != "" || len(got.Messages) == 0 || len(got.Messages) != len(th.Messages) || got.Messages[len(got.Messages)-1].Text != "test summary" {
		t.Fatalf("lost transcript: %+v %v", got, err)
	}
}

func TestWorkflowDesktopSettingsSurviveQueuedRecovery(t *testing.T) {
	home, repo, trees := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("MYCODE_HOME", home)
	initTempGitRepo(t, repo)
	p := make(workflowProbes, 4)
	path := filepath.Join(home, "preferences.json")
	e := p.open(t, path)
	defer func() { e.Close() }()
	project, err := e.RegisterRepo(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.Workflows().Start(t.Context(), workflow.Spec{Nodes: []workflow.Node{{ID: "busy", Provider: "codex", Prompt: "hold"}}})
	if err != nil {
		t.Fatal(err)
	}
	p.next(t)
	spec := workflow.Spec{RepoID: project.ID, Nodes: []workflow.Node{{ID: "build", Provider: "codex", Prompt: "inspect"}}}
	settings := WorkflowDesktopSettings{WorktreeRoot: trees, Modes: map[string]string{"codex": "read-only"}}
	if _, err := e.Workflows().StartDesktop(t.Context(), spec, WorkflowDesktopSettings{}); !errors.Is(err, ErrWorkflowInvalid) {
		t.Fatalf("missing permission accepted %v", err)
	}
	g, err := e.Workflows().StartDesktop(t.Context(), spec, settings)
	if err != nil {
		t.Fatal(err)
	}
	settings.Modes["codex"] = "workspace-write"
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e = p.open(t, path)
	if _, err = e.Workflows().Resume(t.Context(), g.ID); err != nil {
		t.Fatal(err)
	}
	turn := p.next(t)
	if turn.req.Mode != agent.ModeCodexReadOnly || filepath.Dir(filepath.Dir(turn.req.WorktreePath)) != trees {
		t.Fatalf("lost original permission or worktree root: %q, %q", turn.req.Mode, turn.req.WorktreePath)
	}
	turn.emit(agent.Event{Kind: agent.EventDone})
	end := waitForGraph(t, e, g.ID)
	if end.Nodes[0].Attempts != 1 || end.ResumeAvailable {
		t.Fatalf("unexpected restored execution: %+v", end)
	}
}

func TestWorkflowWorktreeCleanupIgnoresMirrorOnlyError(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	repo := t.TempDir()
	initTempGitRepo(t, repo)
	runner := funcRunner{func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		emit(agent.Event{Kind: agent.EventText, Text: "done"})
		emit(agent.Event{Kind: agent.EventDone})
		done := make(chan struct{})
		close(done)
		return agent.NewRunHandle(nil, done), nil
	}}
	prefsPath := filepath.Join(t.TempDir(), "prefs.json")
	e, err := NewEngine(Options{Runner: runner, PrefsPath: prefsPath, DisableHookServer: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := t.Context()
	r, err := e.RegisterRepo(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Workflows().Start(ctx, workflow.Spec{RepoID: r.ID, Nodes: []workflow.Node{{ID: "a", Provider: "codex", Prompt: "check"}}})
	if err != nil {
		t.Fatal(err)
	}
	end := waitForGraph(t, e, g.ID)
	result, err := e.WorkflowWorktree(ctx, g.ID, "a", WorkflowTreeRequest{Action: "review"})
	if err != nil {
		t.Fatal(err)
	}
	// Replace the legacy JSON mirror path with a directory so SQLite commits but mirror projection fails.
	_ = os.Remove(prefsPath)
	if err := os.Mkdir(prefsPath, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := e.WorkflowWorktree(ctx, g.ID, "a", WorkflowTreeRequest{Action: "cleanup", Head: result.Head, Target: result.Target}); err != nil {
		t.Fatalf("cleanup should succeed after SQLite commit despite mirror error, got %v", err)
	}
	got, err := e.ThreadByID(end.Nodes[0].ThreadID)
	if err != nil || got.Workspace != "quick" || got.WorktreePath != "" {
		t.Fatalf("cleanup did not persist quick state: %+v %v", got, err)
	}
}

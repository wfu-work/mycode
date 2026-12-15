package core

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"
)

func waitForGraph(t *testing.T, e *Engine, id string) workflow.Snapshot {
	t.Helper()
	cursor := e.Bus().Watch(nil)
	defer cursor.Close()
	deadline := time.After(8 * time.Second)
	for {
		g, err := e.Workflows().Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if !g.FinishedAt.IsZero() {
			return g
		}
		select {
		case <-cursor.Ready():
			cursor.Read()
		case <-deadline:
			t.Fatalf("graph stalled: %+v", g)
		}
	}
}

func TestWorkflowIsolatedWorktreesAndHistory(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "preferences.json")
	repo := t.TempDir()
	initTempGitRepo(t, repo)
	requests := make(chan agent.RunRequest, 4)
	runner := funcRunner{func(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		requests <- req
		emit(agent.Event{Kind: agent.EventText, Text: "private output"})
		emit(agent.Event{Kind: agent.EventDone})
		done := make(chan struct{})
		close(done)
		return agent.NewRunHandle(nil, done), nil
	}}
	opts := Options{PrefsPath: path, DisableHookServer: true, Runner: runner}
	e, err := NewEngine(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e != nil {
			e.Close()
		}
	})
	project, err := e.RegisterRepo(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	spec := workflow.Spec{RepoID: project.ID, Nodes: []workflow.Node{
		{ID: "a", Title: "shared title", Provider: "codex", Prompt: "private prompt A"},
		{ID: "b", Title: "shared title", Provider: "claude", Prompt: "private prompt B"},
	}}
	g, err := e.Workflows().Start(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	g.Nodes[0].ID = "mutated"
	end := waitForGraph(t, e, g.ID)
	if end.Status != task.Succeeded || end.Nodes[0].ID != "a" || len(requests) != 2 {
		t.Fatalf("graph: %+v", end)
	}
	first, second := <-requests, <-requests
	if first.WorktreePath == second.WorktreePath || first.Provider == second.Provider || first.ThreadID == second.ThreadID {
		t.Fatal("nodes shared a checkout, session or provider")
	}
	for _, req := range []agent.RunRequest{first, second} {
		if req.WorktreePath == repo || req.WorktreePath == "" {
			t.Fatalf("ran in original checkout: %q", req.WorktreePath)
		}
		if _, err := os.Stat(filepath.Join(req.WorktreePath, ".git")); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = nil
	data, err := os.ReadFile(path + ".workflows.json")
	if err != nil || bytes.Contains(data, []byte("private")) || bytes.Contains(data, []byte(repo)) {
		t.Fatal("missing history or leaked transcript/path", err)
	}
	restored, err := NewEngine(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if err := restored.Workflows().WaitReady(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := restored.Workflows().Get(g.ID)
	if err != nil || got.Status != task.Succeeded || got.Nodes[0].RunID != end.Nodes[0].RunID || len(requests) != 0 {
		t.Fatalf("unexpected restart: %+v, %v", got, err)
	}
}

func TestWorkflowHistoryRecoveryAndCorruption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history")
	g := workflow.Initial(workflow.Spec{Nodes: []workflow.Node{{ID: "a", Provider: "codex"}, {ID: "b", Provider: "codex", DependsOn: []string{"a"}}}})
	g.ID = "wf"
	g.Status = task.Running
	g.Nodes[0].Status = task.Waiting
	if err := saveWorkflows(path, []workflow.Snapshot{g}); err != nil {
		t.Fatal(err)
	}
	history, err := loadWorkflows(path)
	if err != nil || len(history) != 1 || history[0].Status != task.Interrupted || history[0].Nodes[0].Status != task.Interrupted || history[0].Nodes[1].Status != task.Skipped {
		t.Fatalf("incomplete history: %+v %v", history, err)
	}
	if err := saveWorkflows(path, []workflow.Snapshot{g, g}); err != nil {
		t.Fatal(err)
	}
	if _, err := loadWorkflows(path); err == nil {
		t.Fatal("duplicate workflow IDs accepted")
	}
	g.Nodes[1].ID = "a"
	if err := saveWorkflows(path, []workflow.Snapshot{g}); err != nil {
		t.Fatal(err)
	}
	if _, err := loadWorkflows(path); err == nil {
		t.Fatal("duplicate node IDs accepted")
	}
}

func TestWorkflowInvalidTargetsDoNotStart(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	e, err := NewEngine(Options{Runner: &capturingRunner{}, DisablePersist: true, DisableHookServer: true, DisableAutoLoad: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.SyncRepos([]Repo{{ID: "plain", Name: "folder", NonGit: true}, {ID: "git", Name: "name-only"}})
	for _, tc := range []struct{ repo, provider string }{{"missing", "codex"}, {"name-only", "codex"}, {"plain", "codex"}, {"", "not-installed-provider"}} {
		_, err := e.Workflows().Start(t.Context(), workflow.Spec{RepoID: tc.repo, Nodes: []workflow.Node{{ID: "a", Provider: tc.provider, Prompt: "sample"}}})
		if !errors.Is(err, ErrWorkflowInvalid) {
			t.Fatalf("targets %+v: %v", tc, err)
		}
	}
	if len(e.Workflows().List()) != 0 || len(e.threads) != 0 {
		t.Fatal("validation performed side effects")
	}
}

func TestWorkflowProfileSwitchRejectsLateUpdates(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	started := make(chan context.Context, 1)
	runner := funcRunner{func(ctx context.Context, _ agent.RunRequest, _ func(agent.Event)) (*agent.RunHandle, error) {
		started <- ctx
		done := make(chan struct{})
		context.AfterFunc(ctx, func() { close(done) })
		return agent.NewRunHandle(nil, done), nil
	}}
	e, err := NewEngine(Options{Runner: runner, DisableHookServer: true, DisablePersist: true, DisableAutoLoad: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := e.Workflows()
	g, err := s.Start(t.Context(), workflow.Spec{Nodes: []workflow.Node{{ID: "one", Prompt: "private", Provider: "codex"}}})
	if err != nil {
		t.Fatal(err)
	}
	var running context.Context
	select {
	case running = <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("no launch")
	}
	path := filepath.Join(t.TempDir(), "second.json")
	e.BindWorkflowHost(e, path)
	if err := s.WaitReady(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-running.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("old run not cancelled")
	}
	s.wg.Wait()
	if len(s.List()) != 0 {
		t.Fatal("previous profile visible")
	}
	if _, err := s.Get(g.ID); !errors.Is(err, ErrWorkflowNotFound) {
		t.Fatalf("late update: %v", err)
	}
	if _, err := os.Stat(path + ".workflows.json"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old run wrote into new profile")
	}
}

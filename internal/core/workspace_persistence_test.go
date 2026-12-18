package core

import (
	"errors"
	"testing"

	"mycode/internal/config"
	"mycode/internal/storage"
)

func TestStaleEngineRejectsChangesBeforeLaunchingAgent(t *testing.T) {
	path := t.TempDir() + "/preferences.json"
	p := config.DefaultPreferences()
	p.Threads = []config.SavedThread{{ID: "one", Workspace: "quick", Provider: "codex", Title: "original", Unread: true, Messages: []config.SavedMessage{{ID: "m1", Text: "keep"}}}}
	if err := storage.SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	runner := &capturingRunner{}
	eng, err := NewEngine(Options{PrefsPath: path, Runner: runner, DisableHookServer: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	p.WorkspaceRevision = 1
	if err := storage.SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	title := "stale"
	if _, err = eng.UpdateThread(t.Context(), "one", UpdateThreadInput{Title: &title}); !errors.Is(err, storage.ErrStale) {
		t.Fatalf("rename err: %v", err)
	}
	if _, err = eng.RegisterRepo(t.Context(), t.TempDir()); !errors.Is(err, storage.ErrStale) {
		t.Fatalf("register err: %v", err)
	}
	if len(eng.Repos()) != 0 {
		t.Fatal("retained unsaved repo")
	}
	if _, err = eng.SendMessage(t.Context(), "one", SendMessageInput{Text: "unsaved"}); !errors.Is(err, storage.ErrStale) {
		t.Fatalf("send err: %v", err)
	}
	if err = eng.DeleteThread(t.Context(), "one", false, false); !errors.Is(err, storage.ErrStale) {
		t.Fatalf("delete err: %v", err)
	}
	th, err := eng.ThreadByID("one")
	if err != nil || th.CustomTitle != "" || !th.Unread || th.Status != "ready" || len(th.Messages) != 1 || th.Messages[0].Text != "keep" {
		t.Fatalf("failed commit leaked into state: %+v, %v", th, err)
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.reqs) != 0 {
		t.Fatal("unsaved turn launched an agent")
	}
}

package mycodeui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/storage"
)

func TestStaleDesktopCannotReplaceNewStandaloneHistory(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	p, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ApplyPreferences(p, config.DefaultPreferences())
	a.SavePreferences()
	e, err := core.NewEngine(core.Options{PrefsPath: p, DisableHookServer: true, Runner: syntheticRemoteRunner{}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	_, _, stream, unsub := e.Bus().Subscribe(0)
	defer unsub()
	th, err := e.CreateThread(t.Context(), core.CreateThreadInput{WorkspaceMode: "quick", Provider: "codex", Prompt: "temporary message"})
	if err != nil {
		t.Fatal(err)
	}
	timeout := time.After(4 * time.Second)
wait:
	for {
		select {
		case event := <-stream:
			if event.Kind == "thread.finished" {
				break wait
			}
		case <-timeout:
			t.Fatal("mock turn not finished")
		}
	}
	before, err := config.Load(p)
	if err != nil || len(before.Threads) != 1 || !config.HasThreadMessagesFile(p, th.ID) {
		t.Fatalf("no fresh thread: %v", err)
	}
	a.ThemeMode = 1
	var saveErr error
	a.savePreferencesAfter(func(err error) { saveErr = err })
	if !errors.Is(saveErr, storage.ErrStale) {
		t.Fatalf("stale snapshot: %v", saveErr)
	}
	after, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}

	if len(after.Threads) != 1 || len(after.Threads[0].Messages) != len(before.Threads[0].Messages) || !config.HasThreadMessagesFile(p, th.ID) {
		t.Fatal("stale desktop replaced newer JSON")
	}
	db, err := storage.Load(p)
	if err != nil || db.WorkspaceRevision != after.WorkspaceRevision || len(db.Threads) != 1 || db.Threads[0].ID != th.ID {
		t.Fatalf("newer history lost: %v", err)
	}
}

func TestWorkspaceSaverOnlyCachesSuccessfulWrites(t *testing.T) {
	path := t.TempDir() + "/preferences.json"
	w := newWorkspaceSaver(path, 0)
	defer w.Close()
	p := config.DefaultPreferences()
	p.Threads = []config.SavedThread{{ID: "one"}, {ID: "one"}}
	msgs := storage.Transcripts{"one": {{ID: "message", Text: "retry"}}}
	if err := w.save(p, msgs); err == nil {
		t.Fatal("duplicate ID accepted")
	}
	p.Threads = p.Threads[:1]
	if err := w.save(p, msgs); err != nil {
		t.Fatal(err)
	}
	got, err := storage.Load(path)
	if err != nil || len(got.Threads) != 1 || len(got.Threads[0].Messages) != 1 || got.Threads[0].Messages[0].Text != "retry" {
		t.Fatalf("lost retry: %v", err)
	}
}

func TestOfflineWorktreeSurvivesDesktopMigration(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	p := config.DefaultPreferences()
	missing := t.TempDir() + "/unmounted"
	p.Repos = []config.SavedRepo{{ID: "repo", Name: "repo", Path: missing}}
	p.Threads = []config.SavedThread{{ID: "offline", RepoID: "repo", Workspace: "worktree", WorktreePath: missing, Messages: []config.SavedMessage{{ID: "msg", Text: "keep this"}}}}
	if err := config.Save(path, p); err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	a.ApplyPreferences(path, p)
	a.Close()
	for _, read := range []func(string) (config.Preferences, error){storage.Load, config.LoadLegacy} {
		got, err := read(path)
		if err != nil || len(got.Threads) != 1 || got.Threads[0].ID != "offline" || len(got.Threads[0].Messages) != 1 || got.Threads[0].Messages[0].Text != "keep this" {
			t.Fatalf("offline history disappeared: %v", err)
		}
	}
}

func TestLegacyLongHistoryRetainedAcrossTurnAndReload(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	p := config.DefaultPreferences()
	th := config.SavedThread{ID: "long", Workspace: "quick", Provider: "codex"}
	for i := 0; i < 100; i++ {
		th.Messages = append(th.Messages, config.SavedMessage{ID: fmt.Sprintf("msg-%d", i), Text: fmt.Sprintf("turn %d", i), IsUser: i%2 == 0})
	}
	p.Threads = []config.SavedThread{th}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	a.ApplyPreferences(path, p)
	first, err := storage.Load(path)
	if err != nil || len(first.Threads) != 1 || len(first.Threads[0].Messages) != 100 {
		a.Close()
		t.Fatalf("truncated initial migration: %v", err)
	}
	a.Threads[0].Messages = append(a.Threads[0].Messages, &Message{ID: "new", Text: "new turn"})
	a.Close()
	for _, read := range []func(string) (config.Preferences, error){storage.Load, config.LoadLegacy} {
		got, err := read(path)
		if err != nil || len(got.Threads) != 1 || len(got.Threads[0].Messages) != 101 || got.Threads[0].Messages[0].Text != "turn 0" || got.Threads[0].Messages[100].Text != "new turn" {
			t.Fatalf("truncated history after editing: %v", err)
		}
	}
}

func TestStaleDesktopRefusesLocalLaunch(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	p := config.DefaultPreferences()
	a.ApplyPreferences(path, p)
	a.SavePreferences()
	p, err = storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	a.NotifyError = false
	runner := make(scriptedTaskRunner, 1)
	a.SetRunner(runner)
	a.BackgroundRuns = false
	msg := &Message{ID: "reply"}
	th := &Thread{ID: "stale", Provider: ProviderCodex, Workspace: "quick", Messages: []*Message{msg}}
	a.Threads = []*Thread{th}
	a.testMu.Lock()
	a.launchAgentTurn(th, msg, "must not launch")
	done := th.RunHandle.Done()
	a.testMu.Unlock()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("unsaved launch did not release the reservation")
	}
	if len(runner) != 0 || th.RunHandle != nil || th.Status != StatusReady || msg.outcome != agent.TurnFailed || msg.lastError != a.t("reply.turnNotSaved") {
		t.Fatalf("launches=%d status=%v outcome=%q error=%q", len(runner), th.Status, msg.outcome, msg.lastError)
	}
}

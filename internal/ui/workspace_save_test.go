package mycodeui

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/storage"

	"github.com/egoist/mygo"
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
	before, err := storage.Load(p)
	if err != nil || len(before.Threads) != 1 {
		t.Fatalf("no fresh thread: %v", err)
	}
	a.ThemeMode = 1
	var saveErr error
	a.savePreferencesAfter(func(err error) { saveErr = err })
	if !errors.Is(saveErr, storage.ErrStale) {
		t.Fatalf("stale snapshot: %v", saveErr)
	}
	after, err := storage.Load(p)
	if err != nil {
		t.Fatal(err)
	}

	if len(after.Threads) != 1 || len(after.Threads[0].Messages) != len(before.Threads[0].Messages) {
		t.Fatal("stale desktop replaced newer history")
	}
	if after.WorkspaceRevision != before.WorkspaceRevision || after.Threads[0].ID != th.ID {
		t.Fatal("newer history lost")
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

func TestOfflineWorktreeSurvivesDesktopReload(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	p := config.DefaultPreferences()
	missing := t.TempDir() + "/unmounted"
	p.Repos = []config.SavedRepo{{ID: "repo", Name: "repo", Path: missing}}
	p.Threads = []config.SavedThread{{ID: "offline", RepoID: "repo", Workspace: "worktree", WorktreePath: missing, Messages: []config.SavedMessage{{ID: "msg", Text: "keep this"}}}}
	if err := storage.SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	p, err = storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	a.ApplyPreferences(path, p)
	a.Close()
	got, err := storage.Load(path)
	if err != nil || len(got.Threads) != 1 || got.Threads[0].ID != "offline" || len(got.Threads[0].Messages) != 1 || got.Threads[0].Messages[0].Text != "keep this" {
		t.Fatalf("offline history disappeared: %v", err)
	}
}

func TestLongHistoryRetainedAcrossTurnAndReload(t *testing.T) {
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
	if err := storage.SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	first, err := storage.Load(path)
	a.ApplyPreferences(path, first)
	if err != nil || len(first.Threads) != 1 || len(first.Threads[0].Messages) != 100 {
		a.Close()
		t.Fatalf("truncated initial history: %v", err)
	}
	a.Threads[0].Messages = append(a.Threads[0].Messages, &Message{ID: "new", Text: "new turn"})
	a.Close()
	got, err := storage.Load(path)
	if err != nil || len(got.Threads) != 1 || len(got.Threads[0].Messages) != 101 || got.Threads[0].Messages[0].Text != "turn 0" || got.Threads[0].Messages[100].Text != "new turn" {
		t.Fatalf("truncated history after editing: %v", err)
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

func TestIncrementalWorkspacePreservesNeighborsAndOrder(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	a.PrefsPath = path
	defer a.Close()
	a.Threads = nil
	for _, id := range []string{"a", "b", "c"} {
		a.Threads = append(a.Threads, &Thread{ID: id, Status: StatusReady, Workspace: WorkspaceQuick, Messages: []*Message{{ID: "user", IsUser: true, Text: id}}})
	}
	a.savePreferences()
	a.SetFontSize(config.DefaultFontSize + 1)
	b := a.Threads[1]
	b.Messages[0].Text = "updated"
	a.saveReply(b, b.Messages[0])
	check := func(ids string) {
		p, err := storage.Load(path)
		if err != nil || len(p.Threads) != len(ids) || p.FontSize != a.FontSize {
			t.Fatalf("load: %v %+v", err, p.Threads)
		}
		for i, th := range p.Threads {
			want := string(ids[i])
			if th.ID != want {
				t.Fatal("order", th.ID, want)
			}
			if want == "b" {
				want = "updated"
			}
			if len(th.Messages) != 1 || th.Messages[0].Text != want {
				t.Fatalf("message %s: %+v", th.ID, th.Messages)
			}
		}
	}
	check("abc")
	a.Threads[0], a.Threads[2] = a.Threads[2], a.Threads[0]
	a.SetFontSize(config.DefaultFontSize)
	check("cba")
	a.Threads = a.Threads[1:]
	a.saveReply(b, b.Messages[0])
	check("ba")
}

func TestCoalescedDeltaCarriesUncommittedIndex(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	a.PrefsPath = path
	defer a.Close()
	a.Threads = nil
	for _, id := range []string{"a", "b", "c"} {
		a.Threads = append(a.Threads, &Thread{ID: id, Status: StatusReady, Workspace: WorkspaceQuick, Messages: []*Message{{ID: "user", IsUser: true, Text: id}}})
	}
	a.Win = new(mygo.Window)
	started, release := make(chan struct{}), make(chan struct{})
	a.enqueuePersist(func() { close(started); <-release })
	<-started
	a.savePreferences()
	a.Threads[0].Messages[0].Text = "first edit"
	a.saveReply(a.Threads[0], a.Threads[0].Messages[0])
	a.Threads[1].Messages[0].Text = "second edit"
	a.saveReply(a.Threads[1], a.Threads[1].Messages[0])
	a.SetFontSize(config.DefaultFontSize + 1)
	close(release)
	a.persistWG.Wait()
	a.Win = nil
	p, err := storage.Load(path)
	if err != nil || len(p.Threads) != 3 || p.FontSize != a.FontSize {
		t.Fatalf("index: %+v %v", p.Threads, err)
	}
	for i, want := range []string{"first edit", "second edit", "c"} {
		if len(p.Threads[i].Messages) != 1 || p.Threads[i].Messages[0].Text != want {
			t.Fatalf("thread %d: %+v", i, p.Threads[i])
		}
	}
}

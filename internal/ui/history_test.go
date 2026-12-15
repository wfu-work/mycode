package mycodeui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/storage"

	"github.com/egoist/mygo"
)

func deferredTestProfile(t *testing.T) string {
	t.Helper()
	t.Setenv("MYCODE_HOME", t.TempDir())
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	p := config.DefaultPreferences()
	p.StartupBehavior = 0
	p.Threads = []config.SavedThread{
		{ID: "visible", Workspace: "quick", Provider: "codex"},
		{ID: "older", Workspace: "quick", Provider: "codex"},
	}
	p.ChatLayout = &config.SavedPane{Tabs: []config.SavedTab{{ThreadID: "visible"}, {ThreadID: "older"}}, Focused: true}
	th := &p.Threads[1]
	for i := 1; i <= 100; i++ {
		th.Messages = append(th.Messages, config.SavedMessage{ID: fmt.Sprintf("msg-%d", i), IsUser: i%2 != 0, Text: fmt.Sprintf("turn %d", i)})
	}
	th.Messages[1].Usage = &config.SavedUsage{TotalTokens: 42, ContextUsed: 33, ContextWindow: 2048}
	th.Messages[1].Tools = []config.SavedToolItem{{ID: "tool-1000", Kind: "command", Detail: strings.Repeat("x", 7500)}}
	if err := storage.SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	return path
}

func checkHistoryPages(t *testing.T, w core.Workspace) {
	t.Helper()
	for _, q := range []struct {
		before     string
		start, end int
	}{{"", 96, 100}, {"msg-95", 90, 94}, {"msg-23", 18, 22}, {"msg-5", 1, 4}, {"msg-1", 1, 0}, {"unknown", 1, 0}} {
		got, err := w.ThreadPage(t.Context(), "older", 5, q.before)
		if err != nil || got.TotalMessages != 100 || got.HasOlderMessages != (q.start > 1) || len(got.Messages) != q.end-q.start+1 {
			t.Fatalf("before %q: total=%d more=%v page=%d err=%v", q.before, got.TotalMessages, got.HasOlderMessages, len(got.Messages), err)
		}
		for i, m := range got.Messages {
			if m.ID != fmt.Sprintf("msg-%d", q.start+i) {
				t.Fatalf("before %q row %d: %q", q.before, i, m.ID)
			}
		}
	}
	full, err := w.ThreadByID("older")
	if err != nil || len(full.Messages) != 100 || full.ContextUsed != 33 || full.ContextWindow != 2048 {
		t.Fatalf("detail %d: %v", len(full.Messages), err)
	}
	task, err := w.ExecutionTask(t.Context(), "older")
	if err != nil || len(task.Runs) != 50 {
		t.Fatalf("runs %d: %v", len(task.Runs), err)
	}
}

func TestDeferredHistoryEngine(t *testing.T) {
	path := deferredTestProfile(t)
	e, err := core.NewEngine(core.Options{PrefsPath: path, DisableHookServer: true, Runner: syntheticRemoteRunner{}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	checkHistoryPages(t, e)
	snap := e.SessionSnapshot("older")
	if snap.Task == nil || len(snap.Task.Runs) != 50 {
		t.Fatal("plugin snapshot missing cold runs")
	}
	_, _, msgs := e.ExportWorkspace()
	if len(msgs["older"]) != 60 || msgs["older"][0].ID != "msg-41" {
		t.Fatal("legacy snapshot incomplete")
	}
}

func TestDeferredHistoryDesktop(t *testing.T) {
	for _, edit := range []bool{false, true} {
		t.Run(fmt.Sprint(edit), func(t *testing.T) {
			path := deferredTestProfile(t)
			p, err := storage.LoadStartup(path)
			if err != nil {
				t.Fatal(err)
			}
			a := NewApp()
			a.DisableLiveTerminal()
			defer a.Close()
			a.ApplyPreferences(path, p)
			th := a.threadByID("older")
			if th == nil || th.history == nil || len(th.Messages) != 8 || a.seq < 1000 {
				t.Fatal("incorrect startup projection")
			}
			usage := usageMessages(th)
			if len(usage) != 9 || usage[0].Usage == nil || usage[0].Usage.TotalTokens != 42 {
				t.Fatal("missing usage from older messages")
			}
			checkHistoryPages(t, &desktopRemoteAdapter{app: a})
			if th.history == nil {
				t.Fatal("remote read pinned full history")
			}
			a.SavePreferences()
			last := th.Messages[len(th.Messages)-1]
			if edit {
				last.Text = "unsaved edit"
			}
			pane := a.Panes[0]
			pane.ActiveTab = pane.threadTabIndex("older")
			a.focusPane(pane)
			if th.history != nil || len(th.Messages) != 100 || th.Messages[99] != last {
				t.Fatal("tab focus did not restore history while retaining live tail")
			}
			checkHistoryPages(t, &desktopRemoteAdapter{app: a})
			a.SavePreferences()
			for _, read := range []func(string) (config.Preferences, error){storage.Load, config.LoadLegacy} {
				saved, err := read(path)
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, thread := range saved.Threads {
					if thread.ID != "older" {
						continue
					}
					found = true
					if len(thread.Messages) != 100 || thread.Messages[99].Text != last.Text {
						t.Fatal("lost live tail or earlier history")
					}
					if !edit && (len(thread.Messages[1].Tools) != 1 || len(thread.Messages[1].Tools[0].Detail) != 7500) {
						t.Fatal("opening a tab rewrote imported tool details")
					}
				}
				if !found {
					t.Fatal("lost session")
				}
			}
		})
	}
}

func TestPersistenceCoalescingKeepsBarriers(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.Win = new(mygo.Window)
	defer func() { a.Win = nil }()
	started, release := make(chan struct{}), make(chan struct{})
	var order []int
	a.enqueuePersist(func() { close(started); <-release; order = append(order, 1) })
	<-started
	for i := 2; i <= 6; i++ {
		a.queuePersistence(persistJob{replaceable: i != 4, run: func() { order = append(order, i) }})
	}
	close(release)
	a.persistWG.Wait()
	if !slices.Equal(order, []int{1, 3, 4, 6}) {
		t.Fatalf("job order %v", order)
	}
}

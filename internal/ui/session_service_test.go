package mycodeui

import (
	"errors"
	"fmt"
	"mycode/internal/remote"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/storage"
)

func TestSessionServiceBothHosts(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	p := config.DefaultPreferences()
	p.StartupBehavior = 0
	p.ChatLayout = &config.SavedPane{Tabs: []config.SavedTab{{ThreadID: "visible"}, {ThreadID: "older"}}}
	cold := config.SavedThread{ID: "older", Provider: "codex", Workspace: "quick"}
	for i := range 20 {
		id := fmt.Sprintf("m-%d", i)
		cold.Messages = append(cold.Messages, config.SavedMessage{ID: id, Text: "visible text",
			Usage: &config.SavedUsage{TotalTokens: 2},
			Tools: []config.SavedToolItem{{ID: id + "r", Kind: "reasoning", Detail: "plan"}, {ID: id + "t", Kind: "command", Detail: "result"}},
		})
	}
	p.Threads = []config.SavedThread{{ID: "visible", Provider: "codex", Workspace: "quick"}, cold}
	if err := storage.SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	p, err = storage.LoadStartup(path)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ApplyPreferences(path, p)
	e, err := core.NewEngine(core.Options{PrefsPath: path, DisableHookServer: true, DisablePersist: true, Runner: syntheticRemoteRunner{}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	desktop := &desktopRemoteAdapter{app: a}
	for _, service := range []core.SessionService{desktop.Sessions(), e.Sessions()} {
		hits, err := service.Search(t.Context(), []string{"visible", "older"}, "VISIBLE")
		if err != nil || len(hits) != 1 || hits[0].ThreadID != "older" || hits[0].MessageID != "m-19" {
			t.Fatalf("search: %+v %v", hits, err)
		}
		for _, id := range []string{"m-0", "m-10", "m-19"} {
			th, err := service.MessageByID(t.Context(), "older", id)
			if err != nil || len(th.Messages) != 1 || th.Messages[0].ID != id || th.Messages[0].Text != "visible text" {
				t.Fatalf("lookup %q: %v %+v", id, err, th)
			}
		}
		if _, err := service.MessageByID(t.Context(), "visible", "m-0"); !errors.Is(err, core.ErrThreadNotFound) {
			t.Fatal("cross-session lookup", err)
		}
	}
	standalone, err := e.SessionSnapshotContext(t.Context(), "older")
	if err != nil {
		t.Fatal(err)
	}
	selected, err := a.SessionSnapshot(t.Context(), "older")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(selected.Steps, standalone.Steps) || !reflect.DeepEqual(selected.Task, standalone.Task) || len(selected.Steps) != 20 || selected.Task.Usage.TotalTokens != 40 {
		t.Fatal("desktop and headless snapshot disagree")
	}
	for _, step := range selected.Steps {
		if step.ThinkingBytes != 4 || step.ToolCount != 1 {
			t.Fatalf("activity lost: %+v", step)
		}
	}
	for _, w := range []core.Workspace{desktop, e} {
		task, err := w.ExecutionTask(t.Context(), "older")
		if err != nil || !reflect.DeepEqual(&task, selected.Task) {
			t.Fatalf("task differs from telemetry: %v", err)
		}
	}
	th := a.threadByID("older")
	if th.history == nil {
		t.Fatal("plugin read pinned cold history in the UI")
	}
	th.Files = []*DiffFile{newDiffFile("f", "f", "M", "a\n", "b\n")}
	detail, err := desktop.Sessions().Detail(t.Context(), th.ID, 1, "", true)
	if err != nil || len(detail.Diffs) != 1 || !detail.Diffs[0].Truncated || detail.Diffs[0].TotalLines == 0 || len(detail.Diffs[0].Lines) != 0 {
		t.Fatalf("diff metadata: %+v %v", detail.Diffs, err)
	}
	th.Files = nil
	pane := a.Panes[0]
	pane.ActiveTab = pane.threadTabIndex("older")
	a.focusPane(pane)
	if th.history != nil {
		t.Fatal("expected loaded history after focus")
	}
	visible := a.threadByID("visible")
	visible.Status = StatusRunning
	warm, err := a.SessionSnapshot(t.Context(), "missing")
	if err != nil || warm.ThreadID != "older" || warm.RunningThreads != 1 || !reflect.DeepEqual(selected.Steps, warm.Steps) || !reflect.DeepEqual(selected.Task, warm.Task) {
		t.Fatalf("warm session or fallback changed telemetry: %v", err)
	}
	visible.Status = StatusReady
	visible.IsDemo = true
	if _, err := desktop.ThreadByID("visible"); !errors.Is(err, core.ErrThreadNotFound) {
		t.Fatalf("remote demo detail: %v", err)
	}
	if _, err := desktop.ExecutionTask(t.Context(), "visible"); !errors.Is(err, core.ErrThreadNotFound) {
		t.Fatalf("remote demo task: %v", err)
	}
	visible.IsDemo = false
}

// Reading a small session must not allocate for an unrelated live transcript.
func BenchmarkSessionSnapshotDesktop(b *testing.B) {
	for _, n := range []int{10, 10000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			a := NewApp()
			a.DisableLiveTerminal()
			defer a.Close()
			th := &Thread{ID: "unrelated", Status: StatusRunning}
			for i := range n {
				th.Messages = append(th.Messages, &Message{ID: fmt.Sprint(i), Text: "Sample"})
			}
			a.Threads = []*Thread{th, {ID: "selected", Status: StatusReady, Messages: []*Message{{ID: "m", Text: "Sample"}}}}
			b.ReportAllocs()
			for b.Loop() {
				snap, err := a.SessionSnapshot(b.Context(), "selected")
				if err != nil || len(snap.Steps) != 1 || snap.RunningThreads != 1 {
					b.Fatal("incomplete session", err)
				}
			}
		})
	}
}

func TestProjectMemoryBothHosts(t *testing.T) {
	for _, desktop := range []bool{false, true} {
		t.Run(fmt.Sprintf("desktop=%t", desktop), func(t *testing.T) {
			t.Setenv("MYCODE_HOME", t.TempDir())
			path, err := config.DefaultPath()
			if err != nil {
				t.Fatal(err)
			}
			p := config.DefaultPreferences()
			p.Repos = []config.SavedRepo{{ID: "r1", Name: "test", Path: t.TempDir()}}
			if err := storage.SaveSettings(path, p); err != nil {
				t.Fatal(err)
			}
			p, err = storage.LoadStartup(path)
			if err != nil {
				t.Fatal(err)
			}
			var backend core.Workspace
			if desktop {
				a := NewApp()
				a.DisableLiveTerminal()
				defer a.Close()
				a.ApplyPreferences(path, p)
				backend = &desktopRemoteAdapter{app: a}
			} else {
				e, err := core.NewEngine(core.Options{PrefsPath: path, DisableHookServer: true, Runner: syntheticRemoteRunner{}})
				if err != nil {
					t.Fatal(err)
				}
				defer e.Close()
				backend = e
			}
			auth, err := remote.NewAuthStore(filepath.Join(t.TempDir(), "devices.json"))
			if err != nil {
				t.Fatal(err)
			}
			token := auth.MintEphemeralToken("test")
			server := remote.NewServer(backend, auth)
			call := func(method, route, body string, want int) string {
				t.Helper()
				req := httptest.NewRequest(method, "/api/v1/"+route, strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+token)
				rec := httptest.NewRecorder()
				server.ServeHTTP(rec, req)
				if rec.Code != want {
					t.Fatalf("%s %s: %d, %s", method, route, rec.Code, rec.Body.String())
				}
				return rec.Body.String()
			}
			const route = "repos/r1/memory"
			call("PUT", route, `{"text":"Use Go"}`, http.StatusBadRequest)
			call("PUT", route, `{"text":"Use Go","previous":""}`, 200)
			call("PUT", route, `{"text":"stale","previous":""}`, 409)
			if !strings.Contains(call("GET", route, "", 200), "Use Go") {
				t.Fatal("lost project note")
			}
			if strings.Contains(call("GET", "snapshot", "", 200), "Use Go") {
				t.Fatal("snapshot exposed note")
			}
			if saved, err := storage.Load(path); err != nil || len(saved.Repos) == 0 || saved.Repos[0].ProjectMemory != "Use Go" {
				t.Fatalf("memory did not reach disk: %v", err)
			}
			call("PUT", route, `{"text":"","previous":"Use Go"}`, 200)
			call("POST", "search", `{"query":"  "}`, 400)
			call("GET", "diagnostics", "", 200)
		})
	}
}

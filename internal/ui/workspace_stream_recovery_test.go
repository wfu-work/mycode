package mycodeui

import (
	"context"
	"errors"
	"image"
	"image/jpeg"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core"
	"mycode/internal/remote"
)

type streamTestHost struct {
	*remote.DesktopStreamClient
	desktop *App
	server  *httptest.Server
	bus     *core.EventBus
	id      string
}

func newStreamTestHost(t *testing.T, desktop bool) *streamTestHost {
	t.Helper()
	var backend core.Workspace
	var app *App
	reg := agent.NewProviderRegistry()
	provider := &scopedModelProvider{isolatedTestProvider: &isolatedTestProvider{desc: agent.ProviderDescriptor{
		ID: agent.ProviderCodex, Binary: "codex", Name: "Codex", BuiltIn: true,
		Permissions: agent.PermissionChoices(agent.ProviderCodex),
	}}}
	if err := reg.Register(provider); err != nil {
		t.Fatal(err)
	}
	if desktop {
		app = NewApp()
		app.DisableLiveTerminal()
		app.SetRegistry(reg)
		st, _ := provider.DetectCLI(t.Context(), nil)
		app.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderCodex: st}
		// Keep quota reads local and exercise a non-default display preference.
		app.quota.tracked = map[Provider]bool{ProviderCodex: true}
		app.quota.topBarWindowsSet = true
		app.quota.topBarWindows = []string{quotaPeriod5h}
		app.quota.topBarMetric = quotaMetricUsed
		app.quota.entries = map[Provider]*quotaEntry{
			ProviderCodex: {cliPath: st.Path, checkedAt: time.Now(), reading: agent.Quota{Windows: []agent.QuotaWindow{
				{Minutes: 10080, UsedPercent: 32},
				{Minutes: 300, UsedPercent: 83},
			}}},
		}
		t.Cleanup(app.Close)
		backend = &desktopRemoteAdapter{app: app}
	} else {
		eng, err := core.NewEngine(core.Options{Runner: syntheticRemoteRunner{}, Registry: reg, DisableAutoLoad: true, DisablePersist: true, DisableHookServer: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = eng.Close() })
		backend = eng
	}
	auth, err := remote.NewAuthStore(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(remote.NewServer(backend, auth))
	t.Cleanup(srv.Close)
	client := remote.NewDesktopStreamClient(srv.URL, auth.MintEphemeralToken("stream-test"))
	client.HTTP = srv.Client()
	var th core.Thread
	if err := client.Call(t.Context(), "thread.create", map[string]string{"workspace_mode": "quick", "provider": "codex", "title": "baseline"}, &th); err != nil {
		t.Fatal(err)
	}
	return &streamTestHost{client, app, srv, backend.Bus(), th.ID}
}

func TestWorkspaceStreamBothHosts(t *testing.T) {
	for _, host := range []string{"desktop", "headless"} {
		t.Run(host, func(t *testing.T) {
			t.Setenv("MYCODE_HOME", t.TempDir())
			h := newStreamTestHost(t, host == "desktop")
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			snap := make(chan core.Snapshot, 1)
			exit := make(chan error, 1)
			go func() { exit <- h.Subscribe(ctx, 0, func(s core.Snapshot) { snap <- s }, nil) }()
			var first core.Snapshot
			select {
			case first = <-snap:
			case err := <-exit:
				t.Fatalf("early exit: %v", err)
			case <-ctx.Done():
				t.Fatal("snapshot timeout")
			}
			if first.StreamID == "" || first.StreamID != h.bus.StreamID() || first.EventSeq == 0 || len(first.Threads) != 1 || first.Threads[0].ID != h.id {
				t.Fatalf("initial state: %+v", first.Threads)
			}
			h.server.CloseClientConnections()
			select {
			case <-exit:
			case <-ctx.Done():
				t.Fatal("disconnection stuck")
			}
			for range 300 {
				h.bus.Publish("message.delta", map[string]string{"thread_id": h.id})
			}
			last := h.bus.Publish("thread.finished", map[string]string{"thread_id": h.id})
			resume, stop := context.WithCancel(ctx)
			seq := first.EventSeq
			err := h.Subscribe(resume, seq, nil, func(e core.Event) {
				if e.Seq != seq+1 {
					t.Errorf("gap after %d: %d", seq, e.Seq)
				}
				seq = e.Seq
				if e.Seq == last.Seq {
					stop()
				}
			})
			stop()
			if !errors.Is(err, context.Canceled) || seq != last.Seq {
				t.Fatalf("reconnect seq=%d want=%d err=%v", seq, last.Seq, err)
			}
			for range 5001 {
				h.bus.Publish("message.delta", nil)
			}
			recovery, end := context.WithCancel(ctx)
			var restored core.Snapshot
			err = h.Subscribe(recovery, seq, func(s core.Snapshot) { restored = s; end() }, nil)
			end()
			if !errors.Is(err, context.Canceled) || restored.EventSeq != h.bus.Seq() || len(restored.Threads) != 1 {
				t.Fatalf("overflow recovery at %d: %v", restored.EventSeq, err)
			}
		})
	}
}

// Optional integration run with an adjacent Android checkout and cached Gradle
// dependencies. Both real hosts stay on loopback and only expose disposable tokens.
func TestAndroidWorkspaceLoopback(t *testing.T) {
	project := os.Getenv("MYCODE_ANDROID_PROJECT")
	if project == "" {
		t.Skip("set MYCODE_ANDROID_PROJECT to the Android project directory")
	}
	t.Setenv("MYCODE_HOME", t.TempDir())
	var hosts []*streamTestHost
	var urls []string
	for _, desktop := range []bool{true, false} {
		h := newStreamTestHost(t, desktop)
		if desktop {
			frame := "br-" + strings.Repeat("f", 64)
			path := agent.BrowserFramePath(frame)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := jpeg.Encode(f, image.NewRGBA(image.Rect(0, 0, 24, 12)), nil); err != nil {
				t.Fatal(err)
			}
			f.Close()
			th := h.desktop.threadByID(h.id)
			th.Messages = []*Message{{ID: "browser-turn", Tools: &ToolCallGroup{Items: []*ToolCallItem{
				{ID: "view", Kind: "mcp", Action: agent.ToolActionMCP, Browser: &agent.BrowserActivity{Action: "open", Scope: "owned", Frame: frame}},
				{ID: "scroll", Kind: "mcp", Action: agent.ToolActionMCP, Browser: &agent.BrowserActivity{Action: "scroll", Scope: "owned"}},
			}}}}
		}
		hosts = append(hosts, h)
		urls = append(urls, h.BaseURL+" "+h.Token)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "./gradlew", "testDebugUnitTest", "--tests", "*WorkspaceHostLoopbackTest", "--offline", "--no-configuration-cache", "--max-workers=3", "--rerun")
	cmd.Dir = project
	cmd.Env = append(os.Environ(), "MYCODE_TEST_WORKSPACES="+strings.Join(urls, ","))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Android SSE: %v\n%s", err, out)
	}
	for _, h := range hosts {
		var th core.Thread
		if err := h.Call(ctx, "thread.get", map[string]string{"id": h.id}, &th); err != nil || th.Title != "after reconnect" {
			t.Fatalf("desktop did not converge: title=%q error=%v", th.Title, err)
		}
	}
}

// Exercise the Android production HTTP and SSE clients with both host adapters.
// Each isolated runner stays live until the phone cancels its workflow.
func TestAndroidWorkflowLoopback(t *testing.T) {
	project := os.Getenv("MYCODE_ANDROID_PROJECT")
	if project == "" {
		t.Skip("set MYCODE_ANDROID_PROJECT to the Android project directory")
	}
	var urls []string
	var hosts []core.Workspace
	for _, host := range []string{"desktop", "headless"} {
		w := taskTestWorkspace(t, host, make(scriptedTaskRunner, 2))
		auth, err := remote.NewAuthStore("")
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(remote.NewServer(w, auth))
		t.Cleanup(srv.Close)
		hosts = append(hosts, w)
		urls = append(urls, srv.URL+" "+auth.MintEphemeralToken("workflow-test"))
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "./gradlew", "testDebugUnitTest", "--tests", "*WorkflowHostLoopbackTest", "--offline", "--no-configuration-cache", "--max-workers=2", "--rerun")
	cmd.Dir = project
	cmd.Env = append(os.Environ(), "MYCODE_TEST_WORKFLOWS="+strings.Join(urls, ","))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Android workflow controls: %v\n%s", err, out)
	}
	for _, h := range hosts {
		runs := h.(core.WorkflowBackend).Workflows().List()
		if len(runs) != 1 || runs[0].Status != "cancelled" || runs[0].Paused || runs[0].Nodes[0].Attempts != 1 {
			t.Fatalf("host did not converge: %+v", runs)
		}
	}
}

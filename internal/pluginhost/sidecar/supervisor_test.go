package sidecar

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

// TestSidecarHelperProcess acts as a synthetic cross-platform sidecar binary
// when invoked by supervisor tests with MYCODE_SIDECAR_HELPER=1.
func TestSidecarHelperProcess(t *testing.T) {
	if os.Getenv("MYCODE_SIDECAR_HELPER") != "1" {
		return
	}
	mode := os.Getenv("MYCODE_SIDECAR_MODE")
	if mode == "crash_immediate" {
		os.Exit(2)
	}

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	enc := json.NewEncoder(os.Stdout)
	var writeMu sync.Mutex
	send := func(msg RPCMessage) {
		writeMu.Lock()
		defer writeMu.Unlock()
		msg.JSONRPC = "2.0"
		_ = enc.Encode(msg)
	}

	revCh := make(chan RPCMessage, 8)
	for sc.Scan() {
		var msg RPCMessage
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		if msg.Method == "" {
			revCh <- msg
			continue
		}
		switch msg.Method {
		case "plugin.init":
			if mode == "slow_init" {
				time.Sleep(150 * time.Millisecond)
			}
			send(RPCMessage{ID: msg.ID, Result: json.RawMessage(`{"ok":true}`)})
		case "plugin.health":
			send(RPCMessage{ID: msg.ID, Result: json.RawMessage(`{"ok":true}`)})
		case "plugin.shutdown":
			os.Exit(0)
		case "workspace.hook":
			var req plugin.HookRequest
			_ = json.Unmarshal(msg.Params, &req)
			dec := plugin.HookDecision{Allow: true}
			if req.ToolCommand == "crash_now" {
				os.Exit(3)
			}
			if req.ToolCommand == "deny_me" {
				dec = plugin.HookDecision{Allow: false, BlockCode: "SIDECAR_BLOCK", BlockReason: "blocked by test"}
			}
			b, _ := json.Marshal(dec)
			send(RPCMessage{ID: msg.ID, Result: b})
		case "test.kv_roundtrip":
			// Reverse RPC runs asynchronously so the stdin scan loop can read the host's reply.
			reqID := msg.ID
			go func() {
				send(RPCMessage{
					ID:     json.RawMessage(`"rev-1"`),
					Method: "host.kv.put",
					Params: json.RawMessage(`{"collection":"c","key":"k","value":"ImhlbGxvIg=="}`),
				})
				reply := <-revCh
				if reply.Error != nil {
					send(RPCMessage{ID: reqID, Error: reply.Error})
					return
				}
				send(RPCMessage{ID: reqID, Result: reply.Result})
			}()
		case "test.env":
			envMap := make(map[string]string)
			for _, e := range os.Environ() {
				for i := 0; i < len(e); i++ {
					if e[i] == '=' {
						envMap[e[:i]] = e[i+1:]
						break
					}
				}
			}
			b, _ := json.Marshal(envMap)
			send(RPCMessage{ID: msg.ID, Result: b})
		case "test.stream":
			var p struct {
				StreamID string `json:"stream_id"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			for i := 1; i <= 3; i++ {
				payload, _ := json.Marshal(map[string]any{"seq": i})
				params, _ := json.Marshal(map[string]any{"stream_id": p.StreamID, "payload": json.RawMessage(payload)})
				send(RPCMessage{Method: "agent.event", Params: params})
			}
			send(RPCMessage{ID: msg.ID, Result: json.RawMessage(`{"done":true}`)})
		default:
			send(RPCMessage{ID: msg.ID, Error: &RPCError{Code: CodeMethodNotFound, Message: "unknown method"}})
		}
	}
	os.Exit(0)
}

type fakeCallbacks struct {
	mu sync.Mutex
	kv map[string][]byte
}

func (f *fakeCallbacks) KVGet(_ context.Context, pluginID, col, key string) ([]byte, int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.kv[pluginID+"/"+col+"/"+key]
	return v, 1, ok, nil
}
func (f *fakeCallbacks) KVPut(_ context.Context, pluginID, col, key string, val []byte, _ *int64, _ time.Duration) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.kv == nil {
		f.kv = map[string][]byte{}
	}
	f.kv[pluginID+"/"+col+"/"+key] = append([]byte(nil), val...)
	return 1, nil
}
func (f *fakeCallbacks) KVDelete(context.Context, string, string, string) error          { return nil }
func (f *fakeCallbacks) Notify(context.Context, string, string, string, sdui.Tone) error { return nil }
func (f *fakeCallbacks) WorkspaceInfo(context.Context, string) (*plugin.WorkspaceSnapshot, error) {
	return &plugin.WorkspaceSnapshot{}, nil
}
func (f *fakeCallbacks) SessionInfo(context.Context, string, string) (*plugin.SessionSnapshot, error) {
	return &plugin.SessionSnapshot{}, nil
}
func (f *fakeCallbacks) ListLiveSessions(context.Context, string) (*plugin.LiveSessionsSnapshot, error) {
	return &plugin.LiveSessionsSnapshot{}, nil
}
func (f *fakeCallbacks) ReadWorkspaceFile(context.Context, string, string, string, int64) ([]byte, error) {
	return nil, plugin.ErrNotFound
}
func (f *fakeCallbacks) ListWorkspaceDir(context.Context, string, string, string) ([]plugin.WorkspaceDirEntry, error) {
	return nil, nil
}
func (f *fakeCallbacks) RemoteBridgeEndpoint(context.Context, string) (*plugin.RemoteBridgeEndpoint, error) {
	return &plugin.RemoteBridgeEndpoint{BaseURL: "http://127.0.0.1:19999", Token: "test-internal"}, nil
}
func (f *fakeCallbacks) TaskDispatch(_ context.Context, _ string, _ plugin.TaskDispatchRequest) (*plugin.TaskDispatchResult, error) {
	return &plugin.TaskDispatchResult{ThreadID: "th-dispatched-1"}, nil
}

func helperSpec(id string, mode string, perms []plugin.Permission) ProcessSpec {
	return ProcessSpec{
		PluginID:           id,
		Command:            os.Args[0],
		Args:               []string{"-test.run=^TestSidecarHelperProcess$"},
		Env:                []string{"MYCODE_SIDECAR_HELPER=1", "MYCODE_SIDECAR_MODE=" + mode},
		GrantedPermissions: perms,
	}
}

func TestSupervisorHandshakeLazyReverseRPCAndStream(t *testing.T) {
	ctx := context.Background()
	cb := &fakeCallbacks{}
	sup := NewSupervisor(Config{
		ReadinessTimeout: 5 * time.Second,
		DrainTimeout:     2 * time.Second,
		Callbacks:        cb,
	})
	defer sup.StopAll(ctx)

	// Register lazy -> starts in StateSleeping without PID.
	proc := sup.RegisterLazy(ctx, helperSpec("lazy-plug", "ok", []plugin.Permission{plugin.PermWorkspaceHook, plugin.PermKVStorage}))
	if proc.State() != plugin.StateSleeping {
		t.Fatalf("expected StateSleeping, got %s", proc.State())
	}

	// First call wakes process automatically.
	dec, err := proc.EvaluateHook(ctx, plugin.HookRequest{Stage: plugin.HookPreToolUse, ToolCommand: "deny_me"})
	if err != nil {
		t.Fatalf("EvaluateHook: %v", err)
	}
	if dec.Allow || dec.BlockCode != "SIDECAR_BLOCK" {
		t.Fatalf("unexpected decision: %+v", dec)
	}
	if proc.State() != plugin.StateRunning || proc.Metrics().PID == 0 {
		t.Fatalf("expected StateRunning with PID, got state=%s pid=%d", proc.State(), proc.Metrics().PID)
	}

	// Reverse RPC KV put succeeds when granted.
	var kvRes map[string]any
	if err := proc.Call(ctx, "test.kv_roundtrip", map[string]any{}, &kvRes); err != nil {
		t.Fatalf("reverse kv call failed: %v", err)
	}
	if string(cb.kv["lazy-plug/c/k"]) != `"hello"` {
		t.Fatalf("expected stored KV value, got %q", string(cb.kv["lazy-plug/c/k"]))
	}

	// Revoking PermKVStorage immediately blocks reverse RPC.
	proc.UpdatePolicy([]plugin.Permission{plugin.PermWorkspaceHook}, nil)
	if err := proc.Call(ctx, "test.kv_roundtrip", map[string]any{}, &kvRes); err == nil {
		t.Fatal("expected permission denied after revoking kv.storage")
	}

	// Streaming frames arrive in order.
	var seqs []int
	if err := proc.CallStream(ctx, "test.stream", map[string]any{}, func(frame json.RawMessage) error {
		var item struct {
			Seq int `json:"seq"`
		}
		if err := json.Unmarshal(frame, &item); err != nil {
			return err
		}
		seqs = append(seqs, item.Seq)
		return nil
	}); err != nil {
		t.Fatalf("CallStream failed: %v", err)
	}
	if len(seqs) != 3 || seqs[0] != 1 || seqs[1] != 2 || seqs[2] != 3 {
		t.Fatalf("unexpected stream frames: %v", seqs)
	}
}

func TestSupervisorCrashloopCircuitBreaker(t *testing.T) {
	ctx := context.Background()
	tripped := make(chan struct{}, 1)
	sup := NewSupervisor(Config{
		ReadinessTimeout: 2 * time.Second,
		InitialBackoff:   10 * time.Millisecond,
		MaxBackoff:       20 * time.Millisecond,
		CrashWindow:      time.Minute,
		CrashThreshold:   2,
		OnStateChange: func(pluginID string, state plugin.PluginState, _ string) {
			if pluginID == "crashy" && state == plugin.StateCrashloop {
				select {
				case tripped <- struct{}{}:
				default:
				}
			}
		},
	})
	defer sup.StopAll(ctx)

	proc, err := sup.Start(ctx, helperSpec("crashy", "ok", []plugin.Permission{plugin.PermWorkspaceHook}))
	if err != nil {
		t.Fatalf("start crashy: %v", err)
	}
	// Trigger two crashes to trip CrashThreshold=2.
	for i := range 2 {
		_, _ = proc.EvaluateHook(ctx, plugin.HookRequest{Stage: plugin.HookPreToolUse, ToolCommand: "crash_now"})
		if i == 0 {
			deadline := time.Now().Add(2 * time.Second)
			for (proc.Metrics().Restarts < 1 || proc.State() != plugin.StateRunning) && time.Now().Before(deadline) {
				time.Sleep(15 * time.Millisecond)
			}
		}
	}

	select {
	case <-tripped:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for crashloop; current state=%s", proc.State())
	}

	_, err = proc.EvaluateHook(ctx, plugin.HookRequest{Stage: plugin.HookPreToolUse})
	if !errors.Is(err, ErrCrashloopTripped) {
		t.Fatalf("expected ErrCrashloopTripped, got %v", err)
	}
	_ = fmt.Sprint
}

func TestProcessMetricsSamplesLiveRSS(t *testing.T) {
	if selfRSS := sampleProcessRSS(os.Getpid()); selfRSS <= 0 {
		t.Fatalf("expected positive RSS for current process, got %d", selfRSS)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sup := NewSupervisor(Config{})
	defer sup.StopAll(ctx)

	proc, err := sup.Start(ctx, helperSpec("rss-check", "ok", nil))
	if err != nil {
		t.Fatalf("start sidecar: %v", err)
	}
	m := proc.Metrics()
	if m.PID <= 0 || m.RSSBytes <= 0 {
		t.Fatalf("expected running sidecar PID and RSSBytes > 0, got %+v", m)
	}
	if err := proc.Stop(ctx); err != nil {
		t.Fatalf("stop sidecar: %v", err)
	}
	if after := proc.Metrics(); after.RSSBytes != 0 || after.PID != 0 {
		t.Fatalf("expected cleared PID/RSSBytes after stop, got %+v", after)
	}
}

func TestSupervisorConcurrentLazyWakeWaitsForStateStarting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sup := NewSupervisor(Config{
		ReadinessTimeout: 5 * time.Second,
		DrainTimeout:     2 * time.Second,
	})
	defer sup.StopAll(ctx)

	proc := sup.RegisterLazy(ctx, helperSpec("lazy-slow", "slow_init", []plugin.Permission{plugin.PermWorkspaceHook}))
	if proc.State() != plugin.StateSleeping {
		t.Fatalf("expected StateSleeping, got %s", proc.State())
	}

	const workers = 6
	startGate := make(chan struct{})
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startGate
			dec, err := proc.EvaluateHook(ctx, plugin.HookRequest{Stage: plugin.HookPreToolUse})
			if err != nil {
				errCh <- err
				return
			}
			if dec == nil || !dec.Allow {
				errCh <- fmt.Errorf("unexpected decision: %+v", dec)
			}
		}()
	}
	close(startGate)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent lazy wake failed: %v", err)
	}
	if proc.State() != plugin.StateRunning || proc.Metrics().PID == 0 {
		t.Fatalf("expected StateRunning with PID, got state=%s pid=%d", proc.State(), proc.Metrics().PID)
	}
}

func TestSupervisorEnsureStartedHonorsContextWhileStarting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sup := NewSupervisor(Config{
		ReadinessTimeout: 5 * time.Second,
		DrainTimeout:     2 * time.Second,
	})
	defer sup.StopAll(ctx)

	proc := sup.RegisterLazy(ctx, helperSpec("lazy-slow-ctx", "slow_init", []plugin.Permission{plugin.PermWorkspaceHook}))

	// Kick off wakeup in background.
	wakeDone := make(chan error, 1)
	go func() {
		wakeDone <- proc.EnsureStarted(ctx)
	}()

	// Wait until process enters StateStarting.
	deadline := time.Now().Add(2 * time.Second)
	for proc.State() != plugin.StateStarting && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if proc.State() != plugin.StateStarting {
		t.Fatalf("expected StateStarting during slow_init, got %s", proc.State())
	}

	// A caller with a short timeout should fail with context.DeadlineExceeded, not ErrProcessNotRunning.
	shortCtx, shortCancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer shortCancel()
	if err := proc.EnsureStarted(shortCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded while waiting for StateStarting, got %v", err)
	}

	if err := <-wakeDone; err != nil {
		t.Fatalf("background EnsureStarted failed: %v", err)
	}
	if proc.State() != plugin.StateRunning {
		t.Fatalf("expected StateRunning after background wake, got %s", proc.State())
	}
}

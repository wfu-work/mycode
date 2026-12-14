package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type memKV struct {
	data map[string][]byte
}

func (m *memKV) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	v, ok := m.data[col+":"+key]
	return v, 1, ok, nil
}

func (m *memKV) KVPut(_ context.Context, col, key string, value []byte, _ *int64, _ int64) (int64, error) {
	if m.data == nil {
		m.data = map[string][]byte{}
	}
	m.data[col+":"+key] = append([]byte(nil), value...)
	return 1, nil
}

func TestComputerUsePerAppGateSensitiveGuardTTLCacheAndSteps(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	var osascriptCalls atomic.Int32
	var openedURLs []string
	var scripts []string

	ctrl := newComputerController()
	ctrl.platform = "darwin"
	ctrl.nowFn = func() time.Time { return now }
	ctrl.permProbe = func(req bool) PermissionStatus {
		return PermissionStatus{
			Supported:       true,
			Accessibility:   true,
			ScreenRecording: req,
			CheckedAt:       now,
		}
	}
	ctrl.runCmd = func(_ context.Context, name string, args ...string) ([]byte, error) {
		switch name {
		case "osascript":
			osascriptCalls.Add(1)
			last := ""
			if len(args) > 0 {
				last = args[len(args)-1]
			}
			scripts = append(scripts, last)
			if strings.Contains(last, "applicationProcesses") {
				return json.Marshal([]RunningApp{
					{Name: "Safari", BundleID: "com.apple.Safari", PID: 101, Frontmost: true, WindowTitle: "Docs"},
					{Name: "Notes", BundleID: "com.apple.Notes", PID: 103, WindowTitle: "Plan"},
					{Name: "Keychain Access", BundleID: "com.apple.keychainaccess", PID: 102},
					{Name: "Terminal", BundleID: "com.apple.Terminal", PID: 104},
				})
			}
			return []byte("ok"), nil
		case "open":
			if len(args) > 0 {
				openedURLs = append(openedURLs, args[len(args)-1])
			}
			return []byte("ok"), nil
		case "screencapture":
			// Write a minimal valid 1x1 PNG file to the destination path.
			if len(args) > 0 {
				dst := args[len(args)-1]
				png1x1 := []byte{
					0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
					0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
					0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
					0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89,
				}
				_ = os.WriteFile(dst, png1x1, 0o600)
			}
			return []byte(""), nil
		}
		return []byte("ok"), nil
	}

	// 1. Fail-closed default: unauthorized app returns app_approval_required.
	if _, err := ctrl.Execute(context.Background(), "click", map[string]any{"app": "Safari", "x": 100, "y": 200}); err == nil || !strings.Contains(err.Error(), "app_approval_required") {
		t.Fatalf("expected app_approval_required for Safari, got %v", err)
	}

	// 2. Sensitive app hard guardrail rejects Keychain Access even on SetAppPolicy.
	if _, err := ctrl.SetAppPolicy("Keychain Access", appPolicyAllow); err == nil || !strings.Contains(err.Error(), "sensitive_app_blocked") {
		t.Fatalf("expected sensitive_app_blocked for Keychain Access, got %v", err)
	}

	// 3. Auto-allow non-sensitive apps permits Notes while STILL blocking Terminal & denied apps.
	ctrl.SetAutoAllowApps(true)
	if err := ctrl.AuthorizeApp("Notes", "com.apple.Notes"); err != nil {
		t.Fatalf("expected auto-allow to permit Notes, got %v", err)
	}
	if err := ctrl.AuthorizeApp("Terminal", "com.apple.Terminal"); err == nil || !strings.Contains(err.Error(), "sensitive_app_blocked") {
		t.Fatalf("expected Terminal still blocked even under auto_allow_apps, got %v", err)
	}
	if _, err := ctrl.SetAppPolicy("Notes", appPolicyDeny); err != nil {
		t.Fatalf("SetAppPolicy deny Notes: %v", err)
	}
	if err := ctrl.AuthorizeApp("Notes", "com.apple.Notes"); err == nil || !strings.Contains(err.Error(), "app_denied") {
		t.Fatalf("expected explicit deny to override auto_allow_apps, got %v", err)
	}
	_, _ = ctrl.SetAppPolicy("Notes", appPolicyAsk)
	ctrl.SetAutoAllowApps(false)

	// 4. Authorize Safari -> real CoreGraphics click, type, key, scroll, drag, wait, and screenshot succeed.
	if _, err := ctrl.SetAppPolicy("Safari", appPolicyAllow); err != nil {
		t.Fatalf("SetAppPolicy Safari: %v", err)
	}
	res, err := ctrl.Execute(context.Background(), "steps", map[string]any{
		"steps": []DesktopStep{
			{Action: "click", Params: map[string]any{"app": "Safari", "x": 320, "y": 180, "count": 2}},
			{Action: "type", Params: map[string]any{"app": "Safari", "text": `hello"); evil(); //`}},
			{Action: "key", Params: map[string]any{"app": "Safari", "key": "l", "modifiers": []any{"cmd"}}},
			{Action: "scroll", Params: map[string]any{"app": "Safari", "delta_y": -5, "x": 300, "y": 400}},
			{Action: "drag", Params: map[string]any{"app": "Safari", "x1": 100, "y1": 100, "x2": 220, "y2": 240}},
			{Action: "wait", Params: map[string]any{"ms": 1}},
		},
	})
	if err != nil {
		t.Fatalf("steps failed: %v", err)
	}
	if res.(map[string]any)["completed"] != 6 {
		t.Fatalf("expected 6 completed steps, got %+v", res)
	}
	joinedScripts := strings.Join(scripts, "\n")
	for _, mustContain := range []string{"CGEventCreateMouseEvent", "CGEventCreateScrollWheelEvent", "kCGEventLeftMouseDragged"} {
		if !strings.Contains(joinedScripts, mustContain) {
			t.Fatalf("expected real CoreGraphics JXA call %q in scripts", mustContain)
		}
	}

	shot, err := ctrl.Execute(context.Background(), "screenshot", map[string]any{})
	if err != nil {
		t.Fatalf("screenshot failed: %v", err)
	}
	if !strings.HasPrefix(shot.(map[string]any)["data_url"].(string), "data:image/png;base64,") {
		t.Fatalf("expected PNG data_url in screenshot response, got %+v", shot)
	}

	// 5. Permissions RPC & strict System Settings URL allowlist.
	permRes, err := ctrl.Execute(context.Background(), "permissions", map[string]any{"request": false})
	if err != nil {
		t.Fatalf("permissions failed: %v", err)
	}
	pm := permRes.(map[string]any)
	if pm["accessibility"] != true || pm["screen_recording"] != false {
		t.Fatalf("unexpected permissions result: %+v", pm)
	}
	if err := ctrl.OpenSystemSettings(context.Background(), "accessibility"); err != nil {
		t.Fatalf("OpenSystemSettings accessibility: %v", err)
	}
	if err := ctrl.OpenSystemSettings(context.Background(), "screen_recording"); err != nil {
		t.Fatalf("OpenSystemSettings screen_recording: %v", err)
	}
	if err := ctrl.OpenSystemSettings(context.Background(), "evil_pane"); err == nil {
		t.Fatalf("expected unsupported pane rejected")
	}
	if len(openedURLs) != 2 || openedURLs[0] != sysPrefsAccessibilityURL || openedURLs[1] != sysPrefsScreenRecordingURL {
		t.Fatalf("unexpected opened System Settings URLs: %+v", openedURLs)
	}

	// 6. KV persistence round-trip preserves settings & rules.
	kv := &memKV{}
	ctrl.AttachKV(kv)
	ctrl.SetAutoAllowApps(true)
	if err := ctrl.savePersisted(context.Background()); err != nil {
		t.Fatalf("savePersisted: %v", err)
	}
	reloaded := newComputerController()
	reloaded.AttachKV(kv)
	reloaded.LoadPersisted(context.Background())
	if !reloaded.autoAllowApps || reloaded.ListPolicies()["safari"] != appPolicyAllow {
		t.Fatalf("expected KV reload to preserve autoAllowApps and Safari rule, got auto=%v pol=%+v", reloaded.autoAllowApps, reloaded.ListPolicies())
	}

	// 7. 15s TTL app cache avoids re-querying System Events until expired.
	beforeCalls := osascriptCalls.Load()
	_, cached1, err := ctrl.ListApps(context.Background(), false)
	if err != nil || !cached1 || osascriptCalls.Load() != beforeCalls {
		t.Fatalf("expected TTL cache hit, cached=%v calls=%d/%d err=%v", cached1, osascriptCalls.Load(), beforeCalls, err)
	}
	now = now.Add(20 * time.Second)
	_, cached2, err := ctrl.ListApps(context.Background(), false)
	if err != nil || cached2 || osascriptCalls.Load() != beforeCalls+1 {
		t.Fatalf("expected cache expiry refresh, cached=%v calls=%d/%d err=%v", cached2, osascriptCalls.Load(), beforeCalls+1, err)
	}

	// 8. Kill switch immediately blocks even authorized apps.
	ctrl.SetEnabled(false)
	if _, err := ctrl.Execute(context.Background(), "click", map[string]any{"app": "Safari", "x": 10, "y": 10}); err == nil || !strings.Contains(err.Error(), "kill_switch_active") {
		t.Fatalf("expected kill_switch_active, got %v", err)
	}

	// 9. PipeHarness RPC & Arc SDUI compliance for BOTH settings tab and full-page workbench.
	ctrl.SetEnabled(true)
	h := plugintest.StartPipeHarness(t, pluginID, func(in io.Reader, out io.Writer) *sidecar.Server {
		s := buildServer(in, out, ctrl)
		s.OnInit(nil)
		return s
	})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:computer_settings", Kind: "settings"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:computer-use", Kind: "page", Route: "computer-use"})

	// 10. Interactive SDUI event round-trips on settings:computer_settings.
	dispatch := func(ev sdui.UIEvent) sdui.UIResponse {
		t.Helper()
		var out sdui.UIResponse
		if err := h.Call("ui.handle_event", ev, &out); err != nil {
			t.Fatalf("ui.event %s failed: %v", ev.ActionID, err)
		}
		return out
	}
	evResp := dispatch(sdui.UIEvent{
		PluginID:   pluginID,
		ViewID:     "settings:computer_settings",
		ActionID:   "toggle_auto_allow",
		FormValues: map[string]any{"auto_allow_apps": true},
	})
	if evResp.Root == nil || !ctrl.autoAllowApps {
		t.Fatalf("toggle_auto_allow failed: root=%v autoAllow=%v", evResp.Root != nil, ctrl.autoAllowApps)
	}
	dispatch(sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "settings:computer_settings",
		ActionID: "scan_running_apps",
	})
	dispatch(sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "settings:computer_settings",
		ActionID: "allow_app:com.apple.Notes",
	})
	if ctrl.ListPolicies()["com.apple.notes"] != appPolicyAllow {
		t.Fatalf("allow_app:com.apple.Notes failed: policies=%+v", ctrl.ListPolicies())
	}
	dispatch(sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "settings:computer_settings",
		ActionID: "revoke_app:com.apple.notes",
	})
	if _, exists := ctrl.ListPolicies()["com.apple.notes"]; exists {
		t.Fatalf("expected com.apple.notes revoked, got %+v", ctrl.ListPolicies())
	}
	dispatch(sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "settings:computer_settings",
		ActionID: "run_self_test",
	})

	if dumpPath := os.Getenv("MYCODE_DUMP_CU_SDUI"); dumpPath != "" {
		resp := renderComputerView(sdui.ViewRequest{ViewID: "settings:computer_settings", Kind: "settings"}, ctrl)
		if raw, merr := json.MarshalIndent(resp, "", "  "); merr == nil {
			_ = os.WriteFile(dumpPath, raw, 0o600)
		}
	}
}

func TestDarwinPuregoPermissionProbeDoesNotCrash(t *testing.T) {
	st := probeMacOSPermissions(false)
	if runtime.GOOS == "darwin" && !st.Supported {
		t.Fatalf("expected Supported=true on darwin, got %+v", st)
	}
	if runtime.GOOS != "darwin" && st.Supported {
		t.Fatalf("expected Supported=false on %s, got %+v", runtime.GOOS, st)
	}
}

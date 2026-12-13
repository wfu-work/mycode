package main

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestComputerUsePerAppGateSensitiveGuardTTLCacheAndSteps(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	var osascriptCalls atomic.Int32
	var lastScript string

	ctrl := newComputerController()
	ctrl.platform = "darwin"
	ctrl.nowFn = func() time.Time { return now }
	ctrl.runCmd = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "osascript" {
			osascriptCalls.Add(1)
			if len(args) > 0 {
				lastScript = args[len(args)-1]
			}
			if strings.Contains(lastScript, "applicationProcesses") {
				return json.Marshal([]RunningApp{
					{Name: "Safari", BundleID: "com.apple.Safari", PID: 101, Frontmost: true, WindowTitle: "Docs"},
					{Name: "Keychain Access", BundleID: "com.apple.keychainaccess", PID: 102},
				})
			}
			return []byte("ok"), nil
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

	// 3. Authorize Safari -> click, type (with injection-safe JSON escaping), and batched steps succeed.
	if _, err := ctrl.SetAppPolicy("Safari", appPolicyAllow); err != nil {
		t.Fatalf("SetAppPolicy Safari: %v", err)
	}
	res, err := ctrl.Execute(context.Background(), "steps", map[string]any{
		"steps": []DesktopStep{
			{Action: "click", Params: map[string]any{"app": "Safari", "x": 320, "y": 180}},
			{Action: "type", Params: map[string]any{"app": "Safari", "text": `hello"); evil(); //`}},
			{Action: "key", Params: map[string]any{"app": "Safari", "key": "l", "modifiers": []any{"cmd"}}},
		},
	})
	if err != nil {
		t.Fatalf("steps failed: %v", err)
	}
	if res.(map[string]any)["completed"] != 3 {
		t.Fatalf("expected 3 completed steps, got %+v", res)
	}

	// 4. 15s TTL app cache avoids re-querying System Events until expired.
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

	// 5. Kill switch immediately blocks even authorized apps.
	ctrl.SetEnabled(false)
	if _, err := ctrl.Execute(context.Background(), "click", map[string]any{"app": "Safari", "x": 10, "y": 10}); err == nil || !strings.Contains(err.Error(), "kill_switch_active") {
		t.Fatalf("expected kill_switch_active, got %v", err)
	}

	// 6. PipeHarness RPC & Arc SDUI compliance.
	h := plugintest.StartPipeHarness(t, "mycode-computer-use-macos", func(in io.Reader, out io.Writer) *sidecar.Server {
		s := buildServer(in, out, ctrl)
		s.OnInit(nil)
		return s
	})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:computer-use", Kind: "page", Route: "computer-use"})
}

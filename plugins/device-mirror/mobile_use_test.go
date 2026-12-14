package main

import (
	"context"
	"encoding/base64"
	"image/color"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type fakeMobileRunner struct {
	*fakeDeviceRunner
	mu              sync.Mutex
	toolchain       ToolchainStatus
	dumpResult      *UIDumpResult
	installedApps   []InstalledApp
	foregroundApp   ForegroundApp
	orientation     string
	logs            []string
	doubleTaps      [][2]int
	longPresses     [][3]int
	drags           [][5]int
	filledTexts     []string
	pressedButtons  []string
	launchedApps    []string
	terminatedApps  []string
	clearedApps     []string
	uninstalledApps []string
}

func (f *fakeMobileRunner) ProbeToolchain(_ context.Context) ToolchainStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.toolchain
}

func (f *fakeMobileRunner) ScreenSize(_ context.Context, _ Device) (int, int, float64, error) {
	w, h, err := f.PhysicalSize(context.Background(), Device{})
	return w, h, 3.0, err
}

func (f *fakeMobileRunner) DumpUI(_ context.Context, _ Device) (*UIDumpResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dumpResult, nil
}

func (f *fakeMobileRunner) Tap(ctx context.Context, dev Device, x, y int) error {
	return f.AndroidTap(ctx, dev.ID, x, y)
}

func (f *fakeMobileRunner) DoubleTap(_ context.Context, _ Device, x, y int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.doubleTaps = append(f.doubleTaps, [2]int{x, y})
	return nil
}

func (f *fakeMobileRunner) LongPress(_ context.Context, _ Device, x, y, durationMs int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.longPresses = append(f.longPresses, [3]int{x, y, durationMs})
	return nil
}

func (f *fakeMobileRunner) Swipe(ctx context.Context, dev Device, x1, y1, x2, y2, dur int) error {
	return f.AndroidSwipe(ctx, dev.ID, x1, y1, x2, y2, dur)
}

func (f *fakeMobileRunner) Drag(_ context.Context, _ Device, x1, y1, x2, y2, holdMs int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drags = append(f.drags, [5]int{x1, y1, x2, y2, holdMs})
	return nil
}

func (f *fakeMobileRunner) TypeText(ctx context.Context, dev Device, text string) error {
	return f.AndroidInputText(ctx, dev.ID, text)
}

func (f *fakeMobileRunner) FillText(_ context.Context, _ Device, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filledTexts = append(f.filledTexts, text)
	return nil
}

func (f *fakeMobileRunner) PressButton(_ context.Context, _ Device, button string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pressedButtons = append(f.pressedButtons, button)
	return nil
}

func (f *fakeMobileRunner) ListApps(_ context.Context, _ Device) ([]InstalledApp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]InstalledApp(nil), f.installedApps...), nil
}

func (f *fakeMobileRunner) GetForegroundApp(_ context.Context, _ Device) (ForegroundApp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.foregroundApp, nil
}

func (f *fakeMobileRunner) LaunchApp(_ context.Context, _ Device, pkg string, _ string, _ []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.launchedApps = append(f.launchedApps, pkg)
	return nil
}

func (f *fakeMobileRunner) TerminateApp(_ context.Context, _ Device, pkg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.terminatedApps = append(f.terminatedApps, pkg)
	return nil
}

func (f *fakeMobileRunner) ClearAppData(_ context.Context, _ Device, pkg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clearedApps = append(f.clearedApps, pkg)
	return nil
}

func (f *fakeMobileRunner) InstallApp(_ context.Context, _ Device, _ string) error { return nil }

func (f *fakeMobileRunner) UninstallApp(_ context.Context, _ Device, pkg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uninstalledApps = append(f.uninstalledApps, pkg)
	return nil
}

func (f *fakeMobileRunner) OpenURL(ctx context.Context, dev Device, rawURL string) error {
	return f.OpenIOSURL(ctx, dev.ID, rawURL)
}

func (f *fakeMobileRunner) GetOrientation(_ context.Context, _ Device) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.orientation == "" {
		return "portrait", nil
	}
	return f.orientation, nil
}

func (f *fakeMobileRunner) SetOrientation(_ context.Context, _ Device, orientation string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.orientation = orientation
	return nil
}

func (f *fakeMobileRunner) GetLogs(_ context.Context, _ Device, limit int, filters []string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	filtered := filterLogLines(f.logs, filters)
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[len(filtered)-limit:]
	}
	return filtered, nil
}

func TestUITreeParsingAndCompactFormat(t *testing.T) {
	sampleXML := []byte(`UI hierchary dumped to: /dev/tty
<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy rotation="0">
  <node package="com.android.systemui" resource-id="android:id/statusBarBackground" class="android.view.View" bounds="[0,0][1080,80]" />
  <node package="com.xiaoxi.mycode" class="android.widget.FrameLayout" bounds="[0,0][1080,2400]">
    <node package="com.xiaoxi.mycode" class="android.widget.EditText" resource-id="com.xiaoxi.mycode:id/email_input" hint="Email" focused="true" bounds="[100,200][980,320]" />
    <node package="com.xiaoxi.mycode" class="android.widget.Button" text="Sign In" resource-id="com.xiaoxi.mycode:id/btn_signin" clickable="true" enabled="false" bounds="[200,400][880,520]" />
  </node>
</hierarchy>`)

	els, err := parseAndroidUIHierarchyXML(sampleXML)
	if err != nil {
		t.Fatalf("parseAndroidUIHierarchyXML: %v", err)
	}
	if len(els) != 2 {
		t.Fatalf("expected 2 meaningful elements, got %d: %+v", len(els), els)
	}
	if els[0].Ref != "@e1" || els[0].Type != "EditText" || els[0].Identifier != "email_input" || !els[0].Focused {
		t.Fatalf("unexpected first element: %+v", els[0])
	}
	if els[1].Ref != "@e2" || els[1].Text != "Sign In" || els[1].Enabled == nil || *els[1].Enabled {
		t.Fatalf("unexpected second element: %+v", els[1])
	}
	cx, cy := els[1].Rect.Center()
	if cx != 540 || cy != 460 {
		t.Fatalf("expected center 540,460 got %d,%d", cx, cy)
	}

	txt := formatElementsText(els)
	if !strings.Contains(txt, `@e1 EditText label="Email" id="email_input" at=100,200 size=880x120 focused`) {
		t.Fatalf("unexpected compact text line 1:\n%s", txt)
	}
	if !strings.Contains(txt, `@e2 Button text="Sign In" id="btn_signin" at=200,400 size=680x120 disabled`) {
		t.Fatalf("unexpected compact text line 2:\n%s", txt)
	}

	// Also verify idb JSON parsing for iOS Simulator.
	idbJSON := []byte(`[{"type":"Button","title":"Continue","AXLabel":"Continue","AXUniqueId":"continue_btn","enabled":true,"frame":{"x":40,"y":600,"width":310,"height":48}}]`)
	iosEls, err := parseIDBUIJSON(idbJSON)
	if err != nil || len(iosEls) != 1 || iosEls[0].Ref != "@e1" || iosEls[0].Text != "Continue" {
		t.Fatalf("unexpected idb parse result: err=%v els=%+v", err, iosEls)
	}
}

func TestScreenshotProcessingAndCoordinateMapping(t *testing.T) {
	rawPNG := makeTestPNG(t, 1080, 2400, color.RGBA{R: 20, G: 80, B: 180, A: 255})

	// 1. Default downscaled JPEG with coordinate mapping.
	shot, err := processScreenshot(rawPNG, 1080, 2400, ScreenshotProcessOptions{
		Format:  "jpeg",
		Quality: 75,
		MaxSize: 600,
	})
	if err != nil {
		t.Fatalf("processScreenshot: %v", err)
	}
	if shot.MIMEType != "image/jpeg" || shot.Height != 600 || shot.Width != 270 {
		t.Fatalf("unexpected downscaled shot: %dx%d (%s)", shot.Width, shot.Height, shot.MIMEType)
	}
	if !strings.Contains(shot.CoordinateMapping, "multiply its x by 4 and y by 4") {
		t.Fatalf("unexpected coordinate mapping: %q", shot.CoordinateMapping)
	}

	// 2. Clipped region adds offset instruction.
	clipped, err := processScreenshot(rawPNG, 1080, 2400, ScreenshotProcessOptions{
		Format:  "png",
		MaxSize: 200,
		Clip:    &ClipRegion{X: 100, Y: 400, Width: 400, Height: 400},
	})
	if err != nil {
		t.Fatalf("processScreenshot clip: %v", err)
	}
	if clipped.MIMEType != "image/png" || clipped.Width != 200 || clipped.Height != 200 {
		t.Fatalf("unexpected clipped shot: %dx%d (%s)", clipped.Width, clipped.Height, clipped.MIMEType)
	}
	if !strings.Contains(clipped.CoordinateMapping, "add 100") || !strings.Contains(clipped.CoordinateMapping, "add 400") {
		t.Fatalf("unexpected clipped coordinate mapping: %q", clipped.CoordinateMapping)
	}
}

func TestMobileUseRPCGuardrailsBatchAndUI(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	base := &fakeDeviceRunner{
		devices: []Device{
			{ID: "emulator-5554", Name: "Pixel 8", Platform: platformAndroid, Kind: "emulator", Runtime: "Android 15", State: stateRunning},
		},
		pngData: makeTestPNG(t, 540, 1200, color.RGBA{R: 40, G: 100, B: 200, A: 255}),
		pngW:    540,
		pngH:    1200,
		physW:   1080,
		physH:   2400,
	}
	runner := &fakeMobileRunner{
		fakeDeviceRunner: base,
		toolchain:        ToolchainStatus{ADB: true, Simctl: true, IDB: true, Platform: "darwin"},
		dumpResult: &UIDumpResult{
			Backend: "adb-uiautomator",
			Elements: []ScreenElement{
				{Ref: "@e1", Type: "EditText", Label: "Search", Rect: ElementRect{X: 100, Y: 200, Width: 600, Height: 100}},
				{Ref: "@e2", Type: "Button", Text: "Go", Rect: ElementRect{X: 720, Y: 200, Width: 200, Height: 100}},
			},
			Raw: "<hierarchy/>",
		},
		installedApps: []InstalledApp{
			{PackageName: "com.xiaoxi.mycode", AppName: "MyCode"},
			{PackageName: "com.android.settings", AppName: "Settings"},
		},
		foregroundApp: ForegroundApp{PackageName: "com.xiaoxi.mycode", AppName: "MyCode", Activity: ".MainActivity"},
		logs: []string{
			"12-14 10:00:01 I/MyCode: booted",
			"12-14 10:00:02 E/MyCode: network timeout",
			"12-14 10:00:03 D/Noise: ignored",
		},
	}

	var eng *mirrorEngine
	h := plugintest.StartPipeHarness(t, pluginID, func(in io.Reader, out io.Writer) *sidecar.Server {
		srv, e, err := buildServer(in, out, runner)
		if err != nil {
			t.Fatalf("buildServer: %v", err)
		}
		eng = e
		return srv
	})
	defer func() {
		if eng != nil {
			eng.close()
		}
	}()

	// 1. Elements dump caches @ref map -> mobile.tap by @ref resolves exact element center.
	var elResp map[string]any
	if err := h.Call("mobile.elements", map[string]any{"device": "emulator-5554", "format": "text"}, &elResp); err != nil {
		t.Fatalf("mobile.elements: %v", err)
	}
	if txt, _ := elResp["text"].(string); !strings.Contains(txt, "@e1 EditText") || !strings.Contains(txt, "@e2 Button") {
		t.Fatalf("unexpected elements text: %q", txt)
	}

	var tapResp map[string]any
	if err := h.Call("mobile.tap", map[string]any{"device": "emulator-5554", "ref": "@e2"}, &tapResp); err != nil {
		t.Fatalf("mobile.tap by ref: %v", err)
	}
	if toInt(tapResp["x"]) != 820 || toInt(tapResp["y"]) != 250 {
		t.Fatalf("expected center 820,250 for @e2, got %+v", tapResp)
	}

	// 2. Batch command runs tap + type + delay + list_elements_at_end in one RPC.
	var batchResp map[string]any
	if err := h.Call("mobile.batch", map[string]any{
		"device":               "emulator-5554",
		"list_elements_at_end": true,
		"steps": []map[string]any{
			{"action": "tap", "arguments": map[string]any{"ref": "@e1"}},
			{"action": "mobile_type_text", "arguments": map[string]any{"text": "mycode", "submit": true}},
			{"action": "delay", "arguments": map[string]any{"milliseconds": 5}},
		},
	}, &batchResp); err != nil {
		t.Fatalf("mobile.batch: %v", err)
	}
	if okVal, _ := batchResp["success"].(bool); !okVal {
		t.Fatalf("expected batch success, got %+v", batchResp)
	}
	if _, hasEls := batchResp["elements"]; !hasEls {
		t.Fatalf("expected refreshed elements at end of batch: %+v", batchResp)
	}

	// 3. Screenshot returns base64 JPEG + coordinate mapping hint.
	var shotResp map[string]any
	if err := h.Call("mobile.screenshot", map[string]any{"device": "emulator-5554", "max_size": 400}, &shotResp); err != nil {
		t.Fatalf("mobile.screenshot: %v", err)
	}
	if b64, _ := shotResp["data_base64"].(string); len(b64) == 0 {
		t.Fatal("expected non-empty screenshot base64")
	} else if _, err := base64.StdEncoding.DecodeString(b64); err != nil {
		t.Fatalf("invalid screenshot base64: %v", err)
	}
	if cm, _ := shotResp["coordinate_mapping"].(string); !strings.Contains(cm, "Screen coordinates are 1080x2400") {
		t.Fatalf("unexpected coordinate mapping: %q", cm)
	}

	// 4. Sensitive app guardrail blocks Settings by default, permits dev app.
	if err := h.Call("mobile.launch_app", map[string]any{"device": "emulator-5554", "package_name": "com.xiaoxi.mycode"}, &tapResp); err != nil {
		t.Fatalf("expected dev app launch to succeed: %v", err)
	}
	if err := h.Call("mobile.launch_app", map[string]any{"device": "emulator-5554", "package_name": "com.android.settings"}, &tapResp); err == nil || !strings.Contains(err.Error(), "sensitive_app_blocked") {
		t.Fatalf("expected sensitive_app_blocked for com.android.settings, got %v", err)
	}

	// 5. URL scheme guardrail blocks non-http(s) deep links unless explicitly enabled.
	if err := h.Call("mobile.open_url", map[string]any{"device": "emulator-5554", "url": "myapp://pay"}, &tapResp); err == nil || !strings.Contains(err.Error(), "unsafe_url_scheme") {
		t.Fatalf("expected unsafe_url_scheme error, got %v", err)
	}
	if err := h.Call("mobile.open_url", map[string]any{"device": "emulator-5554", "url": "HTTPS://example.com"}, &tapResp); err != nil {
		t.Fatalf("expected https URL to succeed: %v", err)
	}

	// 6. Filtered logs.
	var logResp map[string]any
	if err := h.Call("mobile.logs", map[string]any{"device": "emulator-5554", "filter": []string{"tag=MyCode", "message!=booted"}}, &logResp); err != nil {
		t.Fatalf("mobile.logs: %v", err)
	}
	if logs, _ := logResp["logs"].(string); !strings.Contains(logs, "network timeout") || strings.Contains(logs, "booted") {
		t.Fatalf("unexpected filtered logs: %q", logs)
	}

	// 7. Instant kill switch immediately blocks mutations while read-only status/devices stay allowed.
	if err := h.Call("mobile.settings.set", map[string]any{"agent_control_enabled": false}, &tapResp); err != nil {
		t.Fatalf("mobile.settings.set kill switch: %v", err)
	}
	if err := h.Call("mobile.tap", map[string]any{"device": "emulator-5554", "x": 10, "y": 10}, &tapResp); err == nil || !strings.Contains(err.Error(), "mobile_control_paused") {
		t.Fatalf("expected mobile_control_paused under kill switch, got %v", err)
	}
	if err := h.Call("mobile.devices", map[string]any{}, &tapResp); err != nil {
		t.Fatalf("expected read-only mobile.devices to succeed under kill switch: %v", err)
	}

	// 8. Composer command /mobile opens mobile-use workbench tab.
	var cmdResp sidecar.ComposerCommandInvokeResponse
	if err := h.Call("composer.invoke_command", sidecar.ComposerCommandInvokeRequest{Name: "mobile"}, &cmdResp); err != nil {
		t.Fatalf("composer.invoke_command: %v", err)
	}
	if !cmdResp.Handled || cmdResp.OpenPluginTab == nil || cmdResp.OpenPluginTab.Route != "mobile-use" {
		t.Fatalf("unexpected /mobile composer response: %+v", cmdResp)
	}

	// 9. Settings tab and full-page workbench pass full Arc SDUI compliance validation.
	settingsUI := plugintest.RunUICompliance(t, h, sdui.ViewRequest{
		ViewID: "settings:mobile_use_settings",
		Kind:   "settings",
	})
	if findNodeByID(settingsUI.Root, "mu-mirror-card") == nil || findNodeByID(settingsUI.Root, "mu-core-card") == nil || findNodeByID(settingsUI.Root, "mu-app-card") == nil {
		t.Fatalf("expected live mirror and Mobile Use cards in settings view")
	}
	if findNodeByID(settingsUI.Root, "btn-workbench") == nil {
		t.Fatalf("expected workbench shortcut button in settings mirror header")
	}
	screenNode := findNodeByID(settingsUI.Root, "mirror-screen")
	if screenNode == nil || screenNode.Kind != sdui.NodeImage {
		t.Fatalf("expected mirror-screen image node in settings view, got %+v", screenNode)
	}
	if gotFrame, _ := screenNode.Props["device_frame"].(string); gotFrame != platformAndroid {
		t.Fatalf("expected device_frame=%q on mirror-screen, got %q", platformAndroid, gotFrame)
	}
	if _, hasDarkStage := screenNode.Props["dark_stage"]; hasDarkStage {
		t.Fatalf("expected legacy dark_stage prop removed when device_frame is active")
	}

	pageUI := plugintest.RunUICompliance(t, h, sdui.ViewRequest{
		ViewID: "page:mobile-use",
		Kind:   "page",
		Route:  "mobile-use",
	})
	if findNodeByID(pageUI.Root, "mu-hdr") == nil || findNodeByID(pageUI.Root, "mu-kpis") == nil || findNodeByID(pageUI.Root, "mu-mirror-card") == nil {
		t.Fatalf("expected Mobile Use workbench header, KPIs, and live mirror card")
	}
	if findNodeByID(pageUI.Root, "btn-workbench") != nil {
		t.Fatalf("expected redundant btn-workbench omitted inside page:mobile-use workbench")
	}
}

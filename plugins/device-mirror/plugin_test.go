package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func makeTestPNG(t *testing.T, w, h int, col color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, col)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

type fakeDeviceRunner struct {
	mu          sync.Mutex
	devices     []Device
	pngData     []byte
	pngW, pngH  int
	physW       int
	physH       int
	taps        [][2]int
	swipes      [][5]int
	keys        []int
	texts       []string
	bootedIDs   []string
	openedURLs  []string
	simOpened   int
	shutdownIDs []string
}

func (f *fakeDeviceRunner) Discover(_ context.Context) ([]Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make([]Device, len(f.devices))
	copy(cp, f.devices)
	return cp, nil
}

func (f *fakeDeviceRunner) CapturePNG(_ context.Context, _ Device) ([]byte, int, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]byte(nil), f.pngData...), f.pngW, f.pngH, nil
}

func (f *fakeDeviceRunner) PhysicalSize(_ context.Context, _ Device) (int, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.physW, f.physH, nil
}

func (f *fakeDeviceRunner) AndroidTap(_ context.Context, _ string, x, y int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.taps = append(f.taps, [2]int{x, y})
	return nil
}

func (f *fakeDeviceRunner) AndroidSwipe(_ context.Context, _ string, x1, y1, x2, y2, dur int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.swipes = append(f.swipes, [5]int{x1, y1, x2, y2, dur})
	return nil
}

func (f *fakeDeviceRunner) AndroidKeyEvent(_ context.Context, _ string, keycode int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, keycode)
	return nil
}

func (f *fakeDeviceRunner) AndroidInputText(_ context.Context, _, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.texts = append(f.texts, text)
	return nil
}

func (f *fakeDeviceRunner) BootDevice(_ context.Context, dev Device) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bootedIDs = append(f.bootedIDs, dev.ID)
	for i := range f.devices {
		if f.devices[i].ID == dev.ID {
			f.devices[i].State = stateRunning
		}
	}
	return nil
}

func (f *fakeDeviceRunner) ShutdownIOS(_ context.Context, udid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shutdownIDs = append(f.shutdownIDs, udid)
	for i := range f.devices {
		if f.devices[i].ID == udid {
			f.devices[i].State = stateStopped
		}
	}
	return nil
}

func (f *fakeDeviceRunner) OpenSimulatorApp(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.simOpened++
	return nil
}

func (f *fakeDeviceRunner) OpenIOSURL(_ context.Context, _, rawURL string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openedURLs = append(f.openedURLs, rawURL)
	return nil
}

func findNodeByID(n *sdui.UINode, id string) *sdui.UINode {
	if n == nil {
		return nil
	}
	if n.ID == id {
		return n
	}
	for i := range n.Children {
		if found := findNodeByID(&n.Children[i], id); found != nil {
			return found
		}
	}
	return nil
}

func TestDeviceParsersAndTextEscaping(t *testing.T) {
	adbRaw := "List of devices attached\nemulator-5554 device product:sdk_gphone64_arm64 model:Pixel_6 transport_id:1\nABC123 unauthorized\n"
	devs := parseADBDevices(adbRaw)
	if len(devs) != 2 {
		t.Fatalf("expected 2 adb devices, got %+v", devs)
	}
	if devs[0].ID != "emulator-5554" || devs[0].Name != "Pixel 6" || devs[0].State != stateRunning || devs[0].Kind != "emulator" {
		t.Fatalf("unexpected first device: %+v", devs[0])
	}
	if devs[1].ID != "ABC123" || devs[1].State != stateUnauthorized {
		t.Fatalf("unexpected second device: %+v", devs[1])
	}

	simJSON := []byte(`{
		"devices": {
			"com.apple.CoreSimulator.SimRuntime.iOS-18-2": [
				{"udid": "U1", "name": "iPhone 16 Pro", "state": "Booted", "isAvailable": true},
				{"udid": "U2", "name": "iPhone 15", "state": "Shutdown", "isAvailable": true},
				{"udid": "U3", "name": "Broken", "state": "Shutdown", "isAvailable": false}
			],
			"com.apple.CoreSimulator.SimRuntime.watchOS-11-0": [
				{"udid": "W1", "name": "Watch", "state": "Shutdown", "isAvailable": true}
			]
		}
	}`)
	sims := parseSimctlDevices(simJSON)
	if len(sims) != 2 || sims[0].ID != "U1" || sims[0].State != stateRunning || sims[0].Runtime != "iOS 18.2" {
		t.Fatalf("unexpected sims: %+v", sims)
	}

	w, h := parseWMSize("Physical size: 1080x2400\nOverride size: 720x1600\n")
	if w != 720 || h != 1600 {
		t.Fatalf("expected override wm size 720x1600, got %dx%d", w, h)
	}

	escaped := escapeADBInputText("hello world & $test")
	if escaped != `hello%sworld%s\&%s\$test` {
		t.Fatalf("unexpected escaped text: %q", escaped)
	}
}

func TestDeviceMirrorSidecarFlowAndControls(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	runner := &fakeDeviceRunner{
		devices: []Device{
			{ID: "emulator-5554", Name: "Pixel 6", Platform: platformAndroid, Kind: "emulator", Runtime: "Android", State: stateRunning},
			{ID: "IOS-UDID-1", Name: "iPhone 16 Pro", Platform: platformIOS, Kind: "simulator", Runtime: "iOS 18.2", State: stateStopped},
		},
		pngData: makeTestPNG(t, 54, 120, color.RGBA{R: 30, G: 120, B: 220, A: 255}),
		pngW:    54,
		pngH:    120,
		physW:   1080,
		physH:   2400,
	}

	var eng *mirrorEngine
	h := plugintest.StartPipeHarness(t, "mycode-device-mirror", func(in io.Reader, out io.Writer) *sidecar.Server {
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

	// 1. Initial render captures a live PNG frame and returns an interactive NodeImage.
	initial := plugintest.RunUICompliance(t, h, sdui.ViewRequest{
		ViewID:  "inspector:device",
		Kind:    "inspector",
		PanelID: "device",
	})
	screen := findNodeByID(initial.Root, "mirror-screen")
	if screen == nil || screen.Kind != sdui.NodeImage {
		t.Fatalf("expected mirror-screen NodeImage, got %+v", screen)
	}
	srcPath, _ := screen.Props["src"].(string)
	if srcPath == "" {
		t.Fatal("expected captured frame file path on mirror-screen")
	}
	if _, err := os.Stat(srcPath); err != nil {
		t.Fatalf("expected captured frame file to exist at %q: %v", srcPath, err)
	}
	if screen.ActionID != "screen_pointer" {
		t.Fatalf("expected interactive Android screen_pointer action, got %q", screen.ActionID)
	}

	// 2. Tap and Swipe normalized coordinates map cleanly onto physical 1080x2400 screen.
	var resp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-device-mirror",
		ViewID:   "inspector:device",
		ActionID: "screen_pointer",
		FormValues: map[string]any{
			"pointer_kind": "tap",
			"pointer_x":    0.5,
			"pointer_y":    0.25,
		},
	}, &resp); err != nil {
		t.Fatalf("tap event: %v", err)
	}
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-device-mirror",
		ViewID:   "inspector:device",
		ActionID: "screen_pointer",
		FormValues: map[string]any{
			"pointer_kind":        "swipe",
			"pointer_x":           0.5,
			"pointer_y":           0.8,
			"pointer_x2":          0.5,
			"pointer_y2":          0.2,
			"pointer_duration_ms": 220,
		},
	}, &resp); err != nil {
		t.Fatalf("swipe event: %v", err)
	}

	// 3. Hardware keys & text input.
	for _, act := range []string{"key_back", "key_home"} {
		if err := h.Call("ui.handle_event", sdui.UIEvent{
			PluginID: "mycode-device-mirror",
			ViewID:   "inspector:device",
			ActionID: act,
		}, &resp); err != nil {
			t.Fatalf("%s: %v", act, err)
		}
	}
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:   "mycode-device-mirror",
		ViewID:     "inspector:device",
		ActionID:   "send_text",
		FormValues: map[string]any{"input_text": "hello mycode"},
	}, &resp); err != nil {
		t.Fatalf("send_text: %v", err)
	}

	runner.mu.Lock()
	if len(runner.taps) != 1 || runner.taps[0] != [2]int{540, 600} {
		t.Fatalf("unexpected taps: %+v", runner.taps)
	}
	if len(runner.swipes) != 1 || runner.swipes[0] != [5]int{540, 1920, 540, 480, 220} {
		t.Fatalf("unexpected swipes: %+v", runner.swipes)
	}
	if len(runner.keys) != 2 || runner.keys[0] != androidKeyBack || runner.keys[1] != androidKeyHome {
		t.Fatalf("unexpected keys: %+v", runner.keys)
	}
	if len(runner.texts) != 1 || runner.texts[0] != "hello mycode" {
		t.Fatalf("unexpected texts: %+v", runner.texts)
	}
	runner.mu.Unlock()

	// 4. Save screenshot returns OpenFilePreview pointing to a written PNG.
	var shotResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-device-mirror",
		ViewID:   "inspector:device",
		ActionID: "save_screenshot",
	}, &shotResp); err != nil {
		t.Fatalf("save_screenshot: %v", err)
	}
	if shotResp.OpenFilePreview == nil || !strings.HasSuffix(shotResp.OpenFilePreview.Path, ".png") {
		t.Fatalf("expected OpenFilePreview PNG, got %+v", shotResp.OpenFilePreview)
	}
	_ = os.Remove(shotResp.OpenFilePreview.Path)

	// 5. Switch to stopped iOS Simulator -> shows Boot empty state -> boot -> opens URL.
	var iosResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-device-mirror",
		ViewID:   "inspector:device",
		ActionID: "select:IOS-UDID-1",
	}, &iosResp); err != nil {
		t.Fatalf("select ios: %v", err)
	}
	if s := findNodeByID(iosResp.Root, "mirror-screen"); s == nil || s.Kind != sdui.NodeEmptyState {
		t.Fatalf("expected stopped iOS simulator to show empty state with boot CTA, got %+v", s)
	}

	var bootResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-device-mirror",
		ViewID:   "inspector:device",
		ActionID: "boot_device",
	}, &bootResp); err != nil {
		t.Fatalf("boot_device: %v", err)
	}
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:   "mycode-device-mirror",
		ViewID:     "inspector:device",
		ActionID:   "open_url",
		FormValues: map[string]any{"open_url": "example.com"},
	}, &resp); err != nil {
		t.Fatalf("open_url: %v", err)
	}
	runner.mu.Lock()
	if len(runner.bootedIDs) != 1 || runner.bootedIDs[0] != "IOS-UDID-1" {
		t.Fatalf("unexpected booted IDs: %+v", runner.bootedIDs)
	}
	if len(runner.openedURLs) != 1 || runner.openedURLs[0] != "https://example.com" {
		t.Fatalf("unexpected opened URLs: %+v", runner.openedURLs)
	}
	runner.mu.Unlock()

	// 6. Visibility toggle pauses background capture cleanly.
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:   "mycode-device-mirror",
		ViewID:     "inspector:device",
		ActionID:   "__host.visibility",
		FormValues: map[string]any{"visible": false},
	}, &resp); err != nil {
		t.Fatalf("visibility false: %v", err)
	}
	eng.mu.Lock()
	if eng.visible || eng.loopCancel != nil {
		eng.mu.Unlock()
		t.Fatal("expected capture loop to stop when panel is hidden")
	}
	eng.mu.Unlock()
}

package sdui

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"mycode/internal/components"
	contractsdui "mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func encodeTestPNG(t *testing.T, w, h int, col color.RGBA) []byte {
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

func TestMapImagePointerContainAndCover(t *testing.T) {
	// Portrait 100x200 image fitted with Contain inside 200x200 box:
	// drawn rect is 100x200 centered at x=[50..150], y=[0..200].
	if _, _, ok := MapImagePointer("contain", 200, 200, 100, 200, 25, 100); ok {
		t.Fatal("expected click inside left letterbox margin to be ignored")
	}
	if _, _, ok := MapImagePointer("contain", 200, 200, 100, 200, 175, 100); ok {
		t.Fatal("expected click inside right letterbox margin to be ignored")
	}
	nx, ny, ok := MapImagePointer("contain", 200, 200, 100, 200, 100, 50)
	if !ok || math.Abs(float64(nx-0.5)) > 1e-4 || math.Abs(float64(ny-0.25)) > 1e-4 {
		t.Fatalf("expected contain center-top (0.5, 0.25), got (%.4f, %.4f, ok=%v)", nx, ny, ok)
	}

	// Cover: 100x200 inside 200x200 scales to 200x400 with offY=-100.
	cx, cy, ok := MapImagePointer("cover", 200, 200, 100, 200, 100, 100)
	if !ok || math.Abs(float64(cx-0.5)) > 1e-4 || math.Abs(float64(cy-0.5)) > 1e-4 {
		t.Fatalf("expected cover center (0.5, 0.5), got (%.4f, %.4f, ok=%v)", cx, cy, ok)
	}
}

func TestRenderNodeImageFileDataURIAndDeltaSwap(t *testing.T) {
	dir := t.TempDir()
	frame1 := filepath.Join(dir, "frame-0.png")
	frame2 := filepath.Join(dir, "frame-1.png")
	if err := os.WriteFile(frame1, encodeTestPNG(t, 90, 180, color.RGBA{R: 10, G: 20, B: 30, A: 255}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(frame2, encodeTestPNG(t, 180, 90, color.RGBA{R: 40, G: 50, B: 60, A: 255}), 0o600); err != nil {
		t.Fatal(err)
	}

	// Reject disallowed non-image file extensions cleanly.
	txtPath := filepath.Join(dir, "secret.txt")
	_ = os.WriteFile(txtPath, []byte("not an image"), 0o600)
	if _, _, _, err := decodeSDUIImage(txtPath, 1280); err == nil {
		t.Fatal("expected non-image extension to be rejected")
	}

	// Accept valid base64 PNG data URI.
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(encodeTestPNG(t, 32, 32, color.RGBA{R: 255, A: 255}))
	if src, w, h, err := decodeSDUIImage(dataURI, 1280); err != nil || src == nil || w != 32 || h != 32 {
		t.Fatalf("expected valid data URI decode 32x32, got src=%v w=%.0f h=%.0f err=%v", src, w, h, err)
	}

	pal := components.NewPalette(true)
	state := NewViewState("inspector:mycode-device-mirror:device", "mycode-device-mirror", "inspector:device")
	root := &contractsdui.UINode{
		ID:   "root",
		Kind: contractsdui.NodeColumn,
		Children: []contractsdui.UINode{
			{
				ID:       "mirror-screen",
				Kind:     contractsdui.NodeImage,
				ActionID: "screen_pointer",
				Props: map[string]any{
					"src":         frame1,
					"rev":         1,
					"height":      360,
					"dark_stage":  true,
					"interactive": true,
					"caption":     "Frame 1",
				},
			},
		},
	}
	if err := state.ApplyResponse(&contractsdui.UIResponse{Root: root}); err != nil {
		t.Fatalf("ApplyResponse: %v", err)
	}

	tester := ui.NewTester(func() {
		ui.Current().SetTheme(components.UITheme(pal))
		ui.Column().Children(func() {
			ui.Dynamic(func() {
				RenderNode(RenderOptions{
					Palette:  pal,
					Locale:   "en",
					ScopeKey: state.ScopeKey,
					PluginID: state.PluginID,
					ViewID:   state.ViewID,
					State:    state,
				}, state.Root.Get())
			})
		})
	}, 420, 600)

	if !tester.HasText("Frame 1") {
		t.Fatalf("expected Frame 1 caption rendered, got %v", tester.Texts())
	}
	slotKey := scopedKey(RenderOptions{ScopeKey: state.ScopeKey, PluginID: state.PluginID, ViewID: state.ViewID}, "mirror-screen@root.0")
	slot := state.ImageSlot(slotKey)
	if slot.Src.Peek() == nil {
		t.Fatal("expected decoded bitmap in ImageSlot")
	}
	if w, h := slot.NaturalSize(); w != 90 || h != 180 {
		t.Fatalf("expected natural size 90x180, got %.0fx%.0f", w, h)
	}

	// Push an incremental NodeDelta swapping to frame 2.
	rep := contractsdui.UINode{
		ID:       "mirror-screen",
		Kind:     contractsdui.NodeImage,
		ActionID: "screen_pointer",
		Props: map[string]any{
			"src":     frame2,
			"rev":     2,
			"height":  360,
			"caption": "Frame 2",
		},
	}
	if err := state.ApplyDelta(contractsdui.NodeDelta{
		TargetNodeID: "mirror-screen",
		Op:           "replace",
		Node:         &rep,
	}); err != nil {
		t.Fatalf("ApplyDelta: %v", err)
	}
	tester.Frame()
	if !tester.HasText("Frame 2") {
		t.Fatalf("expected Frame 2 caption after delta, got %v", tester.Texts())
	}
	if w, h := slot.NaturalSize(); w != 180 || h != 90 {
		t.Fatalf("expected updated natural size 180x90 after delta, got %.0fx%.0f", w, h)
	}
}

func fillRect(img *image.RGBA, x0, y0, x1, y1 int, col color.RGBA) {
	b := img.Bounds()
	if x0 < b.Min.X {
		x0 = b.Min.X
	}
	if y0 < b.Min.Y {
		y0 = b.Min.Y
	}
	if x1 > b.Max.X {
		x1 = b.Max.X
	}
	if y1 > b.Max.Y {
		y1 = b.Max.Y
	}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			img.SetRGBA(x, y, col)
		}
	}
}

func encodeMockMobileScreenPNG(t *testing.T, w, h int, dark bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bg := color.RGBA{R: 246, G: 247, B: 250, A: 255}
	card := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	cardBorder := color.RGBA{R: 224, G: 228, B: 236, A: 255}
	ink := color.RGBA{R: 28, G: 32, B: 42, A: 255}
	muted := color.RGBA{R: 138, G: 146, B: 162, A: 255}
	accent := color.RGBA{R: 42, G: 122, B: 238, A: 255}
	if dark {
		bg = color.RGBA{R: 16, G: 18, B: 23, A: 255}
		card = color.RGBA{R: 26, G: 29, B: 37, A: 255}
		cardBorder = color.RGBA{R: 42, G: 47, B: 58, A: 255}
		ink = color.RGBA{R: 232, G: 236, B: 244, A: 255}
		muted = color.RGBA{R: 118, G: 126, B: 142, A: 255}
		accent = color.RGBA{R: 64, G: 148, B: 255, A: 255}
	}
	fillRect(img, 0, 0, w, h, bg)

	// Status bar indicators left & right (leaving center clear for punch-hole / Dynamic Island).
	fillRect(img, 18, 12, 46, 17, ink)
	fillRect(img, w-46, 12, w-20, 17, ink)

	// Header title bar.
	fillRect(img, 16, 42, w-16, 72, card)
	fillRect(img, 26, 52, 118, 60, ink)
	fillRect(img, w-48, 50, w-24, 62, accent)

	// Content cards.
	for i := 0; i < 4; i++ {
		cy := 86 + i*92
		if cy+76 > h-48 {
			break
		}
		fillRect(img, 15, cy-1, w-15, cy+77, cardBorder)
		fillRect(img, 16, cy, w-16, cy+76, card)
		fillRect(img, 28, cy+14, w/2+32, cy+22, ink)
		fillRect(img, 28, cy+32, w-36, cy+38, muted)
		fillRect(img, 28, cy+46, w-64, cy+52, muted)
	}

	// Bottom CTA bar & gesture indicator pill.
	if h > 120 {
		fillRect(img, 20, h-54, w-20, h-26, accent)
		fillRect(img, w/2-44, h-12, w/2+44, h-8, muted)
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode mock mobile screen: %v", err)
	}
	return buf.Bytes()
}

func saveTestPNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode %s: %v", path, err)
	}
}

func TestRenderPhoneFramedImageVisualAndPointer(t *testing.T) {
	// 1. Validate phoneViewportSize aspect calculations.
	dw, dh, land := phoneViewportSize(1080, 2400, 450)
	if land || dw < 195 || dw > 215 || dh != 450 {
		t.Fatalf("unexpected portrait Pixel viewport: %.0fx%.0f land=%v", dw, dh, land)
	}
	dwIOS, dhIOS, landIOS := phoneViewportSize(1179, 2556, 450)
	if landIOS || dwIOS < 200 || dwIOS > 220 || dhIOS != 450 {
		t.Fatalf("unexpected portrait iOS viewport: %.0fx%.0f land=%v", dwIOS, dhIOS, landIOS)
	}
	dwL, dhL, landL := phoneViewportSize(2400, 1080, 450)
	if !landL || dwL <= dhL || dwL < 380 {
		t.Fatalf("unexpected landscape viewport: %.0fx%.0f land=%v", dwL, dhL, landL)
	}

	dir := t.TempDir()
	androidShot := filepath.Join(dir, "android.png")
	iosShot := filepath.Join(dir, "ios.png")
	landShot := filepath.Join(dir, "landscape.png")
	if err := os.WriteFile(androidShot, encodeMockMobileScreenPNG(t, 270, 600, true), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(iosShot, encodeMockMobileScreenPNG(t, 270, 585, false), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(landShot, encodeMockMobileScreenPNG(t, 520, 240, true), 0o600); err != nil {
		t.Fatal(err)
	}

	shotDir := os.Getenv("MYCODE_SCREENSHOT_DIR")

	renderPair := func(dark bool, shotName string) (*ui.Tester, *[]map[string]any) {
		pal := components.NewPalette(dark)
		state := NewViewState("settings:device-mirror", "mycode-device-mirror", "settings:mobile_use_settings")
		root := &contractsdui.UINode{
			ID:   "pair-root",
			Kind: contractsdui.NodeRow,
			Props: map[string]any{
				"gap":     24,
				"justify": "center",
				"align":   "start",
			},
			Children: []contractsdui.UINode{
				{
					ID:       "android-phone",
					Kind:     contractsdui.NodeImage,
					ActionID: "screen_pointer",
					Props: map[string]any{
						"src":          androidShot,
						"rev":          1,
						"height":       472,
						"device_frame": "android",
						"interactive":  true,
						"caption":      "Pixel 6 · 支持点击与滑动操控 · 1080×2400 · 184ms",
					},
				},
				{
					ID:   "ios-phone",
					Kind: contractsdui.NodeImage,
					Props: map[string]any{
						"src":          iosShot,
						"rev":          1,
						"height":       472,
						"device_frame": "ios",
						"interactive":  false,
						"caption":      "iPhone 16 Pro · iOS 实时镜像 · 1179×2556 · 96ms",
					},
				},
			},
		}
		if err := state.ApplyResponse(&contractsdui.UIResponse{Root: root}); err != nil {
			t.Fatalf("ApplyResponse: %v", err)
		}
		events := &[]map[string]any{}
		tester := ui.NewTester(func() {
			ui.Current().SetTheme(components.UITheme(pal))
			ui.Box().Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Background(pal.Background),
				s.Padding(24),
				s.Align(s.Center),
				s.Justify(s.Center),
			).Children(func() {
				ui.Box().Style(
					s.Width(s.Fill),
					s.Background(pal.Surface),
					s.Radius(14),
					s.BorderWidth(1),
					s.BorderColor(pal.BorderSubtle),
					s.Padding(20),
				).Children(func() {
					ui.Dynamic(func() {
						RenderNode(RenderOptions{
							Palette:  pal,
							Locale:   "zh-Hans",
							ScopeKey: state.ScopeKey,
							PluginID: state.PluginID,
							ViewID:   state.ViewID,
							State:    state,
							OnAction: func(actionID string, vals map[string]any) {
								cp := make(map[string]any, len(vals)+1)
								for k, v := range vals {
									cp[k] = v
								}
								cp["_action"] = actionID
								*events = append(*events, cp)
							},
						}, state.Root.Get())
					})
				})
			})
		}, 760, 620)
		tester.Frame()
		if shotDir != "" && shotName != "" {
			saveTestPNG(t, filepath.Join(shotDir, shotName), tester.Image())
		}
		return tester, events
	}

	testerDark, eventsDark := renderPair(true, "phone-frame-dark.png")
	if !testerDark.HasText("Pixel 6 · 支持点击与滑动操控 · 1080×2400 · 184ms") {
		t.Fatalf("expected Android caption rendered, got %v", testerDark.Texts())
	}
	if !testerDark.HasText("iPhone 16 Pro · iOS 实时镜像 · 1179×2556 · 96ms") {
		t.Fatalf("expected iOS caption rendered, got %v", testerDark.Texts())
	}

	// Tap right in the center of the left (Android) phone OLED screen.
	testerDark.ClickAt(ui.Point{X: 215, Y: 290})
	if len(*eventsDark) == 0 {
		t.Fatal("expected tap on framed Android OLED screen to trigger screen_pointer action")
	}
	tapEv := (*eventsDark)[0]
	if tapEv["_action"] != "screen_pointer" || tapEv["pointer_kind"] != "tap" {
		t.Fatalf("expected tap screen_pointer event, got %#v", tapEv)
	}
	px, _ := tapEv["pointer_x"].(float64)
	py, _ := tapEv["pointer_y"].(float64)
	if px <= 0.1 || px >= 0.9 || py <= 0.1 || py >= 0.9 {
		t.Fatalf("expected normalized tap coordinates inside screen, got (%.3f, %.3f)", px, py)
	}

	// Swipe vertically inside the framed Android OLED screen.
	testerDark.Drag(ui.Point{X: 215, Y: 360}, ui.Point{X: 215, Y: 220})
	if len(*eventsDark) < 2 {
		t.Fatalf("expected swipe gesture to trigger second event, got %d", len(*eventsDark))
	}
	swipeEv := (*eventsDark)[1]
	if swipeEv["pointer_kind"] != "swipe" {
		t.Fatalf("expected swipe event, got %#v", swipeEv)
	}

	// Render Light Mode pair as well.
	renderPair(false, "phone-frame-light.png")

	// Render Landscape phone frame.
	if shotDir != "" {
		pal := components.NewPalette(true)
		state := NewViewState("settings:device-mirror-land", "mycode-device-mirror", "settings:mobile_use_settings")
		root := &contractsdui.UINode{
			ID:       "land-phone",
			Kind:     contractsdui.NodeImage,
			ActionID: "screen_pointer",
			Props: map[string]any{
				"src":          landShot,
				"rev":          1,
				"height":       472,
				"device_frame": "android",
				"interactive":  true,
				"caption":      "Pixel 6 (横屏) · 2400×1080",
			},
		}
		if err := state.ApplyResponse(&contractsdui.UIResponse{Root: root}); err != nil {
			t.Fatal(err)
		}
		testerLand := ui.NewTester(func() {
			ui.Current().SetTheme(components.UITheme(pal))
			ui.Box().Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Background(pal.Background),
				s.Padding(24),
				s.Align(s.Center),
				s.Justify(s.Center),
			).Children(func() {
				ui.Box().Style(
					s.Width(s.Fill),
					s.Background(pal.Surface),
					s.Radius(14),
					s.BorderWidth(1),
					s.BorderColor(pal.BorderSubtle),
					s.Padding(20),
				).Children(func() {
					ui.Dynamic(func() {
						RenderNode(RenderOptions{
							Palette:  pal,
							Locale:   "zh-Hans",
							ScopeKey: state.ScopeKey,
							PluginID: state.PluginID,
							ViewID:   state.ViewID,
							State:    state,
						}, state.Root.Get())
					})
				})
			})
		}, 680, 420)
		testerLand.Frame()
		saveTestPNG(t, filepath.Join(shotDir, "phone-frame-landscape.png"), testerLand.Image())
	}
}

func TestSwitchInlineIconAndLocalAction(t *testing.T) {
	icon := "data:image/png;base64," + base64.StdEncoding.EncodeToString(encodeTestPNG(t, 64, 64, color.RGBA{B: 255, A: 255}))
	for _, src := range []string{icon, "file:///tmp/not-an-icon.png", "https://example.invalid/image.png", ""} {
		pal := components.NewPalette(false)
		state := NewViewState("settings", "demo", "panel")
		action := ""
		opts := RenderOptions{Palette: pal, Locale: "en", ScopeKey: "settings", PluginID: "demo", ViewID: "panel", State: state,
			OnAction: func(id string, _ map[string]any) { action = id }}
		root := &contractsdui.UINode{ID: "row", Kind: contractsdui.NodeSwitch, ActionID: "restore", Props: map[string]any{
			"label": "Test application", "icon_src": src, "state_label": "Hidden", "checked": true,
		}}
		tester := ui.NewTester(func() {
			ui.Current().SetTheme(components.UITheme(pal))
			ui.Column().Style(s.Width(s.Fill)).Children(func() { RenderNode(opts, root) })
		}, 360, 64)
		tester.Frame()
		if src == icon {
			if len(state.imgSlots) != 1 {
				t.Fatal("missing switch icon")
			}
			for _, slot := range state.imgSlots {
				if slot.Src.Peek() == nil {
					t.Fatal("icon failed to decode")
				}
			}
		} else if len(state.imgSlots) != 0 {
			t.Fatal("unexpected external image load")
		}
		if err := tester.Click("Test application"); err != nil || action != "restore" {
			t.Fatalf("switch action failed: %q %v", action, err)
		}
	}
}

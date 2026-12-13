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

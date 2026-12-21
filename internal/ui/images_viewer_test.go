package mycodeui

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func imageTestFrame(t *testing.T, tester *ui.Tester, name string) {
	t.Helper()
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, name+".png"), tester.Image())
	}
}

func imageTestClick(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	if err := tester.Click(label); err != nil {
		t.Fatalf("click %q: %v", label, err)
	}
	tester.Frame()
}

func TestAttachmentImageMenus(t *testing.T) {
	dir := t.TempDir()
	sent, draft := filepath.Join(dir, "workspace.png"), filepath.Join(dir, "draft.png")
	// Realistic artwork from a local, synthetic workspace. Never copy the
	// user's actual screen or clipboard during a headless test.
	demo, window := newHeadlessApp(false, "zh-Hans")
	demo.Sync()
	window.Frame()
	window.Advance(time.Second)
	savePNG(t, sent, window.Image())
	writeSolidPNG(t, draft, 920, 540, color.RGBA{R: 60, G: 130, B: 230, A: 255}, time.Now())
	original, err := os.ReadFile(draft)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dark   bool
		locale string
	}{{false, "zh-Hans"}, {true, "en"}} {
		t.Run(tc.locale, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			th, tab := app.activeThread(), app.activeTab()
			th.Messages = []*Message{{ID: "sent", IsUser: true, Text: "MyCode", Attachments: []Attachment{{ID: "a", Name: "workspace.png", Path: sent, IsImage: true}}}}
			tab.Attachments = []Attachment{{ID: "b", Name: "draft.png", Path: draft, IsImage: true}}
			app.Sync()
			tester.Frame()
			captured := map[string]bool{}
			menu := func(name string, removable bool) {
				t.Helper()
				if err := tester.RightClick(name); err != nil {
					t.Fatal(err)
				}
				tester.Frame()
				tester.Advance(150 * time.Millisecond)
				if !captured[name] {
					captured[name] = true
					imageTestFrame(t, tester, "mycode-menu-"+tc.locale+"-"+name[:len(name)-4])
				}
				for _, k := range []string{"image.view", "image.copy", "image.save", "link.copyPath"} {
					if !tester.HasText(app.t(k)) {
						t.Fatalf("missing menu item %s", k)
					}
				}
				if tester.HasText(app.t("image.remove")) != removable || app.LightboxImagePath != "" {
					t.Fatal("wrong attachment menu or unexpected preview")
				}
			}
			menu("workspace.png", false)
			imageTestClick(t, tester, app.t("image.view"))
			if app.LightboxImagePath != sent || len(app.LightboxImages) != 1 {
				t.Fatal("wrong conversation image or gallery")
			}
			tester.Advance(400 * time.Millisecond)
			imageTestFrame(t, tester, "mycode-studio-"+tc.locale)
			imageTestClick(t, tester, app.t("image.mark"))
			tester.Drag(ui.Point{X: 550, Y: 240}, ui.Point{X: 800, Y: 240})
			tester.Frame()
			imageTestFrame(t, tester, "mycode-studio-mark-"+tc.locale)
			imageTestClick(t, tester, app.t("image.undo"))
			tester.Resize(680, 480)
			tester.Frame()
			imageTestFrame(t, tester, "mycode-studio-compact-"+tc.locale)
			tester.Resize(1320, 840)
			tester.Frame()
			tester.Key(0, ui.KeyEscape)
			tester.Frame()
			menu("draft.png", true)
			imageTestClick(t, tester, app.t("image.copy"))
			data, err := tester.ClipboardData().Read(transfer.PNG)
			if err != nil || !bytes.Equal(data, original) {
				t.Fatalf("clipboard did not get original PNG: %v, %d bytes", err, len(data))
			}
			app.attachmentDir = t.TempDir()
			imageTestClick(t, tester, app.t("chat.composerPlaceholder"))
			tester.Key(ui.Cmd, ui.KeyV)
			tester.Frame()
			if len(tab.Attachments) != 2 || tab.Attachments[1].Thumb == nil {
				t.Fatal("could not paste the copied image into the composer")
			}
			if pasted, err := os.ReadFile(tab.Attachments[1].Path); err != nil || !bytes.Equal(pasted, original) {
				t.Fatal("pasted attachment is not the original PNG")
			}
			menu("draft.png", true)
			imageTestClick(t, tester, app.t("link.copyPath"))
			if tester.Clipboard() != draft {
				t.Fatal("wrong path")
			}
			menu("draft.png", true)
			imageTestClick(t, tester, app.t("image.remove"))
			if len(tab.Attachments) != 1 || tab.Attachments[0].ID == "b" || len(th.Messages[0].Attachments) != 1 {
				t.Fatal("removal did not affect only the draft")
			}
		})
	}
}

func TestImageEditAndExport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "original.png")
	writeSolidPNG(t, path, 640, 360, color.RGBA{R: 60, G: 140, B: 225, A: 255}, time.Now())
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	app, tester := newHeadlessApp(false, "zh-Hans")
	app.openImageLightboxWithList([]string{path, filepath.Join(dir, "another.png")}, path)
	app.Sync()
	tester.Frame()
	click := func(k string) { t.Helper(); imageTestClick(t, tester, app.t("image."+k)) }
	click("mark")
	tester.Drag(ui.Point{X: 540, Y: 410}, ui.Point{X: 780, Y: 410})
	tester.Frame()
	v := app.viewer
	if v.pixels == nil || v.pixels.NRGBAAt(320, 177).R < 180 {
		t.Fatal("missing ink at center")
	}
	ink := v.pixels
	click("undo")
	if v.pixels != nil {
		t.Fatal("undo did not restore original")
	}
	click("redo")
	if v.pixels != ink {
		t.Fatal("redo failed")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.viewer != v || v.discard == nil {
		t.Fatal("Escape lost unsaved changes")
	}
	click("continue")
	tester.Key(0, ui.KeyRight)
	tester.Frame()
	if app.LightboxImagePath != path || v.discard == nil {
		t.Fatal("unguarded navigation")
	}
	click("continue")
	click("comment")
	tester.Type("中文 <&>")
	tester.Frame()
	click("apply")
	if v.pixels == ink || v.pixels == nil || bytes.Equal(v.pixels.Pix, ink.Pix) {
		t.Fatal("missing comment")
	}
	imageTestFrame(t, tester, "mycode-studio-note")
	click("resize")
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("320")
	tester.Frame()
	click("apply")
	if v.pixels.Bounds() != image.Rect(0, 0, 320, 180) {
		t.Fatalf("incorrect dimensions %v", v.pixels.Bounds())
	}
	tester.Key(ui.Cmd, ui.KeyC)
	tester.Frame()
	data, err := tester.ClipboardData().Read(transfer.PNG)
	if err != nil {
		t.Fatal(err)
	}
	im, err := png.Decode(bytes.NewReader(data))
	if err != nil || im.Bounds() != v.pixels.Bounds() {
		t.Fatal("copy did not include edits")
	}
	dest := filepath.Join(dir, "original-edited.png")
	app.saveFileFunc = func(name string) (string, error) {
		if name != filepath.Base(dest) {
			t.Fatalf("unexpected name %s", name)
		}
		return dest, nil
	}
	click("save")
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("edited copy does not match clipboard")
	}
	if err := saveImageCopy(path, path, got); err == nil {
		t.Fatal("overwriting original should fail")
	}
	if got, err = os.ReadFile(path); err != nil || !bytes.Equal(got, original) {
		t.Fatal("source changed")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.LightboxImagePath != "" {
		t.Fatal("saved viewer did not close")
	}
}

func TestImageMenuInlineData(t *testing.T) {
	data := writeSyntheticPNGBytes(t, 400, 260)
	target := "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
	app, tester := newHeadlessApp(true, "en")
	app.activeThread().Messages = []*Message{{ID: "inline", Text: "![Diagram](" + target + ")"}}
	app.Sync()
	tester.Frame()
	if err := tester.RightClick("Diagram"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText(app.t("link.copyPath")) || tester.HasText(app.t("image.copyLink")) {
		t.Fatal("invalid actions for inline data")
	}
	imageTestClick(t, tester, app.t("image.actual"))
	if app.LightboxImagePath != target || app.LightboxZoom != 1 {
		t.Fatal("failed to open at actual size")
	}
	tester.RightClickAt(ui.Point{X: 660, Y: 410})
	tester.Frame()
	imageTestClick(t, tester, app.t("image.copy"))
	got, err := tester.ClipboardData().Read(transfer.PNG)
	if err != nil || !bytes.Equal(data, got) {
		t.Fatal("inline copy mismatch")
	}
}

func TestImageEditPixels(t *testing.T) {
	im := image.NewNRGBA(image.Rect(0, 0, 50, 50))
	for y := range 50 {
		for x := range 50 {
			im.Set(x, y, color.White)
			if x > 10 && x < 40 && y > 10 && y < 40 {
				im.Set(x, y, color.Black)
			}
		}
	}
	im.Set(20, 20, color.White)
	clearImageBackground(im)
	if im.NRGBAAt(1, 1).A != 0 || im.NRGBAAt(20, 20).A != 255 || im.NRGBAAt(23, 23).A != 255 {
		t.Fatal("background removal must respect enclosed areas")
	}
	strokeImage(im, []ui.Point{{X: 20, Y: 20}}, 8, color.NRGBA{})
	if im.NRGBAAt(20, 20).A != 0 || im.NRGBAAt(30, 30).A != 255 {
		t.Fatal("unexpected eraser footprint")
	}
	if canEditSize(32768, 32768) || canEditSize(1, -5) {
		t.Fatal("invalid resize accepted")
	}
}

func TestImageExportPhotoOrientation(t *testing.T) {
	im := image.NewRGBA(image.Rect(0, 0, 32, 16))
	for y := range 16 {
		for x := range 16 {
			im.Set(x, y, color.White)
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, im, nil); err != nil {
		t.Fatal(err)
	}
	// A JPEG with the EXIF rotate-90-clockwise tag.
	app1 := []byte{0xff, 0xe1, 0, 34, 'E', 'x', 'i', 'f', 0, 0, 'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 1, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
	photo := bytes.Join([][]byte{b.Bytes()[:2], app1, b.Bytes()[2:]}, nil)
	read := func() ([]byte, error) { return photo, nil }
	original, ext, err := imageExport(read, nil, true)
	if err != nil || ext != "jpg" || !bytes.Equal(original, photo) {
		t.Fatal("save must preserve original format and metadata")
	}
	clip, ext, err := imageExport(read, nil, false)
	if err != nil || ext != "png" {
		t.Fatal("photo copy failed")
	}
	result, err := png.Decode(bytes.NewReader(clip))
	if err != nil || result.Bounds() != image.Rect(0, 0, 16, 32) || color.GrayModel.Convert(result.At(6, 4)).(color.Gray).Y < 200 {
		t.Fatal("photo and thumbnail orientations disagree")
	}
}

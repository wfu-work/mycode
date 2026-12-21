package mycodeui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func makeSyntheticPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 56, G: 189, B: 248, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode synthetic png: %v", err)
	}
	return buf.Bytes()
}

func TestComposerDropFilesAndFoldersInSplitPanes(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	chatTab := app.activeTab()
	app.ToggleSplit()
	blankTab := app.activeTab()
	tester.Frame()

	folder := filepath.Join(t.TempDir(), "reference images.png")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(folder, "notes.txt")
	if err := os.WriteFile(file, []byte("Synthetic notes"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		label string
		tab   *ChatTab
		other *ChatTab
	}{
		{app.t("chat.composerPlaceholder"), chatTab, blankTab},
		{app.t("blank.placeholder"), blankTab, chatTab},
	} {
		bounds, ok := tester.Find(tc.label)
		if !ok || !tester.DropFiles(ui.Point{X: bounds.X + bounds.W/2, Y: bounds.Y + bounds.H/2}, file, folder, folder) {
			t.Fatalf("composer %q did not accept drop", tc.label)
		}
		tester.Frame()
		if got := tc.tab.Attachments; len(got) != 2 || got[0].Path != file || got[1].Path != folder || got[1].IsImage {
			t.Fatalf("expected one file and one folder in %q, got %+v", tc.label, got)
		}
		if len(tc.other.Attachments) != 0 {
			t.Fatalf("drop into %q changed the other draft: %+v", tc.label, tc.other.Attachments)
		}
		prompt, images, files := buildAgentPromptWithFiles("Use these references", tc.tab.Attachments)
		if !strings.Contains(prompt, "[Attached folder: "+folder+"]") || len(images) != 0 || len(files) != 1 || files[0] != file {
			t.Fatalf("expected a folder reference and a file attachment, got prompt %q, images %v, files %v", prompt, images, files)
		}
		if err := tester.Click("Remove " + filepath.Base(folder)); err != nil {
			t.Fatal(err)
		}
		if err := tester.Click("Remove " + filepath.Base(file)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestComposerPasteImageFilesDragDropAndSend(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	app.attachmentDir = t.TempDir()

	// Make active thread non-demo with a mock runner so we can verify req.Prompt & req.Images.
	runner := &mockAgentRunner{}
	app.Runner = runner
	th := app.activeThread()
	th.IsDemo = false

	// Create synthetic local files for file paste, drag-and-drop, and file picker.
	sampleDir := t.TempDir()
	docPath := filepath.Join(sampleDir, "architecture.md")
	if err := os.WriteFile(docPath, []byte("# Architecture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dropPath := filepath.Join(sampleDir, "trace.log")
	if err := os.WriteFile(dropPath, []byte("ERROR: timeout\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pickPath := filepath.Join(sampleDir, "mockup.png")
	pngBytes := makeSyntheticPNG(t, 48, 48)
	if err := os.WriteFile(pickPath, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	tab := app.activeTab()
	placeholder := "向当前项目中的 Agent 发送消息，或描述下一步修改…"

	// 1. Focus composer textarea and paste a PNG screenshot via Cmd+V.
	if err := tester.Click(placeholder); err != nil {
		t.Fatalf("focus composer textarea: %v", err)
	}
	tester.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes))))
	tester.Key(ui.Cmd, ui.KeyV)
	if len(tab.Attachments) != 1 || !tab.Attachments[0].IsImage || tab.Attachments[0].Thumb == nil {
		t.Fatalf("expected 1 pasted PNG image attachment with decoded thumbnail, got %+v", tab.Attachments)
	}
	if _, err := os.Stat(tab.Attachments[0].Path); err != nil {
		t.Fatalf("expected pasted PNG saved on disk at %q: %v", tab.Attachments[0].Path, err)
	}
	if tab.ComposerInput != "" {
		t.Fatalf("expected image paste not to insert stray text, got %q", tab.ComposerInput)
	}

	// 2. Paste a copied local file via Cmd+V (simulating Finder Cmd+C -> Cmd+V).
	fileData, err := transfer.FileData(docPath)
	if err != nil {
		t.Fatalf("transfer.FileData: %v", err)
	}
	tester.SetClipboardData(fileData)
	tester.Key(ui.Cmd, ui.KeyV)
	if len(tab.Attachments) != 2 || tab.Attachments[1].Name != "architecture.md" {
		t.Fatalf("expected architecture.md attached via Cmd+V, got %+v", tab.Attachments)
	}

	// 3. Pasting plain text still inserts into the textarea normally.
	tester.SetClipboard("请结合这两份附件排查问题")
	tester.Key(ui.Cmd, ui.KeyV)
	if !strings.Contains(tab.ComposerInput, "请结合这两份附件排查问题") {
		t.Fatalf("expected plain text paste to work normally, got %q", tab.ComposerInput)
	}

	// 4. Attach a file via the "+" context menu -> Files.
	app.pickFilesFunc = func() ([]string, error) {
		return []string{pickPath}, nil
	}
	if err := tester.Click("添加上下文"); err != nil {
		t.Fatalf("click + add context button: %v", err)
	}
	if err := tester.Click("文件"); err != nil {
		t.Fatalf("click Files in context menu: %v", err)
	}
	if len(tab.Attachments) != 3 || tab.Attachments[2].Name != "mockup.png" {
		t.Fatalf("expected mockup.png attached via context menu file picker, got %+v", tab.Attachments)
	}

	// 5. Drag & drop a file onto the composer surface.
	if b, ok := tester.Find(placeholder); ok {
		if !tester.DropFiles(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2}, dropPath) {
			t.Fatalf("expected composer surface to accept dropped files")
		}
		tester.Frame()
	} else {
		t.Fatalf("could not locate composer bounds for drop test")
	}
	if len(tab.Attachments) != 4 || tab.Attachments[3].Name != "trace.log" {
		t.Fatalf("expected trace.log attached via drag-and-drop, got %+v", tab.Attachments)
	}

	// 6. Remove trace.log via its chip close button.
	if err := tester.Click("移除 trace.log"); err != nil {
		t.Fatalf("remove trace.log attachment chip: %v", err)
	}
	if len(tab.Attachments) != 3 {
		t.Fatalf("expected 3 attachments after removing trace.log, got %d", len(tab.Attachments))
	}

	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-composer-attachments-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-composer-attachments-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
	}

	// 7. Send the message -> attachments move to user bubble & runner gets paths + Images.
	if err := tester.Click("发送"); err != nil {
		t.Fatalf("click 发送: %v", err)
	}
	if len(tab.Attachments) != 0 {
		t.Fatalf("expected composer attachments cleared after send, got %d", len(tab.Attachments))
	}

	// Wait briefly for runner.Start goroutine to record the request.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		runner.mu.Lock()
		n := len(runner.requests)
		runner.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.requests) != 1 {
		t.Fatalf("expected 1 runner request, got %d", len(runner.requests))
	}
	req := runner.requests[0]
	if len(req.Images) != 2 {
		t.Fatalf("expected 2 image paths forwarded on RunRequest.Images, got %v", req.Images)
	}
	if !strings.Contains(req.Prompt, "[Attached image:") || !strings.Contains(req.Prompt, "[Attached file: "+docPath+"]") {
		t.Fatalf("expected attached image and file paths in agent prompt, got %q", req.Prompt)
	}
}

func TestUserMessageAndComposerSquareImageThumbnails(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()
	app.attachmentDir = t.TempDir()
	runner := &mockAgentRunner{}
	app.Runner = runner
	th := app.activeThread()
	th.IsDemo = false
	tab := app.activeTab()

	sampleDir := t.TempDir()
	imgPath := filepath.Join(sampleDir, "square-shot-preview.png")
	if err := os.WriteFile(imgPath, makeSyntheticPNG(t, 120, 80), 0o644); err != nil {
		t.Fatal(err)
	}
	img2Path := filepath.Join(sampleDir, "second-shot-remove.png")
	if err := os.WriteFile(img2Path, makeSyntheticPNG(t, 80, 120), 0o644); err != nil {
		t.Fatal(err)
	}

	app.addAttachmentPathsToTab(tab, []string{imgPath, img2Path})
	app.markChat()
	tester.Resize(1280, 820)
	tester.Frame()

	// 1. Composer image attachments must render as fixed squares (no visible filename/size text).
	compRect, ok := tester.Find("square-shot-preview.png")
	if !ok {
		t.Fatalf("expected composer image preview button accessible by label")
	}
	if compRect.W != compRect.H || compRect.W < 44 || compRect.W > 64 {
		t.Fatalf("expected composer image tile to be a fixed square (~52px), got %.1fx%.1f", compRect.W, compRect.H)
	}
	if st, err := os.Stat(imgPath); err == nil && tester.HasText(formatByteSize(st.Size())) {
		t.Fatalf("expected composer square image tile to hide file size label %q", formatByteSize(st.Size()))
	}

	// Clicking the composer square thumbnail opens the lightbox preview.
	if err := tester.Click("square-shot-preview.png"); err != nil {
		t.Fatalf("click composer image thumbnail for preview: %v", err)
	}
	tester.Frame()
	if app.LightboxImagePath != imgPath || len(app.LightboxImages) != 2 {
		t.Fatalf("expected lightbox opened on %q with 2 images, got path=%q list=%v", imgPath, app.LightboxImagePath, app.LightboxImages)
	}
	app.closeImageLightbox()
	app.markOverlays()
	tester.Frame()

	// Clicking the corner remove button removes second-shot-remove.png without opening preview.
	if err := tester.Click("移除 second-shot-remove.png"); err != nil {
		t.Fatalf("click corner remove button on composer image tile: %v", err)
	}
	tester.Frame()
	if len(tab.Attachments) != 1 || tab.Attachments[0].Name != "square-shot-preview.png" {
		t.Fatalf("expected only square-shot-preview.png remaining, got %+v", tab.Attachments)
	}
	if app.LightboxImagePath != "" {
		t.Fatalf("expected remove click not to open lightbox, got %q", app.LightboxImagePath)
	}

	// 2. Sent user message renders image outside & strictly ABOVE the text bubble as a square with no filename text.
	const promptText = "请检查这张正方形置顶预览图"
	tab.ComposerInput = promptText
	app.markChat()
	tester.Frame()
	if err := tester.Click("发送"); err != nil {
		t.Fatalf("click 发送: %v", err)
	}
	tester.Frame()

	sentImgRect, ok := tester.Find("square-shot-preview.png")
	if !ok {
		t.Fatalf("expected sent user message image thumbnail button")
	}
	if sentImgRect.W != sentImgRect.H || sentImgRect.W < 56 || sentImgRect.W > 80 {
		t.Fatalf("expected sent user image tile to be a fixed square (~68px), got %.1fx%.1f", sentImgRect.W, sentImgRect.H)
	}
	sentTextRect, ok := tester.Find(promptText)
	if !ok {
		t.Fatalf("expected sent user text bubble %q", promptText)
	}
	if sentImgRect.Y+sentImgRect.H >= sentTextRect.Y {
		t.Fatalf("expected sent user image strictly above text bubble: img bottom=%.1f, text top=%.1f",
			sentImgRect.Y+sentImgRect.H, sentTextRect.Y)
	}

	// Clicking sent user image opens the lightbox.
	if err := tester.Click("square-shot-preview.png"); err != nil {
		t.Fatalf("click sent user image thumbnail: %v", err)
	}
	tester.Frame()
	if app.LightboxImagePath != imgPath {
		t.Fatalf("expected lightbox opened for sent image %q, got %q", imgPath, app.LightboxImagePath)
	}
}

// A real window decodes restored attachments after the virtual list has
// mounted the user row. A synchronous first paint can mask a stale placeholder.
func TestMountedAttachmentThumbnailAfterDecode(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			a, tester := newHeadlessApp(dark, "zh-Hans")
			defer a.Close()
			path := filepath.Join(t.TempDir(), "phone.png")
			writeSolidPNG(t, path, 90, 200, color.RGBA{R: 28, G: 204, B: 76, A: 255}, time.Now())
			att := Attachment{ID: "att1", Name: "phone.png", IsImage: true, Path: path}
			a.activeThread().Messages = []*Message{{ID: "msg1", IsUser: true, Text: "photo", Attachments: []Attachment{att}}}
			// Hold the first read until the placeholder is on screen.
			entry := a.imageCache.get(imageCacheKey(path))
			entry.loading = true
			a.Sync()
			tester.Frame()
			tester.Advance(400 * time.Millisecond)
			rect, ok := tester.Find(att.Name)
			if !ok {
				t.Fatal("missing image button")
			}
			green := func() bool {
				px := sampleCenterRGBA(tester.Image(), rect)
				return px.G > 160 && px.R < 70 && px.B < 110
			}
			if green() {
				t.Fatal("unexpected pixels before decode")
			}
			result := readLocalImage(path, imagePreviewSide, time.Time{}, 0)
			if result.err != nil || result.src == nil {
				t.Fatalf("decode: %v", result.err)
			}
			entry.loading, entry.done = false, true
			a.imageCache.replace(entry, result)
			a.markChat()
			tester.Frame()
			if !green() {
				t.Fatalf("mounted row kept the placeholder after decode: %v", sampleCenterRGBA(tester.Image(), rect))
			}
			if err := tester.Click(att.Name); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if a.LightboxImagePath != path {
				t.Fatal("restored preview did not open")
			}
		})
	}
}

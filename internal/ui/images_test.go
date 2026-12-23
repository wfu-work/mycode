package mycodeui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func testFileURL(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path}
	return u.String()
}

func TestParseWindowsFileRef(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows file path semantics")
	}
	for _, tc := range []struct {
		url  string
		path string
	}{
		{"file://sample-server/shared/dir%20name/sample%2520.go#L7", `\\sample-server\shared\dir name\sample%20.go`},
		{"file:///C:/sample/dir%20name/file.go#L7", `C:\sample\dir name\file.go`},
		{"file://C:/sample/file.go#L7", `C:\sample\file.go`},
	} {
		path, line, _ := parseLocalFileRef(tc.url, t.TempDir())
		if path != tc.path || line != 7 {
			t.Errorf("parseLocalFileRef(%q) = %q at line %d, want %q at line 7", tc.url, path, line, tc.path)
		}
	}
}

func writeSyntheticJPEG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8((x * 255) / max(w, 1)), G: uint8((y * 255) / max(h, 1)), B: 180, A: 255})
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeSyntheticPNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 70, G: 140, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestResolveLocalImagePathAndExtractLinkedLocalImages(t *testing.T) {
	tmp := t.TempDir()
	portrait := filepath.Join(tmp, "dir with space", "portrait_1.jpg")
	inlineImg := filepath.Join(tmp, "already_inline.png")
	backtickImg := filepath.Join(tmp, "snap.png")
	nonImg := filepath.Join(tmp, "main.go")

	writeSyntheticJPEG(t, portrait, 300, 400)
	if err := os.WriteFile(inlineImg, writeSyntheticPNGBytes(t, 120, 80), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backtickImg, writeSyntheticPNGBytes(t, 100, 100), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nonImg, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	md := "已生成照片：\n\n" +
		"- 图片文件：[portrait_1.jpg](file://" + filepath.ToSlash(filepath.Join(tmp, "dir%20with%20space", "portrait_1.jpg")) + ")\n" +
		"- 重复引用：[again](file://" + filepath.ToSlash(filepath.Join(tmp, "dir%20with%20space", "portrait_1.jpg")) + ")\n" +
		"- 代码文件：[main.go](file://" + filepath.ToSlash(nonImg) + ")\n" +
		"- 内联图片：![inline](file://" + filepath.ToSlash(inlineImg) + ")\n" +
		"- 截图路径：`" + backtickImg + "`\n" +
		"- 不存在：[missing.png](file://" + filepath.ToSlash(filepath.Join(tmp, "missing.png")) + ")\n"

	got := extractLinkedLocalImages(md, tmp)
	if len(got) != 2 {
		t.Fatalf("extractLinkedLocalImages() returned %d items (%v), want 2 ([portrait, backtickImg])", len(got), got)
	}
	if got[0] != portrait {
		t.Fatalf("got[0] = %q, want %q", got[0], portrait)
	}
	if got[1] != backtickImg {
		t.Fatalf("got[1] = %q, want %q", got[1], backtickImg)
	}
}

func TestLoadMarkdownImageSupportsFileURLRelativeAndDataURI(t *testing.T) {
	tmp := t.TempDir()
	jpgPath := filepath.Join(tmp, "sample.jpg")
	writeSyntheticJPEG(t, jpgPath, 240, 320)

	app := NewApp()
	app.DisableLiveTerminal()
	app.Threads[0].WorktreePath = tmp
	app.ActiveThreadID = app.Threads[0].ID

	// 1. file:// URL
	src, err := app.loadMarkdownImage("file://" + filepath.ToSlash(jpgPath))
	if err != nil || src == nil {
		t.Fatalf("loadMarkdownImage(file://) failed: src=%v err=%v", src, err)
	}
	if w, h := ui.ImageSize(src); w != 240 || h != 320 {
		t.Fatalf("file:// image size = %.0fx%.0f, want 240x320", w, h)
	}

	// 2. Relative path against active thread WorktreePath
	relSrc, err := app.loadMarkdownImage("sample.jpg")
	if err != nil || relSrc == nil {
		t.Fatalf("loadMarkdownImage(relative) failed: src=%v err=%v", relSrc, err)
	}

	// 3. data:image/png;base64,... URI
	pngBytes := writeSyntheticPNGBytes(t, 32, 24)
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	dataSrc, err := app.loadMarkdownImage(dataURI)
	if err != nil || dataSrc == nil {
		t.Fatalf("loadMarkdownImage(data URI) failed: src=%v err=%v", dataSrc, err)
	}
	if w, h := ui.ImageSize(dataSrc); w != 32 || h != 24 {
		t.Fatalf("data URI image size = %.0fx%.0f, want 32x24", w, h)
	}
}

func TestChatRendersLinkedImagePreviewAndLightbox(t *testing.T) {
	tmp := t.TempDir()
	jpgPath := filepath.Join(tmp, "portrait_demo.jpg")
	writeSyntheticJPEG(t, jpgPath, 300, 400)

	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	th.WorktreePath = tmp
	th.Messages = []*Message{
		{ID: "m-u1", IsUser: true, Text: "生成一张示例图片"},
		{
			ID:   "m-a1",
			Text: "已为你生成照片：\n\n- 图片文件：[portrait_demo.jpg](file://" + filepath.ToSlash(jpgPath) + ")\n",
		},
	}

	app.Sync()
	tester.Frame()
	if _, ok := tester.Find("portrait_demo.jpg"); !ok {
		t.Fatalf("expected linked image preview caption portrait_demo.jpg to render")
	}

	// Clicking the image preview opens the in-app Lightbox.
	if err := tester.Click("portrait_demo.jpg"); err != nil {
		t.Fatalf("click image preview: %v", err)
	}
	if app.LightboxImagePath != jpgPath {
		t.Fatalf("expected LightboxImagePath = %q, got %q", jpgPath, app.LightboxImagePath)
	}
	tester.Frame()

	// Pressing Esc closes the Lightbox.
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.LightboxImagePath != "" {
		t.Fatalf("expected Esc to close lightbox, got %q", app.LightboxImagePath)
	}
}

func TestParseLocalFileRefAndCodeLinkPreview(t *testing.T) {
	tmp := t.TempDir()
	codeFile := filepath.Join(tmp, "internal", "chat.go")
	if err := os.MkdirAll(filepath.Dir(codeFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codeFile, []byte("package internal\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	p1, l1, c1 := parseLocalFileRef("file://"+filepath.ToSlash(codeFile)+"#L42-L58", tmp)
	if p1 != codeFile || l1 != 42 || c1 != 0 {
		t.Fatalf("parseLocalFileRef(#L42-L58) = (%q, %d, %d), want (%q, 42, 0)", p1, l1, c1, codeFile)
	}
	p2, l2, c2 := parseLocalFileRef("internal/chat.go:120:8", tmp)
	if p2 != codeFile || l2 != 120 || c2 != 8 {
		t.Fatalf("parseLocalFileRef(:120:8) = (%q, %d, %d), want (%q, 120, 8)", p2, l2, c2, codeFile)
	}
	p3, l3, c3 := parseLocalFileRef("internal/chat.go:120-140", tmp)
	if p3 != codeFile || l3 != 120 || c3 != 0 {
		t.Fatalf("parseLocalFileRef(:120-140) = (%q, %d, %d), want (%q, 120, 0)", p3, l3, c3, codeFile)
	}

	app := NewApp()
	app.DisableLiveTerminal()
	app.Threads[0].WorktreePath = tmp
	app.ActiveThreadID = app.Threads[0].ID

	dest, ok := app.resolveCodeLink("internal/chat.go:15:3")
	if !ok || dest == "" {
		t.Fatalf("expected resolveCodeLink to match existing code file, got (%q, %v)", dest, ok)
	}
	rangeDest, okRange := app.resolveCodeLink("internal/chat.go:120-140")
	if !okRange || !strings.HasSuffix(rangeDest, "#L120-L140") {
		t.Fatalf("expected resolveCodeLink(:120-140) to preserve #L120-L140, got (%q, %v)", rangeDest, okRange)
	}
	if _, ok := app.resolveCodeLink("sync.Mutex"); ok {
		t.Fatalf("expected non-file identifier sync.Mutex not to become a CodeLink")
	}

	app.openEditorFileFunc = func(_ int, path string, _, _ int) {
		t.Errorf("code link launched an external editor for %q", path)
	}
	app.openMarkdownLink(dest)
	pf := app.activePreviewFile()
	if !app.ShowDiff || pf == nil || pf.Path != "internal/chat.go" || pf.PanelDiff.New.String() != "package internal\n" {
		t.Fatalf("expected code link to preview internal/chat.go, got panel=%v file=%+v", app.ShowDiff, pf)
	}
}

func writeSolidPNG(t *testing.T, path string, w, h int, col color.RGBA, modTime time.Time) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, col)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if !modTime.IsZero() {
		if err := os.Chtimes(path, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}
}

func sampleCenterRGBA(frame *image.RGBA, r ui.Rect) color.RGBA {
	cx := int(r.X + r.W/2)
	cy := int(r.Y + r.H/2)
	b := frame.Bounds()
	if cx < b.Min.X || cx >= b.Max.X || cy < b.Min.Y || cy >= b.Max.Y {
		return color.RGBA{}
	}
	return frame.RGBAAt(cx, cy)
}

func TestInlineMarkdownImageReloadsWhenOverwrittenOnDisk(t *testing.T) {
	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "settings-preview.png")
	t1 := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	t2 := t1.Add(5 * time.Second)

	// Turn 1: solid red PNG.
	writeSolidPNG(t, imgPath, 240, 140, color.RGBA{R: 220, G: 35, B: 35, A: 255}, t1)

	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	th.WorktreePath = tmp
	th.Messages = []*Message{
		{ID: "m-u1", IsUser: true, Text: "截图看看"},
		{ID: "m-a1", Text: "![ShotV1](" + filepath.ToSlash(imgPath) + ")"},
	}

	app.Sync()
	tester.Frame()
	el1, ok := tester.Find("ShotV1")
	if !ok {
		t.Fatalf("expected inline image ShotV1 to render")
	}
	px1 := sampleCenterRGBA(tester.Image(), el1)
	if px1.R < 180 || px1.B > 80 {
		t.Fatalf("expected initial image pixel to be red, got %+v (bounds=%+v)", px1, el1)
	}

	// Turn 2: overwrite the exact same file path on disk with a solid blue PNG.
	writeSolidPNG(t, imgPath, 240, 140, color.RGBA{R: 35, G: 90, B: 230, A: 255}, t2)
	th.Messages = append(th.Messages,
		&Message{ID: "m-u2", IsUser: true, Text: "更新后再截一张"},
		&Message{ID: "m-a2", Text: "![ShotV2](" + filepath.ToSlash(imgPath) + ")"},
	)

	app.Sync()
	tester.Frame()
	el2, ok := tester.Find("ShotV2")
	if !ok {
		t.Fatalf("expected inline image ShotV2 to render")
	}
	px2 := sampleCenterRGBA(tester.Image(), el2)
	if px2.B < 180 || px2.R > 80 {
		t.Fatalf("expected overwritten image pixel to be blue (fresh from disk, not stale red cache), got %+v (bounds=%+v)", px2, el2)
	}

	// Clicking an inline local Markdown image opens MyCode's Lightbox.
	if err := tester.Click("ShotV2"); err != nil {
		t.Fatalf("click inline markdown image: %v", err)
	}
	if app.LightboxImagePath != imgPath {
		t.Fatalf("expected LightboxImagePath = %q after clicking inline image, got %q", imgPath, app.LightboxImagePath)
	}
}

func TestRelativeMarkdownImagesDoNotCollideAcrossWorktrees(t *testing.T) {
	wtA := t.TempDir()
	wtB := t.TempDir()
	now := time.Now().Truncate(time.Second)

	writeSolidPNG(t, filepath.Join(wtA, "preview.png"), 200, 120, color.RGBA{R: 220, G: 40, B: 40, A: 255}, now)
	writeSolidPNG(t, filepath.Join(wtB, "preview.png"), 200, 120, color.RGBA{R: 35, G: 195, B: 75, A: 255}, now)

	app, tester := newHeadlessApp(false, "en")
	if len(app.Threads) < 2 {
		t.Fatalf("expected at least 2 seeded threads")
	}
	thA, thB := app.Threads[0], app.Threads[1]
	thA.WorktreePath = wtA
	thA.Messages = []*Message{
		{ID: "m-a-u1", IsUser: true, Text: "show A"},
		{ID: "m-a-1", Text: "![ShotA](preview.png)"},
	}
	thB.WorktreePath = wtB
	thB.Messages = []*Message{
		{ID: "m-b-u1", IsUser: true, Text: "show B"},
		{ID: "m-b-1", Text: "![ShotB](preview.png)"},
	}

	// Show both worktrees side-by-side in split panes.
	app.openThreadInPane(app.Panes[0], thA.ID)
	app.toggleSplitPane()
	if len(app.Panes) < 2 {
		t.Fatalf("expected split layout with 2 panes")
	}
	app.focusPane(app.Panes[1])
	app.openThreadInPane(app.Panes[1], thB.ID)

	tester.Frame()
	elA, okA := tester.Find("ShotA")
	elB, okB := tester.Find("ShotB")
	if !okA || !okB {
		t.Fatalf("expected both ShotA (%v) and ShotB (%v) to render in split panes", okA, okB)
	}
	frame := tester.Image()
	pxA := sampleCenterRGBA(frame, elA)
	pxB := sampleCenterRGBA(frame, elB)
	if pxA.R < 180 || pxA.G > 90 {
		t.Fatalf("expected Worktree A relative preview.png to be red, got %+v", pxA)
	}
	if pxB.G < 150 || pxB.R > 90 {
		t.Fatalf("expected Worktree B relative preview.png to be green (not poisoned by Worktree A), got %+v", pxB)
	}
}

func TestStreamedMarkdownImagesKeepTheirWorktree(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	first, second := app.Threads[0], app.Threads[1]
	first.WorktreePath, second.WorktreePath = t.TempDir(), t.TempDir()
	one := filepath.Join(first.WorktreePath, "docs", "shots", "one.png")
	two := filepath.Join(first.WorktreePath, "docs", "shots", "two.png")
	blue := color.RGBA{R: 40, G: 90, B: 220, A: 255}
	writeSolidPNG(t, one, 160, 80, blue, time.Time{})
	writeSolidPNG(t, two, 160, 80, blue, time.Time{})
	writeSolidPNG(t, filepath.Join(second.WorktreePath, "docs", "shots", "two.png"), 160, 80, color.RGBA{R: 220, A: 255}, time.Time{})

	msg := &Message{ID: "stream", ThinkingLive: true, Text: "### Samples\n\n"}
	first.Messages = []*Message{msg}
	second.Messages = nil
	left := app.focusedPane()
	app.openThreadInPane(left, first.ID)
	app.openThreadInPane(left, second.ID)
	app.moveTabToSplit(left, left.ActiveTab, SplitRight)
	tester.Frame()
	if app.activeThread() != second {
		t.Fatal("expected the second pane to have focus")
	}

	msg.Text += "**A**\n\n![Sample A](docs/shots/one.png)\n\n**B**\n\n![Sample B](docs/shots/two.png)"
	app.markChat()
	tester.Advance(time.Second)
	msg.ThinkingLive = false
	app.markChat()
	tester.Advance(time.Second)

	frame := tester.Image()
	for _, label := range []string{"Sample A", "Sample B"} {
		rect, ok := tester.Find(label)
		if got := sampleCenterRGBA(frame, rect); !ok || got != blue {
			t.Errorf("%s should show the first worktree's blue image, got %v at %+v", label, got, rect)
		}
	}
	if err := tester.Click("Sample A"); err != nil {
		t.Fatal(err)
	}
	if app.LightboxImagePath != one || !slices.Equal(app.LightboxImages, []string{one, two}) {
		t.Fatalf("expected the first pane's gallery, got %q at %q", app.LightboxImages, app.LightboxImagePath)
	}
}

func TestMarkdownImageFollowsRestoredWorktreePath(t *testing.T) {
	app, tester := newHeadlessApp(true, "en")
	th := app.activeThread()
	th.WorktreePath = filepath.Join(t.TempDir(), "missing")
	th.Messages = []*Message{{ID: "restored", Text: "![Restored](docs/sample.png)"}}
	app.Sync()
	tester.Frame()

	// A repository scan can repair a saved path after the message has mounted.
	th.WorktreePath = t.TempDir()
	path := filepath.Join(th.WorktreePath, "docs", "sample.png")
	writeSolidPNG(t, path, 160, 80, color.RGBA{G: 180, A: 255}, time.Time{})
	app.Sync()
	tester.Frame()
	if err := tester.Click("Restored"); err != nil {
		t.Fatal(err)
	}
	if app.LightboxImagePath != path {
		t.Fatalf("opened %q, want image from restored worktree %q", app.LightboxImagePath, path)
	}
}

func TestLoadCachedImageRecoversAfterMissingFileAppears(t *testing.T) {
	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "late-shot.png")

	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	th.WorktreePath = tmp
	th.Messages = []*Message{
		{ID: "m-u1", IsUser: true, Text: "wait for file"},
		{ID: "m-a1", Text: "![LateShot](" + filepath.ToSlash(imgPath) + ")"},
	}

	// First frame: file does not exist yet.
	app.Sync()
	tester.Frame()
	v, ok := app.imageCache.Load(imgPath)
	if !ok {
		t.Fatalf("expected missing local image attempt to be tracked in imageCache")
	}
	entry := v.(*cachedImage)
	entry.mu.Lock()
	hadSrcBefore := entry.src != nil
	entry.mu.Unlock()
	if hadSrcBefore {
		t.Fatalf("expected nil image source before file exists")
	}

	// Write the image file and render again.
	writeSolidPNG(t, imgPath, 160, 100, color.RGBA{R: 40, G: 190, B: 90, A: 255}, time.Now())
	app.Sync()
	tester.Frame()
	el, ok := tester.Find("LateShot")
	if !ok {
		t.Fatalf("expected LateShot image to render after file appears")
	}
	px := sampleCenterRGBA(tester.Image(), el)
	if px.G < 150 || px.R > 90 {
		t.Fatalf("expected LateShot to recover and render green pixels, got %+v", px)
	}
}

func TestLinkedGalleryImageReloadsWhenOverwrittenOnDisk(t *testing.T) {
	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "gallery-shot.png")
	t1 := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	t2 := t1.Add(5 * time.Second)

	writeSolidPNG(t, imgPath, 240, 140, color.RGBA{R: 220, G: 40, B: 40, A: 255}, t1)

	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	th.WorktreePath = tmp
	th.Messages = []*Message{
		{ID: "m-u1", IsUser: true, Text: "查看图片"},
		{ID: "m-a1", Text: "文件：[查看预览](file://" + filepath.ToSlash(imgPath) + ")"},
	}

	app.Sync()
	tester.Frame()
	el1, ok := tester.Find("gallery-shot.png")
	if !ok {
		t.Fatalf("expected linked gallery preview button to render")
	}
	px1 := sampleCenterRGBA(tester.Image(), el1)
	if px1.R < 180 || px1.B > 80 {
		t.Fatalf("expected initial gallery image to be red, got %+v", px1)
	}

	// Overwrite on disk and invalidate check timestamps without clearing cached src.
	writeSolidPNG(t, imgPath, 240, 140, color.RGBA{R: 35, G: 95, B: 235, A: 255}, t2)
	app.invalidateLocalImageChecks()
	v, ok := app.imageCache.Load(imgPath)
	if !ok {
		t.Fatalf("expected entry to remain in imageCache")
	}
	entry := v.(*cachedImage)
	entry.mu.Lock()
	if !entry.lastChecked.IsZero() || entry.src == nil {
		entry.mu.Unlock()
		t.Fatalf("expected invalidateLocalImageChecks to reset lastChecked while preserving src (lastChecked=%v src=%v)", entry.lastChecked, entry.src)
	}
	entry.mu.Unlock()

	app.Sync()
	tester.Frame()
	el2, ok := tester.Find("gallery-shot.png")
	if !ok {
		t.Fatalf("expected updated linked gallery preview to render")
	}
	px2 := sampleCenterRGBA(tester.Image(), el2)
	if px2.B < 180 || px2.R > 80 {
		t.Fatalf("expected overwritten gallery image to be blue, got %+v", px2)
	}
}

func TestInlineDataImageAndLightboxZoomControls(t *testing.T) {
	pngBytes := writeSyntheticPNGBytes(t, 400, 240)
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)

	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	th.Messages = []*Message{
		{ID: "m-u1", IsUser: true, Text: "展示内联 data 图片"},
		{ID: "m-a1", Text: "![InlineDataShot](" + dataURI + ")"},
	}

	app.Sync()
	tester.Frame()
	if err := tester.Click("InlineDataShot"); err != nil {
		t.Fatalf("click inline data URI image: %v", err)
	}
	if app.LightboxImagePath != dataURI {
		t.Fatalf("expected LightboxImagePath = data URI, got %q", app.LightboxImagePath)
	}
	tester.Frame()

	// Initial Lightbox renders at fit scale (LightboxZoom == 0).
	if app.LightboxZoom != 0 {
		t.Fatalf("expected initial LightboxZoom = 0 (fit), got %v", app.LightboxZoom)
	}

	// Clicking "+" zooms in beyond 100%.
	if err := tester.Click("+"); err != nil {
		t.Fatalf("click lightbox zoom in (+): %v", err)
	}
	tester.Frame()
	if app.LightboxZoom <= 1.0 {
		t.Fatalf("expected LightboxZoom > 1.0 after clicking +, got %v", app.LightboxZoom)
	}
	zoomedIn := app.LightboxZoom

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(400 * time.Millisecond)
		tester.Frame()
		savePNG(t, filepath.Join(dir, "mycode-lightbox-light.png"), tester.Image())

		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(400 * time.Millisecond)
		tester.Frame()
		savePNG(t, filepath.Join(dir, "mycode-lightbox-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
	}

	// Clicking "−" zooms back down.
	if err := tester.Click("−"); err != nil {
		t.Fatalf("click lightbox zoom out (−): %v", err)
	}
	tester.Frame()
	if app.LightboxZoom >= zoomedIn {
		t.Fatalf("expected LightboxZoom < %v after clicking −, got %v", zoomedIn, app.LightboxZoom)
	}

	// Pressing Esc closes Lightbox and resets zoom.
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.LightboxImagePath != "" || app.LightboxZoom != 0 {
		t.Fatalf("expected Esc to close Lightbox and reset zoom, got path=%q zoom=%v", app.LightboxImagePath, app.LightboxZoom)
	}
}

func TestChatMarkdownImagesKeepAspectRatioWhenWidthIsClamped(t *testing.T) {
	tmp := t.TempDir()
	first := filepath.Join(tmp, "first.png")
	second := filepath.Join(tmp, "second.png")
	const width, height = 1320, 840
	now := time.Now()
	writeSolidPNG(t, first, width, height, color.RGBA{R: 70, G: 140, B: 220, A: 255}, now)
	writeSolidPNG(t, second, width, height, color.RGBA{R: 40, G: 185, B: 80, A: 255}, now)

	for _, theme := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-en", false, "en"},
		{"dark-zh", true, "zh-Hans"},
	} {
		t.Run(theme.name, func(t *testing.T) {
			app, tester := newHeadlessApp(theme.dark, theme.locale)
			app.activeThread().Messages = []*Message{{
				ID:   "test-images",
				Text: "![First screenshot](" + testFileURL(first) + ")\n\n\n\n![Second screenshot](" + testFileURL(second) + ")",
			}}
			app.Sync()
			tester.Frame()

			for _, label := range []string{"First screenshot", "Second screenshot"} {
				r, ok := tester.Find(label)
				if !ok || r.W <= 0 || r.W >= width {
					t.Fatalf("expected %q to be narrower than its natural width, got %+v", label, r)
				}
				wantHeight := r.W * height / width
				if r.H < wantHeight-1 || r.H > wantHeight+1 {
					t.Errorf("%s height = %.1f at width %.1f, want %.1f", label, r.H, r.W, wantHeight)
				}
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-chat-images-"+theme.name+".png"), tester.Image())
			}
		})
	}
}

func TestUserAttachmentChipClickOpensLightbox(t *testing.T) {
	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "user-shot.png")
	writeSolidPNG(t, imgPath, 320, 200, color.RGBA{R: 60, G: 130, B: 230, A: 255}, time.Now())

	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	th.Messages = []*Message{
		{
			ID:     "m-u1",
			IsUser: true,
			Text:   "看看这张截图",
			Attachments: []Attachment{
				{
					ID:      "att-1",
					Name:    "user-shot.png",
					Path:    imgPath,
					Size:    1024,
					IsImage: true,
					// Intentionally nil Thumb to also verify lazy thumbnail fallback + click.
				},
			},
		},
	}

	app.Sync()
	tester.Frame()
	if err := tester.Click("user-shot.png"); err != nil {
		t.Fatalf("click user attachment chip: %v", err)
	}
	if app.LightboxImagePath != imgPath {
		t.Fatalf("expected LightboxImagePath = %q after clicking attachment chip, got %q", imgPath, app.LightboxImagePath)
	}
}

func TestLightboxLeftRightNavigatesConversationImages(t *testing.T) {
	tmp := t.TempDir()
	now := time.Now().Truncate(time.Second)
	img1 := filepath.Join(tmp, "01-user-att.png")
	img2 := filepath.Join(tmp, "02-inline-md.png")
	img3 := filepath.Join(tmp, "03-linked-gallery.png")
	writeSolidPNG(t, img1, 200, 120, color.RGBA{R: 220, G: 50, B: 50, A: 255}, now)
	writeSolidPNG(t, img2, 240, 140, color.RGBA{R: 40, G: 185, B: 80, A: 255}, now)
	writeSolidPNG(t, img3, 280, 160, color.RGBA{R: 45, G: 110, B: 230, A: 255}, now)

	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	th.WorktreePath = tmp
	th.Messages = []*Message{
		{
			ID:     "m-u1",
			IsUser: true,
			Text:   "第一张图",
			Attachments: []Attachment{
				{ID: "att-nav-1", Name: "01-user-att.png", Path: img1, Size: 512, IsImage: true},
			},
		},
		{
			ID:   "m-a1",
			Text: "内联图片：\n\n![InlineMid](" + filepath.ToSlash(img2) + ")\n\n文件：[查看第三张](file://" + filepath.ToSlash(img3) + ")",
		},
	}

	// Open the middle image (index 1 of 3).
	app.Sync()
	tester.Frame()
	if err := tester.Click("InlineMid"); err != nil {
		t.Fatalf("click InlineMid: %v", err)
	}
	tester.Frame()
	if app.LightboxImagePath != img2 || len(app.LightboxImages) != 3 || app.LightboxIndex != 1 {
		t.Fatalf("expected lightbox at index 1/3 (%q), got path=%q idx=%d len=%d", img2, app.LightboxImagePath, app.LightboxIndex, len(app.LightboxImages))
	}

	// Zoom in before switching so we verify switching resets zoom to fit (0).
	if err := tester.Click("+"); err != nil {
		t.Fatalf("click zoom in: %v", err)
	}
	tester.Frame()
	if app.LightboxZoom == 0 {
		t.Fatalf("expected zoom > 0 before navigating")
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(400 * time.Millisecond)
		tester.Frame()
		savePNG(t, filepath.Join(dir, "mycode-lightbox-nav-light.png"), tester.Image())

		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(400 * time.Millisecond)
		tester.Frame()
		savePNG(t, filepath.Join(dir, "mycode-lightbox-nav-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
	}

	// Right arrow moves to image 3 (index 2) and resets zoom.
	tester.Key(0, ui.KeyRight)
	tester.Frame()
	if app.LightboxImagePath != img3 || app.LightboxIndex != 2 || app.LightboxZoom != 0 {
		t.Fatalf("after KeyRight expected img3 (idx=2, zoom=0), got path=%q idx=%d zoom=%v", app.LightboxImagePath, app.LightboxIndex, app.LightboxZoom)
	}

	// Another Right arrow clamps at last image (index 2).
	tester.Key(0, ui.KeyRight)
	tester.Frame()
	if app.LightboxImagePath != img3 || app.LightboxIndex != 2 {
		t.Fatalf("after KeyRight at end expected clamp at img3 (idx=2), got path=%q idx=%d", app.LightboxImagePath, app.LightboxIndex)
	}

	// Left arrow moves back to image 2 (index 1), then image 1 (index 0).
	tester.Key(0, ui.KeyLeft)
	tester.Frame()
	if app.LightboxImagePath != img2 || app.LightboxIndex != 1 {
		t.Fatalf("after first KeyLeft expected img2 (idx=1), got path=%q idx=%d", app.LightboxImagePath, app.LightboxIndex)
	}
	tester.Key(0, ui.KeyLeft)
	tester.Frame()
	if app.LightboxImagePath != img1 || app.LightboxIndex != 0 {
		t.Fatalf("after second KeyLeft expected img1 (idx=0), got path=%q idx=%d", app.LightboxImagePath, app.LightboxIndex)
	}

	// Another Left arrow clamps at first image (index 0).
	tester.Key(0, ui.KeyLeft)
	tester.Frame()
	if app.LightboxImagePath != img1 || app.LightboxIndex != 0 {
		t.Fatalf("after KeyLeft at start expected clamp at img1 (idx=0), got path=%q idx=%d", app.LightboxImagePath, app.LightboxIndex)
	}

	// Clicking the on-screen "›" and "‹" buttons also switches images.
	if err := tester.Click("›"); err != nil {
		t.Fatalf("click lightbox next button: %v", err)
	}
	tester.Frame()
	if app.LightboxImagePath != img2 || app.LightboxIndex != 1 {
		t.Fatalf("after clicking › expected img2 (idx=1), got path=%q idx=%d", app.LightboxImagePath, app.LightboxIndex)
	}
	if err := tester.Click("‹"); err != nil {
		t.Fatalf("click lightbox prev button: %v", err)
	}
	tester.Frame()
	if app.LightboxImagePath != img1 || app.LightboxIndex != 0 {
		t.Fatalf("after clicking ‹ expected img1 (idx=0), got path=%q idx=%d", app.LightboxImagePath, app.LightboxIndex)
	}

	// Esc closes lightbox and clears gallery state.
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.LightboxImagePath != "" || len(app.LightboxImages) != 0 || app.LightboxIndex != 0 {
		t.Fatalf("expected Esc to clear lightbox state, got path=%q len=%d idx=%d", app.LightboxImagePath, len(app.LightboxImages), app.LightboxIndex)
	}
}

func TestLightboxPinchAndWheelZoom(t *testing.T) {
	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "zoom-gesture.png")
	writeSolidPNG(t, imgPath, 400, 240, color.RGBA{R: 60, G: 130, B: 230, A: 255}, time.Now())

	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	th.WorktreePath = tmp
	th.Messages = []*Message{
		{ID: "m-u1", IsUser: true, Text: "缩放手势测试"},
		{ID: "m-a1", Text: "![GestureShot](" + filepath.ToSlash(imgPath) + ")"},
	}

	app.Sync()
	tester.Frame()
	if err := tester.Click("GestureShot"); err != nil {
		t.Fatalf("click GestureShot: %v", err)
	}
	tester.Frame()
	if app.LightboxImagePath != imgPath || app.LightboxZoom != 0 {
		t.Fatalf("expected lightbox open at fit zoom, got path=%q zoom=%v", app.LightboxImagePath, app.LightboxZoom)
	}

	pt := ui.Point{X: 640, Y: 430}

	// Trackpad pinch-out zooms in smoothly and compounds across rapid events.
	tester.Pinch(pt, 1.5)
	tester.Pinch(pt, 1.2)
	tester.Frame()
	if app.LightboxZoom < 1.75 || app.LightboxZoom > 1.85 {
		t.Fatalf("expected compounded pinch zoom around 1.80, got %v", app.LightboxZoom)
	}

	// Pinch clamps at max zoom (4.0) and min zoom (0.25).
	tester.Pinch(pt, 10)
	tester.Frame()
	if app.LightboxZoom != lightboxMaxZoom {
		t.Fatalf("expected pinch zoom clamped to %v, got %v", lightboxMaxZoom, app.LightboxZoom)
	}
	tester.Pinch(pt, 0.01)
	tester.Frame()
	if app.LightboxZoom != lightboxMinZoom {
		t.Fatalf("expected pinch zoom clamped to %v, got %v", lightboxMinZoom, app.LightboxZoom)
	}

	// Reset to fit with Key0, then test mouse wheel up (zoom in) and down (zoom out).
	tester.Key(0, ui.Key0)
	tester.Frame()
	if app.LightboxZoom != 0 {
		t.Fatalf("expected Key0 to reset zoom to 0 (fit), got %v", app.LightboxZoom)
	}

	tester.Wheel(pt, 0, -60, false, 0)
	tester.Frame()
	if app.LightboxZoom <= 1.0 {
		t.Fatalf("expected mouse wheel up (DY < 0) to zoom in > 1.0, got %v", app.LightboxZoom)
	}
	afterWheelUp := app.LightboxZoom

	tester.Wheel(pt, 0, 120, false, 0)
	tester.Frame()
	if app.LightboxZoom >= afterWheelUp {
		t.Fatalf("expected mouse wheel down (DY > 0) to zoom out below %v, got %v", afterWheelUp, app.LightboxZoom)
	}
	afterWheelDown := app.LightboxZoom

	// Plain trackpad two-finger scroll must not alter zoom (reserved for 2D panning).
	tester.Scroll(pt, 25, 30)
	tester.Frame()
	if app.LightboxZoom != afterWheelDown {
		t.Fatalf("expected plain trackpad two-finger scroll to preserve zoom %v, got %v", afterWheelDown, app.LightboxZoom)
	}
}

func TestImagePreviewPreservesNaturalSizeAndFullLightbox(t *testing.T) {
	const width, height = 1920, 1080
	pngData := writeSyntheticPNGBytes(t, width, height)
	path := filepath.Join(t.TempDir(), "wide.png")
	if err := os.WriteFile(path, pngData, 0o600); err != nil {
		t.Fatal(err)
	}
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngData)
	for _, target := range []string{path, dataURI} {
		app, tester := newHeadlessApp(false, "en")
		app.activeThread().Messages = []*Message{{ID: "image", Text: "![Wide](" + target + ")"}}
		app.Sync()
		tester.Frame()
		cache := &app.imageCache
		if target == dataURI {
			cache = &app.remoteImageCache
		}
		v, ok := cache.Load(target)
		if !ok {
			t.Fatal("missing preview")
		}
		preview := v.(*cachedImage)
		w, h := ui.ImageSize(preview.src)
		if w >= width || h >= height || w <= 0 || h <= 0 || preview.w != width || preview.h != height {
			t.Errorf("preview %.0fx%.0f, metadata %.0fx%.0f, want smaller preview with original dimensions", w, h, preview.w, preview.h)
		}
		if err := tester.Click("Wide"); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		if _, ok := tester.Find("1920×1080"); !ok {
			t.Error("lightbox lost original dimensions")
		}
		if w, h := ui.ImageSize(app.lightboxImage.src); w != width || h != height {
			t.Errorf("lightbox pixels %.0fx%.0f, want original", w, h)
		}
		app.closeImageLightbox()
		if app.lightboxImage != nil {
			t.Error("lightbox retained original after close")
		}
	}
}

func TestImageCacheEvictsLeastRecentlyUsedByDecodedSize(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	root := t.TempDir()
	data := writeSyntheticPNGBytes(t, 1280, 1280)
	var paths []string
	for _, name := range []string{"a.png", "b.png", "c.png", "d.png", "e.png", "f.png"} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	app.uiCtx.Post(func() {
		// Five previews fit in 32 MiB. Revisit the first before adding a sixth.
		first := app.loadCachedImage(paths[0])
		second := app.loadCachedImage(paths[1]).src
		for _, p := range paths[2:5] {
			app.loadCachedImage(p)
		}
		if app.loadCachedImage(paths[0]) != first {
			t.Error("warm preview was not reused")
		}
		app.loadCachedImage(paths[5])
		if _, ok := app.imageCache.Load(paths[1]); ok {
			t.Error("least recently used preview still cached")
		}
		if v, ok := app.imageCache.Load(paths[0]); !ok || v != first {
			t.Error("recently used preview was evicted")
		}
		if app.loadCachedImage(paths[1]).src != second {
			t.Error("decoded an evicted bitmap still held by a mounted gallery")
		}
		if app.imageCache.bytes != 5*1280*1280*4 {
			t.Errorf("incorrect resident pixel bytes after reuse: %d", app.imageCache.bytes)
		}
	})
	tester.Frame()
}

func TestRemoteImageCacheBoundsFailedLoads(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	const missing = "data:image/png;base64,!"
	for i := range 300 {
		app.loadCachedRemoteImage(missing + strings.Repeat("x", i))
	}
	if _, ok := app.remoteImageCache.Load(missing); ok {
		t.Error("old failed image still cached")
	}
}

func TestRemoteImageLightboxReusesUnscaledPreview(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	target := "data:image/png;base64," + base64.StdEncoding.EncodeToString(writeSyntheticPNGBytes(t, 120, 80))
	preview := app.loadCachedRemoteImage(target)
	app.openImageLightboxWithList(nil, target)
	if full := app.loadLightboxImage(target, true); full.src == nil || full.src != preview.src {
		t.Fatal("opening an unscaled remote preview should not fetch and decode it again")
	}
}

func TestRemoteImageCacheKeepsLargeVector(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	target := "data:image/svg+xml," + url.QueryEscape(`<svg width="6000" height="5000" xmlns="http://www.w3.org/2000/svg"><path d="M0 0L8 8"/></svg>`)
	preview := app.loadCachedRemoteImage(target)
	if preview.src == nil || app.loadCachedRemoteImage(target) != preview {
		t.Fatal("vector dimensions should not cause a decode on every frame")
	}
}

func TestMixedParagraphListImagesRenderInline(t *testing.T) {
	tmp := t.TempDir()
	now := time.Now().Truncate(time.Second)
	img1 := filepath.Join(tmp, "mycode-agent-install-idle-light-zh.png")
	img2 := filepath.Join(tmp, "mycode-agent-install-idle-dark-zh.png")
	img3 := filepath.Join(tmp, "mycode-agent-installed-light-zh.png")
	red := color.RGBA{R: 220, G: 45, B: 45, A: 255}
	green := color.RGBA{R: 40, G: 185, B: 75, A: 255}
	blue := color.RGBA{R: 45, G: 110, B: 230, A: 255}
	writeSolidPNG(t, img1, 240, 120, red, now)
	writeSolidPNG(t, img2, 240, 120, green, now)
	writeSolidPNG(t, img3, 240, 120, blue, now)

	md := "本次生成的 3 张新截图如下：\n\n" +
		"1. 浅色模式・未安装状态（复制命令 + 安装按钮）  \n" +
		"   [mycode-agent-install-idle-light-zh.png](" + testFileURL(img1) + ")  \n" +
		"   ![Settings Agents 未安装浅色模式](" + testFileURL(img1) + ")\n" +
		"2. 深色模式・未安装状态  \n" +
		"   [mycode-agent-install-idle-dark-zh.png](" + testFileURL(img2) + ")  \n" +
		"   ![Settings Agents 未安装深色模式](" + testFileURL(img2) + ")\n" +
		"3. 安装完成态\n" +
		"   [mycode-agent-installed-light-zh.png](" + testFileURL(img3) + ")\n" +
		"   ![Settings Agents 安装完成态](" + testFileURL(img3) + ")\n"

	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	th.WorktreePath = tmp
	th.Messages = []*Message{
		{ID: "m-u1", IsUser: true, Text: "截图看看"},
		{ID: "m-a1", Text: md},
	}

	app.Sync()
	tester.Frame()

	// Fallback "[alt]" text must NOT appear when images render inline.
	if tester.HasText("[Settings Agents 未安装浅色模式]") {
		t.Fatalf("expected inline image to render instead of fallback [alt] text")
	}

	frame := tester.Image()
	checks := []struct {
		label string
		want  color.RGBA
	}{
		{"Settings Agents 未安装浅色模式", red},
		{"Settings Agents 未安装深色模式", green},
		{"Settings Agents 安装完成态", blue},
	}
	for _, tc := range checks {
		rect, ok := tester.Find(tc.label)
		if !ok {
			t.Fatalf("expected mixed-paragraph list image %q to render", tc.label)
		}
		px := sampleCenterRGBA(frame, rect)
		if px != tc.want {
			t.Fatalf("image %q center pixel = %+v, want %+v (bounds=%+v)", tc.label, px, tc.want, rect)
		}
	}

	// Clicking an inline list image opens Lightbox with all 3 images.
	if err := tester.Click("Settings Agents 未安装浅色模式"); err != nil {
		t.Fatalf("click mixed-paragraph image: %v", err)
	}
	if app.LightboxImagePath != img1 || !slices.Equal(app.LightboxImages, []string{img1, img2, img3}) {
		t.Fatalf("expected lightbox at %q with 3 images, got path=%q list=%v", img1, app.LightboxImagePath, app.LightboxImages)
	}
	tester.Key(0, ui.KeyEscape)
	tester.Advance(400 * time.Millisecond)
	tester.Frame()

	// Images already rendered inline should not duplicate into the bottom gallery.
	if linked := extractLinkedLocalImages(md, tmp); len(linked) != 0 {
		t.Fatalf("expected 0 duplicate gallery images, got %v", linked)
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-mixed-list-images-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		savePNG(t, filepath.Join(dir, "mycode-mixed-list-images-dark-zh.png"), tester.Image())
	}
}

func TestMixedParagraphInlineQuoteAndLinkedImages(t *testing.T) {
	tmp := t.TempDir()
	now := time.Now().Truncate(time.Second)
	inlineImg := filepath.Join(tmp, "dir space", "截图.png")
	quoteImg := filepath.Join(tmp, "quote.png")
	linkedImg := filepath.Join(tmp, "badge.png")
	red := color.RGBA{R: 215, G: 50, B: 50, A: 255}
	green := color.RGBA{R: 45, G: 190, B: 85, A: 255}
	blue := color.RGBA{R: 50, G: 115, B: 230, A: 255}
	writeSolidPNG(t, inlineImg, 180, 90, red, now)
	writeSolidPNG(t, quoteImg, 180, 90, green, now)
	writeSolidPNG(t, linkedImg, 160, 60, blue, now)

	// Percent-encoded non-file:// path + query string, inline text before/after,
	// blockquote mixed paragraph, and linked image.
	md := "说明：![EncodedShot](dir%20space/%E6%88%AA%E5%9B%BE.png?v=1) - 后续说明\n\n" +
		"> 引用说明  \n" +
		"> ![QuoteShot](" + filepath.ToSlash(quoteImg) + ")\n\n" +
		"[![BadgeShot](" + filepath.ToSlash(linkedImg) + ")](https://example.com/build)"

	app, tester := newHeadlessApp(false, "zh-Hans")
	var openedExternal []string
	app.openURLFunc = func(u string) { openedExternal = append(openedExternal, u) }
	th := app.activeThread()
	th.WorktreePath = tmp
	th.Messages = []*Message{
		{ID: "m-a1", Text: md},
	}

	app.Sync()
	tester.Frame()

	frame := tester.Image()
	for _, tc := range []struct {
		label string
		want  color.RGBA
	}{
		{"EncodedShot", red},
		{"QuoteShot", green},
		{"BadgeShot", blue},
	} {
		rect, ok := tester.Find(tc.label)
		if !ok {
			t.Fatalf("expected image %q to render", tc.label)
		}
		if px := sampleCenterRGBA(frame, rect); px != tc.want {
			t.Fatalf("image %q pixel = %+v, want %+v", tc.label, px, tc.want)
		}
	}
	if !tester.HasText("- 后续说明") {
		t.Fatalf("expected trailing '- 后续说明' to stay literal paragraph text, not turn into a list")
	}

	// Clicking a linked image whose link points to an external web URL opens that URL.
	if err := tester.Click("BadgeShot"); err != nil {
		t.Fatalf("click linked image: %v", err)
	}
	if len(openedExternal) != 1 || openedExternal[0] != "https://example.com/build" {
		t.Fatalf("expected clicking linked image to open https://example.com/build, got %v", openedExternal)
	}
}

func TestTableCellLocalImageFallsBackToMessageGallery(t *testing.T) {
	tmp := t.TempDir()
	tableImg := filepath.Join(tmp, "table-shot.png")
	writeSolidPNG(t, tableImg, 200, 120, color.RGBA{R: 40, G: 130, B: 220, A: 255}, time.Now())

	md := "| Variant | Preview |\n" +
		"| --- | --- |\n" +
		"| Light | ![TableShot](" + testFileURL(tableImg) + ") |\n"

	got := extractLinkedLocalImages(md, tmp)
	if !slices.Equal(got, []string{tableImg}) {
		t.Fatalf("extractLinkedLocalImages(table) = %v, want [%q]", got, tableImg)
	}
}

func TestStreamedMixedParagraphListImageTransitionsFromPendingToRendered(t *testing.T) {
	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "stream-shot.png")
	teal := color.RGBA{R: 35, G: 175, B: 165, A: 255}
	writeSolidPNG(t, imgPath, 200, 100, teal, time.Now())

	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	th.WorktreePath = tmp
	msg := &Message{
		ID:           "m-stream-mixed",
		ThinkingLive: true,
		Text:         "1. 浅色模式  \n   [stream-shot.png](" + testFileURL(imgPath) + ")  \n   ![StreamedMixed](stream-sh",
	}
	th.Messages = []*Message{msg}

	app.Sync()
	tester.Advance(time.Second)
	if tester.HasText("[StreamedMixed]") {
		t.Fatalf("expected streaming mixed-paragraph image to use placeholder pill instead of [alt] text")
	}

	// Finish streaming the image destination.
	msg.Text = "1. 浅色模式  \n   [stream-shot.png](" + testFileURL(imgPath) + ")  \n   ![StreamedMixed](" + testFileURL(imgPath) + ")"
	msg.ThinkingLive = false
	app.markChat()
	tester.Advance(time.Second)

	rect, ok := tester.Find("StreamedMixed")
	if !ok {
		t.Fatalf("expected streamed mixed-paragraph image to render after completion")
	}
	if px := sampleCenterRGBA(tester.Image(), rect); px != teal {
		t.Fatalf("streamed mixed-paragraph image pixel = %+v, want %+v", px, teal)
	}
}

func TestLocalStatCacheTTLExpiryAndClear(t *testing.T) {
	clearLocalStatCache()
	t.Cleanup(clearLocalStatCache)

	tmp := t.TempDir()
	path := filepath.Join(tmp, "sample.go")
	base := time.Now()

	// Missing file caches negative entry until localStatNegCacheTTL expires.
	miss := cachedLocalStatAt(path, base)
	if miss.exists {
		t.Fatalf("expected missing file before creation")
	}
	if err := os.WriteFile(path, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Still cached within negative TTL.
	if st := cachedLocalStatAt(path, base.Add(localStatNegCacheTTL/2)); st.exists {
		t.Fatalf("expected negative cache hit within TTL")
	}
	// After negative TTL expires, re-stats and sees the newly created file.
	hit := cachedLocalStatAt(path, base.Add(localStatNegCacheTTL+time.Millisecond))
	if !hit.exists || hit.isDir || !hit.isRegular || hit.size == 0 {
		t.Fatalf("expected fresh positive stat after negative TTL expiry, got %+v", hit)
	}
	// Remove file: positive entry stays cached within localStatCacheTTL, then clears on clearLocalStatCache.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if st := cachedLocalStatAt(path, base.Add(localStatNegCacheTTL+time.Second)); !st.exists {
		t.Fatalf("expected positive cache hit within TTL")
	}
	clearLocalStatCache()
	if st := cachedLocalStatAt(path, base.Add(localStatNegCacheTTL+time.Second)); st.exists {
		t.Fatalf("expected cache miss after clearLocalStatCache")
	}
}

func TestImageCacheMixedSVGAndLargeBitmapsNoEvictionStorm(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	root := t.TempDir()
	pngData := writeSyntheticPNGBytes(t, 1280, 1280)
	svgData := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64" viewBox="0 0 64 64"><circle cx="32" cy="32" r="28" fill="#3b82f6"/></svg>`)

	var pngPaths []string
	for i := range 7 {
		p := filepath.Join(root, fmt.Sprintf("shot-%d.png", i))
		if err := os.WriteFile(p, pngData, 0o600); err != nil {
			t.Fatal(err)
		}
		pngPaths = append(pngPaths, p)
	}
	logoSVG := filepath.Join(root, "logo.svg")
	chatSVG := filepath.Join(root, "diagram.svg")
	for _, p := range []string{logoSVG, chatSVG} {
		if err := os.WriteFile(p, svgData, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	app.uiCtx.Post(func() {
		logoEntry := app.loadLocalLogo(logoSVG)
		chatSVGEntry := app.loadCachedImage(chatSVG)
		if logoEntry.src == nil || chatSVGEntry.src == nil {
			t.Fatalf("expected SVG entries to decode cleanly")
		}
		origLogoSrc := logoEntry.src
		origChatSVGSrc := chatSVGEntry.src

		// Repeatedly load >32 MiB of large bitmaps across multiple cycles.
		for round := range 5 {
			for _, p := range pngPaths {
				e := app.loadCachedImage(p)
				if e.src == nil {
					t.Fatalf("round %d: expected PNG %s to load", round, p)
				}
			}
		}

		// Neither the sidebar SVG logo nor the chat SVG should have been deleted
		// by bitmap byte-budget trims.
		if _, ok := app.imageCache.Load("logo:" + logoSVG); !ok {
			t.Fatalf("sidebar SVG logo was evicted by large chat bitmaps")
		}
		if _, ok := app.imageCache.Load(chatSVG); !ok {
			t.Fatalf("chat SVG was evicted by large chat bitmaps")
		}
		if app.loadLocalLogo(logoSVG).src != origLogoSrc {
			t.Fatalf("sidebar SVG logo was unexpectedly re-parsed")
		}
		if app.loadCachedImage(chatSVG).src != origChatSVGSrc {
			t.Fatalf("chat SVG was unexpectedly re-parsed")
		}
	})
	tester.Frame()
}

func TestLinkedLocalImagesFastPathAndCache(t *testing.T) {
	if textMayContainLocalImage("普通文本和一段 `go test ./...` 代码，没有任何图片扩展名") {
		t.Fatalf("expected prose without image extensions to short-circuit")
	}
	for _, sample := range []string{"a.png", "B.JPG", "x.jpeg", "c.svg", "d.webp", "e.gif", "f.bmp"} {
		if !textMayContainLocalImage("see " + sample) {
			t.Fatalf("expected textMayContainLocalImage to match %q", sample)
		}
	}

	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "preview.png")
	writeSolidPNG(t, imgPath, 80, 60, color.RGBA{R: 10, G: 20, B: 30, A: 255}, time.Now())

	msg := &Message{ID: "m-cache-1"}
	md := "查看结果：[preview.png](file://" + filepath.ToSlash(imgPath) + ")"
	got1 := msg.linkedLocalImages(md, tmp)
	if len(got1) != 1 || got1[0] != imgPath {
		t.Fatalf("linkedLocalImages() = %v, want [%s]", got1, imgPath)
	}
	if msg.linkedImgCachedText != md || len(msg.linkedImgCandidates) == 0 {
		t.Fatalf("expected parsed candidates to be cached on Message")
	}
	got2 := msg.linkedLocalImages(md, tmp)
	if len(got2) != 1 || got2[0] != imgPath {
		t.Fatalf("cached linkedLocalImages() = %v, want [%s]", got2, imgPath)
	}
}

func TestComposerToolbarStableAcrossChatAndOverlayTicks(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	th.Status = StatusRunning
	th.Messages = []*Message{
		{ID: "m-u1", IsUser: true, Text: "请分析性能"},
		{ID: "m-a1", ThinkingLive: true, Text: "正在分析..."},
	}
	app.Sync()
	tester.Frame()

	before := len(tester.Remakes())
	for range 8 {
		app.markChat()
		app.markOverlays()
		tester.Frame()
	}
	for _, r := range tester.Remakes()[before:] {
		if strings.Contains(r.At, "chat_composer.go") && r.Remade() && r.Made > 20 {
			t.Fatalf("composer toolbar unexpectedly rebuilt during chat/overlay ticks: %+v", r)
		}
	}
}

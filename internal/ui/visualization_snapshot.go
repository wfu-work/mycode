package mycodeui

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"mycode/internal/process"

	"github.com/egoist/mygo/ui"
)

// The native chat only displays bitmaps. If an installed Chromium browser
// isn't available the user can still open the document in their own browser.
func snapshotBrowser() string {
	candidates := []string{"google-chrome", "chromium", "chromium-browser", "msedge"}
	switch runtime.GOOS {
	case "darwin":
		for _, name := range []string{"Google Chrome", "Microsoft Edge", "Chromium"} {
			candidates = append(candidates, "/Applications/"+name+".app/Contents/MacOS/"+name)
		}
	case "windows":
		for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
			if dir := os.Getenv(key); filepath.IsAbs(dir) {
				candidates = append(candidates, filepath.Join(dir, "Microsoft/Edge/Application/msedge.exe"), filepath.Join(dir, "Google/Chrome/Application/chrome.exe"))
			}
		}
	}
	for _, path := range candidates {
		if binary, err := exec.LookPath(path); err == nil && filepath.IsAbs(binary) {
			return binary
		}
	}
	return ""
}

// Bound concurrent browser processes when a long transcript or split panes
// mount multiple previews. Each capture gets a disposable, offline profile.
var snapshotSlot = make(chan struct{}, 1)

func visualizationSnapshot(ctx context.Context, document string, wide bool) *diagramCacheEntry {
	browser := snapshotBrowser()
	if browser == "" {
		return nil
	}
	dir, err := os.MkdirTemp("", "mycode-preview-*")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "index.html")
	if os.WriteFile(path, []byte(document), 0600) != nil {
		return nil
	}
	src := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(path), "/")}
	shot := filepath.Join(dir, "preview.png")
	width := 740
	if wide {
		width = 1024
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--no-first-run", "--disable-extensions",
		"--disable-background-networking", "--host-resolver-rules=MAP * ~NOTFOUND", "--proxy-server=http://127.0.0.1:0",
		"--disable-sync", "--hide-scrollbars", "--no-default-browser-check", "--user-data-dir="+filepath.Join(dir, "profile"),
		fmt.Sprintf("--window-size=%d,740", width), "--force-device-scale-factor=1.5", "--virtual-time-budget=1000",
		"--screenshot="+shot, src.String())
	process.HideConsoleWindow(cmd)
	if cmd.Run() != nil {
		return nil
	}
	f, err := os.Open(shot)
	if err != nil {
		return nil
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil
	}
	// Drop the uniform empty tail of short fragments, retaining bottom padding.
	bounds := img.Bounds()
	bg := img.At(0, 0)
	for y := bounds.Max.Y - 1; y >= 0; y-- {
		for x := 0; x < bounds.Max.X; x++ {
			if img.At(x, y) != bg {
				bounds.Max.Y = min(bounds.Max.Y, y+22)
				if crop, ok := img.(interface {
					SubImage(image.Rectangle) image.Image
				}); ok {
					img = crop.SubImage(bounds)
				}
				return &diagramCacheEntry{bmp: ui.NewBitmap(img), w: float32(bounds.Dx()), h: float32(bounds.Dy())}
			}
		}
	}
	return nil
}

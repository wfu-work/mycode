package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"image"
	"image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

var browserFrameMu sync.Mutex

// Private directory outside the Markdown image roots. Only a matching
// transcript reference can grant the companion access to a frame.
func BrowserFramePath(id string) string {
	if len(id) != 67 || !strings.HasPrefix(id, "br-") {
		return ""
	}
	if _, err := hex.DecodeString(id[3:]); err != nil {
		return ""
	}
	dir, err := inlineMediaDir()
	if err != nil {
		return ""
	}
	if mediaDirOverride == "" {
		dir = filepath.Dir(dir)
	}
	return filepath.Join(dir, "browser-frames", id+".jpg")
}

func saveBrowserFrame(data string) string {
	if strings.HasPrefix(data, "data:image/") {
		header, encoded, ok := strings.Cut(data, ",")
		if !ok || !strings.HasSuffix(header, ";base64") {
			return ""
		}
		data = encoded
	}
	if len(data) == 0 || len(data) > 16<<20 {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return ""
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "png" && format != "jpeg" && format != "webp") || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16384 || cfg.Height > 16384 || cfg.Width*cfg.Height > 16<<20 {
		return ""
	}
	sum := sha256.Sum256(raw)
	id := "br-" + hex.EncodeToString(sum[:])
	path := BrowserFramePath(id)
	if path == "" {
		return ""
	}
	browserFrameMu.Lock()
	defer browserFrameMu.Unlock()
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		return id
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return ""
	}
	if long := max(cfg.Width, cfg.Height); long > 1280 {
		small := image.NewRGBA(image.Rect(0, 0, max(1, cfg.Width*1280/long), max(1, cfg.Height*1280/long)))
		draw.ApproxBiLinear.Scale(small, small.Bounds(), src, src.Bounds(), draw.Src, nil)
		src = small
	}
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0700) != nil {
		return ""
	}
	f, err := os.CreateTemp(dir, ".frame-*")
	if err != nil {
		return ""
	}
	defer os.Remove(f.Name())
	err = jpeg.Encode(f, src, &jpeg.Options{Quality: 78})
	if f.Close() != nil || err != nil || os.Rename(f.Name(), path) != nil {
		return ""
	}
	pruneBrowserFrames(dir, 128<<20, 512)
	return id
}

func pruneBrowserFrames(dir string, limit int64, count int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var size int64
	var files []os.FileInfo
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasPrefix(e.Name(), "br-") || !strings.HasSuffix(e.Name(), ".jpg") {
			continue
		}
		if stat, err := e.Info(); err == nil {
			files = append(files, stat)
			size += stat.Size()
		}
	}
	if len(files) <= count && size <= limit {
		return
	}
	slices.SortFunc(files, func(a, b os.FileInfo) int { return a.ModTime().Compare(b.ModTime()) })
	for i, f := range files {
		if len(files)-i <= count && size <= limit {
			break
		}
		if os.Remove(filepath.Join(dir, f.Name())) == nil {
			size -= f.Size()
		}
	}
}

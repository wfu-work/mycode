package mycodeui

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"mycode/internal/config"

	"github.com/egoist/mygo/ui"
)

func TestProjectLogoDiscoveryPriorityAndSkipDirs(t *testing.T) {
	root := t.TempDir()

	// Should ignore node_modules and .git even if they have logo.png.
	writePNGFixture(t, filepath.Join(root, "node_modules", "pkg", "logo.png"), 32, 32, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	writePNGFixture(t, filepath.Join(root, ".git", "logo.png"), 32, 32, color.RGBA{R: 255, G: 0, B: 0, A: 255})

	// 1. Only public/favicon.ico exists -> discovered.
	icoPath := filepath.Join(root, "public", "favicon.ico")
	if err := os.MkdirAll(filepath.Dir(icoPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(icoPath, buildTestICO32(16, 16, color.NRGBA{R: 10, G: 20, B: 200, A: 255}), 0o600); err != nil {
		t.Fatal(err)
	}
	got, ok := DiscoverProjectLogo(root)
	if !ok || got != icoPath {
		t.Fatalf("DiscoverProjectLogo (favicon) = %q, %v; want %q", got, ok, icoPath)
	}

	// 2. Adding assets/logo.png beats public/favicon.ico.
	assetsLogo := filepath.Join(root, "assets", "logo.png")
	writePNGFixture(t, assetsLogo, 48, 48, color.RGBA{R: 20, G: 180, B: 90, A: 255})
	got, ok = DiscoverProjectLogo(root)
	if !ok || got != assetsLogo {
		t.Fatalf("DiscoverProjectLogo (assets/logo.png) = %q, %v; want %q", got, ok, assetsLogo)
	}

	// 3. Adding .mycode/icon.png takes highest priority.
	mycodeIcon := filepath.Join(root, ".mycode", "icon.png")
	writePNGFixture(t, mycodeIcon, 32, 32, color.RGBA{R: 200, G: 120, B: 30, A: 255})
	got, ok = DiscoverProjectLogo(root)
	if !ok || got != mycodeIcon {
		t.Fatalf("DiscoverProjectLogo (.mycode/icon.png) = %q, %v; want %q", got, ok, mycodeIcon)
	}
}

func TestProjectLogoAlphaTrimAndICO(t *testing.T) {
	// Build a 100x100 transparent PNG with a centered 20x20 opaque red square.
	src := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	red := color.NRGBA{R: 220, G: 30, B: 40, A: 255}
	for y := 40; y < 60; y++ {
		for x := 40; x < 60; x++ {
			src.SetNRGBA(x, y, red)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}

	outPNG, isSVG, err := DecodeAndTrimLogoBytes(buf.Bytes(), ".png")
	if err != nil {
		t.Fatalf("DecodeAndTrimLogoBytes png: %v", err)
	}
	if isSVG {
		t.Fatalf("expected raster PNG, got isSVG=true")
	}
	decoded, err := png.Decode(bytes.NewReader(outPNG))
	if err != nil {
		t.Fatalf("decode trimmed png: %v", err)
	}
	if decoded.Bounds().Dx() != logoThumbnailSize || decoded.Bounds().Dy() != logoThumbnailSize {
		t.Fatalf("trimmed dimensions = %v, want %dx%d", decoded.Bounds(), logoThumbnailSize, logoThumbnailSize)
	}
	// After trimming the transparent border, corners (2,2) should now be opaque red!
	_, _, _, aCorner := decoded.At(2, 2).RGBA()
	if uint8(aCorner>>8) < 200 {
		t.Fatalf("expected transparent margin to be trimmed so corner is opaque, got alpha=%d", aCorner>>8)
	}

	// Verify pure-Go 32-bit DIB ICO decoding + trimming.
	icoBytes := buildTestICO32(16, 16, color.NRGBA{R: 35, G: 140, B: 225, A: 255})
	icoOut, icoSVG, err := DecodeAndTrimLogoBytes(icoBytes, ".ico")
	if err != nil || icoSVG {
		t.Fatalf("DecodeAndTrimLogoBytes ico: err=%v isSVG=%v", err, icoSVG)
	}
	icoImg, err := png.Decode(bytes.NewReader(icoOut))
	if err != nil {
		t.Fatalf("decode trimmed ico png: %v", err)
	}
	r, g, b, a := icoImg.At(logoThumbnailSize/2, logoThumbnailSize/2).RGBA()
	if uint8(a>>8) < 240 || uint8(r>>8) > 60 || uint8(b>>8) < 200 {
		t.Fatalf("unexpected ICO center pixel rgba=(%d,%d,%d,%d)", r>>8, g>>8, b>>8, a>>8)
	}

	// Verify SVG passthrough for non-plate icon.
	svgRaw := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="12" cy="12" r="10"/></svg>`)
	svgOut, svgFlag, err := DecodeAndTrimLogoBytes(svgRaw, ".svg")
	if err != nil || !svgFlag || !bytes.Equal(svgOut, svgRaw) {
		t.Fatalf("DecodeAndTrimLogoBytes svg failed: flag=%v err=%v", svgFlag, err)
	}
}

func TestProjectLogoSVGPlateViewBoxTrim(t *testing.T) {
	// Padded macOS-style app-icon plate with stroke: viewBox should tighten to 95 95 834 834.
	stroked := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="1024" height="1024" viewBox="0 0 1024 1024"><rect x="100" y="100" width="824" height="824" rx="185" fill="#FFFFFF" stroke="#E2E6F0" stroke-width="10"/></svg>`)
	gotStroked, isSVG, err := DecodeAndTrimLogoBytes(stroked, ".svg")
	if err != nil || !isSVG {
		t.Fatalf("DecodeAndTrimLogoBytes stroked svg: isSVG=%v err=%v", isSVG, err)
	}
	if !bytes.Contains(gotStroked, []byte(`viewBox="95 95 834 834"`)) {
		t.Fatalf("expected tightened viewBox=\"95 95 834 834\", got %s", gotStroked)
	}

	// Padded macOS-style plate without stroke: viewBox should tighten to 100 100 824 824.
	plain := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024"><defs><clipPath id="c"><rect x="0" y="0" width="1024" height="1024"/></clipPath></defs><rect x="100" y="100" width="824" height="824" rx="185" fill="#ffffff"/></svg>`)
	gotPlain, isSVG, err := DecodeAndTrimLogoBytes(plain, ".svg")
	if err != nil || !isSVG {
		t.Fatalf("DecodeAndTrimLogoBytes plain svg: isSVG=%v err=%v", isSVG, err)
	}
	if !bytes.Contains(gotPlain, []byte(`viewBox="100 100 824 824"`)) {
		t.Fatalf("expected tightened viewBox=\"100 100 824 824\", got %s", gotPlain)
	}

	// Already full-bleed SVG stays untouched.
	fullBleed := []byte(`<svg viewBox="0 0 64 64" xmlns="http://www.w3.org/2000/svg"><rect width="64" height="64" rx="15" fill="#FFFFFF"/></svg>`)
	gotFull, isSVG, err := DecodeAndTrimLogoBytes(fullBleed, ".svg")
	if err != nil || !isSVG || !bytes.Equal(gotFull, fullBleed) {
		t.Fatalf("expected full-bleed SVG unchanged, got %s (err=%v)", gotFull, err)
	}
}

func TestRepoAvatarAutoDiscoversAssetsLogoInSidebar(t *testing.T) {
	root := t.TempDir()
	brand := color.RGBA{R: 28, G: 155, B: 92, A: 255}
	writePNGFixture(t, filepath.Join(root, "Emerald", "assets", "logo.png"), 64, 64, brand)

	app := NewApp()
	app.DisableLiveTerminal()
	app.ApplyPreferences("", config.Preferences{
		Onboarded: true,
		Locale:    "zh-Hans",
		ThemeMode: 1,
		Repos: []config.SavedRepo{
			{ID: "repo-1", Name: "Emerald", Path: filepath.Join(root, "Emerald")},
		},
	})
	app.RepoCollapsed = map[string]bool{"repo-1": true}
	tester := ui.NewTester(app.View, 960, 640)
	assertAvatarColor(t, tester, "Emerald", brand)
}

func writePNGFixture(t *testing.T, path string, w, h int, c color.RGBA) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func buildTestICO32(w, h int, c color.NRGBA) []byte {
	xorBytes := w * h * 4
	andStride := ((w + 31) / 32) * 4
	andBytes := andStride * h
	dibSize := 40 + xorBytes + andBytes

	buf := make([]byte, 6+16+dibSize)
	// ICONDIR
	binary.LittleEndian.PutUint16(buf[0:2], 0)
	binary.LittleEndian.PutUint16(buf[2:4], 1)
	binary.LittleEndian.PutUint16(buf[4:6], 1)
	// ICONDIRENTRY
	buf[6] = byte(w)
	buf[7] = byte(h)
	binary.LittleEndian.PutUint16(buf[6+4:6+6], 1)
	binary.LittleEndian.PutUint16(buf[6+6:6+8], 32)
	binary.LittleEndian.PutUint32(buf[6+8:6+12], uint32(dibSize))
	binary.LittleEndian.PutUint32(buf[6+12:6+16], 22)
	// BITMAPINFOHEADER
	dib := buf[22:]
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(w))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(h*2))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	// Pixels (BGRA bottom-up)
	for i := 0; i < w*h; i++ {
		p := 40 + i*4
		dib[p] = c.B
		dib[p+1] = c.G
		dib[p+2] = c.R
		dib[p+3] = c.A
	}
	return buf
}

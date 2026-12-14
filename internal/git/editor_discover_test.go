package git

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func makeSyntheticPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 22, G: 119, B: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func buildSyntheticICNS(chunks []struct {
	typ  string
	data []byte
}) []byte {
	var body bytes.Buffer
	for _, ch := range chunks {
		var hdr [8]byte
		copy(hdr[:4], ch.typ)
		binary.BigEndian.PutUint32(hdr[4:8], uint32(8+len(ch.data)))
		body.Write(hdr[:])
		body.Write(ch.data)
	}
	var out bytes.Buffer
	var fileHdr [8]byte
	copy(fileHdr[:4], "icns")
	binary.BigEndian.PutUint32(fileHdr[4:8], uint32(8+body.Len()))
	out.Write(fileHdr[:])
	out.Write(body.Bytes())
	return out.Bytes()
}

func TestExtractICNSPNGSelectsOptimalRetinaChunk(t *testing.T) {
	p32 := makeSyntheticPNG(t, 32, 32)
	p128 := makeSyntheticPNG(t, 128, 128)
	p512 := makeSyntheticPNG(t, 512, 512)
	icns := buildSyntheticICNS([]struct {
		typ  string
		data []byte
	}{
		{"ic11", p32},
		{"ic09", p512},
		{"ic07", p128},
	})
	got, err := ExtractICNSPNG(icns)
	if err != nil {
		t.Fatalf("ExtractICNSPNG: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(got))
	if err != nil {
		t.Fatalf("png.DecodeConfig: %v", err)
	}
	if cfg.Width != 128 || cfg.Height != 128 {
		t.Fatalf("expected 128x128 optimal chunk, got %dx%d", cfg.Width, cfg.Height)
	}
}

func TestDiscoverEditorsInMacAppDirsFiltersAndResolvesIcons(t *testing.T) {
	dir := t.TempDir()
	icnsBytes := buildSyntheticICNS([]struct {
		typ  string
		data []byte
	}{{"ic12", makeSyntheticPNG(t, 64, 64)}})

	writeFakeApp := func(appName, bundleID, dispName, iconFile string) {
		res := filepath.Join(dir, appName, "Contents", "Resources")
		if err := os.MkdirAll(res, 0o755); err != nil {
			t.Fatal(err)
		}
		plist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>CFBundleIdentifier</key><string>` + bundleID + `</string>
  <key>CFBundleDisplayName</key><string>` + dispName + `</string>
  <key>CFBundleIconFile</key><string>` + iconFile + `</string>
</dict></plist>`
		if err := os.WriteFile(filepath.Join(dir, appName, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
			t.Fatal(err)
		}
		iconName := iconFile
		if filepath.Ext(iconName) == "" {
			iconName += ".icns"
		}
		if err := os.WriteFile(filepath.Join(res, iconName), icnsBytes, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFakeApp("GoLand.app", "com.jetbrains.goland", "GoLand", "goland.icns")
	writeFakeApp("Visual Studio Code.app", "com.microsoft.VSCode", "Code", "Code")
	writeFakeApp("Antigravity.app", "com.google.antigravity", "Antigravity", "icon.icns")
	writeFakeApp("MyCode.app", "dev.mycode.desktop", "MyCode", "AppIcon.icns")
	writeFakeApp("WeChat.app", "com.tencent.xinWeChat", "WeChat", "AppIcon.icns")

	editors := discoverEditorsInMacAppDirs([]string{dir})
	if len(editors) != 3 {
		t.Fatalf("expected 3 editors, got %d: %+v", len(editors), editors)
	}
	if editors[0].ID != "vscode" || editors[0].Name != "Visual Studio Code" || editors[0].PresetIdx != 0 {
		t.Fatalf("unexpected first editor: %+v", editors[0])
	}
	if editors[1].ID != "antigravity" || editors[2].ID != "goland" {
		t.Fatalf("unexpected editor order: %+v", editors)
	}
	for _, ed := range editors {
		pngBytes, err := ExtractAppIconPNG(ed.IconPath)
		if err != nil || len(pngBytes) == 0 {
			t.Fatalf("ExtractAppIconPNG(%s): %v", ed.ID, err)
		}
	}
}

func TestDiscoverInstalledEditorsCurrentHostIcons(t *testing.T) {
	eds := DiscoverInstalledEditors()
	t.Logf("discovered %d local editors", len(eds))
	for _, ed := range eds {
		if ed.IconPath != "" {
			pngBytes, err := ExtractAppIconPNG(ed.IconPath)
			if err != nil || len(pngBytes) == 0 {
				t.Errorf("icon extraction failed for %s (%s): %v", ed.Name, ed.IconPath, err)
				continue
			}
			t.Logf("  %s (%s) -> %d bytes PNG from %s", ed.Name, ed.ID, len(pngBytes), filepath.Base(ed.IconPath))
		} else {
			t.Logf("  %s (%s) -> no icon path", ed.Name, ed.ID)
		}
	}
}

package remote

import (
	"bytes"
	"image/png"
	"os"
	"strings"
	"testing"
)

func TestEncodeQRMatrixSVGAndPNG(t *testing.T) {
	uri := "mycode://pair?host=http%3A%2F%2F192.168.1.25%3A8420&code=AB12CD34"
	m, err := EncodeQRMatrix(uri)
	if err != nil {
		t.Fatalf("EncodeQRMatrix failed: %v", err)
	}
	// 63 bytes in Byte mode (EC Level M) requires Version 4 (33x33) or higher.
	if len(m) < 33 || len(m) != len(m[0]) {
		t.Fatalf("unexpected QR matrix dimensions: %dx%d", len(m), len(m[0]))
	}
	// Top-left 7x7 finder outer border must be dark.
	for i := range 7 {
		if !m[0][i] || !m[6][i] || !m[i][0] || !m[i][6] {
			t.Fatalf("finder pattern outer border broken at i=%d", i)
		}
	}
	// Center 3x3 of finder must be dark.
	if !m[3][3] {
		t.Fatal("finder center must be dark")
	}

	svg, err := EncodeQRSVG(uri)
	if err != nil {
		t.Fatalf("EncodeQRSVG failed: %v", err)
	}
	if !strings.HasPrefix(svg, "<svg ") || !strings.Contains(svg, `fill="#FFFFFF"`) || !strings.Contains(svg, `fill="#000000"`) {
		t.Fatalf("unexpected QR SVG output")
	}

	pngBytes, err := EncodeQRPNG(uri, 8, 4)
	if err != nil {
		t.Fatalf("EncodeQRPNG failed: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("PNG decode failed: %v", err)
	}
	wantDim := (len(m) + 8) * 8
	if img.Bounds().Dx() != wantDim || img.Bounds().Dy() != wantDim {
		t.Fatalf("expected %dx%d PNG, got %dx%d", wantDim, wantDim, img.Bounds().Dx(), img.Bounds().Dy())
	}
	if p := os.Getenv("MYCODE_QR_DUMP_PATH"); p != "" {
		_ = os.WriteFile(p, pngBytes, 0o644)
	}
}

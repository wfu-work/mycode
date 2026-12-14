package main

import (
	"bytes"
	"encoding/base64"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func TestPickQRVersion_AllBoundariesAndOverflow(t *testing.T) {
	cases := []struct {
		byteLen int
		wantVer int
		wantOK  bool
	}{
		{0, 1, true},
		{14, 1, true},
		{15, 2, true},
		{26, 2, true},
		{27, 3, true},
		{42, 3, true},
		{43, 4, true},
		{62, 4, true},
		{63, 5, true},
		{84, 5, true},
		{85, 6, true},
		{106, 6, true},
		{107, 7, true},
		{122, 7, true},
		{123, 8, true},
		{152, 8, true},
		{153, 9, true},
		{180, 9, true},
		{181, 10, true},
		{213, 10, true},
		{214, 0, false},
		{512, 0, false},
	}

	for _, tc := range cases {
		spec, ok := pickQRVersion(tc.byteLen)
		if ok != tc.wantOK || (ok && spec.version != tc.wantVer) {
			t.Errorf("pickQRVersion(%d) = (ver=%d, ok=%v), want (ver=%d, ok=%v)",
				tc.byteLen, spec.version, ok, tc.wantVer, tc.wantOK)
		}
	}
}

func TestEncodeQRMatrix_VersionsAndFunctionPatterns(t *testing.T) {
	testPayloads := []struct {
		name    string
		payload string
		wantVer int
	}{
		{
			name:    "empty payload uses version 1",
			payload: "",
			wantVer: 1,
		},
		{
			name:    "short LAN pairing URI uses version 5",
			payload: "mycode://pair?host=http%3A%2F%2F192.168.1.10%3A8420&code=ABCD1234",
			wantVer: 5,
		},
		{
			name:    "version 7 long pairing URI triggers drawVersionBits",
			payload: "mycode://pair?host=" + strings.Repeat("a", 85) + "&code=A1B2C3D4",
			wantVer: 7,
		},
		{
			name:    "version 8 pairing URI triggers g2Blocks interleaving and drawVersionBits",
			payload: "mycode://pair?host=" + strings.Repeat("b", 105) + "&code=A1B2C3D4",
			wantVer: 8,
		},
		{
			name:    "version 10 max-capacity URI triggers 16-bit count and drawVersionBits",
			payload: strings.Repeat("Z", 213),
			wantVer: 10,
		},
	}

	for _, tc := range testPayloads {
		t.Run(tc.name, func(t *testing.T) {
			spec, ok := pickQRVersion(len(tc.payload))
			if !ok {
				t.Fatalf("expected valid version for len=%d", len(tc.payload))
			}
			if spec.version != tc.wantVer {
				t.Fatalf("len=%d picked version %d, want %d", len(tc.payload), spec.version, tc.wantVer)
			}

			m, err := encodeQRMatrix(tc.payload)
			if err != nil {
				t.Fatalf("encodeQRMatrix: %v", err)
			}
			n := spec.size
			if len(m) != n {
				t.Fatalf("matrix height = %d, want %d", len(m), n)
			}
			for y := range n {
				if len(m[y]) != n {
					t.Fatalf("row %d width = %d, want %d", y, len(m[y]), n)
				}
			}

			// Verify finder centers and outer 7x7 rings at the three corners.
			for _, c := range [][2]int{{3, 3}, {n - 4, 3}, {3, n - 4}} {
				if !m[c[1]][c[0]] {
					t.Fatalf("finder center (%d,%d) should be dark", c[0], c[1])
				}
				if m[c[1]][c[0]-2] || m[c[1]][c[0]+2] {
					t.Fatalf("finder inner white ring around (%d,%d) violated", c[0], c[1])
				}
				if !m[c[1]-3][c[0]-3] || !m[c[1]+3][c[0]+3] {
					t.Fatalf("finder outer dark ring around (%d,%d) violated", c[0], c[1])
				}
			}

			// Dark module invariant at (8, n-8).
			if !m[n-8][8] {
				t.Fatalf("dark module (8, %d) must be true", n-8)
			}

			// Verify version bits symmetry and exact BCH(18,6) encoding for version >= 7.
			if spec.version >= 7 {
				rem := spec.version
				for range 12 {
					rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
				}
				wantBits := (spec.version << 12) | rem
				for i := range 18 {
					want := ((wantBits >> uint(i)) & 1) != 0
					a := n - 11 + i%3
					b := i / 3
					if m[b][a] != want || m[a][b] != want {
						t.Fatalf("version %d bit %d mismatch at (%d,%d)/(%d,%d): got (%v,%v), want %v",
							spec.version, i, a, b, b, a, m[b][a], m[a][b], want)
					}
				}
			}
		})
	}
}

func TestEncodeQRPNGAndDataURI_DefaultsDeterminismAndErrors(t *testing.T) {
	t.Run("short and version-7+ data URIs decode to valid PNGs with exact dimensions", func(t *testing.T) {
		shortURI := "mycode://pair?host=http%3A%2F%2F10.0.0.2%3A8420&code=11223344"
		longURI := "mycode://pair?host=https%3A%2F%2Frelay.example.com%2Fh%2Fstudio-mac-pro-long-hostname-identifier-0123456789abcdef&code=99AABBCC"
		if spec, ok := pickQRVersion(len(longURI)); !ok || spec.version < 7 {
			t.Fatalf("expected longURI (len=%d) to require version >= 7, got ver=%d ok=%v", len(longURI), spec.version, ok)
		}

		for _, payload := range []string{shortURI, longURI} {
			uri1, err := encodeQRPNGDataURI(payload)
			if err != nil {
				t.Fatalf("encodeQRPNGDataURI(%d bytes): %v", len(payload), err)
			}
			uri2, err := encodeQRPNGDataURI(payload)
			if err != nil {
				t.Fatalf("second encodeQRPNGDataURI: %v", err)
			}
			if uri1 != uri2 {
				t.Fatalf("QR output is not deterministic")
			}
			const prefix = "data:image/png;base64,"
			if !strings.HasPrefix(uri1, prefix) {
				t.Fatalf("missing data URI prefix")
			}
			raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri1, prefix))
			if err != nil {
				t.Fatalf("base64 decode: %v", err)
			}
			img, err := png.Decode(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("png.Decode: %v", err)
			}
			spec, _ := pickQRVersion(len(payload))
			wantDim := (spec.size + 4*2) * 6
			if img.Bounds().Dx() != wantDim || img.Bounds().Dy() != wantDim {
				t.Fatalf("decoded PNG size = %dx%d, want %dx%d",
					img.Bounds().Dx(), img.Bounds().Dy(), wantDim, wantDim)
			}
			// Corner pixel inside quiet zone must be pure white.
			if c := img.At(0, 0); c != (color.RGBA{255, 255, 255, 255}) {
				t.Fatalf("expected white quiet zone pixel at (0,0), got %#v", c)
			}
			// Top-left finder module (0,0) -> pixel (4*6, 4*6) must be pure black.
			if c := img.At(4*6, 4*6); c != (color.RGBA{0, 0, 0, 255}) {
				t.Fatalf("expected black finder pixel at (24,24), got %#v", c)
			}
		}
	})

	t.Run("non-positive modulePx and negative quietModules apply safe defaults", func(t *testing.T) {
		raw, err := encodeQRPNG("hello", 0, -2)
		if err != nil {
			t.Fatalf("encodeQRPNG defaults: %v", err)
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("png.Decode: %v", err)
		}
		// Version 1 size = 21, default quiet = 4, default modulePx = 6 => (21+8)*6 = 174.
		want := (21 + 8) * 6
		if img.Bounds().Dx() != want || img.Bounds().Dy() != want {
			t.Fatalf("got %dx%d, want %dx%d", img.Bounds().Dx(), img.Bounds().Dy(), want, want)
		}
	})

	t.Run("oversized payload returns error from matrix, PNG, and data URI", func(t *testing.T) {
		oversized := strings.Repeat("x", 214)
		if _, err := encodeQRMatrix(oversized); err == nil {
			t.Fatalf("expected error from encodeQRMatrix")
		}
		if _, err := encodeQRPNG(oversized, 6, 4); err == nil {
			t.Fatalf("expected error from encodeQRPNG")
		}
		if uri, err := encodeQRPNGDataURI(oversized); err == nil || uri != "" {
			t.Fatalf("expected error from encodeQRPNGDataURI, got uri=%q err=%v", uri, err)
		}
	})
}

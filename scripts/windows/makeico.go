//go:build ignore

// makeico converts a square PNG icon into a multi-resolution Windows .ico file
// using only the Go standard library (32-bit BGRA DIB entries for sizes <= 128
// and an embedded PNG entry for 256x256).
//
// Usage:
//
//	go run scripts/windows/makeico.go assets/icon.png path/to/MyCode.ico
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
)

var iconSizes = []int{16, 24, 32, 48, 64, 128, 256}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintf(os.Stderr, "usage: %s <input.png> <output.ico>\n", filepath.Base(os.Args[0]))
		os.Exit(2)
	}
	if err := convert(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintf(os.Stderr, "makeico: %v\n", err)
		os.Exit(1)
	}
}

func convert(inPath, outPath string) error {
	f, err := os.Open(inPath)
	if err != nil {
		return fmt.Errorf("open input png: %w", err)
	}
	defer f.Close()

	src, err := png.Decode(f)
	if err != nil {
		return fmt.Errorf("decode png: %w", err)
	}

	type icoEntry struct {
		size int
		data []byte
	}
	entries := make([]icoEntry, 0, len(iconSizes))
	for _, size := range iconSizes {
		scaled := scaleBox(src, size, size)
		var data []byte
		if size >= 256 {
			var buf bytes.Buffer
			if err := png.Encode(&buf, scaled); err != nil {
				return fmt.Errorf("encode %dx%d png frame: %w", size, size, err)
			}
			data = buf.Bytes()
		} else {
			data = encodeBMPDIB(scaled)
		}
		entries = append(entries, icoEntry{size: size, data: data})
	}

	var out bytes.Buffer
	// ICONDIR header: reserved=0, type=1 (ICO), count=len(entries)
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))
	_ = binary.Write(&out, binary.LittleEndian, uint16(1))
	_ = binary.Write(&out, binary.LittleEndian, uint16(len(entries)))

	offset := uint32(6 + 16*len(entries))
	for _, e := range entries {
		dim := uint8(e.size)
		if e.size >= 256 {
			// In the ICO format, width/height of 0 denotes 256 pixels.
			dim = 0
		}
		out.WriteByte(dim)                                      // bWidth
		out.WriteByte(dim)                                      // bHeight
		out.WriteByte(0)                                        // bColorCount
		out.WriteByte(0)                                        // bReserved
		_ = binary.Write(&out, binary.LittleEndian, uint16(1))  // wPlanes
		_ = binary.Write(&out, binary.LittleEndian, uint16(32)) // wBitCount
		_ = binary.Write(&out, binary.LittleEndian, uint32(len(e.data)))
		_ = binary.Write(&out, binary.LittleEndian, offset)
		offset += uint32(len(e.data))
	}
	for _, e := range entries {
		out.Write(e.data)
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	if err := os.WriteFile(outPath, out.Bytes(), 0o644); err != nil {
		return fmt.Errorf("write ico: %w", err)
	}
	return nil
}

// scaleBox downsamples src to (dstW, dstH) using exact premultiplied-alpha
// area averaging so transparent icon edges stay crisp without halo artifacts.
func scaleBox(src image.Image, dstW, dstH int) *image.NRGBA {
	b := src.Bounds()
	srcW := b.Dx()
	srcH := b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))

	for dy := 0; dy < dstH; dy++ {
		sy0 := float64(dy) * float64(srcH) / float64(dstH)
		sy1 := float64(dy+1) * float64(srcH) / float64(dstH)
		iy0 := int(sy0)
		iy1 := int(sy1)
		if float64(iy1) < sy1 {
			iy1++
		}
		if iy1 > srcH {
			iy1 = srcH
		}

		for dx := 0; dx < dstW; dx++ {
			sx0 := float64(dx) * float64(srcW) / float64(dstW)
			sx1 := float64(dx+1) * float64(srcW) / float64(dstW)
			ix0 := int(sx0)
			ix1 := int(sx1)
			if float64(ix1) < sx1 {
				ix1++
			}
			if ix1 > srcW {
				ix1 = srcW
			}

			var sumR, sumG, sumB, sumA, totalW float64
			for sy := iy0; sy < iy1; sy++ {
				wy := minFloat(sy1, float64(sy+1)) - maxFloat(sy0, float64(sy))
				if wy <= 0 {
					continue
				}
				for sx := ix0; sx < ix1; sx++ {
					wx := minFloat(sx1, float64(sx+1)) - maxFloat(sx0, float64(sx))
					if wx <= 0 {
						continue
					}
					w := wx * wy
					r, g, bl, a := src.At(b.Min.X+sx, b.Min.Y+sy).RGBA()
					// RGBA() returns alpha-premultiplied 16-bit channels.
					sumR += float64(r) * w
					sumG += float64(g) * w
					sumB += float64(bl) * w
					sumA += float64(a) * w
					totalW += w
				}
			}

			if totalW == 0 || sumA == 0 {
				dst.SetNRGBA(dx, dy, color.NRGBA{})
				continue
			}
			avgA := sumA / totalW
			alpha8 := clampByte(avgA / 257.0)
			// Un-premultiply RGB by average alpha to emit straight NRGBA.
			r8 := clampByte((sumR / sumA) * 255.0)
			g8 := clampByte((sumG / sumA) * 255.0)
			b8 := clampByte((sumB / sumA) * 255.0)
			dst.SetNRGBA(dx, dy, color.NRGBA{R: r8, G: g8, B: b8, A: alpha8})
		}
	}
	return dst
}

// encodeBMPDIB encodes img as a 32-bit BGRA BITMAPINFOHEADER DIB with an
// accompanying 1-bit AND mask as required for uncompressed ICO entries.
func encodeBMPDIB(img *image.NRGBA) []byte {
	w := img.Bounds().Dx()
	h := img.Bounds().Dy()
	andRowBytes := ((w + 31) / 32) * 4
	xorBytes := w * h * 4
	andBytes := andRowBytes * h

	var buf bytes.Buffer
	buf.Grow(40 + xorBytes + andBytes)

	// BITMAPINFOHEADER (40 bytes); biHeight is 2*h to account for XOR + AND masks.
	_ = binary.Write(&buf, binary.LittleEndian, uint32(40))                // biSize
	_ = binary.Write(&buf, binary.LittleEndian, int32(w))                  // biWidth
	_ = binary.Write(&buf, binary.LittleEndian, int32(h*2))                // biHeight
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))                 // biPlanes
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))                // biBitCount
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))                 // biCompression (BI_RGB)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(xorBytes+andBytes)) // biSizeImage
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))                  // biXPelsPerMeter
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))                  // biYPelsPerMeter
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))                 // biClrUsed
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))                 // biClrImportant

	// XOR pixel mask: bottom-up BGRA rows.
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			buf.WriteByte(c.B)
			buf.WriteByte(c.G)
			buf.WriteByte(c.R)
			buf.WriteByte(c.A)
		}
	}

	// 1-bit AND mask: bottom-up, 1 marks fully transparent pixels for legacy renderers.
	row := make([]byte, andRowBytes)
	for y := h - 1; y >= 0; y-- {
		clear(row)
		for x := 0; x < w; x++ {
			if img.NRGBAAt(x, y).A == 0 {
				row[x/8] |= 1 << (7 - uint(x%8))
			}
		}
		buf.Write(row)
	}

	return buf.Bytes()
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

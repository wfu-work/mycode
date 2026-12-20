package capture

import (
	"bytes"
	"image"
	"image/jpeg"
	"math"
)

type rect struct{ X, Y, W, H float64 }
type point struct{ X, Y float64 }

// Only Pixels are encoded for the phone. Window placement stays on the Mac.
type Frame struct {
	Pixels image.Image
	window Window
	bounds rect
}

func (f *Frame) JPEG() ([]byte, error) {
	var b bytes.Buffer
	if jpeg.Encode(&b, f.Pixels, &jpeg.Options{Quality: 88}) != nil || b.Len() > 1<<20 {
		return nil, ErrTarget
	}
	return b.Bytes(), nil
}
func InRange(u, v float64) bool      { return u >= 0 && u < 1 && v >= 0 && v < 1 }
func (r rect) at(u, v float64) point { return point{r.X + u*r.W, r.Y + v*r.H} }
func (r rect) contains(p point) bool {
	return InRange((p.X-r.X)/r.W, (p.Y-r.Y)/r.H) && r.W > 0 && r.H > 0
}

// Compare original pixels (before JPEG compression), including a margin
// around the intended point. Unrelated animation elsewhere is allowed.
func (f *Frame) unchanged(next *Frame, u, v float64) bool {
	if !InRange(u, v) || f.bounds != next.bounds || f.window != next.window || f.Pixels.Bounds() != next.Pixels.Bounds() {
		return false
	}
	b := f.Pixels.Bounds()
	x, y := int(u*float64(b.Dx())), int(v*float64(b.Dy()))
	dx, dy := max(12, int(math.Ceil(18*float64(b.Dx())/f.bounds.W))), max(12, int(math.Ceil(18*float64(b.Dy())/f.bounds.H)))
	area := image.Rect(x-dx, y-dy, x+dx+1, y+dy+1).Intersect(b)
	for p := area.Min.Y; p < area.Max.Y; p++ {
		for q := area.Min.X; q < area.Max.X; q++ {
			if f.Pixels.At(q, p) != next.Pixels.At(q, p) {
				return false
			}
		}
	}
	return !area.Empty()
}

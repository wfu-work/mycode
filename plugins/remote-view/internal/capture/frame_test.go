package capture

import (
	"image"
	"image/color"
	"math"
	"testing"
)

func TestPlacementAndRevalidation(t *testing.T) {
	r := rect{-1200, 80, 900, 600}
	if r.at(.75, .4) != (point{-525, 320}) || r.contains(point{-300, 320}) || !r.contains(point{-1200, 80}) {
		t.Fatal("placement")
	}
	for _, v := range []float64{-1, 1, math.Inf(1), math.NaN()} {
		if InRange(.1, v) || InRange(v, .1) {
			t.Fatal("invalid coordinate", v)
		}
	}
	img := image.NewRGBA(image.Rect(0, 0, 1800, 1200))
	f := Frame{image.NewRGBA(img.Bounds()), Window{PID: 9, ID: 7}, r}
	next := Frame{img, f.window, r}
	img.Set(1, 1, color.White)
	if !f.unchanged(&next, .75, .4) {
		t.Fatal("unrelated animation")
	}
	next.bounds.X++
	if f.unchanged(&next, .75, .4) {
		t.Fatal("moved window")
	}
	next.bounds = r
	next.window.ID++
	if f.unchanged(&next, .75, .4) {
		t.Fatal("different window")
	}
	next.window = f.window
	img.Set(1350, 480, color.White)
	if f.unchanged(&next, .75, .4) {
		t.Fatal("changed target")
	}
}

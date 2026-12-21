package mycodeui

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	xdraw "golang.org/x/image/draw"
)

// Editing is opt-in. Until the first edit, only the existing preview or
// lightbox cache owns the image. Pixel snapshots are immutable once published.
type imageViewer struct {
	undo, redo    []*image.NRGBA
	pixels, saved *image.NRGBA
	bitmap        *ui.Bitmap
	busy, focus   bool
	tool          string
	ink           int
	text          *ui.Signal[string]
	note          ui.Point
	pan           ui.Point
	gesture       imageGesture
	discard       func()
}

type imageGesture struct {
	down          bool
	start, origin ui.Point
	points        []ui.Point
	width         float32
}

const (
	maxEditPixels = 24 << 20
	undoBudget    = 96 << 20
)

func canEditSize(w, h int) bool {
	return w > 0 && h > 0 && w <= 32768 && h <= 32768 && w <= maxEditPixels/h
}

func decodeEditableImage(data []byte) (*image.NRGBA, error) {
	var src image.Image
	if cfg, format, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		if !canEditSize(cfg.Width, cfg.Height) {
			return nil, errors.New("image exceeds editing limit")
		}
		im, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		if format == "jpeg" {
			if orientation := photoOrientation(data); orientation > 1 && orientation <= 8 {
				return orientPhoto(im, orientation), nil
			}
		}
		src = im
	} else {
		svg, err := ui.ParseSVG(data)
		if err != nil {
			return nil, err
		}
		w, h := svg.Size()
		if !canEditSize(int(w), int(h)) {
			return nil, errors.New("invalid SVG dimensions")
		}
		src = svg.Image(int(w), int(h), nil)
	}
	if pixels, ok := src.(*image.NRGBA); ok {
		return pixels, nil
	}
	return clonePixels(src), nil
}

func clonePixels(src image.Image) *image.NRGBA {
	dst := image.NewNRGBA(src.Bounds())
	draw.Draw(dst, dst.Bounds(), src, src.Bounds().Min, draw.Src)
	return dst
}

func pushSnapshot(stack []*image.NRGBA, img *image.NRGBA) []*image.NRGBA {
	stack = append(stack, img)
	bytes := 0
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i] != nil {
			bytes += len(stack[i].Pix)
		}
		if bytes > undoBudget || len(stack)-i > 24 {
			clear(stack[:i+1])
			return stack[i+1:]
		}
	}
	return stack
}

// A completion for a closed or navigated-away image cannot replace the current
// picture. Copying, resizing and undo all use the same immutable snapshots.
func (a *App) changeImage(direction int, edit func(*image.NRGBA) *image.NRGBA) {
	v := a.viewer
	if v == nil || v.busy {
		return
	}
	prior := v.pixels
	var next *image.NRGBA
	if direction != 0 {
		from, to := &v.undo, &v.redo
		if direction > 0 {
			from, to = to, from
		}
		n := len(*from) - 1
		if n < 0 {
			return
		}
		next = (*from)[n]
		(*from)[n] = nil
		*from = (*from)[:n]
		*to = pushSnapshot(*to, prior)
	}
	read := a.imageReader(a.LightboxImagePath)
	v.busy = true
	a.markOverlays()
	a.imageJob(func() func() {
		var err error
		if edit != nil {
			if prior != nil {
				next = clonePixels(prior)
			} else {
				var data []byte
				data, err = read()
				if err == nil {
					next, err = decodeEditableImage(data)
				}
			}
			if err == nil {
				next = edit(next)
			}
		}
		var bitmap *ui.Bitmap
		if next != nil {
			bitmap = ui.NewBitmap(next)
		}
		return func() {
			if v != a.viewer {
				return
			}
			v.busy = false
			if err != nil || edit != nil && next == nil {
				if err != nil {
					a.toast(a.t("image.editFailed"))
				} else {
					a.toast(a.t("image.noBackground"))
				}
				a.markOverlays()
				return
			}
			if edit != nil {
				v.undo = pushSnapshot(v.undo, prior)
				v.redo = nil
			}
			v.pixels, v.bitmap = next, bitmap
			a.markOverlays()
		}
	})
}

func strokeImage(dst *image.NRGBA, points []ui.Point, width float32, ink color.NRGBA) {
	// Stamp antialiased discs at a fraction of the brush radius. Include
	// single clicks and interpolate sparse pointer events in source pixels.
	r := max(0.75, width/2)
	stamp := func(x, y float32) {
		for py := max(0, int(y-r-1)); py < min(dst.Rect.Dy(), int(y+r+2)); py++ {
			for px := max(0, int(x-r-1)); px < min(dst.Rect.Dx(), int(x+r+2)); px++ {
				dx, dy := float32(px)+0.5-x, float32(py)+0.5-y
				cover := min(1, r+0.5-float32(math.Sqrt(float64(dx*dx+dy*dy))))
				if cover <= 0 {
					continue
				}
				if cover >= 1 {
					dst.SetNRGBA(px, py, ink)
					continue
				}
				old := dst.NRGBAAt(px, py)
				mix := func(a, b uint8) uint8 { return uint8(float32(a)*(1-cover) + float32(b)*cover) }
				if ink.A == 0 {
					old.A = mix(old.A, 0)
					dst.SetNRGBA(px, py, old)
				} else {
					dst.SetNRGBA(px, py, color.NRGBA{R: mix(old.R, ink.R), G: mix(old.G, ink.G), B: mix(old.B, ink.B), A: mix(old.A, ink.A)})
				}
			}
		}
	}
	for i, p := range points {
		if i == 0 {
			stamp(p.X, p.Y)
			continue
		}
		prev := points[i-1]
		dx, dy := p.X-prev.X, p.Y-prev.Y
		n := max(1, int(math.Ceil(math.Hypot(float64(dx), float64(dy))/max(0.5, float64(r)*0.5))))
		for j := 1; j <= n; j++ {
			f := float32(j) / float32(n)
			stamp(prev.X+dx*f, prev.Y+dy*f)
		}
	}
}

// Remove flat backgrounds connected to an edge, keeping enclosed regions of
// the same color (e.g. white text on a dark panel) intact.
func clearImageBackground(dst *image.NRGBA) *image.NRGBA {
	w, h := dst.Rect.Dx(), dst.Rect.Dy()
	similar := func(a, b color.NRGBA) bool {
		dr, dg, db := int(a.R)-int(b.R), int(a.G)-int(b.G), int(a.B)-int(b.B)
		return dr*dr+dg*dg+db*db <= 32*32
	}
	corners := []color.NRGBA{dst.NRGBAAt(0, 0), dst.NRGBAAt(w-1, 0), dst.NRGBAAt(0, h-1), dst.NRGBAAt(w-1, h-1)}
	var bg color.NRGBA
	best := 0
	for _, c := range corners {
		if c.A == 0 {
			continue
		}
		n := 0
		for _, other := range corners {
			if other.A != 0 && similar(c, other) {
				n++
			}
		}
		if n > best {
			bg, best = c, n
		}
	}
	if best < 2 {
		return nil
	}
	var queue []int
	visit := func(x, y int) {
		if x < 0 || y < 0 || x >= w || y >= h {
			return
		}
		c := dst.NRGBAAt(x, y)
		if c.A == 0 || !similar(c, bg) {
			return
		}
		dst.SetNRGBA(x, y, color.NRGBA{})
		queue = append(queue, y*w+x)
	}
	for x := range w {
		visit(x, 0)
		visit(x, h-1)
	}
	for y := range h {
		visit(0, y)
		visit(w-1, y)
	}
	for len(queue) > 0 {
		pos := queue[0]
		queue = queue[1:]
		x, y := pos%w, pos/w
		visit(x-1, y)
		visit(x+1, y)
		visit(x, y-1)
		visit(x, y+1)
	}
	return dst
}

func rescaleImage(src *image.NRGBA, w, h int) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Rect, src, src.Rect, draw.Src, nil)
	return dst
}

// SVG text uses the same system font fallback as the native viewer, including CJK.
func addImageNote(dst *image.NRGBA, point ui.Point, text string, scale float32) {
	font := max(8, min(180, int(14/scale)))
	units := 0
	for _, r := range text {
		if r > 127 {
			units += 10
		} else {
			units += 7
		}
	}
	w := min(dst.Rect.Dx(), font*(units+18)/10)
	h := min(dst.Rect.Dy(), font*2)
	svg, err := ui.ParseSVG([]byte(fmt.Sprintf(`<svg width="%d" height="%d" xmlns="http://www.w3.org/2000/svg"><rect width="%d" height="%d" rx="%d" fill="#222329"/><text x="%d" y="%d" fill="white" font-size="%d">%s</text></svg>`,
		w, h, w, h, font/2, font*3/4, font*4/3, font, html.EscapeString(strings.TrimSpace(text)))))
	if err != nil {
		return
	}
	x, y := min(int(point.X), dst.Rect.Dx()-w), min(int(point.Y), dst.Rect.Dy()-h)
	draw.Draw(dst, image.Rect(x, y, x+w, y+h), svg.Image(w, h, nil), image.Point{}, draw.Over)
}

package mycodeui

import (
	"image"
	"image/color"
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"mycode/internal/components"
)

func viewerRect(w, h, width, height, scale float32, pan ui.Point) ui.Rect {
	dw, dh := w*scale, h*scale
	mx, my := max(0, (dw-width)/2), max(0, (dh-height)/2)
	return ui.Rect{X: (width-dw)/2 + min(mx, max(-mx, pan.X)), Y: (height-dh)/2 + min(my, max(-my, pan.Y)), W: dw, H: dh}
}

func (a *App) imageStage(p components.Palette, path string, src ui.ImageSource, width, height, fit float32) {
	v := a.viewer
	w, h := ui.ImageSize(src)
	scale := func() float32 {
		if a.LightboxZoom > 0 {
			return a.LightboxZoom
		}
		return fit
	}
	rect := func() ui.Rect { return viewerRect(w, h, width, height, scale(), v.pan) }
	pan := func(offset ui.Point) {
		r := viewerRect(w, h, width, height, scale(), offset)
		v.pan = ui.Point{X: r.X + (r.W-width)/2, Y: r.Y + (r.H-height)/2}
	}
	// Keep the pixel under the mouse or pinch center in place while zooming.
	zoom := func(x, y, factor float32) {
		if v.busy || v.discard != nil || v.gesture.down {
			return
		}
		old, before := rect(), scale()
		a.applyLightboxZoomFactor(fit, factor)
		ratio := scale() / before
		pan(ui.Point{X: x - width/2 + (old.Center().X-x)*ratio, Y: y - height/2 + (old.Center().Y-y)*ratio})
		a.markOverlays()
	}
	editing := v.tool == "mark" || v.tool == "erase"
	cursor := s.CursorZoomIn
	if a.LightboxZoom > 0 {
		cursor = s.CursorGrab
	}
	if editing || v.tool == "comment" {
		cursor = s.CursorCrosshair
	}
	stage := ui.Box().Key("img-lightbox-img").Label(lightboxDisplayTitle(path)).
		Style(s.Width(width), s.Height(height), s.NoShrink(true), s.Overflow(s.Clip), s.Cursor(cursor))
	stage.PopoverMenu(a.imageMenu(path, nil, nil))
	stage.OnPinch(func(ev ui.Pinch) { zoom(ev.X, ev.Y, ev.Scale) }).
		OnScroll(func(ev ui.ScrollEvent) bool {
			if !ev.Precise {
				zoom(ev.X, ev.Y, wheelZoomFactor(ev.DY, .004))
			} else if ev.Mods&(ui.Cmd|ui.Ctrl) != 0 {
				if !ev.Momentum {
					zoom(ev.X, ev.Y, wheelZoomFactor(ev.DY, .006))
				}
			} else {
				pan(ui.Point{X: v.pan.X - ev.DX, Y: v.pan.Y - ev.DY})
				stage.Repaint()
			}
			return true
		})
	ink := components.MarkupInks[v.ink]
	stage.OnPointer(func(e ui.PointerEvent) {
		if e.Button != 0 || v.busy || v.discard != nil || a.viewer != v {
			return
		}
		r := rect()
		g := &v.gesture
		at := ui.Point{X: e.X, Y: e.Y}
		pixel := ui.Point{X: min(w, max(0, (e.X-r.X)/scale())), Y: min(h, max(0, (e.Y-r.Y)/scale()))}
		switch e.Kind {
		case ui.PointerPress:
			if !r.Contains(at) {
				if v.tool == "" {
					a.dismissViewer()
				}
				return
			}
			if v.tool == "comment" {
				v.note = pixel
				stage.Repaint()
				return
			}
			if v.tool == "resize" {
				return
			}
			*g = imageGesture{down: true, start: at, origin: v.pan}
			if editing {
				g.width = min(96, 3/scale())
				if v.tool == "erase" {
					g.width = min(192, 20/scale())
				}
				g.points = []ui.Point{pixel}
			}
		case ui.PointerMove, ui.PointerRelease:
			if !g.down {
				return
			}
			dx, dy := e.X-g.start.X, e.Y-g.start.Y
			moved := math.Abs(float64(dx))+math.Abs(float64(dy)) > 3
			if editing {
				if len(g.points) == 0 || pixel != g.points[len(g.points)-1] {
					g.points = append(g.points, pixel)
				}
			} else if moved {
				pan(ui.Point{X: g.origin.X + dx, Y: g.origin.Y + dy})
			}
			if e.Kind == ui.PointerRelease {
				points, brush := g.points, g.width
				*g = imageGesture{}
				if editing {
					col := color.NRGBA{R: ink.R, G: ink.G, B: ink.B, A: 255}
					if v.tool == "erase" {
						col = color.NRGBA{}
					}
					a.changeImage(0, func(im *image.NRGBA) *image.NRGBA {
						strokeImage(im, points, brush, col)
						return im
					})
				} else if !moved {
					if a.LightboxZoom > 0 {
						a.setViewerZoom(0)
					} else if fit < .99 {
						zoom(e.X, e.Y, 1/fit)
					} else {
						zoom(e.X, e.Y, 2)
					}
				}
			}
		case ui.PointerCancel:
			*g = imageGesture{}
		}
		stage.Repaint()
	})
	stage.Draw(func(b *ui.Painter, box ui.Rect) {
		r := rect()
		r.X += box.X
		r.Y += box.Y
		var radius float32
		if a.LightboxZoom == 0 && v.tool == "" && min(r.W, r.H) > 240 {
			radius = 10
		}
		b.Clip(r.Intersect(box), radius, func() {
			b.Image(src, r, ui.Contain)
			if v.tool == "comment" {
				x, y := r.X+v.note.X*scale(), r.Y+v.note.Y*scale()
				b.Fill(ui.Rect{X: x - 6, Y: y - 6, W: 12, H: 12}, p.Text, 6)
				b.Fill(ui.Rect{X: x - 4, Y: y - 4, W: 8, H: 8}, p.Link, 4)
			}
			points := v.gesture.points
			pen := ink
			if v.tool == "erase" {
				pen = p.Background
			}
			d := v.gesture.width * scale()
			var last ui.Point
			for i, pt := range points {
				x, y := r.X+pt.X*scale(), r.Y+pt.Y*scale()
				if i > 0 {
					b.Line(last.X, last.Y, x, y, d, pen)
				}
				b.Fill(ui.Rect{X: x - d/2, Y: y - d/2, W: d, H: d}, pen, d/2)
				last = ui.Point{X: x, Y: y}
			}
		})
	})
}

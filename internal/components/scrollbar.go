package components

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	slimScrollbarTrackTop    float32 = 12
	slimScrollbarTrackBottom float32 = 16
	slimScrollbarMinThumb    float32 = 22
	slimScrollbarMaxThumb    float32 = 48
	slimScrollbarHitWidth    float32 = 12
)

// SlimThumbGeometry computes a thin, short, length-capped vertical scrollbar
// thumb relative to the track's top edge (y=0 at trackTop). Unlike native
// proportional bars that stretch to 80-90% of a tall viewport when content
// barely overflows, the thumb stays compact (22..48 DIP) while smoothly
// encoding both scroll progress and relative document length.
func SlimThumbGeometry(viewH, maxY, curY float32) (top, height, travel float32, ok bool) {
	trackH := viewH - slimScrollbarTrackTop - slimScrollbarTrackBottom
	if maxY <= 2 || viewH <= 0 || trackH < slimScrollbarMinThumb+8 {
		return 0, 0, 0, false
	}
	ratio := viewH / (viewH + maxY)
	if ratio < 0 {
		ratio = 0
	} else if ratio > 1 {
		ratio = 1
	}
	capH := min(slimScrollbarMaxThumb, trackH*0.22)
	if capH < slimScrollbarMinThumb {
		capH = slimScrollbarMinThumb
	}
	height = slimScrollbarMinThumb + (capH-slimScrollbarMinThumb)*ratio
	travel = max(trackH-height, 0)
	progress := curY / maxY
	if progress < 0 {
		progress = 0
	} else if progress > 1 {
		progress = 1
	}
	top = travel * progress
	return top, height, travel, true
}

// SlimVerticalScrollbar mounts a macOS-inspired thin & short floating overlay
// vertical scrollbar on the right edge of its positioned parent container.
// Call Scrollbars(false) on the inner scroll container / ui.List so only this
// compact draggable indicator is painted.
func SlimVerticalScrollbar(pal Palette, key string, st *ui.ScrollState, viewHeight func() float32, hostHovered *ui.Signal[bool]) {
	if st == nil || viewHeight == nil {
		return
	}
	barHovered := ui.NewSignal(false)
	dragging := ui.NewSignal(false)
	var grabOffset float32

	thumbRest := s.LightDark(s.RGBA(0, 0, 0, 0.16), s.RGBA(255, 255, 255, 0.18))
	thumbHover := s.LightDark(s.RGBA(0, 0, 0, 0.30), s.RGBA(255, 255, 255, 0.34))
	thumbDrag := s.LightDark(s.RGBA(0, 0, 0, 0.44), s.RGBA(255, 255, 255, 0.48))

	thumbTransition := ui.Animate(&ui.Transition{
		Animation: AnimFast,
		Colors:    true,
		Opacity:   true,
	})

	ui.Show(func() bool {
		_, _, _, ok := SlimThumbGeometry(viewHeight(), st.MaxY(), st.Y())
		return ok
	}, func() {
		track := ui.Box().Key(key).Style(
			s.Position(s.Absolute),
			s.Right(2),
			s.Top(slimScrollbarTrackTop),
			s.Bottom(slimScrollbarTrackBottom),
			s.Width(slimScrollbarHitWidth),
			s.ZIndex(9),
			s.Cursor(s.CursorDefault),
		).OnHover(func(in bool) {
			barHovered.Set(in)
		}).OnPointer(func(ev ui.PointerEvent) {
			maxY := st.MaxY()
			top, h, travel, ok := SlimThumbGeometry(viewHeight(), maxY, st.Y())
			if !ok || travel <= 0 {
				dragging.Set(false)
				return
			}
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button != 0 {
					return
				}
				dragging.Set(true)
				if ev.Y >= top && ev.Y <= top+h {
					grabOffset = ev.Y - top
				} else {
					grabOffset = h / 2
					target := max(0, min(ev.Y-grabOffset, travel))
					st.ScrollTo(0, (target/travel)*maxY)
				}
			case ui.PointerMove:
				if !dragging.Peek() {
					return
				}
				target := max(0, min(ev.Y-grabOffset, travel))
				st.ScrollTo(0, (target/travel)*maxY)
			case ui.PointerRelease, ui.PointerCancel:
				dragging.Set(false)
			}
		})

		track.Children(func() {
			ui.Box().Key(key+"-thumb").PassThrough(true).Style(
				s.Position(s.Absolute),
				s.Right(3),
				s.Radius(RadiusPill),
				s.Dynamic(func() s.Attr {
					top, h, _, ok := SlimThumbGeometry(viewHeight(), st.MaxY(), st.Y())
					if !ok {
						return s.Opacity(0)
					}
					drag := dragging.Get()
					hov := barHovered.Get()
					visible := drag || hov || st.Scrolling() || (hostHovered != nil && hostHovered.Get())

					w := float32(3)
					rightInset := float32(3)
					bg := thumbRest
					if drag {
						w = 4.5
						rightInset = 2.25
						bg = thumbDrag
					} else if hov {
						w = 4.5
						rightInset = 2.25
						bg = thumbHover
					}
					op := float32(0)
					if visible {
						op = 1
					}
					return s.Of(
						s.Top(top),
						s.Height(h),
						s.Width(w),
						s.Right(rightInset),
						s.Background(bg),
						s.Opacity(op),
					)
				}),
				thumbTransition,
			)
		})
	})
}

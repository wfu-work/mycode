package components

import (
	"fmt"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSlimThumbGeometryStaysCompactAndTracksScroll(t *testing.T) {
	// No overflow -> hidden.
	if _, _, _, ok := SlimThumbGeometry(600, 0, 0); ok {
		t.Fatal("expected hidden scrollbar when maxY == 0")
	}

	// Small overflow on a tall viewport must remain short (<= 48 DIP), never a full-height bar.
	top0, hSmall, travelSmall, ok := SlimThumbGeometry(600, 60, 0)
	if !ok {
		t.Fatal("expected visible scrollbar for maxY=60")
	}
	if top0 != 0 {
		t.Fatalf("expected top=0 at curY=0, got %v", top0)
	}
	if hSmall < slimScrollbarMinThumb || hSmall > slimScrollbarMaxThumb {
		t.Fatalf("expected short thumb height in [%v,%v], got %v", slimScrollbarMinThumb, slimScrollbarMaxThumb, hSmall)
	}

	// Scrolling to bottom moves thumb cleanly to travel.
	topEnd, _, _, ok := SlimThumbGeometry(600, 60, 60)
	if !ok || topEnd != travelSmall {
		t.Fatalf("expected top=%v at bottom, got %v (ok=%v)", travelSmall, topEnd, ok)
	}

	// Very long thread produces a shorter thumb than a barely-overflowing thread.
	_, hLong, _, ok := SlimThumbGeometry(600, 5000, 2500)
	if !ok {
		t.Fatal("expected visible scrollbar for maxY=5000")
	}
	if hLong >= hSmall || hLong < slimScrollbarMinThumb {
		t.Fatalf("expected long thread thumb (%v) shorter than short thread thumb (%v) and >= %v", hLong, hSmall, slimScrollbarMinThumb)
	}
}

func TestUIThemeConfiguresSlimScrollbars(t *testing.T) {
	for _, dark := range []bool{false, true} {
		th := UITheme(NewPalette(dark))
		if th.ScrollbarStyle.ThumbWidth != 3.5 || th.ScrollbarWidth != 3.5 {
			t.Fatalf("dark=%v: expected slim 3.5 DIP scrollbar width, got style=%v width=%v", dark, th.ScrollbarStyle.ThumbWidth, th.ScrollbarWidth)
		}
		if th.ScrollbarStyle.TrackWidth < th.ScrollbarStyle.ThumbWidth {
			t.Fatalf("dark=%v: TrackWidth (%v) < ThumbWidth (%v)", dark, th.ScrollbarStyle.TrackWidth, th.ScrollbarStyle.ThumbWidth)
		}
	}
}

func TestSlimVerticalScrollbarMountsAndScrollsOnTrackClick(t *testing.T) {
	pal := NewPalette(false)
	st := ui.NewScrollState()
	hovered := ui.NewSignal(true)

	tester := ui.NewTester(func() {
		ui.Current().SetTheme(UITheme(pal))
		wrap := ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Background))
		wrapSz := wrap.Size()
		wrap.Children(func() {
			ui.ScrollView().TrackScroll(st).Scrollbars(false).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Padding(12)).Children(func() {
					for i := range 30 {
						ui.Text(fmt.Sprintf("Message row %d", i)).Style(s.Height(28), s.FontSize(13), s.TextColor(pal.Text))
					}
				})
			})
			SlimVerticalScrollbar(pal, "test-slim-bar", st, func() float32 {
				return wrapSz.Get().Height
			}, hovered)
		})
	}, 420, 400)

	tester.Frame()
	if st.MaxY() <= 0 {
		t.Fatalf("expected scrollable content, got MaxY=%v", st.MaxY())
	}
	// Click near bottom of the slim vertical track on the right edge -> scrolls downward.
	tester.Press(ui.Point{X: 414, Y: 340}, 0)
	tester.Release(ui.Point{X: 414, Y: 340})
	tester.Frame()
	if st.Y() <= 0 {
		t.Fatalf("expected clicking slim scrollbar track to scroll downward, got Y=%v (MaxY=%v)", st.Y(), st.MaxY())
	}
}

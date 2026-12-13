package mycodeui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func dragPointer(tt *ui.Tester, fromX, fromY, toX, toY float32) {
	tt.Press(ui.Point{X: fromX, Y: fromY}, 0)
	for k := 1; k <= 5; k++ {
		f := float32(k) / 5
		tt.MoveTo(ui.Point{X: fromX + (toX-fromX)*f, Y: fromY + (toY-fromY)*f})
	}
	tt.Release(ui.Point{X: toX, Y: toY})
}

func tabIDs(p *ChatPane) []string {
	out := make([]string, len(p.Tabs))
	for i, tab := range p.Tabs {
		out[i] = tab.ID
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPaneDropZoneFor(t *testing.T) {
	cases := []struct {
		name          string
		nx, ny        float32
		canDropCenter bool
		want          paneDropZone
	}{
		{"right edge", 0.90, 0.50, false, dropZoneSplitRight},
		{"left edge", 0.10, 0.50, false, dropZoneSplitLeft},
		{"bottom edge", 0.50, 0.90, false, dropZoneSplitDown},
		{"top edge", 0.50, 0.10, false, dropZoneSplitUp},
		{"top-right corner closer to right", 0.94, 0.12, false, dropZoneSplitRight},
		{"top-right corner closer to top", 0.88, 0.05, false, dropZoneSplitUp},
		{"center same pane", 0.50, 0.50, false, dropZoneNone},
		{"center other pane", 0.50, 0.50, true, dropZoneCenter},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := paneDropZoneFor(tc.nx, tc.ny, tc.canDropCenter); got != tc.want {
				t.Fatalf("paneDropZoneFor(%v, %v, %v) = %v, want %v", tc.nx, tc.ny, tc.canDropCenter, got, tc.want)
			}
		})
	}
}

func TestTabDragReorderWithinPane(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	// Add a third tab so we have [tab-1, tab-2, tab-3].
	tab3 := app.openBlankTab(app.Panes[0])
	tab3.CustomTitle = "Third Tab"
	app.Panes[0].ActiveTab = 0
	app.focusPane(app.Panes[0])
	tester.Frame()

	t1Rect, ok := tester.Find("Tab Add rate limiting to the public API")
	if !ok {
		t.Fatal("tab-1 not found")
	}
	t3Rect, ok := tester.Find("Tab Third Tab")
	if !ok {
		t.Fatal("tab-3 not found")
	}

	// Drag tab-1 past the right half of tab-3 -> [tab-2, tab-3, tab-1].
	dragPointer(tester, t1Rect.X+t1Rect.W/2, t1Rect.Y+t1Rect.H/2, t3Rect.X+t3Rect.W*0.85, t3Rect.Y+t3Rect.H/2)
	want := []string{"tab-2", tab3.ID, "tab-1"}
	if got := tabIDs(app.Panes[0]); !equalStrings(got, want) {
		t.Fatalf("after dragging tab-1 to end: got %v, want %v", got, want)
	}
	if app.Panes[0].ActiveTab != 2 {
		t.Fatalf("expected moved tab-1 to be active at index 2, got %d", app.Panes[0].ActiveTab)
	}

	// Drag tab-1 back to the left half of tab-2 -> [tab-1, tab-2, tab-3].
	t1Rect, _ = tester.Find("Tab Add rate limiting to the public API")
	t2Rect, _ := tester.Find("Tab Fix concurrent JWT refresh race condition")
	dragPointer(tester, t1Rect.X+t1Rect.W/2, t1Rect.Y+t1Rect.H/2, t2Rect.X+t2Rect.W*0.15, t2Rect.Y+t2Rect.H/2)
	want = []string{"tab-1", "tab-2", tab3.ID}
	if got := tabIDs(app.Panes[0]); !equalStrings(got, want) {
		t.Fatalf("after dragging tab-1 back to start: got %v, want %v", got, want)
	}
	if app.Panes[0].ActiveTab != 0 {
		t.Fatalf("expected moved tab-1 active at index 0, got %d", app.Panes[0].ActiveTab)
	}

	// Escape cancels an in-progress drag without changing tab order.
	t1Rect, _ = tester.Find("Tab Add rate limiting to the public API")
	t3Rect, _ = tester.Find("Tab Third Tab")
	tester.Press(ui.Point{X: t1Rect.X + t1Rect.W/2, Y: t1Rect.Y + t1Rect.H/2}, 0)
	tester.MoveTo(ui.Point{X: t3Rect.X + t3Rect.W*0.85, Y: t3Rect.Y + t3Rect.H/2})
	tester.Key(0, ui.KeyEscape)
	tester.Release(ui.Point{X: t3Rect.X + t3Rect.W*0.85, Y: t3Rect.Y + t3Rect.H/2})
	if got := tabIDs(app.Panes[0]); !equalStrings(got, want) {
		t.Fatalf("after Escape cancel: got %v, want %v", got, want)
	}
}

func TestTabDragRespectsPinnedGroup(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	tab3 := app.openBlankTab(app.Panes[0])
	tab3.CustomTitle = "Third Tab"
	app.togglePinTab(app.Panes[0], 0) // tab-1 is now pinned: [P:tab-1, tab-2, tab-3]
	tester.Frame()

	t1Rect, _ := tester.Find("Tab Add rate limiting to the public API")
	t3Rect, _ := tester.Find("Tab Third Tab")

	// Drag unpinned tab-3 to left edge of pinned tab-1 -> clamps after pinned tab-1: [tab-1, tab-3, tab-2].
	dragPointer(tester, t3Rect.X+t3Rect.W/2, t3Rect.Y+t3Rect.H/2, t1Rect.X+4, t1Rect.Y+t1Rect.H/2)
	want := []string{"tab-1", tab3.ID, "tab-2"}
	if got := tabIDs(app.Panes[0]); !equalStrings(got, want) {
		t.Fatalf("unpinned drag over pinned tab: got %v, want %v", got, want)
	}

	// Pin tab-3 too -> [P:tab-1, P:tab-3, tab-2]. Drag pinned tab-1 past unpinned tab-2 -> stays inside pinned group: [P:tab-3, P:tab-1, tab-2].
	app.togglePinTab(app.Panes[0], 1)
	tester.Frame()
	t1Rect, _ = tester.Find("Tab Add rate limiting to the public API")
	t2Rect, _ := tester.Find("Tab Fix concurrent JWT refresh race condition")
	dragPointer(tester, t1Rect.X+t1Rect.W/2, t1Rect.Y+t1Rect.H/2, t2Rect.X+t2Rect.W*0.9, t2Rect.Y+t2Rect.H/2)
	want = []string{tab3.ID, "tab-1", "tab-2"}
	if got := tabIDs(app.Panes[0]); !equalStrings(got, want) {
		t.Fatalf("pinned drag past unpinned tab: got %v, want %v", got, want)
	}
}

func TestTabDragToSplitDirections(t *testing.T) {
	cases := []struct {
		name           string
		targetFracX    float32
		targetFracY    float32
		wantVertical   bool
		wantFirstTabs  []string
		wantSecondTabs []string
		wantFocused    int
	}{
		{"right", 0.90, 0.50, false, []string{"tab-1"}, []string{"tab-2"}, 1},
		{"left", 0.10, 0.50, false, []string{"tab-2"}, []string{"tab-1"}, 0},
		{"down", 0.50, 0.88, true, []string{"tab-1"}, []string{"tab-2"}, 1},
		{"up", 0.50, 0.16, true, []string{"tab-2"}, []string{"tab-1"}, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(false, "en")
			t2Rect, ok := tester.Find("Tab Fix concurrent JWT refresh race condition")
			if !ok {
				t.Fatal("tab-2 not found")
			}
			area := app.chatAreaBounds
			bodyTop := area.Y + 44
			bodyH := area.H - 44
			toX := area.X + area.W*tc.targetFracX
			toY := bodyTop + bodyH*tc.targetFracY

			dragPointer(tester, t2Rect.X+t2Rect.W/2, t2Rect.Y+t2Rect.H/2, toX, toY)
			if len(app.Panes) != 2 {
				t.Fatalf("expected 2 split panes after dragging to %s, got %d", tc.name, len(app.Panes))
			}
			if app.chatLayout.vertical != tc.wantVertical {
				t.Fatalf("SplitVertical = %v, want %v", app.chatLayout.vertical, tc.wantVertical)
			}
			if !equalStrings(tabIDs(app.Panes[0]), tc.wantFirstTabs) || !equalStrings(tabIDs(app.Panes[1]), tc.wantSecondTabs) {
				t.Fatalf("pane tabs = %v | %v, want %v | %v", tabIDs(app.Panes[0]), tabIDs(app.Panes[1]), tc.wantFirstTabs, tc.wantSecondTabs)
			}
			if app.FocusedPane != tc.wantFocused {
				t.Fatalf("FocusedPane = %d, want %d", app.FocusedPane, tc.wantFocused)
			}
		})
	}

	// Dragging a tab into the center of its own single pane is a safe no-op.
	t.Run("center-same-pane-noop", func(t *testing.T) {
		app, tester := newHeadlessApp(false, "en")
		t2Rect, _ := tester.Find("Tab Fix concurrent JWT refresh race condition")
		area := app.chatAreaBounds
		dragPointer(tester, t2Rect.X+t2Rect.W/2, t2Rect.Y+t2Rect.H/2, area.X+area.W*0.5, area.Y+area.H*0.5)
		if len(app.Panes) != 1 {
			t.Fatalf("expected 1 pane on center self-drop, got %d", len(app.Panes))
		}
	})
}

func TestTabDragBetweenSplitPanesAndVisualPreview(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light-en", false, "en"},
		{"dark-zh", true, "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			tab3 := app.openBlankTab(app.Panes[0])
			tab3.CustomTitle = "Third Tab"
			tester.Frame()

			// Drag tab-2 to right edge to create split, capturing mid-drag preview PNG if requested.
			t2Rect, _ := tester.Find("Tab Fix concurrent JWT refresh race condition")
			area := app.chatAreaBounds
			rightX := area.X + area.W*0.88
			rightY := area.Y + 44 + (area.H-44)*0.5

			tester.Press(ui.Point{X: t2Rect.X + t2Rect.W/2, Y: t2Rect.Y + t2Rect.H/2}, 0)
			tester.MoveTo(ui.Point{X: t2Rect.X + t2Rect.W/2 + 20, Y: t2Rect.Y + t2Rect.H/2 + 40})
			tester.MoveTo(ui.Point{X: rightX, Y: rightY})
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-tab-drag-split-preview-"+tc.name+".png"), tester.Image())
			}
			tester.Release(ui.Point{X: rightX, Y: rightY})

			if len(app.Panes) != 2 {
				t.Fatalf("expected 2 panes after split drag, got %d", len(app.Panes))
			}

			// Drag Third Tab from Pane 0 onto Pane 1's tab bar (left of tab-2).
			t3Rect, ok := tester.Find("Tab Third Tab")
			if !ok {
				t.Fatal("Third Tab not found")
			}
			t2Rect, ok = tester.Find("Tab Fix concurrent JWT refresh race condition")
			if !ok {
				t.Fatal("tab-2 not found in right pane")
			}
			tester.Press(ui.Point{X: t3Rect.X + t3Rect.W/2, Y: t3Rect.Y + t3Rect.H/2}, 0)
			tester.MoveTo(ui.Point{X: t2Rect.X + 8, Y: t2Rect.Y + t2Rect.H/2})
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-tab-drag-bar-preview-"+tc.name+".png"), tester.Image())
			}
			tester.Release(ui.Point{X: t2Rect.X + 8, Y: t2Rect.Y + t2Rect.H/2})

			if got := tabIDs(app.Panes[0]); !equalStrings(got, []string{"tab-1"}) {
				t.Fatalf("pane 0 tabs = %v, want [tab-1]", got)
			}
			if got := tabIDs(app.Panes[1]); !equalStrings(got, []string{tab3.ID, "tab-2"}) {
				t.Fatalf("pane 1 tabs = %v, want [%s tab-2]", got, tab3.ID)
			}

			// Drag the last remaining tab (tab-1) from Pane 0 onto Pane 1's center -> collapses Pane 0 back to 1 pane.
			t1Rect, _ := tester.Find("Tab Add rate limiting to the public API")
			rightCenterX := area.X + area.W*0.75
			rightCenterY := area.Y + 44 + (area.H-44)*0.5
			dragPointer(tester, t1Rect.X+t1Rect.W/2, t1Rect.Y+t1Rect.H/2, rightCenterX, rightCenterY)

			if len(app.Panes) != 1 {
				t.Fatalf("expected empty source pane to collapse to 1 pane, got %d", len(app.Panes))
			}
			want := []string{tab3.ID, "tab-2", "tab-1"}
			if got := tabIDs(app.Panes[0]); !equalStrings(got, want) {
				t.Fatalf("merged pane tabs = %v, want %v", got, want)
			}
		})
	}
}

func TestTabDragRearrangesTwoSingleTabPanesWithoutBlankTab(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	// Split tab-2 right -> Pane 0 [tab-1], Pane 1 [tab-2].
	app.moveTabToSplit(app.Panes[0], 1, SplitRight)
	tester.Frame()

	// Drag tab-1 from Pane 0 onto the bottom edge of Pane 1 -> vertical split Top [tab-2], Bottom [tab-1].
	t1Rect, _ := tester.Find("Tab Add rate limiting to the public API")
	area := app.chatAreaBounds
	toX := area.X + area.W*0.75
	toY := area.Y + area.H*0.90
	dragPointer(tester, t1Rect.X+t1Rect.W/2, t1Rect.Y+t1Rect.H/2, toX, toY)

	if len(app.Panes) != 2 || !app.chatLayout.vertical {
		t.Fatalf("expected 2 vertical split panes, got len=%d vertical=%v", len(app.Panes), app.chatLayout.vertical)
	}
	if !equalStrings(tabIDs(app.Panes[0]), []string{"tab-2"}) || !equalStrings(tabIDs(app.Panes[1]), []string{"tab-1"}) {
		t.Fatalf("expected Top [tab-2] / Bottom [tab-1], got %v / %v", tabIDs(app.Panes[0]), tabIDs(app.Panes[1]))
	}
}

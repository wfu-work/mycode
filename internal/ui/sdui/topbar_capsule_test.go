package sdui

import (
	"testing"
	"time"

	"mycode/internal/components"
	contractsdui "mycode/internal/contract/sdui"

	"github.com/egoist/mygo/ui"
)

func settleTesterAnimations(tt *ui.Tester) {
	for range 120 {
		if !tt.Animating() {
			return
		}
		tt.Advance(16 * time.Millisecond)
	}
}

func TestRenderTopBarSlotSmoothNumericAndRingAnimation(t *testing.T) {
	pal := components.NewPalette(true)
	speedRoot := ui.NewSignal(&contractsdui.UINode{
		ID:       "su-topbar-cap",
		Kind:     contractsdui.NodeButton,
		ActionID: "open_popover",
		Props: map[string]any{
			"variant": "capsule",
			"label":   "190.5 t/s · 9.0s",
			"segments": []any{
				map[string]any{"text": "190.5 t/s", "tone": "success"},
				map[string]any{"text": "9.0s", "muted": true},
			},
		},
	})
	ctxRoot := ui.NewSignal(&contractsdui.UINode{
		ID:       "cw-topbar-ctx",
		Kind:     contractsdui.NodeButton,
		ActionID: "open_context",
		Props: map[string]any{
			"variant":      "capsule",
			"label":        "13%",
			"ring_percent": 13.0,
		},
	})
	tasksRoot := ui.NewSignal(&contractsdui.UINode{
		ID:       "lt-topbar-cap",
		Kind:     contractsdui.NodeButton,
		ActionID: "open_tasks",
		Props: map[string]any{
			"variant":   "capsule",
			"label":     "3 运行 · 4 子",
			"dot_color": "#eab308",
			"dot_pulse": false,
		},
	})

	cleanups := 0
	tt := ui.NewTester(func() {
		ui.Row().Children(func() {
			RenderTopBarSlot(
				RenderOptions{Palette: pal, Locale: "zh-Hans", ScopeKey: "tb:tasks", PluginID: "mycode-live-tasks", ViewID: "slot:topbar.right.actions"},
				"tb:tasks",
				func() *contractsdui.UINode { return tasksRoot.Get() },
				func() bool { return false },
				nil,
				func() { cleanups++ },
			)
			RenderTopBarSlot(
				RenderOptions{Palette: pal, Locale: "zh-Hans", ScopeKey: "tb:speed", PluginID: "mycode-step-usage", ViewID: "slot:topbar.right.actions"},
				"tb:speed",
				func() *contractsdui.UINode { return speedRoot.Get() },
				func() bool { return true },
				nil,
				func() { cleanups++ },
			)
			RenderTopBarSlot(
				RenderOptions{Palette: pal, Locale: "zh-Hans", ScopeKey: "tb:ctx", PluginID: "mycode-context-window", ViewID: "slot:topbar.right.actions"},
				"tb:ctx",
				func() *contractsdui.UINode { return ctxRoot.Get() },
				func() bool { return true },
				nil,
				func() { cleanups++ },
			)
		})
	}, 640, 60)

	settleTesterAnimations(tt)
	if tt.Animating() {
		t.Fatal("expected idle top-bar capsules not to animate at rest")
	}
	if !tt.HasText("190.5 t/s") || !tt.HasText("9.0s") || !tt.HasText("13%") || !tt.HasText("3 运行 · 4 子") {
		t.Fatalf("missing initial topbar capsule texts: %v", tt.Texts())
	}

	// Update numeric values in-place across all 3 capsules.
	speedRoot.Set(&contractsdui.UINode{
		ID:       "su-topbar-cap",
		Kind:     contractsdui.NodeButton,
		ActionID: "open_popover",
		Props: map[string]any{
			"variant": "capsule",
			"label":   "184.2 t/s · 9.4s",
			"segments": []any{
				map[string]any{"text": "184.2 t/s", "tone": "success"},
				map[string]any{"text": "9.4s", "muted": true},
			},
		},
	})
	ctxRoot.Set(&contractsdui.UINode{
		ID:       "cw-topbar-ctx",
		Kind:     contractsdui.NodeButton,
		ActionID: "open_context",
		Props: map[string]any{
			"variant":      "capsule",
			"label":        "42%",
			"ring_percent": 42.0,
		},
	})
	tasksRoot.Set(&contractsdui.UINode{
		ID:       "lt-topbar-cap",
		Kind:     contractsdui.NodeButton,
		ActionID: "open_tasks",
		Props: map[string]any{
			"variant":   "capsule",
			"label":     "2 运行 · 5 子",
			"dot_color": "#eab308",
			"dot_pulse": false,
		},
	})

	tt.Frame()
	if cleanups != 0 {
		t.Fatalf("numeric updates must NOT tear down or remount topbar capsules, got %d cleanups", cleanups)
	}
	if !tt.Animating() {
		t.Fatal("expected smooth numeric ContentTransition / ring animation to be active immediately after update")
	}

	settleTesterAnimations(tt)
	if tt.Animating() {
		t.Fatal("expected numeric and ring transitions to settle to zero idle frames")
	}
	if !tt.HasText("184.2 t/s") || !tt.HasText("9.4s") || !tt.HasText("42%") || !tt.HasText("2 运行 · 5 子") {
		t.Fatalf("missing updated topbar capsule texts after settle: %v", tt.Texts())
	}

	// Hiding a capsule must still run cleanup cleanly.
	ctxRoot.Set(&contractsdui.UINode{
		ID:       "cw-topbar-ctx",
		Kind:     contractsdui.NodeButton,
		ActionID: "open_context",
		Props: map[string]any{
			"variant": "capsule",
			"hidden":  true,
		},
	})
	tt.Frame()
	if cleanups != 1 {
		t.Fatalf("expected 1 cleanup when hiding a capsule, got %d", cleanups)
	}
}

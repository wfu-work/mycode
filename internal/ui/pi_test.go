package mycodeui

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
)

func TestPiModelPicker(t *testing.T) {
	for _, dark := range []bool{false, true} {
		app, tester := newHeadlessApp(dark, "en")
		registerOfficialTestAgentPlugins(t, app, ProviderPi)
		app.Sync()
		tester.Frame()
		if err := tester.Click("New Chat"); err != nil {
			t.Fatal(err)
		}
		if err := tester.Click("Claude ▾"); err != nil {
			t.Fatal(err)
		}
		tester.Advance(300 * time.Millisecond)
		if err := tester.Click("Pi ›"); err != nil {
			t.Fatal(err)
		}
		tester.Advance(300 * time.Millisecond)
		if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
			name := "mycode-pi-picker-light.png"
			if dark {
				name = "mycode-pi-picker-dark.png"
			}
			savePNG(t, filepath.Join(dir, name), tester.Image())
		}
		if err := tester.Click("Default (CLI)"); err != nil {
			t.Fatal(err)
		}
		pane := app.focusedPane()
		tab := pane.Tabs[pane.ActiveTab]
		if tab.NewProvider != ProviderPi || tab.NewMode != agent.ModePiDefault {
			t.Fatalf("agent = %q, permission mode = %q", tab.NewProvider, tab.NewMode)
		}
	}
}

func TestPiStreamPresentation(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	th.Provider = ProviderPi
	th.ModelLabel = "Pi"
	th.Status = StatusRunning
	path := filepath.Join(t.TempDir(), "mock-tool.png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	bitmap := image.NewRGBA(image.Rect(0, 0, 120, 64))
	for y := range bitmap.Bounds().Dy() {
		for x := range bitmap.Bounds().Dx() {
			bitmap.SetRGBA(x, y, color.RGBA{R: uint8(50 + x), G: 110, B: 160, A: 255})
		}
	}
	err = png.Encode(f, bitmap)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("write tool image: %v, %v", err, closeErr)
	}
	msg := &Message{ID: "mock-pi-stream", ThinkingLive: true}
	th.Messages = []*Message{msg}
	for _, event := range []agent.Event{
		{Kind: agent.EventText, BlockID: "a", Text: "First"},
		{Kind: agent.EventThinking, BlockID: "b", Text: "draft thought"},
		{Kind: agent.EventText, BlockID: "c", Text: "Second"},
		{Kind: agent.EventText, BlockID: "a", Text: "Corrected", ReplaceBlock: true},
		{Kind: agent.EventThinking, BlockID: "b", Text: "final thought", ReplaceBlock: true},
		{Kind: agent.EventStatus, StatusKey: "pi.status.name", StatusArgs: map[string]any{"name": "Mock session"}},
		{Kind: agent.EventToolEnd, ToolID: "mock-tool", ToolLabel: "Synthetic tool", ToolDetail: "Mock details", ToolMeta: "750ms", ToolImages: []string{path}},
	} {
		app.applyAgentEvent(th, msg, event, nil, false)
	}
	if msg.Text != "Corrected\n\nSecond" || len(msg.Reasoning.Steps) != 1 || msg.Reasoning.Steps[0] != "final thought" {
		t.Fatalf("text = %q, reasoning = %+v", msg.Text, msg.Reasoning)
	}
	status, tool := msg.Tools.Items[1], msg.Tools.Items[2]
	if status.Label != "Pi session named Mock session" || tool.Meta != "750ms" || len(tool.Images) != 1 {
		t.Fatalf("status = %+v, tool = %+v", status, tool)
	}
	tool.Open = true
	app.markChat()
	tester.Advance(300 * time.Millisecond)
	first, hasFirst := tester.Find("Corrected")
	thought, hasThought := tester.Find("Reasoning")
	second, hasSecond := tester.Find("Second")
	if !hasFirst || !hasThought || !hasSecond || first.Y >= thought.Y || thought.Y >= second.Y {
		t.Fatal("the corrected Pi text blocks should remain on either side of the reasoning")
	}
	if !tester.HasText("Mock details") {
		t.Fatal("the latest tool group did not show the expanded tool details")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-pi-stream-light.png"), tester.Image())
		app.ThemeMode = 2
		app.markChat()
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-pi-stream-dark.png"), tester.Image())
	}
	if err := tester.Click("Open tool output image"); err != nil || app.LightboxImagePath != path {
		t.Fatalf("tool image did not open in lightbox: %v, %q", err, app.LightboxImagePath)
	}
}

func TestPiRecoveredActivityOrder(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	th.Provider = ProviderPi
	msg := &Message{ID: "mock-pi-recovery", ThinkingLive: true}
	th.Messages = []*Message{msg}
	for _, event := range []agent.Event{
		{Kind: agent.EventToolEnd, BlockID: "block-1", ToolID: "mock-check", ToolAction: agent.ToolActionCommand, ToolTarget: "sample-check"},
		{Kind: agent.EventText, BlockID: "block-2", Text: "First sample."},
		{Kind: agent.EventText, BlockID: "block-4", Text: "Second sample."},
		{Kind: agent.EventToolEnd, ToolID: "mock-read", ToolAction: agent.ToolActionRead, ToolTarget: "sample.txt"},
		{Kind: agent.EventText, BlockID: "block-0", Text: "Recovered opening.", ReplaceBlock: true},
		{Kind: agent.EventThinking, BlockID: "block-3", Text: "Recovered reasoning.", ReplaceBlock: true},
		{Kind: agent.EventDone},
	} {
		app.applyAgentEvent(th, msg, event, nil, false)
	}
	tester.Advance(time.Second)
	var previousY float32 = -1
	for _, label := range []string{"Recovered opening.", "Ran 1 command", "First sample.", "Reasoning", "Second sample.", "Read 1 file"} {
		rect, found := tester.Find(label)
		if !found || rect.Y <= previousY {
			t.Fatalf("%q missing or out of order (found=%v, y=%v, previous y=%v)", label, found, rect.Y, previousY)
		}
		previousY = rect.Y
	}
}

func TestPiRecoveredActivitySamePosition(t *testing.T) {
	app := &App{}
	app.DisableLiveTerminal()
	msg := &Message{ID: "mock-pi-recovery-tie", ThinkingLive: true}
	th := &Thread{Provider: ProviderPi, IsDemo: true, Messages: []*Message{msg}}
	for _, event := range []agent.Event{
		{Kind: agent.EventText, BlockID: "block-0", Text: "Before."},
		{Kind: agent.EventToolStart, BlockID: "block-2", ToolID: "mock-read", ToolAction: agent.ToolActionRead, ToolTarget: "sample.txt"},
		{Kind: agent.EventStatus, Text: "Sample status."},
		{Kind: agent.EventThinking, BlockID: "block-1", Text: "Recovered reasoning.", ReplaceBlock: true},
		{Kind: agent.EventText, BlockID: "block-3", Text: "After."},
		{Kind: agent.EventToolEnd, ToolID: "mock-read"},
		{Kind: agent.EventDone},
	} {
		app.applyAgentEvent(th, msg, event, nil, false)
	}
	want := []string{"reasoning", "file", "status"}
	assertOrder := func(msg *Message) {
		t.Helper()
		groups := msg.activityGroups(replyProse{before: msg.Text}, false)
		if len(groups) != 1 {
			t.Fatalf("expected one activity group, got %+v", groups)
		}
		var order []string
		for _, item := range groups[0].items {
			order = append(order, item.Kind)
		}
		if !slices.Equal(order, want) {
			t.Fatalf("activity order = %v, want %v", order, want)
		}
	}
	assertOrder(msg)

	restored := NewApp()
	restored.DisableLiveTerminal()
	restored.ApplyPreferences("", config.Preferences{
		Onboarded: true,
		Threads: []config.SavedThread{{
			ID: "mock-pi-thread", Workspace: string(WorkspaceQuick), Provider: string(ProviderPi),
			Messages: buildSavedMessages(th),
		}},
	})
	if len(restored.Threads) != 1 || len(restored.Threads[0].Messages) != 1 {
		t.Fatal("expected one restored Pi message")
	}
	assertOrder(restored.Threads[0].Messages[0])
}

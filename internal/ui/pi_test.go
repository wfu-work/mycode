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
	for _, label := range []string{"Recovered opening.", "Ran 1 command", "First sample.", "Reasoning", "Second sample.", "Read sample.txt"} {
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

func TestRetroactiveThinkingAndHistoricalTrailingReasoningCollapseUnderWorkLog(t *testing.T) {
	// 1. Live ACP/Antigravity retroactive fallback thinking emitted AFTER streamed reply prose.
	t.Run("acp-retroactive-fallback-thinking", func(t *testing.T) {
		app, tester := newDetailedHeadlessApp(false, "zh-Hans")
		defer app.Close()
		th := app.activeThread()
		th.Provider = ProviderAntigravity
		th.Status = StatusRunning
		msg := &Message{ID: "agy-retro-1", ThinkingLive: true, WorkDuration: "6s"}
		th.Messages = []*Message{msg}

		// Reply text streams first (no BlockID), then finalizePromptResult emits fallback thinking with ordered BlockID.
		app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventText, Text: "我可以帮你处理软件开发与日常工程中的各类任务。"}, nil, false)
		app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventThinking, BlockID: "acp-fallback-think-000", Text: "先分析用户意图并列举核心工程能力。"}, nil, false)
		app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventTurnCompleted}, nil, false)
		app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventDone}, nil, false)
		msg.WorkDuration = "6s"
		app.markChat()
		tester.Advance(time.Second)

		if groups := msg.activityGroups(replyProse{before: msg.Text}, false); len(groups) != 0 {
			t.Fatalf("expected retroactive thinking anchored at 0 (no interleaved groups), got %+v", groups)
		}
		// Collapsed by default: "已完成6秒" and reply are visible, but standalone "推理" pill must NOT dangle below reply!
		if !tester.HasText("已完成6秒") || !tester.HasText("我可以帮你处理软件开发与日常工程中的各类任务。") {
			t.Fatalf("expected work header and reply visible, got %v", tester.Texts())
		}
		if tester.HasText("推理") {
			t.Fatalf("expected reasoning hidden inside collapsed worklog, not dangling below reply; texts=%v", tester.Texts())
		}
		// Click "已完成6秒" -> expands reasoning strictly ABOVE the reply prose!
		if err := tester.Click("已完成6秒"); err != nil {
			t.Fatalf("click 已完成6秒: %v", err)
		}
		tester.Advance(300 * time.Millisecond)
		reasonRect, hasReason := tester.Find("先分析用户意图并列举核心工程能力。")
		replyRect, hasReply := tester.Find("我可以帮你处理软件开发与日常工程中的各类任务。")
		if !hasReason || !hasReply || reasonRect.Y >= replyRect.Y {
			t.Fatalf("expected expanded reasoning strictly above reply (reason=%v found=%v, reply=%v found=%v)", reasonRect, hasReason, replyRect, hasReply)
		}
	})

	// 2. Historical persisted turn whose trailing reasoning was previously saved with textOffset == len(m.Text).
	t.Run("historical-stranded-trailing-reasoning", func(t *testing.T) {
		app, tester := newDetailedHeadlessApp(false, "zh-Hans")
		defer app.Close()
		th := app.activeThread()
		th.Provider = ProviderAntigravity
		th.Status = StatusReady
		replyText := "我是 Antigravity，由 Google DeepMind 团队设计的智能编程助手。"
		msg := &Message{
			ID:               "agy-hist-1",
			Text:             replyText,
			WorkDuration:     "29s",
			timelineRecorded: true,
			Reasoning:        &ReasoningBlock{ID: "rs-hist", Duration: "29s", Steps: []string{"历史保存的内部思考过程。"}},
			Tools: &ToolCallGroup{
				ID: "tg-hist",
				Items: []*ToolCallItem{
					{ID: "rs-hist-item", Kind: "reasoning", Label: "Reasoning", Detail: "历史保存的内部思考过程。", textOffset: len(replyText)},
				},
			},
		}
		th.Messages = []*Message{msg}
		app.markChat()
		tester.Advance(time.Second)

		if groups := msg.activityGroups(replyProse{before: msg.Text}, false); len(groups) != 0 {
			t.Fatalf("expected stranded historical trailing reasoning normalized into worklog, got %+v", groups)
		}
		if tester.HasText("推理") {
			t.Fatalf("expected historical stranded reasoning collapsed under 已完成29秒, not shown below reply; texts=%v", tester.Texts())
		}
		if err := tester.Click("已完成29秒"); err != nil {
			t.Fatalf("click 已完成29秒: %v", err)
		}
		tester.Advance(300 * time.Millisecond)
		reasonRect, hasReason := tester.Find("历史保存的内部思考过程。")
		replyRect, hasReply := tester.Find(replyText)
		if !hasReason || !hasReply || reasonRect.Y >= replyRect.Y {
			t.Fatalf("expected expanded historical reasoning strictly above reply (reason=%v found=%v, reply=%v found=%v)", reasonRect, hasReason, replyRect, hasReply)
		}
	})

	// 3. Antigravity stream-json multi-step: step 1 & step 3 thinking both anchor before their own step's text.
	t.Run("antigravity-multistep-blockid-ordering", func(t *testing.T) {
		app := &App{}
		app.DisableLiveTerminal()
		msg := &Message{ID: "agy-multi-1", ThinkingLive: true}
		th := &Thread{Provider: ProviderAntigravity, IsDemo: true, Messages: []*Message{msg}}
		for _, ev := range []agent.Event{
			{Kind: agent.EventText, BlockID: "agy-000001-1-text", Text: "First step reply."},
			{Kind: agent.EventThinking, BlockID: "agy-000001-0-think", Text: "Step 1 thought."},
			{Kind: agent.EventToolStart, BlockID: "agy-000002-0-tool", ToolID: "agy-step-2", ToolAction: agent.ToolActionRead, ToolTarget: "main.go"},
			{Kind: agent.EventToolEnd, ToolID: "agy-step-2"},
			{Kind: agent.EventText, BlockID: "agy-000003-1-text", Text: "Final step reply."},
			{Kind: agent.EventThinking, BlockID: "agy-000003-0-think", Text: "Step 3 thought."},
			{Kind: agent.EventDone},
		} {
			app.applyAgentEvent(th, msg, ev, nil, false)
		}
		groups := msg.activityGroups(replyProse{before: msg.Text}, false)
		if len(groups) != 2 {
			t.Fatalf("expected 2 groups (step 1 thought at 0; step 2 tool + step 3 thought before final reply), got %+v", groups)
		}
		if groups[0].prose != "" || len(groups[0].items) != 1 || groups[0].items[0].Kind != "reasoning" {
			t.Fatalf("expected step 1 thought before first prose, got %+v", groups[0])
		}
		if groups[1].prose != "First step reply." || len(groups[1].items) != 2 {
			t.Fatalf("expected tool + step 3 thought between first and final reply, got %+v", groups[1])
		}
		if groups[1].end >= len(msg.Text) {
			t.Fatalf("expected final step reply rendered AFTER step 3 thought, end=%d len=%d", groups[1].end, len(msg.Text))
		}
	})
}

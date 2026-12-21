package mycodeui

import (
	"encoding/json"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/ui/chat"

	"github.com/egoist/mygo/ui"
)

func TestWorkStatusChevronHoverOnly(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tester := newHeadlessApp(tc.dark, "zh-Hans")
			defer a.Close()

			th := a.activeThread()
			th.Status = StatusReady
			reply := &Message{
				ID:           "a-work-hover",
				WorkDuration: "36s",
				Text:         "我当前使用的模型是 Gemini 4 Neon。",
				Reasoning: &ReasoningBlock{
					ID:       "rs-hover",
					Duration: "36s",
					Steps:    []string{"检查当前会话模型与推理配置。"},
				},
			}
			th.Messages = []*Message{
				{ID: "u-work-hover", IsUser: true, Text: "你现在是什么模型 什么推理等级"},
				reply,
			}
			a.Sync()
			tester.Frame()

			label := a.workCompletedLabel(reply)
			hdrRect, ok := tester.Find(label)
			if !ok {
				t.Fatalf("work status header %q not found", label)
			}

			// Find the rightmost ink pixel within hdrRect on a given image (comparing
			// against the uniform background pixel sampled near the far right of hdrRect).
			rightmostInkX := func(img image.Image) int {
				b := img.Bounds()
				xStart := max(b.Min.X, int(hdrRect.X)+2)
				xEnd := min(b.Max.X, int(hdrRect.X+hdrRect.W)-4)
				yStart := max(b.Min.Y, int(hdrRect.Y)+2)
				yEnd := min(b.Max.Y, int(hdrRect.Y+hdrRect.H)-2)
				bgR, bgG, bgB, bgA := img.At(xEnd-2, (yStart+yEnd)/2).RGBA()
				maxX := -1
				for y := yStart; y < yEnd; y++ {
					for x := xStart; x < xEnd; x++ {
						r, g, bl, al := img.At(x, y).RGBA()
						if r != bgR || g != bgG || bl != bgB || al != bgA {
							if x > maxX {
								maxX = x
							}
						}
					}
				}
				return maxX
			}

			idleImg := tester.Image()
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "worklog-chevron-idle-"+tc.name+".png"), idleImg)
			}
			idleInkMaxX := rightmostInkX(idleImg)
			if idleInkMaxX <= int(hdrRect.X) {
				t.Fatalf("expected visible header label text in idle state, hdr=%+v maxX=%d", hdrRect, idleInkMaxX)
			}

			// Hovering assistant body prose below must NOT reveal the work-status chevron
			// because the button owns its own Group().
			if err := tester.Hover(reply.Text); err != nil {
				t.Fatal(err)
			}
			tester.Advance(250 * time.Millisecond)
			proseHoverMaxX := rightmostInkX(tester.Image())
			if proseHoverMaxX != idleInkMaxX {
				t.Fatalf("expected work-status chevron hidden while hovering reply prose: idleMaxX=%d proseHoverMaxX=%d", idleInkMaxX, proseHoverMaxX)
			}

			// Hovering the "工作了 36s" header button reveals the chevron strictly to the right of the label text.
			if err := tester.Hover(label); err != nil {
				t.Fatal(err)
			}
			tester.Advance(250 * time.Millisecond)
			hoverImg := tester.Image()
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "worklog-chevron-hover-"+tc.name+".png"), hoverImg)
			}
			hoverInkMaxX := rightmostInkX(hoverImg)
			if hoverInkMaxX < idleInkMaxX+8 {
				t.Fatalf("expected work-status chevron ink to appear right of %q on hover: idleMaxX=%d hoverMaxX=%d", label, idleInkMaxX, hoverInkMaxX)
			}

			// Clicking the header still toggles expansion cleanly.
			if err := tester.Click(label); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if !reply.WorkOpen {
				t.Fatalf("expected clicking work-status header to expand work log")
			}
		})
	}
}

func TestAssistantFooterCompletionTimeAndTokenBreakdown(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 14, 17, 32, 0, 0, loc)
	doneTS := time.Date(2026, 12, 14, 17, 24, 44, 0, loc)

	aZh, _ := newHeadlessApp(false, "zh-Hans")
	defer aZh.Close()
	aEn, _ := newHeadlessApp(false, "en")
	defer aEn.Close()

	// 1. OpenAI/Codex/Gemini style where InputTokens includes CachedTokens.
	uInclusive := &MessageUsage{
		InputTokens:    18000,
		OutputTokens:   120,
		CachedTokens:   15200,
		ThinkingTokens: 552,
		TotalTokens:    18672,
		ContextUsed:    18672,
		ContextWindow:  1_000_000,
	}
	if got := aZh.formatUsageSummary(uInclusive); got != "总计 18.7k · 输入 18.0k · 输出 120 · 推理 552 · 缓存 15.2k (利用率 84%)" {
		t.Fatalf("unexpected zh inclusive breakdown: %q", got)
	}
	if got := aEn.formatUsageSummary(uInclusive); got != "Total 18.7k · In 18.0k · Out 120 · Reasoning 552 · Cache 15.2k (84% hit)" {
		t.Fatalf("unexpected en inclusive breakdown: %q", got)
	}
	if tip := aZh.formatUsageTooltip(uInclusive); !strings.Contains(tip, "未缓存输入 2.8k") || !strings.Contains(tip, "上下文 18.7k/1.0M (1%)") {
		t.Fatalf("unexpected zh tooltip: %q", tip)
	}

	// 2. Claude style where InputTokens is uncached input and CachedTokens is separate.
	uClaude := &MessageUsage{
		InputTokens:   2300,
		CachedTokens:  26200,
		OutputTokens:  420,
		TotalTokens:   29420,
		ContextUsed:   29000,
		ContextWindow: 200_000,
		CostUSD:       0.06,
	}
	if got := aZh.formatUsageSummary(uClaude); got != "总计 29.4k · 输入 28.5k · 输出 420 · 缓存 26.2k (利用率 92%) · $0.06" {
		t.Fatalf("unexpected zh claude breakdown: %q", got)
	}

	// 2b. Output speed ("速度 72t/s") shown from direct TokensPerSec, UsageSteps, or WorkDuration fallback.
	uWithSpeed := *uInclusive
	uWithSpeed.TokensPerSec = 72.4
	if got := aZh.formatUsageSummary(&uWithSpeed); got != "总计 18.7k · 输入 18.0k · 输出 120 · 推理 552 · 缓存 15.2k (利用率 84%) · 速度 72t/s" {
		t.Fatalf("unexpected zh speed summary: %q", got)
	}
	if got := aEn.formatUsageSummary(&uWithSpeed); got != "Total 18.7k · In 18.0k · Out 120 · Reasoning 552 · Cache 15.2k (84% hit) · Speed 72t/s" {
		t.Fatalf("unexpected en speed summary: %q", got)
	}
	if tip := aZh.formatUsageTooltip(&uWithSpeed); !strings.Contains(tip, "速度 72.4t/s") {
		t.Fatalf("expected 1-decimal speed in tooltip, got %q", tip)
	}
	mWorkDurFallback := &Message{
		ID:           "a-dur-speed",
		WorkDuration: "10s",
		Usage:        &MessageUsage{InputTokens: 1000, OutputTokens: 600, ThinkingTokens: 120, TotalTokens: 1720},
	}
	if got := aZh.formatUsageSummary(effectiveMessageUsage(mWorkDurFallback)); !strings.Contains(got, "速度 72t/s") {
		t.Fatalf("expected WorkDuration fallback speed 72t/s, got %q", got)
	}

	// 3. Context-only EventUsage must not wipe previously recorded Input/Output/Cached breakdown.
	th := aZh.activeThread()
	mLive := &Message{ID: "a-preserve", ThinkingLive: true}
	aZh.applyAgentEvent(th, mLive, agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{
		InputTokens: 18000, OutputTokens: 120, CachedTokens: 15200, ThinkingTokens: 552, TotalTokens: 18672,
	}}, nil, false)
	aZh.applyAgentEvent(th, mLive, agent.Event{Kind: agent.EventUsage, Usage: &agent.UsageStats{
		TotalTokens: 18672, ContextUsed: 18672, ContextWindow: 1_000_000,
	}}, nil, false)
	if mLive.Usage == nil || mLive.Usage.InputTokens != 18000 || mLive.Usage.CachedTokens != 15200 || mLive.Usage.ContextWindow != 1_000_000 {
		t.Fatalf("expected breakdown preserved across context-only usage update, got %+v", mLive.Usage)
	}

	// 4. FinishedAt persistence roundtrip & legacy fallback from UsageSteps / paired SentAt + WorkDuration.
	mTimed := &Message{ID: "a-timed", Text: "Done", finishedAt: doneTS}
	saved := buildSavedMessages(&Thread{Messages: []*Message{mTimed}})
	if len(saved) != 1 || !saved[0].FinishedAt.Equal(doneTS.UTC()) {
		t.Fatalf("expected FinishedAt persisted, got %+v", saved)
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []config.SavedMessage
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded[0].FinishedAt.Equal(doneTS.UTC()) {
		t.Fatalf("FinishedAt JSON roundtrip mismatch: %+v", decoded)
	}

	stepStart := time.Date(2026, 12, 14, 17, 20, 0, 0, loc)
	mLegacyStep := &Message{ID: "a-step", Text: "Old", UsageSteps: []UsageStep{{StartedAtUnix: stepStart.Unix(), DurationMs: 36000}}}
	if got := assistantMessageFinishedAt(nil, mLegacyStep); !got.Equal(stepStart.Add(36 * time.Second)) {
		t.Fatalf("expected legacy step fallback %v, got %v", stepStart.Add(36*time.Second), got)
	}

	// 5. Render in Light and Dark modes and verify footer text visibility.
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tester := newHeadlessApp(tc.dark, "zh-Hans")
			defer a.Close()
			a.nowFunc = func() time.Time { return now }
			th := a.activeThread()
			th.Status = StatusReady
			th.Messages = []*Message{
				{ID: "u-f1", IsUser: true, Text: "你现在是什么模型 什么推理等级", SentAt: doneTS.Add(-36 * time.Second)},
				{
					ID:           "a-f1",
					WorkDuration: "36s",
					Text:         "我当前使用的模型是 Gemini 4 Neon，推理等级为 High（高）。",
					finishedAt:   doneTS,
					Usage:        uInclusive,
				},
			}
			a.Sync()
			tester.Frame()
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "assistant-footer-meta-"+tc.name+".png"), tester.Image())
			}
			wantSummary := "总计 18.7k · 输入 18.0k · 输出 120 · 推理 552 · 缓存 15.2k (利用率 84%) · 速度 19t/s"
			if _, ok := tester.Find("17:24"); !ok {
				t.Fatalf("expected completion time 17:24 in assistant footer, texts=%v", tester.Texts())
			}
			if _, ok := tester.Find(wantSummary); !ok {
				t.Fatalf("expected readable usage summary %q in assistant footer, texts=%v", wantSummary, tester.Texts())
			}
		})
	}
}

func TestWorkStatusLiveThinkingTickerAndCompletedDuration(t *testing.T) {
	t.Run("duration-formatting", func(t *testing.T) {
		zhCases := []struct {
			raw  string
			want string
		}{
			{"1s", "1秒"},
			{"41s", "41秒"},
			{"2m 0s", "2分钟"},
			{"13m 52s", "13分钟52秒"},
			{"1h 13m 52s", "1小时13分钟52秒"},
			{"1h 0m 5s", "1小时5秒"},
			{"1h 0m 0s", "1小时"},
		}
		for _, tc := range zhCases {
			if got := chat.FormatCompletedWorkDuration("zh-Hans", tc.raw); got != tc.want {
				t.Errorf("chat.FormatCompletedWorkDuration(zh-Hans, %q) = %q, want %q", tc.raw, got, tc.want)
			}
		}
		if got := chat.FormatCompletedWorkDuration("zh-Hant", "13m 52s"); got != "13分鐘52秒" {
			t.Errorf("zh-Hant 13m 52s = %q, want 13分鐘52秒", got)
		}
		if got := chat.FormatCompletedWorkDuration("en", "13m 52s"); got != "13m 52s" {
			t.Errorf("en 13m 52s = %q, want 13m 52s", got)
		}
		if got := chat.FormatCompletedWorkDuration("en", "1h 0m 5s"); got != "1h 5s" {
			t.Errorf("en 1h 0m 5s = %q, want 1h 5s", got)
		}
	})

	for _, tc := range []struct {
		locale     string
		live1s     string
		live2s     string
		live65s    string
		live127s   string
		done13m52s string
		done41s    string
	}{
		{
			locale:     "zh-Hans",
			live1s:     "正在思考1秒",
			live2s:     "正在思考2秒",
			live65s:    "正在思考1分钟5秒",
			live127s:   "正在思考2分钟7秒",
			done13m52s: "已完成13分钟52秒",
			done41s:    "已完成41秒",
		},
		{
			locale:     "en",
			live1s:     "Thinking 1s",
			live2s:     "Thinking 2s",
			live65s:    "Thinking 1m 5s",
			live127s:   "Thinking 2m 7s",
			done13m52s: "Completed in 13m 52s",
			done41s:    "Completed in 41s",
		},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			a, tester := newHeadlessApp(true, tc.locale)
			defer a.Close()

			start := time.Date(2026, 12, 15, 22, 30, 0, 0, time.UTC)
			now := start
			a.nowFunc = func() time.Time { return now }

			th := a.activeThread()
			th.Status = StatusRunning
			th.StartedAt = start
			reply := &Message{
				ID:           "a-live-think",
				ThinkingLive: true,
				startedAt:    start,
			}
			th.Messages = []*Message{
				{ID: "u-live-think", IsUser: true, Text: "拉取最新代码", SentAt: start},
				reply,
			}
			a.Sync()
			tester.Frame()

			hdrRect, ok := tester.Find(tc.live1s)
			if !ok {
				t.Fatalf("expected initial live label %q, texts=%v", tc.live1s, tester.Texts())
			}

			// Verify shimmer sweeps pixels across frames while live.
			imgA := tester.Image()
			tester.Advance(450 * time.Millisecond)
			imgB := tester.Image()
			diffPixels := 0
			b := imgA.Bounds()
			x0, x1 := max(b.Min.X, int(hdrRect.X)), min(b.Max.X, int(hdrRect.X+hdrRect.W))
			y0, y1 := max(b.Min.Y, int(hdrRect.Y)), min(b.Max.Y, int(hdrRect.Y+hdrRect.H))
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					r1, g1, b1, a1 := imgA.At(x, y).RGBA()
					r2, g2, b2, a2 := imgB.At(x, y).RGBA()
					if r1 != r2 || g1 != g2 || b1 != b2 || a1 != a2 {
						diffPixels++
					}
				}
			}
			if diffPixels < 10 {
				t.Fatalf("expected live thinking label shimmer to animate pixels, got %d diff pixels", diffPixels)
			}

			// Advance clock to 2s and trigger the 1s UI timer.
			now = start.Add(2 * time.Second)
			tester.Advance(time.Second)
			if _, ok := tester.Find(tc.live2s); !ok {
				t.Fatalf("expected live label %q after 2s, texts=%v", tc.live2s, tester.Texts())
			}

			// Advance clock to 65s and trigger the next 1s UI timer.
			now = start.Add(65 * time.Second)
			tester.Advance(time.Second)
			if _, ok := tester.Find(tc.live65s); !ok {
				t.Fatalf("expected live label %q after 65s, texts=%v", tc.live65s, tester.Texts())
			}

			// Advance clock to 2m 7s (127s) and verify localized live label without ellipsis.
			now = start.Add(127 * time.Second)
			tester.Advance(time.Second)
			if _, ok := tester.Find(tc.live127s); !ok {
				t.Fatalf("expected live label %q after 127s, texts=%v", tc.live127s, tester.Texts())
			}

			// Finish turn after 13m 52s total duration.
			reply.WorkDuration = "13m 52s"
			reply.finishedAt = start.Add(13*time.Minute + 52*time.Second)
			reply.finishStream()
			th.Status = StatusReady
			a.markChat()
			tester.Frame()
			if _, ok := tester.Find(tc.done13m52s); !ok {
				t.Fatalf("expected completed label %q, texts=%v", tc.done13m52s, tester.Texts())
			}

			// Also verify < 60s completed label.
			reply.WorkDuration = "41s"
			a.markChat()
			tester.Frame()
			if _, ok := tester.Find(tc.done41s); !ok {
				t.Fatalf("expected completed label %q, texts=%v", tc.done41s, tester.Texts())
			}
		})
	}
}

func TestWorkLogUsesUnifiedRoundedSquareIconFamily(t *testing.T) {
	allWorkIcons := map[string]*ui.SVG{
		"workTools":    icons.workTools,
		"workThinking": icons.workThinking,
		"workRead":     icons.workRead,
		"workMcp":      icons.workMcp,
		"workTerminal": icons.workTerminal,
		"workSearch":   icons.workSearch,
		"workEdit":     icons.workEdit,
		"workFind":     icons.workFind,
		"workWeb":      icons.workWeb,
		"workDelete":   icons.workDelete,
		"workPlan":     icons.workPlan,
		"workSubagent": icons.workSubagent,
		"workStatus":   icons.workStatus,
	}
	for name, ic := range allWorkIcons {
		if ic == nil {
			t.Fatalf("expected non-nil work icon %s", name)
		}
	}
	if toolIconFor("mcp", agent.ToolActionMCP) != icons.workMcp {
		t.Fatalf("expected mcp tool to map to icons.workMcp")
	}
	if toolIconFor("file", agent.ToolActionRead) != icons.workRead {
		t.Fatalf("expected read tool to map to icons.workRead")
	}
	if toolIconFor("command", agent.ToolActionCommand) != icons.workTerminal {
		t.Fatalf("expected command tool to map to icons.workTerminal")
	}
	if toolIconFor("status", "") != icons.workStatus {
		t.Fatalf("expected status tool to map to icons.workStatus")
	}
	if toolIconFor("unknown", "") != icons.workTools {
		t.Fatalf("expected fallback tool to map to icons.workTools")
	}
}

func TestThinkingTailToolOnlyAndEarlyFinish(t *testing.T) {
	a, v := newHeadlessApp(false, "zh-Hans")
	defer a.Close()
	v.SetReduceMotion(true)
	th := a.activeThread()
	th.Status = StatusRunning
	cmd := &ToolCallItem{ID: "cmd", Label: "go test", Kind: "command", Running: true}
	m := &Message{ID: "tool-only", ThinkingLive: true, Tools: &ToolCallGroup{ID: "tools", Items: []*ToolCallItem{cmd}}}
	th.Messages = []*Message{{ID: "prompt", IsUser: true, Text: "Check the project"}, m}
	label := a.t("chat.thinkingTail")
	a.Sync()
	v.Frame()
	v.Advance(time.Second)
	if v.HasExactText(label) {
		t.Fatal("unexpected thinking tail during command")
	}
	cmd.Running = false
	a.syncAgentEvent(th, m, agent.EventToolEnd)
	v.Frame()
	v.Advance(time.Second)
	r, ok := v.Find(label)
	if !ok {
		t.Fatal("missing thinking tail below completed command without prose")
	}
	before := v.Image()
	v.Advance(500 * time.Millisecond)
	if countRectPixelDiffs(before, v.Image(), int(r.X), int(r.Y), int(r.X+r.W), int(r.Y+r.H)) != 0 {
		t.Fatal("thinking tail moved with reduced motion")
	}
	m.Text = "Done."
	m.syncSignals()
	v.Frame()
	v.Advance(thinkingPause / 2)
	m.ThinkingLive = false
	m.syncSignals()
	v.Frame()
	v.Advance(time.Second)
	if v.HasExactText(label) {
		t.Fatal("pending timer outlived the completed response")
	}
}

func TestThinkingTailFollowsLiveOutput(t *testing.T) {
	for _, tc := range []struct {
		locale string
		dark   bool
	}{{"zh-Hans", true}, {"en", false}} {
		t.Run(tc.locale, func(t *testing.T) {
			a, v := newHeadlessApp(tc.dark, tc.locale)
			defer a.Close()
			th := a.activeThread()
			th.Status = StatusRunning
			m := &Message{ID: "live-response", ThinkingLive: true}
			th.Messages = []*Message{{ID: "prompt", IsUser: true, Text: "Check the project"}, m}
			label := a.t("chat.thinkingTail")
			check := func(stage string, show bool) {
				t.Helper()
				v.Frame()
				if v.HasExactText(label) != show {
					t.Fatalf("%s: expected %q visible=%v, got %v", stage, label, show, v.Texts())
				}
			}
			a.Sync()
			v.Frame()
			v.Advance(time.Second)
			check("only the header before output", false)
			m.Text = "Checking the project structure."
			m.syncSignals()
			v.Frame()
			v.Advance(thinkingPause / 2)
			m.Text += " Running tests."
			m.syncSignals()
			v.Frame()
			v.Advance(thinkingPause/2 + time.Millisecond)
			check("continuous stream", false)
			v.Advance(time.Second)
			check("prose pause", true)
			m.Tools = &ToolCallGroup{ID: "tools", Open: true}
			cmd := &ToolCallItem{ID: "cmd", Label: "go test", Kind: "command", Running: true}
			m.appendActivity(cmd)
			a.syncAgentEvent(th, m, agent.EventToolStart)
			check("tool start", false)
			v.Advance(time.Second)
			check("tool running", false)
			cmd.Running = false
			m.appendActivity(&ToolCallItem{ID: "compact", Kind: "status", Label: "Context compacted"})
			a.syncAgentEvent(th, m, agent.EventToolEnd)
			check("tool gap", false)
			v.Advance(thinkingPause + 50*time.Millisecond)
			check("after compaction", true)
			hint, ok := v.Find(label)
			status, found := v.Find(a.t("chat.statusContextCompacted"))
			if !ok || !found || hint.Y < status.Y+status.H {
				t.Fatalf("expected thinking tail below compaction, got %v %v", hint, status)
			}
			before := v.Image()
			v.Advance(500 * time.Millisecond)
			after := v.Image()
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "thinking-tail-"+tc.locale+".png"), after)
			}
			if countRectPixelDiffs(before, after, int(hint.X), int(hint.Y), int(hint.X+hint.W), int(hint.Y+hint.H)) == 0 {
				t.Fatal("thinking tail did not shimmer")
			}
			m.Text += " More details"
			m.syncSignals()
			check("output resumed", false)
			v.Advance(time.Second)
			check("second pause", true)
			th.Status = StatusWaiting
			a.Sync()
			check("waiting for input", false)
			th.Status = StatusRunning
			a.Sync()
			v.Frame()
			v.Advance(time.Second)
			check("resumed", true)
			m.completeActivity()
			a.syncAgentEvent(th, m, agent.EventTurnCompleted)
			check("turn complete", false)
			m.ThinkingLive = false
			a.Sync()
			v.Advance(2 * time.Second)
			check("no delayed tail after completion", false)
		})
	}
}

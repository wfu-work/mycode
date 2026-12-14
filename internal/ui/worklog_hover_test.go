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

			label := a.tf("chat.workedFor", map[string]any{"duration": "36s"})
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
			wantSummary := "总计 18.7k · 输入 18.0k · 输出 120 · 推理 552 · 缓存 15.2k (利用率 84%)"
			if _, ok := tester.Find("17:24"); !ok {
				t.Fatalf("expected completion time 17:24 in assistant footer, texts=%v", tester.Texts())
			}
			if _, ok := tester.Find(wantSummary); !ok {
				t.Fatalf("expected readable usage summary %q in assistant footer, texts=%v", wantSummary, tester.Texts())
			}
		})
	}
}

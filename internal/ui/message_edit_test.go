package mycodeui

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/config"

	"github.com/egoist/mygo/ui"
)

func TestEditLastMessage(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			a, tester := newHeadlessApp(locale != "en", locale)
			defer a.Close()
			th, tab := a.activeThread(), a.activeTab()
			original := &Message{ID: "prompt", IsUser: true, Text: "Check mock data", Attachments: []Attachment{{ID: "file", Name: "sample.txt", Path: "/mock/sample.txt"}}}
			th.Messages = []*Message{original, {ID: "reply", Text: "Checked."}}
			th.Status = StatusReady
			tab.ComposerInput = "unsent draft"
			tab.QuotedRefs = []string{"mock.go"}
			a.Sync()
			tester.Frame()
			if err := tester.Hover(original.Text); err != nil {
				t.Fatal(err)
			}
			shot := func(name string) {
				tester.Advance(250 * time.Millisecond)
				if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
					savePNG(t, filepath.Join(dir, "edit-"+name+"-"+locale+".png"), tester.Image())
				}
			}
			shot("hover")
			msgRect, ok := tester.Find(original.Text)
			if !ok {
				t.Fatal("user message text not found")
			}
			copyRect, ok := tester.Find(a.t("chat.copyMessage"))
			if !ok {
				t.Fatal("copy user message button not found")
			}
			editRect, ok := tester.Find(a.t("chat.editLast"))
			if !ok {
				t.Fatal("edit last message button not found")
			}
			if editRect.Y < msgRect.Y+msgRect.H || copyRect.Y < msgRect.Y+msgRect.H {
				t.Fatalf("expected user actions below bubble: msg=%+v copy=%+v edit=%+v", msgRect, copyRect, editRect)
			}
			if editRect.X+editRect.W <= msgRect.X {
				t.Fatalf("expected edit button aligned under bubble instead of left of it: msg=%+v edit=%+v", msgRect, editRect)
			}
			if err := tester.Click(a.t("chat.copyMessage")); err != nil || a.uiCtx.Clipboard().Text() != original.Text {
				t.Fatalf("copy user message: %v", err)
			}
			if err := tester.Click(a.t("chat.editLast")); err != nil {
				t.Fatal(err)
			}
			shot("composer")
			if tab.ComposerInput != original.Text || len(tab.Attachments) != 1 || len(tab.QuotedRefs) != 0 {
				t.Fatal("edit did not load the original draft")
			}
			tester.Type(" again")
			if tab.ComposerInput != "Check mock data again" {
				t.Fatalf("expected focus at end of edit, got %q", tab.ComposerInput)
			}
			tester.Key(0, ui.KeyEscape)
			if tab.ComposerInput != "unsent draft" || len(tab.QuotedRefs) != 1 || len(tab.Attachments) != 0 || th.Messages[0] != original {
				t.Fatal("cancel must restore the draft and preserve the original turn")
			}
			tester.Key(0, ui.KeyUp)
			if tab.ComposerInput != "unsent draft" {
				t.Fatal("up replaced an existing draft")
			}
		})
	}
}

func TestEditLastMessageSession(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	runner := &featureCaptureRunner{}
	a.Runner = runner
	th, tab := a.activeThread(), a.activeTab()
	th.IsDemo, th.Workspace, th.Status = false, WorkspaceQuick, StatusReady
	th.WorktreePath = ""
	th.SessionID, th.ForkPending, th.cacheGeneration = "old-session", true, "old-generation"
	th.Messages = []*Message{
		{ID: "u1", IsUser: true, Text: "Earlier request"}, {ID: "a1", Text: "Earlier result"},
		{ID: "u2", IsUser: true, Text: "Obsolete request", Attachments: []Attachment{{ID: "file", Name: "sample.txt", Path: "/mock/sample.txt"}}},
		{ID: "a2", Text: "Obsolete result"},
	}
	a.Sync()
	tester.Frame()
	if err := tester.Click(a.t("chat.composerPlaceholder")); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, ui.KeyUp)
	if tab.ComposerInput != "Obsolete request" || th.SessionID != "old-session" || len(th.Messages) != 4 {
		t.Fatalf("unexpected recall %q", tab.ComposerInput)
	}
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("Revised request")
	tester.Key(0, ui.KeyEnter)
	frameUntil(t, tester, "edited turn", func() bool { return th.RunHandle == nil })
	if len(runner.reqs) != 1 || len(th.Messages) != 4 || th.Messages[2].Text != "Revised request" || th.Messages[3].Text != "Done." {
		t.Fatalf("edit must replace only the final turn, requests=%d messages=%d draft=%q", len(runner.reqs), len(th.Messages), tab.ComposerInput)
	}
	req := runner.reqs[0]
	if req.SessionID != "" || req.ForkSession || req.SessionCacheGeneration == "old-generation" || req.SessionCacheGeneration == "" ||
		strings.Contains(req.Prompt, "Obsolete") || !strings.Contains(req.Prompt, "Earlier request") || !strings.Contains(req.Prompt, "Earlier result") ||
		!strings.Contains(req.Prompt, "Revised request") || len(req.Files) != 1 || req.Files[0] != "/mock/sample.txt" {
		t.Fatalf("unexpected edit request %+v", req)
	}
	tab.ComposerInput = "Follow up"
	a.sendMessageInTab(a.focusedPane(), tab)
	<-th.RunHandle.Done()
	tester.Frame()
	if len(runner.reqs) != 2 || runner.reqs[1].SessionID != "sess-captured-1" || runner.reqs[1].Prompt != "Follow up" {
		t.Fatal("follow-up did not resume the new session")
	}
}

func TestEditLastMessageGuards(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	th, tab := a.activeThread(), a.activeTab()
	latest := &Message{ID: "u2", IsUser: true, Attachments: []Attachment{{ID: "a", Path: "/mock/a.txt", Name: "a.txt"}}}
	th.Messages = []*Message{{ID: "u1", IsUser: true, Text: "Earlier"}, latest, {ID: "a2", Text: "Result"}}
	th.Status = StatusRunning
	a.Sync()
	tester.Frame()
	if err := tester.Click(a.t("chat.composerPlaceholder")); err != nil {
		t.Fatal(err)
	}
	up := func() {
		t.Helper()
		tester.Key(0, ui.KeyUp)
		if tab.edit != nil || tab.ComposerInput != "" {
			t.Fatal("unexpected edit while busy or drafting")
		}
	}
	up()
	th.Status = StatusReady
	th.Queue = []QueuedMessage{{Text: "Pending"}}
	up()
	th.Queue = nil
	tab.QuotedRefs = []string{"file.go"}
	up()
	tab.QuotedRefs = nil
	tester.Key(0, ui.KeyUp)
	if tab.edit == nil || tab.ComposerInput != "" || len(tab.Attachments) != 1 {
		t.Fatal("expected attachment-only last prompt")
	}
	tester.Type("Revised")
	th.Messages = append(th.Messages, &Message{ID: "a3", Text: "Later event"})
	tester.Key(0, ui.KeyEnter)
	if tab.ComposerInput != "Revised" || len(th.Messages) != 4 || th.Messages[3].ID != "a3" || th.Messages[1] != latest {
		t.Fatal("stale edit removed new activity")
	}
}

func TestEditLastMessageContext(t *testing.T) {
	for _, tc := range []struct{ name, text string }{
		{"after switch", "Replacement"},
		{"slash command", "/demo new arguments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tester := newHeadlessApp(false, "en")
			defer a.Close()
			runner := &featureCaptureRunner{}
			a.Runner = runner
			th, tab, pane := a.activeThread(), a.activeTab(), a.focusedPane()
			th.IsDemo, th.Workspace, th.Status = false, WorkspaceQuick, StatusReady
			th.WorktreePath = ""
			th.Messages = []*Message{
				{ID: "u1", IsUser: true, Text: "Other agent history"},
				{ID: "u2", IsUser: true, Text: "Current agent goal", HandoffFrom: ProviderCodex, HandoffTo: th.Provider},
				{ID: "u3", IsUser: true, Text: "Old request"},
			}
			tab.ComposerInput = "Preserved draft"
			if !a.beginMessageEdit(pane, tab, th, th.Messages[2]) {
				t.Fatal("could not edit last message")
			}
			tab.ComposerInput = tc.text
			a.sendMessageInTab(pane, tab)
			<-th.RunHandle.Done()
			tester.Frame()
			if len(runner.reqs) != 1 {
				t.Fatal("expected one edited request")
			}
			prompt := runner.reqs[0].Prompt
			if strings.HasPrefix(tc.text, "/") {
				if prompt != tc.text {
					t.Fatal("edited command must stay at the start of the request")
				}
			} else if strings.Contains(prompt, "Other agent history") || !strings.Contains(prompt, "Current agent goal") {
				t.Fatal("edit crossed a provider boundary or lost the current goal")
			}
			if tab.edit != nil || tab.ComposerInput != "Preserved draft" || th.Messages[2].HandoffFrom != "" {
				t.Fatal("edit leaked into the draft or added an extra switch")
			}
		})
	}
}

func TestEditLastMessageSplit(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	th, left := a.activeThread(), a.activeTab()
	th.Status = StatusReady
	th.Messages = []*Message{{ID: "u", IsUser: true, Text: strings.Repeat("Test a longer synthetic request. ", 4)}, {ID: "a", Text: "Example result"}}
	a.Sync()
	tester.Frame()
	for _, lbl := range []string{a.t("topbar.moreActions"), a.t("topbar.split"), a.t("topbar.splitRight")} {
		if err := tester.Click(lbl); err != nil {
			t.Fatalf("click %q: %v", lbl, err)
		}
		tester.Frame()
	}
	right := a.activeTab()
	if err := tester.Click(a.t("chat.editLast")); err != nil {
		t.Fatal(err)
	}
	if a.activeTab() != left || left.edit == nil || right.edit != nil {
		t.Fatal("edit must belong to the clicked pane")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "edit-split.png"), tester.Image())
	}
	if err := tester.Click(a.t("rename.cancel")); err != nil || left.edit != nil || left.ComposerInput != "" {
		t.Fatalf("cancel in split: %v", err)
	}
}

func TestUserMessageActionsVisibility(t *testing.T) {
	a, tester := newHeadlessApp(false, "zh-Hans")
	defer a.Close()
	th, tab, pane := a.activeThread(), a.activeTab(), a.focusedPane()
	u1 := &Message{ID: "u1", IsUser: true, Text: "第一条历史问题"}
	u2 := &Message{ID: "u2", IsUser: true, Text: "最新一条问题"}
	th.Messages = []*Message{
		u1,
		{ID: "a1", Text: "第一轮回复"},
		u2,
		{ID: "a2", Text: "第二轮回复"},
	}
	th.Status = StatusReady
	a.Sync()
	tester.Frame()

	copyLabel := a.t("chat.copyMessage")
	editLabel := a.t("chat.editLast")
	findByLabel := func(lbl string) []ui.Rect {
		var out []ui.Rect
		for _, info := range tester.AccessAll() {
			if info.Name == lbl {
				out = append(out, info.Bounds)
			}
		}
		return out
	}

	// Both earlier and latest user messages expose a Copy action, while Edit is only on the latest turn.
	copies := findByLabel(copyLabel)
	edits := findByLabel(editLabel)
	if len(copies) != 2 {
		t.Fatalf("expected 2 copy buttons (earlier + latest user message), got %d", len(copies))
	}
	if len(edits) != 1 {
		t.Fatalf("expected 1 edit button (latest user message only), got %d", len(edits))
	}
	u1Rect, ok := tester.Find(u1.Text)
	if !ok {
		t.Fatal("earlier user message not found")
	}
	if err := tester.Hover(u1.Text); err != nil {
		t.Fatal(err)
	}
	tester.Advance(250 * time.Millisecond)
	firstCopy := copies[0]
	if firstCopy.Y < u1Rect.Y+u1Rect.H {
		t.Fatalf("expected earlier copy button below u1 bubble: u1=%+v copy=%+v", u1Rect, firstCopy)
	}
	tester.ClickAt(ui.Point{X: firstCopy.X + firstCopy.W/2, Y: firstCopy.Y + firstCopy.H/2})
	tester.Frame()
	if got := a.uiCtx.Clipboard().Text(); got != u1.Text {
		t.Fatalf("expected clipboard %q after copying earlier message, got %q", u1.Text, got)
	}

	// While running, Copy stays available on both user messages while Edit is hidden.
	th.Status = StatusRunning
	a.Sync()
	tester.Frame()
	if got := len(findByLabel(copyLabel)) + len(findByLabel(a.t("common.copied"))); got != 2 {
		t.Fatalf("expected 2 copy/copied buttons while running, got %d", got)
	}
	if got := len(findByLabel(editLabel)); got != 0 {
		t.Fatalf("expected 0 edit buttons while running, got %d", got)
	}

	// Returning to ready restores Edit immediately; entering edit mode keeps Copy available.
	th.Status = StatusReady
	a.Sync()
	tester.Frame()
	if got := len(findByLabel(editLabel)); got != 1 {
		t.Fatalf("expected edit button to reappear when ready, got %d", got)
	}
	if !a.beginMessageEdit(pane, tab, th, u2) {
		t.Fatal("beginMessageEdit failed")
	}
	tester.Frame()
	if got := len(findByLabel(copyLabel)) + len(findByLabel(a.t("common.copied"))); got != 2 {
		t.Fatalf("expected copy buttons to remain visible during message edit mode, got %d", got)
	}
	if got := len(findByLabel(editLabel)); got != 0 {
		t.Fatalf("expected edit button to be hidden while already editing, got %d", got)
	}
}

func TestUserMessageSentTimeFormattingAndFallback(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 14, 17, 30, 0, 0, loc)

	aZh, _ := newHeadlessApp(false, "zh-Hans")
	defer aZh.Close()
	aEn, _ := newHeadlessApp(false, "en")
	defer aEn.Close()

	// Zero timestamp renders nothing.
	if short, full := aZh.formatUserMessageSentAt(time.Time{}, now); short != "" || full != "" {
		t.Fatalf("expected empty format for zero time, got %q / %q", short, full)
	}

	// Today -> HH:mm, tooltip -> YYYY-MM-DD HH:mm:ss.
	today := time.Date(2026, 12, 14, 17, 24, 8, 0, loc)
	if short, full := aZh.formatUserMessageSentAt(today, now); short != "17:24" || full != "2026-12-14 17:24:08" {
		t.Fatalf("today zh: got %q / %q", short, full)
	}

	// Yesterday -> localized Yesterday + HH:mm.
	yest := time.Date(2026, 12, 13, 9, 5, 0, 0, loc)
	if short, _ := aZh.formatUserMessageSentAt(yest, now); short != "昨天 09:05" {
		t.Fatalf("yesterday zh: got %q", short)
	}
	if short, _ := aEn.formatUserMessageSentAt(yest, now); short != "Yesterday 09:05" {
		t.Fatalf("yesterday en: got %q", short)
	}

	// Same year earlier -> MM-DD HH:mm (CJK) / Mon D HH:mm (en).
	earlier := time.Date(2026, 11, 28, 8, 15, 0, 0, loc)
	if short, _ := aZh.formatUserMessageSentAt(earlier, now); short != "11-28 08:15" {
		t.Fatalf("same-year zh: got %q", short)
	}
	if short, _ := aEn.formatUserMessageSentAt(earlier, now); short != "Nov 28 08:15" {
		t.Fatalf("same-year en: got %q", short)
	}

	// Previous year -> YYYY-MM-DD HH:mm.
	prevYear := time.Date(2025, 12, 31, 23, 59, 0, 0, loc)
	if short, _ := aZh.formatUserMessageSentAt(prevYear, now); short != "2025-12-31 23:59" {
		t.Fatalf("prev-year zh: got %q", short)
	}

	// Legacy fallback uses paired assistant UsageSteps[0].StartedAtUnix when SentAt is zero.
	legacyTS := time.Date(2026, 12, 14, 16, 42, 10, 0, loc)
	uLegacy := &Message{ID: "u-legacy", IsUser: true, Text: "Legacy prompt"}
	uNoTS := &Message{ID: "u-nots", IsUser: true, Text: "Untimed prompt"}
	th := &Thread{
		Messages: []*Message{
			uLegacy,
			{ID: "a-legacy", UsageSteps: []UsageStep{{StartedAtUnix: legacyTS.Unix()}}},
			uNoTS,
			{ID: "a-nots", Text: "Reply without usage timestamp"},
		},
	}
	if got := userMessageSentAt(th, uLegacy); !got.Equal(time.Unix(legacyTS.Unix(), 0)) {
		t.Fatalf("expected legacy fallback %v, got %v", legacyTS, got)
	}
	if got := userMessageSentAt(th, uNoTS); !got.IsZero() {
		t.Fatalf("expected zero timestamp for untimed legacy turn, got %v", got)
	}

	// Persistence roundtrip & omitzero check.
	uTimed := &Message{ID: "u-timed", IsUser: true, Text: "Timed prompt", SentAt: today}
	saved := buildSavedMessages(&Thread{Messages: []*Message{uTimed, uNoTS}})
	if len(saved) != 2 || !saved[0].SentAt.Equal(today.UTC()) || !saved[1].SentAt.IsZero() {
		t.Fatalf("unexpected saved timestamps: %+v", saved)
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []config.SavedMessage
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded[0].SentAt.Equal(today.UTC()) || !decoded[1].SentAt.IsZero() {
		t.Fatalf("roundtrip mismatch: %+v", decoded)
	}
	rawNoTS, err := json.Marshal(saved[1])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawNoTS), "sent_at") {
		t.Fatalf("expected zero sent_at omitted from JSON, got %s", string(rawNoTS))
	}
}

func TestUserMessageHoverShowsSentTime(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 14, 17, 25, 0, 0, loc)
	sentToday := time.Date(2026, 12, 14, 17, 24, 12, 0, loc)
	sentLegacy := time.Date(2026, 12, 14, 17, 18, 0, 0, loc)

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

			th, tab := a.activeThread(), a.activeTab()
			th.Status = StatusReady
			uLegacy := &Message{ID: "u-legacy", IsUser: true, Text: "总结一下当前工程结构"}
			aLegacy := &Message{
				ID:         "a-legacy",
				Text:       "已完成工程结构梳理，核心由纯 Go 桌面端、核心引擎与官方插件体系构成。",
				UsageSteps: []UsageStep{{StartedAtUnix: sentLegacy.Unix()}},
			}
			th.Messages = []*Message{uLegacy, aLegacy}

			// Dispatch a new user message through the real send path to verify automatic SentAt capture.
			a.nowFunc = func() time.Time { return sentToday }
			a.dispatchPromptToThread(tab, th, "你现在是什么模型 什么推理等级", nil, nil)
			a.nowFunc = func() time.Time { return now }

			var sentMsg *Message
			for _, m := range th.Messages {
				if m.IsUser && m.Text == "你现在是什么模型 什么推理等级" {
					sentMsg = m
					break
				}
			}
			if sentMsg == nil || !sentMsg.SentAt.Equal(sentToday) {
				t.Fatalf("expected dispatchPromptToThread to capture SentAt=%v, got msg=%+v", sentToday, sentMsg)
			}
			th.Messages = append(th.Messages, &Message{
				ID:   "a-latest",
				Text: "我当前使用的模型是 Gemini 4 Neon，推理等级为 High（高）。",
			})
			th.Status = StatusReady
			a.Sync()
			tester.Frame()

			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" && !tc.dark {
				savePNG(t, filepath.Join(dir, "user-sent-time-idle-"+tc.name+".png"), tester.Image())
			}

			if err := tester.Hover(sentMsg.Text); err != nil {
				t.Fatal(err)
			}
			tester.Advance(250 * time.Millisecond)
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "user-sent-time-hover-"+tc.name+".png"), tester.Image())
			}

			msgRect, ok := tester.Find(sentMsg.Text)
			if !ok {
				t.Fatal("sent user message bubble not found")
			}
			timeRect, ok := tester.Find("17:24")
			if !ok {
				t.Fatalf("expected sent time 17:24 rendered on hover, texts=%v", tester.Texts())
			}
			if _, ok := tester.Find("17:18"); !ok {
				t.Fatalf("expected legacy fallback time 17:18 rendered for earlier message")
			}
			copyRect, ok := tester.Find(a.t("chat.copyMessage"))
			if !ok {
				t.Fatal("copy button not found")
			}
			// Find the copy button belonging to sentMsg (the lower one, below msgRect).
			for _, info := range tester.AccessAll() {
				if info.Name == a.t("chat.copyMessage") && info.Bounds.Y >= msgRect.Y+msgRect.H {
					copyRect = info.Bounds
				}
			}
			editRect, ok := tester.Find(a.t("chat.editLast"))
			if !ok {
				t.Fatal("edit button not found")
			}

			if timeRect.Y < msgRect.Y+msgRect.H {
				t.Fatalf("expected send time below bubble: msg=%+v time=%+v", msgRect, timeRect)
			}
			if timeRect.X+timeRect.W > copyRect.X {
				t.Fatalf("expected send time strictly left of copy icon: time=%+v copy=%+v", timeRect, copyRect)
			}
			if copyRect.X+copyRect.W > editRect.X {
				t.Fatalf("expected copy icon left of edit icon: copy=%+v edit=%+v", copyRect, editRect)
			}
			timeCenterY := timeRect.Y + timeRect.H/2
			copyCenterY := copyRect.Y + copyRect.H/2
			if math.Abs(float64(timeCenterY-copyCenterY)) > 4 {
				t.Fatalf("expected send time vertically centered with copy button: time=%+v copy=%+v", timeRect, copyRect)
			}
		})
	}
}

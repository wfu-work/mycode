package mycodeui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mycode/internal/voice"

	"github.com/egoist/mygo/ui"
)

type fakeVoiceSession struct {
	events    chan voice.Event
	mu        sync.Mutex
	stopped   bool
	cancelled bool
	finalText string
	once      sync.Once
}

func newFakeVoiceSession(finalText string) *fakeVoiceSession {
	return &fakeVoiceSession{
		events:    make(chan voice.Event, 16),
		finalText: finalText,
	}
}

func (s *fakeVoiceSession) Events() <-chan voice.Event { return s.events }

func (s *fakeVoiceSession) Stop() error {
	s.mu.Lock()
	s.stopped = true
	ft := s.finalText
	s.mu.Unlock()
	s.once.Do(func() {
		if ft != "" {
			s.events <- voice.Event{Kind: voice.EventFinal, Text: ft}
		}
		close(s.events)
	})
	return nil
}

func (s *fakeVoiceSession) Cancel() error {
	s.mu.Lock()
	s.cancelled = true
	s.mu.Unlock()
	s.once.Do(func() {
		close(s.events)
	})
	return nil
}

type fakeVoiceRecognizer struct {
	mu       sync.Mutex
	calls    []voice.StartOptions
	sessions []*fakeVoiceSession
	nextErr  error
	finals   []string
}

func (r *fakeVoiceRecognizer) Start(_ context.Context, opts voice.StartOptions) (voice.Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, opts)
	if r.nextErr != nil {
		err := r.nextErr
		r.nextErr = nil
		return nil, err
	}
	ft := ""
	if len(r.finals) > 0 {
		ft = r.finals[0]
		r.finals = r.finals[1:]
	}
	s := newFakeVoiceSession(ft)
	r.sessions = append(r.sessions, s)
	return s, nil
}

func (r *fakeVoiceRecognizer) latestSession() *fakeVoiceSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.sessions) == 0 {
		return nil
	}
	return r.sessions[len(r.sessions)-1]
}

func TestComposerVoiceInputFlowCancelLanguageAndPrivacyBanner(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	rec := &fakeVoiceRecognizer{finals: []string{"排查一下登录超时问题，并补齐单测"}}
	app.voice.recognizer = rec

	var openedURL string
	app.openURLFunc = func(u string) { openedURL = u }

	tab := app.activeTab()
	if tab == nil {
		t.Fatal("expected active tab")
	}

	// 1. Circular "语音输入" button (28x28) sits directly left of the circular send button
	// (no composer ↵ keycap; note demo approval cards above the composer keep their own ↵).
	voiceRect, ok := tester.Find("语音输入")
	if !ok {
		t.Fatalf("expected circular 语音输入 button rendered in composer")
	}
	sendRect, ok := tester.Find("发送")
	if !ok {
		t.Fatalf("expected circular 发送 button rendered in composer")
	}
	if diff := voiceRect.W - voiceRect.H; diff < -1 || diff > 1 || voiceRect.W < 24 || voiceRect.W > 36 {
		t.Fatalf("expected circular voice button (~28dp scaled), got %+v", voiceRect)
	}
	if diff := voiceRect.W - sendRect.W; diff < -1 || diff > 1 {
		t.Fatalf("expected voice & send buttons equal diameter: voice=%+v send=%+v", voiceRect, sendRect)
	}
	if voiceRect.X+voiceRect.W > sendRect.X {
		t.Fatalf("expected voice button directly left of send button: voice=%+v send=%+v", voiceRect, sendRect)
	}
	voiceMidY := voiceRect.Y + voiceRect.H/2
	sendMidY := sendRect.Y + sendRect.H/2
	if diff := voiceMidY - sendMidY; diff < -2 || diff > 2 {
		t.Fatalf("expected voice & send buttons vertically centered: voice=%+v send=%+v", voiceRect, sendRect)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "voice-idle-active-light-zh.png"), tester.Image())
	}

	// 2. Pre-existing draft is preserved while voice streams partial & final text.
	tab.ComposerInput = "请帮我"
	tab.ensureComposerSig().Set("请帮我")
	app.markChat()
	tester.Frame()

	if err := tester.Click("语音输入"); err != nil {
		t.Fatalf("click 语音输入: %v", err)
	}
	sess1 := rec.latestSession()
	if sess1 == nil {
		t.Fatal("expected voice session started")
	}
	if len(rec.calls) != 1 || rec.calls[0].Locale != "zh-CN" {
		t.Fatalf("expected locale zh-CN, got %+v", rec.calls)
	}

	sess1.events <- voice.Event{Kind: voice.EventReady, OnDevice: true, Locale: "zh-CN"}
	sess1.events <- voice.Event{Kind: voice.EventLevel, Level: 0.78}
	sess1.events <- voice.Event{Kind: voice.EventPartial, Text: "排查一下登录超时问题"}
	frameUntil(t, tester, "voice partial merged", func() bool {
		return app.voice.phase == "listening" && tab.ComposerInput == "请帮我排查一下登录超时问题"
	})
	if !tester.HasText("正在聆听…") || !tester.HasText("中文") || !tester.HasText("完成") {
		t.Fatalf("expected live voice recording strip visible, texts=%v", tester.Texts())
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "voice-recording-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "voice-recording-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
	}

	// Click "完成" -> calls Stop() and commits EventFinal.
	if err := tester.Click("完成"); err != nil {
		t.Fatalf("click 完成: %v", err)
	}
	frameUntil(t, tester, "voice finalized", func() bool {
		return !app.isVoiceActive() && tab.ComposerInput == "请帮我排查一下登录超时问题，并补齐单测"
	})

	// 3. Cancel via Esc restores exact pre-voice draft.
	tab.ComposerInput = "原始草稿"
	tab.ensureComposerSig().Set("原始草稿")
	app.markChat()
	tester.Frame()

	if err := tester.Click("语音输入"); err != nil {
		t.Fatalf("start second voice session: %v", err)
	}
	sess2 := rec.latestSession()
	sess2.events <- voice.Event{Kind: voice.EventReady, Locale: "zh-CN"}
	sess2.events <- voice.Event{Kind: voice.EventPartial, Text: "临时误说的内容"}
	frameUntil(t, tester, "second partial applied", func() bool {
		return strings.Contains(tab.ComposerInput, "临时误说的内容")
	})

	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.isVoiceActive() {
		t.Fatalf("expected Esc to cancel active voice session")
	}
	if tab.ComposerInput != "原始草稿" {
		t.Fatalf("expected Esc cancel to restore original draft %q, got %q", "原始草稿", tab.ComposerInput)
	}

	// 4. Language pill cycles zh-CN -> en-US and restarts recording in English.
	if err := tester.Click("语音输入"); err != nil {
		t.Fatalf("start voice session for lang switch: %v", err)
	}
	sess3 := rec.latestSession()
	sess3.events <- voice.Event{Kind: voice.EventReady, Locale: "zh-CN"}
	frameUntil(t, tester, "listening before lang switch", func() bool {
		return app.voice.phase == "listening"
	})
	if err := tester.Click("中文"); err != nil {
		t.Fatalf("click language pill 中文: %v", err)
	}
	tester.Frame()
	if len(rec.calls) < 4 || rec.calls[len(rec.calls)-1].Locale != "en-US" {
		t.Fatalf("expected language switched to en-US, calls=%+v", rec.calls)
	}
	if !tester.HasText("EN") {
		t.Fatalf("expected EN language pill shown after switch")
	}
	app.cancelVoiceInput()
	tester.Frame()

	// 5. Permission denied error shows actionable banner with Open System Settings button.
	rec.nextErr = &voice.CodedError{Code: voice.ErrCodeMicDenied, Message: "denied"}
	if err := tester.Click("语音输入"); err != nil {
		t.Fatalf("click 语音输入 for mic_denied: %v", err)
	}
	tester.Frame()
	if !tester.HasText("打开系统设置") {
		t.Fatalf("expected 打开系统设置 button on mic_denied banner, texts=%v", tester.Texts())
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "voice-permission-banner-light-zh.png"), tester.Image())
	}
	if err := tester.Click("打开系统设置"); err != nil {
		t.Fatalf("click 打开系统设置: %v", err)
	}
	if !strings.Contains(openedURL, "Privacy_Microphone") {
		t.Fatalf("expected Privacy_Microphone URL opened, got %q", openedURL)
	}

	// 6. Blank canvas: no ↵ keycap anywhere, circular voice icon sits left of circular start button,
	// and sending while recording commits cleanly.
	app.openBlankTab(app.focusedPane())
	app.Sync()
	tester.Frame()
	blankTab := app.activeTab()
	if blankTab == nil || blankTab.ThreadID != "" {
		t.Fatalf("expected blank tab active")
	}
	for _, txt := range tester.Texts() {
		if txt == "↵" {
			t.Fatalf("expected blank canvas composer ↵ keycap completely removed, texts=%v", tester.Texts())
		}
	}
	blankVoiceRect, ok := tester.Find("语音输入")
	if !ok {
		t.Fatalf("expected circular 语音输入 button on blank canvas")
	}
	blankStartRect, ok := tester.Find("开始对话")
	if !ok {
		t.Fatalf("expected circular 开始对话 button on blank canvas")
	}
	if blankVoiceRect.X+blankVoiceRect.W > blankStartRect.X {
		t.Fatalf("expected blank voice button left of start button: voice=%+v start=%+v", blankVoiceRect, blankStartRect)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "voice-blank-idle-light-zh.png"), tester.Image())
	}
	if err := tester.Click("语音输入"); err != nil {
		t.Fatalf("click 语音输入 on blank canvas: %v", err)
	}
	sessBlank := rec.latestSession()
	sessBlank.events <- voice.Event{Kind: voice.EventReady, Locale: "en-US"}
	sessBlank.events <- voice.Event{Kind: voice.EventPartial, Text: "Analyze project architecture"}
	frameUntil(t, tester, "blank canvas voice partial", func() bool {
		return blankTab.NewPrompt == "Analyze project architecture"
	})
	app.createThreadInTab(app.focusedPane(), blankTab)
	app.Sync()
	if app.isVoiceActive() {
		t.Fatalf("expected sending from blank canvas to stop active voice session")
	}
	th := app.activeThread()
	if th == nil || len(th.Messages) == 0 || th.Messages[0].Text != "Analyze project architecture" {
		t.Fatalf("expected new thread started with spoken prompt, got %+v", th)
	}
}

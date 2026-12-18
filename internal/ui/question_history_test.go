package mycodeui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/remote"
	"mycode/internal/storage"

	"github.com/egoist/mygo"
)

func TestQuestionStatusAndHistory(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	th := a.activeThread()
	th.IsDemo, th.Status, th.Provider = false, StatusRunning, ProviderCodex
	m := &Message{ID: "mock-answer", ThinkingLive: true}
	th.Messages, th.runningMessage = []*Message{m}, m
	a.Sync()
	tester.Frame()
	first, second := &captureQuestionReply{pending: true}, &captureQuestionReply{pending: true}
	for _, reply := range []*captureQuestionReply{first, second} {
		a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventQuestions, QuestionRequest: reply, Questions: []agent.QuestionItem{
			{Prompt: "Mock color?", Options: []agent.QuestionOption{{Label: "Blue"}}},
			{Prompt: "Mock credential?", IsSecret: true, TextInput: &agent.QuestionTextInput{Prefill: "mock-prefill"}},
		}}, nil, false)
	}
	if !threadMatchesSidebarFilter(th, 1, "") {
		t.Error("waiting filter missed a blocking request")
	}
	before := threadMessagesFingerprint(th)
	if !a.resolveLiveQuestion(th, m.LiveQuestions[0], []agent.QuestionAnswer{{Selected: []int{0}}, {Other: "mock-credential"}}, false) {
		t.Fatal("reply rejected")
	}
	if th.Status != StatusWaiting || before == threadMessagesFingerprint(th) {
		t.Error("another question is still pending or history did not change")
	}
	second.pending = false
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventQuestions}, nil, false)
	if th.Status != StatusRunning || m.hasPendingQuestionRPC() {
		t.Fatal("withdrawn request still blocking")
	}
	m.finishStream()
	saved := buildSavedMessages(th)
	raw, _ := json.Marshal(saved)
	if strings.Contains(string(raw), "mock-credential") || strings.Contains(string(raw), "mock-prefill") {
		t.Fatal("secret saved")
	}
	restored := NewApp()
	restored.DisableLiveTerminal()
	restored.ApplyPreferences("", config.Preferences{Onboarded: true, Threads: []config.SavedThread{{ID: "mock", Workspace: "quick", Provider: "codex", Messages: saved}}})
	got := restored.threadByID("mock").Messages[0]
	if len(got.LiveQuestions) != 2 || !got.LiveQuestions[0].Submitted || !got.LiveQuestions[0].Answers[0].Selected[0] || got.hasPendingQuestionRPC() {
		t.Fatalf("incorrectly restored questions %v", got.LiveQuestions)
	}
}

type feedQuestionClient struct{ backgroundFixture }

func (*feedQuestionClient) Watch(_ context.Context, _ string, emit func(remote.DesktopEvent)) error {
	emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventQuestions, QuestionID: "mock-block", Questions: mockAsyncQuestion().Questions}, StructuredQuestion: true})
	return nil
}

func TestBackgroundQuestionSidebar(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	a.EnableBackgroundRuns(&feedQuestionClient{})
	defer a.background.disconnect()
	th := a.activeThread()
	th.IsDemo = false
	m := &Message{ID: "mock-msg", backgroundRun: &config.SavedAgentRun{ID: "mock-run"}}
	th.Messages = []*Message{m}
	r := a.attachBackgroundRun(th, m)
	a.Sync()
	tester.Frame()
	if !threadMatchesSidebarFilter(th, 2, "") {
		t.Fatal("expected running at start")
	}
	a.watchBackgroundRun(th, m, r, turnDiffBaseline{}, false, nil)
	tester.Frame()
	if !m.hasPendingQuestionRPC() || !threadMatchesSidebarFilter(th, 1, "") {
		t.Fatal("background question not reflected by waiting filter")
	}
}

func TestAsyncQuestionPosition(t *testing.T) {
	for _, dark := range []bool{false, true} {
		locale := "en"
		if dark {
			locale = "zh-Hans"
		}
		a, tester := newHeadlessApp(dark, locale)
		th := a.activeThread()
		th.Provider, th.Status = ProviderCodex, StatusRunning
		m := &Message{ID: "mock-message", ThinkingLive: true}
		th.Messages = []*Message{m}
		q := mockAsyncQuestion()
		for _, ev := range []agent.Event{{Kind: agent.EventText, Text: q.Text}, q, {Kind: agent.EventToolEnd, ToolID: "mock-tool", ToolAction: agent.ToolActionRead, ToolTarget: "mock.txt"}, {Kind: agent.EventText, Text: "Mock follow-up."}} {
			a.applyAgentEvent(th, m, ev, nil, false)
		}
		a.Sync()
		tester.Advance(time.Second)
		if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
			name := "feed-light.png"
			if dark {
				name = "feed-dark.png"
			}
			savePNG(t, filepath.Join(dir, name), tester.Image())
		}
		ask, ok := tester.Find("Which shape?")
		read, found := tester.Find("mock.txt")
		if !ok || !found || ask.Y >= read.Y || th.Status != StatusRunning {
			t.Fatalf("question y=%v (%t) read y=%v (%t)", ask.Y, ok, read.Y, found)
		}
	}
}

func TestAsyncQuestionRemote(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	m := &Message{ID: "mock-output", ThinkingLive: true}
	th := &Thread{ID: "mock-thread", Provider: ProviderCodex, Status: StatusRunning, Messages: []*Message{m}, runningMessage: m}
	a.Threads = []*Thread{th}
	a.applyAgentEvent(th, m, mockAsyncQuestion(), nil, false)
	cards := th.pendingQuestionCards(m)
	if len(cards) != 1 {
		t.Fatal("missing async question")
	}
	d := &desktopRemoteAdapter{app: a}
	err := d.AnswerQuestion(t.Context(), th.ID, questionCardID(m, cards[0]), core.AnswerQuestionInput{Answers: []agent.QuestionAnswer{{Selected: []int{1}}}})
	if err != nil || len(th.Queue) != 1 || th.Queue[0].Text != "> Which shape?\n\nSquare" || len(th.pendingQuestionCards(m)) != 0 || !m.ThinkingLive {
		t.Fatalf("reply %v queue %+v", err, th.Queue)
	}
}

func TestFeedQuestionJump(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	var notificationID string
	a.notifyFunc = func(n mygo.NotificationOptions) { notificationID = n.ID }
	th := a.activeThread()
	th.Status, th.Provider = StatusRunning, ProviderCodex
	m := &Message{ID: "mock-turn", ThinkingLive: true}
	th.Messages = []*Message{m}
	a.applyAgentEvent(th, m, mockAsyncQuestion(), nil, false)
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventText, Text: strings.Repeat("Mock status.\n\n", 52)}, nil, false)
	a.Sync()
	tester.Advance(time.Second)
	tab := a.activeTab()
	tab.chatScroll().ScrollTo(0, tab.chatScroll().MaxY())
	tester.Advance(time.Second)
	if err := tester.Click("Go to question"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(time.Second)
	if tab.chatScroll().Y() >= tab.chatScroll().MaxY() {
		t.Fatal("did not jump to earlier question")
	}
	tab.chatScroll().ScrollTo(0, tab.chatScroll().MaxY())
	tester.Advance(time.Second)
	a.HandleNotificationClick(notificationID)
	tester.Advance(time.Second)
	if tab.chatScroll().Y() >= tab.chatScroll().MaxY() {
		t.Fatal("notification did not jump to earlier question")
	}
}

func TestFeedAsyncEcho(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	q := mockAsyncQuestion()
	m := &Message{ID: "mock-output", ThinkingLive: true, Text: "Mock introduction.\n\n" + q.Text}
	th := &Thread{ID: "mock-thread", Provider: ProviderCodex, Status: StatusRunning, Messages: []*Message{m}, runningMessage: m}
	a.Threads = []*Thread{th}
	a.applyAgentEvent(th, m, q, nil, false)
	d := &desktopRemoteAdapter{app: a}
	snap := d.convertThreadLocked(th, nil, true).Messages[0]
	if len(snap.Questions) != 1 || snap.Questions[0].BeforeText == nil || *snap.Questions[0].BeforeText != "Mock introduction." || m.Text != snap.Text {
		t.Fatal("missing mobile presentation or changed original text")
	}
}

func TestAsyncQuestionSkipSaved(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	a.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	th := a.activeThread()
	th.IsDemo, th.Provider, th.Status = false, ProviderCodex, StatusReady
	m := &Message{ID: "mock-output", ThinkingLive: true}
	th.Messages = []*Message{m}
	a.applyAgentEvent(th, m, mockAsyncQuestion(), nil, false)
	m.finishStream()
	th.Status = StatusReady
	a.savePreferences()
	a.Sync()
	tester.Advance(time.Second)
	if err := tester.Click("Skip"); err != nil {
		t.Fatal(err)
	}
	saved, err := storage.LoadPrefix(t.Context(), a.PrefsPath, th.ID, 1)
	if err != nil || len(saved) != 1 {
		t.Fatalf("load: %v", err)
	}
	var restored Message
	restored.restoreQuestions(saved[0].Questions)
	if len(restored.LiveQuestions) != 1 || !restored.LiveQuestions[0].Skipped {
		t.Fatal("skipped question reopened on restart")
	}
}

func TestAsyncQuestionAbnormalExit(t *testing.T) {
	for _, outcome := range []agent.TurnOutcome{agent.TurnCancelled, agent.TurnFailed, agent.TurnInterrupted} {
		t.Run(string(outcome), func(t *testing.T) {
			a := NewApp()
			a.DisableLiveTerminal()
			m := &Message{ID: "mock-output", ThinkingLive: true}
			th := &Thread{ID: "mock-thread", Provider: ProviderCodex, Status: StatusRunning, Messages: []*Message{m}, runningMessage: m, IsDemo: true}
			th.RunHandle = agent.NewRunHandle(func() {}, make(chan struct{}))
			a.Threads = []*Thread{th}
			a.applyAgentEvent(th, m, mockAsyncQuestion(), nil, false)
			if th.pendingAsyncQuestions() != 1 {
				t.Fatal("missing question")
			}
			if outcome == agent.TurnCancelled {
				th.cancelTurn()
			} else {
				a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventDone, Outcome: outcome}, nil, false)
			}
			snap := (&desktopRemoteAdapter{app: a}).convertThreadLocked(th, nil, true).Messages[0]
			if th.pendingAsyncQuestions() != 0 || len(snap.Questions) != 0 {
				t.Fatal("question still pending after abnormal exit")
			}
			var restored Message
			restored.restoreQuestions(m.savedQuestions())
			if len(restored.LiveQuestions) != 1 || !restored.LiveQuestions[0].Skipped {
				t.Fatal("cancelled question should remain read-only in history")
			}
		})
	}
}

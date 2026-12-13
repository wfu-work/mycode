package mycodeui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
)

type capturePromptRunner struct {
	prompts chan string
}

func newCapturePromptRunner() *capturePromptRunner {
	return &capturePromptRunner{prompts: make(chan string, 4)}
}

func (r *capturePromptRunner) Start(_ context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	close(done)
	if emit != nil {
		emit(agent.Event{Kind: agent.EventDone})
	}
	r.prompts <- req.Prompt
	return agent.NewRunHandle(func() {}, done), nil
}

func syntheticMultiQuestionText() string {
	return strings.Join([]string{
		"已检查仓库中的 `locales` 配置（当前仅包含 `zh-CN`）。",
		"",
		"为了避免过度改造或漏掉你真正需要的语种，请先确认以下 3 个问题：需要新增哪些语言？（如需自定义组合，可在“其他”里直接列出）",
		"",
		"- [1] (Recommended) 亚洲 + 欧美主流 6 语种：繁體中文 (zh-TW)、日本語 (ja)、한국어 (ko)、Español (es)、Français (fr)、Deutsch (de)",
		"- [2] 东亚核心 3 语种：繁體中文 (zh-TW)、日本語 (ja)、한국어 (ko)",
		"- [3] 全球扩展 8 语种：zh-TW、ja、ko、es、fr、de、Português (pt)、Русский (ru)",
		"",
		"希望本次多语言覆盖到什么范围？",
		"",
		"- [1] (Recommended) 完整全站 UI + 路由 + SEO（主站全部文案、语言切换器、sitemap/hreflang）；后台管理页暂回退英文",
		"- [2] 仅扩展架构 + 前台公开页面核心文案",
		"- [3] 全量覆盖：主站 UI + 路由 + SEO + 后台 + 文档站",
		"",
		"URL 路径与语言切换策略是否沿用现有规范？",
		"",
		"- [1] (Recommended) 沿用现状：zh-CN 保持无前缀 (/)，新增语种统一使用 /<locale>/* 前缀",
		"- [2] 保持 zh-CN 无前缀、/<locale>/* 前缀，同时开启首次访问自动识别/Cookie 记忆",
	}, "\n")
}

func TestQuestionCardRenderAndSubmitFlow(t *testing.T) {
	for _, tc := range []struct {
		name      string
		dark      bool
		locale    string
		useRecLbl string
		submitLbl string
		otherLbl  string
	}{
		{
			name:      "dark-zh",
			dark:      true,
			locale:    "zh-Hans",
			useRecLbl: "选用推荐项",
			submitLbl: "提交回答",
			otherLbl:  "其他",
		},
		{
			name:      "light-en",
			dark:      false,
			locale:    "en",
			useRecLbl: "Use recommended",
			submitLbl: "Submit answers",
			otherLbl:  "Other",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			runner := newCapturePromptRunner()
			app.Runner = runner
			app.ShowDiff = false

			th := app.activeThread()
			th.IsDemo = false
			th.Provider = ProviderAntigravity
			th.Status = StatusReady
			app.CLIStatus = map[agent.Provider]agent.CLIStatus{
				agent.ProviderAntigravity: {
					Provider:  agent.ProviderAntigravity,
					Binary:    "agy",
					Installed: true,
					Path:      "/usr/local/bin/agy",
				},
			}
			msg := &Message{
				ID:   "q-turn-1",
				Text: syntheticMultiQuestionText(),
			}
			th.Messages = []*Message{msg}
			app.Sync()
			tester.Frame()

			if msg.Questions == nil || len(msg.Questions.Questions) != 3 {
				t.Fatalf("expected 3 parsed questions, got %+v", msg.Questions)
			}
			if !tester.HasText("需要新增哪些语言？") {
				t.Fatalf("expected first question heading rendered inside Question Card")
			}
			if tester.HasText("[1] (Recommended)") {
				t.Fatalf("expected raw '[1] (Recommended)' markdown text to be replaced by Question Card")
			}

			// Select an option near the bottom of the card (guaranteed inside the
			// bottom-pinned scroll viewport across macOS and Linux font metrics),
			// then click "Use recommended" to fill all 3 questions.
			if err := tester.Click("2. 保持 zh-CN 无前缀、/<locale>/* 前缀，同时开启首次访问自动识别/Cookie 记忆"); err != nil {
				t.Fatalf("click option 2: %v", err)
			}
			if got := msg.Questions.answeredCount(); got != 1 {
				t.Fatalf("answeredCount after click = %d, want 1", got)
			}

			if err := tester.Click(tc.useRecLbl); err != nil {
				t.Fatalf("click %q: %v", tc.useRecLbl, err)
			}
			if got := msg.Questions.answeredCount(); got != 3 {
				t.Fatalf("answeredCount after Use recommended = %d, want 3", got)
			}
			tester.Advance(220 * time.Millisecond)

			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-question-card-"+tc.name+".png"), tester.Image())
			}

			// Switch question 1 to custom "Other" text before submitting.
			msg.Questions.toggleOther(0)
			msg.Questions.Answers[0].OtherText = "只加 zh-TW 和 ja"
			msg.Questions.Answers[0].ensureOtherSig().Set("只加 zh-TW 和 ja")
			msg.Questions.bump()
			tester.Frame()

			if err := tester.Click(tc.submitLbl); err != nil {
				t.Fatalf("click %q: %v", tc.submitLbl, err)
			}
			var sent string
			select {
			case sent = <-runner.prompts:
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for submitted question prompt")
			}
			tester.Frame()

			if !msg.Questions.Submitted {
				t.Fatalf("expected QuestionCardState.Submitted = true")
			}
			if !strings.Contains(sent, tc.otherLbl+": 只加 zh-TW 和 ja") {
				t.Fatalf("expected custom Other answer in reply, got:\n%s", sent)
			}
			if !strings.Contains(sent, "[1] 完整全站 UI") || !strings.Contains(sent, "[1] 沿用现状") {
				t.Fatalf("expected recommended selections in reply, got:\n%s", sent)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-question-card-submitted-"+tc.name+".png"), tester.Image())
			}
		})
	}
}

func TestCodexQuestionCardRepliesDuringTurn(t *testing.T) {
	for _, dark := range []bool{false, true} {
		theme := "light"
		if dark {
			theme = "dark"
		}
		t.Run(theme, func(t *testing.T) {
			app, tester := newHeadlessApp(dark, "en")
			app.ShowDiff = false
			th := app.activeThread()
			th.IsDemo = false
			th.Provider = ProviderCodex
			th.Status = StatusRunning
			msg := &Message{ID: "codex-question", ThinkingLive: true}
			th.Messages = []*Message{msg}
			const text = "Which preview?\n- Desktop preview\n- Mobile preview\n\nWhich size?\n- [1] Small\n- [2] Large"
			app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventText, Text: text}, nil, false)
			reply := &captureQuestionReply{pending: true}
			app.applyAgentEvent(th, msg, agent.Event{
				Kind: agent.EventQuestions, QuestionID: "mock-question", QuestionRequest: reply,
				Questions: []agent.QuestionItem{{
					Prompt: "Choose a color", Required: true,
					Options: []agent.QuestionOption{{Number: 1, Label: "Amber"}, {Number: 2, Label: "Blue"}},
				}},
			}, nil, false)
			app.Sync()
			tester.Frame()
			tester.Advance(time.Second)
			if err := tester.Click("2. Blue"); err != nil {
				t.Fatalf("click choice: %v", err)
			}
			tester.Advance(220 * time.Millisecond)
			if err := tester.Click("Submit answers"); err != nil {
				t.Fatalf("submit choice: %v", err)
			}
			if reply.pending || len(reply.answers) != 1 || len(reply.answers[0].Selected) != 1 || reply.answers[0].Selected[0] != 1 {
				t.Fatalf("expected a structured answer to the existing turn, got %+v", reply)
			}
			if len(th.Messages) != 1 || !msg.ThinkingLive {
				t.Fatal("answer changed the active turn")
			}

			app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventDone}, nil, false)
			tester.Frame()
			tester.Advance(time.Second)
			if !tester.HasText("Desktop preview") || !tester.HasText("[1] Small") {
				t.Fatalf("expected Markdown lists to remain in the completed transcript, got %q", tester.Texts())
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-codex-question-"+theme+".png"), tester.Image())
			}
		})
	}
}

type captureQuestionReply struct {
	pending bool
	answers []agent.QuestionAnswer
}

func (r *captureQuestionReply) Pending() bool { return r.pending }
func (r *captureQuestionReply) Reply(answers []agent.QuestionAnswer) bool {
	if !r.pending {
		return false
	}
	r.answers = answers
	r.pending = false
	return true
}

func mockAsyncQuestion() agent.Event {
	return agent.Event{
		Kind: agent.EventQuestions, AsyncQuestionID: "mock-ask", Text: "Which shape?\n- Circle\n- Square",
		Questions: []agent.QuestionItem{{
			Prompt: "Which shape?", Options: []agent.QuestionOption{{Number: 1, Label: "Circle"}, {Number: 2, Label: "Square"}},
		}},
	}
}

func TestCodexAsyncQuestionDuringTurn(t *testing.T) {
	for _, tc := range []struct {
		locale, submit string
		dark, accepted bool
	}{
		{"en", "Submit answers", false, true},
		{"zh-Hans", "提交回答", true, false},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			app.ShowDiff = false
			th := app.activeThread()
			th.IsDemo, th.Provider, th.Status = false, ProviderCodex, StatusRunning
			msg := &Message{ID: "mock-reply", ThinkingLive: true}
			th.Messages, th.runningMessage = []*Message{msg}, msg
			var steered []string
			handle := agent.NewRunHandle(func() { t.Error("cancelled current turn") }, make(chan struct{})).
				WithSteer(func(text string, _ []string) bool {
					steered = append(steered, text)
					return tc.accepted
				})
			th.RunHandle = handle
			ev := mockAsyncQuestion()
			app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventText, Text: "Preview ready.\n\n" + ev.Text}, nil, false)
			app.Sync()
			tester.Frame()
			app.applyAgentEvent(th, msg, ev, nil, false)
			tester.Frame()
			if strings.Count(strings.Join(tester.Texts(), "\n"), "Which shape?") != 1 || !tester.HasText(app.t("chat.questionSubmit")) {
				t.Fatal("the card should replace the streamed list before the next event")
			}
			app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventToolStart, ToolID: "mock-tool", ToolLabel: "Check preview"}, nil, false)
			app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventText, Text: "Still working."}, nil, false)
			tester.Frame()
			tester.Advance(time.Second)
			if len(msg.LiveQuestions) != 1 || th.Status != StatusRunning || !msg.ThinkingLive {
				t.Fatalf("expected an interactive question while running, cards=%d status=%v", len(msg.LiveQuestions), th.Status)
			}
			if !tester.HasText("Preview ready.") || !tester.HasText("Still working.") || strings.Count(strings.Join(tester.Texts(), "\n"), "Which shape?") != 1 {
				t.Fatalf("question echoed or unrelated prose lost: %q", tester.Texts())
			}
			if err := tester.Click("2. Square"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(220 * time.Millisecond)
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-async-question-"+tc.locale+".png"), tester.Image())
			}
			if err := tester.Click(tc.submit); err != nil {
				t.Fatal(err)
			}
			const want = "> Which shape?\n\nSquare"
			if len(steered) != 1 || steered[0] != want || th.RunHandle != handle || !msg.LiveQuestions[0].Submitted {
				t.Fatalf("expected one non-interrupting answer, got %q", steered)
			}
			if tc.accepted {
				if len(th.Queue) != 0 || len(th.Messages) != 3 || th.Messages[1].Text != want || !th.runningMessage.ThinkingLive {
					t.Fatal("accepted answer was not recorded on the existing run")
				}
			} else if len(th.Queue) != 1 || th.Queue[0].Text != want || len(th.Messages) != 1 || !msg.ThinkingLive {
				t.Fatal("rejected steer should queue the answer and leave the turn running")
			}
		})
	}
}

func TestCodexAsyncQuestionAfterTurn(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	app.ShowDiff = false
	th := app.activeThread()
	th.Provider, th.Status = ProviderCodex, StatusRunning
	msg := &Message{ID: "mock-reply", ThinkingLive: true}
	th.Messages = []*Message{msg}
	ev := mockAsyncQuestion()
	app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventText, Text: ev.Text}, nil, false)
	app.applyAgentEvent(th, msg, ev, nil, false)
	app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventDone}, nil, false)
	app.Sync()
	tester.Frame()
	tester.Advance(time.Second)
	if err := tester.Click("Other"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Type a custom answer…"); err != nil {
		t.Fatal(err)
	}
	tester.Type("Triangle")
	if err := tester.Click("Submit answers"); err != nil {
		t.Fatal(err)
	}
	if len(th.Messages) < 2 || th.Messages[1].Text != "> Which shape?\n\nTriangle" {
		t.Fatalf("expected custom answer as a follow-up, got %+v", th.Messages)
	}
}

func TestCodexAsyncQuestionSkip(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	th.Provider, th.Status = ProviderCodex, StatusRunning
	msg := &Message{ID: "mock-reply", ThinkingLive: true}
	th.Messages = []*Message{msg}
	ev := mockAsyncQuestion()
	app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventText, Text: ev.Text}, nil, false)
	app.applyAgentEvent(th, msg, ev, nil, false)
	app.Sync()
	tester.Frame()
	tester.Advance(time.Second)
	if err := tester.Click("Skip"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if tester.HasText("Submit answers") || !tester.HasText("Which shape?") || len(th.Messages) != 1 || len(th.Queue) != 0 || th.Status != StatusRunning {
		t.Fatalf("skip should keep the transcript without sending an answer: %q", tester.Texts())
	}
}

func TestCodexAsyncAnswerPreservesPendingRPC(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	th := app.activeThread()
	th.IsDemo, th.Provider, th.Status = false, ProviderCodex, StatusRunning
	msg := &Message{ID: "mock-reply", ThinkingLive: true}
	th.Messages, th.runningMessage = []*Message{msg}, msg
	th.RunHandle = agent.NewRunHandle(func() {}, make(chan struct{})).WithSteer(func(string, []string) bool {
		t.Error("must not steer past a pending question")
		return true
	})
	ev := mockAsyncQuestion()
	ev.Questions = append(ev.Questions, agent.QuestionItem{Prompt: "Which shade?"})
	app.applyAgentEvent(th, msg, ev, nil, false)
	reply := &captureQuestionReply{pending: true}
	app.applyAgentEvent(th, msg, agent.Event{
		Kind: agent.EventQuestions, QuestionID: "rpc", QuestionRequest: reply,
		Questions: []agent.QuestionItem{{Prompt: "Choose a size"}},
	}, nil, false)
	card := msg.LiveQuestions[0]
	card.toggleOption(0, 0)
	card.Answers[1].OtherText = "Blue"
	app.submitQuestionCard(app.focusedPane(), app.activeTab(), th, card)
	if len(th.Queue) != 1 || th.Queue[0].Text != "> Which shape?\n\nCircle\n\n> Which shade?\n\nBlue" ||
		!msg.ThinkingLive || msg.LiveQuestions[1].Responder != reply || !reply.pending {
		t.Fatal("queued answer lost context or closed the pending RPC")
	}
}

func TestLiveQuestionCardRepliesDuringRunningTurn(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	app.ShowDiff = false
	th := app.activeThread()
	th.Provider = ProviderOpenCode
	th.Status = StatusRunning
	msg := &Message{ID: "live-question", ThinkingLive: true}
	th.Messages = []*Message{msg}
	reply := &captureQuestionReply{pending: true}
	app.applyAgentEvent(th, msg, agent.Event{
		Kind: agent.EventQuestions, QuestionRequest: reply,
		Questions: []agent.QuestionItem{{
			Prompt: "Which color?", Required: true, HasOther: true,
			Options: []agent.QuestionOption{{Number: 1, Label: "Amber"}, {Number: 2, Label: "Blue"}},
		}},
	}, nil, false)
	app.Sync()
	tester.Frame()
	tester.Advance(220 * time.Millisecond)
	if err := tester.Click("2. Blue"); err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-live-question.png"), tester.Image())
	}
	if err := tester.Click("Submit answers"); err != nil {
		t.Fatal(err)
	}
	if reply.pending || len(reply.answers) != 1 || len(reply.answers[0].Selected) != 1 || reply.answers[0].Selected[0] != 1 {
		t.Fatalf("expected exact answer sent to the existing turn, got %+v", reply)
	}
	if len(th.Queue) != 0 || len(th.Messages) != 1 || !msg.ThinkingLive {
		t.Fatal("answer changed the active turn or its pending messages")
	}
}

func TestSecretQuestionDoesNotShowTypedAnswer(t *testing.T) {
	const value = "mock-private-answer"
	for _, dark := range []bool{false, true} {
		app, tester := newHeadlessApp(dark, "en")
		app.ShowDiff = false
		thread := app.activeThread()
		thread.Provider = ProviderCodex
		thread.Status = StatusRunning
		message := &Message{ID: "secret-question", ThinkingLive: true}
		thread.Messages = []*Message{message}
		reply := &captureQuestionReply{pending: true}
		app.applyAgentEvent(thread, message, agent.Event{
			Kind: agent.EventQuestions, QuestionRequest: reply,
			Questions: []agent.QuestionItem{{Prompt: "Enter a test value", Required: true, IsSecret: true}},
		}, nil, false)
		card := message.LiveQuestions[0]
		card.Answers[0].OtherText = value
		app.Sync()
		tester.Frame()
		tester.Advance(220 * time.Millisecond)
		if tester.HasText(value) {
			t.Fatal("secret answer appears while typing")
		}
		if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
			name := "mycode-secret-question-light.png"
			if dark {
				name = "mycode-secret-question-dark.png"
			}
			savePNG(t, filepath.Join(dir, name), tester.Image())
		}
		if err := tester.Click("Submit answers"); err != nil {
			t.Fatal(err)
		}
		if len(reply.answers) != 1 || reply.answers[0].Other != value {
			t.Fatal("runner did not receive the secret answer")
		}
		if card.Answers[0].OtherText != "" || tester.HasText(value) {
			t.Fatal("submitted card retained the secret answer")
		}
	}
}

func TestQuestionCardSplitPaneUniqueKeys(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	th := app.activeThread()
	th.Messages = []*Message{
		{ID: "q-split-1", Text: syntheticMultiQuestionText()},
	}
	// Open a second split pane displaying the exact same thread simultaneously.
	app.splitPane(app.Panes[0], &ChatPane{
		ID: "pane-2",
		Tabs: []*ChatTab{
			{ID: "tab-split-2", ThreadID: th.ID},
		},
		ActiveTab: 0,
	}, SplitRight)
	tester.Frame()
}

func TestTypedQuestionCard(t *testing.T) {
	for _, tc := range []struct {
		dark       bool
		locale, no string
	}{{false, "en", "No"}, {true, "zh-Hans", "否"}} {
		t.Run(tc.locale, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			app.DisableLiveTerminal()
			app.ShowDiff = false
			th := app.activeThread()
			th.Provider = ProviderOpenCode
			th.Status = StatusRunning
			msg := &Message{ID: "mock-form", ThinkingLive: true}
			th.Messages = []*Message{msg}
			reply := &captureQuestionReply{pending: true}
			app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventQuestions, QuestionRequest: reply, Questions: []agent.QuestionItem{
				{Prompt: "Show labels?", Required: true, HasOther: true, Options: []agent.QuestionOption{{Number: 1, Label: "Yes", LabelKey: "chat.questionYes"}, {Number: 2, Label: "No", LabelKey: "chat.questionNo"}}},
				{Prompt: "Copies", Number: &agent.QuestionNumber{Integer: true}},
			}}, nil, false)
			card := msg.LiveQuestions[0]
			card.Answers[1].OtherText = "1.5"
			app.Sync()
			tester.Frame()
			tester.Advance(220 * time.Millisecond)
			if err := tester.Click("2. " + tc.no); err != nil {
				t.Fatal(err)
			}
			if card.canSubmit() {
				t.Fatal("invalid optional integer should prevent sending the form")
			}
			card.Answers[1].ensureOtherSig().Set("2")
			tester.Frame()
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-typed-question-"+tc.locale+".png"), tester.Image())
			}
			if err := tester.Click(app.t("chat.questionSubmit")); err != nil {
				t.Fatal(err)
			}
			if len(reply.answers) != 2 || reply.answers[1].Other != "2" || len(reply.answers[0].Selected) != 1 || reply.answers[0].Selected[0] != 1 {
				t.Fatalf("wrong answers: %+v", reply.answers)
			}
		})
	}
}

func TestPiEditorQuestion(t *testing.T) {
	for _, dark := range []bool{false, true} {
		app, tester := newHeadlessApp(dark, "en")
		app.DisableLiveTerminal()
		app.ShowDiff = false
		th := app.activeThread()
		th.Provider = ProviderPi
		th.Status = StatusRunning
		msg := &Message{ID: "mock-editor", ThinkingLive: true}
		th.Messages = []*Message{msg}
		reply := &captureQuestionReply{pending: true}
		const initial = "  First line\nSecond line\n"
		app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventQuestions, QuestionRequest: reply, Questions: []agent.QuestionItem{
			{Prompt: "Edit note", Required: true, TextInput: &agent.QuestionTextInput{Multiline: true, Prefill: initial}},
		}}, nil, false)
		app.Sync()
		tester.Frame()
		tester.Advance(220 * time.Millisecond)
		card := msg.LiveQuestions[0]
		if card.Answers[0].OtherText != initial || !card.canSubmit() {
			t.Fatal("missing editor prefill")
		}
		if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
			name := "mycode-question-editor-light.png"
			if dark {
				name = "mycode-question-editor-dark.png"
			}
			savePNG(t, filepath.Join(dir, name), tester.Image())
		}
		if err := tester.Click(app.t("chat.questionSubmit")); err != nil {
			t.Fatal(err)
		}
		if len(reply.answers) != 1 || reply.answers[0].Other != initial {
			t.Fatalf("editor content changed: %+v", reply.answers)
		}
		blank := newQuestionCardState([]agent.QuestionItem{{Required: true, TextInput: &agent.QuestionTextInput{}}}, true)
		if !blank.canSubmit() {
			t.Fatal("an explicit empty Pi text reply must differ from cancelling")
		}
	}
}

func TestACPQuestionToolEcho(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	app.DisableLiveTerminal()
	thread := app.activeThread()
	thread.Provider = ProviderKimi
	for _, reverse := range []bool{true, false} {
		msg := &Message{ID: "mock-question", ThinkingLive: true}
		thread.Messages = []*Message{msg}
		tool := agent.Event{Kind: agent.EventQuestions, ToolID: "mock-tool", Questions: []agent.QuestionItem{{Prompt: "Color?"}}}
		live := tool
		live.QuestionRequest = &captureQuestionReply{pending: true}
		first, second := tool, live
		if reverse {
			first, second = second, first
		}
		app.applyAgentEvent(thread, msg, first, nil, false)
		app.applyAgentEvent(thread, msg, second, nil, false)
		msg.ThinkingLive = false
		if _, card, _ := resolveMessageQuestions(thread, msg, ""); card != nil || len(msg.LiveQuestions) != 1 {
			t.Fatal("duplicate fallback after the live question")
		}
		tool.ToolID = "different"
		app.applyAgentEvent(thread, msg, tool, nil, false)
		if _, card, _ := resolveMessageQuestions(thread, msg, ""); card == nil {
			t.Fatal("lost unrelated fallback")
		}
	}
}

func TestLiveQuestionStaysInTimelineAndAutoCollapses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
		title  string
		submit string
		done   string
	}{
		{name: "light-zh", dark: false, locale: "zh-Hans", title: "需要确认的问题", submit: "提交回答", done: "✓ 已回答"},
		{name: "dark-en", dark: true, locale: "en", title: "Questions", submit: "Submit answers", done: "✓ Answered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			app.ShowDiff = false
			th := app.activeThread()
			th.IsDemo = false
			th.Provider = ProviderAntigravity
			th.Status = StatusRunning
			msg := &Message{ID: "timeline-live-q", ThinkingLive: true}
			th.Messages = []*Message{msg}

			app.applyAgentEvent(th, msg, agent.Event{
				Kind:       agent.EventToolEnd,
				ToolID:     "tool-before",
				ToolAction: agent.ToolActionRead,
				ToolTarget: "AGENTS.md",
			}, nil, false)

			reply := &captureQuestionReply{pending: true}
			app.applyAgentEvent(th, msg, agent.Event{
				Kind:            agent.EventQuestions,
				QuestionRequest: reply,
				Questions: []agent.QuestionItem{
					{
						Prompt: "Which release format?",
						Options: []agent.QuestionOption{
							{Number: 1, Label: "Empty commit", Recommended: true},
							{Number: 2, Label: "Update changelog"},
						},
					},
					{
						Prompt: "Which targets?",
						Options: []agent.QuestionOption{
							{Number: 1, Label: "Docs", Recommended: true},
							{Number: 2, Label: "Local script"},
						},
					},
				},
			}, nil, false)
			app.Sync()
			tester.Frame()
			tester.Advance(220 * time.Millisecond)

			if err := tester.Click("2. Update changelog"); err != nil {
				t.Fatalf("click q1 choice: %v", err)
			}
			if err := tester.Click("2. Local script"); err != nil {
				t.Fatalf("click q2 choice: %v", err)
			}
			if err := tester.Click(tc.submit); err != nil {
				t.Fatalf("click submit: %v", err)
			}

			card := msg.LiveQuestions[0]
			if !card.Submitted {
				t.Fatal("expected live question card to be marked submitted")
			}
			if !card.Collapsed {
				t.Fatal("expected submitted live question card to auto-collapse")
			}

			app.applyAgentEvent(th, msg, agent.Event{
				Kind:        agent.EventToolStart,
				ToolID:      "tool-after",
				ToolAction:  agent.ToolActionCommand,
				ToolTarget:  "go test ./...",
				ToolSummary: "Run verification suite",
			}, nil, false)
			app.applyAgentEvent(th, msg, agent.Event{
				Kind: agent.EventText,
				Text: "Waiting for the verification suite to finish.",
			}, nil, false)
			app.Sync()
			tester.Frame()
			tester.Advance(220 * time.Millisecond)

			if tester.HasText("Empty commit") {
				t.Fatal("expected collapsed answered question card to hide unselected options")
			}
			if !tester.HasText(tc.done) {
				t.Fatalf("expected answered status %q in collapsed header", tc.done)
			}
			qRect, okQ := tester.Find(tc.done)
			afterTextRect, okText := tester.Find("Waiting for the verification suite to finish.")
			if !okQ || !okText {
				t.Fatalf("expected both collapsed question (%v) and follow-up text (%v) in frame", okQ, okText)
			}
			if qRect.Y >= afterTextRect.Y {
				t.Fatalf("expected answered question card (y=%g) to stay above follow-up text (y=%g)", qRect.Y, afterTextRect.Y)
			}

			if err := tester.Click(tc.title); err != nil {
				t.Fatalf("click collapsed question header %q: %v", tc.title, err)
			}
			tester.Advance(220 * time.Millisecond)
			if card.Collapsed {
				t.Fatal("expected clicking collapsed header to expand the answered card")
			}
			if !tester.HasText("Update changelog") || !tester.HasText("Local script") {
				t.Fatal("expected expanded answered card to show selected answers")
			}

			if err := tester.Click(tc.title); err != nil {
				t.Fatalf("click expanded question header %q: %v", tc.title, err)
			}
			tester.Advance(220 * time.Millisecond)
			if !card.Collapsed {
				t.Fatal("expected clicking expanded header to collapse the answered card again")
			}
		})
	}
}

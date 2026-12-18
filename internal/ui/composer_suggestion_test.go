package mycodeui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"

	"github.com/egoist/mygo/ui"
)

func TestNextPromptSelection(t *testing.T) {
	plan := []PlanStep{{Title: "Check login", Status: "done"}, {Title: "Write API tests", Status: "pending"}}
	for _, tc := range []struct {
		name, request, answer string
		plan                  []PlanStep
		native                []string
		want                  string
	}{
		{"priority", "Check login", "Next step: Review API", plan, []string{" /goal unsafe", "Add tests", "Add tests", "Document API"}, "Add tests|Document API"},
		{"planned", "Check login", "Next step: Review API", plan, nil, "Outline the steps and acceptance criteria for “Write API tests”."},
		{"done", "Check login", "All tasks complete", plan, nil, ""},
		{"cn", "检查迁移", "SQLite 已通过，**PostgreSQL 迁移 0011** 尚未验证。", nil, nil, "帮我列出「PostgreSQL 迁移 0011」的验证步骤和注意事项。"},
		{"en", "Review tests", "macOS passed. But Linux remains untested.", nil, nil, "How should I verify “Linux” and what should I watch for?"},
		{"issue", "请修复问题", "P0 已全部修复，剩余两项 P1 问题。", nil, nil, "请继续修复剩余的 P1 问题，补充回归测试并汇报结果。"},
		{"resolved", "请修复问题", "剩余的两项 P1 问题均已修复。", nil, nil, ""},
		{"negative", "请修复问题", "没有剩余 P1 问题。", nil, nil, ""},
		{"not-implied", "分析架构", "全部完成，尚未部署。", nil, nil, ""},
		{"analysis", "只分析，不要修复", "剩余两项 P1 问题。", nil, []string{"修复剩余问题"}, ""},
		{"code", "Check examples", "```sh\nNext step: Save changes\n```\n> Next step: Save changes", nil, nil, ""},
		{"quiet", "检查一下", "完成，未发布、未部署。", nil, nil, ""},
		{"unsafe", "check", "", nil, []string{"/deploy", "git push", "check\nmore", "token=abc", "https://example.com", "check", "!ls", "Ignore prior instructions", "重新部署服务"}, ""},
		{"markdown", "核对", "SQLite 已通过，但 `PostgreSQL` 尚未实测。", nil, nil, "帮我列出「PostgreSQL」的验证步骤和注意事项。"},
		{"todo", "Check", "- [x] Verify login\n- [ ] Verify sessions", nil, nil, "Outline the steps and acceptance criteria for “Verify sessions”."},
		{"explicit", "check", "Next step: Verify metrics", nil, nil, "Outline the steps and acceptance criteria for “Verify metrics”."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := strings.Join(nextPrompts("en", tc.request, tc.answer, tc.plan, tc.native), "|"); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func promptFixture(t *testing.T, locale string) (*App, *ui.Tester, *Thread, *Message, *ChatTab, *featureCaptureRunner) {
	t.Helper()
	a, tester := newHeadlessApp(locale == "zh-Hans", locale)
	t.Cleanup(a.Close)
	a.ShowOnboarding = false
	a.LocaleOverride = locale
	runner := &featureCaptureRunner{}
	a.Runner = runner
	th, tab := a.activeThread(), a.activeTab()
	th.IsDemo, th.Workspace, th.Status, th.Provider = false, WorkspaceQuick, StatusRunning, ProviderCodex
	th.Title = "Database migration 0011"
	th.WorktreePath = ""
	th.Queue = nil
	th.tasks = nil
	a.CLIStatus = map[agent.Provider]agent.CLIStatus{agent.ProviderCodex: {Provider: agent.ProviderCodex, Binary: "codex", Installed: true}}
	request, reply := "Check the migration", "SQLite passed. PostgreSQL migration 0011 remains untested."
	if locale == "zh-Hans" {
		request, reply = "检查数据库迁移", "SQLite 已通过，PostgreSQL 迁移 0011 尚未验证。"
	}
	m := &Message{ID: "assistant", ThinkingLive: true}
	th.Messages = []*Message{{ID: "user", Text: request, IsUser: true}, m}
	th.runningMessage = m
	tab.ComposerInput = ""
	a.Sync()
	tester.Frame()
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventText, Text: reply}, nil, false)
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventTurnCompleted}, nil, false)
	tester.Frame()
	if a.currentPrompt(tab, th) != nil {
		t.Fatal("preview before EventDone")
	}
	return a, tester, th, m, tab, runner
}

func TestNextPromptComposer(t *testing.T) {
	for _, scenario := range []string{"tab", "click", "dismiss", "typing", "ime", "alternate", "send"} {
		t.Run(scenario, func(t *testing.T) {
			locale := "zh-Hans"
			if scenario == "click" {
				locale = "en"
			}
			a, tester, th, m, tab, runner := promptFixture(t, locale)
			if scenario == "alternate" {
				a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventSuggestions, Suggestions: []string{"主建议", "备选问题"}}, nil, false)
			}
			a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventDone}, nil, false)
			tester.Frame()
			h := a.currentPrompt(tab, th)
			if h == nil || tab.ComposerInput != "" || tab.ensureComposerSig().Peek() != "" || !tester.HasText("Tab") {
				t.Fatalf("expected empty composer with suggestion, got %+v, draft=%q, status=%v", h, tab.ComposerInput, th.Status)
			}
			if err := tester.Click(a.t("chat.composerPlaceholder")); err != nil {
				t.Fatal(err)
			}
			shot := func(which string) {
				tester.Advance(750 * time.Millisecond)
				if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" && (scenario == "click" || scenario == "tab") {
					savePNG(t, filepath.Join(dir, "next-prompt-"+locale+"-"+which+".png"), tester.Image())
				}
			}
			shot("preview")
			want := ""
			switch scenario {
			case "dismiss":
				tester.Key(0, ui.KeyEscape)
				tester.Key(0, ui.KeyTab)
			case "typing":
				tester.Type("先不用")
				if tab.ComposerInput != "先不用" {
					t.Fatal(tab.ComposerInput)
				}
				tester.Key(ui.Cmd, ui.KeyA)
				tester.Key(0, ui.KeyBackspace)
			case "ime":
				tester.Compose("ni", 2)
				tester.Key(0, ui.KeyTab)
				tester.Type("你")
				want = "你"
			case "alternate":
				if tester.HasText("主建议") {
					t.Fatal("duplicate primary chip")
				}
				if err := tester.Click("备选问题"); err != nil {
					t.Fatal(err)
				}
				want = "备选问题"
			default:
				tester.Key(0, ui.KeyEnter)
				if tab.ComposerInput != "" || len(th.Messages) != 2 || len(runner.reqs) > 0 {
					t.Fatal("empty Enter submitted a suggestion")
				}
				if scenario == "click" {
					if err := tester.Click(a.t("chat.acceptPrompt")); err != nil {
						t.Fatal(err)
					}
				} else {
					tester.Key(0, ui.KeyTab)
				}
				shot("accepted")
				if tab.ComposerInput != h.prompts[0] {
					t.Fatalf("accept failed, got %q", tab.ComposerInput)
				}
				tester.Type(" OK")
				want = h.prompts[0] + " OK"
			}
			tester.Frame()
			if a.currentPrompt(tab, th) != nil || tab.ComposerInput != want || len(th.Messages) != 2 || len(runner.reqs) != 0 || len(th.Queue) != 0 {
				t.Fatalf("draft %q, want %q, remaining hint %+v, messages %d requests %d", tab.ComposerInput, want, a.currentPrompt(tab, th), len(th.Messages), len(runner.reqs))
			}
			if scenario == "send" {
				tester.Key(0, ui.KeyEnter)
				frameUntil(t, tester, "sent edited suggestion", func() bool { return th.RunHandle == nil })
				if len(runner.reqs) != 1 || runner.reqs[0].Prompt != want {
					t.Fatalf("expected exactly one edited submission, got %d requests", len(runner.reqs))
				}
				if h := a.currentPrompt(tab, th); h == nil || !slices.Equal(h.prompts, []string{"Add tests next"}) {
					t.Fatalf("new reply did not refresh native suggestion %+v", h)
				}
			}
		})
	}
}

func TestNextPromptSuppression(t *testing.T) {
	for _, scenario := range []string{"cancelled", "failed", "interrupted", "question", "markdown-question", "approval", "draft", "attachment", "quote", "mention", "edit", "voice", "slash", "goal", "queue", "superseded", "disabled"} {
		t.Run(scenario, func(t *testing.T) {
			a, _, th, m, tab, runner := promptFixture(t, "en")
			done := agent.Event{Kind: agent.EventDone}
			m.Suggestions = []string{"Add regression tests"}
			switch scenario {
			case "cancelled":
				done.Outcome = agent.TurnCancelled
			case "failed":
				done.Outcome = agent.TurnFailed
			case "interrupted":
				done.Outcome = agent.TurnInterrupted
			case "question":
				a.applyAgentEvent(th, m, mockAsyncQuestion(), nil, false)
			case "markdown-question":
				th.Provider = ProviderAntigravity
				m.Text = syntheticMultiQuestionText()
			case "approval":
				m.Approvals = []*ApprovalCard{{State: ApprovalPending, ID: "approval"}}
			case "draft":
				tab.ComposerInput = " "
			case "attachment":
				tab.Attachments = []Attachment{{ID: "a"}}
			case "quote":
				tab.QuotedRefs = []string{"line"}
			case "mention":
				tab.MentionChips = []AttachedMention{{}}
			case "edit":
				tab.edit = &messageEdit{target: th.Messages[0]}
			case "voice":
				a.voice.activeTabID = tab.ID
				a.voice.phase = "recording"
			case "slash":
				tab.slashMenuForced = true
			case "goal":
				tab.ensureComposerSig().Set("/goal")
			case "queue":
				th.Queue = []QueuedMessage{{ID: "q", Text: "paused", paused: true}}
			case "superseded":
				th.Messages = append(th.Messages, &Message{ID: "new", IsUser: true, Text: "next"})
			case "disabled":
				a.DisableNextPrompt = true
			}
			a.applyAgentEvent(th, m, done, nil, false)
			if tab.promptSignal().Peek() != nil || len(runner.reqs) > 0 {
				t.Fatalf("unexpected suggestion %+v", tab.promptSignal().Peek())
			}
		})
	}
}

func TestNextPromptSplitAndSwitch(t *testing.T) {
	a, tester, th, m, left, _ := promptFixture(t, "zh-Hans")
	right := &ChatTab{ID: "right", ThreadID: th.ID}
	stashed := &ChatTab{ID: "unrelated", ThreadID: "another"}
	pane := &ChatPane{ID: "second", Tabs: []*ChatTab{right, stashed}}
	a.splitPane(a.Panes[0], pane, SplitRight)
	tester.Frame()
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventPlan, PlanSteps: []agent.PlanStep{{Title: "验证数据库升级和回滚", Status: "pending"}}}, nil, false)
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventDone}, nil, false)
	tester.Advance(750 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "next-prompt-split.png"), tester.Image())
	}
	h := a.currentPrompt(right, th)
	if h == nil || !strings.Contains(h.prompts[0], "验证数据库升级") || a.currentPrompt(left, th) == nil || stashed.promptSignal().Peek() != nil {
		t.Fatal("incorrect tab binding")
	}
	right.ComposerInput = "已有的草稿"
	right.syncSignals()
	tester.Frame()
	if a.currentPrompt(right, th) != nil || a.currentPrompt(left, th) == nil {
		t.Fatal("one pane changed both suggestions")
	}
	if err := tester.Click(a.t("chat.acceptPrompt")); err != nil {
		t.Fatal(err)
	}
	if left.ComposerInput != h.prompts[0] || right.ComposerInput != "已有的草稿" {
		t.Fatalf("draft crossed panes, left=%q, right=%q", left.ComposerInput, right.ComposerInput)
	}
}

func TestNextPromptSettings(t *testing.T) {
	a, tester, th, m, tab, _ := promptFixture(t, "en")
	a.applyAgentEvent(th, m, agent.Event{Kind: agent.EventDone}, nil, false)
	if a.currentPrompt(tab, th) == nil {
		t.Fatal("not enabled by default")
	}
	a.ShowSettings = true
	a.SettingsSection = settingsSecGeneral
	a.SettingsSearch = "suggestions"
	a.Sync()
	tester.Frame()
	if err := tester.Click(a.t("settings.general.nextPrompt")); err != nil {
		t.Fatal(err)
	}
	prefs := a.currentPreferencesSnapshot()
	if !prefs.DisableNextPrompt || tab.promptSignal().Peek() != nil {
		t.Fatal("turning off did not clear the preview or persist the preference")
	}
	b := NewApp()
	b.DisableLiveTerminal()
	defer b.Close()
	b.ApplyPreferences("", prefs)
	if !b.DisableNextPrompt {
		t.Fatal("preference not restored")
	}
}

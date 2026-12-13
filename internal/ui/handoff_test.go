package mycodeui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/git"
)

func sampleHandoff() *Thread {
	code := 3
	return &Thread{ID: "example-source", Branch: "test/fixture", Provider: ProviderClaude, SessionID: "example-session", Status: StatusReady,
		Messages: []*Message{
			{ID: "q1", IsUser: true, Text: "initial goal"},
			{ID: "a1", Text: "progress", Reasoning: &ReasoningBlock{Steps: []string{"hidden-thought"}}},
			{ID: "q2", IsUser: true, Text: "recent correction"},
			{ID: "a2", Text: "last answer", PlanSteps: []PlanStep{{Title: "todo item", Status: "pending"}}, Tools: &ToolCallGroup{Items: []*ToolCallItem{
				{Kind: "command", Label: "go test", Detail: "raw-output", ExitCode: &code},
				{Kind: "reasoning", Label: "hidden-tool"},
			}}},
		}, Queue: []QueuedMessage{{Text: "future instruction"}}, TerminalLogs: []string{"shell-history"},
		Files: []*DiffFile{{Path: "fixture.go", Added: 3, Deleted: 1}},
	}
}

func TestHandoffExcerpt(t *testing.T) {
	th := sampleHandoff()
	got := handoffExcerpt(th, 36000)
	for _, s := range []string{"initial goal", "progress", "recent correction", "last answer", "todo item", "go test", "exit=3", "fixture.go", "test/fixture"} {
		if !strings.Contains(got, s) {
			t.Errorf("missing %q in %q", s, got)
		}
	}
	for _, s := range []string{"hidden-thought", "hidden-tool", "raw-output", "future instruction", "shell-history", "example-session"} {
		if strings.Contains(got, s) {
			t.Errorf("included %s", s)
		}
	}
	if strings.Index(got, "initial goal") >= strings.Index(got, "recent correction") {
		t.Fatal("reordered conversation")
	}
	th.Messages[1].Text = strings.Repeat("旧", 50000)
	th.Messages[3].Text = "last answer" + strings.Repeat("新", 50000) + "tail"
	for range 80 {
		th.Messages = append(th.Messages[:1], append([]*Message{{Text: strings.Repeat("x", 10000)}}, th.Messages[1:]...)...)
	}
	got = handoffExcerpt(th, 36000)
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) > 36000 {
		t.Fatal("invalid excerpt or over budget")
	}
	for _, s := range []string{"initial goal", "recent correction", "last answer", "tail", "omitted"} {
		if !strings.Contains(got, s) {
			t.Errorf("dropped %s", s)
		}
	}
}

func TestHandoffToolSummaries(t *testing.T) {
	th := sampleHandoff()
	group := th.Messages[3].Tools
	group.Items = append(group.Items, &ToolCallItem{
		Kind: "command", Summary: "Check retry limits", command: "mock-test --private", Failed: true,
	})
	a := &App{}
	want := a.makeHandoff(th, handoffContinue, ProviderCodex, "", "", true)
	ok, failed := 0, 1
	noise := []*ToolCallItem{
		{Kind: "web", Target: "https://example.test", Label: "Open page"},
		{Kind: "web", Label: " Web "},
		{Kind: "command", Summary: "command", ExitCode: &ok},
		{Kind: "command", command: "mock-run", Label: "mock-run", ExitCode: &failed},
		{Kind: "command", command: "mock-run", Summary: " mock-run "},
		{Kind: "web", Target: "private query", Summary: "private query"},
	}
	// Even a long run of empty calls must leave room for the next useful summary.
	for range 800 {
		noise = append(noise, &ToolCallItem{Kind: "web"})
	}
	group.Items = append(noise, group.Items...)
	got := a.makeHandoff(th, handoffContinue, ProviderCodex, "", "", true)
	if got.context != want.context || got.snapshot != want.snapshot {
		t.Error("generic tools changed the handoff prompt or extended history")
	}
	if !strings.Contains(got.context, "[tool failed] Check retry limits") || !strings.Contains(got.context, "[tool exit=3] go test") {
		t.Error("missing tool summary or failure status")
	}
	if got.snapshot != "" {
		t.Error("short conversation should not generate a duplicate attachment")
	}
}

func TestHandoffEvidence(t *testing.T) {
	th := sampleHandoff()
	th.Messages[1].PlanSteps = []PlanStep{{Title: "finished task", Status: "done"}, {Title: "check limits", Status: "failed"}, {Title: "try again", Status: "in_progress"}}
	last := th.Messages[3]
	last.PlanSteps = nil
	last.Tools.Items = []*ToolCallItem{
		{Kind: "web", Label: "Web search"}, {Kind: "file", Label: "Read"},
		{Kind: "plan", Label: "Update plan"}, {Kind: "file", Label: "工具调用"},
		{Kind: "command", Summary: "Run checks", Failed: true},
		{Kind: "command", Summary: "Run checks", Failed: true},
		{Kind: "command", Summary: "Run checks"},
		{Kind: "command", Summary: "Run checks"},
		{Kind: "file", Label: "Read mock.go"},
		{Kind: "command", Summary: "Run checks"},
	}
	got := handoffExcerpt(th, handoffBudget)
	if strings.Count(got, "[tool") != 4 || strings.Count(got, "[tool failed] Run checks") != 1 ||
		strings.Count(got, "[tool] Run checks") != 2 || !strings.Contains(got, "Read mock.go") || strings.Contains(got, "finished task") {
		t.Fatal(got)
	}
	for i := range 20 {
		last.Tools.Items = append(last.Tools.Items, &ToolCallItem{Kind: "command", Summary: strings.Repeat("x", 480+i)})
	}
	got = handoffExcerpt(th, handoffBudget)
	if !strings.Contains(got, "[plan failed] check limits") || !strings.Contains(got, "[plan in_progress] try again") {
		t.Error("newer tools displaced unresolved plan steps")
	}
}

func TestHandoffExtraHistory(t *testing.T) {
	th := sampleHandoff()
	th.Messages[1].Text = "old finding"
	th.Messages[2].Text = "head" + strings.Repeat("测", 5000) + "middle constraint" + strings.Repeat("试", 5000) + "tail"
	for range 6 {
		th.Messages = append(th.Messages, &Message{Text: strings.Repeat("x", 7000)})
	}
	h := (&App{}).makeHandoff(th, handoffContinue, ProviderCodex, "", "", true)
	for _, s := range []string{"old finding", "middle constraint"} {
		if !strings.Contains(h.snapshot, s) || strings.Contains(h.context, s) {
			t.Errorf("expected %q only in additional history", s)
		}
	}
	for _, s := range []string{"initial goal", "head", "tail", "fixture.go", "todo item", "go test"} {
		if !strings.Contains(h.context, s) || strings.Contains(h.snapshot, s) {
			t.Errorf("expected %q only in prompt", s)
		}
	}
	if !utf8.ValidString(h.snapshot) || utf8.RuneCountInString(h.snapshot) > 180000 {
		t.Fatal("invalid extended history")
	}
	th.Messages[1].Text = strings.Repeat("旧", 400000)
	h = (&App{}).makeHandoff(th, handoffContinue, ProviderCodex, "", "", true)
	if !utf8.ValidString(h.snapshot) || utf8.RuneCountInString(h.snapshot) > 180000 || !strings.Contains(h.snapshot, "middle constraint") {
		t.Fatal("large old reply displaced the latest user constraint")
	}
}

func TestHandoffProgress(t *testing.T) {
	th := sampleHandoff()
	m := th.Messages[3]
	progress := "Checking the mock fixture."
	m.Text = progress + "\n\nFinal conclusion"
	m.Tools.Items[0].textOffset = len(progress)
	h := (&App{}).makeHandoff(th, handoffContinue, ProviderCodex, "", "", true)
	if strings.Contains(h.context, progress) || !strings.Contains(h.context, "Final conclusion") ||
		!strings.Contains(h.snapshot, progress) || strings.Contains(h.snapshot, "Final conclusion") {
		t.Fatalf("unexpected split %q / %q", h.context, h.snapshot)
	}
	m.Text = "Keep this decision intact"
	m.Tools.Items[0].textOffset = 4
	if !strings.Contains(handoffExcerpt(th, handoffBudget), m.Text) {
		t.Fatal("split an uninterrupted paragraph")
	}
	m.Text = "Use the offline fixture.\n\n" + progress + "\n\nFinal conclusion"
	m.Tools.Items[0].textOffset = strings.Index(m.Text, "\n\nFinal")
	if !strings.Contains(handoffExcerpt(th, handoffBudget), "Use the offline fixture.") {
		t.Fatal("lost a decision from an earlier paragraph")
	}
	for _, finding := range []string{"Running the mock tests failed.", "我先检查了配置，发现缺少重试限制。"} {
		m.Text = finding + "\n\nFinal conclusion"
		m.Tools.Items[0].textOffset = len(finding)
		if !strings.Contains(handoffExcerpt(th, handoffBudget), finding) {
			t.Errorf("lost finding %q", finding)
		}
	}
	m.Text = "我先检查一下。\n\n已完成。"
	m.Tools.Items[0].textOffset = len("我先检查一下。")
	if got := handoffExcerpt(th, handoffBudget); strings.Contains(got, "我先检查") || !strings.Contains(got, "已完成。") {
		t.Fatal(got)
	}
}

func TestHandoffGeneratedNotesAndOutcomes(t *testing.T) {
	a, _ := newHeadlessApp(false, "zh-Hans")
	defer a.Close()
	src := a.activeThread()
	src.Messages, src.Status = sampleHandoff().Messages, StatusReady
	a.openHandoff(src, handoffContinue)
	f := a.handoff
	h, note := a.handoffRequest(f)
	if strings.Contains(h.prompt(note), note) {
		t.Error("sent button label as an instruction")
	}
	f.note.Set(note)
	explicit, text := a.handoffRequest(f)
	if !strings.HasSuffix(explicit.prompt(text), note) {
		t.Error("lost user-authored note matching button label")
	}
	dst := a.startHandoff(a.focusedPane(), src, h, note)
	// A startup retry reuses the handoff without inserting another switch marker.
	a.dispatchQueuedMessage(a.activeTab(), dst, QueuedMessage{Text: note, handoff: h})
	if strings.Contains(handoffExcerpt(dst, handoffBudget), "[user] "+note) {
		t.Fatal("retry promoted the generated note to a user instruction")
	}
	dst.Branch, dst.Files = "", nil
	dst.Messages = append(dst.Messages[:1], &Message{Text: "confirmed result"},
		&Message{Text: "partial result", outcome: agent.TurnInterrupted},
		&Message{Text: "cancelled result", outcome: agent.TurnCancelled},
		&Message{Text: "startup error", outcome: agent.TurnFailed})
	restored := NewApp()
	restored.DisableLiveTerminal()
	defer restored.Close()
	restored.ApplyPreferences("", config.Preferences{Onboarded: true, Threads: []config.SavedThread{{
		ID: "mock", Workspace: "quick", Provider: "codex", HandoffGoal: dst.HandoffGoal, Messages: buildSavedMessages(dst),
	}}})
	for _, th := range []*Thread{dst, restored.threadByID("mock")} {
		got := handoffExcerpt(th, handoffBudget)
		if strings.Contains(got, note) || strings.Contains(got, "startup error") || handoffGoal(th) != h.goal ||
			!strings.Contains(got, "[assistant interrupted] partial result") || !strings.Contains(got, "[assistant cancelled] cancelled result") {
			t.Errorf("incorrect handoff %q, goal %q", got, handoffGoal(th))
		}
		if !strings.Contains(handoffExcerpt(th, 110), "confirmed result") {
			t.Error("partial reply displaced latest completed answer")
		}
	}
}

func TestHandoffReviewAndVerify(t *testing.T) {
	th := sampleHandoff()
	changes := []git.FileChange{{Path: "fixture.go", ChangeKind: "M", OldContent: "before\n", NewContent: "after\n"}, {Path: ".env", ChangeKind: "A", NewContent: "not-for-export"}}
	patch := handoffPatch(changes)
	if !strings.Contains(patch, "-before") || !strings.Contains(patch, "+after") || strings.Contains(patch, "not-for-export") {
		t.Fatalf("bad patch %s", patch)
	}
	for _, kind := range []handoffKind{handoffReview, handoffVerify} {
		input := (&App{}).makeHandoff(th, kind, ProviderCodex, handoffGoal(th), patch, false)
		prompt := input.prompt("check edge case")
		if !strings.Contains(prompt, "initial goal") || !strings.Contains(prompt, "recent correction") || !strings.HasSuffix(prompt, "check edge case") {
			t.Errorf("missing goal or instructions: %q", prompt)
		}
		if strings.Contains(prompt, "last answer") || strings.Contains(prompt, "todo item") {
			t.Errorf("biased independent request: %q", prompt)
		}
		if strings.Contains(prompt, "+after") != (kind == handoffReview) {
			t.Errorf("wrong diff for %v", kind)
		}
		if kind == handoffReview && input.mode != agent.ModeCodexReadOnly {
			t.Fatalf("unsafe mode %s", input.mode)
		}
	}
}

func TestHandoffUsesCustomTitle(t *testing.T) {
	a, _ := newHeadlessApp(false, "en")
	defer a.Close()
	src := a.activeThread()
	src.Status, src.Messages = StatusReady, nil
	src.Title, src.CustomTitle = "Generated title", "Retry limits"
	if got := handoffGoal(src); got != src.CustomTitle {
		t.Errorf("fallback goal = %q, want %q", got, src.CustomTitle)
	}
	h := a.makeHandoff(src, handoffVerify, ProviderCodex, handoffGoal(src), "", false)
	dst := a.startHandoff(a.focusedPane(), src, h, "Check retries")
	if dst == nil || !strings.HasSuffix(dst.displayTitle(), src.CustomTitle) {
		t.Fatal("verification chat lost the custom title")
	}
}

func TestHandoffSwitchAndResume(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	runner := &featureCaptureRunner{}
	a.Runner = runner
	src := a.activeThread()
	id := src.ID
	*src = *sampleHandoff()
	src.ID = id
	src.Workspace = WorkspaceQuick
	src.Queue = nil
	src.Mode = agent.ModeClaudeBypass
	src.ForkPending = true
	src.ContextWindowID = "old"
	src.ServiceTier = "fast"
	src.AvailableCommands = []agent.SlashCommand{{Name: "old"}}
	tab := a.activeTab()
	tab.ComposerInput = "continue now"
	a.stageSwitch(tab, src, ProviderCodex, "example-model", "high")
	if src.Provider != ProviderClaude || src.SessionID != "example-session" || len(runner.reqs) > 0 {
		t.Fatal("switched before sending")
	}
	src.Status = StatusWaiting
	a.sendMessageInTab(a.focusedPane(), tab)
	if tab.ComposerInput == "" || src.Provider != ProviderClaude || len(runner.reqs) > 0 {
		t.Fatal("should keep draft until idle")
	}
	src.Status = StatusReady
	a.sendMessageInTab(a.focusedPane(), tab)
	if src.RunHandle == nil {
		t.Fatal("missing run")
	}
	<-src.RunHandle.Done()
	tester.Frame()
	if len(runner.reqs) != 1 {
		t.Fatal("expected exactly one request")
	}
	req := runner.reqs[0]
	if req.SessionCacheGeneration == "" || req.SessionID != "" || req.ForkSession || req.Provider != agent.ProviderCodex || req.ThreadID != id || req.Model != "example-model" || req.Effort != "high" || req.Mode != agent.ModeCodexWorkspaceWrite || req.ContextWindow != "" || req.ServiceTier != "" {
		t.Fatalf("wrong new session %+v", req)
	}
	if !strings.Contains(req.Prompt, "initial goal") || !strings.HasSuffix(req.Prompt, "continue now") {
		t.Fatal(req.Prompt)
	}
	if len(src.Messages) != 6 || src.Messages[4].Text != "continue now" || strings.Contains(strings.Join(src.TerminalLogs, " "), "initial goal") {
		t.Fatal("visible transcript includes hidden prompt")
	}
	saved := buildSavedMessages(src)
	if saved[4].HandoffFrom != "claude" || saved[4].HandoffTo != "codex" {
		t.Fatal("missing switch divider")
	}
	tab.ComposerInput = "follow up"
	a.sendMessageInTab(a.focusedPane(), tab)
	<-src.RunHandle.Done()
	tester.Frame()
	if len(runner.reqs) != 2 || runner.reqs[1].SessionCacheGeneration != req.SessionCacheGeneration || runner.reqs[1].Prompt != "follow up" || runner.reqs[1].SessionID != "sess-captured-1" {
		t.Fatal("unexpected resume", runner.reqs)
	}
}

func TestHandoffNewChat(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	runner := &featureCaptureRunner{}
	a.Runner = runner
	src := a.activeThread()
	src.IsDemo = false
	src.WorktreePath = t.TempDir()
	src.Status = StatusReady
	src.Messages = sampleHandoff().Messages
	src.Messages[1].Text = strings.Repeat("a", 5000) + "missing detail" + strings.Repeat("b", 5000)
	src.SessionID = "original"
	src.Files = nil
	src.Workspace = WorkspaceMainRepo
	original := a.activeTab()
	original.ComposerInput = "keep draft"
	h := a.makeHandoff(src, handoffContinue, ProviderCodex, "", "", true)
	dst := a.startHandoff(a.focusedPane(), src, h, "next action")
	if dst == nil || dst == src || dst != a.activeThread() || dst.WorktreePath != src.WorktreePath || !dst.isMainRepo() || dst.HandoffSource != src.ID {
		t.Fatal("wrong target")
	}
	<-dst.RunHandle.Done()
	tester.Frame()
	if len(runner.reqs) != 1 || runner.reqs[0].SessionID != "" || src.SessionID != "original" || src.Provider != ProviderClaude {
		t.Fatal("expected separate sessions")
	}
	req := runner.reqs[0]
	if req.Prompt != h.prompt("next action") || req.HandoffSnapshot != h.snapshot || !strings.Contains(req.HandoffSnapshot, "missing detail") || strings.Contains(req.HandoffSnapshot, "initial goal") {
		t.Fatal("outgoing context does not match the preview and its supplemental history")
	}
	if next := handoffExcerpt(dst, handoffBudget); !strings.Contains(next, "initial goal") || !strings.Contains(next, "next action") {
		t.Errorf("second handoff lost the task: %s", next)
	}
	a.returnHandoff(a.focusedPane(), dst, "review findings")
	if a.activeThread() != src || !strings.HasPrefix(original.ComposerInput, "keep draft") || !strings.Contains(original.ComposerInput, "review findings") || len(runner.reqs) != 1 {
		t.Fatal("must append to original draft only", original.ComposerInput)
	}
}

func TestHandoffUI(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			a := NewApp()
			a.DisableLiveTerminal()
			defer a.Close()
			a.LocaleOverride = locale
			a.ThemeMode = 1
			if locale == "zh-Hans" {
				a.ThemeMode = 2
			}
			th := a.activeThread()
			th.Status = StatusReady
			th.Title = "Limit HTTP retries"
			th.Branch = "fix/retry-limit"
			th.Messages = []*Message{
				{ID: "ask", IsUser: true, Text: "Retry 5xx responses up to three total attempts."},
				{ID: "progress", Text: "I added a retry loop to the HTTP client."},
				{ID: "follow", IsUser: true, Text: "Return 4xx responses immediately."},
				{ID: "answer", Text: "The 4xx case is handled. Continuous failure still needs a test."},
			}
			if locale == "zh-Hans" {
				th.Title = "限制 HTTP 请求次数"
				th.Messages[0].Text = "仅在收到 5xx 时重试，含首次请求最多 3 次。"
				th.Messages[1].Text = "已为 HTTP 客户端加上重试逻辑。"
				th.Messages[2].Text = "收到 4xx 时直接返回。"
				th.Messages[3].Text = "已处理 4xx 的情况。还需要为连续失败的场景补充测试。"
			}
			th.Files = []*DiffFile{newDiffFile("retry.go", "client/retry.go", "M", "package client\n\nfunc fetch(send func() int) int {\n    return send()\n}\n",
				`package client

func fetch(send func() int) int {
    var code int
    for i := 0; i <= 3; i++ {
        code = send()
        if code < 500 || code >= 600 {
            break
        }
    }
    return code
}
`)}
			registerOfficialTestAgentPlugins(t, a, ProviderKimi)
			a.EnabledAgents = map[Provider]bool{ProviderClaude: true, ProviderCodex: true, ProviderKimi: true}
			tab := a.activeTab()
			draftText := "Check the request count for repeated 503 responses."
			if locale == "zh-Hans" {
				draftText = "连续收到 503 时，总共会发出几次请求？"
			}
			tab.ComposerInput = draftText
			tester := ui.NewTester(a.View, 1320, 840)
			tester.SetLocale(locale)
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatal(err)
				}
				tester.Advance(300 * time.Millisecond)
			}
			shot := func(name string) {
				if d := os.Getenv("MYCODE_SCREENSHOT_DIR"); d != "" {
					savePNG(t, filepath.Join(d, "handoff-"+name+"-"+locale+".png"), tester.Image())
				}
			}
			click("Claude ▾")
			click("Codex ›")
			shot("picker")
			menu, _ := tester.Find("Codex ›")
			draft, ok := tester.Find(draftText)
			if ok && menu.Y+menu.H > draft.Y {
				t.Error("picker obscures composer")
			}

			click(a.t("model.default"))
			if tab.pendingSwitch == nil || th.Provider != ProviderClaude {
				t.Fatal("switch must wait for send")
			}
			shot("staged")
			click(a.t("handoff.cancelSwitch"))
			if tab.pendingSwitch != nil || tab.ComposerInput != draftText {
				t.Fatal("lost draft")
			}
			click(a.t("handoff.open"))
			if locale == "zh-Hans" {
				a.handoff.note.Set("补充连续失败的测试，确认请求总数不超过 3 次。")
				tester.Frame()
			}
			shot("dialog")
			click(a.t("handoff.preview"))
			shot("preview")
			tester.Key(0, ui.KeyEscape)
			tester.Advance(300 * time.Millisecond)
			if a.activeThread() != th || len(a.Threads) != 3 {
				t.Fatal("cancel created a chat")
			}
			a.ShowDiff = true
			a.Sync()
			tester.Frame()
			tester.Advance(300 * time.Millisecond)
			click(a.t("handoff.review"))
			frameUntil(t, tester, "review patch", func() bool { return a.handoff != nil && strings.Contains(a.handoff.patch, "i <= 3") })
			if locale == "zh-Hans" {
				a.handoff.note.Set("重点检查循环边界和 4xx 的处理。")
				tester.Frame()
			}
			shot("review")
			click(a.t("handoff.verify"))
			click("Kimi")
			if locale == "zh-Hans" {
				a.handoff.note.Set("连续返回 503 时请求 3 次，返回 404 时只请求 1 次。请附测试命令和结果。")
				tester.Frame()
			}
			shot("verify")
			click(a.t("handoff.submitVerify"))
			if a.activeThread() == th || a.activeThread().HandoffSource != th.ID || a.activeThread().Provider != ProviderKimi || len(a.Threads) != 4 {
				t.Fatal("verify should run once in new tab")
			}
			shot("result")
		})
	}
}

func TestHandoffReviewRevalidation(t *testing.T) {
	dir := t.TempDir()
	initSynthGitRepo(t, dir, "main")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("first patch\n")
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	src := a.activeThread()
	src.WorktreePath = dir
	src.Workspace = WorkspaceMainRepo
	src.IsDemo = false
	src.Status = StatusReady
	src.Messages = sampleHandoff().Messages
	src.Files = []*DiffFile{newDiffFile("README.md", "README.md", "M", "# Sample\n", "first patch\n")}
	runner := &featureCaptureRunner{}
	a.Runner = runner
	a.openHandoff(src, handoffReview)
	f := a.handoff
	frameUntil(t, tester, "read diff", func() bool { return !f.loading })
	if !strings.Contains(f.patch, "+first patch") {
		t.Fatalf("missing file %s", f.patch)
	}
	write("second patch\n")
	a.submitHandoff(f)
	frameUntil(t, tester, "revalidate", func() bool { return !f.loading })
	if a.activeThread() != src || len(runner.reqs) > 0 || !strings.Contains(f.patch, "+second patch") {
		t.Fatalf("diff was not refreshed safely %q", f.patch)
	}
	a.submitHandoff(f)
	f.target = ProviderKimi
	frameUntil(t, tester, "changed recipient", func() bool { return !f.loading })
	if a.activeThread() != src {
		t.Fatal("sent to a different recipient after the click")
	}
	f.target = ProviderCodex
	a.submitHandoff(f)
	a.submitHandoff(f)
	frameUntil(t, tester, "finish", func() bool { return a.activeThread() != src && a.activeThread().Status == StatusReady })
	if len(runner.reqs) != 1 || !strings.Contains(runner.reqs[0].Prompt, "+second patch") || strings.Contains(runner.reqs[0].Prompt, "first patch") || strings.Contains(runner.reqs[0].Prompt, "last answer") || runner.reqs[0].Mode != agent.ModeCodexReadOnly {
		t.Fatal("wrong review payload", runner.reqs)
	}
}

func TestHandoffStartupRetry(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	src := a.activeThread()
	src.IsDemo = false
	src.Status = StatusReady
	src.Workspace = WorkspaceQuick
	src.Messages = sampleHandoff().Messages
	tab := a.activeTab()
	tab.ComposerInput = "next step"
	tab.Attachments = []Attachment{{Name: "fixture.txt", Path: "/tmp/synthetic-fixture.txt"}}
	var failed agent.RunRequest
	a.Runner = zcodeTestRunnerFunc(func(_ context.Context, req agent.RunRequest, _ func(agent.Event)) (*agent.RunHandle, error) {
		failed = req
		return nil, errors.New("synthetic startup failure")
	})
	a.stageSwitch(tab, src, ProviderCodex, "", "")
	a.sendMessageInTab(a.focusedPane(), tab)
	<-src.RunHandle.Done()
	tester.Frame()
	if src.RunHandle != nil || !strings.Contains(failed.Prompt, "initial goal") {
		t.Fatal("missing initial request")
	}
	runner := &featureCaptureRunner{}
	a.Runner = runner
	a.retryLastPrompt(a.focusedPane(), tab, src)
	<-src.RunHandle.Done()
	tester.Frame()
	if len(runner.reqs) != 1 || runner.reqs[0].Prompt != failed.Prompt || len(runner.reqs[0].Files) != 1 {
		t.Fatal("retry lost context or attachments")
	}
	if src.Messages[len(src.Messages)-2].HandoffFrom != "" {
		t.Fatal("repeated the switch on retry")
	}
}

func TestHandoffReviewScope(t *testing.T) {
	th := sampleHandoff()
	added := handoffPatch([]git.FileChange{{Path: "added.go", ChangeKind: "A", NewContent: "new line\n"}})
	if !strings.Contains(added, "+new line") {
		t.Fatal("no diff for added file")
	}
	test := (&App{}).makeHandoff(th, handoffReview, ProviderCodex, "review goal", added, false)
	if strings.Contains(test.context, "fixture.go") {
		t.Error("review includes unrelated path")
	}
	th.Messages = append(th.Messages, &Message{IsUser: true, Text: "updated request"})
	if test.matches(th) {
		t.Fatal("stale context accepted")
	}
	th.Messages[3].Tools.Items = append(th.Messages[3].Tools.Items, &ToolCallItem{Kind: "command", Label: "raw shell argument", Target: "raw shell argument", command: "raw shell argument"})
	if strings.Contains(handoffExcerpt(th, 36000), "raw shell argument") {
		t.Error("included raw shell arguments")
	}
}

func TestHandoffMenuAndDialogCompact(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.LocaleOverride = "zh-Hans"
	th := a.activeThread()
	th.Status = StatusReady
	th.Messages = sampleHandoff().Messages
	tester := ui.NewTester(a.View, 880, 580)
	tester.SetLocale("zh-Hans")
	selectLabel := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
		tester.Advance(250 * time.Millisecond)
	}
	selectLabel("Claude ▾")
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "handoff-small-picker.png"), tester.Image())
	}
	selectLabel("Codex ›")
	selectLabel(a.t("model.default"))
	selectLabel(a.t("handoff.preview"))
	tester.Key(0, ui.KeyEscape)
	tester.Advance(250 * time.Millisecond)
	selectLabel(a.t("handoff.cancelSwitch"))
	selectLabel(a.t("handoff.open"))
	selectLabel(a.t("handoff.history"))
	selectLabel(a.t("handoff.preview"))
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "handoff-small-preview.png"), tester.Image())
	}
	selectLabel(a.t("handoff.submit"))
	if a.activeThread() == th || a.activeThread().HandoffSource != th.ID {
		t.Fatal("missing new conversation")
	}
}

func TestPendingSwitchSpeed(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	th, tab := a.activeThread(), a.activeTab()
	th.Status = StatusReady
	th.ServiceTier = "fast"
	a.ProviderModels[ProviderCodex] = []agent.ModelChoice{{Label: "mock", ServiceTiers: []agent.ServiceTier{{ID: "default"}, {ID: "priority"}}}}
	a.stageSwitch(tab, th, ProviderCodex, "", "")
	a.Sync()
	tester.Frame()
	if err := tester.Click("Codex ▾"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Fast"); err != nil {
		t.Fatal(err)
	}
	if th.ServiceTier != "fast" {
		t.Fatal("pending choice modified the original thread")
	}
	a.switchAgent(th, tab.pendingSwitch)
	if th.ServiceTier != "priority" {
		t.Fatal("did not apply the receiving agent's speed")
	}
}

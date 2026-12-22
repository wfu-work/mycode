package mycodeui

import (
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"

	"github.com/egoist/mygo/ui"
)

func TestGitHubCommandActivity(t *testing.T) {
	for _, tc := range []struct {
		locale, heading, search, ran, exit string
		dark                               bool
	}{
		{"zh-Hans", "已搜索 GitHub 议题 · 已运行 2 条命令", "已搜索 GitHub 议题“活动标题” · demo/app", "已运行", "退出码 0", false},
		{"zh-Hans", "已搜索 GitHub 议题 · 已运行 2 条命令", "已搜索 GitHub 议题“活动标题” · demo/app", "已运行", "退出码 0", true},
		{"en", "Searched GitHub issues · ran 2 commands", "Searched GitHub issues for “活动标题” · demo/app", "Ran", "exit 0", true},
		{"en", "Searched GitHub issues · ran 2 commands", "Searched GitHub issues for “活动标题” · demo/app", "Ran", "exit 0", false},
	} {
		theme := "light"
		if tc.dark {
			theme = "dark"
		}
		t.Run(tc.locale+"-"+theme, func(t *testing.T) {
			a, tester := newHeadlessAppWithMode(tc.dark, tc.locale, config.ThinkingDisplayConcise)
			defer a.Close()
			a.ShowDiff = false
			th := a.activeThread()
			m := &Message{ID: "issue-search", ThinkingLive: true}
			th.Status, th.Provider = StatusRunning, ProviderCodex
			th.Messages = []*Message{{ID: "ask", IsUser: true, Text: "检查活动标题的展示方式。"}, m}
			a.Sync()
			emit := func(ev agent.Event) { a.applyAgentEvent(th, m, ev, nil, false) }
			const name = "codex_apps / github.search_issues"
			const args = `{"query":"repo:demo/app repo:demo/app 活动标题"}`
			emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "issues", ToolAction: agent.ToolActionMCP, ToolKind: "mcp", ToolTarget: name + " · repo:demo/app 活动标题", ToolDetail: args})
			cmds := []string{"cd mycode; rg -n '活动标题|活动记录|正在运行' internal/ui", "cd mycode; export CGO_ENABLED=0; rg -n 'func .*Activity' internal/core"}
			code := 0
			for _, cmd := range cmds {
				emit(agent.Event{Kind: agent.EventToolEnd, ToolID: cmd, ToolAction: agent.ToolActionCommand, ToolKind: "command", ToolCommand: cmd, ToolTarget: cmd, ToolDetail: "output for " + cmd, ToolExitCode: &code})
			}
			// The answered question in the transcript follows this group at the same text offset.
			card := newQuestionCardState([]agent.QuestionItem{{Prompt: "优先优化哪一项？"}}, true)
			card.ID, card.toolIndex, card.Submitted, card.Collapsed = "scope", len(m.Tools.Items), true, true
			card.Answers[0].OtherText = "活动标题"
			m.LiveQuestions = []*QuestionCardState{card}
			emit(agent.Event{Kind: agent.EventText, Text: "找到了活动标题的渲染逻辑。"})
			emit(agent.Event{Kind: agent.EventTurnCompleted})
			emit(agent.Event{Kind: agent.EventDone})
			tester.Advance(300 * time.Millisecond)
			snapshot := func(state string) {
				if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
					tester.MoveTo(ui.Point{X: 10, Y: 10})
					tester.Advance(260 * time.Millisecond)
					img := tester.Image()
					savePNG(t, filepath.Join(dir, "github-"+tc.locale+"-"+theme+"-"+state+".png"), img.SubImage(image.Rect(348, 85, 1200, 503)))
				}
			}
			snapshot("closed")
			if !tester.HasExactText(tc.heading) || tester.HasText(cmds[0]) || tester.HasText("demo/app") || toolGroupIcon(m.Tools.Items) != icons.github {
				t.Fatalf("expected one compact GitHub and command header: %v", tester.Texts())
			}
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatalf("%v: %v", err, tester.Texts())
				}
				tester.Advance(300 * time.Millisecond)
			}
			click(tc.heading)
			snapshot("open")
			if !tester.HasExactText(tc.search) || !tester.HasExactText(cmds[0]) || !tester.HasExactText(cmds[1]) || tester.HasText(tc.exit) || tester.HasText(name) {
				t.Fatalf("expected three readable rows without diagnostics: %v", tester.Texts())
			}
			click(tc.search)
			if !tester.HasText(name) || !tester.HasExactText(args) {
				t.Fatalf("missing tool identity or original arguments: %v", tester.Texts())
			}
			click(tc.search)
			click(tc.ran + " " + cmds[0])
			snapshot("detail")
			if !tester.HasExactText(tc.exit) || !tester.HasExactText("$ "+cmds[0]) || !tester.HasExactText("output for "+cmds[0]) || tester.HasText("output for "+cmds[1]) {
				t.Fatalf("incorrect command details: %v", tester.Texts())
			}
		})
	}
}

func TestGitHubActivityStates(t *testing.T) {
	a, _ := newHeadlessApp(false, "zh-Hans")
	defer a.Close()
	item := &ToolCallItem{Kind: "mcp", Action: agent.ToolActionMCP, Label: "MCP codex_apps / github.search_issues", Running: true}
	group := &ToolCallGroup{Items: []*ToolCallItem{item}}
	if got := a.localizedToolGroupLabel(group); got != "正在搜索 GitHub 议题" {
		t.Fatal(got)
	}
	item.Running, item.Failed = false, true
	if got := a.localizedToolGroupLabel(group); got != "GitHub 议题搜索 · 失败 1 次" {
		t.Fatal(got)
	}
	item.Failed = false
	item.Meta = "stopped"
	if got := a.localizedToolGroupLabel(group); got != "GitHub 议题搜索 · 中断 1 次" {
		t.Fatal(got)
	}
	item.Meta = "done"
	item.Target = "codex_apps / github.search_issues · repo:demo/app"
	if got := a.resolveToolDisplay(item).AccessibleLabel; got != "已搜索 GitHub 议题 · demo/app" {
		t.Fatal(got)
	}
	if _, name := detectInvokedMCPFromTool(item); name != "codex_apps / github.search_issues" {
		t.Fatalf("query leaked into extension name: %q", name)
	}
	group.Items = append(group.Items, &ToolCallItem{Action: agent.ToolActionMCP, Target: "other / search_issues"})
	if got := a.localizedToolGroupLabel(group); got != "已搜索 GitHub 议题、已使用 1 个工具" || toolGroupIcon(group.Items) != icons.workTools {
		t.Fatal(got)
	}
}

package mycodeui

import (
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
)

func TestSingleCommandDurationAndDirectCard(t *testing.T) {
	for _, tc := range []struct {
		locale, running, finished, failed, okBadge, failBadge string
	}{
		{"zh-Hans", "正在运行命令", "命令已在 1s 内运行完成", "命令运行失败（退出码 1）", "✓ 成功", "✕ 退出码 1"},
		{"en", "Running command", "Command finished in 1s", "Command failed (exit 1)", "✓ Succeeded", "✕ exit 1"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			app, tester := newHeadlessAppWithMode(false, tc.locale, config.ThinkingDisplayConcise)
			defer app.Close()
			app.ShowDiff = false
			th := app.activeThread()
			m := &Message{ID: "single-cmd", ThinkingLive: true}
			th.Messages = []*Message{m}
			th.Status = StatusRunning
			app.Sync()
			emit := func(ev agent.Event) { app.applyAgentEvent(th, m, ev, nil, false) }

			prose := "我会先检查构建与测试状态。"
			if tc.locale == "en" {
				prose = "I’ll check the build and test status first."
			}
			const cmd = "export CGO_ENABLED=0; go test ./internal/ui"
			emit(agent.Event{Kind: agent.EventText, Text: prose})
			emit(agent.Event{Kind: agent.EventToolStart, ToolID: "c1", ToolKind: "command", ToolAction: agent.ToolActionCommand, ToolCommand: cmd, ToolTarget: cmd, ToolLabel: cmd})
			tester.Advance(300 * time.Millisecond)

			if !tester.HasExactText(tc.running) {
				t.Fatalf("expected live single-command header %q, got %v", tc.running, tester.Texts())
			}

			zero := 0
			emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "c1", ToolMeta: "1s", ToolDetail: "ok mycode/internal/ui 0.8s", ToolExitCode: &zero})
			emit(agent.Event{Kind: agent.EventDone})
			tester.Advance(300 * time.Millisecond)

			// Collapsed single-command group shows duration directly without prose duplication.
			if !tester.HasExactText(tc.finished) {
				t.Fatalf("expected finished header %q, got %v", tc.finished, tester.Texts())
			}
			if tester.HasExactText("已使用 1 个工具") || tester.HasExactText("Used 1 tool") {
				t.Fatalf("unexpected nested wrapper stats line: %v", tester.Texts())
			}
			if tester.HasExactText("$ " + cmd) {
				t.Fatalf("expected collapsed single-command card before click: %v", tester.Texts())
			}

			// One click expands straight into the Shell card with no extra nesting layer.
			if err := tester.Click(tc.finished); err != nil {
				t.Fatalf("click %q: %v", tc.finished, err)
			}
			tester.Advance(300 * time.Millisecond)
			for _, want := range []string{"Shell", "$ " + cmd, "ok mycode/internal/ui 0.8s", tc.okBadge} {
				if !tester.HasExactText(want) {
					t.Fatalf("missing direct Shell card element %q in %v", want, tester.Texts())
				}
			}

			// Clicking again collapses cleanly.
			if err := tester.Click(tc.finished); err != nil {
				t.Fatalf("collapse %q: %v", tc.finished, err)
			}
			tester.Advance(300 * time.Millisecond)
			if tester.HasExactText("$ " + cmd) {
				t.Fatalf("direct Shell card did not collapse: %v", tester.Texts())
			}

			// Failure state renders failure header + exit code badge directly.
			failCode := 1
			m2 := &Message{ID: "single-fail", ThinkingLive: true}
			th.Messages = []*Message{m2}
			th.Status = StatusRunning
			app.Sync()
			emit2 := func(ev agent.Event) { app.applyAgentEvent(th, m2, ev, nil, false) }
			emit2(agent.Event{Kind: agent.EventText, Text: prose})
			emit2(agent.Event{Kind: agent.EventToolStart, ToolID: "f1", ToolKind: "command", ToolAction: agent.ToolActionCommand, ToolCommand: "go test ./billing", ToolTarget: "go test ./billing"})
			emit2(agent.Event{Kind: agent.EventToolEnd, ToolID: "f1", ToolError: true, ToolExitCode: &failCode, ToolDetail: "FAIL billing"})
			emit2(agent.Event{Kind: agent.EventDone})
			tester.Advance(300 * time.Millisecond)
			if !tester.HasExactText(tc.failed) {
				t.Fatalf("expected failure header %q, got %v", tc.failed, tester.Texts())
			}
			if err := tester.Click(tc.failed); err != nil {
				t.Fatalf("click failure header: %v", err)
			}
			tester.Advance(300 * time.Millisecond)
			if !tester.HasExactText(tc.failBadge) || !tester.HasExactText("FAIL billing") {
				t.Fatalf("missing failure card details: %v", tester.Texts())
			}
		})
	}
}

func TestSingleCommandWithoutStart(t *testing.T) {
	for _, tc := range []struct{ name, meta, header string }{
		{"unknown duration", "", "Ran 1 command"},
		{"reported duration", "7s", "Command finished in 7s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tester := newHeadlessApp(false, "en")
			defer a.Close()
			th := a.activeThread()
			msg := &Message{ID: "replayed-command", ThinkingLive: true}
			th.Messages = []*Message{msg}
			for _, ev := range []agent.Event{
				{Kind: agent.EventText, Text: "Checking the sample."},
				{Kind: agent.EventToolEnd, ToolID: "check", ToolKind: "command", ToolLabel: "Run sample", ToolMeta: tc.meta},
				{Kind: agent.EventDone},
			} {
				a.applyAgentEvent(th, msg, ev, nil, false)
			}
			tester.Frame()
			if err := tester.Click(tc.header); err != nil {
				t.Fatal(err)
			}
			tester.Advance(300 * time.Millisecond)
			if !tester.HasExactText("$ sample") {
				t.Fatal("the Shell card should recover the command from a legacy label")
			}
		})
	}
}

func TestMultiCommandRuleClassificationWithoutWrapper(t *testing.T) {
	t.Run("visual-and-commands-flat-rail", func(t *testing.T) {
		app, tester := newHeadlessAppWithMode(false, "zh-Hans", config.ThinkingDisplayConcise)
		defer app.Close()
		app.ShowDiff = false
		th := app.activeThread()
		m := &Message{ID: "visual-batch", ThinkingLive: true}
		th.Messages = []*Message{m}
		th.Status = StatusRunning
		app.Sync()
		emit := func(ev agent.Event) { app.applyAgentEvent(th, m, ev, nil, false) }

		emit(agent.Event{Kind: agent.EventText, Text: "我先生成阶段对比可视化预览。"})
		zero := 0
		cmds := []struct {
			id, cmd, meta string
		}{
			{"c1", "export CGO_ENABLED=0; ls -la", "1s"},
			{"c2", "cat docs/plan.md", "1s"},
			{"c3", "python3 /Users/wfu/.codex/plugins/cache/openai-bundled/visualize/1.1.0/skills/visualize/render.py", "10s"},
			{"c4", "rg -n 'summary' internal/ui", "1s"},
			{"c5", "ls -la dist", "1s"},
		}
		for _, c := range cmds {
			emit(agent.Event{Kind: agent.EventToolEnd, ToolID: c.id, ToolKind: "command", ToolAction: agent.ToolActionCommand, ToolCommand: c.cmd, ToolTarget: c.cmd, ToolMeta: c.meta, ToolExitCode: &zero})
		}
		emit(agent.Event{Kind: agent.EventDone})
		tester.Advance(300 * time.Millisecond)

		const wantHdr = "已更新可视化内容，执行了 5 条命令"
		if !tester.HasExactText(wantHdr) {
			t.Fatalf("expected classified visual header %q, got %v", wantHdr, tester.Texts())
		}
		if toolGroupIcon(m.Tools.Items) != icons.workVisual {
			t.Fatal("expected workVisual icon for visualization-led command group")
		}
		if err := tester.Click(wantHdr); err != nil {
			t.Fatalf("click %q: %v", wantHdr, err)
		}
		tester.Advance(300 * time.Millisecond)
		if !tester.HasExactText("已在 10s 内运行") {
			t.Fatalf("expected slow command duration verb in flat rail: %v", tester.Texts())
		}
		if tester.HasExactText("运行了命令 · 5 项") {
			t.Fatalf("unexpected extra cluster wrapper inside rail: %v", tester.Texts())
		}
	})

	t.Run("no-prose-wrapper-for-reasoning-plus-mcp", func(t *testing.T) {
		app, tester := newHeadlessAppWithMode(false, "zh-Hans", config.ThinkingDisplayConcise)
		defer app.Close()
		app.ShowDiff = false
		th := app.activeThread()
		m := &Message{ID: "mcp-flat", ThinkingLive: true}
		th.Messages = []*Message{m}
		th.Status = StatusRunning
		app.Sync()
		emit := func(ev agent.Event) { app.applyAgentEvent(th, m, ev, nil, false) }

		const prose = "先验证当前工作区的完整测试与检查，确认无误后再提交。"
		emit(agent.Event{Kind: agent.EventText, Text: prose})
		emit(agent.Event{Kind: agent.EventThinking, Text: "Local verification commands passed successfully."})
		emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "m1", ToolKind: "mcp", ToolAction: agent.ToolActionMCP, ToolTarget: "mcp_agy-fast_fast_run_checks", ToolMeta: "7.3s"})
		emit(agent.Event{Kind: agent.EventDone})
		tester.Advance(300 * time.Millisecond)

		// The prose itself appears once in markdown, never duplicated as an extra stage header.
		if !tester.HasExactText("已使用 1 个工具") {
			t.Fatalf("expected direct flat group header '已使用 1 个工具', got %v", tester.Texts())
		}
		if err := tester.Click("已使用 1 个工具"); err != nil {
			t.Fatalf("click flat header: %v", err)
		}
		tester.Advance(300 * time.Millisecond)
		if !tester.HasText("mcp_agy-fast_fast_run_checks") {
			t.Fatalf("expected MCP tool row directly inside rail: %v", tester.Texts())
		}
	})

	t.Run("rule-categories", func(t *testing.T) {
		zh, _ := newHeadlessApp(false, "zh-Hans")
		defer zh.Close()
		en, _ := newHeadlessApp(false, "en")
		defer en.Close()

		mkCmds := func(cmds ...string) *ToolCallGroup {
			g := &ToolCallGroup{}
			for i, c := range cmds {
				g.Items = append(g.Items, &ToolCallItem{
					ID:      string(rune('a' + i)),
					Kind:    "command",
					Action:  agent.ToolActionCommand,
					command: c,
					Target:  c,
					Meta:    "1s",
				})
			}
			return g
		}

		cases := []struct {
			name   string
			cmds   []string
			wantZH string
			wantEN string
		}{
			{
				name:   "git-read-only",
				cmds:   []string{"git status --short", "git diff --stat", "git log -3"},
				wantZH: "已检查 Git 状态，执行了 3 条命令",
				wantEN: "Checked Git status · 3 commands",
			},
			{
				name:   "test-and-build",
				cmds:   []string{"go vet ./...", "go test ./...", "make install-mac"},
				wantZH: "已完成构建安装与测试检查，执行了 3 条命令",
				wantEN: "Build & tests · 3 commands",
			},
			{
				name:   "inspect-only",
				cmds:   []string{"rg -n 'foo' internal", "ls -la cmd"},
				wantZH: "已查看项目与代码，执行了 2 条命令",
				wantEN: "Inspected workspace · 2 commands",
			},
			{
				name:   "unclassified-fallback",
				cmds:   []string{"custom-one", "custom-two"},
				wantZH: "已运行 2 条命令",
				wantEN: "Ran 2 commands",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				g := mkCmds(tc.cmds...)
				if got := zh.localizedToolGroupLabel(g); got != tc.wantZH {
					t.Errorf("zh-Hans: got %q, want %q", got, tc.wantZH)
				}
				if got := en.localizedToolGroupLabel(g); got != tc.wantEN {
					t.Errorf("en: got %q, want %q", got, tc.wantEN)
				}
			})
		}
	})
}

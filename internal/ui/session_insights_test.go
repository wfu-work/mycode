package mycodeui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"mycode/internal/agent"
	"mycode/internal/core"
)

func TestInsightHostsPreserveWorkspace(t *testing.T) {
	for _, host := range []string{"desktop", "headless"} {
		t.Run(host, func(t *testing.T) {
			runner := make(scriptedTaskRunner, 4)
			w := taskTestWorkspaceAt(t, host, runner, filepath.Join(t.TempDir(), "prefs.json"))
			ctx := t.Context()
			dir := filepath.Join(t.TempDir(), "work")
			initSynthGitRepo(t, dir, "main")
			model := "test-v1"
			src, err := w.CreateThread(ctx, core.CreateThreadInput{WorkspaceMode: "main", Provider: taskTestProvider, ModelID: &model, RepoPath: dir, Title: "Original"})
			if err != nil {
				t.Fatal(err)
			}
			_, _, events, unsubscribe := w.Bus().Subscribe(0)
			defer unsubscribe()
			send := func(prompt string) {
				m, err := w.SendMessage(ctx, src.ID, core.SendMessageInput{Text: prompt})
				if err != nil {
					t.Fatal(err)
				}
				turn := runner.next(t, prompt)
				turn.emit(agent.Event{Kind: agent.EventText, Text: "Decision: keep all original data."})
				turn.emit(agent.Event{Kind: agent.EventDone})
				turn.close()
				awaitTaskCompletion(t, events, src.ID, m.ID, "")
			}
			send("Initial task")
			read := func() core.InsightPage {
				p, err := core.SessionInsights(ctx, w, src.ID, core.InsightCommand{Action: "preview"})
				if err != nil || !p.Ready || !strings.Contains(p.Summary, "Initial task") {
					t.Fatal(err, p)
				}
				return p
			}
			p := read()
			send("Now add tests")
			open := func(rev string) (core.InsightPage, error) {
				return core.SessionInsights(ctx, w, src.ID, core.InsightCommand{Action: "continue", Revision: rev})
			}
			if _, err = open(p.Revision); !errors.Is(err, core.ErrPreviewChanged) {
				t.Fatal("accepted stale preview", err)
			}
			ready := read()
			creation, err := open(ready.Revision)
			if err != nil {
				t.Fatal(err)
			}
			dest, err := w.ThreadByID(creation.NewThread)
			if err != nil || len(runner) > 0 || len(dest.Messages) > 0 || dest.ID == src.ID || dest.Workspace != src.Workspace || dest.ModelID != model || dest.WorktreePath != src.WorktreePath || dest.Provider != src.Provider || dest.SessionID != "" || dest.HandoffSource != src.ID {
				t.Fatalf("unexpected new chat: %+v, err %v", dest, err)
			}
			if read().Revision != ready.Revision {
				t.Error("original changed")
			}
		})
	}
}

func TestInsightDialog(t *testing.T) {
	for _, loc := range []string{"zh-Hans", "en"} {
		t.Run(loc, func(t *testing.T) {
			a := NewApp()
			a.DisableLiveTerminal()
			defer a.Close()
			a.LocaleOverride = loc
			a.ThemeMode = 1
			if loc == "zh-Hans" {
				a.ThemeMode = 2
			}
			th := a.activeThread()
			th.Status = StatusReady
			tester := ui.NewTester(a.View, 1320, 860)
			tester.SetLocale(loc)
			frame := func(name string) {
				tester.Advance(300 * time.Millisecond)
				if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
					savePNG(t, filepath.Join(dir, name+"-"+loc+".png"), tester.Image())
				}
			}
			text := "Goal\nKeep messages available offline.\n\nDecisions and constraints\n• Store unfinished messages on this device.\n• Require confirmation before resending.\n\nLatest result\nThe recovery tests passed.\n\nOpen items to recheck\nTest reconnect on a Huawei device."
			if loc == "zh-Hans" {
				text = "原始目标\n优化手机端离线发送体验。\n\n关键决策与约束\n• 未发送的消息保存在本机。\n• 重发前需要用户确认。\n\n最近结果\n恢复测试已通过。\n\n待核实事项\n在华为手机上验证断线重连。"
			}
			f := &a.insights
			*f = insightDialog{open: f.open, source: th, profile: a.PrefsPath, tab: ui.NewSignal(0), scope: ui.NewSignal(0), text: ui.NewSignal(text), preview: core.InsightPage{Revision: "v", Summary: text, Ready: true, Characters: 12654, ContextUsed: 65536, ContextWindow: 82000, Planner: "codex"}}
			f.open.Set(true)
			a.markOverlays()
			frame("compact")
			f.text.Set("edit")
			tester.Advance(20 * time.Millisecond)
			if err := tester.Click(a.t("insight.restore")); err != nil || f.text.Peek() != text {
				t.Fatal("restore failed", err)
			}
			f.tab.Set(1)
			f.scope.Set(1)
			f.report = &core.ModelReport{Scope: "project", Sources: 4, Total: core.ModelStats{Completed: 15, Succeeded: 12, Stopped: 1, Failed: 2, Pending: 1, DurationMS: 675000, Timed: 14, Cost: 2.45, Priced: 12, Estimated: 4, Tokens: 96000, Metered: 15}, Models: []core.ModelStats{
				{Provider: "codex", Model: "GPT-5.4", Completed: 8, Succeeded: 7, Failed: 1, Pending: 1, DurationMS: 315000, Timed: 8, Cost: 1.42, Priced: 8, Estimated: 4, Tokens: 51000, Metered: 8},
				{Provider: "claude", Model: "Claude Sonnet", Completed: 4, Succeeded: 4, DurationMS: 225000, Timed: 4, Cost: 1.03, Priced: 4, Tokens: 32000, Metered: 4},
				{Provider: "local", Model: "Local model", Completed: 3, Succeeded: 1, Stopped: 1, Failed: 1, DurationMS: 135000, Timed: 2, Tokens: 13000, Metered: 3},
			}}
			a.markOverlays()
			frame("performance")
			if err := tester.Click(a.t("insight.compact")); err != nil {
				t.Fatal(err)
			}
			tester.Advance(80 * time.Millisecond)
			if f.tab.Peek() != 0 || f.text.Peek() != text {
				t.Fatal("lost draft while changing tabs")
			}
			if err := tester.Click(a.t("rules.cancel")); err != nil || f.open.Peek() {
				t.Fatal("close failed", err)
			}
		})
	}
}

package mycodeui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

type streamRunner chan func(agent.Event)

func (r streamRunner) Start(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	r <- emit
	return agent.NewRunHandle(func() {}, make(chan struct{})), nil
}

func (r streamRunner) awaitStart(t *testing.T) func(agent.Event) {
	t.Helper()
	select {
	case emit := <-r:
		return emit
	case <-time.After(3 * time.Second):
		t.Fatal("runner did not start")
		return nil
	}
}

func clickDuringOutput(t *testing.T, tester *ui.Tester, label string, output func()) {
	t.Helper()
	rect, ok := tester.Find(label)
	if !ok {
		t.Fatalf("missing %q", label)
	}
	tester.Press(rect.Center(), 0)
	output()
	tester.Advance(150 * time.Millisecond)
	tester.Release(rect.Center())
}

func TestClicksDuringAgentOutput(t *testing.T) {
	for _, dark := range []bool{false, true} {
		app, tester := newHeadlessApp(dark, "en")
		runner := make(streamRunner, 1)
		app.Runner = runner
		th := app.activeThread()
		msg := &Message{ID: "mock-response"}
		th.Messages = []*Message{msg}
		other := &Thread{ID: "mock-other", Title: "Other session", Pinned: true, IsDemo: true, Status: StatusReady}
		app.Threads = append(app.Threads, other)
		app.launchAgentTurn(th, msg, "Sample prompt")
		emit := runner.awaitStart(t)
		session := agent.Event{Kind: agent.EventSession, SessionID: "mock-session"}
		emit(session)
		app.Sync()
		tester.Advance(300 * time.Millisecond)

		// Mount the reasoning row before pressing so the plan stays under the pointer.
		emit(agent.Event{Kind: agent.EventThinking, Text: "Sample reasoning"})
		emit(agent.Event{Kind: agent.EventPlan, PlanSteps: []agent.PlanStep{{Title: "Sample step", Status: "in_progress"}}})
		tester.Advance(300 * time.Millisecond)
		clickDuringOutput(t, tester, app.t("chat.planTitle")+" 0/1", func() {
			emit(agent.Event{Kind: agent.EventThinking, Text: "Sample plan progress"})
		})
		if msg.PlanOpen {
			t.Error("streaming interrupted plan collapse")
		}

		unpin := app.tf("sidebar.unpinSession", map[string]any{"title": other.Title})
		clickDuringOutput(t, tester, unpin, func() {
			emit(agent.Event{Kind: agent.EventText, Text: "Sample output"})
		})
		if !tester.HasText("Sample output") {
			t.Error("streamed text did not render while pressed")
		}
		if other.Pinned || app.activeTab().ThreadID != th.ID {
			t.Error("click did not unpin the other session independently")
		}

		clickDuringOutput(t, tester, other.Title, func() {
			emit(agent.Event{Kind: agent.EventToolStart, ToolID: "mock", ToolLabel: "Sample tool"})
			tester.Frame()
			emit(agent.Event{Kind: agent.EventToolUpdate, ToolID: "mock", ToolDetail: "Sample progress"})
			tester.Frame()
			emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "mock"})
		})
		if app.activeTab().ThreadID != other.ID {
			t.Error("click did not select the other session")
		}

		clickDuringOutput(t, tester, th.Title, func() {
			emit(agent.Event{Kind: agent.EventLog, Text: "Sample log"})
			emit(agent.Event{Kind: agent.EventText, Text: "Additional output"})
		})
		if app.activeTab().ThreadID != th.ID {
			t.Fatal("click did not switch back to the streaming tab")
		}
		tester.Advance(300 * time.Millisecond)
		if !tester.HasText("Additional output") {
			t.Error("output received while viewing another tab was lost")
		}
		clickDuringOutput(t, tester, app.t("chat.stop"), func() {
			// Claude repeats the session ID alongside streamed content.
			emit(session)
			emit(agent.Event{Kind: agent.EventThinking, Text: "Sample reasoning"})
		})
		if th.RunHandle != nil || msg.ThinkingLive {
			t.Error("click did not stop the active run")
		}
	}
}

func TestClicksDuringAgentStateChanges(t *testing.T) {
	for _, dark := range []bool{false, true} {
		app, tester := newHeadlessApp(dark, "en")
		app.NotifyComplete, app.NotifyApproval = false, false
		tab := app.activeTab()
		th := app.activeThread()
		msg := &Message{ID: "mock-turn", ThinkingLive: true}
		th.Messages, th.Status = []*Message{msg}, StatusRunning
		other := &Thread{ID: "mock-other", Title: "Other session", Pinned: true, IsDemo: true, Status: StatusReady}
		app.Threads = append(app.Threads, other)
		app.Sync()
		tester.Advance(300 * time.Millisecond)
		emit := func(ev agent.Event) {
			app.postOnUI(func() { app.applyAgentEvent(th, msg, ev, nil, false) })
		}

		clickDuringOutput(t, tester, other.Title, func() {
			emit(agent.Event{Kind: agent.EventApproval, ApprovalHeadline: "Sample request"})
			tester.Frame()
			if !tester.HasText("Sample request") || th.Status != StatusWaiting {
				t.Error("approval and waiting thread status should update together")
			}
		})
		if app.activeThread() != other {
			t.Error("approval interrupted sidebar selection")
		}
		app.StatusFilter = 1
		app.Sync()
		tester.Advance(300 * time.Millisecond)
		clickDuringOutput(t, tester, app.t("sidebar.toggleProjectsSection"), func() {
			emit(agent.Event{Kind: agent.EventApproval, ApprovalHeadline: "Second sample request"})
		})
		if !app.ProjectsSectionCollapsed {
			t.Error("a second approval interrupted a click in the waiting filter")
		}
		app.openThreadInPane(app.focusedPane(), th.ID)
		tester.Frame()
		if err := tester.RightClick("Tab " + th.Title); err != nil {
			t.Fatal(err)
		}
		clickDuringOutput(t, tester, app.t("menu.pin"), func() {
			emit(agent.Event{Kind: agent.EventSessionConfig, SessionID: th.SessionID, SessionConfig: &agent.SessionConfig{Mode: agent.ModePlan}})
			tester.Frame()
			emit(agent.Event{Kind: agent.EventDone})
			tester.Frame()
			if _, ok := tester.Find(app.t("menu.markUnread")); !ok || th.Unread {
				t.Error("the focused response should stay read")
			}
		})
		if !tab.Pinned || app.TabMenu.Open || th.SessionMode != agent.ModePlan {
			t.Error("session update or completion interrupted the tab menu action")
		}
	}
}

func TestApprovalClickDuringSplitPaneOutput(t *testing.T) {
	for _, event := range []agent.Event{
		{Kind: agent.EventCommands, Commands: []agent.SlashCommand{{Name: "sample"}}},
		{Kind: agent.EventDone},
	} {
		app, tester := newHeadlessApp(false, "en")
		app.NotifyComplete = false
		approval := app.activeThread().pendingApproval()
		app.moveTabToSplit(app.focusedPane(), 1, SplitRight)
		th := app.activeThread()
		msg := &Message{ID: "mock-turn", ThinkingLive: true}
		th.Messages, th.Status = []*Message{msg}, StatusRunning
		app.Sync()
		tester.Advance(300 * time.Millisecond)
		clickDuringOutput(t, tester, app.t("chat.approveToolLabel"), func() {
			app.postOnUI(func() { app.applyAgentEvent(th, msg, event, nil, false) })
		})
		if approval.State != ApprovalApproved {
			t.Errorf("%v in the second pane interrupted approval in the first", event.Kind)
		}
	}
}

func TestClicksDuringSessionMetadataUpdates(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	th.Title = th.Branch
	msg := &Message{ID: "mock-response", ThinkingLive: true}
	th.Messages, th.Status = []*Message{msg}, StatusRunning
	app.Sync()
	tester.Advance(300 * time.Millisecond)
	other := app.threadByID(app.focusedPane().Tabs[1].ThreadID)
	clickDuringOutput(t, tester, other.Title, func() {
		app.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventSessionInfo, SessionTitle: "Sample title"}, nil, false)
		tester.Frame()
		if _, ok := tester.Find("Tab Sample title"); !ok {
			t.Error("header did not display the new session title")
		}
	})
	if app.activeThread() != other {
		t.Error("automatic session title interrupted tab selection")
	}
	clickDuringOutput(t, tester, "Sample title", func() {
		zero := 0
		app.applyAgentEvent(th, msg, agent.Event{
			Kind: agent.EventToolEnd, ToolID: "sample-pr", ToolCommand: "gh pr create --fill",
			ToolExitCode: &zero, ToolDetail: "https://github.com/example-owner/example-project/pull/17",
		}, nil, false)
		tester.Frame()
		if !tester.HasExactText("#17") {
			t.Error("sidebar PR badge did not appear")
		}
	})
	if app.activeThread() != th {
		t.Error("PR creation interrupted sidebar selection")
	}
}

func TestSidebarClickDuringPRRefresh(t *testing.T) {
	app, tester := setupPRApp(t, "en", 1)
	th := app.activeThread()
	reply := th.Messages[0]
	reply.CI = []config.SavedCI{{Branch: th.Branch, Head: mockPullRequest().HeadRefOID, URL: mockPRURL}}
	other := app.Threads[1]
	tester.Advance(300 * time.Millisecond)
	clickDuringOutput(t, tester, other.Title, func() {
		app.refreshPR(mockPRURL)
		frameUntil(t, tester, "PR status", func() bool { return tester.HasText(app.t("pr.failed")) })
		if !tester.HasText(app.t("pr.ciFailed")) {
			t.Error("the reply did not show the new CI result")
		}
	})
	if app.activeThread() != other {
		t.Fatal("PR status refresh interrupted session selection")
	}
}

func TestSidebarClickDuringCheckoutPoll(t *testing.T) {
	app, tester, _ := setupSharedPR(t)
	app.prs.find = func(context.Context, string, string) (string, error) { return mockPRURL, nil }
	app.pollPRs()
	frameUntil(t, tester, "shared PR", func() bool { return tester.HasText(app.t("pr.failed")) })
	tester.Advance(300 * time.Millisecond)
	other := app.Threads[1]
	clickDuringOutput(t, tester, other.Title, func() {
		app.pollPRs()
		link := app.prs.worktrees[threadWorktreeKey(other)]
		frameUntil(t, tester, "unchanged checkout", func() bool { return link.cancel == nil })
	})
	if app.activeThread() != other {
		t.Fatal("background checkout poll interrupted session selection")
	}
}

func TestSidebarClickDuringHookNotification(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	clickDuringOutput(t, tester, app.t("sidebar.toggleProjectsSection"), func() {
		app.handleHookEvent(agent.HookEvent{ThreadID: th.ID, EventName: "Notification", Message: "Sample update"})
	})
	if !app.ProjectsSectionCollapsed || len(th.TerminalLogs) == 0 || !strings.Contains(th.TerminalLogs[len(th.TerminalLogs)-1], "Sample update") {
		t.Fatal("hook notification should update the terminal without interrupting sidebar actions")
	}
}

func TestClicksDuringPostTurnDiffRefresh(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	t.Cleanup(app.Close)
	dir := t.TempDir()
	runSyntheticGit(t, dir, "init", "-b", "main")
	runSyntheticGit(t, dir, "commit", "--allow-empty", "-m", "baseline")
	baseline := turnDiffBaseline{Valid: true, Head: runSyntheticGit(t, dir, "rev-parse", "HEAD")}
	if err := os.WriteFile(filepath.Join(dir, "sample.txt"), []byte("sample\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	th := app.activeThread()
	th.WorktreePath, th.BaseBranch, th.IsDemo = dir, "main", false
	msg := &Message{ID: "mock-turn", Text: strings.Repeat("Sample reply.\n\n", 40)}
	th.Messages, th.Status = []*Message{msg}, StatusReady
	th.Files = nil
	app.PrefsPath = filepath.Join(t.TempDir(), "prefs.json")
	app.Sync()
	tester.Advance(time.Second)
	scroll := app.activeTab().chatScroll()
	before := scroll.MaxY()
	if before <= 0 || scroll.Y() < before-1 {
		t.Fatal("expected a scrollable reply at the bottom before the Git update")
	}
	refresh := func() {
		done := false
		app.onDiffRefreshDone = func() { done = true }
		app.refreshThreadDiffsWithBaselineAsync(th, msg, baseline, false)
		frameUntil(t, tester, "git changes", func() bool { return done })
		if len(th.Files) != 1 || !tester.HasExactText("+1") || !tester.HasText("sample.txt") {
			t.Fatal("expected the changes and inline file list to reflect the new file")
		}
		if scroll.MaxY() <= before || scroll.Y() < scroll.MaxY()-1 {
			t.Fatalf("did not follow the appended file list, y=%v max=%v before=%v", scroll.Y(), scroll.MaxY(), before)
		}
	}
	clickDuringOutput(t, tester, app.t("sidebar.toggleProjectsSection"), refresh)
	if !app.ProjectsSectionCollapsed {
		t.Error("git refresh interrupted sidebar collapse")
	}
	app.ProjectsSectionCollapsed = false
	app.markSidebar()
	tester.Advance(300 * time.Millisecond)
	other := app.threadByID(app.focusedPane().Tabs[1].ThreadID)
	clickDuringOutput(t, tester, other.Title, refresh)
	if app.activeThread() != other {
		t.Error("git refresh interrupted tab selection")
	}
}

func TestSupersededTurnEvents(t *testing.T) {
	a := &App{}
	a.DisableLiveTerminal()
	runner := make(streamRunner, 2)
	a.Runner = runner
	th := &Thread{IsDemo: true}
	old, current := &Message{}, &Message{}
	a.launchAgentTurn(th, old, "one")
	emitOld := runner.awaitStart(t)
	a.launchAgentTurn(th, current, "two")
	emitCurrent := runner.awaitStart(t)
	active := th.RunHandle
	emitOld(agent.Event{Kind: agent.EventSession, SessionID: "stale-session"})
	emitOld(agent.Event{Kind: agent.EventDone})
	if th.RunHandle != active || th.Status != StatusRunning || th.SessionID != "" || old.ThinkingLive {
		t.Fatalf("superseded turn changed current state: thread status %v, session %q, old live %v", th.Status, th.SessionID, old.ThinkingLive)
	}
	emitCurrent(agent.Event{Kind: agent.EventDone})
	if th.RunHandle != nil || current.ThinkingLive {
		t.Fatal("current turn did not finish")
	}
}

func TestToolCompletionUsesItsID(t *testing.T) {
	a := &App{}
	a.DisableLiveTerminal()
	th := &Thread{IsDemo: true}
	msg := &Message{}
	emit := func(ev agent.Event) { a.applyAgentEvent(th, msg, ev, nil, false) }
	emit(agent.Event{Kind: agent.EventToolStart, ToolID: "shell", ToolLabel: "Synthetic command"})
	emit(agent.Event{Kind: agent.EventToolUpdate, ToolID: "unknown", ToolLabel: "Another tool's update"})
	emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "patch", ToolKind: "edit", ToolLabel: "Edited example.go"})
	if len(msg.Tools.Items) != 2 {
		t.Fatalf("expected separate shell and patch rows, got %d", len(msg.Tools.Items))
	}
	shell, patch := msg.Tools.Items[0], msg.Tools.Items[1]
	if !shell.Running || shell.Label != "Synthetic command" || patch.Running || patch.Kind != "edit" || patch.ID != "patch" {
		t.Fatalf("tool results misattributed: shell %+v, patch %+v", shell, patch)
	}
}

func TestCodexHookShowsEventAndSource(t *testing.T) {
	for _, dark := range []bool{false, true} {
		locale := "zh-Hans"
		if dark {
			locale = "en"
		}
		t.Run(locale, func(t *testing.T) {
			a, tester := newHeadlessApp(dark, locale)
			th := a.activeThread()
			th.Provider = ProviderCodex
			msg := &Message{ID: "synthetic-turn", WorkOpen: true}
			th.Messages = []*Message{msg}
			th.Status = StatusReady
			const label = "UserPromptSubmit · sample"
			const detail = "/mock/plugins/sample/hooks.json"
			a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventToolEnd, ToolID: "hook-1", ToolKind: "status", ToolLabel: label, ToolDetail: detail}, nil, false)
			tester.Frame()
			if !tester.HasText(label) {
				t.Fatal("Hook event and source should be visible")
			}
			if err := tester.Click(label); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			if !tester.HasText(detail) {
				t.Fatalf("expanding the Hook should show its source path, open=%v", msg.Tools.Items[0].Open)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-codex-hook-"+locale+".png"), tester.Image())
			}
		})
	}
}

func TestCodexHookRowsCollapseAdjacentRuns(t *testing.T) {
	for _, tc := range []struct{ locale, count, failure, failed string }{
		{"en", "2 runs", "1 failed", "Failed"},
		{"zh-Hans", "2 次", "1 次失败", "失败"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			a, tester := newHeadlessApp(tc.locale == "zh-Hans", tc.locale)
			th := a.activeThread()
			th.Provider = ProviderCodex
			msg := &Message{ID: "synthetic-turn", WorkOpen: true}
			th.Messages = []*Message{msg}
			th.Status = StatusReady
			a.Sync()
			emit := func(ev agent.Event) { a.applyAgentEvent(th, msg, ev, nil, false) }
			const pre = "PreToolUse · hooks.json"
			const post = "PostToolUse · hooks.json"
			const project = "/mock/project/hooks.json"
			const plugin = "/mock/plugin/hooks.json"
			grouped := "PreToolUse " + tc.count
			hook := func(id, label, path, detail string) agent.Event {
				return agent.Event{Kind: agent.EventToolEnd, ToolKind: "status", ToolID: id, ToolLabel: label, ToolTarget: path, ToolDetail: detail}
			}
			first := hook("codex-hook-1", pre, project, "Synthetic approval output")
			second := hook("codex-hook-2", "PreToolUse · sample-plugin", plugin, "Synthetic plugin error")
			for _, run := range []agent.Event{first, second} {
				run.Kind = agent.EventToolStart
				run.ToolDetail = ""
				emit(run)
			}
			emit(first)
			failed := second
			failed.ToolError = true
			emit(failed)
			emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "command", ToolKind: "command", ToolLabel: "Run sample"})
			emit(hook("codex-hook-3", pre, project, "After the command"))
			// Older transcripts have the source and configured ID only in the details.
			emit(hook("codex-hook-4", post, "", project+"\nlegacy-hook"))
			emit(hook("codex-hook-5", post, "", plugin+"\nanother-legacy-hook"))
			emit(hook("codex-hook-6", pre, project, "After PostToolUse"))
			tester.Frame()
			var rows []string
			for _, node := range tester.AccessAll() {
				if node.Role == ui.RoleButton && (strings.HasPrefix(node.Name, "PreToolUse") || strings.HasPrefix(node.Name, "PostToolUse")) {
					rows = append(rows, node.Name)
				}
			}
			if want := []string{grouped, pre, "PostToolUse " + tc.count, pre}; !slices.Equal(rows, want) {
				t.Fatalf("hook rows = %q, want %q", rows, want)
			}
			if !tester.HasExactText("PreToolUse") || !tester.HasExactText(tc.count) {
				t.Fatal("the event name and localized run count should be shown separately")
			}
			if !tester.HasExactText(tc.failure) || tester.HasExactText(project) || tester.HasExactText(plugin) {
				t.Fatal("collapsed group should show the failure count and keep individual sources hidden")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-codex-hook-group-"+tc.locale+".png"), tester.Image())
			}
			clickDuringOutput(t, tester, grouped, func() {
				emit(agent.Event{Kind: agent.EventToolUpdate, ToolID: "command", ToolDetail: "Sample progress"})
			})
			tester.Advance(260 * time.Millisecond)
			if !tester.HasExactText(project) || !tester.HasExactText(plugin) || !tester.HasExactText(tc.failed) || tester.HasText("Synthetic plugin error") {
				t.Fatal("expanding the group should show both sources and the failed run before opening its output")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-codex-hook-group-expanded-"+tc.locale+".png"), tester.Image())
			}
			if err := tester.Click(plugin); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			if !tester.HasText("Synthetic plugin error") || tester.HasText("Synthetic approval output") {
				t.Fatal("opening an individual run should show only that run's output")
			}
		})
	}
}

func TestClaudeHookRowsCollapseAdjacentRuns(t *testing.T) {
	a, tester := newHeadlessApp(true, "en")
	th := a.activeThread()
	th.Provider = ProviderClaude
	th.Status = StatusReady
	msg := &Message{ID: "synthetic-claude-turn", WorkOpen: true}
	th.Messages = []*Message{msg}
	const name = "PreToolUse:Bash"
	emit := func(ev agent.Event) { a.applyAgentEvent(th, msg, ev, nil, false) }
	for _, id := range []string{"hook-1", "hook-2"} {
		emit(agent.Event{Kind: agent.EventToolStart, ToolID: id, ToolKind: "status", ToolLabel: name, ToolHookName: name})
	}
	emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "hook-2", ToolError: true, ToolDetail: "Second hook failed"})
	emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "hook-1", ToolDetail: "First hook passed"})
	emit(agent.Event{Kind: agent.EventStatus, Text: name})
	emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "hook-3", ToolKind: "status", ToolLabel: name, ToolHookName: name})
	tester.Frame()
	countRows := func(label string) []ui.AccessInfo {
		var rows []ui.AccessInfo
		for _, node := range tester.AccessAll() {
			if node.Role == ui.RoleButton && node.Name == label {
				rows = append(rows, node)
			}
		}
		return rows
	}
	group := name + " 2 runs"
	if len(countRows(group)) != 1 || len(countRows(name)) != 2 || !tester.HasExactText("1 failed") {
		t.Fatal("expected only the first two hook runs to be grouped, with one failed run")
	}
	if err := tester.Click(group); err != nil {
		t.Fatal(err)
	}
	tester.Advance(260 * time.Millisecond)
	rows := countRows(name)
	if len(rows) != 4 || tester.HasExactText("First hook passed") || tester.HasExactText("Second hook failed") {
		t.Fatal("expected two independently expandable runs and both ungrouped rows")
	}
	for _, i := range []int{1, 0} {
		bounds := rows[i].Bounds
		tester.ClickAt(ui.Point{X: bounds.X + bounds.W/2, Y: bounds.Y + bounds.H/2})
		tester.Advance(260 * time.Millisecond)
	}
	if !tester.HasText("First hook passed") || !tester.HasText("Second hook failed") {
		t.Fatal("expected both original outputs after opening the individual runs")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-claude-hook-group-expanded.png"), tester.Image())
	}
}

func TestChatFollowsStreamOnlyAtBottom(t *testing.T) {
	for _, tc := range []struct {
		name      string
		dark      bool
		jump      bool
		sameFrame bool
		delta     float32
	}{
		{name: "small scroll", delta: 12},
		{name: "scroll after jump", dark: true, jump: true, delta: 160},
		{name: "scroll and output in one frame", sameFrame: true, delta: 160},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tester := newHeadlessApp(tc.dark, "en")
			th := a.activeThread()
			msg := &Message{ID: "synthetic-reply", ThinkingLive: true, Text: strings.Repeat("Sample paragraph.\n\n", 40)}
			th.Status = StatusRunning
			th.Messages = []*Message{msg}
			a.Sync()
			tester.Advance(time.Second)
			scroll := a.activeTab().chatScroll()
			point := ui.Point{X: 600, Y: 360}
			bottom := func() {
				t.Helper()
				if !tc.jump {
					tester.Scroll(point, 0, 10000)
					return
				}
				tester.Frame()
				if err := tester.Click("Scroll to bottom"); err != nil {
					t.Fatal(err)
				}
			}
			stream := func() {
				t.Helper()
				before := scroll.MaxY()
				a.runOnUI(func() {
					a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventText, Text: "More output.\n\n"}, nil, false)
				})
				// Another UI update can arrive before the frame displaying this chunk.
				a.runOnUI(func() { a.markChat() })
				tester.Advance(time.Second)
				if scroll.MaxY() <= before {
					t.Fatal("streamed paragraph did not grow the reply")
				}
			}
			tester.Scroll(point, 0, -tc.delta)
			bottom()
			if scroll.MaxY() <= tc.delta || scroll.Y() < scroll.MaxY()-1 {
				t.Fatalf("expected to start at the bottom, y=%v max=%v", scroll.Y(), scroll.MaxY())
			}
			if tc.sameFrame {
				a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventText, Text: "Concurrent output.\n\n"}, nil, false)
			}
			tester.Scroll(point, 0, -tc.delta)
			y := scroll.Y()
			if y >= scroll.MaxY() {
				t.Fatal("scroll did not move away from the bottom")
			}
			for range 2 {
				stream()
				if scroll.Y() != y {
					t.Fatalf("stream moved the reading position from %v to %v (max %v)", y, scroll.Y(), scroll.MaxY())
				}
			}
			bottom()
			stream()
			if scroll.Y() < scroll.MaxY()-1 {
				t.Fatalf("did not resume following at the bottom, y=%v max=%v", scroll.Y(), scroll.MaxY())
			}
		})
	}
}

func TestContextCompactionSeparatesCommandGroups(t *testing.T) {
	for _, tc := range []struct {
		mode, locale, before, notice, after string
		dark, prefix                        bool
	}{
		{config.ThinkingDisplayConcise, "zh-Hans", "已检查 Git 状态，执行了 8 条命令", "上下文已压缩", "已完成构建安装与测试检查，执行了 3 条命令", false, true},
		{config.ThinkingDisplayMinimal, "zh-Hans", "已检查 Git 状态，执行了 8 条命令", "上下文已压缩", "已完成构建安装与测试检查，执行了 3 条命令", true, false},
		{config.ThinkingDisplayDetailed, "en", "Checked Git status · 8 commands", "Context compacted", "Build & tests · 3 commands", true, true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			a, tester := newHeadlessAppWithMode(tc.dark, tc.locale, tc.mode)
			defer a.Close()
			th := a.activeThread()
			th.Provider, th.Status = ProviderCodex, StatusRunning
			msg := &Message{ID: "compaction", ThinkingLive: true}
			th.Messages = []*Message{msg}
			emit := func(ev agent.Event) { a.applyAgentEvent(th, msg, ev, nil, false) }
			if tc.prefix {
				emit(agent.Event{Kind: agent.EventText, Text: "我会先检查代码，再运行相关测试。"})
			}
			for i, cmd := range []string{
				"git status", "git branch", "git diff", "git log -1", "git remote", "git rev-parse HEAD", "go version", "go env",
				"go build ./...", "go vet ./...", "go test ./...",
			} {
				if i == 8 {
					emit(agent.Event{Kind: agent.EventStatus, Text: "Context compacted"})
					tester.Advance(260 * time.Millisecond)
					if !tester.HasExactText(tc.notice) {
						t.Fatal("compaction should be visible as soon as it arrives")
					}
				}
				emit(agent.Event{Kind: agent.EventToolEnd, ToolID: cmd, ToolAction: agent.ToolActionCommand, ToolTarget: cmd})
			}
			const reply = "检查完成，相关测试已通过。"
			emit(agent.Event{Kind: agent.EventText, Text: reply})
			emit(agent.Event{Kind: agent.EventDone})
			tester.Advance(260 * time.Millisecond)
			assertOrder := func() {
				t.Helper()
				if _, ok := tester.AccessByRole(ui.RoleStatus, tc.notice); !ok {
					t.Fatalf("expected a standalone status for %q", tc.notice)
				}
				// Find returns the whole button for a command group and the
				// text for the notice. Allow room for the leading status icon.
				header, found := tester.Find(tc.before)
				if !found {
					t.Fatalf("missing command group %q before compaction", tc.before)
				}
				notice, found := tester.Find(tc.notice)
				if !found {
					t.Fatalf("missing compaction notice %q", tc.notice)
				}
				if offset := notice.X - header.X; offset < 0 || offset > 2*header.H {
					t.Fatalf("compaction label should align with the command rows, offset %.1f", offset)
				}
				var y float32
				for _, label := range []string{tc.before, tc.notice, tc.after, reply} {
					rect, ok := tester.Find(label)
					if !ok || rect.Y <= y {
						t.Fatalf("%q missing or out of order", label)
					}
					y = rect.Y
				}
			}
			assertOrder()
			if tester.HasExactText("git status") || tester.HasExactText("go build ./...") {
				t.Fatal("both command groups should start collapsed")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "context-compaction-"+tc.mode+".png"), tester.Image())
			}
			if err := tester.Click(tc.after); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			assertOrder()
			if !tester.HasExactText("go build ./...") || tester.HasExactText("git status") {
				t.Fatal("the command groups should expand independently")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "context-compaction-expanded-"+tc.mode+".png"), tester.Image())
			}

			a.ApplyPreferences("", config.Preferences{
				Onboarded: true, Locale: tc.locale, ThinkingDisplayMode: tc.mode,
				Threads: []config.SavedThread{{
					ID: "restored-compaction", Workspace: string(WorkspaceQuick), Provider: string(ProviderCodex),
					Messages: buildSavedMessages(th),
				}},
			})
			a.selectThread("restored-compaction")
			tester.Advance(260 * time.Millisecond)
			assertOrder()
		})
	}
}

func TestContextCompactionStandaloneHistory(t *testing.T) {
	a, tester := newHeadlessAppWithMode(false, "en", config.ThinkingDisplayMinimal)
	defer a.Close()
	msg := &Message{ID: "history", Text: "After compaction.", Tools: &ToolCallGroup{Items: []*ToolCallItem{
		{ID: "first", Kind: "status", Label: "上下文已压缩"},
		{ID: "second", Kind: "status", Label: "Context compacted"},
	}}}
	a.activeThread().Messages = []*Message{msg}
	a.Sync()
	tester.Advance(260 * time.Millisecond)
	var notices int
	for _, node := range tester.AccessAll() {
		if node.Role == ui.RoleStatus && node.Name == "Context compacted" {
			notices++
		}
	}
	if notices != 2 || tester.HasExactText("Activity") || !tester.HasExactText(msg.Text) {
		t.Fatalf("expected two independent notices and no empty group, got %v", tester.Texts())
	}
	for _, item := range []*ToolCallItem{
		{Kind: "command", Label: "Context compacted"},
		{Kind: "status", Label: "Context compacted", HookName: "PostToolUse"},
		{Kind: "status", Label: "Context compacted", ParentID: "worker"},
		{Kind: "status", Label: "Checkpoint saved"},
	} {
		if isContextCompaction(item) {
			t.Fatalf("unexpected compaction boundary for %+v", item)
		}
	}
}

func TestChatInterleavesProseAndActivity(t *testing.T) {
	for _, tc := range []struct {
		locale, read, command string
		dark                  bool
	}{
		{"en", "Read 1 file", "Ran 1 command", false},
		{"zh-Hans", "已读取 1 个文件", "已运行 1 条命令", true},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			a, tester := newDetailedHeadlessApp(tc.dark, tc.locale)
			th := a.activeThread()
			th.Provider = ProviderCodex
			th.Status = StatusRunning
			msg := &Message{ID: "mock-timeline", ThinkingLive: true}
			th.Messages = []*Message{msg}
			emit := func(ev agent.Event) { a.applyAgentEvent(th, msg, ev, nil, false) }
			emit(agent.Event{Kind: agent.EventText, Text: "I’ll check "})
			emit(agent.Event{Kind: agent.EventText, Text: "the sample."})
			tester.Frame()
			emit(agent.Event{Kind: agent.EventThinking, Text: "Sample reasoning summary."})
			emit(agent.Event{Kind: agent.EventToolStart, ToolID: "read", ToolAction: agent.ToolActionRead, ToolTarget: "sample.txt"})
			emit(agent.Event{Kind: agent.EventText, Text: "The sample looks valid."})
			emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "read", ToolDetail: "Sample file contents."})
			emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "check", ToolAction: agent.ToolActionCommand, ToolTarget: "check-sample", ToolDetail: "Sample command output."})
			emit(agent.Event{Kind: agent.EventText, Text: "All checks passed."})
			emit(agent.Event{Kind: agent.EventDone})
			tester.Advance(time.Second)

			assertOrder := func(labels ...string) {
				t.Helper()
				var previousY float32 = -1
				for _, label := range labels {
					r, found := tester.Find(label)
					if !found || r.Y <= previousY {
						t.Fatalf("%q missing or out of order (found=%v, y=%v, previous y=%v)", label, found, r.Y, previousY)
					}
					previousY = r.Y
				}
			}
			assertDefaults := func() {
				t.Helper()
				assertOrder("I’ll check the sample.", tc.read, "The sample looks valid.", tc.command, "All checks passed.")
				if tester.HasText("sample.txt") || tester.HasText("check-sample") {
					t.Fatal("expected all completed activity groups to start collapsed")
				}
			}
			assertDefaults()
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-chat-timeline-"+tc.locale+".png"), tester.Image())
			}
			if err := tester.Click(tc.read); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			if err := tester.Click(a.t("chat.reasoning")); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			assertOrder(tc.read, "Sample reasoning summary.", "sample.txt", "The sample looks valid.", tc.command)
			if err := tester.Click(tc.command); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			assertOrder(tc.read, "sample.txt", tc.command, "$ check-sample", "Sample command output.", "All checks passed.")

			dir := t.TempDir()
			a.ApplyPreferences("", config.Preferences{
				Onboarded: true,
				Locale:    tc.locale,
				Repos:     []config.SavedRepo{{ID: "mock-repo", Name: "sample", Path: dir}},
				Threads: []config.SavedThread{{
					ID: "mock-thread", RepoID: "mock-repo", Provider: string(ProviderCodex), WorktreePath: dir,
					Messages: buildSavedMessages(th),
				}},
			})
			a.selectThread("mock-thread")
			tester.Advance(time.Second)
			assertDefaults()
		})
	}
}

func TestChatInterleavesActivityAfterQuestion(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	th := a.activeThread()
	th.Provider = ProviderCodex
	msg := &Message{ID: "mock-question-activity", ThinkingLive: true}
	th.Messages = []*Message{msg}
	for _, ev := range []agent.Event{
		{Kind: agent.EventText, Text: "I need a choice.\n\nWhich sample?\n- Alpha\n- Beta\n\nI’ll check the catalog."},
		{Kind: agent.EventToolEnd, ToolID: "mock-read", ToolAction: agent.ToolActionRead, ToolTarget: "sample.txt"},
		{Kind: agent.EventText, Text: "The catalog is available."},
		{Kind: agent.EventDone},
	} {
		a.applyAgentEvent(th, msg, ev, nil, false)
	}
	tester.Advance(time.Second)
	var previousY float32 = -1
	for _, label := range []string{"I need a choice.", "Which sample?", "I’ll check the catalog.", "Read 1 file", "The catalog is available."} {
		rect, found := tester.Find(label)
		if !found || rect.Y <= previousY {
			t.Fatalf("%q missing or out of order (found=%v, y=%v, previous y=%v)", label, found, rect.Y, previousY)
		}
		previousY = rect.Y
	}
}

func TestChatQuestionPrecedesNextActivity(t *testing.T) {
	for _, tc := range []struct {
		name, question, followup string
	}{
		{"follow-up", "Which sample?\n- Alpha\n- Beta", "Follow-up text."},
		{"trailing activity", "Which sample?\n- Alpha\n- Beta", ""},
		{"CRLF", "Which sample?\r\n- Alpha\r\n- Beta", "\r\n\r\nFollow-up text.\r\n\r\nNext paragraph."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tester := newHeadlessApp(false, "en")
			th := a.activeThread()
			th.Provider = ProviderCodex
			msg := &Message{ID: "mock-question-boundary", ThinkingLive: true}
			th.Messages = []*Message{msg}
			for _, ev := range []agent.Event{
				{Kind: agent.EventText, Text: tc.question},
				{Kind: agent.EventToolEnd, ToolID: "mock-read", ToolAction: agent.ToolActionRead, ToolTarget: "sample.txt"},
				{Kind: agent.EventText, Text: tc.followup},
				{Kind: agent.EventDone},
			} {
				a.applyAgentEvent(th, msg, ev, nil, false)
			}
			tester.Advance(time.Second)
			question, hasQuestion := tester.Find("Which sample?")
			activity, hasActivity := tester.Find("Read 1 file")
			if !hasQuestion || !hasActivity || question.Y >= activity.Y {
				t.Fatalf("expected question before its following activity, got question y=%g, activity y=%g", question.Y, activity.Y)
			}
			if tc.followup != "" {
				followup, found := tester.Find("Follow-up text.")
				if !found || followup.Y <= activity.Y {
					t.Fatal("expected follow-up text below the activity")
				}
			}
		})
	}
}

func TestChatActivityKeepsStreamedWordsTogether(t *testing.T) {
	for _, tc := range []struct {
		locale, first, second, command string
		dark                           bool
	}{
		{"zh-Hans", "样例包含三种颜", "色。", "已运行 1 条命令", true},
		{"en", "The sample has three col", "ors.", "Ran 1 command", false},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			a, tester := newHeadlessApp(tc.dark, tc.locale)
			th := a.activeThread()
			th.Provider = ProviderCodex
			msg := &Message{ID: "mock-stream", ThinkingLive: true}
			th.Messages = []*Message{msg}
			for _, ev := range []agent.Event{
				{Kind: agent.EventText, Text: "Sample preview."},
				{Kind: agent.EventToolEnd, ToolID: "mock-command", ToolAction: agent.ToolActionCommand, ToolTarget: "mock-preview"},
				{Kind: agent.EventText, Text: tc.first},
				{Kind: agent.EventToolStart, ToolID: "mock-hook", ToolKind: "status", ToolLabel: "Sample hook", ToolHookName: "Sample hook"},
				{Kind: agent.EventToolEnd, ToolID: "mock-hook"},
				{Kind: agent.EventText, Text: tc.second},
				{Kind: agent.EventText, Text: "\n\n1. Alpha\n2. Beta"},
				{Kind: agent.EventDone},
			} {
				a.applyAgentEvent(th, msg, ev, nil, false)
				tester.Frame()
			}
			tester.Advance(time.Second)
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-stream-word-"+tc.locale+".png"), tester.Image())
			}
			sentence := tc.first + tc.second
			if msg.Text != "Sample preview.\n\n"+sentence+"\n\n1. Alpha\n2. Beta" || !tester.HasText(sentence) {
				t.Fatalf("activity split streamed prose: %q", msg.Text)
			}
			if err := tester.Click(tc.command); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			if !tester.HasText("Sample hook") || !tester.HasText("mock-preview") {
				t.Fatal("expected command and hook details together before the sentence")
			}
		})
	}
}

func TestChatActivityKeepsCodeFenceTogether(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	th := a.activeThread()
	msg := &Message{ID: "mock-fenced-activity", ThinkingLive: true}
	th.Messages = []*Message{msg}
	for _, ev := range []agent.Event{
		{Kind: agent.EventText, Text: "Sample output.\n\n```text\nFirst line.\n"},
		{Kind: agent.EventStatus, Text: "Sample status"},
		{Kind: agent.EventText, Text: "Second line.\n```\n\nPlain sample follows."},
		{Kind: agent.EventDone},
	} {
		a.applyAgentEvent(th, msg, ev, nil, false)
	}
	tester.Advance(time.Second)
	var previousY float32 = -1
	for _, label := range []string{"Sample output.", "Activity", "Copy code", "Plain sample follows."} {
		rect, found := tester.Find(label)
		if !found || rect.Y <= previousY {
			t.Fatalf("%q missing or out of order (found=%v, y=%v, previous y=%v)", label, found, rect.Y, previousY)
		}
		previousY = rect.Y
	}
	if err := tester.Click("Copy code"); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(tester.Clipboard()); got != "First line.\nSecond line." {
		t.Fatalf("the activity split the fenced code: %q", got)
	}
}

func TestChatActivityKeepsTableTogether(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	th := a.activeThread()
	msg := &Message{ID: "mock-table-activity", ThinkingLive: true}
	th.Messages = []*Message{msg}
	for _, ev := range []agent.Event{
		{Kind: agent.EventText, Text: "Sample results.\n\n| Item | Value |\n| --- | --- |\n| Alpha | 1 |\n"},
		{Kind: agent.EventStatus, Text: "Sample notice"},
		{Kind: agent.EventText, Text: "| Beta | 2 |\n\nPlain sample follows."},
		{Kind: agent.EventDone},
	} {
		a.applyAgentEvent(th, msg, ev, nil, false)
	}
	tester.Advance(time.Second)
	activity, hasActivity := tester.Find("Activity")
	alpha, hasAlpha := tester.Find("Alpha")
	beta, hasBeta := tester.Find("Beta")
	if !hasActivity || !hasAlpha || !hasBeta || !tester.HasExactText("Beta") || activity.Y >= alpha.Y || alpha.Y >= beta.Y {
		t.Fatalf("expected activity above both table rows, got content %q", tester.Texts())
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-timeline-table.png"), tester.Image())
	}
}

func TestSingleCommandDisclosureDuringOutput(t *testing.T) {
	a, tester := newHeadlessApp(true, "en")
	defer a.Close()
	th := a.activeThread()
	msg := &Message{ID: "live-command", ThinkingLive: true}
	th.Messages, th.Status = []*Message{msg}, StatusRunning
	emit := func(ev agent.Event) { a.applyAgentEvent(th, msg, ev, nil, false) }
	emit(agent.Event{Kind: agent.EventText, Text: "Checking the sample."})
	emit(agent.Event{Kind: agent.EventToolStart, ToolID: "check", ToolAction: agent.ToolActionCommand, ToolTarget: "mock-check", ToolDetail: "Initial output."})
	tester.Advance(300 * time.Millisecond)
	const header = "Running command"
	before, found := tester.Find(header)
	if !found || !tester.HasExactText("$ mock-check") || !tester.HasExactText("Initial output.") {
		t.Fatal("the latest command should open directly to the Shell card")
	}
	for _, output := range []string{"First result.", "Second result."} {
		clickDuringOutput(t, tester, header, func() {
			emit(agent.Event{Kind: agent.EventToolUpdate, ToolID: "check", ToolDetail: output})
		})
		tester.Advance(300 * time.Millisecond)
		if rect, ok := tester.Find(header); !ok || rect.Y != before.Y {
			t.Fatalf("command header moved during output: %v -> %v", before, rect)
		}
		wantOpen := output == "Second result."
		if tester.HasExactText("$ mock-check") != wantOpen || tester.HasExactText(output) != wantOpen {
			t.Fatalf("expected open=%v after updating to %q", wantOpen, output)
		}
	}
}

func TestActivityGroupsStayStillOnToolUpdate(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	th := a.activeThread()
	msg := &Message{ID: "mock-tool-update", ThinkingLive: true}
	th.Messages = []*Message{msg}
	th.Status = StatusRunning
	th.Elapsed = "0m 00s"
	a.Sync()
	emit := func(ev agent.Event) { a.applyAgentEvent(th, msg, ev, nil, false) }
	emit(agent.Event{Kind: agent.EventText, Text: "Inspecting a sample."})
	emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "read", ToolAction: agent.ToolActionRead, ToolTarget: "sample.txt"})
	emit(agent.Event{Kind: agent.EventText, Text: "Checking the sample."})
	// The single-command Shell card already shows its output. Exercise the
	// independently clickable rows of a batch while a command is streaming.
	emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "prepare", ToolAction: agent.ToolActionCommand, ToolTarget: "mock-prepare"})
	emit(agent.Event{Kind: agent.EventToolStart, ToolID: "check", ToolAction: agent.ToolActionCommand, ToolTarget: "mock-check", ToolDetail: "Initial output."})
	tester.Advance(300 * time.Millisecond)
	const command = "Running mock-check"
	clickDuringOutput(t, tester, command, func() {
		emit(agent.Event{Kind: agent.EventToolUpdate, ToolID: "check", ToolDetail: "First result."})
	})
	tester.Advance(300 * time.Millisecond)

	labels := []string{"Read 1 file", a.t("chat.usingToolOne"), command, "First result."}
	bounds := make([]ui.Rect, len(labels))
	for i, label := range labels {
		var found bool
		bounds[i], found = tester.Find(label)
		if !found {
			t.Fatalf("expected %q to be visible", label)
		}
	}
	if tester.HasExactText("sample.txt") {
		t.Fatal("expected the earlier group to be collapsed")
	}
	assertStable := func() {
		t.Helper()
		tester.Frame()
		for i, label := range labels {
			got, found := tester.Find(label)
			if !found || got.Y != bounds[i].Y {
				t.Errorf("%q moved during a tool update: before %v, after %v (visible=%v)", label, bounds[i], got, found)
			}
		}
	}
	emit(agent.Event{Kind: agent.EventToolUpdate, ToolID: "check", ToolDetail: "Sample check output."})
	labels[3] = "Sample check output."
	assertStable()
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-tools-streaming.png"), tester.Image())
	}

	emit(agent.Event{Kind: agent.EventToolStart, ToolID: "more", ToolAction: agent.ToolActionCommand, ToolTarget: "mock-more"})
	labels[1] = "Using 2 tools"
	assertStable()
	if !tester.HasText("mock-more") || tester.HasExactText("sample.txt") {
		t.Fatal("adding a tool should keep the previous group collapsed and the latest group open")
	}
}

func TestLatestActivityOpensUntilManuallyCollapsed(t *testing.T) {
	for _, tc := range []struct {
		locale, read, command, commands string
		dark                            bool
	}{
		{locale: "en", read: "Read 1 file", command: "Ran 1 command", commands: "Ran 2 commands", dark: true},
		{locale: "zh-Hans", read: "已读取 1 个文件", command: "已运行 1 条命令", commands: "已运行 2 条命令"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			a, tester := newDetailedHeadlessApp(tc.dark, tc.locale)
			th := a.activeThread()
			msg := &Message{ID: "synthetic-turn", ThinkingLive: true}
			th.Messages = []*Message{msg}
			th.Status = StatusRunning
			emit := func(ev agent.Event) { a.applyAgentEvent(th, msg, ev, nil, false) }
			emit(agent.Event{Kind: agent.EventText, Text: "I’ll inspect the sample."})
			emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "read", ToolAction: agent.ToolActionRead, ToolTarget: "example.txt"})
			tester.Frame()
			if !tester.HasText("example.txt") {
				t.Fatal("expected the first group to open while it is the latest")
			}
			emit(agent.Event{Kind: agent.EventText, Text: "Synthetic response."})
			emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "check", ToolAction: agent.ToolActionCommand, ToolTarget: "mock-check"})
			tester.Frame()
			if tester.HasText("example.txt") || !tester.HasText("mock-check") {
				t.Fatal("expected the previous group to collapse and the new latest group to open")
			}
			if err := tester.Click(tc.command); err != nil {
				t.Fatal(err)
			}
			emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "more", ToolAction: agent.ToolActionCommand, ToolTarget: "mock-more"})
			tester.Frame()
			if tester.HasText("mock-check") || tester.HasText("mock-more") {
				t.Fatal("additional tools should respect the manual collapse")
			}
			if err := tester.Click(tc.read); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click(tc.commands); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			if !tester.HasText("example.txt") || !tester.HasText("mock-more") {
				t.Fatal("expected both groups to be open before completion")
			}

			emit(agent.Event{Kind: agent.EventTurnCompleted})
			tester.Advance(260 * time.Millisecond)
			if tester.HasText("example.txt") || tester.HasText("mock-check") || tester.HasText("mock-more") || !tester.HasText("Synthetic response.") {
				t.Fatal("expected all groups to collapse and the response to stay visible at completion")
			}
			if th.Status != StatusRunning {
				t.Fatal("process cleanup should still be pending")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-tools-collapsed-"+tc.locale+".png"), tester.Image())
			}

			if err := tester.Click(tc.read); err != nil {
				t.Fatal(err)
			}
			emit(agent.Event{Kind: agent.EventDone})
			tester.Advance(260 * time.Millisecond)
			if !tester.HasText("example.txt") || tester.HasText("mock-check") || tester.HasText("mock-more") {
				t.Fatal("expected process cleanup to preserve the group reopened after completion")
			}
		})
	}
}

func TestLatestReasoningGroupOpensByDefault(t *testing.T) {
	a, tester := newDetailedHeadlessApp(false, "en")
	th := a.activeThread()
	msg := &Message{ID: "mock-latest-reasoning", ThinkingLive: true}
	th.Messages = []*Message{msg}
	for _, ev := range []agent.Event{
		{Kind: agent.EventText, Text: "I’ll inspect the sample."},
		{Kind: agent.EventThinking, Text: "An earlier sample summary."},
		{Kind: agent.EventText, Text: "I’ll verify the result."},
		{Kind: agent.EventThinking, Text: "The latest sample summary."},
	} {
		a.applyAgentEvent(th, msg, ev, nil, false)
	}
	tester.Advance(time.Second)
	if tester.HasExactText("An earlier sample summary.") || !tester.HasExactText("The latest sample summary.") {
		t.Fatal("only the latest standalone reasoning group should open while streaming")
	}
	a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventDone}, nil, false)
	tester.Advance(260 * time.Millisecond)
	if tester.HasExactText("An earlier sample summary.") || tester.HasExactText("The latest sample summary.") {
		t.Fatal("expected all reasoning groups to collapse when the process finishes")
	}
}

func TestMessageActionsBelowWrappedMarkdown(t *testing.T) {
	for _, tc := range []struct {
		locale string
		dark   bool
		text   string
	}{
		{"zh-Hans", false, strings.Repeat("这是用于测试自动换行的一段示例文本。", 4)},
		{"en", true, strings.Repeat("This is a sample sentence for testing automatic wrapping. ", 6)},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			a, tester := newHeadlessApp(tc.dark, tc.locale)
			tester.SetScale(2)
			a.FontSize = 14
			a.markSettings()
			th := a.activeThread()
			msg := &Message{ID: "synthetic-wrap", ThinkingLive: true, Usage: &MessageUsage{TotalTokens: 1234}}
			th.Messages = []*Message{msg}
			th.Status = StatusRunning
			paragraph := strings.TrimSpace(tc.text)
			emit := func(ev agent.Event) { a.applyAgentEvent(th, msg, ev, nil, false) }
			file := newDiffFile("example.sh", "scripts/example.sh", "M", "# old\n", "# new\n")
			msg.InlineDiff = &InlineDiffBlock{Paths: []string{file.Path}, Files: []*DiffFile{file}}
			th.Files = []*DiffFile{file}
			emit(agent.Event{Kind: agent.EventText, Text: "试运行 `example " + strings.Repeat("--option=value ", 7) + "--end` 查看输出。\n\n"})
			tester.Frame()
			emit(agent.Event{Kind: agent.EventText, Text: paragraph})
			tester.Frame()
			emit(agent.Event{Kind: agent.EventDone})
			tester.Frame()
			if tester.HasText(paragraph) {
				t.Fatal("expected the final paragraph to still be appearing")
			}
			labels := []string{a.t("chat.copyResponse"), a.tf("chat.usageTotal", map[string]any{"count": "1.2k"})}
			for _, label := range labels {
				if _, found := tester.Find(label); found {
					t.Errorf("%q appeared before the final paragraph finished rendering", label)
				}
			}
			tester.Advance(time.Second)
			for _, width := range []float32{1320, 900} {
				tester.Resize(width, 840)
				body, bodyFound := tester.Find(paragraph)
				if !bodyFound || body.H < 30 {
					t.Fatalf("at width %g: expected a wrapped paragraph, got %v", width, body)
				}
				for _, label := range labels {
					action, found := tester.Find(label)
					if !found || body.Y+body.H > action.Y {
						t.Errorf("at width %g: expected %q (%v) below paragraph %v", width, label, action, body)
					}
				}
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-wrapped-response-"+tc.locale+".png"), tester.Image())
			}
		})
	}
}

func TestFailedTurnDoesNotReportSuccess(t *testing.T) {
	a := &App{}
	a.DisableLiveTerminal()
	th := &Thread{IsDemo: true, Status: StatusRunning}
	msg := &Message{}
	a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventToolStart, ToolID: "tool"}, nil, false)
	a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventError, Err: "synthetic failure"}, nil, false)
	a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventDone}, nil, false)
	for _, line := range th.TerminalLogs {
		if strings.HasPrefix(line, "✓") {
			t.Fatalf("failed turn reported success: %q", line)
		}
	}
	if tool := msg.Tools.Items[0]; tool.Running || tool.Meta == "done" {
		t.Fatalf("unfinished tool reported success: %+v", tool)
	}
}

func TestParallelApprovalKeepsRequests(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	th := a.activeThread()
	msg := &Message{ID: "synthetic-parallel-approval"}
	th.Messages = []*Message{msg}
	var decisions []string
	th.RunHandle = agent.NewInteractiveRunHandle(func() {}, make(chan struct{}), func(id string, _ agent.ApprovalDecision) bool {
		decisions = append(decisions, id)
		return true
	})
	a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventApproval, ApprovalID: "one", ApprovalHeadline: "First synthetic request"}, nil, false)
	a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventApproval, ApprovalID: "two", ApprovalHeadline: "Second synthetic request"}, nil, false)
	tester.Frame()
	if !tester.HasText("First synthetic request") {
		t.Fatal("first request was hidden by the second request")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-stream-approval-light.png"), tester.Image())
		a.ThemeMode = 2
		tester.Frame()
		tester.Advance(400 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-stream-approval-dark.png"), tester.Image())
	}
	if err := tester.Click("Deny"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(decisions) != 1 || decisions[0] != "one" || th.Status != StatusWaiting || !tester.HasText("Second synthetic request") {
		t.Fatalf("first decision must leave the second request pending, got %v and status %v", decisions, th.Status)
	}
	if err := tester.Click("Approve tool call"); err != nil {
		t.Fatal(err)
	}
	if len(decisions) != 2 || decisions[1] != "two" || th.Status != StatusRunning {
		t.Fatalf("second request was not resolved, got %v and status %v", decisions, th.Status)
	}
}

func TestStreamHistoryRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prefs.json")
	a := NewApp()
	a.DisableLiveTerminal()
	a.PrefsPath = path
	a.Repos = []Repo{{ID: "example-repo", Name: "example", Path: dir}}
	a.Threads = []*Thread{{
		ID: "example-thread", RepoID: "example-repo", WorktreePath: dir, Provider: ProviderCodex,
		Messages: []*Message{{
			ID: "example-message", Text: "Synthetic reply",
			PlanSteps: []PlanStep{{Title: "Inspect example", Status: "done"}},
			Usage:     &MessageUsage{TotalTokens: 100, ThinkingTokens: 10},
			Tools: &ToolCallGroup{Items: []*ToolCallItem{
				{ID: "child", ParentID: "parent", Failed: true, Approval: "denied"},
				{ID: "example-hook", Kind: "status", Label: "PreToolUse:Bash", HookName: "PreToolUse:Bash"},
			}},
			Approvals: []*ApprovalCard{
				{ID: "ap-1", State: ApprovalDenied, Headline: "Synthetic request"},
				{ID: "ap-2", State: ApprovalPending, Headline: "Pending request"},
			},
		}},
	}}
	a.savePreferences()
	prefs, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	restored := NewApp()
	restored.DisableLiveTerminal()
	restored.ApplyPreferences(path, prefs)
	if len(restored.Threads) != 1 || len(restored.Threads[0].Messages) != 1 {
		t.Fatal("conversation was not restored")
	}
	msg := restored.Threads[0].Messages[0]
	if len(msg.PlanSteps) != 1 || msg.Usage == nil || msg.Usage.ThinkingTokens != 10 {
		t.Fatalf("plan or usage missing after reload: %+v", msg)
	}
	row := msg.Tools.Items[0]
	if row.ParentID != "parent" || !row.Failed || row.Approval != "denied" {
		t.Fatalf("tool history lost: %+v", row)
	}
	if row := msg.Tools.Items[1]; row.HookName != "PreToolUse:Bash" {
		t.Fatalf("hook name lost after reloading history: %+v", row)
	}
	if len(msg.Approvals) != 1 || msg.Approvals[0].State != ApprovalDenied {
		t.Fatalf("approval history lost or pending request reactivated: %+v", msg.Approvals)
	}
}

func TestHookStopDoesNotFinishActiveStream(t *testing.T) {
	a := &App{}
	a.DisableLiveTerminal()
	th := &Thread{ID: "example-thread", IsDemo: true, Status: StatusRunning}
	th.RunHandle = agent.NewRunHandle(func() {}, make(chan struct{}))
	a.Threads = []*Thread{th}
	a.handleHookEvent(agent.HookEvent{ThreadID: th.ID, EventName: "Stop"})
	if th.Status != StatusRunning {
		t.Fatalf("hook reported completion before the runner finished: %v", th.Status)
	}
}

func TestReadingPRFixtureDoesNotShowCreatedBadge(t *testing.T) {
	a := &App{}
	a.DisableLiveTerminal()
	th := &Thread{IsDemo: true}
	msg := &Message{}
	a.applyAgentEvent(th, msg, agent.Event{
		Kind: agent.EventToolStart, ToolID: "read",
		ToolLabel:   "Run sed -n '1,4p' fixture.txt",
		ToolCommand: "sed -n '1,4p' fixture.txt",
	}, nil, false)
	code := 0
	a.applyAgentEvent(th, msg, agent.Event{
		Kind: agent.EventToolEnd, ToolID: "read", ToolExitCode: &code,
		ToolDetail: "gh pr create --title \"Synthetic example\"\nhttps://github.com/example-owner/example-project/pull/17",
	}, nil, false)

	if msg.CreatedPR != nil {
		t.Fatalf("fixture output was mistaken for a created PR: %+v", msg.CreatedPR)
	}
}

func TestCreatedPRRequiresCreationResult(t *testing.T) {
	const prURL = "https://github.com/example-owner/example-project/pull/17"
	const ghCreate = "gh pr create --fill"
	for _, tc := range []struct {
		name, command, output string
	}{
		{"quoted command", "printf '%s' 'gh pr create --fill'", prURL},
		{"preview", ghCreate + " --dry-run", prURL},
		{"referenced link", ghCreate, "Related PR: " + prURL},
		{"ambiguous URLs", ghCreate, prURL + "\nhttps://github.com/example-owner/another-example/pull/18"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if badge := extractCreatedPR(tc.command, tc.output); badge != nil {
				t.Fatalf("unexpected PR card from %q: %+v", tc.command, badge)
			}
		})
	}
	if badge := extractCreatedPR(ghCreate, "Warning: synthetic warning\r\n"+prURL+"\r\n"); badge == nil || badge.URL != prURL {
		t.Fatalf("valid PR result was not recognized: %+v", badge)
	}
}

func TestCodexStatusInsertsParagraphBreakBetweenTextItems(t *testing.T) {
	a := &App{}
	a.DisableLiveTerminal()
	th := &Thread{IsDemo: true, Provider: ProviderCodex}
	msg := &Message{ThinkingLive: true}
	a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventText, Text: "First paragraph."}, nil, false)
	a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventStatus, Text: "Located sample app"}, nil, false)
	a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventText, Text: "Second paragraph."}, nil, false)

	if msg.Text != "First paragraph.\n\nSecond paragraph." {
		t.Fatalf("expected paragraph break across status event, got %q", msg.Text)
	}
	if msg.Tools == nil || len(msg.Tools.Items) != 1 || msg.Tools.Items[0].Kind != "status" || msg.Tools.Items[0].Label != "Located sample app" {
		t.Fatalf("expected status item in work-log, got %+v", msg.Tools)
	}
}

func TestPersistedCodexDirectivesCleanedOnRestoreAndRender(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prefs.json")

	rawText := strings.Join([]string{
		"Step one finished.",
		"",
		`::browser-complete{title="Located sample app"}`,
		"",
		`::browser-complete{title="Checked preview window"}`,
		"",
		"All checks passed.",
	}, "\n")

	prefs := config.Preferences{
		Onboarded: true,
		Locale:    "en",
		Repos:     []config.SavedRepo{{ID: "repo-1", Name: "example", Path: dir, BaseBranch: "main"}},
		Threads: []config.SavedThread{{
			ID: "th-1", RepoID: "repo-1", Title: "Codex check", Branch: "feat/check",
			WorktreePath: dir, Provider: string(ProviderCodex), ModelLabel: "Codex",
			Messages: []config.SavedMessage{{
				ID: "m-1", IsUser: false, Text: rawText, WorkDuration: "12s",
			}},
		}},
	}

	a, tester := newHeadlessApp(false, "en")
	a.ApplyPreferences(path, prefs)
	if len(a.Threads) != 1 || len(a.Threads[0].Messages) != 1 {
		t.Fatalf("expected restored Codex thread and message, got %d threads", len(a.Threads))
	}
	msg := a.Threads[0].Messages[0]
	if msg.Text != "Step one finished.\n\nAll checks passed." {
		t.Fatalf("expected cleaned restored message text, got %q", msg.Text)
	}
	if msg.Tools == nil || len(msg.Tools.Items) != 2 {
		t.Fatalf("expected 2 migrated status items in work-log, got %+v", msg.Tools)
	}
	if msg.Tools.Items[0].Label != "Located sample app" || msg.Tools.Items[1].Label != "Checked preview window" {
		t.Fatalf("unexpected migrated status labels: %+v, %+v", msg.Tools.Items[0], msg.Tools.Items[1])
	}

	a.selectThread(a.Threads[0].ID)
	tester.Frame()
	if tester.HasText("::browser-complete") {
		t.Fatal("raw ::browser-complete directive leaked into rendered chat")
	}
	if !tester.HasText("Step one finished.") || !tester.HasText("All checks passed.") {
		t.Fatal("expected clean prose to render")
	}

	// Expand the work-log to verify the migrated status entries appear inside it.
	if err := tester.Click("Completed in 12s"); err != nil {
		t.Fatalf("failed to expand work-log: %v", err)
	}
	tester.Frame()
	tester.Advance(400 * time.Millisecond)
	if !tester.HasText("Located sample app") || !tester.HasText("Checked preview window") {
		t.Fatal("expected migrated browser-complete entries inside expanded work-log")
	}

	// Verify displayMessageText also strips unmigrated in-memory Codex directives
	// (protecting both rendering and Copy response).
	inMem := &Message{Text: "Before.\n\n::browser-complete{title=\"Sample step\"}\n\nAfter."}
	if got := displayMessageText(a.Threads[0], inMem); got != "Before.\n\nAfter." {
		t.Fatalf("displayMessageText = %q, want %q", got, "Before.\n\nAfter.")
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-codex-directive-light.png"), tester.Image())
		a.ThemeMode = 2
		tester.Frame()
		tester.Advance(400 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-codex-directive-dark.png"), tester.Image())
	}
}

func TestSemanticToolCallsRenderingAndPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prefs.json")

	a, tester := newDetailedHeadlessApp(false, "zh-Hans")
	a.PrefsPath = path
	for i := range a.Repos {
		a.Repos[i].IsDemo = false
		a.Repos[i].Path = dir
	}
	th := a.activeThread()
	th.IsDemo = false
	th.WorktreePath = dir
	msg := &Message{ID: "m-sem", WorkDuration: "6s", WorkOpen: true}
	th.Messages = []*Message{
		{ID: "m-sem-u", IsUser: true, Text: "Semanticize tool calls across providers"},
		msg,
	}

	exitZero := 0
	emit := func(ev agent.Event) { a.applyAgentEvent(th, msg, ev, nil, false) }
	emit(agent.Event{
		Kind:       agent.EventToolEnd,
		ToolID:     "t-read-ts",
		ToolKind:   "file",
		ToolAction: agent.ToolActionRead,
		ToolTarget: filepath.Join(dir, "src/jobs/market-etf-flows-update.ts") + ":120-271",
		ToolLabel:  "Read src/jobs/market-etf-flows-update.ts:120-271",
		ToolMeta:   "0.2s",
	})
	emit(agent.Event{
		Kind:       agent.EventToolEnd,
		ToolID:     "t-read-ts-test",
		ToolKind:   "file",
		ToolAction: agent.ToolActionRead,
		ToolTarget: filepath.Join(dir, "src/jobs/market-etf-flows-update.test.ts") + ":1-140",
		ToolLabel:  "Read src/jobs/market-etf-flows-update.test.ts:1-140",
		ToolMeta:   "0.1s",
	})
	emit(agent.Event{
		Kind:       agent.EventToolEnd,
		ToolID:     "t-read",
		ToolKind:   "file",
		ToolAction: agent.ToolActionRead,
		ToolTarget: filepath.Join(dir, "internal/ui/chat.go") + ":1-200",
		ToolLabel:  "Read internal/ui/chat.go:1-200",
		ToolMeta:   "0.2s",
	})
	emit(agent.Event{
		Kind:       agent.EventToolEnd,
		ToolID:     "t-search",
		ToolKind:   "search",
		ToolAction: agent.ToolActionSearch,
		ToolTarget: "ToolAction · " + filepath.Join(dir, "internal/agent"),
		ToolLabel:  "Search ToolAction",
		ToolMeta:   "0.3s",
	})
	emit(agent.Event{
		Kind:       agent.EventToolEnd,
		ToolID:     "t-write",
		ToolKind:   "edit",
		ToolAction: agent.ToolActionWrite,
		ToolTarget: filepath.Join(dir, "internal/agent/tool_semantic.go"),
		ToolLabel:  "Create internal/agent/tool_semantic.go",
		ToolMeta:   "0.5s",
	})
	emit(agent.Event{
		Kind:         agent.EventToolEnd,
		ToolID:       "t-cmd",
		ToolKind:     "command",
		ToolAction:   agent.ToolActionCommand,
		ToolTarget:   "CGO_ENABLED=0 go test ./...",
		ToolSummary:  "Run unit test suite",
		ToolCommand:  `/bin/zsh -lc "CGO_ENABLED=0 go test ./..."`,
		ToolLabel:    "CGO_ENABLED=0 go test ./...",
		ToolDetail:   "ok  mycode/internal/agent 0.6s",
		ToolExitCode: &exitZero,
		ToolMeta:     "1.4s",
	})
	emit(agent.Event{
		Kind:       agent.EventToolEnd,
		ToolID:     "t-web",
		ToolKind:   "web",
		ToolAction: agent.ToolActionWebSearch,
		ToolTarget: "golang singleflight",
		ToolLabel:  "Web search golang singleflight",
		ToolMeta:   "0.8s",
	})
	emit(agent.Event{
		Kind:       agent.EventToolEnd,
		ToolID:     "t-mcp",
		ToolKind:   "mcp",
		ToolAction: agent.ToolActionMCP,
		ToolTarget: "github / list_issues",
		ToolLabel:  "MCP github / list_issues",
		ToolMeta:   "0.4s",
	})

	msg.WorkOpen = true
	msg.Tools.Open = true
	a.Sync()
	tester.Frame()

	// Verify Chinese semantic verbs, file-type badges, #L anchors, command summary, and categorized summary header.
	for _, want := range []string{
		"已查看 GitHub 议题列表、已读取 3 个文件、已搜索 1 次、已搜索网页 1 次、已编辑 1 个文件、已运行 1 条命令",
		"读取",
		"TS",
		"market-etf-flows-update.ts",
		"#L120-271",
		"market-etf-flows-update.test.ts",
		"#L1-140",
		"GO",
		"chat.go",
		"#L1-200",
		"internal/ui",
		"ToolAction · internal/agent",
		"创建",
		"tool_semantic.go",
		"运行",
		"Run unit test suite",
		"联网搜索",
		"golang singleflight",
		"已查看 GitHub 议题列表",
	} {
		if !tester.HasText(want) {
			t.Fatalf("expected zh-Hans semantic UI text %q to be visible", want)
		}
	}

	// Expand the summarized command row and verify the exact unwrapped command is preserved in detail.
	if err := tester.Click("已运行 Run unit test suite"); err != nil {
		t.Fatalf("click summarized command row: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if !tester.HasText("$ CGO_ENABLED=0 go test ./...") {
		t.Fatalf("expected expanded command detail to include unwrapped shell command")
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-semantic-tools-zh-light.png"), tester.Image())
		a.ThemeMode = 2
		a.Sync()
		tester.Frame()
		tester.Advance(400 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-semantic-tools-zh-dark.png"), tester.Image())
	}

	// Switch language live to English and verify all semantic verbs & summary update in place.
	a.LocaleOverride = "en"
	a.ThemeMode = 1
	a.Sync()
	tester.Frame()
	tester.Advance(400 * time.Millisecond)
	for _, want := range []string{
		"Listed GitHub issues, read 3 files, searched 1 time, Web searches: 1, edited 1 file, ran 1 command",
		"Read",
		"Created",
		"Ran",
		"Web search",
	} {
		if !tester.HasText(want) {
			t.Fatalf("expected en semantic UI text %q after live locale switch", want)
		}
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-semantic-tools-en-light.png"), tester.Image())
	}

	// Verify persistence round-trip retains structured Action/Target/Summary/command.
	a.savePreferences()
	prefs, err := storage.Load(path)
	if err != nil {
		t.Fatalf("storage.Load: %v", err)
	}
	restored := NewApp()
	restored.DisableLiveTerminal()
	restored.ApplyPreferences(path, prefs)
	var restoredCmd *ToolCallItem
	for _, rth := range restored.Threads {
		if rth.ID == th.ID {
			for _, rm := range rth.Messages {
				if rm.ID == msg.ID && rm.Tools != nil {
					for _, it := range rm.Tools.Items {
						if it.ID == "t-cmd" {
							restoredCmd = it
						}
					}
				}
			}
		}
	}
	if restoredCmd == nil || restoredCmd.Action != agent.ToolActionCommand || restoredCmd.Target != "CGO_ENABLED=0 go test ./..." || restoredCmd.Summary != "Run unit test suite" || restoredCmd.command == "" {
		t.Fatalf("semantic tool fields lost after persistence round-trip: %+v", restoredCmd)
	}
}

func TestLegacyTruncatedToolHistoryRendersCleanly(t *testing.T) {
	dir := t.TempDir()
	a, tester := newDetailedHeadlessApp(true, "zh-Hans")
	th := a.activeThread()
	th.WorktreePath = dir
	msg := &Message{
		ID:           "m-legacy-trunc",
		WorkDuration: "3s",
		WorkOpen:     true,
		Tools: &ToolCallGroup{
			ID:   "tg-legacy",
			Open: true,
			Items: []*ToolCallItem{
				{
					ID:     "tc-edit-recover",
					Kind:   "edit",
					Label:  "edit_file " + filepath.Join(dir, "internal/ui") + "/…",
					Detail: "Made 1 replacement in " + filepath.Join(dir, "internal/ui/chat.go") + " starting at line 10 (+1/-1 lines).",
					Meta:   "0.3s",
				},
				{
					ID:     "tc-read-trunc",
					Kind:   "file",
					Label:  "read_file " + filepath.Join(dir, "internal/ui") + "/…",
					Detail: "Showing lines 1-20 of 20\npackage mycodeui",
					Meta:   "0.2s",
				},
				{
					ID:    "tc-plan-legacy",
					Kind:  "file",
					Label: "update_steps Run update_steps",
					Meta:  "0.1s",
				},
			},
		},
	}
	th.Messages = []*Message{
		{ID: "m-legacy-u", IsUser: true, Text: "Legacy history check"},
		msg,
	}
	a.Sync()
	tester.Frame()

	// 1. Recoverable legacy edit_file renders full file badge + basename.
	if !tester.HasText("GO") || !tester.HasText("chat.go") {
		t.Fatalf("expected legacy truncated edit_file to recover chat.go with GO badge")
	}
	// 2. Unrecoverable truncated read_file renders clean relative truncated path (never bare "…").
	if !tester.HasText("internal/ui/…") {
		t.Fatalf("expected unrecoverable truncated read_file to render clean relative path internal/ui/…")
	}
	if tester.HasText("…") && !tester.HasText("internal/ui/…") {
		t.Fatalf("unexpected bare ellipsis filename")
	}
	// 3. Redundant "Run update_steps" title is stripped from plan rows.
	if !tester.HasText("更新计划") || tester.HasText("Run update_steps") {
		t.Fatalf("expected 更新计划 without redundant Run update_steps target")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-legacy-truncated-fix-dark.png"), tester.Image())
	}
}

func TestClickingToolFileRowOpensRightDiffPanel(t *testing.T) {
	a, tester := newDetailedHeadlessApp(true, "zh-Hans")
	th := a.activeThread()
	if th == nil || len(th.Messages) < 2 {
		t.Fatalf("expected seeded thread with messages")
	}
	msg := th.Messages[1]
	msg.WorkOpen = true
	msg.Tools.Open = true
	a.ShowDiff = false
	a.ActiveFileIdx = 0
	a.Sync()
	a.activeTab().chatScroll().ScrollTo(0, 0)
	tester.Frame()

	// 1. Clicking an edited file tool row opens the right Diff panel on that file.
	if err := tester.Click("编辑 routes.go"); err != nil {
		t.Fatalf("click 编辑 routes.go: %v", err)
	}
	if !a.ShowDiff || a.ActiveThreadID != th.ID || a.ActiveFileIdx != 1 {
		t.Fatalf("expected right Diff drawer open on routes.go (idx=1), got show=%v thread=%q idx=%d",
			a.ShowDiff, a.ActiveThreadID, a.ActiveFileIdx)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-tool-file-diff-dark.png"), tester.Image())
		a.ThemeMode = 1
		a.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-tool-file-diff-light.png"), tester.Image())
		a.ThemeMode = 2
		a.Sync()
		tester.Frame()
	}

	// 2. Clicking a created file tool row switches the right Diff panel to rate_limit.go.
	if err := tester.Click("创建 rate_limit.go"); err != nil {
		t.Fatalf("click 创建 rate_limit.go: %v", err)
	}
	if !a.ShowDiff || a.ActiveFileIdx != 0 {
		t.Fatalf("expected right Diff drawer switched to rate_limit.go (idx=0), got show=%v idx=%d",
			a.ShowDiff, a.ActiveFileIdx)
	}

	// 2.5. Clicking a read tool row ("读取 routes.go") also opens the right Diff panel on routes.go,
	// while its trailing chevron ("读取 routes.go detail") toggles the inline detail output.
	a.ShowDiff = false
	a.ActiveFileIdx = 0
	a.Sync()
	tester.Frame()
	if err := tester.Click("读取 routes.go"); err != nil {
		t.Fatalf("click 读取 routes.go: %v", err)
	}
	if !a.ShowDiff || a.ActiveFileIdx != 1 || a.activePreviewFile() != nil {
		t.Fatalf("expected 读取 routes.go to open right Diff panel on routes.go (idx=1), got show=%v idx=%d preview=%v",
			a.ShowDiff, a.ActiveFileIdx, a.activePreviewFile())
	}
	readItem := msg.Tools.Items[0]
	wasOpen := readItem.Open
	if err := tester.Click("读取 routes.go detail"); err != nil {
		t.Fatalf("click 读取 routes.go detail chevron: %v", err)
	}
	if readItem.Open == wasOpen {
		t.Fatalf("expected detail chevron to toggle inline output open state")
	}

	// 3. Clicking a failed edit row expands its error detail instead of opening Diff.
	a.ShowDiff = false
	failItem := &ToolCallItem{
		ID:     "tc-fail-edit",
		Kind:   "edit",
		Action: agent.ToolActionEdit,
		Target: "internal/api/readonly.go",
		Label:  "Edit internal/api/readonly.go",
		Failed: true,
		Detail: "PermissionError: file is read-only",
	}
	msg.Tools.Items = append(msg.Tools.Items, failItem)
	a.Sync()
	tester.Frame()
	if err := tester.Click("编辑 readonly.go"); err != nil {
		t.Fatalf("click failed edit row: %v", err)
	}
	if !failItem.Open || a.ShowDiff {
		t.Fatalf("expected failed edit click to expand detail without opening Diff, got open=%v showDiff=%v", failItem.Open, a.ShowDiff)
	}
	// Verify snapshot-only diff file (e.g. post-commit) opens in the right Diff drawer
	// via PreviewFile without polluting th.Files.
	origFileCount := len(th.Files)
	snapOnly := newDiffFile("snapshot.go", "internal/snap/snapshot.go", "A", "", "package snap\n")
	msg.InlineDiff = &InlineDiffBlock{Files: []*DiffFile{snapOnly}}
	msg.Tools.Items = append(msg.Tools.Items, &ToolCallItem{
		ID:     "tc-snap-write",
		Kind:   "edit",
		Action: agent.ToolActionWrite,
		Target: "internal/snap/snapshot.go",
		Label:  "Create internal/snap/snapshot.go",
	})
	a.Sync()
	tester.Frame()
	// The expanded tool details above can push the new row below the viewport.
	scroll := a.activeTab().chatScroll()
	scroll.ScrollTo(0, scroll.MaxY())
	tester.Frame()
	if err := tester.Click("创建 snapshot.go"); err != nil {
		t.Fatalf("click 创建 snapshot.go: %v", err)
	}
	pf := a.activePreviewFile()
	if !a.ShowDiff || pf == nil || pf.Path != "internal/snap/snapshot.go" || len(th.Files) != origFileCount {
		t.Fatalf("expected snapshot-only file opened via PreviewFile without mutating th.Files, got show=%v preview=%v files=%d/%d",
			a.ShowDiff, pf, len(th.Files), origFileCount)
	}
	// Clicking a live changed file in the Diff drawer clears PreviewFile.
	if err := tester.Click("internal/api/routes.go"); err != nil {
		t.Fatalf("click live file in Diff panel: %v", err)
	}
	if a.activePreviewFile() != nil || a.ActiveFileIdx != 1 {
		t.Fatalf("expected clicking live diff list item to clear PreviewFile and select idx=1, got preview=%v idx=%d",
			a.activePreviewFile(), a.ActiveFileIdx)
	}
}

func TestToolFileImageClickOpensLightboxAndNonImageOpensEditorOrOS(t *testing.T) {
	dir := t.TempDir()
	shotDark := filepath.Join(dir, "shot_dark.png")
	shotLight := filepath.Join(dir, "shot_light.png")
	if err := os.WriteFile(shotDark, writeSyntheticPNGBytes(t, 48, 32), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shotLight, writeSyntheticPNGBytes(t, 48, 32), 0o644); err != nil {
		t.Fatal(err)
	}
	codeFile := filepath.Join(dir, "internal", "sample.go")
	if err := os.MkdirAll(filepath.Dir(codeFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codeFile, []byte("package internal\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pdfFile := filepath.Join(dir, "docs", "spec.pdf")
	if err := os.MkdirAll(filepath.Dir(pdfFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pdfFile, []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a, tester := newDetailedHeadlessApp(true, "zh-Hans")
	var openedEditorPath string
	var openedEditorLine int
	a.openEditorFileFunc = func(_ int, p string, line, _ int) {
		openedEditorPath = p
		openedEditorLine = line
	}
	var openedExternalPath string
	a.openURLFunc = func(u string) {
		openedExternalPath = u
	}

	th := a.activeThread()
	th.WorktreePath = dir
	msg := &Message{
		ID:           "m-file-open",
		WorkDuration: "2s",
		WorkOpen:     true,
		Tools: &ToolCallGroup{
			ID:   "tg-file-open",
			Open: true,
			Items: []*ToolCallItem{
				{
					ID:     "tc-img-1",
					Kind:   "file",
					Action: agent.ToolActionRead,
					Target: shotDark,
					Label:  "Read " + shotDark,
					Detail: "Showing binary file of type image/png",
				},
				{
					ID:     "tc-img-2",
					Kind:   "file",
					Action: agent.ToolActionRead,
					Target: shotLight,
					Label:  "Read " + shotLight,
					Detail: "Showing binary file of type image/png",
				},
				{
					ID:     "tc-code-nodetail",
					Kind:   "file",
					Action: agent.ToolActionRead,
					Target: codeFile + ":42-80",
					Label:  "Read internal/sample.go:42-80",
				},
				{
					ID:     "tc-pdf",
					Kind:   "file",
					Action: agent.ToolActionRead,
					Target: pdfFile,
					Label:  "Read docs/spec.pdf",
					Detail: "PDF metadata",
				},
			},
		},
	}
	th.Messages = []*Message{
		{ID: "m-file-open-u", IsUser: true, Text: "Inspect files"},
		msg,
	}
	a.Sync()
	tester.Frame()

	// 1. Clicking an image tool row opens MyCode's Lightbox with thread-wide image navigation.
	if err := tester.Click("读取 shot_dark.png"); err != nil {
		t.Fatalf("click image tool row: %v", err)
	}
	if a.LightboxImagePath != shotDark || len(a.LightboxImages) != 2 || a.LightboxIndex != 0 {
		t.Fatalf("expected Lightbox open on shot_dark.png (0/2), got path=%q idx=%d len=%d",
			a.LightboxImagePath, a.LightboxIndex, len(a.LightboxImages))
	}
	a.stepLightboxImage(+1)
	if a.LightboxImagePath != shotLight || a.LightboxIndex != 1 {
		t.Fatalf("expected Lightbox next image shot_light.png, got path=%q idx=%d", a.LightboxImagePath, a.LightboxIndex)
	}
	a.closeImageLightbox()
	a.Sync()
	tester.Frame()

	// 2. Clicking a code read row opens the file in MyCode's right-hand panel via
	// PreviewFile (without mutating th.Files), while the hover-revealed ↗ button
	// opens the file in the external IDE at its #L start line.
	origCount := len(th.Files)
	if err := tester.Click("读取 sample.go #L42-80"); err != nil {
		t.Fatalf("click code read row: %v", err)
	}
	pf := a.activePreviewFile()
	if !a.ShowDiff || pf == nil || pf.Path != "internal/sample.go" || !pf.PanelDiff.ExpandUnchanged || len(th.Files) != origCount {
		t.Fatalf("expected right panel read-only preview for internal/sample.go, got show=%v pf=%+v files=%d/%d",
			a.ShowDiff, pf, len(th.Files), origCount)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-read-file-preview-dark.png"), tester.Image())
		a.ThemeMode = 1
		a.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-read-file-preview-light.png"), tester.Image())
		a.ThemeMode = 2
		a.Sync()
		tester.Frame()
	}
	if err := tester.Click("在编辑器中打开 sample.go"); err != nil {
		t.Fatalf("click external editor button for sample.go: %v", err)
	}
	if openedEditorPath != codeFile || openedEditorLine != 42 {
		t.Fatalf("expected editor opened at (%q, line 42), got (%q, line %d)", codeFile, openedEditorPath, openedEditorLine)
	}

	// 3. Clicking a non-code document (PDF) opens it in the OS default app.
	if err := tester.Click("读取 spec.pdf"); err != nil {
		t.Fatalf("click PDF tool row: %v", err)
	}
	if openedExternalPath != pdfFile {
		t.Fatalf("expected OS external open on %q, got %q", pdfFile, openedExternalPath)
	}
}

func TestClickingReadRowInCleanGitWorktreeShowsBranchDiffOrPreview(t *testing.T) {
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=MyCode Test",
			"GIT_AUTHOR_EMAIL=test@mycode.local",
			"GIT_COMMITTER_NAME=MyCode Test",
			"GIT_COMMITTER_EMAIL=test@mycode.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.MkdirAll(filepath.Join(repo, "internal", "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "internal", "ui", "images.go"), []byte("package ui\n\nconst version = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "internal", "ui", "unchanged.go"), []byte("package ui\n\nfunc Untouched() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "-A")
	runGit("commit", "-m", "initial")

	// Commit a change to images.go on a feature branch so git status is clean.
	runGit("checkout", "-b", "feat/read-click")
	if err := os.WriteFile(filepath.Join(repo, "internal", "ui", "images.go"), []byte("package ui\n\nconst version = 2\nfunc NewHelper() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "-A")
	runGit("commit", "-m", "update images.go")

	a, tester := newDetailedHeadlessApp(true, "zh-Hans")
	th := a.activeThread()
	th.IsDemo = false
	th.WorktreePath = repo
	th.BaseBranch = "main"
	th.Files = nil
	th.Messages = []*Message{
		{ID: "m-git-u", IsUser: true, Text: "Inspect files"},
		{
			ID:           "m-git-a",
			WorkDuration: "3s",
			WorkOpen:     true,
			Tools: &ToolCallGroup{
				ID:   "tg-git",
				Open: true,
				Items: []*ToolCallItem{
					{
						ID:     "tc-read-committed",
						Kind:   "file",
						Action: agent.ToolActionRead,
						Target: filepath.Join(repo, "internal", "ui", "images.go") + ":1-4",
						Label:  "Read internal/ui/images.go:1-4",
						Detail: "Showing lines 1-4 of 4",
					},
					{
						ID:     "tc-read-unchanged",
						Kind:   "file",
						Action: agent.ToolActionRead,
						Target: filepath.Join(repo, "internal", "ui", "unchanged.go") + ":1-3",
						Label:  "Read internal/ui/unchanged.go:1-3",
						Detail: "Showing lines 1-3 of 3",
					},
				},
			},
		},
	}
	a.ShowDiff = false
	a.Sync()
	tester.Frame()

	// 1. Clicking a read row for a file committed on the branch loads its branch diff.
	if err := tester.Click("读取 images.go #L1-4"); err != nil {
		t.Fatalf("click committed read row: %v", err)
	}
	a.diffRefreshWG.Wait()
	tester.Frame()

	pf := a.activePreviewFile()
	if !a.ShowDiff || pf == nil || pf.Path != "internal/ui/images.go" || pf.Added == 0 || pf.PanelDiff.ExpandUnchanged {
		t.Fatalf("expected branch diff preview for images.go, got show=%v pf=%+v", a.ShowDiff, pf)
	}
	if len(th.Files) != 0 {
		t.Fatalf("expected clean working-tree th.Files to stay empty, got %d", len(th.Files))
	}

	// 2. Clicking a read row for an unchanged file shows full read-only preview.
	if err := tester.Click("读取 unchanged.go #L1-3"); err != nil {
		t.Fatalf("click unchanged read row: %v", err)
	}
	a.diffRefreshWG.Wait()
	tester.Frame()

	pf = a.activePreviewFile()
	if !a.ShowDiff || pf == nil || pf.Path != "internal/ui/unchanged.go" || !pf.PanelDiff.ExpandUnchanged {
		t.Fatalf("expected read-only preview for unchanged.go, got show=%v pf=%+v", a.ShowDiff, pf)
	}
	if len(th.Files) != 0 {
		t.Fatalf("expected clean working-tree th.Files to stay empty, got %d", len(th.Files))
	}

	// 3. Closing the Diff tab in the right panel clears PreviewFile.
	if err := tester.Click("关闭 变更"); err != nil {
		t.Fatalf("click close Diff tab: %v", err)
	}
	if a.ShowDiff || a.activePreviewFile() != nil {
		t.Fatalf("expected Diff panel closed and PreviewFile cleared, got show=%v pf=%v", a.ShowDiff, a.activePreviewFile())
	}
}

func TestDiffPanelMarkdownPreviewModesAndToggle(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "docs", "DESIGN.md")
	if err := os.MkdirAll(filepath.Dir(docPath), 0o755); err != nil {
		t.Fatal(err)
	}
	docContent := "# Architecture Spec\n\nSummary paragraph with `inline_code` and **bold** text.\n\n- Native GPU rendering\n- Zero WebView overhead\n\n```go\nfunc Hello() string { return \"mycode\" }\n```\n"
	if err := os.WriteFile(docPath, []byte(docContent), 0o644); err != nil {
		t.Fatal(err)
	}

	a, tester := newHeadlessApp(true, "zh-Hans")
	th := a.activeThread()
	th.WorktreePath = dir
	th.Status = StatusReady
	th.Files = []*DiffFile{
		newDiffFile("PLAN.md", "docs/PLAN.md", "A", "", "# Implementation Plan\n\n1. Add Markdown preview\n2. Add toggle\n"),
		newDiffFile("README.md", "README.md", "M", "# MyCode\n\nOld tagline.\n", "# MyCode\n\nNew tagline.\n"),
		newDiffFile("OLD.md", "docs/OLD.md", "D", "# Deprecated\n", ""),
	}
	th.Messages = []*Message{
		{ID: "m-md-u", IsUser: true, Text: "Review docs"},
		{
			ID:           "m-md-a",
			WorkDuration: "2s",
			WorkOpen:     true,
			Tools: &ToolCallGroup{
				ID:   "tg-md",
				Open: true,
				Items: []*ToolCallItem{
					{
						ID:     "tc-read-md",
						Kind:   "file",
						Action: agent.ToolActionRead,
						Target: docPath,
						Label:  "Read docs/DESIGN.md",
						Detail: "Showing lines 1-10 of 10",
					},
				},
			},
		},
	}
	a.ShowDiff = false
	a.Sync()
	tester.Frame()

	// 1. Clicking an unchanged read .md file opens rendered Markdown preview by default
	// with 预览 / 源码 toggle (and hides 单栏/双栏).
	if err := tester.Click("读取 DESIGN.md"); err != nil {
		t.Fatalf("click 读取 DESIGN.md: %v", err)
	}
	cur := a.activeDiffPanelFile()
	if !a.ShowDiff || cur == nil || cur.Path != "docs/DESIGN.md" {
		t.Fatalf("expected DESIGN.md open in right panel, got show=%v cur=%+v", a.ShowDiff, cur)
	}
	if !a.isShowingMarkdownPreview(th, cur) {
		t.Fatalf("expected unchanged read .md to default to rendered Markdown preview")
	}
	if dirOut := os.Getenv("MYCODE_SCREENSHOT_DIR"); dirOut != "" {
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dirOut, "mycode-md-preview-dark.png"), tester.Image())
		a.ThemeMode = 1
		a.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dirOut, "mycode-md-preview-light.png"), tester.Image())
		a.ThemeMode = 2
		a.Sync()
		tester.Frame()
	}

	// Clicking 源码 switches unchanged .md preview to raw source; clicking 预览 switches back.
	if err := tester.Click("源码"); err != nil {
		t.Fatalf("click 源码 toggle: %v", err)
	}
	if a.isShowingMarkdownPreview(th, cur) {
		t.Fatalf("expected 源码 toggle to switch to source view")
	}
	if err := tester.Click("预览"); err != nil {
		t.Fatalf("click 预览 toggle: %v", err)
	}
	if !a.isShowingMarkdownPreview(th, cur) {
		t.Fatalf("expected 预览 toggle to switch back to rendered Markdown")
	}

	// 2. Added .md file (docs/PLAN.md):
	//    - While agent is running (StatusRunning): defaults to Diff.
	//    - Once agent finishes (StatusReady): automatically switches to rendered Markdown preview.
	th.Status = StatusRunning
	a.clearPreviewFile()
	a.ActiveFileIdx = 0
	a.Sync()
	tester.Frame()
	if a.isShowingMarkdownPreview(th, th.Files[0]) {
		t.Fatalf("expected added .md to show Diff while thread StatusRunning")
	}
	th.Status = StatusReady
	a.Sync()
	tester.Frame()
	if !a.isShowingMarkdownPreview(th, th.Files[0]) {
		t.Fatalf("expected added .md to default to rendered Markdown once execution finishes")
	}
	// User can still toggle to Diff explicitly.
	if err := tester.Click("Diff"); err != nil {
		t.Fatalf("click Diff toggle on added .md: %v", err)
	}
	if a.isShowingMarkdownPreview(th, th.Files[0]) {
		t.Fatalf("expected clicking Diff to override added .md to Diff view")
	}

	// 3. Modified .md file (README.md): defaults to Diff even when finished, and can toggle to 预览.
	if err := tester.Click("README.md"); err != nil {
		t.Fatalf("select modified README.md: %v", err)
	}
	if a.isShowingMarkdownPreview(th, th.Files[1]) {
		t.Fatalf("expected modified .md (ChangeKind=M) to default to Diff view")
	}
	if err := tester.Click("预览"); err != nil {
		t.Fatalf("click 预览 on modified README.md: %v", err)
	}
	if !a.isShowingMarkdownPreview(th, th.Files[1]) {
		t.Fatalf("expected clicking 预览 on modified README.md to render Markdown")
	}

	// 4. Deleted .md file (docs/OLD.md): never offers Markdown preview.
	if err := tester.Click("docs/OLD.md"); err != nil {
		t.Fatalf("select deleted docs/OLD.md: %v", err)
	}
	if canPreviewMarkdown(th.Files[2]) || a.isShowingMarkdownPreview(th, th.Files[2]) {
		t.Fatalf("expected deleted .md to always stay in Diff view")
	}
}

func TestStreamBurstUpdatesChatOncePerFrame(t *testing.T) {
	for _, dark := range []bool{false, true} {
		a, tester := newHeadlessApp(dark, "en")
		runner := make(streamRunner, 1)
		a.Runner = runner
		th := a.activeThread()
		msg := &Message{ID: "stream"}
		th.Messages = []*Message{msg}
		a.launchAgentTurn(th, msg, "sample")
		a.Sync()
		tester.Frame()
		emit := <-runner
		output, sidebar, diff := th.outputRev.Peek(), a.sig.sidebarRev.Peek(), a.sig.diffRev.Peek()
		for _, text := range []string{"first", " and ", "second"} {
			emit(agent.Event{Kind: agent.EventText, Text: text})
		}
		tester.Frame()
		if msg.Text != "first and second" || msg.textSig == nil || msg.textSig.Peek() != "first and second" {
			t.Fatalf("stream not displayed in order: %q", msg.Text)
		}
		if th.outputRev.Peek() != output+1 || a.sig.sidebarRev.Peek() != sidebar || a.sig.diffRev.Peek() != diff {
			t.Fatalf("burst invalidations: chat %d, sidebar %d, diff %d", th.outputRev.Peek()-output, a.sig.sidebarRev.Peek()-sidebar, a.sig.diffRev.Peek()-diff)
		}
		emit(agent.Event{Kind: agent.EventText, Text: " end"})
		emit(agent.Event{Kind: agent.EventDone})
		tester.Frame()
		if th.Status != StatusReady || msg.ThinkingLive || msg.textSig.Peek() != "first and second end" {
			t.Fatal("turn completion lost the last chunk or status")
		}
	}
}

func TestAgentStartFailureRecordsOriginalError(t *testing.T) {
	a, tt := newHeadlessApp(false, "zh-Hans")
	defer a.Close()
	a.NotifyComplete = false
	launchErr := errors.New("sample runner could not start")
	a.Runner = zcodeTestRunnerFunc(func(context.Context, agent.RunRequest, func(agent.Event)) (*agent.RunHandle, error) {
		return nil, launchErr
	})
	th := a.activeThread()
	msg := &Message{ID: "sample-turn"}
	th.Messages = []*Message{msg}
	a.launchAgentTurn(th, msg, "sample prompt")
	frameUntil(t, tt, "failed launch", func() bool { return th.RunHandle == nil })
	if msg.outcome != agent.TurnFailed || msg.lastError != launchErr.Error() || !strings.Contains(msg.Text, launchErr.Error()) {
		t.Fatalf("outcome=%q lastError=%q text=%q", msg.outcome, msg.lastError, msg.Text)
	}
}

func TestHideHookOutputSettingHidesHookRows(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	th := a.activeThread()
	th.Provider = ProviderCodex
	msg := &Message{ID: "synthetic-turn", WorkOpen: true}
	th.Messages = []*Message{msg}
	th.Status = StatusReady
	a.Sync()
	emit := func(ev agent.Event) { a.applyAgentEvent(th, msg, ev, nil, false) }
	emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "codex-hook-1", ToolKind: "status", ToolLabel: "PreToolUse · sample",
		ToolHookName: "PreToolUse", ToolTarget: "/mock/hooks.json", ToolDetail: "Synthetic hook output"})
	emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "plain-status", ToolKind: "status", ToolLabel: "Context compacted"})
	emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "command", ToolKind: "command", ToolLabel: "Run sample"})
	tester.Frame()
	hookRow, plainStatusRow, commandRow := "PreToolUse · sample", "Context compacted", "Ran 1 command"
	hasRow := func(label string) bool {
		role := ui.RoleButton
		if label == plainStatusRow {
			role = ui.RoleStatus
		}
		_, ok := tester.AccessByRole(role, label)
		if label == commandRow {
			return ok && tester.HasExactText("$ sample")
		}
		return ok
	}
	if !hasRow(hookRow) || !hasRow(plainStatusRow) || !hasRow(commandRow) {
		t.Fatalf("hook, status, and command rows should all be visible by default (hook=%v status=%v command=%v)",
			hasRow(hookRow), hasRow(plainStatusRow), hasRow(commandRow))
	}

	// Hiding hook output removes only hook rows; other status rows stay.
	a.HideHookOutput = true
	a.markChat()
	tester.Frame()
	if hasRow(hookRow) || tester.HasText("Synthetic hook output") {
		t.Fatal("hook rows should be hidden when HideHookOutput is set")
	}
	if !hasRow(plainStatusRow) || !hasRow(commandRow) {
		t.Fatalf("non-hook status and command rows must stay visible (status=%v command=%v)",
			hasRow(plainStatusRow), hasRow(commandRow))
	}

	// Toggling the setting back restores the rows without reloading the thread.
	a.HideHookOutput = false
	a.markChat()
	tester.Frame()
	if !hasRow(hookRow) || !hasRow(plainStatusRow) || !hasRow(commandRow) {
		t.Fatalf("hook rows should return when the setting is turned back on (hook=%v status=%v command=%v)",
			hasRow(hookRow), hasRow(plainStatusRow), hasRow(commandRow))
	}
}

func TestHideHookOutputSettingSwitchPersists(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
	a.PrefsPath = prefsPath

	a.OpenSettings()
	tester.Frame()
	if err := tester.Click("Chat"); err != nil {
		t.Fatalf("open Chat settings section: %v", err)
	}
	tester.Frame()
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-show-hook-output-en.png"), tester.Image())
	}
	if err := tester.Click("Toggle Show hook output"); err != nil {
		t.Fatalf("toggle show-hook-output switch off: %v", err)
	}
	if !a.HideHookOutput {
		t.Fatal("expected HideHookOutput=true after toggling the switch off")
	}
	saved, err := storage.Load(prefsPath)
	if err != nil || !saved.HideHookOutput {
		t.Fatalf("expected HideHookOutput persisted, got %+v err=%v", saved, err)
	}

	if err := tester.Click("Toggle Show hook output"); err != nil {
		t.Fatalf("toggle show-hook-output switch back on: %v", err)
	}
	if a.HideHookOutput {
		t.Fatal("expected HideHookOutput=false after toggling the switch back on")
	}
	saved, err = storage.Load(prefsPath)
	if err != nil || saved.HideHookOutput {
		t.Fatalf("expected HideHookOutput cleared after re-enabling, got %+v err=%v", saved, err)
	}
}

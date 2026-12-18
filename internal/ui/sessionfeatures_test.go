package mycodeui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

func TestACPCLISessionSettingsPicker(t *testing.T) {
	for _, tc := range []struct {
		locale, plan, current, contextWindow string
		theme                                int
	}{
		{"en", "Plan", "Current mode · Manual", "Context window", 1},
		{"zh-Hans", "规划模式", "当前模式 · 手动审批", "上下文窗口", 2},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			app := NewApp()
			app.DisableLiveTerminal()
			t.Cleanup(app.Close)
			registerOfficialTestAgentPlugins(t, app, ProviderCodeBuddy)
			runner := &sessionConfigRunner{requests: make(chan agent.RunRequest, 1)}
			app.Runner = runner
			app.ShowOnboarding = false
			app.ThemeMode, app.LocaleOverride = tc.theme, tc.locale
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			app.clearDemoData()
			msg := &Message{ID: "mock-response", Text: "Mock response"}
			th := &Thread{
				ID: "mock-codebuddy-thread", Title: "Mock session", Provider: ProviderCodeBuddy,
				SessionID: "mock-session", Workspace: WorkspaceQuick, Mode: agent.ModePlan,
				Status: StatusReady, Messages: []*Message{msg},
			}
			app.Threads = []*Thread{th}
			app.ActiveThreadID = th.ID
			app.resetChatPanes()
			tester := ui.NewTester(app.View, 880, 580)
			tester.SetLocale(tc.locale)
			app.applyAgentEvent(th, msg, agent.Event{
				Kind: agent.EventSessionConfig, SessionID: th.SessionID, SessionConfig: &agent.SessionConfig{
					Mode: agent.ModeCodeBuddyManual,
					ContextWindow: &agent.ContextWindowConfig{
						Current: "200000",
						Choices: []agent.ContextWindowChoice{{Value: "200000", Label: "200K"}, {Value: "1000000", Label: "1M"}},
					},
				},
			}, nil, false)
			tester.Frame()

			if err := tester.Click(tc.plan + " ▾"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			if !tester.HasText(tc.current) || th.Mode != agent.ModePlan {
				t.Fatalf("reported mode missing or changed the next turn's permission setting: %q", th.Mode)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-codebuddy-session-mode-"+tc.locale+".png"), tester.Image())
			}
			if err := tester.Click(tc.plan); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click("CodeBuddy ▾"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			if !tester.HasText(tc.contextWindow) {
				t.Fatalf("context window chooser is missing")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mycode-codebuddy-context-"+tc.locale+".png"), tester.Image())
			}
			if err := tester.Click("1M"); err != nil {
				t.Fatal(err)
			}
			prefs, err := storage.Load(app.PrefsPath)
			if err != nil || len(prefs.Threads) != 1 || prefs.Threads[0].ContextWindowID != "1000000" || th.ContextWindow != 200000 {
				t.Fatalf("selected budget was not saved separately from actual usage: threads=%+v, actual=%d, err=%v", prefs.Threads, th.ContextWindow, err)
			}
			req := captureSessionFollowup(t, app, th, runner)
			tester.Frame()
			if req.SessionID != "mock-session" || req.ContextWindow != "1000000" {
				t.Fatalf("next prompt missing selected budget: %+v", req)
			}
		})
	}
}

type sessionConfigRunner struct {
	requests chan agent.RunRequest
	finish   chan struct{}
}

func (r *sessionConfigRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	r.requests <- req
	select {
	case <-r.finish:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	done := make(chan struct{})
	onEvent(agent.Event{Kind: agent.EventDone})
	close(done)
	return agent.NewRunHandle(func() {}, done), nil
}

func captureSessionFollowup(t *testing.T, app *App, th *Thread, runner *sessionConfigRunner) agent.RunRequest {
	t.Helper()
	runner.finish = make(chan struct{})
	msg := &Message{ID: "mock-followup"}
	th.Messages = append(th.Messages, msg)
	app.launchAgentTurn(th, msg, "Mock follow-up")
	handle := th.RunHandle
	select {
	case req := <-runner.requests:
		close(runner.finish)
		select {
		case <-handle.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("fixture follow-up did not finish")
		}
		return req
	case <-time.After(5 * time.Second):
		t.Fatal("fixture did not receive a follow-up")
		return agent.RunRequest{}
	}
}

func TestOhMyPiSteerAcceptedAsTurnEnds(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	t.Cleanup(app.Close)
	reply := &Message{ID: "mock-answer", Text: "Mock response"}
	th := &Thread{
		ID: "mock-thread", Provider: ProviderOhMyPi, Status: StatusRunning,
		Messages: []*Message{reply}, runningMessage: reply,
	}
	app.Threads = []*Thread{th}
	th.RunHandle = agent.NewRunHandle(func() {}, make(chan struct{})).WithSteer(func(_ string, _ []string) bool {
		th.RunHandle, th.runningMessage, th.Status = nil, nil, StatusReady
		return true
	})
	if !app.trySteerActiveRun(nil, th, reply, QueuedMessage{Text: "Append mock requirement"}) {
		t.Fatal("expected the admitted steering request to be handled")
	}
	if th.Status != StatusReady || th.runningMessage != nil || len(th.Messages) != 2 || !th.Messages[1].IsUser {
		t.Fatalf("completed turn gained a second reply: status=%v, messages=%v", th.Status, th.Messages)
	}
}

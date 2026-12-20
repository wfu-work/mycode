package mycodeui

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/remote"
	"mycode/internal/storage"
)

type recordingRecoveryRunner struct {
	mu      sync.Mutex
	reqs    []agent.RunRequest
	reply   string
	blockCh chan struct{}
}

func (r *recordingRecoveryRunner) Start(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	reply := r.reply
	blockCh := r.blockCh
	r.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		if blockCh != nil {
			select {
			case <-blockCh:
			case <-ctx.Done():
				emit(agent.Event{Kind: agent.EventDone, Outcome: agent.TurnCancelled})
				return
			}
		}
		if reply != "" {
			emit(agent.Event{Kind: agent.EventText, Text: reply})
		}
		emit(agent.Event{Kind: agent.EventDone})
	}()
	return agent.NewRunHandle(nil, done), nil
}

func (r *recordingRecoveryRunner) requests() []agent.RunRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]agent.RunRequest, len(r.reqs))
	copy(out, r.reqs)
	return out
}

type daemonLostBackgroundClient struct {
	events []remote.DesktopEvent
}

func (c *daemonLostBackgroundClient) Start(context.Context, string, remote.DesktopRunRequest) error {
	return nil
}

func (c *daemonLostBackgroundClient) Watch(_ context.Context, _ string, emit func(remote.DesktopEvent)) error {
	for _, ev := range c.events {
		emit(ev)
	}
	return nil
}

func (c *daemonLostBackgroundClient) Action(context.Context, string, remote.DesktopAction) error {
	return nil
}

func (c *daemonLostBackgroundClient) Acknowledge(string) {}
func (c *daemonLostBackgroundClient) CloseThread(string) {}

func newRecoveryTestPrefs(prompt, sid string, pending bool, autoCount int, mode int) config.Preferences {
	prefs := config.DefaultPreferences()
	prefs.Onboarded = true
	prefs.Locale = "zh-Hans"
	prefs.RestartRecoveryMode = mode
	prefs.Threads = []config.SavedThread{{
		ID:        "th-rec-1",
		Title:     "项目分析与评估",
		Workspace: string(WorkspaceQuick),
		Provider:  string(ProviderAntigravity),
		SessionID: sid,
		Messages: []config.SavedMessage{
			{ID: "msg-u-1", IsUser: true, Text: prompt},
			{
				ID:           "msg-a-2",
				WorkDuration: "1m 27s",
				Outcome:      string(agent.TurnInterrupted),
				Recovery: &config.SavedTurnRecovery{
					Prompt:          prompt,
					SessionID:       sid,
					StartedAt:       time.Now().Add(-90 * time.Second),
					Reason:          "restart",
					AutoResumeCount: autoCount,
					Pending:         pending,
				},
			},
		},
	}}
	return prefs
}

func TestSessionRecoveryLayer3ReconcilesCompletedTurnWithoutRespending(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	prefs := newRecoveryTestPrefs("帮我分析下这个项目", "agy-sess-reconcile", true, 0, config.RestartRecoveryPrompt)

	app, tester := newHeadlessApp(true, "zh-Hans")
	runner := &recordingRecoveryRunner{reply: "should-not-run"}
	app.Runner = runner
	app.NotifyComplete = false
	app.ApplyPreferences(prefsPath, prefs)
	app.reconcileSessionFunc = func(_ context.Context, req agent.ReconcileRequest) (agent.ReconcileResult, bool) {
		if req.SessionID != "agy-sess-reconcile" || req.Provider != agent.ProviderAntigravity {
			return agent.ReconcileResult{}, false
		}
		return agent.ReconcileResult{
			Completed:    true,
			ReplyText:    "项目分析已完成：核心架构清晰。",
			WorkDuration: "1m 35s",
			Usage:        &agent.UsageStats{TotalTokens: 64200, ContextUsed: 62000},
			Source:       "antigravity_transcript",
		}, true
	}

	app.RecoverInterruptedSessions()
	frameUntil(t, tester, "reconciled completion", func() bool {
		th := app.threadByID("th-rec-1")
		return th != nil && len(th.Messages) == 2 && th.Messages[1].recovery == nil && !th.Messages[1].reconciling
	})

	th := app.threadByID("th-rec-1")
	msg := th.Messages[1]
	if msg.Text != "项目分析已完成：核心架构清晰。" {
		t.Fatalf("expected hydrated reply text, got %q", msg.Text)
	}
	if msg.outcome != "" || msg.recovery != nil {
		t.Fatalf("expected clean completed message, got outcome=%q recovery=%+v", msg.outcome, msg.recovery)
	}
	if msg.Usage == nil || msg.Usage.TotalTokens != 64200 {
		t.Fatalf("expected hydrated usage stats, got %+v", msg.Usage)
	}
	if len(runner.requests()) != 0 {
		t.Fatalf("expected zero agent re-runs when upstream already completed, got %d", len(runner.requests()))
	}
	if !tester.HasText("项目分析已完成：核心架构清晰。") {
		t.Fatal("expected reconciled reply text visible in chat canvas")
	}
	if tester.HasText(app.t("recovery.cardTitleRestart")) {
		t.Fatal("expected no recovery card once upstream turn was reconciled")
	}
}

func TestSessionRecoveryLayer2PromptCardContinueRetryDismiss(t *testing.T) {
	for _, tc := range []struct {
		name   string
		locale string
		dark   bool
		action string // "continue", "retry", "dismiss"
	}{
		{"zh_continue", "zh-Hans", true, "continue"},
		{"en_retry", "en", false, "retry"},
		{"zh_dismiss", "zh-Hans", false, "dismiss"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefsPath := filepath.Join(t.TempDir(), "preferences.json")
			prefs := newRecoveryTestPrefs("帮我分析下这个项目", "sess-ctx-1", true, 0, config.RestartRecoveryPrompt)
			prefs.Locale = tc.locale

			app, tester := newHeadlessApp(tc.dark, tc.locale)
			runner := &recordingRecoveryRunner{reply: "续跑完成。"}
			app.Runner = runner
			app.BackgroundRuns = false
			app.NotifyComplete = false
			app.ApplyPreferences(prefsPath, prefs)
			app.reconcileSessionFunc = func(context.Context, agent.ReconcileRequest) (agent.ReconcileResult, bool) {
				return agent.ReconcileResult{}, false
			}

			app.RecoverInterruptedSessions()
			frameUntil(t, tester, "recovery card shown", func() bool {
				th := app.threadByID("th-rec-1")
				return th != nil && len(th.Messages) == 2 && !th.Messages[1].reconciling && th.hasPendingRecovery()
			})
			tester.Frame()

			if !tester.HasText(app.t("status.interrupted")) {
				t.Fatalf("expected amber interrupted status pill %q", app.t("status.interrupted"))
			}
			if !tester.HasText(app.t("recovery.cardTitleRestart")) || !tester.HasText(app.t("recovery.contextPreserved")) {
				t.Fatal("expected recovery card title and context-preserved badge")
			}

			th := app.threadByID("th-rec-1")
			switch tc.action {
			case "continue":
				if err := tester.Click(app.t("recovery.continueAction")); err != nil {
					t.Fatalf("failed to click continue button %q: %v", app.t("recovery.continueAction"), err)
				}
				frameUntil(t, tester, "continued turn finished", func() bool {
					return len(runner.requests()) == 1 && th.Status == StatusReady && len(th.Messages) == 4
				})
				req := runner.requests()[0]
				if req.SessionID != "sess-ctx-1" {
					t.Fatalf("expected continuation to preserve SessionID, got %q", req.SessionID)
				}
				if req.Prompt != app.t("recovery.continuePrompt") {
					t.Fatalf("expected continuation prompt, got %q", req.Prompt)
				}
				if th.hasPendingRecovery() {
					t.Fatal("expected pending recovery cleared after continue")
				}
			case "retry":
				if err := tester.Click(app.t("recovery.retryFromScratch")); err != nil {
					t.Fatalf("failed to click retry button %q: %v", app.t("recovery.retryFromScratch"), err)
				}
				frameUntil(t, tester, "retried turn finished", func() bool {
					return len(runner.requests()) == 1 && th.Status == StatusReady && len(th.Messages) == 4
				})
				req := runner.requests()[0]
				if req.Prompt != "帮我分析下这个项目" {
					t.Fatalf("expected original prompt on retry, got %q", req.Prompt)
				}
			case "dismiss":
				if err := tester.Click(app.t("recovery.dismissAction")); err != nil {
					t.Fatalf("failed to click dismiss button %q: %v", app.t("recovery.dismissAction"), err)
				}
				tester.Frame()
				if th.hasPendingRecovery() {
					t.Fatal("expected pending recovery cleared after dismiss")
				}
				if tester.HasText(app.t("status.interrupted")) || tester.HasText(app.t("status.ready")) {
					t.Fatal("expected no thread status pill after dismissing the interruption")
				}
			}
		})
	}
}

func TestSessionRecoveryAutoResumeAndLoopGuard(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")

	// First startup with RestartRecoveryAuto (AutoResumeCount == 0): auto-resumes once.
	prefs := newRecoveryTestPrefs("帮我分析下这个项目", "sess-auto-1", true, 0, config.RestartRecoveryAuto)
	app1, tester1 := newHeadlessApp(false, "zh-Hans")
	blockCh := make(chan struct{})
	runner1 := &recordingRecoveryRunner{blockCh: blockCh}
	app1.Runner = runner1
	app1.BackgroundRuns = false
	app1.ApplyPreferences(prefsPath, prefs)
	app1.reconcileSessionFunc = func(context.Context, agent.ReconcileRequest) (agent.ReconcileResult, bool) {
		return agent.ReconcileResult{}, false
	}

	app1.RecoverInterruptedSessions()
	frameUntil(t, tester1, "auto-resume started", func() bool {
		return len(runner1.requests()) == 1
	})
	th1 := app1.threadByID("th-rec-1")
	if th1.runningMessage == nil || th1.runningMessage.recovery == nil || th1.runningMessage.recovery.AutoResumeCount != 1 {
		t.Fatalf("expected auto-resumed turn to carry AutoResumeCount=1, got %+v", th1.runningMessage)
	}

	// Simulate app closing while that auto-resumed turn is still running.
	app1.Close()
	close(blockCh)

	saved, err := storage.Load(prefsPath)
	if err != nil {
		t.Fatalf("load saved prefs after close: %v", err)
	}
	// Second startup: AutoResumeCount is already 1, so loop guard MUST prevent a
	// second automatic run and fall back to showing the Recovery Card!
	app2, tester2 := newHeadlessApp(false, "zh-Hans")
	runner2 := &recordingRecoveryRunner{reply: "should-not-auto-run-twice"}
	app2.Runner = runner2
	app2.BackgroundRuns = false
	app2.ApplyPreferences(prefsPath, saved)
	app2.reconcileSessionFunc = func(context.Context, agent.ReconcileRequest) (agent.ReconcileResult, bool) {
		return agent.ReconcileResult{}, false
	}

	app2.RecoverInterruptedSessions()
	frameUntil(t, tester2, "loop guard falls back to recovery card", func() bool {
		th2 := app2.threadByID("th-rec-1")
		return th2 != nil && th2.hasPendingRecovery() && !th2.isReconciling()
	})
	if len(runner2.requests()) != 0 {
		t.Fatalf("expected loop guard to block 2nd auto-resume, got %d starts", len(runner2.requests()))
	}
	if !tester2.HasText(app2.t("recovery.cardTitleRestart")) {
		t.Fatal("expected Recovery Card displayed after auto-resume budget exhausted")
	}
}

func TestSessionRecoveryBackgroundDaemonLostTriggersRecovery(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	prefs := config.DefaultPreferences()
	prefs.Onboarded = true
	prefs.Locale = "zh-Hans"
	prefs.Threads = []config.SavedThread{{
		ID:        "th-bg-1",
		Title:     "后台任务中断测试",
		Workspace: string(WorkspaceQuick),
		Provider:  string(ProviderAntigravity),
		Messages: []config.SavedMessage{
			{ID: "msg-u-1", IsUser: true, Text: "帮我分析下这个项目"},
			{
				ID: "msg-a-2",
				BackgroundRun: &config.SavedAgentRun{
					ID:        "0123456789abcdef0123456789abcdef",
					StartedAt: time.Now().Add(-87 * time.Second),
				},
				Recovery: &config.SavedTurnRecovery{
					Prompt:    "帮我分析下这个项目",
					StartedAt: time.Now().Add(-87 * time.Second),
					Pending:   true,
				},
			},
		},
	}}

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.NotifyError = false
	app.ApplyPreferences(prefsPath, prefs)
	app.EnableBackgroundRuns(&daemonLostBackgroundClient{
		events: []remote.DesktopEvent{
			{Agent: &agent.Event{Kind: agent.EventSession, SessionID: "sess-bg-lost"}},
			{Agent: &agent.Event{Kind: agent.EventDone, Outcome: agent.TurnInterrupted}, DaemonLost: true},
		},
	})
	defer app.background.disconnect()
	app.reconcileSessionFunc = func(context.Context, agent.ReconcileRequest) (agent.ReconcileResult, bool) {
		return agent.ReconcileResult{}, false
	}

	app.ResumeBackgroundRuns()
	frameUntil(t, tester, "daemon lost recovery card", func() bool {
		th := app.threadByID("th-bg-1")
		return th != nil && th.background == nil && th.hasPendingRecovery() && !th.isReconciling()
	})
	tester.Frame()

	th := app.threadByID("th-bg-1")
	if th.SessionID != "sess-bg-lost" {
		t.Fatalf("expected replayed SessionID preserved, got %q", th.SessionID)
	}
	if !tester.HasText(app.t("recovery.cardTitleDaemonLost")) {
		t.Fatalf("expected daemon-lost recovery title %q", app.t("recovery.cardTitleDaemonLost"))
	}
	if !tester.HasText(app.t("recovery.contextPreserved")) {
		t.Fatal("expected context-preserved pill after replaying SessionID")
	}
}

func TestSessionRecoveryGeneralSettingsAndExportImport(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app, tester := newHeadlessApp(false, "zh-Hans")
	app.PrefsPath = prefsPath
	app.ShowSettings = true
	app.SettingsSection = settingsSecGeneral
	app.Sync()
	tester.Frame()

	if !tester.HasText(app.t("settings.general.restartRecovery")) {
		t.Fatalf("expected restart recovery setting visible in General settings")
	}
	if err := tester.Click(app.t("settings.general.recoveryAuto")); err != nil {
		t.Fatalf("failed to click auto-resume segment %q: %v", app.t("settings.general.recoveryAuto"), err)
	}
	tester.Frame()
	if app.RestartRecoveryMode != config.RestartRecoveryAuto {
		t.Fatalf("expected RestartRecoveryMode=%d, got %d", config.RestartRecoveryAuto, app.RestartRecoveryMode)
	}

	loaded, err := storage.Load(prefsPath)
	if err != nil {
		t.Fatalf("load prefs: %v", err)
	}
	if loaded.RestartRecoveryMode != config.RestartRecoveryAuto {
		t.Fatalf("expected persisted RestartRecoveryMode=%d, got %d", config.RestartRecoveryAuto, loaded.RestartRecoveryMode)
	}

	raw, err := config.MarshalExport(loaded)
	if err != nil {
		t.Fatalf("marshal export: %v", err)
	}
	imported, err := config.UnmarshalImport(raw)
	if err != nil {
		t.Fatalf("unmarshal import: %v", err)
	}
	merged := config.MergeImportedPreferences(config.DefaultPreferences(), imported)
	if merged.RestartRecoveryMode != config.RestartRecoveryAuto {
		t.Fatalf("expected export/import to preserve RestartRecoveryMode=%d, got %d", config.RestartRecoveryAuto, merged.RestartRecoveryMode)
	}
	if !strings.Contains(string(raw), `"restart_recovery_mode": 1`) {
		t.Fatalf("expected exported JSON to contain restart_recovery_mode")
	}
}

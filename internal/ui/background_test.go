package mycodeui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/remote"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

type backgroundFixture struct {
	started      chan string
	watchStarted chan struct{}
	approved     chan struct{}
	saved        chan struct{}
}

func (b *backgroundFixture) Start(_ context.Context, id string, _ remote.DesktopRunRequest) error {
	b.started <- id
	return nil
}

func (b *backgroundFixture) Watch(ctx context.Context, _ string, emit func(remote.DesktopEvent)) error {
	emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventText, Text: "first"}})
	emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventApproval, ApprovalID: "synthetic-approval"}})
	emit(remote.DesktopEvent{Steered: &remote.DesktopSteer{ID: "synthetic-steer", Text: "second prompt"}})
	b.watchStarted <- struct{}{}
	select {
	case <-b.approved:
		emit(remote.DesktopEvent{ApprovalID: "synthetic-approval", Decision: agent.ApprovalAllowOnce})
		emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventText, Text: " second"}})
		emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventDone}})
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *backgroundFixture) Action(_ context.Context, _ string, action remote.DesktopAction) error {
	if action.ApprovalID == "synthetic-approval" {
		close(b.approved)
	}
	return nil
}

func (b *backgroundFixture) Acknowledge(string) { b.saved <- struct{}{} }
func (b *backgroundFixture) CloseThread(string) {}

type streamingBackgroundFixture struct{ backgroundFixture }

func (*streamingBackgroundFixture) Watch(_ context.Context, _ string, emit func(remote.DesktopEvent)) error {
	emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventText, Text: "Background output"}})
	emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventApproval, ApprovalID: "sample-action"}})
	emit(remote.DesktopEvent{Steered: &remote.DesktopSteer{ID: "sample-steer", Text: "Sample follow-up"}})
	emit(remote.DesktopEvent{ApprovalID: "sample-action", Decision: agent.ApprovalAllowOnce})
	emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventText, Text: "Follow-up output"}})
	return nil
}

func TestSidebarClickDuringBackgroundOutput(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	app.NotifyApproval = false
	app.EnableBackgroundRuns(&streamingBackgroundFixture{})
	defer app.background.disconnect()
	th := app.activeThread()
	msg := &Message{ID: "mock-response", backgroundRun: &config.SavedAgentRun{ID: "mock-run"}}
	th.Messages = []*Message{msg}
	run := app.attachBackgroundRun(th, msg)
	app.Sync()
	tester.Advance(300 * time.Millisecond)

	clickDuringOutput(t, tester, app.t("sidebar.toggleProjectsSection"), func() {
		app.watchBackgroundRun(th, msg, run, turnDiffBaseline{}, false, nil)
	})
	if !app.ProjectsSectionCollapsed || !tester.HasText("Background output") {
		t.Fatal("the projects section should collapse while the background reply renders")
	}
	if !tester.HasText("Follow-up output") || th.Status != StatusRunning || len(msg.Approvals) != 1 || msg.Approvals[0].State != ApprovalApproved {
		t.Fatal("the follow-up and the earlier approval should both update")
	}
}

type questionBackgroundClient struct {
	backgroundFixture
	err error
}

func (b *questionBackgroundClient) Action(_ context.Context, _ string, action remote.DesktopAction) error {
	if action.Steer == nil || action.Steer.Text != "> Which shape?\n\nSquare" || action.Prompt != action.Steer.Text {
		return context.Canceled
	}
	return b.err
}

func TestCodexAsyncQuestionBackgroundFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		queued bool
	}{
		{"unavailable", remote.ErrDesktopActionUnavailable, true},
		{"unconfirmed", context.DeadlineExceeded, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(false, "en")
			app.EnableBackgroundRuns(&questionBackgroundClient{err: tc.err})
			defer app.Close()
			th := app.activeThread()
			th.IsDemo, th.Provider = false, ProviderCodex
			msg := &Message{ID: "mock-reply", backgroundRun: &config.SavedAgentRun{ID: "mock-run"}}
			th.Messages = []*Message{msg}
			run := app.attachBackgroundRun(th, msg)
			close(run.ready)
			app.applyAgentEvent(th, msg, mockAsyncQuestion(), nil, false)
			app.Sync()
			tester.Frame()
			card := msg.LiveQuestions[0]
			card.toggleOption(0, 1)
			app.submitQuestionCard(app.focusedPane(), app.activeTab(), th, card)
			frameUntil(t, tester, "steer failure", func() bool { return len(run.steering) == 0 })
			if run.stop.Load() || !msg.ThinkingLive || card.Submitted != tc.queued ||
				(len(th.Queue) == 1) != tc.queued || !card.Answers[0].Selected[1] {
				t.Fatalf("unexpected background outcome: submitted=%t queue=%+v", card.Submitted, th.Queue)
			}
		})
	}
}

func TestBackgroundChatRestoresStartedTurn(t *testing.T) {
	next := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for the background chat")
		}
	}
	client := &backgroundFixture{
		started: make(chan string, 1), watchStarted: make(chan struct{}, 1),
		approved: make(chan struct{}), saved: make(chan struct{}, 1),
	}
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	prefs := config.DefaultPreferences()
	prefs.Threads = []config.SavedThread{{
		ID: "th-1", Workspace: string(WorkspaceQuick), Provider: string(ProviderCodex),
		Messages: []config.SavedMessage{{ID: "msg-u-2", IsUser: true, Text: "synthetic prompt"}, {ID: "msg-a-3"}},
	}}
	newApp := func(prefs config.Preferences) *App {
		app := NewApp()
		app.DisableLiveTerminal()
		app.ApplyPreferences(prefsPath, prefs)
		app.EnableBackgroundRuns(client)
		return app
	}
	first := newApp(prefs)
	thread := first.threadByID("th-1")
	first.launchAgentTurnWithImages(thread, thread.Messages[1], "synthetic prompt", nil)
	next(client.watchStarted)
	id := <-client.started
	first.Close()
	prefs, err := storage.Load(prefsPath)
	if err != nil {
		t.Fatal(err)
	}
	if pending := prefs.Threads[0].Messages[1].BackgroundRun; pending == nil || pending.ID != id {
		t.Fatalf("pending background run was lost: %+v", pending)
	}
	disabled := false
	prefs.BackgroundRuns = &disabled
	second := newApp(prefs)
	defer second.Close()
	second.ResumeBackgroundRuns()
	next(client.watchStarted)
	second.runOnUI(func() {
		thread := second.threadByID("th-1")
		message := thread.Messages[1]
		if thread.Status != StatusWaiting || len(message.Approvals) != 1 {
			t.Errorf("restored status = %v, approvals = %+v", thread.Status, message.Approvals)
			return
		}
		second.approveToolCall(thread, message, message.Approvals[0], false)
	})
	next(client.saved)
	prefs, err = storage.Load(prefsPath)
	if err != nil {
		t.Fatal(err)
	}
	message := prefs.Threads[0].Messages[1]
	if len(prefs.Threads[0].Messages) != 4 || prefs.Threads[0].Messages[3].Text != " second" ||
		message.Text != "first" || message.BackgroundRun != nil || len(message.Approvals) != 1 ||
		message.Approvals[0].Decision != "approved" || len(client.started) != 0 {
		t.Fatalf("finished background run = %+v, repeated starts = %d", message, len(client.started))
	}
}

func TestBackgroundChatSettingPersistsAndRoutesNewTurnsLocally(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	prefs := config.DefaultPreferences()
	prefs.Onboarded = true
	prefs.ThemeMode = 1
	prefs.Threads = []config.SavedThread{{
		ID: "th-1", Workspace: string(WorkspaceQuick), Provider: string(ProviderCodex),
		Messages: []config.SavedMessage{{ID: "msg-u-2", IsUser: true, Text: "synthetic prompt"}, {ID: "msg-a-3"}},
	}}
	client := &backgroundFixture{started: make(chan string, 1), watchStarted: make(chan struct{}, 1)}
	newApp := func(p config.Preferences) *App {
		app := NewApp()
		app.DisableLiveTerminal()
		app.ApplyPreferences(path, p)
		app.EnableBackgroundRuns(client)
		return app
	}
	app := newApp(prefs)
	defer app.Close()
	app.OpenSettings()
	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("en")
	if !app.BackgroundRuns {
		t.Fatal("existing preferences should enable background runs")
	}
	before := app.background.sessionCacheGeneration
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-background-setting-light.png"), tester.Image())
	}
	if err := tester.Click("Run chat tasks in the background"); err != nil {
		t.Fatal(err)
	}
	if before == "" || app.background.sessionCacheGeneration == before {
		t.Fatal("the switch should invalidate ACP processes from the previous execution mode")
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		for _, label := range []string{"Appearance", "Dark", "General"} {
			if err := tester.Click(label); err != nil {
				t.Fatal(err)
			}
		}
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "mycode-background-setting-dark.png"), tester.Image())
	}
	persisted, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if app.BackgroundRuns || persisted.BackgroundRuns == nil || *persisted.BackgroundRuns {
		t.Fatal("the switch did not persist the disabled setting")
	}

	reopened := newApp(persisted)
	defer reopened.Close()
	finished := make(chan struct{}, 1)
	local := &captureRunner{finished: finished}
	reopened.Runner = local
	thread := reopened.threadByID("th-1")
	reopened.launchAgentTurnWithImages(thread, thread.Messages[1], "synthetic prompt", nil)
	select {
	case <-finished:
		if got := thread.Messages[1].Text; got != "Synthetic reply for synthetic prompt" {
			t.Fatalf("local reply = %q", got)
		}
		if got := local.requests[0].SessionCacheGeneration; got != reopened.background.sessionCacheGeneration ||
			got == "" || got == app.background.sessionCacheGeneration {
			t.Fatalf("local turn did not receive a fresh cache generation after reopening: %q", got)
		}
	case <-client.started:
		t.Fatal("a new turn was sent to the background service with the switch off")
	case <-time.After(3 * time.Second):
		t.Fatal("local turn did not finish")
	}
}

type pendingBackgroundFixture struct {
	backgroundFixture
	startRequests chan remote.DesktopRunRequest
	missing       bool
}

func (b *pendingBackgroundFixture) Start(ctx context.Context, id string, req remote.DesktopRunRequest) error {
	b.startRequests <- req
	if b.missing {
		b.missing = false
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}

func (b *pendingBackgroundFixture) Watch(ctx context.Context, id string, emit func(remote.DesktopEvent)) error {
	if b.missing {
		return remote.ErrDesktopRunMissing
	}
	emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventText, Text: "finished"}})
	emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventDone}})
	return nil
}

func TestBackgroundChatResubmitsPendingStartAfterReopen(t *testing.T) {
	wait := func(ch <-chan remote.DesktopRunRequest) remote.DesktopRunRequest {
		t.Helper()
		select {
		case result := <-ch:
			return result
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for the submitted request")
			return remote.DesktopRunRequest{}
		}
	}
	path := filepath.Join(t.TempDir(), "preferences.json")
	prefs := config.DefaultPreferences()
	prefs.Threads = []config.SavedThread{{
		ID: "th-1", Workspace: string(WorkspaceQuick), Provider: string(ProviderCodex),
		Messages: []config.SavedMessage{{ID: "msg-u-2", IsUser: true, Text: "synthetic prompt"}, {ID: "msg-a-3"}},
	}}
	firstClient := &pendingBackgroundFixture{startRequests: make(chan remote.DesktopRunRequest, 1)}
	first := NewApp()
	first.DisableLiveTerminal()
	first.ApplyPreferences(path, prefs)
	first.EnableBackgroundRuns(firstClient)
	thread := first.threadByID("th-1")
	first.launchAgentTurnWithImages(thread, thread.Messages[1], "synthetic prompt", nil)
	wait(firstClient.startRequests)
	first.Close()
	prefs, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	secondClient := &pendingBackgroundFixture{
		startRequests: make(chan remote.DesktopRunRequest, 1), missing: true,
		backgroundFixture: backgroundFixture{saved: make(chan struct{}, 1)},
	}
	second := NewApp()
	defer second.Close()
	second.DisableLiveTerminal()
	second.ApplyPreferences(path, prefs)
	second.EnableBackgroundRuns(secondClient)
	second.ResumeBackgroundRuns()
	if req := wait(secondClient.startRequests); req.Prompt != "synthetic prompt" || req.ThreadID != "th-1" {
		t.Fatalf("resubmitted request = %+v", req)
	}
	select {
	case <-secondClient.saved:
	case <-time.After(3 * time.Second):
		t.Fatal("waiting for recovered run completion")
	}
}

func TestBackgroundGoalAcknowledgement(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	run := &backgroundRun{steering: map[string]QueuedMessage{
		"old": {Text: "/goal pause"}, "current": {Text: "/goal resume"},
	}}
	th := &Thread{ID: "mock", Provider: ProviderCodex, background: run, pendingGoal: "goal.resume"}
	a.applyBackgroundSteer(th, run, remote.DesktopSteer{ID: "old", Text: "/goal pause"})
	if th.pendingGoal != "goal.resume" || len(run.steering) != 1 {
		t.Error("a late pause acknowledgement unlocked resume")
	}
	a.applyBackgroundSteer(th, run, remote.DesktopSteer{ID: "current", Text: "/goal resume"})
	if th.pendingGoal != "" || len(run.steering) != 0 {
		t.Error("current action is still pending")
	}
}

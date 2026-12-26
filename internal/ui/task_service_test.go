package mycodeui

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/task"
	"mycode/internal/core"
	"mycode/internal/storage"
)

// Keep the original callback even after cancellation so a misbehaving runner
// can deliver frames after the host has already completed the attempt.
type scriptedTurn struct {
	prompt    string
	emit      func(agent.Event)
	close     func()
	decisions []string
}

type scriptedTaskRunner chan *scriptedTurn

func (r scriptedTaskRunner) Start(_ context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	turn := &scriptedTurn{prompt: req.Prompt, emit: emit, close: sync.OnceFunc(func() { close(done) })}
	handle := agent.NewInteractiveRunHandle(turn.close, done, func(id string, decision agent.ApprovalDecision) bool {
		turn.decisions = append(turn.decisions, id)
		return decision == agent.ApprovalAllowOnce
	})
	r <- turn
	return handle, nil
}

func (r scriptedTaskRunner) next(t *testing.T, prompt string) *scriptedTurn {
	t.Helper()
	select {
	case turn := <-r:
		t.Cleanup(turn.close)
		if turn.prompt != prompt {
			t.Fatalf("dispatched %q, want %q", turn.prompt, prompt)
		}
		return turn
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %q", prompt)
		return nil
	}
}

const taskTestProvider = "task-test"

func taskTestWorkspace(t *testing.T, host string, runner scriptedTaskRunner) core.Workspace {
	t.Helper()
	return taskTestWorkspaceAt(t, host, runner, "")
}

func taskTestWorkspaceAt(t *testing.T, host string, runner agent.Runner, profile string) core.Workspace {
	t.Helper()
	t.Setenv("MYCODE_HOME", t.TempDir())

	reg := agent.NewProviderRegistry()
	if err := reg.Register(&isolatedTestProvider{desc: agent.ProviderDescriptor{
		ID: taskTestProvider, PluginID: "test", Name: "Script", Binary: "synthetic",
		Permissions: []agent.PermissionOption{{ID: "default"}},
	}}); err != nil {
		t.Fatal(err)
	}
	if host == "desktop" {
		a := NewApp()
		a.DisableLiveTerminal()
		a.NotifyApproval = false
		a.SetRegistry(reg)
		a.PrefsPath = profile
		a.SetRunner(runner)
		a.CLIStatus = map[agent.Provider]agent.CLIStatus{taskTestProvider: {Provider: taskTestProvider, Installed: true}}
		t.Cleanup(func() { a.Close() })
		return &desktopRemoteAdapter{app: a}
	}
	e, err := core.NewEngine(core.Options{PrefsPath: profile, Registry: reg, Runner: runner, DisableHookServer: true, DisableAutoLoad: true, DisablePersist: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func awaitTaskCompletion(t *testing.T, events <-chan core.Event, threadID, id string, outcome agent.TurnOutcome) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.Kind != "thread.finished" {
				continue
			}
			p, ok := ev.Payload.(map[string]string)
			if !ok || p["thread_id"] != threadID || p["run_id"] != id || p["outcome"] != string(outcome) {
				t.Fatalf("want finished for %s (%q), got %+v", id, outcome, ev)
			}
			return
		case <-timeout:
			t.Fatalf("no finished event for %s", id)
		}
	}
}

func TestTaskServiceBothHosts(t *testing.T) {
	for _, host := range []string{"desktop", "headless"} {
		t.Run(host+"/approvals_and_failure", func(t *testing.T) { testTaskQueue(t, host, false) })
		t.Run(host+"/cancel", func(t *testing.T) { testTaskQueue(t, host, true) })
	}
}

func testTaskQueue(t *testing.T, host string, cancel bool) {
	runner := make(scriptedTaskRunner, 3)
	w := taskTestWorkspace(t, host, runner)
	ctx := t.Context()
	th, err := w.CreateThread(ctx, core.CreateThreadInput{Provider: taskTestProvider, WorkspaceMode: "quick"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, events, unsubscribe := w.Bus().Subscribe(0)
	defer unsubscribe()
	send := func(text string) string {
		t.Helper()
		msg, err := w.SendMessage(ctx, th.ID, core.SendMessageInput{Text: text})
		if err != nil || msg.ID == "" {
			t.Fatalf("send %q: id=%q, err=%v", text, msg.ID, err)
		}
		return msg.ID
	}
	check := func(status task.Status) []task.Run {
		t.Helper()
		view, err := w.ExecutionTask(ctx, th.ID)
		if err != nil || view.Status != status || len(view.Runs) != 3 {
			t.Fatalf("want %s with three runs; got %+v, err=%v", status, view, err)
		}
		return view.Runs
	}
	one := send("one")
	first := runner.next(t, "one")
	two, three := send("two"), send("three")
	runs := check(task.Running)
	if runs[0].ID != one ||
		runs[1].ID != two || runs[1].DependsOn != one || runs[1].Status != task.Queued ||
		runs[2].ID != three || runs[2].DependsOn != two || runs[2].Status != task.Queued {
		t.Fatalf("bad queue: %+v", runs)
	}

	for _, id := range []string{"gate-1", "gate-2"} {
		first.emit(agent.Event{Kind: agent.EventApproval, ApprovalID: id, ApprovalHeadline: "Run " + id})
	}
	check(task.Waiting)
	if _, err := w.ResolveApproval("gate-1", "approved"); err != nil {
		t.Fatal(err)
	}
	check(task.Waiting)
	if _, err := w.ResolveApproval("gate-1", "approved"); !errors.Is(err, core.ErrApprovalNotFound) {
		t.Fatalf("duplicate approval: %v", err)
	}
	if cancel {
		if err := w.CancelThread(th.ID); err != nil {
			t.Fatal(err)
		}
		awaitTaskCompletion(t, events, th.ID, one, agent.TurnCancelled)
		first.emit(agent.Event{Kind: agent.EventText, Text: "late frame"})
		first.emit(agent.Event{Kind: agent.EventDone})
		first.close()
		if _, err := w.ResolveApproval("gate-2", "approved"); !errors.Is(err, core.ErrApprovalNotFound) {
			t.Fatalf("approval after cancellation: %v", err)
		}
		runs = check(task.Cancelled)
		if runs[0].Status != task.Cancelled || runs[1].Status != task.Queued || !runs[1].QueuePaused || !runs[2].QueuePaused {
			t.Fatalf("cancel advanced queue: %+v", runs)
		}
	} else {
		if _, err := w.ResolveApproval("gate-2", "approved"); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(first.decisions, []string{"gate-1", "gate-2"}) {
			t.Fatalf("approval deliveries: %v", first.decisions)
		}
		check(task.Running)
		first.emit(agent.Event{Kind: agent.EventText, Text: "ok"})
		first.emit(agent.Event{Kind: agent.EventDone})
		first.close()
		awaitTaskCompletion(t, events, th.ID, one, "")
		second := runner.next(t, "two")
		first.emit(agent.Event{Kind: agent.EventDone})
		runs = check(task.Running)
		if runs[0].Status != task.Succeeded || runs[1].ID != two || runs[1].Status != task.Running {
			t.Fatalf("bad advance: %+v", runs)
		}
		second.emit(agent.Event{Kind: agent.EventError, Err: "synthetic failure"})
		second.emit(agent.Event{Kind: agent.EventDone})
		second.close()
		awaitTaskCompletion(t, events, th.ID, two, agent.TurnFailed)
		runs = check(task.Failed)
		if runs[1].Status != task.Failed || !runs[2].QueuePaused || runs[2].Status != task.Queued {
			t.Fatalf("failure advanced queue: %+v", runs)
		}
	}
	end, err := w.ThreadByID(th.ID)
	if err != nil || end.Status != "ready" || len(end.QueuedMessages) == 0 || !end.QueuedMessages[0].QueuePaused {
		t.Fatalf("end status %q queue %+v, err=%v", end.Status, end.QueuedMessages, err)
	}
	for _, m := range end.Messages {
		if strings.Contains(m.Text, "late frame") {
			t.Fatal("late output reached transcript")
		}
	}
	unsubscribe()
	for ev := range events {
		if ev.Kind == "thread.finished" {
			t.Fatalf("duplicate completion: %+v", ev)
		}
	}
}

func TestSubmissionBothHosts(t *testing.T) {
	for _, host := range []string{"desktop", "headless"} {
		t.Run(host, func(t *testing.T) {
			runner := make(scriptedTaskRunner, 3)
			w := taskTestWorkspace(t, host, runner)
			var path string
			if d, ok := w.(*desktopRemoteAdapter); ok {
				path = filepath.Join(t.TempDir(), "prefs.json")
				d.app.PrefsPath = path
			}
			var submissions core.Submissions
			ctx := t.Context()
			input := core.CreateThreadInput{RequestID: "create", Provider: taskTestProvider, WorkspaceMode: "quick", Prompt: "one"}
			th, err := submissions.Create(ctx, w, "device", input)
			if err != nil || th.Submission == nil || th.Submission.RunID == "" || th.Submission.State != "accepted" {
				t.Fatalf("create=%+v err=%v", th.Submission, err)
			}
			turn := runner.next(t, "one")
			if path != "" {
				saved, err := storage.Load(path)
				if err != nil || len(saved.Threads) != 1 || len(saved.Threads[0].Messages) == 0 || saved.Threads[0].Messages[0].ID != th.Submission.RunID {
					t.Fatalf("acknowledged before saving turn %s, err=%v", th.Submission.RunID, err)
				}
				// A replacement registry must recover the receipt from the same workspace.
				submissions = core.Submissions{}
			}
			again, err := submissions.Create(ctx, w, "device", input)
			if err != nil || again.ID != th.ID || again.Submission == nil || !again.Submission.Replayed || again.Submission.RunID != th.Submission.RunID {
				t.Fatalf("replay=%+v err=%v", again.Submission, err)
			}
			next := core.SendMessageInput{RequestID: "queue", Text: "two"}
			msg, err := submissions.Send(ctx, w, "device", th.ID, next)
			if err != nil || msg.ID == "" {
				t.Fatalf("send: %+v err=%v", msg, err)
			}
			replay, err := submissions.Send(ctx, w, "device", th.ID, next)
			if err != nil || replay.ID != msg.ID || replay.Submission == nil || !replay.Submission.Replayed {
				t.Fatalf("replay=%+v err=%v", replay.Submission, err)
			}
			detail, err := w.ThreadByID(th.ID)
			if err != nil || len(detail.QueuedMessages) != 1 || detail.QueuedMessages[0].ID != msg.ID {
				t.Fatalf("queue=%+v err=%v", detail.QueuedMessages, err)
			}
			turn.emit(agent.Event{Kind: agent.EventDone})
			turn.close()
			second := runner.next(t, "two")
			second.emit(agent.Event{Kind: agent.EventDone})
			second.close()
		})
	}
}

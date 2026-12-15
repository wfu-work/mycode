package core

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core/lifecycle"
)

func TestCheckQueueSend(t *testing.T) {
	for _, tc := range []struct {
		state        lifecycle.State
		needsContext bool
		want         error
	}{
		{lifecycle.State{Question: true}, true, ErrQueueContextLost},
		{lifecycle.State{Question: true, Active: true, Paused: true}, false, ErrQuestionPending},
		{lifecycle.State{Active: true, Paused: true}, false, ErrQueueBusy},
		{lifecycle.State{Approval: true, Paused: true}, false, ErrQueueBusy},
		{lifecycle.State{Paused: true}, false, nil},
		{lifecycle.State{Active: true}, false, nil},
	} {
		if got := CheckQueueSend(tc.state, tc.needsContext); got != tc.want {
			t.Errorf("CheckQueueSend(%+v, %t) = %v, want %v", tc.state, tc.needsContext, got, tc.want)
		}
	}
}

func TestTaskServiceStartFailures(t *testing.T) {
	startErr := errors.New("launch failed")
	for _, tc := range []struct {
		name   string
		runner agent.Runner
	}{
		{"unavailable", nil},
		{"no handle", funcRunner{func(context.Context, agent.RunRequest, func(agent.Event)) (*agent.RunHandle, error) {
			return nil, nil
		}}},
		{"synchronous error", funcRunner{func(context.Context, agent.RunRequest, func(agent.Event)) (*agent.RunHandle, error) {
			return nil, startErr
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var events []agent.Event
			run, err := (TaskService{Runner: tc.runner}).Start(t.Context(), agent.RunRequest{}, func(ev agent.Event) {
				events = append(events, ev)
			})
			if run != nil || err == nil {
				t.Fatalf("Start = %v, %v, want nil run and error", run, err)
			}
			if len(events) != 2 || events[0].Kind != agent.EventError || events[0].Err != err.Error() ||
				events[1].Kind != agent.EventDone || events[1].Outcome != agent.TurnFailed {
				t.Fatalf("expected error and failed completion, got %+v", events)
			}
		})
	}
}

func TestTaskServiceStartAlreadyCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	run, err := (TaskService{}).Start(ctx, agent.RunRequest{}, func(agent.Event) {
		t.Fatal("cancelled start emitted an event")
	})
	if run != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("Start = %v, %v, want nil run and cancellation", run, err)
	}
}

func TestTaskRunWaitSynchronousDone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service := TaskService{Runner: funcRunner{func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
			emit(agent.Event{Kind: agent.EventDone})
			return agent.NewRunHandle(nil, make(chan struct{})), nil
		}}}
		var events []agent.Event
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		for _, emit := range []func(agent.Event){nil, func(ev agent.Event) { events = append(events, ev) }} {
			run, err := service.Start(ctx, agent.RunRequest{}, emit)
			if err != nil {
				t.Fatal(err)
			}
			run.Wait(ctx)
			if ctx.Err() != nil {
				t.Fatalf("Wait blocked on the open handle after Done (nil callback: %t)", emit == nil)
			}
		}
		if len(events) != 1 || events[0].Kind != agent.EventDone || events[0].Outcome != "" {
			t.Fatalf("unexpected events: %+v", events)
		}
	})
}

func startTestTaskRun(t *testing.T, emit func(agent.Event)) (*TaskRun, func(agent.Event), chan struct{}) {
	t.Helper()
	done := make(chan struct{})
	var send func(agent.Event)
	service := TaskService{Runner: funcRunner{func(_ context.Context, _ agent.RunRequest, callback func(agent.Event)) (*agent.RunHandle, error) {
		send = callback
		return agent.NewRunHandle(nil, done), nil
	}}}
	run, err := service.Start(t.Context(), agent.RunRequest{}, emit)
	if err != nil {
		t.Fatal(err)
	}
	return run, send, done
}

func TestTaskRunWaitFallback(t *testing.T) {
	for _, want := range []agent.TurnOutcome{"", agent.TurnFailed, agent.TurnCancelled} {
		ctx, cancel := context.WithCancel(t.Context())
		var events []agent.Event
		run, send, done := startTestTaskRun(t, func(ev agent.Event) { events = append(events, ev) })
		if want == agent.TurnFailed {
			send(agent.Event{Kind: agent.EventError})
		}
		if want == agent.TurnCancelled {
			cancel()
		} else {
			close(done)
		}
		run.Wait(ctx)
		cancel()
		send(agent.Event{Kind: agent.EventText, Text: "late"})
		send(agent.Event{Kind: agent.EventDone})
		run.Wait(ctx)
		if want == agent.TurnFailed {
			if len(events) == 0 || events[0].Kind != agent.EventError {
				t.Fatalf("missing error before completion: %+v", events)
			}
			events = events[1:]
		}
		if len(events) != 1 || events[0].Kind != agent.EventDone || events[0].Outcome != want {
			t.Fatalf("expected one completion with outcome %q, got %+v", want, events)
		}
	}
}

func TestTaskRunConcurrentCompletion(t *testing.T) {
	var events []agent.Event
	run, send, done := startTestTaskRun(t, func(ev agent.Event) { events = append(events, ev) })
	send(agent.Event{Kind: agent.EventError})
	var wg sync.WaitGroup
	wg.Go(func() { run.Wait(t.Context()) })
	wg.Go(func() { close(done) })
	for range 8 {
		wg.Go(func() { send(agent.Event{Kind: agent.EventDone}) })
	}
	wg.Wait()
	if len(events) != 2 || events[0].Kind != agent.EventError || events[1].Kind != agent.EventDone || events[1].Outcome != agent.TurnFailed {
		t.Fatalf("expected a single failed completion, got %+v", events)
	}
}

func TestTaskRunSynchronousApprovalResponse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runner := funcRunner{func(_ context.Context, _ agent.RunRequest, send func(agent.Event)) (*agent.RunHandle, error) {
			send(agent.Event{Kind: agent.EventApproval, ApprovalID: "g"})
			return agent.NewInteractiveRunHandle(nil, make(chan struct{}), func(id string, dec agent.ApprovalDecision) bool {
				send(agent.Event{Kind: agent.EventDone})
				return id == "g" && dec == agent.ApprovalAllowOnce
			}), nil
		}}
		run := (TaskService{Runner: runner}).Reserve(t.Context())
		var events []agent.EventKind
		err := run.Start(agent.RunRequest{}, func(ev agent.Event) {
			events = append(events, ev.Kind)
			if ev.Kind == agent.EventApproval && !run.Handle.ResolveApproval(ev.ApprovalID, agent.ApprovalAllowOnce) {
				t.Fatal("request delivered before the interactive handle was ready")
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		run.Wait(t.Context())
		if len(events) != 2 || events[0] != agent.EventApproval || events[1] != agent.EventDone {
			t.Fatalf("events: %v", events)
		}
		if err := run.Start(agent.RunRequest{}, nil); err == nil {
			t.Fatal("a reservation launched twice")
		}
	})
}

func TestTaskRunJournalWaitsForExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, explicit := range []bool{true, false} {
			var events []agent.Event
			run, send, done := startTestTaskRun(t, func(ev agent.Event) { events = append(events, ev) })
			if explicit {
				send(agent.Event{Kind: agent.EventDone})
			}
			released := make(chan struct{})
			go func() { run.WaitForExit(); close(released) }()
			synctest.Wait()
			select {
			case <-released:
				t.Fatal("journal closed before process exit")
			default:
			}
			close(done)
			<-released
			var want agent.TurnOutcome
			if !explicit {
				want = agent.TurnInterrupted
			}
			if len(events) != 1 || events[0].Outcome != want {
				t.Fatalf("events: %+v", events)
			}
		}
	})
}

func TestTaskServiceRefusedSteerPreservesSuccessor(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	nextStarted := make(chan struct{})
	runner := funcRunner{func(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		done := make(chan struct{})
		context.AfterFunc(ctx, func() { close(done) })
		h := agent.NewRunHandle(nil, done)
		switch req.Prompt {
		case "first":
			return h.WithSteer(func(string, []string) bool {
				emit(agent.Event{Kind: agent.EventDone})
				select {
				case <-nextStarted:
				case <-time.After(3 * time.Second):
					t.Fatal("queue did not advance while steering")
				}
				return false
			}), nil
		case "successor":
			close(nextStarted)
		default:
			t.Errorf("unexpected launch during handover: %q", req.Prompt)
		}
		return h, nil
	}}
	eng, err := NewEngine(Options{DisableAutoLoad: true, DisableHookServer: true, DisablePersist: true, Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{Provider: "codex", WorkspaceMode: "quick", Prompt: "first"})
	if err != nil {
		t.Fatal(err)
	}
	steer, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "steer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "successor"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := eng.UpdateQueue(t.Context(), th.ID, steer.ID, "send"); err != nil || !ok {
		t.Fatalf("steer: %t, %v", ok, err)
	}
	got, err := eng.ThreadByID(th.ID)
	if err != nil || got.Status != "running" || len(got.QueuedMessages) != 1 || got.QueuedMessages[0].ID != steer.ID {
		t.Fatalf("successor or original queue entry lost, status=%s queue=%+v err=%v", got.Status, got.QueuedMessages, err)
	}
}

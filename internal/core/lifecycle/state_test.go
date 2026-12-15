package lifecycle

import (
	"testing"

	"mycode/internal/agent"
)

func TestStateGates(t *testing.T) {
	for _, tc := range []struct {
		state   State
		status  string
		advance bool
	}{
		{State{}, "ready", false},
		{State{Queued: true}, "ready", true},
		{State{Active: true, Queued: true}, "running", true},
		{State{Active: true, Queued: true, Approval: true}, "waiting", false},
		{State{Active: true, Queued: true, Question: true}, "waiting", false},
		{State{Queued: true, Paused: true}, "ready", false},
		{State{Queued: true, Closing: true}, "ready", false},
		{State{Queued: true, Outcome: agent.TurnFailed}, "ready", false},
	} {
		if got := tc.state.Status().Wire(); got != tc.status || tc.state.Advance() != tc.advance {
			t.Errorf("%+v: status=%s advance=%t, want %s %t", tc.state, got, tc.state.Advance(), tc.status, tc.advance)
		}
	}
}

func TestStateFinish(t *testing.T) {
	for _, tc := range []struct {
		state             State
		remainingApproval bool
		want              Completion
	}{
		{State{Active: true}, false, Completion{Status: Ready, Unread: true}},
		{State{Queued: true}, false, Completion{Status: Ready, Advance: true}},
		{State{Queued: true, Paused: true}, false, Completion{Status: Ready, Unread: true}},
		{State{Queued: true, Approval: true}, false, Completion{Status: Ready, Pause: true, Unread: true}},
		{State{Queued: true, Question: true}, false, Completion{Status: Ready, Pause: true, Unread: true}},
		{State{Queued: true}, true, Completion{Status: Waiting, Pause: true, Unread: true}},
		{State{Queued: true, Closing: true}, false, Completion{Status: Ready, Pause: true, Outcome: agent.TurnInterrupted}},
		{State{Queued: true, Outcome: agent.TurnCancelled}, false, Completion{Status: Ready, Pause: true, Outcome: agent.TurnCancelled}},
		{State{Queued: true, Outcome: agent.TurnFailed}, false, Completion{Status: Ready, Pause: true, Unread: true, Outcome: agent.TurnFailed}},
		{State{Closing: true, Outcome: agent.TurnFailed}, false, Completion{Status: Ready, Outcome: agent.TurnFailed}},
	} {
		if got := tc.state.Finish(tc.remainingApproval); got != tc.want {
			t.Errorf("%+v.Finish(%t) = %+v, want %+v", tc.state, tc.remainingApproval, got, tc.want)
		}
	}
}

func TestOutcomeKeepsFirstFailure(t *testing.T) {
	for _, tc := range []struct {
		ev   agent.Event
		want agent.TurnOutcome
	}{
		{agent.Event{Kind: agent.EventError}, agent.TurnFailed},
		{agent.Event{Kind: agent.EventGoalFallback}, agent.TurnFailed},
		{agent.Event{Kind: agent.EventError, Outcome: agent.TurnInterrupted}, agent.TurnInterrupted},
		{agent.Event{Kind: agent.EventDone, Outcome: agent.TurnCancelled}, agent.TurnCancelled},
	} {
		got := Outcome("", tc.ev)
		if got != tc.want || Outcome(got, agent.Event{Kind: agent.EventDone}) != tc.want {
			t.Errorf("event %v (%s): got %q, want %q retained through completion", tc.ev.Kind, tc.ev.Outcome, got, tc.want)
		}
	}
}

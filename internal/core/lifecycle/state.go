// Package lifecycle contains the decision rules shared by desktop sessions,
// background replay and the headless engine. The hosts own mutable state.
package lifecycle

import "mycode/internal/agent"

type Status int

const (
	Running Status = iota
	Waiting
	Ready
)

func (s Status) Wire() string {
	switch s {
	case Running:
		return "running"
	case Waiting:
		return "waiting"
	default:
		return "ready"
	}
}

// State is sampled under the engine lock or in one UI callback. A response to
// one request must never clear a different, still pending request.
type State struct {
	Active, Approval, Question bool
	Queued, Paused, Closing    bool
	Outcome                    agent.TurnOutcome
}

func (s State) Status() Status {
	if s.Approval || s.Question {
		return Waiting
	}
	if s.Active {
		return Running
	}
	return Ready
}

// Advance is also used when an agent can accept a follow-up while monitoring
// its background tools. The caller decides when that boundary is reached.
func (s State) Advance() bool {
	return s.Queued && !s.Paused && !s.Closing && s.Outcome == "" && !s.Approval && !s.Question
}

type Completion struct {
	Status                 Status
	Outcome                agent.TurnOutcome
	Advance, Pause, Unread bool
}

// Finish observes the gates before clearing per-run requests. A pending RPC
// expires with its owner. A separate approval may still be live in the session.
func (s State) Finish(remainingApproval bool) Completion {
	if s.Closing && s.Outcome == "" {
		s.Outcome = agent.TurnInterrupted
	}
	advance := s.Advance() && !remainingApproval
	return Completion{
		Status:  State{Approval: remainingApproval}.Status(),
		Outcome: s.Outcome, Advance: advance,
		Pause:  s.Queued && !advance && (s.Outcome != "" || s.Approval || s.Question || remainingApproval),
		Unread: !advance && !s.Closing && s.Outcome != agent.TurnCancelled,
	}
}

// Outcome retains a failure even if the next frame is a generic completion.
func Outcome(previous agent.TurnOutcome, ev agent.Event) agent.TurnOutcome {
	if previous != "" {
		return previous
	}
	switch ev.Kind {
	case agent.EventError, agent.EventGoalFallback:
		if ev.Outcome == "" {
			return agent.TurnFailed
		}
		return ev.Outcome
	case agent.EventDone:
		return ev.Outcome
	}
	return ""
}

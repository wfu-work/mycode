package agent

import (
	"encoding/json"
	"fmt"
	"time"

	"mycode/internal/config"
)

// Goal is an immutable session snapshot. Claude completion is inferred from turn outcomes.
type Goal config.SavedGoal

func (goal *Goal) matchesCodexSnapshot(raw json.RawMessage) bool {
	var result struct {
		Goal *Goal `json:"goal"`
	}
	if json.Unmarshal(raw, &result) != nil || result.Goal == nil {
		return false
	}
	current := result.Goal
	return current.ID == goal.ID && current.Objective == goal.Objective && current.Status == goal.Status
}

func codexGoalRequest(args, sid string) (string, map[string]any) {
	p := map[string]any{"threadId": sid, "origin": "user"}
	switch args {
	case "":
		return "thread/goal/get", map[string]any{"threadId": sid}
	case "clear":
		return "thread/goal/clear", p
	case "pause":
		p["status"] = "paused"
	case "resume":
		p["status"] = "active"
	default:
		p["objective"] = args
		p["status"] = "active"
	}
	return "thread/goal/set", p
}

// Only explicit commands need a transcript entry. Codex also broadcasts
// a goal snapshot (including "cleared") when resuming ordinary conversations.
func codexGoalReply(method string, raw json.RawMessage) (string, error) {
	var result struct {
		Goal *Goal `json:"goal"`
	}
	if json.Unmarshal(raw, &result) != nil || method == "thread/goal/set" && (result.Goal == nil || result.Goal.Status == "") {
		return "", fmt.Errorf("codex app-server: invalid %s response", method)
	}
	if result.Goal == nil {
		return "goal.none", nil
	}
	// Blocked or limited goals can return immediately without starting a turn.
	if method == "thread/goal/set" && result.Goal.Status == "active" {
		return "", nil
	}
	return "goal." + result.Goal.Status, nil
}

const goalTurnTimeout = 30 * time.Second

// The stdout reader owns this state. Process RPC replies in wire order so a
// fast completion notification cannot be overwritten by an older set reply.
type codexGoals struct {
	current *Goal
	known   bool
	started bool
	waiting bool
	timeout *time.Timer
}

func (g *codexGoals) update(sid, method string, raw json.RawMessage, emit func(Event), finish func(error)) {
	var p struct {
		ThreadID string `json:"threadId"`
		Goal     *Goal  `json:"goal"`
	}
	if sid == "" || json.Unmarshal(raw, &p) != nil {
		return
	}
	if (method == "thread/goal/updated" || method == "thread/goal/cleared") && p.ThreadID != sid {
		return
	}
	if p.Goal == nil && method != "thread/goal/clear" && method != "thread/goal/cleared" && method != "thread/goal/get" {
		return
	}
	// A mutation normally yields both a reply and a matching notification.
	same := p.Goal == g.current || p.Goal != nil && g.current != nil && *p.Goal == *g.current
	if !g.known || !same {
		g.known = true
		g.current = p.Goal
		emit(Event{Kind: EventGoal, SessionID: sid, Goal: p.Goal})
	}
	if p.Goal != nil && p.Goal.Status == "active" {
		if method == "thread/goal/set" && !g.started {
			g.waitForTurn()
		}
	} else if g.waiting {
		g.timeout.Stop()
		g.waiting = false
		finish(nil)
	}
}

func (g *codexGoals) waitForTurn() {
	g.waiting = true
	g.timeout.Reset(goalTurnTimeout)
}

func (g *codexGoals) turnStarted() {
	g.started = true
	g.waiting = false
	g.timeout.Stop()
}

func (g *codexGoals) turnCompleted() bool {
	g.started = false
	if g.current == nil || g.current.Status != "active" {
		return true
	}
	// Codex starts the next turn itself. Closing stdio here cuts off the goal.
	g.waitForTurn()
	return false
}

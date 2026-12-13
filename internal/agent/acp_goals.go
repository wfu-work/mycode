package agent

import (
	"encoding/json"
	"strings"
	"sync"
)

// Session setup can replay a goal before returning the root session ID.
// Keep the last snapshot per session, including explicit clears.
type acpGoals struct {
	mu      sync.Mutex
	session string
	pending map[string]*Goal
}

func (g *acpGoals) bind(id string, emit func(Event)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.session = id
	if goal, ok := g.pending[id]; ok {
		emit(Event{Kind: EventGoal, SessionID: id, Goal: goal})
	}
	g.pending = nil
}

func (g *acpGoals) update(provider Provider, env acpUpdateEnvelope, kind string, emit func(Event)) {
	if env.SessionID == "" {
		return
	}
	var goal *Goal
	switch {
	case provider == ProviderGrok && kind == "goal_updated":
		var u struct {
			ID                string `json:"goal_id"`
			Status, Objective string
			Millis            int64 `json:"elapsed_ms"`
			Used              int64 `json:"tokens_used"`
			Budget            int64 `json:"token_budget"`
		}
		if json.Unmarshal(env.Update, &u) != nil || u.ID == "" || u.Used < 0 || u.Budget < 0 || u.Millis < 0 {
			return
		}
		switch u.Status {
		case "user_paused", "back_off_paused", "no_progress_paused", "infra_paused", "doom_loop_paused":
			u.Status = "paused"
		case "budget_limited":
			u.Status = "budgetLimited"
		case "active", "blocked", "complete", "cleared":
		default:
			return
		}
		if u.Status != "cleared" {
			goal = &Goal{ID: u.ID, Objective: u.Objective, Status: u.Status, TimeUsedSeconds: u.Millis / 1000, TokensUsed: u.Used, TokenBudget: u.Budget}
		}
	case provider == ProviderOpenCode && kind == "session_info_update":
		var u struct {
			Meta struct {
				Goal json.RawMessage `json:"opencode/goal"`
			} `json:"_meta"`
		}
		// A missing key is a title or other metadata update. Only explicit null clears.
		if json.Unmarshal(env.Update, &u) != nil || len(u.Meta.Goal) == 0 {
			return
		}
		var data *struct{ ID, Objective, Status string }
		if json.Unmarshal(u.Meta.Goal, &data) != nil {
			return
		}
		if data != nil {
			if data.ID == "" || (data.Status != "active" && data.Status != "paused" && data.Status != "complete") {
				return
			}
			goal = &Goal{ID: data.ID, Objective: data.Objective, Status: data.Status}
		}
	default:
		return
	}
	if goal != nil && strings.TrimSpace(goal.Objective) == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.session == "" {
		if g.pending == nil {
			g.pending = make(map[string]*Goal)
		}
		g.pending[env.SessionID] = goal
	} else if g.session == env.SessionID {
		emit(Event{Kind: EventGoal, SessionID: g.session, Goal: goal})
	}
}

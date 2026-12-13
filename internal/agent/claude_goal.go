package agent

import (
	"regexp"
	"strings"
)

var claudeActiveGoal = regexp.MustCompile(`(?s)^Goal active: (.+) \((?:not yet evaluated|[0-9]+ turns?)\)$`)

type claudeGoal struct {
	session  string
	current  Goal
	answered bool
}

func (g *claudeGoal) observe(e claudeEnvelope, busy bool, emit func(Event)) {
	if e.ParentToolUseID != "" || e.SessionID == "" {
		return
	}
	if g.session != e.SessionID {
		*g = claudeGoal{session: e.SessionID}
	}
	switch e.Type {
	case "assistant":
		if e.Message == nil || len(e.Message.Content) == 0 {
			return
		}
		if e.Message.Model != "<synthetic>" {
			g.answered = g.current.Status == "active" && e.Message.finalAnswer()
			return
		}
		// Only CLI-generated acknowledgements are authoritative, never model prose.
		text := strings.TrimSpace(e.Message.Content[0].Text)
		var objective string
		switch {
		case strings.HasPrefix(text, "Goal set: "):
			objective = strings.TrimSpace(strings.TrimPrefix(text, "Goal set: "))
		case strings.HasPrefix(text, "Goal active: "):
			m := claudeActiveGoal.FindStringSubmatch(text)
			if m == nil {
				return
			}
			objective = strings.TrimSpace(m[1])
		case strings.HasPrefix(text, "Goal cleared"), strings.HasPrefix(text, "No goal set"):
			*g = claudeGoal{session: e.SessionID}
			emit(Event{Kind: EventGoal, SessionID: e.SessionID})
			return
		default:
			return
		}
		if objective == "" {
			return
		}
		if g.current.Objective != objective || strings.HasPrefix(text, "Goal set: ") {
			g.current = Goal{Objective: objective}
		}
		g.current.Status = "active"
		g.answered = false
	case "user":
		if !e.IsSynthetic || e.Message == nil || len(e.Message.Content) != 1 || g.current.Objective == "" {
			return
		}
		reason, ok := strings.CutPrefix(e.Message.Content[0].Text, "Stop hook feedback:\n["+g.current.Objective+"]: ")
		if !ok || strings.TrimSpace(reason) == "" || strings.Contains(reason, "\n[") {
			return
		}
		g.current.Status = "active"
		g.current.LastCheck = strings.TrimSpace(reason)
		g.current.Checks++
		g.answered = false
	case "result":
		// Claude has no completion event. A clean model turn without pending
		// tasks suggests the Stop hook passed. Later hook feedback can reopen it.
		answered := g.answered
		g.answered = false
		if !answered || busy || e.IsError || e.Subtype != "success" || e.TerminalReason != "" && e.TerminalReason != "completed" {
			return
		}
		g.current.Status = "complete"
	default:
		return
	}
	snapshot := g.current
	emit(Event{Kind: EventGoal, SessionID: e.SessionID, Goal: &snapshot})
}

// A successful process exit can follow a tool call or a truncated response.
// Older CLIs omit stop_reason, so require a final text block as well.
func (m *claudeMessage) finalAnswer() bool {
	if m.Model == "" || m.StopReason != "" && m.StopReason != "end_turn" {
		return false
	}
	hasText := false
	for _, block := range m.Content {
		switch block.Type {
		case "tool_use":
			return false
		case "text":
			hasText = hasText || strings.TrimSpace(block.Text) != ""
		}
	}
	return hasText
}

package agent

import "testing"

func TestClaudeSessionTitleChanged(t *testing.T) {
	parse := newClaudeParser()
	var sessions []string
	var titles []Event
	for _, line := range []string{
		`{"type":"system","subtype":"init","session_id":"main"}`,
		`{"type":"system","subtype":"session_title_changed","session_id":"main","title":"  Repair fixture parser  ","uuid":"event-1","written_at":"2026-01-01T00:00:00Z"}`,
		`{"type":"system","subtype":"session_title_changed","session_id":"main","title":"  "}`,
		`{"type":"system","subtype":"session_title_changed","session_id":"child","parent_tool_use_id":"agent-1","title":"Inspect fixtures"}`,
		`{"type":"system","subtype":"task_notification","task_id":"task-1","summary":"Task complete","title":"Task title"}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"tool-1","name":"Artifact","input":{"title":"Preview"}}]}}`,
	} {
		parse(line, func(ev Event) {
			switch ev.Kind {
			case EventSession:
				sessions = append(sessions, ev.SessionID)
			case EventSessionInfo:
				titles = append(titles, ev)
			case EventStatus:
				t.Errorf("unexpected status: %q", ev.Text)
			}
		})
	}
	if len(sessions) != 1 || sessions[0] != "main" {
		t.Errorf("expected only the initial session binding, got %v", sessions)
	}
	if len(titles) != 1 || titles[0].SessionID != "main" || titles[0].SessionTitle != "Repair fixture parser" {
		t.Fatalf("unexpected session title updates: %+v", titles)
	}
}

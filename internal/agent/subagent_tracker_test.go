package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestACPInvokeSubagentStaysRunningUntilTranscriptAndManageCompletion(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	transcriptPath := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(transcriptPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var events []Event
	emit := func(ev Event) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	proc := newACPTurnProcessor(ctx, RunRequest{Provider: ProviderAntigravity}, acpConfig{}, nil, emit, nil, acpTurnHooks{})
	proc.subagents.setTranscriptPathForTest(transcriptPath, 0)
	proc.subagents.pollInterval = 25 * time.Millisecond

	spawn := func(toolID, role, convID string) {
		in := json.RawMessage(`{"Role":"` + role + `","TypeName":"research"}`)
		out := json.RawMessage(`"Created the following subagent:\n{\n  \"conversationId\": \"` + convID + `\"\n}\nThe subagent will send you a message when it has completed."`)
		proc.processToolUpdate(acpUpdate{
			SessionUpdate: "tool_call",
			ToolCallID:    toolID,
			Name:          "invoke_subagent",
			Title:         "invoke_subagent",
			Status:        "in_progress",
			RawInput:      in,
		})
		proc.processToolUpdate(acpUpdate{
			SessionUpdate: "tool_call_update",
			ToolCallID:    toolID,
			Name:          "invoke_subagent",
			Status:        "completed",
			RawOutput:     out,
		})
	}

	spawn("tc-1", "Service Auditor", "sub-a")
	spawn("tc-2", "Domain Auditor", "sub-b")
	spawn("tc-3", "Native Auditor", "sub-c")

	hasEnd := func(toolID string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, e := range events {
			if e.Kind == EventToolEnd && e.ToolID == toolID {
				return true
			}
		}
		return false
	}

	// None of the 3 spawned background subagents should be marked finished on launch.
	for _, id := range []string{"tc-1", "tc-2", "tc-3"} {
		if hasEnd(id) {
			t.Fatalf("expected background subagent %s to remain running after spawn", id)
		}
	}

	// 1. sub-a reports back via SYSTEM_MESSAGE in parent transcript.jsonl.
	f, err := os.OpenFile(transcriptPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"step_index":48,"type":"SYSTEM_MESSAGE","status":"DONE","content":"<SYSTEM_MESSAGE>\n[Message] sender=sub-a content=Audit complete"}` + "\n")
	_ = f.Close()

	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) && !hasEnd("tc-1") {
		time.Sleep(15 * time.Millisecond)
	}
	if !hasEnd("tc-1") {
		t.Fatal("expected tc-1 to finish when sender=sub-a appeared in transcript")
	}
	if hasEnd("tc-2") || hasEnd("tc-3") {
		t.Fatal("expected tc-2 and tc-3 to stay running while only sub-a finished")
	}

	// 2. manage_subagents(action="list") reports sub-b idle and sub-c still running.
	proc.processToolUpdate(acpUpdate{
		SessionUpdate: "tool_call_update",
		ToolCallID:    "tc-list",
		Name:          "manage_subagents",
		Status:        "completed",
		RawInput:      json.RawMessage(`{"Action":"list"}`),
		RawOutput:     json.RawMessage(`"You have 2 active subagent(s):\n[{\"conversationId\":\"sub-b\",\"state\":\"idle\"},{\"conversationId\":\"sub-c\",\"state\":\"running\"}]"`) ,
	})
	if !hasEnd("tc-2") {
		t.Fatal("expected tc-2 to finish when manage_subagents reported idle")
	}
	if hasEnd("tc-3") {
		t.Fatal("expected tc-3 to stay running when manage_subagents reported running")
	}

	// 3. send_message re-activates sub-a; finalizePromptResult cleanly closes sub-a & sub-c.
	proc.processToolUpdate(acpUpdate{
		SessionUpdate: "tool_call_update",
		ToolCallID:    "tc-msg",
		Name:          "send_message",
		Status:        "completed",
		RawInput:      json.RawMessage(`{"Recipient":"sub-a","Message":"Continue"}`),
	})
	mu.Lock()
	restarted := false
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].ToolID == "tc-1" {
			restarted = events[i].Kind == EventToolStart
			break
		}
	}
	mu.Unlock()
	if !restarted {
		t.Fatal("expected send_message to re-activate tc-1 via EventToolStart")
	}

	var doneEv Event
	stdoutEOF := make(chan struct{})
	close(stdoutEOF)
	if err := proc.finalizePromptResult(json.RawMessage(`{"stopReason":"end_turn"}`), "parent-1", nil, stdoutEOF, &doneEv); err != nil {
		t.Fatal(err)
	}
	if !hasEnd("tc-3") {
		t.Fatal("expected finalizePromptResult to close remaining active subagent tc-3")
	}
}

func TestAntigravityCLIInvokeSubagentLifecycle(t *testing.T) {
	parse := newAntigravityParser()
	var events []Event
	emit := func(e Event) { events = append(events, e) }

	parse(`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"tool","tool_name":"invoke_subagent","tool_info":{"name":"invoke_subagent","parameters":{"Role":"Code Reviewer"}}}}`, emit)
	parse(`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"tool","tool_name":"invoke_subagent","duration_seconds":0.1,"tool_info":{"name":"invoke_subagent","parameters":{"Role":"Code Reviewer"},"output":"Created the following subagent:\n{\"conversationId\":\"sub-cli-1\"}"}}}`, emit)

	for _, e := range events {
		if e.Kind == EventToolEnd && e.ToolID == "agy-step-1" {
			t.Fatalf("CLI invoke_subagent should remain running after spawn: %+v", events)
		}
	}

	parse(`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"manage_subagents","tool_info":{"name":"manage_subagents","parameters":{"Action":"kill_all"},"output":"killed"}}}`, emit)
	foundStopped := false
	for _, e := range events {
		if e.Kind == EventToolEnd && e.ToolID == "agy-step-1" && e.ToolMeta == "stopped" {
			foundStopped = true
		}
	}
	if !foundStopped {
		t.Fatalf("expected kill_all to close agy-step-1 as stopped: %+v", events)
	}
}

func TestCodexCollabSpawnAgentStaysRunningUntilWait(t *testing.T) {
	var events []Event
	s := &codexAppServerSession{
		threadID: "main",
		onEvent:  func(e Event) { events = append(events, e) },
	}
	s.handleNotification("item/started", json.RawMessage(`{"item":{"id":"sp-1","type":"collabAgentToolCall","tool":"spawn_agent","prompt":"Audit auth","status":"inProgress"}}`))
	s.handleNotification("item/completed", json.RawMessage(`{"item":{"id":"sp-1","type":"collabAgentToolCall","tool":"spawn_agent","prompt":"Audit auth","status":"completed","agentsStates":{"agent-1":{"status":"running"}}}}`))

	for _, e := range events {
		if e.Kind == EventToolEnd && e.ToolID == "sp-1" {
			t.Fatalf("expected Codex spawn_agent to stay running while agent-1 is running: %+v", events)
		}
	}

	s.handleNotification("item/completed", json.RawMessage(`{"item":{"id":"wt-1","type":"collabAgentToolCall","tool":"wait_agent","status":"completed","agentsStates":{"agent-1":{"status":"completed","message":"Auth audit passed"}}}}`))
	closedSpawn := false
	for _, e := range events {
		if e.Kind == EventToolEnd && e.ToolID == "sp-1" && e.ToolDetail == "Auth audit passed" {
			closedSpawn = true
		}
	}
	if !closedSpawn {
		t.Fatalf("expected wait_agent completion to close tracked sp-1: %+v", events)
	}
}

func TestClaudeLocalAgentTaskMapsToSubagent(t *testing.T) {
	if got := classifyToolKind("local_agent"); got != "subagent" {
		t.Fatalf("classifyToolKind(local_agent) = %q, want subagent", got)
	}
	if got := classifyToolAction("local_agent", ""); got != ToolActionSubagent {
		t.Fatalf("classifyToolAction(local_agent) = %q, want subagent", got)
	}
	var events []Event
	parse := newClaudeParser()
	parse(`{"type":"system","subtype":"task_started","task_id":"bg-1","task_type":"local_agent","description":"Audit UI screens"}`, func(e Event) {
		events = append(events, e)
	})
	if len(events) != 1 || events[0].ToolKind != "subagent" || events[0].ToolAction != ToolActionSubagent {
		t.Fatalf("expected local_agent task_started to emit subagent tool event, got %+v", events)
	}
}

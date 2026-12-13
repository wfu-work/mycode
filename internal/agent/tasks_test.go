package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestHelperTaskServer(t *testing.T) {
	if os.Getenv("MYCODE_TEST_TASKS") != "1" {
		return
	}
	stopped := false
	write := func(v any) { data, _ := json.Marshal(v); fmt.Println(string(data)) }
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		var req codexRPCMessage
		_ = json.Unmarshal(input.Bytes(), &req)
		reply := func(result any) { write(map[string]any{"id": req.ID, "result": result}) }
		switch req.Method {
		case "initialize":
			var init struct {
				Capabilities struct{ ExperimentalAPI bool }
			}
			if json.Unmarshal(req.Params, &init) != nil || !init.Capabilities.ExperimentalAPI {
				write(map[string]any{"id": req.ID, "error": map[string]any{"code": -32600, "message": "background terminals require experimentalApi"}})
				continue
			}
			reply(map[string]any{})
		case "skills/list":
			reply(map[string]any{})
		case "thread/start":
			reply(map[string]any{"thread": map[string]string{"id": "mock-thread"}})
		case "turn/start":
			var params struct{ ApprovalPolicy string }
			if json.Unmarshal(req.Params, &params) != nil || params.ApprovalPolicy == "" {
				write(map[string]any{"id": req.ID, "error": map[string]any{"code": -32602, "message": "missing approval settings"}})
				continue
			}
			reply(json.RawMessage(`{"turn":{"id":"mock-turn"}}`))
			write(json.RawMessage(`{"method":"item/started","params":{"item":{"type":"commandExecution","command":"mock-serve","id":"mock-item","processId":"mock-process"}}}`))
			write(json.RawMessage(`{"method":"item/commandExecution/outputDelta","params":{"itemId":"mock-item","delta":"mock output"}}`))
			write(json.RawMessage(`{"method":"turn/completed","params":{"turn":{"id":"mock-turn","status":"completed"}}}`))
		case "thread/backgroundTerminals/list":
			if stopped {
				reply(json.RawMessage(`{"data":[]}`))
			} else {
				reply(json.RawMessage(`{"data":[{"processId":"mock-other","itemId":"other","command":"unrelated"},{"processId":"mock-process","itemId":"mock-item","command":"mock-serve"}]}`))
			}
		case "thread/backgroundTerminals/terminate":
			var p struct{ ThreadID, ProcessID string }
			_ = json.Unmarshal(req.Params, &p)
			stopped = p.ThreadID == "mock-thread" && p.ProcessID == "mock-process"
			reply(map[string]bool{"terminated": stopped})
		}
	}
}

func TestAgentTaskControls(t *testing.T) {
	t.Setenv("MYCODE_TEST_TASKS", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan Event, 64)
	req := RunRequest{Provider: ProviderCodex, WorktreePath: t.TempDir(), MonitorTasks: true}
	h, err := startCodexAppServerWithArgs(t.Context(), exe, []string{"-test.run=^TestHelperTaskServer$"}, req, func(e Event) { events <- e })
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cancel()
	timeout := time.After(5 * time.Second)
	completed := 0
	stopped := false
	for {
		select {
		case e := <-events:
			switch e.Kind {
			case EventError:
				t.Fatal(e.Err)
			case EventTurnCompleted:
				completed++
				if completed == 2 {
					if h.StopTask("mock-other") || !h.StopTask("mock-process") {
						t.Fatal("expected scoped stop")
					}
					stopped = true
				}
			case EventBackgroundTasks:
				if len(e.Tasks) > 0 {
					if len(e.Tasks) != 1 || e.Tasks[0].ID != "mock-process" {
						t.Fatal("unrelated task exposed")
					}
					if completed == 1 && !h.Steer("mock follow-up", nil) {
						t.Fatal("cannot continue on this thread")
					}
				}
			case EventDone:
				if !stopped {
					t.Fatal("released provider with a live terminal")
				}
				return
			}
		case <-timeout:
			t.Fatal("terminal watch did not settle")
		}
	}
}

func TestClaudeTaskSnapshot(t *testing.T) {
	parse := newClaudeParser()
	var updates [][]BackgroundTask
	for _, line := range []string{
		`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"mock-job","description":"Mock job","status":"running"}]}`,
		`{"type":"system","subtype":"task_notification","task_id":"mock-job","status":"stopped"}`,
	} {
		parse(line, func(e Event) {
			if e.Kind == EventBackgroundTasks {
				updates = append(updates, e.Tasks)
			}
		})
	}
	if len(updates) != 2 || len(updates[0]) != 1 || updates[0][0].ID != "mock-job" || len(updates[1]) != 0 {
		t.Fatalf("stale Claude task after stop: %+v", updates)
	}
}

func TestClaudeTaskWire(t *testing.T) {
	if os.Getenv("MYCODE_TEST_CLAUDE_TASKS") != "1" {
		return
	}
	in := json.NewDecoder(os.Stdin)
	var frame json.RawMessage
	if in.Decode(&frame) != nil {
		os.Exit(91)
	}
	fmt.Println(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"mock-job","description":"Mock job"}]}`)
	fmt.Println(`{"type":"result","result":"Mock reply"}`)
	var stop struct {
		RequestID string `json:"request_id"`
		Request   struct {
			Subtype string
			TaskID  string `json:"task_id"`
		}
	}
	if in.Decode(&stop) != nil || stop.Request.Subtype != "stop_task" || stop.Request.TaskID != "mock-job" {
		os.Exit(92)
	}
	fmt.Printf(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"Mock failure"}}`+"\n", stop.RequestID)
	fmt.Println(`{"type":"system","subtype":"task_notification","task_id":"mock-job","status":"completed"}`)
	if in.Decode(&frame) == nil {
		os.Exit(93)
	}
	os.Exit(0)
}

func TestClaudeTaskStopFailure(t *testing.T) {
	t.Setenv("MYCODE_TEST_CLAUDE_TASKS", "1")
	events := make(chan Event, 16)
	req := RunRequest{Provider: ProviderClaude, WorktreePath: t.TempDir(), MonitorTasks: true}
	h, err := startClaudeStreamWithArgs(t.Context(), os.Args[0], []string{"-test.run=^TestClaudeTaskWire$"}, req, func(e Event) { events <- e })
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cancel()
	var reported, cleared bool
	timeout := time.After(5 * time.Second)
	for {
		select {
		case e := <-events:
			switch e.Kind {
			case EventTurnCompleted:
				if h.StopTask("mock-other") || !h.StopTask("mock-job") {
					t.Fatal("stop scope")
				}
			case EventStatus:
				reported = e.StatusKey == "chat.stopTaskFailed"
			case EventBackgroundTasks:
				cleared = len(e.Tasks) == 0
			case EventDone:
				if !reported || !cleared {
					t.Fatalf("stop failure reported %v, task cleared %v", reported, cleared)
				}
				return
			}
		case <-timeout:
			t.Fatal("monitor did not settle")
		}
	}
}

func TestClaudeFollowUpResult(t *testing.T) {
	parse := newClaudeParser()
	var texts []string
	for _, s := range []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Mock first"}]}}`,
		`{"type":"result","result":"Mock first"}`,
		`{"type":"result","result":"Mock follow-up"}`,
	} {
		parse(s, func(e Event) {
			if e.Kind == EventText {
				texts = append(texts, e.Text)
			}
		})
	}
	if len(texts) != 2 || texts[1] != "Mock follow-up" {
		t.Fatalf("lost follow-up: %v", texts)
	}
}

package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestClaudeRetry(t *testing.T) {
	parse := newClaudeParser()
	var updates []Event
	parse(`{"type":"system","subtype":"api_retry","attempt":2,"max_retries":4,"retry_delay_ms":1000,"error_status":429}`, func(e Event) {
		if e.Kind == EventStatus {
			updates = append(updates, e)
		}
	})
	if len(updates) != 1 || updates[0].StatusArgs["attempt"] != 2 || updates[0].StatusArgs["max"] != 4 || updates[0].StatusKey == "" {
		t.Fatalf("retry events %+v", updates)
	}
}

func TestCodexLongOutputKeepsError(t *testing.T) {
	line, _ := json.Marshal(map[string]any{"type": "item.completed", "item": map[string]any{"id": "mock-cmd", "type": "command_execution", "command": "mock-check", "exit_code": 1, "aggregated_output": "start" + strings.Repeat("mock-line\n", 750) + "MOCK_ERROR_AT_END"}})
	var end Event
	newCodexParser()(string(line), func(e Event) {
		if e.Kind == EventToolEnd {
			end = e
		}
	})
	if !end.ToolError || !strings.HasPrefix(end.ToolDetail, "start") || !strings.HasSuffix(end.ToolDetail, "MOCK_ERROR_AT_END") || len([]rune(end.ToolDetail)) > 6000 {
		t.Fatalf("bad command preview %d runes", len([]rune(end.ToolDetail)))
	}
}

func TestFeedCommandBuffer(t *testing.T) {
	var b commandBuffer
	b.append("mock start\n")
	b.append(strings.Repeat("测", maxCommandOutput))
	b.append("\nmock end")
	if !strings.HasPrefix(b.output(), "mock start") || !strings.HasSuffix(b.output(), "mock end") || len([]rune(b.output())) > 6000 {
		t.Fatal("tail lost after buffer filled")
	}
	if _, full := commandOutput(b.output()); full != "" {
		t.Fatal("clipped output offered as complete")
	}
}

func TestClaudeLongCommandOutput(t *testing.T) {
	parse := newClaudeParser()
	parse(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","id":"mock-tool","input":{"command":"mock-run"}}]}}`, func(Event) {})
	raw := "start" + strings.Repeat("abcd", 1900) + "end"
	var end Event
	parse(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"mock-tool","content":"`+raw+`"}]}}`, func(e Event) {
		if e.Kind == EventToolEnd {
			end = e
		}
	})
	if !strings.HasSuffix(end.ToolDetail, "end") || len([]rune(end.ToolDetail)) > 6000 || end.ToolFullOutput != raw {
		t.Fatalf("bad preview %d, full %d", len(end.ToolDetail), len(end.ToolFullOutput))
	}
}

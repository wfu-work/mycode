package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCodexSummarySections(t *testing.T) {
	var got []Event
	s := &codexAppServerSession{threadID: "main", onEvent: func(e Event) {
		if e.Kind == EventThinking {
			got = append(got, e)
		}
	}}
	notify := func(method, body string) { s.handleNotification(method, json.RawMessage(body)) }
	notify("item/reasoning/textDelta", `{"itemId":"a","delta":"not a summary"}`)
	notify("item/reasoning/summaryPartAdded", `{"itemId":"a","summaryIndex":0}`)
	notify("item/reasoning/summaryTextDelta", `{"itemId":"a","delta":"Review"}`)
	notify("item/reasoning/summaryTextDelta", `{"itemId":"a","delta":" "}`)
	notify("item/reasoning/summaryPartAdded", `{"itemId":"a","summaryIndex":1}`)
	notify("item/reasoning/summaryTextDelta", `{"itemId":"a","delta":"Check tests"}`)
	notify("item/completed", `{"item":{"type":"reasoning","id":"a","summary":["Review billing","Check tests"],"content":["not a summary"]}}`)
	if len(got) != 5 || got[0].SummaryID == "" || got[0].SummaryID != got[1].SummaryID || got[0].SummaryID == got[2].SummaryID ||
		got[3].Text != "Review billing" || !got[3].ReplaceBlock || got[3].SummaryID != got[0].SummaryID || got[4].SummaryID != got[2].SummaryID {
		t.Fatalf("summary stream: %#v", got)
	}
}

func TestCodexSummaryCapability(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	if codexSummaryEnabled("unknown") {
		t.Fatal("missing cache")
	}
	raw := `{"models":[
 {"slug":"on","supports_reasoning_summaries":true},
 {"slug":"off","supports_reasoning_summaries":false,"default_reasoning_summary":"auto","supported_reasoning_levels":[{"effort":"low"}]},
 {"slug":"cli","default_reasoning_summary":"none","supported_reasoning_levels":[{"effort":"high"}]},
 {"slug":"other"}]}`
	if err := os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, resolved := extractCodexThread(json.RawMessage(`{"thread":{"id":"main"},"model":"cli"}`))
	if !codexSummaryEnabled(resolved) {
		t.Fatal("missing capability for resolved thread model")
	}
	for k, want := range map[string]bool{"on": true, "cli": true, "off": false, "": false, "other": false, "missing": false} {
		if codexSummaryEnabled(k) != want {
			t.Errorf("incorrect capability for %q", k)
		}
	}
}

func TestCodexTurnRequestOmitsSummary(t *testing.T) {
	method, params := codexTurnRequest(RunRequest{Prompt: "check repo", Model: "gpt-5.4"}, "thread-1", nil)
	if method != "turn/start" {
		t.Fatalf("expected turn/start, got %q", method)
	}
	if _, hasSummary := params["summary"]; hasSummary {
		t.Fatalf("turn/start must not request model-generated summary: %#v", params)
	}
}

func TestCodexCommandDurationMs(t *testing.T) {
	var got []Event
	s := &codexAppServerSession{
		threadID:   "main",
		cmdOutBufs: map[string]*commandBuffer{},
		cmdCommands: map[string]string{
			"cmd-1": "go test ./...",
			"cmd-2": "git status",
		},
		onEvent: func(e Event) {
			if e.Kind == EventToolEnd {
				got = append(got, e)
			}
		},
	}
	s.handleNotification("item/completed", json.RawMessage(`{"item":{"type":"commandExecution","id":"cmd-1","command":"go test ./...","aggregatedOutput":"ok","exitCode":0,"durationMs":10200,"status":"completed"}}`))
	s.handleNotification("item/completed", json.RawMessage(`{"item":{"type":"commandExecution","id":"cmd-2","command":"git status","aggregatedOutput":"","exitCode":0,"durationMs":350,"status":"completed"}}`))
	if len(got) != 2 {
		t.Fatalf("expected 2 tool end events, got %d", len(got))
	}
	if got[0].ToolMeta != "10s" {
		t.Fatalf("cmd-1 duration: got %q, want 10s", got[0].ToolMeta)
	}
	if got[1].ToolMeta != "1s" {
		t.Fatalf("cmd-2 duration: got %q, want 1s", got[1].ToolMeta)
	}
}

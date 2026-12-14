package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReconcileClaudeSessionCompletedAndIncomplete(t *testing.T) {
	home := t.TempDir()
	projDir := filepath.Join(home, ".claude", "projects", "demo-app")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Completed Claude turn (tool_use -> tool_result -> final end_turn reply).
	completedLog := strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-14T10:00:00Z","message":{"role":"user","content":"analyze this repository"}}`,
		`{"type":"assistant","timestamp":"2026-12-14T10:00:10Z","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"t1","name":"Read"}],"usage":{"input_tokens":1200,"cache_read_input_tokens":8000,"output_tokens":80}}}`,
		`{"type":"user","timestamp":"2026-12-14T10:00:12Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-14T10:01:25Z","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"Repository audit complete: 3 services found."}],"usage":{"input_tokens":1500,"cache_read_input_tokens":12000,"output_tokens":240}}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(projDir, "cl-done.jsonl"), []byte(completedLog), 0o644); err != nil {
		t.Fatal(err)
	}

	started, _ := time.Parse(time.RFC3339, "2026-12-14T10:00:01Z")
	res, ok := ReconcileSession(context.Background(), ReconcileRequest{
		Provider:  ProviderClaude,
		SessionID: "cl-done",
		Prompt:    "analyze this repository",
		StartedAt: started,
		HomeDir:   home,
	})
	if !ok || !res.Completed {
		t.Fatalf("expected completed Claude reconciliation, got ok=%v res=%+v", ok, res)
	}
	if res.ReplyText != "Repository audit complete: 3 services found." {
		t.Fatalf("unexpected reply text: %q", res.ReplyText)
	}
	if res.WorkDuration != "1m 25s" || res.Usage == nil || res.Usage.ContextUsed != 13500 {
		t.Fatalf("unexpected duration/usage: dur=%q usage=%+v", res.WorkDuration, res.Usage)
	}

	// 2. Mid-tool incomplete Claude turn must NOT falsely report completion.
	partialLog := strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-14T10:05:00Z","message":{"role":"user","content":"refactor auth"}}`,
		`{"type":"assistant","timestamp":"2026-12-14T10:05:20Z","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"text","text":"Let me inspect auth.go"},{"type":"tool_use","id":"t2","name":"Read"}]}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(projDir, "cl-partial.jsonl"), []byte(partialLog), 0o644); err != nil {
		t.Fatal(err)
	}
	startedPartial, _ := time.Parse(time.RFC3339, "2026-12-14T10:05:00Z")
	if res, ok := ReconcileSession(context.Background(), ReconcileRequest{
		Provider:  ProviderClaude,
		SessionID: "cl-partial",
		Prompt:    "refactor auth",
		StartedAt: startedPartial,
		HomeDir:   home,
	}); ok || res.Completed {
		t.Fatalf("expected incomplete Claude turn not to reconcile as complete, got %+v", res)
	}
}

func TestReconcileCodexSessionCompletedAndPartial(t *testing.T) {
	home := t.TempDir()
	codexDir := filepath.Join(home, ".codex", "sessions", "2026", "12", "14")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}

	doneLog := strings.Join([]string{
		`{"type":"event_msg","timestamp":"2026-12-14T11:00:00Z","payload":{"type":"user_message","message":"summarize mymail"}}`,
		`{"type":"response_item","timestamp":"2026-12-14T11:00:15Z","payload":{"type":"function_call","name":"shell"}}`,
		`{"type":"event_msg","timestamp":"2026-12-14T11:00:40Z","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":40000,"cached_input_tokens":32000,"output_tokens":350,"reasoning_output_tokens":100}}}}`,
		`{"type":"event_msg","timestamp":"2026-12-14T11:00:45Z","payload":{"type":"task_complete","last_agent_message":"Summary of mymail is ready."}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(codexDir, "rollout-cx-done.jsonl"), []byte(doneLog), 0o644); err != nil {
		t.Fatal(err)
	}
	started, _ := time.Parse(time.RFC3339, "2026-12-14T11:00:02Z")
	res, ok := ReconcileSession(context.Background(), ReconcileRequest{
		Provider:  ProviderCodex,
		SessionID: "cx-done",
		Prompt:    "summarize mymail",
		StartedAt: started,
		HomeDir:   home,
	})
	if !ok || !res.Completed || res.ReplyText != "Summary of mymail is ready." {
		t.Fatalf("expected Codex completed reconciliation, got ok=%v res=%+v", ok, res)
	}
	if res.Usage == nil || res.Usage.ContextUsed != 40000 || res.Usage.ThinkingTokens != 100 {
		t.Fatalf("unexpected Codex usage: %+v", res.Usage)
	}

	partialLog := strings.Join([]string{
		`{"type":"event_msg","timestamp":"2026-12-14T11:10:00Z","payload":{"type":"user_message","message":"fix build"}}`,
		`{"type":"response_item","timestamp":"2026-12-14T11:10:15Z","payload":{"type":"function_call","name":"shell"}}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(codexDir, "rollout-cx-partial.jsonl"), []byte(partialLog), 0o644); err != nil {
		t.Fatal(err)
	}
	started2, _ := time.Parse(time.RFC3339, "2026-12-14T11:10:00Z")
	if res, ok := ReconcileSession(context.Background(), ReconcileRequest{
		Provider:  ProviderCodex,
		SessionID: "cx-partial",
		Prompt:    "fix build",
		StartedAt: started2,
		HomeDir:   home,
	}); ok || res.Completed {
		t.Fatalf("expected partial Codex turn to stay incomplete, got %+v", res)
	}
}

func TestReconcileAntigravitySessionFullVsTruncatedAndPartial(t *testing.T) {
	home := t.TempDir()
	logsDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "agy-sess-1", ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fullLog := strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-14T12:00:00Z","content":"<USER_REQUEST>\n帮我分析下这个项目\n</USER_REQUEST>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-14T12:00:30Z","input_tokens":18000,"cache_read_tokens":42000,"output_tokens":300,"tool_calls":[{"name":"read_file"}]}`,
		`{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-14T12:01:27Z","input_tokens":5000,"cache_read_tokens":55100,"output_tokens":820,"content":"项目分析完成：mymail 是一个 Go 邮件客户端项目。"}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(logsDir, "transcript_full.jsonl"), []byte(fullLog), 0o644); err != nil {
		t.Fatal(err)
	}
	started, _ := time.Parse(time.RFC3339, "2026-12-14T12:00:01Z")
	res, ok := ReconcileSession(context.Background(), ReconcileRequest{
		Provider:  ProviderAntigravity,
		SessionID: "agy-sess-1",
		Prompt:    "帮我分析下这个项目",
		StartedAt: started,
		HomeDir:   home,
	})
	if !ok || !res.Completed {
		t.Fatalf("expected Antigravity full transcript reconciliation, got ok=%v res=%+v", ok, res)
	}
	if res.ReplyText != "项目分析完成：mymail 是一个 Go 邮件客户端项目。" || res.WorkDuration != "1m 27s" {
		t.Fatalf("unexpected Antigravity result: %+v", res)
	}
	if res.Usage == nil || res.Usage.ContextUsed != 60100 {
		t.Fatalf("unexpected Antigravity usage: %+v", res.Usage)
	}

	// Truncated compact transcript without transcript_full.jsonl must NOT hydrate truncated prose.
	truncDir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "agy-sess-trunc", ".system_generated", "logs")
	if err := os.MkdirAll(truncDir, 0o755); err != nil {
		t.Fatal(err)
	}
	truncLog := strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-14T12:10:00Z","content":"<USER_REQUEST>\n帮我分析下这个项目\n</USER_REQUEST>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-14T12:11:00Z","content":"partial<truncated>","truncated_fields":["content"]}`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(truncDir, "transcript.jsonl"), []byte(truncLog), 0o644); err != nil {
		t.Fatal(err)
	}
	started2, _ := time.Parse(time.RFC3339, "2026-12-14T12:10:00Z")
	if res, ok := ReconcileSession(context.Background(), ReconcileRequest{
		Provider:  ProviderAntigravity,
		SessionID: "agy-sess-trunc",
		Prompt:    "帮我分析下这个项目",
		StartedAt: started2,
		HomeDir:   home,
	}); ok || res.Completed {
		t.Fatalf("expected truncated Antigravity reply not to be hydrated, got %+v", res)
	}

	// Path traversal attempt must always be rejected.
	if _, ok := ReconcileSession(context.Background(), ReconcileRequest{
		Provider:  ProviderAntigravity,
		SessionID: "../escape",
		HomeDir:   home,
	}); ok {
		t.Fatal("expected unsafe SessionID to be rejected")
	}
}

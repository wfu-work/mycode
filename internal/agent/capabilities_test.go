package agent

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHelperClaudeStream(t *testing.T) {
	if os.Getenv("MYCODE_TEST_CLAUDE_STREAM") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	write := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintln(os.Stdout, string(b))
	}

	turn := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var env map[string]any
		if json.Unmarshal([]byte(line), &env) != nil {
			continue
		}
		if env["type"] == "user" {
			turn++
			msg, _ := env["message"].(map[string]any)
			content, _ := msg["content"].([]any)
			sawImage := false
			for _, rawBlk := range content {
				if blk, ok := rawBlk.(map[string]any); ok && blk["type"] == "image" {
					sawImage = true
				}
			}

			// Emit session init + permission control_request + question control_request on first turn.
			if turn == 1 {
				write(map[string]any{
					"type":       "system",
					"subtype":    "init",
					"session_id": "claude-stream-sess-1",
				})
				write(map[string]any{
					"type":       "control_request",
					"request_id": "req-perm-1",
					"request": map[string]any{
						"subtype":     "can_use_tool",
						"tool_name":   "Bash",
						"tool_use_id": "toolu-bash-1",
						"input":       map[string]any{"command": "git status"},
					},
				})
				// Wait for control_response for req-perm-1.
				var approved bool
				for sc.Scan() {
					var resp struct {
						Type     string `json:"type"`
						Response struct {
							RequestID string `json:"request_id"`
							Response  struct {
								Behavior string `json:"behavior"`
							} `json:"response"`
						} `json:"response"`
					}
					if json.Unmarshal([]byte(sc.Text()), &resp) == nil && resp.Type == "control_response" && resp.Response.RequestID == "req-perm-1" {
						approved = resp.Response.Response.Behavior == "allow"
						break
					}
				}

				// Ask a live interactive question.
				write(map[string]any{
					"type":       "control_request",
					"request_id": "req-q-1",
					"request": map[string]any{
						"subtype":   "can_use_tool",
						"tool_name": "AskUserQuestion",
						"input": map[string]any{
							"questions": []map[string]any{
								{
									"question": "Which target?",
									"options":  []map[string]string{{"label": "Fast (Recommended)"}, {"label": "Safe"}},
								},
							},
						},
					},
				})
				var qAns string
				for sc.Scan() {
					var resp struct {
						Type     string `json:"type"`
						Response struct {
							RequestID string `json:"request_id"`
							Response  struct {
								UpdatedInput struct {
									Answers map[string]string `json:"answers"`
								} `json:"updatedInput"`
							} `json:"response"`
						} `json:"response"`
					}
					if json.Unmarshal([]byte(sc.Text()), &resp) == nil && resp.Type == "control_response" && resp.Response.RequestID == "req-q-1" {
						qAns = resp.Response.Response.UpdatedInput.Answers["Which target?"]
						break
					}
				}

				write(map[string]any{
					"type": "assistant",
					"message": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": fmt.Sprintf("img=%v approved=%v ans=%s", sawImage, approved, qAns)},
						},
					},
				})
				write(map[string]any{
					"type":       "prompt_suggestion",
					"suggestion": "Run unit tests next",
				})
				write(map[string]any{
					"type":           "result",
					"session_id":     "claude-stream-sess-1",
					"total_cost_usd": 0.012,
					"usage": map[string]any{
						"input_tokens":            1200,
						"output_tokens":           300,
						"cache_read_input_tokens": 4000,
					},
					"modelUsage": map[string]any{
						"claude-opus": map[string]any{"contextWindow": 200000},
					},
				})
			}
		}
	}
}

func TestClaudeStreamBidirectionalApprovalQuestionImagesAndSuggestions(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("MYCODE_TEST_CLAUDE_STREAM", "1")
	workDir := t.TempDir()
	imgPath := filepath.Join(workDir, "shot.png")
	// Minimal 1x1 PNG bytes.
	pngBytes, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	if err := os.WriteFile(imgPath, pngBytes, 0o600); err != nil {
		t.Fatalf("write png: %v", err)
	}

	var (
		mu          sync.Mutex
		events      []Event
		handle      *RunHandle
		sawApproval bool
		sawQuestion bool
	)
	h, err := startClaudeStreamWithArgs(
		context.Background(),
		exe,
		[]string{"-test.run=^TestHelperClaudeStream$"},
		RunRequest{
			Provider:     ProviderClaude,
			WorktreePath: workDir,
			Prompt:       "Inspect screenshot",
			Images:       []string{imgPath},
		},
		func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			hRef := handle
			mu.Unlock()
			if ev.Kind == EventApproval && hRef != nil {
				mu.Lock()
				sawApproval = true
				mu.Unlock()
				go hRef.ResolveApproval(ev.ApprovalID, ApprovalAllowOnce)
			}
			if ev.Kind == EventQuestions && ev.QuestionID != "" && ev.QuestionRequest != nil {
				if ev.QuestionRequest.Reply([]QuestionAnswer{}) {
					t.Error("Claude accepted an empty questionnaire")
				}
				replied := ev.QuestionRequest.Reply([]QuestionAnswer{{Selected: []int{0}}})
				mu.Lock()
				sawQuestion = replied
				mu.Unlock()
			}
		},
	)
	if err != nil {
		t.Fatalf("startClaudeStreamWithArgs: %v", err)
	}
	mu.Lock()
	handle = h
	mu.Unlock()

	select {
	case <-h.Done():
	case <-time.After(10 * time.Second):
		h.Cancel()
		t.Fatal("timed out waiting for Claude stream turn")
	}

	mu.Lock()
	defer mu.Unlock()
	if !sawApproval {
		t.Fatal("expected EventApproval from Claude control_request")
	}
	if !sawQuestion {
		t.Fatal("expected live EventQuestions with QuestionID from Claude AskUserQuestion")
	}
	var gotText string
	var gotSuggestions []string
	var gotUsage *UsageStats
	for _, ev := range events {
		if ev.Kind == EventText {
			gotText += ev.Text
		}
		if ev.Kind == EventSuggestions {
			gotSuggestions = append(gotSuggestions, ev.Suggestions...)
		}
		if ev.Kind == EventUsage && ev.Usage != nil {
			gotUsage = ev.Usage
		}
	}
	if !strings.Contains(gotText, "img=true approved=true ans=Fast (Recommended)") {
		t.Fatalf("unexpected assistant text: %q", gotText)
	}
	if len(gotSuggestions) != 1 || gotSuggestions[0] != "Run unit tests next" {
		t.Fatalf("unexpected suggestions: %+v", gotSuggestions)
	}
	if gotUsage == nil || gotUsage.ContextWindow != 200000 || gotUsage.ContextUsed != 5200 {
		t.Fatalf("expected ContextUsed=5200 ContextWindow=200000, got %+v", gotUsage)
	}
}

func TestHelperCodexAppServer(t *testing.T) {
	if os.Getenv("MYCODE_TEST_CODEX_APPSERVER") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	write := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintln(os.Stdout, string(b))
	}

	var steered string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var msg codexRPCMessage
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"userAgent": "codex-test"}})
		case "skills/list":
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "Method not found"}})
		case "thread/start", "thread/fork":
			tid := "codex-th-1"
			if msg.Method == "thread/fork" {
				tid = "codex-th-fork-2"
			}
			write(map[string]any{"method": "thread/name/updated", "params": json.RawMessage(`{"threadId":"codex-th-1","threadName":"Early title"}`)})
			write(map[string]any{"method": "thread/name/updated", "params": json.RawMessage(`{"threadId":"child","threadName":"Early child title"}`)})
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"thread": map[string]any{"id": tid, "name": "Initial task"}}})
		case "turn/start":
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"turn": map[string]any{"id": "turn-1"}}})
			// Notify the client on the same stream before sending requests that need an active turn.
			write(map[string]any{"method": "turn/started", "params": json.RawMessage(`{"threadId":"codex-th-1","turn":{"id":"turn-1","status":"inProgress"}}`)})
			if os.Getenv("MYCODE_TEST_CODEX_ASYNC") == "1" {
				const item = `{"item":{"type":"agentMessage","id":"ask-shape","delivery":"async","text":"Shape?\n- Circle\n- Square\n\nColor?","questions":[{"title":"Shape?","options":["Circle","Square"]},{"title":"Color?"}]}}`
				write(map[string]any{"method": "item/started", "params": json.RawMessage(item)})
				write(map[string]any{"method": "item/agentMessage/delta", "params": json.RawMessage(`{"itemId":"ask-shape","delta":"Shape?\n- Circle"}`)})
				for _, params := range []string{
					item, item,
					`{"item":{"type":"agentMessage","id":"invalid","delivery":"async","text":"Keep this text","questions":[{"title":" ","options":["A"]}]}}`,
					`{"item":{"type":"agentMessage","id":"plain","text":"Size?\n- Small\n- Large","questions":[{"title":"Size?","options":["Small","Large"]}]}}`,
					`{"item":{"type":"agentMessage","id":"next","delivery":"async","text":"More context","questions":[{"title":"Label?","options":null}]}}`,
				} {
					write(map[string]any{"method": "item/completed", "params": json.RawMessage(params)})
				}
				write(map[string]any{"method": "turn/completed", "params": json.RawMessage(`{"turn":{"id":"turn-1","status":"completed"}}`)})
				continue
			}
			if os.Getenv("MYCODE_TEST_CODEX_TURN_FAILURE") == "1" {
				// A child finishing on the shared transport must not mask the parent's failure.
				write(map[string]any{"method": "turn/started", "params": json.RawMessage(`{"threadId":"child","turn":{"id":"child-turn"}}`)})
				write(map[string]any{"method": "turn/completed", "params": json.RawMessage(`{"threadId":"child","turn":{"id":"child-turn","status":"completed"}}`)})
				write(map[string]any{
					"method": "turn/completed",
					"params": json.RawMessage(`{"turn":{"id":"turn-1","status":"failed","error":{"message":"Synthetic request failed","additionalDetails":"Synthetic provider detail"}}}`),
				})
				continue
			}
			hook := map[string]any{
				"id": "hook-fixture", "eventName": "userPromptSubmit", "source": "plugin",
				"sourcePath": "/mock/.codex/plugins/cache/sample-market/sample-plugin/1/hooks/hooks.json",
			}
			for _, status := range []string{"completed", "failed"} {
				hook["status"] = "running"
				write(map[string]any{"method": "hook/started", "params": map[string]any{"run": hook}})
				hook["status"] = status
				hook["entries"] = []map[string]string{{"kind": "warning", "text": "synthetic hook diagnostic"}, {"kind": "context", "text": "synthetic injected context"}}
				write(map[string]any{"method": "hook/completed", "params": map[string]any{"run": hook}})
				delete(hook, "entries")
			}
			write(map[string]any{"method": "model/rerouted", "params": json.RawMessage(`{"fromModel":"mock-model","toModel":"mock-alternate","reason":"mockReason"}`)})
			write(map[string]any{"method": "configWarning", "params": json.RawMessage(`{"summary":"Synthetic config warning","details":"Synthetic config detail"}`)})
			write(map[string]any{"method": "error", "params": json.RawMessage(`{"willRetry":true,"error":{"message":"Synthetic retry"}}`)})
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "thread/name/updated",
				"params":  map[string]any{"threadId": "codex-th-1", "threadName": "Refactor auth flow"},
			})
			write(map[string]any{"method": "thread/started", "params": json.RawMessage(`{"thread":{"id":"child","name":"Child task"}}`)})
			write(map[string]any{"method": "thread/name/updated", "params": json.RawMessage(`{"threadId":"child","threadName":"Child task"}`)})
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/plan/updated",
				"params": map[string]any{
					"plan": []map[string]any{{"step": "Audit code", "status": "completed"}, {"step": "Patch handler", "status": "in_progress"}},
				},
			})
			// Send command approval reverse RPC.
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      9001,
				"method":  "item/commandExecution/requestApproval",
				"params": map[string]any{
					"itemId":  "cmd-1",
					"command": "go test ./...",
					"cwd":     "/tmp/wt",
				},
			})
			var permDecision string
			for sc.Scan() {
				var r codexRPCMessage
				if json.Unmarshal([]byte(sc.Text()), &r) == nil {
					if r.Method == "turn/steer" {
						var sp struct {
							Input []struct {
								Text string `json:"text"`
							} `json:"input"`
						}
						_ = json.Unmarshal(r.Params, &sp)
						if len(sp.Input) > 0 {
							steered = sp.Input[0].Text
						}
						write(map[string]any{"jsonrpc": "2.0", "id": r.ID, "result": map[string]any{"turnId": "turn-1"}})
						continue
					}
					if idNum, ok := parseRPCNumericID(r.ID); ok && idNum == 9001 {
						var d struct {
							Decision string `json:"decision"`
						}
						_ = json.Unmarshal(r.Result, &d)
						permDecision = d.Decision
						break
					}
				}
			}
			// Also ask user input.
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      9002,
				"method":  "item/tool/requestUserInput",
				"params": map[string]any{
					"isBlocking": true,
					"itemId":     "ask-1",
					"questions": []map[string]any{
						{"id": "q_db", "question": "Choose database", "isSecret": true, "options": []map[string]any{{"label": "SQLite"}, {"label": "Postgres"}}},
					},
				},
			})
			var dbAns string
			for sc.Scan() {
				var r codexRPCMessage
				if json.Unmarshal([]byte(sc.Text()), &r) == nil {
					if r.Method == "turn/steer" {
						var sp struct {
							Input []struct {
								Text string `json:"text"`
							} `json:"input"`
						}
						_ = json.Unmarshal(r.Params, &sp)
						if len(sp.Input) > 0 {
							steered = sp.Input[0].Text
						}
						write(map[string]any{"jsonrpc": "2.0", "id": r.ID, "result": map[string]any{"turnId": "turn-1"}})
						continue
					}
					if idNum, ok := parseRPCNumericID(r.ID); ok && idNum == 9002 {
						var res struct {
							Answers map[string]struct {
								Answers []string `json:"answers"`
							} `json:"answers"`
						}
						_ = json.Unmarshal(r.Result, &res)
						if a, ok := res.Answers["q_db"]; ok && len(a.Answers) > 0 {
							dbAns = a.Answers[0]
						}
						break
					}
				}
			}

			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "item/agentMessage/delta",
				"params":  map[string]any{"itemId": "m-1", "delta": fmt.Sprintf("perm=%s db=%s steer=%s", permDecision, dbAns, steered)},
			})
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "thread/tokenUsage/updated",
				"params": map[string]any{
					"tokenUsage": map[string]any{
						"total":              map[string]any{"inputTokens": 3000, "outputTokens": 500, "totalTokens": 3500},
						"last":               map[string]any{"totalTokens": 1200},
						"modelContextWindow": 272000,
					},
				},
			})
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/completed",
				"params":  map[string]any{"turn": map[string]any{"id": "turn-1", "status": "completed"}},
			})
		}
	}
}

func TestCodexAppServerApprovalUserInputSteerAndContextWindow(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("MYCODE_TEST_CODEX_APPSERVER", "1")
	workDir := t.TempDir()

	var (
		mu      sync.Mutex
		events  []Event
		handle  *RunHandle
		steered bool
		titles  []string
	)
	handleReady := make(chan struct{})
	h, err := startCodexAppServerWithArgs(
		context.Background(),
		exe,
		[]string{"-test.run=^TestHelperCodexAppServer$"},
		RunRequest{
			Provider:     ProviderCodex,
			WorktreePath: workDir,
			Prompt:       "Refactor auth",
			Mode:         ModeCodexWorkspaceWrite,
			WebSearch:    true,
		},
		func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			if ev.Kind == EventSessionInfo {
				titles = append(titles, ev.SessionTitle)
			}
			mu.Unlock()

			if ev.Kind == EventApproval {
				go func(apID string) {
					<-handleReady
					if handle.Steer("Keep backwards compatibility", nil) {
						mu.Lock()
						steered = true
						mu.Unlock()
					}
					handle.ResolveApproval(apID, ApprovalAllowAlways)
				}(ev.ApprovalID)
			}
			if ev.Kind == EventQuestions && ev.QuestionID != "" {
				encoded, err := json.Marshal(ev.Questions)
				if err != nil || !strings.Contains(string(encoded), `"is_secret":true`) {
					t.Errorf("Codex secret input was not marked in the question payload: %s (%v)", encoded, err)
				}
				if ev.QuestionRequest == nil || !ev.QuestionRequest.Reply([]QuestionAnswer{{Selected: []int{1}}}) {
					t.Error("Codex should accept a structured choice")
					go func() {
						<-handleReady
						handle.ResolveUserInput(ev.QuestionID, "[2] Postgres")
					}()
				}
			}
		},
	)
	if err != nil {
		t.Fatalf("startCodexAppServerWithArgs: %v", err)
	}
	handle = h
	close(handleReady)

	select {
	case <-h.Done():
	case <-time.After(10 * time.Second):
		h.Cancel()
		t.Fatal("timed out waiting for Codex app-server turn")
	}

	mu.Lock()
	defer mu.Unlock()
	if !steered {
		t.Fatal("expected Codex app-server mid-flight Steer to succeed")
	}
	if len(titles) != 2 || titles[0] != "Early title" || titles[1] != "Refactor auth flow" {
		t.Fatalf("expected titles for the primary thread only, got %q", titles)
	}
	var gotText string
	var gotUsage *UsageStats
	var gotPlan int
	var hooks []Event
	var rerouted, warning, retry bool
	for _, ev := range events {
		if ev.Kind == EventSession && ev.SessionID != "codex-th-1" {
			t.Fatalf("unexpected session switch to %q", ev.SessionID)
		}
		if ev.Kind == EventText {
			if ev.TextID != "m-1" {
				t.Fatalf("unexpected Codex message ID: %q", ev.TextID)
			}
			gotText += ev.Text
		}
		if ev.Kind == EventUsage && ev.Usage != nil {
			gotUsage = ev.Usage
		}
		if ev.Kind == EventPlan {
			gotPlan = len(ev.PlanSteps)
		}
		if (ev.Kind == EventToolStart || ev.Kind == EventToolEnd) && ev.ToolKind == "status" {
			hooks = append(hooks, ev)
		}
		if ev.Kind == EventStatus {
			rerouted = rerouted || strings.Contains(ev.Text, "mock-model -> mock-alternate (mockReason)")
			warning = warning || strings.Contains(ev.Text, "Synthetic config warning (Synthetic config detail)")
			retry = retry || ev.Text == "Synthetic retry"
		}
		if ev.Kind == EventError {
			t.Fatalf("a retrying diagnostic must not fail the turn: %s", ev.Err)
		}
	}
	if !strings.Contains(gotText, "perm=acceptForSession db=Postgres steer=Keep backwards compatibility") {
		t.Fatalf("unexpected Codex app-server text: %q", gotText)
	}
	if gotUsage == nil || gotUsage.TotalTokens != 3500 || gotUsage.ContextWindow != 272000 || gotUsage.ContextUsed != 1200 {
		t.Fatalf("expected TotalTokens=3500 ContextUsed=1200 ContextWindow=272000, got %+v", gotUsage)
	}
	if gotPlan != 2 {
		t.Fatalf("expected 2 plan steps, got %d", gotPlan)
	}
	if !rerouted || !warning || !retry {
		t.Fatalf("missing Codex diagnostics, rerouted=%v warning=%v retry=%v", rerouted, warning, retry)
	}
	if len(hooks) != 4 || hooks[0].ToolID != hooks[1].ToolID || hooks[2].ToolID != hooks[3].ToolID || hooks[0].ToolID == hooks[2].ToolID {
		t.Fatalf("Hook starts and completions were not paired by invocation: %+v", hooks)
	}
	if got := hooks[1].ToolTarget; got != "/mock/.codex/plugins/cache/sample-market/sample-plugin/1/hooks/hooks.json" {
		t.Fatalf("Hook row lost the full source path: %q", got)
	}
	last := hooks[3]
	if last.Kind != EventToolEnd || !last.ToolError || last.ToolLabel != "UserPromptSubmit · sample-plugin" || !strings.Contains(last.ToolDetail, "/mock/.codex/plugins/cache/sample-market/sample-plugin/1/hooks/hooks.json") || !strings.Contains(last.ToolDetail, "hook-fixture") || !strings.Contains(last.ToolDetail, "synthetic hook diagnostic") || strings.Contains(last.ToolDetail, "synthetic injected context") {
		t.Fatalf("Hook details should identify the source and retain only user-visible output: %+v", last)
	}
}

func TestCodexAppServerAsyncQuestions(t *testing.T) {
	t.Setenv("MYCODE_TEST_CODEX_APPSERVER", "1")
	t.Setenv("MYCODE_TEST_CODEX_ASYNC", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var questions []Event
	var text strings.Builder
	h, err := startCodexAppServerWithArgs(t.Context(), exe, []string{"-test.run=^TestHelperCodexAppServer$"}, RunRequest{
		Provider: ProviderCodex, WorktreePath: t.TempDir(),
	}, func(ev Event) {
		switch ev.Kind {
		case EventQuestions:
			questions = append(questions, ev)
		case EventText:
			text.WriteString(ev.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cancel()
	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("async questions must not pause the turn")
	}
	if len(questions) != 2 {
		t.Fatalf("want two distinct async prompts, got %+v", questions)
	}
	first := questions[0]
	if first.AsyncQuestionID != "ask-shape" || first.Text != "Shape?\n- Circle\n- Square\n\nColor?" ||
		questions[1].AsyncQuestionID != "next" || questions[1].Text != "" {
		t.Fatalf("only exact question copies should be hidden: %+v", questions)
	}
	if first.QuestionID != "" || first.QuestionRequest != nil || len(first.Questions) != 2 ||
		first.Questions[0].Prompt != "Shape?" || len(first.Questions[0].Options) != 2 ||
		first.Questions[0].Options[1].Label != "Square" || first.Questions[0].Options[1].Number != 2 ||
		first.Questions[0].HasOther || len(first.Questions[1].Options) != 0 || first.Questions[1].Prompt != "Color?" {
		t.Fatalf("unexpected async questions: %+v", first)
	}
	if got := text.String(); strings.Count(got, "Shape?") != 1 || !strings.Contains(got, "Keep this text") ||
		!strings.Contains(got, "Size?") || !strings.Contains(got, "More context") {
		t.Fatalf("lost transcript text or repeated a delta: %q", got)
	}
}

func TestCodexAppServerTurnFailureDetails(t *testing.T) {
	t.Setenv("MYCODE_TEST_CODEX_APPSERVER", "1")
	t.Setenv("MYCODE_TEST_CODEX_TURN_FAILURE", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	failures := make(chan string, 4)
	h, err := startCodexAppServerWithArgs(t.Context(), exe, []string{"-test.run=^TestHelperCodexAppServer$"}, RunRequest{Provider: ProviderCodex, WorktreePath: t.TempDir()}, func(ev Event) {
		if ev.Kind == EventError {
			failures <- ev.Err
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cancel()
	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for synthetic failure")
	}
	select {
	case failure := <-failures:
		if !strings.Contains(failure, "Synthetic request failed (Synthetic provider detail)") {
			t.Fatalf("missing Codex failure detail: %q", failure)
		}
	default:
		t.Fatal("expected an error event")
	}
}

func TestHelperACPPoolServer(t *testing.T) {
	if os.Getenv("MYCODE_TEST_ACP_POOL") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	write := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintln(os.Stdout, string(b))
	}

	initCount := 0
	promptCount := 0
	resumed := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var msg acpMessage
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			initCount++
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
		case "session/new":
			write(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"child","update":{"sessionUpdate":"session_info_update","title":"Early child title"}}`)})
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": "pool-sess-1"}})
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "pool-sess-1",
					"update": map[string]any{
						"sessionUpdate": "available_commands_update",
						"availableCommands": []map[string]any{
							{"name": "compact", "description": "Compact context"},
							{"name": "review", "description": "Review branch"},
						},
					},
				},
			})
		case "session/resume", "session/load":
			resumed = true
			write(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"pool-sess-1","update":{"sessionUpdate":"session_info_update","title":"Resumed task"}}`)})
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": "pool-sess-1"}})
		case "session/set_mode", "session/set_model", "session/set_config_option":
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		case "session/prompt":
			promptCount++
			var p struct {
				Prompt []map[string]any `json:"prompt"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			sawResourceLink := false
			for _, blk := range p.Prompt {
				if blk["type"] == "resource_link" {
					sawResourceLink = true
				}
				if blk["type"] == "text" && blk["text"] == "/compact example" {
					write(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"pool-sess-1","update":{"sessionUpdate":"available_commands_update","availableCommands":[]}}`)})
				}
			}
			if !resumed {
				write(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"pool-sess-1","update":{"sessionUpdate":"session_info_update","title":"Pooled ACP Title"}}`)})
			}
			write(map[string]any{"method": "session/update", "params": json.RawMessage(`{"sessionId":"child","update":{"sessionUpdate":"session_info_update","title":"Child task"}}`)})
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "pool-sess-1",
					"update": map[string]any{
						"sessionUpdate": "usage_update",
						"used":          12000,
						"size":          128000,
					},
				},
			})
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "pool-sess-1",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": fmt.Sprintf("inits=%d prompts=%d res=%v", initCount, promptCount, sawResourceLink)},
					},
				},
			})
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{"stopReason": "end_turn"},
			})
		}
	}
}

func TestACPSessionPoolReuseAndProtocolFeatures(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("MYCODE_TEST_ACP_POOL", "1")
	workDir := t.TempDir()
	docFile := filepath.Join(workDir, "spec.md")
	if err := os.WriteFile(docFile, []byte("# spec"), 0o600); err != nil {
		t.Fatalf("write spec: %v", err)
	}

	pool := newACPSessionPool()
	defer pool.CloseAll()

	runTurn := func(pool *acpSessionPool, prompt string, files []string, sessionID, generation string) (text string, cmds []SlashCommand, title string, usage *UsageStats) {
		var mu sync.Mutex
		h, err := startACPWithPool(
			context.Background(),
			pool,
			exe,
			acpConfig{
				Label:        "test acp",
				ProviderName: "TestACP",
				Args:         []string{"-test.run=^TestHelperACPPoolServer$"},
				ModeID:       "auto",
			},
			RunRequest{
				Provider:               ProviderAntigravity,
				ThreadID:               "th-pool-1",
				WorktreePath:           workDir,
				Prompt:                 prompt,
				Files:                  files,
				SessionID:              sessionID,
				SessionCacheGeneration: generation,
			},
			func(ev Event) {
				mu.Lock()
				defer mu.Unlock()
				switch ev.Kind {
				case EventText:
					text += ev.Text
				case EventCommands:
					cmds = ev.Commands
				case EventSessionInfo:
					if ev.SessionID != "pool-sess-1" {
						t.Errorf("unexpected ACP session title: %q for %q", ev.SessionTitle, ev.SessionID)
					}
					title = ev.SessionTitle
				case EventUsage:
					if ev.Usage != nil {
						u := *ev.Usage
						usage = &u
					}
				}
			},
		)
		if err != nil {
			t.Fatalf("startACPWithPool: %v", err)
		}
		select {
		case <-h.Done():
		case <-time.After(10 * time.Second):
			h.Cancel()
			t.Fatal("timed out waiting for pooled ACP turn")
		}
		return text, cmds, title, usage
	}

	txt1, cmds1, title1, usage1 := runTurn(pool, "first", []string{docFile}, "", "mock-generation-1")
	if txt1 != "inits=1 prompts=1 res=true" {
		t.Fatalf("turn 1 text = %q, want inits=1 prompts=1 res=true", txt1)
	}
	if len(cmds1) != 2 || cmds1[0].Name != "compact" {
		t.Fatalf("unexpected commands: %+v", cmds1)
	}
	if title1 != "Pooled ACP Title" {
		t.Fatalf("unexpected title: %q", title1)
	}
	if usage1 == nil || usage1.ContextUsed != 12000 || usage1.ContextWindow != 128000 {
		t.Fatalf("unexpected context usage: %+v", usage1)
	}

	// Second turn on the same ThreadID must reuse the warm process without re-initializing.
	txt2, cmds2, _, _ := runTurn(pool, "/compact example", nil, "pool-sess-1", "mock-generation-1")
	if txt2 != "inits=1 prompts=2 res=false" || cmds2 == nil || len(cmds2) != 0 {
		t.Fatalf("turn 2 = %q, commands = %+v, want warm worker reuse and an empty command replacement", txt2, cmds2)
	}

	// A turn in another runtime can update this same session ID on disk.
	txt3, _, title3, _ := runTurn(pool, "third", nil, "pool-sess-1", "mock-generation-2")
	if title3 != "Resumed task" {
		t.Fatalf("title on resume = %q", title3)
	}
	if txt3 != "inits=1 prompts=1 res=false" {
		t.Fatalf("turn 3 text = %q, want a fresh worker for the reloaded session", txt3)
	}
	if _, _, title, _ := runTurn(nil, "cold resume", nil, "pool-sess-1", ""); title != "Resumed task" {
		t.Fatalf("unpooled resume title = %q", title)
	}
}

func TestModelsEffortsAndAuthProbe(t *testing.T) {
	// Claude models include max effort and custom settings parsing.
	claudeDefaults := DefaultModels(ProviderClaude)
	foundMax := false
	for _, m := range claudeDefaults {
		for _, e := range m.Efforts {
			if e.Level == "max" {
				foundMax = true
			}
		}
	}
	if !foundMax {
		t.Fatal("expected Claude default models to include max effort tier")
	}

	parsedClaude := ParseClaudeSettingsModels([]byte(`{"model":"claude-custom-4.9","availableModels":["claude-sonnet-4-6"],"env":{"ANTHROPIC_MODEL":"opus"}}`))
	if len(parsedClaude) != 2 || parsedClaude[0].ID != "claude-custom-4.9" {
		t.Fatalf("unexpected ParseClaudeSettingsModels: %+v", parsedClaude)
	}

	// OpenCode #variant parsing and Hermes efforts.
	ocModels := ParseOpenCodeModels("anthropic/claude-opus-5\nanthropic/claude-opus-5#high\nanthropic/claude-opus-5#low\n")
	if len(ocModels) != 1 || len(ocModels[0].Efforts) < 2 {
		t.Fatalf("unexpected OpenCode variant grouping: %+v", ocModels)
	}
	hermesModels := ParseHermesConfigModels([]byte("model:\n  default: anthropic/claude-sonnet-4-6\n"))
	if len(hermesModels) != 1 || len(hermesModels[0].Efforts) == 0 {
		t.Fatalf("expected Hermes models to expose reasoning efforts, got %+v", hermesModels)
	}

	// Hermes ACP passes --accept-hooks.
	if got := strings.Join(buildHermesACPArgs(RunRequest{}), " "); !strings.Contains(got, "--accept-hooks") {
		t.Fatalf("expected --accept-hooks in buildHermesACPArgs, got %q", got)
	}

	// Codex args include danger-full-access, web_search, fork, and resume approval_policy.
	forkArgs := buildCodexArgs(RunRequest{
		Provider:    ProviderCodex,
		SessionID:   "sess-9",
		ForkSession: true,
		Mode:        ModeCodexApproveForMe,
		WebSearch:   true,
		Prompt:      "branch out",
	})
	joined := strings.Join(forkArgs, " ")
	if !strings.Contains(joined, "exec fork") || !strings.Contains(joined, `web_search="live"`) || !strings.Contains(joined, `approval_policy="on-request"`) {
		t.Fatalf("unexpected Codex fork args: %q", joined)
	}

	// Auth probe uses synthetic temp dirs and env without touching host credentials.
	home := t.TempDir()
	_ = os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".codex", "auth.json"), []byte(`{"token":"synthetic"}`), 0o600)
	st := probeAuthStatusWithEnv(ProviderCodex, home, func(string) string { return "" })
	if st.State != AuthStateAuthenticated {
		t.Fatalf("expected Codex authenticated from synthetic auth.json, got %+v", st)
	}
	stEmpty := probeAuthStatusWithEnv(ProviderClaude, home, func(string) string { return "" })
	if stEmpty.State != AuthStateUnauthenticated {
		t.Fatalf("expected Claude unauthenticated in clean temp home, got %+v", stEmpty)
	}
	stEnv := probeAuthStatusWithEnv(ProviderClaude, home, func(k string) string {
		if k == "ANTHROPIC_API_KEY" {
			return "sk-synthetic"
		}
		return ""
	})
	if stEnv.State != AuthStateAuthenticated || stEnv.Source != "ANTHROPIC_API_KEY" {
		t.Fatalf("expected Claude authenticated via env, got %+v", stEnv)
	}
}

package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestHelperACPServer acts as a hermetic in-process fake `agy acp` stdio
// JSON-RPC 2.0 server when re-executed by ACP unit tests with
// MYCODE_TEST_ACP_HELPER=1. It never runs during normal `go test` execution.
func TestHelperACPServer(t *testing.T) {
	if os.Getenv("MYCODE_TEST_ACP_HELPER") != "1" {
		return
	}
	runFixtureACPServer()
}

func runFixtureACPServer() {
	scenario := os.Getenv("MYCODE_TEST_ACP_SCENARIO")
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)

	write := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintln(os.Stdout, string(b))
	}

	var sid string
	var authMethod string
	var sawMode, sawModel, sawImage, exitedPlan bool
	var lastModeID, lastModelID, lastEffort string
	if scenario == "fixture_cli_modes" {
		lastModeID = "configured"
	}
	mimoOptions := []map[string]any{{"id": "mode", "category": "mode"}, {"id": "model", "category": "model"}}
	var lastAddDirs []string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var msg acpMessage
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		if (scenario == "resume_rejected" && (msg.Method == "session/resume" || msg.Method == "session/load")) ||
			((scenario == "resume_via_load" || scenario == "fixture_cli") && msg.Method == "session/resume") ||
			scenario == "reject_"+msg.Method ||
			(scenario == "reject_model" && (msg.Method == "session/set_model" || msg.Method == "session/set_config_option")) {
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32602, "message": "Synthetic rejection"}})
			continue
		}

		switch msg.Method {
		case "initialize":
			if scenario == "grok" {
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{
					"protocolVersion": 1,
					"authMethods":     []map[string]string{{"id": "cached_token"}, {"id": "xai.api_key"}},
				}})
				continue
			}
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"protocolVersion": 1,
					"agentCapabilities": map[string]any{
						"loadSession":        true,
						"promptCapabilities": map[string]any{"image": true},
					},
				},
			})

		case "authenticate":
			var p struct {
				MethodID string                  `json:"methodId"`
				Meta     struct{ Headless bool } `json:"_meta"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if p.Meta.Headless {
				authMethod = p.MethodID
			}
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})

		case "session/new":
			var newP struct {
				AdditionalDirectories []string `json:"additionalDirectories"`
			}
			_ = json.Unmarshal(msg.Params, &newP)
			lastAddDirs = newP.AdditionalDirectories
			sid = "acp-sess-101"
			var configOptions []map[string]any
			if scenario == "advertised_effort" {
				configOptions = []map[string]any{{"id": "synthetic-effort", "category": "thought_level"}}
			} else if scenario == "mimocode" || scenario == "fixture_cli_modes" {
				configOptions = mimoOptions
			}
			if scenario == "acp_models_kimi" {
				configOptions = []map[string]any{
					{
						"id":       "model",
						"category": "model",
						"options": []map[string]any{
							{"value": "kimi-k3-pro", "name": "Kimi K3 Pro"},
							{"value": "kimi-for-coding", "name": "Kimi for Coding"},
						},
					},
					{
						"id":       "thought_level",
						"category": "thought_level",
						"options": []map[string]any{
							{"value": "low", "name": "Low"},
							{"value": "high", "name": "High"},
						},
					},
				}
			}
			if scenario == "acp_models_dsh" {
				configOptions = []map[string]any{
					{
						"id":       "model",
						"category": "model",
						"options": []map[string]any{
							{"value": "deepseek-v4-pro", "name": "DeepSeek V4 Pro"},
							{"value": "deepseek-v4-flash", "name": "DeepSeek V4 Flash"},
						},
					},
					{
						"id":       "reasoning_effort",
						"category": "thought_level",
						"options": []map[string]any{
							{"value": "low", "name": "Low"},
							{"value": "medium", "name": "Medium"},
							{"value": "high", "name": "High"},
							{"value": "max", "name": "Max"},
						},
					},
				}
			}
			var availModels []map[string]any
			if scenario == "acp_models_kimi" {
				availModels = []map[string]any{
					{"modelId": "kimi-k3-pro", "name": "Kimi K3 Pro"},
				}
			} else if scenario != "acp_models_dsh" {
				availModels = []map[string]any{
					{"modelId": "gemini-4-neon-high", "name": "Gemini 4 Neon (High)"},
				}
			}
			res := map[string]any{
				"sessionId":     sid,
				"configOptions": configOptions,
			}
			if len(availModels) > 0 {
				res["models"] = map[string]any{"availableModels": availModels}
			}
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  res,
			})

		case "session/fork", "unstable_session/fork":
			want := "session/fork"
			if os.Getenv("MYCODE_TEST_ACP_BINARY") == "omp" {
				want = "unstable_session/fork"
			}
			if scenario != "fixture_cli" || msg.Method != want {
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "Unknown method"}})
				continue
			}
			sid = "mock-fork"
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]string{"sessionId": sid}})

		case "session/resume", "session/load":
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			sid = p.SessionID
			if scenario == "mimocode" || scenario == "fixture_cli_modes" {
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"configOptions": mimoOptions}})
				continue
			}
			if scenario == "resume_wrong_session" {
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{
					"_meta": map[string]any{"hermes": map[string]any{"sessionProvenance": map[string]any{"acpSessionId": "synthetic-replacement"}}},
				}})
				continue
			}
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result":  map[string]any{"sessionId": sid},
			})

		case "session/set_mode":
			var p struct {
				ModeID string `json:"modeId"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			lastModeID = p.ModeID
			sawMode = true
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})

		case "session/set_model":
			if scenario == "opencode_config_fallback" {
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"error":   map[string]any{"code": -32601, "message": "method not found"},
				})
				continue
			}
			var p struct {
				ModelID string `json:"modelId"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			lastModelID = p.ModelID
			sawModel = true
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})

		case "session/set_config_option":
			var p struct {
				ConfigID string `json:"configId"`
				Value    string `json:"value"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if scenario == "advertised_effort" && p.ConfigID != "synthetic-effort" {
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32602, "message": "Unknown config ID"}})
				continue
			}
			if scenario == "hermes_env" && p.ConfigID == "thought_level" {
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"error":   map[string]any{"code": -32602, "message": "unknown configId thought_level"},
				})
				continue
			}
			switch p.ConfigID {
			case "mode":
				lastModeID = p.Value
				sawMode = true
			case "model":
				lastModelID = p.Value
				sawModel = true
			case "thought_level", "reasoning_effort":
				lastEffort = p.Value
			}
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})

		case "session/prompt":
			if scenario == "fixture_cli_modes" {
				write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"sessionId": sid,
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]string{"type": "text", "text": lastModeID},
					},
				}})
				// Both CLIs can exit plan mode within their own turn.
				if lastModeID == "plan" && !exitedPlan {
					lastModeID = "default"
					exitedPlan = true
				}
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]string{"stopReason": "end_turn"}})
				continue
			}
			if scenario == "grok" {
				update := func(method, session, data string) {
					write(map[string]any{"jsonrpc": "2.0", "method": method, "params": map[string]any{
						"sessionId": session, "update": json.RawMessage(data),
					}})
				}
				update("session/update", sid, `{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"Planning"}}`)
				update("session/update", sid, `{"sessionUpdate":"plan","entries":[{"content":"Check fixture","status":"in_progress"}]}`)
				hookBatch := json.RawMessage(`{"sessionUpdate":"hook_execution","event_name":"pre_tool_use","tool_name":"read_file","runs":[{"name":"global/check","status":{"status":"success","elapsed_ms":12}},{"name":"global/skip","status":{"status":"skipped"}},{"name":"project/check","status":{"status":"failed","error":"Synthetic failure","elapsed_ms":24},"output":"Synthetic output"},{"name":"project/gate","status":{"status":"failed","error":"Synthetic denial","elapsed_ms":20,"blocked":true}}]}`)
				hookParams := map[string]any{"sessionId": sid, "update": hookBatch, "_meta": map[string]string{"eventId": "fixture-hook-batch"}}
				write(map[string]any{"jsonrpc": "2.0", "method": "_x.ai/session_notification", "params": map[string]any{
					"method": "x.ai/session_notification", "params": hookParams,
				}})
				write(map[string]any{"jsonrpc": "2.0", "method": "_x.ai/session/update", "params": hookParams})
				update("session/update", sid, `{"sessionUpdate":"tool_call","toolCallId":"tool-1","title":"Build","kind":"execute","status":"in_progress"}`)
				update("session/update", sid, `{"sessionUpdate":"tool_call_update","toolCallId":"tool-1","status":"failed","rawOutput":{"type":"Bash","exit_code":2,"output_for_prompt":"mock shell output"}}`)
				update("session/update", sid, `{"sessionUpdate":"usage_update","inputTokens":12,"outputTokens":3}`)
				update("_x.ai/session/update", sid, `{"sessionUpdate":"subagent_spawned","subagent_type":"explore"}`)
				update("x.ai/session/update", sid, `{"sessionUpdate":"subagent_finished","subagent_type":"explore","output":"Checked fixture"}`)
				update("session/update", sid, `{"sessionUpdate":"agent_message_chunk","content":{"type":"image","mimeType":"image/png","data":"`+synthetic1x1PNGBase64+`"}}`)
				update("x.ai/session_notification", sid, `{"sessionUpdate":"task_backgrounded","monitor_description":"mock monitor"}`)
				update("x.ai/session_notification", sid, `{"sessionUpdate":"task_completed"}`)
				update("_x.ai/session/update", sid, `{"sessionUpdate":"workflow_updated","run_id":"workflow-1","objective":"Check fixture","last_event":"started"}`)
				update("x.ai/session/update", sid, `{"sessionUpdate":"workflow_updated","run_id":"workflow-1","objective":"Check fixture","last_event":"started"}`)
				update("x.ai/session_notification", sid, `{"sessionUpdate":"auto_compact_completed"}`)
				update("x.ai/session_notification", "unrelated-session", `{"sessionUpdate":"task_completed"}`)
				write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"sessionId": sid,
					"update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{
						"type": "text", "text": "Hello via " + authMethod,
					}},
				}})
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				continue
			}
			if scenario == "kimi_add_dirs" {
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "addDirs=" + strings.Join(lastAddDirs, ",")},
						},
					},
				})
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				continue
			}
			if strings.HasPrefix(scenario, "resume_") || strings.HasPrefix(scenario, "reject_") || scenario == "advertised_effort" {
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				continue
			}
			if scenario == "hermes_rich_output" {
				// 1. Streaming thinking chunk.
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "agent_thought_chunk",
							"content":       map[string]any{"type": "text", "text": "Planning subagent delegation"},
						},
					},
				})
				// 2. Title-only Hermes delegate_task subagent call (ACP SDK omits `name`).
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call",
							"toolCallId":    "call_delegate_1",
							"title":         "delegate_task",
							"kind":          "other",
							"status":        "in_progress",
							"rawInput":      map[string]any{"goal": "Audit auth flow"},
						},
					},
				})
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "call_delegate_1",
							"status":        "completed",
							"rawOutput":     map[string]any{"summary": "No auth issues found"},
						},
					},
				})
				// 3. Single-shot completed tool_call (memory).
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call",
							"toolCallId":    "call_memory_1",
							"title":         "memory",
							"kind":          "other",
							"status":        "completed",
							"rawInput":      map[string]any{"action": "add", "target": "memory"},
							"rawOutput":     map[string]any{"output": "Saved memory entry"},
						},
					},
				})
				// 4. Hermes todo tool call (populates EventPlan even without a separate plan frame).
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call",
							"toolCallId":    "call_todo_1",
							"title":         "todo",
							"kind":          "other",
							"status":        "completed",
							"rawInput": map[string]any{
								"todos": []map[string]any{
									{"id": "1", "content": "Audit auth", "status": "completed"},
									{"id": "2", "content": "Patch handler", "status": "in_progress"},
								},
							},
						},
					},
				})
				// 5. Hermes patch tool with ACP diff content block.
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call",
							"toolCallId":    "call_patch_1",
							"title":         "patch internal/auth.go",
							"kind":          "edit",
							"status":        "in_progress",
							"rawInput":      map[string]any{"path": "internal/auth.go"},
						},
					},
				})
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "call_patch_1",
							"status":        "completed",
							"content": []map[string]any{
								{"type": "diff", "path": "internal/auth.go", "oldText": "return nil", "newText": "return err"},
							},
						},
					},
				})
				// 6. ACP usage_update notification with context utilization + cost.
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "usage_update",
							"used":          1540,
							"size":          200000,
							"cost":          map[string]any{"amount": 0.015, "currency": "USD"},
						},
					},
				})
				// 7. Assistant message chunk with array content blocks.
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content": []map[string]any{
								{"type": "text", "text": "All checks finished."},
							},
						},
					},
				})
				// 8. Final PromptResponse with input/output breakdown (omitting totalTokens).
				write(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": map[string]any{
						"stopReason": "end_turn",
						"usage": map[string]any{
							"inputTokens":  1200,
							"outputTokens": 340,
						},
					},
				})
				continue
			}
			if scenario == "hermes_terminal" {
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call",
							"toolCallId":    "call_term_1",
							"name":          "terminal",
							"title":         "terminal",
							"status":        "in_progress",
							"rawInput":      map[string]any{"command": "go test ./pkg/sample"},
						},
					},
				})
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "call_term_1",
							"status":        "completed",
							"rawOutput":     map[string]any{"output": "PASS\nok pkg/sample 0.1s", "exit_code": 0},
						},
					},
				})
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				continue
			}
			if scenario == "opencode_tool_lifecycle" {
				// 1. Shell tool starts pending with bare title "shell" and empty rawInput.
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call",
							"toolCallId":    "call_sh_1",
							"title":         "shell",
							"kind":          "execute",
							"status":        "pending",
							"rawInput":      map[string]any{},
						},
					},
				})
				// 2. Shell tool enters in_progress with populated rawInput (no output yet).
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "call_sh_1",
							"title":         "shell",
							"kind":          "execute",
							"status":        "in_progress",
							"rawInput": map[string]any{
								"command":     "go test ./...",
								"description": "Run synthetic test suite",
							},
						},
					},
				})
				// 3. Shell tool completes with structured rawOutput + metadata.exit (omitting rawInput/title).
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "call_sh_1",
							"status":        "completed",
							"rawOutput": map[string]any{
								"output":   "ok\tpkg/demo\t0.1s",
								"metadata": map[string]any{"exit": 0},
							},
						},
					},
				})
				// 4. Grep tool starts pending with bare title "grep" and empty rawInput.
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call",
							"toolCallId":    "call_grep_1",
							"title":         "grep",
							"kind":          "search",
							"status":        "pending",
							"rawInput":      map[string]any{},
						},
					},
				})
				// 5. Grep tool updates in_progress with pattern/path/include (bare title stays "grep").
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "call_grep_1",
							"title":         "grep",
							"kind":          "search",
							"status":        "in_progress",
							"rawInput": map[string]any{
								"pattern": "TODO|FIXME",
								"path":    "internal/ui",
								"include": "*.go",
							},
						},
					},
				})
				// 6. Grep tool completes with content text and bare title (no rawInput repeated).
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "call_grep_1",
							"title":         "grep",
							"status":        "completed",
							"content": []map[string]any{
								{
									"type": "content",
									"content": map[string]any{
										"type": "text",
										"text": "internal/ui/sample.go:12: // TODO: synthetic match",
									},
								},
							},
						},
					},
				})
				// 7. Failing shell command with stdout + stderr + structured non-zero exit code.
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call",
							"toolCallId":    "call_sh_fail",
							"title":         "shell",
							"kind":          "execute",
							"status":        "in_progress",
							"rawInput":      map[string]any{"command": "go vet ./..."},
						},
					},
				})
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "call_sh_fail",
							"status":        "completed",
							"rawOutput": map[string]any{
								"stdout":   "checking packages...",
								"stderr":   "vet diagnostic: synthetic issue",
								"metadata": map[string]any{"exit": 2},
							},
						},
					},
				})
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				continue
			}
			if scenario == "opencode_config_fallback" {
				// Emit a standard ACP title-only tool_call + diff content block (no Name field).
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call",
							"toolCallId":    "call_edit_1",
							"title":         "Edit main.go",
							"kind":          "edit",
							"status":        "in_progress",
							"rawInput":      map[string]any{"filePath": "/repo/main.go"},
						},
					},
				})
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "call_edit_1",
							"title":         "Edit main.go",
							"kind":          "edit",
							"status":        "completed",
							"content": []map[string]any{
								{"type": "diff", "path": "main.go", "oldText": "package old", "newText": "package main"},
							},
						},
					},
				})
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "model=" + lastModelID},
						},
					},
				})
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				continue
			}
			if scenario == "max-tokens" {
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "max_tokens"}})
				continue
			}

			var p struct {
				Prompt []struct {
					Type string `json:"type"`
				} `json:"prompt"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			for _, blk := range p.Prompt {
				if blk.Type == "image" {
					sawImage = true
				}
			}

			// 1. Stream live reasoning chunk.
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": sid,
					"update": map[string]any{
						"sessionUpdate": "agent_thought_chunk",
						"content":       map[string]any{"type": "text", "text": "Checking branch and opening PR."},
					},
				},
			})

			// 2. Emit tool_call start.
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": sid,
					"update": map[string]any{
						"sessionUpdate": "tool_call",
						"toolCallId":    "call_pr_1",
						"name":          "run_command",
						"status":        "in_progress",
						"kind":          "execute",
						"title":         "gh pr create --repo demo/repo",
						"rawInput": map[string]any{
							"CommandLine": "gh pr create --repo demo/repo",
							"toolSummary": "Create pull request",
						},
					},
				},
			})

			// 3. Request interactive permission from client (string JSON-RPC id "1").
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      "1",
				"method":  "session/request_permission",
				"params": map[string]any{
					"sessionId": sid,
					"toolCall": map[string]any{
						"toolCallId": "call_pr_1",
						"name":       "run_command",
						"status":     "pending",
						"kind":       "execute",
						"title":      "gh pr create --repo demo/repo",
						"rawInput": map[string]any{
							"CommandLine": "gh pr create --repo demo/repo",
							"toolSummary": "Create pull request",
						},
					},
					"options": []map[string]any{
						{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
						{"optionId": "allow_always", "name": "Always Allow", "kind": "allow_always"},
						{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
					},
				},
			})

			// Wait for client's permission response (or cancel).
			if scenario == "hang_cancel" {
				for sc.Scan() {
					// Stay blocked until client cancels / closes stdin.
				}
				os.Exit(0)
			}

			var chosenOption string
			for sc.Scan() {
				var resp acpMessage
				if json.Unmarshal([]byte(sc.Text()), &resp) != nil {
					continue
				}
				if string(resp.ID) == `"1"` {
					var res struct {
						Outcome struct {
							Outcome  string `json:"outcome"`
							OptionID string `json:"optionId"`
						} `json:"outcome"`
					}
					_ = json.Unmarshal(resp.Result, &res)
					chosenOption = res.Outcome.OptionID
					break
				}
			}

			if chosenOption == "allow" || chosenOption == "allow_always" {
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "call_pr_1",
							"name":          "run_command",
							"status":        "completed",
							"rawOutput":     "Command exited with code 0.\nhttps://github.com/demo/repo/pull/42",
						},
					},
				})
				reply := fmt.Sprintf("PR created (mode=%v model=%v img=%v opt=%s)", sawMode, sawModel, sawImage, chosenOption)
				if scenario == "opencode_env" {
					reply = fmt.Sprintf("OpenCode ok (mode=%s model=%s perm=%s opt=%s)", lastModeID, lastModelID, os.Getenv("OPENCODE_PERMISSION"), chosenOption)
				} else if scenario == "mimocode" {
					reply = fmt.Sprintf("mode=%s model=%s opt=%s", lastModeID, lastModelID, chosenOption)
				} else if scenario == "hermes_env" {
					reply = fmt.Sprintf("Hermes ok (mode=%s model=%s effort=%s yolo=%s opt=%s)", lastModeID, lastModelID, lastEffort, os.Getenv("HERMES_YOLO_MODE"), chosenOption)
				}
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": reply},
						},
					},
				})
			} else {
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "call_pr_1",
							"name":          "run_command",
							"status":        "failed",
							"rawOutput":     "Command exited with code 1.\nUser denied permission",
						},
					},
				})
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "Permission denied: " + chosenOption},
						},
					},
				})
			}

			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"stopReason": "end_turn",
					"usage": map[string]any{
						"thoughtTokens": 90,
						"totalTokens":   1200,
					},
				},
			})
		}
	}
	os.Exit(0)
}

func startMockACP(t *testing.T, scenario string, req RunRequest, onEvent func(Event)) *RunHandle {
	t.Helper()
	t.Setenv("MYCODE_TEST_ACP_HELPER", "1")
	t.Setenv("MYCODE_TEST_ACP_SCENARIO", scenario)
	h, err := startAntigravityACPWithArgs(
		context.Background(),
		os.Args[0],
		[]string{"-test.run=^TestHelperACPServer$"},
		req,
		onEvent,
	)
	if err != nil {
		t.Fatalf("startAntigravityACPWithArgs failed: %v", err)
	}
	return h
}

func startPooledMockACP(t *testing.T, scenario string, req RunRequest, onEvent func(Event)) *RunHandle {
	t.Helper()
	t.Setenv("MYCODE_TEST_ACP_HELPER", "1")
	t.Setenv("MYCODE_TEST_ACP_SCENARIO", scenario)
	pool := newACPSessionPool()
	t.Cleanup(pool.CloseAll)
	req.ThreadID = "mock-thread"
	h, err := startAntigravityACPWithArgsAndPool(t.Context(), pool, os.Args[0], []string{"-test.run=^TestHelperACPServer$"}, req, onEvent)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestACPDoesNotPromptWhenSessionSetupFails(t *testing.T) {
	for _, tc := range []struct {
		scenario  string
		sessionID string
		model     string
		effort    string
		wantError string
	}{
		{scenario: "resume_rejected", sessionID: "synthetic-session", wantError: "resume"},
		{scenario: "resume_wrong_session", sessionID: "synthetic-session", wantError: "different session ID"},
		{scenario: "reject_session/set_mode", wantError: "set_mode"},
		{scenario: "reject_model", model: "synthetic-model", wantError: "model"},
		{scenario: "reject_session/set_config_option", model: "synthetic-model", effort: "high", wantError: "reasoning_effort"},
		{scenario: "reject_session/set_config_option", effort: "high", wantError: "reasoning_effort"},
	} {
		t.Run(tc.scenario+"/"+tc.model, func(t *testing.T) {
			var mu sync.Mutex
			var events []Event
			h := startPooledMockACP(t, tc.scenario, RunRequest{
				WorktreePath: t.TempDir(), SessionID: tc.sessionID, Prompt: "Synthetic prompt",
				Mode: ModeAgyPlan, Model: tc.model, Effort: tc.effort,
			}, func(ev Event) {
				mu.Lock()
				events = append(events, ev)
				mu.Unlock()
			})
			defer h.Cancel()
			select {
			case <-h.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for setup failure")
			}
			mu.Lock()
			defer mu.Unlock()
			var reported bool
			for _, ev := range events {
				if ev.Kind == EventTurnCompleted || (tc.sessionID != "" && ev.Kind == EventSession && ev.SessionID != tc.sessionID) {
					t.Errorf("unexpected event after rejected setup: %+v", ev)
				}
				if ev.Kind == EventError && strings.Contains(ev.Err, tc.wantError) {
					reported = true
				}
			}
			if !reported {
				t.Fatalf("missing setup error containing %q: %+v", tc.wantError, events)
			}
		})
	}
}

func TestACPUsesAdvertisedReasoningOption(t *testing.T) {
	var errorText string
	var completed bool
	h := startPooledMockACP(t, "advertised_effort", RunRequest{
		WorktreePath: t.TempDir(), Prompt: "Synthetic prompt", Model: "synthetic-model", Effort: "high",
	}, func(ev Event) {
		switch ev.Kind {
		case EventError:
			errorText = ev.Err
		case EventTurnCompleted:
			completed = true
		}
	})
	defer h.Cancel()
	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ACP turn")
	}
	if !completed || errorText != "" {
		t.Fatalf("completed=%v, error=%q", completed, errorText)
	}
}

func TestBuildAntigravityACPArgs(t *testing.T) {
	if got := buildAntigravityACPArgs(RunRequest{Mode: ModeAgyAuto}); len(got) != 1 || got[0] != "acp" {
		t.Fatalf("expected [acp], got %v", got)
	}
	got := buildAntigravityACPArgs(RunRequest{Mode: ModeAgyBypass})
	if len(got) != 2 || got[0] != "acp" || got[1] != "--dangerously-skip-permissions" {
		t.Fatalf("expected [acp --dangerously-skip-permissions], got %v", got)
	}
}

func TestAntigravityACPInteractiveApproval(t *testing.T) {
	wt := t.TempDir()
	imgPath := filepath.Join(wt, "shot.png")
	// Minimal synthetic PNG header bytes for attachment block verification.
	if err := os.WriteFile(imgPath, []byte("\x89PNG\r\n\x1a\nfake"), 0o644); err != nil {
		t.Fatal(err)
	}

	var (
		mu         sync.Mutex
		events     []Event
		approvalCh = make(chan Event, 1)
	)
	h := startMockACP(t, "normal", RunRequest{
		Provider:     ProviderAntigravity,
		WorktreePath: wt,
		Prompt:       "open a PR",
		Images:       []string{imgPath},
		Model:        "gemini-4-neon-high",
		Mode:         ModeAgyAuto,
	}, func(ev Event) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
		if ev.Kind == EventApproval {
			approvalCh <- ev
		}
	})

	select {
	case ap := <-approvalCh:
		if ap.ApprovalRisk != "high" {
			t.Fatalf("expected high risk for gh pr create, got %q", ap.ApprovalRisk)
		}
		if !strings.Contains(ap.ApprovalHeadline, "gh pr create") {
			t.Fatalf("expected headline to contain command, got %q", ap.ApprovalHeadline)
		}
		if !h.ResolveApproval(ap.ApprovalID, ApprovalAllowOnce) {
			t.Fatalf("expected ResolveApproval(%q) to return true", ap.ApprovalID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for EventApproval from ACP server")
	}

	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ACP turn completion")
	}

	mu.Lock()
	defer mu.Unlock()
	var gotSession, gotThinking, gotToolStart, gotToolEnd, gotCompleted, gotDone bool
	var fullText string
	for _, ev := range events {
		switch ev.Kind {
		case EventSession:
			gotSession = ev.SessionID == "acp-sess-101"
		case EventThinking:
			if strings.Contains(ev.Text, "Checking branch") {
				gotThinking = true
			}
		case EventToolStart:
			gotToolStart = ev.ToolID == "call_pr_1" && ev.ToolKind == "command" &&
				ev.ToolCommand == "gh pr create --repo demo/repo"
		case EventToolEnd:
			gotToolEnd = ev.ToolID == "call_pr_1" && ev.ToolExitCode != nil && *ev.ToolExitCode == 0
		case EventText:
			fullText += ev.Text
		case EventTurnCompleted:
			gotCompleted = true
		case EventDone:
			if !gotCompleted {
				t.Fatal("expected successful ACP turn completion before process completion")
			}
			gotDone = true
		case EventError:
			t.Fatalf("unexpected EventError: %s", ev.Err)
		}
	}
	if !gotSession || !gotThinking || !gotToolStart || !gotToolEnd || !gotDone {
		t.Fatalf("missing expected ACP events: session=%v thinking=%v toolStart=%v toolEnd=%v done=%v",
			gotSession, gotThinking, gotToolStart, gotToolEnd, gotDone)
	}
	if fullText != "PR created (mode=true model=true img=true opt=allow)" {
		t.Fatalf("unexpected reply text: %q", fullText)
	}
}

func TestAntigravityACPDenyPermission(t *testing.T) {
	wt := t.TempDir()
	approvalCh := make(chan Event, 1)
	var (
		mu       sync.Mutex
		fullText string
		exitCode *int
	)
	h := startMockACP(t, "normal", RunRequest{
		Provider:     ProviderAntigravity,
		WorktreePath: wt,
		Prompt:       "open a PR",
		Mode:         ModeAgyAuto,
	}, func(ev Event) {
		mu.Lock()
		if ev.Kind == EventText {
			fullText += ev.Text
		}
		if ev.Kind == EventToolEnd && ev.ToolExitCode != nil {
			c := *ev.ToolExitCode
			exitCode = &c
		}
		mu.Unlock()
		if ev.Kind == EventApproval {
			approvalCh <- ev
		}
	})

	select {
	case ap := <-approvalCh:
		if !h.ResolveApproval(ap.ApprovalID, ApprovalDeny) {
			t.Fatalf("expected ResolveApproval deny to return true")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for EventApproval")
	}

	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ACP turn completion after deny")
	}

	mu.Lock()
	defer mu.Unlock()
	if fullText != "Permission denied: deny" {
		t.Fatalf("expected deny acknowledgement from server, got %q", fullText)
	}
	if exitCode == nil || *exitCode != 1 {
		t.Fatalf("expected failed tool exit code 1, got %v", exitCode)
	}
}

func TestAntigravityACPResumeAndCancel(t *testing.T) {
	wt := t.TempDir()
	approvalCh := make(chan Event, 1)
	var (
		mu        sync.Mutex
		resumedID string
	)
	h := startMockACP(t, "hang_cancel", RunRequest{
		Provider:     ProviderAntigravity,
		WorktreePath: wt,
		SessionID:    "existing-sess-9",
		Prompt:       "continue",
		Mode:         ModeAgyAuto,
	}, func(ev Event) {
		if ev.Kind == EventSession {
			mu.Lock()
			resumedID = ev.SessionID
			mu.Unlock()
		}
		if ev.Kind == EventApproval {
			approvalCh <- ev
		}
	})

	select {
	case <-approvalCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for EventApproval before cancel")
	}

	h.Cancel()
	select {
	case <-h.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("ACP run did not terminate promptly after Cancel")
	}

	mu.Lock()
	defer mu.Unlock()
	if resumedID != "existing-sess-9" {
		t.Fatalf("expected resumed session id existing-sess-9, got %q", resumedID)
	}
}

func TestAntigravityStopsAtTokenLimit(t *testing.T) {
	var last Event
	h := startMockACP(t, "max-tokens", RunRequest{WorktreePath: t.TempDir()}, func(ev Event) {
		last = ev
	})
	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		h.Cancel()
		t.Fatal("ACP turn did not finish")
	}
	if last.Kind != EventDone || last.Outcome != TurnInterrupted || last.Text != "max_tokens" {
		t.Fatalf("expected token limit to interrupt the turn, got %+v", last)
	}
}

func TestACPPermissionDecisionDoesNotBroadenConsent(t *testing.T) {
	always := acpPermissionOption{OptionID: "permanent", Kind: "allow_always"}
	once := acpPermissionOption{OptionID: "single", Kind: "allow_once"}
	if got := selectACPOptionID([]acpPermissionOption{always}, ApprovalAllowOnce); got != "" {
		t.Errorf("allow once must not pick permanent permission, got %q", got)
	}
	if got := selectACPOptionID([]acpPermissionOption{once}, ApprovalDeny); got != "" {
		t.Errorf("deny must not pick an allow option, got %q", got)
	}
	if got := selectACPOptionID([]acpPermissionOption{always, once}, ApprovalAllowOnce); got != "single" {
		t.Errorf("expected explicit allow once, got %q", got)
	}
}

func TestAntigravityOrchestratorVariantNotSentAsEffort(t *testing.T) {
	// ParseTabModels groups `gemini-pro-orchestrator` ("Orchestrator (Carbon)")
	// with EffortOption.Level="carbon" while ModelID has no "-carbon" suffix.
	req := RunRequest{
		Provider:     ProviderAntigravity,
		WorktreePath: t.TempDir(),
		Prompt:       "Inspect workspace",
		Model:        "gemini-pro-orchestrator",
		Effort:       "carbon",
		Mode:         ModeAgyAuto,
	}

	cliArgs := buildAntigravityArgs(req)
	for _, a := range cliArgs {
		if a == "--effort" || a == "carbon" {
			t.Fatalf("buildAntigravityArgs leaked Orchestrator variant as --effort: %v", cliArgs)
		}
	}

	spec, err := BuildInteractiveCommand(req, false)
	if err != nil {
		t.Fatalf("BuildInteractiveCommand: %v", err)
	}
	for _, a := range spec.Command {
		if a == "--effort" || a == "carbon" {
			t.Fatalf("BuildInteractiveCommand leaked Orchestrator variant as --effort: %v", spec.Command)
		}
	}

	// Valid reasoning effort on a non-suffixed model is still forwarded.
	validReq := req
	validReq.Model = "gemini-4-neon"
	validReq.Effort = "high"
	if !strings.Contains(strings.Join(buildAntigravityArgs(validReq), " "), "--effort high") {
		t.Fatalf("expected valid --effort high to be preserved: %v", buildAntigravityArgs(validReq))
	}

	// ACP setup must not send "carbon" to session/set_config_option("thought_level"/"reasoning_effort").
	t.Setenv("MYCODE_TEST_AGY_ORCH_HELPER", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	var gotText strings.Builder
	h, err := startAntigravityACPWithArgs(
		context.Background(),
		exe,
		[]string{"-test.run=^TestHelperAgyOrchestratorACPServer$"},
		req,
		func(ev Event) {
			if ev.Kind == EventError {
				t.Errorf("unexpected ACP error: %s", ev.Err)
			}
			if ev.Kind == EventText {
				gotText.WriteString(ev.Text)
			}
		},
	)
	if err != nil {
		t.Fatalf("startAntigravityACPWithArgs: %v", err)
	}
	select {
	case <-h.Done():
	case <-time.After(10 * time.Second):
		h.Cancel()
		t.Fatal("timed out waiting for Antigravity Orchestrator ACP turn")
	}
	if !strings.Contains(gotText.String(), "model=gemini-pro-orchestrator") {
		t.Fatalf("expected model=gemini-pro-orchestrator, got %q", gotText.String())
	}
}

func TestHelperAgyOrchestratorACPServer(t *testing.T) {
	if os.Getenv("MYCODE_TEST_AGY_ORCH_HELPER") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	writeLine := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintln(os.Stdout, string(b))
	}
	var appliedModel string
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
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"protocolVersion": 1}})
		case "session/new":
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"sessionId": "agy-orch-1",
					"models": map[string]any{
						"availableModels": []map[string]any{
							{"modelId": "gemini-pro-orchestrator", "name": "Orchestrator (Carbon)"},
							{"modelId": "gemini-pro-orchestrator-neon", "name": "Orchestrator (Neon)"},
						},
					},
				},
			})
		case "session/set_mode":
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		case "session/set_model":
			var p struct {
				ModelID string `json:"modelId"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			appliedModel = p.ModelID
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		case "session/set_config_option":
			var p struct {
				ConfigID string `json:"configId"`
				Value    string `json:"value"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if p.ConfigID == "thought_level" || p.ConfigID == "reasoning_effort" {
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"error":   map[string]any{"code": -32602, "message": "invalid reasoning effort: " + p.Value},
				})
				continue
			}
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		case "session/prompt":
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "agy-orch-1",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "model=" + appliedModel},
					},
				},
			})
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
		}
	}
	os.Exit(0)
}

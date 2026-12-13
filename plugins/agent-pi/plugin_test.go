package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/agentkit"
	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

// TestFakePiRPC acts as a hermetic synthetic `pi --mode rpc` NDJSON subprocess.
func TestFakePiRPC(t *testing.T) {
	if os.Getenv("MYCODE_FAKE_PI_RPC") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for sc.Scan() {
		var cmd struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(sc.Bytes(), &cmd) != nil {
			continue
		}
		switch cmd.Type {
		case "get_commands":
			_ = enc.Encode(map[string]any{
				"type":    "response",
				"command": "get_commands",
				"success": true,
				"data": map[string]any{
					"sessionId": "pi-sess-99",
					"commands": []map[string]any{
						{"name": "compact", "description": "Compact context window"},
					},
				},
			})
		case "prompt":
			_ = enc.Encode(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "thinking_delta", "delta": "checking files"}})
			_ = enc.Encode(map[string]any{"type": "tool_execution_start", "toolCallId": "pt-1", "toolName": "read_file"})
			_ = enc.Encode(map[string]any{"type": "tool_execution_end", "toolCallId": "pt-1", "toolName": "read_file", "isError": false})
			_ = enc.Encode(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "Done via Pi sidecar!"}})
			_ = enc.Encode(map[string]any{"type": "agent_end", "usage": map[string]any{"input": 120, "output": 45, "totalTokens": 165}})
		}
	}
	os.Exit(0)
}

func TestPiPluginManifestComplianceAndStreaming(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	p := newPiAgent()
	p.cmdOverride = func(_ agentkit.RunRequest) (string, []string) {
		return os.Args[0], []string{"-test.run=^TestFakePiRPC$"}
	}
	t.Setenv("MYCODE_FAKE_PI_RPC", "1")

	h := plugintest.StartPipeHarness(t, "mycode-agent-pi", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, p)
	})

	desc := plugintest.RunAgentCompliance(t, h)
	if desc.ProviderID != "pi" {
		t.Fatalf("unexpected provider: %+v", desc)
	}

	frames, err := h.CallStream("agent.run_start", map[string]any{
		"run_id":        "run-pi-1",
		"provider":      "pi",
		"prompt":        "Inspect repo",
		"worktree_path": t.TempDir(),
	})
	if err != nil {
		t.Fatalf("agent.run_start failed: %v", err)
	}

	var gotSession, gotText string
	var sawCmd, sawUsage, sawDone bool
	for _, raw := range frames {
		var ev agentkit.Event
		if json.Unmarshal(raw, &ev) != nil {
			continue
		}
		switch ev.Kind {
		case "session":
			gotSession = ev.SessionID
		case "commands":
			if len(ev.Commands) > 0 && ev.Commands[0].Name == "compact" {
				sawCmd = true
			}
		case "text":
			gotText += ev.Text
		case "usage":
			if ev.Usage != nil && ev.Usage.TotalTokens == 165 {
				sawUsage = true
			}
		case "done":
			sawDone = true
		}
	}
	if gotSession != "pi-sess-99" || !sawCmd || !strings.Contains(gotText, "Done via Pi sidecar!") || !sawUsage || !sawDone {
		t.Fatalf("unexpected pi stream sequence: session=%q cmd=%v text=%q usage=%v done=%v", gotSession, sawCmd, gotText, sawUsage, sawDone)
	}
}

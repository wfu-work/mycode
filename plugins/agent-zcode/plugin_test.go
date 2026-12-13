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

// TestFakeZCodeAppServer acts as a hermetic synthetic `zcode app-server --stdio` subprocess.
func TestFakeZCodeAppServer(t *testing.T) {
	if os.Getenv("MYCODE_FAKE_ZCODE_SERVER") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for sc.Scan() {
		var msg zcodeRPCMsg
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			_ = enc.Encode(zcodeRPCMsg{JSONRPC: "2.0", ID: msg.ID, Result: mustJSON(map[string]any{"ok": true})})
		case "thread/start", "thread/resume":
			_ = enc.Encode(zcodeRPCMsg{JSONRPC: "2.0", ID: msg.ID, Result: mustJSON(map[string]any{"threadId": "zc-thread-42"})})
		case "turn/start":
			_ = enc.Encode(zcodeRPCMsg{JSONRPC: "2.0", ID: msg.ID, Result: mustJSON(map[string]any{"turnId": "t-1"})})
			_ = enc.Encode(zcodeRPCMsg{JSONRPC: "2.0", Method: "item/reasoning/delta", Params: mustJSON(map[string]any{"delta": "planning"})})
			_ = enc.Encode(zcodeRPCMsg{JSONRPC: "2.0", Method: "item/toolCall/started", Params: mustJSON(map[string]any{"id": "tc-1", "name": "bash", "command": "go test"})})
			_ = enc.Encode(zcodeRPCMsg{JSONRPC: "2.0", Method: "item/toolCall/completed", Params: mustJSON(map[string]any{"id": "tc-1", "output": "PASS"})})
			_ = enc.Encode(zcodeRPCMsg{JSONRPC: "2.0", Method: "item/agentMessage/delta", Params: mustJSON(map[string]any{"delta": "All green from ZCode sidecar!"})})
			_ = enc.Encode(zcodeRPCMsg{JSONRPC: "2.0", Method: "turn/completed", Params: mustJSON(map[string]any{"status": "completed"})})
		}
	}
	os.Exit(0)
}

func TestZCodePluginManifestComplianceAndStreaming(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	z := newZCodeAgent()
	z.cmdOverride = func(_ agentkit.RunRequest) (string, []string) {
		return os.Args[0], []string{"-test.run=^TestFakeZCodeAppServer$"}
	}
	t.Setenv("MYCODE_FAKE_ZCODE_SERVER", "1")

	h := plugintest.StartPipeHarness(t, "mycode-agent-zcode", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, z)
	})

	desc := plugintest.RunAgentCompliance(t, h)
	if desc.ProviderID != "zcode" {
		t.Fatalf("unexpected provider: %+v", desc)
	}

	frames, err := h.CallStream("agent.run_start", map[string]any{
		"run_id":        "run-zc-1",
		"provider":      "zcode",
		"prompt":        "Run tests",
		"worktree_path": t.TempDir(),
	})
	if err != nil {
		t.Fatalf("agent.run_start failed: %v", err)
	}

	var gotSession, gotText string
	var sawToolStart, sawToolEnd, sawDone bool
	for _, raw := range frames {
		var ev agentkit.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			continue
		}
		switch ev.Kind {
		case "session":
			gotSession = ev.SessionID
		case "text":
			gotText += ev.Text
		case "tool_start":
			sawToolStart = true
		case "tool_end":
			sawToolEnd = true
		case "done":
			sawDone = true
		}
	}
	if gotSession != "zc-thread-42" || !strings.Contains(gotText, "All green from ZCode sidecar!") || !sawToolStart || !sawToolEnd || !sawDone {
		t.Fatalf("unexpected stream sequence: session=%q text=%q toolStart=%v toolEnd=%v done=%v", gotSession, gotText, sawToolStart, sawToolEnd, sawDone)
	}
}

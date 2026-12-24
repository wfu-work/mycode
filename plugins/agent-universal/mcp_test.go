package main

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"

	kit "github.com/wfu/mycode/sdk/plugin-go/agentkit"
)

func TestMCPHelper(t *testing.T) {
	if os.Getenv("MYCODE_UNIVERSAL_MCP_FIXTURE") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	initialized := false
	for scanner.Scan() {
		var f object
		if json.Unmarshal(scanner.Bytes(), &f) != nil {
			os.Exit(1)
		}
		var result object
		switch f["method"] {
		case "initialize":
			result = object{"protocolVersion": "2025-06-18", "capabilities": object{"tools": object{}}}
		case "notifications/initialized":
			initialized = true
			continue
		case "tools/list":
			if !initialized {
				os.Exit(2)
			}
			result = object{"tools": []object{{"name": "inspect", "inputSchema": object{"type": "object"}}}}
		case "tools/call":
			p := obj(f["params"])
			if p["name"] != "inspect" || obj(p["arguments"])["prompt"] != "ping" {
				os.Exit(3)
			}
			result = object{"content": []object{{"type": "text", "text": "pong"}}}
		default:
			os.Exit(4)
		}
		if json.NewEncoder(os.Stdout).Encode(object{"jsonrpc": "2.0", "id": f["id"], "result": result}) != nil {
			os.Exit(5)
		}
	}
	os.Exit(0)
}

func TestInjectedMCP(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	req := kit.RunRequest{WorktreePath: t.TempDir(), Mode: "ask", MCPServers: []object{{
		"command": exe, "args": []any{"-test.run=^TestMCPHelper$"}, "env": []any{object{"name": "MYCODE_UNIVERSAL_MCP_FIXTURE", "value": "1"}},
	}}}
	w := newWorkspace(t.Context(), req)
	defer w.close()
	var gate approvals
	approved := false
	result, err := w.execute(t.Context(), "id", call{"call", "mcp_0_inspect", `{"prompt":"ping"}`}, &gate, func(ev kit.Event) {
		if ev.Kind == "approval" && ev.ToolID == "id" {
			approved = gate.resolve(ev.ApprovalID, "allow_once")
		}
	})
	if !approved || err != nil || result != "pong" {
		t.Fatalf("approval %v, result %q, error %v", approved, result, err)
	}
	req.Mode = "readonly"
	ro := newWorkspace(t.Context(), req)
	defer ro.close()
	if len(ro.clients) != 0 {
		t.Fatal("read-only mode must not launch MCP processes")
	}
}

package agent

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestSessionMCPInjectionClaudeCodexAndACP(t *testing.T) {
	cfg := &SessionMCPConfig{
		Enabled:         true,
		BinaryPath:      "/usr/local/bin/mycode-serve",
		TasksOnly:       false,
		WithPeers:       true,
		ThreadID:        "th-42",
		FromAgent:       "claude",
		AccessMode:      "workspace",
		DelegationDepth: 1,
		CallChain:       []string{"claude"},
		ServerURL:       "http://127.0.0.1:9420",
	}

	// Claude args include --mcp-config with valid JSON.
	claudeArgs := buildClaudeStreamArgs(RunRequest{
		Provider:   ProviderClaude,
		Prompt:     "test",
		SessionMCP: cfg,
	})
	idx := slices.Index(claudeArgs, "--mcp-config")
	if idx < 0 || idx+1 >= len(claudeArgs) {
		t.Fatalf("expected --mcp-config in claude args: %v", claudeArgs)
	}
	var parsed struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(claudeArgs[idx+1]), &parsed); err != nil {
		t.Fatalf("invalid --mcp-config json: %v", err)
	}
	srv, ok := parsed.MCPServers["mycode"]
	if !ok || srv.Command != "/usr/local/bin/mycode-serve" {
		t.Fatalf("unexpected mycode mcp entry: %+v", srv)
	}
	if !slices.Contains(srv.Args, "mcp") || !slices.Contains(srv.Args, "--with-peers") {
		t.Fatalf("unexpected mcp args: %v", srv.Args)
	}
	if srv.Env["MYCODE_THREAD"] != "th-42" || srv.Env["MYCODE_DELEGATION_DEPTH"] != "1" {
		t.Fatalf("unexpected mcp env: %v", srv.Env)
	}

	// Codex args include -c mcp_servers.mycode.command=... and args=[...].
	codexArgs := buildCodexArgs(RunRequest{
		Provider:   ProviderCodex,
		Prompt:     "test",
		SessionMCP: cfg,
	})
	joined := strings.Join(codexArgs, " ")
	if !strings.Contains(joined, `mcp_servers.mycode.command="/usr/local/bin/mycode-serve"`) {
		t.Fatalf("missing codex mcp command override in %v", codexArgs)
	}
	if !strings.Contains(joined, `mcp_servers.mycode.env.MYCODE_THREAD="th-42"`) {
		t.Fatalf("missing codex mcp env override in %v", codexArgs)
	}

	// ACP descriptor structure.
	acpSpec := BuildACPMCPServer(*cfg)
	if acpSpec["name"] != "mycode" || acpSpec["command"] != "/usr/local/bin/mycode-serve" {
		t.Fatalf("unexpected ACP mcp spec: %+v", acpSpec)
	}
}

func TestCommonCLIDirsIncludesExpandedAgentLocations(t *testing.T) {
	home := "/Users/tester"
	unixDirs := commonCLIDirs(home)
	for _, want := range []string{
		filepath.Join(home, ".antigravity", "bin"),
		filepath.Join(home, ".gemini", "antigravity", "bin"),
		filepath.Join(home, ".gemini", "antigravity-cli", "bin"),
		filepath.Join(home, ".cursor", "bin"),
	} {
		if !slices.Contains(unixDirs, want) {
			t.Fatalf("commonCLIDirs missing %q", want)
		}
	}
	if runtime.GOOS == "darwin" {
		wantMac := filepath.Join(home, "Applications", "Antigravity.app", "Contents", "Resources", "app", "bin")
		if !slices.Contains(unixDirs, wantMac) {
			t.Fatalf("commonCLIDirs on darwin missing %q", wantMac)
		}
	}
	winDirs := commonWindowsCLIDirs(`C:\Users\tester`, func(k string) string {
		if k == "LOCALAPPDATA" {
			return `C:\Users\tester\AppData\Local`
		}
		return ""
	})
	for _, want := range []string{
		`C:\Users\tester\.gemini\antigravity\bin`,
		`C:\Users\tester\.cursor\bin`,
		`C:\Users\tester\AppData\Local\Programs\Cursor\resources\app\bin`,
		`C:\Users\tester\AppData\Local\Antigravity\bin`,
	} {
		if !slices.Contains(winDirs, want) {
			t.Fatalf("commonWindowsCLIDirs missing %q", want)
		}
	}
}

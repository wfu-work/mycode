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

func TestSessionMCPWithMobileInjectionAcrossAllEngines(t *testing.T) {
	cfg := &SessionMCPConfig{
		Enabled:    true,
		BinaryPath: "/usr/local/bin/mycode-serve",
		WithMobile: true,
		ThreadID:   "th-mobile",
		FromAgent:  "codex",
		ServerURL:  "http://127.0.0.1:41234",
		Token:      "tok-secret",
	}

	// 1. Claude CLI gets --with-mobile and MYCODE_WITH_MOBILE=1.
	claudeArgs := buildClaudeStreamArgs(RunRequest{Provider: ProviderClaude, Prompt: "test", SessionMCP: cfg})
	idx := slices.Index(claudeArgs, "--mcp-config")
	if idx < 0 || !strings.Contains(claudeArgs[idx+1], `"--with-mobile"`) || !strings.Contains(claudeArgs[idx+1], `"MYCODE_WITH_MOBILE":"1"`) {
		t.Fatalf("expected --with-mobile in claude --mcp-config: %v", claudeArgs)
	}

	// 2. Codex exec gets --with-mobile.
	codexArgs := buildCodexArgs(RunRequest{Provider: ProviderCodex, Prompt: "test", SessionMCP: cfg})
	if !strings.Contains(strings.Join(codexArgs, " "), `"--with-mobile"`) {
		t.Fatalf("expected --with-mobile in codex exec args: %v", codexArgs)
	}

	// 3. Codex app-server gets -c mcp_servers.mycode... before app-server --stdio.
	appSrvArgs := buildCodexAppServerArgs(RunRequest{Provider: ProviderCodex, SessionMCP: cfg})
	appJoined := strings.Join(appSrvArgs, " ")
	if !strings.Contains(appJoined, `mcp_servers.mycode.command="/usr/local/bin/mycode-serve"`) || !strings.Contains(appJoined, `"--with-mobile"`) {
		t.Fatalf("expected --with-mobile in codex app-server args: %v", appSrvArgs)
	}
	if appSrvArgs[len(appSrvArgs)-2] != "app-server" || appSrvArgs[len(appSrvArgs)-1] != "--stdio" {
		t.Fatalf("expected app-server --stdio at end of args: %v", appSrvArgs)
	}

	// 4. ACP (Antigravity + 14 acp_spec engines) gets --with-mobile + MYCODE_WITH_MOBILE=1.
	acpSpec := BuildACPMCPServer(*cfg)
	acpArgs, _ := acpSpec["args"].([]string)
	if !slices.Contains(acpArgs, "--with-mobile") {
		t.Fatalf("expected --with-mobile in ACP args: %+v", acpSpec)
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

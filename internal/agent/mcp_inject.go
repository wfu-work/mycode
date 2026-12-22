package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// SessionMCPConfig describes an auto-injected scoped MyCode stdio MCP server
// attached to a single local agent invocation (Claude Code, Codex, or ACP).
type SessionMCPConfig struct {
	Enabled         bool              `json:"enabled,omitempty"`
	BinaryPath      string            `json:"binary_path,omitempty"`
	ServerName      string            `json:"server_name,omitempty"`
	TasksOnly       bool              `json:"tasks_only,omitempty"`
	WithPeers       bool              `json:"with_peers,omitempty"`
	WithBrowser     bool              `json:"with_browser,omitempty"`
	WithMobile      bool              `json:"with_mobile,omitempty"`
	ThreadID        string            `json:"thread_id,omitempty"`
	FromAgent       string            `json:"from_agent,omitempty"`
	AccessMode      string            `json:"access_mode,omitempty"`
	DelegationDepth int               `json:"delegation_depth,omitempty"`
	CallChain       []string          `json:"call_chain,omitempty"`
	ServerURL       string            `json:"server_url,omitempty"`
	Token           string            `json:"token,omitempty"`
	ExtraEnv        map[string]string `json:"extra_env,omitempty"`
}

// BrowserMCPEnabled opts into driving an isolated plugin tab. Rendering
// browser events from other MCP servers never depends on this switch.
func BrowserMCPEnabled(mode PermissionMode) bool {
	return mode != ModeClaudePlan && mode != ModeCodexReadOnly && mode != "readonly" && os.Getenv("MYCODE_WITH_BROWSER") == "1"
}

func (c SessionMCPConfig) normalizedServerName() string {
	name := strings.TrimSpace(c.ServerName)
	if name == "" {
		return "mycode"
	}
	return name
}

func (c SessionMCPConfig) resolvedBinary() string {
	if p := strings.TrimSpace(c.BinaryPath); p != "" {
		return p
	}
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		return exe
	}
	return "mycode-serve"
}

// BuildMCPCommandArgs builds the argv slice passed after the MyCode binary
// to launch a scoped `mycode mcp` stdio server.
func BuildMCPCommandArgs(cfg SessionMCPConfig) []string {
	args := []string{"mcp"}
	if cfg.TasksOnly {
		args = append(args, "--tasks-only")
	}
	if cfg.WithPeers {
		args = append(args, "--with-peers")
	}
	if cfg.WithBrowser {
		args = append(args, "--with-browser")
	}
	if cfg.WithMobile {
		args = append(args, "--with-mobile")
	}
	if id := strings.TrimSpace(cfg.ThreadID); id != "" {
		args = append(args, "--thread", id)
	}
	if from := strings.TrimSpace(cfg.FromAgent); from != "" {
		args = append(args, "--from", from)
	}
	if mode := strings.TrimSpace(cfg.AccessMode); mode != "" {
		args = append(args, "--access", mode)
	}
	return args
}

// BuildMCPEnv returns scoped MYCODE_* environment variables for the injected MCP server.
func BuildMCPEnv(cfg SessionMCPConfig) map[string]string {
	env := make(map[string]string)
	for k, v := range cfg.ExtraEnv {
		if strings.TrimSpace(k) != "" {
			env[k] = v
		}
	}
	if id := strings.TrimSpace(cfg.ThreadID); id != "" {
		env["MYCODE_THREAD"] = id
	}
	if from := strings.TrimSpace(cfg.FromAgent); from != "" {
		env["MYCODE_FROM_AGENT"] = from
	}
	if mode := strings.TrimSpace(cfg.AccessMode); mode != "" {
		env["MYCODE_ACCESS"] = mode
	}
	if cfg.DelegationDepth > 0 {
		env["MYCODE_DELEGATION_DEPTH"] = strconv.Itoa(cfg.DelegationDepth)
	}
	if len(cfg.CallChain) > 0 {
		var clean []string
		for _, item := range cfg.CallChain {
			if s := strings.ToLower(strings.TrimSpace(item)); s != "" {
				clean = append(clean, s)
			}
		}
		if len(clean) > 0 {
			env["MYCODE_CALL_CHAIN"] = strings.Join(clean, ",")
		}
	}
	if u := strings.TrimSpace(cfg.ServerURL); u != "" {
		env["MYCODE_SERVER_URL"] = u
	}
	if tok := strings.TrimSpace(cfg.Token); tok != "" {
		env["MYCODE_TOKEN"] = tok
	}
	if cfg.WithMobile {
		env["MYCODE_WITH_MOBILE"] = "1"
	}
	return env
}

// BuildClaudeMCPArgs produces `--mcp-config <inline-json>` flags for Claude Code CLI.
func BuildClaudeMCPArgs(cfg SessionMCPConfig) ([]string, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	entry := map[string]any{
		"command": cfg.resolvedBinary(),
		"args":    BuildMCPCommandArgs(cfg),
	}
	if env := BuildMCPEnv(cfg); len(env) > 0 {
		entry["env"] = env
	}
	doc := map[string]any{
		"mcpServers": map[string]any{
			cfg.normalizedServerName(): entry,
		},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return []string{"--mcp-config", string(raw)}, nil
}

// BuildCodexMCPArgs produces `-c mcp_servers.<name>...` overrides for Codex CLI.
func BuildCodexMCPArgs(cfg SessionMCPConfig) []string {
	if !cfg.Enabled {
		return nil
	}
	name := cfg.normalizedServerName()
	cmdArgs := BuildMCPCommandArgs(cfg)
	quotedArgs := make([]string, len(cmdArgs))
	for i, a := range cmdArgs {
		quotedArgs[i] = strconv.Quote(a)
	}
	out := []string{
		"-c", fmt.Sprintf("mcp_servers.%s.command=%s", name, strconv.Quote(cfg.resolvedBinary())),
		"-c", fmt.Sprintf("mcp_servers.%s.args=[%s]", name, strings.Join(quotedArgs, ", ")),
	}
	if env := BuildMCPEnv(cfg); len(env) > 0 {
		for _, k := range sortedMapKeys(env) {
			out = append(out, "-c", fmt.Sprintf("mcp_servers.%s.env.%s=%s", name, k, strconv.Quote(env[k])))
		}
	}
	return out
}

// BuildACPMCPServer produces an ACP-compatible MCP server descriptor map suitable
// for appending to RunRequest.MCPServers.
func BuildACPMCPServer(cfg SessionMCPConfig) map[string]any {
	if !cfg.Enabled {
		return nil
	}
	envMap := BuildMCPEnv(cfg)
	envList := make([]map[string]string, 0, len(envMap))
	for _, k := range sortedMapKeys(envMap) {
		envList = append(envList, map[string]string{"name": k, "value": envMap[k]})
	}
	return map[string]any{
		"name":    cfg.normalizedServerName(),
		"command": cfg.resolvedBinary(),
		"args":    BuildMCPCommandArgs(cfg),
		"env":     envList,
	}
}

func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

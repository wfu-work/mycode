package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

func buildDSHACPArgs(_ RunRequest) []string {
	return []string{"--profile", "acp"}
}

func dshInteractiveArgs(req RunRequest) []string {
	home, _ := os.UserHomeDir()
	return dshInteractiveArgsWithEnv(req, home, os.Getenv)
}

// dshInteractiveArgsWithEnv prefers `dsh --profile tui` (resuming the active
// session when present) if the user has installed a TUI profile under
// `$DSH_HOME/profiles/tui`, and falls back to the built-in `dsh web` UI.
func dshInteractiveArgsWithEnv(req RunRequest, home string, getenv func(string) string) []string {
	var dshHome string
	if getenv != nil {
		dshHome = strings.TrimSpace(getenv("DSH_HOME"))
	}
	if dshHome == "" && home != "" {
		dshHome = filepath.Join(home, ".dsh")
	}
	return dshProfileArgs(req, dshHome != "" && hasDSHProfile(dshHome, "tui"))
}

func dshProfileArgs(req RunRequest, hasTUI bool) []string {
	if hasTUI {
		args := []string{"--profile", "tui"}
		if sid := strings.TrimSpace(req.SessionID); sid != "" {
			args = append(args, "--resume", sid)
		}
		return args
	}
	return []string{"web"}
}

func hasDSHProfile(dshHome, name string) bool {
	profilesDir := filepath.Join(dshHome, "profiles")
	for _, cand := range []string{
		filepath.Join(profilesDir, name),
		filepath.Join(profilesDir, name+".yaml"),
		filepath.Join(profilesDir, name+".yml"),
	} {
		if _, err := os.Stat(cand); err == nil {
			return true
		}
	}
	return false
}

// startDSHACP runs DeepSeek Harness (`dsh --profile acp`) over its Agent Client
// Protocol JSON-RPC 2.0 stdio transport. ModeID is intentionally left empty
// because `@deepseek-ai/dsh-acp` enforces tool policies from `$DSH_HOME/settings.yaml`
// and interactive `session/request_permission` prompts rather than `session/set_mode`.
func startDSHACP(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return startDSHACPWithPool(ctx, nil, binPath, req, onEvent)
}

func startDSHACPWithPool(ctx context.Context, pool *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return startDSHACPWithArgsAndPool(ctx, pool, binPath, buildDSHACPArgs(req), req, onEvent)
}

func startDSHACPWithArgs(
	ctx context.Context,
	binPath string,
	args []string,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	return startDSHACPWithArgsAndPool(ctx, nil, binPath, args, req, onEvent)
}

func startDSHACPWithArgsAndPool(
	ctx context.Context,
	pool *acpSessionPool,
	binPath string,
	args []string,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	return startACPWithPool(ctx, pool, binPath, acpConfig{
		Label:          "dsh --profile acp",
		ProviderName:   "DSH",
		Args:           args,
		FormatToolCall: formatToolCall,
	}, req, onEvent)
}

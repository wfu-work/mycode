package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	copilotPackage   = "@github/copilot"
	qwenPackage      = "@qwen-code/qwen-code"
	clinePackage     = "cline"
	ohMyPiPackage    = "@oh-my-pi/pi-coding-agent"
	codeBuddyPackage = "@tencent-ai/codebuddy-code"
)

func acpCLIConfig(req RunRequest) acpConfig {
	var cfg acpConfig
	switch req.Provider {
	case ProviderCopilot:
		return acpConfig{Label: "copilot --acp", ProviderName: "GitHub Copilot CLI", Args: []string{"--acp"}}
	case ProviderQwen:
		return acpConfig{Label: "qwen --acp", ProviderName: "Qwen Code", Args: []string{"--acp"}}
	case ProviderKiro:
		return acpConfig{Label: "kiro-cli acp", ProviderName: "Kiro", Args: []string{"acp"}}
	case ProviderCline:
		// Keep ACP and the terminal on the same local session store.
		return acpConfig{
			Label: "cline --acp", ProviderName: "Cline", Args: []string{"--acp"},
			ExtraEnv: []string{"CLINE_SESSION_BACKEND_MODE=local"}, ModePerTurn: true,
		}
	case ProviderCursor:
		// Cursor's "ask" is a read-only mode, not the CLI default.
		return acpConfig{
			Label: "cursor-agent acp", ProviderName: "Cursor Agent",
			Args:        []string{"--disable-auto-update", "acp"},
			ModeID:      string(NormalizePermissionMode(req.Provider, req.Mode)),
			ModePerTurn: true,
		}
	case ProviderOhMyPi:
		cfg = acpConfig{Label: "omp acp", ProviderName: "Oh My Pi", Args: []string{"acp"}, FormatToolCall: formatToolCall}
	case ProviderCodeBuddy:
		cfg = acpConfig{Label: "codebuddy --acp", ProviderName: "CodeBuddy", Args: []string{"--acp"}, FormatToolCall: formatToolCall}
	default:
		return acpConfig{}
	}
	if mode := NormalizePermissionMode(req.Provider, req.Mode); mode != ModeAsk {
		cfg.ModeID = string(mode)
		cfg.ModePerTurn = true
	}
	return cfg
}

func acpCLICommand(provider Provider, binPath string, args []string) (string, []string, error) {
	ext := strings.ToLower(filepath.Ext(binPath))
	if runtime.GOOS != "windows" || (ext != ".cmd" && ext != ".bat") {
		return binPath, args, nil
	}
	var runtimeName, pkg, entry string
	switch provider {
	case ProviderCopilot:
		runtimeName, pkg, entry = "node", copilotPackage, "npm-loader.js"
	case ProviderQwen:
		runtimeName, pkg, entry = "node", qwenPackage, "cli-entry.js"
	case ProviderCline:
		runtimeName, pkg, entry = "node", clinePackage, "bin/cline"
	case ProviderOhMyPi:
		runtimeName, pkg, entry = "bun", ohMyPiPackage, "dist/cli.js"
	case ProviderCodeBuddy:
		runtimeName, pkg, entry = "node", codeBuddyPackage, "bin/codebuddy"
	default:
		return binPath, args, nil
	}
	// Start the official npm entry point directly. A batch wrapper would reparse
	// model IDs and session arguments through cmd.exe instead of passing argv.
	dir := filepath.Dir(binPath)
	script := filepath.Join(dir, "node_modules", filepath.FromSlash(pkg), filepath.FromSlash(entry))
	if info, err := os.Stat(script); err != nil || !info.Mode().IsRegular() {
		return "", nil, fmt.Errorf("%s launcher not found next to %s", BinaryName(provider), binPath)
	}
	runtimePath := filepath.Join(dir, runtimeName+".exe")
	if info, err := os.Stat(runtimePath); err != nil || !info.Mode().IsRegular() {
		resolved, err := ResolveCLI(runtimeName)
		if err != nil {
			return "", nil, err
		}
		runtimePath = resolved
	}
	return runtimePath, append([]string{script}, args...), nil
}

// FetchACPCLIModels reads the models advertised by the installed ACP CLI.
func FetchACPCLIModels(ctx context.Context, provider Provider, binPath string) ([]ModelChoice, error) {
	return fetchACPCLIModels(ctx, provider, binPath, "")
}

func fetchACPCLIModels(ctx context.Context, provider Provider, binPath, workDir string) ([]ModelChoice, error) {
	req := RunRequest{Provider: provider, WorktreePath: workDir}
	cfg := acpCLIConfig(req)
	if provider == ProviderGrok {
		cfg = grokACPConfig(req)
	}
	if len(cfg.Args) == 0 {
		return nil, fmt.Errorf("unsupported ACP CLI: %s", provider)
	}
	bin, args, err := acpCLICommand(provider, binPath, cfg.Args)
	if err != nil {
		return nil, err
	}
	models, err := probeACPModelsInDir(ctx, bin, args, provider, workDir, cfg.AuthMethod)
	if err != nil {
		return nil, err
	}
	return mergeModelChoices(provider, string(provider), models), nil
}

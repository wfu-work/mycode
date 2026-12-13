package agent

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

// InteractiveSpec holds the resolved binary command and display preview used
// to launch a full-screen interactive CLI TUI inside libghostty-vt.
type InteractiveSpec struct {
	Command []string // Full argv starting with executable path or binary name
	Display string   // Human-readable shell command preview (uses short binary name)
	Env     []string // Optional provider-specific environment overrides
}

// BuildInteractiveCommand constructs the interactive TUI argv for a provider,
// resuming SessionID when available and applying the thread's PermissionMode.
// If resolvePath is true, it resolves the native CLI and returns an error when
// it is unavailable. Otherwise the preview avoids filesystem access and may
// omit install-dependent arguments. Use a detected CLIStatus for WSL launches.
func BuildInteractiveCommand(req RunRequest, resolvePath bool) (InteractiveSpec, error) {
	return buildInteractiveCommand(req, CLIStatus{}, resolvePath)
}

// BuildInteractiveCommand builds a TUI command from a detected CLI without
// probing the WSL distribution again on the UI thread.
func (s CLIStatus) BuildInteractiveCommand(req RunRequest) (InteractiveSpec, error) {
	return buildInteractiveCommand(req, s, true)
}

func buildInteractiveCommand(req RunRequest, cli CLIStatus, resolvePath bool) (InteractiveSpec, error) {
	if prov, ok := DefaultRegistry().Get(req.Provider); ok && isExternalProvider(prov) {
		return prov.BuildInteractiveCommand(req, cli, resolvePath)
	}
	return builtinBuildInteractiveCommand(req, cli, resolvePath)
}

func builtinBuildInteractiveCommand(req RunRequest, cli CLIStatus, resolvePath bool) (InteractiveSpec, error) {
	bin := BinaryName(req.Provider)
	execBin := bin
	if cli.InWSL() {
		execBin = cli.Path
	} else if resolvePath {
		p, err := ResolveCLI(bin)
		if err != nil {
			return InteractiveSpec{}, err
		}
		execBin = p
	}

	var args []string
	var env []string
	model := strings.TrimSpace(req.Model)
	effort := strings.TrimSpace(req.Effort)
	switch req.Provider {
	case ProviderCodex:
		if req.SessionID != "" {
			args = append(args, "resume")
		}
		// wsl.exe sets the process CWD before launching Codex inside Linux.
		if req.WorktreePath != "" && !cli.InWSL() {
			args = append(args, "-C", req.WorktreePath)
		}
		if model != "" {
			args = append(args, "-m", model)
		}
		if effort != "" {
			args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", effort))
		}
		if req.ServiceTier != "" {
			args = append(args, "-c", fmt.Sprintf("service_tier=%q", req.ServiceTier))
		}
		if req.WebSearch {
			args = append(args, "--search")
		}
		for _, dir := range req.AddDirs {
			if d := strings.TrimSpace(dir); d != "" {
				args = append(args, "--add-dir", d)
			}
		}
		switch NormalizePermissionMode(ProviderCodex, req.Mode) {
		case ModeCodexReadOnly:
			args = append(args, "-s", "read-only")
		case ModeCodexFullAccess:
			args = append(args, "-s", "danger-full-access")
		case ModeCodexBypass:
			args = append(args, "--dangerously-bypass-approvals-and-sandbox")
		case ModeCodexWorkspaceWrite:
			args = append(args, "-s", "workspace-write")
		default: // ModeCodexApproveForMe
			// Codex rejects combining --approve-for-me with --sandbox/-s.
			args = append(args, "--approve-for-me")
		}
		if req.SessionID != "" {
			args = append(args, req.SessionID)
		}

	case ProviderAntigravity:
		if req.SessionID != "" {
			args = append(args, "--conversation", req.SessionID)
		}
		if model != "" {
			args = append(args, "--model", model)
		}
		if eff := antigravityReasoningEffort(model, effort); eff != "" {
			args = append(args, "--effort", eff)
		}
		for _, dir := range req.AddDirs {
			if d := strings.TrimSpace(dir); d != "" {
				args = append(args, "--add-dir", d)
			}
		}
		switch NormalizePermissionMode(ProviderAntigravity, req.Mode) {
		case ModeAgyBypass:
			args = append(args, "--dangerously-skip-permissions")
		case ModeAgyPlan:
			args = append(args, "--mode", "plan")
		case ModeAgyAcceptEdits:
			args = append(args, "--mode", "accept-edits")
		default: // ModeAgyAuto
			args = append(args, "--mode", "auto")
		}

	case ProviderClaude:
		if req.SessionID != "" {
			args = append(args, "--resume", req.SessionID)
		}
		if model != "" {
			args = append(args, "--model", model)
		}
		if effort != "" {
			args = append(args, "--effort", effort)
		}
		for _, dir := range req.AddDirs {
			if d := strings.TrimSpace(dir); d != "" {
				args = append(args, "--add-dir", d)
			}
		}
		mode := NormalizePermissionMode(ProviderClaude, req.Mode)
		args = append(args, "--permission-mode", string(mode))

	default:
		return InteractiveSpec{}, fmt.Errorf("%w: %s", ErrProviderNotInstalled, req.Provider)
	}

	cmd := append([]string{execBin}, args...)
	if resolvePath {
		path, launchArgs, err := resolveCLICommand(req, execBin, args, cli.InWSL())
		if err != nil {
			return InteractiveSpec{}, err
		}
		cmd = append([]string{path}, launchArgs...)
	}
	display := bin
	if len(args) > 0 {
		display += " " + strings.Join(args, " ")
	}
	if req.Provider == ProviderClaude {
		cmd = appendClaudeSettings(cmd, req.ServiceTier, req.HookURL)
	}
	if cli.InWSL() {
		dir, err := cli.wsl.workDir(req.WorktreePath)
		if err != nil {
			return InteractiveSpec{}, err
		}
		cmd = cli.wsl.command(dir, cmd[0], cmd[1:]...)
		env = append(env, wslEnv(os.Getenv("WSLENV"), env))
	} else if resolvePath && runtime.GOOS == "windows" {
		var err error
		cmd, err = windowsInteractiveCommand(req.Provider, cmd)
		if err != nil {
			return InteractiveSpec{}, err
		}
	}
	return InteractiveSpec{
		Command: cmd,
		Display: display,
		Env:     env,
	}, nil
}

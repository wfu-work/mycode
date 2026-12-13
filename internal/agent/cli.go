package agent

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// resolveCLICommand handles installs that need a runtime or a platform-specific launcher.
func resolveCLICommand(req RunRequest, bin string, args []string, inWSL bool) (string, []string, error) {
	if inWSL {
		if req.Provider == ProviderZCode && zcodeScript(bin) {
			return "node", append([]string{bin}, args...), nil
		}
		return bin, args, nil
	}
	switch req.Provider {
	case ProviderZCode:
		return resolveZCodeExecWithLookup(bin, args, req.resolveCLI)
	case ProviderPi:
		return piCommand(bin, args)
	case ProviderOhMyPi, ProviderCodeBuddy, ProviderCopilot, ProviderQwen, ProviderCline:
		return acpCLICommand(req.Provider, bin, args)
	default:
		return bin, args, nil
	}
}

func zcodeScript(bin string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(bin))) {
	case ".cjs", ".js", ".mjs":
		return true
	}
	return false
}

func newCLIProcess(req RunRequest, bin string, args, extraEnv []string) (*agentProcess, error) {
	bin, args, err := resolveCLICommand(req, bin, args, req.wsl != nil)
	if err != nil {
		return nil, err
	}
	hostDir := req.WorktreePath
	if req.wsl != nil {
		hostDir = req.wsl.hostDir
		argv := req.wsl.cli.command(req.WorktreePath, bin, args...)
		bin, args = argv[0], argv[1:]
	}
	// Fail before launch rather than running a turn in an unintended repository.
	if hostDir != "" {
		if st, err := os.Stat(hostDir); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("worktree directory does not exist: %s", hostDir)
		}
	}
	cmd := newAgentProcess(exec.Command(bin, args...))
	cmd.Dir = hostDir
	var env []string
	if req.HookURL != "" {
		env = append(env, "MYCODE_HOOK_URL="+req.HookURL)
	}
	if req.ThreadID != "" {
		env = append(env, "MYCODE_THREAD_ID="+req.ThreadID)
	}
	env = append(env, extraEnv...)
	if req.wsl != nil {
		env = append(env, wslEnv(req.getenv("WSLENV"), env))
	}
	cmd.Env = append(req.environ(), env...)
	return cmd, nil
}

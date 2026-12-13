package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestResolveInstallPlanForOS(t *testing.T) {
	fakeLook := func(avail map[string]string) func(string) (string, error) {
		return func(name string) (string, error) {
			if p, ok := avail[name]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		}
	}

	posixShells := fakeLook(map[string]string{
		"curl": "/usr/bin/curl",
		"bash": "/bin/bash",
		"sh":   "/bin/sh",
		"npm":  "/usr/local/bin/npm",
		"bun":  "/Users/dev/.bun/bin/bun",
		"brew": "/opt/homebrew/bin/brew",
	})

	// All Core Top-3 built-in providers must resolve cleanly on POSIX when standard tools exist.
	for _, p := range cliProviders {
		plan, err := resolveInstallPlanForOS(p, "darwin", posixShells)
		if err != nil {
			t.Fatalf("resolveInstallPlanForOS(%s, darwin) unexpected error: %v", p, err)
		}
		if plan.Provider != p || plan.Command == "" || plan.DisplayCommand == "" {
			t.Fatalf("resolveInstallPlanForOS(%s, darwin) incomplete plan: %+v", p, plan)
		}
	}

	// Claude prefers official native curl|bash script on POSIX.
	plan, err := resolveInstallPlanForOS(ProviderClaude, "darwin", posixShells)
	if err != nil {
		t.Fatalf("claude darwin install plan: %v", err)
	}
	if plan.Method != InstallMethodNative || plan.Command != "/bin/bash" || !strings.Contains(plan.DisplayCommand, "https://claude.ai/install.sh") {
		t.Fatalf("unexpected claude darwin install plan: %+v", plan)
	}

	// Codex sets CODEX_NON_INTERACTIVE=1 so the script never blocks on a prompt.
	plan, err = resolveInstallPlanForOS(ProviderCodex, "linux", posixShells)
	if err != nil {
		t.Fatalf("codex linux install plan: %v", err)
	}
	if plan.Method != InstallMethodNative || !slices.Contains(plan.Env, "CODEX_NON_INTERACTIVE=1") || !strings.Contains(plan.DisplayCommand, "CODEX_NON_INTERACTIVE=1") {
		t.Fatalf("unexpected codex linux install plan: %+v", plan)
	}

	// Claude falls back to npm when curl is unavailable.
	npmOnly := fakeLook(map[string]string{"npm": "/usr/local/bin/npm"})
	plan, err = resolveInstallPlanForOS(ProviderClaude, "darwin", npmOnly)
	if err != nil {
		t.Fatalf("claude npm fallback: %v", err)
	}
	if plan.Method != InstallMethodNpm || plan.DisplayCommand != "npm install -g @anthropic-ai/claude-code@latest" {
		t.Fatalf("unexpected claude npm fallback: %+v", plan)
	}

	// Official migrated plugins supply their install recipes dynamically via ProviderRegistry.
	plugReg := newTestRegistryWithOfficialPlugins(t, ProviderOhMyPi, ProviderKiro, ProviderOpenCode, ProviderQwen)

	// OhMyPi prefers bun over npm when both are installed.
	plan, err = resolveInstallPlanForOSWithRegistry(plugReg, ProviderOhMyPi, "darwin", posixShells)
	if err != nil {
		t.Fatalf("ohmypi install plan: %v", err)
	}
	if plan.Method != InstallMethodBun || plan.DisplayCommand != "bun add -g @oh-my-pi/pi-coding-agent@latest" {
		t.Fatalf("unexpected ohmypi install plan: %+v", plan)
	}

	// OhMyPi falls back to npm when bun is absent.
	plan, err = resolveInstallPlanForOSWithRegistry(plugReg, ProviderOhMyPi, "darwin", npmOnly)
	if err != nil {
		t.Fatalf("ohmypi npm fallback: %v", err)
	}
	if plan.Method != InstallMethodNpm || plan.DisplayCommand != "npm install -g @oh-my-pi/pi-coding-agent@latest" {
		t.Fatalf("unexpected ohmypi npm fallback: %+v", plan)
	}

	// Kiro falls back to brew when curl is absent on macOS.
	brewOnly := fakeLook(map[string]string{"brew": "/opt/homebrew/bin/brew"})
	plan, err = resolveInstallPlanForOSWithRegistry(plugReg, ProviderKiro, "darwin", brewOnly)
	if err != nil {
		t.Fatalf("kiro brew fallback: %v", err)
	}
	if plan.Method != InstallMethodHomebrew || plan.DisplayCommand != "brew install kiro-cli" {
		t.Fatalf("unexpected kiro brew fallback: %+v", plan)
	}

	// Windows uses PowerShell with -NoProfile -NonInteractive -ExecutionPolicy Bypass.
	winTools := fakeLook(map[string]string{
		"powershell.exe": `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
		"npm":            `C:\Program Files\nodejs\npm.cmd`,
	})
	plan, err = resolveInstallPlanForOS(ProviderCodex, "windows", winTools)
	if err != nil {
		t.Fatalf("codex windows install plan: %v", err)
	}
	if plan.Method != InstallMethodNative || plan.Command != `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe` {
		t.Fatalf("unexpected codex windows plan: %+v", plan)
	}
	if !strings.Contains(plan.DisplayCommand, "CODEX_NON_INTERACTIVE='1'") || !strings.Contains(plan.DisplayCommand, "https://chatgpt.com/codex/install.ps1") {
		t.Fatalf("unexpected codex windows display command: %q", plan.DisplayCommand)
	}

	// OpenCode on Windows uses npm since there is no official PowerShell script.
	plan, err = resolveInstallPlanForOSWithRegistry(plugReg, ProviderOpenCode, "windows", winTools)
	if err != nil {
		t.Fatalf("opencode windows install plan: %v", err)
	}
	if plan.Method != InstallMethodNpm || plan.DisplayCommand != "npm install -g opencode-ai@latest" {
		t.Fatalf("unexpected opencode windows plan: %+v", plan)
	}

	// Missing prerequisites return an actionable error while preview still works.
	if _, err := resolveInstallPlanForOSWithRegistry(plugReg, ProviderQwen, "darwin", fakeLook(nil)); err == nil {
		t.Fatalf("expected error when no package manager is available for qwen")
	}
	if preview := installCommandPreviewForOSWithRegistry(plugReg, ProviderQwen, "darwin", fakeLook(nil)); preview != "npm install -g @qwen-code/qwen-code@latest" {
		t.Fatalf("unexpected qwen preview: %q", preview)
	}
	if preview := installCommandPreviewForOS(ProviderClaude, "windows", fakeLook(nil)); !strings.Contains(preview, "https://claude.ai/install.ps1") {
		t.Fatalf("unexpected claude windows preview: %q", preview)
	}
	if _, err := resolveInstallPlanForOS(Provider("unknown-agent"), "darwin", posixShells); err == nil {
		t.Fatalf("expected error for unknown provider")
	}
}

func TestRunUpdateForwardsPlanEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test is unix-only")
	}
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "check-env.sh")
	script := "#!/bin/sh\necho \"NONINTERACTIVE=$CODEX_NON_INTERACTIVE\"\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	u := &CLIUpdater{}
	var logs []string
	err := u.RunUpdate(context.Background(), UpdatePlan{
		Provider: ProviderCodex,
		Command:  scriptPath,
		Env:      []string{"CODEX_NON_INTERACTIVE=1"},
	}, func(line string) {
		logs = append(logs, line)
	})
	if err != nil {
		t.Fatalf("RunUpdate failed: %v", err)
	}
	if !slices.Contains(logs, "NONINTERACTIVE=1") {
		t.Fatalf("expected plan.Env to be forwarded, got logs %v", logs)
	}
}

func TestCommonWindowsCLIDirsIncludesVendorInstallers(t *testing.T) {
	env := map[string]string{
		"LOCALAPPDATA": `C:\Users\dev\AppData\Local`,
	}
	dirs := commonWindowsCLIDirs(`C:\Users\dev`, func(k string) string { return env[k] })
	for _, want := range []string{
		`C:\Users\dev\AppData\Local\Programs\OpenAI\Codex\bin`,
		`C:\Users\dev\AppData\Local\agy\bin`,
		`C:\Users\dev\AppData\Local\cursor-agent`,
		`C:\Users\dev\AppData\Local\kiro\bin`,
	} {
		if !slices.Contains(dirs, want) {
			t.Errorf("commonWindowsCLIDirs missing %q", want)
		}
	}
}

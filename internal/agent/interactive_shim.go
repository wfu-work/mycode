package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// windowsInteractiveCommand launches known npm entries directly. A batch
// wrapper would reparse the terminal's argv through cmd.exe.
func windowsInteractiveCommand(provider Provider, cmd []string) ([]string, error) {
	ext := strings.ToLower(filepath.Ext(cmd[0]))
	if ext != ".cmd" && ext != ".bat" {
		return cmd, nil
	}
	var entries []string
	switch provider {
	case ProviderClaude:
		entries = []string{"@anthropic-ai/claude-code/bin/claude.exe", "@anthropic-ai/claude-code/cli.js"}
	case ProviderCodex:
		entries = []string{"@openai/codex/bin/codex.js"}
	case ProviderOpenCode:
		entries = []string{"@opencode/cli/bin/opencode.exe", "opencode-ai/bin/opencode.exe", "opencode-ai/bin/opencode"}
	case ProviderMiMoCode:
		entries = []string{"@mimo-ai/cli/mimo.js", "@mimo-ai/cli/bin/mimo"}
	case ProviderDSH:
		entries = []string{"@deepseek-ai/dsh/lib/bin.js"}
	default:
		return cmd, nil
	}

	shim, err := os.ReadFile(cmd[0])
	if err != nil {
		return cmd, nil
	}
	dir := filepath.Dir(cmd[0])
	contents := strings.ReplaceAll(strings.ToLower(string(shim)), `\`, "/")
	for _, entry := range entries {
		relative := "node_modules/" + entry
		// Check the selected shim, since multiple package versions can use
		// the same command name in the same npm prefix.
		if !strings.Contains(contents, `"%dp0%/`+relative+`"`) {
			continue
		}
		path := filepath.Join(dir, filepath.FromSlash(relative))
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s launcher not found: %s", BinaryName(provider), path)
		}
		if filepath.Ext(path) == ".exe" {
			return append([]string{path}, cmd[1:]...), nil
		}
		node := filepath.Join(dir, "node.exe")
		if info, err := os.Stat(node); err != nil || !info.Mode().IsRegular() {
			node, err = ResolveCLI("node.exe")
			if err != nil {
				return nil, fmt.Errorf("node.exe required to run %s: %w", BinaryName(provider), err)
			}
		}
		return append([]string{node, path}, cmd[1:]...), nil
	}
	return cmd, nil
}

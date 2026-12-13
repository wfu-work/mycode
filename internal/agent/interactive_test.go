package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestInteractiveWindowsNPMShim(t *testing.T) {
	for _, tc := range []struct {
		provider Provider
		entry    string
		node     bool
	}{
		{ProviderClaude, "@anthropic-ai/claude-code/bin/claude.exe", false},
		{ProviderClaude, "@anthropic-ai/claude-code/cli.js", true},
		{ProviderCodex, "@openai/codex/bin/codex.js", true},
		{ProviderOpenCode, "@opencode/cli/bin/opencode.exe", false},
		{ProviderOpenCode, "opencode-ai/bin/opencode.exe", false},
		{ProviderOpenCode, "opencode-ai/bin/opencode", true},
		{ProviderMiMoCode, "@mimo-ai/cli/mimo.js", true},
		{ProviderMiMoCode, "@mimo-ai/cli/bin/mimo", true},
		{ProviderDSH, "@deepseek-ai/dsh/lib/bin.js", true},
	} {
		t.Run(tc.entry, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "mock CLI tools")
			runtimeDir := t.TempDir()
			lexicalEntry := "node_modules/" + tc.entry
			entry := filepath.Join(dir, filepath.FromSlash(lexicalEntry))
			ext := ".cmd"
			if tc.provider == ProviderDSH {
				ext = ".bat"
			}
			shim := filepath.Join(dir, BinaryName(tc.provider)+ext)
			node := filepath.Join(runtimeDir, "node.exe")
			if tc.provider == ProviderMiMoCode {
				node = filepath.Join(dir, "node.exe")
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+runtimeDir)
			t.Setenv("PATHEXT", ".EXE;.CMD;.BAT")
			t.Setenv("NoDefaultCurrentDirectoryInExePath", "1")
			t.Setenv("DSH_HOME", dir)
			if err := os.MkdirAll(filepath.Dir(entry), 0o700); err != nil {
				t.Fatal(err)
			}
			for _, file := range []string{entry, node} {
				if err := os.WriteFile(file, nil, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			shimTarget := strings.ReplaceAll(lexicalEntry, "/", `\`)
			if err := os.WriteFile(shim, []byte(`"%dp0%\`+shimTarget+`" %*`), 0o600); err != nil {
				t.Fatal(err)
			}
			args := []string{"--model", "mock model", "--settings", `{"key":"mock % value"}`}
			want := []string{entry}
			if tc.node {
				want = []string{node, entry}
			}
			got, err := windowsInteractiveCommand(tc.provider, append([]string{shim}, args...))
			if expect := append(slices.Clone(want), args...); err != nil || !slices.Equal(got, expect) {
				t.Fatalf("launch = %q, err = %v, want %q", got, err, expect)
			}

			if runtime.GOOS == "windows" {
				spec, err := BuildInteractiveCommand(RunRequest{Provider: tc.provider}, true)
				if err != nil || len(spec.Command) < len(want) || !slices.Equal(spec.Command[:len(want)], want) {
					t.Fatalf("interactive command = %q, err = %v, want prefix %q", spec.Command, err, want)
				}
			}
		})
	}
}

func TestInteractiveWindowsCustomShim(t *testing.T) {
	dir := t.TempDir()
	shim := filepath.Join(dir, "codex.bat")
	installed := filepath.Join(dir, "node_modules", "@openai", "codex", "bin", "codex.js")
	if err := os.MkdirAll(filepath.Dir(installed), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installed, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shim, []byte(`"%dp0%\..\node_modules\@openai\codex\bin\codex.js" %*`), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := []string{shim, "--model", "mock-model"}
	got, err := windowsInteractiveCommand(ProviderCodex, cmd)
	if err != nil || !slices.Equal(got, cmd) {
		t.Fatalf("custom launch = %q, err = %v, want %q", got, err, cmd)
	}
}

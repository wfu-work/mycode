package process

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os/exec"
	"path/filepath"
	"unicode/utf16"
)

func ShellCommand(ctx context.Context, command string) *exec.Cmd {
	shell, err := exec.LookPath("pwsh.exe")
	if err != nil {
		shell = "powershell.exe"
	}
	// EncodedCommand preserves PowerShell quoting across Windows argv parsing.
	script := "$ProgressPreference = 'SilentlyContinue'\n[Console]::OutputEncoding = [System.Text.Encoding]::UTF8\n" + command
	var encoded []byte
	for _, unit := range utf16.Encode([]rune(script)) {
		encoded = binary.LittleEndian.AppendUint16(encoded, unit)
	}
	cmd := exec.CommandContext(ctx, shell, "-NoProfile", "-NonInteractive", "-OutputFormat", "Text", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded))
	HideConsoleWindow(cmd)
	return cmd
}

func ShellScript(ctx context.Context, path string) (*exec.Cmd, error) {
	sh, err := posixShell()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, sh, filepath.ToSlash(path))
	HideConsoleWindow(cmd)
	return cmd, nil
}

func posixShell() (string, error) {
	sh, lookupErr := exec.LookPath("sh.exe")
	if lookupErr == nil {
		return sh, nil
	}
	// The default Git for Windows installer puts Git's cmd directory on PATH.
	if git, err := exec.LookPath("git.exe"); err == nil {
		root := filepath.Dir(filepath.Dir(git))
		if sh, err := exec.LookPath(filepath.Join(root, "bin", "sh.exe")); err == nil {
			return sh, nil
		}
	}
	return "", fmt.Errorf("find sh.exe for POSIX setup script: %w", lookupErr)
}

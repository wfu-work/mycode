//go:build !windows

package process

import (
	"context"
	"os/exec"
)

func ShellCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "/bin/sh", "-c", command)
}

func ShellScript(ctx context.Context, path string) (*exec.Cmd, error) {
	return exec.CommandContext(ctx, "/bin/sh", path), nil
}

package git

import (
	"context"
	"os/exec"
	"syscall"
)

func backgroundCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	const detachedProcess = 0x00000008 // DETACHED_PROCESS

	cmd := exec.CommandContext(ctx, name, args...)
	// A GUI parent has no console to inherit, so Windows would allocate
	// a console window for each background command by default.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess}
	return cmd
}

//go:build unix && !darwin

package remote

import (
	"context"
	"os/exec"
	"syscall"
)

func (c *DesktopClient) launch(_ context.Context) error {
	return launchDetachedServe(c.executable, c.root, func(cmd *exec.Cmd) {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	})
}

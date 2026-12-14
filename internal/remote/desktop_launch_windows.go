//go:build windows

package remote

import (
	"context"
	"os/exec"
	"syscall"
)

const (
	winDetachedProcess       = 0x00000008
	winCreateNewProcessGroup = 0x00000200
	winCreateNoWindow        = 0x08000000
)

func (c *DesktopClient) launch(_ context.Context) error {
	return launchDetachedServe(c.executable, c.root, func(cmd *exec.Cmd) {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: winCreateNewProcessGroup | winDetachedProcess | winCreateNoWindow,
		}
	})
}

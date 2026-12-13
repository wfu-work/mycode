package process

import (
	"os/exec"
	"syscall"
)

// HideConsoleWindow gives the command a windowless console that its children can inherit.
func HideConsoleWindow(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000 // CREATE_NO_WINDOW

	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}

//go:build unix

package sidecar

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

type managedProc struct {
	*exec.Cmd
}

func wrapCmd(cmd *exec.Cmd) *managedProc {
	return &managedProc{Cmd: cmd}
}

func (p *managedProc) startGroup() error {
	p.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return p.Cmd.Start()
}

func (p *managedProc) terminateGroup() {
	if p == nil || p.Cmd == nil || p.Process == nil {
		return
	}
	_ = syscall.Kill(-p.Process.Pid, syscall.SIGTERM)
}

func (p *managedProc) killGroup() error {
	if p == nil || p.Cmd == nil || p.Process == nil {
		return os.ErrProcessDone
	}
	err := syscall.Kill(-p.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

func (p *managedProc) releaseGroup() {}

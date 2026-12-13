//go:build !unix && !windows

package sidecar

import (
	"os"
	"os/exec"
)

type managedProc struct {
	*exec.Cmd
}

func wrapCmd(cmd *exec.Cmd) *managedProc {
	return &managedProc{Cmd: cmd}
}

func (p *managedProc) startGroup() error {
	return p.Cmd.Start()
}

func (p *managedProc) terminateGroup() {
	if p == nil || p.Cmd == nil || p.Process == nil {
		return
	}
	_ = p.Process.Signal(os.Interrupt)
}

func (p *managedProc) killGroup() error {
	if p == nil || p.Cmd == nil || p.Process == nil {
		return os.ErrProcessDone
	}
	return p.Process.Kill()
}

func (p *managedProc) releaseGroup() {}

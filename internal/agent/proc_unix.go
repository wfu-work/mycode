//go:build unix

package agent

import (
	"errors"
	"os"
	"syscall"
)

type processGroup struct{}

func (p *agentProcess) startGroup() error {
	p.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return p.Cmd.Start()
}

func (p *agentProcess) terminate() bool {
	return p.Process.Signal(syscall.SIGTERM) == nil
}

func (p *agentProcess) kill() error {
	if p.Process == nil {
		return os.ErrProcessDone
	}
	err := syscall.Kill(-p.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

func (p *agentProcess) releaseGroup() {}

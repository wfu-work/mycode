package agent

import (
	"os/exec"

	"mycode/internal/process"
)

type agentProcess struct {
	*exec.Cmd
	group processGroup
}

func newAgentProcess(cmd *exec.Cmd) *agentProcess {
	process.HideConsoleWindow(cmd)
	return &agentProcess{Cmd: cmd}
}

func (p *agentProcess) Start() error {
	if p.Cancel != nil {
		p.Cancel = p.kill
	}
	return p.startGroup()
}

func (p *agentProcess) Wait() error {
	defer p.releaseGroup()
	return p.Cmd.Wait()
}

func (p *agentProcess) Run() error {
	if err := p.Start(); err != nil {
		return err
	}
	return p.Wait()
}

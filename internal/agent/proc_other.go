//go:build !unix && !windows

package agent

import "os"

type processGroup struct{}

func (p *agentProcess) startGroup() error { return p.Cmd.Start() }

func (p *agentProcess) terminate() bool { return false }

func (p *agentProcess) kill() error {
	if p.Process == nil {
		return os.ErrProcessDone
	}
	return p.Process.Kill()
}

func (p *agentProcess) releaseGroup() {}

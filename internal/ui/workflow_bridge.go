package mycodeui

import (
	"context"

	"mycode/internal/core"
)

var _ core.WorkflowBackend = (*desktopRemoteAdapter)(nil)

func (a *App) workflowService() *core.WorkflowService            { return a.ensureEngine().Workflows() }
func (d *desktopRemoteAdapter) Workflows() *core.WorkflowService { return d.app.workflowService() }

func (d *desktopRemoteAdapter) WorkflowTargets(ctx context.Context) (core.AgentService, core.WorkspaceService, error) {
	var agents core.AgentService
	var workspaces core.WorkspaceService
	a := d.app
	err := a.runOnUISync(ctx, false, func() {
		if a.closing.Load() || ctx.Err() != nil {
			return
		}
		a.syncEngineRepos()
		agents = a.agentService()
		workspaces = a.ensureEngine().Workspaces()
	})
	return agents, workspaces, err
}

func (m *Message) finishWorkflowTurn() {
	if m == nil || m.workflow == nil {
		return
	}
	m.workflow.Finish(m.outcome, m.Text, m.Usage, m.UsageSteps, false)
	m.workflow = nil
}

func (th *Thread) reportWorkflowProgress() {
	if m := th.runningMessage; m != nil && m.workflow != nil {
		m.workflow.Update(th.Status.Wire(), m.Usage, m.UsageSteps)
	}
}

package mycodeui

import (
	"mycode/internal/agent"
	"mycode/internal/core"
)

// The desktop can use a background worker instead of a local runner. Capture
// both the active provider registry and the host's local dispatch dependencies
// before handing request construction over to core.
func (a *App) agentService() core.AgentService {
	var agents core.AgentService
	if eng := a.engineIfInit(); eng != nil {
		agents = eng.Agents()
	}
	// Legacy embedded hosts can assign App fields before attaching Engine.
	if a != nil {
		if a.Registry != nil {
			agents = agents.WithRegistry(a.Registry)
		}
		if agents.Runner == nil {
			agents.Runner = a.Runner
		}
		if agents.HookServer == nil {
			agents.HookServer = a.HookServer
		}
	}
	if agents.Registry == nil {
		agents.Registry = agent.DefaultRegistry()
	}
	return agents
}

// Only immutable launch settings cross this boundary. Do not copy messages,
// attachments from earlier turns, live windows or terminal handles.
func (th *Thread) agentThread(workDir string) *core.Thread {
	return &core.Thread{
		ID: th.ID, Provider: string(th.Provider), WorktreePath: workDir,
		SessionID: th.SessionID, ModelID: th.ModelID, Effort: th.Effort,
		ServiceTier: th.ServiceTier, PermissionMode: th.Mode,
	}
}

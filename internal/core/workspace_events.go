package core

import (
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
)

// WorkspaceEvents is the only writer of host events. Both hosts use the same
// ring, sequence and event names. A zero-value dispatcher is safe before the
// embedded host exists. Only detached payloads may be published.
type WorkspaceEvents struct{ bus *EventBus }

func (e *Engine) Events() WorkspaceEvents {
	if e == nil {
		return WorkspaceEvents{}
	}
	return e.bus.Events()
}

func (b *EventBus) Events() WorkspaceEvents {
	return WorkspaceEvents{bus: b}
}

func (w WorkspaceEvents) Publish(kind string, payload any) {
	if w.bus != nil {
		w.bus.Publish(kind, payload)
	}
}

func (w WorkspaceEvents) Thread(kind, id string) {
	w.Publish(kind, map[string]string{"thread_id": id})
}

func (w WorkspaceEvents) QueueChanged(id string)     { w.Thread("thread.queue", id) }
func (w WorkspaceEvents) ThreadUpdated(id string)    { w.Thread("thread.updated", id) }
func (w WorkspaceEvents) QuestionResolved(id string) { w.Thread("question.resolved", id) }

// Preserve the workspace-v1 distinction between desktop refresh hints and
// standalone notifications containing a detached copy of the created object.
func (w WorkspaceEvents) ThreadCreated(id string, detail *Thread) {
	if detail == nil {
		w.Thread("thread.created", id)
		return
	}
	w.Publish("thread.created", *detail)
}

func (w WorkspaceEvents) MessageCreated(id string, detail *Message) {
	if detail == nil {
		w.Thread("message.created", id)
		return
	}
	w.Publish("message.added", map[string]any{"thread_id": id, "message": *detail})
}

func (w WorkspaceEvents) Status(id, status, snippet string) {
	w.Publish("thread.status", map[string]string{"thread_id": id, "status": status, "snippet": snippet})
}

// Detailed streams carry every payload. The desktop sends refresh hints for
// text instead. Only hints can be coalesced without losing message content.
func (w WorkspaceEvents) AgentChange(id string, kind agent.EventKind, payload any) {
	if w.bus == nil {
		return
	}
	var name string
	switch kind {
	case agent.EventText, agent.EventThinking, agent.EventToolUpdate:
		if payload == nil {
			if !w.bus.allowHint(id, time.Now()) {
				return
			}
			w.Thread("message.delta", id)
			return
		}
		name = "message.delta"
		if kind == agent.EventThinking {
			name = "message.thinking"
		} else if kind == agent.EventToolUpdate {
			name = "tool.updated"
		}
	case agent.EventApproval:
		name = "approval.requested"
	case agent.EventQuestions:
		name = "question.updated"
	case agent.EventToolStart:
		name = "tool.started"
	case agent.EventToolEnd:
		name = "tool.finished"
	case agent.EventPlan:
		name = "message.plan"
	case agent.EventError, agent.EventGoalFallback:
		name = "thread.error"
	case agent.EventSessionInfo, agent.EventStatus, agent.EventToolDiscard, agent.EventBackgroundTasks:
		name = "thread.updated"
	default:
		return
	}
	if payload != nil {
		w.Publish(name, payload)
		return
	}
	switch name {
	case "approval.requested", "question.updated", "thread.error":
		w.Thread(name, id)
	default:
		w.ThreadUpdated(id)
	}
}

func (b *EventBus) allowHint(id string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if id == "" || now.Sub(b.lastHint[id]) < 80*time.Millisecond {
		return false
	}
	if b.lastHint == nil {
		b.lastHint = make(map[string]time.Time)
	}
	b.lastHint[id] = now
	return true
}

func (w WorkspaceEvents) ForgetHints(id string) {
	if w.bus == nil {
		return
	}
	w.bus.mu.Lock()
	defer w.bus.mu.Unlock()
	if id == "" {
		w.bus.lastHint = nil
	} else {
		delete(w.bus.lastHint, id)
	}
}

// TurnReport is captured before the next prompt changes agent, model or
// session. Each completed run produces one terminal event and one plugin hook.
type TurnReport struct {
	WorkflowNode                                                                      bool
	ThreadID, RunID, SessionID, RepoID, RepoName, WorktreePath, Branch, Provider      string
	Status, Snippet, Reply, Title, Model, SidebarGroup, SourcePlugin, PersonaEntityID string
	Outcome                                                                           agent.TurnOutcome
}

func (w WorkspaceEvents) Finish(r TurnReport) {
	w.ForgetHints(r.ThreadID)
	data := map[string]string{"thread_id": r.ThreadID, "run_id": r.RunID, "status": r.Status, "snippet": r.Snippet, "outcome": string(r.Outcome)}
	// Fast nodes can finish before a phone fetches the workflow list. Scope
	// notification suppression to this turn, never the whole conversation.
	if r.WorkflowNode {
		data["source"] = "workflow"
	}
	w.Publish("thread.finished", data)
}

func (r TurnReport) Hook() plugin.HookRequest {
	return plugin.HookRequest{
		Stage: plugin.HookOnTurnCompleted, Outcome: string(r.Outcome), RepoID: r.RepoID, RepoName: r.RepoName, ThreadID: r.ThreadID,
		SessionID: r.SessionID, WorktreePath: r.WorktreePath, Branch: r.Branch, Provider: r.Provider,
		Meta: map[string]any{"status": r.Status, "reply": strings.TrimSpace(r.Reply), "title": r.Title, "model": r.Model,
			"sidebar_group": r.SidebarGroup, "source_plugin": r.SourcePlugin, "persona_entity_id": r.PersonaEntityID, "run_id": r.RunID},
	}
}

package mycodeui

import (
	"crypto/rand"
	"strings"
)

func cloneHandoffFiles(th *Thread) []*DiffFile {
	if !th.IsDemo {
		return nil
	}
	src := th.Files
	// Only demo threads lack an asynchronous refresh. They still need
	// independent editor state when shown side by side.
	out := make([]*DiffFile, 0, len(src))
	for _, f := range src {
		if f == nil {
			continue
		}
		if f.PanelDiff != nil && f.PanelDiff.Old != nil && f.PanelDiff.New != nil {
			out = append(out, newDiffFile(f.Name, f.Path, f.ChangeKind, f.PanelDiff.Old.String(), f.PanelDiff.New.String()))
		} else {
			out = append(out, &DiffFile{Name: f.Name, Path: f.Path, ChangeKind: f.ChangeKind, Added: f.Added, Deleted: f.Deleted})
		}
	}
	return out
}

func (h *handoffInput) matches(t *Thread) bool {
	return t != nil && t.ID == h.sourceID && t.Provider == h.from && len(t.Messages) == h.messages
}

func (a *App) canStartHandoff(t *Thread, h *handoffInput) bool {
	if h == nil || !h.matches(t) || t.history != nil || a.threadByID(t.ID) != t || h.target == t.Provider || !a.canSelectAgent(h.target) || a.isRemovingWorktree(t) {
		return false
	}
	for _, other := range a.Threads {
		if other != t && (!t.hasWorkspaceDir() || other.WorktreePath != t.WorktreePath) {
			continue
		}
		busy, _ := threadActiveRun(other)
		if other.AgentTerm != nil {
			select {
			case <-other.AgentTerm.Done():
			default:
				return false
			}
		}
		if busy || other.WorktreeCreating || other.Status != StatusReady || len(other.Queue) > 0 || other.cancelTUIStart != nil {
			return false
		}
	}
	return true
}

func (a *App) stageSwitch(tab *ChatTab, src *Thread, prov Provider, model, effort string) {
	h := a.makeHandoff(src, handoffContinue, prov, "", "", false)
	if tab.edit != nil || !a.canStartHandoff(src, h) {
		a.toast(a.t("handoff.busy"))
		return
	}
	h.model, h.effort = model, effort
	if prev := tab.pendingSwitch; prev != nil && prev.target == prov && prev.model == model {
		h.serviceTier = prev.serviceTier
	}
	tab.pendingSwitch = h
	a.closeModelPicker()
	a.markChat()
}

// The thread is MyCode's timeline. The CLI session and its capabilities belong
// only to the previous provider and cannot be resumed by the receiving one.
func (a *App) switchAgent(t *Thread, h *handoffInput) {
	a.discardGoalControls(t, true)
	t.resetAgentSession()
	t.Provider, t.ModelID, t.Effort = h.target, h.model, h.effort
	t.ModelLabel = a.composerModelLabel(h.target, h.model, h.effort, false)
	t.Mode = h.mode
	t.ServiceTier, t.ServiceTiers, t.CurrentTier = h.serviceTier, nil, ""
	t.ContextWindowID, t.ContextOptions = "", nil
}

func (t *Thread) resetAgentSession() {
	// A persistent ACP worker can retain the previous conversation even without a session ID.
	t.cacheGeneration = rand.Text()
	t.SessionID, t.SessionMode, t.ForkPending = "", "", false
	t.ContextUsed, t.ContextWindow = 0, 0
	t.AvailableCommands = nil
	t.goal, t.goalUnsupported, t.resumeOnQuota = nil, false, false
	t.pendingGoal = ""
	t.goalFallback = ""
	t.AgentTermCmd, t.AgentTermErr = "", ""
}

func (a *App) startHandoff(pane *ChatPane, src *Thread, h *handoffInput, text string) *Thread {
	if !a.canStartHandoff(src, h) || strings.TrimSpace(text) == "" {
		a.toast(a.t("handoff.busy"))
		return nil
	}
	target := a.handoffWorktreeToAgent(pane, src, h.target)
	target.HandoffSource = src.ID
	target.HandoffGoal = handoffClip(h.goal, 8000)
	if h.kind == handoffReview {
		target.Title = a.t("handoff.review") + " · " + src.displayTitle()
	}
	if h.kind == handoffVerify {
		target.Title = a.t("handoff.verify") + " · " + src.displayTitle()
	}
	target.Mode = h.mode
	a.dispatchQueuedMessage(a.activeTab(), target, QueuedMessage{Text: text, handoff: h})
	a.Sync()
	return target
}

func (a *App) returnHandoff(pane *ChatPane, t *Thread, text string) {
	src := a.threadByID(t.HandoffSource)
	if src == nil || strings.TrimSpace(text) == "" {
		return
	}
	// Prefer the existing tab so split-pane drafts and attachments survive.
	for _, p := range a.Panes {
		for _, tab := range p.Tabs {
			if tab.ThreadID == src.ID {
				pane = p
				break
			}
		}
	}
	a.openThreadInPane(pane, src.ID)
	tab := a.activeTab()
	if tab.ComposerInput != "" {
		tab.ComposerInput += "\n\n"
	}
	tab.ComposerInput += a.providerDisplayName(t.Provider) + "\n" + strings.TrimSpace(text)
	a.Sync()
}

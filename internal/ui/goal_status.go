package mycodeui

import (
	"time"

	"mycode/internal/agent"
)

func (t *Thread) goalSeconds(now time.Time) int64 {
	sec := t.goal.TimeUsedSeconds
	since := t.goalAt
	if t.StartedAt.After(since) {
		since = t.StartedAt
	}
	if t.goal.Status == "active" && t.RunHandle != nil && !since.IsZero() {
		sec += max(0, int64(now.Sub(since)/time.Second))
	}
	return sec
}

func (t *Thread) finishGoalTurn() {
	t.pendingGoal = ""
	if t.goal == nil || t.goal.Status != "active" || t.RunHandle == nil {
		return
	}
	snapshot := *t.goal
	snapshot.TimeUsedSeconds = t.goalSeconds(time.Now())
	t.goal = &snapshot
}

func goalStatusKey(provider Provider, status string) string {
	if provider == ProviderClaude && status == "complete" {
		return "goal.inferred"
	}
	return "goal." + status
}

func sameGoal(prev, next *agent.Goal) bool {
	return prev != nil && next != nil && prev.ID == next.ID && prev.Objective == next.Objective
}

func (a *App) applyGoalReport(t *Thread, msg *Message, ev agent.Event) {
	if ev.SessionID == "" || ev.SessionID != t.SessionID {
		return
	}
	failed := ev.Err != ""
	if failed != t.goalUnsupported {
		t.goalUnsupported = failed
		if a.canSyncSignals() {
			bumpSig(t.sessionRev)
		}
	}
	prev, next := t.goal, ev.Goal
	if next == nil && prev == nil || next != nil && prev != nil && *prev == *next {
		return
	}
	now := time.Now()
	same := sameGoal(prev, next)
	// Claude and OpenCode don't report elapsed time. Count only active turns.
	if same && next.TimeUsedSeconds == 0 && (t.Provider == ProviderClaude || t.Provider == ProviderOpenCode) {
		snapshot := *next
		snapshot.TimeUsedSeconds = t.goalSeconds(now)
		next = &snapshot
	}
	if !same || next.Status != "usageLimited" {
		t.resumeOnQuota = false
	}
	transition := !same || prev.Status != next.Status
	if transition {
		t.pendingGoal = ""
		// Ignore accounting revisions. A new objective invalidates all old
		// controls, a status change only invalidates pending pause/resume.
		a.discardGoalControls(t, !same)
		if !same || next.Status == "complete" {
			for _, pane := range a.Panes {
				if i := pane.threadTabIndex(t.ID); i >= 0 {
					pane.Tabs[i].goalExpanded = false
				}
			}
		}
	}
	t.goal, t.goalAt = next, now
	check := same && next.LastCheck != "" && next.Checks > prev.Checks
	// Accounting revisions don't affect the timeline. Rebuilding a whole
	// turn for each counter update can cancel unrelated pointer clicks.
	if !transition && !check {
		if a.canSyncSignals() {
			a.bumpThreadGoalRev(t)
		}
		return
	}
	// A session restore is a snapshot, not work performed in the current reply.
	if msg != nil && !failed {
		if prev != nil && transition {
			if next == nil {
				a.addStatusItem(msg, a.t("goal.none"), prev.Objective)
			} else {
				a.addStatusItem(msg, a.t(goalStatusKey(t.Provider, next.Status)), next.Objective)
			}
		}
		if check {
			a.addStatusItem(msg, a.tf("goal.checkNumber", map[string]any{"count": next.Checks}), next.LastCheck)
		}
	}
	a.syncAgentEvent(t, msg, agent.EventGoal)
	if !t.IsDemo {
		a.savePreferences()
	}
}

// Only an explicit, in-memory request can start a turn. Never carry it
// through a restart, a session switch, another turn or a change of provider.
func (a *App) resumeLimitedGoals(reading agent.Quota) {
	if !a.quota.tracked[ProviderCodex] || len(reading.Windows) == 0 || !a.CLIStatus[agent.ProviderCodex].Installed || a.Runner == nil {
		return
	}
	for _, window := range reading.Windows {
		if window.UsedPercent >= 100 {
			return
		}
	}
	for _, t := range a.Threads {
		if !t.resumeOnQuota || t.Provider != ProviderCodex || t.goal == nil || t.goal.Status != "usageLimited" {
			continue
		}
		t.resumeOnQuota = false
		if busy, _ := threadActiveRun(t); busy || t.IsDemo || t.Status != StatusReady || t.SessionID == "" || t.ForkPending || len(t.Queue) > 0 || a.isRemovingWorktree(t) {
			continue
		}
		a.dispatchPromptToThread(nil, t, "/goal resume", nil, nil)
		a.markChat()
	}
}

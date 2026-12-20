package mycodeui

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/i18n"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func cloneSavedTurnRecovery(src *config.SavedTurnRecovery) *config.SavedTurnRecovery {
	if src == nil {
		return nil
	}
	cp := *src
	cp.Images = slices.Clone(src.Images)
	cp.Files = slices.Clone(src.Files)
	return &cp
}

func (t *Thread) hasPendingRecovery() bool {
	if t == nil || t.IsDemo || len(t.Messages) == 0 {
		return false
	}
	for i := len(t.Messages) - 1; i >= 0; i-- {
		m := t.Messages[i]
		if m != nil && !m.IsUser && m.recovery != nil && !m.recovery.Pending && !m.ThinkingLive {
			return true
		}
	}
	return false
}

func (t *Thread) isReconciling() bool {
	if t == nil || t.IsDemo {
		return false
	}
	for i := len(t.Messages) - 1; i >= 0; i-- {
		m := t.Messages[i]
		if m != nil && m.reconciling {
			return true
		}
	}
	return false
}

// SetRestartRecoveryMode configures how MyCode handles sessions interrupted by
// an app exit/restart (0 = prompt with 1-click card, 1 = auto-resume max 1x, 2 = off).
func (a *App) SetRestartRecoveryMode(mode int) {
	mode = config.NormalizeRestartRecoveryMode(mode)
	if a.RestartRecoveryMode == mode {
		return
	}
	a.RestartRecoveryMode = mode
	a.SaveSettings()
	a.markSettings()
}

func (a *App) checkpointTurnStart(th *Thread, msg *Message, prompt string, images, files []string, startedAt time.Time) {
	if th == nil || msg == nil || th.IsDemo {
		return
	}
	autoCount := a.nextTurnAutoResumeCount
	a.nextTurnAutoResumeCount = 0
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	p := strings.TrimSpace(prompt)
	if p == "" {
		p = lastUserPrompt(th)
	}
	msg.recovery = &config.SavedTurnRecovery{
		Prompt:          p,
		Images:          slices.Clone(images),
		Files:           slices.Clone(files),
		SessionID:       strings.TrimSpace(th.SessionID),
		StartedAt:       startedAt,
		AutoResumeCount: autoCount,
		ManualOnly:      msg.workflow != nil,
		Pending:         true,
	}
}

func (a *App) checkpointInterruptedOnClose(th *Thread, msg *Message) {
	if th == nil || msg == nil || th.IsDemo {
		return
	}
	now := time.Now()
	if msg.recovery == nil {
		msg.recovery = &config.SavedTurnRecovery{
			Prompt:    lastUserPrompt(th),
			SessionID: strings.TrimSpace(th.SessionID),
			StartedAt: th.StartedAt,
		}
	}
	if strings.TrimSpace(msg.recovery.SessionID) == "" {
		msg.recovery.SessionID = strings.TrimSpace(th.SessionID)
	}
	if msg.recovery.StartedAt.IsZero() {
		msg.recovery.StartedAt = th.StartedAt
	}
	msg.recovery.Reason = "restart"
	msg.recovery.InterruptedAt = now
	msg.recovery.Pending = true
	if msg.outcome == "" {
		msg.outcome = agent.TurnInterrupted
	}
	if msg.WorkDuration == "" {
		msg.WorkDuration = formatElapsedSince(th.StartedAt)
	}
}

// RecoverInterruptedSessions scans persisted threads on startup for turns that
// were interrupted by an app exit/crash (outside the background daemon) and
// runs Layer 3 upstream transcript reconciliation followed by Layer 2 recovery.
func (a *App) RecoverInterruptedSessions() {
	for _, th := range a.Threads {
		if th == nil || th.IsDemo || th.background != nil || th.Status == StatusRunning {
			continue
		}
		for i := len(th.Messages) - 1; i >= 0; i-- {
			msg := th.Messages[i]
			if msg == nil || msg.IsUser || msg.backgroundRun != nil || msg.recovery == nil {
				continue
			}
			if msg.recovery.Pending {
				msg.recovery.Pending = false
				if msg.recovery.Reason == "" {
					msg.recovery.Reason = "restart"
				}
				if msg.recovery.InterruptedAt.IsZero() {
					msg.recovery.InterruptedAt = time.Now()
				}
				if msg.outcome == "" {
					msg.outcome = agent.TurnInterrupted
				}
				a.startInterruptedRecovery(th, msg)
			} else if config.NormalizeRestartRecoveryMode(a.RestartRecoveryMode) == config.RestartRecoveryOff {
				msg.recovery = nil
				a.saveReply(th, msg)
				a.syncThreadTurn(th)
			} else if strings.TrimSpace(msg.Text) == "" && strings.TrimSpace(firstNonEmptyStr(msg.recovery.SessionID, th.SessionID)) != "" {
				// Re-check upstream transcript once on next launch in case the provider
				// finished after the previous startup check.
				a.startInterruptedRecovery(th, msg)
			}
			break
		}
	}
}

func (a *App) handleBackgroundDaemonLost(th *Thread, msg *Message, run *backgroundRun) {
	if th == nil || msg == nil || th.IsDemo {
		return
	}
	if msg.recovery == nil {
		var prompt string
		var images, files []string
		var sid string
		if run != nil {
			prompt = strings.TrimSpace(run.request.Prompt)
			images = slices.Clone(run.request.Images)
			files = slices.Clone(run.request.Files)
			sid = strings.TrimSpace(run.request.SessionID)
		}
		if prompt == "" {
			prompt = lastUserPrompt(th)
		}
		if sid == "" {
			sid = strings.TrimSpace(th.SessionID)
		}
		msg.recovery = &config.SavedTurnRecovery{
			Prompt:    prompt,
			Images:    images,
			Files:     files,
			SessionID: sid,
			StartedAt: th.StartedAt,
		}
	}
	if strings.TrimSpace(msg.recovery.SessionID) == "" {
		msg.recovery.SessionID = strings.TrimSpace(th.SessionID)
	}
	msg.recovery.Pending = false
	msg.recovery.Reason = "daemon_lost"
	msg.recovery.InterruptedAt = time.Now()
	a.startInterruptedRecovery(th, msg)
}

func (a *App) startInterruptedRecovery(th *Thread, msg *Message) {
	if th == nil || msg == nil || msg.recovery == nil || th.IsDemo {
		return
	}
	sid := firstNonEmptyStr(msg.recovery.SessionID, th.SessionID)
	if sid != "" {
		msg.recovery.SessionID = sid
	}
	mode := config.NormalizeRestartRecoveryMode(a.RestartRecoveryMode)
	if mode == config.RestartRecoveryOff && sid == "" {
		msg.recovery = nil
		a.saveReply(th, msg)
		a.syncThreadTurn(th)
		return
	}

	reconcileFn := a.reconcileSessionFunc
	if reconcileFn == nil {
		reconcileFn = agent.ReconcileSession
	}
	canReconcile := sid != "" && (a.reconcileSessionFunc != nil ||
		th.Provider == ProviderClaude || th.Provider == ProviderCodex || th.Provider == ProviderAntigravity)

	if !canReconcile {
		a.applyRecoveryPolicy(th, msg)
		return
	}

	req := agent.ReconcileRequest{
		Provider:     agent.Provider(th.Provider),
		SessionID:    sid,
		WorktreePath: a.effectiveWorkDir(th),
		Prompt:       msg.recovery.Prompt,
		StartedAt:    msg.recovery.StartedAt,
	}
	msg.reconciling = true
	bumpSig(msg.activityRev)
	a.syncThreadTurn(th)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		res, ok := reconcileFn(ctx, req)
		a.runOnUI(func() {
			if a.closing.Load() || a.threadByID(th.ID) != th {
				return
			}
			msg.reconciling = false
			if msg.recovery == nil || th.Status == StatusRunning || msg.ThinkingLive {
				bumpSig(msg.activityRev)
				a.syncThreadTurn(th)
				return
			}
			if ok && res.Completed && strings.TrimSpace(res.ReplyText) != "" {
				a.applyReconciledCompletion(th, msg, res)
				return
			}
			a.applyRecoveryPolicy(th, msg)
		})
	}()
}

func (a *App) applyReconciledCompletion(th *Thread, msg *Message, res agent.ReconcileResult) {
	msg.Text = strings.TrimSpace(res.ReplyText)
	if res.WorkDuration != "" && msg.WorkDuration == "" {
		msg.WorkDuration = res.WorkDuration
	}
	if res.Usage != nil && (msg.Usage == nil || res.Usage.TotalTokens > msg.Usage.TotalTokens) {
		prevWin := 0
		if msg.Usage != nil {
			prevWin = msg.Usage.ContextWindow
		}
		if prevWin <= 0 {
			prevWin = th.ContextWindow
		}
		ctxWin := res.Usage.ContextWindow
		if ctxWin <= 0 {
			ctxWin = prevWin
		}
		msg.Usage = &MessageUsage{
			InputTokens:    res.Usage.InputTokens,
			OutputTokens:   res.Usage.OutputTokens,
			CachedTokens:   res.Usage.CachedTokens,
			ThinkingTokens: res.Usage.ThinkingTokens,
			TotalTokens:    res.Usage.TotalTokens,
			ContextUsed:    res.Usage.ContextUsed,
			ContextWindow:  ctxWin,
			CostUSD:        res.Usage.CostUSD,
		}
		if res.Usage.ContextUsed > 0 {
			th.ContextUsed = res.Usage.ContextUsed
		}
		if ctxWin > 0 {
			th.ContextWindow = ctxWin
		}
	}
	// Remove trailing synthetic interrupted status row if present.
	if msg.Tools != nil && len(msg.Tools.Items) > 0 {
		last := msg.Tools.Items[len(msg.Tools.Items)-1]
		if last != nil && last.Kind == "status" && last.Label == i18n.T(a.currentLocaleTag(), "reply.turnInterrupted") {
			msg.Tools.Items = msg.Tools.Items[:len(msg.Tools.Items)-1]
			updateToolGroupLabel(msg.Tools)
		}
	}
	msg.outcome = ""
	if msg.finishedAt.IsZero() {
		msg.finishedAt = a.sidebarNow()
	}
	msg.recovery = nil
	msg.ThinkingLive = false
	msg.syncSignals()
	bumpSig(msg.activityRev)
	a.markThreadUnreadAuto(th, false, false)
	a.syncDockBadge()
	a.saveReply(th, msg)
	a.syncThreadTurn(th)
	a.toast(a.tf("recovery.reconciledToast", map[string]any{"title": th.displayTitle()}))
	if a.NotifyComplete {
		a.notifyThreadCompleted(th, msg)
	}
}

func (a *App) applyRecoveryPolicy(th *Thread, msg *Message) {
	if th == nil || msg == nil || msg.recovery == nil {
		return
	}
	mode := config.NormalizeRestartRecoveryMode(a.RestartRecoveryMode)
	switch mode {
	case config.RestartRecoveryOff:
		msg.recovery = nil
		bumpSig(msg.activityRev)
		a.saveReply(th, msg)
		a.syncThreadTurn(th)
		return
	case config.RestartRecoveryAuto:
		if !msg.recovery.ManualOnly && msg.recovery.AutoResumeCount < 1 && a.canDispatchRecovery(th) {
			nextCount := msg.recovery.AutoResumeCount + 1
			msg.recovery.AutoResumeCount = nextCount
			a.resumeInterruptedTurnInternal(nil, nil, th, msg, true, nextCount)
			a.toast(a.tf("recovery.autoResumedToast", map[string]any{"title": th.displayTitle()}))
			return
		}
	}
	// Prompt mode (or auto-resume budget already used): show Recovery Card.
	bumpSig(msg.activityRev)
	a.syncDockBadge()
	a.saveReply(th, msg)
	a.syncThreadTurn(th)
}

func (a *App) canDispatchRecovery(th *Thread) bool {
	if th == nil || th.IsDemo || th.Status == StatusRunning || a.isRemovingWorktree(th) {
		return false
	}
	useBackground := a.BackgroundRuns && a.background.client != nil && a.PrefsPath != ""
	if a.Runner == nil && !useBackground {
		return false
	}
	return true
}

// ResumeInterruptedTurn continues or retries a restart-interrupted assistant
// turn from the inline Recovery Card.
func (a *App) ResumeInterruptedTurn(pane *ChatPane, tab *ChatTab, th *Thread, msg *Message, useSessionContext bool) {
	if pane != nil {
		a.focusPane(pane)
	}
	a.resumeInterruptedTurnInternal(pane, tab, th, msg, useSessionContext, 0)
}

func (a *App) resumeInterruptedTurnInternal(pane *ChatPane, tab *ChatTab, th *Thread, msg *Message, useSessionContext bool, carryAutoCount int) {
	if th == nil || msg == nil || msg.recovery == nil {
		return
	}
	if !a.canDispatchRecovery(th) {
		return
	}
	rec := cloneSavedTurnRecovery(msg.recovery)
	sid := firstNonEmptyStr(th.SessionID, rec.SessionID)
	hasContext := useSessionContext && sid != ""

	var prompt string
	var images, files []string
	if hasContext {
		th.SessionID = sid
		prompt = a.t("recovery.continuePrompt")
	} else {
		prompt = strings.TrimSpace(rec.Prompt)
		if prompt == "" {
			prompt = lastUserPrompt(th)
		}
		if prompt == "" {
			prompt = a.t("recovery.continuePrompt")
		}
		for _, p := range rec.Images {
			if _, err := os.Stat(p); err == nil {
				images = append(images, p)
			}
		}
		for _, p := range rec.Files {
			if _, err := os.Stat(p); err == nil {
				files = append(files, p)
			}
		}
	}

	th.dirtyMessage(msg)
	msg.recovery = nil
	msg.reconciling = false
	bumpSig(msg.activityRev)

	userMsg := &Message{
		ID:     a.nextID("msg-u"),
		IsUser: true,
		Text:   prompt,
		SentAt: a.sidebarNow(),
	}
	reply := &Message{
		execution:    core.NewExecution(userMsg.ID, string(th.Provider), th.ModelID, th.ModelLabel, executionID(th, msg)),
		ID:           a.nextID("msg-a"),
		ThinkingLive: true,
	}
	th.Messages = append(th.Messages, userMsg, reply)
	if tab != nil {
		tab.ForceScrollBottom = true
	} else {
		for _, p := range a.Panes {
			for _, pt := range p.Tabs {
				if pt.ThreadID == th.ID {
					pt.ForceScrollBottom = true
				}
			}
		}
	}
	a.nextTurnAutoResumeCount = carryAutoCount
	a.events().MessageCreated(th.ID, nil)
	a.launchAgentTurnWithImages(th, reply, prompt, images, files)
	a.syncThreadTurn(th)
	a.Sync()
}

// DismissInterruptedRecovery clears the interrupted recovery checkpoint for msg
// and removes the interruption indicator from the thread header.
func (a *App) DismissInterruptedRecovery(th *Thread, msg *Message) {
	if th == nil || msg == nil || msg.recovery == nil {
		return
	}
	msg.recovery = nil
	msg.reconciling = false
	bumpSig(msg.activityRev)
	a.syncDockBadge()
	a.saveReply(th, msg)
	a.syncThreadTurn(th)
	a.Sync()
}

func (a *App) renderRecoveryCard(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, m *Message) {
	if t == nil || m == nil || m.ThinkingLive || m.recovery == nil || m.recovery.Pending {
		return
	}
	rec := m.recovery
	sid := firstNonEmptyStr(t.SessionID, rec.SessionID)
	hasContext := sid != ""
	hasOrigPrompt := strings.TrimSpace(rec.Prompt) != ""

	components.NoticeCard(pal, "rec-card-"+m.ID, components.NoticeWarning, func() {
		if m.reconciling {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Spinner().Style(s.FontSize(12), s.TextColor(pal.Warning), s.NoShrink(true))
				ui.Text(a.t("recovery.checkingUpstream")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary))
			})
			return
		}

		// Header row: warning icon + title + context preserved pill.
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Icon(icons.alertCircle).Style(s.FontSize(14), s.TextColor(pal.Warning), s.NoShrink(true))
			titleKey := "recovery.cardTitleRestart"
			if rec.Reason == "daemon_lost" {
				titleKey = "recovery.cardTitleDaemonLost"
			}
			ui.Text(a.t(titleKey)).Style(s.FontSize(12.5), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text))
			ui.Spacer()
			if hasContext {
				components.StatusPill(pal.SuccessBg, pal.Success, icons.check, false, a.t("recovery.contextPreserved"))
			}
		})

		// Subtitle describing recovery behavior and any work completed before interruption.
		descKey := "recovery.cardDescRestartFresh"
		if hasContext {
			descKey = "recovery.cardDescWithContext"
		}
		desc := a.t(descKey)
		if m.WorkDuration != "" {
			desc = a.tf("recovery.cardWorkedPrefix", map[string]any{"duration": m.WorkDuration}) + " " + desc
		}
		ui.Text(desc).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))

		// Action row: Continue | Retry from scratch (optional) | Dismiss.
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Padding(2, 0, 0, 0)).Children(func() {
			continueLabel := a.t("recovery.continueAction")
			if !hasContext {
				continueLabel = a.t("recovery.resendAction")
			}
			components.PrimaryButton(pal, continueLabel, icons.arrowRight).
				Key("rec-continue-" + m.ID).
				OnClick(func() {
					a.ResumeInterruptedTurn(pane, tab, t, m, hasContext)
				})

			if hasContext && hasOrigPrompt {
				components.SecondaryButton(pal, a.t("recovery.retryFromScratch"), icons.refresh).
					Key("rec-retry-" + m.ID).
					OnClick(func() {
						a.ResumeInterruptedTurn(pane, tab, t, m, false)
					})
			}

			components.GhostButton(pal, a.t("recovery.dismissAction"), nil, pal.TextMuted, false).
				Key("rec-dismiss-" + m.ID).
				OnClick(func() {
					a.DismissInterruptedRecovery(t, m)
				})
		})
	})
}

func formatElapsedSeconds(sec int) string {
	sec = max(1, sec)
	if sec >= 3600 {
		h := sec / 3600
		m := (sec % 3600) / 60
		s := sec % 60
		return fmt.Sprintf("%dh %dm %ds", h, m, s)
	}
	if sec >= 60 {
		return fmt.Sprintf("%dm %ds", sec/60, sec%60)
	}
	return fmt.Sprintf("%ds", sec)
}

func formatElapsedDuration(d time.Duration) string {
	return formatElapsedSeconds(int(d / time.Second))
}

func formatElapsedSince(start time.Time) string {
	if start.IsZero() {
		return ""
	}
	return formatElapsedDuration(time.Since(start))
}

package mycodeui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core"
	"mycode/internal/i18n"
)

func threadActiveRun(t *Thread) (busy bool, liveMsg *Message) {
	if t == nil {
		return false, nil
	}
	for i := len(t.Messages) - 1; i >= 0; i-- {
		if t.Messages[i].ThinkingLive {
			liveMsg = t.Messages[i]
			break
		}
	}
	return t.RunHandle != nil || liveMsg != nil, liveMsg
}

func formatPromptDisplay(text string, refs []string) string {
	displayText := strings.TrimSpace(text)
	if len(refs) == 0 {
		return displayText
	}
	tags := make([]string, 0, len(refs))
	for _, r := range refs {
		if strings.TrimSpace(r) != "" {
			tags = append(tags, "@"+strings.TrimSpace(r))
		}
	}
	if len(tags) == 0 {
		return displayText
	}
	if displayText != "" {
		return strings.Join(tags, " ") + " " + displayText
	}
	return strings.Join(tags, " ")
}

func (a *App) sendMessageInTab(pane *ChatPane, tab *ChatTab) {
	a.sendMessageAttempt(pane, tab, "")
}

func (a *App) sendMessageAttempt(pane *ChatPane, tab *ChatTab, retryOf string) {
	if tab != nil && a.isVoiceActiveForTab(tab.ID) {
		a.commitVoiceSessionNow()
	}
	tab.slashMenuForced = false
	text := strings.TrimSpace(tab.ComposerInput)
	atts := cloneAttachments(tab.Attachments)
	refs := append([]string(nil), tab.QuotedRefs...)
	mentions := append([]AttachedMention(nil), tab.MentionChips...)
	if text == "" && len(atts) == 0 && len(mentions) == 0 {
		return
	}
	a.focusPane(pane)
	t := a.threadByID(tab.ThreadID)
	if handled, rewritten := a.tryInvokePluginComposerCommand(tab, t, text); handled {
		a.Sync()
		return
	} else {
		text = rewritten
	}
	if h := tab.pendingSwitch; h != nil {
		if !a.canStartHandoff(t, h) {
			a.toast(a.t("handoff.busy"))
			return
		}
		tab.pendingSwitch = nil
		tab.ComposerInput, tab.QuotedRefs, tab.MentionChips, tab.Attachments = "", nil, nil, nil
		a.switchAgent(t, h)
		a.dispatchQueuedMessage(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, MentionChips: mentions, Attachments: atts, handoff: h})
		a.Sync()
		return
	}
	if t == nil || a.isRemovingWorktree(t) || !a.checkAgentCLI(t.Provider) {
		return
	}
	goalCommand := agent.IsGoalCommand(agent.Provider(t.Provider), text)
	if goalCommand {
		if len(atts) > 0 || len(refs) > 0 {
			a.toast(a.t("goal.textOnly"))
			return
		}
		// Claude reports terminal-only commands after reading its first prompt.
		if t.Provider == ProviderClaude && t.AvailableCommands != nil && !t.supportsGoal() {
			a.toast(a.t("goal.tuiOnly"))
			return
		}
	}
	a.setThreadUnread(t, false)
	if tab.edit != nil {
		a.sendMessageEdit(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, MentionChips: mentions, Attachments: atts})
		return
	}
	tab.ComposerInput = ""
	tab.QuotedRefs = nil
	tab.MentionChips = nil
	tab.Attachments = nil
	if goalCommand && t.Provider == ProviderCodex {
		a.sendGoalCommand(tab, t, text)
		return
	}
	if len(mentions) > 0 || retryOf != "" {
		a.dispatchQueuedMessage(tab, t, QueuedMessage{retryOf: retryOf, Text: text, QuotedRefs: refs, MentionChips: mentions, Attachments: atts})
		return
	}
	a.sendOrQueuePrompt(tab, t, text, refs, atts)
}

func (a *App) sendOrQueuePrompt(tab *ChatTab, t *Thread, text string, refs []string, atts []Attachment) {
	if busy, _ := threadActiveRun(t); busy {
		if t.monitoringTasks() && a.continueWithTasks(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts}) {
			return
		}
		if t.goalActionPending(t.goalControlKey(text)) {
			return
		}
		a.enqueueMessage(t, QueuedMessage{
			ID:          a.nextID("qm"),
			Text:        text,
			QuotedRefs:  refs,
			Attachments: atts,
		})
		a.toast(a.tf("toast.queuedMessage", map[string]any{"pos": len(t.Queue)}))
		return
	}
	a.dispatchPromptToThread(tab, t, text, refs, atts)
}

func (a *App) enqueueMessage(t *Thread, msg QueuedMessage) {
	t.Queue = append(t.Queue, msg)
	a.publishQueue(t)
}

func (a *App) publishQueue(t *Thread) {
	if !t.IsDemo {
		a.saveThreadAfter(t, nil)
	}
	a.events().QueueChanged(t.ID)
}

// steerMessageInTab interrupts the active turn on tab's thread (when busy) and
// immediately sends the composer draft as the next turn.
func (a *App) steerMessageInTab(pane *ChatPane, tab *ChatTab) {
	t := a.threadByID(tab.ThreadID)
	if tab.pendingSwitch != nil || tab.edit != nil || t != nil && agent.IsGoalCommand(agent.Provider(t.Provider), tab.ComposerInput) {
		a.sendMessageInTab(pane, tab)
		return
	}
	c := a.uiCtx
	text := strings.TrimSpace(tab.ComposerInput)
	atts := cloneAttachments(tab.Attachments)
	refs := append([]string(nil), tab.QuotedRefs...)
	if text == "" && len(atts) == 0 {
		return
	}
	a.focusPane(pane)
	if t == nil || a.isRemovingWorktree(t) || !a.checkAgentCLI(t.Provider) {
		return
	}
	a.setThreadUnread(t, false)
	tab.slashMenuForced = false
	tab.ComposerInput = ""
	tab.QuotedRefs = nil
	tab.Attachments = nil

	if busy, liveMsg := threadActiveRun(t); busy {
		prompt := QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts}
		if t.background != nil {
			a.steerBackgroundRun(t, prompt)
			return
		}
		if a.trySteerActiveRun(tab, t, liveMsg, prompt) {
			return
		}
		a.cancelActiveTurnForSteer(t, liveMsg)
		if c != nil {
			c.Toast(a.t("toast.steeredMessage"))
		}
	}
	a.dispatchPromptToThread(tab, t, text, refs, atts)
}

func (a *App) steerQueuedMessage(pane *ChatPane, tab *ChatTab, t *Thread, idx int) bool {
	c := a.uiCtx
	if t == nil || idx < 0 || idx >= len(t.Queue) || !a.checkAgentCLI(t.Provider) {
		return false
	}
	if pane != nil {
		a.focusPane(pane)
	}
	a.setThreadUnread(t, false)
	qm := t.Queue[idx]
	if err := queueSendError(t, qm); err != nil {
		a.toast(a.t("chat.queueReview"))
		return false
	}
	busy, liveMsg := threadActiveRun(t)
	if busy && agent.IsGoalCommand(agent.Provider(t.Provider), qm.Text) {
		return false
	}
	t.Queue = slices.Delete(t.Queue, idx, idx+1)
	a.publishQueue(t)
	if busy {
		if t.background != nil {
			a.steerBackgroundRun(t, qm)
			return true
		}
		if (qm.PermissionMode == "" || qm.PermissionMode == t.Mode) && a.trySteerActiveRun(tab, t, liveMsg, qm) {
			return true
		}
		a.cancelActiveTurnForSteer(t, liveMsg)
		if c != nil {
			c.Toast(a.t("toast.steeredMessage"))
		}
	}
	a.dispatchQueuedMessage(tab, t, qm)
	return true
}

func (a *App) moveQueuedMessage(t *Thread, from, to int) {
	if t == nil || from < 0 || from >= len(t.Queue) || to < 0 || to >= len(t.Queue) || from == to {
		return
	}
	qm := t.Queue[from]
	if from < to {
		copy(t.Queue[from:to], t.Queue[from+1:to+1])
	} else {
		copy(t.Queue[to+1:from+1], t.Queue[to:from])
	}
	t.Queue[to] = qm
	a.publishQueue(t)
}

func (a *App) promoteQueuedMessage(t *Thread, idx int) {
	a.moveQueuedMessage(t, idx, 0)
}

func (a *App) editQueuedMessage(tab *ChatTab, t *Thread, idx int) {
	if tab == nil || tab.edit != nil || t == nil || idx < 0 || idx >= len(t.Queue) {
		return
	}
	qm := t.Queue[idx]
	t.Queue = slices.Delete(t.Queue, idx, idx+1)
	a.publishQueue(t)
	tab.ComposerInput = qm.Text
	tab.QuotedRefs = append([]string(nil), qm.QuotedRefs...)
	tab.Attachments = cloneAttachments(qm.Attachments)
	a.Sync()
}

func (a *App) removeQueuedMessage(t *Thread, idx int) {
	if t == nil || idx < 0 || idx >= len(t.Queue) {
		return
	}
	t.Queue = slices.Delete(t.Queue, idx, idx+1)
	a.publishQueue(t)
}

func (a *App) maybeDispatchHeadIfReady(pane *ChatPane, tab *ChatTab, t *Thread) bool {
	if t == nil || len(t.Queue) == 0 || a.isRemovingWorktree(t) {
		return false
	}
	s := t.taskState()
	if s.Active || s.Approval || s.Question || t.Status == StatusWaiting {
		return false
	}
	head := t.Queue[0]
	if head.paused || head.needsContext {
		return false
	}
	if !a.checkAgentCLI(t.Provider) {
		return false
	}
	if pane != nil {
		a.focusPane(pane)
	}
	a.setThreadUnread(t, false)
	t.Queue = t.Queue[1:]
	a.publishQueue(t)
	a.dispatchQueuedMessage(tab, t, head)
	return true
}

// resumeQueuedMessage clears the paused gate on a single queued draft (when its
// context is intact). If the thread is idle and the queue head is now ready, it
// dispatches immediately; if a turn is active, it will auto-advance when done.
func (a *App) resumeQueuedMessage(pane *ChatPane, tab *ChatTab, t *Thread, idx int) bool {
	if t == nil || idx < 0 || idx >= len(t.Queue) {
		return false
	}
	qm := &t.Queue[idx]
	if !qm.paused || qm.needsContext {
		return false
	}
	qm.paused = false
	a.publishQueue(t)
	a.maybeDispatchHeadIfReady(pane, tab, t)
	a.markChat()
	return true
}

// resumeQueue clears the paused gate on all resumable (non-needsContext) drafts
// in the thread's queue. When idle, it starts the first ready item immediately;
// when busy, it notifies the user that queued items will auto-run after completion.
func (a *App) resumeQueue(pane *ChatPane, tab *ChatTab, t *Thread) int {
	if t == nil || len(t.Queue) == 0 {
		return 0
	}
	resumed := 0
	for i := range t.Queue {
		if t.Queue[i].paused && !t.Queue[i].needsContext {
			t.Queue[i].paused = false
			resumed++
		}
	}
	if resumed == 0 {
		return 0
	}
	a.publishQueue(t)
	if !a.maybeDispatchHeadIfReady(pane, tab, t) {
		if busy, _ := threadActiveRun(t); busy {
			a.toast(a.t("chat.queueResumedToast"))
		}
	}
	a.markChat()
	return resumed
}

func (a *App) trySteerActiveRun(tab *ChatTab, t *Thread, liveMsg *Message, prompt QueuedMessage) bool {
	// A workflow owns one answer and one run ID. Manual text must not
	// become part of the result forwarded to another agent.
	if t == nil || t.IsDemo || t.RunHandle == nil || (t.runningMessage != nil && t.runningMessage.workflow != nil) || !t.RunHandle.CanSteer() {
		return false
	}
	text := strings.TrimSpace(prompt.Text)
	atts := cloneAttachments(prompt.Attachments)
	if text == "" && len(atts) == 0 {
		return false
	}
	displayText := formatPromptDisplay(text, prompt.QuotedRefs)
	agentPrompt, imagePaths := buildAgentPromptWithAttachments(displayText, atts)
	expectedHandle := t.RunHandle
	monitoring := t.monitoringTasks()

	applySteered := func() {
		if a.threadByID(t.ID) != t {
			return
		}
		id := prompt.ID
		if id == "" {
			id = a.nextID("msg-u")
		}
		userMessage := &Message{
			ID:          id,
			IsUser:      true,
			Text:        displayText,
			SentAt:      a.sidebarNow(),
			Attachments: atts,
		}
		if t.RunHandle == expectedHandle {
			if t.runningMessage != nil {
				liveMsg = t.runningMessage
			}
			if liveMsg != nil {
				liveMsg.finishStream()
				liveMsg.finishedAt = userMessage.SentAt
			}
			nextReply := &Message{
				ID:           a.nextID("msg-a"),
				execution:    core.NewExecution(id, string(t.Provider), t.ModelID, t.ModelLabel, prompt.retryOf),
				startedAt:    userMessage.SentAt,
				ThinkingLive: true,
			}
			t.Messages = append(t.Messages, userMessage, nextReply)
			t.runningMessage = nextReply
			t.Status = StatusRunning
		} else if idx := slices.Index(t.Messages, liveMsg); idx >= 0 {
			// The CLI accepted the request before the turn ended. Record it next to the
			// original reply without starting a second, unowned assistant response.
			t.savePrefix = min(t.savePrefix, idx)
			t.Messages = slices.Insert(t.Messages, idx+1, userMessage)
		}
		t.TerminalLogs = append(t.TerminalLogs, fmt.Sprintf("↯ steered active session: %q", agentPrompt))
		if tab != nil {
			tab.ForceScrollBottom = true
		}
		a.saveReply(t, liveMsg)
		a.events().MessageCreated(t.ID, nil)
		if a.uiCtx != nil && prompt.asyncAnswer == nil {
			a.uiCtx.Toast(a.t("toast.steeredMessage"))
		}
		a.Sync()
	}

	// Never block the desktop UI frame on a stdio RPC round-trip; run Steer off
	// the UI thread when a live window is attached and fall back cleanly if the
	// server rejects or the turn ends before Steer arrives.
	if a.Win != nil {
		go func() {
			ok := expectedHandle.Steer(agentPrompt, imagePaths)
			a.runOnUI(func() {
				if a.threadByID(t.ID) != t {
					return
				}
				if ok {
					applySteered()
					return
				}
				// An async answer may race the end of a turn. Never interrupt
				// ongoing work just to deliver it.
				if monitoring && t.RunHandle == expectedHandle {
					if prompt.ID == "" {
						prompt.ID = a.nextID("qm")
					}
					a.enqueueMessage(t, prompt)
					return
				}
				if prompt.asyncAnswer != nil {
					a.sendOrQueuePrompt(tab, t, text, prompt.QuotedRefs, atts)
					return
				}
				if busy, curLive := threadActiveRun(t); busy {
					if t.RunHandle != expectedHandle {
						if prompt.ID == "" {
							prompt.ID = a.nextID("qm")
						}
						t.Queue = slices.Insert(t.Queue, 0, prompt)
						a.publishQueue(t)
						a.markChat()
						return
					}
					a.cancelActiveTurnForSteer(t, curLive)
				}
				if a.uiCtx != nil {
					a.uiCtx.Toast(a.t("toast.steeredMessage"))
				}
				a.dispatchQueuedMessage(tab, t, prompt)
				a.Sync()
			})
		}()
		return true
	}

	if !expectedHandle.Steer(agentPrompt, imagePaths) {
		return false
	}
	applySteered()
	return true
}

func (a *App) cancelActiveTurnForSteer(t *Thread, liveMsg *Message) {
	if t == nil {
		return
	}
	if t.runningMessage != nil {
		liveMsg = t.runningMessage
	}
	t.cancelTurn()
	if liveMsg != nil {
		liveMsg.outcome = agent.TurnCancelled
		liveMsg.finishStream()
	}
	t.Status = StatusReady
	a.reportTurn(t, liveMsg)
	t.TerminalLogs = append(t.TerminalLogs, "↯ interrupted by steered prompt")
}

func (a *App) dispatchPromptToThread(tab *ChatTab, t *Thread, text string, refs []string, atts []Attachment) {
	a.dispatchQueuedMessage(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts})
}

func (a *App) dispatchQueuedMessage(tab *ChatTab, t *Thread, msg QueuedMessage) {
	c := a.uiCtx
	if t == nil {
		return
	}
	if a.isRemovingWorktree(t) {
		a.toast(a.t("confirm.worktreeBusy"))
		return
	}
	text := strings.TrimSpace(msg.Text)
	atts := cloneAttachments(msg.Attachments)
	if text == "" && len(atts) == 0 {
		return
	}

	if msg.PermissionMode != "" {
		t.Mode = msg.PermissionMode
	}
	displayRefs := append([]string(nil), msg.QuotedRefs...)
	for _, mc := range msg.MentionChips {
		if mc.Token != "" {
			displayRefs = append(displayRefs, mc.Token)
		}
	}
	displayText := formatPromptDisplay(text, displayRefs)
	agentPrompt, imagePaths, filePaths := buildAgentPromptWithFiles(displayText, atts)
	if ctxBlocks := formatMentionContextBlocks(msg.MentionChips); ctxBlocks != "" {
		agentPrompt = ctxBlocks + agentPrompt
	}

	// Upgrade a standalone worktree's placeholder branch title to the user's first prompt.
	if len(t.Messages) == 0 {
		curTitle := strings.TrimSpace(t.Title)
		if curTitle == "" || strings.EqualFold(curTitle, t.Branch) || strings.EqualFold(curTitle, t.shortBranch()) {
			titleSrc := text
			if titleSrc == "" && len(atts) > 0 {
				titleSrc = atts[0].Name
			}
			t.Title = promptTitle(titleSrc)
		}
	}

	if msg.ID == "" {
		msg.ID = a.nextID("msg-u")
	}
	user := &Message{
		ID:          msg.ID,
		IsUser:      true,
		Text:        displayText,
		SentAt:      a.sidebarNow(),
		Attachments: atts,
	}
	if h := msg.handoff; h != nil {
		// Retries reuse the generated caption but must not repeat the switch marker.
		user.autoHandoff = h.autoNote
		if len(t.Messages) == 0 || h.sourceID == t.ID && h.messages == len(t.Messages) {
			user.HandoffFrom = h.from
			user.HandoffTo = h.target
		}
	}
	t.Messages = append(t.Messages, user)
	t.LastActiveAt = time.Now()
	a.markSidebar()
	if tab != nil {
		tab.ForceScrollBottom = true
	} else {
		for _, p := range a.Panes {
			for _, pt := range p.Tabs {
				if pt.ThreadID == t.ID {
					pt.ForceScrollBottom = true
				}
			}
		}
	}

	if a.Runner != nil && !t.IsDemo {
		reply := &Message{
			workflow:     msg.workflow,
			handoff:      msg.handoff,
			execution:    core.NewExecution(user.ID, string(t.Provider), t.ModelID, t.ModelLabel, msg.retryOf),
			ID:           a.nextID("msg-a"),
			ThinkingLive: true,
		}
		t.Messages = append(t.Messages, reply)
		a.events().MessageCreated(t.ID, nil)
		msg.workflow.Begin(user.ID)
		a.launchAgentTurnWithImages(t, reply, agentPrompt, imagePaths, filePaths)
		return
	}

	t.TerminalLogs = append(t.TerminalLogs, fmt.Sprintf("$ %s %q", t.Provider, text))
	targetFile := "main.go"
	if len(t.Files) > 0 {
		targetFile = t.Files[0].Name
		t.Files[0].Added += 3
	}
	tgID := a.nextID("tg")
	replyText := i18n.Tf(a.currentLocaleTag(), "reply.updatedFile", map[string]any{"file": targetFile})
	if c != nil {
		replyText = a.tf("reply.updatedFile", map[string]any{"file": targetFile})
	}

	t.Messages = append(t.Messages, &Message{
		ID: a.nextID("msg-a"),
		Reasoning: &ReasoningBlock{
			ID:       a.nextID("rs"),
			Duration: "2s",
			Steps: []string{
				"分析补充指令：" + text,
				"更新 " + targetFile + " 并复跑当前 worktree 测试。",
			},
		},
		Text: replyText,
		Tools: &ToolCallGroup{
			ID:    tgID,
			Label: "Used 2 tools",
			Open:  false,
			Items: []*ToolCallItem{
				{ID: tgID + "-1", Kind: "edit", Label: "Edited " + targetFile, Meta: "0.8s", Detail: "Applied follow-up changes in worktree."},
				{ID: tgID + "-2", Kind: "file", Label: "Verified tests in worktree", Meta: "1.1s", Detail: "All checks passed."},
			},
		},
	})
	t.Status = StatusReady
	t.TerminalLogs = append(t.TerminalLogs, "✓ Updated "+targetFile+" and verified tests.")
}

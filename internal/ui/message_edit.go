package mycodeui

import (
	"slices"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type messageEdit struct {
	target       *Message
	messageCount int
	draft        QueuedMessage
}

func (a *App) editableMessage(tab *ChatTab, t *Thread) *Message {
	if t == nil || t.Status != StatusReady || t.WorktreeCreating || a.isRemovingWorktree(t) ||
		tab.pendingSwitch != nil || len(t.Queue) != 0 || t.cancelTUIStart != nil || t.AgentTerm != nil {
		return nil
	}
	if busy, _ := threadActiveRun(t); busy {
		return nil
	}
	for _, m := range slices.Backward(t.Messages) {
		if m.IsUser {
			if strings.TrimSpace(m.Text) == "" && len(m.Attachments) == 0 {
				return nil
			}
			return m
		}
	}
	return nil
}

func (a *App) beginMessageEdit(pane *ChatPane, tab *ChatTab, t *Thread, m *Message) bool {
	if m == nil || tab.edit != nil || a.editableMessage(tab, t) != m {
		return false
	}
	a.focusPane(pane)
	tab.edit = &messageEdit{
		target:       m,
		messageCount: len(t.Messages),
		draft:        QueuedMessage{Text: tab.ComposerInput, QuotedRefs: tab.QuotedRefs, Attachments: tab.Attachments},
	}
	tab.ComposerInput, tab.QuotedRefs, tab.Attachments = m.Text, nil, cloneAttachments(m.Attachments)
	a.markChat()
	return true
}

func (a *App) finishMessageEdit(tab *ChatTab) {
	draft := tab.edit.draft
	tab.edit = nil
	tab.ComposerInput, tab.QuotedRefs, tab.Attachments = draft.Text, draft.QuotedRefs, draft.Attachments
	a.markChat()
}

func (a *App) sendMessageEdit(tab *ChatTab, t *Thread, msg QueuedMessage) {
	// Another pane or a remote client can advance this thread while the draft is open.
	target := tab.edit.target
	if len(t.Messages) != tab.edit.messageCount || a.editableMessage(tab, t) != target {
		a.toast(a.t("chat.editUnavailable"))
		return
	}
	index := slices.Index(t.Messages, target)
	t.Messages = t.Messages[:index]
	// Resuming the original session would silently give the agent both requests.
	msg.handoff = a.editHistory(t, target, msg.Text)
	t.resetAgentSession()
	a.finishMessageEdit(tab)
	a.dispatchQueuedMessage(tab, t, msg)
}

func (a *App) editHistory(t *Thread, target *Message, text string) *handoffInput {
	// Preserve the switch marker, but never retransmit another agent's history.
	if target.HandoffFrom != "" {
		return &handoffInput{sourceID: t.ID, messages: len(t.Messages), from: target.HandoffFrom, target: target.HandoffTo}
	}
	// A prefix would turn a slash command into an ordinary prompt.
	if command, _ := agent.SplitSlashCommand(text); command != "" || len(t.Messages) == 0 {
		return nil
	}
	start := 0
	for i, m := range slices.Backward(t.Messages) {
		if m.HandoffFrom != "" {
			start = i
			break
		}
	}
	history := handoffExcerpt(&Thread{Messages: t.Messages[start:]}, handoffBudget)
	return &handoffInput{context: "[MyCode] " + a.t("handoff.reference") + "\n" + history + "\n[/MyCode]\n\n"}
}

func (a *App) renderUserActions(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, m *Message) {
	c := ui.Current()
	ui.Dynamic(func() {
		a.trackChat(&t.turnRev)
		_ = a.sig.locale.Get()
		if tab.edit != nil || a.editableMessage(tab, t) != m {
			return
		}
		key := pane.ID + "-" + tab.ID + "-" + m.ID
		ui.Row().Key("user-actions-"+key).Style(
			style.Padding(4, 0, 0, 0),
			style.Gap(2),
			style.Align(style.Center),
			style.NoShrink(true),
			style.Opacity(0),
			style.GroupHover(style.Opacity(1)),
			style.Hover(style.Opacity(1)),
			components.HoverTransition,
		).Children(func() {
			if m.Text != "" {
				copyKey := "copy-user-" + key
				icon, label := icons.copyIcon, a.t("chat.copyMessage")
				if a.isCopied(copyKey) {
					icon, label = icons.check, a.t("common.copied")
				}
				components.IconButton(pal, label, icon, false).Key(copyKey).OnClick(func() {
					c.WriteClipboard(m.Text)
					a.markCopied(copyKey)
				})
			}
			components.IconButton(pal, a.t("chat.editLast"), icons.edit, false).Key("edit-user-" + key).OnClick(func() {
				a.beginMessageEdit(pane, tab, t, m)
			})
		})
	})
}

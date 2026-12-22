package mycodeui

import (
	"slices"
	"strings"
	"time"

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
	if t == nil || t.history != nil || t.Status != StatusReady || t.WorktreeCreating || a.isRemovingWorktree(t) ||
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
	t.savePrefix = min(t.savePrefix, index)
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

// userMessageSentAt returns the best known send timestamp for a user message.
// Newly sent messages persist SentAt directly; older persisted transcripts
// without SentAt fall back to the immediately following assistant turn's
// recorded start time so historical conversations still display an accurate time.
func userMessageSentAt(t *Thread, m *Message) time.Time {
	if m == nil {
		return time.Time{}
	}
	if !m.SentAt.IsZero() {
		return m.SentAt
	}
	if t == nil {
		return time.Time{}
	}
	idx := slices.Index(t.Messages, m)
	if idx < 0 || idx+1 >= len(t.Messages) {
		return time.Time{}
	}
	next := t.Messages[idx+1]
	if next == nil || next.IsUser {
		return time.Time{}
	}
	if !next.startedAt.IsZero() {
		return next.startedAt
	}
	var earliestUnix int64
	for _, st := range next.UsageSteps {
		if st.StartedAtUnix > 0 && (earliestUnix == 0 || st.StartedAtUnix < earliestUnix) {
			earliestUnix = st.StartedAtUnix
		}
	}
	if earliestUnix > 0 {
		return time.Unix(earliestUnix, 0)
	}
	if next.backgroundRun != nil && !next.backgroundRun.StartedAt.IsZero() {
		return next.backgroundRun.StartedAt
	}
	if next.recovery != nil && !next.recovery.StartedAt.IsZero() {
		return next.recovery.StartedAt
	}
	return time.Time{}
}

// formatUserMessageSentAt formats a user message's send time for the hover
// action row alongside a full local date-time string for its tooltip.
func (a *App) formatUserMessageSentAt(ts, now time.Time) (short, full string) {
	if ts.IsZero() {
		return "", ""
	}
	if now.IsZero() {
		now = a.sidebarNow()
	}
	loc := now.Location()
	lt := ts.In(loc)
	ln := now.In(loc)
	full = lt.Format("2006-01-02 15:04:05")
	clock := lt.Format("15:04")
	daysAgo := calendarDaysAgo(lt, ln)
	switch {
	case daysAgo == 0:
		return clock, full
	case daysAgo == 1:
		return a.t("sidebar.timeGroupYesterday") + " " + clock, full
	case lt.Year() == ln.Year():
		if isSidebarCJKLocale(a.lang()) {
			return lt.Format("01-02 15:04"), full
		}
		return formatSidebarDateMonthDay(a.lang(), lt) + " " + clock, full
	default:
		return lt.Format("2006-01-02 15:04"), full
	}
}

func (a *App) renderUserActions(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, m *Message) {
	c := ui.Current()
	ui.Dynamic(func() {
		a.trackChat(&t.turnRev)
		_ = a.sig.locale.Get()
		if t != nil {
			_ = t.watchStatus()
		}
		canCopy := strings.TrimSpace(m.Text) != ""
		canEdit := tab.edit == nil && a.editableMessage(tab, t) == m
		sentAt := userMessageSentAt(t, m)
		sentLabel, sentFull := a.formatUserMessageSentAt(sentAt, a.sidebarNow())
		if !canCopy && !canEdit && sentLabel == "" {
			return
		}
		key := pane.ID + "-" + tab.ID + "-" + m.ID
		copyKey := "copy-user-" + key
		copied := canCopy && a.isCopied(copyKey)
		rowAttrs := []style.Attr{
			style.Gap(2),
			style.Align(style.Center),
			style.MinHeight(20),
			style.NoShrink(true),
			style.GroupHover(style.Opacity(1)),
			style.GroupFocusWithin(style.Opacity(1)),
			style.Hover(style.Opacity(1)),
			components.HoverTransition,
		}
		if copied {
			rowAttrs = append(rowAttrs, style.Opacity(1))
		} else {
			rowAttrs = append(rowAttrs, style.Opacity(0))
		}
		compactActionBtn := func(btnKey, label string, icon *ui.SVG, fg style.Color, onClick func()) {
			btn := ui.ButtonBase().Group().Key(btnKey).Label(label).Tooltip(label).Style(
				style.Width(20),
				style.Height(20),
				style.Radius(5),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(pal.SurfaceHover)),
				components.PressScale(0.92),
				components.HoverTransition,
			).OnClick(onClick)
			btn.Children(func() {
				ui.Icon(icon).ContentTransition(ui.ContentTransition{}).Style(style.FontSize(12.5), style.TextColor(fg), components.IconHoverAttr(icon))
			})
		}
		ui.Row().Key("user-actions-" + key).Style(rowAttrs...).Children(func() {
			if sentLabel != "" {
				timeAttrs := []style.Attr{
					style.FontSize(11),
					style.FontFeatures(components.TabularNums),
					style.TextColor(pal.TextMuted),
					style.SingleLine(true),
					style.NoShrink(true),
				}
				if canCopy || canEdit {
					timeAttrs = append(timeAttrs, style.Padding(0, 4, 0, 0))
				} else {
					timeAttrs = append(timeAttrs, style.Padding(0, 4, 0, 4))
				}
				txt := ui.Text(sentLabel).Key("user-sent-at-" + key).Style(timeAttrs...)
				if sentFull != "" && sentFull != sentLabel {
					txt.Tooltip(sentFull)
				}
			}
			if canCopy {
				icon, label, fg := icons.copyIcon, a.t("chat.copyMessage"), pal.IconMuted
				if copied {
					icon, label, fg = icons.check, a.t("common.copied"), pal.Success
				}
				compactActionBtn(copyKey, label, icon, fg, func() {
					c.WriteClipboard(m.Text)
					a.markCopied(copyKey)
				})
			}
			if canEdit {
				compactActionBtn("edit-user-"+key, a.t("chat.editLast"), icons.edit, pal.IconMuted, func() {
					a.beginMessageEdit(pane, tab, t, m)
				})
			}
		})
	})
}

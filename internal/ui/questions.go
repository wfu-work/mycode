package mycodeui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/remote"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// QuestionAnswerState tracks the user's in-progress or submitted selection for
// a single QuestionItem inside a Message.
type QuestionAnswerState struct {
	Selected      []bool
	OtherSelected bool
	OtherText     string

	otherSig *ui.Signal[string]
}

func (a *QuestionAnswerState) ensureOtherSig() *ui.Signal[string] {
	if a.otherSig == nil {
		a.otherSig = ui.NewSignal(a.OtherText)
	} else if a.otherSig.Peek() != a.OtherText {
		a.otherSig.Set(a.OtherText)
	}
	return a.otherSig
}

// QuestionCardState holds a parsed or structured questionnaire attached to an
// assistant message along with per-question selection state.
type QuestionCardState struct {
	requestedAt       time.Time
	ID                string
	Responder         agent.QuestionResponder
	QuestionID        string
	backgroundPending bool
	toolID            string
	offset, toolIndex int
	SourceText        string
	SourceEnd         int
	Parsed            bool
	Structured        bool
	BeforeText        string
	AfterText         string
	Questions         []agent.QuestionItem
	Answers           []QuestionAnswerState
	Submitted         bool
	Collapsed         bool
	ReplyAsMessage    bool
	Skipped           bool

	// rev notifies reactive regions inside this card (header progress, option
	// highlights, and footer controls) without remounting focused Other inputs.
	rev *ui.Signal[int]
}

func (s *QuestionCardState) ensureRev() *ui.Signal[int] {
	if s.rev == nil {
		s.rev = ui.NewSignal(0)
	}
	return s.rev
}

func (s *QuestionCardState) bump() {
	sig := s.ensureRev()
	sig.Set(sig.Peek() + 1)
}

func newQuestionCardState(questions []agent.QuestionItem, structured bool) *QuestionCardState {
	answers := make([]QuestionAnswerState, len(questions))
	for i, q := range questions {
		answers[i] = QuestionAnswerState{
			Selected:      make([]bool, len(q.Options)),
			OtherSelected: len(q.Options) == 0 && !q.HasOther,
		}
		if q.TextInput != nil {
			answers[i].OtherText = q.TextInput.Prefill
		}
	}
	return &QuestionCardState{
		Parsed:     true,
		Structured: structured,
		Questions:  questions,
		Answers:    answers,
	}
}

func (s *QuestionCardState) ensureAnswerSlices() {
	if len(s.Answers) != len(s.Questions) {
		next := make([]QuestionAnswerState, len(s.Questions))
		copy(next, s.Answers)
		s.Answers = next
	}
	for i, q := range s.Questions {
		if len(s.Answers[i].Selected) != len(q.Options) {
			sel := make([]bool, len(q.Options))
			copy(sel, s.Answers[i].Selected)
			s.Answers[i].Selected = sel
		}
	}
}

func (s *QuestionCardState) toggleOption(qIdx, optIdx int) {
	if qIdx < 0 || qIdx >= len(s.Questions) {
		return
	}
	s.ensureAnswerSlices()
	q := s.Questions[qIdx]
	ans := &s.Answers[qIdx]
	if optIdx < 0 || optIdx >= len(ans.Selected) {
		return
	}
	if q.MultiSelect {
		ans.Selected[optIdx] = !ans.Selected[optIdx]
		s.bump()
		return
	}
	for i := range ans.Selected {
		ans.Selected[i] = i == optIdx
	}
	ans.OtherSelected = false
	s.bump()
}

func (s *QuestionCardState) toggleOther(qIdx int) {
	if qIdx < 0 || qIdx >= len(s.Questions) {
		return
	}
	s.ensureAnswerSlices()
	q := s.Questions[qIdx]
	ans := &s.Answers[qIdx]
	if q.MultiSelect {
		ans.OtherSelected = !ans.OtherSelected
		s.bump()
		return
	}
	for i := range ans.Selected {
		ans.Selected[i] = false
	}
	ans.OtherSelected = true
	s.bump()
}

func (s *QuestionCardState) hasRecommended() bool {
	for _, q := range s.Questions {
		for _, opt := range q.Options {
			if opt.Recommended {
				return true
			}
		}
	}
	return false
}

func (s *QuestionCardState) allRecommendedSelected() bool {
	s.ensureAnswerSlices()
	sawAny := false
	for qi, q := range s.Questions {
		ans := s.Answers[qi]
		for oi, opt := range q.Options {
			if opt.Recommended {
				sawAny = true
				if !ans.Selected[oi] {
					return false
				}
			}
		}
	}
	return sawAny
}

func (s *QuestionCardState) selectRecommended() {
	s.ensureAnswerSlices()
	for qi, q := range s.Questions {
		hasRec := false
		for _, opt := range q.Options {
			if opt.Recommended {
				hasRec = true
				break
			}
		}
		if !hasRec {
			continue
		}
		ans := &s.Answers[qi]
		if !q.MultiSelect {
			ans.OtherSelected = false
		}
		for oi, opt := range q.Options {
			if q.MultiSelect {
				if opt.Recommended {
					ans.Selected[oi] = true
				}
			} else {
				ans.Selected[oi] = opt.Recommended
			}
		}
	}
	s.bump()
}

func (s *QuestionCardState) questionAnswered(qIdx int) bool {
	if qIdx < 0 || qIdx >= len(s.Questions) {
		return false
	}
	s.ensureAnswerSlices()
	ans := s.Answers[qIdx]
	for _, sel := range ans.Selected {
		if sel {
			return true
		}
	}
	return ans.OtherSelected && (s.Questions[qIdx].TextInput != nil || strings.TrimSpace(ans.OtherText) != "")
}

func (s *QuestionCardState) answeredCount() int {
	n := 0
	for i := range s.Questions {
		if s.questionAnswered(i) {
			n++
		}
	}
	return n
}

func (s *QuestionCardState) questionAnswers() []agent.QuestionAnswer {
	s.ensureAnswerSlices()
	answers := make([]agent.QuestionAnswer, len(s.Answers))
	for i, state := range s.Answers {
		for j, chosen := range state.Selected {
			if chosen {
				answers[i].Selected = append(answers[i].Selected, j)
			}
		}
		if state.OtherSelected {
			// Pi distinguishes an empty text reply from cancellation and preserves indentation.
			answers[i].Other = state.OtherText
			if s.Questions[i].TextInput == nil {
				answers[i].Other = strings.TrimSpace(state.OtherText)
			}
		}
	}
	return answers
}

func (s *QuestionCardState) formatReply(otherLabel string) string {
	if s.ReplyAsMessage {
		return agent.FormatAsyncReply(s.Questions, s.questionAnswers())
	}
	if strings.TrimSpace(otherLabel) == "" {
		otherLabel = "Other"
	}
	return agent.FormatQuestionReply(s.Questions, s.questionAnswers(), otherLabel)
}

// Activity offsets, saved history and remote transcripts all use the original
// text. Hide the mirrored list only in the Markdown segment that contains it.
func (m *Message) withoutQuestionEcho(text string, end int) string {
	base := end - len(text)
	for i := len(m.LiveQuestions) - 1; i >= 0; i-- {
		card := m.LiveQuestions[i]
		if !card.ReplyAsMessage || card.SourceText == "" {
			continue
		}
		to := card.SourceEnd - base
		from := to - len(card.SourceText)
		if from >= 0 && to <= len(text) && text[from:to] == card.SourceText {
			text = text[:from] + text[to:]
		}
	}
	return text
}

// resolveMessageQuestions returns the prose before the questionnaire, an
// optional QuestionCardState, and any prose after it. Parsing is deferred until
// streaming finishes and cached per message text so steady frames stay O(1).
func resolveMessageQuestions(t *Thread, m *Message, displayText string) (string, *QuestionCardState, string) {
	if m == nil || m.IsUser {
		return displayText, nil, ""
	}
	// Defer Markdown heuristic parsing until streaming finishes, EXCEPT for live
	// bidirectional reverse-RPC questionnaires (`QuestionID != ""`) which must
	// render immediately while the turn is paused waiting for the user's answer.
	if m.ThinkingLive && (m.Questions == nil || m.Questions.QuestionID == "") {
		return displayText, nil, ""
	}
	// Codex sends questions over RPC. Preserve its Markdown even alongside a question card.
	if t != nil && t.Provider == ProviderCodex {
		if card := m.Questions; card != nil && card.Structured && len(card.Questions) > 0 {
			return displayText, card, ""
		}
		return displayText, nil, ""
	}
	if m.Questions != nil && m.Questions.Structured {
		// A tool update can arrive before or after its live ACP request. Only
		// the live card can send the answer back to this tool call.
		if id := m.Questions.toolID; id != "" {
			for _, live := range m.LiveQuestions {
				if live.toolID == id {
					return displayText, nil, ""
				}
			}
		}
		if m.Questions.SourceText != displayText {
			m.Questions.SourceText = displayText
			if parsed, ok := agent.ExtractQuestionPrompt(displayText); ok {
				m.Questions.BeforeText = parsed.BeforeText
				m.Questions.AfterText = parsed.AfterText
				m.Questions.SourceEnd = parsed.EndOffset
			} else {
				m.Questions.BeforeText = displayText
				m.Questions.AfterText = ""
				m.Questions.SourceEnd = 0
			}
		}
		if len(m.Questions.Questions) > 0 {
			return m.Questions.BeforeText, m.Questions, m.Questions.AfterText
		}
		return displayText, nil, ""
	}

	if m.Questions == nil || !m.Questions.Parsed || m.Questions.SourceText != displayText {
		parsed, ok := agent.ExtractQuestionPrompt(displayText)
		if ok && len(parsed.Questions) > 0 {
			st := newQuestionCardState(parsed.Questions, false)
			st.SourceText = displayText
			st.BeforeText = parsed.BeforeText
			st.AfterText = parsed.AfterText
			st.SourceEnd = parsed.EndOffset
			m.Questions = st
		} else {
			m.Questions = &QuestionCardState{
				SourceText: displayText,
				Parsed:     true,
			}
		}
	}

	if m.Questions == nil || len(m.Questions.Questions) == 0 {
		return displayText, nil, ""
	}
	return m.Questions.BeforeText, m.Questions, m.Questions.AfterText
}

func (a *App) submitQuestionCard(pane *ChatPane, tab *ChatTab, t *Thread, qCard *QuestionCardState) {
	if qCard == nil || t == nil || qCard.Submitted || qCard.Skipped || !qCard.canSubmit() {
		return
	}
	if !qCard.ReplyAsMessage && (qCard.ID != "" || qCard.QuestionID != "") {
		a.replyToQuestion(pane, t, qCard, qCard.questionAnswers())
		return
	}
	reply := strings.TrimSpace(qCard.formatReply(a.t("chat.questionOther")))
	if reply == "" {
		return
	}
	if a.isRemovingWorktree(t) || !a.checkAgentCLI(t.Provider) {
		return
	}
	a.focusPane(pane)
	a.sendQuestionReply(tab, t, qCard, reply)
}

func (a *App) skipAsyncQuestion(t *Thread, card *QuestionCardState) {
	card.Skipped = true
	clear(card.Answers)
	a.events().QuestionResolved(t.ID)
	// A completed reply no longer has a turn-finished event to save this choice.
	a.saveThreads(t)
}

func (a *App) sendQuestionReply(tab *ChatTab, t *Thread, qCard *QuestionCardState, reply string) {
	t.savePrefix = 0 // questions can belong to an earlier steered reply
	qCard.Submitted = true
	qCard.Collapsed = true
	a.events().QuestionResolved(t.ID)

	if qCard.ReplyAsMessage && t.Status == StatusRunning && !t.runningMessage.hasPendingQuestionRPC() {
		prompt := QueuedMessage{Text: reply, asyncAnswer: qCard}
		if t.background != nil {
			a.steerBackgroundRun(t, prompt)
			a.Sync()
			return
		}
		if a.trySteerActiveRun(tab, t, t.runningMessage, prompt) {
			a.Sync()
			return
		}
	}
	a.sendOrQueuePrompt(tab, t, reply, nil, nil)
	a.Sync()
}

// A successful steer closes the current local reply. Keep it alive until
// any blocking question on the same turn has received its own RPC response.
func (m *Message) hasPendingQuestionRPC() bool {
	if m == nil {
		return false
	}
	for _, card := range m.questionCards() {
		if card.blocking(m) {
			return true
		}
	}
	return false
}

func (s *QuestionCardState) canSubmit() bool {
	for i, question := range s.Questions {
		if question.Required && !s.questionAnswered(i) {
			return false
		}
		if question.Number != nil && s.questionAnswered(i) {
			if _, ok := question.Number.Parse(s.Answers[i].OtherText); !ok {
				return false
			}
		}
	}
	return s.answeredCount() > 0
}

func (a *App) replyToQuestion(pane *ChatPane, thread *Thread, card *QuestionCardState, answers []agent.QuestionAnswer) {
	if a.resolveLiveQuestion(thread, card, answers, answers == nil) {
		a.focusPane(pane)
		a.Sync()
	}
}

func (a *App) resolveLiveQuestion(thread *Thread, card *QuestionCardState, answers []agent.QuestionAnswer, cancel bool) bool {
	if thread.background != nil && card.QuestionID != "" {
		if card.Responder != nil {
			if cancel {
				answers = nil
			}
			return card.Responder.Reply(answers)
		}
		return !cancel && a.sendBackgroundAction(thread, remote.DesktopAction{
			QuestionID: card.QuestionID, Answer: agent.FormatQuestionReply(card.Questions, answers, a.t("chat.questionOther")),
		})
	}
	if card.Responder != nil {
		if cancel {
			answers = nil
		}
		if !card.Responder.Reply(answers) {
			return false
		}
	} else if card.ID != "" || cancel || thread.RunHandle == nil ||
		!thread.RunHandle.ResolveUserInput(card.QuestionID, agent.FormatQuestionReply(card.Questions, answers, a.t("chat.questionOther"))) {
		return false
	}
	a.applyQuestionDecision(thread, card, answers, cancel)
	return true
}

func (a *App) applyQuestionDecision(thread *Thread, card *QuestionCardState, answers []agent.QuestionAnswer, cancel bool) {
	thread.savePrefix = 0
	card.setAnswers(answers, cancel)
	card.backgroundPending = false
	card.Responder = nil
	thread.refreshRequestStatus()
	card.bump()
	a.events().QuestionResolved(thread.ID)
}

func (card *QuestionCardState) setAnswers(answers []agent.QuestionAnswer, cancel bool) {
	if !cancel {
		card.ensureAnswerSlices()
		for i, answer := range answers {
			if i >= len(card.Answers) {
				break
			}
			state := &card.Answers[i]
			clear(state.Selected)
			for _, index := range answer.Selected {
				if index >= 0 && index < len(state.Selected) {
					state.Selected[index] = true
				}
			}
			state.OtherText = answer.Other
			state.OtherSelected = card.Questions[i].TextInput != nil || strings.TrimSpace(state.OtherText) != ""
		}
	}
	for i, question := range card.Questions {
		if question.IsSecret {
			// Keep the submitted choice visible without retaining the typed value.
			state := &card.Answers[i]
			state.OtherText = ""
			if state.otherSig != nil {
				state.otherSig.Set("")
			}
		}
	}
	card.Submitted = !cancel
	card.Skipped = cancel
	card.Collapsed = !cancel
}

func (a *App) renderQuestionCard(
	pal components.Palette,
	pane *ChatPane,
	tab *ChatTab,
	t *Thread,
	m *Message,
	qCard *QuestionCardState,
	isLast bool,
) {
	a.renderQuestionCardWithAction(pal, pane, tab, t, m, qCard, isLast, false, nil)
}

func (a *App) renderQuestionCardWithAction(
	pal components.Palette,
	pane *ChatPane,
	tab *ChatTab,
	t *Thread,
	m *Message,
	qCard *QuestionCardState,
	isLast bool, allowCancel bool, action func(bool),
) {
	if qCard == nil || len(qCard.Questions) == 0 {
		return
	}
	qCard.ensureAnswerSlices()
	revSig := qCard.ensureRev()

	// Only the latest completed message in an idle thread—or a live bidirectional
	// reverse-RPC questionnaire awaiting the user's answer—stays interactive so
	// historical question cards remain calm, read-only transcript entries.
	liveInteractive := qCard.QuestionID != "" && t != nil && t.RunHandle != nil && t.Status == StatusWaiting && m.ThinkingLive
	interactive := isLast && !qCard.Submitted && t != nil && (liveInteractive || (qCard.QuestionID == "" && !m.ThinkingLive && t.Status != StatusRunning))
	cardID := m.ID
	if qCard.ID != "" {
		cardID += "-" + qCard.ID
		interactive = isLast && m.ThinkingLive && qCard.Responder != nil && qCard.Responder.Pending()
	}
	if qCard.ReplyAsMessage {
		interactive = isLast && !qCard.Submitted && !qCard.Skipped
	}
	if t != nil && t.background != nil && qCard.backgroundPending && !qCard.Submitted {
		interactive = true
	}
	if action != nil {
		interactive = true
	}
	total := len(qCard.Questions)

	title := a.t("chat.questionTitle")
	if total > 1 {
		title = a.t("chat.questionsTitle")
	}
	if interactive && qCard.ReplyAsMessage {
		title = a.t("chat.optionalQuestion")
	}

	collapsed := !interactive && qCard.Collapsed
	cardAttrs := []style.Attr{style.Padding(16), style.Gap(14), components.DisclosureTransition}
	if collapsed {
		cardAttrs = []style.Attr{style.Padding(8, 12), style.Gap(6), style.BorderColor(pal.BorderSubtle), components.DisclosureTransition}
	} else if !interactive {
		cardAttrs = []style.Attr{style.Padding(12, 14), style.Gap(12), style.BorderColor(pal.BorderSubtle), components.DisclosureTransition}
	}
	box := components.Card(pal).Key("qcard-" + pane.ID + "-" + cardID).Style(cardAttrs...)
	if interactive && tab != nil {
		if tab.questionTargets == nil {
			tab.questionTargets = map[*QuestionCardState]ui.Element{}
		}
		tab.questionTargets[qCard] = box
		ui.OnCleanup(func() { delete(tab.questionTargets, qCard) })
		if tab.jumpQuestion == qCard {
			tab.jumpQuestion = nil
			box.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Start, Animation: &components.AnimPanel})
		}
	}
	box.Children(func() {
		if interactive {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Icon(icons.listChecks).Style(style.FontSize(13), style.TextColor(pal.TextMuted), style.NoShrink(true))
					ui.Text(title).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
				})
				ui.Dynamic(func() {
					_ = revSig.Get()
					for i := range qCard.Answers {
						if qCard.Answers[i].otherSig != nil {
							_ = qCard.Answers[i].otherSig.Get()
						}
					}
					answered := qCard.answeredCount()
					progColor := pal.TextMuted
					if answered == total {
						progColor = pal.Success
					}
					progText := a.tf("chat.questionProgress", map[string]any{"answered": answered, "total": total})
					ui.Text(progText).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(progColor), style.SingleLine(true))
				})
			})
		} else {
			hdr := ui.ButtonBase().Key("qhdr-"+pane.ID+"-"+cardID).
				Style(
					style.Width(style.Fill),
					style.Padding(2, 4),
					style.Radius(6),
					style.Justify(style.SpaceBetween),
					style.Align(style.Center),
					style.Gap(8),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(pal.SurfaceHover)),
					components.HoverTransition,
				).
				Label(title)
			hdr.Children(func() {
				ui.Row().Style(style.Gap(7), style.Align(style.Center), style.MinWidth(0)).Children(func() {
					ui.Icon(icons.listChecks).Style(style.FontSize(13), style.TextColor(pal.TextMuted), style.NoShrink(true))
					ui.Text(title).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextSecondary), style.SingleLine(true))
					if total > 1 {
						countText := fmt.Sprintf("%d", total)
						if qCard.Submitted {
							countText = fmt.Sprintf("%d/%d", qCard.answeredCount(), total)
						}
						ui.Text(countText).Style(style.FontSize(11), style.FontFeatures(components.TabularNums), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
					}
				})
				ui.Row().Style(style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					switch {
					case qCard.Skipped:
						ui.Text(a.t("chat.questionClosed")).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.SingleLine(true))
					case qCard.Submitted:
						ui.Text(a.t("chat.questionAnswered")).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Success), style.SingleLine(true))
					}
					components.AnimatedChevron(icons.chevronR, !collapsed, 11, pal.TextMuted)
				})
			})
			hdr.OnClick(func() {
				a.focusPane(pane)
				qCard.Collapsed = !qCard.Collapsed
				qCard.bump()
				a.markChat()
			})
			if collapsed {
				return
			}
		}

		for qi, q := range qCard.Questions {
			qIdx := qi
			question := q
			ans := &qCard.Answers[qIdx]

			if qIdx > 0 {
				components.Divider(pal).Key(fmt.Sprintf("qdiv-%s-%s-%d", pane.ID, cardID, qIdx))
			}

			ui.Column().Key(fmt.Sprintf("qsec-%s-%s-%d", pane.ID, cardID, qIdx)).Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				if strings.TrimSpace(question.Prompt) != "" || question.MultiSelect {
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Start)).Children(func() {
						if total > 1 {
							ui.Text(fmt.Sprintf("%d.", qIdx+1)).Style(
								style.Font(pal.EffectiveMonoFont()),
								style.FontSize(12.5),
								style.FontWeight(components.WeightMedium),
								style.FontFeatures(components.TabularNums),
								style.TextColor(pal.TextMuted),
								style.NoShrink(true),
							)
						}
						if strings.TrimSpace(question.Prompt) != "" {
							ui.Text(question.Prompt).Style(
								style.FontSize(13),
								style.FontWeight(components.WeightMedium),
								style.TextColor(pal.Text),
								style.Grow(1),
								style.MinWidth(0),
							)
						}
						if question.MultiSelect {
							components.Badge(pal.SurfaceMuted, pal.TextSecondary, a.t("chat.questionMultiSelect"))
						}
					})
				}

				ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
					ui.Dynamic(func() {
						_ = revSig.Get()
						for oi, opt := range question.Options {
							optIdx := oi
							option := opt
							if option.LabelKey != "" {
								option.Label = a.t(option.LabelKey)
							}
							selected := optIdx < len(ans.Selected) && ans.Selected[optIdx]
							rowKey := fmt.Sprintf("qopt-%s-%s-%d-%d", pane.ID, cardID, qIdx, optIdx)

							if interactive {
								btnAttrs := []style.Attr{
									style.Width(style.Fill),
									style.Padding(9, 12),
									style.Radius(components.RadiusControl),
									style.Gap(10),
									style.Align(style.Start),
									style.Justify(style.Start),
									style.Cursor(style.CursorPointer),
									style.BorderWidth(1),
									components.PressScale(0.992),
									components.HoverTransition,
								}
								if selected {
									btnAttrs = append(btnAttrs, style.Background(pal.SurfaceMuted), style.BorderColor(pal.BorderStrong))
								} else {
									btnAttrs = append(btnAttrs,
										style.Background(pal.Background),
										style.BorderColor(pal.Border),
										style.Hover(style.Background(pal.SurfaceHover), style.BorderColor(pal.BorderStrong)),
									)
								}
								ui.ButtonBase().
									Key(rowKey).
									Label(fmt.Sprintf("%d. %s", option.Number, option.Label)).
									Style(btnAttrs...).
									OnClick(func() {
										a.focusPane(pane)
										qCard.toggleOption(qIdx, optIdx)
									}).
									Children(func() {
										ui.Box().Style(style.Margin(2, 0, 0, 0), style.NoShrink(true)).Children(func() {
											components.SelectionIndicator(pal, selected, question.MultiSelect, icons.check)
										})
										idxColor := pal.TextMuted
										if selected {
											idxColor = pal.Text
										}
										ui.Text(fmt.Sprintf("%d", option.Number)).Style(
											style.Font(pal.EffectiveMonoFont()),
											style.FontSize(11.5),
											style.FontWeight(components.WeightMedium),
											style.FontFeatures(components.TabularNums),
											style.TextColor(idxColor),
											style.Margin(1, 0, 0, 0),
											style.SingleLine(true),
											style.NoShrink(true),
										)
										ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
											ui.Text(option.Label).Style(style.FontSize(12.5), style.TextColor(pal.Text))
											if option.Description != "" {
												ui.Text(option.Description).Style(style.FontSize(11.5), style.TextColor(pal.TextMuted))
											}
										})
										if option.Recommended {
											components.Badge(pal.SuccessBg, pal.Success, a.t("chat.questionRecommended"))
										}
									})
							} else {
								rowAttrs := []style.Attr{
									style.Width(style.Fill),
									style.Padding(7, 11),
									style.Radius(components.RadiusControl),
									style.Gap(9),
									style.Align(style.Start),
									style.BorderWidth(1),
								}
								if selected {
									rowAttrs = append(rowAttrs, style.Background(pal.SurfaceMuted), style.BorderColor(pal.Border))
								} else {
									rowAttrs = append(rowAttrs, style.Background(pal.Background), style.BorderColor(pal.BorderSubtle))
								}
								ui.Row().Key(rowKey).Style(rowAttrs...).Children(func() {
									if selected {
										ui.Icon(icons.check).Style(style.FontSize(12), style.TextColor(pal.Success), style.Margin(2, 0, 0, 0), style.NoShrink(true))
									} else {
										ui.Text(fmt.Sprintf("%d", option.Number)).Style(
											style.Font(pal.EffectiveMonoFont()),
											style.FontSize(11.5),
											style.TextColor(pal.TextMuted),
											style.Margin(1, 0, 0, 0),
											style.SingleLine(true),
											style.NoShrink(true),
										)
									}
									txtColor := pal.TextSecondary
									if selected {
										txtColor = pal.Text
									}
									ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
										ui.Text(option.Label).Style(style.FontSize(12.5), style.TextColor(txtColor))
										if option.Description != "" {
											ui.Text(option.Description).Style(style.FontSize(11.5), style.TextColor(pal.TextMuted))
										}
									})
									if option.Recommended {
										components.Badge(pal.SuccessBg, pal.Success, a.t("chat.questionRecommended"))
									}
								})
							}
						}
					})

					// Built-in "Other" free-text choice (matching ask_question's contract).
					// Kept outside the option ui.Dynamic so typing in TextField never
					// remounts or blurs the input.
					if interactive && !question.HasOther {
						otherKey := fmt.Sprintf("qother-%s-%s-%d", pane.ID, cardID, qIdx)
						otherSig := ans.ensureOtherSig()
						ui.Watch(otherSig.Get, func(v, _ string) {
							ans.OtherText = v
							if strings.TrimSpace(v) != "" && !ans.OtherSelected {
								qCard.toggleOther(qIdx)
							}
						})
						if question.Number != nil || question.TextInput != nil {
							a.questionInput(pal, otherKey+"-input", question, otherSig)
							return
						}

						ui.Column().Key(otherKey).Style(
							style.Width(style.Fill),
							style.Padding(9, 12),
							style.Radius(components.RadiusControl),
							style.Gap(8),
							style.BorderWidth(1),
							style.Background(func() style.Color {
								_ = revSig.Get()
								if ans.OtherSelected {
									return pal.SurfaceMuted
								}
								return pal.Background
							}),
							style.BorderColor(func() style.Color {
								_ = revSig.Get()
								if ans.OtherSelected {
									return pal.BorderStrong
								}
								return pal.Border
							}),
							style.Hover(style.BorderColor(pal.BorderStrong)),
							components.HoverTransition,
						).Children(func() {
							ui.ButtonBase().
								Key(otherKey+"-btn").
								Label(a.t("chat.questionOther")).
								Style(
									style.Width(style.Fill),
									style.Gap(10),
									style.Align(style.Center),
									style.Justify(style.Start),
									style.Cursor(style.CursorPointer),
								).
								OnClick(func() {
									a.focusPane(pane)
									qCard.toggleOther(qIdx)
								}).
								Children(func() {
									ui.Dynamic(func() {
										_ = revSig.Get()
										components.SelectionIndicator(pal, ans.OtherSelected, question.MultiSelect, icons.check)
									})
									ui.Text(a.t("chat.questionOther")).Style(style.FontSize(12.5), style.TextColor(pal.TextSecondary), style.SingleLine(true))
								})

							ui.Show(func() bool {
								_ = revSig.Get()
								return ans.OtherSelected
							}, func() {
								components.TextField(
									pal,
									fmt.Sprintf("qother-in-%s-%s-%d", pane.ID, cardID, qIdx),
									otherSig,
									a.t("chat.questionOtherPlaceholder"),
								).Password(question.IsSecret)
							})
						})
					} else if !interactive && ans.OtherSelected && (question.IsSecret || strings.TrimSpace(ans.OtherText) != "") {
						label := a.t("chat.questionOther")
						if !question.IsSecret {
							label += ": " + strings.TrimSpace(ans.OtherText)
						}
						ui.Row().
							Key(fmt.Sprintf("qother-ro-%s-%s-%d", pane.ID, cardID, qIdx)).
							Style(
								style.Width(style.Fill),
								style.Padding(7, 11),
								style.Radius(components.RadiusControl),
								style.Gap(9),
								style.Align(style.Start),
								style.Background(pal.SurfaceMuted),
								style.BorderWidth(1),
								style.BorderColor(pal.Border),
							).
							Children(func() {
								ui.Icon(icons.check).Style(style.FontSize(12), style.TextColor(pal.Success), style.Margin(2, 0, 0, 0), style.NoShrink(true))
								ui.Text(label).Style(
									style.FontSize(12.5),
									style.TextColor(pal.Text),
									style.Grow(1),
									style.MinWidth(0),
								)
							})
					}
				})
			})
		}

		if interactive {
			ui.Dynamic(func() {
				_ = revSig.Get()
				for i := range qCard.Answers {
					if qCard.Answers[i].otherSig != nil {
						_ = qCard.Answers[i].otherSig.Get()
					}
				}
				ui.Row().Key("qfoot-"+pane.ID+"-"+cardID).Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
						if qCard.ReplyAsMessage {
							components.GhostButton(pal, a.t("chat.questionSkip"), nil, pal.TextSecondary, false).
								Key("qskip-" + pane.ID + "-" + cardID).
								OnClick(func() {
									a.skipAsyncQuestion(t, qCard)
									a.Sync()
								})
						} else if action != nil && allowCancel {
							components.GhostButton(pal, a.t("rename.cancel"), nil, pal.TextSecondary, false).Key("qskip-" + pane.ID + "-" + cardID).OnClick(func() { action(true) })
						} else if qCard.Responder != nil {
							components.GhostButton(pal, a.t("rename.cancel"), nil, pal.TextSecondary, false).
								Key("qskip-" + pane.ID + "-" + cardID).
								OnClick(func() { a.replyToQuestion(pane, t, qCard, nil) })
						}
						if qCard.hasRecommended() && !qCard.allRecommendedSelected() {
							components.GhostButton(pal, a.t("chat.questionUseRecommended"), icons.sparkles, pal.TextSecondary, false).
								Key("qrec-" + pane.ID + "-" + cardID).
								OnClick(func() {
									a.focusPane(pane)
									qCard.selectRecommended()
								})
						}
					})

					if qCard.canSubmit() {
						components.PrimaryButton(pal, a.t("chat.questionSubmit"), icons.send).
							Key("qsub-" + pane.ID + "-" + cardID).
							OnClick(func() {
								if action != nil {
									action(false)
									return
								}
								a.submitQuestionCard(pane, tab, t, qCard)
							})
					} else {
						ui.Row().Key("qsub-dis-"+pane.ID+"-"+cardID).Style(
							style.Padding(6, 13),
							style.Radius(components.RadiusControl),
							style.Background(pal.SurfaceMuted),
							style.BorderWidth(1),
							style.BorderColor(pal.BorderSubtle),
							style.Gap(6),
							style.Align(style.Center),
						).Children(func() {
							ui.Icon(icons.send).Style(style.FontSize(13), style.TextColor(pal.TextMuted))
							ui.Text(a.t("chat.questionSubmit")).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted), style.SingleLine(true))
						})
					}
				})
			})
		}
	})
}

func (a *App) questionInput(pal components.Palette, key string, q agent.QuestionItem, value *ui.Signal[string]) {
	if input := q.TextInput; input != nil {
		if input.Multiline {
			components.TextArea(pal, key, value, input.Placeholder)
		} else {
			components.TextField(pal, key, value, input.Placeholder)
		}
		return
	}
	number := q.Number
	hint := a.t("chat.questionNumber")
	if number.Integer {
		hint = a.t("chat.questionInteger")
	}
	if number.Minimum != nil {
		hint += fmt.Sprintf(" ≥ %g", *number.Minimum)
	}
	if number.Maximum != nil {
		hint += fmt.Sprintf(" ≤ %g", *number.Maximum)
	}
	components.TextField(pal, key, value, hint)
	ui.Dynamic(func() {
		if v := strings.TrimSpace(value.Get()); v != "" {
			if _, ok := number.Parse(v); !ok {
				ui.Text(hint).Style(style.FontSize(12), style.TextColor(pal.Danger))
			}
		}
	})
}

func (m *Message) questionCards() []*QuestionCardState {
	if m.Questions == nil {
		return m.LiveQuestions
	}
	return append(slices.Clone(m.LiveQuestions), m.Questions)
}

func (card *QuestionCardState) blocking(m *Message) bool {
	if card.Submitted || card.Skipped || card.ReplyAsMessage {
		return false
	}
	if card.backgroundPending {
		return true
	}
	if card.Responder != nil {
		return card.Responder.Pending()
	}
	return m.ThinkingLive && card.ID == "" && card.QuestionID != ""
}

// IDs include the message because some runners restart their question sequence each turn.
func questionCardID(message *Message, card *QuestionCardState) string {
	if card.ID != "" {
		return message.ID + "-" + card.ID
	}
	if card.QuestionID != "" {
		return message.ID + "-" + card.QuestionID
	}
	return message.ID + "-text"
}

func pendingTextQuestion(message *Message, thread *Thread) (*agent.QuestionPrompt, *QuestionCardState) {
	if n := len(thread.Messages); n == 0 || thread.Messages[n-1] != message {
		return nil, nil
	}
	if message.IsUser || message.ThinkingLive || thread.RunHandle != nil || thread.Status != StatusReady {
		return nil, nil
	}
	before, card, after := resolveMessageQuestions(thread, message, displayMessageText(thread, message))
	if card == nil || card.Submitted || card.QuestionID != "" {
		return nil, nil
	}
	return &agent.QuestionPrompt{BeforeText: before, Questions: card.Questions, AfterText: after, EndOffset: card.SourceEnd}, card
}

func (t *Thread) pendingQuestionCards(m *Message) []*QuestionCardState {
	var cards []*QuestionCardState
	last := len(t.Messages) > 0 && t.Messages[len(t.Messages)-1] == m
	for _, c := range m.questionCards() {
		if c.ReplyAsMessage {
			if last && !c.Submitted && !c.Skipped {
				cards = append(cards, c)
			}
		} else if c.blocking(m) && (c.backgroundPending || m.ThinkingLive && (c.Responder != nil || t.RunHandle != nil)) {
			cards = append(cards, c)
		}
	}
	return cards
}

func (t *Thread) refreshRequestStatus() {
	t.Status = t.taskState().Status()
	t.reportWorkflowProgress()
}

func (t *Thread) pendingAsyncQuestions() int {
	if len(t.Messages) == 0 {
		return 0
	}
	count := 0
	for _, card := range t.Messages[len(t.Messages)-1].LiveQuestions {
		if card.ReplyAsMessage && !card.Submitted && !card.Skipped {
			count++
		}
	}
	return count
}

// An empty ID selects the next pending request, prioritizing blocking questions.
func (t *Thread) findQuestion(id string) (*QuestionCardState, int) {
	var optional *QuestionCardState
	for i := len(t.Messages) - 1; i >= 0; i-- {
		m := t.Messages[i]
		if i != len(t.Messages)-1 && t.background == nil {
			break
		}
		for _, card := range t.pendingQuestionCards(m) {
			if id != "" && questionCardID(m, card) != id {
				continue
			}
			if !card.ReplyAsMessage {
				return card, i
			}
			if optional == nil {
				optional = card
			}
		}
	}
	if id != "" && optional == nil && len(t.Messages) > 0 {
		m := t.Messages[len(t.Messages)-1]
		if _, card := pendingTextQuestion(m, t); card != nil && questionCardID(m, card) == id {
			return card, len(t.Messages) - 1
		}
	}
	return optional, len(t.Messages) - 1
}

// Wait for the selected tab to mount before scrolling to the question.
func (a *App) revealThreadQuestion(th *Thread, id string) {
	tab := a.activeTab()
	if a.uiCtx == nil || tab == nil || tab.ThreadID != th.ID {
		return
	}
	a.uiCtx.Post(func() {
		if pane := a.focusedPane(); pane.currentTab() == tab && tab.ThreadID == th.ID {
			tab.revealQuestion(pane, th, id)
		}
	})
}

func (tab *ChatTab) revealQuestion(pane *ChatPane, th *Thread, id string) {
	c, index := th.findQuestion(id)
	if c == nil {
		return
	}
	if box, ok := tab.questionTargets[c]; ok {
		box.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Start})
		return
	}
	// A virtualized message may not be mounted until the list scrolls there.
	tab.jumpQuestion = c
	if pane.chatList != nil {
		pane.chatList.ScrollTo(index, style.Start)
	}
}

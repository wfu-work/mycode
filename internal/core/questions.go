package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
)

var (
	ErrQuestionClosed  = errors.New("question is no longer awaiting an answer")
	ErrQuestionAnswer  = errors.New("invalid questionnaire answers")
	ErrQuestionPending = errors.New("answer or dismiss the current question before sending another message")
)

type Questionnaire struct {
	Async      bool                 `json:"async,omitempty"`
	ID         string               `json:"id"`
	Items      []agent.QuestionItem `json:"items"`
	CanCancel  bool                 `json:"can_cancel"`
	BeforeText *string              `json:"before_text,omitempty"`
	AfterText  string               `json:"after_text,omitempty"`

	createdAt time.Time
	runnerID  string
	response  agent.QuestionResponder
	sourceEnd int
}

// PresentTextQuestion adds presentation metadata without hiding the original
// Markdown questionnaire from older remote clients.
func (m *Message) PresentTextQuestion(prompt agent.QuestionPrompt) {
	m.Questions = []Questionnaire{{
		ID: m.ID + "-text", Items: prompt.Questions, BeforeText: &prompt.BeforeText,
		AfterText: prompt.AfterText, sourceEnd: prompt.EndOffset,
	}}
}

func textQuestionMessage(thread *Thread) (Message, bool) {
	if thread.Status != "ready" || len(thread.Messages) == 0 || thread.Provider == string(agent.ProviderCodex) {
		return Message{}, false
	}
	message := thread.Messages[len(thread.Messages)-1]
	if message.Role != "assistant" || message.IsStreaming {
		return Message{}, false
	}
	prompt, ok := agent.ExtractQuestionPrompt(message.Text)
	if !ok {
		return Message{}, false
	}
	message.PresentTextQuestion(*prompt)
	return message, true
}

type AnswerQuestionInput struct {
	Answers []agent.QuestionAnswer `json:"answers"`
	Cancel  bool                   `json:"cancel"`
}

func (in AnswerQuestionInput) Validate(items []agent.QuestionItem, canCancel bool) bool {
	if in.Cancel {
		return canCancel && len(in.Answers) == 0
	}
	if len(in.Answers) != len(items) {
		return false
	}
	answered := false
	for i, item := range items {
		answer := in.Answers[i]
		other := item.TextInput != nil || strings.TrimSpace(answer.Other) != ""
		if item.Number != nil && other {
			if _, ok := item.Number.Parse(answer.Other); !ok {
				return false
			}
		}
		count := len(answer.Selected)
		if other {
			count++
		}
		if (other && item.HasOther) || (!item.MultiSelect && count > 1) || (item.Required && count == 0) {
			return false
		}
		seen := make(map[int]bool, len(answer.Selected))
		for _, choice := range answer.Selected {
			if choice < 0 || choice >= len(item.Options) || seen[choice] {
				return false
			}
			seen[choice] = true
		}
		answered = answered || count > 0
	}
	return answered
}

func (e *Engine) AnswerQuestion(ctx context.Context, threadID, questionID string, in AnswerQuestionInput) error {
	if strings.HasSuffix(questionID, "-text") || strings.HasSuffix(questionID, "-async") {
		_, err := e.sendMessage(ctx, threadID, SendMessageInput{}, questionID, in)
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	thread := e.findThreadLocked(threadID)
	if thread == nil {
		return ErrThreadNotFound
	}
	if len(thread.Messages) == 0 {
		return ErrQuestionClosed
	}
	message := &thread.Messages[len(thread.Messages)-1]
	if !message.IsStreaming {
		return ErrQuestionClosed
	}
	for i, question := range message.Questions {
		if question.ID != questionID || question.Async || !question.pending() {
			continue
		}
		if !in.Validate(question.Items, question.CanCancel) {
			return ErrQuestionAnswer
		}
		var handle *agent.RunHandle
		if run := e.activeRuns[threadID]; run != nil {
			handle = run.handle
		}
		if !question.reply(handle, in) {
			return ErrQuestionClosed
		}
		// Copy before mutation: thread detail can be encoding a previous snapshot.
		message.Questions = append(append([]Questionnaire(nil), message.Questions[:i]...), message.Questions[i+1:]...)
		thread.Status = e.taskStateLocked(thread).Status().Wire()
		e.reportWorkflowLocked(thread)
		e.Events().QuestionResolved(threadID)
		return nil
	}
	return ErrQuestionClosed
}

func (q Questionnaire) pending() bool {
	return q.response == nil || q.response.Pending()
}

func (m Message) hasPendingQuestion() bool {
	if !m.IsStreaming {
		return false
	}
	for _, question := range m.Questions {
		if !question.Async && question.pending() {
			return true
		}
	}
	return false
}

func (e *Engine) hasPendingApprovalLocked(threadID string) bool {
	for _, approval := range e.approvals {
		if approval.ThreadID == threadID && approval.Decision == "" {
			return true
		}
	}
	return false
}

func (q Questionnaire) reply(handle *agent.RunHandle, in AnswerQuestionInput) bool {
	if q.response != nil {
		if in.Cancel {
			return q.response.Reply(nil)
		}
		return q.response.Reply(in.Answers)
	}
	return handle != nil && handle.ResolveUserInput(q.runnerID, agent.FormatQuestionReply(q.Items, in.Answers, "Other"))
}

func (e *Engine) applyQuestionLocked(thread *Thread, message *Message, ev agent.Event) {
	if len(ev.Questions) > 0 && message.IsStreaming && ev.AsyncQuestionID != "" {
		message.AddAsyncQuestion(fmt.Sprintf("%s-%s-async", message.ID, randomHex(8)), ev.Questions, ev.Text, len(message.Text))
		message.Questions[len(message.Questions)-1].createdAt = time.Now().UTC()
		return
	}
	if len(ev.Questions) != 0 && message.IsStreaming && (ev.QuestionRequest != nil && ev.QuestionRequest.Pending() ||
		ev.QuestionRequest == nil && ev.QuestionID != "") {
		question := Questionnaire{
			ID: fmt.Sprintf("%s-%s", message.ID, randomHex(8)), Items: ev.Questions,
			createdAt: time.Now().UTC(), CanCancel: ev.QuestionRequest != nil, runnerID: ev.QuestionID, response: ev.QuestionRequest,
		}
		message.Questions = append(message.Questions, question)
		thread.Status = "waiting"
		return
	}
	pending := make([]Questionnaire, 0, len(message.Questions))
	for _, q := range message.Questions {
		if q.pending() {
			pending = append(pending, q)
		}
	}
	message.Questions = pending
	thread.Status = e.taskStateLocked(thread).Status().Wire()
}

func (m *Message) takeAsyncAnswer(id string, in AnswerQuestionInput) (string, error) {
	for i, q := range m.Questions {
		if !q.Async || q.ID != id {
			continue
		}
		if !in.Validate(q.Items, true) {
			return "", ErrQuestionAnswer
		}
		text := agent.FormatAsyncReply(q.Items, in.Answers)
		if !in.Cancel && strings.TrimSpace(text) == "" {
			return "", ErrQuestionAnswer
		}
		m.Questions = slices.Delete(slices.Clone(m.Questions), i, i+1)
		return text, nil
	}
	return "", ErrQuestionClosed
}

// AddAsyncQuestion leaves the original text intact for older clients. The
// optional split only hides an exact provider echo at the recorded offset.
func (m *Message) AddAsyncQuestion(id string, items []agent.QuestionItem, echo string, end int) {
	q := Questionnaire{ID: id, Items: items, Async: true, CanCancel: true}
	if echo != "" && end >= len(echo) && end <= len(m.Text) && strings.HasSuffix(m.Text[:end], echo) {
		before := strings.TrimRight(m.Text[:end-len(echo)], "\r\n")
		q.BeforeText = &before
		q.sourceEnd = end
		q.AfterText = strings.TrimLeft(m.Text[end:], "\r\n")
	}
	m.Questions = append(m.Questions, q)
}

// Text inferred from Markdown is not a live provider request. Only project
// structured questions still answerable via AnswerQuestion.
func appendPendingQuestions(dst []PendingQuestion, th *Thread) []PendingQuestion {
	if len(th.Messages) == 0 {
		return dst
	}
	m := th.Messages[len(th.Messages)-1]
	for _, q := range m.Questions {
		if q.ID != "" && !q.createdAt.IsZero() && (q.Async || m.IsStreaming && q.pending()) {
			dst = append(dst, PendingQuestion{ID: q.ID, ThreadID: th.ID, MessageID: m.ID, CreatedAt: q.createdAt})
		}
	}
	return dst
}

func (e *Engine) PendingSnapshot(ctx context.Context) (Snapshot, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var snap Snapshot
	for _, a := range e.approvals {
		snap.Approvals = append(snap.Approvals, *a)
	}
	for _, th := range e.threads {
		snap.Questions = appendPendingQuestions(snap.Questions, th)
	}
	snap.EventSeq = e.bus.Seq()
	return snap, ctx.Err()
}

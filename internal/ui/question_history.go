package mycodeui

import (
	"encoding/json"

	"mycode/internal/agent"
)

// History contains presentation data only. A fresh responder can only come from
// the runner or its replay journal, never from a saved request ID.
type savedQuestion struct {
	ID        string                 `json:"id"`
	Items     []agent.QuestionItem   `json:"items"`
	Answers   []agent.QuestionAnswer `json:"answers,omitempty"`
	Submitted bool                   `json:"submitted,omitempty"`
	Skipped   bool                   `json:"skipped,omitempty"`
	Async     bool                   `json:"async,omitempty"`
	Echo      string                 `json:"echo,omitempty"`
	Offset    int                    `json:"offset,omitempty"`
	ToolIndex int                    `json:"tool_index,omitempty"`
}

func (m *Message) savedQuestions() json.RawMessage {
	var saved []savedQuestion
	for _, c := range m.questionCards() {
		if c.ID == "" && c.QuestionID == "" {
			continue
		}
		q := savedQuestion{
			ID: c.ID, Items: agent.PublicQuestions(c.Questions),
			Submitted: c.Submitted, Skipped: c.Skipped, Async: c.ReplyAsMessage,
			Echo: c.SourceText, Offset: c.offset, ToolIndex: c.toolIndex,
		}
		if q.ID == "" {
			q.ID = "request-" + c.QuestionID
		}
		if c.Submitted {
			q.Answers = agent.PublicAnswers(q.Items, c.questionAnswers())
		}
		saved = append(saved, q)
	}
	if len(saved) == 0 {
		return nil
	}
	data, _ := json.Marshal(saved)
	return data
}

func (m *Message) restoreQuestions(data json.RawMessage) {
	var saved []savedQuestion
	if len(data) == 0 || json.Unmarshal(data, &saved) != nil {
		return
	}
	for _, q := range saved {
		if q.ID == "" || len(q.Items) == 0 {
			continue
		}
		c := newQuestionCardState(q.Items, true)
		c.ID, c.ReplyAsMessage = q.ID, q.Async
		c.offset, c.toolIndex = min(len(m.Text), max(0, q.Offset)), max(0, q.ToolIndex)
		c.SourceText, c.SourceEnd = q.Echo, c.offset
		if q.Submitted {
			c.setAnswers(q.Answers, false)
		} else {
			c.Skipped = q.Skipped || !q.Async
		}
		m.LiveQuestions = append(m.LiveQuestions, c)
	}
}

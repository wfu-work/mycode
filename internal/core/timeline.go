package core

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui/markdown/parser"
)

// TimelineEntry is an ordered transcript section for native companion clients.
type TimelineEntry struct {
	Stage      *ActivityStage `json:"stage,omitempty"`
	ID         string         `json:"id"`
	Kind       string         `json:"kind"` // "text", "activity", or "question"
	Text       string         `json:"text,omitempty"`
	Tools      []ToolCall     `json:"tools,omitempty"`
	QuestionID string         `json:"question_id,omitempty"`
}

// SetTimelineActivities captures the ordered activities for a remote snapshot.
func (m *Message) SetTimelineActivities(activities []ToolCall, recorded bool) {
	m.activities = activities
	m.TimelineRecorded = recorded
}

func (m Message) MarshalJSON() ([]byte, error) {
	// Projection parses Markdown. Do it during response encoding, outside
	// the desktop UI thread and the headless engine's snapshot lock.
	m.buildTimeline()
	type wireMessage Message
	return json.Marshal(wireMessage(m))
}

func (m *Message) buildTimeline() {
	if m.Role != "assistant" {
		return
	}
	prose := TurnProse{Before: m.Text}
	var questionID string
	var async []Questionnaire
	for _, card := range m.Questions {
		if card.BeforeText != nil && card.sourceEnd > 0 && card.sourceEnd <= len(m.Text) {
			if card.Async {
				async = append(async, card)
				continue
			}
			prose = TurnProse{Before: *card.BeforeText, After: card.AfterText, QuestionEnd: card.sourceEnd}
			questionID = card.ID
			break
		}
	}
	groups := GroupActivities(m.Text, prose, m.activities, m.TimelineRecorded || len(async) > 0 || slices.ContainsFunc(m.activities, func(t ToolCall) bool {
		return t.Browser != nil || t.compaction() || t.StagePlan != "" || t.PublicSummary
	}), func(tool ToolCall) int { return tool.TextOffset })
	if len(groups) == 0 && len(async) == 0 {
		return
	}

	var entries []TimelineEntry
	addText := func(id, text string) {
		if strings.TrimSpace(text) != "" {
			entries = append(entries, TimelineEntry{ID: id, Kind: "text", Text: text})
		}
	}
	addQuestion := func(id string) {
		entries = append(entries, TimelineEntry{ID: "question-" + id, Kind: "question", QuestionID: id})
	}
	// Async echoes and tool offsets both refer to the original reply. Consume
	// those ranges once so later cards never repeat earlier prose or tools.
	cursor := 0
	addProse := func(id, text string, end int) {
		if len(async) == 0 {
			addText(id, text)
			return
		}
		for len(async) > 0 {
			card := async[0]
			start := len(*card.BeforeText)
			if start >= end {
				break
			}
			if cursor < start {
				addText("before-question-"+card.ID, strings.Trim(m.Text[cursor:start], "\r\n"))
			}
			cursor = end
			if card.sourceEnd > end {
				return
			}
			addQuestion(card.ID)
			cursor = card.sourceEnd
			async = async[1:]
		}
		addText(id, strings.Trim(m.Text[cursor:end], "\r\n"))
		cursor = end
	}
	approvals := m.Approvals
	if len(m.pendingApprovals) != 0 {
		approvals = slices.Concat(approvals, m.pendingApprovals)
	}
	for gi, group := range groups {
		if group.Question {
			addText("before-question", group.Prose)
			addQuestion(questionID)
			continue
		}
		id := group.Items[0].ID
		addProse("before-"+id, group.Prose, group.End)
		for i := range group.Items {
			tool := &group.Items[i]
			if tool.Kind != "reasoning" && tool.Kind != "status" && tool.Action != "" {
				tool.Kind = string(tool.Action)
			}
		}
		prose := group.Prose
		if len(async) > 0 || len(m.Questions) > 0 {
			prose = ""
			if n := len(entries); n > 0 && entries[n-1].Kind == "text" && entries[n-1].ID == "before-"+id {
				prose = entries[n-1].Text
			}
		}
		for items := group.Items; len(items) > 0; {
			end := 1
			for end < len(items) && SameStage(items[0], items[end]) {
				end++
			}
			last := gi == len(groups)-1 && end == len(items)
			waiting := false
			for _, a := range approvals {
				if a.Decision != "" && a.Decision != "pending" {
					continue
				}
				if a.ToolID == "" && last || slices.ContainsFunc(items[:end], func(t ToolCall) bool { return a.ToolID != "" && a.ToolID == t.ID }) {
					waiting = true
					break
				}
			}
			stage := SummarizeActivity(prose, items[:end], m.IsStreaming, waiting)
			entries = append(entries, TimelineEntry{ID: "activity-" + items[0].ID, Kind: "activity", Tools: items[:end], Stage: stage})
			prose = ""
			items = items[end:]
		}
	}
	var last ActivityGroup[ToolCall]
	if len(groups) > 0 {
		last = groups[len(groups)-1]
	}
	if last.AfterQuestion {
		addText("tail", prose.After[last.End:])
	} else {
		addProse("tail", prose.Before[last.End:], len(prose.Before))
		if questionID != "" {
			addQuestion(questionID)
			addText("after-question", prose.After)
		}
	}
	m.Timeline = entries
}

// TurnProse describes the display text around a questionnaire in a reply.
type TurnProse struct {
	Before, After string
	QuestionEnd   int
}

// ActivityGroup holds activity and the prose immediately preceding it.
type ActivityGroup[T any] struct {
	Prose         string
	End           int
	Items         []T
	Question      bool
	AfterQuestion bool
}

// GroupActivities splits raw transcript prose at activity positions. It holds
// tables and code fences together and accounts for parsed questionnaire prose.
func GroupActivities[T any](raw string, reply TurnProse, items []T, includePrefix bool, position func(T) int) []ActivityGroup[T] {
	if len(items) == 0 {
		return nil
	}
	byOffset := func(a, b T) int { return cmp.Compare(position(a), position(b)) }
	if !slices.IsSortedFunc(items, byOffset) {
		// A provider snapshot can supply an earlier activity after newer events.
		items = slices.Clone(items)
		slices.SortStableFunc(items, byOffset)
	}
	last := min(len(raw), max(0, position(items[len(items)-1])))
	if !includePrefix && strings.TrimSpace(raw[:last]) == "" {
		// Older turns have no recorded positions. The work log can still show
		// all their activity together, as it does for work before the first reply.
		return nil
	}
	var groups []ActivityGroup[T]
	prose, rawBase, afterQuestion := reply.Before, 0, false
	questionEnd := reply.QuestionEnd
	afterStart := len(raw)
	if questionEnd > 0 && questionEnd <= len(raw) {
		afterStart -= len(strings.TrimLeft(raw[questionEnd:], " \t\r\n"))
	}
	samePrefix := strings.HasPrefix(raw, prose)
	var doc *parser.Document
	if strings.Contains(raw, "```") || strings.Contains(raw, "~~~") || strings.Contains(raw, "|") {
		doc = parser.New(parser.Default)
		doc.Set(raw)
	}
	start, rawEnd, proseEnd := 0, 0, 0
	appendGroup := func(items []T) {
		if !afterQuestion && questionEnd > 0 && rawEnd >= questionEnd {
			groups = append(groups, ActivityGroup[T]{Prose: strings.Trim(prose[proseEnd:], "\r\n"), Question: true})
			prose, rawBase, proseEnd, afterQuestion = reply.After, afterStart, 0, true
			samePrefix = strings.HasPrefix(raw[rawBase:], prose)
		}
		offset := max(0, rawEnd-rawBase)
		next := min(len(prose), offset)
		if !samePrefix {
			next = max(proseEnd, proseOffset(raw[rawBase:], prose, offset))
		}
		groups = append(groups, ActivityGroup[T]{
			Prose: strings.Trim(prose[proseEnd:next], "\r\n"), End: next,
			Items: slices.Clone(items), AfterQuestion: afterQuestion,
		})
		proseEnd = next
	}
	for i, item := range items {
		offset := min(len(raw), max(rawEnd, position(item)))
		if doc != nil {
			offset = max(rawEnd, activityMarkdownOffset(doc, offset))
		}
		if i > 0 && strings.TrimSpace(raw[rawEnd:offset]) != "" {
			appendGroup(items[start:i])
			start = i
		}
		rawEnd = offset
	}
	appendGroup(items[start:])
	return groups
}

func activityMarkdownOffset(doc *parser.Document, offset int) int {
	// Activity inside a fence or table belongs before its enclosing block.
	// Splitting there would leave neither Markdown view with a complete block.
	for i := range doc.Children(0) {
		block := doc.Block(i)
		if block.Start >= offset {
			break
		}
		if offset <= block.End {
			for j := i; j < block.Next; j++ {
				part := doc.Block(j)
				if (part.Fenced || part.Kind == parser.Table) && part.Start < offset &&
					(offset < part.End || (offset == part.End && part.Open)) {
					return block.Start
				}
			}
		}
	}
	return offset
}

func proseOffset(raw, prose string, offset int) int {
	// Question cards can take the trailing questionnaire out of the Markdown
	// and normalize line endings. Activity offsets still refer to the raw text.
	prefix := raw[:offset]
	if strings.HasPrefix(prose, prefix) {
		return offset
	}
	if normalized := strings.ReplaceAll(prefix, "\r\n", "\n"); strings.HasPrefix(prose, normalized) {
		return len(normalized)
	}
	return len(prose)
}

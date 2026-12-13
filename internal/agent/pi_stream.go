package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

type piStream struct {
	sessionID string
	usage     UsageStats
	turnError string
	aborted   bool
	message   int
	blocks    map[int]*piBlock
	proposed  map[int]*piToolCall
	retrying  bool
}

type piBlock struct {
	kind EventKind
	text strings.Builder
}

type piToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	draft     string
}

type piContent struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Thinking string `json:"thinking"`
	Data     string `json:"data"`
	MIMEType string `json:"mimeType"`
}

type piUsage struct {
	Input       int `json:"input"`
	Output      int `json:"output"`
	CacheRead   int `json:"cacheRead"`
	TotalTokens int `json:"totalTokens"`
	Cost        struct {
		Total float64 `json:"total"`
	} `json:"cost"`
}

type piMessage struct {
	Role         string          `json:"role"`
	StopReason   string          `json:"stopReason"`
	ErrorMessage string          `json:"errorMessage"`
	Content      json.RawMessage `json:"content"`
	Usage        *piUsage        `json:"usage"`
}

type piEvent struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Assistant struct {
		Type         string     `json:"type"`
		ContentIndex int        `json:"contentIndex"`
		Delta        string     `json:"delta"`
		Content      string     `json:"content"`
		ID           string     `json:"id"`
		ToolName     string     `json:"toolName"`
		ToolCall     piToolCall `json:"toolCall"`
	} `json:"assistantMessageEvent"`
	Message      piMessage       `json:"message"`
	Usage        *piUsage        `json:"usage"`
	ToolID       string          `json:"toolCallId"`
	ToolParentID string          `json:"parentToolCallId"`
	ToolName     string          `json:"toolName"`
	Args         json.RawMessage `json:"args"`
	IsError      bool            `json:"isError"`
	DurationMS   *float64        `json:"durationMs"`
	Partial      json.RawMessage `json:"partialResult"`
	Result       json.RawMessage `json:"result"`
	Entry        struct {
		Type       string `json:"type"`
		CustomType string `json:"customType"`
	} `json:"entry"`
	Name         string   `json:"name"`
	Level        string   `json:"level"`
	Reason       string   `json:"reason"`
	Source       string   `json:"source"`
	ErrorMessage string   `json:"errorMessage"`
	FinalError   string   `json:"finalError"`
	Aborted      bool     `json:"aborted"`
	WillRetry    bool     `json:"willRetry"`
	Success      bool     `json:"success"`
	Attempt      int      `json:"attempt"`
	MaxAttempts  int      `json:"maxAttempts"`
	DelayMS      int      `json:"delayMs"`
	Steering     []string `json:"steering"`
	FollowUp     []string `json:"followUp"`
}

func (p *piStream) parse(line string, emit func(Event)) {
	var e piEvent
	if json.Unmarshal([]byte(line), &e) != nil {
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(strings.TrimSpace(line), "{") {
			emit(Event{Kind: EventLog, Text: line})
		}
		return
	}
	switch e.Type {
	case "session":
		p.sessionID = e.ID
	case "agent_start":
		p.turnError = ""
		p.aborted = false
	case "message_start":
		if e.Message.Role == "assistant" {
			if p.retrying {
				// An automatic retry replaces only the failed response, not prior turns.
				for index, block := range p.blocks {
					p.block(index, block.kind, "", true, emit)
				}
				p.retrying = false
			}
			p.discardProposed(emit)
			p.message++
			p.blocks = nil
		}
	case "message_update":
		a := e.Assistant
		switch a.Type {
		case "text_delta":
			p.block(a.ContentIndex, EventText, a.Delta, false, emit)
		case "thinking_delta":
			p.block(a.ContentIndex, EventThinking, a.Delta, false, emit)
		case "text_end":
			p.block(a.ContentIndex, EventText, a.Content, true, emit)
		case "thinking_end":
			p.block(a.ContentIndex, EventThinking, a.Content, true, emit)
		case "toolcall_start":
			p.propose(a.ContentIndex, piToolCall{ID: a.ID, Name: a.ToolName}, emit)
		case "toolcall_delta":
			if call := p.proposed[a.ContentIndex]; call != nil && len(call.draft) < 6000 {
				call.draft = truncateBlock(call.draft+a.Delta, 6000)
				emit(Event{Kind: EventToolUpdate, ToolID: call.ID, ToolDetail: call.draft})
			}
		case "toolcall_end":
			p.propose(a.ContentIndex, a.ToolCall, emit)
		}
		if e.Usage != nil && (e.Usage.TotalTokens > 0 || e.Usage.Cost.Total > 0) {
			usage := p.usage
			e.Usage.addTo(&usage)
			emit(Event{Kind: EventUsage, Usage: &usage})
		}
	case "message_end":
		if e.Message.Role == "assistant" {
			p.endMessage(e.Message, emit)
		}
	case "tool_execution_start", "tool_execution_update", "tool_execution_end":
		for index, call := range p.proposed {
			if call.ID == e.ToolID {
				delete(p.proposed, index)
				break
			}
		}
		e.tool(emit)
	case "agent_end":
		p.retrying = p.retrying || e.WillRetry
	case "agent_settled":
		p.aborted = e.Aborted
	default:
		p.status(e, emit)
	}
}

func (p *piStream) propose(index int, call piToolCall, emit func(Event)) {
	if call.ID == "" || call.Name == "" {
		return
	}
	if p.proposed == nil {
		p.proposed = make(map[int]*piToolCall)
	}
	if old := p.proposed[index]; old != nil && old.ID != call.ID {
		emit(Event{Kind: EventToolDiscard, ToolID: old.ID})
	}
	p.proposed[index] = &call
	ev := piToolStart(call.ID, "", call.Name, call.Arguments)
	ev.BlockID = p.blockID(index, EventToolStart)
	// The execution frame reuses the same ID, so the preview becomes the running row.
	emit(ev)
}

func (p *piStream) discardProposed(emit func(Event)) {
	for _, call := range p.proposed {
		emit(Event{Kind: EventToolDiscard, ToolID: call.ID})
	}
	p.proposed = nil
}

func (p *piStream) block(index int, kind EventKind, text string, replace bool, emit func(Event)) {
	old := p.blocks[index]
	if index < 0 || (replace && old != nil && old.text.String() == text) || (old == nil && text == "") || (!replace && text == "") {
		return
	}
	if p.blocks == nil {
		p.blocks = make(map[int]*piBlock)
	}
	if old == nil || replace {
		old = &piBlock{kind: kind}
		p.blocks[index] = old
	}
	old.text.WriteString(text)
	emit(Event{Kind: kind, BlockID: p.blockID(index, kind), Text: text, ReplaceBlock: replace})
}

func (p *piStream) blockID(index int, kind EventKind) string {
	return fmt.Sprintf("pi-%010d-%010d-%d", p.message, index, kind)
}

func (p *piStream) endMessage(m piMessage, emit func(Event)) {
	if p.sessionID != "" {
		// Older Pi versions don't create the session file until the first assistant message.
		emit(Event{Kind: EventSession, SessionID: p.sessionID})
		p.sessionID = ""
	}
	// Correct existing blocks in place; later messages and tool rows keep their positions.
	var content []piContent
	if len(m.Content) > 0 && json.Unmarshal(m.Content, &content) == nil {
		for index, block := range p.blocks {
			if index >= len(content) || (block.kind == EventText && content[index].Type != "text") || (block.kind == EventThinking && content[index].Type != "thinking") {
				p.block(index, block.kind, "", true, emit)
				delete(p.blocks, index)
			}
		}
		for index, block := range content {
			switch block.Type {
			case "text":
				p.block(index, EventText, block.Text, true, emit)
			case "thinking":
				p.block(index, EventThinking, block.Thinking, true, emit)
			}
		}
	}
	p.aborted = m.StopReason == "aborted"
	p.turnError = ""
	if m.StopReason == "error" || m.StopReason == "length" {
		p.turnError = firstNonEmpty(m.ErrorMessage, "Pi response stopped: "+m.StopReason)
	}
	if u := m.Usage; u != nil {
		u.addTo(&p.usage)
		usage := p.usage
		emit(Event{Kind: EventUsage, Usage: &usage})
	}
}

func (u *piUsage) addTo(total *UsageStats) {
	total.InputTokens += u.Input
	total.OutputTokens += u.Output
	total.CachedTokens += u.CacheRead
	total.TotalTokens += u.TotalTokens
	total.CostUSD += u.Cost.Total
}

func (e piEvent) tool(emit func(Event)) {
	ev := Event{ToolID: e.ToolID, ToolParentID: e.ToolParentID}
	switch e.Type {
	case "tool_execution_start":
		ev = piToolStart(e.ToolID, e.ToolParentID, e.ToolName, e.Args)
		emit(ev)
		emit(Event{Kind: EventLog, Text: "$ " + ev.ToolLabel})
	case "tool_execution_update":
		ev.Kind = EventToolUpdate
		piToolOutput(e.Partial, &ev)
		emit(ev)
	case "tool_execution_end":
		ev.ToolLabel = e.ToolName
		ev.Kind, ev.ToolError = EventToolEnd, e.IsError
		if e.DurationMS != nil && *e.DurationMS >= 0 {
			ev.ToolMeta = (time.Duration(*e.DurationMS * float64(time.Millisecond))).Round(time.Millisecond).String()
		}
		piToolOutput(e.Result, &ev)
		emit(ev)
	}
}

func piToolStart(id, parent, name string, args json.RawMessage) Event {
	sem := SemanticizeToolCall(name, "", "", args)
	return Event{Kind: EventToolStart, ToolID: id, ToolParentID: parent,
		ToolKind: sem.Kind, ToolAction: sem.Action, ToolTarget: sem.Target, ToolSummary: sem.Summary,
		ToolLabel: sem.Label, ToolCommand: toolCommand(args), ToolDetail: formatToolInput(args)}
}

func piToolOutput(raw json.RawMessage, ev *Event) {
	var result struct {
		Content []piContent     `json:"content"`
		Details json.RawMessage `json:"details"`
	}
	if len(raw) == 0 || string(raw) == "null" {
		return
	}
	// A result is a snapshot, including an explicitly empty image list.
	ev.ToolImages = []string{}
	if json.Unmarshal(raw, &result) != nil {
		ev.ToolDetail = extractToolResultText(raw)
		return
	}
	var text []string
	for _, block := range result.Content {
		switch block.Type {
		case "text":
			text = append(text, block.Text)
		case "image":
			if path := saveBase64Image(block.MIMEType, block.Data); path != "" && !slices.Contains(ev.ToolImages, path) {
				ev.ToolImages = append(ev.ToolImages, path)
			}
		}
	}
	ev.ToolDetail = truncateBlock(strings.Join(text, "\n"), 6000)
	if len(result.Details) > 0 && string(result.Details) != "null" {
		var details bytes.Buffer
		if json.Indent(&details, result.Details, "", "  ") == nil {
			ev.ToolDetail = strings.TrimSpace(ev.ToolDetail + "\n\n" + truncateBlock(details.String(), 6000))
		}
	}
}

func (p *piStream) status(e piEvent, emit func(Event)) {
	status := func(key, detail string, args map[string]any) {
		emit(Event{Kind: EventStatus, StatusKey: key, StatusArgs: args, ToolDetail: truncateBlock(detail, 6000)})
	}
	switch e.Type {
	case "auto_retry_start", "summarization_retry_scheduled":
		key := "pi.status.retry"
		if e.Type == "summarization_retry_scheduled" {
			key = "pi.status.summaryRetry"
		} else {
			p.retrying = true
		}
		status(key, e.ErrorMessage, map[string]any{"attempt": e.Attempt, "max": e.MaxAttempts, "delay": (time.Duration(e.DelayMS) * time.Millisecond).String()})
	case "auto_retry_end":
		if e.Success {
			status("pi.status.retryRecovered", "", nil)
		} else {
			p.turnError = firstNonEmpty(e.FinalError, p.turnError)
			status("pi.status.retryFailed", e.FinalError, nil)
		}
	case "compaction_start":
		status("pi.status.compacting", e.Reason, nil)
	case "compaction_end":
		var result struct {
			Summary string `json:"summary"`
		}
		switch {
		case e.Aborted:
			status("pi.status.compactionCancelled", "", nil)
		case len(e.Result) > 0 && string(e.Result) != "null" && json.Unmarshal(e.Result, &result) == nil:
			status("chat.statusContextCompacted", result.Summary, nil)
		case e.ErrorMessage != "":
			status("pi.status.compactionFailed", e.ErrorMessage, nil)
		}
	case "summarization_retry_attempt_start":
		status("pi.status.summaryRetryStarted", e.Source, nil)
	case "summarization_retry_finished":
		status("pi.status.summaryRetryFinished", "", nil)
	case "queue_update":
		detail := strings.Join(append(slices.Clone(e.Steering), e.FollowUp...), "\n\n")
		status("pi.status.queue", detail, map[string]any{"steering": len(e.Steering), "followUp": len(e.FollowUp)})
	case "session_info_changed":
		if name := strings.TrimSpace(e.Name); name == "" {
			status("pi.status.nameCleared", "", nil)
		} else {
			status("pi.status.name", "", map[string]any{"name": name})
			emit(Event{Kind: EventSessionInfo, SessionTitle: name})
		}
	case "thinking_level_changed":
		status("pi.status.thinking", "", map[string]any{"level": e.Level})
	case "entry_appended":
		if e.Entry.CustomType != "" || e.Entry.Type == "custom" || e.Entry.Type == "custom_message" {
			status("pi.status.extensionEntry", e.Entry.CustomType, nil)
		}
	}
}

func (p *piStream) finish(done Event, emit func(Event)) {
	p.discardProposed(emit)
	if done.Outcome == "" {
		if p.aborted {
			done.Outcome = TurnCancelled
		} else if p.turnError != "" {
			emit(Event{Kind: EventError, Err: p.turnError})
		}
	}
	emit(done)
}

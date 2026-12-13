package agent

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"time"
)

type piRPC struct {
	ctx      context.Context
	stdin    *os.File
	prompt   map[string]any
	stream   piStream
	legacy   bool
	ended    bool
	finished bool
}

func startPiRPC(ctx context.Context, bin string, req RunRequest, emit func(Event)) (*RunHandle, error) {
	prompt := map[string]any{"type": "prompt", "message": req.Prompt}
	var images []map[string]any
	for _, path := range req.Images {
		mime, data, err := readPromptImage(path)
		if err != nil {
			return nil, err
		}
		images = append(images, map[string]any{"type": "image", "mimeType": mime, "data": data})
	}
	if len(images) > 0 {
		prompt["images"] = images
	}
	// The RPC child keeps reading stdin for dialog replies until the run settles.
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	dialogs, cancel := context.WithCancel(ctx)
	rpc := &piRPC{ctx: dialogs, stdin: writer, prompt: prompt}
	if emit == nil {
		emit = func(Event) {}
	}
	handle, err := startSubprocess(ctx, bin, buildPiArgs(req, true), req, reader, rpc.parse, func(event Event) {
		if event.Kind != EventDone {
			emit(event)
			return
		}
		cancel()
		_ = writer.Close()
		if !rpc.finished && event.Outcome == "" && rpc.stream.turnError == "" {
			rpc.stream.turnError = "Pi exited before completing the prompt"
		}
		rpc.stream.finish(event, emit)
	})
	if err != nil {
		cancel()
		_ = writer.Close()
		return nil, err
	}
	if err := json.NewEncoder(writer).Encode(map[string]string{"type": "get_state"}); err != nil {
		handle.Cancel()
		return nil, err
	}
	return handle, nil
}

func (p *piRPC) parse(line string, emit func(Event)) {
	if p.finished {
		return
	}
	var frame struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Success bool   `json:"success"`
		Error   string `json:"error"`
		Data    struct {
			SessionID   string `json:"sessionId"`
			Disposition string `json:"disposition"`
		} `json:"data"`
		WillRetry bool `json:"willRetry"`
	}
	if json.Unmarshal([]byte(line), &frame) != nil {
		p.stream.parse(line, emit)
		return
	}
	switch frame.Type {
	case "extension_ui_request":
		handlePiDialog(p.ctx, p.stdin, []byte(line), emit)
		return
	case "response":
		if !frame.Success {
			p.stream.turnError = firstNonEmpty(frame.Error, "Pi "+frame.Command+" failed")
		} else if frame.Command == "get_state" && p.prompt != nil {
			p.stream.sessionID = frame.Data.SessionID
			err := json.NewEncoder(p.stdin).Encode(p.prompt)
			p.prompt = nil
			if err == nil {
				return
			}
			p.stream.turnError = err.Error()
		} else if frame.Command == "prompt" {
			// Current Pi acknowledges acceptance before retries and follow-ups.
			// Older versions omit disposition and only send agent_end.
			p.legacy = frame.Data.Disposition == ""
			if frame.Data.Disposition != "handled" && !(p.legacy && p.ended) {
				return
			}
		} else {
			return
		}
	default:
		p.stream.parse(line, emit)
		if frame.Type == "agent_end" {
			p.ended = !frame.WillRetry
		}
		if frame.Type != "agent_settled" && !(frame.Type == "agent_end" && p.legacy && p.ended) {
			return
		}
	}
	p.finished = true
	_ = p.stdin.Close()
}

type piDialog struct {
	ID          json.RawMessage `json:"id"`
	Method      string          `json:"method"`
	Title       string          `json:"title"`
	Message     string          `json:"message"`
	Options     []string        `json:"options"`
	Prefill     string          `json:"prefill"`
	Placeholder string          `json:"placeholder"`
	Timeout     int64           `json:"timeout"`
}

func handlePiDialog(ctx context.Context, stdin io.Writer, raw []byte, emit func(Event)) {
	var d piDialog
	err := json.Unmarshal(raw, &d)
	if len(d.ID) == 0 || string(d.ID) == "null" {
		return
	}
	switch d.Method {
	case "notify", "setStatus", "setWidget", "setTitle", "set_editor_text":
		return
	}
	send := func(response any) {
		fields := response.(map[string]any)
		fields["type"] = "extension_ui_response"
		fields["id"] = d.ID
		_ = json.NewEncoder(stdin).Encode(fields)
	}
	cancelled := map[string]any{"cancelled": true}
	// Command discovery has no visible turn on which to ask the user.
	if emit == nil || err != nil {
		send(cancelled)
		return
	}
	item := QuestionItem{Prompt: questionPrompt(d.Title, d.Message), Required: true}
	switch d.Method {
	case "select":
		if len(d.Options) == 0 {
			send(cancelled)
			return
		}
		for i, label := range d.Options {
			item.Options = append(item.Options, buildQuestionOption(i+1, label))
		}
		item.HasOther = true
	case "confirm":
		item.Options = yesNoOptions()
		item.HasOther = true
	case "input", "editor":
		item.TextInput = &QuestionTextInput{Multiline: d.Method == "editor", Prefill: d.Prefill, Placeholder: d.Placeholder}
	default:
		send(cancelled)
		return
	}
	reply := newQuestionRequest(ctx, func(answers []QuestionAnswer) (any, bool) {
		if answers == nil {
			return cancelled, true
		}
		if len(answers) != 1 {
			return nil, false
		}
		answer := answers[0]
		if item.TextInput != nil {
			return map[string]any{"value": answer.Other}, len(answer.Selected) == 0
		}
		if len(answer.Selected) != 1 || answer.Selected[0] < 0 || answer.Selected[0] >= len(item.Options) || answer.Other != "" {
			return nil, false
		}
		idx := answer.Selected[0]
		if d.Method == "confirm" {
			return map[string]any{"confirmed": idx == 0}, true
		}
		return map[string]any{"value": d.Options[idx]}, true
	}, send)
	if d.Timeout > 0 {
		timer := time.AfterFunc(time.Duration(d.Timeout)*time.Millisecond, reply.cancel)
		context.AfterFunc(reply.ctx, func() { timer.Stop() })
	}
	emit(Event{Kind: EventQuestions, Questions: []QuestionItem{item}, QuestionRequest: reply})
}

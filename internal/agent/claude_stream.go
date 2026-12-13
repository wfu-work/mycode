package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type claudeControlRequest struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id"`
	Response  struct {
		Subtype   string `json:"subtype"`
		RequestID string `json:"request_id"`
	} `json:"response"`
	Request struct {
		Subtype               string          `json:"subtype"`
		ToolName              string          `json:"tool_name"`
		ToolUseID             string          `json:"tool_use_id"`
		Input                 json.RawMessage `json:"input"`
		PermissionSuggestions json.RawMessage `json:"permission_suggestions"`
		BlockedPath           string          `json:"blocked_path"`
		DecisionReason        string          `json:"decision_reason"`
	} `json:"request"`
}

type claudePendingApproval struct {
	requestID   string
	rawInput    json.RawMessage
	suggestions json.RawMessage
	ch          chan ApprovalDecision
}

type claudePendingQuestion struct {
	requestID string
	rawInput  json.RawMessage
	questions []QuestionItem
	reply     *questionRequest
}

// startClaudeStream runs Claude Code over bidirectional `--input-format stream-json`
// + `--output-format stream-json` + `--permission-prompt-tool stdio`. This enables:
//   - native multimodal base64 image blocks in user turns
//   - interactive ApprovalCard prompts for `can_use_tool` control requests
//   - live interactive AskUserQuestion replies within the same turn
//   - in-flight steering messages and graceful interrupt requests
func startClaudeStream(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return startClaudeStreamWithArgs(ctx, binPath, buildClaudeStreamArgs(req), req, onEvent)
}

func startClaudeStreamWithArgs(
	ctx context.Context,
	binPath string,
	args []string,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	runCtx, cancelCtx := context.WithCancel(ctx)
	cmd, err := newCLIProcess(req, binPath, args, nil)
	if err != nil {
		cancelCtx()
		return nil, err
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancelCtx()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancelCtx()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancelCtx()
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		cancelCtx()
		return nil, err
	}

	var (
		stdinMu          sync.Mutex
		stdinClosed      bool
		permMu           sync.Mutex
		permSeq          int
		pendingPerms     = map[string]*claudePendingApproval{}
		questionMu       sync.Mutex
		questionSeq      int
		pendingQuestions = map[string]*claudePendingQuestion{}
		tasks            taskList
		pendingTurns     atomic.Int32
		turnActive       atomic.Bool
		done             = make(chan struct{})
	)
	pendingTurns.Store(1)
	turnActive.Store(true)

	writeJSON := func(v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		raw = append(raw, '\n')
		stdinMu.Lock()
		defer stdinMu.Unlock()
		if stdinClosed {
			return io.ErrClosedPipe
		}
		_, err = stdin.Write(raw)
		return err
	}

	closeStdin := func() {
		stdinMu.Lock()
		if !stdinClosed {
			stdinClosed = true
			_ = stdin.Close()
		}
		stdinMu.Unlock()
	}

	var cancelOnce sync.Once
	cancelAll := func() {
		cancelOnce.Do(func() {
			turnActive.Store(false)
			_ = writeJSON(map[string]any{
				"type":       "control_request",
				"request_id": "mycode-interrupt",
				"request": map[string]any{
					"subtype": "interrupt",
				},
			})
			closeStdin()
			cancelCtx()
			_ = cmd.kill()
		})
	}

	resolveApproval := func(approvalID string, decision ApprovalDecision) bool {
		permMu.Lock()
		p, ok := pendingPerms[approvalID]
		if ok && runCtx.Err() == nil {
			delete(pendingPerms, approvalID)
		} else {
			ok = false
		}
		permMu.Unlock()
		if !ok {
			return false
		}
		p.ch <- decision
		return true
	}

	resolveUserInput := func(questionID string, answer string) bool {
		questionMu.Lock()
		q, ok := pendingQuestions[questionID]
		if ok && runCtx.Err() == nil {
			delete(pendingQuestions, questionID)
		} else {
			ok = false
		}
		questionMu.Unlock()
		if !ok {
			return false
		}
		return q.reply.offer(map[string]any{"behavior": "allow", "updatedInput": mergeClaudeQuestionAnswers(q.rawInput, q.questions, answer)})
	}

	steerTurn := func(prompt string, images []string) bool {
		if runCtx.Err() != nil || !turnActive.Load() {
			return false
		}
		msg := buildClaudeUserMessage(prompt, images)
		pendingTurns.Add(1)
		if err := writeJSON(msg); err != nil {
			pendingTurns.Add(-1)
			return false
		}
		return true
	}

	stopWatch := context.AfterFunc(runCtx, cancelAll)

	// Write the initial user prompt (including any native base64 images) immediately.
	if err := writeJSON(buildClaudeUserMessage(req.Prompt, req.Images)); err != nil {
		cancelAll()
		stopWatch()
		close(done)
		return nil, fmt.Errorf("claude stream write prompt: %w", err)
	}

	go func() {
		defer close(done)
		defer cancelCtx()
		defer stopWatch()

		var (
			wg          sync.WaitGroup
			stderrLines []string
			stderrMu    sync.Mutex
		)
		emit := func(ev Event) {
			if onEvent != nil {
				onEvent(ev)
			}
		}

		parseLine := claudeParserForSession(req)

		handleControlRequest := func(cr claudeControlRequest) {
			if cr.RequestID == "" {
				return
			}
			if cr.Request.Subtype != "can_use_tool" {
				_ = writeJSON(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "error",
						"request_id": cr.RequestID,
						"error":      "unsupported control request subtype: " + cr.Request.Subtype,
					},
				})
				return
			}

			if strings.EqualFold(cr.Request.ToolName, "AskUserQuestion") {
				send := func(response any) {
					_ = writeJSON(map[string]any{
						"type":     "control_response",
						"response": map[string]any{"subtype": "success", "request_id": cr.RequestID, "response": response},
					})
				}
				deny := map[string]any{"behavior": "deny", "message": "The user did not answer the question."}
				items := ParseStructuredQuestions(cr.Request.Input)
				if len(items) == 0 {
					send(deny)
					return
				}
				for i := range items {
					items[i].Required = true
				}
				reply := newQuestionRequest(runCtx, func(answers []QuestionAnswer) (any, bool) {
					if answers == nil {
						return deny, true
					}
					values, ok := claudeQuestionAnswers(items, answers)
					if !ok {
						return nil, false
					}
					var input map[string]any
					if json.Unmarshal(cr.Request.Input, &input) != nil {
						return nil, false
					}
					input["answers"] = values
					return map[string]any{"behavior": "allow", "updatedInput": input}, true
				}, send)
				questionMu.Lock()
				for id, old := range pendingQuestions {
					if !old.reply.Pending() {
						delete(pendingQuestions, id)
					}
				}
				questionSeq++
				qID := fmt.Sprintf("claude-q-%d", questionSeq)
				pendingQuestions[qID] = &claudePendingQuestion{
					requestID: cr.RequestID, rawInput: cr.Request.Input, questions: items, reply: reply,
				}
				questionMu.Unlock()
				emit(Event{Kind: EventQuestions, QuestionID: qID, Questions: items, QuestionRequest: reply})
				return
			}

			permMu.Lock()
			permSeq++
			apID := fmt.Sprintf("claude-ap-%d", permSeq)
			ch := make(chan ApprovalDecision, 1)
			pendingPerms[apID] = &claudePendingApproval{
				requestID:   cr.RequestID,
				rawInput:    append(json.RawMessage(nil), cr.Request.Input...),
				suggestions: append(json.RawMessage(nil), cr.Request.PermissionSuggestions...),
				ch:          ch,
			}
			permMu.Unlock()

			emit(buildClaudeApprovalEvent(apID, cr, req.WorktreePath))

			go func(reqID string, rawIn, suggestions json.RawMessage, decCh chan ApprovalDecision) {
				select {
				case decision := <-decCh:
					var respBody map[string]any
					if decision == ApprovalDeny {
						respBody = map[string]any{
							"behavior": "deny",
							"message":  "User denied tool execution.",
						}
					} else {
						var updated any = map[string]any{}
						if len(rawIn) > 0 {
							var parsed any
							if json.Unmarshal(rawIn, &parsed) == nil && parsed != nil {
								updated = parsed
							}
						}
						respBody = map[string]any{
							"behavior":     "allow",
							"updatedInput": updated,
						}
						if decision == ApprovalAllowAlways && isMeaningfulRawJSON(suggestions) {
							var sug any
							if json.Unmarshal(suggestions, &sug) == nil && sug != nil {
								respBody["updatedPermissions"] = sug
							}
						}
					}
					_ = writeJSON(map[string]any{
						"type": "control_response",
						"response": map[string]any{
							"subtype":    "success",
							"request_id": reqID,
							"response":   respBody,
						},
					})
				case <-runCtx.Done():
					permMu.Lock()
					delete(pendingPerms, apID)
					permMu.Unlock()
				}
			}(cr.RequestID, append(json.RawMessage(nil), cr.Request.Input...), append(json.RawMessage(nil), cr.Request.PermissionSuggestions...), ch)
		}

		wg.Add(2)
		go func() {
			defer wg.Done()
			scanLines(stdout, func(line string) {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					return
				}
				var cr claudeControlRequest
				if json.Unmarshal([]byte(trimmed), &cr) == nil {
					switch cr.Type {
					case "control_response":
						// A successful write only means the stop was requested. Keep
						// tracking the task until Claude reports its actual exit.
						if cr.Response.Subtype == "error" && strings.HasPrefix(cr.Response.RequestID, "mycode-stop-") {
							emit(Event{Kind: EventStatus, StatusKey: "chat.stopTaskFailed"})
						}
						return
					case "control_request":
						handleControlRequest(cr)
						return
					case "control_cancel_request":
						questionMu.Lock()
						for id, question := range pendingQuestions {
							if question.requestID == cr.RequestID {
								question.reply.cancel()
								delete(pendingQuestions, id)
							}
						}
						questionMu.Unlock()
						emit(Event{Kind: EventQuestions})
						return
					}
				}
				parseLine(trimmed, func(ev Event) {
					// AskUserQuestion uses the live control request. The tool-use
					// notification alone cannot answer an active request.
					if ev.Kind == EventBackgroundTasks {
						if !req.MonitorTasks {
							return
						}
						tasks.replace(ev.Tasks)
					}
					if ev.Kind != EventQuestions {
						emit(ev)
					}
					failed := ev.Kind == EventError && ev.Outcome == ""
					if ev.Kind == EventTurnCompleted || failed {
						pendingTurns.Add(-1)
					}
					// The CLI still owns the tasks reported by its latest snapshot.
					if pendingTurns.Load() <= 0 && (failed || !tasks.active()) {
						turnActive.Store(false)
						closeStdin()
					}
				})
			}, func(err error) {
				emit(Event{Kind: EventError, Err: err.Error(), Outcome: TurnInterrupted})
			})
		}()

		go func() {
			defer wg.Done()
			scanLines(stderr, func(line string) {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					return
				}
				stderrMu.Lock()
				if len(stderrLines) < 20 {
					stderrLines = append(stderrLines, trimmed)
				}
				stderrMu.Unlock()
				emit(Event{Kind: EventLog, Text: trimmed})
			}, func(err error) {
				emit(Event{Kind: EventLog, Text: err.Error()})
			})
		}()

		closeStdinAfter := make(chan error, 1)
		go func() {
			wg.Wait()
			closeStdinAfter <- cmd.Wait()
		}()

		var waitErr error
		select {
		case waitErr = <-closeStdinAfter:
		case <-runCtx.Done():
			_ = cmd.kill()
			waitErr = <-closeStdinAfter
		}

		turnActive.Store(false)
		if waitErr != nil && runCtx.Err() == nil && !strings.Contains(waitErr.Error(), "signal: killed") {
			msg := waitErr.Error()
			stderrMu.Lock()
			if summary := summarizeStderr(stderrLines); summary != "" {
				msg = summary
			}
			stderrMu.Unlock()
			emit(Event{Kind: EventError, Err: msg})
		}
		doneEv := Event{Kind: EventDone}
		if runCtx.Err() != nil {
			doneEv.Outcome = TurnCancelled
		}
		emit(doneEv)
	}()

	return NewInteractiveRunHandle(cancelAll, done, resolveApproval).
		WithTaskStop(func(id string) bool {
			if !tasks.contains(id) || runCtx.Err() != nil {
				return false
			}
			return writeJSON(map[string]any{"type": "control_request", "request_id": "mycode-stop-" + id, "request": map[string]any{"subtype": "stop_task", "task_id": id}}) == nil
		}).
		WithUserInputResolver(resolveUserInput).
		WithSteer(steerTurn).
		WithSteerCheck(func() bool { return turnActive.Load() && runCtx.Err() == nil }), nil
}

// buildClaudeUserMessage constructs a Claude Code `--input-format stream-json`
// user message containing both prompt text and native base64 image blocks.
func buildClaudeUserMessage(prompt string, images []string) map[string]any {
	blocks := []map[string]any{
		{"type": "text", "text": prompt},
	}
	for _, imgPath := range images {
		mime, raw, err := readPromptImage(imgPath)
		if err != nil {
			continue
		}
		blocks = append(blocks, map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": mime,
				"data":       base64.StdEncoding.EncodeToString(raw),
			},
		})
	}
	return map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": blocks,
		},
	}
}

func buildClaudeApprovalEvent(apID string, cr claudeControlRequest, worktreePath string) Event {
	toolName := firstNonEmpty(cr.Request.ToolName, "Tool")
	cmdStr := toolCommand(cr.Request.Input)
	var pathStr, desc string
	if len(cr.Request.Input) > 0 {
		var m map[string]any
		if json.Unmarshal(cr.Request.Input, &m) == nil {
			for _, k := range []string{"file_path", "path", "Path", "notebook_path"} {
				if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
					pathStr = strings.TrimSpace(v)
					break
				}
			}
			if v, ok := m["description"].(string); ok && strings.TrimSpace(v) != "" {
				desc = strings.TrimSpace(v)
			}
		}
	}
	if pathStr == "" && cr.Request.BlockedPath != "" {
		pathStr = cr.Request.BlockedPath
	}

	headline := toolName
	switch {
	case cmdStr != "":
		headline = "Run " + truncateLine(cmdStr, 120)
	case pathStr != "":
		headline = toolName + " " + truncateLine(pathStr, 100)
	}

	note := firstNonEmpty(cr.Request.DecisionReason, desc, "Claude Code requires your confirmation before executing this action.")
	params := []ApprovalParam{{Key: "Tool", Value: toolName}}
	if cmdStr != "" {
		params = append(params, ApprovalParam{Key: "Command", Value: cmdStr})
	}
	if pathStr != "" {
		params = append(params, ApprovalParam{Key: "Path", Value: pathStr})
	}
	if strings.TrimSpace(worktreePath) != "" {
		params = append(params, ApprovalParam{Key: "Worktree", Value: worktreePath})
	}

	options := []ApprovalDecision{ApprovalDeny, ApprovalAllowOnce}
	if isMeaningfulRawJSON(cr.Request.PermissionSuggestions) {
		options = append(options, ApprovalAllowAlways)
	}

	return Event{
		Kind:             EventApproval,
		ToolID:           cr.Request.ToolUseID,
		ApprovalID:       apID,
		ApprovalHeadline: headline,
		ApprovalRisk:     classifyACPApprovalRisk(toolName, "", cmdStr),
		ApprovalNote:     note,
		ApprovalParams:   params,
		ApprovalOptions:  options,
	}
}

func mergeClaudeQuestionAnswers(rawIn json.RawMessage, items []QuestionItem, answer string) map[string]any {
	out := map[string]any{}
	if len(rawIn) > 0 {
		_ = json.Unmarshal(rawIn, &out)
	}
	answers := map[string]string{}
	if len(items) == 1 {
		key := firstNonEmpty(items[0].Prompt, "answer")
		answers[key] = strings.TrimSpace(answer)
	} else {
		// Map per-question answers by splitting numbered blocks when possible,
		// falling back to attaching the combined response to each prompt.
		blocks := strings.Split(strings.TrimSpace(answer), "\n\n")
		for i, q := range items {
			key := firstNonEmpty(q.Prompt, fmt.Sprintf("q%d", i+1))
			if i < len(blocks) {
				b := strings.TrimSpace(blocks[i])
				if nl := strings.IndexByte(b, '\n'); nl >= 0 {
					b = strings.TrimSpace(b[nl+1:])
				}
				answers[key] = b
			} else {
				answers[key] = strings.TrimSpace(answer)
			}
		}
	}
	out["answers"] = answers
	return out
}

// Keep unused time import guarded if refactored later.
var _ = time.Second

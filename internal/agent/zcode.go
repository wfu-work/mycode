package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type zcodeRPCMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *acpRPCError    `json:"error,omitempty"`
}

type zcodeToolTracker struct {
	name      string
	rawInput  json.RawMessage
	argBuf    strings.Builder
	action    ToolAction
	target    string
	summary   string
	label     string
	input     string
	output    string
	command   string
	toolKind  string
	started   bool
	ended     bool
	startedAt time.Time
}

type zcodePendingPerm struct {
	ch chan ApprovalDecision
}

type zcodePendingQuestion struct {
	ch chan string
}

func buildZCodeAppServerArgs(_ RunRequest) []string {
	return []string{"app-server", "--stdio"}
}

func zcodeModeID(req RunRequest) string {
	return string(NormalizePermissionMode(ProviderZCode, req.Mode))
}

func resolveZCodeExec(binPath string, args []string) (string, []string, error) {
	return resolveZCodeExecWithLookup(binPath, args, ResolveCLI)
}

func resolveZCodeExecWithLookup(binPath string, args []string, lookup func(string) (string, error)) (string, []string, error) {
	if zcodeScript(binPath) {
		nodeBin, err := lookup("node")
		if err != nil {
			return "", nil, fmt.Errorf("node runtime required to run %s: %w", filepath.Base(binPath), err)
		}
		return nodeBin, append([]string{binPath}, args...), nil
	}
	return binPath, args, nil
}

// startZCodeAppServer runs ZCode over its native headless NDJSON stdio
// protocol (`zcode app-server --stdio`) so MyCode streams reasoning/text deltas,
// tool lifecycles, token usage, multimodal image inputs, interactive approvals,
// interactive user-input questionnaires, mid-flight steering, and MCP injection.
func startZCodeAppServer(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	if h := discoverGoalCommands(ctx, binPath, req, onEvent, zcodeCommands); h != nil {
		return h, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return startZCodeAppServerWithArgs(ctx, binPath, buildZCodeAppServerArgs(req), req, onEvent)
}

func startZCodeAppServerWithArgs(
	ctx context.Context,
	binPath string,
	args []string,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	var env []string
	if authMode := strings.TrimSpace(req.AuthMode); authMode != "" {
		env = append(env, "ZCODE_APP_SERVER_AUTH_MODE="+authMode)
	}
	runCtx, cancelCtx := context.WithCancel(ctx)
	cmd, err := newCLIProcess(req, binPath, args, env)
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
		rpcMu            sync.Mutex
		nextRPCID        int64
		pendingRPC       = map[int64]chan zcodeRPCMessage{}
		permMu           sync.Mutex
		permSeq          int
		pendingPerms     = map[string]*zcodePendingPerm{}
		questionMu       sync.Mutex
		questionSeq      int
		pendingQuestions = map[string]*zcodePendingQuestion{}
		sessionMu        sync.Mutex
		sessionID        string
		turnSubmitted    atomic.Bool
		turnFinished     atomic.Bool
		turnDoneOnce     sync.Once
		turnDone         = make(chan error, 1)
		stdoutEOF        = make(chan struct{})
		stdoutFault      = make(chan error, 1)
		done             = make(chan struct{})
	)

	modeID := zcodeModeID(req)

	finishTurn := func(err error) {
		turnFinished.Store(true)
		turnDoneOnce.Do(func() {
			turnDone <- err
		})
	}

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
			sessionMu.Lock()
			sid := sessionID
			sessionMu.Unlock()
			if sid != "" {
				// `session/stop` is ZCode's out-of-band interrupt that bypasses its FIFO request queue.
				_ = writeJSON(map[string]any{
					"method": "session/stop",
					"params": map[string]any{"sessionId": sid},
				})
			}
			closeStdin()
			cancelCtx()
			_ = cmd.kill()
		})
	}

	resolveApproval := func(approvalID string, decision ApprovalDecision) bool {
		permMu.Lock()
		defer permMu.Unlock()
		p, ok := pendingPerms[approvalID]
		if !ok || runCtx.Err() != nil {
			return false
		}
		delete(pendingPerms, approvalID)
		p.ch <- decision
		return true
	}

	resolveUserInput := func(questionID string, answer string) bool {
		questionMu.Lock()
		defer questionMu.Unlock()
		q, ok := pendingQuestions[questionID]
		if !ok || runCtx.Err() != nil {
			return false
		}
		delete(pendingQuestions, questionID)
		q.ch <- answer
		return true
	}

	callRPC := func(callCtx context.Context, method string, params any) (zcodeRPCMessage, error) {
		rpcMu.Lock()
		nextRPCID++
		id := nextRPCID
		ch := make(chan zcodeRPCMessage, 1)
		pendingRPC[id] = ch
		rpcMu.Unlock()

		// ZCode v0.16+ validates stdio requests with strict Zod schemas that reject
		// the JSON-RPC 2.0 `"jsonrpc"` envelope key, so omit `"jsonrpc"` on requests.
		payload := map[string]any{
			"id":     id,
			"method": method,
			"params": params,
		}
		if err := writeJSON(payload); err != nil {
			rpcMu.Lock()
			delete(pendingRPC, id)
			rpcMu.Unlock()
			return zcodeRPCMessage{}, err
		}

		select {
		case msg, ok := <-ch:
			if !ok {
				return zcodeRPCMessage{}, io.EOF
			}
			return msg, nil
		case <-stdoutEOF:
			rpcMu.Lock()
			delete(pendingRPC, id)
			rpcMu.Unlock()
			return zcodeRPCMessage{}, io.EOF
		case <-callCtx.Done():
			rpcMu.Lock()
			delete(pendingRPC, id)
			rpcMu.Unlock()
			return zcodeRPCMessage{}, callCtx.Err()
		}
	}

	// sendTurnPayload submits a prompt (with optional multimodal image blocks)
	// and falls back to string `content` + `attachments` when a ZCode server
	// rejects array-shaped `content` with `-32602`.
	// ZCode's strict `session/send` schema rejects `"mode"` and `"images"`;
	// mode is configured on `session/create` and `session/setMode`.
	sendTurnPayload := func(callCtx context.Context, method, sid string, turn RunRequest, extra map[string]any) (zcodeRPCMessage, error) {
		blocks, attachments := buildZCodeMultimodalPayload(turn)
		makeParams := func(useBlocks bool) map[string]any {
			p := map[string]any{
				"sessionId": sid,
			}
			if useBlocks && len(blocks) > 0 {
				p["content"] = blocks
			} else {
				p["content"] = turn.Prompt
			}
			if len(attachments) > 0 {
				p["attachments"] = attachments
			}
			for k, v := range extra {
				p[k] = v
			}
			return p
		}

		resp, err := callRPC(callCtx, method, makeParams(len(blocks) > 0))
		if err != nil {
			return resp, err
		}
		if resp.Error != nil && resp.Error.Code == -32602 && len(blocks) > 0 {
			resp, err = callRPC(callCtx, method, makeParams(false))
		}
		return resp, err
	}

	steerTurn := func(prompt string, images []string) bool {
		if turnFinished.Load() || runCtx.Err() != nil {
			return false
		}
		sessionMu.Lock()
		sid := sessionID
		sessionMu.Unlock()
		if sid == "" {
			return false
		}

		// `session/send` acknowledges turn start asynchronously before `turn.completed`,
		// so the stdio request queue is idle during streaming; cap the wait so a wedged
		// server returns false promptly and lets the UI fall back to cancel-and-relaunch.
		steerCtx, cancelSteer := context.WithTimeout(runCtx, 2*time.Second)
		defer cancelSteer()

		turn := RunRequest{Provider: ProviderZCode, Prompt: prompt, Images: images}
		if req.wsl != nil && len(images) > 0 {
			var err error
			turn, err = req.wsl.cli.linuxRequest(steerCtx, turn)
			if err != nil {
				return false
			}
		}
		resp, err := sendTurnPayload(steerCtx, "session/steer", sid, turn, map[string]any{
			"delivery": "steer",
		})
		if err != nil {
			return false
		}
		if resp.Error != nil && resp.Error.Code == -32601 {
			// Fallback for ZCode builds that handle mid-flight steering through
			// `session/send` with explicit steer / immediate preemption flags.
			resp, err = sendTurnPayload(steerCtx, "session/send", sid, turn, map[string]any{
				"steer":         true,
				"sendQueuedNow": true,
				"delivery":      "steer",
			})
			if err != nil {
				return false
			}
		}
		return resp.Error == nil
	}

	replyToServer := func(reqMsg zcodeRPCMessage, result any) {
		resp := map[string]any{
			"id":     reqMsg.ID,
			"result": result,
		}
		// Mirror `"jsonrpc"` only when the server's reverse request included it so
		// both v0.16+ strict schemas and older JSON-RPC 2.0 builds accept our reply.
		if reqMsg.JSONRPC != "" {
			resp["jsonrpc"] = reqMsg.JSONRPC
		}
		_ = writeJSON(resp)
	}

	emit := func(ev Event) {
		if onEvent != nil {
			onEvent(ev)
		}
	}

	stopWatch := context.AfterFunc(runCtx, cancelAll)

	var (
		stderrMu    sync.Mutex
		stderrLines []string
		toolsMu     sync.Mutex
		tools       = map[string]*zcodeToolTracker{}
		activeHooks = map[string]struct{}{}
		emittedImgs = map[string]bool{}
		readerWG    sync.WaitGroup
	)

	// Only the stdout reader mutates the roster. A result can be consumed in
	// the current turn or trigger a separate automatic turn, in either order
	// relative to the task's terminal update.
	workers := make(zcodeSubagents)
	parentIdle := false
	var hasText, separateReply bool
	drain := time.NewTimer(0)
	drain.Stop()
	checkIdle := func() {
		drain.Stop()
		if !parentIdle {
			return
		}
		if len(workers) == 0 {
			finishTurn(nil)
			return
		}
		for _, running := range workers {
			if running {
				return
			}
		}
		// Batched or inline results can lack an individual turn.started.
		// Allow queued notifications to arrive, never time out a running task.
		drain.Reset(2 * time.Second)
	}

	handleSessionEvent := func(params json.RawMessage) {
		eventSID, evType, payload := unwrapZCodeSessionEvent(params)
		sessionMu.Lock()
		sid := sessionID
		sessionMu.Unlock()
		if evType == "" || sid == "" || (eventSID != "" && eventSID != sid) {
			return
		}
		// Subscription replay may include terminal events from a previous turn.
		if evType != "session.titleUpdated" && (!turnSubmitted.Load() || turnFinished.Load()) {
			return
		}
		switch evType {
		case "session.titleUpdated":
			if eventSID == "" {
				return
			}
			var update struct {
				Title  string `json:"title"`
				Source string `json:"source"`
			}
			if json.Unmarshal(payload, &update) == nil {
				emitZCodeTitle(sid, update.Title, update.Source, emit)
			}
		case "turn.started":
			parentIdle = false
			drain.Stop()
			workers.consume(payload)
		case "session.updated":
			if workers.update(payload) {
				checkIdle()
			}
			if ev, ok := zcodeHookEvent(payload, activeHooks); ok {
				emit(ev)
			}
		case "model.streaming":
			var p struct {
				Kind       string          `json:"kind"`
				Type       string          `json:"type"`
				Delta      string          `json:"delta"`
				Text       string          `json:"text"`
				Thinking   string          `json:"thinking"`
				Reasoning  string          `json:"reasoning"`
				ToolCallID string          `json:"toolCallId"`
				ID         string          `json:"id"`
				Name       string          `json:"name"`
				ToolName   string          `json:"toolName"`
				Arguments  json.RawMessage `json:"arguments"`
				Input      json.RawMessage `json:"input"`
			}
			if json.Unmarshal(payload, &p) != nil {
				return
			}
			kind := strings.ToLower(strings.TrimSpace(firstNonEmpty(p.Kind, p.Type)))
			switch kind {
			case "text_delta", "text":
				if chunk := firstNonEmpty(p.Delta, p.Text); chunk != "" {
					if separateReply && !strings.HasPrefix(chunk, "\n") {
						chunk = "\n\n" + chunk
					}
					separateReply = false
					hasText = true
					emit(Event{Kind: EventText, Text: chunk})
				}
			case "reasoning_delta", "thinking_delta", "reasoning", "thinking":
				if chunk := firstNonEmpty(p.Delta, p.Reasoning, p.Thinking, p.Text); chunk != "" {
					emit(Event{Kind: EventThinking, Text: chunk})
				}
			case "tool_input_start", "tool_input_delta":
				callID := firstNonEmpty(p.ToolCallID, p.ID)
				if callID == "" {
					return
				}
				toolsMu.Lock()
				tr := tools[callID]
				if tr == nil {
					tr = &zcodeToolTracker{startedAt: time.Now()}
					tools[callID] = tr
				}
				if name := firstNonEmpty(p.Name, p.ToolName); name != "" {
					tr.name = name
				}
				if p.Delta != "" {
					tr.argBuf.WriteString(p.Delta)
				}
				toolsMu.Unlock()
			case "tool_call":
				callID := firstNonEmpty(p.ToolCallID, p.ID)
				name := firstNonEmpty(p.Name, p.ToolName, "tool")
				if callID == "" {
					callID = name
				}
				rawIn := firstNonEmptyRaw(p.Arguments, p.Input)
				if len(rawIn) == 0 {
					toolsMu.Lock()
					if tr := tools[callID]; tr != nil && tr.argBuf.Len() > 0 {
						rawIn = json.RawMessage(tr.argBuf.String())
					}
					toolsMu.Unlock()
				}
				rawIn = normalizeZCodeToolJSON(rawIn)
				if steps := parseACPToolPlan(name, rawIn); len(steps) > 0 {
					emit(Event{Kind: EventPlan, PlanSteps: steps})
				}
				sem := SemanticizeToolCall(name, "", "", rawIn)
				inputStr := formatToolInput(rawIn)
				var command string
				if sem.Action == ToolActionCommand {
					command = toolCommand(rawIn)
				}

				toolsMu.Lock()
				tr := tools[callID]
				if tr == nil {
					tr = &zcodeToolTracker{startedAt: time.Now()}
					tools[callID] = tr
				}
				tr.name = name
				tr.rawInput = rawIn
				tr.action = sem.Action
				tr.target = sem.Target
				tr.summary = sem.Summary
				tr.label = sem.Label
				tr.input = inputStr
				tr.command = command
				tr.toolKind = sem.Kind
				alreadyStarted := tr.started
				tr.started = true
				toolsMu.Unlock()

				if !alreadyStarted {
					emit(Event{
						Kind:        EventToolStart,
						ToolID:      callID,
						ToolKind:    sem.Kind,
						ToolAction:  sem.Action,
						ToolTarget:  sem.Target,
						ToolSummary: sem.Summary,
						ToolLabel:   sem.Label,
						ToolDetail:  inputStr,
						ToolCommand: command,
					})
					emit(Event{Kind: EventLog, Text: "$ " + sem.Label})
				}
			}

		case "tool.updated":
			var p struct {
				ToolCallID string          `json:"toolCallId"`
				ID         string          `json:"id"`
				ToolName   string          `json:"toolName"`
				Name       string          `json:"name"`
				Kind       string          `json:"kind"`
				Status     string          `json:"status"`
				Input      json.RawMessage `json:"input"`
				Arguments  json.RawMessage `json:"arguments"`
				Output     json.RawMessage `json:"output"`
				Result     json.RawMessage `json:"result"`
				Error      json.RawMessage `json:"error"`
				Message    string          `json:"message"`
				ExitCode   *int            `json:"exitCode"`
				DurationMs int64           `json:"durationMs"`
			}
			if json.Unmarshal(payload, &p) != nil {
				return
			}
			callID := firstNonEmpty(p.ToolCallID, p.ID)
			if callID == "" {
				return
			}
			state := strings.ToLower(strings.TrimSpace(firstNonEmpty(p.Kind, p.Status)))
			rawIn := normalizeZCodeToolJSON(firstNonEmptyRaw(p.Input, p.Arguments))
			rawOut := firstNonEmptyRaw(p.Output, p.Result)

			toolsMu.Lock()
			tr := tools[callID]
			if tr == nil {
				tr = &zcodeToolTracker{startedAt: time.Now()}
				tools[callID] = tr
			}
			if name := firstNonEmpty(p.ToolName, p.Name); name != "" {
				tr.name = name
			}
			if tr.name == "" {
				tr.name = "tool"
			}
			if isMeaningfulRawJSON(rawIn) {
				tr.rawInput = rawIn
			} else if len(tr.rawInput) == 0 && tr.argBuf.Len() > 0 {
				tr.rawInput = normalizeZCodeToolJSON(json.RawMessage(tr.argBuf.String()))
			}
			sem := SemanticizeToolCall(tr.name, "", "", tr.rawInput)
			tr.action = sem.Action
			tr.target = sem.Target
			tr.summary = sem.Summary
			tr.label = sem.Label
			tr.toolKind = sem.Kind
			if inStr := formatToolInput(tr.rawInput); inStr != "" {
				tr.input = inStr
			}
			if sem.Action == ToolActionCommand {
				if cmdStr := toolCommand(tr.rawInput); cmdStr != "" {
					tr.command = cmdStr
				}
			}
			if outStr := extractACPToolOutput(nil, rawOut); outStr != "" {
				tr.output = outStr
			}
			if errStr := extractAgyToolError(p.Error); errStr != "" && tr.output == "" {
				tr.output = errStr
			}
			if p.Message != "" && tr.output == "" {
				tr.output = truncateBlock(p.Message, 6000)
			}

			isTerminal := state == "result" || state == "completed" || state == "done" || state == "failed" || state == "error" || state == "denied" || state == "cancelled"
			wasStarted := tr.started
			wasEnded := tr.ended
			if !wasStarted {
				tr.started = true
			}
			if isTerminal {
				tr.ended = true
			}
			snapshot := *tr
			toolsMu.Unlock()

			if steps := parseACPToolPlan(snapshot.name, snapshot.rawInput); len(steps) > 0 {
				emit(Event{Kind: EventPlan, PlanSteps: steps})
			}

			if !wasStarted {
				emit(Event{
					Kind:        EventToolStart,
					ToolID:      callID,
					ToolKind:    snapshot.toolKind,
					ToolAction:  snapshot.action,
					ToolTarget:  snapshot.target,
					ToolSummary: snapshot.summary,
					ToolLabel:   snapshot.label,
					ToolDetail:  snapshot.input,
					ToolCommand: snapshot.command,
				})
				emit(Event{Kind: EventLog, Text: "$ " + snapshot.label})
			}

			if !isTerminal {
				if wasStarted {
					emit(Event{
						Kind:        EventToolUpdate,
						ToolID:      callID,
						ToolKind:    snapshot.toolKind,
						ToolAction:  snapshot.action,
						ToolTarget:  snapshot.target,
						ToolSummary: snapshot.summary,
						ToolLabel:   snapshot.label,
						ToolDetail:  firstNonEmpty(snapshot.output, snapshot.input),
						ToolCommand: snapshot.command,
					})
				}
				return
			}

			if wasEnded {
				return
			}

			exitCode := p.ExitCode
			if exitCode == nil {
				exitCode = extractACPExitCode(rawOut, snapshot.output)
			}
			errText := extractAgyToolError(p.Error)
			failed := state == "failed" || state == "error" || state == "denied" || errText != "" || (exitCode != nil && *exitCode != 0)
			meta := ""
			if state == "denied" {
				meta = "denied"
			} else if p.DurationMs > 0 {
				meta = fmt.Sprintf("%.1fs", float64(p.DurationMs)/1000.0)
			} else if !snapshot.startedAt.IsZero() {
				if d := time.Since(snapshot.startedAt); d >= 100*time.Millisecond {
					meta = fmt.Sprintf("%.1fs", d.Seconds())
				}
			}

			emit(Event{
				Kind:         EventToolEnd,
				ToolID:       callID,
				ToolKind:     snapshot.toolKind,
				ToolAction:   snapshot.action,
				ToolTarget:   snapshot.target,
				ToolSummary:  snapshot.summary,
				ToolLabel:    snapshot.label,
				ToolMeta:     meta,
				ToolDetail:   firstNonEmpty(snapshot.output, errText, snapshot.input),
				ToolCommand:  snapshot.command,
				ToolExitCode: exitCode,
				ToolError:    failed,
			})
			for _, imgPath := range extractContentImages(rawOut) {
				if !emittedImgs[imgPath] {
					emittedImgs[imgPath] = true
					emit(Event{Kind: EventText, Text: markdownImageBlock(imgPath)})
				}
			}

		case "turn.completed":
			var p struct {
				ResultType string `json:"resultType"`
				Usage      *struct {
					InputTokens    int     `json:"inputTokens"`
					OutputTokens   int     `json:"outputTokens"`
					CachedTokens   int     `json:"cachedTokens"`
					ThinkingTokens int     `json:"thinkingTokens"`
					TotalTokens    int     `json:"totalTokens"`
					CostUSD        float64 `json:"costUsd"`
				} `json:"usage"`
			}
			if json.Unmarshal(payload, &p) == nil && p.Usage != nil {
				total := p.Usage.TotalTokens
				if total == 0 {
					total = p.Usage.InputTokens + p.Usage.OutputTokens
				}
				if total > 0 || p.Usage.CostUSD > 0 {
					emit(Event{
						Kind: EventUsage,
						Usage: &UsageStats{
							InputTokens:    p.Usage.InputTokens,
							OutputTokens:   p.Usage.OutputTokens,
							CachedTokens:   p.Usage.CachedTokens,
							ThinkingTokens: p.Usage.ThinkingTokens,
							TotalTokens:    total,
							CostUSD:        p.Usage.CostUSD,
						},
					})
				}
			}
			if p.ResultType == "cancelled" {
				finishTurn(context.Canceled)
				return
			}
			parentIdle = true
			separateReply = hasText
			checkIdle()

		case "turn.failed":
			msg := extractZCodeTurnError(payload)
			if msg == "" {
				msg = "ZCode turn failed"
			}
			finishTurn(fmt.Errorf("%s", msg))

		case "turn.cancelled", "turn.aborted":
			finishTurn(context.Canceled)

		case "context.compacted":
			emit(Event{Kind: EventStatus, Text: "Context compacted"})
		}
	}

	handlePermissionRequest := func(msg zcodeRPCMessage) {
		var p struct {
			SessionID   string          `json:"sessionId"`
			Tool        string          `json:"tool"`
			ToolName    string          `json:"toolName"`
			Title       string          `json:"title"`
			Description string          `json:"description"`
			RiskLevel   string          `json:"riskLevel"`
			Input       json.RawMessage `json:"input"`
			Metadata    json.RawMessage `json:"metadata"`
		}
		_ = json.Unmarshal(msg.Params, &p)

		permMu.Lock()
		permSeq++
		apID := fmt.Sprintf("zcode-perm-%d", permSeq)
		waitCh := make(chan ApprovalDecision, 1)
		pendingPerms[apID] = &zcodePendingPerm{ch: waitCh}
		permMu.Unlock()

		rawIn := firstNonEmptyRaw(p.Input, p.Metadata)
		toolName := firstNonEmpty(p.ToolName, p.Tool, "tool")
		headline := firstNonEmpty(toolCommand(rawIn), p.Title, toolName)
		risk := strings.ToLower(strings.TrimSpace(p.RiskLevel))
		if risk != "high" && risk != "medium" && risk != "low" {
			risk = "medium"
			if classifyToolKind(toolName) == "command" {
				risk = "high"
			}
		}

		var params []ApprovalParam
		if toolName != "" {
			params = append(params, ApprovalParam{Key: "Tool", Value: toolName})
		}
		if cmdStr := toolCommand(rawIn); cmdStr != "" {
			params = append(params, ApprovalParam{Key: "Command", Value: cmdStr})
		}
		if req.WorktreePath != "" {
			params = append(params, ApprovalParam{Key: "Workspace", Value: req.WorktreePath})
		}
		if p.Description != "" && p.Description != headline {
			params = append(params, ApprovalParam{Key: "Reason", Value: p.Description})
		}

		emit(Event{
			Kind:             EventApproval,
			ApprovalID:       apID,
			ApprovalHeadline: headline,
			ApprovalRisk:     risk,
			ApprovalNote:     firstNonEmpty(p.Description, "ZCode requested permission to run this tool."),
			ApprovalParams:   params,
		})

		select {
		case decision := <-waitCh:
			switch decision {
			case ApprovalAllowAlways:
				// ZCode's strict permission reply schema rejects legacy scope/remember keys;
				// use permissionUpdates.addRules to persist tool approval for the session.
				res := map[string]any{
					"decision": "allow",
				}
				if toolName != "" {
					res["permissionUpdates"] = []map[string]any{
						{
							"type":     "addRules",
							"behavior": "allow",
							"rules": []map[string]any{
								{"toolName": toolName},
							},
						},
					}
				}
				replyToServer(msg, res)
			case ApprovalAllowOnce:
				replyToServer(msg, map[string]any{
					"decision": "allow",
				})
			default:
				replyToServer(msg, map[string]any{
					"decision": "deny",
					"reason":   "Denied by user",
				})
			}
		case <-runCtx.Done():
			permMu.Lock()
			delete(pendingPerms, apID)
			permMu.Unlock()
			replyToServer(msg, map[string]any{
				"decision": "deny",
				"reason":   "Cancelled",
			})
		}
	}

	handleUserInputRequest := func(msg zcodeRPCMessage) {
		qs := parseZCodeUserInputQuestions(msg.Params)
		if len(qs) == 0 {
			replyToServer(msg, map[string]any{
				"action": "decline",
				"reason": "Empty user input request",
			})
			return
		}

		questionMu.Lock()
		questionSeq++
		qID := fmt.Sprintf("zcode-q-%d", questionSeq)
		waitCh := make(chan string, 1)
		pendingQuestions[qID] = &zcodePendingQuestion{ch: waitCh}
		questionMu.Unlock()

		emit(Event{
			Kind:       EventQuestions,
			QuestionID: qID,
			Questions:  qs,
		})

		select {
		case answer := <-waitCh:
			// ZCode's strict user-input reply schema only allows action/content/reason.
			replyToServer(msg, map[string]any{
				"action": "accept",
				"content": map[string]any{
					"answer": answer,
				},
			})
		case <-runCtx.Done():
			questionMu.Lock()
			delete(pendingQuestions, qID)
			questionMu.Unlock()
			replyToServer(msg, map[string]any{
				"action": "decline",
				"reason": "Cancelled",
			})
		}
	}

	readerWG.Add(2)
	go func() {
		defer readerWG.Done()
		defer close(stdoutEOF)
		scanLines(stdout, func(line string) {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				return
			}
			var msg zcodeRPCMessage
			if err := json.Unmarshal([]byte(trimmed), &msg); err != nil {
				emit(Event{Kind: EventLog, Text: trimmed})
				return
			}

			// Server-to-client response matching a pending client call.
			if msg.Method == "" && len(msg.ID) > 0 {
				if idNum, ok := parseRPCNumericID(msg.ID); ok {
					rpcMu.Lock()
					ch := pendingRPC[idNum]
					delete(pendingRPC, idNum)
					rpcMu.Unlock()
					if ch != nil {
						ch <- msg
					}
				}
				return
			}

			switch msg.Method {
			case "session/event":
				handleSessionEvent(msg.Params)
			case "session/requestRuntimePreferences":
				// ZCode v0.16+ pauses session startup/execution until the host responds
				// to `session/requestRuntimePreferences`; answer immediately to prevent a 15s timeout.
				replyToServer(msg, map[string]any{
					"nativeSearchEnhancementsEnabled":      false,
					"memoryEnabled":                        false,
					"askUserQuestionAutoResolutionEnabled": false,
				})
			case "interaction/requestPermission":
				go handlePermissionRequest(msg)
			case "interaction/requestUserInput":
				go handleUserInputRequest(msg)
			case "session/lifecycle/changed":
				// Lifecycle transition notifications are informational.
			default:
				if len(msg.ID) > 0 && msg.Method != "" {
					replyToServer(msg, map[string]any{})
				}
			}
		}, func(err error) {
			select {
			case stdoutFault <- err:
			default:
			}
			emit(Event{Kind: EventError, Err: err.Error(), Outcome: TurnInterrupted})
		})
	}()

	go func() {
		defer readerWG.Done()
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

	go func() {
		defer close(done)
		defer stopWatch()

		var turnErr error
		mcpServers := req.MCPServers
		if req.wsl == nil {
			mcpServers = resolveZCodeMCPServers(req)
		}

		runProtocol := func() error {
			var (
				sid         string
				resumed     bool
				sessionInfo zcodeSessionInfo
			)
			if req.SessionID != "" {
				resumeParams := map[string]any{
					"sessionId": req.SessionID,
				}
				if len(mcpServers) > 0 {
					resumeParams["mcpServers"] = mcpServers
				}
				resp, err := callRPC(runCtx, "session/resume", resumeParams)
				if err == nil && resp.Error != nil && resp.Error.Code == -32602 && len(mcpServers) > 0 {
					resp, err = callRPC(runCtx, "session/resume", map[string]any{
						"sessionId": req.SessionID,
					})
				}
				if err == nil && resp.Error == nil {
					sessionInfo = extractZCodeSessionInfo(resp.Result)
					sid = firstNonEmpty(sessionInfo.ID, req.SessionID)
					resumed = true
				}
			}
			if sid == "" {
				wsPath := req.WorktreePath
				if wsPath == "" {
					wsPath, _ = os.Getwd()
				}
				createParams := map[string]any{
					"workspace": map[string]any{
						"workspacePath": wsPath,
						"workspaceKey":  wsPath,
					},
					"mode": modeID,
				}
				if len(mcpServers) > 0 {
					createParams["mcpServers"] = mcpServers
				}
				resp, err := callRPC(runCtx, "session/create", createParams)
				if err != nil {
					return fmt.Errorf("zcode session/create failed: %w", err)
				}
				if resp.Error != nil && resp.Error.Code == -32602 && len(mcpServers) > 0 {
					// Retry without mcpServers before downgrading the workspace shape.
					delete(createParams, "mcpServers")
					resp, err = callRPC(runCtx, "session/create", createParams)
					if err != nil {
						return fmt.Errorf("zcode session/create failed: %w", err)
					}
				}
				if resp.Error != nil && resp.Error.Code == -32602 {
					// Fallback for ZCode versions expecting a flat string workspace/cwd.
					resp, err = callRPC(runCtx, "session/create", map[string]any{
						"workspace": wsPath,
						"cwd":       wsPath,
						"mode":      modeID,
					})
					if err != nil {
						return fmt.Errorf("zcode session/create failed: %w", err)
					}
				}
				if resp.Error != nil {
					return fmt.Errorf("zcode session/create: %s", resp.Error.Message)
				}
				sessionInfo = extractZCodeSessionInfo(resp.Result)
				sid = sessionInfo.ID
				if sid == "" {
					return fmt.Errorf("zcode session/create returned empty sessionId")
				}
			}

			sessionMu.Lock()
			sessionID = sid
			sessionMu.Unlock()
			emit(Event{Kind: EventSession, SessionID: sid})
			emitZCodeTitle(sid, sessionInfo.Title, sessionInfo.TitleSource, emit)

			// Subscribe before sending so no early streaming events are missed.
			subResp, err := callRPC(runCtx, "session/subscribe", map[string]any{
				"sessionId":       sid,
				"deliveryKind":    "desktop-continuous",
				"afterSeq":        0,
				"includeSnapshot": false,
			})
			if err != nil {
				return fmt.Errorf("zcode session/subscribe failed: %w", err)
			}
			if subResp.Error != nil && subResp.Error.Code == -32602 {
				subResp, err = callRPC(runCtx, "session/subscribe", map[string]any{
					"sessionId": sid,
				})
				if err != nil {
					return fmt.Errorf("zcode session/subscribe failed: %w", err)
				}
			}
			if subResp.Error != nil {
				return fmt.Errorf("zcode session/subscribe: %s", subResp.Error.Message)
			}

			if resumed && modeID != "" {
				_, _ = callRPC(runCtx, "session/setMode", map[string]any{
					"sessionId": sid,
					"mode":      modeID,
				})
			}

			extraSend := map[string]any{}
			if modelID := strings.TrimSpace(req.Model); modelID != "" {
				defaultProvider := sessionInfo.DefaultProvider
				if defaultProvider == "" && req.wsl == nil {
					defaultProvider = resolveZCodeDefaultProvider(req)
				}
				// ZCode's strict schemas require both providerId and modelId; resolve bare
				// model IDs against the session snapshot/config and omit if unresolvable.
				if sel, ok := resolveZCodeModelSelection(modelID, sessionInfo.AvailableModels, defaultProvider); ok {
					if level := sessionInfo.reasoningLevel(sel, req.Effort); level != "" {
						sel["options"] = map[string]string{"reasoningLevel": level}
					}
					extraSend["modelSelection"] = sel
					_, _ = callRPC(runCtx, "session/setModel", map[string]any{
						"sessionId": sid,
						"model":     sel,
					})
				}
			}

			turnSubmitted.Store(true)
			sendResp, err := sendTurnPayload(runCtx, "session/send", sid, req, extraSend)
			if err != nil {
				return fmt.Errorf("zcode session/send failed: %w", err)
			}
			if sendResp.Error != nil {
				return fmt.Errorf("zcode session/send: %s", sendResp.Error.Message)
			}

			select {
			case err := <-turnDone:
				return err
			case <-drain.C:
				return nil
			case err := <-stdoutFault:
				return err
			case <-stdoutEOF:
				select {
				case err := <-turnDone:
					return err
				default:
					return io.EOF
				}
			case <-runCtx.Done():
				return runCtx.Err()
			}
		}

		turnErr = runProtocol()
		turnFinished.Store(true)
		drain.Stop()
		if turnErr == nil && runCtx.Err() == nil {
			emit(Event{Kind: EventTurnCompleted})
		}

		// Terminate the persistent app-server cleanly once this turn finishes.
		closeStdin()
		waitDone := make(chan error, 1)
		go func() {
			readerWG.Wait()
			waitDone <- cmd.Wait()
		}()
		select {
		case <-waitDone:
		case <-time.After(750 * time.Millisecond):
			_ = cmd.kill()
			<-waitDone
		}

		doneEvent := Event{Kind: EventDone}
		if runCtx.Err() != nil || turnErr == context.Canceled {
			doneEvent.Outcome = TurnCancelled
		} else if turnErr != nil {
			msg := turnErr.Error()
			if turnErr == io.EOF {
				stderrMu.Lock()
				if summary := summarizeStderr(stderrLines); summary != "" {
					msg = summary
				} else {
					msg = "zcode app-server exited before completing the turn"
				}
				stderrMu.Unlock()
			}
			emit(Event{Kind: EventError, Err: msg})
			doneEvent.Outcome = TurnFailed
		}
		emit(doneEvent)
	}()

	return NewInteractiveRunHandle(cancelAll, done, resolveApproval).
		WithUserInputResolver(resolveUserInput).
		WithSteer(steerTurn), nil
}

func buildZCodeMultimodalPayload(req RunRequest) ([]map[string]any, []map[string]any) {
	if len(req.Images) == 0 {
		return nil, nil
	}
	const maxImageBytes = 10 * 1024 * 1024
	var attachments []map[string]any
	blocks := []map[string]any{
		{"type": "text", "text": req.Prompt},
	}
	for i, imgPath := range req.Images {
		clean := strings.TrimSpace(imgPath)
		mime := acpImageMIME(clean)
		if mime == "" {
			continue
		}
		st, err := os.Stat(clean)
		if err != nil || st.IsDir() || st.Size() <= 0 || st.Size() > maxImageBytes {
			continue
		}
		raw, err := os.ReadFile(clean)
		if err != nil {
			continue
		}
		b64 := base64.StdEncoding.EncodeToString(raw)
		agentPath := clean
		if req.wsl != nil {
			agentPath = req.wsl.images[i]
		}
		blocks = append(blocks, map[string]any{
			"type":     "image",
			"mimeType": mime,
			"data":     b64,
			"path":     agentPath,
			"source": map[string]any{
				"type":       "base64",
				"media_type": mime,
				"data":       b64,
			},
		})
		attachments = append(attachments, map[string]any{
			"kind":       "image",
			"filename":   filepath.Base(clean),
			"localPath":  agentPath,
			"dataBase64": b64,
			"type":       "image",
			"name":       filepath.Base(clean),
			"path":       agentPath,
			"mimeType":   mime,
			"data":       b64,
		})
	}
	if len(attachments) == 0 {
		return nil, nil
	}
	return blocks, attachments
}

func parseZCodeUserInputQuestions(raw json.RawMessage) []QuestionItem {
	if qs := ParseStructuredQuestions(raw); len(qs) > 0 {
		return qs
	}
	var fallback struct {
		Prompt  string `json:"prompt"`
		Message string `json:"message"`
		Title   string `json:"title"`
	}
	if json.Unmarshal(raw, &fallback) != nil {
		return nil
	}
	prompt := strings.TrimSpace(firstNonEmpty(fallback.Prompt, fallback.Message, fallback.Title))
	if prompt == "" {
		return nil
	}
	return []QuestionItem{
		{
			Prompt: prompt,
			Options: []QuestionOption{
				{Number: 1, Label: "Continue"},
			},
		},
	}
}

func resolveZCodeMCPServers(req RunRequest) []map[string]any {
	if len(req.MCPServers) > 0 {
		return req.MCPServers
	}
	var baseDirs []string
	if zcodeHome := strings.TrimSpace(req.getenv("ZCODE_HOME")); zcodeHome != "" {
		baseDirs = append(baseDirs, zcodeHome)
	} else if home := req.getenv("HOME"); home != "" {
		baseDirs = append(baseDirs, filepath.Join(home, ".zcode"))
	}
	for _, base := range baseDirs {
		for _, rel := range []string{
			filepath.Join("cli", "setting.json"),
			filepath.Join("cli", "config.json"),
			filepath.Join("v2", "config.json"),
		} {
			raw, err := os.ReadFile(filepath.Join(base, rel))
			if err != nil {
				continue
			}
			if servers := ParseZCodeMCPServers(raw); len(servers) > 0 {
				return servers
			}
		}
	}
	return nil
}

// ParseZCodeMCPServers extracts MCP server definitions from ZCode's local
// setting.json / config.json, supporting both array and named-map encodings.
func ParseZCodeMCPServers(raw []byte) []map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var doc struct {
		MCPServers json.RawMessage `json:"mcpServers"`
		Config     *struct {
			MCPServers json.RawMessage `json:"mcpServers"`
		} `json:"config"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	target := doc.MCPServers
	if len(target) == 0 && doc.Config != nil {
		target = doc.Config.MCPServers
	}
	if !isMeaningfulRawJSON(target) {
		return nil
	}

	var arr []map[string]any
	if json.Unmarshal(target, &arr) == nil && len(arr) > 0 {
		var out []map[string]any
		for _, item := range arr {
			if enabled, ok := item["disabled"].(bool); ok && enabled {
				continue
			}
			out = append(out, item)
		}
		return out
	}

	var obj map[string]map[string]any
	if json.Unmarshal(target, &obj) == nil && len(obj) > 0 {
		names := make([]string, 0, len(obj))
		for k := range obj {
			names = append(names, k)
		}
		sort.Strings(names)
		out := make([]map[string]any, 0, len(names))
		for _, name := range names {
			entry := obj[name]
			if entry == nil {
				continue
			}
			if disabled, ok := entry["disabled"].(bool); ok && disabled {
				continue
			}
			cp := make(map[string]any, len(entry)+1)
			for k, v := range entry {
				cp[k] = v
			}
			if _, hasName := cp["name"]; !hasName {
				cp["name"] = name
			}
			out = append(out, cp)
		}
		return out
	}
	return nil
}

// Keys are tasks awaiting delivery to the parent. A false value means the
// child has exited but its result may still be queued.
type zcodeSubagents map[string]bool

func (workers zcodeSubagents) update(payload json.RawMessage) bool {
	var task struct {
		TaskID, TaskKind, Status string
	}
	if json.Unmarshal(payload, &task) != nil || task.TaskKind != "subagent" || task.TaskID == "" {
		return false
	}
	switch task.Status {
	case "running":
		workers[task.TaskID] = true
	case "completed", "failed", "killed", "stopped", "cancelled", "lost":
		if !workers[task.TaskID] {
			return false
		}
		workers[task.TaskID] = false
	default:
		return false
	}
	return true
}

func (workers zcodeSubagents) consume(payload json.RawMessage) {
	var turn struct {
		OriginMeta struct {
			BackgroundSource, WorkID string
			SubagentResult           *struct{ Status string }
		}
	}
	if json.Unmarshal(payload, &turn) == nil && turn.OriginMeta.BackgroundSource == "subagent" && turn.OriginMeta.SubagentResult != nil {
		delete(workers, turn.OriginMeta.WorkID)
	}
}

// ZCode's legacy session/event stream maps hook lifecycle events to session.updated.
// The payload carries the hook run ID and only terminal updates carry an outcome.
func zcodeHookEvent(payload json.RawMessage, active map[string]struct{}) (Event, bool) {
	var run struct {
		ID         string `json:"hookRunId"`
		Name       string `json:"hookEventName"`
		Outcome    string `json:"outcome"`
		DurationMS *int64 `json:"durationMs"`
		Stdout     string `json:"stdoutPreview"`
		Stderr     string `json:"stderrPreview"`
		Error      string `json:"errorMessage"`
		Reason     string `json:"blockReason"`
		Descriptor struct {
			Visible    bool   `json:"clientVisible"`
			SourceKind string `json:"sourceKind"`
			SourcePath string `json:"sourcePath"`
			PluginName string `json:"pluginName"`
			PluginID   string `json:"pluginId"`
		} `json:"descriptor"`
	}
	if json.Unmarshal(payload, &run) != nil || run.ID == "" || run.Name == "" || !run.Descriptor.Visible || run.Descriptor.SourceKind == "internal" {
		return Event{}, false
	}
	source := firstNonEmpty(run.Descriptor.SourcePath, run.Descriptor.PluginName, run.Descriptor.PluginID)
	label := run.Name
	if source != "" {
		label += " · " + filepath.Base(source)
	}
	diagnostic := firstNonEmpty(run.Stderr, run.Error)
	if run.Reason != "" && run.Reason != diagnostic {
		diagnostic = strings.TrimSpace(run.Reason + "\n" + diagnostic)
	}
	ev := Event{
		Kind:         EventToolStart,
		ToolID:       "zcode-hook-" + run.ID,
		ToolKind:     "status",
		ToolTarget:   source,
		ToolLabel:    truncateLine(label, 100),
		ToolHookName: run.Name,
		ToolDetail:   truncateBlock(strings.TrimSpace(run.Stdout+"\n"+diagnostic), 6000),
	}
	_, started := active[run.ID]
	switch run.Outcome {
	case "":
		if started {
			ev.Kind = EventToolUpdate
		}
		active[run.ID] = struct{}{}
	case "success", "failed", "blocked", "cancelled", "timed_out":
		// An admission denial can produce a terminal payload without running the hook.
		if !started {
			return Event{}, false
		}
		delete(active, run.ID)
		ev.Kind = EventToolEnd
		switch run.Outcome {
		case "blocked":
			ev.ToolMeta = "denied"
		case "cancelled":
			ev.ToolMeta = "stopped"
		default:
			ev.ToolError = run.Outcome != "success"
			if run.DurationMS != nil && *run.DurationMS >= 0 {
				ev.ToolMeta = (time.Duration(*run.DurationMS) * time.Millisecond).String()
			}
		}
	default:
		return Event{}, false
	}
	return ev, true
}

func unwrapZCodeSessionEvent(params json.RawMessage) (string, string, json.RawMessage) {
	var env struct {
		SessionID string          `json:"sessionId"`
		Type      string          `json:"type"`
		Payload   json.RawMessage `json:"payload"`
		Event     *struct {
			SessionID string          `json:"sessionId"`
			Type      string          `json:"type"`
			Payload   json.RawMessage `json:"payload"`
		} `json:"event"`
	}
	if json.Unmarshal(params, &env) != nil {
		return "", "", nil
	}
	if env.Event != nil && env.Event.Type != "" {
		return firstNonEmpty(env.Event.SessionID, env.SessionID), env.Event.Type, env.Event.Payload
	}
	return env.SessionID, env.Type, env.Payload
}

type zcodeReasoning struct {
	DefaultLevel string `json:"defaultLevel"`
	Levels       []struct {
		Value string `json:"value"`
	} `json:"levels"`
}

type zcodeModelRef struct {
	ProviderID string
	ModelID    string
	Reasoning  zcodeReasoning
}

type zcodeCurrentModel struct {
	ProviderID string `json:"providerId"`
	ModelID    string `json:"modelId"`
	Options    struct {
		ReasoningLevel string `json:"reasoningLevel"`
	} `json:"options"`
}

type zcodeSessionInfo struct {
	ID              string
	Title           string
	TitleSource     string
	DefaultProvider string
	AvailableModels []zcodeModelRef
	Current         zcodeCurrentModel
}

func extractZCodeSessionInfo(raw json.RawMessage) zcodeSessionInfo {
	var obj struct {
		SessionID string `json:"sessionId"`
		ID        string `json:"id"`
		Session   struct {
			ID          string `json:"id"`
			SessionID   string `json:"sessionId"`
			Title       string `json:"title"`
			TitleSource string `json:"titleSource"`
			Model       *struct {
				ProviderID string `json:"providerId"`
				ModelID    string `json:"modelId"`
			} `json:"model"`
		} `json:"session"`
		Settings *struct {
			Model *struct {
				Available []struct {
					ProviderID string         `json:"providerId"`
					ModelID    string         `json:"modelId"`
					Reasoning  zcodeReasoning `json:"reasoning"`
					Ref        *struct {
						ProviderID string `json:"providerId"`
						ModelID    string `json:"modelId"`
					} `json:"ref"`
				} `json:"available"`
				Current  zcodeCurrentModel `json:"current"`
				LastUsed *struct {
					ProviderID string `json:"providerId"`
					ModelID    string `json:"modelId"`
				} `json:"lastUsed"`
			} `json:"model"`
		} `json:"settings"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return zcodeSessionInfo{}
	}
	info := zcodeSessionInfo{
		ID:          firstNonEmpty(obj.Session.SessionID, obj.Session.ID, obj.SessionID, obj.ID),
		Title:       obj.Session.Title,
		TitleSource: obj.Session.TitleSource,
	}
	if obj.Settings != nil && obj.Settings.Model != nil {
		info.Current = obj.Settings.Model.Current
		info.DefaultProvider = strings.TrimSpace(info.Current.ProviderID)
		if info.DefaultProvider == "" && obj.Settings.Model.LastUsed != nil {
			info.DefaultProvider = strings.TrimSpace(obj.Settings.Model.LastUsed.ProviderID)
		}
		for _, item := range obj.Settings.Model.Available {
			prov, mid := strings.TrimSpace(item.ProviderID), strings.TrimSpace(item.ModelID)
			if item.Ref != nil {
				prov = firstNonEmpty(strings.TrimSpace(item.Ref.ProviderID), prov)
				mid = firstNonEmpty(strings.TrimSpace(item.Ref.ModelID), mid)
			}
			if prov != "" && mid != "" {
				info.AvailableModels = append(info.AvailableModels, zcodeModelRef{
					ProviderID: prov,
					ModelID:    mid,
					Reasoning:  item.Reasoning,
				})
			}
		}
	}
	if info.DefaultProvider == "" && obj.Session.Model != nil {
		info.DefaultProvider = strings.TrimSpace(obj.Session.Model.ProviderID)
	}
	return info
}

// Explicit selections replace the CLI's options. Restore the level only for
// the resolved provider/model pair, since providers can expose different tiers.
func (info zcodeSessionInfo) reasoningLevel(sel map[string]any, effort string) string {
	var current string
	if info.Current.ProviderID == sel["providerId"] && info.Current.ModelID == sel["modelId"] {
		current = strings.TrimSpace(info.Current.Options.ReasoningLevel)
	}
	for _, model := range info.AvailableModels {
		if model.ProviderID != sel["providerId"] || model.ModelID != sel["modelId"] {
			continue
		}
		spec := model.Reasoning
		if len(spec.Levels) == 0 {
			return firstNonEmpty(current, spec.DefaultLevel)
		}
		for _, candidate := range []string{strings.TrimSpace(effort), current, spec.DefaultLevel} {
			for _, level := range spec.Levels {
				if candidate != "" && strings.EqualFold(candidate, level.Value) {
					return level.Value
				}
			}
		}
		// ZCode uses the last advertised level when no default is supplied.
		return spec.Levels[len(spec.Levels)-1].Value
	}
	return current
}

func resolveZCodeDefaultProvider(req RunRequest) string {
	var baseDirs []string
	if zcodeHome := strings.TrimSpace(req.getenv("ZCODE_HOME")); zcodeHome != "" {
		baseDirs = append(baseDirs, zcodeHome)
	} else if home := req.getenv("HOME"); home != "" {
		baseDirs = append(baseDirs, filepath.Join(home, ".zcode"))
	}
	for _, base := range baseDirs {
		for _, rel := range []string{
			filepath.Join("v2", "provider_config.json"),
			filepath.Join("v2", "config.json"),
			filepath.Join("cli", "config.json"),
		} {
			raw, err := os.ReadFile(filepath.Join(base, rel))
			if err != nil {
				continue
			}
			var doc struct {
				Config *struct {
					DefaultModelSelection *struct {
						ProviderID string `json:"providerId"`
					} `json:"defaultModelSelection"`
				} `json:"config"`
				DefaultModelSelection *struct {
					ProviderID string `json:"providerId"`
				} `json:"defaultModelSelection"`
				Model *struct {
					Main    string `json:"main"`
					Default string `json:"default"`
				} `json:"model"`
			}
			if json.Unmarshal(raw, &doc) != nil {
				continue
			}
			if doc.Config != nil && doc.Config.DefaultModelSelection != nil {
				if p := strings.TrimSpace(doc.Config.DefaultModelSelection.ProviderID); p != "" {
					return p
				}
			}
			if doc.DefaultModelSelection != nil {
				if p := strings.TrimSpace(doc.DefaultModelSelection.ProviderID); p != "" {
					return p
				}
			}
			if doc.Model != nil {
				for _, m := range []string{doc.Model.Main, doc.Model.Default} {
					if prov, id, ok := strings.Cut(strings.TrimSpace(m), "/"); ok && strings.TrimSpace(prov) != "" && strings.TrimSpace(id) != "" {
						return strings.TrimSpace(prov)
					}
				}
			}
		}
	}
	return ""
}

func emitZCodeTitle(sid, title, source string, emit func(Event)) {
	// A default or first_input title is a placeholder, including during replay.
	if title = strings.TrimSpace(title); title != "" && (source == "generated" || source == "custom") {
		emit(Event{Kind: EventSessionInfo, SessionID: sid, SessionTitle: title})
	}
}

func extractZCodeTurnError(payload json.RawMessage) string {
	if len(payload) == 0 {
		return ""
	}
	var p struct {
		Message string `json:"message"`
		Reason  string `json:"reason"`
		Error   *struct {
			Message string `json:"message"`
			Code    any    `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return ""
	}
	if p.Error != nil && strings.TrimSpace(p.Error.Message) != "" {
		return strings.TrimSpace(p.Error.Message)
	}
	return strings.TrimSpace(firstNonEmpty(p.Message, p.Reason))
}

func resolveZCodeModelSelection(rawModel string, available []zcodeModelRef, defaultProvider string) (map[string]any, bool) {
	modelID := strings.TrimSpace(rawModel)
	if modelID == "" {
		return nil, false
	}
	if prov, id, ok := strings.Cut(modelID, "::"); ok && strings.TrimSpace(prov) != "" && strings.TrimSpace(id) != "" {
		return map[string]any{
			"providerId": strings.TrimSpace(prov),
			"modelId":    strings.TrimSpace(id),
		}, true
	}
	defaultProvider = strings.TrimSpace(defaultProvider)
	matchCatalog := func(eq func(a, b string) bool) (zcodeModelRef, bool) {
		var first zcodeModelRef
		found := false
		for _, entry := range available {
			if !eq(entry.ModelID, modelID) {
				continue
			}
			if defaultProvider != "" && entry.ProviderID == defaultProvider {
				return entry, true
			}
			if !found {
				first = entry
				found = true
			}
		}
		return first, found
	}
	if m, ok := matchCatalog(func(a, b string) bool { return a == b }); ok {
		return map[string]any{
			"providerId": m.ProviderID,
			"modelId":    m.ModelID,
		}, true
	}
	if m, ok := matchCatalog(strings.EqualFold); ok {
		return map[string]any{
			"providerId": m.ProviderID,
			"modelId":    m.ModelID,
		}, true
	}
	// Check slash-qualified providerId/modelId only after catalog lookup so models
	// whose own ID contains '/' (e.g. openrouter's "openai/gpt-4o") match verbatim first.
	if prov, id, ok := strings.Cut(modelID, "/"); ok && strings.TrimSpace(prov) != "" && strings.TrimSpace(id) != "" {
		return map[string]any{
			"providerId": strings.TrimSpace(prov),
			"modelId":    strings.TrimSpace(id),
		}, true
	}
	if defaultProvider != "" {
		return map[string]any{
			"providerId": defaultProvider,
			"modelId":    modelID,
		}, true
	}
	return nil, false
}

func normalizeZCodeToolJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	// Tool arguments in streaming events are sometimes JSON-encoded strings (`"{\"command\":\"ls\"}"`).
	if strings.HasPrefix(trimmed, `"`) {
		if unquoted, err := strconv.Unquote(trimmed); err == nil {
			u := strings.TrimSpace(unquoted)
			if strings.HasPrefix(u, "{") || strings.HasPrefix(u, "[") {
				return json.RawMessage(u)
			}
		}
	}
	return raw
}

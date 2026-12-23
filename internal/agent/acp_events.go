package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type acpTurnHooks struct {
	expectedSessionID func(replaying bool) string
	onConfigUpdate    func(sessionID string, upd acpUpdate)
	onKiroCommands    func(raw json.RawMessage)
}

// acpTurnProcessor encapsulates the shared per-turn ACP event translation,
// tool call tracking, interactive permission approval, and prompt completion
// state used by both single-turn startACP and warm-pooled startACPWithPool.
type acpTurnProcessor struct {
	ctx        context.Context
	req        RunRequest
	cfg        acpConfig
	formatTool func(string, json.RawMessage) (string, string)
	onEvent    func(Event)
	writeJSON  func(any) error
	commands   *acpCommandSet
	hooks      acpTurnHooks

	suppressUpdates atomic.Bool
	emittedThought  atomic.Bool
	titles          sessionTitles
	goals           acpGoals
	mimoDrain       miMoCodeDrain
	questions       acpQuestions

	permMu       sync.Mutex
	permSeq      int
	pendingPerms map[string]*acpPendingPerm

	toolsMu sync.Mutex
	tools   map[string]*acpToolTracker

	usageMu     sync.Mutex
	lastCostUSD float64

	browser       browserTracker
	subagents     bgSubagentTracker
	emittedImages map[string]bool
}

func newACPTurnProcessor(
	ctx context.Context,
	req RunRequest,
	cfg acpConfig,
	commands *acpCommandSet,
	onEvent func(Event),
	writeJSON func(any) error,
	hooks acpTurnHooks,
) *acpTurnProcessor {
	formatTool := cfg.FormatToolCall
	if formatTool == nil {
		formatTool = formatToolCall
	}
	p := &acpTurnProcessor{
		ctx:           ctx,
		req:           req,
		cfg:           cfg,
		formatTool:    formatTool,
		onEvent:       onEvent,
		writeJSON:     writeJSON,
		commands:      commands,
		hooks:         hooks,
		mimoDrain:     newMiMoCodeDrain(req.Provider),
		pendingPerms:  map[string]*acpPendingPerm{},
		tools:         map[string]*acpToolTracker{},
		emittedImages: map[string]bool{},
	}
	p.questions = acpQuestions{ctx: ctx, emit: p.emit, write: writeJSON}
	return p
}

func (p *acpTurnProcessor) emit(ev Event) {
	if p.onEvent != nil {
		p.onEvent(ev)
	}
}

func (p *acpTurnProcessor) bindSession(sid string) {
	p.subagents.bindSession(sid)
}

func (p *acpTurnProcessor) closeSubagents(stopped bool) {
	p.subagents.finishAll(p.emit, stopped)
}

func (p *acpTurnProcessor) emitImages(paths []string) {
	for _, imgPath := range paths {
		if imgPath == "" || p.emittedImages[imgPath] {
			continue
		}
		p.emittedImages[imgPath] = true
		p.emit(Event{Kind: EventText, Text: markdownImageBlock(imgPath)})
	}
}

func (p *acpTurnProcessor) resolveApproval(approvalID string, decision ApprovalDecision) bool {
	p.permMu.Lock()
	defer p.permMu.Unlock()
	pending, ok := p.pendingPerms[approvalID]
	if !ok || p.ctx.Err() != nil {
		return false
	}
	id := selectACPOptionID(pending.options, decision)
	if id == "" && decision != ApprovalDeny {
		return false
	}
	delete(p.pendingPerms, approvalID)
	pending.ch <- id
	return true
}

func (p *acpTurnProcessor) handleReverseRequest(msg acpMessage) bool {
	if msg.Method == "session/request_permission" {
		p.handlePermission(msg.ID, msg.Params)
		return true
	}
	return p.questions.handle(p.req.Provider, msg)
}

func (p *acpTurnProcessor) handlePermission(rawID json.RawMessage, rawParams json.RawMessage) {
	var params acpPermissionParams
	if err := json.Unmarshal(rawParams, &params); err != nil {
		_ = p.writeJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      rawID,
			"result":  map[string]any{"outcome": map[string]any{"outcome": "cancelled"}},
		})
		return
	}
	if p.questions.permission(p.req.Provider, rawID, params) {
		return
	}
	p.permMu.Lock()
	p.permSeq++
	apID := fmt.Sprintf("acp-ap-%d", p.permSeq)
	ch := make(chan string, 1)
	p.pendingPerms[apID] = &acpPendingPerm{options: params.Options, ch: ch}
	p.permMu.Unlock()

	p.emit(buildACPApprovalEvent(apID, p.cfg.ProviderName, params, p.req.WorktreePath))

	// Wait for the user's ApprovalCard click in a separate goroutine so the
	// stdout scanner stays non-blocking and continues processing updates.
	go func(idCopy json.RawMessage) {
		select {
		case optID := <-ch:
			if optID != "" {
				_ = p.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      idCopy,
					"result": map[string]any{
						"outcome": map[string]any{
							"outcome":  "selected",
							"optionId": optID,
						},
					},
				})
			} else {
				_ = p.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      idCopy,
					"result":  map[string]any{"outcome": map[string]any{"outcome": "cancelled"}},
				})
			}
		case <-p.ctx.Done():
			p.permMu.Lock()
			delete(p.pendingPerms, apID)
			p.permMu.Unlock()
		}
	}(append(json.RawMessage(nil), rawID...))
}

func (p *acpTurnProcessor) handleUpdate(msg acpMessage) {
	if msg.Method == "_kiro.dev/commands/available" {
		if p.hooks.onKiroCommands != nil {
			p.hooks.onKiroCommands(msg.Params)
		}
		return
	}
	var env acpUpdateEnvelope
	if err := json.Unmarshal(msg.Params, &env); err != nil || len(env.Update) == 0 {
		return
	}
	var upd acpUpdate
	if err := json.Unmarshal(env.Update, &upd); err != nil {
		return
	}
	p.goals.update(p.req.Provider, env, upd.SessionUpdate, p.emit)
	// Resume can replay both old chat messages and the only available title.
	// Current commands may also arrive only during session/load.
	replaying := p.suppressUpdates.Load()
	if replaying && upd.SessionUpdate != "session_info_update" &&
		upd.SessionUpdate != "available_commands_update" {
		return
	}
	if p.hooks.expectedSessionID != nil {
		if sid := p.hooks.expectedSessionID(replaying); sid != "" && env.SessionID != sid {
			return
		}
	}
	if p.mimoDrain != nil {
		defer p.mimoDrain.received()
	}

	switch upd.SessionUpdate {
	case "current_mode_update", "config_option_update":
		if p.hooks.onConfigUpdate != nil {
			p.hooks.onConfigUpdate(env.SessionID, upd)
		}

	case "agent_thought_chunk":
		if txt := extractACPTextContent(upd.Content, upd.Text); txt != "" {
			p.emittedThought.Store(true)
			p.emit(Event{Kind: EventThinking, Text: txt})
		}

	case "agent_message_chunk":
		if txt := extractACPTextContent(upd.Content, upd.Text); txt != "" {
			p.emit(Event{Kind: EventText, Text: txt})
		}
		p.emitImages(extractContentImages(upd.Content))

	case "plan":
		if len(upd.Entries) > 0 {
			steps := make([]PlanStep, 0, len(upd.Entries))
			for _, e := range upd.Entries {
				title := strings.TrimSpace(firstNonEmpty(e.Content, e.Title))
				if title == "" {
					continue
				}
				steps = append(steps, PlanStep{
					Title:  title,
					Status: normalizePlanStatus(e.Status),
				})
			}
			if len(steps) > 0 {
				p.emit(Event{Kind: EventPlan, PlanSteps: steps})
			}
		}

	case "checkpoint":
		p.emit(Event{Kind: EventStatus, Text: "Checkpoint saved"})

	case "compact_boundary", "compaction":
		p.emit(Event{Kind: EventStatus, Text: "Context compacted"})

	case "available_commands_update":
		if p.commands != nil {
			p.commands.update(env.SessionID, acpCommandList{commands: upd.AvailableCommands}, p.emit)
		}

	case "session_info_update":
		p.titles.update(env.SessionID, firstNonEmpty(upd.Title, upd.Name), p.emit)

	case "usage_update":
		var costUSD float64
		if upd.Cost != nil && upd.Cost.Amount > 0 && (upd.Cost.Currency == "" || strings.EqualFold(upd.Cost.Currency, "USD")) {
			costUSD = upd.Cost.Amount
			p.usageMu.Lock()
			p.lastCostUSD = costUSD
			p.usageMu.Unlock()
		}
		total := upd.TotalTokens
		if total == 0 {
			total = upd.InputTokens + upd.OutputTokens
		}
		if total == 0 {
			total = upd.Used
		}
		if total > 0 || costUSD > 0 || upd.Size > 0 {
			p.emit(Event{
				Kind: EventUsage,
				Usage: &UsageStats{
					InputTokens:    upd.InputTokens,
					OutputTokens:   upd.OutputTokens,
					CachedTokens:   upd.CachedReadTokens,
					ThinkingTokens: upd.ThoughtTokens,
					TotalTokens:    total,
					ContextUsed:    upd.Used,
					ContextWindow:  upd.Size,
					CostUSD:        costUSD,
				},
			})
		}

	case "tool_call", "tool_call_update":
		p.processToolUpdate(upd)
	}
}

func isACPExecTool(kind, name, title string) bool {
	return strings.EqualFold(kind, "execute") ||
		name == "run_command" ||
		strings.EqualFold(name, "bash") ||
		strings.EqualFold(name, "shell") ||
		strings.EqualFold(name, "terminal") ||
		strings.EqualFold(title, "bash") ||
		strings.EqualFold(title, "shell") ||
		strings.EqualFold(title, "terminal")
}

func (p *acpTurnProcessor) computeToolFields(rawName, rawTitle, rawKind string, rawIn json.RawMessage, locations []acpToolLocation) (name string, sem SemanticTool, input, command string) {
	name = firstNonEmpty(rawName, rawTitle, "tool")
	locPaths := make([]string, 0, len(locations))
	for _, loc := range locations {
		if locPath := strings.TrimSpace(loc.Path); locPath != "" {
			locPaths = append(locPaths, locPath)
		}
	}
	sem = SemanticizeToolCall(rawName, rawTitle, rawKind, rawIn, locPaths...)
	if sem.Action == ToolActionCommand || isACPExecTool(rawKind, name, rawTitle) {
		command = toolCommand(rawIn)
	}
	input = formatToolInput(rawIn)
	// Preserve provider-specific formatting hooks (e.g. Hermes skill/memory)
	// when semanticization fell back to generic ToolActionTool.
	if sem.Action == ToolActionTool && p.formatTool != nil {
		if customLbl, _ := p.formatTool(name, rawIn); customLbl != "" && customLbl != name {
			sem.Label = truncateLine(customLbl, 64)
			sem.Target = sem.Label
		}
	}
	return name, sem, input, command
}

func (p *acpTurnProcessor) processToolUpdate(upd acpUpdate) {
	id := firstNonEmpty(upd.ToolCallID, upd.Name, upd.Title, "tool")
	rawIn := firstMeaningfulRaw(upd.RawInput, upd.Args)
	partial := extractACPToolOutput(upd.Content, upd.RawOutput)
	isInitialCall := upd.SessionUpdate == "tool_call"

	p.toolsMu.Lock()
	tr, exists := p.tools[id]
	if isInitialCall && exists {
		p.toolsMu.Unlock()
		return
	}
	var prevAction ToolAction
	var prevTarget, prevSummary, prevLabel, prevInput, prevCommand, prevKind string
	if !exists {
		tr = &acpToolTracker{
			name:      strings.TrimSpace(upd.Name),
			title:     strings.TrimSpace(upd.Title),
			kind:      strings.TrimSpace(upd.Kind),
			rawInput:  append(json.RawMessage(nil), rawIn...),
			locations: append([]acpToolLocation(nil), upd.Locations...),
			startedAt: time.Now(),
		}
		p.tools[id] = tr
	} else {
		prevAction, prevTarget, prevSummary, prevLabel, prevInput, prevCommand, prevKind =
			tr.action, tr.target, tr.summary, tr.label, tr.input, tr.command, tr.toolKind
		if strings.TrimSpace(upd.Name) != "" {
			tr.name = strings.TrimSpace(upd.Name)
		}
		tr.title = mergeACPTitle(tr.title, upd.Title)
		if strings.TrimSpace(upd.Kind) != "" {
			tr.kind = strings.TrimSpace(upd.Kind)
		}
		// Keep earlier rawInput when later updates omit it or send empty {}.
		if len(rawIn) > 0 {
			tr.rawInput = append(json.RawMessage(nil), rawIn...)
		}
		if len(upd.Locations) > 0 {
			tr.locations = append([]acpToolLocation(nil), upd.Locations...)
		}
	}
	resolvedName, sem, input, command := p.computeToolFields(tr.name, tr.title, tr.kind, tr.rawInput, tr.locations)
	if sem.Action != "" {
		tr.action = sem.Action
	}
	if sem.Target != "" {
		tr.target = sem.Target
	}
	if sem.Summary != "" {
		tr.summary = sem.Summary
	}
	if sem.Label != "" && sem.Label != "tool" {
		tr.label = sem.Label
	}
	if input != "" {
		tr.input = input
	}
	if command != "" {
		tr.command = command
	}
	if sem.Kind != "" {
		tr.toolKind = sem.Kind
	}
	if partial != "" {
		tr.output = partial
	}
	status := strings.ToLower(strings.TrimSpace(upd.Status))
	shouldEnd := !tr.ended && (status == "completed" || status == "failed" || status == "cancelled" || status == "error")
	if shouldEnd {
		tr.ended = true
	}
	metaChanged := exists && (tr.action != prevAction || tr.target != prevTarget || tr.summary != prevSummary || tr.label != prevLabel || tr.input != prevInput || tr.command != prevCommand || tr.toolKind != prevKind)
	finalAction, finalTarget, finalSummary, finalLabel, finalInput, finalOutput, finalCommand, finalKind :=
		tr.action, tr.target, tr.summary, tr.label, tr.input, tr.output, tr.command, tr.toolKind
	mergedRawIn := append(json.RawMessage(nil), tr.rawInput...)
	elapsed := time.Since(tr.startedAt)
	p.toolsMu.Unlock()

	if !exists {
		if ev, ok := p.browser.event(EventToolStart, id, "", resolvedName, mergedRawIn, false); ok {
			p.emit(ev)
		}
	}
	browserKind := EventToolUpdate
	if shouldEnd {
		browserKind = EventToolEnd
	}
	if ev, ok := p.browser.event(browserKind, id, "", resolvedName, mergedRawIn, shouldEnd && status != "completed", upd.Content, upd.RawOutput); ok {
		if exists || shouldEnd || ev.Browser.Frame != "" {
			p.emit(ev)
		}
		return
	}
	if steps := parseACPToolPlan(resolvedName, mergedRawIn); len(steps) > 0 {
		p.emit(Event{Kind: EventPlan, PlanSteps: steps})
	}
	if strings.EqualFold(resolvedName, "ask_question") || strings.EqualFold(resolvedName, "AskUserQuestion") {
		if qs := ParseStructuredQuestions(mergedRawIn); len(qs) > 0 {
			p.emit(Event{Kind: EventQuestions, ToolID: id, Questions: qs})
		}
	}

	if !exists {
		startDetail := finalInput
		if !isInitialCall {
			startDetail = firstNonEmpty(partial, finalInput)
		}
		p.emit(Event{
			Kind:        EventToolStart,
			ToolID:      id,
			ToolKind:    finalKind,
			ToolAction:  finalAction,
			ToolTarget:  finalTarget,
			ToolSummary: finalSummary,
			ToolLabel:   finalLabel,
			ToolDetail:  startDetail,
			ToolCommand: finalCommand,
		})
		p.emit(Event{Kind: EventLog, Text: "$ " + finalLabel})
	}

	if shouldEnd {
		resDetail := firstNonEmpty(partial, finalOutput, finalInput)
		exitCode := extractACPExitCode(upd.RawOutput, resDetail)
		failed := status == "failed" || status == "error" || (exitCode != nil && *exitCode != 0)
		if exitCode == nil && (status == "failed" || status == "error") {
			code := 1
			exitCode = &code
		}
		if p.subagents.onToolComplete(p.ctx, resolvedName, mergedRawIn, upd.RawOutput, id, finalTarget, finalSummary, finalLabel, resDetail, failed, p.emit) {
			p.emitImages(extractContentImages(upd.Content))
			p.emitImages(extractContentImages(upd.RawOutput))
			return
		}
		meta := ""
		if status == "cancelled" {
			meta = "stopped"
		} else if !isInitialCall && elapsed >= 50*time.Millisecond {
			meta = fmt.Sprintf("%.1fs", elapsed.Seconds())
		}
		p.emit(Event{
			Kind:         EventToolEnd,
			ToolID:       id,
			ToolKind:     finalKind,
			ToolAction:   finalAction,
			ToolTarget:   finalTarget,
			ToolSummary:  finalSummary,
			ToolLabel:    finalLabel,
			ToolMeta:     meta,
			ToolDetail:   resDetail,
			ToolCommand:  finalCommand,
			ToolExitCode: exitCode,
			ToolError:    failed,
		})
		p.emitImages(extractContentImages(upd.Content))
		p.emitImages(extractContentImages(upd.RawOutput))
	} else if !isInitialCall && (partial != "" || metaChanged) {
		// Emit live updates whenever in_progress resolves bare titles/rawInput
		// even before any stdout/content chunk arrives.
		p.emit(Event{
			Kind:        EventToolUpdate,
			ToolID:      id,
			ToolKind:    finalKind,
			ToolAction:  finalAction,
			ToolTarget:  finalTarget,
			ToolSummary: finalSummary,
			ToolLabel:   finalLabel,
			ToolDetail:  firstNonEmpty(partial, finalOutput, finalInput),
			ToolCommand: finalCommand,
		})
	}
}

func (p *acpTurnProcessor) finalizePromptResult(
	rawResult json.RawMessage,
	sid string,
	preTurnState any,
	stdoutEOF <-chan struct{},
	doneEvent *Event,
) error {
	var pr acpPromptResult
	if err := json.Unmarshal(rawResult, &pr); err != nil {
		return fmt.Errorf("decode ACP prompt result: %w", err)
	}
	switch pr.StopReason {
	case "end_turn", "":
		if err := p.mimoDrain.wait(p.ctx, stdoutEOF); err != nil {
			return err
		}
	case "cancelled":
		doneEvent.Outcome = TurnCancelled
	default:
		doneEvent.Outcome = TurnInterrupted
		doneEvent.Text = pr.StopReason
	}
	if pr.Usage != nil {
		if pr.Usage.ThoughtTokens > 0 && !p.emittedThought.Load() {
			var fallback []string
			if p.cfg.FallbackThinking != nil {
				fallback = p.cfg.FallbackThinking(sid, preTurnState)
			}
			if len(fallback) > 0 {
				for i, th := range fallback {
					p.emit(Event{
						Kind:    EventThinking,
						BlockID: fmt.Sprintf("acp-fallback-think-%03d", i),
						Text:    th,
					})
				}
			} else {
				p.emit(Event{
					Kind:    EventThinking,
					BlockID: "acp-fallback-think-000",
					Text:    fmt.Sprintf("Reasoning completed (%d thinking tokens)", pr.Usage.ThoughtTokens),
				})
			}
		}
		totalTokens := pr.Usage.TotalTokens
		if totalTokens == 0 {
			totalTokens = pr.Usage.InputTokens + pr.Usage.OutputTokens
		}
		p.usageMu.Lock()
		costUSD := p.lastCostUSD
		p.usageMu.Unlock()
		if totalTokens > 0 || costUSD > 0 {
			p.emit(Event{
				Kind: EventUsage,
				Usage: &UsageStats{
					InputTokens:    pr.Usage.InputTokens,
					OutputTokens:   pr.Usage.OutputTokens,
					CachedTokens:   pr.Usage.CachedReadTokens,
					ThinkingTokens: pr.Usage.ThoughtTokens,
					TotalTokens:    totalTokens,
					CostUSD:        costUSD,
				},
			})
			if totalTokens > 0 {
				p.emit(Event{Kind: EventLog, Text: fmt.Sprintf("✓ %d tokens", totalTokens)})
			}
		}
	}
	p.subagents.finishAll(p.emit, doneEvent.Outcome != "")
	if doneEvent.Outcome == "" {
		p.emit(Event{Kind: EventTurnCompleted})
	}
	return nil
}

package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

func codexSummaryEvent(id string, index int, text string, replace bool) Event {
	return Event{Kind: EventThinking, SummaryID: fmt.Sprintf("codex-summary-%s-%d", id, index), Text: text, ReplaceBlock: replace}
}

func formatToolDurationMs(ms int64) string {
	if ms <= 0 {
		return ""
	}
	sec := int((ms + 500) / 1000)
	if sec < 1 {
		sec = 1
	}
	if sec >= 60 {
		return fmt.Sprintf("%dm %ds", sec/60, sec%60)
	}
	return fmt.Sprintf("%ds", sec)
}

func (s *codexAppServerSession) feedAgentText(itemID, full string, final bool) {
	s.msgMu.Lock()
	f := s.msgFilters[itemID]
	if f == nil {
		f = &codexTextFilter{}
		s.msgFilters[itemID] = f
	}
	s.msgMu.Unlock()
	f.feed(full, final, func(chunk string) {
		if chunk != "" {
			s.emit(Event{Kind: EventText, Text: chunk, TextID: itemID})
		}
	}, func(dir CodexDirective) {
		if dir.Title != "" {
			s.emit(Event{Kind: EventStatus, Text: dir.Title})
		}
	})
}

func (s *codexAppServerSession) updateGoal(method string, raw json.RawMessage, rpcErr *acpRPCError) {
	s.stateMu.Lock()
	sid := s.threadID
	s.stateMu.Unlock()
	if rpcErr == nil {
		s.goals.update(sid, method, raw, s.emit, s.finishTurn)
	} else if rpcErr.Code == -32601 {
		s.emit(Event{Kind: EventGoal, SessionID: sid, Err: rpcErr.Message})
	}
}

func (s *codexAppServerSession) markCodexStepToken() {
	s.codexStepMu.Lock()
	if s.codexStepFirstTokenAt.IsZero() {
		s.codexStepFirstTokenAt = time.Now()
		if s.codexStepStartedAt.IsZero() {
			s.codexStepStartedAt = s.codexStepFirstTokenAt
		}
	}
	s.codexStepMu.Unlock()
}

// A tool or reasoning item can be the only observable activity in a step.
// Keep its timestamp separate so a later text delta still wins, and tool
// execution time is never used as the streaming window.
func (s *codexAppServerSession) markCodexStepActivity(kind string) {
	switch kind {
	case "agentMessage", "reasoning", "commandExecution", "fileChange", "mcpToolCall",
		"webSearch", "collabAgentToolCall", "dynamicToolCall", "imageGeneration":
		s.codexStepMu.Lock()
		if s.codexStepActivityAt.IsZero() && !s.codexStepStartedAt.IsZero() {
			s.codexStepActivityAt = time.Now()
		}
		s.codexStepMu.Unlock()
	}
}

func (s *codexAppServerSession) handleServerRequest(rawID json.RawMessage, method string, rawParams json.RawMessage) {
	idCopy := append(json.RawMessage(nil), rawID...)
	switch method {
	case "item/commandExecution/requestApproval":
		var p struct {
			ItemID  string `json:"itemId"`
			Command string `json:"command"`
			Cwd     string `json:"cwd"`
			Reason  string `json:"reason"`
		}
		_ = json.Unmarshal(rawParams, &p)
		s.permMu.Lock()
		s.permSeq++
		apID := fmt.Sprintf("codex-ap-%d", s.permSeq)
		ch := make(chan ApprovalDecision, 1)
		s.pendingPerms[apID] = &codexPendingApproval{method: method, ch: ch}
		s.permMu.Unlock()

		headline := "Run command"
		if strings.TrimSpace(p.Command) != "" {
			headline = "Run " + truncateLine(UnwrapShellCommand(p.Command), 120)
		}
		note := firstNonEmpty(p.Reason, "Codex requires your confirmation before executing this command.")
		params := []ApprovalParam{{Key: "Tool", Value: "commandExecution"}}
		if p.Command != "" {
			params = append(params, ApprovalParam{Key: "Command", Value: p.Command})
		}
		if dir := firstNonEmpty(p.Cwd, s.req.WorktreePath); dir != "" {
			params = append(params, ApprovalParam{Key: "Worktree", Value: dir})
		}
		s.emit(Event{
			Kind:             EventApproval,
			ToolID:           p.ItemID,
			ApprovalID:       apID,
			ApprovalHeadline: headline,
			ApprovalRisk:     classifyACPApprovalRisk("command", "execute", p.Command),
			ApprovalNote:     note,
			ApprovalParams:   params,
			ApprovalOptions:  []ApprovalDecision{ApprovalDeny, ApprovalAllowOnce, ApprovalAllowAlways},
		})
		go func() {
			select {
			case dec := <-ch:
				decision := "decline"
				switch dec {
				case ApprovalAllowOnce:
					decision = "accept"
				case ApprovalAllowAlways:
					decision = "acceptForSession"
				}
				_ = s.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      idCopy,
					"result":  map[string]any{"decision": decision},
				})
			case <-s.runCtx.Done():
				s.permMu.Lock()
				delete(s.pendingPerms, apID)
				s.permMu.Unlock()
			}
		}()

	case "item/fileChange/requestApproval":
		var p struct {
			ItemID    string `json:"itemId"`
			Reason    string `json:"reason"`
			GrantRoot string `json:"grantRoot"`
		}
		_ = json.Unmarshal(rawParams, &p)
		s.permMu.Lock()
		s.permSeq++
		apID := fmt.Sprintf("codex-ap-%d", s.permSeq)
		ch := make(chan ApprovalDecision, 1)
		s.pendingPerms[apID] = &codexPendingApproval{method: method, ch: ch}
		s.permMu.Unlock()

		headline := "Apply file changes"
		if p.GrantRoot != "" {
			headline = "Edit files in " + truncateLine(p.GrantRoot, 100)
		}
		params := []ApprovalParam{{Key: "Tool", Value: "fileChange"}}
		if p.GrantRoot != "" {
			params = append(params, ApprovalParam{Key: "Path", Value: p.GrantRoot})
		}
		if s.req.WorktreePath != "" {
			params = append(params, ApprovalParam{Key: "Worktree", Value: s.req.WorktreePath})
		}
		s.emit(Event{
			Kind:             EventApproval,
			ToolID:           p.ItemID,
			ApprovalID:       apID,
			ApprovalHeadline: headline,
			ApprovalRisk:     "medium",
			ApprovalNote:     firstNonEmpty(p.Reason, "Codex requires your confirmation before modifying files."),
			ApprovalParams:   params,
			ApprovalOptions:  []ApprovalDecision{ApprovalDeny, ApprovalAllowOnce, ApprovalAllowAlways},
		})
		go func() {
			select {
			case dec := <-ch:
				decision := "decline"
				switch dec {
				case ApprovalAllowOnce:
					decision = "accept"
				case ApprovalAllowAlways:
					decision = "acceptForSession"
				}
				_ = s.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      idCopy,
					"result":  map[string]any{"decision": decision},
				})
			case <-s.runCtx.Done():
				s.permMu.Lock()
				delete(s.pendingPerms, apID)
				s.permMu.Unlock()
			}
		}()

	case "item/permissions/requestApproval":
		var p struct {
			ItemID      string          `json:"itemId"`
			Reason      string          `json:"reason"`
			Permissions json.RawMessage `json:"permissions"`
		}
		_ = json.Unmarshal(rawParams, &p)
		s.permMu.Lock()
		s.permSeq++
		apID := fmt.Sprintf("codex-ap-%d", s.permSeq)
		ch := make(chan ApprovalDecision, 1)
		s.pendingPerms[apID] = &codexPendingApproval{method: method, permissions: p.Permissions, ch: ch}
		s.permMu.Unlock()

		s.emit(Event{
			Kind:             EventApproval,
			ToolID:           p.ItemID,
			ApprovalID:       apID,
			ApprovalHeadline: "Grant additional permissions",
			ApprovalRisk:     "high",
			ApprovalNote:     firstNonEmpty(p.Reason, "Codex is requesting expanded sandbox permissions."),
			ApprovalParams:   []ApprovalParam{{Key: "Permissions", Value: truncateLine(string(p.Permissions), 180)}},
			ApprovalOptions:  []ApprovalDecision{ApprovalDeny, ApprovalAllowOnce, ApprovalAllowAlways},
		})
		go func(perms json.RawMessage) {
			select {
			case dec := <-ch:
				res := map[string]any{"permissions": map[string]any{}}
				if dec != ApprovalDeny {
					var parsed any = map[string]any{}
					_ = json.Unmarshal(perms, &parsed)
					res["permissions"] = parsed
					if dec == ApprovalAllowAlways {
						res["scope"] = "session"
					} else {
						res["scope"] = "turn"
					}
				}
				_ = s.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      idCopy,
					"result":  res,
				})
			case <-s.runCtx.Done():
				s.permMu.Lock()
				delete(s.pendingPerms, apID)
				s.permMu.Unlock()
			}
		}(append(json.RawMessage(nil), p.Permissions...))

	case "item/tool/requestUserInput":
		var p struct {
			Questions []struct {
				ID       string `json:"id"`
				Header   string `json:"header"`
				Question string `json:"question"`
				IsOther  bool   `json:"isOther"`
				IsSecret bool   `json:"isSecret"`
				Options  []struct {
					Label       string `json:"label"`
					Description string `json:"description"`
				} `json:"options"`
			} `json:"questions"`
		}
		if json.Unmarshal(rawParams, &p) != nil || len(p.Questions) == 0 {
			_ = s.writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      idCopy,
				"result":  map[string]any{"answers": map[string]any{}},
			})
			return
		}
		var items []QuestionItem
		var qIDs []string
		for _, q := range p.Questions {
			qIDs = append(qIDs, q.ID)
			opts := make([]QuestionOption, 0, len(q.Options))
			for i, opt := range q.Options {
				built := buildQuestionOption(i+1, opt.Label)
				built.Description = strings.TrimSpace(opt.Description)
				built.Value = opt.Label
				opts = append(opts, built)
			}
			items = append(items, QuestionItem{
				Prompt:   firstNonEmpty(q.Question, q.Header),
				Options:  opts,
				HasOther: !q.IsOther && len(opts) > 0,
				Required: true,
				IsSecret: q.IsSecret,
			})
		}
		reply := newQuestionRequest(s.runCtx, func(answers []QuestionAnswer) (any, bool) {
			return codexQuestionAnswers(qIDs, items, answers)
		}, func(answers any) {
			_ = s.writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      idCopy,
				"result":  map[string]any{"answers": answers},
			})
		})
		s.questionMu.Lock()
		for id, old := range s.pendingQuestions {
			if !old.reply.Pending() {
				delete(s.pendingQuestions, id)
			}
		}
		s.questionSeq++
		qKey := fmt.Sprintf("codex-q-%d", s.questionSeq)
		s.pendingQuestions[qKey] = &codexPendingQuestion{questionIDs: qIDs, reply: reply}
		s.questionMu.Unlock()

		s.emit(Event{
			Kind:            EventQuestions,
			QuestionID:      qKey,
			Questions:       items,
			QuestionRequest: reply,
		})

	default:
		_ = s.writeJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      idCopy,
			"error":   map[string]any{"code": -32601, "message": "method not supported by client: " + method},
		})
	}
}

func (s *codexAppServerSession) handleNotification(method string, rawParams json.RawMessage) {
	// The transport also broadcasts child turns. Their output and
	// completion belong to the worker, never to the active parent turn.
	var scope struct{ ThreadID string }
	if json.Unmarshal(rawParams, &scope) == nil && scope.ThreadID != "" {
		s.stateMu.Lock()
		sid := s.threadID
		s.stateMu.Unlock()
		if sid != "" && scope.ThreadID != sid {
			return
		}
	}
	switch method {
	case "thread/goal/updated", "thread/goal/cleared":
		s.updateGoal(method, rawParams, nil)
	case "thread/started", "thread/name/updated":
		// The server also announces child threads. Only the RPC response
		// binds the primary session, never a broadcast notification.
		id, name, _ := extractCodexThread(rawParams)
		s.titles.update(id, name, s.emit)

	case "thread/compacted":
		s.codexStepMu.Lock()
		s.codexNextCompact = true
		s.codexStepMu.Unlock()
		s.emit(Event{Kind: EventStatus, Text: "Context compacted"})

	case "thread/tokenUsage/updated":
		var p struct {
			TokenUsage struct {
				Total *struct {
					InputTokens           int `json:"inputTokens"`
					CachedInputTokens     int `json:"cachedInputTokens"`
					OutputTokens          int `json:"outputTokens"`
					ReasoningOutputTokens int `json:"reasoningOutputTokens"`
					TotalTokens           int `json:"totalTokens"`
				} `json:"total"`
				Last *struct {
					InputTokens           int `json:"inputTokens"`
					CachedInputTokens     int `json:"cachedInputTokens"`
					OutputTokens          int `json:"outputTokens"`
					ReasoningOutputTokens int `json:"reasoningOutputTokens"`
					TotalTokens           int `json:"totalTokens"`
				} `json:"last"`
				ModelContextWindow int `json:"modelContextWindow"`
			} `json:"tokenUsage"`
		}
		if json.Unmarshal(rawParams, &p) == nil && p.TokenUsage.Total != nil {
			t := p.TokenUsage.Total
			ctxUsed := t.InputTokens
			if p.TokenUsage.Last != nil && p.TokenUsage.Last.TotalTokens > 0 {
				ctxUsed = p.TokenUsage.Last.TotalTokens
			}
			total := t.TotalTokens
			if total == 0 {
				total = t.InputTokens + t.OutputTokens
			}
			var step *StepUsage
			if l := p.TokenUsage.Last; l != nil && (l.InputTokens+l.OutputTokens+l.TotalTokens > 0) {
				key := fmt.Sprintf("%d:%d:%d:%d:%d", l.InputTokens, l.CachedInputTokens, l.OutputTokens, l.ReasoningOutputTokens, l.TotalTokens)
				now := time.Now()
				s.codexStepMu.Lock()
				if key != s.codexLastUsageKey {
					s.codexLastUsageKey = key
					s.codexStepSeq++
					stepCtx := l.InputTokens
					if stepCtx == 0 {
						stepCtx = l.TotalTokens
					}
					if stepCtx < l.CachedInputTokens {
						stepCtx = l.InputTokens + l.CachedInputTokens
					}
					stepTotal := l.TotalTokens
					if stepTotal == 0 {
						stepTotal = stepCtx + l.OutputTokens + l.ReasoningOutputTokens
					}
					var durMs, ttftMs, activityMs int64
					var tps float64
					if !s.codexStepStartedAt.IsZero() && now.After(s.codexStepStartedAt) {
						durMs = now.Sub(s.codexStepStartedAt).Milliseconds()
						if !s.codexStepFirstTokenAt.IsZero() && s.codexStepFirstTokenAt.After(s.codexStepStartedAt) {
							ttftMs = s.codexStepFirstTokenAt.Sub(s.codexStepStartedAt).Milliseconds()
						} else if s.codexStepActivityAt.After(s.codexStepStartedAt) {
							activityMs = s.codexStepActivityAt.Sub(s.codexStepStartedAt).Milliseconds()
						}
						outTok := l.OutputTokens + l.ReasoningOutputTokens
						if outTok > 0 {
							genDur := now.Sub(s.codexStepStartedAt)
							if !s.codexStepFirstTokenAt.IsZero() && now.After(s.codexStepFirstTokenAt) {
								genDur = now.Sub(s.codexStepFirstTokenAt)
							}
							if genDur >= 50*time.Millisecond {
								tps = float64(outTok) / genDur.Seconds()
							}
						}
					}
					step = &StepUsage{
						StepID:         fmt.Sprintf("codex-step-%d", s.codexStepSeq),
						Model:          firstNonEmpty(s.codexReroute, s.codexThreadModel, s.req.Model),
						InputTokens:    max(0, stepCtx-l.CachedInputTokens),
						OutputTokens:   l.OutputTokens,
						CachedTokens:   l.CachedInputTokens,
						ThinkingTokens: l.ReasoningOutputTokens,
						TotalTokens:    stepTotal,
						ContextUsed:    stepCtx,
						ContextWindow:  p.TokenUsage.ModelContextWindow,
						DurationMs:     durMs,
						TTFTMs:         ttftMs,
						FirstItemMs:    activityMs,
						TokensPerSec:   tps,
						IsCompact:      s.codexNextCompact,
					}
					s.codexNextCompact = false
					s.codexStepStartedAt = now
					s.codexStepActivityAt = time.Time{}
					s.codexStepFirstTokenAt = time.Time{}
				}
				s.codexStepMu.Unlock()
			}
			s.emit(Event{
				Kind: EventUsage,
				Usage: &UsageStats{
					InputTokens:    t.InputTokens,
					OutputTokens:   t.OutputTokens,
					CachedTokens:   t.CachedInputTokens,
					ThinkingTokens: t.ReasoningOutputTokens,
					TotalTokens:    total,
					ContextUsed:    ctxUsed,
					ContextWindow:  p.TokenUsage.ModelContextWindow,
					Step:           step,
				},
			})
		}

	case "turn/started":
		s.summaryParts = nil
		s.goals.turnStarted()
		s.codexStepMu.Lock()
		s.codexReroute = ""
		s.codexStepStartedAt = time.Now()
		s.codexStepActivityAt = time.Time{}
		s.codexStepFirstTokenAt = time.Time{}
		s.codexStepMu.Unlock()
		var p struct {
			Turn struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(rawParams, &p) == nil && p.Turn.ID != "" {
			s.stateMu.Lock()
			s.activeTurnID = p.Turn.ID
			s.stateMu.Unlock()
			s.turnActive.Store(true)
		}

	case "turn/plan/updated":
		var p struct {
			Plan []struct {
				Step   string `json:"step"`
				Title  string `json:"title"`
				Status string `json:"status"`
			} `json:"plan"`
		}
		if json.Unmarshal(rawParams, &p) == nil && len(p.Plan) > 0 {
			steps := make([]PlanStep, 0, len(p.Plan))
			for _, st := range p.Plan {
				title := strings.TrimSpace(firstNonEmpty(st.Step, st.Title))
				if title == "" {
					continue
				}
				steps = append(steps, PlanStep{
					Title:  title,
					Status: normalizePlanStatus(st.Status),
				})
			}
			if len(steps) > 0 {
				s.emit(Event{Kind: EventPlan, PlanSteps: steps})
			}
		}

	case "item/agentMessage/delta":
		var p struct {
			ItemID string `json:"itemId"`
			Delta  string `json:"delta"`
		}
		if json.Unmarshal(rawParams, &p) == nil && p.Delta != "" {
			s.markCodexStepToken()
			id := firstNonEmpty(p.ItemID, "agent-msg")
			s.msgMu.Lock()
			s.msgBufs[id] += p.Delta
			full := s.msgBufs[id]
			s.msgMu.Unlock()
			s.feedAgentText(id, full, false)
		}

	case "item/reasoning/summaryPartAdded", "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		var p struct {
			ItemID       string `json:"itemId"`
			SummaryIndex *int   `json:"summaryIndex"`
			Delta        string `json:"delta"`
		}
		if json.Unmarshal(rawParams, &p) != nil {
			return
		}
		if p.Delta != "" {
			s.markCodexStepToken()
		}
		// Raw reasoning is not a display summary. Only track its timing.
		if method == "item/reasoning/textDelta" {
			return
		}
		if s.summaryParts == nil {
			s.summaryParts = make(map[string]int)
		}
		index, exists := s.summaryParts[p.ItemID]
		if p.SummaryIndex != nil {
			index = *p.SummaryIndex
		} else if exists && method == "item/reasoning/summaryPartAdded" {
			index++
		}
		if index < 0 {
			return
		}
		s.summaryParts[p.ItemID] = index
		if p.Delta != "" {
			s.emit(codexSummaryEvent(p.ItemID, index, p.Delta, false))
		}

	case "item/commandExecution/outputDelta":
		var p struct {
			ItemID string `json:"itemId"`
			Delta  string `json:"delta"`
		}
		if json.Unmarshal(rawParams, &p) == nil && p.ItemID != "" && p.Delta != "" {
			s.msgMu.Lock()
			buf := s.cmdOutBufs[p.ItemID]
			if buf == nil {
				buf = &commandBuffer{}
				s.cmdOutBufs[p.ItemID] = buf
			}
			buf.append(p.Delta)
			detail := buf.preview
			cmdStr := s.cmdCommands[p.ItemID]
			s.msgMu.Unlock()
			cleanCmd := truncateLine(UnwrapShellCommand(cmdStr), 80)
			s.emit(Event{
				Kind:        EventToolUpdate,
				ToolID:      p.ItemID,
				ToolKind:    "command",
				ToolAction:  ToolActionCommand,
				ToolTarget:  cleanCmd,
				ToolLabel:   cleanCmd,
				ToolDetail:  detail,
				ToolCommand: cmdStr,
			})
		}

	case "item/started", "item/completed":
		var p struct {
			Item struct {
				ID               string          `json:"id"`
				Type             string          `json:"type"`
				Delivery         string          `json:"delivery"`
				Questions        json.RawMessage `json:"questions"`
				Text             string          `json:"text"`
				Review           string          `json:"review"`
				Command          string          `json:"command"`
				ProcessID        string          `json:"processId"`
				Summary          json.RawMessage `json:"summary"`
				AggregatedOutput string          `json:"aggregatedOutput"`
				ExitCode         *int            `json:"exitCode"`
				DurationMs       *int64          `json:"durationMs"`
				Status           string          `json:"status"`
				Tool             string          `json:"tool"`
				Namespace        string          `json:"namespace"`
				ContentItems     json.RawMessage `json:"contentItems"`
				Success          *bool           `json:"success"`
				Server           string          `json:"server"`
				Query            string          `json:"query"`
				Prompt           string          `json:"prompt"`
				Path             string          `json:"path"`
				SavedPath        string          `json:"savedPath"`
				Arguments        json.RawMessage `json:"arguments"`
				Action           json.RawMessage `json:"action"`
				Results          json.RawMessage `json:"results"`
				AgentsStates     json.RawMessage `json:"agentsStates"`
				Error            *codexErr       `json:"error"`
				Result           *struct {
					Content    json.RawMessage `json:"content"`
					Structured json.RawMessage `json:"structuredContent"`
					IsError    bool            `json:"isError"`
				} `json:"result"`
				Changes []struct {
					Path string `json:"path"`
					Kind string `json:"kind"`
				} `json:"changes"`
			} `json:"item"`
		}
		if json.Unmarshal(rawParams, &p) != nil || p.Item.Type == "" {
			return
		}
		completed := method == "item/completed"
		it := p.Item
		if !completed {
			s.markCodexStepActivity(it.Type)
		}
		switch it.Type {
		case "reasoning":
			if completed && it.ID != "" {
				var sections []string
				if json.Unmarshal(it.Summary, &sections) != nil {
					break
				}
				for index, section := range sections {
					s.emit(codexSummaryEvent(it.ID, index, section, true))
				}
				delete(s.summaryParts, it.ID)
			}
		case "agentMessage":
			if completed {
				id := firstNonEmpty(it.ID, "agent-msg")
				s.msgMu.Lock()
				full := s.msgBufs[id]
				if len(it.Text) > len(full) {
					full = it.Text
					s.msgBufs[id] = full
				}
				s.msgMu.Unlock()
				s.feedAgentText(id, full, true)
				if it.Delivery == "async" && it.ID != "" && !s.asyncQuestions[id] {
					if questions := codexAsyncQuestions(it.Questions); len(questions) > 0 {
						s.asyncQuestions[id] = true
						s.emit(Event{Kind: EventQuestions, AsyncQuestionID: id, Questions: questions, Text: codexQuestionEcho(full, questions)})
					}
				}
			}
		case "contextCompaction":
			if completed {
				s.emit(Event{Kind: EventStatus, Text: "Context compacted"})
			}
		case "exitedReviewMode":
			if completed {
				s.reviewText = strings.TrimSpace(it.Review)
			}
		case "commandExecution":
			if s.req.MonitorTasks && it.ProcessID != "" && it.ID != "" {
				s.stateMu.Lock()
				s.processes[it.ID] = it.ProcessID
				s.stateMu.Unlock()
			}
			cleanCmd := truncateLine(UnwrapShellCommand(it.Command), 80)
			if !completed {
				s.msgMu.Lock()
				s.cmdCommands[it.ID] = it.Command
				s.msgMu.Unlock()
				s.emit(Event{
					Kind:        EventToolStart,
					ToolID:      it.ID,
					ToolKind:    "command",
					ToolAction:  ToolActionCommand,
					ToolTarget:  cleanCmd,
					ToolLabel:   cleanCmd,
					ToolDetail:  it.Command,
					ToolCommand: it.Command,
				})
				s.emit(Event{Kind: EventLog, Text: "$ " + it.Command})
			} else {
				toolErr := it.Error.message()
				s.msgMu.Lock()
				output := it.AggregatedOutput
				if buf := s.cmdOutBufs[it.ID]; buf != nil && output == "" {
					output = buf.output()
				}
				delete(s.cmdOutBufs, it.ID)
				delete(s.cmdCommands, it.ID)
				s.msgMu.Unlock()
				detail, full := commandOutput(firstNonEmpty(output, toolErr))
				failed := strings.EqualFold(it.Status, "failed") || strings.EqualFold(it.Status, "error") || toolErr != "" || (it.ExitCode != nil && *it.ExitCode != 0)
				meta := ""
				if it.Status == "declined" {
					meta = "denied"
				} else if it.DurationMs != nil && *it.DurationMs > 0 {
					meta = formatToolDurationMs(*it.DurationMs)
				}
				s.emit(Event{
					Kind:           EventToolEnd,
					ToolID:         it.ID,
					ToolKind:       "command",
					ToolAction:     ToolActionCommand,
					ToolTarget:     cleanCmd,
					ToolLabel:      cleanCmd,
					ToolMeta:       meta,
					ToolDetail:     detail,
					ToolCommand:    it.Command,
					ToolFullOutput: full,
					ToolExitCode:   it.ExitCode,
					ToolError:      failed,
				})
			}
		case "fileChange":
			if !completed {
				s.emit(Event{
					Kind:       EventToolStart,
					ToolID:     it.ID,
					ToolKind:   "edit",
					ToolAction: ToolActionEdit,
					ToolLabel:  "Applying patch",
				})
			} else {
				var paths []string
				action := ToolActionEdit
				allAdd := len(it.Changes) > 0
				allDel := len(it.Changes) > 0
				for _, ch := range it.Changes {
					paths = append(paths, ch.Path)
					k := strings.ToLower(strings.TrimSpace(ch.Kind))
					if k != "add" && k != "create" && k != "created" {
						allAdd = false
					}
					if k != "delete" && k != "deleted" && k != "remove" {
						allDel = false
					}
				}
				if allAdd {
					action = ToolActionWrite
				} else if allDel {
					action = ToolActionDelete
				}
				target := ""
				if len(paths) == 1 {
					target = paths[0]
				} else if len(paths) > 1 {
					target = fmt.Sprintf("%s (+%d)", paths[0], len(paths)-1)
				}
				toolErr := it.Error.message()
				failed := strings.EqualFold(it.Status, "failed") || strings.EqualFold(it.Status, "error") || toolErr != ""
				s.emit(Event{
					Kind:       EventToolEnd,
					ToolID:     it.ID,
					ToolKind:   KindForAction(action, "edit"),
					ToolAction: action,
					ToolTarget: target,
					ToolLabel:  buildSemanticFallbackLabel(action, target, "", "Edited files"),
					ToolDetail: firstNonEmpty(strings.Join(paths, "\n"), toolErr),
					ToolError:  failed,
				})
			}
		case "mcpToolCall", "dynamicToolCall", "webSearch", "collabAgentToolCall":
			kind := EventToolStart
			if completed {
				kind = EventToolEnd
			}
			mappedType := "mcp_tool_call"
			if it.Type == "webSearch" {
				mappedType = "web_search"
			} else if it.Type == "collabAgentToolCall" {
				mappedType = "collab_tool_call"
			}
			ci := &codexItem{
				ID:           it.ID,
				Type:         mappedType,
				Status:       it.Status,
				Tool:         it.Tool,
				Server:       it.Server,
				Query:        it.Query,
				Prompt:       it.Prompt,
				Arguments:    it.Arguments,
				Action:       it.Action,
				Results:      it.Results,
				AgentsStates: it.AgentsStates,
				Error:        it.Error,
			}
			if it.Type == "dynamicToolCall" {
				ci.Type = "dynamic_tool_call"
				ci.Server = firstNonEmpty(it.Namespace, it.Server)
				if it.Success != nil && !*it.Success {
					ci.Status = "failed"
				}
				ci.Result = &codexToolResult{Content: it.ContentItems}
			}
			if it.Result != nil {
				ci.Result = &codexToolResult{Content: it.Result.Content, Structured: it.Result.Structured, IsError: it.Result.IsError}
			}
			ev, ok := s.browser.codexTool(ci, kind)
			if ok {
				s.collab.process(ci, kind, ev, s.emit)
			}
			if completed && ev.Browser == nil && it.Result != nil {
				for _, imgPath := range extractContentImages(it.Result.Content) {
					if !s.emittedImages[imgPath] {
						s.emittedImages[imgPath] = true
						s.emit(Event{Kind: EventText, Text: markdownImageBlock(imgPath)})
					}
				}
			}
		case "imageGeneration":
			if completed && strings.TrimSpace(it.SavedPath) != "" && !s.emittedImages[it.SavedPath] {
				s.emittedImages[it.SavedPath] = true
				s.emit(Event{Kind: EventText, Text: markdownImageBlock(it.SavedPath)})
			}
		}

	case "hook/started", "hook/completed":
		var p struct {
			Run codexHookRun `json:"run"`
		}
		if json.Unmarshal(rawParams, &p) != nil || p.Run.ID == "" {
			return
		}
		// Codex reuses the configured hook ID for subsequent invocations.
		completed := method == "hook/completed"
		pending := s.openHooks[p.Run.ID]
		var rowID string
		if completed && len(pending) > 0 {
			rowID = pending[0]
			if len(pending) == 1 {
				delete(s.openHooks, p.Run.ID)
			} else {
				s.openHooks[p.Run.ID] = pending[1:]
			}
		} else {
			s.hookSequence++
			rowID = fmt.Sprintf("%s%d", CodexHookToolIDPrefix, s.hookSequence)
			if !completed {
				s.openHooks[p.Run.ID] = append(pending, rowID)
			}
		}
		s.emit(p.Run.toolEvent(rowID, completed))

	case "model/rerouted":
		var p struct {
			From   string `json:"fromModel"`
			To     string `json:"toModel"`
			Reason string `json:"reason"`
		}
		if json.Unmarshal(rawParams, &p) == nil && p.From != "" && p.To != "" {
			s.codexStepMu.Lock()
			s.codexReroute = strings.TrimSpace(p.To)
			s.codexStepMu.Unlock()
			s.emit(Event{Kind: EventStatus, Text: fmt.Sprintf("model rerouted: %s -> %s (%s)", p.From, p.To, p.Reason)})
		}

	case "configWarning", "warning", "deprecationNotice":
		var p struct {
			Message string `json:"message"`
			Summary string `json:"summary"`
			Details string `json:"details"`
		}
		if json.Unmarshal(rawParams, &p) == nil {
			diagnostic := codexErr{Message: firstNonEmpty(p.Message, p.Summary), AdditionalDetails: p.Details}
			if msg := diagnostic.message(); msg != "" {
				s.emit(Event{Kind: EventStatus, Text: msg})
			}
		}

	case "turn/completed":
		var p struct {
			Turn struct {
				ID     string    `json:"id"`
				Status string    `json:"status"`
				Error  *codexErr `json:"error"`
			} `json:"turn"`
		}
		_ = json.Unmarshal(rawParams, &p)
		statusLower := strings.ToLower(strings.TrimSpace(p.Turn.Status))
		s.collab.finishAll(s.emit, statusLower == "interrupted" || statusLower == "failed")
		switch statusLower {
		case "failed":
			s.finishTurn(fmt.Errorf("%s", firstNonEmpty(p.Turn.Error.message(), "Codex turn failed")))
		case "interrupted":
			s.doneEvent.Outcome = TurnInterrupted
			s.finishTurn(nil)
		default:
			// Some Codex versions emit the same review as an assistant message before completing the turn.
			if s.reviewText != "" {
				s.msgMu.Lock()
				for _, text := range s.msgBufs {
					if strings.TrimSpace(text) == s.reviewText {
						s.reviewText = ""
						break
					}
				}
				s.msgMu.Unlock()
				if s.reviewText != "" {
					s.feedAgentText("review-result", s.reviewText, true)
				}
			}
			if s.goals.turnCompleted() {
				s.finishTurn(nil)
			}
		}

	case "error":
		var p struct {
			Message   string    `json:"message"`
			Error     *codexErr `json:"error"`
			WillRetry bool      `json:"willRetry"`
		}
		_ = json.Unmarshal(rawParams, &p)
		if msg := firstNonEmpty(p.Message, p.Error.message()); msg != "" {
			if p.WillRetry {
				s.emit(Event{Kind: EventStatus, StatusKey: "chat.retrying", Text: msg, ToolDetail: msg})
			} else {
				s.emit(Event{Kind: EventError, Err: msg})
			}
		}
	}
}

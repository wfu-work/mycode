package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func buildCodexAppServerArgs(_ RunRequest) []string {
	return []string{"app-server", "--stdio"}
}

func codexTurnRequest(req RunRequest, sid string, skills map[string]codexSkill) (string, map[string]any) {
	_, approvalPolicy, reviewer := codexAppServerPolicy(req.Mode)
	turnParams := map[string]any{
		"threadId":          sid,
		"input":             buildCodexAppServerInput(req.Prompt, req.Images),
		"approvalPolicy":    approvalPolicy,
		"approvalsReviewer": reviewer,
	}
	if req.WorktreePath != "" {
		turnParams["cwd"] = req.WorktreePath
	}
	if m := strings.TrimSpace(req.Model); m != "" {
		turnParams["model"] = m
	}
	if eff := strings.TrimSpace(req.Effort); eff != "" {
		turnParams["effort"] = eff
	}

	return codexSlashTurn(req, sid, skills, turnParams)
}

func codexAppServerPolicy(mode PermissionMode) (sandbox, approvalPolicy, reviewer string) {
	switch NormalizePermissionMode(ProviderCodex, mode) {
	case ModeCodexReadOnly:
		return "read-only", "on-request", "user"
	case ModeCodexWorkspaceWrite:
		return "workspace-write", "on-request", "user"
	case ModeCodexFullAccess:
		return "danger-full-access", "on-request", "user"
	case ModeCodexBypass:
		return "danger-full-access", "never", "user"
	default: // ModeCodexApproveForMe
		return "workspace-write", "on-request", "auto_review"
	}
}

type codexRPCMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *acpRPCError    `json:"error,omitempty"`
}

type codexPendingRPC struct {
	method string
	reply  chan codexRPCMessage
}

type codexPendingApproval struct {
	method      string
	permissions json.RawMessage
	ch          chan ApprovalDecision
}

type codexPendingQuestion struct {
	questionIDs []string
	reply       *questionRequest
}

// CodexHookToolIDPrefix identifies hook rows in live and saved work logs.
const CodexHookToolIDPrefix = "codex-hook-"

type codexHookRun struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	EventName     string `json:"eventName"`
	Source        string `json:"source"`
	SourcePath    string `json:"sourcePath"`
	Status        string `json:"status"`
	StatusMessage string `json:"statusMessage"`
	Output        string `json:"output"`
	Entries       []struct {
		Kind string `json:"kind"`
		Text string `json:"text"`
	} `json:"entries"`
}

func (run codexHookRun) toolEvent(rowID string, completed bool) Event {
	hookName := firstNonEmpty(run.Name, "Hook")
	if name := run.EventName; name != "" {
		hookName = strings.ToUpper(name[:1]) + name[1:]
	}
	path := strings.ReplaceAll(run.SourcePath, `\`, "/")
	parts := strings.Split(path, "/")
	source := firstNonEmpty(parts[len(parts)-1], run.Source)
	if run.Source == "plugin" && len(parts) >= 2 {
		source = parts[len(parts)-2]
		if _, tail, ok := strings.Cut(path, "/plugins/cache/"); ok {
			if segments := strings.SplitN(tail, "/", 3); len(segments) == 3 {
				source = segments[1]
			}
		}
	}
	label := hookName
	if source != "" {
		label += " · " + source
	}
	details := []string{run.StatusMessage, run.SourcePath, run.ID, run.Output}
	for _, entry := range run.Entries {
		if entry.Kind != "context" {
			details = append(details, entry.Text)
		}
	}
	details = slices.DeleteFunc(details, func(s string) bool { return strings.TrimSpace(s) == "" })
	event := Event{
		Kind:         EventToolStart,
		ToolID:       rowID,
		ToolKind:     "status",
		ToolTarget:   path,
		ToolLabel:    truncateLine(label, 100),
		ToolHookName: hookName,
		ToolDetail:   truncateBlock(strings.Join(details, "\n"), 6000),
	}
	if completed {
		event.Kind = EventToolEnd
		switch strings.ToLower(run.Status) {
		case "failed", "error":
			event.ToolError = true
		case "blocked":
			event.ToolMeta = "denied"
		case "stopped":
			event.ToolMeta = "stopped"
		}
	}
	return event
}

// startCodexAppServer runs OpenAI Codex over its native bidirectional JSON-RPC
// stdio protocol (`codex app-server --stdio`) so MyCode gets:
//   - native interactive ApprovalCard prompts for command, file, and permission escalations
//   - live interactive requestUserInput questionnaires within the active turn
//   - in-flight steering (`turn/steer`) and graceful interruption (`turn/interrupt`)
//   - real-time context window usage (`thread/tokenUsage/updated`), plan steps, and thread titles
func startCodexAppServer(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return startCodexAppServerWithArgs(ctx, binPath, buildCodexAppServerArgs(req), req, onEvent)
}

func startCodexAppServerWithArgs(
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
		rpcMu            sync.Mutex
		nextRPCID        int64
		pendingRPC       = map[int64]codexPendingRPC{}
		permMu           sync.Mutex
		permSeq          int
		pendingPerms     = map[string]*codexPendingApproval{}
		questionMu       sync.Mutex
		questionSeq      int
		pendingQuestions = map[string]*codexPendingQuestion{}
		stateMu          sync.Mutex
		threadID         string
		titles           sessionTitles
		activeTurnID     string
		skills           map[string]codexSkill
		terminals        = codexTerminals{refresh: make(chan struct{}, 1)}
		processes        = map[string]string{}
		turnDone         = make(chan error, 1)
		turnActive       atomic.Bool
		stdoutEOF        = make(chan struct{})
		stdoutFault      = make(chan error, 1)
		done             = make(chan struct{})
	)

	finishTurn := func(err error) {
		select {
		case turnDone <- err:
		default:
		}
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

	callRPC := func(callCtx context.Context, method string, params any) (codexRPCMessage, error) {
		rpcMu.Lock()
		nextRPCID++
		id := nextRPCID
		ch := make(chan codexRPCMessage, 1)
		pendingRPC[id] = codexPendingRPC{method, ch}
		rpcMu.Unlock()

		cleanup := func() {
			rpcMu.Lock()
			delete(pendingRPC, id)
			rpcMu.Unlock()
		}

		payload := map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  method,
			"params":  params,
		}
		if err := writeJSON(payload); err != nil {
			cleanup()
			return codexRPCMessage{}, err
		}

		select {
		case resp := <-ch:
			return resp, nil
		case <-callCtx.Done():
			cleanup()
			return codexRPCMessage{}, callCtx.Err()
		case err := <-stdoutFault:
			cleanup()
			return codexRPCMessage{}, err
		case <-stdoutEOF:
			cleanup()
			return codexRPCMessage{}, fmt.Errorf("codex app-server exited before replying to %s", method)
		}
	}

	terminals.rpc = callRPC
	var cancelOnce sync.Once
	cancelAll := func() {
		cancelOnce.Do(func() {
			stateMu.Lock()
			tid := threadID
			turnID := activeTurnID
			stateMu.Unlock()
			if tid != "" && turnID != "" {
				_ = writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "turn/interrupt",
					"params": map[string]any{
						"threadId": tid,
						"turnId":   turnID,
					},
				})
			}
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
		q := pendingQuestions[questionID]
		questionMu.Unlock()
		return q != nil && q.reply.offer(buildCodexUserInputAnswers(q.questionIDs, answer))
	}

	steerTurn := func(prompt string, images []string) bool {
		if runCtx.Err() != nil || !turnActive.Load() && !terminals.active() {
			return false
		}
		stateMu.Lock()
		tid := threadID
		turnID := activeTurnID
		stateMu.Unlock()
		if tid == "" {
			return false
		}
		steerCtx, cancelSteer := context.WithTimeout(runCtx, 10*time.Second)
		defer cancelSteer()
		if req.wsl != nil {
			linux, err := req.wsl.cli.linuxRequest(steerCtx, RunRequest{Provider: ProviderCodex, Prompt: prompt, Images: images})
			if err != nil {
				return false
			}
			prompt, images = linux.Prompt, linux.Images
		}
		if name, args := SplitSlashCommand(prompt); name == "goal" {
			if len(images) > 0 {
				return false
			}
			method, params := codexGoalRequest(args, tid)
			resp, err := callRPC(steerCtx, method, params)
			return err == nil && resp.Error == nil
		}
		if turnID == "" {
			return false
		}
		if !turnActive.Load() && terminals.active() {
			if !turnActive.CompareAndSwap(false, true) {
				return false
			}
			// Follow-ups on a monitored thread are new turns. Keep the same
			// approval settings, model and slash-command routing as the first.
			next := req
			next.Prompt, next.Images = prompt, images
			method, params := codexTurnRequest(next, tid, skills)
			resp, err := callRPC(steerCtx, method, params)
			if err != nil || resp.Error != nil {
				turnActive.Store(false)
				return false
			}
			return true
		}
		resp, err := callRPC(steerCtx, "turn/steer", map[string]any{
			"threadId":       tid,
			"expectedTurnId": turnID,
			"input":          buildCodexAppServerInput(prompt, images),
		})
		return err == nil && resp.Error == nil
	}

	stopWatch := context.AfterFunc(runCtx, cancelAll)

	go func() {
		defer close(done)
		defer cancelCtx()
		defer stopWatch()

		var (
			stderrLines    []string
			stderrMu       sync.Mutex
			ioWG           sync.WaitGroup
			msgMu          sync.Mutex
			msgBufs        = map[string]string{}
			msgFilters     = map[string]*codexTextFilter{}
			asyncQuestions = make(map[string]bool)
			cmdOutBufs     = map[string]*commandBuffer{}
			cmdCommands    = map[string]string{}
			emittedImages  = map[string]bool{}
			openHooks      = map[string][]string{}
			hookSequence   int
			reviewText     string
			doneEvent      = Event{Kind: EventDone}
		)

		emit := func(ev Event) {
			if onEvent != nil {
				onEvent(ev)
			}
		}

		feedAgentText := func(itemID, full string, final bool) {
			msgMu.Lock()
			f := msgFilters[itemID]
			if f == nil {
				f = &codexTextFilter{}
				msgFilters[itemID] = f
			}
			msgMu.Unlock()
			f.feed(full, final, func(chunk string) {
				if chunk != "" {
					emit(Event{Kind: EventText, Text: chunk, TextID: itemID})
				}
			}, func(dir CodexDirective) {
				if dir.Title != "" {
					emit(Event{Kind: EventStatus, Text: dir.Title})
				}
			})
		}

		handleServerRequest := func(rawID json.RawMessage, method string, rawParams json.RawMessage) {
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
				permMu.Lock()
				permSeq++
				apID := fmt.Sprintf("codex-ap-%d", permSeq)
				ch := make(chan ApprovalDecision, 1)
				pendingPerms[apID] = &codexPendingApproval{method: method, ch: ch}
				permMu.Unlock()

				headline := "Run command"
				if strings.TrimSpace(p.Command) != "" {
					headline = "Run " + truncateLine(UnwrapShellCommand(p.Command), 120)
				}
				note := firstNonEmpty(p.Reason, "Codex requires your confirmation before executing this command.")
				params := []ApprovalParam{{Key: "Tool", Value: "commandExecution"}}
				if p.Command != "" {
					params = append(params, ApprovalParam{Key: "Command", Value: p.Command})
				}
				if dir := firstNonEmpty(p.Cwd, req.WorktreePath); dir != "" {
					params = append(params, ApprovalParam{Key: "Worktree", Value: dir})
				}
				emit(Event{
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
						_ = writeJSON(map[string]any{
							"jsonrpc": "2.0",
							"id":      idCopy,
							"result":  map[string]any{"decision": decision},
						})
					case <-runCtx.Done():
						permMu.Lock()
						delete(pendingPerms, apID)
						permMu.Unlock()
					}
				}()

			case "item/fileChange/requestApproval":
				var p struct {
					ItemID    string `json:"itemId"`
					Reason    string `json:"reason"`
					GrantRoot string `json:"grantRoot"`
				}
				_ = json.Unmarshal(rawParams, &p)
				permMu.Lock()
				permSeq++
				apID := fmt.Sprintf("codex-ap-%d", permSeq)
				ch := make(chan ApprovalDecision, 1)
				pendingPerms[apID] = &codexPendingApproval{method: method, ch: ch}
				permMu.Unlock()

				headline := "Apply file changes"
				if p.GrantRoot != "" {
					headline = "Edit files in " + truncateLine(p.GrantRoot, 100)
				}
				params := []ApprovalParam{{Key: "Tool", Value: "fileChange"}}
				if p.GrantRoot != "" {
					params = append(params, ApprovalParam{Key: "Path", Value: p.GrantRoot})
				}
				if req.WorktreePath != "" {
					params = append(params, ApprovalParam{Key: "Worktree", Value: req.WorktreePath})
				}
				emit(Event{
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
						_ = writeJSON(map[string]any{
							"jsonrpc": "2.0",
							"id":      idCopy,
							"result":  map[string]any{"decision": decision},
						})
					case <-runCtx.Done():
						permMu.Lock()
						delete(pendingPerms, apID)
						permMu.Unlock()
					}
				}()

			case "item/permissions/requestApproval":
				var p struct {
					ItemID      string          `json:"itemId"`
					Reason      string          `json:"reason"`
					Permissions json.RawMessage `json:"permissions"`
				}
				_ = json.Unmarshal(rawParams, &p)
				permMu.Lock()
				permSeq++
				apID := fmt.Sprintf("codex-ap-%d", permSeq)
				ch := make(chan ApprovalDecision, 1)
				pendingPerms[apID] = &codexPendingApproval{method: method, permissions: p.Permissions, ch: ch}
				permMu.Unlock()

				emit(Event{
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
						_ = writeJSON(map[string]any{
							"jsonrpc": "2.0",
							"id":      idCopy,
							"result":  res,
						})
					case <-runCtx.Done():
						permMu.Lock()
						delete(pendingPerms, apID)
						permMu.Unlock()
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
					_ = writeJSON(map[string]any{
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
				reply := newQuestionRequest(runCtx, func(answers []QuestionAnswer) (any, bool) {
					return codexQuestionAnswers(qIDs, items, answers)
				}, func(answers any) {
					_ = writeJSON(map[string]any{
						"jsonrpc": "2.0",
						"id":      idCopy,
						"result":  map[string]any{"answers": answers},
					})
				})
				questionMu.Lock()
				for id, old := range pendingQuestions {
					if !old.reply.Pending() {
						delete(pendingQuestions, id)
					}
				}
				questionSeq++
				qKey := fmt.Sprintf("codex-q-%d", questionSeq)
				pendingQuestions[qKey] = &codexPendingQuestion{questionIDs: qIDs, reply: reply}
				questionMu.Unlock()

				emit(Event{
					Kind:            EventQuestions,
					QuestionID:      qKey,
					Questions:       items,
					QuestionRequest: reply,
				})

			default:
				_ = writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      idCopy,
					"error":   map[string]any{"code": -32601, "message": "method not supported by client: " + method},
				})
			}
		}

		goals := codexGoals{timeout: time.NewTimer(goalTurnTimeout)}
		goals.timeout.Stop()
		defer goals.timeout.Stop()
		updateGoal := func(method string, raw json.RawMessage, rpcErr *acpRPCError) {
			stateMu.Lock()
			sid := threadID
			stateMu.Unlock()
			if rpcErr == nil {
				goals.update(sid, method, raw, emit, finishTurn)
			} else if rpcErr.Code == -32601 {
				emit(Event{Kind: EventGoal, SessionID: sid, Err: rpcErr.Message})
			}
		}
		handleNotification := func(method string, rawParams json.RawMessage) {
			// The transport also broadcasts child turns. Their output and
			// completion belong to the worker, never to the active parent turn.
			var scope struct{ ThreadID string }
			if json.Unmarshal(rawParams, &scope) == nil && scope.ThreadID != "" {
				stateMu.Lock()
				sid := threadID
				stateMu.Unlock()
				if sid != "" && scope.ThreadID != sid {
					return
				}
			}
			switch method {
			case "thread/goal/updated", "thread/goal/cleared":
				updateGoal(method, rawParams, nil)
			case "thread/started", "thread/name/updated":
				// The server also announces child threads. Only the RPC response
				// binds the primary session, never a broadcast notification.
				id, name := extractCodexThread(rawParams)
				titles.update(id, name, emit)

			case "thread/compacted":
				emit(Event{Kind: EventStatus, Text: "Context compacted"})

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
							TotalTokens int `json:"totalTokens"`
							InputTokens int `json:"inputTokens"`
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
					emit(Event{
						Kind: EventUsage,
						Usage: &UsageStats{
							InputTokens:    t.InputTokens,
							OutputTokens:   t.OutputTokens,
							CachedTokens:   t.CachedInputTokens,
							ThinkingTokens: t.ReasoningOutputTokens,
							TotalTokens:    total,
							ContextUsed:    ctxUsed,
							ContextWindow:  p.TokenUsage.ModelContextWindow,
						},
					})
				}

			case "turn/started":
				goals.turnStarted()
				var p struct {
					Turn struct {
						ID string `json:"id"`
					} `json:"turn"`
				}
				if json.Unmarshal(rawParams, &p) == nil && p.Turn.ID != "" {
					stateMu.Lock()
					activeTurnID = p.Turn.ID
					stateMu.Unlock()
					turnActive.Store(true)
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
						emit(Event{Kind: EventPlan, PlanSteps: steps})
					}
				}

			case "item/agentMessage/delta":
				var p struct {
					ItemID string `json:"itemId"`
					Delta  string `json:"delta"`
				}
				if json.Unmarshal(rawParams, &p) == nil && p.Delta != "" {
					id := firstNonEmpty(p.ItemID, "agent-msg")
					msgMu.Lock()
					msgBufs[id] += p.Delta
					full := msgBufs[id]
					msgMu.Unlock()
					feedAgentText(id, full, false)
				}

			case "item/reasoning/textDelta", "item/reasoning/summaryTextDelta":
				var p struct {
					Delta string `json:"delta"`
				}
				if json.Unmarshal(rawParams, &p) == nil && p.Delta != "" {
					emit(Event{Kind: EventThinking, Text: p.Delta})
				}

			case "item/commandExecution/outputDelta":
				var p struct {
					ItemID string `json:"itemId"`
					Delta  string `json:"delta"`
				}
				if json.Unmarshal(rawParams, &p) == nil && p.ItemID != "" && p.Delta != "" {
					msgMu.Lock()
					buf := cmdOutBufs[p.ItemID]
					if buf == nil {
						buf = &commandBuffer{}
						cmdOutBufs[p.ItemID] = buf
					}
					buf.append(p.Delta)
					detail := buf.preview
					cmdStr := cmdCommands[p.ItemID]
					msgMu.Unlock()
					cleanCmd := truncateLine(UnwrapShellCommand(cmdStr), 80)
					emit(Event{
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
						AggregatedOutput string          `json:"aggregatedOutput"`
						ExitCode         *int            `json:"exitCode"`
						Status           string          `json:"status"`
						Tool             string          `json:"tool"`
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
				switch it.Type {
				case "agentMessage":
					if completed {
						id := firstNonEmpty(it.ID, "agent-msg")
						msgMu.Lock()
						full := msgBufs[id]
						if len(it.Text) > len(full) {
							full = it.Text
							msgBufs[id] = full
						}
						msgMu.Unlock()
						feedAgentText(id, full, true)
						if it.Delivery == "async" && it.ID != "" && !asyncQuestions[id] {
							if questions := codexAsyncQuestions(it.Questions); len(questions) > 0 {
								asyncQuestions[id] = true
								emit(Event{Kind: EventQuestions, AsyncQuestionID: id, Questions: questions, Text: codexQuestionEcho(full, questions)})
							}
						}
					}
				case "contextCompaction":
					if completed {
						emit(Event{Kind: EventStatus, Text: "Context compacted"})
					}
				case "exitedReviewMode":
					if completed {
						reviewText = strings.TrimSpace(it.Review)
					}
				case "commandExecution":
					if req.MonitorTasks && it.ProcessID != "" && it.ID != "" {
						stateMu.Lock()
						processes[it.ID] = it.ProcessID
						stateMu.Unlock()
					}
					cleanCmd := truncateLine(UnwrapShellCommand(it.Command), 80)
					if !completed {
						msgMu.Lock()
						cmdCommands[it.ID] = it.Command
						msgMu.Unlock()
						emit(Event{
							Kind:        EventToolStart,
							ToolID:      it.ID,
							ToolKind:    "command",
							ToolAction:  ToolActionCommand,
							ToolTarget:  cleanCmd,
							ToolLabel:   cleanCmd,
							ToolDetail:  it.Command,
							ToolCommand: it.Command,
						})
						emit(Event{Kind: EventLog, Text: "$ " + it.Command})
					} else {
						toolErr := it.Error.message()
						msgMu.Lock()
						output := it.AggregatedOutput
						if buf := cmdOutBufs[it.ID]; buf != nil && output == "" {
							output = buf.output()
						}
						delete(cmdOutBufs, it.ID)
						delete(cmdCommands, it.ID)
						msgMu.Unlock()
						detail, full := commandOutput(firstNonEmpty(output, toolErr))
						failed := strings.EqualFold(it.Status, "failed") || strings.EqualFold(it.Status, "error") || toolErr != "" || (it.ExitCode != nil && *it.ExitCode != 0)
						meta := ""
						if it.Status == "declined" {
							meta = "denied"
						}
						emit(Event{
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
						emit(Event{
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
						emit(Event{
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
				case "mcpToolCall", "webSearch", "collabAgentToolCall":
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
					if it.Result != nil {
						ci.Result = &struct {
							Content    json.RawMessage `json:"content"`
							Structured json.RawMessage `json:"structured_content"`
						}{Content: it.Result.Content, Structured: it.Result.Structured}
					}
					if ev, ok := codexRichTool(ci, kind); ok {
						emit(ev)
					}
					if completed && it.Result != nil {
						for _, imgPath := range extractContentImages(it.Result.Content) {
							if !emittedImages[imgPath] {
								emittedImages[imgPath] = true
								emit(Event{Kind: EventText, Text: markdownImageBlock(imgPath)})
							}
						}
					}
				case "imageGeneration":
					if completed && strings.TrimSpace(it.SavedPath) != "" && !emittedImages[it.SavedPath] {
						emittedImages[it.SavedPath] = true
						emit(Event{Kind: EventText, Text: markdownImageBlock(it.SavedPath)})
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
				pending := openHooks[p.Run.ID]
				var rowID string
				if completed && len(pending) > 0 {
					rowID = pending[0]
					if len(pending) == 1 {
						delete(openHooks, p.Run.ID)
					} else {
						openHooks[p.Run.ID] = pending[1:]
					}
				} else {
					hookSequence++
					rowID = fmt.Sprintf("%s%d", CodexHookToolIDPrefix, hookSequence)
					if !completed {
						openHooks[p.Run.ID] = append(pending, rowID)
					}
				}
				emit(p.Run.toolEvent(rowID, completed))

			case "model/rerouted":
				var p struct {
					From   string `json:"fromModel"`
					To     string `json:"toModel"`
					Reason string `json:"reason"`
				}
				if json.Unmarshal(rawParams, &p) == nil && p.From != "" && p.To != "" {
					emit(Event{Kind: EventStatus, Text: fmt.Sprintf("model rerouted: %s -> %s (%s)", p.From, p.To, p.Reason)})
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
						emit(Event{Kind: EventStatus, Text: msg})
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
				switch strings.ToLower(strings.TrimSpace(p.Turn.Status)) {
				case "failed":
					finishTurn(fmt.Errorf("%s", firstNonEmpty(p.Turn.Error.message(), "Codex turn failed")))
				case "interrupted":
					doneEvent.Outcome = TurnInterrupted
					finishTurn(nil)
				default:
					// Some Codex versions emit the same review as an assistant message before completing the turn.
					if reviewText != "" {
						msgMu.Lock()
						for _, text := range msgBufs {
							if strings.TrimSpace(text) == reviewText {
								reviewText = ""
								break
							}
						}
						msgMu.Unlock()
						if reviewText != "" {
							feedAgentText("review-result", reviewText, true)
						}
					}
					if goals.turnCompleted() {
						finishTurn(nil)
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
						emit(Event{Kind: EventStatus, StatusKey: "chat.retrying", Text: msg, ToolDetail: msg})
					} else {
						emit(Event{Kind: EventError, Err: msg})
					}
				}
			}
		}

		ioWG.Add(2)
		go func() {
			defer ioWG.Done()
			defer close(stdoutEOF)
			scanLines(stdout, func(line string) {
				line = strings.TrimSpace(line)
				if line == "" {
					return
				}
				var msg codexRPCMessage
				if err := json.Unmarshal([]byte(line), &msg); err != nil {
					emit(Event{Kind: EventLog, Text: line})
					return
				}
				hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
				if msg.Method != "" && hasID {
					handleServerRequest(msg.ID, msg.Method, msg.Params)
					return
				}
				if msg.Method != "" {
					handleNotification(msg.Method, msg.Params)
					return
				}
				if hasID {
					if idNum, ok := parseRPCNumericID(msg.ID); ok {
						rpcMu.Lock()
						pending, found := pendingRPC[idNum]
						if found {
							delete(pendingRPC, idNum)
						}
						rpcMu.Unlock()
						if found {
							if strings.HasPrefix(pending.method, "thread/goal/") {
								updateGoal(pending.method, msg.Result, msg.Error)
							}
							pending.reply <- msg
						}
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
			defer ioWG.Done()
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

		turnErr := func() error {
			initCtx, cancelInit := context.WithTimeout(runCtx, 30*time.Second)
			defer cancelInit()

			initParams := map[string]any{
				"clientInfo": map[string]any{"name": "mycode", "version": "1.0.0"},
			}
			if req.MonitorTasks {
				// Codex gates both background terminal RPCs at initialization.
				initParams["capabilities"] = map[string]bool{"experimentalApi": true}
			}
			initResp, err := callRPC(initCtx, "initialize", initParams)
			if err != nil {
				return fmt.Errorf("codex app-server initialize failed: %w", err)
			}
			if initResp.Error != nil {
				return fmt.Errorf("codex app-server initialize: %s", initResp.Error.Message)
			}
			_ = writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"method":  "initialized",
			})
			emit(Event{Kind: EventLog, Text: "codex app-server session initialized"})

			sandbox, approvalPolicy, reviewer := codexAppServerPolicy(req.Mode)
			threadParams := map[string]any{
				"sandbox":           sandbox,
				"approvalPolicy":    approvalPolicy,
				"approvalsReviewer": reviewer,
			}
			if req.WorktreePath != "" {
				threadParams["cwd"] = req.WorktreePath
			}
			if m := strings.TrimSpace(req.Model); m != "" {
				threadParams["model"] = m
			}
			cfg := map[string]any{}
			if eff := strings.TrimSpace(req.Effort); eff != "" {
				cfg["model_reasoning_effort"] = eff
			}
			if req.WebSearch {
				cfg["web_search"] = "live"
			}
			if len(cfg) > 0 {
				threadParams["config"] = cfg
			}

			command, args := SplitSlashCommand(req.Prompt)
			if command == "goal" && (len(req.Images) > 0 || len(req.Files) > 0) {
				return fmt.Errorf("codex thread/goal/set: unsupported attachments")
			}
			var sid, title string
			if strings.TrimSpace(req.SessionID) != "" {
				method := "thread/resume"
				if req.ForkSession {
					method = "thread/fork"
				}
				resumeParams := map[string]any{
					"threadId":     req.SessionID,
					"excludeTurns": true,
				}
				for k, v := range threadParams {
					resumeParams[k] = v
				}
				if resp, rErr := callRPC(initCtx, method, resumeParams); rErr == nil && resp.Error == nil {
					sid, title = extractCodexThread(resp.Result)
					if sid == "" && !req.ForkSession {
						sid = req.SessionID
					}
				}
			}
			if sid == "" && req.SessionID != "" && command == "goal" {
				return fmt.Errorf("codex app-server: could not restore goal session")
			}
			if sid == "" {
				resp, sErr := callRPC(initCtx, "thread/start", threadParams)
				if sErr != nil {
					return fmt.Errorf("codex app-server thread/start failed: %w", sErr)
				}
				if resp.Error != nil {
					return fmt.Errorf("codex app-server thread/start: %s", resp.Error.Message)
				}
				sid, title = extractCodexThread(resp.Result)
				if sid == "" {
					return fmt.Errorf("codex app-server thread/start returned empty thread id")
				}
			}

			stateMu.Lock()
			threadID = sid
			stateMu.Unlock()
			emit(Event{Kind: EventSession, SessionID: sid})
			titles.bind(sid, title, emit)

			listCtx, cancelList := context.WithTimeout(initCtx, slashCommandListTimeout)
			listParams := map[string]any{}
			if req.WorktreePath != "" {
				listParams["cwds"] = []string{req.WorktreePath}
			}
			list, listErr := callRPC(listCtx, "skills/list", listParams)
			cancelList()
			if listErr == nil && list.Error == nil {
				if commands, discovered, parseErr := codexSkillCommands(list.Result); parseErr == nil {
					skills = discovered
					emit(Event{Kind: EventCommands, Commands: commands})
				}
			}

			// Another client can change a goal while MyCode is disconnected.
			// The reader publishes the current snapshot before we decide to mutate it.
			if expected := req.SessionGoal; expected != nil && command == "goal" && (args == "resume" || args == "pause" || args == "clear") {
				method, params := codexGoalRequest("", sid)
				reply, err := callRPC(initCtx, method, params)
				if err != nil {
					return err
				}
				if sid != req.SessionID || reply.Error != nil || !expected.matchesCodexSnapshot(reply.Result) {
					emit(Event{Kind: EventStatus, StatusKey: "goal.failed"})
					emit(Event{Kind: EventTurnCompleted})
					return nil
				}
			}
			method, params := codexTurnRequest(req, sid, skills)
			turnActive.Store(true)
			turnResp, err := callRPC(initCtx, method, params)
			if err != nil {
				return fmt.Errorf("codex app-server %s failed: %w", method, err)
			}
			if turnResp.Error != nil {
				return fmt.Errorf("%s", turnResp.Error.Message)
			}
			if strings.HasPrefix(method, "thread/goal/") {
				status, err := codexGoalReply(method, turnResp.Result)
				if err != nil {
					return err
				}
				if status != "" {
					emit(Event{Kind: EventStatus, StatusKey: status})
					emit(Event{Kind: EventTurnCompleted})
					return nil
				}
			}
			var tRes struct {
				Turn struct {
					ID string `json:"id"`
				} `json:"turn"`
			}
			if json.Unmarshal(turnResp.Result, &tRes) == nil && tRes.Turn.ID != "" {
				stateMu.Lock()
				if activeTurnID == "" {
					activeTurnID = tRes.Turn.ID
				}
				stateMu.Unlock()
			}

			var poll <-chan time.Time
			for {
				select {
				case <-goals.timeout.C:
					return fmt.Errorf("codex app-server: timed out waiting for goal turn")
				case err := <-turnDone:
					if err != nil || doneEvent.Outcome != "" {
						return err
					}
					// Queue delivery can start a new turn as soon as this is published.
					turnActive.Store(false)
					emit(Event{Kind: EventTurnCompleted})
				case <-poll:
				case <-terminals.refresh:
				case <-runCtx.Done():
					return runCtx.Err()
				case err := <-stdoutFault:
					return err
				case <-stdoutEOF:
					// The final notification and EOF may both be ready.
					select {
					case err := <-turnDone:
						if err == nil && doneEvent.Outcome == "" {
							emit(Event{Kind: EventTurnCompleted})
						}
						return err
					default:
					}
					if !turnActive.Load() {
						return nil
					}
					return fmt.Errorf("codex app-server exited before turn completed")
				}
				stateMu.Lock()
				known := maps.Clone(processes)
				stateMu.Unlock()
				if len(known) == 0 {
					return nil
				}
				// Never wait for an RPC from the stdout callback that resolves it.
				list, ok := terminals.list(runCtx, sid, known)
				if ok && terminals.replace(list) {
					emit(Event{Kind: EventBackgroundTasks, Tasks: list})
				}
				// A failed refresh is not evidence that an observed terminal exited.
				if !terminals.active() {
					if !turnActive.Load() {
						return nil
					}
					poll = nil
					continue
				}
				poll = time.After(2 * time.Second)
			}
		}()

		closeStdin()
		waitDone := make(chan error, 1)
		go func() {
			ioWG.Wait()
			waitDone <- cmd.Wait()
		}()
		select {
		case <-waitDone:
		case <-time.After(2 * time.Second):
			_ = cmd.kill()
			<-waitDone
		}

		if runCtx.Err() == nil && turnErr != nil {
			msg := turnErr.Error()
			stderrMu.Lock()
			if summary := summarizeStderr(stderrLines); summary != "" && strings.Contains(msg, "exited before") {
				msg = summary
			}
			stderrMu.Unlock()
			emit(Event{Kind: EventError, Err: msg})
		}
		if runCtx.Err() != nil {
			doneEvent.Outcome = TurnCancelled
		}
		emit(doneEvent)
	}()

	return NewInteractiveRunHandle(cancelAll, done, resolveApproval).
		WithTaskStop(func(id string) bool {
			stateMu.Lock()
			tid := threadID
			stateMu.Unlock()
			return terminals.stop(runCtx, tid, id)
		}).
		WithUserInputResolver(resolveUserInput).
		WithSteer(steerTurn).
		WithSteerCheck(func() bool { return (turnActive.Load() || terminals.active()) && runCtx.Err() == nil }), nil
}

func extractCodexThread(raw json.RawMessage) (id, name string) {
	var res struct {
		Thread struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"thread"`
		ThreadID   string `json:"threadId"`
		ThreadName string `json:"threadName"`
		Name       string `json:"name"`
	}
	if json.Unmarshal(raw, &res) != nil {
		return "", ""
	}
	return firstNonEmpty(res.Thread.ID, res.ThreadID), strings.TrimSpace(firstNonEmpty(res.Thread.Name, res.ThreadName, res.Name))
}

func buildCodexAppServerInput(prompt string, images []string) []map[string]any {
	items := []map[string]any{
		{"type": "text", "text": prompt},
	}
	for _, img := range images {
		p := strings.TrimSpace(img)
		if p == "" {
			continue
		}
		items = append(items, map[string]any{
			"type": "localImage",
			"path": p,
		})
	}
	return items
}

func codexAsyncQuestions(raw json.RawMessage) []QuestionItem {
	var questions []struct {
		Title   string   `json:"title"`
		Options []string `json:"options"`
	}
	if json.Unmarshal(raw, &questions) != nil {
		return nil
	}
	var items []QuestionItem
	for _, q := range questions {
		item := QuestionItem{Prompt: strings.TrimSpace(q.Title)}
		if item.Prompt == "" {
			continue
		}
		for _, label := range q.Options {
			if label = strings.TrimSpace(label); label != "" {
				item.Options = append(item.Options, QuestionOption{Number: len(item.Options) + 1, Label: label})
			}
		}
		items = append(items, item)
	}
	return items
}

// Codex also sends a Markdown copy for text-only clients. Only mark the
// exact generated list as redundant so extra instructions remain visible.
func codexQuestionEcho(text string, questions []QuestionItem) string {
	var blocks []string
	for _, q := range questions {
		lines := []string{q.Prompt}
		for _, option := range q.Options {
			lines = append(lines, "- "+option.Label)
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}
	if strings.TrimSpace(text) == strings.Join(blocks, "\n\n") {
		return text
	}
	return ""
}

func codexQuestionAnswers(ids []string, items []QuestionItem, answers []QuestionAnswer) (map[string]any, bool) {
	out := make(map[string]any, len(ids))
	if answers == nil {
		return out, true
	}
	if len(answers) != len(items) {
		return nil, false
	}
	for i, answer := range answers {
		item := items[i]
		value := strings.TrimSpace(answer.Other)
		switch {
		case value != "" && !item.HasOther && len(answer.Selected) == 0:
		case value == "" && len(answer.Selected) == 1:
			choice := answer.Selected[0]
			if choice < 0 || choice >= len(item.Options) {
				return nil, false
			}
			// Codex matches the label from the request, including any display suffix.
			value = item.Options[choice].Value
		default:
			return nil, false
		}
		out[ids[i]] = map[string]any{"answers": []string{value}}
	}
	return out, true
}

func buildCodexUserInputAnswers(questionIDs []string, answer string) map[string]any {
	out := make(map[string]any, len(questionIDs))
	trimmed := strings.TrimSpace(answer)
	if len(questionIDs) == 1 {
		out[questionIDs[0]] = map[string]any{"answers": []string{trimmed}}
		return out
	}
	blocks := strings.Split(trimmed, "\n\n")
	for i, qid := range questionIDs {
		val := trimmed
		if i < len(blocks) {
			b := strings.TrimSpace(blocks[i])
			if nl := strings.IndexByte(b, '\n'); nl >= 0 {
				b = strings.TrimSpace(b[nl+1:])
			}
			val = b
		}
		out[qid] = map[string]any{"answers": []string{val}}
	}
	return out
}

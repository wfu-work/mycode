package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const acpPoolIdleTTL = 5 * time.Minute

type acpSessionPool struct {
	mu      sync.Mutex
	workers map[string]*acpPersistentWorker // keyed by ThreadID
	closed  bool
}

func newACPSessionPool() *acpSessionPool {
	return &acpSessionPool{
		workers: map[string]*acpPersistentWorker{},
	}
}

func (p *acpSessionPool) CloseThread(threadID string) {
	if p == nil || strings.TrimSpace(threadID) == "" {
		return
	}
	p.mu.Lock()
	w := p.workers[threadID]
	delete(p.workers, threadID)
	p.mu.Unlock()
	if w != nil {
		w.stopIdleTimer()
		w.close()
	}
}

func (p *acpSessionPool) CloseAll() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	all := make([]*acpPersistentWorker, 0, len(p.workers))
	for id, w := range p.workers {
		all = append(all, w)
		delete(p.workers, id)
	}
	p.mu.Unlock()
	for _, w := range all {
		w.stopIdleTimer()
		w.close()
	}
}

func (p *acpSessionPool) checkout(threadID, sig string) *acpPersistentWorker {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	w, ok := p.workers[threadID]
	if !ok {
		return nil
	}
	delete(p.workers, threadID)
	w.stopIdleTimer()
	if w.sig != sig || !w.alive() {
		go w.close()
		return nil
	}
	return w
}

func (p *acpSessionPool) checkin(threadID string, w *acpPersistentWorker) {
	if p == nil || w == nil || !w.alive() {
		if w != nil {
			w.close()
		}
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		w.close()
		return
	}
	prev := p.workers[threadID]
	p.workers[threadID] = w
	w.resetIdleTimer(acpPoolIdleTTL, func() {
		p.mu.Lock()
		cur := p.workers[threadID]
		if cur == w {
			delete(p.workers, threadID)
		}
		p.mu.Unlock()
		if cur == w {
			w.close()
		}
	})
	p.mu.Unlock()
	if prev != nil && prev != w {
		prev.stopIdleTimer()
		go prev.close()
	}
}

func acpWorkerSignature(provider Provider, binPath, worktreePath string, args, extraEnv []string) string {
	return strings.Join([]string{
		string(provider),
		binPath,
		worktreePath,
		strings.Join(args, "\x00"),
		strings.Join(extraEnv, "\x00"),
	}, "\x1f")
}

type acpTurnSink struct {
	mu          sync.RWMutex
	onUpdate    func(acpMessage)
	onReverse   func(acpMessage) bool
	onLog       func(string)
	onFault     func(error)
	stderrLines []string
}

func (s *acpTurnSink) reset(
	onUpdate func(acpMessage),
	onReverse func(acpMessage) bool,
	onLog func(string),
	onFault func(error),
) {
	s.mu.Lock()
	s.onUpdate = onUpdate
	s.onReverse = onReverse
	s.onLog = onLog
	s.onFault = onFault
	s.stderrLines = nil
	s.mu.Unlock()
}

func (s *acpTurnSink) clear() {
	s.mu.Lock()
	s.onUpdate = nil
	s.onReverse = nil
	s.onLog = nil
	s.onFault = nil
	s.mu.Unlock()
}

func (s *acpTurnSink) recordStderr(line string) {
	s.mu.Lock()
	if len(s.stderrLines) < 20 {
		s.stderrLines = append(s.stderrLines, line)
	}
	fn := s.onLog
	s.mu.Unlock()
	if fn != nil {
		fn(line)
	}
}

func (s *acpTurnSink) stderrSummary() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return summarizeStderr(s.stderrLines)
}

type acpPersistentWorker struct {
	sig         string
	label       string
	cmd         *agentProcess
	stdin       io.WriteCloser
	stdinMu     sync.Mutex
	stdinClosed bool

	rpcMu      sync.Mutex
	nextRPCID  int64
	pendingRPC map[int64]chan acpMessage

	commands acpCommandSet
	session  atomic.Pointer[acpSessionResult]
	lastMode string
	canSteer bool

	sink        acpTurnSink
	stdoutEOF   chan struct{}
	exited      atomic.Bool
	closeOnce   sync.Once
	idleTimerMu sync.Mutex
	idleTimer   *time.Timer
}

func spawnACPPersistentWorker(cmd *agentProcess, cfg acpConfig, sig string) (*acpPersistentWorker, error) {

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	w := &acpPersistentWorker{
		sig:        sig,
		label:      cfg.Label,
		cmd:        cmd,
		stdin:      stdin,
		pendingRPC: map[int64]chan acpMessage{},
		stdoutEOF:  make(chan struct{}),
	}

	var ioWG sync.WaitGroup
	ioWG.Add(2)
	go func() {
		defer ioWG.Done()
		defer close(w.stdoutEOF)
		scanLines(stdout, func(line string) {
			line = strings.TrimSpace(line)
			if line == "" {
				return
			}
			var msg acpMessage
			if err := json.Unmarshal([]byte(line), &msg); err != nil {
				w.sink.mu.RLock()
				fn := w.sink.onLog
				w.sink.mu.RUnlock()
				if fn != nil {
					fn(line)
				}
				return
			}
			hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
			if msg.Method != "" && (hasID || msg.Method == "$/cancel_request") {
				w.sink.mu.RLock()
				fn := w.sink.onReverse
				w.sink.mu.RUnlock()
				if fn != nil && fn(msg) {
					return
				}
				if !hasID {
					return
				}
				_ = w.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"error":   map[string]any{"code": -32601, "message": "method not supported by client: " + msg.Method},
				})
				return
			}
			if msg.Method != "" {
				if msg.Method == "session/update" || msg.Method == "_kiro.dev/commands/available" {
					w.sink.mu.RLock()
					fn := w.sink.onUpdate
					w.sink.mu.RUnlock()
					if fn != nil {
						fn(msg)
					}
				}
				return
			}
			if hasID {
				if idNum, ok := parseRPCNumericID(msg.ID); ok {
					w.rpcMu.Lock()
					ch, found := w.pendingRPC[idNum]
					if found {
						delete(w.pendingRPC, idNum)
					}
					w.rpcMu.Unlock()
					if found {
						ch <- msg
					}
				}
			}
		}, func(err error) {
			w.sink.mu.RLock()
			fn := w.sink.onFault
			w.sink.mu.RUnlock()
			if fn != nil {
				fn(err)
			}
		})
	}()

	go func() {
		defer ioWG.Done()
		scanLines(stderr, func(line string) {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				return
			}
			w.sink.recordStderr(trimmed)
		}, func(err error) {
			w.sink.recordStderr(err.Error())
		})
	}()

	go func() {
		ioWG.Wait()
		_ = cmd.Wait()
		w.exited.Store(true)
	}()

	return w, nil
}

func (w *acpPersistentWorker) alive() bool {
	if w == nil || w.exited.Load() {
		return false
	}
	select {
	case <-w.stdoutEOF:
		return false
	default:
		return true
	}
}

func (w *acpPersistentWorker) writeJSON(v any) error {
	return w.writeJSONBefore(v, nil)
}

func (w *acpPersistentWorker) writeJSONBefore(v any, beforeSend func()) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	w.stdinMu.Lock()
	defer w.stdinMu.Unlock()
	if w.stdinClosed {
		return io.ErrClosedPipe
	}
	if beforeSend != nil {
		beforeSend()
	}
	_, err = w.stdin.Write(raw)
	return err
}

func (w *acpPersistentWorker) callRPC(ctx context.Context, method string, params any) (acpMessage, error) {
	return w.callRPCWithSend(ctx, method, params, nil)
}

func (w *acpPersistentWorker) callRPCWithSend(ctx context.Context, method string, params any, beforeSend func()) (acpMessage, error) {
	if err := ctx.Err(); err != nil {
		return acpMessage{}, err
	}
	w.rpcMu.Lock()
	w.nextRPCID++
	id := w.nextRPCID
	ch := make(chan acpMessage, 1)
	w.pendingRPC[id] = ch
	w.rpcMu.Unlock()

	cleanup := func() {
		w.rpcMu.Lock()
		delete(w.pendingRPC, id)
		w.rpcMu.Unlock()
	}

	if err := w.writeJSONBefore(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}, beforeSend); err != nil {
		cleanup()
		return acpMessage{}, err
	}

	var failure error
	select {
	case resp := <-ch:
		return resp, nil
	case <-ctx.Done():
		failure = ctx.Err()
	case <-w.stdoutEOF:
		failure = fmt.Errorf("%s exited before replying to %s", w.label, method)
	}
	cleanup()
	// The last response can already be queued when the prompt completes or stdout closes.
	select {
	case resp := <-ch:
		return resp, nil
	default:
		return acpMessage{}, failure
	}
}

func (w *acpPersistentWorker) resetIdleTimer(d time.Duration, onExpire func()) {
	w.idleTimerMu.Lock()
	defer w.idleTimerMu.Unlock()
	if w.idleTimer != nil {
		w.idleTimer.Stop()
	}
	w.idleTimer = time.AfterFunc(d, onExpire)
}

func (w *acpPersistentWorker) stopIdleTimer() {
	w.idleTimerMu.Lock()
	defer w.idleTimerMu.Unlock()
	if w.idleTimer != nil {
		w.idleTimer.Stop()
		w.idleTimer = nil
	}
}

func (w *acpPersistentWorker) close() {
	if w == nil {
		return
	}
	w.closeOnce.Do(func() {
		w.stopIdleTimer()
		w.stdinMu.Lock()
		if !w.stdinClosed {
			w.stdinClosed = true
			_ = w.stdin.Close()
		}
		w.stdinMu.Unlock()
		select {
		case <-w.stdoutEOF:
		case <-time.After(1500 * time.Millisecond):
			_ = w.cmd.kill()
		}
		w.exited.Store(true)
	})
}

// startACPWithPool reuses a warm persistent ACP worker process for req.ThreadID
// when pool is provided, eliminating per-turn cold-start initialization overhead.
func startACPWithPool(
	ctx context.Context,
	pool *acpSessionPool,
	binPath string,
	cfg acpConfig,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	pooled := pool != nil && strings.TrimSpace(req.ThreadID) != "" && !req.ForkSession
	if !pooled && !supportsACPCLISessions(req.Provider) {
		return startACP(ctx, binPath, cfg, req, onEvent)
	}
	if strings.TrimSpace(cfg.Label) == "" {
		cfg.Label = "acp"
	}
	if strings.TrimSpace(cfg.ProviderName) == "" {
		cfg.ProviderName = "Agent"
	}
	formatTool := cfg.FormatToolCall
	if formatTool == nil {
		formatTool = formatToolCall
	}

	cmd, err := newCLIProcess(req, binPath, cfg.Args, cfg.ExtraEnv)
	if err != nil {
		return nil, err
	}
	// The wrapped argv records the WSL distribution and Linux PATH. A warm
	// worker belongs to the same executable, environment, and worktree.
	sig := acpWorkerSignature(req.Provider, cmd.Path, cmd.Dir, cmd.Args, cfg.ExtraEnv)
	if req.SessionCacheGeneration != "" {
		sig += "\x1f" + req.SessionCacheGeneration
	}
	if req.Environment != nil {
		// Credentials and PATH can change between UI launches. A warm worker
		// must not silently reuse the previous desktop's environment.
		env := sha256.Sum256([]byte(strings.Join(req.Environment, "\x00")))
		sig += fmt.Sprintf("\x1f%x", env)
	}
	var worker *acpPersistentWorker
	if pooled {
		worker = pool.checkout(req.ThreadID, sig)
	}
	reused := worker != nil
	if worker == nil {
		worker, err = spawnACPPersistentWorker(cmd, cfg, sig)
		if err != nil {
			return nil, err
		}
	}

	runCtx, cancelCtx := context.WithCancel(ctx)
	steeringCtx, stopSteering := context.WithCancel(runCtx)
	var steeringSession atomic.Pointer[string]
	var steeringMu sync.Mutex
	var (
		permMu          sync.Mutex
		permSeq         int
		pendingPerms    = map[string]*acpPendingPerm{}
		suppressUpdates atomic.Bool
		titles          sessionTitles
		goals           acpGoals
		emittedThought  atomic.Bool
		done            = make(chan struct{})
		faultCh         = make(chan error, 1)
	)
	mimoDrain := newMiMoCodeDrain(req.Provider)

	var cancelOnce sync.Once
	cancelAll := func() {
		cancelOnce.Do(func() {
			if session := worker.session.Load(); session != nil {
				_ = worker.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/cancel",
					"params":  map[string]any{"sessionId": session.SessionID},
				})
			}
			cancelCtx()
			worker.close()
		})
	}

	resolveApproval := func(approvalID string, decision ApprovalDecision) bool {
		permMu.Lock()
		defer permMu.Unlock()
		p, ok := pendingPerms[approvalID]
		if !ok || runCtx.Err() != nil {
			return false
		}
		id := selectACPOptionID(p.options, decision)
		if id == "" && decision != ApprovalDeny {
			return false
		}
		delete(pendingPerms, approvalID)
		p.ch <- id
		return true
	}

	stopWatch := context.AfterFunc(runCtx, cancelAll)

	go func() {
		defer close(done)
		defer cancelCtx()
		defer stopWatch()
		defer stopSteering()

		var (
			toolsMu       sync.Mutex
			tools         = map[string]*acpToolTracker{}
			usageMu       sync.Mutex
			lastCostUSD   float64
			emittedImages = map[string]bool{}
		)

		emit := func(ev Event) {
			if onEvent != nil {
				onEvent(ev)
			}
		}
		emitImages := func(paths []string) {
			for _, p := range paths {
				if p == "" || emittedImages[p] {
					continue
				}
				emittedImages[p] = true
				emit(Event{Kind: EventText, Text: markdownImageBlock(p)})
			}
		}

		handleUpdate := func(msg acpMessage) {
			if msg.Method == "_kiro.dev/commands/available" {
				if req.Provider == ProviderKiro {
					worker.commands.kiroAvailable(msg.Params, emit)
				}
				return
			}
			raw := msg.Params
			var env acpUpdateEnvelope
			if err := json.Unmarshal(raw, &env); err != nil || len(env.Update) == 0 {
				return
			}
			var upd acpUpdate
			if err := json.Unmarshal(env.Update, &upd); err != nil {
				return
			}
			goals.update(req.Provider, env, upd.SessionUpdate, emit)
			// Resume can replay both old chat messages and the only available
			// title. Current commands may also arrive only during session/load.
			replaying := suppressUpdates.Load()
			if replaying && upd.SessionUpdate != "session_info_update" &&
				upd.SessionUpdate != "available_commands_update" {
				return
			}
			if supportsACPCLISessions(req.Provider) {
				sid := req.SessionID
				if active := worker.session.Load(); active != nil && !replaying {
					sid = active.SessionID
				}
				if sid != "" && env.SessionID != sid {
					return
				}
			}
			if mimoDrain != nil {
				defer mimoDrain.received()
			}

			switch upd.SessionUpdate {
			case "current_mode_update", "config_option_update":
				if supportsACPCLISessions(req.Provider) || req.Provider == ProviderHermes {
					if snapshot := worker.updateSessionConfig(env.SessionID, upd); snapshot != nil {
						emit(snapshot.configEvent(req.Provider))
					}
				}
			case "agent_thought_chunk":
				if txt := extractACPTextContent(upd.Content, upd.Text); txt != "" {
					emittedThought.Store(true)
					emit(Event{Kind: EventThinking, Text: txt})
				}
			case "agent_message_chunk":
				if txt := extractACPTextContent(upd.Content, upd.Text); txt != "" {
					emit(Event{Kind: EventText, Text: txt})
				}
				emitImages(extractContentImages(upd.Content))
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
						emit(Event{Kind: EventPlan, PlanSteps: steps})
					}
				}
			case "available_commands_update":
				worker.commands.update(env.SessionID, acpCommandList{commands: upd.AvailableCommands}, emit)
			case "session_info_update":
				titles.update(env.SessionID, firstNonEmpty(upd.Title, upd.Name), emit)

			case "checkpoint":
				emit(Event{Kind: EventStatus, Text: "Checkpoint saved"})
			case "compact_boundary", "compaction":
				emit(Event{Kind: EventStatus, Text: "Context compacted"})
			case "usage_update":
				var costUSD float64
				if upd.Cost != nil && upd.Cost.Amount > 0 && (upd.Cost.Currency == "" || strings.EqualFold(upd.Cost.Currency, "USD")) {
					costUSD = upd.Cost.Amount
					usageMu.Lock()
					lastCostUSD = costUSD
					usageMu.Unlock()
				}
				total := upd.TotalTokens
				if total == 0 {
					total = upd.InputTokens + upd.OutputTokens
				}
				if total == 0 {
					total = upd.Used
				}
				if total > 0 || costUSD > 0 || upd.Size > 0 {
					emit(Event{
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
				processACPToolUpdate(&toolsMu, tools, upd, formatTool, emit, emitImages)
			}
		}

		questions := acpQuestions{ctx: runCtx, emit: emit, write: worker.writeJSON}
		handlePerm := func(rawID json.RawMessage, rawParams json.RawMessage) {
			var p acpPermissionParams
			if err := json.Unmarshal(rawParams, &p); err != nil {
				_ = worker.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      rawID,
					"result":  map[string]any{"outcome": map[string]any{"outcome": "cancelled"}},
				})
				return
			}
			if questions.permission(req.Provider, rawID, p) {
				return
			}
			permMu.Lock()
			permSeq++
			apID := fmt.Sprintf("acp-ap-%d", permSeq)
			ch := make(chan string, 1)
			pendingPerms[apID] = &acpPendingPerm{options: p.Options, ch: ch}
			permMu.Unlock()

			emit(buildACPApprovalEvent(apID, cfg.ProviderName, p, req.WorktreePath))

			go func(idCopy json.RawMessage) {
				select {
				case optID := <-ch:
					if optID != "" {
						_ = worker.writeJSON(map[string]any{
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
						_ = worker.writeJSON(map[string]any{
							"jsonrpc": "2.0",
							"id":      idCopy,
							"result":  map[string]any{"outcome": map[string]any{"outcome": "cancelled"}},
						})
					}
				case <-runCtx.Done():
					permMu.Lock()
					delete(pendingPerms, apID)
					permMu.Unlock()
				}
			}(append(json.RawMessage(nil), rawID...))
		}

		worker.sink.reset(handleUpdate, func(msg acpMessage) bool {
			if msg.Method == "session/request_permission" {
				handlePerm(msg.ID, msg.Params)
				return true
			}
			return questions.handle(req.Provider, msg)
		}, func(line string) {
			emit(Event{Kind: EventLog, Text: line})
		}, func(err error) {
			select {
			case faultCh <- err:
			default:
			}
			emit(Event{Kind: EventError, Err: err.Error(), Outcome: TurnInterrupted})
		})

		doneEvent := Event{Kind: EventDone}
		turnErr := func() error {
			initCtx, cancelInit := context.WithTimeout(runCtx, 30*time.Second)
			defer cancelInit()

			if !reused {
				init, err := worker.initialize(initCtx, req.Provider)
				if err != nil {
					return err
				}
				worker.canSteer = req.Provider == ProviderOhMyPi && init.Meta.Steering.Supported
				emit(Event{Kind: EventLog, Text: cfg.Label + " session initialized"})
			} else {
				emit(Event{Kind: EventLog, Text: cfg.Label + " reused warm session"})
			}

			cwd := req.WorktreePath
			if cwd == "" {
				if wd, wdErr := os.Getwd(); wdErr == nil {
					cwd = wd
				} else {
					cwd = "."
				}
			}

			wantSID := strings.TrimSpace(req.SessionID)
			session := worker.session.Load()
			if session == nil || (wantSID != "" && wantSID != session.SessionID) {
				worker.commands.reset()
				session, err := startACPSession(initCtx, worker.callRPC, cfg.Label, cwd, cfg.SendAddDirs, req, &suppressUpdates)
				if err != nil {
					return err
				}
				worker.session.Store(&session)
				worker.lastMode = ""
			}
			session = worker.session.Load()
			sid := session.SessionID
			targetMode := cfg.ModeID
			var modes []acpAvailableCommand
			if req.Provider == ProviderCline {
				modes, targetMode, req.Prompt = clineModeCommands(*session, req.Prompt)
			}
			if cfg.ResolveMode != nil {
				targetMode = cfg.ResolveMode(*session, targetMode)
			}
			mode := targetMode
			if !cfg.ModePerTurn && mode == worker.lastMode {
				mode = ""
			}
			configured := *session
			if err := configureACPSession(initCtx, worker.callRPC, &configured, cfg.Label, mode, req); err != nil {
				return err
			}
			// A live notification received during setup may be newer than the setup snapshot.
			worker.session.CompareAndSwap(session, &configured)
			worker.lastMode = targetMode
			emit(Event{Kind: EventSession, SessionID: sid})
			titles.bind(sid, "", emit)
			goals.bind(sid, emit)
			worker.commands.bind(sid, modes, emit)
			if !worker.commands.prepareGoal(initCtx, &req, emit) {
				return runCtx.Err()
			}
			if supportsACPCLISessions(req.Provider) || req.Provider == ProviderHermes {
				emit(worker.session.Load().configEvent(req.Provider))
			}

			var preTurnState any
			if cfg.PreTurnHook != nil {
				preTurnState = cfg.PreTurnHook(sid)
			}

			if req.Provider == ProviderKiro {
				name, args := SplitSlashCommand(req.Prompt)
				if worker.commands.kiroCommand(name) {
					if err := worker.executeKiroCommand(runCtx, sid, name, args, emit); err != nil {
						return err
					}
					emit(Event{Kind: EventTurnCompleted})
					return nil
				}
			}
			if req.Provider == ProviderCline && targetMode != "" && req.Prompt == "" {
				emit(Event{Kind: EventTurnCompleted})
				return nil
			}
			promptBlocks := acpPromptBlocks(req)
			promptResp, err := worker.callRPCWithSend(runCtx, "session/prompt", map[string]any{
				"sessionId": sid,
				"prompt":    promptBlocks,
			}, func() {
				// A provider can emit output before Write returns. Publish readiness
				// first, while the stdin lock still keeps steering behind the prompt.
				if worker.canSteer {
					steeringSession.Store(&sid)
				}
			})
			steeringSession.Store(nil)
			stopSteering()
			// Finish any concurrent write before returning this worker to the pool.
			steeringMu.Lock()
			steeringMu.Unlock()
			if err != nil {
				return err
			}
			if promptResp.Error != nil {
				return fmt.Errorf("%s", promptResp.Error.Message)
			}

			var pr acpPromptResult
			if err := json.Unmarshal(promptResp.Result, &pr); err != nil {
				return fmt.Errorf("decode ACP prompt result: %w", err)
			}
			switch pr.StopReason {
			case "end_turn", "":
				if err := mimoDrain.wait(runCtx, worker.stdoutEOF); err != nil {
					return err
				}
			case "cancelled":
				doneEvent.Outcome = TurnCancelled
			default:
				doneEvent.Outcome = TurnInterrupted
				doneEvent.Text = pr.StopReason
			}
			if pr.Usage != nil {
				if pr.Usage.ThoughtTokens > 0 && !emittedThought.Load() {
					var fallback []string
					if cfg.FallbackThinking != nil {
						fallback = cfg.FallbackThinking(sid, preTurnState)
					}
					if len(fallback) > 0 {
						for _, th := range fallback {
							emit(Event{Kind: EventThinking, Text: th})
						}
					} else {
						emit(Event{
							Kind: EventThinking,
							Text: fmt.Sprintf("Reasoning completed (%d thinking tokens)", pr.Usage.ThoughtTokens),
						})
					}
				}
				totalTokens := pr.Usage.TotalTokens
				if totalTokens == 0 {
					totalTokens = pr.Usage.InputTokens + pr.Usage.OutputTokens
				}
				usageMu.Lock()
				costUSD := lastCostUSD
				usageMu.Unlock()
				if totalTokens > 0 || costUSD > 0 {
					emit(Event{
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
						emit(Event{Kind: EventLog, Text: fmt.Sprintf("✓ %d tokens", totalTokens)})
					}
				}
			}
			if doneEvent.Outcome == "" {
				emit(Event{Kind: EventTurnCompleted})
			}
			return nil
		}()

		worker.sink.clear()

		// Keep the warm ACP worker alive in the pool on clean turn completion so
		// follow-up turns skip subprocess spawn and initialize RPCs.
		select {
		case fErr := <-faultCh:
			if turnErr == nil {
				turnErr = fErr
			}
		default:
		}
		if pooled && runCtx.Err() == nil && turnErr == nil && doneEvent.Outcome == "" && worker.alive() {
			pool.checkin(req.ThreadID, worker)
		} else {
			worker.close()
		}

		if runCtx.Err() == nil && turnErr != nil {
			msg := turnErr.Error()
			if summary := worker.sink.stderrSummary(); summary != "" && strings.Contains(msg, "exited before replying") {
				msg = summary
			}
			emit(Event{Kind: EventError, Err: msg})
		}
		if runCtx.Err() != nil {
			doneEvent.Outcome = TurnCancelled
		}
		emit(doneEvent)
	}()

	return NewInteractiveRunHandle(cancelAll, done, resolveApproval).
		WithSteer(func(prompt string, images []string) bool {
			steeringMu.Lock()
			defer steeringMu.Unlock()
			sid := steeringSession.Load()
			return sid != nil && worker.steer(steeringCtx, *sid, prompt, images)
		}).
		WithSteerCheck(func() bool {
			return steeringSession.Load() != nil && steeringCtx.Err() == nil
		}), nil
}

// processACPToolUpdate handles both `tool_call` and `tool_call_update` frames
// for pooled persistent ACP workers, mirroring startACP's tool lifecycle logic.
func processACPToolUpdate(
	toolsMu *sync.Mutex,
	tools map[string]*acpToolTracker,
	upd acpUpdate,
	formatTool func(string, json.RawMessage) (string, string),
	emit func(Event),
	emitImages func([]string),
) {
	id := firstNonEmpty(upd.ToolCallID, upd.Name, upd.Title, "tool")
	rawIn := firstMeaningfulRaw(upd.RawInput, upd.Args)
	partial := extractACPToolOutput(upd.Content, upd.RawOutput)

	compute := func(rawName, rawTitle, rawKind string, in json.RawMessage, locs []acpToolLocation) (string, SemanticTool, string, string) {
		name := firstNonEmpty(rawName, rawTitle, "tool")
		locPaths := make([]string, 0, len(locs))
		for _, loc := range locs {
			if p := strings.TrimSpace(loc.Path); p != "" {
				locPaths = append(locPaths, p)
			}
		}
		sem := SemanticizeToolCall(rawName, rawTitle, rawKind, in, locPaths...)
		var command string
		if sem.Action == ToolActionCommand || strings.EqualFold(rawKind, "execute") {
			command = toolCommand(in)
		}
		input := formatToolInput(in)
		if sem.Action == ToolActionTool && formatTool != nil {
			if customLbl, _ := formatTool(name, in); customLbl != "" && customLbl != name {
				sem.Label = truncateLine(customLbl, 64)
				sem.Target = sem.Label
			}
		}
		return name, sem, input, command
	}

	toolsMu.Lock()
	tr, exists := tools[id]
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
		tools[id] = tr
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
		if len(rawIn) > 0 {
			tr.rawInput = append(json.RawMessage(nil), rawIn...)
		}
		if len(upd.Locations) > 0 {
			tr.locations = append([]acpToolLocation(nil), upd.Locations...)
		}
	}
	resolvedName, sem, input, command := compute(tr.name, tr.title, tr.kind, tr.rawInput, tr.locations)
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
	toolsMu.Unlock()

	if steps := parseACPToolPlan(resolvedName, mergedRawIn); len(steps) > 0 {
		emit(Event{Kind: EventPlan, PlanSteps: steps})
	}
	if strings.EqualFold(resolvedName, "ask_question") || strings.EqualFold(resolvedName, "AskUserQuestion") {
		if qs := ParseStructuredQuestions(mergedRawIn); len(qs) > 0 {
			emit(Event{Kind: EventQuestions, ToolID: id, Questions: qs})
		}
	}

	if !exists {
		emit(Event{
			Kind:        EventToolStart,
			ToolID:      id,
			ToolKind:    finalKind,
			ToolAction:  finalAction,
			ToolTarget:  finalTarget,
			ToolSummary: finalSummary,
			ToolLabel:   finalLabel,
			ToolDetail:  firstNonEmpty(partial, finalInput),
			ToolCommand: finalCommand,
		})
		emit(Event{Kind: EventLog, Text: "$ " + finalLabel})
	}

	if shouldEnd {
		resDetail := firstNonEmpty(partial, finalOutput, finalInput)
		exitCode := extractACPExitCode(upd.RawOutput, resDetail)
		failed := status == "failed" || status == "error" || (exitCode != nil && *exitCode != 0)
		if exitCode == nil && (status == "failed" || status == "error") {
			code := 1
			exitCode = &code
		}
		meta := ""
		if status == "cancelled" {
			meta = "stopped"
		} else if elapsed >= 50*time.Millisecond {
			meta = fmt.Sprintf("%.1fs", elapsed.Seconds())
		}
		emit(Event{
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
		emitImages(extractContentImages(upd.Content))
		emitImages(extractContentImages(upd.RawOutput))
	} else if partial != "" || metaChanged {
		emit(Event{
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

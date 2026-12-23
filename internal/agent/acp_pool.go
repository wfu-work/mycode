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
		done    = make(chan struct{})
		faultCh = make(chan error, 1)
	)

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

	proc := newACPTurnProcessor(runCtx, req, cfg, &worker.commands, onEvent, worker.writeJSON, acpTurnHooks{
		expectedSessionID: func(replaying bool) string {
			if !supportsACPCLISessions(req.Provider) {
				return ""
			}
			if active := worker.session.Load(); active != nil && !replaying {
				return active.SessionID
			}
			return req.SessionID
		},
		onConfigUpdate: func(sessionID string, upd acpUpdate) {
			if supportsACPCLISessions(req.Provider) || req.Provider == ProviderHermes {
				if snapshot := worker.updateSessionConfig(sessionID, upd); snapshot != nil {
					if onEvent != nil {
						onEvent(snapshot.configEvent(req.Provider))
					}
				}
			}
		},
		onKiroCommands: func(raw json.RawMessage) {
			if req.Provider == ProviderKiro {
				worker.commands.kiroAvailable(raw, func(ev Event) {
					if onEvent != nil {
						onEvent(ev)
					}
				})
			}
		},
	})

	stopWatch := context.AfterFunc(runCtx, cancelAll)

	go func() {
		defer close(done)
		defer cancelCtx()
		defer stopWatch()
		defer stopSteering()

		worker.sink.reset(proc.handleUpdate, proc.handleReverseRequest, func(line string) {
			proc.emit(Event{Kind: EventLog, Text: line})
		}, func(err error) {
			select {
			case faultCh <- err:
			default:
			}
			proc.emit(Event{Kind: EventError, Err: err.Error(), Outcome: TurnInterrupted})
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
				proc.emit(Event{Kind: EventLog, Text: cfg.Label + " session initialized"})
			} else {
				proc.emit(Event{Kind: EventLog, Text: cfg.Label + " reused warm session"})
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
				session, err := startACPSession(initCtx, worker.callRPC, cfg.Label, cwd, cfg.SendAddDirs, req, &proc.suppressUpdates)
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
			proc.emit(Event{Kind: EventSession, SessionID: sid})
			proc.bindSession(sid)
			defer proc.closeSubagents(false)
			proc.titles.bind(sid, "", proc.emit)
			proc.goals.bind(sid, proc.emit)
			worker.commands.bind(sid, modes, proc.emit)
			if !worker.commands.prepareGoal(initCtx, &req, proc.emit) {
				return runCtx.Err()
			}
			if supportsACPCLISessions(req.Provider) || req.Provider == ProviderHermes {
				proc.emit(worker.session.Load().configEvent(req.Provider))
			}

			var preTurnState any
			if cfg.PreTurnHook != nil {
				preTurnState = cfg.PreTurnHook(sid)
			}

			if req.Provider == ProviderKiro {
				name, args := SplitSlashCommand(req.Prompt)
				if worker.commands.kiroCommand(name) {
					if err := worker.executeKiroCommand(runCtx, sid, name, args, proc.emit); err != nil {
						return err
					}
					proc.emit(Event{Kind: EventTurnCompleted})
					return nil
				}
			}
			if req.Provider == ProviderCline && targetMode != "" && req.Prompt == "" {
				proc.emit(Event{Kind: EventTurnCompleted})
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

			return proc.finalizePromptResult(promptResp.Result, sid, preTurnState, worker.stdoutEOF, &doneEvent)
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
			proc.emit(Event{Kind: EventError, Err: msg})
		}
		if runCtx.Err() != nil {
			doneEvent.Outcome = TurnCancelled
		}
		proc.emit(doneEvent)
	}()

	return NewInteractiveRunHandle(cancelAll, done, proc.resolveApproval).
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

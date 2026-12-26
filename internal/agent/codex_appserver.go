package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type codexAppServerSession struct {
	req       RunRequest
	onEvent   func(Event)
	runCtx    context.Context
	cancelCtx context.CancelFunc
	cmd       *agentProcess
	stdin     io.WriteCloser

	stdinMu     sync.Mutex
	stdinClosed bool

	rpcMu      sync.Mutex
	nextRPCID  int64
	pendingRPC map[int64]codexPendingRPC

	permMu       sync.Mutex
	permSeq      int
	pendingPerms map[string]*codexPendingApproval

	questionMu       sync.Mutex
	questionSeq      int
	pendingQuestions map[string]*codexPendingQuestion

	stateMu      sync.Mutex
	threadID     string
	titles       sessionTitles
	activeTurnID string
	skills       map[string]codexSkill
	terminals    codexTerminals
	processes    map[string]string

	turnDone    chan error
	turnActive  atomic.Bool
	stdoutEOF   chan struct{}
	stdoutFault chan error
	done        chan struct{}
	cancelOnce  sync.Once

	stderrLines []string
	stderrMu    sync.Mutex

	msgMu          sync.Mutex
	summaryParts   map[string]int // notification reader only, scoped to the current turn
	msgBufs        map[string]string
	msgFilters     map[string]*codexTextFilter
	asyncQuestions map[string]bool
	cmdOutBufs     map[string]*commandBuffer
	cmdCommands    map[string]string
	browser        browserTracker
	collab         codexCollabTracker
	emittedImages  map[string]bool
	openHooks      map[string][]string
	hookSequence   int
	reviewText     string
	doneEvent      Event

	goals codexGoals

	codexStepMu                    sync.Mutex
	codexThreadModel, codexReroute string
	codexStepStartedAt             time.Time
	codexStepActivityAt            time.Time
	codexStepFirstTokenAt          time.Time
	codexStepSeq                   int
	codexLastUsageKey              string
	codexNextCompact               bool
}

func (s *codexAppServerSession) emit(ev Event) {
	if s.onEvent != nil {
		s.onEvent(ev)
	}
}

func (s *codexAppServerSession) finishTurn(err error) {
	select {
	case s.turnDone <- err:
	default:
	}
}

func (s *codexAppServerSession) writeJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	s.stdinMu.Lock()
	defer s.stdinMu.Unlock()
	if s.stdinClosed {
		return io.ErrClosedPipe
	}
	_, err = s.stdin.Write(raw)
	return err
}

func (s *codexAppServerSession) closeStdin() {
	s.stdinMu.Lock()
	if !s.stdinClosed {
		s.stdinClosed = true
		_ = s.stdin.Close()
	}
	s.stdinMu.Unlock()
}

func (s *codexAppServerSession) callRPC(callCtx context.Context, method string, params any) (codexRPCMessage, error) {
	s.rpcMu.Lock()
	s.nextRPCID++
	id := s.nextRPCID
	ch := make(chan codexRPCMessage, 1)
	s.pendingRPC[id] = codexPendingRPC{method, ch}
	s.rpcMu.Unlock()

	cleanup := func() {
		s.rpcMu.Lock()
		delete(s.pendingRPC, id)
		s.rpcMu.Unlock()
	}

	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	if err := s.writeJSON(payload); err != nil {
		cleanup()
		return codexRPCMessage{}, err
	}

	select {
	case resp := <-ch:
		return resp, nil
	case <-callCtx.Done():
		cleanup()
		return codexRPCMessage{}, callCtx.Err()
	case err := <-s.stdoutFault:
		cleanup()
		return codexRPCMessage{}, err
	case <-s.stdoutEOF:
		cleanup()
		return codexRPCMessage{}, fmt.Errorf("codex app-server exited before replying to %s", method)
	}
}

func (s *codexAppServerSession) cancelAll() {
	s.cancelOnce.Do(func() {
		s.stateMu.Lock()
		tid := s.threadID
		turnID := s.activeTurnID
		s.stateMu.Unlock()
		if tid != "" && turnID != "" {
			_ = s.writeJSON(map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/interrupt",
				"params": map[string]any{
					"threadId": tid,
					"turnId":   turnID,
				},
			})
		}
		s.closeStdin()
		s.cancelCtx()
		_ = s.cmd.kill()
	})
}

func (s *codexAppServerSession) resolveApproval(approvalID string, decision ApprovalDecision) bool {
	s.permMu.Lock()
	p, ok := s.pendingPerms[approvalID]
	if ok && s.runCtx.Err() == nil {
		delete(s.pendingPerms, approvalID)
	} else {
		ok = false
	}
	s.permMu.Unlock()
	if !ok {
		return false
	}
	p.ch <- decision
	return true
}

func (s *codexAppServerSession) resolveUserInput(questionID string, answer string) bool {
	s.questionMu.Lock()
	q := s.pendingQuestions[questionID]
	s.questionMu.Unlock()
	return q != nil && q.reply.offer(buildCodexUserInputAnswers(q.questionIDs, answer))
}

func (s *codexAppServerSession) steerTurn(prompt string, images []string) bool {
	if s.runCtx.Err() != nil || !s.turnActive.Load() && !s.terminals.active() {
		return false
	}
	s.stateMu.Lock()
	tid := s.threadID
	turnID := s.activeTurnID
	s.stateMu.Unlock()
	if tid == "" {
		return false
	}
	steerCtx, cancelSteer := context.WithTimeout(s.runCtx, 10*time.Second)
	defer cancelSteer()
	if s.req.wsl != nil {
		linux, err := s.req.wsl.cli.linuxRequest(steerCtx, RunRequest{Provider: ProviderCodex, Prompt: prompt, Images: images})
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
		resp, err := s.callRPC(steerCtx, method, params)
		return err == nil && resp.Error == nil
	}
	if turnID == "" {
		return false
	}
	if !s.turnActive.Load() && s.terminals.active() {
		if !s.turnActive.CompareAndSwap(false, true) {
			return false
		}
		// Follow-ups on a monitored thread are new turns. Keep the same
		// approval settings, model and slash-command routing as the first.
		next := s.req
		next.Prompt, next.Images = prompt, images
		method, params := codexTurnRequest(next, tid, s.skills)
		resp, err := s.callRPC(steerCtx, method, params)
		if err != nil || resp.Error != nil {
			s.turnActive.Store(false)
			return false
		}
		return true
	}
	resp, err := s.callRPC(steerCtx, "turn/steer", map[string]any{
		"threadId":       tid,
		"expectedTurnId": turnID,
		"input":          buildCodexAppServerInput(prompt, images),
	})
	return err == nil && resp.Error == nil
}

func (s *codexAppServerSession) runTurn() error {
	initCtx, cancelInit := context.WithTimeout(s.runCtx, 30*time.Second)
	defer cancelInit()

	initParams := map[string]any{
		"clientInfo": map[string]any{"name": "mycode", "version": "1.0.0"},
	}
	if s.req.MonitorTasks {
		// Codex gates both background terminal RPCs at initialization.
		initParams["capabilities"] = map[string]bool{"experimentalApi": true}
	}
	initResp, err := s.callRPC(initCtx, "initialize", initParams)
	if err != nil {
		return fmt.Errorf("codex app-server initialize failed: %w", err)
	}
	if initResp.Error != nil {
		return fmt.Errorf("codex app-server initialize: %s", initResp.Error.Message)
	}
	_ = s.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  "initialized",
	})
	s.emit(Event{Kind: EventLog, Text: "codex app-server session initialized"})

	sandbox, approvalPolicy, reviewer := codexAppServerPolicy(s.req.Mode)
	threadParams := map[string]any{
		"sandbox":           sandbox,
		"approvalPolicy":    approvalPolicy,
		"approvalsReviewer": reviewer,
	}
	if s.req.WorktreePath != "" {
		threadParams["cwd"] = s.req.WorktreePath
	}
	if m := strings.TrimSpace(s.req.Model); m != "" {
		threadParams["model"] = m
	}
	cfg := map[string]any{}
	if eff := strings.TrimSpace(s.req.Effort); eff != "" {
		cfg["model_reasoning_effort"] = eff
	}
	if s.req.WebSearch {
		cfg["web_search"] = "live"
	}
	if len(cfg) > 0 {
		threadParams["config"] = cfg
	}

	command, args := SplitSlashCommand(s.req.Prompt)
	if command == "goal" && (len(s.req.Images) > 0 || len(s.req.Files) > 0) {
		return fmt.Errorf("codex thread/goal/set: unsupported attachments")
	}
	var sid, title, model string
	if strings.TrimSpace(s.req.SessionID) != "" {
		method := "thread/resume"
		if s.req.ForkSession {
			method = "thread/fork"
		}
		resumeParams := map[string]any{
			"threadId":     s.req.SessionID,
			"excludeTurns": true,
		}
		for k, v := range threadParams {
			resumeParams[k] = v
		}
		if resp, rErr := s.callRPC(initCtx, method, resumeParams); rErr == nil && resp.Error == nil {
			sid, title, model = extractCodexThread(resp.Result)
			if sid == "" && !s.req.ForkSession {
				sid = s.req.SessionID
			}
		}
	}
	if sid == "" && s.req.SessionID != "" && command == "goal" {
		return fmt.Errorf("codex app-server: could not restore goal session")
	}
	if sid == "" {
		resp, sErr := s.callRPC(initCtx, "thread/start", threadParams)
		if sErr != nil {
			return fmt.Errorf("codex app-server thread/start failed: %w", sErr)
		}
		if resp.Error != nil {
			return fmt.Errorf("codex app-server thread/start: %s", resp.Error.Message)
		}
		sid, title, model = extractCodexThread(resp.Result)
		if sid == "" {
			return fmt.Errorf("codex app-server thread/start returned empty thread id")
		}
	}

	s.stateMu.Lock()
	s.threadID = sid
	s.stateMu.Unlock()
	// The CLI resolves its default at start/resume. Keep this for metering
	// only so later requests can still follow the configured CLI default.
	s.codexStepMu.Lock()
	s.codexThreadModel = model
	s.codexStepMu.Unlock()
	s.emit(Event{Kind: EventSession, SessionID: sid})
	s.titles.bind(sid, title, s.emit)

	listCtx, cancelList := context.WithTimeout(initCtx, slashCommandListTimeout)
	listParams := map[string]any{}
	if s.req.WorktreePath != "" {
		listParams["cwds"] = []string{s.req.WorktreePath}
	}
	list, listErr := s.callRPC(listCtx, "skills/list", listParams)
	cancelList()
	if listErr == nil && list.Error == nil {
		if commands, discovered, parseErr := codexSkillCommands(list.Result); parseErr == nil {
			s.skills = discovered
			s.emit(Event{Kind: EventCommands, Commands: commands})
		}
	}

	// Another client can change a goal while MyCode is disconnected.
	// The reader publishes the current snapshot before we decide to mutate it.
	if expected := s.req.SessionGoal; expected != nil && command == "goal" && (args == "resume" || args == "pause" || args == "clear") {
		method, params := codexGoalRequest("", sid)
		reply, err := s.callRPC(initCtx, method, params)
		if err != nil {
			return err
		}
		if sid != s.req.SessionID || reply.Error != nil || !expected.matchesCodexSnapshot(reply.Result) {
			s.emit(Event{Kind: EventStatus, StatusKey: "goal.failed"})
			s.emit(Event{Kind: EventTurnCompleted})
			return nil
		}
	}
	method, params := codexTurnRequest(s.req, sid, s.skills)
	s.turnActive.Store(true)
	turnResp, err := s.callRPC(initCtx, method, params)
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
			s.emit(Event{Kind: EventStatus, StatusKey: status})
			s.emit(Event{Kind: EventTurnCompleted})
			return nil
		}
	}
	var tRes struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if json.Unmarshal(turnResp.Result, &tRes) == nil && tRes.Turn.ID != "" {
		s.stateMu.Lock()
		if s.activeTurnID == "" {
			s.activeTurnID = tRes.Turn.ID
		}
		s.stateMu.Unlock()
	}

	pollTimer := time.NewTimer(2 * time.Second)
	pollTimer.Stop()
	defer pollTimer.Stop()
	stopPollTimer := func() {
		if !pollTimer.Stop() {
			select {
			case <-pollTimer.C:
			default:
			}
		}
	}
	var poll <-chan time.Time
	for {
		select {
		case <-s.goals.timeout.C:
			return fmt.Errorf("codex app-server: timed out waiting for goal turn")
		case err := <-s.turnDone:
			s.collab.finishAll(s.emit, err != nil || s.doneEvent.Outcome != "")
			if err != nil || s.doneEvent.Outcome != "" {
				return err
			}
			// Queue delivery can start a new turn as soon as this is published.
			s.turnActive.Store(false)
			s.emit(Event{Kind: EventTurnCompleted})
		case <-poll:
			poll = nil
		case <-s.terminals.refresh:
		case <-s.runCtx.Done():
			return s.runCtx.Err()
		case err := <-s.stdoutFault:
			return err
		case <-s.stdoutEOF:
			// The final notification and EOF may both be ready.
			select {
			case err := <-s.turnDone:
				if err == nil && s.doneEvent.Outcome == "" {
					s.emit(Event{Kind: EventTurnCompleted})
				}
				return err
			default:
			}
			if !s.turnActive.Load() {
				return nil
			}
			return fmt.Errorf("codex app-server exited before turn completed")
		}
		s.stateMu.Lock()
		known := maps.Clone(s.processes)
		s.stateMu.Unlock()
		if len(known) == 0 {
			return nil
		}
		// Never wait for an RPC from the stdout callback that resolves it.
		list, ok := s.terminals.list(s.runCtx, sid, known)
		if ok && s.terminals.replace(list) {
			s.emit(Event{Kind: EventBackgroundTasks, Tasks: list})
		}
		// A failed refresh is not evidence that an observed terminal exited.
		if !s.terminals.active() {
			if !s.turnActive.Load() {
				return nil
			}
			stopPollTimer()
			poll = nil
			continue
		}
		stopPollTimer()
		pollTimer.Reset(2 * time.Second)
		poll = pollTimer.C
	}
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

	s := &codexAppServerSession{
		req:              req,
		onEvent:          onEvent,
		runCtx:           runCtx,
		cancelCtx:        cancelCtx,
		cmd:              cmd,
		stdin:            stdin,
		pendingRPC:       map[int64]codexPendingRPC{},
		pendingPerms:     map[string]*codexPendingApproval{},
		pendingQuestions: map[string]*codexPendingQuestion{},
		terminals:        codexTerminals{refresh: make(chan struct{}, 1)},
		processes:        map[string]string{},
		turnDone:         make(chan error, 1),
		stdoutEOF:        make(chan struct{}),
		stdoutFault:      make(chan error, 1),
		done:             make(chan struct{}),
		msgBufs:          map[string]string{},
		msgFilters:       map[string]*codexTextFilter{},
		asyncQuestions:   make(map[string]bool),
		cmdOutBufs:       map[string]*commandBuffer{},
		cmdCommands:      map[string]string{},
		emittedImages:    map[string]bool{},
		openHooks:        map[string][]string{},
		doneEvent:        Event{Kind: EventDone},
		goals:            codexGoals{timeout: time.NewTimer(goalTurnTimeout)},
	}
	s.terminals.rpc = s.callRPC
	s.goals.timeout.Stop()

	stopWatch := context.AfterFunc(runCtx, s.cancelAll)

	go func() {
		defer close(s.done)
		defer cancelCtx()
		defer stopWatch()
		defer s.goals.timeout.Stop()

		var ioWG sync.WaitGroup
		ioWG.Add(2)
		go func() {
			defer ioWG.Done()
			defer close(s.stdoutEOF)
			scanLines(stdout, func(line string) {
				line = strings.TrimSpace(line)
				if line == "" {
					return
				}
				var msg codexRPCMessage
				if err := json.Unmarshal([]byte(line), &msg); err != nil {
					s.emit(Event{Kind: EventLog, Text: line})
					return
				}
				hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
				if msg.Method != "" && hasID {
					s.handleServerRequest(msg.ID, msg.Method, msg.Params)
					return
				}
				if msg.Method != "" {
					s.handleNotification(msg.Method, msg.Params)
					return
				}
				if hasID {
					if idNum, ok := parseRPCNumericID(msg.ID); ok {
						s.rpcMu.Lock()
						pending, found := s.pendingRPC[idNum]
						if found {
							delete(s.pendingRPC, idNum)
						}
						s.rpcMu.Unlock()
						if found {
							if strings.HasPrefix(pending.method, "thread/goal/") {
								s.updateGoal(pending.method, msg.Result, msg.Error)
							}
							pending.reply <- msg
						}
					}
				}
			}, func(err error) {
				select {
				case s.stdoutFault <- err:
				default:
				}
				s.emit(Event{Kind: EventError, Err: err.Error(), Outcome: TurnInterrupted})
			})
		}()

		go func() {
			defer ioWG.Done()
			scanLines(stderr, func(line string) {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					return
				}
				s.stderrMu.Lock()
				if len(s.stderrLines) < 20 {
					s.stderrLines = append(s.stderrLines, trimmed)
				}
				s.stderrMu.Unlock()
				s.emit(Event{Kind: EventLog, Text: trimmed})
			}, func(err error) {
				s.emit(Event{Kind: EventLog, Text: err.Error()})
			})
		}()

		turnErr := s.runTurn()

		s.closeStdin()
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
			s.stderrMu.Lock()
			if summary := summarizeStderr(s.stderrLines); summary != "" && strings.Contains(msg, "exited before") {
				msg = summary
			}
			s.stderrMu.Unlock()
			s.emit(Event{Kind: EventError, Err: msg})
		}
		if runCtx.Err() != nil {
			s.doneEvent.Outcome = TurnCancelled
		}
		s.emit(s.doneEvent)
	}()

	return NewInteractiveRunHandle(s.cancelAll, s.done, s.resolveApproval).
		WithTaskStop(func(id string) bool {
			s.stateMu.Lock()
			tid := s.threadID
			s.stateMu.Unlock()
			return s.terminals.stop(runCtx, tid, id)
		}).
		WithUserInputResolver(s.resolveUserInput).
		WithSteer(s.steerTurn).
		WithSteerCheck(func() bool { return (s.turnActive.Load() || s.terminals.active()) && runCtx.Err() == nil }), nil
}

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// startACP runs any ACP-compatible local coding agent (`agy acp`, `opencode acp`,
// etc.) over JSON-RPC 2.0 stdio transport, delivering normalized streaming events
// and interactive bidirectional `session/request_permission` approvals.
func startACP(
	ctx context.Context,
	binPath string,
	cfg acpConfig,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	if strings.TrimSpace(cfg.Label) == "" {
		cfg.Label = "acp"
	}
	if strings.TrimSpace(cfg.ProviderName) == "" {
		cfg.ProviderName = "Agent"
	}

	runCtx, cancelCtx := context.WithCancel(ctx)
	cmd, err := newCLIProcess(req, binPath, cfg.Args, cfg.ExtraEnv)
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
		stdinMu     sync.Mutex
		stdinClosed bool
		rpcMu       sync.Mutex
		nextRPCID   int64
		pendingRPC  = map[int64]chan acpMessage{}
		sessionMu   sync.Mutex
		sessionID   string
		commands    acpCommandSet
		stdoutEOF   = make(chan struct{})
		stdoutFault = make(chan error, 1)
		done        = make(chan struct{})
	)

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
				_ = writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/cancel",
					"params":  map[string]any{"sessionId": sid},
				})
			}
			closeStdin()
			cancelCtx()
			_ = cmd.kill()
		})
	}

	callRPC := func(callCtx context.Context, method string, params any) (acpMessage, error) {
		rpcMu.Lock()
		nextRPCID++
		id := nextRPCID
		ch := make(chan acpMessage, 1)
		pendingRPC[id] = ch
		rpcMu.Unlock()

		cleanup := func() {
			rpcMu.Lock()
			delete(pendingRPC, id)
			rpcMu.Unlock()
		}

		reqObj := map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  method,
			"params":  params,
		}
		if err := writeJSON(reqObj); err != nil {
			cleanup()
			return acpMessage{}, err
		}

		select {
		case resp := <-ch:
			return resp, nil
		case <-callCtx.Done():
			cleanup()
			return acpMessage{}, callCtx.Err()
		case err := <-stdoutFault:
			cleanup()
			return acpMessage{}, err
		case <-stdoutEOF:
			cleanup()
			return acpMessage{}, fmt.Errorf("%s exited before replying to %s", cfg.Label, method)
		}
	}

	proc := newACPTurnProcessor(runCtx, req, cfg, &commands, onEvent, writeJSON, acpTurnHooks{})
	stopWatch := context.AfterFunc(runCtx, cancelAll)

	go func() {
		defer close(done)
		defer cancelCtx()
		defer stopWatch()

		var (
			stderrLines []string
			stderrMu    sync.Mutex
			ioWG        sync.WaitGroup
		)

		ioWG.Add(2)
		go func() {
			defer ioWG.Done()
			defer close(stdoutEOF)
			scanLines(stdout, func(line string) {
				line = strings.TrimSpace(line)
				if line == "" {
					return
				}
				var msg acpMessage
				if err := json.Unmarshal([]byte(line), &msg); err != nil {
					proc.emit(Event{Kind: EventLog, Text: line})
					return
				}

				hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
				if msg.Method != "" && hasID {
					if !proc.handleReverseRequest(msg) {
						_ = writeJSON(map[string]any{
							"jsonrpc": "2.0",
							"id":      msg.ID,
							"error":   map[string]any{"code": -32601, "message": "method not supported by client: " + msg.Method},
						})
					}
					return
				}
				if msg.Method != "" {
					switch msg.Method {
					case "session/update":
						proc.handleUpdate(msg)
					case "$/cancel_request":
						proc.questions.cancel(msg.Params)
					}
					if cfg.Notification != nil && !proc.suppressUpdates.Load() {
						sessionMu.Lock()
						sid := sessionID
						sessionMu.Unlock()
						if sid != "" {
							cfg.Notification(msg.Method, sid, msg.Params, proc.emit)
						}
					}
					return
				}
				if hasID {
					if idNum, ok := parseRPCNumericID(msg.ID); ok {
						rpcMu.Lock()
						ch, found := pendingRPC[idNum]
						if found {
							delete(pendingRPC, idNum)
						}
						rpcMu.Unlock()
						if found {
							ch <- msg
						}
					}
				}
			}, func(err error) {
				// A dropped RPC response cannot be matched to its waiting call.
				select {
				case stdoutFault <- err:
				default:
				}
				proc.emit(Event{Kind: EventError, Err: err.Error(), Outcome: TurnInterrupted})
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
				proc.emit(Event{Kind: EventLog, Text: trimmed})
			}, func(err error) {
				proc.emit(Event{Kind: EventLog, Text: err.Error()})
			})
		}()

		doneEvent := Event{Kind: EventDone}
		turnErr := func() error {
			initCtx, cancelInit := context.WithTimeout(runCtx, 30*time.Second)
			defer cancelInit()

			initResp, err := callRPC(initCtx, "initialize", map[string]any{
				"protocolVersion":    1,
				"clientCapabilities": acpClientCapabilities(),
				"clientInfo": map[string]any{
					"name":    "mycode",
					"version": "1.0.0",
				},
			})
			if err == nil && initResp.Error != nil && initResp.Error.Code == -32602 {
				// Strict ACP v1 servers predating elicitation reject unknown clientCapabilities keys.
				initResp, err = callRPC(initCtx, "initialize", map[string]any{
					"protocolVersion":    1,
					"clientCapabilities": map[string]any{},
					"clientInfo": map[string]any{
						"name":    "mycode",
						"version": "1.0.0",
					},
				})
			}
			if err != nil {
				return fmt.Errorf("%s initialize failed: %w", cfg.Label, err)
			}
			if initResp.Error != nil {
				return fmt.Errorf("%s initialize: %s", cfg.Label, initResp.Error.Message)
			}
			if cfg.AuthMethod != nil {
				method, err := cfg.AuthMethod(initResp.Result)
				if err != nil {
					return err
				}
				if method != "" {
					// Authenticate before creating or resuming a session; never open a login UI from ACP.
					auth, err := callRPC(initCtx, "authenticate", map[string]any{
						"methodId": method,
						"_meta":    map[string]bool{"headless": true},
					})
					if err != nil {
						return fmt.Errorf("%s authenticate: %w", cfg.Label, err)
					}
					if auth.Error != nil {
						return fmt.Errorf("%s authenticate: %s", cfg.Label, auth.Error.Message)
					}
				}
			}
			proc.emit(Event{Kind: EventLog, Text: cfg.Label + " session initialized"})

			cwd := req.WorktreePath
			if cwd == "" {
				if wd, wdErr := os.Getwd(); wdErr == nil {
					cwd = wd
				} else {
					cwd = "."
				}
			}

			sessRes, err := startACPSession(initCtx, callRPC, cfg.Label, cwd, cfg.SendAddDirs, req, &proc.suppressUpdates)
			if err != nil {
				return err
			}
			sid := sessRes.SessionID
			sessionMu.Lock()
			sessionID = sid
			sessionMu.Unlock()

			targetMode := cfg.ModeID
			if cfg.ResolveMode != nil {
				targetMode = cfg.ResolveMode(sessRes, targetMode)
			}
			if err := configureACPSession(initCtx, callRPC, &sessRes, cfg.Label, targetMode, req); err != nil {
				return err
			}
			proc.emit(Event{Kind: EventSession, SessionID: sid})
			proc.bindSession(sid)
			defer proc.closeSubagents(false)
			proc.titles.bind(sid, "", proc.emit)
			proc.goals.bind(sid, proc.emit)
			commands.bind(sid, nil, proc.emit)
			if !commands.prepareGoal(initCtx, &req, proc.emit) {
				return runCtx.Err()
			}
			if req.Provider == ProviderHermes {
				proc.emit(sessRes.configEvent(req.Provider))
			}

			var preTurnState any
			if cfg.PreTurnHook != nil {
				preTurnState = cfg.PreTurnHook(sid)
			}

			promptBlocks := acpPromptBlocks(req)
			promptResp, err := callRPC(runCtx, "session/prompt", map[string]any{
				"sessionId": sid,
				"prompt":    promptBlocks,
			})
			if err != nil {
				return err
			}
			if promptResp.Error != nil {
				return fmt.Errorf("%s", promptResp.Error.Message)
			}

			return proc.finalizePromptResult(promptResp.Result, sid, preTurnState, stdoutEOF, &doneEvent)
		}()

		// Signal clean EOF to the ACP server so it shuts down promptly after the
		// turn, and force-kill its process group if it lingers beyond 2 seconds.
		closeStdin()
		waitDone := make(chan error, 1)
		go func() {
			ioWG.Wait()
			waitDone <- cmd.Wait()
		}()

		var waitErr error
		waitTimer := time.NewTimer(2 * time.Second)
		select {
		case waitErr = <-waitDone:
			waitTimer.Stop()
		case <-waitTimer.C:
			_ = cmd.kill()
			waitErr = <-waitDone
		}

		if runCtx.Err() == nil {
			if turnErr != nil {
				msg := turnErr.Error()
				stderrMu.Lock()
				if summary := summarizeStderr(stderrLines); summary != "" && strings.Contains(msg, "exited before replying") {
					msg = summary
				}
				stderrMu.Unlock()
				proc.emit(Event{Kind: EventError, Err: msg})
			} else if waitErr != nil && !strings.Contains(waitErr.Error(), "signal: killed") {
				// Ignore SIGKILL from post-turn shutdown timeout; report only unexpected crashes.
				stderrMu.Lock()
				summary := summarizeStderr(stderrLines)
				stderrMu.Unlock()
				if summary != "" {
					proc.emit(Event{Kind: EventLog, Text: summary})
				}
			}
		}
		if runCtx.Err() != nil {
			doneEvent.Outcome = TurnCancelled
		}
		proc.emit(doneEvent)
	}()

	return NewInteractiveRunHandle(cancelAll, done, proc.resolveApproval), nil
}

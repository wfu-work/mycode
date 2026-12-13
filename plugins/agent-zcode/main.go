package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wfu/mycode/sdk/plugin-go/agentkit"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type zcodeAgent struct {
	agentkit.BaseAgent
	cmdOverride func(req agentkit.RunRequest) (string, []string)
}

func newZCodeAgent() *zcodeAgent {
	return &zcodeAgent{
		BaseAgent: agentkit.BaseAgent{
			Desc: agentkit.Descriptor{
				ProviderID:  "zcode",
				DisplayName: "ZCode",
				Binary:      "zcode",
				Description: sdui.LocalizedText{"en": "Zhipu GLM ZCode app-server coding agent"},
			},
		},
	}
}

func (z *zcodeAgent) ProbeAuth(_ context.Context) (agentkit.AuthResult, error) {
	for _, k := range []string{"ZHIPU_API_KEY", "BIGMODEL_API_KEY", "GLM_API_KEY"} {
		if strings.TrimSpace(os.Getenv(k)) != "" {
			return agentkit.AuthResult{State: "authenticated", Source: k}, nil
		}
	}
	zHome := strings.TrimSpace(os.Getenv("ZCODE_HOME"))
	if zHome == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			zHome = filepath.Join(home, ".zcode")
		}
	}
	if zHome != "" {
		for _, rel := range []string{
			filepath.Join("v2", "auth.json"),
			filepath.Join("v2", "provider_config.json"),
			filepath.Join("cli", "config.json"),
		} {
			if st, err := os.Stat(filepath.Join(zHome, rel)); err == nil && !st.IsDir() && st.Size() > 2 {
				return agentkit.AuthResult{State: "authenticated", Source: filepath.Base(rel)}, nil
			}
		}
	}
	return agentkit.AuthResult{State: "unauthenticated"}, nil
}

func (z *zcodeAgent) ListModels(_ context.Context, _, _ string) ([]agentkit.ModelChoice, error) {
	return []agentkit.ModelChoice{
		{ID: "", Label: "Default (CLI)", IconKind: "zcode"},
		{ID: "GLM-5.3", Label: "GLM-5.3", IconKind: "zcode"},
		{ID: "GLM-5.3-Flash", Label: "GLM-5.3 Flash", IconKind: "zcode"},
		{ID: "GLM-5.1", Label: "GLM-5.1", IconKind: "zcode"},
		{ID: "GLM-5", Label: "GLM-5", IconKind: "zcode"},
		{ID: "GLM-5-Turbo", Label: "GLM-5 Turbo", IconKind: "zcode"},
		{ID: "GLM-4.7", Label: "GLM-4.7", IconKind: "zcode"},
		{ID: "GLM-4.7-Flash", Label: "GLM-4.7 Flash", IconKind: "zcode"},
	}, nil
}

func (z *zcodeAgent) InteractiveSpec(_ context.Context, req agentkit.InteractiveRequest) (agentkit.InteractiveSpec, error) {
	bin := req.BinaryPath
	if bin == "" {
		bin = "zcode"
	}
	var args []string
	if req.WorktreePath != "" {
		args = append(args, "--cwd", req.WorktreePath)
	}
	if req.SessionID != "" {
		args = append(args, "--resume", req.SessionID)
	}
	if model := strings.TrimSpace(req.Model); model != "" {
		if _, bare, ok := strings.Cut(model, "::"); ok && strings.TrimSpace(bare) != "" {
			model = strings.TrimSpace(bare)
		}
		args = append(args, "--model", model)
	}
	mode := req.Mode
	if mode == "" {
		mode = "build"
	}
	args = append(args, "--mode", mode)
	return agentkit.InteractiveSpec{
		Command: append([]string{bin}, args...),
		Display: strings.TrimSpace("zcode " + strings.Join(args, " ")),
	}, nil
}

type zcodeRPCMsg struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (z *zcodeAgent) Run(ctx context.Context, req agentkit.RunRequest, emit func(agentkit.Event), register func(*agentkit.RunControl)) error {
	bin := strings.TrimSpace(req.BinaryPath)
	args := []string{"app-server", "--stdio"}
	if z.cmdOverride != nil {
		bin, args = z.cmdOverride(req)
	} else if bin == "" {
		resolved, err := exec.LookPath("zcode")
		if err != nil {
			return fmt.Errorf("zcode CLI not found: %w", err)
		}
		bin = resolved
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	if req.WorktreePath != "" {
		cmd.Dir = req.WorktreePath
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = io.Discard

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start zcode app-server: %w", err)
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	var (
		writeMu sync.Mutex
		nextID  atomic.Int64

		pendMu  sync.Mutex
		pending = map[string]chan zcodeRPCMsg{}

		apprMu      sync.Mutex
		apprWaiters = map[string]chan string{}
		qWaiters    = map[string]chan string{}

		sessionID string
		turnDone  = make(chan error, 1)
	)

	sendMsg := func(msg zcodeRPCMsg) error {
		if msg.JSONRPC == "" {
			msg.JSONRPC = "2.0"
		}
		b, err := json.Marshal(msg)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err = stdin.Write(append(b, '\n'))
		return err
	}

	callRPC := func(method string, params any) (json.RawMessage, error) {
		idStr := fmt.Sprintf("%d", nextID.Add(1))
		idRaw := json.RawMessage(idStr)
		pb, _ := json.Marshal(params)
		ch := make(chan zcodeRPCMsg, 1)
		pendMu.Lock()
		pending[idStr] = ch
		pendMu.Unlock()

		if err := sendMsg(zcodeRPCMsg{JSONRPC: "2.0", ID: idRaw, Method: method, Params: pb}); err != nil {
			pendMu.Lock()
			delete(pending, idStr)
			pendMu.Unlock()
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case resp, ok := <-ch:
			if !ok {
				return nil, io.EOF
			}
			if resp.Error != nil {
				return nil, fmt.Errorf("zcode rpc (%d): %s", resp.Error.Code, resp.Error.Message)
			}
			return resp.Result, nil
		}
	}

	register(&agentkit.RunControl{
		Cancel: func() {
			if sessionID != "" {
				_ = sendMsg(zcodeRPCMsg{JSONRPC: "2.0", Method: "turn/interrupt", Params: mustJSON(map[string]any{"threadId": sessionID})})
			}
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		},
		ResolveApproval: func(approvalID, decision string) bool {
			apprMu.Lock()
			ch, ok := apprWaiters[approvalID]
			if ok {
				delete(apprWaiters, approvalID)
			}
			apprMu.Unlock()
			if !ok {
				return false
			}
			ch <- decision
			return true
		},
		ResolveQuestion: func(questionID, answer string) bool {
			apprMu.Lock()
			ch, ok := qWaiters[questionID]
			if ok {
				delete(qWaiters, questionID)
			}
			apprMu.Unlock()
			if !ok {
				return false
			}
			ch <- answer
			return true
		},
		Steer: func(prompt string, _ []string) bool {
			if sessionID == "" || strings.TrimSpace(prompt) == "" {
				return false
			}
			return sendMsg(zcodeRPCMsg{
				JSONRPC: "2.0",
				Method:  "turn/steer",
				Params:  mustJSON(map[string]any{"threadId": sessionID, "input": []map[string]any{{"type": "text", "text": prompt}}}),
			}) == nil
		},
	})

	// Background NDJSON reader from zcode app-server.
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
		for sc.Scan() {
			trimmed := bytes.TrimSpace(sc.Bytes())
			if len(trimmed) == 0 {
				continue
			}
			var msg zcodeRPCMsg
			if json.Unmarshal(trimmed, &msg) != nil {
				continue
			}
			hasID := len(bytes.TrimSpace(msg.ID)) > 0 && !bytes.Equal(bytes.TrimSpace(msg.ID), []byte("null"))
			switch {
			case hasID && msg.Method == "":
				key := strings.Trim(string(bytes.TrimSpace(msg.ID)), `"`)
				pendMu.Lock()
				ch, ok := pending[key]
				if ok {
					delete(pending, key)
				}
				pendMu.Unlock()
				if ok {
					ch <- msg
				}
			case hasID && msg.Method != "":
				// Reverse approval / question request from zcode app-server.
				go func(reqMsg zcodeRPCMsg) {
					reqID := strings.Trim(string(bytes.TrimSpace(reqMsg.ID)), `"`)
					switch reqMsg.Method {
					case "item/approval/request", "item/commandExecution/requestApproval":
						var p struct {
							Command  string `json:"command"`
							Headline string `json:"headline"`
							Reason   string `json:"reason"`
						}
						_ = json.Unmarshal(reqMsg.Params, &p)
						headline := p.Headline
						if headline == "" {
							headline = p.Command
						}
						ch := make(chan string, 1)
						apprMu.Lock()
						apprWaiters[reqID] = ch
						apprMu.Unlock()
						emit(agentkit.Event{
							Kind:             "approval",
							ApprovalID:       reqID,
							ApprovalHeadline: headline,
							ApprovalNote:     p.Reason,
							ApprovalRisk:     "medium",
							ApprovalOptions:  []string{"allow_once", "allow_always", "deny"},
						})
						decision := "deny"
						select {
						case d := <-ch:
							decision = d
						case <-ctx.Done():
						}
						_ = sendMsg(zcodeRPCMsg{
							JSONRPC: "2.0",
							ID:      reqMsg.ID,
							Result:  mustJSON(map[string]any{"decision": decision}),
						})
					case "item/tool/requestUserInput":
						var p struct {
							Questions []agentkit.QuestionItem `json:"questions"`
						}
						_ = json.Unmarshal(reqMsg.Params, &p)
						ch := make(chan string, 1)
						apprMu.Lock()
						qWaiters[reqID] = ch
						apprMu.Unlock()
						emit(agentkit.Event{
							Kind:       "questions",
							QuestionID: reqID,
							Questions:  p.Questions,
						})
						answer := ""
						select {
						case a := <-ch:
							answer = a
						case <-ctx.Done():
						}
						_ = sendMsg(zcodeRPCMsg{
							JSONRPC: "2.0",
							ID:      reqMsg.ID,
							Result:  mustJSON(map[string]any{"answer": answer}),
						})
					default:
						_ = sendMsg(zcodeRPCMsg{JSONRPC: "2.0", ID: reqMsg.ID, Result: json.RawMessage(`{}`)})
					}
				}(msg)
			default:
				// Streaming notification from zcode app-server.
				switch msg.Method {
				case "item/agentMessage/delta":
					var p struct {
						Delta string `json:"delta"`
					}
					if json.Unmarshal(msg.Params, &p) == nil && p.Delta != "" {
						emit(agentkit.Event{Kind: "text", Text: p.Delta})
					}
				case "item/reasoning/delta":
					var p struct {
						Delta string `json:"delta"`
					}
					if json.Unmarshal(msg.Params, &p) == nil && p.Delta != "" {
						emit(agentkit.Event{Kind: "thinking", Text: p.Delta})
					}
				case "item/toolCall/started":
					var p struct {
						ID      string `json:"id"`
						Name    string `json:"name"`
						Command string `json:"command"`
					}
					if json.Unmarshal(msg.Params, &p) == nil {
						emit(agentkit.Event{Kind: "tool_start", ToolID: p.ID, ToolLabel: p.Name, ToolCommand: p.Command})
					}
				case "item/toolCall/completed":
					var p struct {
						ID     string `json:"id"`
						Output string `json:"output"`
						Error  bool   `json:"isError"`
					}
					if json.Unmarshal(msg.Params, &p) == nil {
						emit(agentkit.Event{Kind: "tool_end", ToolID: p.ID, ToolDetail: p.Output, ToolError: p.Error})
					}
				case "turn/completed":
					var p struct {
						Status string `json:"status"`
						Error  string `json:"error"`
					}
					_ = json.Unmarshal(msg.Params, &p)
					if p.Error != "" {
						emit(agentkit.Event{Kind: "error", Err: p.Error, Outcome: "failed"})
						select {
						case turnDone <- fmt.Errorf("%s", p.Error):
						default:
						}
					} else {
						emit(agentkit.Event{Kind: "done"})
						select {
						case turnDone <- nil:
						default:
						}
					}
				}
			}
		}
		select {
		case turnDone <- io.EOF:
		default:
		}
	}()

	// Handshake: initialize -> thread/start (or resume) -> turn/start.
	if _, err := callRPC("initialize", map[string]any{"clientInfo": map[string]any{"name": "mycode-plugin-zcode", "version": "1.0.0"}}); err != nil {
		return err
	}
	threadMethod := "thread/start"
	threadParams := map[string]any{"cwd": req.WorktreePath, "mode": req.Mode}
	if req.SessionID != "" {
		threadMethod = "thread/resume"
		threadParams["threadId"] = req.SessionID
	}
	if req.Model != "" {
		threadParams["model"] = req.Model
	}
	resRaw, err := callRPC(threadMethod, threadParams)
	if err != nil {
		return err
	}
	var thRes struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		ThreadID string `json:"threadId"`
	}
	_ = json.Unmarshal(resRaw, &thRes)
	sessionID = thRes.Thread.ID
	if sessionID == "" {
		sessionID = thRes.ThreadID
	}
	if sessionID == "" {
		sessionID = req.SessionID
	}
	if sessionID != "" {
		emit(agentkit.Event{Kind: "session", SessionID: sessionID})
	}

	if _, err := callRPC("turn/start", map[string]any{
		"threadId": sessionID,
		"input":    []map[string]any{{"type": "text", "text": req.Prompt}},
	}); err != nil {
		return err
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-turnDone:
		if err == io.EOF {
			emit(agentkit.Event{Kind: "done"})
			return nil
		}
		return err
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func buildServer(in io.Reader, out io.Writer, agentImpl *zcodeAgent) *sidecar.Server {
	if agentImpl == nil {
		agentImpl = newZCodeAgent()
	}
	srv := sidecar.NewServer(in, out)
	agentkit.MountAgent(srv, agentImpl)
	return srv
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newZCodeAgent())
	_ = srv.Serve(context.Background())
}

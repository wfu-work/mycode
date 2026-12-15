// Package agentkit wraps MyCode's Sidecar agent.provider JSON-RPC 2.0
// protocol into an idiomatic Go AgentHandler interface.
package agentkit

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"sync"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

// RunControl allows an active agent turn to receive mid-turn approvals,
// user-input answers, steering prompts, task stops, and explicit cancellation.
type RunControl struct {
	Cancel          func()
	ResolveApproval func(approvalID, decision string) bool
	ResolveQuestion func(questionID, answer string) bool
	Steer           func(prompt string, images []string) bool
	StopTask        func(taskID string) bool
}

// AgentHandler is implemented by Sidecar agent.provider plugins.
type AgentHandler interface {
	Describe(ctx context.Context) (Descriptor, error)
	Detect(ctx context.Context, binary string) (DetectResult, error)
	ProbeAuth(ctx context.Context) (AuthResult, error)
	ListModels(ctx context.Context, workDir, binaryPath string) ([]ModelChoice, error)
	ListCommands(ctx context.Context, workDir, sessionID, binaryPath string) ([]SlashCommand, error)
	InteractiveSpec(ctx context.Context, req InteractiveRequest) (InteractiveSpec, error)
	Run(ctx context.Context, req RunRequest, emit func(Event), registerControl func(*RunControl)) error
	CloseThread(ctx context.Context, threadID string) error
	ProbeQuota(ctx context.Context, binaryPath string) (QuotaSnapshot, error)
}

// BaseAgent provides sensible defaults for optional AgentHandler methods so
// plugins only override the capabilities they implement.
type BaseAgent struct {
	Desc Descriptor
}

func (b *BaseAgent) Describe(_ context.Context) (Descriptor, error) { return b.Desc, nil }

func (b *BaseAgent) Detect(_ context.Context, binary string) (DetectResult, error) {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = b.Desc.Binary
	}
	if bin == "" {
		return DetectResult{Installed: true}, nil
	}
	p, err := exec.LookPath(bin)
	return DetectResult{Installed: err == nil && p != "", Binary: bin, Path: p}, nil
}

func (b *BaseAgent) ProbeAuth(_ context.Context) (AuthResult, error) {
	return AuthResult{State: "unknown"}, nil
}

func (b *BaseAgent) ListModels(_ context.Context, _, _ string) ([]ModelChoice, error) {
	return nil, nil
}

func (b *BaseAgent) ListCommands(_ context.Context, _, _, _ string) ([]SlashCommand, error) {
	return nil, nil
}

func (b *BaseAgent) InteractiveSpec(_ context.Context, req InteractiveRequest) (InteractiveSpec, error) {
	bin := req.BinaryPath
	if bin == "" {
		bin = b.Desc.Binary
	}
	return InteractiveSpec{Command: []string{bin}, Display: b.Desc.Binary}, nil
}

func (b *BaseAgent) CloseThread(_ context.Context, _ string) error { return nil }

func (b *BaseAgent) ProbeQuota(_ context.Context, _ string) (QuotaSnapshot, error) {
	return QuotaSnapshot{}, &sidecar.RPCError{Code: sidecar.CodeMethodNotFound, Message: "quota unavailable"}
}

// MountAgent binds all MyCode agent.provider JSON-RPC methods onto srv.
func MountAgent(srv *sidecar.Server, h AgentHandler) {
	var (
		mu   sync.Mutex
		runs = make(map[string]*RunControl)
	)

	getCtrl := func(runID string) *RunControl {
		mu.Lock()
		defer mu.Unlock()
		return runs[runID]
	}

	srv.Handle("agent.describe", func(ctx context.Context, _ json.RawMessage) (any, error) {
		return h.Describe(ctx)
	})

	srv.Handle("agent.detect", func(ctx context.Context, params json.RawMessage) (any, error) {
		var req struct {
			Binary string `json:"binary"`
		}
		_ = json.Unmarshal(params, &req)
		return h.Detect(ctx, req.Binary)
	})

	srv.Handle("agent.probe_auth", func(ctx context.Context, _ json.RawMessage) (any, error) {
		return h.ProbeAuth(ctx)
	})

	srv.Handle("agent.list_models", func(ctx context.Context, params json.RawMessage) (any, error) {
		var req struct {
			WorkDir    string `json:"work_dir"`
			BinaryPath string `json:"binary_path"`
		}
		_ = json.Unmarshal(params, &req)
		models, err := h.ListModels(ctx, req.WorkDir, req.BinaryPath)
		if err != nil {
			return nil, err
		}
		return map[string]any{"models": models}, nil
	})

	srv.Handle("agent.list_commands", func(ctx context.Context, params json.RawMessage) (any, error) {
		var req struct {
			WorkDir    string `json:"work_dir"`
			SessionID  string `json:"session_id"`
			BinaryPath string `json:"binary_path"`
		}
		_ = json.Unmarshal(params, &req)
		cmds, err := h.ListCommands(ctx, req.WorkDir, req.SessionID, req.BinaryPath)
		if err != nil {
			return nil, err
		}
		return map[string]any{"commands": cmds}, nil
	})

	srv.Handle("agent.interactive_spec", func(ctx context.Context, params json.RawMessage) (any, error) {
		var req InteractiveRequest
		_ = json.Unmarshal(params, &req)
		return h.InteractiveSpec(ctx, req)
	})

	srv.Handle("agent.close_thread", func(ctx context.Context, params json.RawMessage) (any, error) {
		var req struct {
			ThreadID string `json:"thread_id"`
		}
		_ = json.Unmarshal(params, &req)
		if err := h.CloseThread(ctx, req.ThreadID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	srv.Handle("agent.probe_quota", func(ctx context.Context, params json.RawMessage) (any, error) {
		var req struct {
			BinaryPath string `json:"binary_path"`
		}
		_ = json.Unmarshal(params, &req)
		return h.ProbeQuota(ctx, req.BinaryPath)
	})

	srv.Handle("agent.resolve_approval", func(_ context.Context, params json.RawMessage) (any, error) {
		var req struct {
			RunID      string `json:"run_id"`
			ApprovalID string `json:"approval_id"`
			Decision   string `json:"decision"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		ok := false
		if ctrl := getCtrl(req.RunID); ctrl != nil && ctrl.ResolveApproval != nil {
			ok = ctrl.ResolveApproval(req.ApprovalID, req.Decision)
		}
		return map[string]any{"ok": ok}, nil
	})

	srv.Handle("agent.resolve_question", func(_ context.Context, params json.RawMessage) (any, error) {
		var req struct {
			RunID      string `json:"run_id"`
			QuestionID string `json:"question_id"`
			Answer     string `json:"answer"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		ok := false
		if ctrl := getCtrl(req.RunID); ctrl != nil && ctrl.ResolveQuestion != nil {
			ok = ctrl.ResolveQuestion(req.QuestionID, req.Answer)
		}
		return map[string]any{"ok": ok}, nil
	})

	srv.Handle("agent.steer", func(_ context.Context, params json.RawMessage) (any, error) {
		var req struct {
			RunID  string   `json:"run_id"`
			Prompt string   `json:"prompt"`
			Images []string `json:"images,omitempty"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		ok := false
		if ctrl := getCtrl(req.RunID); ctrl != nil && ctrl.Steer != nil {
			ok = ctrl.Steer(req.Prompt, req.Images)
		}
		return map[string]any{"ok": ok}, nil
	})

	srv.Handle("agent.stop_task", func(_ context.Context, params json.RawMessage) (any, error) {
		var req struct {
			RunID  string `json:"run_id"`
			TaskID string `json:"task_id"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		ok := false
		if ctrl := getCtrl(req.RunID); ctrl != nil && ctrl.StopTask != nil {
			ok = ctrl.StopTask(req.TaskID)
		}
		return map[string]any{"ok": ok}, nil
	})

	srv.Handle("agent.cancel", func(_ context.Context, params json.RawMessage) (any, error) {
		var req struct {
			RunID string `json:"run_id"`
		}
		_ = json.Unmarshal(params, &req)
		if ctrl := getCtrl(req.RunID); ctrl != nil && ctrl.Cancel != nil {
			ctrl.Cancel()
		}
		return map[string]any{"ok": true}, nil
	})

	srv.HandleStream("agent.run_start", func(ctx context.Context, params json.RawMessage, emitRaw func(any) error) (any, error) {
		var req RunRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		defaultCtrl := &RunControl{Cancel: cancel}
		if req.RunID != "" {
			mu.Lock()
			runs[req.RunID] = defaultCtrl
			mu.Unlock()
			defer func() {
				mu.Lock()
				delete(runs, req.RunID)
				mu.Unlock()
			}()
		}

		register := func(ctrl *RunControl) {
			if ctrl == nil {
				return
			}
			if ctrl.Cancel == nil {
				ctrl.Cancel = cancel
			} else {
				orig := ctrl.Cancel
				ctrl.Cancel = func() {
					orig()
					cancel()
				}
			}
			if req.RunID != "" {
				mu.Lock()
				runs[req.RunID] = ctrl
				mu.Unlock()
			}
		}

		emit := func(ev Event) {
			_ = emitRaw(ev)
		}

		err := h.Run(runCtx, req, emit, register)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				emit(Event{Kind: "done", Outcome: "cancelled"})
				return map[string]any{"ok": true, "cancelled": true}, nil
			}
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})
}

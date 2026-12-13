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
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/agentkit"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type piAgent struct {
	agentkit.BaseAgent
	cmdOverride func(req agentkit.RunRequest) (string, []string)
}

func newPiAgent() *piAgent {
	return &piAgent{
		BaseAgent: agentkit.BaseAgent{
			Desc: agentkit.Descriptor{
				ProviderID:  "pi",
				DisplayName: "Pi",
				Binary:      "pi",
				Description: sdui.LocalizedText{"en": "Pi terminal coding agent over NDJSON RPC"},
			},
		},
	}
}

func (p *piAgent) ProbeAuth(_ context.Context) (agentkit.AuthResult, error) {
	for _, k := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY", "OPENROUTER_API_KEY"} {
		if strings.TrimSpace(os.Getenv(k)) != "" {
			return agentkit.AuthResult{State: "authenticated", Source: k}, nil
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, rel := range []string{filepath.Join(".pi", "agent", "auth.json"), filepath.Join(".pi", "config.json")} {
			if st, err := os.Stat(filepath.Join(home, rel)); err == nil && !st.IsDir() && st.Size() > 2 {
				return agentkit.AuthResult{State: "authenticated", Source: filepath.Base(rel)}, nil
			}
		}
	}
	return agentkit.AuthResult{State: "unknown"}, nil
}

func (p *piAgent) ListModels(ctx context.Context, _, binaryPath string) ([]agentkit.ModelChoice, error) {
	base := []agentkit.ModelChoice{{ID: "", Label: "Default (CLI)", IconKind: "pi"}}
	bin := strings.TrimSpace(binaryPath)
	if bin == "" {
		resolved, err := exec.LookPath("pi")
		if err != nil {
			return base, nil
		}
		bin = resolved
	}
	mctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(mctx, bin, "--list-models").Output()
	if err != nil {
		return base, nil
	}
	return parsePiModels(string(out), base), nil
}

func parsePiModels(raw string, base []agentkit.ModelChoice) []agentkit.ModelChoice {
	seen := map[string]bool{}
	out := append([]agentkit.ModelChoice(nil), base...)
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || (fields[4] != "yes" && fields[4] != "no") {
			continue
		}
		id := fields[0] + "/" + fields[1]
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, agentkit.ModelChoice{ID: id, Label: fields[1] + " (" + fields[0] + ")", IconKind: "pi"})
	}
	return out
}

func (p *piAgent) InteractiveSpec(_ context.Context, req agentkit.InteractiveRequest) (agentkit.InteractiveSpec, error) {
	bin := req.BinaryPath
	if bin == "" {
		bin = "pi"
	}
	var args []string
	if req.SessionID != "" {
		args = append(args, "--session", req.SessionID)
	}
	if model := strings.TrimSpace(req.Model); model != "" {
		args = append(args, "--model", model)
	}
	if effort := strings.TrimSpace(req.Effort); effort != "" {
		args = append(args, "--thinking", effort)
	}
	return agentkit.InteractiveSpec{
		Command: append([]string{bin}, args...),
		Display: strings.TrimSpace("pi " + strings.Join(args, " ")),
	}, nil
}

type piRPCFrame struct {
	Type    string `json:"type"`
	Command string `json:"command,omitempty"`
	Success bool   `json:"success,omitempty"`
	Error   string `json:"error,omitempty"`
	Data    struct {
		SessionID string `json:"sessionId,omitempty"`
		Commands  []struct {
			Name        string `json:"name"`
			Description string `json:"description,omitempty"`
		} `json:"commands,omitempty"`
	} `json:"data,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	Assistant struct {
		Type  string `json:"type"`
		Delta string `json:"delta"`
	} `json:"assistantMessageEvent,omitempty"`
	ToolID   string `json:"toolCallId,omitempty"`
	ToolName string `json:"toolName,omitempty"`
	IsError  bool   `json:"isError,omitempty"`
	Usage    *struct {
		Input       int `json:"input"`
		Output      int `json:"output"`
		CacheRead   int `json:"cacheRead"`
		TotalTokens int `json:"totalTokens"`
		Cost        struct {
			Total float64 `json:"total"`
		} `json:"cost"`
	} `json:"usage,omitempty"`
}

func (p *piAgent) Run(ctx context.Context, req agentkit.RunRequest, emit func(agentkit.Event), register func(*agentkit.RunControl)) error {
	bin := strings.TrimSpace(req.BinaryPath)
	args := []string{"--mode", "rpc"}
	if req.SessionID != "" {
		args = append(args, "--session", req.SessionID)
	}
	if model := strings.TrimSpace(req.Model); model != "" {
		args = append(args, "--model", model)
	}
	if effort := strings.TrimSpace(req.Effort); effort != "" {
		args = append(args, "--thinking", effort)
	}
	if p.cmdOverride != nil {
		bin, args = p.cmdOverride(req)
	} else if bin == "" {
		resolved, err := exec.LookPath("pi")
		if err != nil {
			return fmt.Errorf("pi CLI not found: %w", err)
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
		return fmt.Errorf("start pi rpc: %w", err)
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	var writeMu sync.Mutex
	sendCmd := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err = stdin.Write(append(b, '\n'))
		return err
	}

	register(&agentkit.RunControl{
		Cancel: func() {
			_ = sendCmd(map[string]any{"type": "abort"})
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		},
	})

	// Request slash command discovery first, then dispatch prompt.
	_ = sendCmd(map[string]any{"type": "get_commands", "id": "cmds-1"})
	if err := sendCmd(map[string]any{"type": "prompt", "id": "prompt-1", "message": req.Prompt}); err != nil {
		return err
	}

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev piRPCFrame
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch ev.Type {
		case "response":
			if ev.Command == "get_commands" && len(ev.Data.Commands) > 0 {
				cmds := make([]agentkit.SlashCommand, 0, len(ev.Data.Commands))
				for _, c := range ev.Data.Commands {
					if name := strings.TrimSpace(c.Name); name != "" {
						cmds = append(cmds, agentkit.SlashCommand{Name: name, Description: c.Description})
					}
				}
				if len(cmds) > 0 {
					emit(agentkit.Event{Kind: "commands", Commands: cmds})
				}
			}
			if ev.Data.SessionID != "" {
				emit(agentkit.Event{Kind: "session", SessionID: ev.Data.SessionID})
			}
			if !ev.Success && ev.Error != "" {
				emit(agentkit.Event{Kind: "error", Err: ev.Error, Outcome: "failed"})
				return fmt.Errorf("pi rpc error: %s", ev.Error)
			}
		case "session":
			if ev.SessionID != "" {
				emit(agentkit.Event{Kind: "session", SessionID: ev.SessionID})
			}
		case "message_update":
			switch ev.Assistant.Type {
			case "thinking_delta":
				if ev.Assistant.Delta != "" {
					emit(agentkit.Event{Kind: "thinking", Text: ev.Assistant.Delta})
				}
			case "text_delta":
				if ev.Assistant.Delta != "" {
					emit(agentkit.Event{Kind: "text", Text: ev.Assistant.Delta})
				}
			}
		case "tool_execution_start":
			emit(agentkit.Event{Kind: "tool_start", ToolID: ev.ToolID, ToolLabel: ev.ToolName})
		case "tool_execution_end":
			emit(agentkit.Event{Kind: "tool_end", ToolID: ev.ToolID, ToolLabel: ev.ToolName, ToolError: ev.IsError})
		case "agent_end":
			if ev.Usage != nil {
				emit(agentkit.Event{
					Kind: "usage",
					Usage: &agentkit.UsageStats{
						InputTokens:  ev.Usage.Input,
						OutputTokens: ev.Usage.Output,
						CachedTokens: ev.Usage.CacheRead,
						TotalTokens:  ev.Usage.TotalTokens,
						CostUSD:      ev.Usage.Cost.Total,
					},
				})
			}
			emit(agentkit.Event{Kind: "done"})
			return nil
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	emit(agentkit.Event{Kind: "done"})
	return nil
}

func buildServer(in io.Reader, out io.Writer, agentImpl *piAgent) *sidecar.Server {
	if agentImpl == nil {
		agentImpl = newPiAgent()
	}
	srv := sidecar.NewServer(in, out)
	agentkit.MountAgent(srv, agentImpl)
	return srv
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newPiAgent())
	_ = srv.Serve(context.Background())
}

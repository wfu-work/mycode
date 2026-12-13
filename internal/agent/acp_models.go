package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

const acpModelProbeTimeout = 6 * time.Second

type acpConfigSelectOption struct {
	Value   string                  `json:"value"`
	ID      string                  `json:"id"`
	Name    string                  `json:"name"`
	Label   string                  `json:"label"`
	Options []acpConfigSelectOption `json:"options"`
}

type acpConfigOptionEntry struct {
	ID           string                  `json:"id"`
	Category     string                  `json:"category"`
	Type         string                  `json:"type"`
	CurrentValue json.RawMessage         `json:"currentValue"`
	Options      []acpConfigSelectOption `json:"options"`
	Groups       []struct {
		Options []acpConfigSelectOption `json:"options"`
	} `json:"groups"`
}

func (o acpConfigOptionEntry) allOptions() []acpConfigSelectOption {
	out := make([]acpConfigSelectOption, 0, len(o.Options)+len(o.Groups)*4)
	for _, item := range o.Options {
		if len(item.Options) > 0 {
			out = append(out, item.Options...)
		} else {
			out = append(out, item)
		}
	}
	for _, g := range o.Groups {
		out = append(out, g.Options...)
	}
	return out
}

type acpSessionProbeResult struct {
	SessionID     string                 `json:"sessionId"`
	ConfigOptions []acpConfigOptionEntry `json:"configOptions"`
	Models        *struct {
		AvailableModels []struct {
			ModelID string `json:"modelId"`
			Name    string `json:"name"`
			Meta    struct {
				ReasoningEfforts []string `json:"reasoningEfforts"`
			} `json:"_meta"`
		} `json:"availableModels"`
	} `json:"models"`
}

// probeACPModels requests the inventory advertised by a session in cwd without sending a prompt.
func probeACPModels(ctx context.Context, binPath string, args []string, provider Provider) ([]ModelChoice, error) {
	return probeACPModelsInDir(ctx, binPath, args, provider, "", nil)
}

func probeACPModelsInDir(ctx context.Context, binPath string, args []string, provider Provider, cwd string, authMethod func(json.RawMessage) (string, error)) ([]ModelChoice, error) {
	if strings.TrimSpace(binPath) == "" {
		return nil, errors.New("empty ACP binary path")
	}
	if cwd == "" {
		cwd = os.TempDir()
	}
	cmd := newAgentProcess(exec.Command(binPath, args...))
	cmd.Dir = cwd
	if extra := acpCLIConfig(RunRequest{Provider: provider}).ExtraEnv; len(extra) > 0 {
		cmd.Env = append(cmd.Environ(), extra...)
	}
	return withModelProbe(ctx, cmd, func(rpc modelProbeRPC) ([]ModelChoice, error) {
		capabilities := map[string]any{}
		if provider == ProviderCursor {
			capabilities["_meta"] = cursorModelCapabilities()
		}
		init, err := rpc.call("initialize", map[string]any{
			"protocolVersion":    1,
			"clientCapabilities": capabilities,
			"clientInfo":         map[string]any{"name": "mycode", "version": "1.0.0"},
		})
		if err != nil {
			return nil, err
		}
		if provider == ProviderCursor {
			return cursorModels(rpc)
		}
		if authMethod != nil {
			method, err := authMethod(init)
			if err != nil {
				return nil, err
			}
			if method != "" {
				if _, err := rpc.call("authenticate", map[string]any{
					"methodId": method,
					"_meta":    map[string]bool{"headless": true},
				}); err != nil {
					return nil, err
				}
			}
		}
		session, err := rpc.call("session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}})
		if err != nil {
			return nil, err
		}
		var parsed acpSessionProbeResult
		if err := json.Unmarshal(session, &parsed); err != nil {
			return nil, err
		}
		return extractACPProbeModels(parsed, string(provider)), nil
	})
}

type modelProbeRPC struct {
	request func(build func(id int64) map[string]any) (json.RawMessage, error)
	notify  func(method string) error
}

func (rpc modelProbeRPC) call(method string, params any) (json.RawMessage, error) {
	return rpc.request(func(id int64) map[string]any {
		return map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	})
}

// Model probes issue one request at a time and have their own short-lived process.
func withModelProbe(ctx context.Context, cmd *agentProcess, probe func(modelProbeRPC) ([]ModelChoice, error)) ([]ModelChoice, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, acpModelProbeTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	stopProbe := func() {
		_ = stdin.Close()
		_ = cmd.kill()
		_ = stdout.Close()
	}
	stopped := make(chan struct{})
	stopWatch := context.AfterFunc(ctx, func() {
		stopProbe()
		close(stopped)
	})
	defer func() {
		// Finish cancellation before reaping the child and releasing its process group.
		if stopWatch() {
			stopProbe()
		} else {
			<-stopped
		}
		cancel()
		_ = cmd.Wait()
	}()

	replies := make(chan acpMessage, 8)
	go func() {
		defer close(replies)
		scanLines(stdout, func(line string) {
			var msg acpMessage
			if json.Unmarshal([]byte(line), &msg) != nil || msg.Method != "" || len(msg.ID) == 0 {
				return
			}
			select {
			case replies <- msg:
			case <-ctx.Done():
			}
		}, func(error) {})
	}()

	encoder := json.NewEncoder(stdin)
	var nextID int64
	return probe(modelProbeRPC{
		notify: func(method string) error {
			return encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": method})
		},
		request: func(build func(int64) map[string]any) (json.RawMessage, error) {
			nextID++
			request := build(nextID)
			if err := encoder.Encode(request); err != nil {
				return nil, err
			}
			for {
				select {
				case msg, ok := <-replies:
					if !ok {
						if ctx.Err() != nil {
							return nil, ctx.Err()
						}
						return nil, io.EOF
					}
					if id, ok := parseRPCNumericID(msg.ID); !ok || id != nextID {
						continue
					}
					if msg.Error != nil {
						return nil, fmt.Errorf("%s: %s", request["method"], msg.Error.Message)
					}
					return msg.Result, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
		},
	})
}

func extractACPProbeModels(res acpSessionProbeResult, fallbackIcon string) []ModelChoice {
	var sharedEfforts []EffortOption
	var defaultEffort string
	seenEfforts := map[string]bool{}
	for _, opt := range res.ConfigOptions {
		cat := strings.ToLower(strings.TrimSpace(opt.Category))
		id := strings.ToLower(strings.TrimSpace(opt.ID))
		if cat != "thought_level" && id != "thought_level" && id != "reasoning_effort" {
			continue
		}
		// ACP also advertises boolean options. Only select values carry an effort.
		var current string
		_ = json.Unmarshal(opt.CurrentValue, &current)
		if def := strings.ToLower(strings.TrimSpace(current)); def != "" && def != "off" && def != "none" {
			defaultEffort = def
		}
		for _, item := range opt.allOptions() {
			lvl := strings.ToLower(strings.TrimSpace(firstNonEmpty(item.Value, item.ID)))
			if lvl == "" || lvl == "off" || lvl == "none" || seenEfforts[lvl] {
				continue
			}
			seenEfforts[lvl] = true
			lbl := strings.TrimSpace(firstNonEmpty(item.Name, item.Label))
			if lbl == "" {
				lbl = EffortDisplayLabel(lvl)
			}
			sharedEfforts = append(sharedEfforts, EffortOption{Level: lvl, Label: lbl})
		}
	}
	if len(sharedEfforts) > 1 {
		sort.SliceStable(sharedEfforts, func(i, j int) bool {
			return effortRank(sharedEfforts[i].Level) < effortRank(sharedEfforts[j].Level)
		})
	}

	var order []string
	byID := map[string]*ModelChoice{}
	upsert := func(id, label string, perModelEfforts []string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		label = strings.TrimSpace(label)
		if label == "" {
			label = id
		}
		m, exists := byID[id]
		if !exists {
			m = &ModelChoice{
				ID:       id,
				Label:    label,
				IconKind: inferIconKindWithFallback(id, label, fallbackIcon),
			}
			byID[id] = m
			order = append(order, id)
		} else if m.Label == m.ID && label != id {
			m.Label = label
		}
		if len(perModelEfforts) > 0 && len(m.Efforts) == 0 {
			for _, raw := range perModelEfforts {
				lvl := strings.ToLower(strings.TrimSpace(raw))
				if lvl == "" || lvl == "off" || lvl == "none" {
					continue
				}
				m.Efforts = append(m.Efforts, EffortOption{
					Level: lvl,
					Label: EffortDisplayLabel(lvl),
				})
			}
			if len(m.Efforts) > 1 {
				sort.SliceStable(m.Efforts, func(i, j int) bool {
					return effortRank(m.Efforts[i].Level) < effortRank(m.Efforts[j].Level)
				})
			}
		}
	}

	if res.Models != nil {
		for _, m := range res.Models.AvailableModels {
			upsert(m.ModelID, m.Name, m.Meta.ReasoningEfforts)
		}
	}
	for _, opt := range res.ConfigOptions {
		cat := strings.ToLower(strings.TrimSpace(opt.Category))
		id := strings.ToLower(strings.TrimSpace(opt.ID))
		if cat != "model" && id != "model" {
			continue
		}
		for _, item := range opt.allOptions() {
			val := firstNonEmpty(item.Value, item.ID)
			lbl := firstNonEmpty(item.Name, item.Label)
			upsert(val, lbl, nil)
		}
	}

	out := make([]ModelChoice, 0, len(order))
	for _, id := range order {
		m := byID[id]
		if len(m.Efforts) == 0 && len(sharedEfforts) > 0 {
			m.Efforts = append([]EffortOption(nil), sharedEfforts...)
			if m.DefaultEffort == "" && defaultEffort != "" {
				m.DefaultEffort = defaultEffort
			}
		}
		out = append(out, *m)
	}
	return out
}

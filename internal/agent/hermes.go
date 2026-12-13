package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const hermesYoloEnv = "HERMES_YOLO_MODE=1"

func buildHermesACPArgs(_ RunRequest) []string {
	// Pass --accept-hooks so unseen shell hooks in ~/.hermes/config.yaml do not
	// hang awaiting a TTY prompt inside headless ACP sessions.
	return []string{"acp", "--accept-hooks"}
}

func buildHermesACPEnv(req RunRequest) []string {
	if NormalizePermissionMode(ProviderHermes, req.Mode) == ModeHermesYolo {
		return []string{hermesYoloEnv}
	}
	return nil
}

func hermesACPModeID(req RunRequest) string {
	switch NormalizePermissionMode(ProviderHermes, req.Mode) {
	case ModeHermesDefault:
		return "default"
	case ModeHermesDontAsk, ModeHermesYolo:
		return "dont_ask"
	default: // ModeHermesAcceptEdits
		return "accept_edits"
	}
}

// startHermesACP runs Nous Research's Hermes Agent over its official Agent
// Client Protocol (`hermes acp`) JSON-RPC 2.0 stdio transport so MyCode streams
// responses, tool calls, plan updates, and interactive permission approvals.
func startHermesACP(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return startHermesACPWithPool(ctx, nil, binPath, req, onEvent)
}

func startHermesACPWithPool(ctx context.Context, pool *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return startHermesACPWithArgsAndPool(ctx, pool, binPath, buildHermesACPArgs(req), req, onEvent)
}

func startHermesACPWithArgs(
	ctx context.Context,
	binPath string,
	args []string,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	return startHermesACPWithArgsAndPool(ctx, nil, binPath, args, req, onEvent)
}

func startHermesACPWithArgsAndPool(
	ctx context.Context,
	pool *acpSessionPool,
	binPath string,
	args []string,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	return startACPWithPool(ctx, pool, binPath, acpConfig{
		Label:          "hermes acp",
		ProviderName:   "Hermes",
		Args:           args,
		ExtraEnv:       buildHermesACPEnv(req),
		ModeID:         hermesACPModeID(req),
		FormatToolCall: formatHermesToolCall,
	}, req, onEvent)
}

func formatHermesToolCall(name string, rawInput json.RawMessage) (string, string) {
	low := strings.ToLower(strings.TrimSpace(name))
	if len(rawInput) > 0 {
		var m map[string]any
		if json.Unmarshal(rawInput, &m) == nil {
			switch {
			case strings.Contains(low, "delegate_task"):
				if goal, ok := m["goal"].(string); ok && strings.TrimSpace(goal) != "" {
					return "subagent · " + truncateLine(goal, 54), truncateLine(string(rawInput), 260)
				}
				if tasks, ok := m["tasks"].([]any); ok && len(tasks) > 0 {
					return fmt.Sprintf("subagent · %d tasks", len(tasks)), truncateLine(string(rawInput), 260)
				}
			case low == "skill_view" || low == "skill_manage":
				for _, k := range []string{"name", "skill"} {
					if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
						return fmt.Sprintf("%s %s", name, truncateLine(v, 54)), truncateLine(string(rawInput), 260)
					}
				}
			case low == "memory":
				action, _ := m["action"].(string)
				target, _ := m["target"].(string)
				if strings.TrimSpace(action) != "" {
					lbl := "memory " + strings.TrimSpace(action)
					if strings.TrimSpace(target) != "" && target != "memory" {
						lbl += " (" + strings.TrimSpace(target) + ")"
					}
					return truncateLine(lbl, 64), truncateLine(string(rawInput), 260)
				}
			}
		}
	}
	return formatToolCall(name, rawInput)
}

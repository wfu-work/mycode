package agent

import (
	"context"
	"strings"
)

func buildAntigravityACPArgs(req RunRequest) []string {
	args := []string{"acp"}
	if NormalizePermissionMode(ProviderAntigravity, req.Mode) == ModeAgyBypass {
		args = append(args, "--dangerously-skip-permissions")
	}
	for _, dir := range req.AddDirs {
		if d := strings.TrimSpace(dir); d != "" {
			args = append(args, "--add-dir", d)
		}
	}
	return args
}

func antigravityACPModeID(req RunRequest) string {
	normMode := NormalizePermissionMode(ProviderAntigravity, req.Mode)
	if normMode == ModeAgyBypass {
		return ""
	}
	switch normMode {
	case ModeAgyPlan:
		return "plan"
	case ModeAgyAcceptEdits:
		return "accept-edits"
	default:
		return "auto"
	}
}

// startAntigravityACP runs Antigravity over its official Agent Client Protocol
// (`agy acp`) JSON-RPC 2.0 stdio transport instead of one-way headless `-p`.
// Using ACP gives MyCode a live bidirectional channel for `session/request_permission`
// so commands like `gh pr create` or `git push` surface MyCode's native ApprovalCard
// rather than stalling until the backend times out.
func startAntigravityACP(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return startAntigravityACPWithPool(ctx, nil, binPath, req, onEvent)
}

func startAntigravityACPWithPool(ctx context.Context, pool *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return startAntigravityACPWithArgsAndPool(ctx, pool, binPath, buildAntigravityACPArgs(req), req, onEvent)
}

func startAntigravityACPWithArgs(
	ctx context.Context,
	binPath string,
	args []string,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	return startAntigravityACPWithArgsAndPool(ctx, nil, binPath, args, req, onEvent)
}

func startAntigravityACPWithArgsAndPool(
	ctx context.Context,
	pool *acpSessionPool,
	binPath string,
	args []string,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	return startACPWithPool(ctx, pool, binPath, acpConfig{
		Label:          "agy acp",
		ProviderName:   "Antigravity",
		Args:           args,
		ModeID:         antigravityACPModeID(req),
		FormatToolCall: formatAgyToolCall,
		PreTurnHook: func(sessionID string) any {
			return maxAgyTranscriptStep(sessionID)
		},
		FallbackThinking: func(sessionID string, preState any) []string {
			if preStep, ok := preState.(int); ok {
				return readAgyThinkingSince(sessionID, preStep)
			}
			return nil
		},
	}, req, onEvent)
}

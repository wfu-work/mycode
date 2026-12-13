package agent

import (
	"context"
	"strings"
)

func buildKimiACPArgs(_ RunRequest) []string {
	return []string{"acp"}
}

func kimiACPModeID(req RunRequest) string {
	switch NormalizePermissionMode(ProviderKimi, req.Mode) {
	case ModeKimiDefault:
		return "default"
	case ModeKimiPlan:
		return "plan"
	case ModeKimiNeverAsk:
		// Kimi's ACP server uses "auto" for never-ask; MyCode keeps a distinct
		// PermissionMode ID so cross-provider ModeAuto never escalates silently.
		return "auto"
	default: // ModeKimiYolo
		return "yolo"
	}
}

func kimiInteractiveArgs(req RunRequest) []string {
	var args []string
	if req.SessionID != "" {
		args = append(args, "--session", req.SessionID)
	}
	if model := strings.TrimSpace(req.Model); model != "" {
		args = append(args, "--model", model)
	}
	for _, dir := range cleanUniqueDirs(req.AddDirs) {
		args = append(args, "--add-dir", dir)
	}
	switch NormalizePermissionMode(ProviderKimi, req.Mode) {
	case ModeKimiYolo:
		args = append(args, "--yolo")
	case ModeKimiNeverAsk:
		args = append(args, "--auto")
	case ModeKimiPlan:
		args = append(args, "--plan")
	}
	return args
}

// startKimiACP runs Moonshot AI's Kimi Code CLI over its official Agent Client
// Protocol (`kimi acp`) JSON-RPC 2.0 stdio transport.
func startKimiACP(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return startKimiACPWithPool(ctx, nil, binPath, req, onEvent)
}

func startKimiACPWithPool(ctx context.Context, pool *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return startKimiACPWithArgsAndPool(ctx, pool, binPath, buildKimiACPArgs(req), req, onEvent)
}

func startKimiACPWithArgs(
	ctx context.Context,
	binPath string,
	args []string,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	return startKimiACPWithArgsAndPool(ctx, nil, binPath, args, req, onEvent)
}

func startKimiACPWithArgsAndPool(
	ctx context.Context,
	pool *acpSessionPool,
	binPath string,
	args []string,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	return startACPWithPool(ctx, pool, binPath, acpConfig{
		Label:          "kimi acp",
		ProviderName:   "Kimi Code",
		Args:           args,
		ModeID:         kimiACPModeID(req),
		SendAddDirs:    true,
		FormatToolCall: formatToolCall,
	}, req, onEvent)
}

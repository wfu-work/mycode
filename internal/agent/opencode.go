package agent

import "context"

const openCodeAllowAllPermission = `{"*":"allow"}`

func buildOpenCodeACPArgs(_ RunRequest) []string {
	return []string{"acp"}
}

func buildOpenCodeACPEnv(req RunRequest) []string {
	if NormalizePermissionMode(ProviderOpenCode, req.Mode) == ModeOpenCodeAllowAll {
		return []string{"OPENCODE_PERMISSION=" + openCodeAllowAllPermission}
	}
	return nil
}

func openCodeACPModeID(req RunRequest) string {
	if NormalizePermissionMode(ProviderOpenCode, req.Mode) == ModeOpenCodePlan {
		return "plan"
	}
	return "build"
}

// startOpenCodeACP runs OpenCode over its official Agent Client Protocol
// (`opencode acp`) JSON-RPC 2.0 stdio transport so MyCode streams responses,
// tool calls, plan steps, and interactive permission approvals natively.
func startOpenCodeACP(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return startOpenCodeACPWithPool(ctx, nil, binPath, req, onEvent)
}

func startOpenCodeACPWithPool(ctx context.Context, pool *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return startOpenCodeACPWithArgsAndPool(ctx, pool, binPath, buildOpenCodeACPArgs(req), req, onEvent)
}

func startOpenCodeACPWithArgs(
	ctx context.Context,
	binPath string,
	args []string,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	return startOpenCodeACPWithArgsAndPool(ctx, nil, binPath, args, req, onEvent)
}

func startOpenCodeACPWithArgsAndPool(
	ctx context.Context,
	pool *acpSessionPool,
	binPath string,
	args []string,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	return startACPWithPool(ctx, pool, binPath, acpConfig{
		Label:          "opencode acp",
		ProviderName:   "OpenCode",
		Args:           args,
		ExtraEnv:       buildOpenCodeACPEnv(req),
		ModeID:         openCodeACPModeID(req),
		FormatToolCall: formatToolCall,
	}, req, onEvent)
}

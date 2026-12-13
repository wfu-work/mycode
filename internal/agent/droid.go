package agent

import (
	"context"
	"strings"
)

func buildDroidACPArgs(_ RunRequest) []string {
	return []string{"exec", "--output-format", "acp"}
}

func droidACPModeID(req RunRequest) string {
	switch NormalizePermissionMode(ProviderDroid, req.Mode) {
	case ModeDroidNormal:
		return "normal"
	case ModeDroidSpec:
		return "spec"
	case ModeDroidAutoLow:
		return "auto-low"
	case ModeDroidAutoHigh:
		return "auto-high"
	default: // ModeDroidAutoMedium
		return "auto-medium"
	}
}

// resolveDroidACPMode reconciles MyCode's desired Droid autonomy mode against the
// server's advertised ACP mode IDs so minor naming differences across Droid CLI
// releases (e.g. "normal" vs "default", "auto-medium" vs "medium") never abort
// a session with an unknown modeId error.
func resolveDroidACPMode(sessRes acpSessionResult, desired string) string {
	available := sessRes.availableModeIDs()
	if len(available) == 0 {
		return desired
	}
	candidates := droidModeAliases(desired)
	for _, want := range candidates {
		for _, avail := range available {
			if strings.EqualFold(avail, want) {
				return avail
			}
		}
	}
	// If the server explicitly advertised a mode catalog that doesn't include any
	// alias for desired, leave the server's active mode untouched rather than
	// failing session startup on an unrecognized modeId.
	return ""
}

func droidModeAliases(desired string) []string {
	switch strings.ToLower(strings.TrimSpace(desired)) {
	case "normal", "default", "off":
		return []string{"normal", "default", "off", "ask", "read-only"}
	case "spec", "plan":
		return []string{"spec", "plan", "use-spec"}
	case "auto-low", "low":
		return []string{"auto-low", "auto_low", "low"}
	case "auto-high", "high":
		return []string{"auto-high", "auto_high", "high", "yolo"}
	default: // auto-medium
		return []string{"auto-medium", "auto_medium", "medium"}
	}
}

func droidInteractiveArgs(req RunRequest) []string {
	var args []string
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		args = append(args, "--resume", sid)
	}
	if model := strings.TrimSpace(req.Model); model != "" {
		args = append(args, "--model", model)
	}
	if effort := strings.TrimSpace(req.Effort); effort != "" {
		args = append(args, "--reasoning-effort", effort)
	}
	switch NormalizePermissionMode(ProviderDroid, req.Mode) {
	case ModeDroidAutoLow:
		args = append(args, "--auto", "low")
	case ModeDroidAutoMedium:
		args = append(args, "--auto", "medium")
	case ModeDroidAutoHigh:
		args = append(args, "--auto", "high")
	case ModeDroidSpec:
		args = append(args, "--use-spec")
	}
	return args
}

// startDroidACP runs Factory AI's Droid CLI over its native Agent Client
// Protocol (`droid exec --output-format acp`) JSON-RPC 2.0 stdio transport.
func startDroidACP(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return startDroidACPWithPool(ctx, nil, binPath, req, onEvent)
}

func startDroidACPWithPool(ctx context.Context, pool *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return startDroidACPWithArgsAndPool(ctx, pool, binPath, buildDroidACPArgs(req), req, onEvent)
}

func startDroidACPWithArgs(
	ctx context.Context,
	binPath string,
	args []string,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	return startDroidACPWithArgsAndPool(ctx, nil, binPath, args, req, onEvent)
}

func startDroidACPWithArgsAndPool(
	ctx context.Context,
	pool *acpSessionPool,
	binPath string,
	args []string,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	return startACPWithPool(ctx, pool, binPath, acpConfig{
		Label:          "droid exec --output-format acp",
		ProviderName:   "Factory Droid",
		Args:           args,
		ModeID:         droidACPModeID(req),
		ResolveMode:    resolveDroidACPMode,
		FormatToolCall: formatToolCall,
	}, req, onEvent)
}

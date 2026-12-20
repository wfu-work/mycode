package plugin

// RuntimeKind distinguishes how a plugin is hosted by PluginHost.
type RuntimeKind string

const (
	RuntimeInProcess RuntimeKind = "in_process" // L0 first-party Go adapter or deterministic test double
	RuntimeWasm      RuntimeKind = "wasm"       // L1 wazero 32 MiB pure-Go sandbox
	RuntimeSidecar   RuntimeKind = "sidecar"    // L2 supervised out-of-process JSON-RPC 2.0 binary
	RuntimeACPSpec   RuntimeKind = "acp_spec"   // Zero-binary declarative ACP coding agent manifest
	RuntimeUIPatch   RuntimeKind = "ui_patch"   // Zero-binary declarative UI customization manifest
)

// ValidRuntime checks the wire names accepted by the plugin loader.
func ValidRuntime(runtime RuntimeKind) bool {
	switch runtime {
	case RuntimeInProcess, RuntimeWasm, RuntimeSidecar, RuntimeACPSpec, RuntimeUIPatch:
		return true
	default:
		return false
	}
}

// Permission enumerates explicit least-privilege host capabilities reviewed before installation.
type Permission string

const (
	// Domain extension points
	PermAgentProvider  Permission = "agent.provider"
	PermWorkspaceHook  Permission = "workspace.hook"
	PermComposerExt    Permission = "composer.ext"
	PermCommandPalette Permission = "command.palette"

	// Scoped workspace & session access
	PermWorkspaceRead  Permission = "workspace.read"
	PermWorkspaceWrite Permission = "workspace.write"
	PermSessionRead    Permission = "session.read"

	// General host infrastructure
	PermKVStorage     Permission = "kv.storage"
	PermHTTPOutbound  Permission = "net.http_outbound"
	PermCronTask      Permission = "task.cron"
	PermNotifySend    Permission = "notify.send"
	PermDeviceBridge  Permission = "device.bridge"
	PermScreenCapture Permission = "screen.capture"
	PermScreenInput   Permission = "screen.input"
	PermRemoteBridge  Permission = "remote.bridge"
	PermSSHRemote     Permission = "ssh.remote"

	// Native Arc SDUI extensions
	PermUISlot  Permission = "ui.slot"
	PermUIPatch Permission = "ui.patch"
	PermUITheme Permission = "ui.theme"
)

var validPermissions = map[Permission]bool{
	PermAgentProvider:  true,
	PermWorkspaceHook:  true,
	PermComposerExt:    true,
	PermCommandPalette: true,
	PermWorkspaceRead:  true,
	PermWorkspaceWrite: true,
	PermSessionRead:    true,
	PermKVStorage:      true,
	PermHTTPOutbound:   true,
	PermCronTask:       true,
	PermNotifySend:     true,
	PermDeviceBridge:   true,
	PermScreenCapture:  true,
	PermScreenInput:    true,
	PermRemoteBridge:   true,
	PermSSHRemote:      true,
	PermUISlot:         true,
	PermUIPatch:        true,
	PermUITheme:        true,
}

var highRiskPermissions = map[Permission]bool{
	PermAgentProvider:  true,
	PermWorkspaceHook:  true,
	PermWorkspaceWrite: true,
	PermHTTPOutbound:   true,
	PermDeviceBridge:   true,
	PermScreenCapture:  true,
	PermScreenInput:    true,
	PermRemoteBridge:   true,
	PermSSHRemote:      true,
}

// ValidPermission reports whether p is a recognized MyCode plugin permission.
func ValidPermission(p Permission) bool {
	return validPermissions[p]
}

// IsHighRiskPermission reports whether p should be highlighted during permission review.
func IsHighRiskPermission(p Permission) bool {
	return highRiskPermissions[p]
}

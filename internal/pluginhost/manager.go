// Package pluginhost orchestrates MyCode's four-tier plugin runtime
// (L0 In-Process, L1 Wasm/wazero, L2 cross-platform Sidecar, and declarative
// acp_spec/ui_patch packages) with Ed25519 verification, 30s upgrade
// auto-rollback, HostRole-aware activation, permission-gated callbacks,
// workspace hook execution, Arc SDUI brokering, and non-reentrant cron.
package pluginhost

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost/sidecar"
	"mycode/internal/pluginhost/signing"
	"mycode/internal/pluginhost/store"
	"mycode/internal/pluginhost/wasm"
)

const (
	// DefaultReadinessTimeout bounds upgrade startup verification before auto-rollback.
	DefaultReadinessTimeout = 30 * time.Second
	// DefaultHookTimeout bounds a single workspace.hook invocation.
	DefaultHookTimeout = 5 * time.Second
)

var (
	ErrUpgradeRolledBack  = errors.New("pluginhost: upgrade failed readiness check and was automatically rolled back")
	ErrNoPreviousVersion  = errors.New("pluginhost: no previous version available for rollback")
	ErrPluginNotRunning   = errors.New("pluginhost: plugin is not running")
	ErrPluginAlreadyExist = errors.New("pluginhost: plugin already installed; use Upgrade")
	ErrSignatureRequired  = errors.New("pluginhost: valid trusted Ed25519 signature required")
)

// DefaultDataDir returns the persistent plugin directory outside the read-only app bundle.
func DefaultDataDir() string {
	if env := strings.TrimSpace(os.Getenv("MYCODE_PLUGINS_DIR")); env != "" {
		return env
	}
	if dataDir, err := config.DataDir(); err == nil && strings.TrimSpace(dataDir) != "" {
		return filepath.Join(dataDir, "plugins")
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".mycode", "plugins")
	}
	return filepath.Join(os.TempDir(), "mycode-plugins")
}

// DefaultDBPath returns the default SQLite WAL plugin database path.
func DefaultDBPath() string {
	return filepath.Join(DefaultDataDir(), "plugins.db")
}

// ManagerConfig configures the unified PluginHost Manager.
type ManagerConfig struct {
	Store                plugin.Store
	DataDir              string
	Role                 plugin.HostRole
	SafeMode             bool
	TrustedKeys          []ed25519.PublicKey
	RequireSignature     bool
	ReadinessTimeout     time.Duration
	HookTimeout          time.Duration
	AllowPrivateHosts    bool
	DisableOSKeyring     bool // Force local file fallback instead of OS Keychain / DPAPI / Secret Service
	CatalogDirs          []string
	CatalogIndexURL      string       // Optional remote official/custom catalog.json URL
	HTTPClient           *http.Client // Optional HTTP client for remote catalog fetches & downloads
	WasmConfig           wasm.Config
	SidecarConfig        sidecar.Config
	SidecarCmdOverride   func(pl plugin.InstalledPlugin, entrypointPath string) (command string, args []string, env []string)
	WorkspaceProvider    func(ctx context.Context) (*plugin.WorkspaceSnapshot, error)
	SessionProvider      func(ctx context.Context, threadID string) (*plugin.SessionSnapshot, error)
	LiveSessionsProvider func(ctx context.Context) (*plugin.LiveSessionsSnapshot, error)
	RemoteBridgeProvider func(ctx context.Context) (*plugin.RemoteBridgeEndpoint, error)
	TaskDispatcher       func(ctx context.Context, req plugin.TaskDispatchRequest) (*plugin.TaskDispatchResult, error)
	OnNotify             func(pluginID, title, body string, tone sdui.Tone)
	OnUIDelta            func(pluginID string, delta sdui.NodeDelta)
	OnPluginsChanged     func()
	OnUIManifestChange   func(revision int64)
}

// InstallOptions controls permissions and initial activation during Install or Upgrade.
type InstallOptions struct {
	Source             string // "official" | "catalog" | "github" | "remote_url" | "local_file" | "dev"
	SourceURL          string // optional canonical remote origin URL (e.g. GitHub repo/release or download URL)
	GrantedPermissions []plugin.Permission
	HasGrantedOverride bool // set true on Upgrade to replace GrantedPermissions even with empty slice
	RequireSignature   bool // enforce trusted Ed25519 signature verification for this operation
	Enable             bool
	ConfigPlain        map[string]any
}

// Manager orchestrates L0, L1 Wasm, L2 Sidecar, acp_spec, and ui_patch plugins.
type Manager struct {
	cfg              ManagerConfig
	store            plugin.Store
	ownsStore        bool
	dataDir          string
	role             plugin.HostRole
	trustedKeys      []ed25519.PublicKey
	readinessTimeout time.Duration
	hookTimeout      time.Duration

	callbacks *hostCallbacks
	secrets   *secretBox
	wasm      *wasm.Engine
	sidecars  *sidecar.Supervisor
	cron      *CronScheduler

	persistMu    sync.Mutex // lock order: persistMu -> mu
	mu           sync.RWMutex
	installed    map[string]plugin.InstalledPlugin
	inProcess    map[string]*InProcessHandler
	logBuffers   map[string]*sidecar.LogBuffer
	uninstalling map[string]struct{}
	upgrading    map[string]struct{}
	closed       bool

	safeMode       atomic.Bool
	uiRevision     atomic.Int64
	notifyBatching atomic.Int32

	agentRegMu       sync.Mutex
	providerReg      *agent.ProviderRegistry
	registeredAgents map[string]registeredAgentEntry

	archiveCacheMu sync.RWMutex
	archiveCache   map[string]cachedArchiveEntry

	onUIDeltaMu sync.RWMutex
	onUIDelta   func(pluginID string, delta sdui.NodeDelta)

	httpClient atomic.Pointer[http.Client]
}

type cachedArchiveEntry struct {
	size        int64
	modUnixNano int64
	entry       plugin.CatalogEntry
}

// NewManager initializes the Wasm engine, Sidecar supervisor, CronScheduler, and store.
func NewManager(ctx context.Context, cfg ManagerConfig) (*Manager, error) {
	if strings.TrimSpace(cfg.DataDir) == "" {
		cfg.DataDir = DefaultDataDir()
	}
	if err := os.MkdirAll(filepath.Join(cfg.DataDir, "installed"), 0o755); err != nil {
		return nil, fmt.Errorf("pluginhost: create installed dir: %w", err)
	}

	var (
		st        = cfg.Store
		ownsStore bool
	)
	if st == nil {
		opened, err := store.Open(ctx, filepath.Join(cfg.DataDir, "plugins.db"))
		if err != nil {
			return nil, fmt.Errorf("pluginhost: open sqlite store: %w", err)
		}
		st = opened
		ownsStore = true
	}

	role := cfg.Role
	if role == "" {
		role = plugin.RoleDesktop
	}
	readiness := cfg.ReadinessTimeout
	if readiness <= 0 {
		readiness = DefaultReadinessTimeout
	}
	hookTimeout := cfg.HookTimeout
	if hookTimeout <= 0 {
		hookTimeout = DefaultHookTimeout
	}
	trusted := cfg.TrustedKeys
	if len(trusted) == 0 {
		trusted = signing.OfficialRootPublicKeys()
	}

	box, err := openSecretBoxWithOptions(cfg.DataDir, secretBoxOptions{
		DisableOSKeyring: cfg.DisableOSKeyring,
	})
	if err != nil {
		if ownsStore {
			_ = st.Close()
		}
		return nil, err
	}

	m := &Manager{
		cfg:              cfg,
		store:            st,
		ownsStore:        ownsStore,
		dataDir:          cfg.DataDir,
		role:             role,
		trustedKeys:      trusted,
		readinessTimeout: readiness,
		hookTimeout:      hookTimeout,
		secrets:          box,
		installed:        make(map[string]plugin.InstalledPlugin),
		inProcess:        make(map[string]*InProcessHandler),
		logBuffers:       make(map[string]*sidecar.LogBuffer),
		uninstalling:     make(map[string]struct{}),
		upgrading:        make(map[string]struct{}),
	}
	m.safeMode.Store(cfg.SafeMode)
	m.callbacks = &hostCallbacks{mgr: m}

	wasmCfg := cfg.WasmConfig
	if wasmCfg.Callbacks == nil {
		wasmCfg.Callbacks = m.callbacks
	}
	if !wasmCfg.AllowPrivateHosts {
		wasmCfg.AllowPrivateHosts = cfg.AllowPrivateHosts
	}
	if wasmCfg.CacheDir == "" {
		wasmCfg.CacheDir = filepath.Join(cfg.DataDir, "wasm-cache")
	}
	origWasmLog := wasmCfg.OnLog
	wasmCfg.OnLog = func(pluginID, level, msg string) {
		m.appendLog(pluginID, level, msg)
		if origWasmLog != nil {
			origWasmLog(pluginID, level, msg)
		}
	}
	eng, err := wasm.NewEngine(ctx, wasmCfg)
	if err != nil {
		if ownsStore {
			_ = st.Close()
		}
		return nil, fmt.Errorf("pluginhost: init wasm engine: %w", err)
	}
	m.wasm = eng

	scCfg := cfg.SidecarConfig
	if scCfg.Callbacks == nil {
		scCfg.Callbacks = m.callbacks
	}
	if scCfg.ReadinessTimeout <= 0 {
		scCfg.ReadinessTimeout = readiness
	}
	origStateChange := scCfg.OnStateChange
	scCfg.OnStateChange = func(pluginID string, state plugin.PluginState, lastErr string) {
		m.onRuntimeStateChange(pluginID, state, lastErr)
		if origStateChange != nil {
			origStateChange(pluginID, state, lastErr)
		}
	}
	origUIDelta := scCfg.OnUIDelta
	if origUIDelta == nil {
		origUIDelta = cfg.OnUIDelta
	}
	scCfg.OnUIDelta = func(pluginID string, delta sdui.NodeDelta) {
		m.onUIDeltaMu.RLock()
		fn := m.onUIDelta
		m.onUIDeltaMu.RUnlock()
		if fn != nil {
			fn(pluginID, delta)
			return
		}
		if origUIDelta != nil {
			origUIDelta(pluginID, delta)
		}
	}
	m.sidecars = sidecar.NewSupervisor(scCfg)

	m.cron = NewCronScheduler(m.runPluginCron, func(pluginID, level, msg string) {
		m.appendLog(pluginID, level, msg)
	})
	if cfg.HTTPClient != nil {
		m.httpClient.Store(cfg.HTTPClient)
	}
	return m, nil
}

// Role returns this Manager's HostRole (desktop, headless_serve, or background_worker).
func (m *Manager) Role() plugin.HostRole {
	return m.role
}

// SetOnUIDelta registers or replaces the live handler receiving unsolicited
// sidecar ui_delta notifications (e.g. live frames or streaming updates).
func (m *Manager) SetOnUIDelta(fn func(pluginID string, delta sdui.NodeDelta)) {
	if m == nil {
		return
	}
	m.onUIDeltaMu.Lock()
	m.onUIDelta = fn
	m.onUIDeltaMu.Unlock()
}

// SetHostEnvTransform configures the host environment transformer applied to
// newly spawned L2 Sidecar processes (used to propagate proxy settings).
func (m *Manager) SetHostEnvTransform(fn func([]string) []string) {
	if m == nil || m.sidecars == nil {
		return
	}
	m.sidecars.SetHostEnvTransform(fn)
}

// SetHTTPClient updates the HTTP client used for remote plugin catalog fetches
// and archive downloads (e.g. to apply MyCode's custom proxy settings).
func (m *Manager) SetHTTPClient(client *http.Client) {
	if m == nil {
		return
	}
	m.httpClient.Store(client)
}

// SafeMode reports whether Safe Mode is currently active.
func (m *Manager) SafeMode() bool {
	return m.safeMode.Load()
}

// SetSafeMode toggles Safe Mode at runtime, stopping or resuming external plugins immediately.
func (m *Manager) SetSafeMode(ctx context.Context, enabled bool) error {
	prev := m.safeMode.Swap(enabled)
	if prev == enabled {
		return nil
	}
	if enabled {
		m.cron.Stop()
		_ = m.sidecars.StopAll(ctx)
		m.mu.RLock()
		ids := make([]string, 0, len(m.installed))
		for id, pl := range m.installed {
			if pl.Manifest.Runtime == plugin.RuntimeWasm {
				ids = append(ids, id)
			}
		}
		m.mu.RUnlock()
		for _, id := range ids {
			_ = m.wasm.UnloadPlugin(ctx, id)
		}
		m.notifyChanged(true)
		return nil
	}
	return m.Reload(ctx)
}

// HostCallbacks returns the permission-gated HostCallbacks wired to this Manager.
func (m *Manager) HostCallbacks() plugin.HostCallbacks {
	return m.callbacks
}

// SecretCustodyBackend reports which master-key custody backend protects
// plugin secrets at rest ("env", "macos-keychain", "windows-dpapi",
// "linux-secret-service", "isolated-file-fallback", or "file-fallback").
func (m *Manager) SecretCustodyBackend() string {
	if m == nil || m.secrets == nil {
		return "none"
	}
	return m.secrets.Backend()
}

// SidecarProcess returns the supervised *sidecar.Process for pluginID, if registered.
func (m *Manager) SidecarProcess(pluginID string) (*sidecar.Process, bool) {
	return m.sidecars.Get(pluginID)
}

// Start loads persisted plugins from storage and activates those applicable to HostRole.
func (m *Manager) Start(ctx context.Context) error {
	m.cleanupStaleRemoteStaging()
	list, err := m.store.ListPlugins(ctx)
	if err != nil {
		return fmt.Errorf("pluginhost: list persisted plugins: %w", err)
	}
	m.mu.Lock()
	for _, pl := range list {
		if _, isInProc := m.inProcess[pl.ID]; isInProc {
			continue
		}
		m.installed[pl.ID] = cloneInstalled(pl)
		m.ensureLogBufLocked(pl.ID)
	}
	m.mu.Unlock()

	if !m.SafeMode() {
		m.notifyBatching.Add(1)
		for _, pl := range list {
			if !pl.Enabled || !m.shouldActivateForRole(pl) {
				continue
			}
			if err := m.startRuntime(ctx, pl); err != nil {
				m.appendLog(pl.ID, "error", "startup failed: "+err.Error())
				m.persistState(ctx, pl.ID, plugin.StateError, err.Error())
			}
		}
		if m.allowsCron() {
			m.cron.Start(ctx)
		}
		m.notifyBatching.Add(-1)
	}
	m.notifyChanged(true)
	return nil
}

// Reload reconciles live runtimes against plugins.db (used when another process such as
// Desktop installs/updates a plugin while BackgroundWorker or HeadlessServe is running).
func (m *Manager) Reload(ctx context.Context) error {
	list, err := m.store.ListPlugins(ctx)
	if err != nil {
		return fmt.Errorf("pluginhost: reload plugins: %w", err)
	}
	diskByID := make(map[string]plugin.InstalledPlugin, len(list))
	for _, pl := range list {
		diskByID[pl.ID] = pl
	}

	m.mu.RLock()
	existing := make(map[string]plugin.InstalledPlugin, len(m.installed))
	for id, pl := range m.installed {
		if _, isInProc := m.inProcess[id]; isInProc {
			continue
		}
		existing[id] = cloneInstalled(pl)
	}
	m.mu.RUnlock()

	m.notifyBatching.Add(1)
	// Stop removed or disabled plugins.
	for id, prev := range existing {
		next, exists := diskByID[id]
		if !exists || !next.Enabled || m.SafeMode() || !m.shouldActivateForRole(next) {
			_ = m.stopRuntime(ctx, prev)
			if !exists {
				m.mu.Lock()
				delete(m.installed, id)
				m.mu.Unlock()
			}
		}
	}

	// Update cache and start/restart enabled plugins whose digest or state changed.
	for _, next := range list {
		if _, isInProc := m.inProcess[next.ID]; isInProc {
			continue
		}
		prev, had := existing[next.ID]
		m.mu.Lock()
		m.installed[next.ID] = cloneInstalled(next)
		m.ensureLogBufLocked(next.ID)
		m.mu.Unlock()

		if m.SafeMode() || !next.Enabled || !m.shouldActivateForRole(next) {
			continue
		}
		needRestart := !had || !prev.Enabled || prev.ArchiveDigest != next.ArchiveDigest || prev.CurrentVersion != next.CurrentVersion
		if needRestart {
			if had {
				_ = m.stopRuntime(ctx, prev)
			}
			if err := m.startRuntime(ctx, next); err != nil {
				m.appendLog(next.ID, "error", "reload startup failed: "+err.Error())
				m.persistState(ctx, next.ID, plugin.StateError, err.Error())
			}
		} else {
			m.updateRuntimePolicy(next)
		}
	}

	if !m.SafeMode() && m.allowsCron() {
		m.cron.Start(ctx)
	}
	m.notifyBatching.Add(-1)
	m.notifyChanged(true)
	return nil
}

// Close stops cron schedules, gracefully drains all sidecars, closes Wasm, and closes owned store.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	m.mu.Unlock()

	m.clearRegisteredAgents()
	m.cron.Stop()
	var firstErr error
	if err := m.sidecars.StopAll(ctx); err != nil && firstErr == nil {
		firstErr = err
	}
	if err := m.wasm.Close(ctx); err != nil && firstErr == nil {
		firstErr = err
	}
	if m.ownsStore && m.store != nil {
		m.persistMu.Lock()
		if err := m.store.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		m.persistMu.Unlock()
	}
	return firstErr
}

// Get returns a snapshot copy of an installed plugin enriched with live runtime metrics.
func (m *Manager) Get(ctx context.Context, pluginID string) (*plugin.InstalledPlugin, error) {
	pl, err := m.getInstalledCached(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	m.enrichLiveMetrics(pl)
	return pl, nil
}

// List returns all installed plugins sorted deterministically by ID with live metrics.
func (m *Manager) List(_ context.Context) ([]plugin.InstalledPlugin, error) {
	m.mu.RLock()
	out := make([]plugin.InstalledPlugin, 0, len(m.installed))
	for _, pl := range m.installed {
		cp := cloneInstalled(pl)
		out = append(out, cp)
	}
	m.mu.RUnlock()

	for i := range out {
		m.enrichLiveMetrics(&out[i])
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Logs returns up to limit recent ring-buffered log entries for pluginID.
func (m *Manager) Logs(pluginID string, limit int) []plugin.LogEntry {
	var out []plugin.LogEntry
	m.mu.RLock()
	buf := m.logBuffers[pluginID]
	m.mu.RUnlock()
	if buf != nil {
		out = append(out, buf.Entries(limit)...)
	}
	if proc, ok := m.sidecars.Get(pluginID); ok {
		out = append(out, proc.Logs(limit)...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Timestamp.Before(out[j].Timestamp)
	})
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// Package pluginhost orchestrates MyCode's four-tier plugin runtime
// (L0 In-Process, L1 Wasm/wazero, L2 cross-platform Sidecar, and declarative
// acp_spec/ui_patch packages) with Ed25519 verification, 30s upgrade
// auto-rollback, HostRole-aware activation, permission-gated callbacks,
// workspace hook execution, Arc SDUI brokering, and non-reentrant cron.
package pluginhost

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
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
	RemoteBridgeProvider func(ctx context.Context) (*plugin.RemoteBridgeEndpoint, error)
	OnNotify             func(pluginID, title, body string, tone sdui.Tone)
	OnUIDelta            func(pluginID string, delta sdui.NodeDelta)
	OnPluginsChanged     func()
	OnUIManifestChange   func(revision int64)
}

// InstallOptions controls permissions and initial activation during Install or Upgrade.
type InstallOptions struct {
	Source             string // "official" | "catalog" | "local_file" | "dev"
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
	closed       bool

	safeMode   atomic.Bool
	uiRevision atomic.Int64

	agentRegMu       sync.Mutex
	providerReg      *agent.ProviderRegistry
	registeredAgents map[string]registeredAgentEntry

	archiveCacheMu sync.RWMutex
	archiveCache   map[string]cachedArchiveEntry

	onUIDeltaMu sync.RWMutex
	onUIDelta   func(pluginID string, delta sdui.NodeDelta)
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
		if err := m.store.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// InstallFromFile opens a local .mcpkg archive file and installs it.
func (m *Manager) InstallFromFile(ctx context.Context, archivePath string, opts InstallOptions) (*plugin.InstalledPlugin, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, fmt.Errorf("pluginhost: open archive %q: %w", archivePath, err)
	}
	defer f.Close()
	if opts.Source == "" {
		opts.Source = "local_file"
	}
	return m.InstallFromArchive(ctx, f, opts)
}

// InstallFromArchive verifies and extracts a .mcpkg archive, persists metadata, and optionally activates it.
func (m *Manager) InstallFromArchive(ctx context.Context, r io.Reader, opts InstallOptions) (*plugin.InstalledPlugin, error) {
	meta, verified, extractDir, err := m.extractAndVerifyArchive(r, opts.RequireSignature)
	if err != nil {
		return nil, err
	}
	pluginID := meta.Manifest.ID

	m.mu.RLock()
	_, exists := m.installed[pluginID]
	m.mu.RUnlock()
	if exists {
		return nil, fmt.Errorf("%w: %s", ErrPluginAlreadyExist, pluginID)
	}

	now := time.Now().UTC()
	if err := m.store.SaveSnapshot(ctx, plugin.VersionSnapshot{
		PluginID:      pluginID,
		Version:       meta.Manifest.Version,
		ArchiveDigest: meta.ArchiveSHA256,
		ExtractDir:    extractDir,
		Manifest:      meta.Manifest,
		Verified:      verified,
		CreatedAt:     now,
	}); err != nil {
		return nil, err
	}

	source := opts.Source
	if source == "" {
		if verified {
			source = "official"
		} else {
			source = "local_file"
		}
	}
	granted := opts.GrantedPermissions
	if granted == nil && len(meta.Manifest.Permissions) > 0 && !opts.HasGrantedOverride {
		granted = append([]plugin.Permission(nil), meta.Manifest.Permissions...)
	}
	cfgPlain, encSecrets, err := m.splitAndEncryptConfig(pluginID, meta.Manifest.ConfigSchema, opts.ConfigPlain, "")
	if err != nil {
		return nil, fmt.Errorf("pluginhost: encrypt secrets for %q: %w", pluginID, err)
	}
	installed := plugin.InstalledPlugin{
		ID:                 pluginID,
		Enabled:            opts.Enable,
		Verified:           verified,
		Source:             source,
		CurrentVersion:     meta.Manifest.Version,
		ArchiveDigest:      meta.ArchiveSHA256,
		ExtractDir:         extractDir,
		Manifest:           meta.Manifest,
		ConfigPlain:        cfgPlain,
		EncryptedSecrets:   encSecrets,
		GrantedPermissions: append([]plugin.Permission(nil), granted...),
		State:              plugin.StateDisabled,
		InstalledAt:        now,
		UpdatedAt:          now,
	}

	if err := m.store.UpsertPlugin(ctx, &installed); err != nil {
		return nil, fmt.Errorf("pluginhost: persist installed plugin %q: %w", pluginID, err)
	}

	m.mu.Lock()
	m.installed[pluginID] = cloneInstalled(installed)
	m.ensureLogBufLocked(pluginID)
	m.mu.Unlock()

	if opts.Enable && !m.SafeMode() && m.shouldActivateForRole(installed) {
		if err := m.startRuntime(ctx, installed); err != nil {
			m.persistState(ctx, pluginID, plugin.StateError, err.Error())
			return nil, fmt.Errorf("pluginhost: start installed plugin %q: %w", pluginID, err)
		}
		if cur, err := m.Get(ctx, pluginID); err == nil {
			installed = *cur
		}
	}

	m.notifyChanged(true)
	cp := cloneInstalled(installed)
	return &cp, nil
}

// Upgrade installs a new .mcpkg version for pluginID, runs a readiness check bounded by
// ReadinessTimeout (default 30s), and automatically rolls back to PreviousVersion on failure.
func (m *Manager) Upgrade(ctx context.Context, pluginID string, r io.Reader, opts InstallOptions) (*plugin.InstalledPlugin, error) {
	prev, err := m.Get(ctx, pluginID)
	if err != nil {
		return nil, err
	}

	// Ensure previous version snapshot exists before mutating anything.
	prevExtractDir := prev.ExtractDir
	if prevExtractDir == "" {
		prevExtractDir = m.extractDirFor(pluginID, prev.ArchiveDigest)
	}
	if err := m.store.SaveSnapshot(ctx, plugin.VersionSnapshot{
		PluginID:      pluginID,
		Version:       prev.CurrentVersion,
		ArchiveDigest: prev.ArchiveDigest,
		ExtractDir:    prevExtractDir,
		Manifest:      prev.Manifest,
		Verified:      prev.Verified,
		CreatedAt:     prev.UpdatedAt,
	}); err != nil {
		return nil, fmt.Errorf("pluginhost: snapshot previous version: %w", err)
	}

	meta, verified, extractDir, err := m.extractAndVerifyArchive(r, opts.RequireSignature)
	if err != nil {
		return nil, err
	}
	if meta.Manifest.ID != pluginID {
		return nil, fmt.Errorf("pluginhost: upgrade archive plugin id %q does not match %q", meta.Manifest.ID, pluginID)
	}

	now := time.Now().UTC()
	if err := m.store.SaveSnapshot(ctx, plugin.VersionSnapshot{
		PluginID:      pluginID,
		Version:       meta.Manifest.Version,
		ArchiveDigest: meta.ArchiveSHA256,
		ExtractDir:    extractDir,
		Manifest:      meta.Manifest,
		Verified:      verified,
		CreatedAt:     now,
	}); err != nil {
		return nil, fmt.Errorf("pluginhost: snapshot new version: %w", err)
	}

	_ = m.stopRuntime(ctx, *prev)

	candidate := cloneInstalled(*prev)
	candidate.PreviousVersion = prev.CurrentVersion
	candidate.CurrentVersion = meta.Manifest.Version
	candidate.ArchiveDigest = meta.ArchiveSHA256
	candidate.ExtractDir = extractDir
	candidate.Manifest = meta.Manifest
	candidate.Verified = verified
	candidate.UpdatedAt = now
	if opts.Source != "" {
		candidate.Source = opts.Source
	}
	if opts.HasGrantedOverride || len(opts.GrantedPermissions) > 0 {
		candidate.GrantedPermissions = append([]plugin.Permission(nil), opts.GrantedPermissions...)
	}
	if opts.ConfigPlain != nil {
		cfgPlain, encSecrets, err := m.splitAndEncryptConfig(pluginID, meta.Manifest.ConfigSchema, opts.ConfigPlain, prev.EncryptedSecrets)
		if err != nil {
			return nil, fmt.Errorf("pluginhost: encrypt secrets for %q: %w", pluginID, err)
		}
		candidate.ConfigPlain = cfgPlain
		candidate.EncryptedSecrets = encSecrets
	}

	// Verify readiness eagerly (even for lazy sidecars) during upgrade so broken releases auto-rollback.
	if candidate.Enabled && !m.SafeMode() {
		rctx, cancel := context.WithTimeout(ctx, m.readinessTimeout)
		startErr := m.startRuntimeEager(rctx, candidate)
		cancel()
		if startErr != nil {
			m.appendLog(pluginID, "error", fmt.Sprintf("upgrade to %s failed readiness: %v; rolling back to %s", candidate.CurrentVersion, startErr, prev.CurrentVersion))
			_ = m.stopRuntime(ctx, candidate)
			// Restore previous version immediately.
			restored := cloneInstalled(*prev)
			restored.UpdatedAt = time.Now().UTC()
			restored.Metrics.LastError = "upgrade failed and rolled back: " + startErr.Error()
			_ = m.store.UpsertPlugin(ctx, &restored)
			m.mu.Lock()
			m.installed[pluginID] = cloneInstalled(restored)
			m.mu.Unlock()
			if restored.Enabled && m.shouldActivateForRole(restored) {
				_ = m.startRuntime(ctx, restored)
			}
			m.notifyChanged(true)
			return nil, fmt.Errorf("%w: %v", ErrUpgradeRolledBack, startErr)
		}
		candidate.State = plugin.StateRunning
	}

	if err := m.store.UpsertPlugin(ctx, &candidate); err != nil {
		return nil, fmt.Errorf("pluginhost: persist upgraded plugin %q: %w", pluginID, err)
	}
	m.mu.Lock()
	m.installed[pluginID] = cloneInstalled(candidate)
	m.mu.Unlock()
	m.notifyChanged(true)
	cp := cloneInstalled(candidate)
	return &cp, nil
}

// Rollback reverts pluginID to its stored PreviousVersion snapshot.
func (m *Manager) Rollback(ctx context.Context, pluginID string) (*plugin.InstalledPlugin, error) {
	cur, err := m.Get(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cur.PreviousVersion) == "" {
		return nil, fmt.Errorf("%w: %s", ErrNoPreviousVersion, pluginID)
	}
	snap, err := m.store.GetSnapshot(ctx, pluginID, cur.PreviousVersion)
	if err != nil {
		return nil, fmt.Errorf("pluginhost: load previous snapshot %s@%s: %w", pluginID, cur.PreviousVersion, err)
	}

	_ = m.stopRuntime(ctx, *cur)

	rolled := cloneInstalled(*cur)
	rolled.CurrentVersion = snap.Version
	rolled.PreviousVersion = ""
	rolled.ArchiveDigest = snap.ArchiveDigest
	rolled.ExtractDir = snap.ExtractDir
	rolled.Manifest = snap.Manifest
	rolled.Verified = snap.Verified
	rolled.UpdatedAt = time.Now().UTC()
	rolled.State = plugin.StateDisabled

	if err := m.store.UpsertPlugin(ctx, &rolled); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.installed[pluginID] = cloneInstalled(rolled)
	m.mu.Unlock()

	if rolled.Enabled && !m.SafeMode() && m.shouldActivateForRole(rolled) {
		if err := m.startRuntime(ctx, rolled); err != nil {
			m.persistState(ctx, pluginID, plugin.StateError, err.Error())
			return nil, err
		}
		if updated, err := m.Get(ctx, pluginID); err == nil {
			rolled = *updated
		}
	}

	m.notifyChanged(true)
	cp := cloneInstalled(rolled)
	return &cp, nil
}

// SetEnabled enables or disables an installed plugin dynamically.
func (m *Manager) SetEnabled(ctx context.Context, pluginID string, enabled bool) error {
	pl, err := m.Get(ctx, pluginID)
	if err != nil {
		return err
	}
	if pl.Enabled == enabled {
		return nil
	}
	pl.Enabled = enabled
	pl.UpdatedAt = time.Now().UTC()
	if !enabled {
		_ = m.stopRuntime(ctx, *pl)
		pl.State = plugin.StateDisabled
	}

	if err := m.store.UpsertPlugin(ctx, pl); err != nil {
		return err
	}
	m.mu.Lock()
	m.installed[pluginID] = cloneInstalled(*pl)
	m.mu.Unlock()

	if enabled && !m.SafeMode() && m.shouldActivateForRole(*pl) {
		if err := m.startRuntime(ctx, *pl); err != nil {
			m.persistState(ctx, pluginID, plugin.StateError, err.Error())
			return err
		}
	}
	m.notifyChanged(true)
	return nil
}

// UpdateConfig persists new config values (encrypting secret schema fields into EncryptedSecrets)
// and propagates merged runtime config to active runtimes.
func (m *Manager) UpdateConfig(ctx context.Context, pluginID string, cfgPlain map[string]any) error {
	pl, err := m.Get(ctx, pluginID)
	if err != nil {
		return err
	}
	plainOnly, encSecrets, err := m.splitAndEncryptConfig(pluginID, pl.Manifest.ConfigSchema, cfgPlain, pl.EncryptedSecrets)
	if err != nil {
		return err
	}
	pl.ConfigPlain = plainOnly
	pl.EncryptedSecrets = encSecrets
	pl.UpdatedAt = time.Now().UTC()
	if err := m.store.UpsertPlugin(ctx, pl); err != nil {
		return err
	}
	m.mu.Lock()
	m.installed[pluginID] = cloneInstalled(*pl)
	m.mu.Unlock()
	m.updateRuntimePolicy(*pl)
	m.notifyChanged(true)
	return nil
}

// ToggleUI enables or disables a specific UI "slot" or "patch" contributed by pluginID.
func (m *Manager) ToggleUI(ctx context.Context, pluginID, kind, targetID string, enabled bool) error {
	pl, err := m.Get(ctx, pluginID)
	if err != nil {
		return err
	}
	switch kind {
	case "patch":
		pl.DisabledPatchIDs = toggleStringDisabled(pl.DisabledPatchIDs, targetID, enabled)
	case "slot":
		sid := sdui.SlotID(targetID)
		if enabled {
			pl.DisabledSlotIDs = slices.DeleteFunc(pl.DisabledSlotIDs, func(x sdui.SlotID) bool { return x == sid })
		} else if !slices.Contains(pl.DisabledSlotIDs, sid) {
			pl.DisabledSlotIDs = append(pl.DisabledSlotIDs, sid)
		}
	default:
		return fmt.Errorf("%w: unknown ui toggle kind %q (want slot or patch)", plugin.ErrInvalidInput, kind)
	}
	pl.UpdatedAt = time.Now().UTC()
	if err := m.store.UpsertPlugin(ctx, pl); err != nil {
		return err
	}
	m.mu.Lock()
	m.installed[pluginID] = cloneInstalled(*pl)
	m.mu.Unlock()
	m.notifyChanged(true)
	return nil
}

// Uninstall stops and deletes pluginID, its snapshots, extracted files, and optionally its KV store.
func (m *Manager) Uninstall(ctx context.Context, pluginID string, purgeKV bool) error {
	m.persistMu.Lock()
	m.mu.Lock()
	pl, ok := m.installed[pluginID]
	if !ok {
		m.mu.Unlock()
		m.persistMu.Unlock()
		return plugin.ErrNotFound
	}
	m.uninstalling[pluginID] = struct{}{}
	m.mu.Unlock()
	m.persistMu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.uninstalling, pluginID)
		m.mu.Unlock()
	}()

	_ = m.stopRuntime(ctx, pl)

	m.persistMu.Lock()
	if err := m.store.DeletePlugin(ctx, pluginID); err != nil {
		m.persistMu.Unlock()
		return err
	}
	_ = m.store.DeleteSnapshotsByPlugin(ctx, pluginID)
	if purgeKV {
		_ = m.store.KVDeleteByPlugin(ctx, pluginID)
	}
	m.mu.Lock()
	delete(m.installed, pluginID)
	delete(m.inProcess, pluginID)
	delete(m.logBuffers, pluginID)
	m.mu.Unlock()
	m.persistMu.Unlock()

	_ = os.RemoveAll(filepath.Join(m.dataDir, "installed", pluginID))
	m.notifyChanged(true)
	return nil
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

// EvaluateHooks runs all enabled workspace.hook plugins registered for req.Stage across L0/L1/L2.
func (m *Manager) EvaluateHooks(ctx context.Context, req plugin.HookRequest) (*plugin.HookDecision, error) {
	agg := &plugin.HookDecision{Allow: true}
	if m.SafeMode() {
		return agg, nil
	}

	m.mu.RLock()
	candidates := make([]plugin.InstalledPlugin, 0)
	for _, pl := range m.installed {
		if !pl.Enabled || (pl.State != plugin.StateRunning && pl.State != plugin.StateSleeping) {
			continue
		}
		if !hasPermission(&pl, plugin.PermWorkspaceHook) {
			continue
		}
		if !m.pluginHandlesHookStage(&pl, req.Stage) {
			continue
		}
		candidates = append(candidates, cloneInstalled(pl))
	}
	m.mu.RUnlock()

	sort.Slice(candidates, func(i, j int) bool { return candidates[i].ID < candidates[j].ID })

	curReq := req
	for _, pl := range candidates {
		hctx, cancel := context.WithTimeout(ctx, m.hookTimeout)
		dec, err := m.invokeOneHook(hctx, &pl, curReq)
		cancel()
		if err != nil {
			m.appendLog(pl.ID, "error", fmt.Sprintf("hook %s failed: %v", req.Stage, err))
			if pl.Manifest.FailClosed {
				return &plugin.HookDecision{
					Allow:       false,
					BlockCode:   "HOOK_FAIL_CLOSED",
					BlockReason: fmt.Sprintf("security hook %s failed closed: %v", pl.ID, err),
				}, nil
			}
			continue
		}
		if dec == nil {
			continue
		}
		if len(dec.Annotations) > 0 {
			agg.Annotations = append(agg.Annotations, dec.Annotations...)
		}
		if len(dec.Meta) > 0 {
			if agg.Meta == nil {
				agg.Meta = make(map[string]any, len(dec.Meta))
			}
			for k, v := range dec.Meta {
				agg.Meta[k] = v
			}
		}
		if dec.MutatedPrompt != "" {
			curReq.Prompt = dec.MutatedPrompt
			agg.MutatedPrompt = dec.MutatedPrompt
		}
		if !dec.Allow {
			agg.Allow = false
			agg.BlockCode = dec.BlockCode
			agg.BlockReason = dec.BlockReason
			return agg, nil
		}
	}
	return agg, nil
}

// InspectArchiveFile validates a local .mcpkg archive and reports its manifest, digest, and trust status.
// Immutable archive verification results are memoized by (path, size, mtime) so repeated catalog
// reads avoid re-decompressing and re-hashing unchanged .mcpkg bundles while still verifying
// every new or modified archive on disk.
func (m *Manager) InspectArchiveFile(localPath string) (*plugin.CatalogEntry, error) {
	cleanPath := filepath.Clean(localPath)
	st, err := os.Stat(cleanPath)
	if err != nil {
		return nil, err
	}
	size := st.Size()
	modNano := st.ModTime().UnixNano()

	m.archiveCacheMu.RLock()
	cached, ok := m.archiveCache[cleanPath]
	m.archiveCacheMu.RUnlock()
	if ok && cached.size == size && cached.modUnixNano == modNano {
		cp := cached.entry
		cp.LocalPath = localPath
		if inst, err := m.Get(context.Background(), cp.Manifest.ID); err == nil {
			cp.Installed = true
			cp.InstalledVer = inst.CurrentVersion
		}
		return &cp, nil
	}

	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	meta, err := signing.InspectArchive(f)
	if err != nil {
		return nil, err
	}
	verified := signing.VerifyArchive(meta, m.trustedKeys...) == nil
	base := plugin.CatalogEntry{
		Manifest:      meta.Manifest,
		Source:        "local",
		LocalPath:     cleanPath,
		ArchiveSHA256: meta.ArchiveSHA256,
		SizeBytes:     size,
		Verified:      verified,
	}
	m.archiveCacheMu.Lock()
	if m.archiveCache == nil {
		m.archiveCache = make(map[string]cachedArchiveEntry)
	}
	m.archiveCache[cleanPath] = cachedArchiveEntry{
		size:        size,
		modUnixNano: modNano,
		entry:       base,
	}
	m.archiveCacheMu.Unlock()

	entry := base
	entry.LocalPath = localPath
	if inst, err := m.Get(context.Background(), meta.Manifest.ID); err == nil {
		entry.Installed = true
		entry.InstalledVer = inst.CurrentVersion
	}
	return &entry, nil
}

func (m *Manager) invokeOneHook(ctx context.Context, pl *plugin.InstalledPlugin, req plugin.HookRequest) (*plugin.HookDecision, error) {
	if h := m.getInProcess(pl.ID); h != nil {
		if h.EvaluateHook == nil {
			return &plugin.HookDecision{Allow: true}, nil
		}
		return h.EvaluateHook(ctx, req)
	}
	switch pl.Manifest.Runtime {
	case plugin.RuntimeWasm:
		return m.wasm.EvaluateHook(ctx, pl.ID, req)
	case plugin.RuntimeSidecar:
		proc, ok := m.sidecars.Get(pl.ID)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrPluginNotRunning, pl.ID)
		}
		return proc.EvaluateHook(ctx, req)
	default:
		return &plugin.HookDecision{Allow: true}, nil
	}
}

func (m *Manager) pluginHandlesHookStage(pl *plugin.InstalledPlugin, stage plugin.HookStage) bool {
	if h := m.getInProcess(pl.ID); h != nil && len(h.HookStages) > 0 {
		return slices.Contains(h.HookStages, stage)
	}
	if len(pl.Manifest.Hooks) == 0 {
		return true
	}
	return slices.Contains(pl.Manifest.Hooks, stage)
}

func (m *Manager) extractAndVerifyArchive(r io.Reader, requireSignature bool) (*signing.ArchiveMetadata, bool, string, error) {
	data, err := io.ReadAll(io.LimitReader(r, signing.MaxArchiveBytes+1))
	if err != nil {
		return nil, false, "", fmt.Errorf("pluginhost: read archive: %w", err)
	}
	if int64(len(data)) > signing.MaxArchiveBytes {
		return nil, false, "", signing.ErrArchiveTooLarge
	}

	tmpDir, err := os.MkdirTemp(filepath.Join(m.dataDir, "installed"), ".stage-*")
	if err != nil {
		return nil, false, "", fmt.Errorf("pluginhost: create staging dir: %w", err)
	}
	meta, err := signing.ExtractArchive(bytes.NewReader(data), tmpDir)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, false, "", err
	}

	verified := signing.VerifyArchive(meta, m.trustedKeys...) == nil
	if (m.cfg.RequireSignature || requireSignature) && !verified {
		_ = os.RemoveAll(tmpDir)
		return nil, false, "", ErrSignatureRequired
	}

	finalDir := m.extractDirFor(meta.Manifest.ID, meta.ArchiveSHA256)
	if err := os.MkdirAll(filepath.Dir(finalDir), 0o755); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, false, "", err
	}
	_ = os.RemoveAll(finalDir)
	if err := os.Rename(tmpDir, finalDir); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, false, "", fmt.Errorf("pluginhost: finalize extract dir: %w", err)
	}
	meta.ExtractDir = finalDir
	if ep := strings.TrimSpace(meta.Manifest.Entrypoint); ep != "" {
		meta.EntrypointPath = filepath.Join(finalDir, filepath.FromSlash(path.Clean(ep)))
	}
	return meta, verified, finalDir, nil
}

func (m *Manager) extractDirFor(pluginID, digest string) string {
	short := digest
	if len(short) > 16 {
		short = short[:16]
	}
	if short == "" {
		short = "current"
	}
	return filepath.Join(m.dataDir, "installed", pluginID, "sha256-"+short)
}

func (m *Manager) shouldActivateForRole(pl plugin.InstalledPlugin) bool {
	switch m.role {
	case plugin.RoleBackgroundWorker:
		return hasPermission(&pl, plugin.PermAgentProvider) || hasPermission(&pl, plugin.PermWorkspaceHook)
	case plugin.RoleHeadlessServe:
		if pl.Manifest.Runtime == plugin.RuntimeUIPatch {
			return false
		}
		return hasPermission(&pl, plugin.PermAgentProvider) ||
			hasPermission(&pl, plugin.PermWorkspaceHook) ||
			hasPermission(&pl, plugin.PermCronTask) ||
			hasPermission(&pl, plugin.PermNotifySend)
	default:
		return true
	}
}

func (m *Manager) allowsCron() bool {
	return m.role != plugin.RoleBackgroundWorker
}

func (m *Manager) allowsUI() bool {
	return m.role == plugin.RoleDesktop
}

func (m *Manager) startRuntime(ctx context.Context, pl plugin.InstalledPlugin) error {
	lazy := pl.Manifest.LazyActivation || m.role == plugin.RoleBackgroundWorker
	return m.startRuntimeMode(ctx, pl, lazy)
}

func (m *Manager) startRuntimeEager(ctx context.Context, pl plugin.InstalledPlugin) error {
	return m.startRuntimeMode(ctx, pl, false)
}

func (m *Manager) startRuntimeMode(ctx context.Context, pl plugin.InstalledPlugin, lazy bool) error {
	if h := m.getInProcess(pl.ID); h != nil {
		if h.Health != nil {
			if err := h.Health(ctx); err != nil {
				return err
			}
		}
		m.persistState(ctx, pl.ID, plugin.StateRunning, "")
		return m.registerPluginCron(pl)
	}

	switch pl.Manifest.Runtime {
	case plugin.RuntimeUIPatch, plugin.RuntimeACPSpec:
		m.persistState(ctx, pl.ID, plugin.StateRunning, "")
		return nil

	case plugin.RuntimeWasm:
		epPath := m.resolveEntrypointPath(pl)
		wasmBytes, err := os.ReadFile(epPath)
		if err != nil {
			return fmt.Errorf("read wasm entrypoint %q: %w", epPath, err)
		}
		if err := m.wasm.LoadPlugin(ctx, wasm.PluginSpec{
			PluginID:           pl.ID,
			WasmBytes:          wasmBytes,
			GrantedPermissions: pl.GrantedPermissions,
			AllowedHosts:       pl.Manifest.AllowedHosts,
			ConfigPlain:        m.runtimeConfig(pl),
		}); err != nil {
			return err
		}
		m.persistState(ctx, pl.ID, plugin.StateRunning, "")
		return m.registerPluginCron(pl)

	case plugin.RuntimeSidecar:
		epPath := m.resolveEntrypointPath(pl)
		cmdStr := epPath
		var args, env []string
		if m.cfg.SidecarCmdOverride != nil {
			cmdStr, args, env = m.cfg.SidecarCmdOverride(pl, epPath)
		} else if runtime.GOOS != "windows" {
			_ = os.Chmod(epPath, 0o755)
		}
		var allowedEnv []string
		if hasPermission(&pl, plugin.PermDeviceBridge) {
			allowedEnv = []string{"ANDROID_HOME", "ANDROID_SDK_ROOT", "ANDROID_AVD_HOME", "DEVELOPER_DIR"}
		}
		spec := sidecar.ProcessSpec{
			PluginID:           pl.ID,
			Command:            cmdStr,
			Args:               args,
			Env:                env,
			InheritHostEnv:     hasPermission(&pl, plugin.PermAgentProvider),
			AllowedEnv:         allowedEnv,
			WorkDir:            pl.ExtractDir,
			Manifest:           pl.Manifest,
			GrantedPermissions: pl.GrantedPermissions,
			ConfigPlain:        m.runtimeConfig(pl),
			LazyActivation:     lazy,
		}
		if lazy {
			m.sidecars.RegisterLazy(ctx, spec)
			m.persistState(ctx, pl.ID, plugin.StateSleeping, "")
			return m.registerPluginCron(pl)
		}
		if _, err := m.sidecars.Start(ctx, spec); err != nil {
			return err
		}
		m.persistState(ctx, pl.ID, plugin.StateRunning, "")
		return m.registerPluginCron(pl)

	default:
		return fmt.Errorf("pluginhost: unsupported runtime %q", pl.Manifest.Runtime)
	}
}

func (m *Manager) stopRuntime(ctx context.Context, pl plugin.InstalledPlugin) error {
	m.cron.UnregisterPlugin(pl.ID)
	switch pl.Manifest.Runtime {
	case plugin.RuntimeWasm:
		return m.wasm.UnloadPlugin(ctx, pl.ID)
	case plugin.RuntimeSidecar:
		return m.sidecars.Stop(ctx, pl.ID)
	default:
		return nil
	}
}

func (m *Manager) updateRuntimePolicy(pl plugin.InstalledPlugin) {
	rtCfg := m.runtimeConfig(pl)
	switch pl.Manifest.Runtime {
	case plugin.RuntimeWasm:
		m.wasm.UpdatePluginPolicy(pl.ID, pl.GrantedPermissions, pl.Manifest.AllowedHosts, rtCfg)
	case plugin.RuntimeSidecar:
		m.sidecars.UpdatePolicy(pl.ID, pl.GrantedPermissions, rtCfg)
	}
}

func (m *Manager) registerPluginCron(pl plugin.InstalledPlugin) error {
	if !m.allowsCron() || !hasPermission(&pl, plugin.PermCronTask) || len(pl.Manifest.CronTasks) == 0 {
		return nil
	}
	return m.cron.RegisterPlugin(pl.ID, pl.Manifest.CronTasks)
}

func (m *Manager) runPluginCron(ctx context.Context, pluginID, taskName string) error {
	if m.SafeMode() {
		return nil
	}
	pl, err := m.getActivePlugin(pluginID)
	if err != nil {
		return err
	}
	if !hasPermission(pl, plugin.PermCronTask) {
		return fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermCronTask)
	}
	if h := m.getInProcess(pluginID); h != nil {
		if h.RunCron == nil {
			return nil
		}
		return h.RunCron(ctx, taskName)
	}
	switch pl.Manifest.Runtime {
	case plugin.RuntimeWasm:
		return m.wasm.RunCron(ctx, pluginID, taskName)
	case plugin.RuntimeSidecar:
		proc, ok := m.sidecars.Get(pluginID)
		if !ok {
			return ErrPluginNotRunning
		}
		return proc.RunCron(ctx, taskName)
	default:
		return nil
	}
}

func (m *Manager) resolveEntrypointPath(pl plugin.InstalledPlugin) string {
	dir := pl.ExtractDir
	if dir == "" {
		dir = m.extractDirFor(pl.ID, pl.ArchiveDigest)
	}
	return filepath.Join(dir, filepath.FromSlash(path.Clean(pl.Manifest.Entrypoint)))
}

func (m *Manager) onRuntimeStateChange(pluginID string, state plugin.PluginState, lastErr string) {
	m.persistState(context.Background(), pluginID, state, lastErr)
	m.notifyChanged(true)
}

func (m *Manager) persistState(ctx context.Context, pluginID string, state plugin.PluginState, lastErr string) {
	m.persistMu.Lock()
	defer m.persistMu.Unlock()

	m.mu.Lock()
	if _, removing := m.uninstalling[pluginID]; removing {
		m.mu.Unlock()
		return
	}
	pl, ok := m.installed[pluginID]
	if !ok {
		m.mu.Unlock()
		return
	}
	pl.State = state
	if lastErr != "" || state == plugin.StateRunning {
		pl.Metrics.LastError = lastErr
	}
	pl.Metrics.SampledAt = time.Now().UTC()
	pl.UpdatedAt = time.Now().UTC()
	m.installed[pluginID] = pl
	cp := cloneInstalled(pl)
	m.mu.Unlock()

	if !m.closed && m.store != nil {
		_ = m.store.UpsertPlugin(ctx, &cp)
	}
}

func (m *Manager) getInstalledCached(ctx context.Context, pluginID string) (*plugin.InstalledPlugin, error) {
	m.mu.RLock()
	pl, ok := m.installed[pluginID]
	m.mu.RUnlock()
	if ok {
		cp := cloneInstalled(pl)
		return &cp, nil
	}
	loaded, err := m.store.GetPlugin(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	cp := cloneInstalled(*loaded)
	return &cp, nil
}

func (m *Manager) getActivePlugin(pluginID string) (*plugin.InstalledPlugin, error) {
	if m.SafeMode() {
		return nil, ErrPluginNotRunning
	}
	m.mu.RLock()
	pl, ok := m.installed[pluginID]
	m.mu.RUnlock()
	if !ok {
		return nil, plugin.ErrNotFound
	}
	if !pl.Enabled || (pl.State != plugin.StateRunning && pl.State != plugin.StateSleeping) {
		return nil, fmt.Errorf("%w: %s (state=%s)", ErrPluginNotRunning, pluginID, pl.State)
	}
	cp := cloneInstalled(pl)
	return &cp, nil
}

func (m *Manager) getInProcess(pluginID string) *InProcessHandler {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.inProcess[pluginID]
}

func (m *Manager) enrichLiveMetrics(pl *plugin.InstalledPlugin) {
	if pl == nil {
		return
	}
	if proc, ok := m.sidecars.Get(pl.ID); ok {
		pl.State = proc.State()
		pl.Metrics = proc.Metrics()
	}
}

func (m *Manager) ensureLogBufLocked(pluginID string) {
	if _, ok := m.logBuffers[pluginID]; !ok {
		m.logBuffers[pluginID] = sidecar.NewLogBuffer(sidecar.MaxLogLines)
	}
}

func (m *Manager) appendLog(pluginID, level, msg string) {
	m.mu.Lock()
	m.ensureLogBufLocked(pluginID)
	buf := m.logBuffers[pluginID]
	m.mu.Unlock()
	buf.Append(level, msg)
}

func (m *Manager) bumpUIRevision() {
	rev := m.uiRevision.Add(1)
	if m.cfg.OnUIManifestChange != nil {
		go m.cfg.OnUIManifestChange(rev)
	}
}

func (m *Manager) notifyChanged(uiChanged bool) {
	m.syncAgentProviders()
	if uiChanged {
		m.bumpUIRevision()
	}
	if m.cfg.OnPluginsChanged != nil {
		go m.cfg.OnPluginsChanged()
	}
}

func cloneInstalled(pl plugin.InstalledPlugin) plugin.InstalledPlugin {
	cp := pl
	cp.ConfigPlain = copyMap(pl.ConfigPlain)
	cp.GrantedPermissions = append([]plugin.Permission(nil), pl.GrantedPermissions...)
	cp.DisabledPatchIDs = append([]string(nil), pl.DisabledPatchIDs...)
	cp.DisabledSlotIDs = append([]sdui.SlotID(nil), pl.DisabledSlotIDs...)
	return cp
}

func copyMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func toggleStringDisabled(disabled []string, target string, enabled bool) []string {
	if enabled {
		return slices.DeleteFunc(disabled, func(s string) bool { return s == target })
	}
	if !slices.Contains(disabled, target) {
		disabled = append(disabled, target)
	}
	return disabled
}

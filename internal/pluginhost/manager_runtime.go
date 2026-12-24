package pluginhost

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost/sidecar"
	"mycode/internal/pluginhost/wasm"
)

// EvaluateHooks runs all enabled workspace.hook plugins registered for req.Stage across L0/L1/L2.
func (m *Manager) EvaluateHooks(ctx context.Context, req plugin.HookRequest) (*plugin.HookDecision, error) {
	agg := &plugin.HookDecision{Allow: true}
	if m.SafeMode() {
		return agg, nil
	}

	m.mu.RLock()
	candidates := make([]plugin.InstalledPlugin, 0)
	for _, pl := range m.installed {
		if !pl.Enabled || !isActivatableState(pl.State) {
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
			hasPermission(&pl, plugin.PermNotifySend) ||
			hasPermission(&pl, plugin.PermDeviceBridge)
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
			allowedEnv = append(allowedEnv, "ANDROID_HOME", "ANDROID_SDK_ROOT", "ANDROID_AVD_HOME", "DEVELOPER_DIR")
		}
		if hasPermission(&pl, plugin.PermSSHRemote) {
			allowedEnv = append(allowedEnv, "SSH_AUTH_SOCK", "SSH_ASKPASS", "SSH_ASKPASS_REQUIRE", "MYCODE_HOME", "MYCODE_DEV")
		}
		spec := sidecar.ProcessSpec{
			PluginID:           pl.ID,
			Command:            cmdStr,
			Args:               args,
			Env:                env,
			InheritHostEnv:     hasPermission(&pl, plugin.PermAgentProvider) && pl.ID != UniversalPluginID,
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
	if m.notifyBatching.Load() > 0 {
		return
	}
	m.notifyChanged(true)
}

func (m *Manager) persistState(ctx context.Context, pluginID string, state plugin.PluginState, lastErr string) {
	m.persistMu.Lock()
	defer m.persistMu.Unlock()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	if _, removing := m.uninstalling[pluginID]; removing {
		m.mu.Unlock()
		return
	}
	if _, upgrading := m.upgrading[pluginID]; upgrading {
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

	if m.store != nil {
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

func isActivatableState(st plugin.PluginState) bool {
	return st == plugin.StateRunning || st == plugin.StateSleeping || st == plugin.StateStarting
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
	if !pl.Enabled || !isActivatableState(pl.State) {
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

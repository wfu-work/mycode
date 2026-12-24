package pluginhost

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost/signing"
)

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
	if err := m.checkPushSettings(&plugin.InstalledPlugin{ID: pluginID, Manifest: meta.Manifest}, opts.ConfigPlain); err != nil {
		return nil, err
	}
	cfgPlain, encSecrets, err := m.splitAndEncryptConfig(pluginID, meta.Manifest.ConfigSchema, opts.ConfigPlain, "", nil)
	if err != nil {
		return nil, fmt.Errorf("pluginhost: encrypt secrets for %q: %w", pluginID, err)
	}
	installed := plugin.InstalledPlugin{
		ID:                 pluginID,
		Enabled:            opts.Enable,
		Verified:           verified,
		Source:             source,
		SourceURL:          strings.TrimSpace(opts.SourceURL),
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

	if opts.ConfigPlain != nil {
		current := cloneInstalled(*prev)
		current.Manifest = meta.Manifest
		if err := m.checkPushSettings(&current, opts.ConfigPlain); err != nil {
			return nil, err
		}
	}

	// Suppress async onRuntimeStateChange callbacks while swapping binaries so
	// state events from stopping the old sidecar or starting the new one can
	// never overwrite plugins.db or m.installed with the stale previous version.
	m.mu.Lock()
	if m.upgrading == nil {
		m.upgrading = make(map[string]struct{})
	}
	m.upgrading[pluginID] = struct{}{}
	m.mu.Unlock()
	upgradeCommitted := false
	defer func() {
		if !upgradeCommitted {
			m.mu.Lock()
			delete(m.upgrading, pluginID)
			m.mu.Unlock()
		}
	}()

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
	if su := strings.TrimSpace(opts.SourceURL); su != "" {
		candidate.SourceURL = su
	}
	if opts.HasGrantedOverride || len(opts.GrantedPermissions) > 0 {
		candidate.GrantedPermissions = append([]plugin.Permission(nil), opts.GrantedPermissions...)
	}
	if opts.ConfigPlain != nil {
		cfgPlain, encSecrets, err := m.splitAndEncryptConfig(pluginID, meta.Manifest.ConfigSchema, opts.ConfigPlain, prev.EncryptedSecrets, prev.ConfigPlain)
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
			// Restore previous version immediately under persistMu -> mu.
			restored := cloneInstalled(*prev)
			restored.UpdatedAt = time.Now().UTC()
			restored.Metrics.LastError = "upgrade failed and rolled back: " + startErr.Error()
			m.persistMu.Lock()
			m.mu.Lock()
			m.installed[pluginID] = cloneInstalled(restored)
			delete(m.upgrading, pluginID)
			m.mu.Unlock()
			_ = m.store.UpsertPlugin(ctx, &restored)
			m.persistMu.Unlock()
			upgradeCommitted = true
			if restored.Enabled && m.shouldActivateForRole(restored) {
				_ = m.startRuntime(ctx, restored)
			}
			m.notifyChanged(true)
			return nil, fmt.Errorf("%w: %v", ErrUpgradeRolledBack, startErr)
		}
		candidate.State = plugin.StateRunning
	}

	m.persistMu.Lock()
	m.mu.Lock()
	m.installed[pluginID] = cloneInstalled(candidate)
	delete(m.upgrading, pluginID)
	m.mu.Unlock()
	upsertErr := m.store.UpsertPlugin(ctx, &candidate)
	m.persistMu.Unlock()
	upgradeCommitted = true
	if upsertErr != nil {
		return nil, fmt.Errorf("pluginhost: persist upgraded plugin %q: %w", pluginID, upsertErr)
	}
	m.clearCachedDynamicPatches(ctx, pluginID)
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

	m.mu.Lock()
	if m.upgrading == nil {
		m.upgrading = make(map[string]struct{})
	}
	m.upgrading[pluginID] = struct{}{}
	m.mu.Unlock()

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

	m.persistMu.Lock()
	m.mu.Lock()
	m.installed[pluginID] = cloneInstalled(rolled)
	delete(m.upgrading, pluginID)
	m.mu.Unlock()
	upsertErr := m.store.UpsertPlugin(ctx, &rolled)
	m.persistMu.Unlock()
	if upsertErr != nil {
		return nil, upsertErr
	}
	m.clearCachedDynamicPatches(ctx, pluginID)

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
		m.clearCachedDynamicPatches(ctx, pluginID)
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
	if err := m.checkPushSettings(pl, cfgPlain); err != nil {
		return err
	}
	plainOnly, encSecrets, err := m.splitAndEncryptConfig(pluginID, pl.Manifest.ConfigSchema, cfgPlain, pl.EncryptedSecrets, pl.ConfigPlain)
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
	m.clearCachedDynamicPatches(ctx, pluginID)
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
	} else {
		m.clearCachedDynamicPatches(ctx, pluginID)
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

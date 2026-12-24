package pluginhost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost/signing"
)

const maxCatalogIndexBytes int64 = 4 << 20

var (
	ErrCatalogEntryNotFound  = errors.New("pluginhost: catalog entry not found")
	ErrArchiveDigestMismatch = errors.New("pluginhost: downloaded archive sha256 mismatch")
)

// CatalogIndex is the signed/checksummed JSON index format served by MyCode's
// official GitHub Releases plugin pipeline (catalog.json).
type CatalogIndex struct {
	SchemaVersion int                   `json:"schema_version"`
	GeneratedAt   string                `json:"generated_at"`
	Plugins       []plugin.CatalogEntry `json:"plugins"`
}

var defaultCatalogHTTPClient = &http.Client{Timeout: 15 * time.Second}

func (m *Manager) catalogHTTPClient() *http.Client {
	if m != nil {
		if c := m.httpClient.Load(); c != nil {
			return c
		}
		if m.cfg.HTTPClient != nil {
			return m.cfg.HTTPClient
		}
	}
	return defaultCatalogHTTPClient
}

// DefaultCatalogDirs returns existing local directories scanned for bundled
// official .mcpkg archives: MYCODE_PLUGINS_CATALOG_DIR override, packaged app
// bundle Resources/catalog, binary-adjacent catalog/, and dev ./build/catalog.
func DefaultCatalogDirs() []string {
	var candidates []string
	if envDir := strings.TrimSpace(os.Getenv("MYCODE_PLUGINS_CATALOG_DIR")); envDir != "" {
		candidates = append(candidates, envDir)
	}
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "..", "Resources", "catalog"),
			filepath.Join(exeDir, "catalog"),
		)
	}
	if cwd, err := os.Getwd(); err == nil && strings.TrimSpace(cwd) != "" {
		candidates = append(candidates,
			filepath.Join(cwd, "build", "catalog"),
			filepath.Join(cwd, "dist", "catalog"),
		)
	}
	seen := make(map[string]bool, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, raw := range candidates {
		clean := filepath.Clean(raw)
		if seen[clean] {
			continue
		}
		st, err := os.Stat(clean)
		if err != nil || !st.IsDir() {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}

// ListCatalog merges local .mcpkg files from CatalogDirs / <DataDir>/catalog
// with entries from the configured remote CatalogIndexURL (when set and reachable).
func (m *Manager) ListCatalog(ctx context.Context) ([]plugin.CatalogEntry, error) {
	dirs := append([]string(nil), m.cfg.CatalogDirs...)
	dirs = append(dirs, filepath.Join(m.dataDir, "catalog"))

	var archivePaths []string
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, de := range entries {
			if de.IsDir() || !strings.HasSuffix(strings.ToLower(de.Name()), ".mcpkg") {
				continue
			}
			archivePaths = append(archivePaths, filepath.Join(dir, de.Name()))
		}
	}

	inspected := make([]*plugin.CatalogEntry, len(archivePaths))
	if len(archivePaths) > 1 {
		workers := min(len(archivePaths), max(2, min(runtime.NumCPU(), 6)))
		jobs := make(chan int, len(archivePaths))
		for i := range archivePaths {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for idx := range jobs {
					if ctx.Err() != nil {
						return
					}
					if item, err := m.InspectArchiveFile(archivePaths[idx]); err == nil {
						inspected[idx] = item
					}
				}
			}()
		}
		wg.Wait()
	} else if len(archivePaths) == 1 {
		if item, err := m.InspectArchiveFile(archivePaths[0]); err == nil {
			inspected[0] = item
		}
	}

	seen := map[string]bool{}
	out := make([]plugin.CatalogEntry, 0, len(inspected))
	for _, item := range inspected {
		if item == nil || seen[item.Manifest.ID] {
			continue
		}
		seen[item.Manifest.ID] = true
		out = append(out, *item)
	}

	if idxURL := strings.TrimSpace(m.cfg.CatalogIndexURL); idxURL != "" {
		if remoteEntries, err := m.fetchRemoteCatalog(ctx, idxURL); err == nil {
			for _, item := range remoteEntries {
				if item.Manifest.ID == "" || seen[item.Manifest.ID] {
					continue
				}
				seen[item.Manifest.ID] = true
				out = append(out, item)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		ai := out[i].Manifest.Agent != nil
		aj := out[j].Manifest.Agent != nil
		if ai != aj {
			return !ai // Surface desktop utility plugins ahead of coding agent adapters.
		}
		if ai && aj && out[i].Manifest.Agent.SortOrder != out[j].Manifest.Agent.SortOrder {
			return out[i].Manifest.Agent.SortOrder < out[j].Manifest.Agent.SortOrder
		}
		return out[i].Manifest.ID < out[j].Manifest.ID
	})
	return out, nil
}

func (m *Manager) fetchRemoteCatalog(ctx context.Context, indexURL string) ([]plugin.CatalogEntry, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, indexURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := m.catalogHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("pluginhost: catalog index HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogIndexBytes))
	if err != nil {
		return nil, err
	}
	var idx CatalogIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("pluginhost: decode catalog index: %w", err)
	}
	out := make([]plugin.CatalogEntry, 0, len(idx.Plugins))
	for _, entry := range idx.Plugins {
		if err := plugin.ValidateManifest(entry.Manifest); err != nil {
			continue
		}
		if !catalogEntryMatchesPlatform(entry, runtime.GOOS, runtime.GOARCH) {
			continue
		}
		entry.Verified = signing.VerifyManifest(entry.Manifest, m.trustedKeys...) == nil
		if entry.Source == "" {
			entry.Source = "official"
		}
		if inst, err := m.Get(ctx, entry.Manifest.ID); err == nil {
			entry.Installed = true
			entry.InstalledVer = inst.CurrentVersion
		}
		out = append(out, entry)
	}
	return out, nil
}

func catalogEntryMatchesPlatform(entry plugin.CatalogEntry, goos, goarch string) bool {
	if osTag := strings.ToLower(strings.TrimSpace(entry.OS)); osTag != "" && osTag != goos {
		return false
	}
	if archTag := strings.ToLower(strings.TrimSpace(entry.Arch)); archTag != "" && archTag != goarch {
		return false
	}
	if entry.OS == "" && entry.Arch == "" && entry.Manifest.Runtime == plugin.RuntimeSidecar {
		name := strings.TrimSpace(entry.ArchiveFilename)
		if name == "" && strings.TrimSpace(entry.DownloadURL) != "" {
			if idx := strings.LastIndex(entry.DownloadURL, "/"); idx >= 0 {
				name = entry.DownloadURL[idx+1:]
			} else {
				name = entry.DownloadURL
			}
		}
		if osTag, archTag, ok := parseArchivePlatform(name); ok {
			return osTag == goos && archTag == goarch
		}
	}
	return true
}

func parseArchivePlatform(archiveName string) (goos, goarch string, ok bool) {
	lower := strings.ToLower(strings.TrimSpace(archiveName))
	if !strings.HasSuffix(lower, ".mcpkg") {
		return "", "", false
	}
	stem := strings.TrimSuffix(lower, ".mcpkg")
	parts := strings.Split(stem, "-")
	if len(parts) < 3 {
		return "", "", false
	}
	candOS := parts[len(parts)-2]
	candArch := parts[len(parts)-1]
	switch candOS {
	case "darwin", "linux", "windows":
	default:
		return "", "", false
	}
	switch candArch {
	case "amd64", "arm64":
	default:
		return "", "", false
	}
	return candOS, candArch, true
}

// InstallFromCatalog locates pluginID in the merged local/remote catalog,
// verifies SHA-256 checksum on remote downloads, and installs via InstallFromArchive.
func (m *Manager) InstallFromCatalog(ctx context.Context, pluginID string, opts InstallOptions) (*plugin.InstalledPlugin, error) {
	entries, err := m.ListCatalog(ctx)
	if err != nil {
		return nil, err
	}
	var target *plugin.CatalogEntry
	for i := range entries {
		if entries[i].Manifest.ID == pluginID {
			target = &entries[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("%w: %s", ErrCatalogEntryNotFound, pluginID)
	}
	if opts.Source == "" {
		opts.Source = target.Source
	}
	if target.LocalPath != "" {
		return m.InstallFromFile(ctx, target.LocalPath, opts)
	}
	if strings.TrimSpace(target.DownloadURL) == "" {
		return nil, fmt.Errorf("%w: %s has neither local_path nor download_url", ErrCatalogEntryNotFound, pluginID)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.DownloadURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := m.catalogHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("pluginhost: download %s: %w", pluginID, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("pluginhost: download %s HTTP %d", pluginID, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, signing.MaxArchiveBytes+1))
	if err != nil {
		return nil, fmt.Errorf("pluginhost: read download %s: %w", pluginID, err)
	}
	if int64(len(data)) > signing.MaxArchiveBytes {
		return nil, signing.ErrArchiveTooLarge
	}
	if expected := strings.ToLower(strings.TrimSpace(target.ArchiveSHA256)); expected != "" {
		sum := sha256.Sum256(data)
		actual := hex.EncodeToString(sum[:])
		if actual != expected {
			return nil, fmt.Errorf("%w: expected %s got %s", ErrArchiveDigestMismatch, expected, actual)
		}
	}
	return m.InstallFromArchive(ctx, bytes.NewReader(data), opts)
}

// EnsureBundledPlugin installs a local bundled official plugin once if it has not
// yet been installed or previously bootstrapped (so user uninstalls are respected).
// It reports whether a new installation was performed.
func (m *Manager) EnsureBundledPlugin(ctx context.Context, pluginID string) (bool, error) {
	if m == nil || m.SafeMode() || strings.TrimSpace(pluginID) == "" {
		return false, nil
	}
	if _, err := m.Get(ctx, pluginID); err == nil {
		return false, nil
	}
	markerPath := filepath.Join(m.dataDir, "bootstrapped_bundled.json")
	seen := map[string]bool{}
	if raw, err := os.ReadFile(markerPath); err == nil {
		_ = json.Unmarshal(raw, &seen)
	}
	if seen[pluginID] {
		return false, nil
	}
	entries, err := m.ListCatalog(ctx)
	if err != nil {
		return false, err
	}
	var target *plugin.CatalogEntry
	for i := range entries {
		if entries[i].Manifest.ID == pluginID && entries[i].LocalPath != "" {
			target = &entries[i]
			break
		}
	}
	if target == nil {
		return false, nil
	}
	if _, err := m.InstallFromFile(ctx, target.LocalPath, InstallOptions{
		// This provider handles API credentials and executes approved commands.
		// A catalog in an untrusted working directory cannot authorize it.
		RequireSignature:   pluginID == UniversalPluginID,
		Source:             "official",
		GrantedPermissions: target.Manifest.Permissions,
		HasGrantedOverride: true,
		Enable:             true,
	}); err != nil {
		if errors.Is(err, ErrPluginAlreadyExist) {
			return false, nil
		}
		return false, err
	}
	seen[pluginID] = true
	if raw, err := json.MarshalIndent(seen, "", "  "); err == nil {
		_ = os.WriteFile(markerPath, raw, 0o600)
	}
	return true, nil
}

// UpgradeOfficialBundledPlugins automatically upgrades already-installed official
// plugins when a cryptographically verified newer bundled .mcpkg exists in local
// CatalogDirs and introduces no newly added high-risk permissions.
func (m *Manager) UpgradeOfficialBundledPlugins(ctx context.Context) (int, error) {
	if m == nil || m.SafeMode() {
		return 0, nil
	}
	entries, err := m.ListCatalog(ctx)
	if err != nil {
		return 0, err
	}
	upgraded := 0
	for _, entry := range entries {
		if entry.LocalPath == "" || !entry.Verified || !entry.Installed {
			continue
		}
		inst, err := m.Get(ctx, entry.Manifest.ID)
		if err != nil {
			continue
		}
		if !inst.Verified && inst.Source != "official" {
			continue
		}
		if CompareSemver(entry.Manifest.Version, inst.CurrentVersion) <= 0 {
			continue
		}
		grantedSet := make(map[plugin.Permission]bool, len(inst.GrantedPermissions))
		for _, p := range inst.GrantedPermissions {
			grantedSet[p] = true
		}
		escalatesHighRisk := false
		merged := append([]plugin.Permission(nil), inst.GrantedPermissions...)
		for _, p := range entry.Manifest.Permissions {
			if grantedSet[p] {
				continue
			}
			if plugin.IsHighRiskPermission(p) {
				escalatesHighRisk = true
				break
			}
			grantedSet[p] = true
			merged = append(merged, p)
		}
		if escalatesHighRisk {
			continue
		}
		f, err := os.Open(entry.LocalPath)
		if err != nil {
			continue
		}
		_, upgErr := m.Upgrade(ctx, inst.ID, f, InstallOptions{
			Source:             "official",
			GrantedPermissions: merged,
			HasGrantedOverride: true,
			RequireSignature:   true,
		})
		_ = f.Close()
		if upgErr != nil {
			m.appendLog(inst.ID, "warn", fmt.Sprintf("bundled auto-upgrade to %s skipped: %v", entry.Manifest.Version, upgErr))
			continue
		}
		upgraded++
	}
	return upgraded, nil
}

// CompareSemver compares two semantic version strings (major.minor.patch),
// returning 1 if a > b, -1 if a < b, or 0 if equal.
func CompareSemver(a, b string) int {
	pa := parseSemverParts(a)
	pb := parseSemverParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			if pa[i] > pb[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

func parseSemverParts(raw string) [3]int {
	s := strings.TrimSpace(strings.TrimPrefix(raw, "v"))
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	var out [3]int
	for i := 0; i < len(parts) && i < 3; i++ {
		if n, err := strconv.Atoi(parts[i]); err == nil && n >= 0 {
			out[i] = n
		}
	}
	return out
}

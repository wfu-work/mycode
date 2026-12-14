package pluginhost

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost/signing"
)

func TestAllFirstPartyPluginManifestsValidAndCatalogOrder(t *testing.T) {
	pluginsRoot := filepath.Join("..", "..", "plugins")
	entries, err := os.ReadDir(pluginsRoot)
	if err != nil {
		t.Fatalf("read plugins dir: %v", err)
	}

	catalogDir := t.TempDir()
	count := 0
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		mfPath := filepath.Join(pluginsRoot, de.Name(), "manifest.json")
		raw, err := os.ReadFile(mfPath)
		if err != nil {
			continue
		}
		var mf plugin.Manifest
		if err := json.Unmarshal(raw, &mf); err != nil {
			t.Fatalf("unmarshal %s: %v", mfPath, err)
		}
		if err := plugin.ValidateManifest(mf); err != nil {
			t.Fatalf("validate %s: %v", mfPath, err)
		}
		count++

		// Pack lightweight stub archives to verify ListCatalog ordering & inspection.
		var files []signing.PackageFile
		if mf.Entrypoint != "" {
			files = append(files, signing.PackageFile{Name: mf.Entrypoint, Data: []byte("stub"), Mode: 0o755})
		}
		if mf.Agent != nil && mf.Agent.BrandSVGFile != "" {
			svg, err := os.ReadFile(filepath.Join(pluginsRoot, de.Name(), filepath.FromSlash(mf.Agent.BrandSVGFile)))
			if err != nil {
				t.Fatalf("read brand svg for %s: %v", mf.ID, err)
			}
			files = append(files, signing.PackageFile{Name: mf.Agent.BrandSVGFile, Data: svg, Mode: 0o644})
		}
		pkgBytes, _, err := signing.BuildArchiveBytes(mf, files)
		if err != nil {
			t.Fatalf("pack %s: %v", mf.ID, err)
		}
		if err := os.WriteFile(filepath.Join(catalogDir, mf.ID+"-"+mf.Version+".mcpkg"), pkgBytes, 0o644); err != nil {
			t.Fatalf("write archive for %s: %v", mf.ID, err)
		}
	}

	if count < 24 {
		t.Fatalf("expected at least 24 first-party plugin manifests, got %d", count)
	}

	ctx := context.Background()
	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir:     t.TempDir(),
		Role:        plugin.RoleDesktop,
		CatalogDirs: []string{catalogDir},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	list, err := mgr.ListCatalog(ctx)
	if err != nil {
		t.Fatalf("ListCatalog: %v", err)
	}
	if len(list) != count {
		t.Fatalf("ListCatalog len = %d, want %d", len(list), count)
	}
	// Utility plugins must appear before coding agent adapters.
	seenAgent := false
	utilityCount := 0
	for _, item := range list {
		if item.Manifest.Agent == nil {
			if seenAgent {
				t.Fatalf("utility plugin %s appeared after agent plugin in catalog order", item.Manifest.ID)
			}
			utilityCount++
		} else {
			seenAgent = true
		}
	}
	if utilityCount < 8 {
		t.Fatalf("expected at least 8 desktop utility plugins, got %d", utilityCount)
	}

	// Only daemon-style inbound/long-lived listeners may stay eager (lazy_activation: false).
	var eagerSidecars []string
	for _, item := range list {
		if item.Manifest.Runtime == plugin.RuntimeSidecar && !item.Manifest.LazyActivation {
			eagerSidecars = append(eagerSidecars, item.Manifest.ID)
		}
	}
	if len(eagerSidecars) != 2 || eagerSidecars[0] != "mycode-im-channels" || eagerSidecars[1] != "mycode-mobile-sync" {
		t.Fatalf("expected strictly [mycode-im-channels mycode-mobile-sync] eager sidecars, got %v", eagerSidecars)
	}
}

func TestUpgradeOfficialBundledPluginsRespectsHighRiskGuard(t *testing.T) {
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	catalogDir := t.TempDir()
	ctx := context.Background()

	packSigned := func(ver string, perms []plugin.Permission) []byte {
		mf := plugin.Manifest{
			ID:          "demo-official-ui",
			Name:        map[string]string{"en": "Official UI"},
			Version:     ver,
			Author:      "MyCode Official",
			Runtime:     plugin.RuntimeUIPatch,
			Permissions: perms,
		}
		if err := signing.SignManifest(&mf, priv); err != nil {
			t.Fatalf("SignManifest(%s): %v", ver, err)
		}
		data, _, err := signing.BuildArchiveBytes(mf, nil)
		if err != nil {
			t.Fatalf("BuildArchiveBytes(%s): %v", ver, err)
		}
		return data
	}

	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir:     t.TempDir(),
		Role:        plugin.RoleDesktop,
		CatalogDirs: []string{catalogDir},
		TrustedKeys: []ed25519.PublicKey{pub},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	// Install v1.0.0 with ui.patch only.
	v1Path := filepath.Join(catalogDir, "demo-official-ui.mcpkg")
	if err := os.WriteFile(v1Path, packSigned("1.0.0", []plugin.Permission{plugin.PermUIPatch}), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.InstallFromFile(ctx, v1Path, InstallOptions{
		Source:             "official",
		GrantedPermissions: []plugin.Permission{plugin.PermUIPatch},
		HasGrantedOverride: true,
		Enable:             true,
		RequireSignature:   true,
	}); err != nil {
		t.Fatalf("install v1.0.0: %v", err)
	}

	// Replace catalog archive with v1.2.0 adding low-risk task.cron -> must auto-upgrade!
	if err := os.WriteFile(v1Path, packSigned("1.2.0", []plugin.Permission{plugin.PermUIPatch, plugin.PermCronTask}), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := mgr.UpgradeOfficialBundledPlugins(ctx)
	if err != nil || n != 1 {
		t.Fatalf("expected 1 auto-upgrade, got n=%d err=%v", n, err)
	}
	got, err := mgr.Get(ctx, "demo-official-ui")
	if err != nil || got.CurrentVersion != "1.2.0" {
		t.Fatalf("expected upgraded version 1.2.0, got %+v err=%v", got, err)
	}

	// Replace catalog archive with v2.0.0 adding high-risk net.http_outbound -> must NOT auto-upgrade!
	if err := os.WriteFile(v1Path, packSigned("2.0.0", []plugin.Permission{plugin.PermUIPatch, plugin.PermCronTask, plugin.PermHTTPOutbound}), 0o644); err != nil {
		t.Fatal(err)
	}
	n2, err := mgr.UpgradeOfficialBundledPlugins(ctx)
	if err != nil || n2 != 0 {
		t.Fatalf("expected high-risk escalation to skip auto-upgrade, got n=%d err=%v", n2, err)
	}
	got2, _ := mgr.Get(ctx, "demo-official-ui")
	if got2.CurrentVersion != "1.2.0" {
		t.Fatalf("expected version to stay 1.2.0 on high-risk escalation, got %s", got2.CurrentVersion)
	}
}

func TestUpgradePersistsVersionUnderConcurrentStateCallbacks(t *testing.T) {
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	ctx := context.Background()
	dataDir := t.TempDir()
	catalogDir := t.TempDir()

	pack := func(ver string) []byte {
		mf := plugin.Manifest{
			ID:          "demo-concurrent-upgrade",
			Name:        map[string]string{"en": "Concurrent Upgrade"},
			Version:     ver,
			Author:      "MyCode Official",
			Runtime:     plugin.RuntimeUIPatch,
			Permissions: []plugin.Permission{plugin.PermUIPatch},
		}
		if err := signing.SignManifest(&mf, priv); err != nil {
			t.Fatalf("SignManifest(%s): %v", ver, err)
		}
		data, _, err := signing.BuildArchiveBytes(mf, nil)
		if err != nil {
			t.Fatalf("BuildArchiveBytes(%s): %v", ver, err)
		}
		return data
	}

	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir:     dataDir,
		Role:        plugin.RoleDesktop,
		CatalogDirs: []string{catalogDir},
		TrustedKeys: []ed25519.PublicKey{pub},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	pkgPath := filepath.Join(catalogDir, "demo-concurrent-upgrade.mcpkg")
	if err := os.WriteFile(pkgPath, pack("1.0.0"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.InstallFromFile(ctx, pkgPath, InstallOptions{
		Source:             "official",
		GrantedPermissions: []plugin.Permission{plugin.PermUIPatch},
		HasGrantedOverride: true,
		Enable:             true,
		RequireSignature:   true,
	}); err != nil {
		t.Fatalf("install 1.0.0: %v", err)
	}

	// Hammer onRuntimeStateChange concurrently while Upgrade runs to reproduce
	// async sidecar StateDisabled/StateStarting/StateRunning callbacks.
	if err := os.WriteFile(pkgPath, pack("1.0.2"), 0o644); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				mgr.onRuntimeStateChange("demo-concurrent-upgrade", plugin.StateRunning, "")
			}
		}
	}()

	n, err := mgr.UpgradeOfficialBundledPlugins(ctx)
	close(stop)
	<-done
	if err != nil || n != 1 {
		t.Fatalf("expected 1 upgrade, got n=%d err=%v", n, err)
	}

	// Verify BOTH in-memory state AND persisted SQLite store hold v1.0.2 (never clobbered to 1.0.0).
	gotMem, err := mgr.Get(ctx, "demo-concurrent-upgrade")
	if err != nil || gotMem.CurrentVersion != "1.0.2" {
		t.Fatalf("in-memory version = %+v (err=%v), want 1.0.2", gotMem, err)
	}
	gotDB, err := mgr.store.GetPlugin(ctx, "demo-concurrent-upgrade")
	if err != nil || gotDB.CurrentVersion != "1.0.2" {
		t.Fatalf("SQLite persisted version = %+v (err=%v), want 1.0.2", gotDB, err)
	}
}

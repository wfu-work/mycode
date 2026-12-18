package mycodeui

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"
	"mycode/internal/pluginhost/signing"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

func writeOfficialAgentToCatalogDir(t *testing.T, catalogDir, dirName string, priv ed25519.PrivateKey) string {
	t.Helper()
	pDir := filepath.Join("..", "..", "plugins", dirName)
	rawMf, err := os.ReadFile(filepath.Join(pDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read %s/manifest.json: %v", dirName, err)
	}
	var mf plugin.Manifest
	if err := json.Unmarshal(rawMf, &mf); err != nil {
		t.Fatalf("parse %s/manifest.json: %v", dirName, err)
	}
	var files []signing.PackageFile
	if mf.Agent != nil && mf.Agent.BrandSVGFile != "" {
		svg, err := os.ReadFile(filepath.Join(pDir, filepath.FromSlash(mf.Agent.BrandSVGFile)))
		if err != nil {
			t.Fatalf("read %s/%s: %v", dirName, mf.Agent.BrandSVGFile, err)
		}
		files = append(files, signing.PackageFile{Name: mf.Agent.BrandSVGFile, Data: svg, Mode: 0o644})
	}
	if len(priv) > 0 {
		if err := signing.SignPackage(&mf, files, priv); err != nil {
			t.Fatalf("sign %s: %v", dirName, err)
		}
	}
	raw, _, err := signing.BuildArchiveBytes(mf, files)
	if err != nil {
		t.Fatalf("pack %s: %v", dirName, err)
	}
	dest := filepath.Join(catalogDir, mf.ID+"-"+mf.Version+".mcpkg")
	if err := os.WriteFile(dest, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", dest, err)
	}
	return dest
}

func TestPhase4LegacyPreferencesUpgradeAndOneClickRecovery(t *testing.T) {
	ctx := context.Background()
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}

	catalogDir := t.TempDir()
	writeOfficialAgentToCatalogDir(t, catalogDir, "agent-cursor", priv)
	writeOfficialAgentToCatalogDir(t, catalogDir, "agent-kimi", priv)

	coreReg := agent.NewCoreRegistry()
	if len(coreReg.Descriptors()) != 3 {
		t.Fatalf("expected CoreRegistry to start with 3 Core agents, got %d", len(coreReg.Descriptors()))
	}

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:          t.TempDir(),
		Role:             plugin.RoleDesktop,
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
		CatalogDirs:      []string{catalogDir},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	prefsDir := t.TempDir()
	prefsPath := filepath.Join(prefsDir, "preferences.json")
	repoDir := t.TempDir()
	legacyPrefs := config.Preferences{
		Onboarded:     true,
		Locale:        "en",
		EnabledAgents: []string{"claude", "codex", "cursor", "kimi"},
		Repos: []config.SavedRepo{
			{ID: "repo-legacy", Name: "acme/legacy-app", Path: repoDir, BaseBranch: "main"},
		},
		Threads: []config.SavedThread{
			{
				ID:           "th-legacy-cursor",
				RepoID:       "repo-legacy",
				Title:        "Refactor auth middleware with Cursor",
				WorktreePath: repoDir,
				Branch:       "feat/auth-refactor",
				Provider:     "cursor",
				Messages: []config.SavedMessage{
					{ID: "m1", IsUser: true, Text: "Please review middleware.go"},
					{ID: "m2", IsUser: false, Text: "Historical Cursor reply remains fully readable after upgrading to pluginized Core."},
				},
			},
		},
	}

	app := NewApp()
	app.DisableLiveTerminal()
	app.ThemeMode = 1
	app.Registry = coreReg
	app.AttachPluginManager(mgr)
	app.ApplyPreferences(prefsPath, legacyPrefs)
	app.RefreshLegacyMigration(func(bin string) (string, error) {
		if bin == "cursor-agent" || bin == "kimi" {
			return "/usr/local/bin/" + bin, nil
		}
		return "", os.ErrNotExist
	})

	// Select the legacy Cursor thread and verify read-only fallback with zero crash & full history.
	app.selectThread("th-legacy-cursor")
	app.Sync()

	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("en")
	tester.Frame()

	if len(app.legacyMigrationCandidates) != 2 {
		t.Fatalf("expected 2 migrated legacy candidates (cursor, kimi), got %+v", app.legacyMigrationCandidates)
	}
	if app.providerRegistered(ProviderCursor) {
		t.Fatal("cursor should NOT be registered before installing its official plugin")
	}
	if !tester.HasText("Historical Cursor reply remains fully readable") {
		t.Fatal("expected historical Cursor message to remain fully visible")
	}
	if !tester.HasText(app.t("chat.missingProviderInstall")) {
		t.Fatalf("expected one-click %q button on legacy thread banner", app.t("chat.missingProviderInstall"))
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase4-legacy-thread-light.png"), tester.Image())
	}

	// Verify saving preferences before plugin install NEVER drops legacy EnabledAgents!
	saveDone := make(chan error, 1)
	app.savePreferencesAfter(func(err error) { saveDone <- err })
	if err := <-saveDone; err != nil {
		t.Fatalf("savePreferencesAfter: %v", err)
	}
	reloaded, err := storage.Load(prefsPath)
	if err != nil {
		t.Fatalf("reload prefs: %v", err)
	}
	if !slices.Contains(reloaded.EnabledAgents, "cursor") || !slices.Contains(reloaded.EnabledAgents, "kimi") {
		t.Fatalf("expected legacy EnabledAgents preserved across save, got %v", reloaded.EnabledAgents)
	}

	// 1. Click "Install Plugin" directly on the historical Cursor thread banner -> opens immutable review modal!
	if err := tester.Click(app.t("chat.missingProviderInstall")); err != nil {
		t.Fatalf("click Install Plugin on legacy thread banner: %v", err)
	}
	tester.Frame()
	if !app.ensurePluginCenterState().permModalOpen.Peek() {
		t.Fatal("expected security:plugin_permission_review modal to open for Cursor Agent")
	}
	if err := tester.Click(app.t("plugins.approveInstall")); err != nil {
		t.Fatalf("approve Cursor Agent plugin install: %v", err)
	}
	tester.Frame()
	tester.Advance(300 * time.Millisecond)

	// Cursor is now live in CoreRegistry, read-only banner is gone, and only Kimi remains in migration candidates!
	if !app.providerRegistered(ProviderCursor) {
		t.Fatal("expected Cursor Agent registered immediately after 1-click install")
	}
	if len(app.legacyMigrationCandidates) != 1 || app.legacyMigrationCandidates[0].Provider != ProviderKimi {
		t.Fatalf("expected only Kimi remaining in legacyMigrationCandidates, got %+v", app.legacyMigrationCandidates)
	}

	// 2. Open Plugin Center and verify the Legacy Migration Banner & Catalog tab render cleanly in Light & Dark!
	app.OpenPluginCenter()
	app.Sync()
	tester.Frame()
	if !tester.HasText(app.t("plugins.migrationInstallAll")) {
		t.Fatal("expected legacy migration banner with Install Matching Plugins button in Plugin Center")
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase4-migration-banner-light.png"), tester.Image())
		app.ensurePluginCenterState().viewTabSig.Set(1)
		tester.Frame()
		tester.Advance(200 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase4-catalog-card-light.png"), tester.Image())
		app.ensurePluginCenterState().viewModeSig.Set(1)
		tester.Frame()
		tester.Advance(200 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase4-catalog-list-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "phase4-catalog-list-dark.png"), tester.Image())
		app.ensurePluginCenterState().viewModeSig.Set(0)
		app.ensurePluginCenterState().viewTabSig.Set(0)
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
	}

	// 3. Click "Install Matching Plugins" to recover Kimi via immutable review modal, clearing the banner!
	if err := tester.Click(app.t("plugins.migrationInstallAll")); err != nil {
		t.Fatalf("click Install Matching Plugins: %v", err)
	}
	tester.Frame()
	if err := tester.Click(app.t("plugins.approveInstall")); err != nil {
		t.Fatalf("approve Kimi plugin install: %v", err)
	}
	tester.Frame()

	if !app.providerRegistered(ProviderKimi) {
		t.Fatal("expected Kimi registered after migration install")
	}
	if len(app.legacyMigrationCandidates) != 0 {
		t.Fatalf("expected 0 remaining migration candidates, got %+v", app.legacyMigrationCandidates)
	}
}

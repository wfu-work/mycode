package pluginhost

import (
	"context"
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

	if count < 21 {
		t.Fatalf("expected at least 21 first-party plugin manifests, got %d", count)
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
	if utilityCount < 5 {
		t.Fatalf("expected at least 5 desktop utility plugins, got %d", utilityCount)
	}
}

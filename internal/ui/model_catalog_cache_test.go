package mycodeui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHostUsagePricingReadsSharedModelCatalogCache(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), sharedModelCatalogCacheFile)

	hostCatalogMu.Lock()
	prevFn := hostCatalogPathFn
	hostCatalogPathFn = func() string { return cachePath }
	hostCatalogLastCheck = hostCatalogLastCheck.Add(-10 * 1e9)
	hostCatalogCompiled = nil
	hostCatalogLastPath = ""
	hostCatalogMu.Unlock()
	defer func() {
		hostCatalogMu.Lock()
		hostCatalogPathFn = prevFn
		hostCatalogCompiled = nil
		hostCatalogLastPath = ""
		hostCatalogMu.Unlock()
	}()

	payload := `{
		"schema_version": 1,
		"source": "models.dev+litellm",
		"models": [
			{"id": "remote-flagship-x", "context_window": 512000, "input_per_1m": 4.2, "output_per_1m": 16.8, "cache_read_per_1m": 0.42}
		],
		"overrides": [
			{"id": "remote-flagship-x", "context_window": 1000000, "input_per_1m": 1.5, "output_per_1m": 6.0, "cache_read_per_1m": 0.15}
		]
	}`
	if err := os.WriteFile(cachePath, []byte(payload), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	got := usageLookupPrice("remote-flagship-x-high")
	if got.inputPer1M != 1.5 || got.outputPer1M != 6.0 || got.cacheReadPer1M != 0.15 {
		t.Fatalf("expected override pricing from shared cache, got %+v", got)
	}
}

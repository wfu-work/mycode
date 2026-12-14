package pricing

import (
	"path/filepath"
	"testing"
)

func TestCatalogCachePrecedenceAndHotReload(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), CatalogCacheFilename)
	restore := SetCatalogCachePathForTest(func() string { return cachePath })
	defer restore()

	// 1. Before cache exists, Lookup falls back to built-in table.
	base := Lookup("gemini-4-neon-xhigh")
	if base.InputPer1M != 2.5 || base.DefaultWindow != 1000000 {
		t.Fatalf("unexpected builtin gemini-4-neon price: %+v", base)
	}

	// 2. Save remote synced cache and verify immediate hot lookup (including effort suffix stripping).
	if err := SaveCatalogCache(cachePath, CatalogCache{
		Source:    "models.dev+litellm",
		UpdatedAt: "2026-12-14T09:00:00Z",
		Models: []CatalogModel{
			{ID: "anthropic/claude-sonnet-4-6", Name: "Claude Sonnet 4.6", Provider: "anthropic", ContextWindow: 1000000, InputPer1M: 3.2, OutputPer1M: 16.0, CacheReadPer1M: 0.32, CacheWritePer1M: 4.0},
			{ID: "my-new-model", Name: "My New Model", Provider: "openai", ContextWindow: 512000, InputPer1M: 4.5, OutputPer1M: 18.0},
		},
	}); err != nil {
		t.Fatalf("SaveCatalogCache: %v", err)
	}
	gotRemote := Lookup("claude-sonnet-4-6-high")
	if gotRemote.InputPer1M != 3.2 || gotRemote.DefaultWindow != 1000000 {
		t.Fatalf("expected remote synced price/window, got %+v", gotRemote)
	}
	gotNew := Lookup("my-new-model")
	if gotNew.InputPer1M != 4.5 || gotNew.DefaultWindow != 512000 {
		t.Fatalf("expected remote my-new-model, got %+v", gotNew)
	}

	// 3. User override takes highest priority over remote synced entry.
	if err := SaveCatalogCache(cachePath, CatalogCache{
		Source:    "models.dev+litellm",
		UpdatedAt: "2026-12-14T09:05:00Z",
		Models: []CatalogModel{
			{ID: "my-new-model", Name: "My New Model", Provider: "openai", ContextWindow: 512000, InputPer1M: 4.5, OutputPer1M: 18.0},
		},
		Overrides: []CatalogModel{
			{ID: "my-new-model", Name: "My Custom Override", Provider: "custom", ContextWindow: 2000000, InputPer1M: 1.1, OutputPer1M: 2.2, CacheReadPer1M: 0.11, CacheWritePer1M: 1.1},
		},
	}); err != nil {
		t.Fatalf("SaveCatalogCache with override: %v", err)
	}
	gotOverride := Lookup("my-new-model")
	if gotOverride.InputPer1M != 1.1 || gotOverride.OutputPer1M != 2.2 || gotOverride.DefaultWindow != 2000000 {
		t.Fatalf("expected user override to beat remote cache, got %+v", gotOverride)
	}
}

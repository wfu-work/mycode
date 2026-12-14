package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/pricing"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

type memKV struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemKV() *memKV { return &memKV{data: map[string][]byte{}} }

func (m *memKV) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[col+"|"+key]
	return v, 1, ok, nil
}

func (m *memKV) KVPut(_ context.Context, col, key string, val []byte, _ *int64, _ int64) (int64, error) {
	m.mu.Lock()
	m.data[col+"|"+key] = append([]byte(nil), val...)
	m.mu.Unlock()
	return 1, nil
}

func TestDualSourceSyncCacheSharingOverridesAndSDUI(t *testing.T) {
	modelsDevPayload := `{
		"anthropic": {
			"id": "anthropic",
			"name": "Anthropic",
			"models": {
				"claude-sonnet-4-6": {
					"id": "claude-sonnet-4-6",
					"name": "Claude Sonnet 4.6",
					"family": "claude-sonnet",
					"reasoning": true,
					"tool_call": true,
					"attachment": true,
					"release_date": "2026-03-01",
					"modalities": {"input": ["text", "image"], "output": ["text"]},
					"limit": {"context": 1000000, "output": 64000},
					"cost": {"input": 3.0, "output": 15.0, "cache_read": 0.3, "cache_write": 3.75}
				},
				"claude-embed-noise": {
					"id": "claude-embed-noise",
					"type": "embedding",
					"limit": {"context": 8192},
					"cost": {"input": 0.1}
				}
			}
		},
		"deepseek": {
			"id": "deepseek",
			"name": "DeepSeek",
			"models": {
				"deepseek-reasoner": {
					"id": "deepseek-reasoner",
					"name": "DeepSeek R1",
					"reasoning": true,
					"tool_call": true,
					"open_weights": true,
					"limit": {"context": 128000, "output": 64000},
					"cost": {"input": 0.55, "output": 2.19, "cache_read": 0.14}
				}
			}
		}
	}`

	liteLLMPayload := `{
		"sample_spec": {"max_tokens": 100},
		"openai/gpt-5.4-pro": {
			"litellm_provider": "openai",
			"mode": "chat",
			"max_input_tokens": 400000,
			"max_output_tokens": 128000,
			"input_cost_per_token": 0.0000025,
			"output_cost_per_token": 0.000015,
			"cache_read_input_token_cost": 0.00000025,
			"supports_reasoning": true,
			"supports_vision": true,
			"supports_function_calling": true
		},
		"azure/gpt-4o-reseller": {
			"litellm_provider": "azure",
			"mode": "chat",
			"max_input_tokens": 128000,
			"input_cost_per_token": 0.000005
		}
	}`

	var etagHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models.dev":
			if r.Header.Get("If-None-Match") == `"etag-md-1"` {
				etagHits++
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"etag-md-1"`)
			_, _ = w.Write([]byte(modelsDevPayload))
		case "/litellm":
			_, _ = w.Write([]byte(liteLLMPayload))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cachePath := filepath.Join(t.TempDir(), pricing.CatalogCacheFilename)
	restore := pricing.SetCatalogCachePathForTest(func() string { return cachePath })
	defer restore()

	svc := newCatalogService()
	svc.kv = newMemKV()
	svc.client = srv.Client()
	svc.cachePath = cachePath
	svc.modelsDevURL = srv.URL + "/models.dev"
	svc.liteLLMURL = srv.URL + "/litellm"

	ctx := context.Background()
	svc.loadPersisted(ctx)

	// 1. Dual-source sync merges models.dev + LiteLLM + built-in baseline and writes shared cache.
	msg, err := svc.syncNow(ctx, true)
	if err != nil {
		t.Fatalf("syncNow(both): %v", err)
	}
	if !strings.Contains(msg, "models.dev + LiteLLM") {
		t.Fatalf("expected dual-source summary, got %q", msg)
	}

	// Verify shared pricing.Lookup hot-reads BOTH models.dev and LiteLLM models + built-in Antigravity models!
	if got := pricing.Lookup("claude-sonnet-4-6"); got.DefaultWindow != 1000000 || got.InputPer1M != 3.0 {
		t.Fatalf("expected models.dev claude-sonnet-4-6 1M window, got %+v", got)
	}
	if got := pricing.Lookup("gpt-5.4-pro"); got.DefaultWindow != 400000 || got.InputPer1M != 2.5 || got.OutputPer1M != 15.0 {
		t.Fatalf("expected LiteLLM gpt-5.4-pro 400K/$2.5/$15, got %+v", got)
	}
	if got := pricing.Lookup("gemini-4-neon-xhigh"); got.DefaultWindow != 1000000 || got.InputPer1M != 2.5 {
		t.Fatalf("expected built-in gemini-4-neon preserved alongside remote sync, got %+v", got)
	}

	// Verify non-chat embedding and azure reseller entries were filtered out cleanly.
	for _, m := range svc.effectiveModels() {
		if m.ID == "claude-embed-noise" || strings.Contains(m.ID, "reseller") {
			t.Fatalf("unexpected noisy model leaked into catalog: %+v", m)
		}
	}

	// 2. Single-source models.dev supports ETag 304 Not Modified cleanly.
	svc.saveConfig(ctx, SyncConfig{SourceMode: "models_dev", AutoSync: true, SyncIntervalHours: 12})
	if _, err := svc.syncNow(ctx, true); err != nil {
		t.Fatalf("syncNow(models_dev): %v", err)
	}
	if msg304, err := svc.syncNow(ctx, false); err != nil || !strings.Contains(msg304, "已是最新") || etagHits != 1 {
		t.Fatalf("expected ETag 304 hit, got msg=%q err=%v hits=%d", msg304, err, etagHits)
	}

	// 3. Scheduled sync check respects SyncIntervalHours.
	if svc.isSyncDue(time.Now()) {
		t.Fatalf("expected sync not due immediately after sync")
	}
	if !svc.isSyncDue(time.Now().Add(13 * time.Hour)) {
		t.Fatalf("expected sync due after 12h interval elapses")
	}

	// 4. Custom override takes top precedence over remote cache and persists in KV + shared file.
	if err := svc.upsertOverride(ctx, pricing.CatalogModel{
		ID: "gpt-5.4-pro", Name: "GPT-5.4 Enterprise", ContextWindow: 1000000, InputPer1M: 1.0, OutputPer1M: 5.0,
	}); err != nil {
		t.Fatalf("upsertOverride: %v", err)
	}
	if got := pricing.Lookup("gpt-5.4-pro"); got.InputPer1M != 1.0 || got.DefaultWindow != 1000000 {
		t.Fatalf("expected user override to beat LiteLLM price, got %+v", got)
	}

	// 5. Full SDUI tree validation across all 3 tabs and user interactions.
	for _, ev := range []sdui.UIEvent{
		{ViewID: "settings:models", ActionID: "filter_vendor", FormValues: map[string]any{"mc_vendor": 1.0}},
		{ViewID: "settings:models", ActionID: "apply_search", FormValues: map[string]any{"mc_search": "claude"}},
		{ViewID: "settings:models", ActionID: "clear_search"},
		{ViewID: "settings:models", ActionID: "change_sort", FormValues: map[string]any{"mc_sort": 1.0}},
		{ViewID: "settings:models", ActionID: "reset_filters"},
		{ViewID: "settings:models", ActionID: "switch_tab", FormValues: map[string]any{"mc_active_tab": 1.0}},
		{ViewID: "settings:models", ActionID: "save_override", FormValues: map[string]any{"ovr_id": "my-private-llm", "ovr_name": "My LLM", "ovr_ctx": "256000", "ovr_in": "0.8", "ovr_out": "2.4"}},
		{ViewID: "settings:models", ActionID: "del_override:my-private-llm"},
		{ViewID: "settings:models", ActionID: "switch_tab", FormValues: map[string]any{"mc_active_tab": 2.0}},
		{ViewID: "settings:models", ActionID: "save_sync_cfg", FormValues: map[string]any{"cfg_source": 0.0, "cfg_autosync": true, "cfg_interval": 2.0}},
		{ViewID: "settings:models", ActionID: "switch_tab", FormValues: map[string]any{"mc_active_tab": 0.0}},
	} {
		resp := svc.handleUIEvent(ctx, ev)
		if resp == nil || resp.Root == nil {
			t.Fatalf("nil SDUI response for action %q", ev.ActionID)
		}
		if err := sdui.ValidateTree(resp.Root); err != nil {
			t.Fatalf("ValidateTree failed after %q: %v", ev.ActionID, err)
		}
	}
}

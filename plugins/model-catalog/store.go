package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/pricing"
)

const (
	kvCollection = "model_catalog"
	kvKeyConfig  = "sync_config_v1"
	kvKeyOvr     = "overrides_v1"
)

type kvClient interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

func (s *catalogService) kvPutJSON(ctx context.Context, key string, val any) {
	if s.kv == nil {
		return
	}
	if raw, err := json.Marshal(val); err == nil {
		_, _ = s.kv.KVPut(ctx, kvCollection, key, raw, nil, 0)
	}
}

// SyncConfig persists the user's remote sync preferences in isolated plugin KV.
type SyncConfig struct {
	SourceMode        string `json:"source_mode"`         // "both" | "models_dev" | "litellm" | "custom"
	AutoSync          bool   `json:"auto_sync"`           // background scheduled sync enabled
	SyncIntervalHours int    `json:"sync_interval_hours"` // 0 (manual), 6, 12, 24, 72, 168
	CustomURL         string `json:"custom_url"`
}

func defaultSyncConfig() SyncConfig {
	return SyncConfig{
		SourceMode:        "both",
		AutoSync:          true,
		SyncIntervalHours: 24,
	}
}

type uiState struct {
	ActiveTab    int    // 0=preview, 1=overrides, 2=sync
	VendorFilter string // "all" | "anthropic" | "openai" | "google" | "deepseek" | "cn" | "other"
	SearchQuery  string
	SortBy       string // "default" | "context_desc" | "input_asc" | "output_asc"
	Page         int
}

type catalogService struct {
	mu            sync.RWMutex
	kv            kvClient
	client        *http.Client
	cachePath     string
	modelsDevURL  string
	liteLLMURL    string
	notifyUIDelta func()

	cfg          SyncConfig
	models       []pricing.CatalogModel
	overrides    []pricing.CatalogModel
	sourceLabel  string
	lastSyncAt   time.Time
	lastETag     string
	lastSyncErr  string
	lastWarnings []string
	modelsDevCnt int
	liteLLMCnt   int
	syncing      bool
	ui           uiState
}

func newCatalogService() *catalogService {
	return &catalogService{
		client:    &http.Client{Timeout: 75 * time.Second},
		cachePath: pricing.DefaultCachePath(),
		cfg:       defaultSyncConfig(),
		models:    pricing.BuiltinCatalogModels(),
		ui: uiState{
			VendorFilter: "all",
			SortBy:       "default",
		},
	}
}

func (s *catalogService) publishPartialLiteLLM(llModels []pricing.CatalogModel) {
	merged := mergeCatalogModels(nil, llModels, pricing.BuiltinCatalogModels())
	s.mu.Lock()
	s.models = merged
	s.sourceLabel = "LiteLLM (同步 models.dev 中…)"
	s.liteLLMCnt = len(llModels)
	s.lastSyncAt = time.Now().UTC()
	s.mu.Unlock()
	_ = s.flushSharedCache()
	if s.notifyUIDelta != nil {
		s.notifyUIDelta()
	}
}

func (s *catalogService) loadPersisted(ctx context.Context) {
	if s.kv != nil {
		if raw, _, ok, err := s.kv.KVGet(ctx, kvCollection, kvKeyConfig); err == nil && ok && len(raw) > 0 {
			var cfg SyncConfig
			if json.Unmarshal(raw, &cfg) == nil {
				cfg.SourceMode = normalizeSourceMode(cfg.SourceMode)
				if cfg.SyncIntervalHours < 0 {
					cfg.SyncIntervalHours = 24
				}
				s.mu.Lock()
				s.cfg = cfg
				s.mu.Unlock()
			}
		}
		if raw, _, ok, err := s.kv.KVGet(ctx, kvCollection, kvKeyOvr); err == nil && ok && len(raw) > 0 {
			var ovrs []pricing.CatalogModel
			if json.Unmarshal(raw, &ovrs) == nil {
				s.mu.Lock()
				s.overrides = ovrs
				s.mu.Unlock()
			}
		}
	}

	// Hydrate existing shared local cache so restarts immediately have full data offline.
	if cached, err := pricing.LoadCatalogCache(s.cachePath); err == nil && len(cached.Models) > 0 {
		s.mu.Lock()
		s.models = cached.Models
		s.sourceLabel = cached.Source
		s.lastETag = cached.ETag
		if ts, terr := time.Parse(time.RFC3339, cached.UpdatedAt); terr == nil {
			s.lastSyncAt = ts
		}
		if len(s.overrides) == 0 && len(cached.Overrides) > 0 {
			s.overrides = cached.Overrides
		}
		s.mu.Unlock()
	} else {
		// Ensure shared cache exists with built-in baseline + overrides so all
		// consumers have an immediate consistent view.
		_ = s.flushSharedCache()
	}
}

func (s *catalogService) saveConfig(ctx context.Context, cfg SyncConfig) {
	cfg.SourceMode = normalizeSourceMode(cfg.SourceMode)
	if cfg.SyncIntervalHours < 0 {
		cfg.SyncIntervalHours = 0
	}
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
	s.kvPutJSON(ctx, kvKeyConfig, cfg)
}

func (s *catalogService) upsertOverride(ctx context.Context, ovr pricing.CatalogModel) error {
	ovr.ID = strings.TrimSpace(ovr.ID)
	if ovr.ID == "" {
		return fmt.Errorf("模型 ID 不能为空")
	}
	if ovr.Name == "" {
		ovr.Name = prettifyModelID(ovr.ID)
	}
	if ovr.Provider == "" {
		ovr.Provider = inferProviderKey(ovr.ID)
	}
	if ovr.ProviderName == "" {
		ovr.ProviderName = providerDisplayName(ovr.Provider)
	}
	ovr.Source = "override"

	s.mu.Lock()
	replaced := false
	for i := range s.overrides {
		if strings.EqualFold(s.overrides[i].ID, ovr.ID) {
			s.overrides[i] = ovr
			replaced = true
			break
		}
	}
	if !replaced {
		s.overrides = append([]pricing.CatalogModel{ovr}, s.overrides...)
	}
	ovrsCopy := append([]pricing.CatalogModel(nil), s.overrides...)
	s.mu.Unlock()

	s.kvPutJSON(ctx, kvKeyOvr, ovrsCopy)
	return s.flushSharedCache()
}

func (s *catalogService) deleteOverride(ctx context.Context, modelID string) bool {
	s.mu.Lock()
	idx := -1
	for i := range s.overrides {
		if strings.EqualFold(s.overrides[i].ID, modelID) {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return false
	}
	s.overrides = append(s.overrides[:idx], s.overrides[idx+1:]...)
	ovrsCopy := append([]pricing.CatalogModel(nil), s.overrides...)
	s.mu.Unlock()

	s.kvPutJSON(ctx, kvKeyOvr, ovrsCopy)
	_ = s.flushSharedCache()
	return true
}

func (s *catalogService) resetRemoteCache() error {
	s.mu.Lock()
	s.models = pricing.BuiltinCatalogModels()
	s.sourceLabel = "builtin"
	s.lastSyncAt = time.Time{}
	s.lastETag = ""
	s.lastSyncErr = ""
	s.lastWarnings = nil
	s.modelsDevCnt = 0
	s.liteLLMCnt = 0
	s.mu.Unlock()
	return s.flushSharedCache()
}

func (s *catalogService) flushSharedCache() error {
	s.mu.RLock()
	cache := pricing.CatalogCache{
		SchemaVersion: pricing.CatalogCacheSchemaVersion,
		Source:        s.sourceLabel,
		ETag:          s.lastETag,
		Models:        append([]pricing.CatalogModel(nil), s.models...),
		Overrides:     append([]pricing.CatalogModel(nil), s.overrides...),
	}
	if !s.lastSyncAt.IsZero() {
		cache.UpdatedAt = s.lastSyncAt.UTC().Format(time.RFC3339)
	}
	path := s.cachePath
	s.mu.RUnlock()
	if cache.Source == "" {
		cache.Source = "builtin"
	}
	return pricing.SaveCatalogCache(path, cache)
}

func (s *catalogService) isSyncDue(now time.Time) bool {
	s.mu.RLock()
	cfg := s.cfg
	last := s.lastSyncAt
	syncing := s.syncing
	s.mu.RUnlock()

	if syncing || !cfg.AutoSync || cfg.SyncIntervalHours <= 0 {
		return false
	}
	if last.IsZero() {
		return true
	}
	return now.Sub(last) >= time.Duration(cfg.SyncIntervalHours)*time.Hour
}

// syncNow fetches remote pricing/context-window data and atomically updates the
// shared local cache file so Desktop + sibling plugins hot-reload immediately.
func (s *catalogService) syncNow(ctx context.Context, force bool) (string, error) {
	s.mu.Lock()
	if s.syncing {
		s.mu.Unlock()
		return "正在同步中，请稍候…", nil
	}
	s.syncing = true
	cfg := s.cfg
	prevETag := s.lastETag
	if force {
		prevETag = ""
	}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.syncing = false
		s.mu.Unlock()
		if s.notifyUIDelta != nil {
			s.notifyUIDelta()
		}
	}()

	res, err := s.fetchRemoteCatalog(ctx, cfg, prevETag)
	if err != nil {
		s.mu.Lock()
		s.lastSyncErr = err.Error()
		s.mu.Unlock()
		return "", err
	}

	now := time.Now().UTC()
	s.mu.Lock()
	s.lastSyncAt = now
	s.lastSyncErr = ""
	s.lastWarnings = res.Warnings
	if !res.NotModified {
		s.models = res.Models
		s.sourceLabel = res.SourceLabel
		s.lastETag = res.ETag
		s.modelsDevCnt = res.ModelsDevCnt
		s.liteLLMCnt = res.LiteLLMCnt
	}
	total := len(s.models)
	srcLbl := s.sourceLabel
	s.mu.Unlock()

	if err := s.flushSharedCache(); err != nil {
		s.mu.Lock()
		s.lastSyncErr = "写入缓存失败: " + err.Error()
		s.mu.Unlock()
		return "", err
	}

	if res.NotModified {
		return fmt.Sprintf("已是最新（%s，共 %d 个模型）", srcLbl, total), nil
	}
	msg := fmt.Sprintf("同步完成：%s，共 %d 个模型", srcLbl, total)
	if len(res.Warnings) > 0 {
		msg += "（部分源降级）"
	}
	return msg, nil
}

// effectiveModels merges overrides on top of synced/builtin models for preview display.
func (s *catalogService) effectiveModels() []pricing.CatalogModel {
	s.mu.RLock()
	models := append([]pricing.CatalogModel(nil), s.models...)
	ovrs := append([]pricing.CatalogModel(nil), s.overrides...)
	s.mu.RUnlock()

	byID := make(map[string]pricing.CatalogModel, len(models)+len(ovrs))
	for _, m := range models {
		byID[strings.ToLower(m.ID)] = m
	}
	for _, o := range ovrs {
		o.Source = "override"
		byID[strings.ToLower(o.ID)] = o
	}
	out := make([]pricing.CatalogModel, 0, len(byID))
	for _, m := range byID {
		out = append(out, m)
	}
	return out
}

func (s *catalogService) cacheFileInfo() (path string, sizeBytes int64) {
	s.mu.RLock()
	path = s.cachePath
	s.mu.RUnlock()
	if st, err := os.Stat(path); err == nil {
		sizeBytes = st.Size()
	}
	return path, sizeBytes
}

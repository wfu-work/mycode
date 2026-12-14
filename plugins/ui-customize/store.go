package main

import (
	"context"
	"encoding/json"
)

const (
	kvCollectionState = "ui_customize_state"
	kvKeyConfigV2     = "config_v2"
)

type kvBackend interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

func (u *customizePlugin) loadPersisted(ctx context.Context) {
	if u.kv == nil {
		return
	}
	raw, _, found, err := u.kv.KVGet(ctx, kvCollectionState, kvKeyConfigV2)
	if err != nil || !found || len(raw) == 0 {
		return
	}
	var cfg customizeConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return
	}
	if cfg.AccentPreset == "" {
		cfg.AccentPreset = "default"
	}
	u.mu.Lock()
	u.cfg = cfg
	u.mu.Unlock()
}

func (u *customizePlugin) savePersisted(ctx context.Context) {
	if u.kv == nil {
		return
	}
	u.mu.RLock()
	cfg := u.cfg
	u.mu.RUnlock()
	b, err := json.Marshal(cfg)
	if err != nil {
		return
	}
	_, _ = u.kv.KVPut(ctx, kvCollectionState, kvKeyConfigV2, b, nil, 0)
}

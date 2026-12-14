package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

const (
	kvCollectionState = "notify_bots_state"
	kvKeyStateV2      = "state_v2"
	maxHistoryRecords = 50
)

type kvBackend interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

func defaultTriggers() triggerConfig {
	return triggerConfig{
		NotifyOnTurn: true,
		OnlyOnError:  false,
		NotifyOnPR:   true,
		TitlePrefix:  "[MyCode]",
	}
}

func (n *notifyPlugin) loadPersisted(ctx context.Context) {
	if n.kv == nil {
		return
	}
	raw, _, found, err := n.kv.KVGet(ctx, kvCollectionState, kvKeyStateV2)
	if err != nil || !found || len(raw) == 0 {
		return
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if st.Channels != nil {
		for k, v := range st.Channels {
			if isValidChannel(k) && v.isConfigured() {
				n.channels[k] = v
			}
		}
	}
	n.triggers = st.Triggers
	n.stats = st.Stats
	if len(st.History) > maxHistoryRecords {
		st.History = st.History[:maxHistoryRecords]
	}
	n.history = st.History
}

func (n *notifyPlugin) savePersisted(ctx context.Context) {
	if n.kv == nil {
		return
	}
	n.mu.RLock()
	st := persistedState{
		Channels: make(map[channelKind]channelConfig, len(n.channels)),
		Triggers: n.triggers,
		Stats:    n.stats,
		History:  append([]deliveryRecord(nil), n.history...),
	}
	for k, v := range n.channels {
		if v.isConfigured() {
			st.Channels[k] = v
		}
	}
	n.mu.RUnlock()

	if len(st.History) > maxHistoryRecords {
		st.History = st.History[:maxHistoryRecords]
	}
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	_, _ = n.kv.KVPut(ctx, kvCollectionState, kvKeyStateV2, b, nil, 0)
}

// applyConfig imports legacy config_schema values (or test configs) without overwriting newer KV entries unless empty.
func (n *notifyPlugin) applyConfig(raw map[string]any) {
	if raw == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	importHook := func(k channelKind, key string) {
		if s, ok := raw[key].(string); ok && strings.TrimSpace(s) != "" {
			if cur, exists := n.channels[k]; !exists || !cur.isConfigured() {
				n.channels[k] = channelConfig{
					WebhookURL: strings.TrimSpace(s),
					Enabled:    true,
					UpdatedAt:  time.Now().UTC(),
				}
			}
		}
	}
	importHook(channelFeishu, "feishu_webhook")
	importHook(channelDingTalk, "dingtalk_webhook")
	importHook(channelWeCom, "wecom_webhook")
	importHook(channelSlack, "slack_webhook")
	importHook(channelDiscord, "discord_webhook")
	if b, ok := raw["notify_on_turn_completed"].(bool); ok {
		n.triggers.NotifyOnTurn = b
	}
	if b, ok := raw["notify_on_pr"].(bool); ok {
		n.triggers.NotifyOnPR = b
	}
}

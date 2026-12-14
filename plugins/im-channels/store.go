package main

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

const (
	kvCollectionState   = "im_channels_state"
	kvKeyBots           = "bots_v2"
	kvKeyGlobal         = "global_v2"
	kvKeyRoutes         = "routes_v2"
	kvKeyGroupHistory   = "group_history_v2"
	kvKeyDeferredOutbox = "deferred_outbox_v2"
	kvKeyWeChatState    = "wechat_ilink_v2"

	maxGroupHistoryRecords = 1500
	maxDeferredRecords     = 200
)

// kvBackend abstracts sidecar.HostClient KV operations for easy unit testing.
type kvBackend interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

func (b *imBridge) loadPersistedState(ctx context.Context) {
	if b.kv == nil {
		return
	}
	if raw, _, found, err := b.kv.KVGet(ctx, kvCollectionState, kvKeyGlobal); err == nil && found && len(raw) > 0 {
		var gs GlobalSettings
		if json.Unmarshal(raw, &gs) == nil {
			b.mu.Lock()
			if gs.DefaultAgent == "" {
				gs.DefaultAgent = "claude"
			}
			if gs.MaxBubbleChars < 200 {
				gs.MaxBubbleChars = defaultMaxBubbleChars
			}
			if gs.GroupHistoryDays <= 0 {
				gs.GroupHistoryDays = 14
			}
			if gs.DeferredRetryMax <= 0 {
				gs.DeferredRetryMax = 3
			}
			b.global = gs
			b.syncLegacyCfgLocked()
			b.mu.Unlock()
		}
	}
	if raw, _, found, err := b.kv.KVGet(ctx, kvCollectionState, kvKeyBots); err == nil && found && len(raw) > 0 {
		var bots []BotConfig
		if json.Unmarshal(raw, &bots) == nil {
			b.mu.Lock()
			for i := range bots {
				bt := bots[i]
				if bt.ID == "" {
					bt.ID = newShortID(string(bt.Platform))
				}
				if bt.Access.DMMode == "" {
					bt.Access = defaultAccessPolicy(bt.Platform)
				}
				b.bots[bt.ID] = &bt
				if _, ok := b.botStatuses[bt.ID]; !ok {
					st := "stopped"
					if bt.Enabled {
						st = "connecting"
					}
					b.botStatuses[bt.ID] = &BotStatus{
						State:     st,
						Transport: bt.Transport,
					}
				}
			}
			b.mu.Unlock()
		}
	}
	if raw, _, found, err := b.kv.KVGet(ctx, kvCollectionState, kvKeyRoutes); err == nil && found && len(raw) > 0 {
		var routes []ActiveRoute
		if json.Unmarshal(raw, &routes) == nil {
			b.mu.Lock()
			for i := range routes {
				r := routes[i]
				cp := r
				b.routesByThread[cp.ThreadID] = &cp
				b.routesByChat[chatRouteKey(cp.BotID, cp.Channel, cp.ChatID)] = &cp
				if cp.BotID != "" {
					b.routesByChat[chatRouteKey("", cp.Channel, cp.ChatID)] = &cp
				}
			}
			b.mu.Unlock()
		}
	}
	if raw, _, found, err := b.kv.KVGet(ctx, kvCollectionState, kvKeyGroupHistory); err == nil && found && len(raw) > 0 {
		var hist []GroupMessageRecord
		if json.Unmarshal(raw, &hist) == nil {
			b.mu.Lock()
			b.groupHistory = hist
			b.pruneGroupHistoryLocked(time.Now().UTC())
			b.mu.Unlock()
		}
	}
	if raw, _, found, err := b.kv.KVGet(ctx, kvCollectionState, kvKeyDeferredOutbox); err == nil && found && len(raw) > 0 {
		var defs []DeferredDelivery
		if json.Unmarshal(raw, &defs) == nil {
			b.mu.Lock()
			for i := range defs {
				d := defs[i]
				b.deferred[d.ID] = &d
			}
			b.mu.Unlock()
		}
	}
	if raw, _, found, err := b.kv.KVGet(ctx, kvCollectionState, kvKeyWeChatState); err == nil && found && len(raw) > 0 {
		var wx struct {
			Cursors       map[string]string `json:"cursors"`
			ContextTokens map[string]string `json:"context_tokens"`
		}
		if json.Unmarshal(raw, &wx) == nil {
			b.mu.Lock()
			for k, v := range wx.Cursors {
				b.wxCursors[k] = v
			}
			for k, v := range wx.ContextTokens {
				b.wxContextTokens[k] = v
			}
			b.mu.Unlock()
		}
	}
}

func (b *imBridge) saveWeChatState(ctx context.Context) {
	if b.kv == nil {
		return
	}
	b.mu.RLock()
	payload := map[string]any{
		"cursors":        b.wxCursors,
		"context_tokens": b.wxContextTokens,
	}
	raw, err := json.Marshal(payload)
	b.mu.RUnlock()
	if err != nil {
		return
	}
	_, _ = b.kv.KVPut(ctx, kvCollectionState, kvKeyWeChatState, raw, nil, 0)
}

func (b *imBridge) saveBots(ctx context.Context) {
	if b.kv == nil {
		return
	}
	bots := b.listAllBots()
	raw, err := json.Marshal(bots)
	if err != nil {
		return
	}
	_, _ = b.kv.KVPut(ctx, kvCollectionState, kvKeyBots, raw, nil, 0)
}

func (b *imBridge) saveGlobal(ctx context.Context) {
	if b.kv == nil {
		return
	}
	b.mu.RLock()
	gs := b.global
	b.mu.RUnlock()
	raw, err := json.Marshal(gs)
	if err != nil {
		return
	}
	_, _ = b.kv.KVPut(ctx, kvCollectionState, kvKeyGlobal, raw, nil, 0)
}

func (b *imBridge) saveRoutes(ctx context.Context) {
	if b.kv == nil {
		return
	}
	routes := b.listActiveRoutes()
	raw, err := json.Marshal(routes)
	if err != nil {
		return
	}
	_, _ = b.kv.KVPut(ctx, kvCollectionState, kvKeyRoutes, raw, nil, 0)
}

func (b *imBridge) saveGroupHistory(ctx context.Context) {
	if b.kv == nil {
		return
	}
	b.mu.Lock()
	b.pruneGroupHistoryLocked(time.Now().UTC())
	cp := append([]GroupMessageRecord(nil), b.groupHistory...)
	b.mu.Unlock()
	raw, err := json.Marshal(cp)
	if err != nil {
		return
	}
	_, _ = b.kv.KVPut(ctx, kvCollectionState, kvKeyGroupHistory, raw, nil, 0)
}

func (b *imBridge) saveDeferred(ctx context.Context) {
	if b.kv == nil {
		return
	}
	items := b.listDeferred()
	raw, err := json.Marshal(items)
	if err != nil {
		return
	}
	_, _ = b.kv.KVPut(ctx, kvCollectionState, kvKeyDeferredOutbox, raw, nil, 0)
}

// upsertBot stores or updates one bot configuration and persists to KV.
func (b *imBridge) upsertBot(ctx context.Context, bot BotConfig) BotConfig {
	now := time.Now().UTC()
	if strings.TrimSpace(bot.ID) == "" {
		bot.ID = newShortID(string(bot.Platform))
	}
	if bot.CreatedAt.IsZero() {
		bot.CreatedAt = now
	}
	meta := platformMetaByID(bot.Platform)
	if strings.TrimSpace(bot.Name) == "" {
		bot.Name = meta.NameZH + " 机器人"
	}
	if strings.TrimSpace(bot.Transport) == "" {
		bot.Transport = meta.TransportZH
	}
	if strings.TrimSpace(bot.Agent) == "" {
		b.mu.RLock()
		bot.Agent = b.global.DefaultAgent
		b.mu.RUnlock()
		if bot.Agent == "" {
			bot.Agent = "claude"
		}
	}
	if strings.TrimSpace(bot.ReplyFormat) == "" {
		bot.ReplyFormat = "stream"
	}
	if strings.TrimSpace(bot.Access.DMMode) == "" {
		bot.Access = defaultAccessPolicy(bot.Platform)
	}

	b.mu.Lock()
	cp := bot
	b.bots[cp.ID] = &cp
	if st, ok := b.botStatuses[cp.ID]; !ok || st == nil {
		state := "stopped"
		if cp.Enabled {
			state = "connecting"
		}
		b.botStatuses[cp.ID] = &BotStatus{
			State:       state,
			Transport:   cp.Transport,
			LastChecked: now,
		}
	} else {
		st.Transport = cp.Transport
	}
	b.mu.Unlock()
	b.saveBots(ctx)
	return cp
}

func (b *imBridge) removeBot(ctx context.Context, botID string) bool {
	b.stopBotRuntime(botID)
	b.mu.Lock()
	_, ok := b.bots[botID]
	if ok {
		delete(b.bots, botID)
		delete(b.botStatuses, botID)
		for tid, r := range b.routesByThread {
			if r.BotID == botID {
				delete(b.routesByThread, tid)
				delete(b.routesByChat, chatRouteKey(r.BotID, r.Channel, r.ChatID))
			}
		}
	}
	b.mu.Unlock()
	if ok {
		b.saveBots(ctx)
		b.saveRoutes(ctx)
	}
	return ok
}

func (b *imBridge) getBot(botID string) (BotConfig, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	bt, ok := b.bots[botID]
	if !ok || bt == nil {
		return BotConfig{}, false
	}
	return *bt, true
}

func (b *imBridge) getBotStatus(botID string) BotStatus {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if st, ok := b.botStatuses[botID]; ok && st != nil {
		return *st
	}
	return BotStatus{State: "stopped"}
}

func (b *imBridge) setBotStatus(botID, state, lastErr, identity string) {
	b.mu.Lock()
	st, ok := b.botStatuses[botID]
	if !ok || st == nil {
		st = &BotStatus{}
		b.botStatuses[botID] = st
	}
	if state != "" {
		st.State = state
	}
	st.LastChecked = time.Now().UTC()
	st.LastError = lastErr
	if identity != "" {
		st.BotIdentity = identity
	}
	if bt := b.bots[botID]; bt != nil && st.Transport == "" {
		st.Transport = bt.Transport
	}
	b.mu.Unlock()
}

func (b *imBridge) listAllBots() []BotConfig {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]BotConfig, 0, len(b.bots))
	for _, bt := range b.bots {
		out = append(out, *bt)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (b *imBridge) listBotsByPlatform(p imPlatform) []BotConfig {
	all := b.listAllBots()
	var out []BotConfig
	for _, bt := range all {
		if bt.Platform == p {
			out = append(out, bt)
		}
	}
	return out
}

func (b *imBridge) botCounts() (online int, total int, byPlatform map[imPlatform]int) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	byPlatform = make(map[imPlatform]int)
	for id, bt := range b.bots {
		total++
		byPlatform[bt.Platform]++
		if st := b.botStatuses[id]; st != nil && st.State == "running" {
			online++
		}
	}
	return online, total, byPlatform
}

// recordGroupMessage stores an incoming group message in the rolling history buffer.
func (b *imBridge) recordGroupMessage(ctx context.Context, rec GroupMessageRecord) {
	b.mu.Lock()
	if !b.global.GroupHistoryEnabled {
		b.mu.Unlock()
		return
	}
	if rec.ID == "" {
		rec.ID = newShortID("gm")
	}
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now().UTC()
	}
	b.groupHistory = append(b.groupHistory, rec)
	b.pruneGroupHistoryLocked(time.Now().UTC())
	b.mu.Unlock()
	b.saveGroupHistory(ctx)
}

func (b *imBridge) pruneGroupHistoryLocked(now time.Time) {
	days := b.global.GroupHistoryDays
	if days <= 0 {
		days = 14
	}
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
	kept := b.groupHistory[:0]
	for _, m := range b.groupHistory {
		if !m.Timestamp.Before(cutoff) {
			kept = append(kept, m)
		}
	}
	if len(kept) > maxGroupHistoryRecords {
		kept = kept[len(kept)-maxGroupHistoryRecords:]
	}
	b.groupHistory = kept
}

func (b *imBridge) queryGroupHistory(platform imPlatform, groupID string, limit int) []GroupMessageRecord {
	if limit <= 0 {
		limit = 20
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	var matched []GroupMessageRecord
	for _, m := range b.groupHistory {
		if m.Platform == platform && (groupID == "" || m.GroupID == groupID) {
			matched = append(matched, m)
		}
	}
	if len(matched) > limit {
		matched = matched[len(matched)-limit:]
	}
	return matched
}

func (b *imBridge) listDeferred() []DeferredDelivery {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]DeferredDelivery, 0, len(b.deferred))
	for _, d := range b.deferred {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	if len(out) > maxDeferredRecords {
		out = out[:maxDeferredRecords]
	}
	return out
}

func (b *imBridge) enqueueDeferred(ctx context.Context, d DeferredDelivery) DeferredDelivery {
	now := time.Now().UTC()
	if d.ID == "" {
		d.ID = newShortID("def")
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = now
	}
	if d.MaxAttempts <= 0 {
		b.mu.RLock()
		d.MaxAttempts = max(1, b.global.DeferredRetryMax)
		b.mu.RUnlock()
	}
	if d.State == "" {
		d.State = "pending"
	}
	if d.NextRetryAt.IsZero() {
		d.NextRetryAt = now.Add(5 * time.Second)
	}
	b.mu.Lock()
	cp := d
	b.deferred[cp.ID] = &cp
	b.mu.Unlock()
	b.saveDeferred(ctx)
	return cp
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	kvCollectionState = "linear_tracker_state"
	kvKeyStateV2      = "state_v2"
)

type kvBackend interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

func (tp *trackerPlugin) loadPersisted(ctx context.Context) {
	if tp.kv == nil {
		return
	}
	raw, _, found, err := tp.kv.KVGet(ctx, kvCollectionState, kvKeyStateV2)
	if err != nil || !found || len(raw) == 0 {
		return
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		return
	}
	tp.mu.Lock()
	defer tp.mu.Unlock()
	if st.Sources != nil {
		for k, v := range st.Sources {
			if isValidSource(k) {
				tp.sources[k] = v
			}
		}
	}
	if st.RemoteRecords != nil {
		for k, recs := range st.RemoteRecords {
			if isValidSource(k) && k != sourceLocal {
				tp.remoteRecords[k] = recs
			}
		}
	}
	tp.localRecords = st.LocalRecords
	tp.localSeq = st.LocalSeq
	tp.hideDemos = st.HideDemos
	tp.features = st.Features
	if strings.TrimSpace(tp.features.PromptStyle) == "" {
		tp.features.PromptStyle = "detailed"
	}
}

func (tp *trackerPlugin) savePersisted(ctx context.Context) {
	if tp.kv == nil {
		return
	}
	tp.mu.RLock()
	st := persistedState{
		Sources:       make(map[sourceKind]sourceConfig, len(tp.sources)),
		RemoteRecords: make(map[sourceKind][]trackerRecord, len(tp.remoteRecords)),
		LocalRecords:  append([]trackerRecord(nil), tp.localRecords...),
		LocalSeq:      tp.localSeq,
		HideDemos:     tp.hideDemos,
		Features:      tp.features,
	}
	for k, v := range tp.sources {
		st.Sources[k] = v
	}
	for k, v := range tp.remoteRecords {
		if len(v) > 0 {
			st.RemoteRecords[k] = append([]trackerRecord(nil), v...)
		}
	}
	tp.mu.RUnlock()

	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	_, _ = tp.kv.KVPut(ctx, kvCollectionState, kvKeyStateV2, b, nil, 0)
}

// applyLegacyConfig migrates legacy v1.0.x config_schema values (provider,
// api_token, team_key) into the new per-source config map if not already set.
func (tp *trackerPlugin) applyLegacyConfig(raw map[string]any) bool {
	if len(raw) == 0 {
		return false
	}
	provStr := strings.ToLower(strings.TrimSpace(fmt.Sprint(raw["provider"])))
	token := strings.TrimSpace(stringVal(raw["api_token"]))
	team := strings.TrimSpace(stringVal(raw["team_key"]))
	if token == "" && team == "" {
		return false
	}
	kind := sourceLinear
	switch provStr {
	case "gitlab":
		kind = sourceGitLab
	case "github":
		kind = sourceGitHub
	case "local":
		kind = sourceLocal
	}
	tp.mu.Lock()
	defer tp.mu.Unlock()
	cur := tp.sources[kind]
	changed := false
	if cur.APIToken == "" && token != "" {
		cur.APIToken = token
		cur.Enabled = true
		changed = true
	}
	if cur.Target == "" && team != "" {
		cur.Target = team
		changed = true
	}
	if changed {
		tp.sources[kind] = cur
		tp.ui.SelectedSource = kind
	}
	return changed
}

func stringVal(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// allRecordsLocked aggregates enabled remote synced records + local records,
// falling back to the 3 built-in starter samples only when no real records
// exist yet and the user hasn't dismissed demos.
func (tp *trackerPlugin) allRecordsLocked() []trackerRecord {
	var out []trackerRecord
	order := []sourceKind{sourceLinear, sourceGitHub, sourceGitLab}
	hasReal := false
	for _, src := range order {
		cfg := tp.sources[src]
		if !cfg.Enabled {
			continue
		}
		recs := tp.remoteRecords[src]
		if len(recs) > 0 {
			hasReal = true
			out = append(out, recs...)
		}
	}
	if len(tp.localRecords) > 0 {
		hasReal = true
		out = append(out, tp.localRecords...)
	}
	if !hasReal && !tp.hideDemos {
		out = append(out, defaultDemoRecords()...)
	}
	return out
}

func (tp *trackerPlugin) activeRemoteSourcesLocked() (configured, enabled int) {
	for _, src := range []sourceKind{sourceLinear, sourceGitHub, sourceGitLab} {
		cfg := tp.sources[src]
		if cfg.isConfigured(src) {
			configured++
			if cfg.Enabled {
				enabled++
			}
		}
	}
	return configured, enabled
}

func (tp *trackerPlugin) addLocalRecord(kind, customID, title, priority, desc string) trackerRecord {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != "pr" {
		kind = "issue"
	}
	priority = strings.TrimSpace(priority)
	if priority == "" {
		priority = "Medium"
	}
	title = strings.TrimSpace(title)
	desc = strings.TrimSpace(desc)

	tp.mu.Lock()
	defer tp.mu.Unlock()
	id := strings.TrimSpace(customID)
	if id == "" {
		tp.localSeq++
		prefix := strings.ToUpper(strings.TrimSpace(tp.sources[sourceLocal].Target))
		if prefix == "" {
			prefix = "LOCAL"
		}
		if kind == "pr" {
			id = fmt.Sprintf("PR-%d", tp.localSeq)
		} else {
			id = fmt.Sprintf("%s-%d", prefix, tp.localSeq)
		}
	}
	status := "Todo"
	if kind == "pr" {
		status = "Open"
	}
	rec := trackerRecord{
		Kind:        kind,
		ID:          id,
		Title:       title,
		Status:      status,
		Priority:    priority,
		Assignee:    "me",
		Description: desc,
		Source:      sourceLocal,
		UpdatedAt:   time.Now().UTC(),
	}
	tp.localRecords = append([]trackerRecord{rec}, tp.localRecords...)
	return rec
}

func (tp *trackerPlugin) cycleRecordStatus(id string) (trackerRecord, bool) {
	tp.mu.Lock()
	defer tp.mu.Unlock()
	for i := range tp.localRecords {
		if tp.localRecords[i].ID == id {
			tp.localRecords[i].Status = nextCycledStatus(tp.localRecords[i].Kind, tp.localRecords[i].Status)
			tp.localRecords[i].UpdatedAt = time.Now().UTC()
			return tp.localRecords[i], true
		}
	}
	for src, list := range tp.remoteRecords {
		for i := range list {
			if list[i].ID == id {
				list[i].Status = nextCycledStatus(list[i].Kind, list[i].Status)
				tp.remoteRecords[src] = list
				return list[i], true
			}
		}
	}
	return trackerRecord{}, false
}

func (tp *trackerPlugin) deleteLocalRecord(id string) bool {
	tp.mu.Lock()
	defer tp.mu.Unlock()
	for i := range tp.localRecords {
		if tp.localRecords[i].ID == id {
			tp.localRecords = append(tp.localRecords[:i], tp.localRecords[i+1:]...)
			return true
		}
	}
	return false
}

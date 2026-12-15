package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func (s *taskScheduler) HasNativeHost() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hostDispatchFn != nil && !s.cfg.CustomServerURL && s.cfg.Token == ""
}

func (s *taskScheduler) EffectiveDefaultTimezone() string {
	s.mu.Lock()
	tz := strings.TrimSpace(s.cfg.DefaultTimezone)
	s.mu.Unlock()
	if tz != "" {
		return tz
	}
	return defaultTimezone()
}

func (s *taskScheduler) inQuietHours(now time.Time, cfg schedulerConfig) bool {
	tz := strings.TrimSpace(cfg.DefaultTimezone)
	if tz == "" {
		tz = defaultTimezone()
	}
	h := now.In(loadLocationOrLocal(tz)).Hour()
	start := cfg.QuietStartHour
	end := cfg.QuietEndHour
	if start == end {
		return false
	}
	if start < end {
		return h >= start && h < end
	}
	return h >= start || h < end
}

func (s *taskScheduler) UpdateSettings(mut func(*schedulerConfig)) schedulerConfig {
	s.mu.Lock()
	cfg := s.cfg
	if mut != nil {
		mut(&cfg)
	}
	cfg = normalizeSchedulerConfig(cfg)
	s.cfg = cfg
	if len(s.history) > cfg.HistoryRetentionLimit {
		s.history = s.history[len(s.history)-cfg.HistoryRetentionLimit:]
	}
	raw, kv := s.snapshotStateLocked()
	s.mu.Unlock()
	s.persist(raw, kv)
	return cfg
}

func (s *taskScheduler) BulkSetEnabled(enabled bool) int {
	now := s.now().UTC()
	s.mu.Lock()
	changed := 0
	for _, t := range s.tasks {
		if t.Enabled == enabled {
			continue
		}
		if enabled && t.Kind == ScheduleAt && t.RunAt != nil && t.RunAt.Before(now) {
			continue
		}
		t.Enabled = enabled
		t.UpdatedAt = now
		if enabled {
			t.ConsecutiveErrors = 0
			if t.NextRunAt == nil || t.NextRunAt.Before(now) {
				if next, err := computeNextSchedule(*t, now); err == nil && next != nil {
					t.NextRunAt = next
				}
			}
		}
		changed++
	}
	raw, kv := s.snapshotStateLocked()
	s.mu.Unlock()
	if changed > 0 {
		s.persist(raw, kv)
	}
	return changed
}

func (s *taskScheduler) BulkApplyAgent(agent, model string) int {
	agent = strings.TrimSpace(agent)
	model = strings.TrimSpace(model)
	if agent == "" {
		return 0
	}
	now := s.now().UTC()
	s.mu.Lock()
	changed := 0
	for _, t := range s.tasks {
		if strings.EqualFold(t.Agent, agent) && t.Model == model {
			continue
		}
		t.Agent = agent
		t.Model = model
		t.UpdatedAt = now
		changed++
	}
	raw, kv := s.snapshotStateLocked()
	s.mu.Unlock()
	if changed > 0 {
		s.persist(raw, kv)
	}
	return changed
}

func (s *taskScheduler) InspectLockFiles() (total int, stale int, lockDir string) {
	lockDir = s.lockDir
	entries, err := os.ReadDir(lockDir)
	if err != nil {
		return 0, 0, lockDir
	}
	now := s.now()
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".lock") {
			continue
		}
		total++
		if info, err := ent.Info(); err == nil && now.Sub(info.ModTime()) > staleLockTTL {
			stale++
		}
	}
	return total, stale, lockDir
}

func (s *taskScheduler) CleanStaleLocks(forceAll bool) int {
	entries, err := os.ReadDir(s.lockDir)
	if err != nil {
		return 0
	}
	now := s.now()
	removed := 0
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".lock") {
			continue
		}
		if !forceAll {
			info, err := ent.Info()
			if err != nil || now.Sub(info.ModTime()) <= staleLockTTL {
				continue
			}
		}
		if os.Remove(filepath.Join(s.lockDir, ent.Name())) == nil {
			removed++
		}
	}
	return removed
}

type tasksBackupPayload struct {
	Version    int              `json:"version"`
	ExportedAt time.Time        `json:"exported_at"`
	Settings   schedulerConfig  `json:"settings"`
	Tasks      []ScheduledTask  `json:"tasks"`
}

func (s *taskScheduler) ExportBackupJSON() string {
	tasks := s.ListTasks()
	cfg := s.Config()
	// Strip secret token from exported clipboard JSON for safety.
	cfg.Token = ""
	payload := tasksBackupPayload{
		Version:    2,
		ExportedAt: s.now().UTC(),
		Settings:   cfg,
		Tasks:      tasks,
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func (s *taskScheduler) ImportBackupJSON(raw string) (imported int, skipped int, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, 0, errors.New("请先粘贴需要导入的 JSON 备份内容")
	}
	var payload tasksBackupPayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return 0, 0, fmt.Errorf("JSON 格式无效：%w", err)
	}
	now := s.now().UTC()
	existing := s.ListTasks()
	seenIDs := make(map[string]bool, len(existing))
	seenNames := make(map[string]bool, len(existing))
	for _, t := range existing {
		seenIDs[t.ID] = true
		seenNames[strings.ToLower(strings.TrimSpace(t.Name))] = true
	}

	s.mu.Lock()
	for _, in := range payload.Tasks {
		nameKey := strings.ToLower(strings.TrimSpace(in.Name))
		if (in.ID != "" && seenIDs[in.ID]) || (nameKey != "" && seenNames[nameKey]) {
			skipped++
			continue
		}
		cp := in
		if err := s.normalizeAndComputeNext(&cp, now); err != nil {
			skipped++
			continue
		}
		if strings.TrimSpace(cp.ID) == "" {
			s.seq++
			cp.ID = fmt.Sprintf("task-%d-%d", now.Unix(), s.seq)
		}
		if cp.Agent == "" {
			cp.Agent = s.cfg.DefaultAgent
		}
		if cp.CreatedAt.IsZero() {
			cp.CreatedAt = now
		}
		cp.UpdatedAt = now
		s.tasks[cp.ID] = &cp
		seenIDs[cp.ID] = true
		if nameKey != "" {
			seenNames[nameKey] = true
		}
		imported++
	}
	rawState, kv := s.snapshotStateLocked()
	s.mu.Unlock()
	if imported > 0 {
		s.persist(rawState, kv)
	}
	return imported, skipped, nil
}

func (s *taskScheduler) TestRemoteConnection(ctx context.Context, rawURL, token string) (string, error) {
	target := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if target == "" {
		target = defaultServerURL
	}
	s.mu.Lock()
	client := s.client
	s.mu.Unlock()
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      time.Now().UnixNano(),
		"method":  "workspace.list",
		"params":  map[string]any{},
	})
	tctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodPost, target+"/api/v1/desktop/rpc", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(token) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	}
	started := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	ms := time.Since(started).Milliseconds()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return fmt.Sprintf("连接成功（HTTP %d · %dms）", resp.StatusCode, ms), nil
	}
	return "", fmt.Errorf("服务返回 HTTP %d（%dms）", resp.StatusCode, ms)
}

func fallbackEnabledAgents() []sidecar.EnabledAgentSummary {
	return []sidecar.EnabledAgentSummary{
		{ID: "claude", Name: "Claude Code"},
		{ID: "codex", Name: "Codex"},
		{ID: "antigravity", Name: "Antigravity"},
		{ID: "gemini", Name: "Gemini CLI"},
	}
}

func (s *taskScheduler) WorkspaceSnapshotData(ctx context.Context) ([]string, []sidecar.EnabledAgentSummary) {
	s.mu.Lock()
	fn := s.workspaceInfoFn
	if time.Since(s.cachedSnapAt) < 3*time.Second && len(s.cachedAgents) > 0 {
		repos := append([]string(nil), s.cachedRepos...)
		agents := append([]sidecar.EnabledAgentSummary(nil), s.cachedAgents...)
		s.mu.Unlock()
		return repos, agents
	}
	s.mu.Unlock()

	if fn != nil {
		cctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		if snap, err := fn(cctx); err == nil && snap != nil {
			repos := make([]string, 0, len(snap.Repos))
			seen := make(map[string]bool, len(snap.Repos))
			for _, r := range snap.Repos {
				n := strings.TrimSpace(r.Name)
				if n == "" || seen[n] {
					continue
				}
				seen[n] = true
				repos = append(repos, n)
			}
			agents := make([]sidecar.EnabledAgentSummary, 0, len(snap.EnabledAgents))
			for _, ag := range snap.EnabledAgents {
				if strings.TrimSpace(ag.ID) == "" {
					continue
				}
				agents = append(agents, ag)
			}
			if len(agents) == 0 {
				agents = fallbackEnabledAgents()
			}
			s.mu.Lock()
			s.cachedRepos = repos
			s.cachedAgents = agents
			s.cachedSnapAt = time.Now()
			s.mu.Unlock()
			return repos, agents
		}
	}

	s.mu.Lock()
	repos := append([]string(nil), s.cachedRepos...)
	agents := append([]sidecar.EnabledAgentSummary(nil), s.cachedAgents...)
	s.mu.Unlock()
	if len(agents) == 0 {
		agents = fallbackEnabledAgents()
	}
	return repos, agents
}

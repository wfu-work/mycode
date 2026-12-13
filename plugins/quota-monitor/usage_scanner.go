package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxUsageScanFiles = 2000
	maxUsageFileBytes = 32 << 20
	maxJSONLLineBytes = 4 << 20
)

type usageEvent struct {
	Provider   string
	Model      string
	Timestamp  time.Time
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
	CostUSD    float64
	DedupKey   string
}

type cachedUsageFile struct {
	modTime time.Time
	size    int64
	events  []usageEvent
}

// ModelUsageRow summarizes aggregated token counts and estimated USD spend for one model.
type ModelUsageRow struct {
	Provider    string  `json:"provider"`
	Model       string  `json:"model"`
	Input       int64   `json:"input_tokens"`
	Output      int64   `json:"output_tokens"`
	Cached      int64   `json:"cached_tokens"`
	TotalTokens int64   `json:"total_tokens"`
	CostUSD     float64 `json:"cost_usd"`
	Turns       int     `json:"turns"`
}

// DailyUsageRow summarizes one calendar day's aggregate token and cost activity.
type DailyUsageRow struct {
	Date        string  `json:"date"`
	TotalTokens int64   `json:"total_tokens"`
	CostUSD     float64 `json:"cost_usd"`
	Turns       int     `json:"turns"`
}

// UsageSnapshot holds the aggregated offline multi-agent usage report.
type UsageSnapshot struct {
	ScannedAt   time.Time       `json:"scanned_at"`
	TodayTokens int64           `json:"today_tokens"`
	TodayCost   float64         `json:"today_cost_usd"`
	WeekTokens  int64           `json:"week_tokens"`
	WeekCost    float64         `json:"week_cost_usd"`
	MonthTokens int64           `json:"month_tokens"`
	MonthCost   float64         `json:"month_cost_usd"`
	TotalTokens int64           `json:"total_tokens"`
	TotalCost   float64         `json:"total_cost_usd"`
	ByModel     []ModelUsageRow `json:"by_model"`
	Daily       []DailyUsageRow `json:"daily"`
	FilesParsed int             `json:"files_parsed"`
	CacheHits   int             `json:"cache_hits"`
}

// UsageScanner incrementally scans local Claude, Codex, and Gemini/Antigravity
// session logs using an in-memory (mtime, size) cache so historical files are
// never re-parsed unless modified.
type UsageScanner struct {
	mu    sync.Mutex
	home  string
	nowFn func() time.Time
	cache map[string]cachedUsageFile
	last  UsageSnapshot
}

func newUsageScanner(home string) *UsageScanner {
	return &UsageScanner{
		home:  home,
		nowFn: time.Now,
		cache: make(map[string]cachedUsageFile),
	}
}

func (s *UsageScanner) Scan() UsageSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if s.nowFn != nil {
		now = s.nowFn()
	}
	seenFiles := make(map[string]bool)
	var allEvents []usageEvent
	filesParsed := 0
	cacheHits := 0
	totalFiles := 0

	scanRoot := func(dir, provider string, match func(name string) bool, parse func(path string) []usageEvent) {
		if dir == "" {
			return
		}
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			return
		}
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if totalFiles >= maxUsageScanFiles {
				return filepath.SkipAll
			}
			if !match(strings.ToLower(d.Name())) {
				return nil
			}
			info, statErr := d.Info()
			if statErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxUsageFileBytes {
				return nil
			}
			totalFiles++
			seenFiles[path] = true
			if cached, ok := s.cache[path]; ok && cached.size == info.Size() && cached.modTime.Equal(info.ModTime()) {
				cacheHits++
				allEvents = append(allEvents, cached.events...)
				return nil
			}
			events := parse(path)
			s.cache[path] = cachedUsageFile{
				modTime: info.ModTime(),
				size:    info.Size(),
				events:  events,
			}
			filesParsed++
			allEvents = append(allEvents, events...)
			return nil
		})
	}

	if s.home != "" {
		scanRoot(filepath.Join(s.home, ".claude", "projects"), "claude",
			func(n string) bool { return strings.HasSuffix(n, ".jsonl") }, parseClaudeJSONL)
		scanRoot(filepath.Join(s.home, ".codex", "sessions"), "codex",
			func(n string) bool { return strings.HasSuffix(n, ".jsonl") }, parseCodexJSONL)
		scanRoot(filepath.Join(s.home, ".gemini"), "gemini",
			func(n string) bool { return strings.HasSuffix(n, ".json") || strings.HasSuffix(n, ".jsonl") }, parseGeminiLog)
	}

	// Prune deleted files from cache.
	for path := range s.cache {
		if !seenFiles[path] {
			delete(s.cache, path)
		}
	}

	snap := aggregateUsage(allEvents, now)
	snap.FilesParsed = filesParsed
	snap.CacheHits = cacheHits
	s.last = snap
	return snap
}

func aggregateUsage(events []usageEvent, now time.Time) UsageSnapshot {
	snap := UsageSnapshot{ScannedAt: now.UTC()}
	todayKey := now.Format("2006-01-02")
	weekCutoff := now.AddDate(0, 0, -6)
	weekCutoff = time.Date(weekCutoff.Year(), weekCutoff.Month(), weekCutoff.Day(), 0, 0, 0, 0, now.Location())
	monthCutoff := now.AddDate(0, 0, -29)
	monthCutoff = time.Date(monthCutoff.Year(), monthCutoff.Month(), monthCutoff.Day(), 0, 0, 0, 0, now.Location())

	dedup := make(map[string]bool)
	modelMap := make(map[string]*ModelUsageRow)
	dailyMap := make(map[string]*DailyUsageRow)

	for _, ev := range events {
		if ev.DedupKey != "" {
			if dedup[ev.DedupKey] {
				continue
			}
			dedup[ev.DedupKey] = true
		}
		tot := ev.Input + ev.Output + ev.CacheRead + ev.CacheWrite
		if tot <= 0 {
			continue
		}
		cost := ev.CostUSD
		if cost <= 0 {
			cost = estimateCostUSD(ev.Model, ev.Input, ev.Output, ev.CacheRead, ev.CacheWrite)
		}

		snap.TotalTokens += tot
		snap.TotalCost += cost

		ts := ev.Timestamp
		if ts.IsZero() {
			ts = now
		}
		localTS := ts.In(now.Location())
		dayKey := localTS.Format("2006-01-02")
		if dayKey == todayKey {
			snap.TodayTokens += tot
			snap.TodayCost += cost
		}
		if !localTS.Before(weekCutoff) {
			snap.WeekTokens += tot
			snap.WeekCost += cost
			dr := dailyMap[dayKey]
			if dr == nil {
				dr = &DailyUsageRow{Date: dayKey}
				dailyMap[dayKey] = dr
			}
			dr.TotalTokens += tot
			dr.CostUSD += cost
			dr.Turns++
		}
		if !localTS.Before(monthCutoff) {
			snap.MonthTokens += tot
			snap.MonthCost += cost
		}

		modelName := strings.TrimSpace(ev.Model)
		if modelName == "" {
			modelName = ev.Provider + "/default"
		}
		mKey := ev.Provider + "|" + modelName
		mr := modelMap[mKey]
		if mr == nil {
			mr = &ModelUsageRow{Provider: ev.Provider, Model: modelName}
			modelMap[mKey] = mr
		}
		mr.Input += ev.Input
		mr.Output += ev.Output
		mr.Cached += ev.CacheRead + ev.CacheWrite
		mr.TotalTokens += tot
		mr.CostUSD += cost
		mr.Turns++
	}

	for _, mr := range modelMap {
		snap.ByModel = append(snap.ByModel, *mr)
	}
	sort.Slice(snap.ByModel, func(i, j int) bool {
		if snap.ByModel[i].CostUSD != snap.ByModel[j].CostUSD {
			return snap.ByModel[i].CostUSD > snap.ByModel[j].CostUSD
		}
		return snap.ByModel[i].TotalTokens > snap.ByModel[j].TotalTokens
	})

	for _, dr := range dailyMap {
		snap.Daily = append(snap.Daily, *dr)
	}
	sort.Slice(snap.Daily, func(i, j int) bool {
		return snap.Daily[i].Date > snap.Daily[j].Date
	})
	return snap
}

func parseClaudeJSONL(path string) []usageEvent {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var out []usageEvent
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), maxJSONLLineBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || !strings.Contains(line, `"usage"`) {
			continue
		}
		var rec struct {
			Timestamp string  `json:"timestamp"`
			RequestID string  `json:"requestId"`
			CostUSD   float64 `json:"costUSD"`
			Message   *struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Usage *struct {
					InputTokens              int64 `json:"input_tokens"`
					OutputTokens             int64 `json:"output_tokens"`
					CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
					CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil || rec.Message == nil || rec.Message.Usage == nil {
			continue
		}
		u := rec.Message.Usage
		if u.InputTokens+u.OutputTokens+u.CacheReadInputTokens+u.CacheCreationInputTokens <= 0 {
			continue
		}
		ts, _ := time.Parse(time.RFC3339Nano, rec.Timestamp)
		dedup := ""
		if rec.Message.ID != "" {
			dedup = "claude:" + rec.Message.ID
		} else if rec.RequestID != "" {
			dedup = "claude:" + rec.RequestID
		}
		out = append(out, usageEvent{
			Provider:   "claude",
			Model:      rec.Message.Model,
			Timestamp:  ts,
			Input:      u.InputTokens,
			Output:     u.OutputTokens,
			CacheRead:  u.CacheReadInputTokens,
			CacheWrite: u.CacheCreationInputTokens,
			CostUSD:    rec.CostUSD,
			DedupKey:   dedup,
		})
	}
	return out
}

func parseCodexJSONL(path string) []usageEvent {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var out []usageEvent
	currentModel := "gpt-5-codex"
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 32*1024), maxJSONLLineBytes)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec struct {
			Timestamp string `json:"timestamp"`
			Type      string `json:"type"`
			Payload   struct {
				Type  string `json:"type"`
				Model string `json:"model"`
				Info  *struct {
					LastTokenUsage *struct {
						InputTokens           int64 `json:"input_tokens"`
						CachedInputTokens     int64 `json:"cached_input_tokens"`
						OutputTokens          int64 `json:"output_tokens"`
						ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
					} `json:"last_token_usage"`
				} `json:"info"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if rec.Payload.Model != "" {
			currentModel = rec.Payload.Model
		}
		if rec.Payload.Info == nil || rec.Payload.Info.LastTokenUsage == nil {
			continue
		}
		u := rec.Payload.Info.LastTokenUsage
		inTok := max(int64(0), u.InputTokens-u.CachedInputTokens)
		outTok := u.OutputTokens + u.ReasoningOutputTokens
		if inTok+outTok+u.CachedInputTokens <= 0 {
			continue
		}
		ts, _ := time.Parse(time.RFC3339Nano, rec.Timestamp)
		out = append(out, usageEvent{
			Provider:  "codex",
			Model:     currentModel,
			Timestamp: ts,
			Input:     inTok,
			Output:    outTok,
			CacheRead: u.CachedInputTokens,
			DedupKey:  fmt.Sprintf("codex:%s:%d", filepath.Base(path), lineNo),
		})
	}
	return out
}

func parseGeminiLog(path string) []usageEvent {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil
	}
	// Support Gemini chat JSON files containing `messages: [{model, timestamp, tokens/usageMetadata}]`.
	var chatDoc struct {
		Messages []struct {
			ID        string `json:"id"`
			Model     string `json:"model"`
			Timestamp string `json:"timestamp"`
			Tokens    *struct {
				Input  int64 `json:"input"`
				Output int64 `json:"output"`
				Cached int64 `json:"cached"`
			} `json:"tokens"`
			UsageMetadata *struct {
				PromptTokenCount        int64 `json:"promptTokenCount"`
				CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
				CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
			} `json:"usageMetadata"`
		} `json:"messages"`
	}
	if json.Unmarshal(raw, &chatDoc) == nil && len(chatDoc.Messages) > 0 {
		var out []usageEvent
		for idx, m := range chatDoc.Messages {
			var inTok, outTok, cached int64
			if m.Tokens != nil {
				inTok, outTok, cached = m.Tokens.Input, m.Tokens.Output, m.Tokens.Cached
			} else if m.UsageMetadata != nil {
				inTok = m.UsageMetadata.PromptTokenCount
				outTok = m.UsageMetadata.CandidatesTokenCount
				cached = m.UsageMetadata.CachedContentTokenCount
			}
			if inTok+outTok+cached <= 0 {
				continue
			}
			ts, _ := time.Parse(time.RFC3339Nano, m.Timestamp)
			model := m.Model
			if model == "" {
				model = "gemini-2.5-pro"
			}
			key := m.ID
			if key == "" {
				key = fmt.Sprintf("%s:%d", filepath.Base(path), idx)
			}
			out = append(out, usageEvent{
				Provider:  "gemini",
				Model:     model,
				Timestamp: ts,
				Input:     inTok,
				Output:    outTok,
				CacheRead: cached,
				DedupKey:  "gemini:" + key,
			})
		}
		return out
	}
	return nil
}

func formatCompactTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func formatUSD(v float64) string {
	if v < 0.01 && v > 0 {
		return fmt.Sprintf("$%.4f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

// Package telemetry provides a shared, privacy-preserving AI token usage
// collector and idempotent HTTP rollup reporter for MyCode Desktop (mobile-sync)
// and headless mycode-serve hosts.
//
// Privacy boundary: ONLY aggregated numeric token/cost rollup buckets
// (UTC hour/day, canonical agent, model, token counts, turns, estimated USD)
// are ever emitted. Zero prompts, zero conversation titles, zero source code,
// and zero file paths leave the host.
package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/pricing"
	"github.com/wfu/mycode/sdk/plugin-go/sessionlog"
)

const (
	// PluginID is the official mycode-server built-in plugin identifier.
	PluginID = "mycode-token-analytics"

	// IngestPath is the plugin HTTP bridge path on mycode-server authenticated
	// with the paired host's Bearer mcs_* relay secret.
	IngestPath = "/api/plugins/" + PluginID + "/http/ingest"

	SchemaVersion = 1

	GranularityHour = "hour"
	GranularityDay  = "day"

	defaultSyncInterval     = 5 * time.Minute
	defaultInitialDelay     = 3 * time.Second
	defaultReconcileEvery   = 60 * time.Minute
	defaultDisabledBackoff  = 30 * time.Minute
	defaultHourlyWindowDays = 7
	defaultMaxRetentionDays = 365
	defaultMaxBatchBuckets  = 1500
	maxThreadFileBytes      = 64 << 20
)

// Bucket is one idempotent rollup cell uniquely keyed per host by
// (Bucket, Granularity, Agent, Model).
type Bucket struct {
	Bucket          string  `json:"bucket"`      // UTC "2006-01-02T15" (hour) or "2006-01-02" (day)
	Granularity     string  `json:"granularity"` // "hour" | "day"
	Agent           string  `json:"agent"`       // canonical lowercase agent ID: "claude", "codex", "antigravity", "gemini", ...
	Model           string  `json:"model"`
	InputTokens     int64   `json:"input_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	ThinkingTokens  int64   `json:"thinking_tokens,omitempty"`
	CacheReadTokens int64   `json:"cache_read_tokens,omitempty"`
	CacheWriteToks  int64   `json:"cache_write_tokens,omitempty"`
	Turns           int     `json:"turns"`
	CostUSD         float64 `json:"cost_usd"`
	CacheSavingsUSD float64 `json:"cache_savings_usd,omitempty"`
}

// Key returns the deterministic composite identity for a bucket cell.
func (b Bucket) Key() string {
	return b.Granularity + "\x00" + b.Bucket + "\x00" + b.Agent + "\x00" + b.Model
}

// TotalTokens returns the combined token volume across all token classes.
func (b Bucket) TotalTokens() int64 {
	return b.InputTokens + b.OutputTokens + b.ThinkingTokens + b.CacheReadTokens + b.CacheWriteToks
}

func (b Bucket) equalValues(other Bucket) bool {
	return b.Bucket == other.Bucket &&
		b.Granularity == other.Granularity &&
		b.Agent == other.Agent &&
		b.Model == other.Model &&
		b.InputTokens == other.InputTokens &&
		b.OutputTokens == other.OutputTokens &&
		b.ThinkingTokens == other.ThinkingTokens &&
		b.CacheReadTokens == other.CacheReadTokens &&
		b.CacheWriteToks == other.CacheWriteToks &&
		b.Turns == other.Turns &&
		math.Abs(b.CostUSD-other.CostUSD) < 1e-6 &&
		math.Abs(b.CacheSavingsUSD-other.CacheSavingsUSD) < 1e-6
}

// IngestPayload is the wire payload POSTed to mycode-server's token-analytics plugin.
type IngestPayload struct {
	SchemaVersion int       `json:"schema_version"`
	SentAt        time.Time `json:"sent_at"`
	ClientVersion string    `json:"client_version,omitempty"`
	TZOffsetMin   int       `json:"host_tz_offset_min"`
	Sources       []string  `json:"sources,omitempty"`
	Buckets       []Bucket  `json:"buckets"`
}

// CollectResult holds the result of one local incremental scan.
type CollectResult struct {
	Buckets             []Bucket
	Sources             []string
	CLILogsScanned      int
	MyCodeThreadsLoaded int
	ScannedAt           time.Time
}

// CollectorOptions configures local usage collection.
type CollectorOptions struct {
	HomeDir               string
	DataDir               string
	IncludeCLILogs        *bool
	IncludeMyCodeSessions *bool
	HourlyWindowDays      int
	MaxRetentionDays      int
	MaxCLIFiles           int
	Now                   func() time.Time
}

type cachedThreadUsage struct {
	ModTime   time.Time
	Size      int64
	SessionID string
	Records   []rawUsageRecord
}

type rawUsageRecord struct {
	Timestamp      time.Time
	Agent          string
	Model          string
	SessionID      string
	InputTokens    int64
	OutputTokens   int64
	ThinkingTokens int64
	CacheRead      int64
	CacheWrite     int64
	CostUSD        float64
	CacheSavings   float64
}

// Collector incrementally gathers usage events from both local CLI logs
// (Claude Code, Codex, Gemini/Antigravity) and MyCode's own persisted threads,
// deduplicating overlapping CLI sessions and rolling them up into UTC buckets.
type Collector struct {
	mu                    sync.Mutex
	homeDir               string
	dataDir               string
	includeCLILogs        bool
	includeMyCodeSessions bool
	hourlyWindowDays      int
	maxRetentionDays      int
	maxCLIFiles           int
	nowFn                 func() time.Time

	cliCache    map[string]sessionlog.CachedUsageFile
	threadCache map[string]cachedThreadUsage
}

// NewCollector builds a Collector with sensible defaults matching MyCode's
// standard home and config data directory resolution.
func NewCollector(opts CollectorOptions) *Collector {
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		dataDir = resolveDefaultMyCodeDataDir()
	}
	incCLI := true
	if opts.IncludeCLILogs != nil {
		incCLI = *opts.IncludeCLILogs
	}
	incMyCode := true
	if opts.IncludeMyCodeSessions != nil {
		incMyCode = *opts.IncludeMyCodeSessions
	}
	hourlyDays := opts.HourlyWindowDays
	if hourlyDays <= 0 {
		hourlyDays = defaultHourlyWindowDays
	}
	retDays := opts.MaxRetentionDays
	if retDays <= 0 {
		retDays = defaultMaxRetentionDays
	}
	maxFiles := opts.MaxCLIFiles
	if maxFiles <= 0 {
		maxFiles = sessionlog.DefaultMaxUsageScanFiles
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Collector{
		homeDir:               home,
		dataDir:               dataDir,
		includeCLILogs:        incCLI,
		includeMyCodeSessions: incMyCode,
		hourlyWindowDays:      hourlyDays,
		maxRetentionDays:      retDays,
		maxCLIFiles:           maxFiles,
		nowFn:                 nowFn,
		cliCache:              make(map[string]sessionlog.CachedUsageFile),
		threadCache:           make(map[string]cachedThreadUsage),
	}
}

// Collect incrementally scans configured sources and returns sorted UTC rollup buckets.
func (c *Collector) Collect() CollectResult {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.nowFn().UTC()
	res := CollectResult{ScannedAt: now}
	var all []rawUsageRecord
	mycodeSessionIDs := make(map[string]bool)

	if c.includeMyCodeSessions && c.dataDir != "" {
		recs, sids, threadCount := c.scanMyCodeThreadsLocked(now)
		for sid := range sids {
			mycodeSessionIDs[sid] = true
		}
		all = append(all, recs...)
		res.MyCodeThreadsLoaded = threadCount
		res.Sources = append(res.Sources, "mycode_sessions")
	}

	if c.includeCLILogs && c.homeDir != "" {
		events, nextCache, stats := sessionlog.ScanLocalUsageLogs(c.homeDir, c.cliCache, c.maxCLIFiles)
		c.cliCache = nextCache
		res.CLILogsScanned = stats.TotalFiles
		res.Sources = append(res.Sources, "cli_logs")

		seenDedup := make(map[string]bool, len(events))
		for _, ev := range events {
			if ev.DedupKey != "" {
				if seenDedup[ev.DedupKey] {
					continue
				}
				seenDedup[ev.DedupKey] = true
			}
			// Avoid double counting sessions already recorded inside MyCode threads.
			if sid := strings.TrimSpace(ev.SessionID); sid != "" && mycodeSessionIDs[sid] {
				continue
			}
			inTok := maxInt64(0, ev.Input)
			outTok := maxInt64(0, ev.Output)
			cacheRead := maxInt64(0, ev.CacheRead)
			cacheWrite := maxInt64(0, ev.CacheWrite)
			if inTok+outTok+cacheRead+cacheWrite <= 0 && ev.CostUSD <= 0 {
				continue
			}
			agentID := NormalizeAgentID(ev.Provider)
			model := normalizeModelName(ev.Model, agentID)
			cost := ev.CostUSD
			if cost <= 0 {
				cost = pricing.EstimateCostUSD(model, inTok, outTok, cacheRead, cacheWrite)
			}
			ts := ev.Timestamp
			if ts.IsZero() {
				ts = now
			}
			all = append(all, rawUsageRecord{
				Timestamp:    ts.UTC(),
				Agent:        agentID,
				Model:        model,
				SessionID:    ev.SessionID,
				InputTokens:  inTok,
				OutputTokens: outTok,
				CacheRead:    cacheRead,
				CacheWrite:   cacheWrite,
				CostUSD:      cost,
				CacheSavings: pricing.EstimateCacheSavingsUSD(model, cacheRead),
			})
		}
	}

	res.Buckets = aggregateBuckets(all, now, c.hourlyWindowDays, c.maxRetentionDays)
	return res
}

// --- Lightweight reader for MyCode preferences.json + threads/<id>.json ---

type diskPrefsPartial struct {
	Threads []diskThreadPartial `json:"threads"`
}

type diskThreadPartial struct {
	ID             string               `json:"id"`
	Provider       string               `json:"provider"`
	ModelID        string               `json:"model_id"`
	ModelLabel     string               `json:"model_label"`
	SessionID      string               `json:"session_id"`
	LastActiveUnix int64                `json:"last_active_unix"`
	Messages       []diskMessagePartial `json:"messages"`
}

type diskMessagePartial struct {
	IsUser     bool              `json:"is_user"`
	SentAt     time.Time         `json:"sent_at"`
	FinishedAt time.Time         `json:"finished_at"`
	Usage      *diskUsagePartial `json:"usage"`
	UsageSteps []diskUsageStep   `json:"usage_steps"`
}

type diskUsagePartial struct {
	InputTokens    int     `json:"input_tokens"`
	OutputTokens   int     `json:"output_tokens"`
	CachedTokens   int     `json:"cached_tokens"`
	ThinkingTokens int     `json:"thinking_tokens"`
	TotalTokens    int     `json:"total_tokens"`
	CostUSD        float64 `json:"cost_usd"`
}

type diskUsageStep struct {
	Model          string  `json:"model"`
	StartedAtUnix  int64   `json:"started_at_unix"`
	InputTokens    int     `json:"input_tokens"`
	OutputTokens   int     `json:"output_tokens"`
	CachedTokens   int     `json:"cached_tokens"`
	ThinkingTokens int     `json:"thinking_tokens"`
	TotalTokens    int     `json:"total_tokens"`
	CostUSD        float64 `json:"cost_usd"`
}

func (c *Collector) scanMyCodeThreadsLocked(now time.Time) ([]rawUsageRecord, map[string]bool, int) {
	prefsPath := filepath.Join(c.dataDir, "preferences.json")
	rawPrefs, err := os.ReadFile(prefsPath)
	if err != nil {
		return nil, nil, 0
	}
	var prefs diskPrefsPartial
	if json.Unmarshal(rawPrefs, &prefs) != nil {
		return nil, nil, 0
	}

	threadsDir := filepath.Join(c.dataDir, "threads")
	nextCache := make(map[string]cachedThreadUsage, len(prefs.Threads))
	sessionIDs := make(map[string]bool, len(prefs.Threads))
	var out []rawUsageRecord

	for _, th := range prefs.Threads {
		if sid := strings.TrimSpace(th.SessionID); sid != "" {
			sessionIDs[sid] = true
		}
		// Prefer split thread file `threads/<id>.json` when present (modern format).
		if len(th.Messages) == 0 && isSafeID(th.ID) {
			tPath := filepath.Join(threadsDir, th.ID+".json")
			info, statErr := os.Stat(tPath)
			if statErr == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= maxThreadFileBytes {
				if cached, ok := c.threadCache[tPath]; ok && cached.Size == info.Size() && cached.ModTime.Equal(info.ModTime()) {
					nextCache[tPath] = cached
					out = append(out, cached.Records...)
					continue
				}
				if rawMsgs, readErr := os.ReadFile(tPath); readErr == nil {
					var msgs []diskMessagePartial
					if json.Unmarshal(rawMsgs, &msgs) == nil {
						th.Messages = msgs
						recs := extractThreadRecords(th, now)
						nextCache[tPath] = cachedThreadUsage{
							ModTime:   info.ModTime(),
							Size:      info.Size(),
							SessionID: strings.TrimSpace(th.SessionID),
							Records:   recs,
						}
						out = append(out, recs...)
						continue
					}
				}
			}
		}
		if len(th.Messages) > 0 {
			out = append(out, extractThreadRecords(th, now)...)
		}
	}

	c.threadCache = nextCache
	return out, sessionIDs, len(prefs.Threads)
}

func extractThreadRecords(th diskThreadPartial, now time.Time) []rawUsageRecord {
	agentID := NormalizeAgentID(th.Provider)
	threadTS := now
	if th.LastActiveUnix > 0 {
		threadTS = time.Unix(th.LastActiveUnix, 0).UTC()
	}
	var out []rawUsageRecord
	for _, msg := range th.Messages {
		if msg.IsUser {
			continue
		}
		msgTS := msg.FinishedAt
		if msgTS.IsZero() {
			msgTS = msg.SentAt
		}
		if msgTS.IsZero() {
			msgTS = threadTS
		}
		msgTS = msgTS.UTC()

		if len(msg.UsageSteps) > 0 {
			for _, st := range msg.UsageSteps {
				ts := msgTS
				if st.StartedAtUnix > 0 {
					ts = time.Unix(st.StartedAtUnix, 0).UTC()
				}
				model := normalizeModelName(pricing.FirstNonEmpty(st.Model, th.ModelID, th.ModelLabel), agentID)
				inTok := int64(maxInt(0, st.InputTokens))
				cachedTok := int64(maxInt(0, st.CachedTokens))
				outTok := int64(maxInt(0, st.OutputTokens))
				thinkTok := int64(maxInt(0, st.ThinkingTokens))
				totalTok := int64(maxInt(0, st.TotalTokens))
				uncached := normalizeUncachedInput(inTok, cachedTok, outTok+thinkTok, totalTok)
				if uncached+cachedTok+outTok+thinkTok <= 0 && st.CostUSD <= 0 {
					continue
				}
				cost := st.CostUSD
				if cost <= 0 {
					cost = pricing.EstimateCostUSD(model, uncached, outTok+thinkTok, cachedTok, 0)
				}
				out = append(out, rawUsageRecord{
					Timestamp:      ts,
					Agent:          agentID,
					Model:          model,
					SessionID:      th.SessionID,
					InputTokens:    uncached,
					OutputTokens:   outTok,
					ThinkingTokens: thinkTok,
					CacheRead:      cachedTok,
					CostUSD:        cost,
					CacheSavings:   pricing.EstimateCacheSavingsUSD(model, cachedTok),
				})
			}
			continue
		}

		if msg.Usage == nil {
			continue
		}
		u := msg.Usage
		model := normalizeModelName(pricing.FirstNonEmpty(th.ModelID, th.ModelLabel), agentID)
		inTok := int64(maxInt(0, u.InputTokens))
		cachedTok := int64(maxInt(0, u.CachedTokens))
		outTok := int64(maxInt(0, u.OutputTokens))
		thinkTok := int64(maxInt(0, u.ThinkingTokens))
		totalTok := int64(maxInt(0, u.TotalTokens))
		uncached := normalizeUncachedInput(inTok, cachedTok, outTok+thinkTok, totalTok)
		if uncached+cachedTok+outTok+thinkTok <= 0 && u.CostUSD <= 0 {
			continue
		}
		cost := u.CostUSD
		if cost <= 0 {
			cost = pricing.EstimateCostUSD(model, uncached, outTok+thinkTok, cachedTok, 0)
		}
		out = append(out, rawUsageRecord{
			Timestamp:      msgTS,
			Agent:          agentID,
			Model:          model,
			SessionID:      th.SessionID,
			InputTokens:    uncached,
			OutputTokens:   outTok,
			ThinkingTokens: thinkTok,
			CacheRead:      cachedTok,
			CostUSD:        cost,
			CacheSavings:   pricing.EstimateCacheSavingsUSD(model, cachedTok),
		})
	}
	return out
}

func aggregateBuckets(records []rawUsageRecord, nowUTC time.Time, hourlyDays, maxRetentionDays int) []Bucket {
	if len(records) == 0 {
		return nil
	}
	hourCutoff := nowUTC.Truncate(time.Hour).Add(-time.Duration(hourlyDays) * 24 * time.Hour)
	minCutoff := time.Time{}
	if maxRetentionDays > 0 {
		minCutoff = nowUTC.Add(-time.Duration(maxRetentionDays) * 24 * time.Hour)
	}

	byKey := make(map[string]*Bucket, 64)
	for _, r := range records {
		ts := r.Timestamp.UTC()
		if !minCutoff.IsZero() && ts.Before(minCutoff) {
			continue
		}
		gran := GranularityDay
		bKey := ts.Format("2006-01-02")
		if !ts.Before(hourCutoff) {
			gran = GranularityHour
			bKey = ts.Format("2006-01-02T15")
		}
		agentID := NormalizeAgentID(r.Agent)
		model := normalizeModelName(r.Model, agentID)
		cell := Bucket{
			Bucket:      bKey,
			Granularity: gran,
			Agent:       agentID,
			Model:       model,
		}
		k := cell.Key()
		acc, ok := byKey[k]
		if !ok {
			cp := cell
			acc = &cp
			byKey[k] = acc
		}
		acc.InputTokens += r.InputTokens
		acc.OutputTokens += r.OutputTokens
		acc.ThinkingTokens += r.ThinkingTokens
		acc.CacheReadTokens += r.CacheRead
		acc.CacheWriteToks += r.CacheWrite
		acc.Turns++
		acc.CostUSD += r.CostUSD
		acc.CacheSavingsUSD += r.CacheSavings
	}

	out := make([]Bucket, 0, len(byKey))
	for _, b := range byKey {
		b.CostUSD = round6(b.CostUSD)
		b.CacheSavingsUSD = round6(b.CacheSavingsUSD)
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Bucket != out[j].Bucket {
			return out[i].Bucket < out[j].Bucket
		}
		if out[i].Granularity != out[j].Granularity {
			return out[i].Granularity < out[j].Granularity
		}
		if out[i].Agent != out[j].Agent {
			return out[i].Agent < out[j].Agent
		}
		return out[i].Model < out[j].Model
	})
	return out
}

// NormalizeAgentID maps provider aliases to canonical lowercase agent identifiers.
func NormalizeAgentID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "unknown":
		return "unknown"
	case "claude", "claude-code", "claude_code", "anthropic":
		return "claude"
	case "codex", "openai-codex", "openai_codex":
		return "codex"
	case "antigravity", "agy":
		return "antigravity"
	case "gemini", "gemini-cli", "gemini_cli", "google":
		return "gemini"
	default:
		if len(s) > 48 {
			s = s[:48]
		}
		return s
	}
}

func normalizeModelName(model, agentID string) string {
	m := strings.TrimSpace(model)
	if m == "" {
		if agentID != "" {
			return agentID
		}
		return "unknown"
	}
	if len(m) > 96 {
		m = m[:96]
	}
	return m
}

func normalizeUncachedInput(inTok, cachedTok, outTok, totalTok int64) int64 {
	uncached := inTok
	if totalTok > 0 && inTok+outTok == totalTok && cachedTok > 0 && inTok >= cachedTok {
		uncached = inTok - cachedTok
	}
	if uncached < 0 {
		return 0
	}
	return uncached
}

func resolveDefaultMyCodeDataDir() string {
	if custom := strings.TrimSpace(os.Getenv("MYCODE_HOME")); custom != "" {
		if custom == "~" || strings.HasPrefix(custom, "~/") || strings.HasPrefix(custom, `~\`) {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				if custom == "~" {
					custom = home
				} else {
					custom = filepath.Join(home, custom[2:])
				}
			}
		}
		return filepath.Clean(custom)
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil || cfgDir == "" {
		return ""
	}
	sub := "mycode"
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MYCODE_DEV"))) {
	case "1", "true", "yes", "on":
		sub = "mycode-dev"
	}
	return filepath.Join(cfgDir, sub)
}

func isSafeID(id string) bool {
	id = strings.TrimSpace(id)
	return id != "" && len(id) <= 256 && !strings.ContainsAny(id, `/\`) && !strings.Contains(id, "..")
}

func round6(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	return math.Round(v*1e6) / 1e6
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// --- Background Idempotent HTTP Pusher ---

// ReporterState represents the current telemetry reporting lifecycle state.
type ReporterState string

const (
	StateIdle           ReporterState = "idle"
	StateSyncing        ReporterState = "syncing"
	StateSynced         ReporterState = "synced"
	StatePluginDisabled ReporterState = "plugin_disabled"
	StateAuthError      ReporterState = "auth_error"
	StateError          ReporterState = "error"
)

// ReporterStatus is an immutable snapshot of the reporter's health and sync progress.
type ReporterStatus struct {
	State           ReporterState `json:"state"`
	LastSyncedAt    time.Time     `json:"last_synced_at,omitempty"`
	LastAttemptAt   time.Time     `json:"last_attempt_at,omitempty"`
	TotalBuckets    int           `json:"total_buckets"`
	LastPushedCount int           `json:"last_pushed_count"`
	Sources         []string      `json:"sources,omitempty"`
	LastError       string        `json:"last_error,omitempty"`
}

// ReporterConfig configures a background telemetry pusher talking to mycode-server.
type ReporterConfig struct {
	RelayURL              string
	Secret                string
	ClientVersion         string
	HomeDir               string
	DataDir               string
	IncludeCLILogs        *bool
	IncludeMyCodeSessions *bool
	Interval              time.Duration
	InitialDelay          time.Duration
	ReconcileEvery        time.Duration
	HTTPClient            *http.Client
	Now                   func() time.Time
	OnStatus              func(ReporterStatus)
}

// Reporter periodically collects local token usage rollups and idempotently
// pushes changed UTC buckets to mycode-server using the paired host mcs_* token.
type Reporter struct {
	cfg       ReporterConfig
	collector *Collector
	client    *http.Client
	nowFn     func() time.Time

	mu                sync.Mutex
	status            ReporterStatus
	acked             map[string]Bucket
	lastFullSyncAt    time.Time
	disabledRetryAt   time.Time
	cancel            context.CancelFunc
	done              chan struct{}
	triggerCh         chan struct{}
}

// NewReporter validates cfg and returns an idle Reporter.
func NewReporter(cfg ReporterConfig) (*Reporter, error) {
	cfg.RelayURL = strings.TrimRight(strings.TrimSpace(cfg.RelayURL), "/")
	cfg.Secret = strings.TrimSpace(cfg.Secret)
	if cfg.RelayURL == "" {
		return nil, errors.New("telemetry: relay_url is required")
	}
	if cfg.Secret == "" {
		return nil, errors.New("telemetry: relay secret is required")
	}
	if cfg.Interval <= 0 {
		cfg.Interval = defaultSyncInterval
	}
	if cfg.InitialDelay < 0 {
		cfg.InitialDelay = 0
	}
	if cfg.ReconcileEvery <= 0 {
		cfg.ReconcileEvery = defaultReconcileEvery
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	col := NewCollector(CollectorOptions{
		HomeDir:               cfg.HomeDir,
		DataDir:               cfg.DataDir,
		IncludeCLILogs:        cfg.IncludeCLILogs,
		IncludeMyCodeSessions: cfg.IncludeMyCodeSessions,
		Now:                   nowFn,
	})
	return &Reporter{
		cfg:       cfg,
		collector: col,
		client:    hc,
		nowFn:     nowFn,
		status:    ReporterStatus{State: StateIdle},
		acked:     make(map[string]Bucket),
		triggerCh: make(chan struct{}, 1),
	}, nil
}

// Start launches the periodic background telemetry sync loop.
func (r *Reporter) Start(parent context.Context) {
	r.mu.Lock()
	if r.cancel != nil {
		r.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	r.cancel = cancel
	r.done = done
	r.mu.Unlock()

	go r.run(ctx, done)
}

// Stop cancels the background loop and waits briefly for graceful shutdown.
func (r *Reporter) Stop() {
	r.mu.Lock()
	cancel := r.cancel
	done := r.done
	r.cancel = nil
	r.done = nil
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
}

// TriggerSync requests an immediate out-of-band sync (non-blocking).
func (r *Reporter) TriggerSync() {
	select {
	case r.triggerCh <- struct{}{}:
	default:
	}
}

// Status returns the latest reporter status snapshot.
func (r *Reporter) Status() ReporterStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.status
	if len(st.Sources) > 0 {
		st.Sources = append([]string(nil), st.Sources...)
	}
	return st
}

func (r *Reporter) setStatus(st ReporterStatus) {
	r.mu.Lock()
	r.status = st
	cb := r.cfg.OnStatus
	r.mu.Unlock()
	if cb != nil {
		cb(st)
	}
}

func (r *Reporter) run(ctx context.Context, done chan struct{}) {
	defer close(done)

	delay := r.cfg.InitialDelay
	if delay == 0 {
		delay = defaultInitialDelay
	}
	initTimer := time.NewTimer(delay)
	defer initTimer.Stop()

	select {
	case <-ctx.Done():
		return
	case <-initTimer.C:
		_ = r.SyncNow(ctx, true)
	case <-r.triggerCh:
		_ = r.SyncNow(ctx, true)
	}

	ticker := time.NewTicker(r.cfg.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-r.triggerCh:
			_ = r.SyncNow(ctx, true)
		case <-ticker.C:
			r.mu.Lock()
			retryAt := r.disabledRetryAt
			st := r.status.State
			r.mu.Unlock()
			if st == StatePluginDisabled && !retryAt.IsZero() && r.nowFn().Before(retryAt) {
				continue
			}
			_ = r.SyncNow(ctx, false)
		}
	}
}

// SyncNow performs one incremental local scan and pushes any changed (or full
// reconcile) buckets to mycode-server.
func (r *Reporter) SyncNow(ctx context.Context, forceFull bool) error {
	now := r.nowFn()
	prev := r.Status()
	prev.State = StateSyncing
	prev.LastAttemptAt = now
	r.setStatus(prev)

	collected := r.collector.Collect()

	r.mu.Lock()
	needFull := forceFull || r.lastFullSyncAt.IsZero() || now.Sub(r.lastFullSyncAt) >= r.cfg.ReconcileEvery
	var toPush []Bucket
	if needFull {
		toPush = append(toPush, collected.Buckets...)
	} else {
		for _, b := range collected.Buckets {
			if old, ok := r.acked[b.Key()]; !ok || !old.equalValues(b) {
				toPush = append(toPush, b)
			}
		}
	}
	r.mu.Unlock()

	if len(toPush) == 0 {
		// Even if there are zero buckets on a forced first sync, send a lightweight
		// heartbeat payload so the server records the device as telemetry-capable.
		if !needFull || len(collected.Buckets) > 0 {
			st := r.Status()
			st.State = StateSynced
			st.TotalBuckets = len(collected.Buckets)
			st.LastPushedCount = 0
			st.Sources = collected.Sources
			st.LastError = ""
			if st.LastSyncedAt.IsZero() {
				st.LastSyncedAt = now
			}
			r.setStatus(st)
			return nil
		}
	}

	_, tzOffsetSec := now.Zone()
	tzOffsetMin := tzOffsetSec / 60

	endpoint := r.cfg.RelayURL + IngestPath
	batchSize := defaultMaxBatchBuckets
	if len(toPush) == 0 {
		if err := r.postBatch(ctx, endpoint, IngestPayload{
			SchemaVersion: SchemaVersion,
			SentAt:        now.UTC(),
			ClientVersion: r.cfg.ClientVersion,
			TZOffsetMin:   tzOffsetMin,
			Sources:       collected.Sources,
			Buckets:       []Bucket{},
		}); err != nil {
			return r.recordSyncErr(err, collected)
		}
	} else {
		for start := 0; start < len(toPush); start += batchSize {
			end := start + batchSize
			if end > len(toPush) {
				end = len(toPush)
			}
			payload := IngestPayload{
				SchemaVersion: SchemaVersion,
				SentAt:        now.UTC(),
				ClientVersion: r.cfg.ClientVersion,
				TZOffsetMin:   tzOffsetMin,
				Sources:       collected.Sources,
				Buckets:       toPush[start:end],
			}
			if err := r.postBatch(ctx, endpoint, payload); err != nil {
				return r.recordSyncErr(err, collected)
			}
		}
	}

	r.mu.Lock()
	for _, b := range toPush {
		r.acked[b.Key()] = b
	}
	if needFull {
		r.lastFullSyncAt = now
	}
	r.disabledRetryAt = time.Time{}
	r.mu.Unlock()

	r.setStatus(ReporterStatus{
		State:           StateSynced,
		LastSyncedAt:    now,
		LastAttemptAt:   now,
		TotalBuckets:    len(collected.Buckets),
		LastPushedCount: len(toPush),
		Sources:         collected.Sources,
	})
	return nil
}

type httpStatusError struct {
	Code int
	Body string
}

func (e *httpStatusError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("ingest HTTP %d: %s", e.Code, e.Body)
	}
	return fmt.Sprintf("ingest HTTP %d", e.Code)
}

func (r *Reporter) postBatch(ctx context.Context, endpoint string, payload IngestPayload) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.cfg.Secret)

	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	msgBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return &httpStatusError{
		Code: resp.StatusCode,
		Body: strings.TrimSpace(string(msgBytes)),
	}
}

func (r *Reporter) recordSyncErr(err error, collected CollectResult) error {
	now := r.nowFn()
	st := r.Status()
	st.LastAttemptAt = now
	st.TotalBuckets = len(collected.Buckets)
	st.Sources = collected.Sources
	st.LastError = err.Error()

	var httpErr *httpStatusError
	if errors.As(err, &httpErr) {
		switch httpErr.Code {
		case http.StatusNotFound:
			st.State = StatePluginDisabled
			r.mu.Lock()
			r.disabledRetryAt = now.Add(defaultDisabledBackoff)
			r.mu.Unlock()
		case http.StatusUnauthorized, http.StatusForbidden:
			st.State = StateAuthError
		default:
			st.State = StateError
		}
	} else {
		st.State = StateError
	}
	r.setStatus(st)
	return err
}

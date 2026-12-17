package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

// bi returns a bilingual LocalizedText map resolved at paint time by MyCode's SDUI renderer.
func bi(zh, en string) map[string]string {
	return map[string]string{
		"zh-Hans": zh,
		"en":      en,
	}
}

type quotaUIState struct {
	mu                sync.Mutex
	activeTab         int  // 0 = Overview, 1 = Models & Ledger, 2 = Credentials & Env
	timeRange         int  // 0 = Today, 1 = 7D, 2 = 30D, 3 = All
	userPickedRange   bool // avoids overriding explicit user selection
	chartMetric       int  // 0 = Cost ($), 1 = Tokens, 2 = Turns
	providerFilter    int  // 0 = All, 1 = Claude, 2 = Codex, 3 = Gemini
	onlyInstalled     bool
	dailyBudgetUSD    float64
	monthlyBudgetUSD  float64
	alertThresholdPct float64
	scanLocalLogs     bool

	statuses     []providerStatus
	hasStatuses  bool
	statusesAt   time.Time
	usage        UsageSnapshot
	hasSnapshot  bool
	scannedAt    time.Time
	scanInFlight bool
	bgWG         sync.WaitGroup
}

func newQuotaUIState() *quotaUIState {
	return &quotaUIState{
		timeRange:         1, // default 7D
		dailyBudgetUSD:    20,
		monthlyBudgetUSD:  300,
		alertThresholdPct: 80,
		scanLocalLogs:     true,
	}
}

func (st *quotaUIState) applyConfig(cfg map[string]any) {
	if len(cfg) == 0 {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if v, ok := parseFloatAny(cfg["daily_budget_usd"]); ok && v >= 0 {
		st.dailyBudgetUSD = v
	}
	if v, ok := parseFloatAny(cfg["monthly_budget_usd"]); ok && v >= 0 {
		st.monthlyBudgetUSD = v
	}
	if v, ok := parseFloatAny(cfg["alert_threshold_pct"]); ok && v >= 10 && v <= 100 {
		st.alertThresholdPct = v
	}
	if b, ok := cfg["scan_local_logs"].(bool); ok {
		st.scanLocalLogs = b
	}
	if b, ok := cfg["only_installed"].(bool); ok {
		st.onlyInstalled = b
	}
}

func (st *quotaUIState) pickDefaultTimeRangeLocked() {
	// Pick the tightest window that actually contains usage so the dashboard
	// never greets users with empty bars when recent activity lives in 30d/all.
	switch {
	case st.usage.WeekTokens > 0:
		st.timeRange = 1 // 7D
	case st.usage.MonthTokens > 0:
		st.timeRange = 2 // 30D
	case st.usage.TotalTokens > 0:
		st.timeRange = 3 // All
	default:
		st.timeRange = 1 // 7D
	}
}

func (st *quotaUIState) ensureStatuses(env probeEnv, force bool) []providerStatus {
	st.mu.Lock()
	if !force && st.hasStatuses && time.Since(st.statusesAt) < 30*time.Second {
		statuses := append([]providerStatus(nil), st.statuses...)
		st.mu.Unlock()
		return statuses
	}
	st.mu.Unlock()

	scanned := env.scan()

	st.mu.Lock()
	st.statuses = scanned
	st.hasStatuses = true
	st.statusesAt = time.Now()
	statuses := append([]providerStatus(nil), st.statuses...)
	st.mu.Unlock()
	return statuses
}

func (st *quotaUIState) ensureScanned(env probeEnv, scanner *UsageScanner, force bool) ([]providerStatus, UsageSnapshot) {
	st.mu.Lock()
	if !force && st.hasSnapshot && st.hasStatuses {
		statuses := append([]providerStatus(nil), st.statuses...)
		usage := st.usage
		st.mu.Unlock()
		return statuses, usage
	}
	st.mu.Unlock()

	scannedStatuses := env.scan()
	scannedUsage := scanner.Scan()

	st.mu.Lock()
	st.statuses = scannedStatuses
	st.hasStatuses = true
	st.statusesAt = time.Now()
	st.usage = scannedUsage
	st.hasSnapshot = true
	st.scannedAt = time.Now()
	if !st.userPickedRange {
		st.pickDefaultTimeRangeLocked()
	}
	statuses := append([]providerStatus(nil), st.statuses...)
	usage := st.usage
	st.mu.Unlock()
	return statuses, usage
}

// snapshotForSlot returns immediately using lightweight CLI/auth probes and
// any cached usage snapshot, kicking off a non-blocking background log scan
// when no fresh snapshot exists so startup slot rendering never blocks on disk I/O.
func (st *quotaUIState) snapshotForSlot(env probeEnv, scanner *UsageScanner, bgCtx context.Context, onDelta func(sdui.UINode)) ([]providerStatus, UsageSnapshot) {
	statuses := st.ensureStatuses(env, false)

	st.mu.Lock()
	usage := st.usage
	needBg := (!st.hasSnapshot || time.Since(st.scannedAt) > 60*time.Second) && !st.scanInFlight && st.scanLocalLogs && bgCtx.Err() == nil
	if needBg {
		st.scanInFlight = true
		st.bgWG.Add(1)
	}
	st.mu.Unlock()

	if needBg {
		go func() {
			defer st.bgWG.Done()
			defer func() {
				st.mu.Lock()
				st.scanInFlight = false
				st.mu.Unlock()
			}()
			if bgCtx.Err() != nil {
				return
			}
			scannedUsage := scanner.Scan()
			if bgCtx.Err() != nil {
				return
			}
			st.mu.Lock()
			st.usage = scannedUsage
			st.hasSnapshot = true
			st.scannedAt = time.Now()
			if !st.userPickedRange {
				st.pickDefaultTimeRangeLocked()
			}
			curStatuses := append([]providerStatus(nil), st.statuses...)
			prefs := st.snapshotPrefsLocked()
			st.mu.Unlock()

			if onDelta != nil && bgCtx.Err() == nil {
				resp := renderQuotaView(sdui.ViewRequest{
					ViewID: "slot:" + string(sdui.SlotSidebarFooterWidgets),
					Kind:   "slot",
					SlotID: sdui.SlotSidebarFooterWidgets,
				}, curStatuses, scannedUsage, prefs)
				if resp != nil && resp.Root != nil {
					onDelta(*resp.Root)
				}
			}
		}()
	}

	return statuses, usage
}

func (st *quotaUIState) snapshotPrefs() quotaViewPrefs {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.snapshotPrefsLocked()
}

func (st *quotaUIState) snapshotPrefsLocked() quotaViewPrefs {
	return quotaViewPrefs{
		activeTab:         st.activeTab,
		timeRange:         st.timeRange,
		chartMetric:       st.chartMetric,
		providerFilter:    st.providerFilter,
		onlyInstalled:     st.onlyInstalled,
		dailyBudgetUSD:    st.dailyBudgetUSD,
		monthlyBudgetUSD:  st.monthlyBudgetUSD,
		alertThresholdPct: st.alertThresholdPct,
		scanLocalLogs:     st.scanLocalLogs,
	}
}

type quotaViewPrefs struct {
	activeTab         int
	timeRange         int
	chartMetric       int
	providerFilter    int
	onlyInstalled     bool
	dailyBudgetUSD    float64
	monthlyBudgetUSD  float64
	alertThresholdPct float64
	scanLocalLogs     bool
}

func timeRangeKey(idx int) string {
	switch idx {
	case 0:
		return "today"
	case 2:
		return "30d"
	case 3:
		return "all"
	default:
		return "7d"
	}
}

func timeRangeLabel(idx int) map[string]string {
	switch idx {
	case 0:
		return bi("今日", "Today")
	case 2:
		return bi("近 30 天", "30 Days")
	case 3:
		return bi("全部历史", "All Time")
	default:
		return bi("近 7 天", "7 Days")
	}
}

func providerFilterKey(idx int) string {
	switch idx {
	case 1:
		return "claude"
	case 2:
		return "codex"
	case 3:
		return "gemini"
	default:
		return ""
	}
}

func providerDisplayName(key string) string {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex CLI"
	case "gemini", "antigravity":
		return "Gemini / Antigravity"
	default:
		if key == "" {
			return "Unknown"
		}
		return strings.ToUpper(key[:1]) + key[1:]
	}
}

func providerTone(key string) sdui.Tone {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "claude":
		return sdui.ToneWarning
	case "codex":
		return sdui.ToneSuccess
	case "gemini", "antigravity":
		return sdui.ToneAccent
	default:
		return sdui.ToneNeutral
	}
}

func parseIntAny(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		return int(math.Round(x)), true
	case json.Number:
		n, err := x.Int64()
		return int(n), err == nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(x))
		return n, err == nil
	default:
		return 0, false
	}
}

func parseFloatAny(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func buildServer(in io.Reader, out io.Writer, env probeEnv) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	scanner := newUsageScanner(env.home)
	state := newQuotaUIState()

	bgCtx, bgCancel := context.WithCancel(context.Background())

	srv.OnInit(func(_ context.Context, init sidecar.InitParams) error {
		state.applyConfig(init.Config)
		return nil
	})
	srv.OnShutdown(func() {
		bgCancel()
		state.bgWG.Wait()
	})
	srv.Handle("plugin.config_updated", func(_ context.Context, params json.RawMessage) (any, error) {
		var payload struct {
			Config map[string]any `json:"config"`
		}
		if json.Unmarshal(params, &payload) == nil {
			state.applyConfig(payload.Config)
		}
		return map[string]any{"ok": true}, nil
	})
	srv.Handle("task.cron", func(_ context.Context, _ json.RawMessage) (any, error) {
		_, snap := state.ensureScanned(env, scanner, true)
		return map[string]any{
			"ok":           true,
			"total_tokens": snap.TotalTokens,
			"files_parsed": snap.FilesParsed,
			"cache_hits":   snap.CacheHits,
		}, nil
	})
	srv.Handle("usage.summary", func(_ context.Context, _ json.RawMessage) (any, error) {
		_, snap := state.ensureScanned(env, scanner, true)
		return snap, nil
	})
	srv.Handle("usage.scan", func(_ context.Context, params json.RawMessage) (any, error) {
		var req struct {
			Force bool `json:"force"`
		}
		if len(params) > 0 {
			_ = json.Unmarshal(params, &req)
		}
		_, snap := state.ensureScanned(env, scanner, req.Force)
		return map[string]any{
			"scanned_at":       snap.ScannedAt,
			"scan_duration_ms": snap.ScanDurationMs,
			"files_parsed":     snap.FilesParsed,
			"cache_hits":       snap.CacheHits,
			"total_files":      snap.TotalFiles,
			"events":           snap.events,
		}, nil
	})
	srv.HandleUI(
		func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			if req.Kind == "slot" || req.SlotID == sdui.SlotSidebarFooterWidgets {
				statuses, usage := state.snapshotForSlot(env, scanner, bgCtx, func(root sdui.UINode) {
					_ = srv.NotifyUIDelta(sdui.NodeDelta{
						TargetNodeID: root.ID,
						Op:           "replace",
						Node:         &root,
					})
				})
				return renderQuotaView(req, statuses, usage, state.snapshotPrefs()), nil
			}
			statuses, usage := state.ensureScanned(env, scanner, false)
			return renderQuotaView(req, statuses, usage, state.snapshotPrefs()), nil
		},
		func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			return handleQuotaEvent(ev, env, scanner, state), nil
		},
	)
	return srv
}

func handleQuotaEvent(ev sdui.UIEvent, env probeEnv, scanner *UsageScanner, state *quotaUIState) *sdui.UIResponse {
	// Sync any submitted form controls first so concurrent clicks never drop state.
	state.mu.Lock()
	if ev.FormValues != nil {
		if v, ok := parseIntAny(ev.FormValues["view_tab"]); ok && v >= 0 && v <= 2 {
			state.activeTab = v
		}
		if v, ok := parseIntAny(ev.FormValues["time_range"]); ok && v >= 0 && v <= 3 {
			if ev.ActionID == "set_time_range" {
				state.userPickedRange = true
			}
			state.timeRange = v
		}
		if v, ok := parseIntAny(ev.FormValues["chart_metric"]); ok && v >= 0 && v <= 2 {
			state.chartMetric = v
		}
		if v, ok := parseIntAny(ev.FormValues["provider_filter"]); ok && v >= 0 && v <= 3 {
			state.providerFilter = v
		}
		if b, ok := ev.FormValues["only_installed"].(bool); ok {
			state.onlyInstalled = b
		}
	}
	state.mu.Unlock()

	switch ev.ActionID {
	case "open_usage_modal":
		return &sdui.UIResponse{
			OpenModal: "usage_quota",
		}

	case "open_full_page":
		return &sdui.UIResponse{
			OpenPluginTab: &sdui.PluginTabTarget{
				PluginID: "mycode-quota-monitor",
				Route:    "quota",
			},
		}

	case "refresh_settings":
		statuses, usage := state.ensureScanned(env, scanner, true)
		prefs := state.snapshotPrefs()
		installedCount, authCount := countReadiness(statuses)
		root := buildQuotaSettingsRoot(statuses, usage, prefs, installedCount, authCount)
		return &sdui.UIResponse{
			Root:  &root,
			Toast: sdui.ToastBi(fmt.Sprintf("已刷新本地用量扫描 (%s)", time.Now().Format("15:04:05")), fmt.Sprintf("Usage scan refreshed (%s)", time.Now().Format("15:04:05")), sdui.ToneSuccess),
		}

	case "copy_report":
		statuses, usage := state.ensureScanned(env, scanner, false)
		prefs := state.snapshotPrefs()
		md := formatMarkdownReport(statuses, usage, prefs)
		return &sdui.UIResponse{
			CopyText: md,
			Toast: &sdui.ToastMessage{
				Text: "已复制 Markdown 用量与成本报表",
				Tone: sdui.ToneSuccess,
			},
		}

	case "refresh_quota":
		statuses, usage := state.ensureScanned(env, scanner, true)
		prefs := state.snapshotPrefs()
		root := buildQuotaPageRoot(statuses, usage, prefs)
		return &sdui.UIResponse{
			Root: &root,
			Toast: &sdui.ToastMessage{
				Text: fmt.Sprintf("配额与用量已刷新 (%s)", time.Now().Format("15:04:05")),
				Tone: sdui.ToneSuccess,
			},
		}

	case "set_view_tab", "set_time_range", "set_chart_metric", "set_provider_filter", "toggle_only_installed":
		statuses, usage := state.ensureScanned(env, scanner, false)
		prefs := state.snapshotPrefs()
		root := buildQuotaPageRoot(statuses, usage, prefs)
		return &sdui.UIResponse{Root: &root}

	default:
		return &sdui.UIResponse{}
	}
}

func renderQuotaView(req sdui.ViewRequest, statuses []providerStatus, usage UsageSnapshot, prefs quotaViewPrefs) *sdui.UIResponse {
	installedCount, authCount := countReadiness(statuses)

	if req.Kind == "slot" || req.SlotID == sdui.SlotSidebarFooterWidgets {
		tone := sdui.ToneNeutral
		if authCount > 0 {
			tone = sdui.ToneSuccess
		}
		zhLabel := fmt.Sprintf("配额 %d/%d", authCount, len(statuses))
		enLabel := fmt.Sprintf("Quota %d/%d", authCount, len(statuses))
		if usage.TodayCost > 0 {
			zhLabel = fmt.Sprintf("配额 %d/%d · %s", authCount, len(statuses), formatUSD(usage.TodayCost))
			enLabel = fmt.Sprintf("Quota %d/%d · %s", authCount, len(statuses), formatUSD(usage.TodayCost))
		}
		root := sdui.UINode{
			ID:   "quota-footer-pill",
			Kind: sdui.NodeStatusPill,
			Tone: tone,
			Props: map[string]any{
				"label": bi(zhLabel, enLabel),
			},
		}
		return &sdui.UIResponse{Root: &root}
	}

	if req.Kind == "settings" {
		root := buildQuotaSettingsRoot(statuses, usage, prefs, installedCount, authCount)
		return &sdui.UIResponse{Root: &root}
	}

	if req.Kind == "inspector" {
		root := buildInspectorRoot(statuses, usage, prefs, installedCount, authCount)
		return &sdui.UIResponse{Root: &root}
	}

	root := buildQuotaPageRoot(statuses, usage, prefs)
	return &sdui.UIResponse{Root: &root}
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, defaultProbeEnv())
	_ = srv.Serve(context.Background())
}

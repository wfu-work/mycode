package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type providerProbeSpec struct {
	ID       string
	Name     string
	LogKey   string // matches UsageScanner provider key ("claude", "codex", "gemini")
	Binary   string
	EnvKeys  []string
	Files    []string
	LoginCmd string
}

var trackedProviders = []providerProbeSpec{
	{
		ID: "claude", Name: "Claude Code", LogKey: "claude", Binary: "claude",
		EnvKeys: []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"},
		Files:   []string{"~/.claude/.credentials.json", "~/.claude.json"},
		LoginCmd: "claude login",
	},
	{
		ID: "codex", Name: "Codex CLI", LogKey: "codex", Binary: "codex",
		EnvKeys: []string{"OPENAI_API_KEY"},
		Files:   []string{"~/.codex/auth.json"},
		LoginCmd: "codex login",
	},
	{
		ID: "antigravity", Name: "Antigravity / Gemini", LogKey: "gemini", Binary: "agy",
		EnvKeys: []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"},
		Files:   []string{"~/.gemini/antigravity-cli/auth.json", "~/.gemini/oauth_creds.json"},
		LoginCmd: "agy login",
	},
	{
		ID: "kimi", Name: "Kimi Code", Binary: "kimi",
		EnvKeys: []string{"KIMI_API_KEY", "MOONSHOT_API_KEY"},
		Files:   []string{"~/.kimi-code/credentials.json", "~/.kimi-code/config.toml"},
		LoginCmd: "kimi login",
	},
	{
		ID: "dsh", Name: "DeepSeek Harness", Binary: "dsh",
		EnvKeys: []string{"DEEPSEEK_API_KEY"},
		Files:   []string{"~/.dsh/.credentials.yaml"},
		LoginCmd: "dsh auth",
	},
	{
		ID: "droid", Name: "Factory Droid", Binary: "droid",
		EnvKeys: []string{"FACTORY_API_KEY"},
		Files:   []string{"~/.factory/auth.v2.file", "~/.factory/auth.json"},
		LoginCmd: "droid login",
	},
	{
		ID: "zcode", Name: "ZCode", Binary: "zcode",
		EnvKeys: []string{"ZHIPU_API_KEY", "BIGMODEL_API_KEY"},
		Files:   []string{"~/.zcode/v2/auth.json"},
		LoginCmd: "zcode login",
	},
}

type providerStatus struct {
	Spec         providerProbeSpec
	CLIInstalled bool
	AuthReady    bool
	AuthSource   string
}

type probeEnv struct {
	home     string
	getenv   func(string) string
	lookPath func(string) (string, error)
}

func defaultProbeEnv() probeEnv {
	home, _ := os.UserHomeDir()
	return probeEnv{home: home, getenv: os.Getenv, lookPath: exec.LookPath}
}

func (e probeEnv) scan() []providerStatus {
	out := make([]providerStatus, 0, len(trackedProviders))
	for _, sp := range trackedProviders {
		st := providerStatus{Spec: sp}
		if e.lookPath != nil {
			if p, err := e.lookPath(sp.Binary); err == nil && p != "" {
				st.CLIInstalled = true
			}
		}
		if e.getenv != nil {
			for _, k := range sp.EnvKeys {
				if strings.TrimSpace(e.getenv(k)) != "" {
					st.AuthReady = true
					st.AuthSource = k
					break
				}
			}
		}
		if !st.AuthReady {
			for _, f := range sp.Files {
				p := f
				if strings.HasPrefix(p, "~/") && e.home != "" {
					p = filepath.Join(e.home, p[2:])
				}
				if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 2 {
					st.AuthReady = true
					st.AuthSource = filepath.Base(p)
					break
				}
			}
		}
		out = append(out, st)
	}
	return out
}

// bi returns a bilingual LocalizedText map resolved at paint time by MyCode's SDUI renderer.
func bi(zh, en string) map[string]string {
	return map[string]string{
		"zh-Hans": zh,
		"en":      en,
	}
}

type quotaUIState struct {
	mu               sync.Mutex
	activeTab        int  // 0 = Overview, 1 = Models & Ledger, 2 = Credentials & Env
	timeRange        int  // 0 = Today, 1 = 7D, 2 = 30D, 3 = All
	userPickedRange  bool // avoids overriding explicit user selection
	chartMetric      int  // 0 = Cost ($), 1 = Tokens, 2 = Turns
	providerFilter   int  // 0 = All, 1 = Claude, 2 = Codex, 3 = Gemini
	onlyInstalled    bool
	dailyBudgetUSD   float64
	monthlyBudgetUSD float64

	statuses    []providerStatus
	usage       UsageSnapshot
	hasSnapshot bool
}

func newQuotaUIState() *quotaUIState {
	return &quotaUIState{
		timeRange:        1, // default 7D
		dailyBudgetUSD:   20,
		monthlyBudgetUSD: 300,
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
	if b, ok := cfg["only_installed"].(bool); ok {
		st.onlyInstalled = b
	}
}

func (st *quotaUIState) ensureScanned(env probeEnv, scanner *UsageScanner, force bool) ([]providerStatus, UsageSnapshot) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if force || !st.hasSnapshot {
		st.statuses = env.scan()
		st.usage = scanner.Scan()
		st.hasSnapshot = true
		if !st.userPickedRange {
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
	}
	statuses := append([]providerStatus(nil), st.statuses...)
	return statuses, st.usage
}

func (st *quotaUIState) snapshotPrefs() quotaViewPrefs {
	st.mu.Lock()
	defer st.mu.Unlock()
	return quotaViewPrefs{
		activeTab:        st.activeTab,
		timeRange:        st.timeRange,
		chartMetric:      st.chartMetric,
		providerFilter:   st.providerFilter,
		onlyInstalled:    st.onlyInstalled,
		dailyBudgetUSD:   st.dailyBudgetUSD,
		monthlyBudgetUSD: st.monthlyBudgetUSD,
	}
}

type quotaViewPrefs struct {
	activeTab        int
	timeRange        int
	chartMetric      int
	providerFilter   int
	onlyInstalled    bool
	dailyBudgetUSD   float64
	monthlyBudgetUSD float64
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

	srv.OnInit(func(_ context.Context, init sidecar.InitParams) error {
		state.applyConfig(init.Config)
		return nil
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
	srv.HandleUI(
		func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			statuses, usage := state.ensureScanned(env, scanner, req.Kind != "page")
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
	case "open_full_page":
		return &sdui.UIResponse{
			OpenPluginTab: &sdui.PluginTabTarget{
				PluginID: "mycode-quota-monitor",
				Route:    "quota",
			},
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

	if req.Kind == "inspector" {
		root := buildInspectorRoot(statuses, usage, prefs, installedCount, authCount)
		return &sdui.UIResponse{Root: &root}
	}

	root := buildQuotaPageRoot(statuses, usage, prefs)
	return &sdui.UIResponse{Root: &root}
}

func countReadiness(statuses []providerStatus) (installed, authed int) {
	for _, st := range statuses {
		if st.CLIInstalled {
			installed++
		}
		if st.AuthReady {
			authed++
		}
	}
	return installed, authed
}

func buildInspectorRoot(statuses []providerStatus, usage UsageSnapshot, prefs quotaViewPrefs, installedCount, authCount int) sdui.UINode {
	kvNodes := make([]sdui.UINode, 0, len(statuses)+1)
	for _, st := range statuses {
		val := bi("未安装", "Offline")
		tone := sdui.ToneNeutral
		if st.CLIInstalled && st.AuthReady {
			val = bi("已就绪", "Ready")
			tone = sdui.ToneSuccess
		} else if st.CLIInstalled {
			val = bi("需登录", "Sign-in")
			tone = sdui.ToneWarning
		} else if st.AuthReady {
			val = bi("有凭证", "Cred Only")
			tone = sdui.ToneAccent
		}
		kvNodes = append(kvNodes, sdui.UINode{
			ID:   "q-kv-" + st.Spec.ID,
			Kind: sdui.NodeKeyValueRow,
			Tone: tone,
			Props: map[string]any{
				"label": st.Spec.Name,
				"value": val,
			},
		})
	}

	children := []sdui.UINode{
		sdui.Grid("q-insp-kpis", 2, 8,
			sdui.UINode{
				ID:   "q-insp-today",
				Kind: sdui.NodeKpiMetric,
				Tone: sdui.ToneAccent,
				Props: map[string]any{
					"label":   bi("今日估算", "Today"),
					"value":   formatUSD(usage.TodayCost),
					"caption": formatCompactTokens(usage.TodayTokens) + " tok",
				},
			},
			sdui.UINode{
				ID:   "q-insp-week",
				Kind: sdui.NodeKpiMetric,
				Tone: sdui.ToneNeutral,
				Props: map[string]any{
					"label":   bi("近 7 天", "7 Days"),
					"value":   formatUSD(usage.WeekCost),
					"caption": formatCompactTokens(usage.WeekTokens) + " tok",
				},
			},
		),
	}

	if prefs.dailyBudgetUSD > 0 {
		pct := min(100.0, usage.TodayCost/prefs.dailyBudgetUSD*100)
		children = append(children, sdui.UINode{
			ID:   "q-insp-budget",
			Kind: sdui.NodeCard,
			Props: map[string]any{
				"variant": "tonal",
				"padding": 12,
				"gap":     6,
			},
			Children: []sdui.UINode{
				{
					ID:   "q-insp-budget-prog",
					Kind: sdui.NodeProgress,
					Tone: budgetTone(pct),
					Props: map[string]any{
						"label":       bi("今日预算", "Daily Budget"),
						"value":       pct,
						"value_label": fmt.Sprintf("%s / %s", formatUSD(usage.TodayCost), formatUSD(prefs.dailyBudgetUSD)),
					},
				},
			},
		})
	}

	children = append(children,
		sdui.UINode{
			ID:   "q-insp-card",
			Kind: sdui.NodeCard,
			Props: map[string]any{
				"title":      bi("Agent 环境就绪", "Agent Readiness"),
				"subtitle":   bi(fmt.Sprintf("%d/%d 已认证 · %d 个 CLI", authCount, len(statuses), installedCount), fmt.Sprintf("%d/%d authed · %d CLIs", authCount, len(statuses), installedCount)),
				"badge":      fmt.Sprintf("%d/%d", authCount, len(statuses)),
				"badge_tone": string(readinessTone(installedCount, authCount)),
				"padding":    14,
				"gap":        6,
			},
			Children: kvNodes,
		},
		sdui.UINode{
			ID:       "q-insp-open-full",
			Kind:     sdui.NodeButton,
			ActionID: "open_full_page",
			Props: map[string]any{
				"label":   bi("打开完整配额与成本中心", "Open Full Cost Center"),
				"variant": "primary",
			},
		},
	)

	return sdui.Column("quota-inspector-root", 10, children...)
}

func buildQuotaPageRoot(statuses []providerStatus, usage UsageSnapshot, prefs quotaViewPrefs) sdui.UINode {
	installedCount, authCount := countReadiness(statuses)
	winKey := timeRangeKey(prefs.timeRange)
	provKey := ""
	if prefs.activeTab == 1 {
		provKey = providerFilterKey(prefs.providerFilter)
	}
	report := usage.BuildWindowReport(winKey, provKey)

	// Hero header (zero redundant page chrome — matches Meso Plugin Center rhythm)
	var subZh, subEn string
	switch {
	case usage.TotalFiles == 0:
		subZh = fmt.Sprintf("本地零网络扫描 · 已追踪 %d 个 Coding Agent · 暂未发现本地会话日志", len(statuses))
		subEn = fmt.Sprintf("Zero-network local monitor · tracking %d coding agents · no local session logs yet", len(statuses))
	case usage.CacheHits > 0:
		subZh = fmt.Sprintf("本地零网络增量扫描 · %d 个会话日志 · 复用增量索引 %d 个 · %dms", usage.TotalFiles, usage.CacheHits, usage.ScanDurationMs)
		subEn = fmt.Sprintf("Zero-network incremental scan · %d session logs · %d indexed unchanged · %dms", usage.TotalFiles, usage.CacheHits, usage.ScanDurationMs)
	default:
		subZh = fmt.Sprintf("本地零网络增量扫描 · 已解析 %d 个会话日志 · %dms", usage.TotalFiles, usage.ScanDurationMs)
		subEn = fmt.Sprintf("Zero-network incremental scan · parsed %d session logs · %dms", usage.TotalFiles, usage.ScanDurationMs)
	}

	header := sdui.UINode{
		ID:   "quota-hdr",
		Kind: sdui.NodeRow,
		Props: map[string]any{
			"justify": "between",
			"align":   "center",
			"gap":     12,
			"wrap":    true,
		},
		Children: []sdui.UINode{
			{
				ID:   "quota-hdr-titles",
				Kind: sdui.NodeColumn,
				Props: map[string]any{
					"grow": true,
					"gap":  3,
				},
				Children: []sdui.UINode{
					{
						ID:   "quota-title",
						Kind: sdui.NodeText,
						Props: map[string]any{
							"text":   bi("Agent 配额与成本中心", "Agent Quota & Cost Center"),
							"size":   18,
							"weight": "semibold",
						},
					},
					{
						ID:   "quota-subtitle",
						Kind: sdui.NodeText,
						Props: map[string]any{
							"text":  bi(subZh, subEn),
							"size":  12,
							"muted": true,
						},
					},
				},
			},
			{
				ID:   "quota-hdr-actions",
				Kind: sdui.NodeRow,
				Props: map[string]any{
					"fit_content": true,
					"gap":         8,
					"align":       "center",
				},
				Children: []sdui.UINode{
					{
						ID:       "quota-copy-btn",
						Kind:     sdui.NodeButton,
						ActionID: "copy_report",
						Props: map[string]any{
							"label":   bi("复制报表", "Copy Report"),
							"variant": "secondary",
						},
					},
					{
						ID:       "quota-refresh-btn",
						Kind:     sdui.NodeButton,
						ActionID: "refresh_quota",
						Props: map[string]any{
							"label":   bi("刷新扫描", "Refresh"),
							"variant": "primary",
						},
					},
				},
			},
		},
	}

	// View switcher + Time range switcher bar
	controlChildren := []sdui.UINode{
		sdui.Segmented(
			"quota-view-tabs",
			"view_tab",
			[]any{
				bi("用量总览", "Overview"),
				bi("模型与台账", "Models & Ledger"),
				bi("凭证与环境", "Credentials"),
			},
			prefs.activeTab,
			"set_view_tab",
		),
	}
	if prefs.activeTab != 2 {
		controlChildren = append(controlChildren, sdui.Segmented(
			"quota-time-range",
			"time_range",
			[]any{
				bi("今日", "Today"),
				bi("近 7 天", "7D"),
				bi("近 30 天", "30D"),
				bi("全部", "All"),
			},
			prefs.timeRange,
			"set_time_range",
		))
	}

	controlRow := sdui.UINode{
		ID:   "quota-controls",
		Kind: sdui.NodeRow,
		Props: map[string]any{
			"justify": "between",
			"align":   "center",
			"gap":     10,
			"wrap":    true,
		},
		Children: controlChildren,
	}

	sections := []sdui.UINode{header, controlRow}
	switch prefs.activeTab {
	case 1:
		sections = append(sections, buildModelsAndLedgerSections(usage, report, prefs)...)
	case 2:
		sections = append(sections, buildCredentialsSections(statuses, usage, prefs, installedCount, authCount)...)
	default:
		sections = append(sections, buildOverviewSections(statuses, usage, report, prefs, installedCount, authCount)...)
	}

	return sdui.Column("quota-page-root", 14, sections...)
}

func buildOverviewSections(
	statuses []providerStatus,
	usage UsageSnapshot,
	rep WindowReport,
	prefs quotaViewPrefs,
	installedCount, authCount int,
) []sdui.UINode {
	winLbl := timeRangeLabel(prefs.timeRange)

	// KPI 1: Estimated Cost
	costDelta := bi(fmt.Sprintf("今日 %s", formatUSD(usage.TodayCost)), fmt.Sprintf("Today %s", formatUSD(usage.TodayCost)))
	costTone := sdui.ToneAccent
	if prefs.dailyBudgetUSD > 0 && prefs.timeRange == 0 {
		pct := min(999, usage.TodayCost/prefs.dailyBudgetUSD*100)
		costDelta = bi(fmt.Sprintf("日预算 %.0f%%", pct), fmt.Sprintf("%.0f%% cap", pct))
		costTone = budgetTone(pct)
	} else if prefs.monthlyBudgetUSD > 0 && prefs.timeRange == 2 {
		pct := min(999, usage.MonthCost/prefs.monthlyBudgetUSD*100)
		costDelta = bi(fmt.Sprintf("月预算 %.0f%%", pct), fmt.Sprintf("%.0f%% cap", pct))
		costTone = budgetTone(pct)
	}
	costCaption := bi("当前窗口暂无消费记录", "No spend in selected range")
	if rep.Turns > 0 {
		costCaption = bi(
			fmt.Sprintf("单轮均价 %s · 共 %d 轮", formatUSD(rep.AvgCostPerTurn), rep.Turns),
			fmt.Sprintf("Avg %s/turn · %d turns", formatUSD(rep.AvgCostPerTurn), rep.Turns),
		)
	}

	// KPI 2: Total Tokens
	tokCaption := bi("入 0 · 出 0 · 缓 0", "In 0 · Out 0 · Cache 0")
	if rep.TotalTokens > 0 {
		tokCaption = bi(
			fmt.Sprintf("入 %s · 出 %s · 缓 %s", formatCompactTokens(rep.InputTokens), formatCompactTokens(rep.OutputTokens), formatCompactTokens(rep.CacheReadTokens+rep.CacheWriteTokens)),
			fmt.Sprintf("In %s · Out %s · Cache %s", formatCompactTokens(rep.InputTokens), formatCompactTokens(rep.OutputTokens), formatCompactTokens(rep.CacheReadTokens+rep.CacheWriteTokens)),
		)
	}

	// KPI 3: Prompt Cache Efficiency & Savings
	cacheVal := "—"
	cacheDelta := bi("暂无缓存", "No cache")
	cacheTone := sdui.ToneNeutral
	cacheCaption := bi("启用 Prompt Cache 可显著降低成本", "Prompt caching reduces input cost")
	if rep.InputTokens+rep.CacheReadTokens+rep.CacheWriteTokens > 0 {
		cacheVal = fmt.Sprintf("%.1f%%", rep.CacheHitPct)
		if rep.CacheSavingsUSD > 0 {
			cacheDelta = bi("省 "+formatUSD(rep.CacheSavingsUSD), "Saved "+formatUSD(rep.CacheSavingsUSD))
			cacheTone = sdui.ToneSuccess
		} else {
			cacheDelta = bi("缓存率", "Hit rate")
			cacheTone = sdui.ToneAccent
		}
		cacheCaption = bi(
			fmt.Sprintf("缓存读取 %s · 写入 %s", formatCompactTokens(rep.CacheReadTokens), formatCompactTokens(rep.CacheWriteTokens)),
			fmt.Sprintf("Read %s · Write %s", formatCompactTokens(rep.CacheReadTokens), formatCompactTokens(rep.CacheWriteTokens)),
		)
	}

	// KPI 4: Environment & Credentials Readiness
	readyNames := make([]string, 0, authCount)
	for _, st := range statuses {
		if st.AuthReady {
			readyNames = append(readyNames, shortAgentName(st.Spec.Name))
		}
	}
	readySub := bi("未检测到离线凭证，请前往「凭证与环境」查看", "No local credentials found yet")
	if len(readyNames) > 0 {
		joined := strings.Join(readyNames, " · ")
		readySub = bi(joined+" 已就绪", joined+" ready")
	}
	readyTone := readinessTone(installedCount, authCount)

	kpiGrid := sdui.Grid("quota-kpis", 4, 10,
		sdui.UINode{
			ID:   "q-kpi-cost",
			Kind: sdui.NodeKpiMetric,
			Tone: costTone,
			Props: map[string]any{
				"label":   bi("估算费用 ("+winLbl["zh-Hans"]+")", "Est. Spend ("+winLbl["en"]+")"),
				"value":   formatUSD(rep.CostUSD),
				"delta":   costDelta,
				"caption": costCaption,
			},
		},
		sdui.UINode{
			ID:   "q-kpi-tokens",
			Kind: sdui.NodeKpiMetric,
			Tone: sdui.ToneAccent,
			Props: map[string]any{
				"label":   bi("Token 消耗", "Total Tokens"),
				"value":   formatCompactTokens(rep.TotalTokens),
				"delta":   bi(fmt.Sprintf("%d 轮", rep.Turns), fmt.Sprintf("%d turns", rep.Turns)),
				"caption": tokCaption,
			},
		},
		sdui.UINode{
			ID:   "q-kpi-cache",
			Kind: sdui.NodeKpiMetric,
			Tone: cacheTone,
			Props: map[string]any{
				"label":   bi("缓存命中率", "Cache Hit Rate"),
				"value":   cacheVal,
				"delta":   cacheDelta,
				"caption": cacheCaption,
			},
		},
		sdui.UINode{
			ID:   "q-kpi-auth",
			Kind: sdui.NodeKpiMetric,
			Tone: readyTone,
			Props: map[string]any{
				"label":   bi("凭证与环境", "Credentials Ready"),
				"value":   fmt.Sprintf("%d / %d", authCount, len(statuses)),
				"delta":   bi(fmt.Sprintf("%d CLI 已装", installedCount), fmt.Sprintf("%d CLIs", installedCount)),
				"caption": readySub,
			},
		},
	)

	// Daily Activity Vertical Bar Chart Card
	trendCard := buildDailyTrendCard(rep, prefs)

	// Bottom 2-column insights: Agent Distribution + Budget Guardrails & Token Composition
	agentCard := buildAgentDistributionCard(rep)
	budgetCard := buildBudgetAndBreakdownCard(usage, rep, prefs)
	bottomGrid := sdui.Grid("quota-overview-split", 2, 12, agentCard, budgetCard)

	return []sdui.UINode{kpiGrid, trendCard, bottomGrid}
}

func buildDailyTrendCard(rep WindowReport, prefs quotaViewPrefs) sdui.UINode {
	items := make([]sdui.BarChartItem, 0, len(rep.ChartDays))
	maxVal := 0.0
	peakIdx := -1
	for i, d := range rep.ChartDays {
		v := d.CostUSD
		switch prefs.chartMetric {
		case 1:
			v = float64(d.TotalTokens)
		case 2:
			v = float64(d.Turns)
		}
		if v > maxVal {
			maxVal = v
			peakIdx = i
		}
	}
	for i, d := range rep.ChartDays {
		shortDate := d.Date
		if len(d.Date) >= 10 {
			shortDate = d.Date[5:10]
		}
		var val float64
		var valLbl string
		switch prefs.chartMetric {
		case 1:
			val = float64(d.TotalTokens)
			if d.TotalTokens > 0 {
				valLbl = formatCompactTokens(d.TotalTokens)
			}
		case 2:
			val = float64(d.Turns)
			if d.Turns > 0 {
				valLbl = fmt.Sprintf("%d", d.Turns)
			}
		default:
			val = d.CostUSD
			if d.CostUSD > 0 {
				valLbl = formatUSD(d.CostUSD)
			}
		}
		items = append(items, sdui.BarChartItem{
			Label:      shortDate,
			Value:      val,
			ValueLabel: valLbl,
			Tone:       sdui.ToneAccent,
			Highlight:  i == peakIdx && val > 0,
		})
	}

	peakBadge := bi("暂无活跃记录", "No activity")
	if peakIdx >= 0 && maxVal > 0 {
		pd := rep.ChartDays[peakIdx]
		shortPeak := pd.Date
		if len(pd.Date) >= 10 {
			shortPeak = pd.Date[5:10]
		}
		switch prefs.chartMetric {
		case 1:
			peakBadge = bi(fmt.Sprintf("峰值 %s · %s", shortPeak, formatCompactTokens(pd.TotalTokens)), fmt.Sprintf("Peak %s · %s", shortPeak, formatCompactTokens(pd.TotalTokens)))
		case 2:
			peakBadge = bi(fmt.Sprintf("峰值 %s · %d 轮", shortPeak, pd.Turns), fmt.Sprintf("Peak %s · %d turns", shortPeak, pd.Turns))
		default:
			peakBadge = bi(fmt.Sprintf("峰值 %s · %s", shortPeak, formatUSD(pd.CostUSD)), fmt.Sprintf("Peak %s · %s", shortPeak, formatUSD(pd.CostUSD)))
		}
	}

	summaryZh := fmt.Sprintf("活跃 %d/%d 天 · 日均 %s · %s tokens/天", rep.ActiveDays, len(rep.ChartDays), formatUSD(rep.AvgDailyCostUSD), formatCompactTokens(rep.AvgDailyTokens))
	summaryEn := fmt.Sprintf("Active %d/%d days · Avg %s/day · %s tok/day", rep.ActiveDays, len(rep.ChartDays), formatUSD(rep.AvgDailyCostUSD), formatCompactTokens(rep.AvgDailyTokens))
	if rep.ActiveDays == 0 {
		summaryZh = "该窗口内暂无本地会话消耗记录，可切换至「近 30 天」或「全部」查看历史趋势"
		summaryEn = "No local session usage in this window — try switching to 30D or All"
	}

	chartToolbar := sdui.UINode{
		ID:   "quota-trend-toolbar",
		Kind: sdui.NodeRow,
		Props: map[string]any{
			"justify": "between",
			"align":   "center",
			"gap":     8,
			"wrap":    true,
		},
		Children: []sdui.UINode{
			{
				ID:   "quota-trend-summary",
				Kind: sdui.NodeText,
				Props: map[string]any{
					"text":  bi(summaryZh, summaryEn),
					"size":  12,
					"muted": true,
				},
			},
			sdui.Segmented(
				"quota-metric-seg",
				"chart_metric",
				[]any{
					bi("费用 $", "Cost $"),
					bi("Tokens", "Tokens"),
					bi("轮次", "Turns"),
				},
				prefs.chartMetric,
				"set_chart_metric",
			),
		},
	}

	return sdui.UINode{
		ID:   "quota-usage-daily",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"title":      bi("每日消耗趋势", "Daily Usage Trend"),
			"badge":      peakBadge,
			"badge_tone": string(sdui.ToneAccent),
			"gap":        10,
		},
		Children: []sdui.UINode{
			chartToolbar,
			sdui.BarChart("quota-daily-chart", "vertical", 142, items, bi("暂无趋势数据", "No trend data yet")),
		},
	}
}

func buildAgentDistributionCard(rep WindowReport) sdui.UINode {
	items := make([]sdui.BarChartItem, 0, len(rep.ByProvider))
	for _, p := range rep.ByProvider {
		share := 0.0
		if rep.CostUSD > 0 {
			share = p.CostUSD / rep.CostUSD * 100
		} else if rep.TotalTokens > 0 {
			share = float64(p.TotalTokens) / float64(rep.TotalTokens) * 100
		}
		items = append(items, sdui.BarChartItem{
			Label:      providerDisplayName(p.Provider),
			Value:      math.Max(p.CostUSD, float64(p.TotalTokens)/1_000_000_000),
			ValueLabel: fmt.Sprintf("%s · %s", formatUSD(p.CostUSD), formatCompactTokens(p.TotalTokens)),
			Sublabel:   bi(fmt.Sprintf("%.0f%% · %d 轮", share, p.Turns), fmt.Sprintf("%.0f%% · %d turns", share, p.Turns)),
			Tone:       providerTone(p.Provider),
		})
	}

	var body []sdui.UINode
	if len(items) == 0 {
		body = []sdui.UINode{
			sdui.EmptyState("quota-agent-empty", bi("当前窗口无 Agent 消耗", "No agent usage in range"), bi("使用 Claude Code、Codex 或 Gemini 对话后自动汇总", "Usage from Claude Code, Codex, and Gemini appears here automatically")),
		}
	} else {
		body = []sdui.UINode{
			sdui.BarChart("quota-agent-chart", "horizontal", 0, items, nil),
		}
	}

	return sdui.UINode{
		ID:   "quota-agent-dist",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"title":    bi("各 Agent 费用占比", "Spend by Agent"),
			"subtitle": bi("按所选时间窗口统计", "Aggregated for selected time window"),
			"gap":      12,
		},
		Children: body,
	}
}

func buildBudgetAndBreakdownCard(usage UsageSnapshot, rep WindowReport, prefs quotaViewPrefs) sdui.UINode {
	children := make([]sdui.UINode, 0, 8)

	// Budget guardrails
	if prefs.dailyBudgetUSD > 0 {
		pct := min(100.0, usage.TodayCost/prefs.dailyBudgetUSD*100)
		children = append(children, sdui.UINode{
			ID:   "q-budget-daily",
			Kind: sdui.NodeProgress,
			Tone: budgetTone(pct),
			Props: map[string]any{
				"label":       bi("今日预算护栏", "Daily Budget Cap"),
				"value":       pct,
				"value_label": fmt.Sprintf("%s / %s (%.0f%%)", formatUSD(usage.TodayCost), formatUSD(prefs.dailyBudgetUSD), pct),
			},
		})
	} else {
		children = append(children, sdui.UINode{
			ID:   "q-budget-daily-off",
			Kind: sdui.NodeKeyValueRow,
			Props: map[string]any{
				"label": bi("今日预算护栏", "Daily Budget Cap"),
				"value": bi("不限制", "Unlimited"),
			},
		})
	}

	if prefs.monthlyBudgetUSD > 0 {
		pct := min(100.0, usage.MonthCost/prefs.monthlyBudgetUSD*100)
		children = append(children, sdui.UINode{
			ID:   "q-budget-monthly",
			Kind: sdui.NodeProgress,
			Tone: budgetTone(pct),
			Props: map[string]any{
				"label":       bi("滚动 30 天预算", "Rolling 30-Day Cap"),
				"value":       pct,
				"value_label": fmt.Sprintf("%s / %s (%.0f%%)", formatUSD(usage.MonthCost), formatUSD(prefs.monthlyBudgetUSD), pct),
			},
		})
	}

	children = append(children, sdui.Divider("q-budget-div"))

	// Token structure breakdown
	tot := float64(max(int64(1), rep.TotalTokens))
	tokRows := []struct {
		id    string
		zh    string
		en    string
		count int64
		tone  sdui.Tone
	}{
		{"q-tok-cread", "缓存读取 (Cache Read)", "Cache Read", rep.CacheReadTokens, sdui.ToneSuccess},
		{"q-tok-in", "常规输入 (Input)", "Input Tokens", rep.InputTokens, sdui.ToneAccent},
		{"q-tok-out", "模型输出 (Output)", "Output Tokens", rep.OutputTokens, sdui.ToneWarning},
		{"q-tok-cwrite", "缓存写入 (Cache Write)", "Cache Write", rep.CacheWriteTokens, sdui.ToneNeutral},
	}
	for _, tr := range tokRows {
		pct := 0.0
		if rep.TotalTokens > 0 {
			pct = float64(tr.count) * 100 / tot
		}
		children = append(children, sdui.UINode{
			ID:   tr.id,
			Kind: sdui.NodeProgress,
			Tone: tr.tone,
			Props: map[string]any{
				"label":       bi(tr.zh, tr.en),
				"value":       pct,
				"value_label": fmt.Sprintf("%s (%.0f%%)", formatCompactTokens(tr.count), pct),
			},
		})
	}

	return sdui.UINode{
		ID:   "quota-budget-breakdown",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"title":    bi("预算护栏与 Token 结构", "Budget Guardrails & Token Mix"),
			"subtitle": bi("可在插件详情 → 配置中自定义日/月预算上限", "Customize daily & 30-day caps in Plugin Detail → Config"),
			"gap":      10,
		},
		Children: children,
	}
}

func buildModelsAndLedgerSections(usage UsageSnapshot, rep WindowReport, prefs quotaViewPrefs) []sdui.UINode {
	filterRow := sdui.UINode{
		ID:   "quota-models-filter-row",
		Kind: sdui.NodeRow,
		Props: map[string]any{
			"justify": "between",
			"align":   "center",
			"gap":     10,
			"wrap":    true,
		},
		Children: []sdui.UINode{
			sdui.Select(
				"quota-provider-filter",
				"provider_filter",
				nil,
				[]any{
					bi("全部 Agent", "All Agents"),
					"Claude Code",
					"Codex CLI",
					"Gemini / Antigravity",
				},
				prefs.providerFilter,
				"set_provider_filter",
			),
			{
				ID:   "quota-models-count",
				Kind: sdui.NodeBadge,
				Tone: sdui.ToneAccent,
				Props: map[string]any{
					"label": bi(fmt.Sprintf("%d 个模型 · 合计 %s", len(rep.ByModel), formatUSD(rep.CostUSD)), fmt.Sprintf("%d models · %s total", len(rep.ByModel), formatUSD(rep.CostUSD))),
				},
			},
		},
	}

	// Top Models Horizontal Chart
	topN := min(len(rep.ByModel), 6)
	chartItems := make([]sdui.BarChartItem, 0, topN)
	for i := 0; i < topN; i++ {
		m := rep.ByModel[i]
		share := 0.0
		if rep.CostUSD > 0 {
			share = m.CostUSD / rep.CostUSD * 100
		}
		chartItems = append(chartItems, sdui.BarChartItem{
			Label:      m.Model,
			Value:      math.Max(m.CostUSD, float64(m.TotalTokens)/1_000_000_000),
			ValueLabel: fmt.Sprintf("%s · %s", formatUSD(m.CostUSD), formatCompactTokens(m.TotalTokens)),
			Sublabel:   fmt.Sprintf("%s · %.0f%%", providerDisplayName(m.Provider), share),
			Tone:       providerTone(m.Provider),
		})
	}

	var sections []sdui.UINode
	sections = append(sections, filterRow)

	if len(chartItems) > 0 {
		sections = append(sections, sdui.UINode{
			ID:   "quota-top-models-card",
			Kind: sdui.NodeCard,
			Props: map[string]any{
				"title":    bi("Top 模型费用排行", "Top Models by Spend"),
				"subtitle": bi("按本地 API 目录价估算，帮助识别主要成本来源", "Estimated using local API list prices to highlight top cost drivers"),
				"gap":      10,
			},
			Children: []sdui.UINode{
				sdui.BarChart("quota-top-models-chart", "horizontal", 0, chartItems, nil),
			},
		})
	}

	// Model Usage Detail Table
	sections = append(sections, sdui.UINode{
		ID:   "quota-usage-models",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"title":      bi("按模型用量与成本明细", "Token Usage & Cost by Model"),
			"subtitle":   bi(fmt.Sprintf("缓存读取共节省估算 %s", formatUSD(rep.CacheSavingsUSD)), fmt.Sprintf("Prompt cache saved est. %s", formatUSD(rep.CacheSavingsUSD))),
			"badge":      fmt.Sprintf("%d", len(rep.ByModel)),
			"badge_tone": string(sdui.ToneNeutral),
			"gap":        10,
		},
		Children: []sdui.UINode{
			buildModelUsageTable(rep.ByModel),
		},
	})

	// Daily Activity Ledger Table
	sections = append(sections, sdui.UINode{
		ID:   "quota-daily-ledger",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"title":      bi("每日消耗台账", "Daily Activity Ledger"),
			"subtitle":   bi(fmt.Sprintf("近 30 天累计 %s tokens (%s)", formatCompactTokens(usage.MonthTokens), formatUSD(usage.MonthCost)), fmt.Sprintf("30-day total %s tokens (%s)", formatCompactTokens(usage.MonthTokens), formatUSD(usage.MonthCost))),
			"badge":      bi(fmt.Sprintf("%d 天有记录", len(rep.DailyTable)), fmt.Sprintf("%d active days", len(rep.DailyTable))),
			"badge_tone": string(sdui.ToneNeutral),
			"gap":        10,
		},
		Children: []sdui.UINode{
			buildDailyUsageTable(rep.DailyTable),
		},
	})

	// Scan Sources & Methodology Disclosure
	sections = append(sections, sdui.UINode{
		ID:   "quota-methodology-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant": "tonal",
			"padding": 12,
			"gap":     6,
		},
		Children: []sdui.UINode{
			sdui.Collapsible(
				"quota-methodology",
				bi("扫描数据源与成本估算说明", "Log Sources & Cost Estimation Notes"),
				false,
				sdui.UINode{
					ID:   "q-meth-kv1",
					Kind: sdui.NodeKeyValueRow,
					Props: map[string]any{
						"label": bi("本地扫描目录", "Local Log Paths"),
						"value": "~/.claude/projects · ~/.codex/sessions · ~/.gemini",
						"mono":  true,
					},
				},
				sdui.UINode{
					ID:   "q-meth-kv2",
					Kind: sdui.NodeKeyValueRow,
					Props: map[string]any{
						"label": bi("增量缓存状态", "Incremental Cache"),
						"value": bi(fmt.Sprintf("已缓存 %d 文件 · 新解析 %d 文件 · 耗时 %dms", usage.CacheHits, usage.FilesParsed, usage.ScanDurationMs), fmt.Sprintf("%d cached · %d parsed · %dms", usage.CacheHits, usage.FilesParsed, usage.ScanDurationMs)),
						"mono":  true,
					},
				},
				sdui.UINode{
					ID:   "q-meth-note",
					Kind: sdui.NodeText,
					Props: map[string]any{
						"text":  bi("费用按公开 API 标准单价（含 Prompt Cache 读写折扣）估算；若使用订阅制套餐（如 Claude Max / ChatGPT Pro / Gemini），金额反映等效 API 价值。", "Costs are estimated from published API token rates including prompt cache discounts; for flat-rate subscriptions, figures represent equivalent API value."),
						"size":  11.5,
						"muted": true,
					},
				},
			),
		},
	})

	return sections
}

func buildCredentialsSections(
	statuses []providerStatus,
	usage UsageSnapshot,
	prefs quotaViewPrefs,
	installedCount, authCount int,
) []sdui.UINode {
	total := max(1, len(statuses))
	cliPct := float64(installedCount) * 100 / float64(total)
	authPct := float64(authCount) * 100 / float64(total)

	// Per-provider 30d usage index for enriching the readiness table
	monthRep := usage.BuildWindowReport("30d", "")
	provUsage := make(map[string]ProviderUsageRow, len(monthRep.ByProvider))
	for _, pr := range monthRep.ByProvider {
		provUsage[pr.Provider] = pr
	}

	readinessGrid := sdui.Grid("quota-readiness-summary", 2, 12,
		sdui.UINode{
			ID:   "q-cov-cli-card",
			Kind: sdui.NodeCard,
			Props: map[string]any{
				"variant": "tonal",
				"padding": 14,
				"gap":     8,
			},
			Children: []sdui.UINode{
				{
					ID:   "q-cov-cli-prog",
					Kind: sdui.NodeProgress,
					Tone: sdui.ToneAccent,
					Props: map[string]any{
						"label":       bi("本地 CLI 检测覆盖率", "Local CLI Coverage"),
						"value":       cliPct,
						"value_label": fmt.Sprintf("%d / %d (%.0f%%)", installedCount, len(statuses), cliPct),
						"caption":     bi("自动检测系统 PATH 中的 Coding Agent 可执行文件", "Detected automatically from your login shell PATH"),
					},
				},
			},
		},
		sdui.UINode{
			ID:   "q-cov-auth-card",
			Kind: sdui.NodeCard,
			Props: map[string]any{
				"variant": "tonal",
				"padding": 14,
				"gap":     8,
			},
			Children: []sdui.UINode{
				{
					ID:   "quota-cov-prog",
					Kind: sdui.NodeProgress,
					Tone: readinessTone(installedCount, authCount),
					Props: map[string]any{
						"label":       bi("离线凭证就绪覆盖率", "Authenticated Providers"),
						"value":       authPct,
						"value_label": fmt.Sprintf("%d / %d (%.0f%%)", authCount, len(statuses), authPct),
						"caption":     bi("仅检查环境变量与凭证文件是否存在，绝不读取或上传密钥明文", "Zero-network presence check only — secret contents are never read or uploaded"),
					},
				},
			},
		},
	)

	diagCard := sdui.UINode{
		ID:   "quota-readiness-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"title":      bi("Agent CLI 与凭证健康诊断", "Agent CLI & Credential Diagnostics"),
			"subtitle":   bi("查看每个 Agent 的安装状态、凭证来源、近 30 天用量以及一键排查指引", "Local CLI availability, offline credential source, 30-day activity, and setup guidance"),
			"badge":      bi(fmt.Sprintf("%d/%d 就绪", authCount, len(statuses)), fmt.Sprintf("%d/%d ready", authCount, len(statuses))),
			"badge_tone": string(readinessTone(installedCount, authCount)),
			"gap":        10,
		},
		Children: []sdui.UINode{
			{
				ID:       "quota-only-installed-sw",
				Kind:     sdui.NodeSwitch,
				BindKey:  "only_installed",
				ActionID: "toggle_only_installed",
				Props: map[string]any{
					"label":    bi("仅显示已安装或已认证的 Agent", "Show installed or authenticated agents only"),
					"subtitle": bi("隐藏尚未安装的扩展 Agent，聚焦当前常用环境", "Hide uninstalled optional agents to focus on your active setup"),
					"checked":  prefs.onlyInstalled,
				},
			},
			buildStatusTable(statuses, provUsage, prefs.onlyInstalled),
		},
	}

	return []sdui.UINode{readinessGrid, diagCard}
}

func buildStatusTable(statuses []providerStatus, provUsage map[string]ProviderUsageRow, onlyInstalled bool) sdui.UINode {
	rows := make([]any, 0, len(statuses))
	for _, st := range statuses {
		if onlyInstalled && !st.CLIInstalled && !st.AuthReady {
			continue
		}
		cliCell := map[string]any{
			"text":  bi("未安装", "Not installed"),
			"tone":  "neutral",
			"badge": true,
		}
		if st.CLIInstalled {
			cliCell = map[string]any{
				"text":  bi("已安装", "Installed"),
				"tone":  "success",
				"badge": true,
			}
		}

		var authCell map[string]any
		var advice any
		switch {
		case st.AuthReady:
			authCell = map[string]any{
				"text":  bi("已就绪 · "+st.AuthSource, "Ready · "+st.AuthSource),
				"tone":  "success",
				"badge": true,
			}
			if st.CLIInstalled {
				advice = map[string]any{"text": bi("环境正常，可直接使用", "Ready to run"), "tone": "success"}
			} else {
				advice = map[string]any{"text": bi(fmt.Sprintf("已检测到凭证，安装 %s CLI 后可用", st.Spec.Binary), fmt.Sprintf("Credentials found; install %s CLI", st.Spec.Binary)), "muted": true}
			}
		case st.CLIInstalled:
			authCell = map[string]any{
				"text":  bi("需配置凭证", "Sign-in needed"),
				"tone":  "warning",
				"badge": true,
			}
			envHint := ""
			if len(st.Spec.EnvKeys) > 0 {
				envHint = st.Spec.EnvKeys[0]
			}
			advice = map[string]any{
				"text": bi(fmt.Sprintf("运行 %s 或配置 %s", st.Spec.LoginCmd, envHint), fmt.Sprintf("Run %s or set %s", st.Spec.LoginCmd, envHint)),
				"tone": "warning",
			}
		default:
			authCell = map[string]any{
				"text":  bi("未配置", "Unconfigured"),
				"tone":  "neutral",
				"badge": true,
			}
			advice = map[string]any{
				"text":  bi(fmt.Sprintf("可选扩展：安装 %s 后自动识别", st.Spec.Binary), fmt.Sprintf("Optional: install %s CLI to enable", st.Spec.Binary)),
				"muted": true,
			}
		}

		usageCell := map[string]any{"text": bi("暂无日志", "No logs"), "muted": true}
		if st.Spec.LogKey != "" {
			if pr, ok := provUsage[st.Spec.LogKey]; ok && pr.TotalTokens > 0 {
				usageCell = map[string]any{
					"text":   fmt.Sprintf("%s · %s", formatUSD(pr.CostUSD), formatCompactTokens(pr.TotalTokens)),
					"weight": "medium",
				}
			}
		}

		rows = append(rows, []any{
			map[string]any{"text": st.Spec.Name, "weight": "medium"},
			cliCell,
			authCell,
			usageCell,
			advice,
		})
	}
	if len(rows) == 0 {
		rows = append(rows, []any{
			map[string]any{"text": bi("暂无匹配的 Agent", "No matching agents"), "muted": true},
			"—", "—", "—", "—",
		})
	}

	return sdui.UINode{
		ID:   "quota-table",
		Kind: sdui.NodeDataTable,
		Props: map[string]any{
			"columns": []any{
				bi("Agent", "Agent"),
				bi("本地 CLI", "Local CLI"),
				bi("离线凭证", "Credentials"),
				bi("近 30 天用量", "30-Day Usage"),
				bi("排查与建议", "Guidance"),
			},
			"column_weights": []float64{1.25, 0.85, 1.45, 1.2, 1.95},
			"column_aligns":  []string{"left", "left", "left", "left", "left"},
			"rows":           rows,
		},
	}
}

func buildModelUsageTable(rowsIn []ModelUsageRow) sdui.UINode {
	rows := make([]any, 0, len(rowsIn))
	for _, r := range rowsIn {
		hitPct := "—"
		if denom := r.Input + r.CacheRead + r.CacheWrite; denom > 0 && r.CacheRead > 0 {
			hitPct = fmt.Sprintf("%.0f%%", float64(r.CacheRead)*100/float64(denom))
		}
		rows = append(rows, []any{
			map[string]any{"text": shortAgentName(providerDisplayName(r.Provider)), "tone": string(providerTone(r.Provider)), "badge": true},
			map[string]any{"text": r.Model, "mono": true, "weight": "medium"},
			fmt.Sprintf("%d", r.Turns),
			formatCompactTokens(r.Input),
			formatCompactTokens(r.Output),
			formatCompactTokens(r.Cached),
			map[string]any{"text": hitPct, "tone": "success"},
			map[string]any{"text": formatUSD(r.CostUSD), "weight": "medium"},
		})
	}
	if len(rows) == 0 {
		rows = append(rows, []any{
			"—",
			map[string]any{"text": bi("当前筛选范围内暂无模型消耗记录", "No model usage in selected range"), "muted": true},
			"0", "0", "0", "0", "—", "$0.00",
		})
	}
	return sdui.UINode{
		ID:   "usage-model-table",
		Kind: sdui.NodeDataTable,
		Props: map[string]any{
			"columns": []any{
				bi("提供商", "Provider"),
				bi("模型", "Model"),
				bi("轮次", "Turns"),
				bi("输入", "Input"),
				bi("输出", "Output"),
				bi("缓存", "Cached"),
				bi("命中", "Hit"),
				bi("估算费用", "Est. Cost"),
			},
			"column_weights": []float64{1.05, 2.35, 0.65, 0.9, 0.9, 0.95, 0.75, 1.0},
			"column_aligns":  []string{"left", "left", "right", "right", "right", "right", "right", "right"},
			"rows":           rows,
		},
	}
}

func buildDailyUsageTable(daily []DailyUsageRow) sdui.UINode {
	rows := make([]any, 0, len(daily))
	for _, d := range daily {
		rows = append(rows, []any{
			map[string]any{"text": d.Date, "mono": true, "weight": "medium"},
			fmt.Sprintf("%d", d.Turns),
			formatCompactTokens(d.Input),
			formatCompactTokens(d.Output),
			formatCompactTokens(d.Cached),
			formatCompactTokens(d.TotalTokens),
			map[string]any{"text": formatUSD(d.CostUSD), "weight": "medium"},
		})
	}
	if len(rows) == 0 {
		rows = append(rows, []any{
			map[string]any{"text": bi("暂无每日记录", "No daily activity"), "muted": true},
			"0", "0", "0", "0", "0", "$0.00",
		})
	}
	return sdui.UINode{
		ID:   "usage-daily-table",
		Kind: sdui.NodeDataTable,
		Props: map[string]any{
			"columns": []any{
				bi("日期", "Date"),
				bi("轮次", "Turns"),
				bi("输入", "Input"),
				bi("输出", "Output"),
				bi("缓存", "Cached"),
				bi("总计", "Total"),
				bi("估算费用", "Est. Cost"),
			},
			"column_weights": []float64{1.25, 0.7, 0.95, 0.95, 0.95, 1.05, 1.0},
			"column_aligns":  []string{"left", "right", "right", "right", "right", "right", "right"},
			"rows":           rows,
		},
	}
}

func formatMarkdownReport(statuses []providerStatus, usage UsageSnapshot, prefs quotaViewPrefs) string {
	winKey := timeRangeKey(prefs.timeRange)
	winLbl := timeRangeLabel(prefs.timeRange)["zh-Hans"]
	rep := usage.BuildWindowReport(winKey, "")
	installed, authed := countReadiness(statuses)

	var b strings.Builder
	fmt.Fprintf(&b, "# MyCode Agent 配额与成本报表 (%s)\n\n", winLbl)
	fmt.Fprintf(&b, "- 导出时间: %s\n", time.Now().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "- 估算费用: %s (今日 %s · 30天 %s)\n", formatUSD(rep.CostUSD), formatUSD(usage.TodayCost), formatUSD(usage.MonthCost))
	fmt.Fprintf(&b, "- Token 消耗: %s (输入 %s / 输出 %s / 缓存读取 %s / 缓存写入 %s)\n",
		formatCompactTokens(rep.TotalTokens),
		formatCompactTokens(rep.InputTokens),
		formatCompactTokens(rep.OutputTokens),
		formatCompactTokens(rep.CacheReadTokens),
		formatCompactTokens(rep.CacheWriteTokens),
	)
	fmt.Fprintf(&b, "- Prompt Cache 命中率: %.1f%% (估算节省 %s)\n", rep.CacheHitPct, formatUSD(rep.CacheSavingsUSD))
	fmt.Fprintf(&b, "- 环境状态: %d/%d CLI 已安装 · %d/%d 凭证就绪\n", installed, len(statuses), authed, len(statuses))

	if len(rep.ByModel) > 0 {
		b.WriteString("\n## 按模型明细\n\n| 提供商 | 模型 | 轮次 | 总 Tokens | 估算费用 |\n| --- | --- | ---: | ---: | ---: |\n")
		for _, m := range rep.ByModel {
			fmt.Fprintf(&b, "| %s | `%s` | %d | %s | %s |\n",
				providerDisplayName(m.Provider), m.Model, m.Turns, formatCompactTokens(m.TotalTokens), formatUSD(m.CostUSD))
		}
	}
	return b.String()
}

func budgetTone(pct float64) sdui.Tone {
	switch {
	case pct >= 100:
		return sdui.ToneDanger
	case pct >= 80:
		return sdui.ToneWarning
	default:
		return sdui.ToneSuccess
	}
}

func readinessTone(installed, authed int) sdui.Tone {
	switch {
	case authed > 0 && authed >= installed:
		return sdui.ToneSuccess
	case authed > 0:
		return sdui.ToneWarning
	default:
		return sdui.ToneNeutral
	}
}

func shortAgentName(name string) string {
	switch name {
	case "Claude Code":
		return "Claude"
	case "Codex CLI":
		return "Codex"
	case "Antigravity / Gemini", "Gemini / Antigravity":
		return "Gemini"
	default:
		return name
	}
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, defaultProbeEnv())
	_ = srv.Serve(context.Background())
}

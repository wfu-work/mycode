package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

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

func buildQuotaSettingsRoot(statuses []providerStatus, usage UsageSnapshot, prefs quotaViewPrefs, installedCount, authCount int) sdui.UINode {
	rep30 := usage.BuildWindowReport("30d", "")
	dailyPct := 0.0
	if prefs.dailyBudgetUSD > 0 {
		dailyPct = math.Min(100, usage.TodayCost/prefs.dailyBudgetUSD*100)
	}
	monthlyPct := 0.0
	if prefs.monthlyBudgetUSD > 0 {
		monthlyPct = math.Min(100, usage.MonthCost/prefs.monthlyBudgetUSD*100)
	}
	warnThreshold := prefs.alertThresholdPct
	if warnThreshold <= 0 {
		warnThreshold = 80
	}
	guardTone := func(pct float64) sdui.Tone {
		switch {
		case pct >= 100:
			return sdui.ToneDanger
		case pct >= warnThreshold:
			return sdui.ToneWarning
		default:
			return sdui.ToneSuccess
		}
	}

	dailyCapCaption := bi("未设置日预算上限", "No daily cap")
	if prefs.dailyBudgetUSD > 0 {
		dailyCapCaption = bi(
			fmt.Sprintf("日预算 $%.0f · 已用 %.0f%%", prefs.dailyBudgetUSD, dailyPct),
			fmt.Sprintf("Daily cap $%.0f · %.0f%% used", prefs.dailyBudgetUSD, dailyPct),
		)
	}
	monthCapCaption := bi("未设置 30 天上限", "No 30-day cap")
	if prefs.monthlyBudgetUSD > 0 {
		monthCapCaption = bi(
			fmt.Sprintf("30 天预算 $%.0f · 已用 %.0f%%", prefs.monthlyBudgetUSD, monthlyPct),
			fmt.Sprintf("30d cap $%.0f · %.0f%% used", prefs.monthlyBudgetUSD, monthlyPct),
		)
	}
	cacheCaption := bi(
		fmt.Sprintf("缓存命中 %.1f%% · %s tokens", rep30.CacheHitPct, formatCompactTokens(rep30.TotalTokens)),
		fmt.Sprintf("%.1f%% cache hit · %s tokens", rep30.CacheHitPct, formatCompactTokens(rep30.TotalTokens)),
	)

	kpiGrid := sdui.UINode{
		ID:   "quota-set-kpis",
		Kind: sdui.NodeGrid,
		Props: map[string]any{
			"columns": 3,
			"gap":     10,
		},
		Children: []sdui.UINode{
			{
				ID:   "quota-set-kpi-today",
				Kind: sdui.NodeKpiMetric,
				Tone: guardTone(dailyPct),
				Props: map[string]any{
					"label":   bi("今日估算费用", "Today's Spend"),
					"value":   formatUSD(usage.TodayCost),
					"caption": dailyCapCaption,
				},
			},
			{
				ID:   "quota-set-kpi-month",
				Kind: sdui.NodeKpiMetric,
				Tone: guardTone(monthlyPct),
				Props: map[string]any{
					"label":   bi("近 30 天估算费用", "30-Day Spend"),
					"value":   formatUSD(usage.MonthCost),
					"caption": monthCapCaption,
				},
			},
			{
				ID:   "quota-set-kpi-cache",
				Kind: sdui.NodeKpiMetric,
				Tone: sdui.ToneSuccess,
				Props: map[string]any{
					"label":   bi("近 30 天缓存节省", "30-Day Cache Savings"),
					"value":   formatUSD(rep30.CacheSavingsUSD),
					"caption": cacheCaption,
				},
			},
		},
	}

	actionRow := sdui.UINode{
		ID:   "quota-set-actions",
		Kind: sdui.NodeRow,
		Props: map[string]any{
			"gap":   8,
			"wrap":  true,
			"align": "center",
		},
		Children: []sdui.UINode{
			{
				ID:       "quota-set-open-modal",
				Kind:     sdui.NodeButton,
				ActionID: "open_usage_modal",
				Props: map[string]any{
					"label":   bi("打开额度与用量看板", "Open Quota & Usage Modal"),
					"variant": "primary",
				},
			},
			{
				ID:       "quota-set-open-page",
				Kind:     sdui.NodeButton,
				ActionID: "open_full_page",
				Props: map[string]any{
					"label":   bi("打开完整台账页", "Open Full Ledger"),
					"variant": "secondary",
				},
			},
			{
				ID:       "quota-set-copy",
				Kind:     sdui.NodeButton,
				ActionID: "copy_report",
				Props: map[string]any{
					"label":   bi("复制 Markdown 报表", "Copy Report"),
					"variant": "secondary",
				},
			},
			{
				ID:       "quota-set-refresh",
				Kind:     sdui.NodeButton,
				ActionID: "refresh_settings",
				Props: map[string]any{
					"label":   bi("重新扫描日志", "Rescan Logs"),
					"variant": "secondary",
				},
			},
		},
	}

	heroCard := sdui.UINode{
		ID:   "quota-set-hero-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"title":    bi("额度与用量总览", "Quota & Cost Overview"),
			"subtitle": bi("开启插件后，主界面左下角设置按钮左侧将常驻统计入口（快捷键 ⇧⌘U）", "When enabled, a statistics trigger appears next to Settings in the sidebar footer (⇧⌘U)"),
		},
		Children: []sdui.UINode{kpiGrid, actionRow},
	}

	var budgetChildren []sdui.UINode
	if prefs.dailyBudgetUSD > 0 {
		budgetChildren = append(budgetChildren, sdui.UINode{
			ID:   "quota-set-prog-daily",
			Kind: sdui.NodeProgress,
			Tone: guardTone(dailyPct),
			Props: map[string]any{
				"label": bi(
					fmt.Sprintf("今日预算进度（%s / $%.0f）", formatUSD(usage.TodayCost), prefs.dailyBudgetUSD),
					fmt.Sprintf("Daily budget (%s / $%.0f)", formatUSD(usage.TodayCost), prefs.dailyBudgetUSD),
				),
				"value": dailyPct,
			},
		})
	}
	if prefs.monthlyBudgetUSD > 0 {
		budgetChildren = append(budgetChildren, sdui.UINode{
			ID:   "quota-set-prog-month",
			Kind: sdui.NodeProgress,
			Tone: guardTone(monthlyPct),
			Props: map[string]any{
				"label": bi(
					fmt.Sprintf("30 天预算进度（%s / $%.0f）", formatUSD(usage.MonthCost), prefs.monthlyBudgetUSD),
					fmt.Sprintf("30-day budget (%s / $%.0f)", formatUSD(usage.MonthCost), prefs.monthlyBudgetUSD),
				),
				"value": monthlyPct,
			},
		})
	}
	budgetChildren = append(budgetChildren, sdui.UINode{
		ID:   "quota-set-kv-scan",
		Kind: sdui.NodeKeyValueRow,
		Props: map[string]any{
			"label": bi("本地环境与日志探测", "Local CLI & Log Discovery"),
			"value": bi(
				fmt.Sprintf("已安装 %d/%d 个 Agent · 已认证 %d 个 · 已索引 %d 个会话日志", installedCount, len(statuses), authCount, usage.TotalFiles),
				fmt.Sprintf("%d/%d CLI installed · %d authed · %d local session logs indexed", installedCount, len(statuses), authCount, usage.TotalFiles),
			),
		},
	})

	budgetCard := sdui.UINode{
		ID:   "quota-set-budget-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"title":    bi("预算护栏与日志健康度", "Budget Guardrails & Discovery"),
			"subtitle": bi(fmt.Sprintf("预警阈值 %.0f%%，可在下方参数配置中随时调整并实时生效", warnThreshold), fmt.Sprintf("Alert threshold %.0f%% — adjust parameters below for instant updates", warnThreshold)),
		},
		Children: budgetChildren,
	}

	return sdui.Column("quota-settings-root", 12, heroCard, budgetCard)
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
						ID:       "quota-open-modal-btn",
						Kind:     sdui.NodeButton,
						ActionID: "open_usage_modal",
						Props: map[string]any{
							"label":   bi("额度弹窗", "Usage Modal"),
							"variant": "secondary",
						},
					},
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

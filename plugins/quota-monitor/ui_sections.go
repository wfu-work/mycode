package main

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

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

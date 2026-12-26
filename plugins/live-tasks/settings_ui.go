package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

var (
	idleModeValues   = []string{"zero_running", "idle_text", "hide"}
	popWidthValues   = []int{380, 448, 540}
	defFilterValues  = []string{"live", "waiting", "all", "attention"}
	sortOrderValues  = []string{"priority", "elapsed_desc", "context_desc"}
	recentLimValues  = []int{0, 6, 12, 20, 30}
	slowRunMinValues = []int{0, 5, 10, 20, 30}
	highCtxPctValues = []int{0, 70, 80, 90}
)

func ltFitRow(id string, gap float64, justify, align string, children ...sdui.UINode) sdui.UINode {
	return sdui.UINode{
		ID:   id,
		Kind: sdui.NodeRow,
		Props: map[string]any{
			"gap":         gap,
			"justify":     justify,
			"align":       align,
			"fit_content": true,
		},
		Children: children,
	}
}

func ltIconBtn(id string, label any, variant, icon, actionID string, disabled bool) sdui.UINode {
	props := map[string]any{
		"label":   label,
		"variant": variant,
	}
	if icon != "" {
		props["icon"] = icon
	}
	if disabled {
		props["disabled"] = true
	}
	return sdui.UINode{
		ID:       id,
		Kind:     sdui.NodeButton,
		ActionID: actionID,
		Props:    props,
	}
}

func ltIndexOfStr(opts []string, val string, fallback int) int {
	v := strings.ToLower(strings.TrimSpace(val))
	for i, o := range opts {
		if strings.EqualFold(o, v) {
			return i
		}
	}
	return fallback
}

func ltIndexOfInt(opts []int, val, fallback int) int {
	for i, o := range opts {
		if o == val {
			return i
		}
	}
	return fallback
}

func ltFormInt(form map[string]any, key string, fallback int) int {
	if form == nil {
		return fallback
	}
	if v, ok := parseInt(form[key]); ok {
		return v
	}
	return fallback
}

func ltFormBool(form map[string]any, key string, fallback bool) bool {
	if form == nil {
		return fallback
	}
	if b, ok := parseBool(form[key]); ok {
		return b
	}
	return fallback
}

func renderSettingsView(snap *sidecar.LiveSessionsSnapshot, state *monitorState) *sdui.UIResponse {
	if snap == nil {
		snap = &sidecar.LiveSessionsSnapshot{}
	}
	cfg, _, _ := state.snapshot()
	state.mu.Lock()
	stTab := state.settingsTab
	state.mu.Unlock()

	slowCount := 0
	highCtxCount := 0
	for _, s := range snap.Sessions {
		if isSlowSession(s, cfg) {
			slowCount++
		}
		if isHighContextSession(s, cfg) {
			highCtxCount++
		}
	}

	// Top status pill reflects real-time state.
	pillLbl := bi("全部空闲", "All Idle")
	pillTone := sdui.ToneNeutral
	if snap.WaitingThreads > 0 {
		pillLbl = bi(fmt.Sprintf("%d 待审批", snap.WaitingThreads), fmt.Sprintf("%d waiting", snap.WaitingThreads))
		pillTone = sdui.ToneDanger
	} else if snap.RunningThreads > 0 || snap.RunningSubagents > 0 {
		pillLbl = bi(fmt.Sprintf("%d 运行中", snap.RunningThreads), fmt.Sprintf("%d running", snap.RunningThreads))
		pillTone = sdui.ToneWarning
	}

	topBar := sdui.Row(
		"lt-set-topbar", 10, "space-between", "center",
		ltFitRow(
			"lt-set-tabs-wrap", 0, "start", "center",
			sdui.Segmented(
				"lt-set-seg",
				"lt_settings_tab",
				[]any{
					bi("顶栏胶囊与弹层", "Capsule & Popover"),
					bi("卡片信息与排序", "Cards & Sorting"),
					bi("预警阈值与诊断", "Alerts & Diagnostics"),
				},
				stTab,
				"settings_switch_tab",
			),
		),
		ltFitRow(
			"lt-set-right", 8, "end", "center",
			sdui.StatusPillL("lt-set-pill", pillLbl, pillTone),
			ltIconBtn("lt-set-open-mon", bi("打开全屏监控页", "Open Live Monitor"), "primary", "grid", "open_monitor_page", false),
		),
	)

	capPrevZh, capPrevEn, _ := topBarCapsulePreviewText(snap, cfg)
	waitSub := bi("暂无阻塞审批操作", "No pending approvals")
	waitTone := sdui.ToneNeutral
	if snap.WaitingThreads > 0 {
		waitSub = bi("需人工确认后继续执行", "Needs user confirmation")
		waitTone = sdui.ToneDanger
	}
	kpis := sdui.Grid(
		"lt-set-kpis", 3, 12,
		sdui.KpiL(
			"lt-set-kpi-run",
			bi("运行中主会话", "Running Sessions"),
			fmt.Sprintf("%d", snap.RunningThreads),
			bi(fmt.Sprintf("含 %d 个活跃子代理（共 %d）", snap.RunningSubagents, snap.TotalSubagents), fmt.Sprintf("%d active subagents (%d total)", snap.RunningSubagents, snap.TotalSubagents)),
			toneIfPos(snap.RunningThreads, sdui.ToneWarning),
		),
		sdui.KpiL(
			"lt-set-kpi-wait",
			bi("等待审批", "Waiting Approval"),
			fmt.Sprintf("%d", snap.WaitingThreads),
			waitSub,
			waitTone,
		),
		sdui.KpiL(
			"lt-set-kpi-total",
			bi("工作区聚合会话", "Workspace Sessions"),
			fmt.Sprintf("%d", len(snap.Sessions)),
			bi(fmt.Sprintf("顶栏：%s · 弹层 %dpx", capPrevZh, cfg.PopoverWidth), fmt.Sprintf("Topbar: %s · %dpx", capPrevEn, cfg.PopoverWidth)),
			sdui.ToneAccent,
		),
	)

	var bodyCards []sdui.UINode
	switch stTab {
	case 1:
		bodyCards = append(bodyCards,
			sdui.CardL(
				"lt-set-sort-card",
				bi("会话排序与展示上限", "Session Sorting & Limits"),
				bi("按你的排障习惯决定悬浮面板和全屏监控页中的任务排列顺序与历史保留条数", "Choose how active sessions are ordered and how many recent completed sessions stay visible"),
				nil,
				sdui.ToneNeutral,
				sdui.Grid("lt-set-sort-grid", 2, 12,
					sdui.UINode{
						ID:      "lt-set-sort-sel",
						Kind:    sdui.NodeSelect,
						BindKey: "lt_sort_order_idx",
						Props: map[string]any{
							"variant": "dropdown",
							"label":   bi("会话列表排序规则", "Session Sort Order"),
							"options": []any{
								bi("待审批置顶 + 运行中优先（推荐）", "Waiting & Running First (Recommended)"),
								bi("按耗时从长到短（快速定位卡顿）", "Longest Elapsed First"),
								bi("按上下文占用从高到低", "Highest Context Usage First"),
							},
							"selected": ltIndexOfStr(sortOrderValues, cfg.SortOrder, 0),
						},
					},
					sdui.UINode{
						ID:      "lt-set-recent-sel",
						Kind:    sdui.NodeSelect,
						BindKey: "lt_recent_limit_idx",
						Props: map[string]any{
							"variant": "dropdown",
							"label":   bi("「全部」视图最近已完成展示条数", "Recent Completed Sessions Limit"),
							"options": []any{
								bi("不展示已完成会话 (0 条)", "Hide Completed (0)"),
								bi("保留最近 6 条（默认）", "Keep last 6 (Default)"),
								bi("保留最近 12 条", "Keep last 12"),
								bi("保留最近 20 条", "Keep last 20"),
								bi("保留最近 30 条", "Keep last 30"),
							},
							"selected": ltIndexOfInt(recentLimValues, cfg.RecentFinishedLimit, 1),
						},
					},
				),
			),
			sdui.CardL(
				"lt-set-card-opts",
				bi("任务卡片遥测与子代理树", "Card Telemetry & Subagent Tree"),
				bi("控制每张任务卡片中展示的速率、耗时、快捷停止按钮以及嵌套子代理树的默认展开行为", "Control speed/context telemetry, elapsed time, quick Stop button, and nested subagent expansion"),
				nil,
				sdui.ToneNeutral,
				sdui.Switch("lt-set-sw-tele", "lt_show_telemetry", "显示实时输出速率（t/s）与上下文占比（%）", cfg.ShowTelemetry, ""),
				sdui.Switch("lt-set-sw-elap", "lt_show_elapsed", "显示当前会话运行耗时", cfg.ShowElapsed, ""),
				sdui.Switch("lt-set-sw-stop", "lt_show_stop", "在悬浮面板卡片内显示快捷「停止」按钮（关闭可防误触，全屏监控页始终保留）", cfg.ShowStopButton, ""),
				sdui.Switch("lt-set-sw-exp", "lt_expand_subs", "默认展开每个主会话下的嵌套子代理任务行", cfg.ExpandSubagentsByDefault, ""),
				sdui.Switch("lt-set-sw-runsub", "lt_running_subs_only", "展开子代理树时优先仅展示仍在运行中的子代理（隐藏已完成子项，保持紧凑）", cfg.RunningSubagentsOnly, ""),
				sdui.Row("lt-set-cards-act", 8, "end", "center",
					ltIconBtn("lt-set-cards-save", bi("保存卡片与排序设置", "Save Card & Sort Settings"), "primary", "check_circle", "save_settings_cards", false),
				),
			),
		)

	case 2:
		alertSummary := bi("全部会话健康，暂无触发预警", "All sessions healthy — no active alerts")
		alertTone := sdui.ToneSuccess
		if slowCount > 0 || highCtxCount > 0 {
			alertSummary = bi(
				fmt.Sprintf("%d 个超时风险 · %d 个高上下文占用", slowCount, highCtxCount),
				fmt.Sprintf("%d slow · %d high-context", slowCount, highCtxCount),
			)
			alertTone = sdui.ToneWarning
		}

		diagChildren := []sdui.UINode{
			sdui.KeyValueL("lt-set-kv-alerts", bi("当前预警命中状态", "Active Alert Matches"), alertSummary, false, alertTone, true),
			sdui.KeyValueL("lt-set-kv-cap", bi("顶栏胶囊当前文案", "Current Top-Bar Capsule"), bi(capPrevZh, capPrevEn), true, sdui.ToneNeutral, false),
		}

		// Show up to 3 currently active/waiting sessions as quick clickable rows for instant inspection.
		activeRows := make([]sdui.UINode, 0, 3)
		for _, s := range sortSessions(filterSessions(snap.Sessions, "live", 0), cfg) {
			if len(activeRows) >= 3 {
				break
			}
			dot := "warning"
			meta := formatElapsed(s.ElapsedSec)
			if s.Status == "waiting" {
				dot = "danger"
				meta = "待审批 · " + meta
			}
			sub := firstNonEmpty(s.RepoName, "轻量对话")
			if s.ContextPct > 0 {
				sub += fmt.Sprintf(" · 上下文 %d%%", s.ContextPct)
			}
			activeRows = append(activeRows, sdui.UINode{
				ID:       "lt-set-live-" + sanitizeID(s.ThreadID),
				Kind:     sdui.NodeListItem,
				ActionID: "open_thread:" + s.ThreadID,
				Props: map[string]any{
					"title":      firstNonEmpty(s.Title, s.ThreadID),
					"subtitle":   sub,
					"meta":       meta,
					"meta_badge": s.Status == "waiting" || isSlowSession(s, cfg),
					"dot_tone":   dot,
					"dense":      true,
				},
			})
		}
		if len(activeRows) > 0 {
			diagChildren = append(diagChildren, sdui.Inset("lt-set-live-box", activeRows...))
		}
		diagChildren = append(diagChildren, sdui.Row("lt-set-diag-act", 8, "space-between", "center",
			ltFitRow("lt-set-diag-left", 8, "start", "center",
				ltIconBtn("lt-set-reset", bi("恢复默认设置", "Reset Defaults"), "secondary", "refresh", "settings_reset_defaults", false),
				ltIconBtn("lt-set-export", bi("复制配置 JSON", "Copy Config JSON"), "ghost", "copy", "settings_export_config", false),
			),
			ltIconBtn("lt-set-refresh", bi("刷新实时状态", "Refresh Snapshot"), "secondary", "refresh", "settings_refresh", false),
		))

		bodyCards = append(bodyCards,
			sdui.CardL(
				"lt-set-alert-card",
				bi("异常预警与高亮阈值", "Health Thresholds & Visual Alerts"),
				bi("自动识别长时间卡顿或上下文即将耗尽的后台任务，并在卡片与顶栏中醒目高亮提示", "Highlight slow/stuck runs, high context usage, and pending approval blockers automatically"),
				nil,
				sdui.ToneNeutral,
				sdui.Grid("lt-set-alert-grid", 2, 12,
					sdui.UINode{
						ID:      "lt-set-slow-sel",
						Kind:    sdui.NodeSelect,
						BindKey: "lt_slow_min_idx",
						Props: map[string]any{
							"variant": "dropdown",
							"label":   bi("长耗时卡顿预警阈值", "Slow-Run Alert Threshold"),
							"options": []any{
								bi("关闭超时预警", "Disabled"),
								bi("超过 5 分钟高亮提示", "After 5 minutes"),
								bi("超过 10 分钟高亮提示（默认）", "After 10 minutes (Default)"),
								bi("超过 20 分钟高亮提示", "After 20 minutes"),
								bi("超过 30 分钟高亮提示", "After 30 minutes"),
							},
							"selected": ltIndexOfInt(slowRunMinValues, cfg.SlowRunThresholdMin, 2),
						},
					},
					sdui.UINode{
						ID:      "lt-set-ctx-sel",
						Kind:    sdui.NodeSelect,
						BindKey: "lt_high_ctx_idx",
						Props: map[string]any{
							"variant": "dropdown",
							"label":   bi("高上下文占用预警阈值", "High-Context Alert Threshold"),
							"options": []any{
								bi("关闭上下文预警", "Disabled"),
								bi("达到 70% 时高亮提醒", "At 70% context"),
								bi("达到 80% 时高亮提醒（默认）", "At 80% context (Default)"),
								bi("达到 90% 时高亮提醒", "At 90% context"),
							},
							"selected": ltIndexOfInt(highCtxPctValues, cfg.HighContextPct, 2),
						},
					},
				),
				sdui.Switch("lt-set-sw-waitred", "lt_highlight_wait_red", "存在待审批会话时，顶栏胶囊切换为醒目红色警示态并在面板中自动置顶", cfg.HighlightWaitingRed, ""),
				sdui.Row("lt-set-alert-act", 8, "end", "center",
					ltIconBtn("lt-set-alert-save", bi("保存预警阈值设置", "Save Alert Thresholds"), "primary", "check_circle", "save_settings_alerts", false),
				),
			),
			sdui.CardL(
				"lt-set-diag-card",
				bi("实时遥测健康诊断与维护", "Live Telemetry & Maintenance"),
				bi("实时预览顶栏胶囊状态与预警命中情况，可一键跳转活跃任务或恢复默认配置", "Preview current capsule output, active alerts, and reset monitoring preferences"),
				pillLbl,
				pillTone,
				diagChildren...,
			),
		)

	default:
		bodyCards = append(bodyCards,
			sdui.CardL(
				"lt-set-cap-card",
				bi("顶部状态栏胶囊外观", "Top-Bar Capsule Appearance"),
				bi("定制窗口右上角全局任务胶囊的空闲态样式、展示维度与运行期呼吸动画，保存后即时生效", "Customize idle presentation, visible counters, and pulse animation of the top-right status capsule"),
				bi(capPrevZh, capPrevEn),
				pillTone,
				sdui.UINode{
					ID:      "lt-set-idle-sel",
					Kind:    sdui.NodeSelect,
					BindKey: "lt_idle_mode_idx",
					Props: map[string]any{
						"variant": "dropdown",
						"label":   bi("全部会话空闲时的顶栏显示方式", "Idle State Presentation"),
						"options": []any{
							bi("柔和显示「0 运行」（默认）", "Show subtle \"0 running\" (Default)"),
							bi("柔和显示「空闲」", "Show subtle \"Idle\""),
							bi("全部空闲时自动隐藏顶栏胶囊", "Hide capsule when idle"),
						},
						"selected": ltIndexOfStr(idleModeValues, cfg.IdleDisplayMode, 0),
					},
				},
				sdui.Switch("lt-set-sw-subcnt", "lt_show_sub_cnt", "在顶栏胶囊中显示活跃子代理计数（例如：2 运行 · 3 子）", cfg.ShowSubagentCount, ""),
				sdui.Switch("lt-set-sw-waitcnt", "lt_show_wait_cnt", "在顶栏胶囊中显示待审批会话计数（例如：1 待审）", cfg.ShowWaitingCount, ""),
				sdui.Switch("lt-set-sw-pulse", "lt_pulse_running", "有任务运行中时启用状态圆点呼吸脉动动画", cfg.PulseWhenRunning, ""),
			),
			sdui.CardL(
				"lt-set-pop-card",
				bi("悬浮监控弹层交互", "Floating Monitor Popover"),
				bi("调整悬停或点击顶栏胶囊展开的悬浮监控面板宽度与默认筛选视图", "Configure floating monitor popover width and initial filter tab"),
				nil,
				sdui.ToneNeutral,
				sdui.Grid("lt-set-pop-grid", 2, 12,
					sdui.UINode{
						ID:      "lt-set-popw-sel",
						Kind:    sdui.NodeSelect,
						BindKey: "lt_pop_width_idx",
						Props: map[string]any{
							"variant": "dropdown",
							"label":   bi("悬浮监控弹层宽度", "Popover Panel Width"),
							"options": []any{
								bi("紧凑（380px）", "Compact (380px)"),
								bi("标准（448px · 默认）", "Standard (448px · Default)"),
								bi("宽屏（540px · 适合长标题与子代理树）", "Wide (540px)"),
							},
							"selected": ltIndexOfInt(popWidthValues, cfg.PopoverWidth, 1),
						},
					},
					sdui.UINode{
						ID:      "lt-set-deffilt-sel",
						Kind:    sdui.NodeSelect,
						BindKey: "lt_def_filter_idx",
						Props: map[string]any{
							"variant": "dropdown",
							"label":   bi("打开面板默认筛选页签", "Default Filter Tab"),
							"options": []any{
								bi("运行中（默认）", "Running (Default)"),
								bi("待审批优先", "Waiting Approval"),
								bi("全部（含最近已完成）", "All (incl. Recent)"),
								bi("需要我处理", "Needs my attention"),
							},
							"selected": ltIndexOfStr(defFilterValues, cfg.DefaultFilter, 0),
						},
					},
				),
				sdui.Row("lt-set-cap-act", 8, "end", "center",
					ltIconBtn("lt-set-cap-save", bi("保存胶囊与弹层设置", "Save Capsule & Popover"), "primary", "check_circle", "save_settings_capsule", false),
				),
			),
		)
	}

	rootChildren := append([]sdui.UINode{topBar, kpis}, bodyCards...)
	root := sdui.Column("lt-settings-root", 14, rootChildren...)
	return &sdui.UIResponse{Root: &root}
}

func isSettingsEvent(ev sdui.UIEvent) bool {
	if strings.HasPrefix(ev.ViewID, "settings:") {
		return true
	}
	return strings.HasPrefix(ev.ActionID, "settings_") || strings.HasPrefix(ev.ActionID, "save_settings_")
}

func handleSettingsEvent(ev sdui.UIEvent, snap *sidecar.LiveSessionsSnapshot, state *monitorState) *sdui.UIResponse {
	act := strings.TrimSpace(ev.ActionID)
	rerender := func(toast *sdui.ToastMessage, refreshTopBar bool) *sdui.UIResponse {
		resp := renderSettingsView(snap, state)
		resp.Toast = toast
		if refreshTopBar {
			resp.RefreshHost = []string{"topbar"}
		}
		return resp
	}

	switch {
	case act == "open_monitor_page":
		return &sdui.UIResponse{
			OpenPluginTab: &sdui.PluginTabTarget{PluginID: pluginID, Route: "monitor"},
		}

	case strings.HasPrefix(act, "open_thread:"):
		tid := strings.TrimSpace(strings.TrimPrefix(act, "open_thread:"))
		resp := rerender(nil, false)
		resp.OpenThreadID = tid
		return resp

	case act == "settings_switch_tab":
		idx := ltFormInt(ev.FormValues, "lt_settings_tab", 0)
		if idx >= 0 && idx <= 2 {
			state.mu.Lock()
			state.settingsTab = idx
			state.mu.Unlock()
		}
		return rerender(nil, false)

	case act == "save_settings_capsule":
		cfg, _, _ := state.snapshot()
		idleMode := cfg.IdleDisplayMode
		if idx := ltFormInt(ev.FormValues, "lt_idle_mode_idx", -1); idx >= 0 && idx < len(idleModeValues) {
			idleMode = idleModeValues[idx]
		}
		popW := cfg.PopoverWidth
		if idx := ltFormInt(ev.FormValues, "lt_pop_width_idx", -1); idx >= 0 && idx < len(popWidthValues) {
			popW = popWidthValues[idx]
		}
		defFilt := cfg.DefaultFilter
		if idx := ltFormInt(ev.FormValues, "lt_def_filter_idx", -1); idx >= 0 && idx < len(defFilterValues) {
			defFilt = defFilterValues[idx]
		}
		showSub := ltFormBool(ev.FormValues, "lt_show_sub_cnt", cfg.ShowSubagentCount)
		showWait := ltFormBool(ev.FormValues, "lt_show_wait_cnt", cfg.ShowWaitingCount)
		pulse := ltFormBool(ev.FormValues, "lt_pulse_running", cfg.PulseWhenRunning)

		state.updateConfig(func(c *pluginConfig) {
			c.IdleDisplayMode = idleMode
			c.ShowSubagentCount = showSub
			c.ShowWaitingCount = showWait
			c.PulseWhenRunning = pulse
			c.PopoverWidth = popW
			c.DefaultFilter = defFilt
		})
		state.mu.Lock()
		state.filter = defFilt
		state.mu.Unlock()
		return rerender(sdui.ToastBi("已保存顶栏胶囊与弹层设置", "Saved capsule & popover settings", sdui.ToneSuccess), true)

	case act == "save_settings_cards":
		cfg, _, _ := state.snapshot()
		sortOrd := cfg.SortOrder
		if idx := ltFormInt(ev.FormValues, "lt_sort_order_idx", -1); idx >= 0 && idx < len(sortOrderValues) {
			sortOrd = sortOrderValues[idx]
		}
		recLim := cfg.RecentFinishedLimit
		if idx := ltFormInt(ev.FormValues, "lt_recent_limit_idx", -1); idx >= 0 && idx < len(recentLimValues) {
			recLim = recentLimValues[idx]
		}
		showTele := ltFormBool(ev.FormValues, "lt_show_telemetry", cfg.ShowTelemetry)
		showElap := ltFormBool(ev.FormValues, "lt_show_elapsed", cfg.ShowElapsed)
		showStop := ltFormBool(ev.FormValues, "lt_show_stop", cfg.ShowStopButton)
		expSubs := ltFormBool(ev.FormValues, "lt_expand_subs", cfg.ExpandSubagentsByDefault)
		runOnly := ltFormBool(ev.FormValues, "lt_running_subs_only", cfg.RunningSubagentsOnly)

		state.updateConfig(func(c *pluginConfig) {
			c.SortOrder = sortOrd
			c.RecentFinishedLimit = recLim
			c.ShowTelemetry = showTele
			c.ShowElapsed = showElap
			c.ShowStopButton = showStop
			c.ExpandSubagentsByDefault = expSubs
			c.RunningSubagentsOnly = runOnly
		})
		return rerender(sdui.ToastBi("已保存卡片信息与排序设置", "Saved card & sorting settings", sdui.ToneSuccess), true)

	case act == "save_settings_alerts":
		cfg, _, _ := state.snapshot()
		slowMin := cfg.SlowRunThresholdMin
		if idx := ltFormInt(ev.FormValues, "lt_slow_min_idx", -1); idx >= 0 && idx < len(slowRunMinValues) {
			slowMin = slowRunMinValues[idx]
		}
		highCtx := cfg.HighContextPct
		if idx := ltFormInt(ev.FormValues, "lt_high_ctx_idx", -1); idx >= 0 && idx < len(highCtxPctValues) {
			highCtx = highCtxPctValues[idx]
		}
		waitRed := ltFormBool(ev.FormValues, "lt_highlight_wait_red", cfg.HighlightWaitingRed)

		state.updateConfig(func(c *pluginConfig) {
			c.SlowRunThresholdMin = slowMin
			c.HighContextPct = highCtx
			c.HighlightWaitingRed = waitRed
		})
		return rerender(sdui.ToastBi("已保存异常预警阈值设置", "Saved alert threshold settings", sdui.ToneSuccess), true)

	case act == "settings_reset_defaults":
		def := defaultPluginConfig()
		state.updateConfig(func(c *pluginConfig) {
			*c = def
		})
		state.mu.Lock()
		state.filter = def.DefaultFilter
		state.subOverrides = make(map[string]bool)
		state.mu.Unlock()
		return rerender(sdui.ToastBi("已恢复全部监控默认设置", "Restored default Live Tasks settings", sdui.ToneSuccess), true)

	case act == "settings_export_config":
		cfg, _, _ := state.snapshot()
		b, _ := json.MarshalIndent(cfg, "", "  ")
		resp := rerender(sdui.ToastBi("已复制监控配置 JSON 到剪贴板", "Copied Live Tasks config JSON", sdui.ToneSuccess), false)
		resp.CopyText = string(b)
		return resp

	case act == "settings_refresh":
		return rerender(sdui.ToastBi("已刷新实时任务遥测快照", "Refreshed live session snapshot", sdui.ToneNeutral), true)
	}

	return rerender(nil, false)
}

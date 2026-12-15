package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

var (
	tzOptionValues    = []string{"", "Asia/Shanghai", "UTC", "Asia/Tokyo", "America/New_York", "America/Los_Angeles", "Europe/London"}
	wsPolicyValues    = []string{"active_project", "quick"}
	graceMinValues    = []int{5, 10, 30, 60}
	maxRunsTickValues = []int{1, 2, 3, 0}
	maxRetryValues    = []int{0, 1, 2}
	autoPauseValues   = []int{0, 3, 5}
	notifyPolValues   = []string{"all", "errors_only", "off"}
	quietStartValues  = []int{21, 22, 23, 0}
	quietEndValues    = []int{6, 7, 8, 9, 10}
	histCapValues     = []int{50, 100, 200, 500}
)

func schedFitRow(id string, gap float64, justify, align string, children ...sdui.UINode) sdui.UINode {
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

func schedIconButton(id string, label any, variant, icon, actionID string, disabled bool) sdui.UINode {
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

func indexOfInt(opts []int, val, fallback int) int {
	for i, v := range opts {
		if v == val {
			return i
		}
	}
	return fallback
}

func indexOfStr(opts []string, val string, fallback int) int {
	v := strings.TrimSpace(val)
	for i, o := range opts {
		if strings.EqualFold(o, v) {
			return i
		}
	}
	return fallback
}

func formStringVal(form map[string]any, key string) string {
	if form == nil {
		return ""
	}
	if s, ok := form[key].(string); ok {
		return s
	}
	return ""
}

func formBoolVal(form map[string]any, key string, fallback bool) bool {
	if form == nil {
		return fallback
	}
	if b, ok := form[key].(bool); ok {
		return b
	}
	return fallback
}

func compactDisplayPath(p string, maxRunes int) string {
	p = strings.TrimSpace(p)
	if p == "" || maxRunes < 12 {
		return p
	}
	r := []rune(p)
	if len(r) <= maxRunes {
		return p
	}
	head := maxRunes / 2
	tail := maxRunes - head - 1
	return string(r[:head]) + "…" + string(r[len(r)-tail:])
}

func buildSchedAgentOptions(enabled []sidecar.EnabledAgentSummary, current string, includeDefaultOpt bool, defaultAgent string) (ids []string, labels []any, selected int) {
	if len(enabled) == 0 {
		enabled = fallbackEnabledAgents()
	}
	cur := strings.ToLower(strings.TrimSpace(current))
	if includeDefaultOpt {
		defName := defaultAgent
		for _, ag := range enabled {
			if strings.EqualFold(ag.ID, defaultAgent) && strings.TrimSpace(ag.Name) != "" {
				defName = ag.Name
				break
			}
		}
		ids = append(ids, "")
		labels = append(labels, sdui.Bi("跟随全局默认 ("+defName+")", "Follow Global Default ("+defName+")"))
	}
	found := includeDefaultOpt && cur == ""
	for _, ag := range enabled {
		id := strings.TrimSpace(ag.ID)
		if id == "" {
			continue
		}
		lbl := strings.TrimSpace(ag.Name)
		if lbl == "" {
			lbl = id
		}
		if strings.EqualFold(id, cur) {
			selected = len(ids)
			found = true
		}
		ids = append(ids, id)
		labels = append(labels, lbl)
	}
	if cur != "" && !found {
		selected = len(ids)
		ids = append(ids, cur)
		labels = append(labels, sdui.Bi(cur+"（当前未启用）", cur+" (Not Enabled)"))
	}
	return ids, labels, selected
}

func buildSchedModelOptions(enabled []sidecar.EnabledAgentSummary, agentID, currentModel string, defaultLabel any) (ids []string, labels []any, selected int) {
	if defaultLabel == nil {
		defaultLabel = sdui.Bi("跟随 Agent 默认模型", "Follow Agent Default Model")
	}
	ids = append(ids, "")
	labels = append(labels, defaultLabel)

	cur := strings.TrimSpace(currentModel)
	found := cur == ""
	for _, ag := range enabled {
		if !strings.EqualFold(strings.TrimSpace(ag.ID), strings.TrimSpace(agentID)) {
			continue
		}
		for _, m := range ag.Models {
			mid := strings.TrimSpace(m.ID)
			if mid == "" {
				continue
			}
			lbl := strings.TrimSpace(m.Label)
			if lbl == "" {
				lbl = mid
			}
			if strings.EqualFold(mid, cur) {
				selected = len(ids)
				found = true
			}
			ids = append(ids, mid)
			labels = append(labels, lbl)
		}
		break
	}
	if cur != "" && !found {
		selected = len(ids)
		ids = append(ids, cur)
		labels = append(labels, cur)
	}
	return ids, labels, selected
}

func renderSettingsView(ctx context.Context, sched *taskScheduler, uiState *tasksUIState) *sdui.UIResponse {
	tasks := sched.ListTasks()
	history := sched.RecentHistory(200)
	cfg := sched.Config()
	now := sched.now().UTC()
	_, enabledAgents := sched.WorkspaceSnapshotData(ctx)
	totalLocks, staleLocks, lockDir := sched.InspectLockFiles()

	uiState.mu.Lock()
	stTab := uiState.settingsTab
	draftDefAgent := uiState.draftDefaultAgent
	draftDefModel := uiState.draftDefaultModel
	draftBulkAgent := uiState.draftBulkAgent
	draftBulkModel := uiState.draftBulkModel
	confirmClear := uiState.confirmClearHistory
	lastTickMsg := uiState.lastTickSummary
	lastTickTone := uiState.lastTickTone
	remoteMsg := uiState.remoteTestSummary
	remoteTone := uiState.remoteTestTone
	importNonce := uiState.importNonce
	uiState.mu.Unlock()

	if draftDefAgent == "" {
		draftDefAgent = cfg.DefaultAgent
		draftDefModel = cfg.DefaultModel
	}
	if draftBulkAgent == "" {
		draftBulkAgent = cfg.DefaultAgent
	}

	enabledCount := 0
	var nextDueTask *ScheduledTask
	for i := range tasks {
		t := &tasks[i]
		if t.Enabled {
			enabledCount++
			if t.NextRunAt != nil && (nextDueTask == nil || t.NextRunAt.Before(*nextDueTask.NextRunAt)) {
				nextDueTask = t
			}
		}
	}
	var okRuns, errRuns, skipRuns int
	for _, r := range history {
		switch strings.ToLower(r.Status) {
		case "ok", "success":
			okRuns++
		case "error", "failed":
			errRuns++
		default:
			skipRuns++
		}
	}

	// Status pill & KPI summary.
	schedPillLbl := sdui.Bi("调度运行中", "Scheduler Active")
	schedPillTone := sdui.ToneSuccess
	if cfg.GlobalPaused {
		schedPillLbl = sdui.Bi("全局已暂停", "Paused")
		schedPillTone = sdui.ToneWarning
	}

	activeSub := sdui.Bi("尚未配置定时任务", "No tasks configured yet")
	if cfg.GlobalPaused {
		activeSub = sdui.Bi("维护模式生效中，定时触发已暂停", "Maintenance pause active")
	} else if nextDueTask != nil && nextDueTask.NextRunAt != nil {
		tz := nextDueTask.Timezone
		if tz == "" {
			tz = sched.EffectiveDefaultTimezone()
		}
		relZh, relEn := formatNextRunBi(nextDueTask.NextRunAt, now, tz)
		activeSub = sdui.Bi("下次触发："+relZh, "Next: "+relEn)
	} else if len(tasks) > 0 {
		activeSub = sdui.Bi("所有任务均处于暂停状态", "All tasks are currently paused")
	}

	rateVal := sdui.Bi("暂无记录", "No runs")
	rateSub := sdui.Bi("任务首次触发后自动统计成功率", "Tracked once runs complete")
	rateTone := sdui.ToneNeutral
	if len(history) > 0 {
		pct := float64(okRuns) * 100 / float64(len(history))
		rateVal = sdui.Bi(fmt.Sprintf("%.0f%%", pct), fmt.Sprintf("%.0f%%", pct))
		rateSub = sdui.Bi(
			fmt.Sprintf("成功 %d · 失败 %d · 漏跑/跳过 %d", okRuns, errRuns, skipRuns),
			fmt.Sprintf("%d ok · %d err · %d skipped", okRuns, errRuns, skipRuns),
		)
		if errRuns > 0 {
			rateTone = sdui.ToneWarning
		} else {
			rateTone = sdui.ToneSuccess
		}
	}

	chanVal := sdui.Bi("本机桌面直连", "Native Desktop")
	chanTone := sdui.ToneSuccess
	if !sched.HasNativeHost() {
		chanVal = sdui.Bi("外部 RPC 服务", "External RPC")
		chanTone = sdui.ToneWarning
	}
	sleepStrZh, sleepStrEn := "防休眠已开启", "Wake-lock ON"
	if !cfg.PreventSleep {
		sleepStrZh, sleepStrEn = "防休眠已关闭", "Wake-lock OFF"
	}
	chanSub := sdui.Bi(fmt.Sprintf("默认 %s · %s", cfg.DefaultAgent, sleepStrZh), fmt.Sprintf("Default %s · %s", cfg.DefaultAgent, sleepStrEn))

	topBar := sdui.Row(
		"sched-set-topbar", 10, "space-between", "center",
		schedFitRow(
			"sched-set-tabs-wrap", 0, "start", "center",
			sdui.Segmented(
				"sched-set-seg",
				"sched_settings_tab",
				[]any{
					sdui.Bi("调度与默认", "Schedule & Defaults"),
					sdui.Bi("容错与通知", "Reliability & Alerts"),
					sdui.Bi("历史与维护", "History & Maintenance"),
					sdui.Bi("连接与诊断", "Connection & Diagnostics"),
				},
				stTab,
				"settings_switch_tab",
			),
		),
		schedFitRow(
			"sched-set-right", 8, "end", "center",
			sdui.StatusPillL("sched-set-pill", schedPillLbl, schedPillTone),
			schedIconButton("sched-set-open-wb", sdui.Bi("打开定时任务工作台", "Open Tasks Workspace"), "primary", "calendar-clock", "open_tasks_page", false),
		),
	)

	kpis := sdui.Grid(
		"sched-set-kpis", 3, 12,
		sdui.KpiL("sched-set-kpi-tasks", sdui.Bi("已启用任务", "Enabled Tasks"), fmt.Sprintf("%d / %d", enabledCount, len(tasks)), activeSub, sdui.ToneAccent),
		sdui.KpiL("sched-set-kpi-rate", sdui.Bi("近期成功率", "Recent Success Rate"), rateVal, rateSub, rateTone),
		sdui.KpiL("sched-set-kpi-chan", sdui.Bi("执行通道与防休眠", "Dispatch & Wake-Lock"), chanVal, chanSub, chanTone),
	)

	var bodyCards []sdui.UINode
	switch stTab {
	case 1:
		bodyCards = append(bodyCards,
			sdui.CardL(
				"sched-set-rel-card",
				sdui.Bi("休眠漏跑宽限与容错熔断", "Missed-Run Grace, Retries & Circuit Breaker"),
				sdui.Bi("控制电脑休眠唤醒后的补跑窗口、单轮并发上限以及连续失败自动熔断保护", "Tune wake-from-sleep grace window, per-tick dispatch cap, automatic retries, and consecutive-error circuit breaker"),
				nil,
				sdui.ToneNeutral,
				sdui.Grid("sched-set-rel-g1", 2, 12,
					sdui.UINode{
						ID:      "sched-set-grace",
						Kind:    sdui.NodeSelect,
						BindKey: "sched_missed_grace_idx",
						Props: map[string]any{
							"variant": "dropdown",
							"label":   sdui.Bi("休眠唤醒漏跑宽限窗口", "Missed-Run Grace Window"),
							"options": []any{
								sdui.Bi("5 分钟（严格准点）", "5 minutes (Strict)"),
								sdui.Bi("10 分钟（默认）", "10 minutes (Default)"),
								sdui.Bi("30 分钟（宽松补跑）", "30 minutes (Lenient)"),
								sdui.Bi("60 分钟（长休眠兼容）", "60 minutes (Extended)"),
							},
							"selected": indexOfInt(graceMinValues, cfg.MissedGraceMinutes, 1),
						},
					},
					sdui.UINode{
						ID:      "sched-set-maxtick",
						Kind:    sdui.NodeSelect,
						BindKey: "sched_max_runs_tick_idx",
						Props: map[string]any{
							"variant": "dropdown",
							"label":   sdui.Bi("单轮巡检最大派发数（防唤醒风暴）", "Max Dispatches / Tick"),
							"options": []any{
								sdui.Bi("每次最多 1 个任务", "Max 1 per tick"),
								sdui.Bi("每次最多 2 个任务", "Max 2 per tick"),
								sdui.Bi("每次最多 3 个任务（默认）", "Max 3 per tick (Default)"),
								sdui.Bi("不限制（全部立即派发）", "Unlimited"),
							},
							"selected": indexOfInt(maxRunsTickValues, cfg.MaxRunsPerTick, 2),
						},
					},
				),
				sdui.Grid("sched-set-rel-g2", 2, 12,
					sdui.UINode{
						ID:      "sched-set-retry",
						Kind:    sdui.NodeSelect,
						BindKey: "sched_max_retries_idx",
						Props: map[string]any{
							"variant": "dropdown",
							"label":   sdui.Bi("派发失败自动重试次数", "Auto-Retry on Failure"),
							"options": []any{
								sdui.Bi("不重试", "No retries"),
								sdui.Bi("自动重试 1 次（推荐）", "Retry once (Recommended)"),
								sdui.Bi("自动重试 2 次", "Retry twice"),
							},
							"selected": indexOfInt(maxRetryValues, cfg.MaxRetries, 1),
						},
					},
					sdui.UINode{
						ID:      "sched-set-breaker",
						Kind:    sdui.NodeSelect,
						BindKey: "sched_auto_pause_idx",
						Props: map[string]any{
							"variant": "dropdown",
							"label":   sdui.Bi("连续失败自动熔断暂停", "Auto-Pause Circuit Breaker"),
							"options": []any{
								sdui.Bi("关闭熔断（始终继续尝试）", "Disabled"),
								sdui.Bi("连续失败 3 次自动暂停（推荐）", "Pause after 3 consecutive errors"),
								sdui.Bi("连续失败 5 次自动暂停", "Pause after 5 consecutive errors"),
							},
							"selected": indexOfInt(autoPauseValues, cfg.AutoPauseAfterErrors, 1),
						},
					},
				),
			),
			sdui.CardL(
				"sched-set-notify-card",
				sdui.Bi("桌面通知策略与夜间免打扰", "Desktop Alerts & Quiet Hours"),
				sdui.Bi("细粒度控制成功/失败/漏跑桌面提醒，避免高频巡检或深夜时段反复弹窗打扰", "Control desktop notifications for successes, failures, missed runs, and suppress alerts during quiet hours"),
				nil,
				sdui.ToneNeutral,
				sdui.UINode{
					ID:      "sched-set-notpol",
					Kind:    sdui.NodeSelect,
					BindKey: "sched_notify_policy_idx",
					Props: map[string]any{
						"variant": "dropdown",
						"label":   sdui.Bi("桌面通知策略", "Notification Policy"),
						"options": []any{
							sdui.Bi("全部事件（成功与失败均提醒）", "All outcomes (Success & Failure)"),
							sdui.Bi("仅失败与异常时通知（推荐）", "Errors & Alerts Only (Recommended)"),
							sdui.Bi("静默关闭全部桌面通知", "Muted (Off)"),
						},
						"selected": indexOfStr(notifyPolValues, cfg.NotifyPolicy, 1),
					},
				},
				sdui.Switch("sched-set-not-missed", "sched_notify_missed", "当任务因休眠或超时漏跑（missed）时发送提醒", cfg.NotifyOnMissed, ""),
				sdui.Switch("sched-set-quiet-en", "sched_quiet_enabled", "启用夜间免打扰时段（时段内抑制桌面弹窗通知，不影响后台正常执行）", cfg.QuietHoursEnabled, ""),
				sdui.Grid("sched-set-quiet-grid", 2, 12,
					sdui.UINode{
						ID:      "sched-set-quiet-start",
						Kind:    sdui.NodeSelect,
						BindKey: "sched_quiet_start_idx",
						Props: map[string]any{
							"variant":  "dropdown",
							"label":    sdui.Bi("免打扰开始时间", "Quiet Hours Start"),
							"options":  []any{"21:00", "22:00", "23:00（默认）", "00:00"},
							"selected": indexOfInt(quietStartValues, cfg.QuietStartHour, 2),
						},
					},
					sdui.UINode{
						ID:      "sched-set-quiet-end",
						Kind:    sdui.NodeSelect,
						BindKey: "sched_quiet_end_idx",
						Props: map[string]any{
							"variant":  "dropdown",
							"label":    sdui.Bi("免打扰结束时间", "Quiet Hours End"),
							"options":  []any{"06:00", "07:00", "08:00（默认）", "09:00", "10:00"},
							"selected": indexOfInt(quietEndValues, cfg.QuietEndHour, 2),
						},
					},
				),
				sdui.Row("sched-set-rel-act", 8, "end", "center",
					schedIconButton("sched-set-rel-save", sdui.Bi("保存容错与通知策略", "Save Reliability & Alerts"), "primary", "check_circle", "save_settings_reliability", false),
				),
			),
		)

	case 2:
		bulkIDs, bulkLabels, bulkIdx := buildSchedAgentOptions(enabledAgents, draftBulkAgent, false, cfg.DefaultAgent)
		activeBulkAgent := cfg.DefaultAgent
		if bulkIdx >= 0 && bulkIdx < len(bulkIDs) {
			activeBulkAgent = bulkIDs[bulkIdx]
		}
		_, bulkModelLabels, bulkModelIdx := buildSchedModelOptions(
			enabledAgents,
			activeBulkAgent,
			draftBulkModel,
			sdui.Bi("跟随 Agent 默认模型", "Follow Agent Default Model"),
		)

		clearLbl := sdui.Bi("清空全部执行历史", "Clear All History")
		clearVar := "secondary"
		if confirmClear {
			clearLbl = sdui.Bi(fmt.Sprintf("再次点击确认清空（共 %d 条）", len(history)), fmt.Sprintf("Confirm Clear (%d)", len(history)))
			clearVar = "danger"
		}

		bodyCards = append(bodyCards,
			sdui.CardL(
				"sched-set-bulk-card",
				sdui.Bi("批量任务运维", "Bulk Task Operations"),
				sdui.Bi("一键启用/暂停全部任务，或将所有已有定时任务统一切换到本机指定 Agent 与模型", "Pause or resume every task in one click, or migrate all tasks to a chosen local Agent and model"),
				sdui.Bi(fmt.Sprintf("共 %d 个任务", len(tasks)), fmt.Sprintf("%d tasks", len(tasks))),
				sdui.ToneNeutral,
				sdui.Grid("sched-set-bulk-grid", 2, 12,
					sdui.UINode{
						ID:       "sched-set-bulk-agent",
						Kind:     sdui.NodeSelect,
						BindKey:  "sched_bulk_agent",
						ActionID: "settings_bulk_agent_change",
						Props: map[string]any{
							"variant":  "dropdown",
							"label":    sdui.Bi("目标编码 Agent（本机已启用）", "Target Agent (Enabled Locally)"),
							"options":  bulkLabels,
							"selected": bulkIdx,
						},
					},
					sdui.UINode{
						ID:       "sched-set-bulk-model-" + activeBulkAgent,
						Kind:     sdui.NodeSelect,
						BindKey:  "sched_bulk_model_" + activeBulkAgent,
						ActionID: "settings_bulk_model_change",
						Props: map[string]any{
							"variant":  "dropdown",
							"label":    sdui.Bi("目标模型（可选）", "Target Model (Optional)"),
							"options":  bulkModelLabels,
							"selected": bulkModelIdx,
						},
					},
				),
				sdui.Row("sched-set-bulk-acts", 8, "space-between", "center",
					schedFitRow("sched-set-bulk-left", 8, "start", "center",
						schedIconButton("sched-set-bulk-en", sdui.Bi("一键全部启用", "Enable All"), "secondary", "check_circle", "settings_bulk_enable", len(tasks) == 0),
						schedIconButton("sched-set-bulk-pa", sdui.Bi("一键全部暂停", "Pause All"), "secondary", "stop", "settings_bulk_pause", enabledCount == 0),
					),
					schedIconButton("sched-set-bulk-apply", sdui.Bi("批量应用 Agent 与模型", "Apply to All Tasks"), "primary", "sparkles", "settings_bulk_apply_agent", len(tasks) == 0),
				),
			),
			sdui.CardL(
				"sched-set-maint-card",
				sdui.Bi("执行历史与跨进程锁维护", "History Retention & Lock Maintenance"),
				sdui.Bi("控制本地 KV 执行记录上限，检查并清理异常退出可能遗留的防重入锁文件", "Bound local KV history storage and inspect or clean stale cross-process lock files"),
				sdui.Bi(fmt.Sprintf("%d / %d 条记录", len(history), cfg.HistoryRetentionLimit), fmt.Sprintf("%d / %d records", len(history), cfg.HistoryRetentionLimit)),
				sdui.ToneNeutral,
				sdui.UINode{
					ID:      "sched-set-ret-sel",
					Kind:    sdui.NodeSelect,
					BindKey: "sched_hist_cap_idx",
					Props: map[string]any{
						"variant": "dropdown",
						"label":   sdui.Bi("执行历史最大保留条数", "History Retention Limit"),
						"options": []any{
							sdui.Bi("保留最近 50 条", "Keep last 50 runs"),
							sdui.Bi("保留最近 100 条", "Keep last 100 runs"),
							sdui.Bi("保留最近 200 条（默认）", "Keep last 200 runs (Default)"),
							sdui.Bi("保留最近 500 条", "Keep last 500 runs"),
						},
						"selected": indexOfInt(histCapValues, cfg.HistoryRetentionLimit, 2),
					},
				},
				sdui.KeyValueL(
					"sched-set-kv-locks",
					sdui.Bi("跨进程防重入锁", "Cross-Process Locks"),
					sdui.Bi(fmt.Sprintf("当前 %d 个锁文件（其中 %d 个陈旧锁）", totalLocks, staleLocks), fmt.Sprintf("%d lockfile(s) (%d stale)", totalLocks, staleLocks)),
					false,
					sdui.ToneNeutral,
					false,
				),
				sdui.Row("sched-set-maint-acts", 8, "space-between", "center",
					schedFitRow("sched-set-maint-left", 8, "start", "center",
						schedIconButton("sched-set-clean-locks", sdui.Bi("清理遗留锁文件", "Clean Lock Files"), "secondary", "refresh", "settings_clean_locks", totalLocks == 0),
						schedIconButton("sched-set-clear-hist", clearLbl, clearVar, "trash", "settings_clear_history", len(history) == 0),
					),
					schedIconButton("sched-set-ret-save", sdui.Bi("保存保留上限", "Save Limit"), "primary", "check_circle", "save_settings_retention", false),
				),
			),
			sdui.CardL(
				"sched-set-backup-card",
				sdui.Bi("任务配置 JSON 备份与恢复", "Configuration Backup & Import"),
				sdui.Bi("一键导出全部定时任务与调度策略（自动脱敏远程令牌），或粘贴 JSON 增量合并导入", "Export tasks and scheduler policies to clipboard (secret tokens stripped), or paste JSON to merge-import"),
				nil,
				sdui.ToneNeutral,
				sdui.UINode{
					ID:      fmt.Sprintf("sched-set-import-ta-%d", importNonce),
					Kind:    sdui.NodeInput,
					BindKey: fmt.Sprintf("sched_import_json_%d", importNonce),
					Props: map[string]any{
						"label":       sdui.Bi("粘贴备份 JSON（按任务名/ID 自动去重合并）", "Paste Backup JSON (deduped by ID/name)"),
						"placeholder": sdui.Bi(`{"version":2,"tasks":[...]}`, `{"version":2,"tasks":[...]}`),
						"multiline":   true,
					},
				},
				sdui.Row("sched-set-backup-acts", 8, "space-between", "center",
					schedIconButton("sched-set-export-btn", sdui.Bi("复制 JSON 备份到剪贴板", "Copy Backup JSON"), "secondary", "copy", "settings_export_backup", false),
					schedIconButton("sched-set-import-btn", sdui.Bi("导入并合并任务", "Import & Merge"), "primary", "check_circle", "settings_import_backup", false),
				),
			),
		)

	case 3:
		diagDirNode := sdui.KeyValueL("sched-set-diag-dir", sdui.Bi("跨进程锁目录", "Lock Directory"), compactDisplayPath(lockDir, 44), true, sdui.ToneNeutral, false)
		diagDirNode.Props["tooltip"] = lockDir
		diagChildren := []sdui.UINode{
			sdui.KeyValueL("sched-set-diag-ch", sdui.Bi("当前执行通道", "Active Dispatch Channel"), chanVal, false, chanTone, true),
			sdui.KeyValueL("sched-set-diag-tick", sdui.Bi("后台调度巡检周期", "Background Tick Cadence"), sdui.Bi("每 1 分钟自动评估到期任务", "Evaluates due tasks every 1 minute"), false, sdui.ToneNeutral, true),
			diagDirNode,
		}
		if lastTickMsg != "" {
			diagChildren = append(diagChildren, sdui.StatusPillL("sched-set-tick-res", lastTickMsg, lastTickTone))
		}
		diagChildren = append(diagChildren, sdui.Row("sched-set-diag-acts", 8, "end", "center",
			schedIconButton("sched-set-tick-now", sdui.Bi("立即执行一次调度巡检 (Tick Now)", "Run Scheduler Tick Now"), "secondary", "refresh", "settings_tick_now", false),
		))

		remoteChildren := []sdui.UINode{
			sdui.InputL(
				"sched-set-remote-url",
				"sched_remote_url",
				sdui.Bi("自定义 MyCode 服务地址（留空或保持默认即直连本机桌面）", "Custom MyCode Server URL (blank = native desktop)"),
				defaultServerURL,
				cfg.ServerURL,
			),
			{
				ID:      "sched-set-remote-tok",
				Kind:    sdui.NodeSecretInput,
				BindKey: "sched_remote_token",
				Props: map[string]any{
					"label":       sdui.Bi("自定义接口令牌（可选，留空保持当前配置）", "API Token (Optional, leave blank to keep current)"),
					"placeholder": sdui.Bi("仅连接外部远程 MyCode Server 时需要填写", "Required only for external MyCode Server"),
				},
			},
		}
		if remoteMsg != "" {
			remoteChildren = append(remoteChildren, sdui.StatusPillL("sched-set-remote-res", remoteMsg, remoteTone))
		}
		remoteChildren = append(remoteChildren, sdui.Row("sched-set-remote-acts", 8, "space-between", "center",
			schedFitRow("sched-set-remote-left", 8, "start", "center",
				schedIconButton("sched-set-remote-test", sdui.Bi("测试连接", "Test Connection"), "secondary", "plug", "settings_test_remote", false),
				schedIconButton("sched-set-remote-reset", sdui.Bi("恢复本机直连", "Use Native Desktop"), "ghost", "refresh", "settings_reset_remote", !cfg.CustomServerURL && cfg.Token == ""),
			),
			schedIconButton("sched-set-remote-save", sdui.Bi("保存通道配置", "Save Connection"), "primary", "check_circle", "save_settings_remote", false),
		))

		bodyCards = append(bodyCards,
			sdui.CardL(
				"sched-set-diag-card",
				sdui.Bi("调度器实时巡检诊断", "Scheduler Diagnostics"),
				sdui.Bi("查看后台调度健康状态，或手动触发一次到期评估验证 Cron 表达式与时区配置", "Inspect scheduler runtime health or manually trigger a due-task evaluation tick"),
				schedPillLbl,
				schedPillTone,
				diagChildren...,
			),
			sdui.CardL(
				"sched-set-remote-card",
				sdui.Bi("远程 MyCode Server 备选通道", "External MyCode Server Fallback"),
				sdui.Bi("桌面端默认通过本机原生通道零配置直连所有 Agent；仅在无桌面宿主或跨机代理时配置外部服务", "Desktop dispatches natively with zero setup; configure only for external/headless MyCode Server"),
				sdui.Bi("可选", "Optional"),
				sdui.ToneNeutral,
				remoteChildren...,
			),
		)

	default:
		defIDs, defLabels, defIdx := buildSchedAgentOptions(enabledAgents, draftDefAgent, false, cfg.DefaultAgent)
		activeDefAgent := cfg.DefaultAgent
		if defIdx >= 0 && defIdx < len(defIDs) {
			activeDefAgent = defIDs[defIdx]
		}
		_, defModelLabels, defModelIdx := buildSchedModelOptions(
			enabledAgents,
			activeDefAgent,
			draftDefModel,
			sdui.Bi("跟随 Agent 默认模型", "Follow Agent Default Model"),
		)
		localTZ := defaultTimezone()

		bodyCards = append(bodyCards,
			sdui.CardL(
				"sched-set-gen-card",
				sdui.Bi("全局调度控制与默认执行配置", "Global Schedule Control & Defaults"),
				sdui.Bi("一键暂停/恢复全部后台调度，配置新建任务的默认本地 Agent、联动模型、时区与工作区策略", "Globally pause/resume background scheduling and configure defaults for local Agent, model, timezone, and workspace"),
				nil,
				sdui.ToneNeutral,
				sdui.Switch("sched-set-gpaused", "sched_global_paused", "暂停全部定时调度（维护模式：休假或演示期间临时屏蔽所有自动触发）", cfg.GlobalPaused, ""),
				sdui.Grid("sched-set-agent-grid", 2, 12,
					sdui.UINode{
						ID:       "sched-set-def-agent",
						Kind:     sdui.NodeSelect,
						BindKey:  "sched_def_agent",
						ActionID: "settings_default_agent_change",
						Props: map[string]any{
							"variant":  "dropdown",
							"label":    sdui.Bi("默认执行 Agent（本机已启用）", "Default Agent (Enabled Locally)"),
							"options":  defLabels,
							"selected": defIdx,
						},
					},
					sdui.UINode{
						ID:       "sched-set-def-model-" + activeDefAgent,
						Kind:     sdui.NodeSelect,
						BindKey:  "sched_def_model_" + activeDefAgent,
						ActionID: "settings_default_model_change",
						Props: map[string]any{
							"variant":  "dropdown",
							"label":    sdui.Bi("默认指定模型（可选）", "Default Model (Optional)"),
							"options":  defModelLabels,
							"selected": defModelIdx,
						},
					},
				),
				sdui.Grid("sched-set-tz-grid", 2, 12,
					sdui.UINode{
						ID:      "sched-set-def-tz",
						Kind:    sdui.NodeSelect,
						BindKey: "sched_def_tz_idx",
						Props: map[string]any{
							"variant": "dropdown",
							"label":   sdui.Bi("默认 IANA 时区", "Default IANA Timezone"),
							"options": []any{
								sdui.Bi("跟随系统本地时区 ("+localTZ+")", "System Local ("+localTZ+")"),
								"Asia/Shanghai (UTC+8)",
								"UTC",
								"Asia/Tokyo (UTC+9)",
								"America/New_York",
								"America/Los_Angeles",
								"Europe/London",
							},
							"selected": indexOfStr(tzOptionValues, cfg.DefaultTimezone, 0),
						},
					},
					sdui.UINode{
						ID:      "sched-set-def-ws",
						Kind:    sdui.NodeSelect,
						BindKey: "sched_def_ws_idx",
						Props: map[string]any{
							"variant": "dropdown",
							"label":   sdui.Bi("新建任务默认工作区", "Default Task Workspace"),
							"options": []any{
								sdui.Bi("自动跟随活跃项目", "Follow Active Project"),
								sdui.Bi("默认轻量无目录对话", "Quick Lightweight Chat"),
							},
							"selected": indexOfStr(wsPolicyValues, cfg.DefaultWorkspacePolicy, 0),
						},
					},
				),
				sdui.Switch("sched-set-sleep", "sched_prevent_sleep", "任务执行期间阻止系统休眠（防止 macOS 休眠中断长耗时巡检）", cfg.PreventSleep, ""),
				sdui.Row("sched-set-gen-act", 8, "end", "center",
					schedIconButton("sched-set-gen-save", sdui.Bi("保存调度与默认配置", "Save Schedule & Defaults"), "primary", "check_circle", "save_settings_general", false),
				),
			),
		)
	}

	rootChildren := append([]sdui.UINode{topBar, kpis}, bodyCards...)
	root := sdui.Column("sched-settings-root", 14, rootChildren...)
	return &sdui.UIResponse{Root: &root}
}

func isSettingsEvent(ev sdui.UIEvent) bool {
	if strings.HasPrefix(ev.ViewID, "settings:") {
		return true
	}
	return strings.HasPrefix(ev.ActionID, "settings_") || strings.HasPrefix(ev.ActionID, "save_settings_")
}

func handleSettingsEvent(ctx context.Context, ev sdui.UIEvent, sched *taskScheduler, uiState *tasksUIState) *sdui.UIResponse {
	act := ev.ActionID
	rerender := func(toast *sdui.ToastMessage) *sdui.UIResponse {
		resp := renderSettingsView(ctx, sched, uiState)
		resp.Toast = toast
		return resp
	}

	switch act {
	case "open_tasks_page":
		return &sdui.UIResponse{
			OpenPluginTab: &sdui.PluginTabTarget{PluginID: "mycode-scheduled-tasks", Route: "tasks"},
		}

	case "settings_switch_tab":
		if idx, ok := formInt(ev.FormValues, "sched_settings_tab"); ok && idx >= 0 && idx <= 3 {
			uiState.mu.Lock()
			uiState.settingsTab = idx
			uiState.confirmClearHistory = false
			uiState.mu.Unlock()
		}
		return rerender(nil)

	case "settings_default_agent_change":
		_, enabledAgents := sched.WorkspaceSnapshotData(ctx)
		cfg := sched.Config()
		uiState.mu.Lock()
		cur := uiState.draftDefaultAgent
		if cur == "" {
			cur = cfg.DefaultAgent
		}
		ids, _, _ := buildSchedAgentOptions(enabledAgents, cur, false, cfg.DefaultAgent)
		if idx, ok := formInt(ev.FormValues, "sched_def_agent"); ok && idx >= 0 && idx < len(ids) {
			if !strings.EqualFold(uiState.draftDefaultAgent, ids[idx]) {
				uiState.draftDefaultAgent = ids[idx]
				uiState.draftDefaultModel = ""
			}
		}
		uiState.mu.Unlock()
		return rerender(nil)

	case "settings_default_model_change":
		_, enabledAgents := sched.WorkspaceSnapshotData(ctx)
		cfg := sched.Config()
		uiState.mu.Lock()
		curAgent := uiState.draftDefaultAgent
		if curAgent == "" {
			curAgent = cfg.DefaultAgent
		}
		mIDs, _, _ := buildSchedModelOptions(enabledAgents, curAgent, uiState.draftDefaultModel, nil)
		if idx, ok := formInt(ev.FormValues, "sched_def_model_"+curAgent); ok && idx >= 0 && idx < len(mIDs) {
			uiState.draftDefaultModel = mIDs[idx]
		}
		uiState.mu.Unlock()
		return rerender(nil)

	case "save_settings_general":
		_, enabledAgents := sched.WorkspaceSnapshotData(ctx)
		cfg := sched.Config()
		uiState.mu.Lock()
		curAgent := uiState.draftDefaultAgent
		if curAgent == "" {
			curAgent = cfg.DefaultAgent
		}
		curModel := uiState.draftDefaultModel
		uiState.mu.Unlock()

		ids, _, _ := buildSchedAgentOptions(enabledAgents, curAgent, false, cfg.DefaultAgent)
		if idx, ok := formInt(ev.FormValues, "sched_def_agent"); ok && idx >= 0 && idx < len(ids) {
			curAgent = ids[idx]
		}
		mIDs, _, _ := buildSchedModelOptions(enabledAgents, curAgent, curModel, nil)
		if idx, ok := formInt(ev.FormValues, "sched_def_model_"+curAgent); ok && idx >= 0 && idx < len(mIDs) {
			curModel = mIDs[idx]
		}

		tzVal := cfg.DefaultTimezone
		if idx, ok := formInt(ev.FormValues, "sched_def_tz_idx"); ok && idx >= 0 && idx < len(tzOptionValues) {
			tzVal = tzOptionValues[idx]
		}
		wsVal := cfg.DefaultWorkspacePolicy
		if idx, ok := formInt(ev.FormValues, "sched_def_ws_idx"); ok && idx >= 0 && idx < len(wsPolicyValues) {
			wsVal = wsPolicyValues[idx]
		}
		gpaused := formBoolVal(ev.FormValues, "sched_global_paused", cfg.GlobalPaused)
		prevSleep := formBoolVal(ev.FormValues, "sched_prevent_sleep", cfg.PreventSleep)

		saved := sched.UpdateSettings(func(c *schedulerConfig) {
			c.GlobalPaused = gpaused
			c.DefaultAgent = curAgent
			c.DefaultModel = curModel
			c.DefaultTimezone = tzVal
			c.DefaultWorkspacePolicy = wsVal
			c.PreventSleep = prevSleep
		})
		uiState.mu.Lock()
		uiState.draftDefaultAgent = saved.DefaultAgent
		uiState.draftDefaultModel = saved.DefaultModel
		uiState.mu.Unlock()
		return rerender(sdui.ToastBi("已保存调度与默认执行配置", "Saved schedule & defaults", sdui.ToneSuccess))

	case "save_settings_reliability":
		cfg := sched.Config()
		grace := cfg.MissedGraceMinutes
		if idx, ok := formInt(ev.FormValues, "sched_missed_grace_idx"); ok && idx >= 0 && idx < len(graceMinValues) {
			grace = graceMinValues[idx]
		}
		maxTick := cfg.MaxRunsPerTick
		if idx, ok := formInt(ev.FormValues, "sched_max_runs_tick_idx"); ok && idx >= 0 && idx < len(maxRunsTickValues) {
			maxTick = maxRunsTickValues[idx]
		}
		maxRetries := cfg.MaxRetries
		if idx, ok := formInt(ev.FormValues, "sched_max_retries_idx"); ok && idx >= 0 && idx < len(maxRetryValues) {
			maxRetries = maxRetryValues[idx]
		}
		autoPause := cfg.AutoPauseAfterErrors
		if idx, ok := formInt(ev.FormValues, "sched_auto_pause_idx"); ok && idx >= 0 && idx < len(autoPauseValues) {
			autoPause = autoPauseValues[idx]
		}
		notPol := cfg.NotifyPolicy
		if idx, ok := formInt(ev.FormValues, "sched_notify_policy_idx"); ok && idx >= 0 && idx < len(notifyPolValues) {
			notPol = notifyPolValues[idx]
		}
		notMissed := formBoolVal(ev.FormValues, "sched_notify_missed", cfg.NotifyOnMissed)
		quietEn := formBoolVal(ev.FormValues, "sched_quiet_enabled", cfg.QuietHoursEnabled)
		qStart := cfg.QuietStartHour
		if idx, ok := formInt(ev.FormValues, "sched_quiet_start_idx"); ok && idx >= 0 && idx < len(quietStartValues) {
			qStart = quietStartValues[idx]
		}
		qEnd := cfg.QuietEndHour
		if idx, ok := formInt(ev.FormValues, "sched_quiet_end_idx"); ok && idx >= 0 && idx < len(quietEndValues) {
			qEnd = quietEndValues[idx]
		}

		sched.UpdateSettings(func(c *schedulerConfig) {
			c.MissedGraceMinutes = grace
			c.MaxRunsPerTick = maxTick
			c.MaxRetries = maxRetries
			c.AutoPauseAfterErrors = autoPause
			c.NotifyPolicy = notPol
			c.NotifyOnMissed = notMissed
			c.QuietHoursEnabled = quietEn
			c.QuietStartHour = qStart
			c.QuietEndHour = qEnd
		})
		return rerender(sdui.ToastBi("已保存容错与通知策略", "Saved reliability & alert policy", sdui.ToneSuccess))

	case "settings_bulk_agent_change":
		_, enabledAgents := sched.WorkspaceSnapshotData(ctx)
		cfg := sched.Config()
		uiState.mu.Lock()
		cur := uiState.draftBulkAgent
		if cur == "" {
			cur = cfg.DefaultAgent
		}
		ids, _, _ := buildSchedAgentOptions(enabledAgents, cur, false, cfg.DefaultAgent)
		if idx, ok := formInt(ev.FormValues, "sched_bulk_agent"); ok && idx >= 0 && idx < len(ids) {
			if !strings.EqualFold(uiState.draftBulkAgent, ids[idx]) {
				uiState.draftBulkAgent = ids[idx]
				uiState.draftBulkModel = ""
			}
		}
		uiState.mu.Unlock()
		return rerender(nil)

	case "settings_bulk_model_change":
		_, enabledAgents := sched.WorkspaceSnapshotData(ctx)
		cfg := sched.Config()
		uiState.mu.Lock()
		curAgent := uiState.draftBulkAgent
		if curAgent == "" {
			curAgent = cfg.DefaultAgent
		}
		mIDs, _, _ := buildSchedModelOptions(enabledAgents, curAgent, uiState.draftBulkModel, nil)
		if idx, ok := formInt(ev.FormValues, "sched_bulk_model_"+curAgent); ok && idx >= 0 && idx < len(mIDs) {
			uiState.draftBulkModel = mIDs[idx]
		}
		uiState.mu.Unlock()
		return rerender(nil)

	case "settings_bulk_apply_agent":
		_, enabledAgents := sched.WorkspaceSnapshotData(ctx)
		cfg := sched.Config()
		uiState.mu.Lock()
		curAgent := uiState.draftBulkAgent
		if curAgent == "" {
			curAgent = cfg.DefaultAgent
		}
		curModel := uiState.draftBulkModel
		uiState.mu.Unlock()
		ids, _, _ := buildSchedAgentOptions(enabledAgents, curAgent, false, cfg.DefaultAgent)
		if idx, ok := formInt(ev.FormValues, "sched_bulk_agent"); ok && idx >= 0 && idx < len(ids) {
			curAgent = ids[idx]
		}
		mIDs, _, _ := buildSchedModelOptions(enabledAgents, curAgent, curModel, nil)
		if idx, ok := formInt(ev.FormValues, "sched_bulk_model_"+curAgent); ok && idx >= 0 && idx < len(mIDs) {
			curModel = mIDs[idx]
		}
		changed := sched.BulkApplyAgent(curAgent, curModel)
		return rerender(sdui.ToastBi(
			fmt.Sprintf("已将 %d 个任务切换为 %s", changed, curAgent),
			fmt.Sprintf("Updated %d task(s) to %s", changed, curAgent),
			sdui.ToneSuccess,
		))

	case "settings_bulk_enable":
		n := sched.BulkSetEnabled(true)
		return rerender(sdui.ToastBi(
			fmt.Sprintf("已批量启用 %d 个定时任务", n),
			fmt.Sprintf("Enabled %d task(s)", n),
			sdui.ToneSuccess,
		))

	case "settings_bulk_pause":
		n := sched.BulkSetEnabled(false)
		return rerender(sdui.ToastBi(
			fmt.Sprintf("已批量暂停 %d 个定时任务", n),
			fmt.Sprintf("Paused %d task(s)", n),
			sdui.ToneNeutral,
		))

	case "save_settings_retention":
		cfg := sched.Config()
		capLim := cfg.HistoryRetentionLimit
		if idx, ok := formInt(ev.FormValues, "sched_hist_cap_idx"); ok && idx >= 0 && idx < len(histCapValues) {
			capLim = histCapValues[idx]
		}
		sched.UpdateSettings(func(c *schedulerConfig) {
			c.HistoryRetentionLimit = capLim
		})
		return rerender(sdui.ToastBi(
			fmt.Sprintf("历史保留上限已设为 %d 条", capLim),
			fmt.Sprintf("History retention set to %d", capLim),
			sdui.ToneSuccess,
		))

	case "settings_clean_locks":
		removed := sched.CleanStaleLocks(true)
		return rerender(sdui.ToastBi(
			fmt.Sprintf("已清理 %d 个遗留锁文件", removed),
			fmt.Sprintf("Cleaned %d lock file(s)", removed),
			sdui.ToneSuccess,
		))

	case "settings_clear_history":
		uiState.mu.Lock()
		confirmed := uiState.confirmClearHistory
		if !confirmed {
			uiState.confirmClearHistory = true
			uiState.mu.Unlock()
			return rerender(sdui.ToastBi("请再次点击以确认清空全部执行历史", "Click again to confirm clearing all history", sdui.ToneWarning))
		}
		uiState.confirmClearHistory = false
		uiState.mu.Unlock()
		removed := sched.ClearHistory("")
		return rerender(sdui.ToastBi(
			fmt.Sprintf("已清空 %d 条执行历史记录", removed),
			fmt.Sprintf("Cleared %d run record(s)", removed),
			sdui.ToneNeutral,
		))

	case "settings_export_backup":
		resp := rerender(sdui.ToastBi("已复制全部定时任务 JSON 备份到剪贴板", "Copied scheduled tasks backup JSON to clipboard", sdui.ToneSuccess))
		resp.CopyText = sched.ExportBackupJSON()
		return resp

	case "settings_import_backup":
		uiState.mu.Lock()
		key := fmt.Sprintf("sched_import_json_%d", uiState.importNonce)
		uiState.mu.Unlock()
		raw := formStringVal(ev.FormValues, key)
		imported, skipped, err := sched.ImportBackupJSON(raw)
		if err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		uiState.mu.Lock()
		uiState.importNonce++
		uiState.mu.Unlock()
		return rerender(sdui.ToastBi(
			fmt.Sprintf("导入完成：新增 %d 个任务，跳过 %d 个已存在/无效项", imported, skipped),
			fmt.Sprintf("Imported %d task(s), skipped %d", imported, skipped),
			sdui.ToneSuccess,
		))

	case "settings_tick_now":
		if sched.Config().GlobalPaused {
			uiState.mu.Lock()
			uiState.lastTickSummary = "当前处于全局暂停（维护模式），本次巡检未派发任何任务"
			uiState.lastTickTone = sdui.ToneWarning
			uiState.mu.Unlock()
			return rerender(sdui.ToastBi("全局调度已暂停，未触发任务", "Scheduler is globally paused", sdui.ToneWarning))
		}
		runs := sched.Tick(ctx)
		summary := fmt.Sprintf("巡检完成：本次无到期任务（共监控 %d 个任务）", len(sched.ListTasks()))
		tone := sdui.ToneSuccess
		if len(runs) > 0 {
			okN, errN, missN := 0, 0, 0
			for _, r := range runs {
				switch r.Status {
				case "ok":
					okN++
				case "error":
					errN++
				default:
					missN++
				}
			}
			summary = fmt.Sprintf("巡检完成：处理 %d 个到期任务（成功 %d · 失败 %d · 漏跑/跳过 %d）", len(runs), okN, errN, missN)
			if errN > 0 {
				tone = sdui.ToneDanger
			} else if missN > 0 {
				tone = sdui.ToneWarning
			}
		}
		uiState.mu.Lock()
		uiState.lastTickSummary = summary
		uiState.lastTickTone = tone
		uiState.mu.Unlock()
		return rerender(sdui.ToastBi(summary, "Scheduler tick complete", tone))

	case "settings_test_remote":
		rawURL := strings.TrimSpace(formStringVal(ev.FormValues, "sched_remote_url"))
		rawTok := strings.TrimSpace(formStringVal(ev.FormValues, "sched_remote_token"))
		if rawURL == "" {
			rawURL = sched.Config().ServerURL
		}
		if rawTok == "" {
			rawTok = sched.Config().Token
		}
		msg, err := sched.TestRemoteConnection(ctx, rawURL, rawTok)
		uiState.mu.Lock()
		if err != nil {
			uiState.remoteTestSummary = "连接失败：" + err.Error()
			uiState.remoteTestTone = sdui.ToneDanger
		} else {
			uiState.remoteTestSummary = msg
			uiState.remoteTestTone = sdui.ToneSuccess
		}
		uiState.mu.Unlock()
		if err != nil {
			return rerender(&sdui.ToastMessage{Text: "连接失败：" + err.Error(), Tone: sdui.ToneDanger})
		}
		return rerender(sdui.ToastBi(msg, msg, sdui.ToneSuccess))

	case "settings_reset_remote":
		sched.UpdateSettings(func(c *schedulerConfig) {
			c.ServerURL = defaultServerURL
			c.CustomServerURL = false
			c.Token = ""
		})
		uiState.mu.Lock()
		uiState.remoteTestSummary = ""
		uiState.mu.Unlock()
		return rerender(sdui.ToastBi("已恢复为本机桌面直连（零配置）", "Restored native desktop dispatch", sdui.ToneSuccess))

	case "save_settings_remote":
		rawURL := strings.TrimSpace(formStringVal(ev.FormValues, "sched_remote_url"))
		rawTok := strings.TrimSpace(formStringVal(ev.FormValues, "sched_remote_token"))
		sched.UpdateSettings(func(c *schedulerConfig) {
			c.ServerURL = rawURL
			if rawTok != "" {
				c.Token = rawTok
			}
		})
		return rerender(sdui.ToastBi("已保存执行通道配置", "Saved dispatch channel settings", sdui.ToneSuccess))
	}

	return rerender(nil)
}

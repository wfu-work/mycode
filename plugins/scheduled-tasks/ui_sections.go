package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func renderTaskEditorCard(snap tasksUISnapshot, cfg schedulerConfig, repos []string, enabledAgents []sidecar.EnabledAgentSummary) sdui.UINode {
	kind := kindFromIdx(snap.draftKindIdx)
	isEdit := snap.editingID != ""

	cardTitle := sdui.Bi("新建定时任务", "Create Scheduled Task")
	cardSub := sdui.Bi("配置调度周期、执行 Agent 与任务提示词，创建后即刻纳入后台调度器", "Configure cadence, target Agent, and prompt; active immediately once created")
	cardBadge := sdui.Bi("新建模式", "New")
	badgeTone := sdui.ToneAccent
	if isEdit {
		cardTitle = sdui.Bi("编辑定时任务："+snap.draftName, "Edit Task: "+snap.draftName)
		cardSub = sdui.Bi("修改后将自动重新计算下次触发时间并持久化保存", "Next trigger time recalculates automatically on save")
		cardBadge = sdui.Bi("编辑中", "Editing")
		badgeTone = sdui.ToneWarning
	}

	// Schedule type selector.
	kindSeg := sdui.UINode{
		ID:       "sched-kind-seg",
		Kind:     sdui.NodeSegmented,
		BindKey:  "kind_idx",
		ActionID: "select_kind",
		Props: map[string]any{
			"options": []any{
				sdui.Bi("Cron 表达式", "Cron Expression"),
				sdui.Bi("固定间隔 Every", "Fixed Interval"),
				sdui.Bi("单次定时 At", "One-Shot At"),
			},
			"selected":  snap.draftKindIdx,
			"value_rev": snap.formRev,
		},
	}

	// Quick schedule preset chips tailored to the selected kind.
	presets := presetsForKind(kind)
	presetNodes := make([]sdui.UINode, 0, len(presets)+1)
	presetNodes = append(presetNodes, sdui.TextL("sched-preset-lbl", sdui.Bi("快捷预设：", "Presets:"), 11.5, "medium", true, ""))
	for _, p := range presets {
		active := strings.EqualFold(strings.TrimSpace(snap.draftSchedule), p.Spec)
		presetNodes = append(presetNodes, sdui.UINode{
			ID:       "sched-pre-" + p.ID,
			Kind:     sdui.NodeButton,
			ActionID: "preset_schedule:" + p.Spec,
			Tone:     sdui.ToneAccent,
			Props: map[string]any{
				"label":   sdui.Bi(p.LabelZh, p.LabelEn),
				"variant": "pill",
				"active":  active,
				"tooltip": p.Spec,
			},
		})
	}

	// Dynamic schedule input: native Date+Time picker for one-shot At, text input for Cron/Every.
	var scheduleControl sdui.UINode
	switch kind {
	case ScheduleAt:
		scheduleControl = sdui.UINode{
			ID:      "sched-in-run-at",
			Kind:    sdui.NodeInput,
			BindKey: "run_at",
			Props: map[string]any{
				"label":     sdui.Bi("单次触发日期与时间", "Trigger Date & Time"),
				"picker":    "datetime",
				"value":     snap.draftRunAt,
				"timezone":  snap.draftTimezone,
				"value_rev": snap.formRev,
			},
		}
	case ScheduleEvery:
		scheduleControl = inputWithRev(
			"sched-in-spec",
			"schedule",
			sdui.Bi("重复间隔（强制 ≥5 分钟）", "Repeat Interval (>=5m floor)"),
			sdui.Bi("例如 15m、30m、2h、1d", "e.g. 15m, 30m, 2h, 1d"),
			snap.draftSchedule,
			snap.formRev,
			false,
		)
	default:
		scheduleControl = inputWithRev(
			"sched-in-spec",
			"schedule",
			sdui.Bi("5 段 Cron 表达式（分 时 日 月 周）", "5-Field Cron (min hr dom mon dow)"),
			sdui.Bi("例如 0 9 * * 1-5（工作日 09:00）", "e.g. 0 9 * * 1-5 (Weekdays 09:00)"),
			snap.draftSchedule,
			snap.formRev,
			false,
		)
	}

	// Dynamic local enabled Agent dropdown selector.
	defAgent := cfg.DefaultAgent
	if defAgent == "" {
		defAgent = "claude"
	}
	_, agentLabels, agentSel := buildSchedAgentOptions(enabledAgents, snap.draftAgentID, true, defAgent)
	agentSelect := sdui.UINode{
		ID:       "sched-agent-sel",
		Kind:     sdui.NodeSelect,
		BindKey:  "agent_idx",
		ActionID: "select_agent",
		Props: map[string]any{
			"variant":   "dropdown",
			"label":     sdui.Bi("执行 Agent（本机已启用）", "Agent Provider (Enabled)"),
			"options":   agentLabels,
			"selected":  agentSel,
			"value_rev": snap.formRev,
		},
	}

	// Optional workspace project quick chips.
	formChildren := []sdui.UINode{
		sdui.Column("sched-kind-block", 8,
			sdui.Row("sched-kind-row", 10, "between", "center",
				kindSeg,
				sdui.ButtonL("sched-browse-tpl-btn", sdui.Bi("从模板填入…", "Pick Template…"), "ghost", "goto_templates"),
			),
			sdui.UINode{
				ID:       "sched-preset-row",
				Kind:     sdui.NodeRow,
				Props:    map[string]any{"gap": 6, "align": "center", "wrap": true},
				Children: presetNodes,
			},
		),
		sdui.Grid("sched-form-row-1", 2, 12,
			inputWithRev(
				"sched-in-name",
				"name",
				sdui.Bi("任务名称", "Task Name"),
				sdui.Bi("例如：每日代码巡检（留空自动截取提示词）", "e.g. Daily Code Digest (auto-generated if blank)"),
				snap.draftName,
				snap.formRev,
				false,
			),
			scheduleControl,
		),
		sdui.Grid("sched-form-row-2", 2, 12,
			agentSelect,
			inputWithRev(
				"sched-in-tz",
				"timezone",
				sdui.Bi("IANA 时区", "IANA Timezone"),
				sdui.Bi("例如 Asia/Shanghai 或 UTC", "Asia/Shanghai or UTC"),
				snap.draftTimezone,
				snap.formRev,
				false,
			),
		),
	}

	// Project folder picker + quick workspace repo chips.
	projectBlock := []sdui.UINode{
		{
			ID:       "sched-in-project",
			Kind:     sdui.NodeInput,
			BindKey:  "project",
			ActionID: "project_changed",
			Props: map[string]any{
				"label":        sdui.Bi("目标项目 / 工作区目录（可选）", "Target Project / Workspace Folder (optional)"),
				"placeholder":  sdui.Bi("留空以轻量对话运行；可点击右侧「选择文件夹」或点选已添加项目", "Leave empty for Quick Chat, choose a local folder, or pick a workspace below"),
				"picker":       "folder",
				"browse_label": sdui.Bi("选择文件夹", "Choose Folder"),
				"value":        snap.draftProject,
				"value_rev":    snap.formRev,
			},
		},
	}
	if len(repos) > 0 || strings.TrimSpace(snap.draftProject) != "" {
		repoChips := []sdui.UINode{
			sdui.TextL("sched-repo-lbl", sdui.Bi("快捷选择：", "Quick Pick:"), 11.5, "medium", true, ""),
			sdui.UINode{
				ID:       "sched-repo-quick",
				Kind:     sdui.NodeButton,
				ActionID: "select_project:",
				Tone:     sdui.ToneNeutral,
				Props: map[string]any{
					"label":   sdui.Bi("轻量对话（不绑定目录）", "Quick Chat (No Folder)"),
					"variant": "pill",
					"active":  strings.TrimSpace(snap.draftProject) == "",
				},
			},
		}
		limit := min(len(repos), 8)
		for i := 0; i < limit; i++ {
			rn := repos[i]
			repoChips = append(repoChips, sdui.UINode{
				ID:       fmt.Sprintf("sched-repo-chip-%d", i),
				Kind:     sdui.NodeButton,
				ActionID: "select_project:" + rn,
				Tone:     sdui.ToneAccent,
				Props: map[string]any{
					"label":   rn,
					"variant": "pill",
					"active":  strings.EqualFold(strings.TrimSpace(snap.draftProject), rn),
				},
			})
		}
		projectBlock = append(projectBlock, sdui.UINode{
			ID:       "sched-repo-chips",
			Kind:     sdui.NodeRow,
			Props:    map[string]any{"gap": 6, "align": "center", "wrap": true},
			Children: repoChips,
		})
	}
	formChildren = append(formChildren, sdui.Column("sched-project-block", 6, projectBlock...))

	formChildren = append(formChildren,
		inputWithRev(
			"sched-in-prompt",
			"prompt",
			sdui.Bi("Agent 执行提示词", "Agent Prompt"),
			sdui.Bi("清晰描述任务到点后希望 Agent 执行的步骤与汇报格式，例如：检查过去 24 小时提交并输出风险清单", "Describe what the Agent should inspect, execute, and report on each run"),
			snap.draftPrompt,
			snap.formRev,
			true,
		),
	)

	submitLbl := sdui.Bi("创建定时任务", "Create Task")
	if isEdit {
		submitLbl = sdui.Bi("保存修改", "Save Changes")
	}
	formChildren = append(formChildren, sdui.UINode{
		ID:    "sched-form-actions",
		Kind:  sdui.NodeRow,
		Props: map[string]any{"gap": 8, "justify": "between", "align": "center", "wrap": true},
		Children: []sdui.UINode{
			sdui.TextL(
				"sched-form-hint",
				sdui.Bi("默认直连本机桌面端创建对话执行，无需额外启动外部服务", "Dispatches directly inside MyCode Desktop with zero extra server setup"),
				11.5,
				"regular",
				true,
				"",
			),
			sdui.UINode{
				ID:    "sched-form-btns",
				Kind:  sdui.NodeRow,
				Props: map[string]any{"gap": 8, "align": "center", "fit_content": true},
				Children: []sdui.UINode{
					sdui.ButtonL("sched-cancel-btn", sdui.Bi("取消", "Cancel"), "ghost", "close_editor"),
					sdui.ButtonL("sched-submit-btn", submitLbl, "primary", "submit_task"),
				},
			},
		},
	})

	return sdui.CardL("sched-editor-card", cardTitle, cardSub, cardBadge, badgeTone, formChildren...)
}

func renderTasksSection(tasks []ScheduledTask, snap tasksUISnapshot, now time.Time) []sdui.UINode {
	var allCount, activeCount, pausedCount, errCount int
	allCount = len(tasks)
	for _, t := range tasks {
		if t.Enabled {
			activeCount++
		} else {
			pausedCount++
		}
		if strings.EqualFold(t.LastStatus, "error") {
			errCount++
		}
	}

	filtered := make([]ScheduledTask, 0, len(tasks))
	for _, t := range tasks {
		switch snap.taskFilter {
		case 1:
			if !t.Enabled {
				continue
			}
		case 2:
			if t.Enabled {
				continue
			}
		case 3:
			if !strings.EqualFold(t.LastStatus, "error") {
				continue
			}
		}
		filtered = append(filtered, t)
	}

	filterRow := sdui.UINode{
		ID:    "sched-task-filters",
		Kind:  sdui.NodeRow,
		Props: map[string]any{"gap": 6, "align": "center", "wrap": true},
		Children: []sdui.UINode{
			filterPill("sched-tf-0", sdui.Bi(fmt.Sprintf("全部 %d", allCount), fmt.Sprintf("All %d", allCount)), "filter_tasks:0", snap.taskFilter == 0, sdui.ToneAccent),
			filterPill("sched-tf-1", sdui.Bi(fmt.Sprintf("启用中 %d", activeCount), fmt.Sprintf("Active %d", activeCount)), "filter_tasks:1", snap.taskFilter == 1, sdui.ToneSuccess),
			filterPill("sched-tf-2", sdui.Bi(fmt.Sprintf("已暂停 %d", pausedCount), fmt.Sprintf("Paused %d", pausedCount)), "filter_tasks:2", snap.taskFilter == 2, sdui.ToneNeutral),
			filterPill("sched-tf-3", sdui.Bi(fmt.Sprintf("执行异常 %d", errCount), fmt.Sprintf("Errored %d", errCount)), "filter_tasks:3", snap.taskFilter == 3, sdui.ToneDanger),
		},
	}

	var out []sdui.UINode
	if len(tasks) > 0 {
		out = append(out, filterRow)
	}

	if len(tasks) == 0 {
		out = append(out,
			sdui.CardL("sched-empty-card", nil, nil, nil, "",
				sdui.EmptyState(
					"sched-empty-state",
					sdui.Bi("还没有配置定时任务", "No scheduled tasks yet"),
					sdui.Bi("你可以点击上方「新建定时任务」自由配置，或直接从下方精选模板一键创建", "Click \"New Task\" above or start in one click from the recommended templates below"),
					sdui.Row("sched-empty-actions", 8, "center", "center",
						sdui.ButtonL("sched-empty-new", sdui.Bi("+ 新建定时任务", "+ Create Task"), "primary", "open_editor"),
						sdui.ButtonL("sched-empty-tpl", sdui.Bi("查看全部模板与语法指南", "Browse All Templates & Guide"), "secondary", "goto_templates"),
					),
				),
			),
			renderQuickTemplateStrip(),
		)
		return out
	}

	if len(filtered) == 0 {
		out = append(out,
			sdui.CardL("sched-filter-empty", nil, nil, nil, "",
				sdui.EmptyState(
					"sched-filter-empty-state",
					sdui.Bi("当前筛选条件下暂无任务", "No tasks match this filter"),
					sdui.Bi("切换筛选条件或新建一个定时任务", "Switch filter or create a new scheduled task"),
					sdui.ButtonL("sched-filter-reset", sdui.Bi("显示全部任务", "Show All Tasks"), "secondary", "filter_tasks:0"),
				),
			),
		)
		return out
	}

	for _, t := range filtered {
		out = append(out, renderTaskItemCard(t, now))
	}

	// Always offer a compact collapsible quick-template strip at the bottom so users
	// have template ideas right at hand even after creating tasks.
	out = append(out, sdui.Collapsible(
		"sched-quick-tpl-fold",
		sdui.Bi("推荐定时任务模板与快捷提示（点击展开）", "Recommended Task Templates & Quick Tips"),
		false,
		renderQuickTemplateStrip(),
	))
	return out
}

func renderTaskItemCard(t ScheduledTask, now time.Time) sdui.UINode {
	statePill := sdui.StatusPillL("st-"+t.ID, sdui.Bi("已暂停", "Paused"), sdui.ToneNeutral)
	if t.Enabled {
		statePill = sdui.StatusPillL("st-"+t.ID, sdui.Bi("启用中", "Active"), sdui.ToneSuccess)
	}

	schedZh, schedEn := describeScheduleBi(t)
	rawSpec := t.CronExpr
	if t.Kind == ScheduleEvery {
		rawSpec = "every " + formatIntervalSpec(t.IntervalSeconds)
	} else if t.Kind == ScheduleAt && t.RunAt != nil {
		rawSpec = t.RunAt.In(loadLocationOrLocal(t.Timezone)).Format("01-02 15:04")
	}

	metaBadges := []sdui.UINode{
		statePill,
		sdui.BadgeL("sched-b-"+t.ID, sdui.Bi(schedZh, schedEn), sdui.ToneAccent),
	}
	if t.Agent != "" {
		metaBadges = append(metaBadges, sdui.BadgeL("agent-b-"+t.ID, t.Agent, sdui.ToneNeutral))
	}
	if t.Project != "" {
		metaBadges = append(metaBadges, sdui.BadgeL("proj-b-"+t.ID, t.Project, sdui.ToneNeutral))
	} else {
		metaBadges = append(metaBadges, sdui.BadgeL("proj-b-"+t.ID, sdui.Bi("轻量对话", "Quick"), sdui.ToneNeutral))
	}

	// Last execution summary.
	var lastSummaryZh, lastSummaryEn string
	lastTone := sdui.ToneNeutral
	if t.LastRunAt == nil || t.LastRunAt.IsZero() {
		lastSummaryZh, lastSummaryEn = "尚未执行", "Not run yet"
	} else {
		pZh, pEn := formatPastTimeBi(*t.LastRunAt, now, t.Timezone)
		stZh, stEn, tone := statusLabelBi(t.LastStatus)
		lastTone = tone
		dur := ""
		if t.LastDurationMs > 0 {
			dur = " · " + formatDurationMs(t.LastDurationMs)
		}
		lastSummaryZh = fmt.Sprintf("上次 %s · %s%s", pZh, stZh, dur)
		lastSummaryEn = fmt.Sprintf("Last %s · %s%s", pEn, stEn, dur)
	}

	nextZh, nextEn := "已暂停", "Paused"
	if t.Enabled {
		nextZh, nextEn = formatNextRunBi(t.NextRunAt, now, t.Timezone)
	}

	tzLabel := t.Timezone
	if tzLabel == "" {
		tzLabel = defaultTimezone()
	}

	// Right-aligned action controls.
	actions := []sdui.UINode{
		sdui.ButtonL("run-"+t.ID, sdui.Bi("立即运行", "Run Now"), "secondary", "run:"+t.ID),
	}
	if strings.TrimSpace(t.LastThreadID) != "" {
		actions = append(actions, sdui.ButtonL("open-th-"+t.ID, sdui.Bi("查看对话", "Open Chat"), "ghost", "open_thread:"+t.LastThreadID))
	}
	actions = append(actions,
		sdui.ButtonL("hist-"+t.ID, sdui.Bi(fmt.Sprintf("记录 (%d)", t.RunCount), fmt.Sprintf("Runs (%d)", t.RunCount)), "ghost", "task_history:"+t.ID),
	)
	if t.Enabled {
		actions = append(actions, sdui.ButtonL("tog-"+t.ID, sdui.Bi("暂停", "Pause"), "ghost", "toggle:"+t.ID))
	} else {
		actions = append(actions, sdui.ButtonL("tog-"+t.ID, sdui.Bi("启用", "Resume"), "ghost", "toggle:"+t.ID))
	}
	actions = append(actions,
		sdui.ButtonL("edit-"+t.ID, sdui.Bi("编辑", "Edit"), "ghost", "edit:"+t.ID),
		sdui.ButtonL("del-"+t.ID, sdui.Bi("删除", "Delete"), "danger", "delete:"+t.ID),
	)

	cardChildren := []sdui.UINode{
		sdui.Row("top-"+t.ID, 10, "between", "center",
			sdui.UINode{
				ID:    "title-wrap-" + t.ID,
				Kind:  sdui.NodeRow,
				Props: map[string]any{"gap": 8, "align": "center", "grow": true, "wrap": true},
				Children: append([]sdui.UINode{
					sdui.TextL("name-"+t.ID, t.Name, 14, "semibold", false, ""),
				}, metaBadges...),
			},
			sdui.TextL("spec-raw-"+t.ID, fmt.Sprintf("%s · %s", rawSpec, tzLabel), 11, "regular", true, ""),
		),
		sdui.Inset("prompt-box-"+t.ID,
			sdui.TextL("prompt-txt-"+t.ID, truncateText(t.Prompt, 180), 12, "regular", false, ""),
		),
		sdui.UINode{
			ID:    "foot-" + t.ID,
			Kind:  sdui.NodeRow,
			Props: map[string]any{"gap": 10, "justify": "between", "align": "center", "wrap": true},
			Children: []sdui.UINode{
				sdui.UINode{
					ID:    "stats-" + t.ID,
					Kind:  sdui.NodeRow,
					Props: map[string]any{"gap": 12, "align": "center", "grow": true, "wrap": true},
					Children: []sdui.UINode{
						sdui.TextL("next-"+t.ID, sdui.Bi("下次："+nextZh, "Next: "+nextEn), 11.5, "medium", false, sdui.ToneAccent),
						sdui.TextL("last-"+t.ID, sdui.Bi(lastSummaryZh, lastSummaryEn), 11.5, "regular", lastTone == sdui.ToneNeutral, lastTone),
						sdui.TextL(
							"cnt-"+t.ID,
							sdui.Bi(
								fmt.Sprintf("累计 %d 次（成功 %d / 失败 %d）", t.RunCount, t.SuccessCount, t.ErrorCount),
								fmt.Sprintf("%d runs (%d ok / %d err)", t.RunCount, t.SuccessCount, t.ErrorCount),
							),
							11.5,
							"regular",
							true,
							"",
						),
					},
				},
				sdui.UINode{
					ID:       "acts-" + t.ID,
					Kind:     sdui.NodeRow,
					Props:    map[string]any{"gap": 6, "align": "center", "fit_content": true, "wrap": true},
					Children: actions,
				},
			},
		},
	}

	if strings.EqualFold(t.LastStatus, "error") && strings.TrimSpace(t.LastDetail) != "" {
		cardChildren = append(cardChildren, sdui.TextL(
			"err-"+t.ID,
			sdui.Bi("最近异常："+t.LastDetail, "Last error: "+t.LastDetail),
			11.5,
			"regular",
			false,
			sdui.ToneDanger,
		))
	}

	return sdui.CardL("task-card-"+t.ID, nil, nil, nil, "", cardChildren...)
}

func renderHistorySection(tasks []ScheduledTask, history []RunRecord, snap tasksUISnapshot, now time.Time) []sdui.UINode {
	taskNames := make(map[string]string, len(tasks))
	for _, t := range tasks {
		taskNames[t.ID] = t.Name
	}

	var allC, okC, errC, skipC int
	filtered := make([]RunRecord, 0, len(history))
	for _, r := range history {
		if snap.histTaskID != "" && r.TaskID != snap.histTaskID {
			continue
		}
		allC++
		st := strings.ToLower(r.Status)
		switch st {
		case "ok", "success":
			okC++
		case "error", "failed":
			errC++
		default:
			skipC++
		}
		switch snap.histFilter {
		case 1:
			if st != "ok" && st != "success" {
				continue
			}
		case 2:
			if st != "error" && st != "failed" {
				continue
			}
		case 3:
			if st == "ok" || st == "success" || st == "error" || st == "failed" {
				continue
			}
		}
		filtered = append(filtered, r)
	}

	leftFilters := []sdui.UINode{
		filterPill("sched-hf-0", sdui.Bi(fmt.Sprintf("全部 %d", allC), fmt.Sprintf("All %d", allC)), "filter_history:0", snap.histFilter == 0, sdui.ToneAccent),
		filterPill("sched-hf-1", sdui.Bi(fmt.Sprintf("成功 %d", okC), fmt.Sprintf("OK %d", okC)), "filter_history:1", snap.histFilter == 1, sdui.ToneSuccess),
		filterPill("sched-hf-2", sdui.Bi(fmt.Sprintf("失败 %d", errC), fmt.Sprintf("Failed %d", errC)), "filter_history:2", snap.histFilter == 2, sdui.ToneDanger),
		filterPill("sched-hf-3", sdui.Bi(fmt.Sprintf("漏跑/跳过 %d", skipC), fmt.Sprintf("Skipped %d", skipC)), "filter_history:3", snap.histFilter == 3, sdui.ToneWarning),
	}
	if snap.histTaskID != "" {
		lbl := taskNames[snap.histTaskID]
		if lbl == "" {
			lbl = snap.histTaskID
		}
		leftFilters = append(leftFilters, sdui.ButtonL(
			"sched-hf-clear-task",
			sdui.Bi("任务："+lbl+" ×", "Task: "+lbl+" ×"),
			"pill",
			"clear_hist_task",
		))
	}

	rightBtns := []sdui.UINode{}
	if allC > 0 {
		rightBtns = append(rightBtns, sdui.ButtonL("sched-clear-hist", sdui.Bi("清空记录", "Clear History"), "danger", "clear_history"))
	}

	toolbar := sdui.Row("sched-hist-bar", 10, "between", "center",
		sdui.UINode{
			ID:       "sched-hist-filters",
			Kind:     sdui.NodeRow,
			Props:    map[string]any{"gap": 6, "align": "center", "grow": true, "wrap": true},
			Children: leftFilters,
		},
		sdui.UINode{
			ID:       "sched-hist-acts",
			Kind:     sdui.NodeRow,
			Props:    map[string]any{"gap": 6, "align": "center", "fit_content": true},
			Children: rightBtns,
		},
	)

	out := []sdui.UINode{toolbar}
	if len(filtered) == 0 {
		out = append(out, sdui.CardL("sched-hist-empty", nil, nil, nil, "",
			sdui.EmptyState(
				"sched-hist-empty-state",
				sdui.Bi("暂无执行记录", "No execution runs recorded yet"),
				sdui.Bi("定时任务到点自动触发，或在任务列表中点击「立即运行」后，每次执行耗时、状态与对话入口都会记录在此处", "Run logs, durations, errors, and conversation links will appear here once tasks run"),
				sdui.ButtonL("sched-hist-back", sdui.Bi("返回任务列表", "Back to Tasks"), "secondary", "goto_tasks"),
			),
		))
		return out
	}

	limit := min(len(filtered), 30)
	rows := make([]sdui.UINode, 0, limit*2)
	for i := 0; i < limit; i++ {
		r := filtered[i]
		if i > 0 {
			rows = append(rows, sdui.Divider(fmt.Sprintf("hist-div-%d", i)))
		}
		stZh, stEn, stTone := statusLabelBi(r.Status)
		trigZh, trigEn := "定时触发", "Scheduled"
		if r.Trigger == "manual" {
			trigZh, trigEn = "手动运行", "Manual"
		}
		pastZh, pastEn := formatPastTimeBi(r.RanAt, now, "")
		clockStr := r.RanAt.In(time.Local).Format("01-02 15:04:05")

		metaParts := []sdui.UINode{
			sdui.TextL(fmt.Sprintf("hist-name-%d", i), r.TaskName, 13, "medium", false, ""),
			sdui.BadgeL(fmt.Sprintf("hist-st-%d", i), sdui.Bi(stZh, stEn), stTone),
			sdui.BadgeL(fmt.Sprintf("hist-tr-%d", i), sdui.Bi(trigZh, trigEn), sdui.ToneNeutral),
		}
		if r.Agent != "" {
			metaParts = append(metaParts, sdui.BadgeL(fmt.Sprintf("hist-ag-%d", i), r.Agent, sdui.ToneNeutral))
		}
		if r.DurationMs > 0 {
			metaParts = append(metaParts, sdui.TextL(fmt.Sprintf("hist-dur-%d", i), formatDurationMs(r.DurationMs), 11, "regular", true, ""))
		}

		rightSide := []sdui.UINode{
			sdui.TextL(fmt.Sprintf("hist-ts-%d", i), sdui.Bi(pastZh+" · "+clockStr, pastEn+" · "+clockStr), 11, "regular", true, ""),
		}
		if strings.TrimSpace(r.ThreadID) != "" {
			rightSide = append(rightSide, sdui.ButtonL(
				fmt.Sprintf("hist-open-%d", i),
				sdui.Bi("打开对话", "Open Chat"),
				"secondary",
				"open_thread:"+r.ThreadID,
			))
		}

		detailTone := sdui.ToneNeutral
		if stTone == sdui.ToneDanger {
			detailTone = sdui.ToneDanger
		}
		rowChildren := []sdui.UINode{
			sdui.Row(fmt.Sprintf("hist-top-%d", i), 8, "between", "center",
				sdui.UINode{
					ID:       fmt.Sprintf("hist-meta-%d", i),
					Kind:     sdui.NodeRow,
					Props:    map[string]any{"gap": 6, "align": "center", "grow": true, "wrap": true},
					Children: metaParts,
				},
				sdui.UINode{
					ID:       fmt.Sprintf("hist-right-%d", i),
					Kind:     sdui.NodeRow,
					Props:    map[string]any{"gap": 8, "align": "center", "fit_content": true},
					Children: rightSide,
				},
			),
		}
		if strings.TrimSpace(r.Detail) != "" {
			rowChildren = append(rowChildren, sdui.TextL(
				fmt.Sprintf("hist-det-%d", i),
				r.Detail,
				12,
				"regular",
				detailTone == sdui.ToneNeutral,
				detailTone,
			))
		}
		rows = append(rows, sdui.Column(fmt.Sprintf("hist-row-%d", i), 5, rowChildren...))
	}

	out = append(out, sdui.CardL(
		"sched-hist-list-card",
		sdui.Bi("近期执行记录", "Recent Execution Runs"),
		sdui.Bi("保留最近 200 条记录，点击「打开对话」可直接查看该次定时任务的 Agent 完整输出", "Keeps last 200 runs; click \"Open Chat\" to inspect the dispatched Agent conversation"),
		fmt.Sprintf("%d", len(filtered)),
		sdui.ToneAccent,
		rows...,
	))
	return out
}

func renderQuickTemplateStrip() sdui.UINode {
	cards := make([]sdui.UINode, 0, len(builtinTaskTemplates))
	for _, tpl := range builtinTaskTemplates {
		cards = append(cards, renderTemplateCard(tpl, true))
	}
	return sdui.Column(
		"sched-quick-tpl-section",
		10,
		sdui.Row("sched-quick-tpl-hdr", 10, "between", "center",
			sdui.UINode{
				ID:    "sched-quick-tpl-titles",
				Kind:  sdui.NodeColumn,
				Props: map[string]any{"grow": true, "gap": 2},
				Children: []sdui.UINode{
					sdui.UINode{
						ID:   "sched-quick-tpl-title",
						Kind: sdui.NodeText,
						Props: map[string]any{
							"text":      sdui.Bi("精选定时任务模板", "Quick-Start Templates"),
							"size":      13,
							"weight":    "medium",
							"secondary": true,
						},
					},
					sdui.TextL(
						"sched-quick-tpl-sub",
						sdui.Bi("点击「套用编辑」微调参数，或「一键创建」快速启用", "Customize in the editor, or create directly in one click"),
						11.5,
						"regular",
						true,
						"",
					),
				},
			},
			sdui.BadgeL(
				"sched-quick-tpl-count",
				sdui.Bi(fmt.Sprintf("%d 个模板", len(builtinTaskTemplates)), fmt.Sprintf("%d Templates", len(builtinTaskTemplates))),
				sdui.ToneNeutral,
			),
		),
		sdui.Grid("sched-quick-tpl-grid", 3, 12, cards...),
	)
}

func renderTemplatesAndGuideSection() []sdui.UINode {
	tplCards := make([]sdui.UINode, 0, len(builtinTaskTemplates))
	for _, tpl := range builtinTaskTemplates {
		tplCards = append(tplCards, renderTemplateCard(tpl, false))
	}

	guideCard := sdui.CardL(
		"sched-guide-card",
		sdui.Bi("定时语法速查与调度保障说明", "Schedule Syntax & Reliability Guide"),
		sdui.Bi("帮助你写出清晰、可控且不打扰的自动化任务", "Quick reference for Cron expressions, intervals, one-shot times, and safety guards"),
		sdui.Bi("提示", "Tips"),
		sdui.ToneNeutral,
		sdui.Grid("sched-guide-grid", 2, 12,
			sdui.Inset("sched-guide-cron",
				sdui.TextL("g-cron-t", sdui.Bi("1. 五段 Cron 表达式（分 时 日 月 周）", "1. 5-Field Cron (min hr dom mon dow)"), 12.5, "semibold", false, ""),
				sdui.KeyValueL("g-c1", sdui.Bi("每天早上 9 点", "Daily at 09:00"), "0 9 * * *", true, "", true),
				sdui.KeyValueL("g-c2", sdui.Bi("工作日 09:30", "Weekdays 09:30"), "30 9 * * 1-5", true, "", true),
				sdui.KeyValueL("g-c3", sdui.Bi("每周五 17:30", "Fridays 17:30"), "30 17 * * 5", true, "", true),
				sdui.KeyValueL("g-c4", sdui.Bi("每 2 小时整点", "Every 2 hours"), "0 */2 * * *", true, "", true),
			),
			sdui.Inset("sched-guide-rules",
				sdui.TextL("g-rule-t", sdui.Bi("2. 间隔、单次与聊天快捷命令", "2. Intervals, One-Shot & Slash Commands"), 12.5, "semibold", false, ""),
				sdui.KeyValueL("g-r1", sdui.Bi("固定间隔下限", "Interval floor"), sdui.Bi("≥ 5 分钟（如 15m、4h、1d）", ">= 5m (e.g. 15m, 4h, 1d)"), false, sdui.ToneAccent, true),
				sdui.KeyValueL("g-r2", sdui.Bi("单次定时写法", "One-shot formats"), "+30m · 18:00 · 2026-12-15 09:00", true, "", true),
				sdui.KeyValueL("g-r3", sdui.Bi("睡眠漏跑容错", "Sleep grace window"), sdui.Bi("超时 10 分钟记为漏跑，不风暴补发", ">10m late marked missed, no burst"), false, "", true),
				sdui.KeyValueL("g-r4", sdui.Bi("聊天快捷指令", "Chat slash cmd"), "/schedule every 30m <提示词>", true, sdui.ToneAccent, true),
			),
		),
	)

	return []sdui.UINode{
		sdui.Column(
			"sched-all-tpl-section",
			10,
			sdui.Row("sched-all-tpl-hdr", 10, "between", "center",
				sdui.UINode{
					ID:    "sched-all-tpl-titles",
					Kind:  sdui.NodeColumn,
					Props: map[string]any{"grow": true, "gap": 2},
					Children: []sdui.UINode{
						sdui.UINode{
							ID:   "sched-all-tpl-title",
							Kind: sdui.NodeText,
							Props: map[string]any{
								"text":      sdui.Bi("精选定时任务模板库", "Curated Scheduled Task Templates"),
								"size":      13,
								"weight":    "medium",
								"secondary": true,
							},
						},
						sdui.TextL(
							"sched-all-tpl-sub",
							sdui.Bi("覆盖日常代码巡检、测试健康、依赖审计、分支清理与周报草拟，一键套用即可使用", "Ready-to-use templates for daily briefs, test patrols, dependency audits, hygiene, and changelogs"),
							11.5,
							"regular",
							true,
							"",
						),
					},
				},
				sdui.BadgeL("sched-all-tpl-count", fmt.Sprintf("%d", len(builtinTaskTemplates)), sdui.ToneNeutral),
			),
			sdui.Grid("sched-all-tpl-grid", 3, 12, tplCards...),
		),
		guideCard,
	}
}

func renderTemplateCard(tpl taskTemplate, compact bool) sdui.UINode {
	promptZh := tpl.PromptZh
	promptEn := tpl.PromptEn
	if compact {
		promptZh = truncateText(tpl.PromptZh, 46)
		promptEn = truncateText(tpl.PromptEn, 72)
	}
	specText := tpl.ScheduleSpec
	if tpl.Kind == ScheduleEvery {
		specText = "every " + tpl.ScheduleSpec
	}
	return sdui.UINode{
		ID:   "tpl-card-" + tpl.ID,
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":     "quiet",
			"fill_height": true,
			"padding":     14,
			"gap":         8,
		},
		Children: []sdui.UINode{
			sdui.UINode{
				ID:   "tpl-title-" + tpl.ID,
				Kind: sdui.NodeText,
				Props: map[string]any{
					"text":      sdui.Bi(tpl.TitleZh, tpl.TitleEn),
					"size":      13,
					"weight":    "medium",
					"secondary": true,
				},
			},
			sdui.Row("tpl-meta-"+tpl.ID, 6, "start", "center",
				sdui.BadgeL("tpl-badge-"+tpl.ID, sdui.Bi(tpl.BadgeZh, tpl.BadgeEn), sdui.ToneNeutral),
				sdui.UINode{
					ID:   "tpl-spec-" + tpl.ID,
					Kind: sdui.NodeText,
					Props: map[string]any{
						"text":        specText,
						"size":        10.5,
						"mono":        true,
						"muted":       true,
						"single_line": true,
					},
				},
			),
			sdui.TextL("tpl-sum-"+tpl.ID, sdui.Bi(tpl.SummaryZh, tpl.SummaryEn), 11.5, "regular", true, ""),
			sdui.UINode{
				ID:    "tpl-in-" + tpl.ID,
				Kind:  sdui.NodeInset,
				Props: map[string]any{"variant": "quiet", "padding": 8, "gap": 4},
				Children: []sdui.UINode{
					sdui.TextL("tpl-pr-"+tpl.ID, sdui.Bi(promptZh, promptEn), 11, "regular", true, ""),
				},
			},
			sdui.UINode{
				ID:    "tpl-sp-" + tpl.ID,
				Kind:  sdui.NodeSpacer,
				Props: map[string]any{"grow": true},
			},
			sdui.Divider("tpl-div-" + tpl.ID),
			sdui.Row("tpl-act-"+tpl.ID, 6, "end", "center",
				sdui.UINode{
					ID:       "tpl-apply-" + tpl.ID,
					Kind:     sdui.NodeButton,
					ActionID: "apply_tpl:" + tpl.ID,
					Tone:     sdui.ToneNeutral,
					Props:    map[string]any{"label": sdui.Bi("套用编辑", "Customize"), "variant": "ghost"},
				},
				sdui.ButtonL("tpl-quick-"+tpl.ID, sdui.Bi("一键创建", "Create Now"), "subtle", "quick_create_tpl:"+tpl.ID),
			),
		},
	}
}

package main

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

var agentSelectValues = []string{"", "claude", "codex", "antigravity", "gemini"}

type tasksUISnapshot struct {
	activeTab  int // 0 = 任务列表, 1 = 执行记录, 2 = 模板与提示
	taskFilter int // 0 = 全部, 1 = 启用中, 2 = 已暂停, 3 = 异常
	histFilter int // 0 = 全部, 1 = 成功, 2 = 失败, 3 = 漏跑/跳过
	histTaskID string

	editorOpen    bool
	editingID     string
	draftKindIdx  int // 0 = cron, 1 = every, 2 = at
	draftName     string
	draftSchedule string
	draftRunAt    string
	draftTimezone string
	draftProject  string
	draftAgentIdx int
	draftAgentID  string
	draftPrompt   string
	formRev       int

	// Settings view UI state
	settingsTab         int
	draftDefaultAgent   string
	draftDefaultModel   string
	draftBulkAgent      string
	draftBulkModel      string
	confirmClearHistory bool
	lastTickSummary     string
	lastTickTone        sdui.Tone
	remoteTestSummary   string
	remoteTestTone      sdui.Tone
	importNonce         int

	cachedRepos  []string
	cachedAgents []sidecar.EnabledAgentSummary
}

type tasksUIState struct {
	mu sync.Mutex
	tasksUISnapshot
}

func defaultRunAtValue(now time.Time, tzName string) string {
	loc := loadLocationOrLocal(tzName)
	return now.In(loc).Add(time.Hour).Truncate(time.Minute).Format("2006-01-02 15:04")
}

func newTasksUIState() *tasksUIState {
	tz := defaultTimezone()
	return &tasksUIState{
		tasksUISnapshot: tasksUISnapshot{
			draftKindIdx:  0,
			draftSchedule: "0 9 * * 1-5",
			draftRunAt:    defaultRunAtValue(time.Now().UTC(), tz),
			draftTimezone: tz,
			formRev:       1,
		},
	}
}

func kindFromIdx(idx int) ScheduleKind {
	switch idx {
	case 1:
		return ScheduleEvery
	case 2:
		return ScheduleAt
	default:
		return ScheduleCron
	}
}

func idxFromKind(k ScheduleKind) int {
	switch k {
	case ScheduleEvery:
		return 1
	case ScheduleAt:
		return 2
	default:
		return 0
	}
}

func agentIdxFromName(name string) int {
	n := strings.ToLower(strings.TrimSpace(name))
	for i, v := range agentSelectValues {
		if v == n {
			return i
		}
	}
	return 0
}

func defaultSpecForKind(kind ScheduleKind) string {
	switch kind {
	case ScheduleEvery:
		return "30m"
	case ScheduleAt:
		return "+1h"
	default:
		return "0 9 * * 1-5"
	}
}

func (u *tasksUIState) snapshotDraftFromFormLocked(form map[string]any) {
	if form == nil {
		return
	}
	if v, ok := form["name"].(string); ok {
		u.draftName = v
	}
	if v, ok := form["schedule"].(string); ok {
		u.draftSchedule = v
	}
	if v, ok := form["run_at"].(string); ok && strings.TrimSpace(v) != "" {
		u.draftRunAt = v
	}
	if v, ok := form["timezone"].(string); ok {
		u.draftTimezone = v
	}
	if v, ok := form["project"].(string); ok {
		u.draftProject = v
	}
	if v, ok := form["prompt"].(string); ok {
		u.draftPrompt = v
	}
	if idx, ok := formInt(form, "kind_idx"); ok && idx >= 0 && idx <= 2 {
		u.draftKindIdx = idx
	}
	if idx, ok := formInt(form, "agent_idx"); ok && idx >= 0 {
		u.draftAgentIdx = idx
		ids, _, _ := buildSchedAgentOptions(u.cachedAgents, u.draftAgentID, true, "")
		if idx < len(ids) {
			u.draftAgentID = ids[idx]
		}
	}
}

func (u *tasksUIState) resetDraftWithConfigLocked(now time.Time, cfg schedulerConfig) {
	u.editingID = ""
	u.draftKindIdx = 0
	u.draftName = ""
	u.draftSchedule = defaultSpecForKind(ScheduleCron)
	tz := strings.TrimSpace(cfg.DefaultTimezone)
	if tz == "" {
		tz = defaultTimezone()
	}
	u.draftTimezone = tz
	u.draftRunAt = defaultRunAtValue(now, u.draftTimezone)
	if cfg.DefaultWorkspacePolicy == "active_project" && len(u.cachedRepos) > 0 {
		u.draftProject = u.cachedRepos[0]
	} else {
		u.draftProject = ""
	}
	u.draftAgentIdx = 0
	u.draftAgentID = ""
	u.draftPrompt = ""
	u.formRev++
}

func (u *tasksUIState) resetDraftLocked(now time.Time) {
	u.resetDraftWithConfigLocked(now, defaultSchedulerConfig())
}

func (u *tasksUIState) loadTemplateLocked(tpl taskTemplate, now time.Time) {
	u.editingID = ""
	u.editorOpen = true
	u.activeTab = 0
	u.draftKindIdx = idxFromKind(tpl.Kind)
	u.draftName = tpl.TitleZh
	if strings.TrimSpace(u.draftTimezone) == "" {
		u.draftTimezone = defaultTimezone()
	}
	if tpl.Kind == ScheduleAt {
		if ts, err := parseAtTime(tpl.ScheduleSpec, u.draftTimezone, now); err == nil {
			u.draftRunAt = ts.In(loadLocationOrLocal(u.draftTimezone)).Format("2006-01-02 15:04")
		} else {
			u.draftRunAt = defaultRunAtValue(now, u.draftTimezone)
		}
	} else {
		u.draftSchedule = tpl.ScheduleSpec
	}
	u.draftPrompt = tpl.PromptZh
	u.formRev++
}

func (u *tasksUIState) loadTaskForEditLocked(t ScheduledTask, now time.Time) {
	u.editingID = t.ID
	u.editorOpen = true
	u.activeTab = 0
	u.draftKindIdx = idxFromKind(t.Kind)
	u.draftName = t.Name
	if strings.TrimSpace(t.Timezone) != "" {
		u.draftTimezone = t.Timezone
	} else {
		u.draftTimezone = defaultTimezone()
	}
	switch t.Kind {
	case ScheduleEvery:
		u.draftSchedule = formatIntervalSpec(t.IntervalSeconds)
	case ScheduleAt:
		if t.RunAt != nil {
			loc := loadLocationOrLocal(u.draftTimezone)
			u.draftRunAt = t.RunAt.In(loc).Format("2006-01-02 15:04")
		} else {
			u.draftRunAt = defaultRunAtValue(now, u.draftTimezone)
		}
	default:
		u.draftSchedule = t.CronExpr
	}
	u.draftProject = t.Project
	u.draftAgentID = strings.TrimSpace(t.Agent)
	_, _, u.draftAgentIdx = buildSchedAgentOptions(u.cachedAgents, u.draftAgentID, true, "")
	u.draftPrompt = t.Prompt
	u.formRev++
}

func formInt(form map[string]any, key string) (int, bool) {
	if form == nil {
		return 0, false
	}
	v, ok := form[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case float32:
		return int(n), true
	default:
		return 0, false
	}
}

func inputWithRev(id, bindKey string, label, placeholder any, value string, rev int, multiline bool) sdui.UINode {
	props := map[string]any{
		"label":       label,
		"placeholder": placeholder,
		"value":       value,
		"value_rev":   rev,
	}
	if multiline {
		props["multiline"] = true
	}
	return sdui.UINode{
		ID:      id,
		Kind:    sdui.NodeInput,
		BindKey: bindKey,
		Props:   props,
	}
}

func renderTasksView(req sdui.ViewRequest, sched *taskScheduler, uiState *tasksUIState) *sdui.UIResponse {
	tasks := sched.ListTasks()
	history := sched.RecentHistory(80)
	cfg := sched.Config()
	now := sched.now().UTC()

	enabledCount := 0
	pausedCount := 0
	errorTaskCount := 0
	var nextDueTask *ScheduledTask
	for i := range tasks {
		t := &tasks[i]
		if t.Enabled {
			enabledCount++
			if t.NextRunAt != nil && (nextDueTask == nil || t.NextRunAt.Before(*nextDueTask.NextRunAt)) {
				nextDueTask = t
			}
		} else {
			pausedCount++
		}
		if strings.EqualFold(t.LastStatus, "error") {
			errorTaskCount++
		}
	}

	if req.Kind == "slot" || req.SlotID == sdui.SlotSidebarFooterWidgets {
		tone := sdui.ToneNeutral
		dotColor := ""
		lbl := sdui.Bi(fmt.Sprintf("定时任务 %d", enabledCount), fmt.Sprintf("Tasks %d", enabledCount))
		if cfg.GlobalPaused {
			tone = sdui.ToneWarning
			dotColor = "#F59E0B"
			lbl = sdui.Bi("定时已暂停", "Tasks Paused")
		} else if errorTaskCount > 0 {
			tone = sdui.ToneDanger
			dotColor = "#EF4444"
		} else if enabledCount > 0 {
			tone = sdui.ToneAccent
			dotColor = "#007AFF"
		}
		btn := sdui.UINode{
			ID:       "sched-footer-btn",
			Kind:     sdui.NodeButton,
			ActionID: "open_tasks_page",
			Tone:     tone,
			Props: map[string]any{
				"label":     lbl,
				"variant":   "capsule",
				"dot_color": dotColor,
				"tooltip":   sdui.Bi("点击打开定时任务工作台", "Open Scheduled Tasks workspace"),
			},
		}
		return &sdui.UIResponse{Root: &btn}
	}

	uiState.mu.Lock()
	snap := uiState.tasksUISnapshot
	repos := append([]string(nil), uiState.cachedRepos...)
	agents := append([]sidecar.EnabledAgentSummary(nil), uiState.cachedAgents...)
	uiState.mu.Unlock()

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

	// Build KPI values.
	activeCaption := sdui.Bi(
		fmt.Sprintf("已暂停 %d 个 · 异常 %d 个", pausedCount, errorTaskCount),
		fmt.Sprintf("%d paused · %d errored", pausedCount, errorTaskCount),
	)
	if len(tasks) == 0 {
		activeCaption = sdui.Bi("支持 Cron · 固定间隔 · 单次定时", "Cron · Every (>=5m) · At")
	}

	var nextVal any = sdui.Bi("暂无计划", "None")
	var nextCap any = sdui.Bi("创建或启用任务后自动排程", "Create or enable a task to schedule")
	nextTone := sdui.ToneNeutral
	if nextDueTask != nil && nextDueTask.NextRunAt != nil {
		tz := nextDueTask.Timezone
		if tz == "" {
			tz = defaultTimezone()
		}
		relZh, relEn := formatNextRunBi(nextDueTask.NextRunAt, now, tz)
		// Split concise headline + full caption.
		headZh, _, _ := strings.Cut(relZh, "（")
		headEn, _, _ := strings.Cut(relEn, " (")
		nextVal = sdui.Bi(headZh, headEn)
		nextCap = sdui.Bi(
			fmt.Sprintf("%s · %s", truncateText(nextDueTask.Name, 16), relZh),
			fmt.Sprintf("%s · %s", truncateText(nextDueTask.Name, 18), relEn),
		)
		nextTone = sdui.ToneAccent
	}

	totalRuns := len(history)
	healthVal := sdui.Bi("0 次", "0 runs")
	healthCap := sdui.Bi("任务触发后自动统计成功率", "Success rate tracked once runs execute")
	healthTone := sdui.ToneNeutral
	healthPct := float64(0)
	if totalRuns > 0 {
		rate := float64(okRuns) * 100 / float64(totalRuns)
		healthPct = rate
		healthVal = sdui.Bi(fmt.Sprintf("%d 次 · %.0f%%", totalRuns, rate), fmt.Sprintf("%d runs · %.0f%%", totalRuns, rate))
		healthCap = sdui.Bi(
			fmt.Sprintf("成功 %d · 失败 %d · 跳过 %d", okRuns, errRuns, skipRuns),
			fmt.Sprintf("%d ok · %d failed · %d skipped", okRuns, errRuns, skipRuns),
		)
		if errRuns > 0 {
			healthTone = sdui.ToneWarning
		} else {
			healthTone = sdui.ToneSuccess
		}
	}

	guardVal := sdui.Bi("守护中", "Watching")
	guardTone := sdui.ToneSuccess
	if cfg.GlobalPaused {
		guardVal = sdui.Bi("全局已暂停", "Paused")
		guardTone = sdui.ToneWarning
	} else if enabledCount == 0 {
		guardVal = sdui.Bi("待命中", "Standby")
		guardTone = sdui.ToneNeutral
	}
	sleepTextZh, sleepTextEn := "防休眠已开启", "Wake-lock ON"
	if !cfg.PreventSleep {
		sleepTextZh, sleepTextEn = "防休眠已关闭", "Wake-lock OFF"
	}
	graceMin := cfg.MissedGraceMinutes
	if graceMin <= 0 {
		graceMin = 10
	}
	guardCap := sdui.Bi(
		fmt.Sprintf("%d 分钟漏跑宽限 · %s", graceMin, sleepTextZh),
		fmt.Sprintf("%dm grace · %s", graceMin, sleepTextEn),
	)

	// Header action buttons.
	createBtnLbl := sdui.Bi("+ 新建定时任务", "+ New Task")
	createBtnVariant := "primary"
	if snap.editorOpen && snap.editingID == "" {
		createBtnLbl = sdui.Bi("收起新建表单", "Hide Form")
		createBtnVariant = "secondary"
	}

	children := []sdui.UINode{
		sdui.PageHeader(
			"sched-hdr",
			sdui.Bi("定时任务", "Scheduled Tasks"),
			sdui.Bi(
				"定时自动唤醒 Agent 执行代码巡检、测试、审计与日报，支持桌面直连与跨进程防重入锁",
				"Automatically dispatch Agent routines on Cron, fixed intervals (>=5m), or one-shot schedules",
			),
			sdui.ButtonL("sched-refresh-btn", sdui.Bi("刷新", "Refresh"), "secondary", "refresh"),
			sdui.ButtonL("sched-new-toggle-btn", createBtnLbl, createBtnVariant, "toggle_editor"),
		),
		sdui.Grid("sched-kpis", 4, 12,
			sdui.KpiL("sched-kpi-active", sdui.Bi("运行中任务", "Active Tasks"), fmt.Sprintf("%d / %d", enabledCount, len(tasks)), activeCaption, sdui.ToneAccent),
			sdui.KpiL("sched-kpi-next", sdui.Bi("下一次触发", "Next Trigger"), nextVal, nextCap, nextTone),
			kpiWithProgress("sched-kpi-health", sdui.Bi("执行健康度", "Execution Health"), healthVal, healthCap, healthPct, totalRuns > 0, healthTone),
			sdui.KpiL("sched-kpi-guard", sdui.Bi("调度引擎", "Scheduler Engine"), guardVal, guardCap, guardTone),
		),
	}

	// Collapsible / toggled Create & Edit Task Form Card.
	if snap.editorOpen {
		children = append(children, renderTaskEditorCard(snap, cfg, repos, agents))
	}

	// Primary Section Switcher (Tasks | Execution History | Templates & Guide).
	navSeg := sdui.UINode{
		ID:       "sched-main-tabs",
		Kind:     sdui.NodeSegmented,
		BindKey:  "active_tab",
		ActionID: "switch_tab",
		Props: map[string]any{
			"options": []any{
				sdui.Bi(fmt.Sprintf("任务列表 (%d)", len(tasks)), fmt.Sprintf("Tasks (%d)", len(tasks))),
				sdui.Bi(fmt.Sprintf("执行情况 (%d)", len(history)), fmt.Sprintf("Runs (%d)", len(history))),
				sdui.Bi(fmt.Sprintf("任务模板与提示 (%d)", len(builtinTaskTemplates)), fmt.Sprintf("Templates & Guide (%d)", len(builtinTaskTemplates))),
			},
			"selected":  snap.activeTab,
			"value_rev": snap.formRev,
		},
	}

	children = append(children, sdui.UINode{
		ID:    "sched-nav-bar",
		Kind:  sdui.NodeRow,
		Props: map[string]any{"gap": 10, "justify": "between", "align": "center", "wrap": true},
		Children: []sdui.UINode{
			navSeg,
			sdui.TextL(
				"sched-slash-tip",
				sdui.Bi("提示：对话中也可输入 /schedule every 30m <指令> 快速创建", "Tip: Use /schedule every 30m <prompt> in chat"),
				11.5,
				"regular",
				true,
				"",
			),
		},
	})

	switch snap.activeTab {
	case 1:
		children = append(children, renderHistorySection(tasks, history, snap, now)...)
	case 2:
		children = append(children, renderTemplatesAndGuideSection()...)
	default:
		children = append(children, renderTasksSection(tasks, snap, now)...)
	}

	root := sdui.Column("sched-root", 16, children...)
	return &sdui.UIResponse{Root: &root}
}

func kpiWithProgress(id string, label, value, caption any, progress float64, showBar bool, tone sdui.Tone) sdui.UINode {
	props := map[string]any{
		"label":   label,
		"value":   value,
		"caption": caption,
	}
	if showBar {
		props["progress"] = progress
	}
	return sdui.UINode{
		ID:    id,
		Kind:  sdui.NodeKpiMetric,
		Tone:  tone,
		Props: props,
	}
}

func filterPill(id string, label any, actionID string, active bool, tone sdui.Tone) sdui.UINode {
	return sdui.UINode{
		ID:       id,
		Kind:     sdui.NodeButton,
		ActionID: actionID,
		Tone:     tone,
		Props: map[string]any{
			"label":   label,
			"variant": "pill",
			"active":  active,
		},
	}
}

func statusLabelBi(status string) (zh, en string, tone sdui.Tone) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ok", "success":
		return "成功", "OK", sdui.ToneSuccess
	case "error", "failed":
		return "失败", "Failed", sdui.ToneDanger
	case "missed":
		return "漏跑跳过", "Missed", sdui.ToneWarning
	case "skipped_locked", "locked":
		return "锁冲突跳过", "Locked", sdui.ToneWarning
	default:
		if status == "" {
			return "未运行", "Idle", sdui.ToneNeutral
		}
		return status, status, sdui.ToneNeutral
	}
}

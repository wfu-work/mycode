package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

const (
	pluginID      = "mycode-live-tasks"
	popoverViewID = "popover:live_tasks"
	kvCollection  = "live_tasks"
	kvSettingsKey = "settings_v2"
)

type liveSessionsReader interface {
	ListLiveSessions(ctx context.Context) (*sidecar.LiveSessionsSnapshot, error)
}

type kvStore interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

type pluginConfig struct {
	// Tab 0: Top-Bar Capsule & Popover
	IdleDisplayMode   string `json:"idle_display_mode"`   // "zero_running" | "idle_text" | "hide"
	ShowSubagentCount bool   `json:"show_subagent_count"` // show "· N 子"
	ShowWaitingCount  bool   `json:"show_waiting_count"`  // show "· N 待审"
	PulseWhenRunning  bool   `json:"pulse_when_running"`  // breathing dot animation
	PopoverWidth      int    `json:"popover_width"`       // 380 | 448 | 540
	DefaultFilter     string `json:"default_filter"`      // "live" | "waiting" | "attention" | "all"

	// Tab 1: Session Cards & Sorting
	SortOrder                string `json:"sort_order"`                  // "priority" | "elapsed_desc" | "context_desc"
	ShowTelemetry            bool   `json:"show_telemetry"`              // speed (t/s) & context %
	ShowElapsed              bool   `json:"show_elapsed"`                // elapsed duration
	ShowStopButton           bool   `json:"show_stop_button"`            // quick Stop in popover/inspector cards
	ExpandSubagentsByDefault bool   `json:"expand_subagents_by_default"` // expand nested subagent tree
	RunningSubagentsOnly     bool   `json:"running_subagents_only"`      // only show running subagents in tree
	RecentFinishedLimit      int    `json:"recent_finished_limit"`       // 0..30

	// Tab 2: Health Thresholds & Alerts
	SlowRunThresholdMin int  `json:"slow_run_threshold_min"` // 0 | 5 | 10 | 20 | 30
	HighContextPct      int  `json:"high_context_pct"`       // 0 | 70 | 80 | 90
	HighlightWaitingRed bool `json:"highlight_waiting_red"`  // force danger red capsule + pin waiting first
}

func defaultPluginConfig() pluginConfig {
	return pluginConfig{
		IdleDisplayMode:          "zero_running",
		ShowSubagentCount:        true,
		ShowWaitingCount:         true,
		PulseWhenRunning:         true,
		PopoverWidth:             448,
		DefaultFilter:            "live",
		SortOrder:                "priority",
		ShowTelemetry:            true,
		ShowElapsed:              true,
		ShowStopButton:           true,
		ExpandSubagentsByDefault: true,
		RunningSubagentsOnly:     false,
		RecentFinishedLimit:      6,
		SlowRunThresholdMin:      10,
		HighContextPct:           80,
		HighlightWaitingRed:      true,
	}
}

func normalizePluginConfig(c pluginConfig) pluginConfig {
	switch strings.ToLower(strings.TrimSpace(c.IdleDisplayMode)) {
	case "zero_running", "idle_text", "hide":
		c.IdleDisplayMode = strings.ToLower(strings.TrimSpace(c.IdleDisplayMode))
	default:
		c.IdleDisplayMode = "zero_running"
	}
	switch c.PopoverWidth {
	case 380, 448, 540:
	default:
		if c.PopoverWidth <= 0 {
			c.PopoverWidth = 448
		} else if c.PopoverWidth < 360 {
			c.PopoverWidth = 380
		} else if c.PopoverWidth > 600 {
			c.PopoverWidth = 540
		}
	}
	switch strings.ToLower(strings.TrimSpace(c.DefaultFilter)) {
	case "live", "waiting", "attention", "all":
		c.DefaultFilter = strings.ToLower(strings.TrimSpace(c.DefaultFilter))
	default:
		c.DefaultFilter = "live"
	}
	switch strings.ToLower(strings.TrimSpace(c.SortOrder)) {
	case "priority", "elapsed_desc", "context_desc":
		c.SortOrder = strings.ToLower(strings.TrimSpace(c.SortOrder))
	default:
		c.SortOrder = "priority"
	}
	if c.RecentFinishedLimit < 0 {
		c.RecentFinishedLimit = 0
	}
	if c.RecentFinishedLimit > 30 {
		c.RecentFinishedLimit = 30
	}
	if c.SlowRunThresholdMin < 0 {
		c.SlowRunThresholdMin = 0
	}
	if c.SlowRunThresholdMin > 120 {
		c.SlowRunThresholdMin = 120
	}
	if c.HighContextPct < 0 {
		c.HighContextPct = 0
	}
	if c.HighContextPct > 100 {
		c.HighContextPct = 100
	}
	return c
}

type monitorState struct {
	mu           sync.Mutex
	cfg          pluginConfig
	filter       string // "" means follow cfg.DefaultFilter
	subOverrides map[string]bool
	settingsTab  int
	kv           kvStore
	kvLoaded     bool
}

func newMonitorState() *monitorState {
	return &monitorState{
		cfg:          defaultPluginConfig(),
		subOverrides: make(map[string]bool),
	}
}

func (st *monitorState) ensureLoaded(ctx context.Context) {
	st.mu.Lock()
	if st.kvLoaded || st.kv == nil {
		st.mu.Unlock()
		return
	}
	st.kvLoaded = true
	kv := st.kv
	st.mu.Unlock()

	raw, _, found, err := kv.KVGet(ctx, kvCollection, kvSettingsKey)
	if err != nil || !found || len(raw) == 0 {
		return
	}
	var loaded pluginConfig
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return
	}
	st.mu.Lock()
	st.cfg = normalizePluginConfig(loaded)
	st.mu.Unlock()
}

func (st *monitorState) updateConfig(mut func(*pluginConfig)) pluginConfig {
	st.mu.Lock()
	cfg := st.cfg
	if mut != nil {
		mut(&cfg)
	}
	cfg = normalizePluginConfig(cfg)
	st.cfg = cfg
	kv := st.kv
	raw, _ := json.Marshal(cfg)
	st.mu.Unlock()

	if kv != nil && len(raw) > 0 {
		cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = kv.KVPut(cctx, kvCollection, kvSettingsKey, raw, nil, 0)
	}
	return cfg
}

func (st *monitorState) applyConfig(raw map[string]any) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if raw == nil {
		return
	}
	if v, ok := parseBool(raw["hide_when_idle"]); ok {
		if v {
			st.cfg.IdleDisplayMode = "hide"
		} else if st.cfg.IdleDisplayMode == "hide" {
			st.cfg.IdleDisplayMode = "zero_running"
		}
	}
	if s, ok := raw["idle_display_mode"].(string); ok && strings.TrimSpace(s) != "" {
		st.cfg.IdleDisplayMode = s
	}
	if v, ok := parseBool(raw["expand_subagents_by_default"]); ok {
		st.cfg.ExpandSubagentsByDefault = v
	}
	if v, ok := parseInt(raw["recent_finished_limit"]); ok {
		st.cfg.RecentFinishedLimit = v
	}
	st.cfg = normalizePluginConfig(st.cfg)
}

func (st *monitorState) snapshot() (pluginConfig, string, map[string]bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	f := st.filter
	if f == "" {
		f = st.cfg.DefaultFilter
		if f == "" {
			f = "live"
		}
	}
	cp := make(map[string]bool, len(st.subOverrides))
	for k, v := range st.subOverrides {
		cp[k] = v
	}
	return st.cfg, f, cp
}

func (st *monitorState) setFilter(f string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	switch f {
	case "live", "waiting", "attention", "all":
		st.filter = f
	default:
		st.filter = "live"
	}
}

func (st *monitorState) toggleSubagents(threadID string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	cur := st.cfg.ExpandSubagentsByDefault
	if v, ok := st.subOverrides[threadID]; ok {
		cur = v
	}
	st.subOverrides[threadID] = !cur
}

func parseBool(raw any) (bool, bool) {
	switch v := raw.(type) {
	case bool:
		return v, true
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		return b, err == nil
	default:
		return false, false
	}
}

func parseInt(raw any) (int, bool) {
	switch v := raw.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case json.Number:
		i, err := v.Int64()
		return int(i), err == nil
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(v))
		return i, err == nil
	default:
		return 0, false
	}
}

func bi(zh, en string) sdui.LocalizedText {
	return sdui.LocalizedText{"zh-Hans": zh, "en": en}
}

func buildServerWithKV(in io.Reader, out io.Writer, reader liveSessionsReader, kv kvStore) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	if reader == nil {
		reader = srv.Host()
	}
	state := newMonitorState()
	if kv != nil {
		state.kv = kv
	}

	srv.OnInit(func(_ context.Context, init sidecar.InitParams) error {
		state.applyConfig(init.Config)
		state.mu.Lock()
		if state.kv == nil && reader == srv.Host() {
			state.kv = srv.Host()
		}
		state.mu.Unlock()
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

	loadSnapshot := func(ctx context.Context) *sidecar.LiveSessionsSnapshot {
		snap, err := reader.ListLiveSessions(ctx)
		if err != nil || snap == nil {
			return &sidecar.LiveSessionsSnapshot{}
		}
		return snap
	}

	srv.Handle("live_tasks.snapshot", func(ctx context.Context, _ json.RawMessage) (any, error) {
		state.ensureLoaded(ctx)
		return loadSnapshot(ctx), nil
	})

	srv.HandleUI(
		func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			state.ensureLoaded(ctx)
			snap := loadSnapshot(ctx)
			return renderView(req, snap, state), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			state.ensureLoaded(ctx)
			if isSettingsEvent(ev) {
				snap := loadSnapshot(ctx)
				return handleSettingsEvent(ev, snap, state), nil
			}
			action := strings.TrimSpace(ev.ActionID)
			switch {
			case action == "toggle_popover":
				snap := loadSnapshot(ctx)
				cfg, _, _ := state.snapshot()
				w := cfg.PopoverWidth
				if w < 360 {
					w = 448
				}
				return &sdui.UIResponse{
					OpenPopover: &sdui.PopoverTarget{
						PluginID: pluginID,
						ViewID:   popoverViewID,
						Title:    popoverTitle(snap),
						Width:    w,
					},
				}, nil

			case action == "open_monitor_page":
				return &sdui.UIResponse{
					ClosePopover: true,
					OpenPluginTab: &sdui.PluginTabTarget{
						PluginID: pluginID,
						Route:    "monitor",
					},
				}, nil

			case strings.HasPrefix(action, "filter:"):
				state.setFilter(strings.TrimPrefix(action, "filter:"))
				snap := loadSnapshot(ctx)
				root := renderForEvent(ev.ViewID, snap, state)
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "toggle_sub:"):
				tid := strings.TrimPrefix(action, "toggle_sub:")
				state.toggleSubagents(tid)
				snap := loadSnapshot(ctx)
				root := renderForEvent(ev.ViewID, snap, state)
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "open_thread:"):
				tid := strings.TrimSpace(strings.TrimPrefix(action, "open_thread:"))
				return &sdui.UIResponse{
					OpenThreadID: tid,
					ClosePopover: strings.HasPrefix(ev.ViewID, "popover:"),
				}, nil

			case strings.HasPrefix(action, "stop_thread:"):
				tid := strings.TrimSpace(strings.TrimPrefix(action, "stop_thread:"))
				snap := loadSnapshot(ctx)
				root := renderForEvent(ev.ViewID, snap, state)
				return &sdui.UIResponse{
					Root:         &root,
					StopThreadID: tid,
					Toast: &sdui.ToastMessage{
						Text:     "已请求停止该会话任务",
						TextI18n: bi("已停止该会话任务", "Task stop requested"),
						Tone:     sdui.ToneWarning,
					},
				}, nil

			case action == "refresh":
				snap := loadSnapshot(ctx)
				if strings.HasPrefix(ev.ViewID, "slot:") {
					cfg, _, _ := state.snapshot()
					root := renderTopBarSlot(snap, cfg)
					return &sdui.UIResponse{Root: &root}, nil
				}
				root := renderForEvent(ev.ViewID, snap, state)
				return &sdui.UIResponse{
					Root: &root,
					Toast: &sdui.ToastMessage{
						Text:     "已刷新实时运行会话",
						TextI18n: bi("已刷新实时运行会话", "Refreshed live sessions"),
						Tone:     sdui.ToneSuccess,
					},
				}, nil
			}
			return &sdui.UIResponse{}, nil
		},
	)
	return srv
}

func buildServer(in io.Reader, out io.Writer, reader liveSessionsReader) *sidecar.Server {
	return buildServerWithKV(in, out, reader, nil)
}

func renderForEvent(viewID string, snap *sidecar.LiveSessionsSnapshot, state *monitorState) sdui.UINode {
	if strings.HasPrefix(viewID, "page:") {
		return renderMonitorPage(snap, state)
	}
	return renderMonitorPanel(snap, state, strings.HasPrefix(viewID, "inspector:"))
}

func renderView(req sdui.ViewRequest, snap *sidecar.LiveSessionsSnapshot, state *monitorState) *sdui.UIResponse {
	cfg, _, _ := state.snapshot()
	if req.Kind == "settings" || strings.HasPrefix(req.ViewID, "settings:") {
		return renderSettingsView(snap, state)
	}
	if req.Kind == "slot" || req.SlotID == sdui.SlotTopBarRightActions {
		root := renderTopBarSlot(snap, cfg)
		return &sdui.UIResponse{Root: &root}
	}
	if req.Kind == "popover" {
		root := renderMonitorPanel(snap, state, false)
		return &sdui.UIResponse{Root: &root}
	}
	if req.Kind == "inspector" {
		root := renderMonitorPanel(snap, state, true)
		return &sdui.UIResponse{Root: &root}
	}
	root := renderMonitorPage(snap, state)
	return &sdui.UIResponse{Root: &root}
}

func popoverTitle(_ *sidecar.LiveSessionsSnapshot) string {
	return "实时运行会话"
}

func attentionCount(sessions []sidecar.LiveSessionSummary) int {
	count := 0
	for _, s := range sessions {
		if needsAttention(s) {
			count++
		}
	}
	return count
}

func needsAttention(s sidecar.LiveSessionSummary) bool {
	return s.ReviewState == "waiting" || s.ReviewState == "failed" || s.ReviewState == "review"
}

func attentionPill(id string, snap *sidecar.LiveSessionsSnapshot, filter string) sdui.UINode {
	count := attentionCount(snap.Sessions)
	pill := sdui.PillButton(id, "", "filter:attention", filter == "attention", sdui.ToneAccent)
	pill.Props["label"] = bi(fmt.Sprintf("需要我处理 (%d)", count), fmt.Sprintf("Needs my attention (%d)", count))
	return pill
}

func topBarCapsulePreviewText(snap *sidecar.LiveSessionsSnapshot, cfg pluginConfig) (zhLabel, enLabel string, hidden bool) {
	if snap == nil {
		snap = &sidecar.LiveSessionsSnapshot{}
	}
	running := snap.RunningThreads
	waiting := snap.WaitingThreads
	subRunning := snap.RunningSubagents

	if running == 0 && waiting == 0 && subRunning == 0 {
		if n := attentionCount(snap.Sessions); n > 0 {
			return fmt.Sprintf("%d 待处理", n), fmt.Sprintf("%d need attention", n), false
		}
		switch cfg.IdleDisplayMode {
		case "hide":
			return "（空闲自动隐藏）", "(Hidden when idle)", true
		case "idle_text":
			return "空闲", "Idle", false
		default:
			return "0 运行", "0 running", false
		}
	}

	dispSub := subRunning
	if !cfg.ShowSubagentCount {
		dispSub = 0
	}
	dispWait := waiting
	if !cfg.ShowWaitingCount {
		dispWait = 0
	}

	switch {
	case running > 0 && dispSub > 0 && dispWait > 0:
		return fmt.Sprintf("%d 运行 · %d 子 · %d 待审", running, dispSub, dispWait),
			fmt.Sprintf("%d running · %d sub · %d wait", running, dispSub, dispWait), false
	case running > 0 && dispSub > 0:
		return fmt.Sprintf("%d 运行 · %d 子", running, dispSub),
			fmt.Sprintf("%d running · %d sub", running, dispSub), false
	case running > 0 && dispWait > 0:
		return fmt.Sprintf("%d 运行 · %d 待审批", running, dispWait),
			fmt.Sprintf("%d running · %d waiting", running, dispWait), false
	case running > 0:
		return fmt.Sprintf("%d 运行", running),
			fmt.Sprintf("%d running", running), false
	case waiting > 0:
		return fmt.Sprintf("%d 待审批", waiting),
			fmt.Sprintf("%d waiting", waiting), false
	default:
		return fmt.Sprintf("%d 子运行", subRunning),
			fmt.Sprintf("%d sub running", subRunning), false
	}
}

func renderTopBarSlot(snap *sidecar.LiveSessionsSnapshot, cfg pluginConfig) sdui.UINode {
	if snap == nil {
		snap = &sidecar.LiveSessionsSnapshot{}
	}
	running := snap.RunningThreads
	waiting := snap.WaitingThreads
	subRunning := snap.RunningSubagents

	zhLabel, enLabel, hidden := topBarCapsulePreviewText(snap, cfg)
	if running == 0 && waiting == 0 && subRunning == 0 {
		if attentionCount(snap.Sessions) > 0 {
			return sdui.CapsuleButtonL("lt-topbar-cap", bi(zhLabel, enLabel), "toggle_popover", sdui.ToneWarning, bi("查看需要我处理的任务", "View tasks needing attention"), sdui.ToneWarning)
		}
		if hidden {
			return sdui.UINode{
				ID:    "lt-topbar-hidden",
				Kind:  sdui.NodeSpacer,
				Props: map[string]any{"size": 0, "hidden": true},
			}
		}
		btn := sdui.CapsuleButtonL(
			"lt-topbar-cap",
			bi(zhLabel, enLabel),
			"toggle_popover",
			sdui.ToneNeutral,
			bi("当前全部会话空闲，点击查看最近任务", "All sessions idle — click to inspect recent tasks"),
			sdui.ToneNeutral,
		)
		btn.Props["metric_key"] = sdui.MetricKeyRunningCount
		btn.Props["dot_pulse"] = false
		return btn
	}

	dotTone := sdui.ToneWarning
	textTone := sdui.ToneWarning
	if waiting > 0 && (cfg.HighlightWaitingRed || running == 0) {
		dotTone = sdui.ToneDanger
		textTone = sdui.ToneDanger
	}

	tipZH := fmt.Sprintf("全局任务监控：%d 主会话运行中 · %d 子代理运行中 · %d 等待审批（点击查看详情）", running, subRunning, waiting)
	tipEN := fmt.Sprintf("Live Tasks: %d running · %d subagents · %d waiting approval (click to inspect)", running, subRunning, waiting)

	btn := sdui.CapsuleButtonL(
		"lt-topbar-cap",
		bi(zhLabel, enLabel),
		"toggle_popover",
		dotTone,
		bi(tipZH, tipEN),
		textTone,
	)
	btn.Props["metric_key"] = sdui.MetricKeyRunningCount
	btn.Props["dot_pulse"] = cfg.PulseWhenRunning && (running > 0 || subRunning > 0)
	return btn
}

func renderMonitorPanel(snap *sidecar.LiveSessionsSnapshot, state *monitorState, inspector bool) sdui.UINode {
	if snap == nil {
		snap = &sidecar.LiveSessionsSnapshot{}
	}
	cfg, filter, subOverrides := state.snapshot()

	// Top summary line matching the reference popover header strip.
	summaryZH := fmt.Sprintf("%d 运行中 · %d 子代理", snap.RunningThreads, snap.RunningSubagents)
	summaryEN := fmt.Sprintf("%d running · %d subagents", snap.RunningThreads, snap.RunningSubagents)
	if snap.RunningThreads == 0 && snap.WaitingThreads == 0 {
		summaryZH = "当前空闲 · 0 运行中"
		summaryEN = "Idle · 0 running"
	} else if snap.WaitingThreads > 0 {
		summaryZH += fmt.Sprintf(" · %d 待审批", snap.WaitingThreads)
		summaryEN += fmt.Sprintf(" · %d waiting", snap.WaitingThreads)
	}

	hdrLeft := sdui.TextL("lt-summary", bi(summaryZH, summaryEN), 12, "medium", true, sdui.ToneNeutral)
	hdrLeft.Props["single_line"] = true
	hdrLeft.Props["grow"] = true

	var actions []sdui.UINode
	actions = append(actions, sdui.ButtonL("lt-refresh", bi("刷新", "Refresh"), "ghost", "refresh"))
	if !inspector {
		actions = append(actions, sdui.ButtonL("lt-fullscreen", bi("全屏", "Expand"), "ghost", "open_monitor_page"))
	}
	hdrRight := sdui.Row("lt-hdr-actions", 4, "", "center", actions...)
	hdrRight.Props["fit_content"] = true
	topRow := sdui.Row("lt-hdr-row", 8, "between", "center", hdrLeft, hdrRight)

	liveCount := snap.RunningThreads + snap.WaitingThreads
	allCount := countAllVisible(snap.Sessions, cfg.RecentFinishedLimit)

	// Filter pill row: 运行中 | 待审批 | 需要我处理 | 全部
	filterPills := []sdui.UINode{
		sdui.PillButton("lt-f-live", fmt.Sprintf("运行中 (%d)", liveCount), "filter:live", filter == "live", sdui.ToneWarning),
		sdui.PillButton("lt-f-wait", fmt.Sprintf("待审批 (%d)", snap.WaitingThreads), "filter:waiting", filter == "waiting", sdui.ToneDanger),
		attentionPill("lt-f-attention", snap, filter),
		sdui.PillButton("lt-f-all", fmt.Sprintf("全部 (%d)", allCount), "filter:all", filter == "all", sdui.ToneAccent),
	}
	filterRow := sdui.Row("lt-filter-row", 5, "", "center", filterPills...)
	filterRow.Props["wrap"] = true

	visible := visibleSessions(snap.Sessions, filter, cfg)

	var body sdui.UINode
	if len(visible) == 0 {
		body = renderEmptyFilteredState(filter, len(snap.Sessions))
	} else {
		cards := make([]sdui.UINode, 0, len(visible))
		for _, sess := range visible {
			cards = append(cards, renderSessionCard(sess, cfg, subOverrides, true))
		}
		body = sdui.Column("lt-session-list", 8, cards...)
	}

	return sdui.Column("lt-panel-root", 10, topRow, filterRow, body)
}

func renderMonitorPage(snap *sidecar.LiveSessionsSnapshot, state *monitorState) sdui.UINode {
	if snap == nil {
		snap = &sidecar.LiveSessionsSnapshot{}
	}
	cfg, filter, subOverrides := state.snapshot()

	kpis := sdui.Grid("lt-page-kpis", 4, 10,
		sdui.KpiL("lt-kpi-run", bi("运行中主会话", "Running Sessions"), strconv.Itoa(snap.RunningThreads), bi("当前并行执行中", "Active parallel runs"), toneIfPos(snap.RunningThreads, sdui.ToneWarning)),
		sdui.KpiL("lt-kpi-sub", bi("运行中子代理", "Active Subagents"), strconv.Itoa(snap.RunningSubagents), bi(fmt.Sprintf("总计 %d 个子代理", snap.TotalSubagents), fmt.Sprintf("%d total subagents", snap.TotalSubagents)), toneIfPos(snap.RunningSubagents, sdui.ToneAccent)),
		sdui.KpiL("lt-kpi-wait", bi("等待审批", "Waiting Approval"), strconv.Itoa(snap.WaitingThreads), bi("需人工确认后继续", "Needs user approval"), toneIfPos(snap.WaitingThreads, sdui.ToneDanger)),
		sdui.KpiL("lt-kpi-total", bi("工作区会话总数", "Total Sessions"), strconv.Itoa(len(snap.Sessions)), bi("跨全部项目聚合", "Across all projects"), sdui.ToneNeutral),
	)

	liveCount := snap.RunningThreads + snap.WaitingThreads
	allCount := countAllVisible(snap.Sessions, cfg.RecentFinishedLimit)

	filterRow := sdui.Row("lt-page-filters", 6, "between", "center",
		func() sdui.UINode {
			r := sdui.Row("lt-page-f-pills", 6, "", "center",
				sdui.PillButton("lt-pf-live", fmt.Sprintf("运行中 (%d)", liveCount), "filter:live", filter == "live", sdui.ToneWarning),
				sdui.PillButton("lt-pf-wait", fmt.Sprintf("待审批 (%d)", snap.WaitingThreads), "filter:waiting", filter == "waiting", sdui.ToneDanger),
				attentionPill("lt-pf-attention", snap, filter),
				sdui.PillButton("lt-pf-all", fmt.Sprintf("全部 (%d)", allCount), "filter:all", filter == "all", sdui.ToneAccent),
			)
			r.Props["fit_content"] = true
			r.Props["wrap"] = true
			return r
		}(),
		sdui.ButtonL("lt-page-refresh", bi("刷新", "Refresh"), "secondary", "refresh"),
	)

	visible := visibleSessions(snap.Sessions, filter, cfg)
	var listNode sdui.UINode
	if len(visible) == 0 {
		listNode = renderEmptyFilteredState(filter, len(snap.Sessions))
	} else {
		cards := make([]sdui.UINode, 0, len(visible))
		for _, sess := range visible {
			cards = append(cards, renderSessionCard(sess, cfg, subOverrides, false))
		}
		listNode = sdui.Column("lt-page-list", 10, cards...)
	}

	return sdui.Column("lt-page-root", 14, kpis, filterRow, listNode)
}

func renderEmptyFilteredState(filter string, totalSessions int) sdui.UINode {
	switch filter {
	case "attention":
		return sdui.TextL("lt-none-attention", bi("暂无待办，可在任务概览中跟踪会话", "No pending items. Track a session in Task Overview."), 12, "regular", false, sdui.ToneNeutral)
	case "waiting":
		return sdui.EmptyState(
			"lt-empty-wait",
			bi("当前无待审批任务", "No tasks awaiting approval"),
			bi("所有运行中的会话均已放行，暂无需要人工确认的操作。", "No sessions are currently blocked on approval."),
			sdui.ButtonL("lt-empty-to-all", bi("查看全部会话", "Show all sessions"), "secondary", "filter:all"),
		)
	case "live":
		var actions []sdui.UINode
		if totalSessions > 0 {
			actions = append(actions, sdui.ButtonL("lt-empty-show-all", bi("查看最近会话", "View recent sessions"), "secondary", "filter:all"))
		}
		return sdui.EmptyState(
			"lt-empty-live",
			bi("当前无运行中会话", "No running sessions"),
			bi("当有任意 Agent 或子代理在后台执行时，此处将实时汇总状态、速率与嵌套子代理树。", "Start any agent session to monitor live activity, subagents, and throughput here."),
			actions...,
		)
	default:
		return sdui.EmptyState(
			"lt-empty-all",
			bi("暂无会话记录", "No sessions yet"),
			bi("新建对话并发送消息后，此处将展示所有项目的会话与任务状态。", "Start a conversation to see workspace sessions here."),
			sdui.ButtonL("lt-empty-all-refresh", bi("刷新", "Refresh"), "secondary", "refresh"),
		)
	}
}

func isSlowSession(sess sidecar.LiveSessionSummary, cfg pluginConfig) bool {
	if cfg.SlowRunThresholdMin <= 0 {
		return false
	}
	if sess.Status != "running" && sess.Status != "waiting" {
		return false
	}
	return sess.ElapsedSec >= int64(cfg.SlowRunThresholdMin)*60
}

func isHighContextSession(sess sidecar.LiveSessionSummary, cfg pluginConfig) bool {
	if cfg.HighContextPct <= 0 {
		return false
	}
	return sess.ContextPct >= cfg.HighContextPct
}

func visibleSessions(all []sidecar.LiveSessionSummary, filter string, cfg pluginConfig) []sidecar.LiveSessionSummary {
	list := filterSessions(all, filter, cfg.RecentFinishedLimit)
	if filter != "attention" {
		return sortSessions(list, cfg)
	}
	priority := map[string]int{"waiting": 0, "failed": 1, "review": 2}
	sort.SliceStable(list, func(i, j int) bool { return priority[list[i].ReviewState] < priority[list[j].ReviewState] })
	return list
}

func sortSessions(in []sidecar.LiveSessionSummary, cfg pluginConfig) []sidecar.LiveSessionSummary {
	if len(in) <= 1 {
		return in
	}
	out := append([]sidecar.LiveSessionSummary(nil), in...)
	rankStatus := func(s sidecar.LiveSessionSummary) int {
		if s.Status == "waiting" || s.PendingApprovals > 0 {
			if cfg.HighlightWaitingRed {
				return 0
			}
			return 1
		}
		if s.Status == "running" {
			return 1
		}
		return 2
	}
	sort.SliceStable(out, func(i, j int) bool {
		switch cfg.SortOrder {
		case "elapsed_desc":
			if out[i].ElapsedSec != out[j].ElapsedSec {
				return out[i].ElapsedSec > out[j].ElapsedSec
			}
			return rankStatus(out[i]) < rankStatus(out[j])
		case "context_desc":
			if out[i].ContextPct != out[j].ContextPct {
				return out[i].ContextPct > out[j].ContextPct
			}
			return rankStatus(out[i]) < rankStatus(out[j])
		default: // "priority"
			ri, rj := rankStatus(out[i]), rankStatus(out[j])
			if ri != rj {
				return ri < rj
			}
			return false
		}
	})
	return out
}

func renderSessionCard(sess sidecar.LiveSessionSummary, cfg pluginConfig, subOverrides map[string]bool, compactCard bool) sdui.UINode {
	idPrefix := "lt-s-" + sanitizeID(sess.ThreadID)

	// Row 1 (strictly single-line): status dot + clickable title + optional "当前" / slow alert badge | elapsed + Stop
	dotTone := sdui.ToneNeutral
	switch sess.Status {
	case "running":
		dotTone = sdui.ToneWarning
	case "waiting":
		dotTone = sdui.ToneDanger
	}
	titleBtn := sdui.ButtonL(idPrefix+"-open", firstNonEmpty(sess.Title, sess.ThreadID), "inline", "open_thread:"+sess.ThreadID)
	titleBtn.Props["dot_tone"] = string(dotTone)

	titleNodes := []sdui.UINode{titleBtn}
	if sess.IsActive {
		titleNodes = append(titleNodes, sdui.BadgeL(idPrefix+"-cur", bi("当前", "Current"), sdui.ToneAccent))
	}
	switch sess.ReviewState {
	case "failed":
		titleNodes = append(titleNodes, sdui.BadgeL(idPrefix+"-failed", bi("失败或中断", "Failed or interrupted"), sdui.ToneDanger))
	case "review":
		titleNodes = append(titleNodes, sdui.BadgeL(idPrefix+"-review", bi("待验收", "Review"), sdui.ToneAccent))
	case "waiting":
		titleNodes = append(titleNodes, sdui.BadgeL(idPrefix+"-waiting", bi("等待处理", "Waiting"), sdui.ToneWarning))
	}
	slowAlert := isSlowSession(sess, cfg)
	if slowAlert {
		slowTone := sdui.ToneWarning
		if cfg.SlowRunThresholdMin > 0 && sess.ElapsedSec >= int64(cfg.SlowRunThresholdMin)*120 {
			slowTone = sdui.ToneDanger
		}
		titleNodes = append(titleNodes, sdui.BadgeL(idPrefix+"-slow", bi("超时风险", "Slow"), slowTone))
	}
	hdrLeft := sdui.Row(idPrefix+"-hl", 5, "", "center", titleNodes...)
	hdrLeft.Props["grow"] = true

	var hdrRightNodes []sdui.UINode
	if cfg.ShowElapsed && (sess.ElapsedSec > 0 || sess.Status == "running" || sess.Status == "waiting") {
		elTone := sdui.ToneNeutral
		elMuted := true
		if slowAlert {
			elTone = sdui.ToneWarning
			elMuted = false
		}
		elTxt := sdui.TextL(idPrefix+"-elapsed", formatElapsed(sess.ElapsedSec), 11.5, "regular", elMuted, elTone)
		elTxt.Props["mono"] = true
		elTxt.Props["single_line"] = true
		elTxt.Props["no_shrink"] = true
		hdrRightNodes = append(hdrRightNodes, elTxt)
	}
	showStop := (!compactCard || cfg.ShowStopButton) && (sess.Status == "running" || sess.Status == "waiting")
	if showStop {
		stopBtn := sdui.ButtonL(idPrefix+"-stop", bi("停止", "Stop"), "danger_compact", "stop_thread:"+sess.ThreadID)
		stopBtn.Props["tooltip"] = bi("立即停止该会话正在执行的任务", "Stop this running session immediately")
		hdrRightNodes = append(hdrRightNodes, stopBtn)
	}
	hdrRight := sdui.Row(idPrefix+"-hr", 4, "", "center", hdrRightNodes...)
	hdrRight.Props["fit_content"] = true

	row1 := sdui.Row(idPrefix+"-r1", 8, "between", "center", hdrLeft, hdrRight)
	cardChildren := []sdui.UINode{row1}

	// Row 2: Live activity line (`[主] 执行命令 · ...` / `推理中 · ...` / `等待子代理 · ...`)
	actLabel := activityPrefix(sess.ActivityKind)
	actLine := actLabel
	if summary := strings.TrimSpace(sess.ActivitySummary); summary != "" {
		if actLabel != "" {
			actLine = actLabel + " · " + summary
		} else {
			actLine = summary
		}
	}
	if actLine != "" {
		mainBadgeTone := sdui.ToneNeutral
		if sess.Status == "running" {
			mainBadgeTone = sdui.ToneAccent
		} else if sess.Status == "waiting" {
			mainBadgeTone = sdui.ToneDanger
		}
		actTxt := sdui.Text(idPrefix+"-act", actLine, 12, sess.Status == "ready")
		actTxt.Props["single_line"] = true
		actTxt.Props["grow"] = true
		actRow := sdui.Row(idPrefix+"-r2", 6, "", "center",
			sdui.BadgeL(idPrefix+"-main-tag", bi("主", "Main"), mainBadgeTone),
			actTxt,
		)
		cardChildren = append(cardChildren, actRow)
	}

	// Row 3: Telemetry & project (`acme/api-server · 23.7 t/s · 31%`) + high-context alert badge + collapsible subagent toggle
	var metaParts []string
	if sess.RepoName != "" {
		metaParts = append(metaParts, sess.RepoName)
	}
	highCtx := isHighContextSession(sess, cfg)
	if cfg.ShowTelemetry {
		if sess.TokensPerSec > 0 {
			metaParts = append(metaParts, fmt.Sprintf("%.1f t/s", sess.TokensPerSec))
		}
		if sess.ContextPct > 0 && !highCtx {
			metaParts = append(metaParts, fmt.Sprintf("%d%%", sess.ContextPct))
		}
		if sess.TokensPerSec <= 0 && sess.ContextPct <= 0 && sess.ModelLabel != "" {
			metaParts = append(metaParts, sess.ModelLabel)
		}
	} else if sess.ModelLabel != "" {
		metaParts = append(metaParts, sess.ModelLabel)
	}

	expanded := cfg.ExpandSubagentsByDefault
	if v, ok := subOverrides[sess.ThreadID]; ok {
		expanded = v
	}

	if len(metaParts) > 0 || highCtx || len(sess.Subagents) > 0 {
		var leftNodes []sdui.UINode
		if len(metaParts) > 0 {
			leftMeta := sdui.Text(idPrefix+"-meta", strings.Join(metaParts, " · "), 11, true)
			leftMeta.Props["mono"] = true
			leftMeta.Props["single_line"] = true
			leftNodes = append(leftNodes, leftMeta)
		}
		if highCtx {
			ctxTone := sdui.ToneWarning
			if sess.ContextPct >= 90 {
				ctxTone = sdui.ToneDanger
			}
			leftNodes = append(leftNodes, sdui.BadgeL(idPrefix+"-high-ctx", bi(fmt.Sprintf("上下文 %d%%", sess.ContextPct), fmt.Sprintf("Ctx %d%%", sess.ContextPct)), ctxTone))
		}
		var leftWrap sdui.UINode
		if len(leftNodes) > 0 {
			leftWrap = sdui.Row(idPrefix+"-meta-wrap", 6, "", "center", leftNodes...)
			leftWrap.Props["grow"] = true
		} else {
			leftWrap = sdui.UINode{ID: idPrefix + "-meta-sp", Kind: sdui.NodeSpacer}
		}

		var r3Children []sdui.UINode
		r3Children = append(r3Children, leftWrap)
		if len(sess.Subagents) > 0 {
			runningSub := 0
			for _, sub := range sess.Subagents {
				if sub.Status == "running" {
					runningSub++
				}
			}
			arrow := "›"
			if expanded {
				arrow = "∨"
			}
			var subLbl string
			subTone := sdui.ToneNeutral
			if runningSub > 0 {
				subLbl = fmt.Sprintf("子代理 %d/%d %s", runningSub, len(sess.Subagents), arrow)
				subTone = sdui.ToneAccent
			} else {
				subLbl = fmt.Sprintf("子代理 (%d) %s", len(sess.Subagents), arrow)
			}
			r3Children = append(r3Children, sdui.PillButton(idPrefix+"-sub-toggle", subLbl, "toggle_sub:"+sess.ThreadID, expanded && runningSub > 0, subTone))
		}
		cardChildren = append(cardChildren, sdui.Row(idPrefix+"-r3", 8, "between", "center", r3Children...))
	}

	// Row 4+: Nested subagent rows when expanded (optionally filtered to running-only).
	if expanded && len(sess.Subagents) > 0 {
		dispSubs := sess.Subagents
		if cfg.RunningSubagentsOnly {
			var activeOnly []sidecar.LiveSubagentSummary
			for _, sub := range sess.Subagents {
				if sub.Status == "running" {
					activeOnly = append(activeOnly, sub)
				}
			}
			if len(activeOnly) > 0 {
				dispSubs = activeOnly
			}
		}
		subRows := make([]sdui.UINode, 0, len(dispSubs))
		for _, sub := range dispSubs {
			subID := fmt.Sprintf("%s-sub-%d", idPrefix, sub.Index)
			tagTone := sdui.ToneNeutral
			switch sub.Status {
			case "running":
				tagTone = sdui.ToneDanger
			case "done":
				tagTone = sdui.ToneSuccess
			case "error":
				tagTone = sdui.ToneDanger
			}
			subBadge := sdui.Badge(subID+"-idx", fmt.Sprintf("子%d", sub.Index), tagTone)
			subDesc := sub.Label
			if sub.Detail != "" {
				subDesc += " · " + sub.Detail
			}
			subRightTxt := sub.Meta
			if subRightTxt == "" && sub.Status == "running" && sub.ElapsedSec > 0 {
				subRightTxt = formatElapsed(sub.ElapsedSec)
			}
			if subRightTxt == "" {
				switch sub.Status {
				case "running":
					subRightTxt = "运行中"
				case "error":
					subRightTxt = "失败"
				default:
					subRightTxt = "完成"
				}
			}
			subTxt := sdui.Text(subID+"-txt", subDesc, 11.5, sub.Status != "running")
			subTxt.Props["single_line"] = true
			subTxt.Props["grow"] = true
			subLeft := sdui.Row(subID+"-l", 6, "", "center", subBadge, subTxt)
			subLeft.Props["grow"] = true

			subRight := sdui.Text(subID+"-m", subRightTxt, 11, true)
			subRight.Props["mono"] = true
			subRight.Props["single_line"] = true
			subRight.Props["no_shrink"] = true
			subRows = append(subRows, sdui.Row(subID+"-row", 8, "between", "center", subLeft, subRight))
		}
		inset := sdui.Inset(idPrefix+"-subs-inset", subRows...)
		inset.Props["padding"] = 8
		inset.Props["gap"] = 5
		cardChildren = append(cardChildren, inset)
	}

	card := sdui.Card(idPrefix+"-card", "", "", cardChildren...)
	card.Props["padding"] = 10
	card.Props["gap"] = 6
	return card
}

func countAllVisible(sessions []sidecar.LiveSessionSummary, recentLimit int) int {
	n := 0
	finished := 0
	for _, s := range sessions {
		if s.Status == "running" || s.Status == "waiting" {
			n++
			continue
		}
		if finished < recentLimit {
			n++
			finished++
		}
	}
	return n
}

func filterSessions(sessions []sidecar.LiveSessionSummary, filter string, recentLimit int) []sidecar.LiveSessionSummary {
	var out []sidecar.LiveSessionSummary
	finished := 0
	for _, s := range sessions {
		switch filter {
		case "attention":
			if needsAttention(s) {
				out = append(out, s)
			}
		case "waiting":
			if s.Status == "waiting" || s.PendingApprovals > 0 {
				out = append(out, s)
			}
		case "live":
			if s.Status == "running" || s.Status == "waiting" {
				out = append(out, s)
			}
		default: // "all"
			if s.Status == "running" || s.Status == "waiting" {
				out = append(out, s)
			} else if finished < recentLimit {
				out = append(out, s)
				finished++
			}
		}
	}
	return out
}

func activityPrefix(kind string) string {
	switch kind {
	case "command":
		return "执行命令"
	case "reasoning":
		return "推理中"
	case "subagent":
		return "等待子代理"
	case "waiting_approval":
		return "等待审批"
	case "tool":
		return "调用工具"
	case "streaming":
		return "输出中"
	default:
		return ""
	}
}

func formatElapsed(sec int64) string {
	if sec < 0 {
		sec = 0
	}
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	if sec < 3600 {
		return fmt.Sprintf("%dm %02ds", sec/60, sec%60)
	}
	hours := sec / 3600
	mins := (sec % 3600) / 60
	return fmt.Sprintf("%dh %dm", hours, mins)
}

func toneIfPos(n int, tone sdui.Tone) sdui.Tone {
	if n > 0 {
		return tone
	}
	return sdui.ToneNeutral
}

func truncateRunes(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return strings.TrimSpace(string(r[:maxLen-1])) + "…"
}

func sanitizeID(s string) string {
	if s == "" {
		return "x"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, nil)
	if err := srv.Serve(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "mycode-live-tasks: %v\n", err)
		os.Exit(1)
	}
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sessionlog"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

const (
	pluginID      = "mycode-step-usage"
	popoverViewID = "popover:steps"
)

type sessionReader interface {
	SessionInfo(ctx context.Context, threadID string) (*sidecar.SessionSnapshot, error)
}

type threadViewPref struct {
	activeTab int    // 0 = 按步查看, 1 = 总汇总
	filter    string // "all" | "slow_ttft" | "low_cache" | "compact" | "main" | "subagent"
}

type stepViewPrefs struct {
	mu       sync.Mutex
	byThread map[string]threadViewPref
}

func newStepViewPrefs() *stepViewPrefs {
	return &stepViewPrefs{byThread: make(map[string]threadViewPref)}
}

func prefsKey(threadID, contextID string) string {
	return firstNonEmpty(threadID, contextID, "_default")
}

func (p *stepViewPrefs) snapshot(key string) (tab int, filter string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	ent := p.byThread[key]
	if ent.filter == "" {
		ent.filter = "all"
	}
	return ent.activeTab, ent.filter
}

func (p *stepViewPrefs) setTab(key string, tab int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if tab < 0 || tab > 1 {
		tab = 0
	}
	if len(p.byThread) >= 64 {
		if _, exists := p.byThread[key]; !exists {
			clear(p.byThread)
		}
	}
	ent := p.byThread[key]
	if ent.filter == "" {
		ent.filter = "all"
	}
	ent.activeTab = tab
	p.byThread[key] = ent
}

func (p *stepViewPrefs) setFilter(key string, f string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.byThread) >= 64 {
		if _, exists := p.byThread[key]; !exists {
			clear(p.byThread)
		}
	}
	ent := p.byThread[key]
	switch f {
	case "all", "slow_ttft", "low_cache", "compact", "main", "subagent":
		ent.filter = f
	default:
		ent.filter = "all"
	}
	p.byThread[key] = ent
}

func buildServer(in io.Reader, out io.Writer, home string, reader sessionReader) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	if reader == nil {
		reader = srv.Host()
	}
	collector := newStepCollector(home)
	prefs := newStepViewPrefs()

	loadReport := func(ctx context.Context, threadID string) StepReport {
		snap, err := reader.SessionInfo(ctx, threadID)
		if err != nil || snap == nil {
			return StepReport{}
		}
		return collector.Collect(ctx, snap)
	}

	srv.Handle("step_usage.report", func(ctx context.Context, params json.RawMessage) (any, error) {
		var req struct {
			ThreadID string `json:"thread_id,omitempty"`
		}
		if len(params) > 0 {
			_ = json.Unmarshal(params, &req)
		}
		return loadReport(ctx, req.ThreadID), nil
	})

	srv.HandleUI(
		func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			rep := loadReport(ctx, req.ContextID)
			return renderView(req, rep, prefs), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			action := strings.TrimSpace(ev.ActionID)
			switch {
			case action == "toggle_steps_popover":
				rep := loadReport(ctx, ev.ContextID)
				title := "调用明细"
				if rep.HasSession && rep.Title != "" {
					title = fmt.Sprintf("当前窗口 (%s)", truncateRunes(rep.Title, 28))
				}
				return &sdui.UIResponse{
					OpenPopover: &sdui.PopoverTarget{
						PluginID: pluginID,
						ViewID:   popoverViewID,
						Title:    title,
						Width:    608,
					},
				}, nil

			case action == "switch_tab":
				rep := loadReport(ctx, ev.ContextID)
				key := prefsKey(rep.ThreadID, ev.ContextID)
				if raw, ok := ev.FormValues["su-tab"]; ok {
					switch v := raw.(type) {
					case float64:
						prefs.setTab(key, int(v))
					case int:
						prefs.setTab(key, v)
					}
				}
				root := renderPanelRoot(rep, prefs, key, strings.HasPrefix(ev.ViewID, "inspector:"))
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "filter:"):
				rep := loadReport(ctx, ev.ContextID)
				key := prefsKey(rep.ThreadID, ev.ContextID)
				prefs.setFilter(key, strings.TrimPrefix(action, "filter:"))
				root := renderPanelRoot(rep, prefs, key, strings.HasPrefix(ev.ViewID, "inspector:"))
				return &sdui.UIResponse{Root: &root}, nil

			case action == "refresh":
				rep := loadReport(ctx, ev.ContextID)
				if strings.HasPrefix(ev.ViewID, "slot:") {
					root := renderTopBarSlot(rep)
					return &sdui.UIResponse{Root: &root}, nil
				}
				key := prefsKey(rep.ThreadID, ev.ContextID)
				root := renderPanelRoot(rep, prefs, key, strings.HasPrefix(ev.ViewID, "inspector:"))
				return &sdui.UIResponse{
					Root: &root,
					Toast: &sdui.ToastMessage{
						Text: "已刷新每步 Token 调用记录",
						Tone: sdui.ToneSuccess,
					},
				}, nil
			}
			return &sdui.UIResponse{}, nil
		},
	)
	return srv
}

func renderView(req sdui.ViewRequest, rep StepReport, prefs *stepViewPrefs) *sdui.UIResponse {
	if req.Kind == "slot" || req.SlotID == sdui.SlotTopBarRightActions {
		root := renderTopBarSlot(rep)
		return &sdui.UIResponse{Root: &root}
	}
	key := prefsKey(rep.ThreadID, req.ContextID)
	if req.Kind == "inspector" {
		root := renderPanelRoot(rep, prefs, key, true)
		return &sdui.UIResponse{Root: &root}
	}
	if req.Kind == "popover" {
		root := renderPanelRoot(rep, prefs, key, false)
		return &sdui.UIResponse{Root: &root}
	}
	root := renderPageRoot(rep, prefs, key)
	return &sdui.UIResponse{Root: &root}
}

// renderTopBarSlot renders the sleek segmented status strip item modeled on
// antigravity-usage-monitor: `● 6 运行 · 5 子  33.6 t/s | 5.7s`.
func renderTopBarSlot(rep StepReport) sdui.UINode {
	if !rep.HasSession {
		return sdui.CapsuleButton(
			"su-topbar-cap",
			"调用明细",
			"toggle_steps_popover",
			"",
			"点击查看当前会话每步 Token 使用记录、速度与首字耗时",
			sdui.ToneNeutral,
		)
	}

	var parts []string
	var segs []any
	isRunning := rep.RunningThreads > 0 || rep.Status == "running"
	if isRunning {
		runCount := max(1, rep.RunningThreads)
		runTxt := fmt.Sprintf("%d 运行", runCount)
		if rep.RunningSubs > 0 {
			runTxt = fmt.Sprintf("%d 运行 · %d 子", runCount, rep.RunningSubs)
		}
		parts = append(parts, runTxt)
		segs = append(segs, map[string]any{
			"text":       runTxt,
			"metric_key": sdui.MetricKeyRunningCount,
			"dot_color":  "#F59E0B",
			"dot_pulse":  true,
			"primary":    true,
		})
	}
	if rep.LatestTPS > 0 {
		tpsTxt := rep.latestSpeedText()
		parts = append(parts, tpsTxt)
		tpsTone := string(sdui.ToneSuccess)
		if rep.Summary.LatestTPSEstimated {
			tpsTone = string(sdui.ToneNeutral)
		} else if rep.LatestTPS < 25 {
			tpsTone = string(sdui.ToneDanger)
		} else if rep.LatestTPS < 60 {
			tpsTone = string(sdui.ToneWarning)
		}
		segs = append(segs, map[string]any{
			"text":       tpsTxt,
			"metric_key": sdui.MetricKeyStepSpeed,
			"tone":       tpsTone,
			"divider":    false,
		})
	}
	if rep.LatestTTFTMs > 0 {
		ttftTxt := rep.latestTTFTText()
		parts = append(parts, ttftTxt)
		seg := map[string]any{
			"text":       ttftTxt,
			"metric_key": sdui.MetricKeyStepTTFT,
			"divider":    len(segs) > 0,
		}
		if rep.Summary.LatestTTFTEstimated {
			seg["muted"] = true
		} else if rep.LatestTTFTMs >= 20000 {
			seg["tone"] = string(sdui.ToneDanger)
		} else if rep.LatestTTFTMs >= 12000 {
			seg["tone"] = string(sdui.ToneWarning)
		} else {
			seg["muted"] = true
		}
		segs = append(segs, seg)
	}
	if len(parts) == 0 {
		if rep.Summary.StepCount > 0 {
			stepTxt := fmt.Sprintf("%d 步", rep.Summary.StepCount)
			costTxt := formatUSD(rep.Summary.TotalCostUSD)
			parts = append(parts, stepTxt, costTxt)
			segs = append(segs,
				map[string]any{"text": stepTxt, "primary": true},
				map[string]any{"text": costTxt, "muted": true, "divider": true},
			)
		} else {
			parts = append(parts, "调用明细")
		}
	}

	var tips []string
	tips = append(tips, fmt.Sprintf("每步调用明细 (%d 步)", rep.Summary.StepCount))
	if mLbl := formatModelWithEffort(firstNonEmpty(rep.DisplayModel, rep.Model), rep.Effort); mLbl != "" && mLbl != "—" {
		tips = append(tips, "模型: "+mLbl)
	}
	if rep.LatestTPS > 0 || rep.LatestTTFTMs > 0 {
		tips = append(tips, fmt.Sprintf("最新步: %s · 首字 %s", rep.latestSpeedText(), rep.latestTTFTText()))
	}
	if rep.Summary.StepCount > 0 {
		tips = append(tips, fmt.Sprintf("均速 %s · 缓存 %s · 累计 %s",
			formatTPS(rep.Summary.AvgTPS),
			formatPercent(rep.Summary.CacheHitPct),
			formatUSD(rep.Summary.TotalCostUSD),
		))
	}
	if rep.SourceQuality != "" {
		tips = append(tips, "口径: "+rep.SourceQuality)
	}

	btn := sdui.CapsuleButton(
		"su-topbar-cap",
		strings.Join(parts, " · "),
		"toggle_steps_popover",
		"",
		strings.Join(tips, "\n"),
		sdui.ToneNeutral,
	)
	if len(segs) > 0 {
		btn.Props["segments"] = segs
		fallbackLabel := "调用明细"
		if rep.Summary.StepCount > 0 {
			fallbackLabel = fmt.Sprintf("%d 步 · %s", rep.Summary.StepCount, formatUSD(rep.Summary.TotalCostUSD))
		}
		btn.Props["fallback_label"] = fallbackLabel
	}
	return btn
}

func renderPanelRoot(rep StepReport, prefs *stepViewPrefs, prefKey string, compact bool) sdui.UINode {
	tab, filter := prefs.snapshot(prefKey)

	if !rep.HasSession {
		return sdui.EmptyState(
			"su-empty",
			"暂无活跃会话记录",
			"在任意对话中发起请求后，此处将按步记录每次模型调用的速度、首字耗时、上下文/思考/正文、缓存命中率与费用。",
			sdui.Button("su-empty-refresh", "刷新", "secondary", "refresh"),
		)
	}

	statusLbl := "就绪"
	statusTone := sdui.ToneSuccess
	if rep.Status == "running" {
		statusLbl = "生成中"
		statusTone = sdui.ToneWarning
	} else if rep.Status == "waiting" {
		statusLbl = "等待审批"
		statusTone = sdui.ToneWarning
	}
	statusPill := sdui.StatusPill("su-status-pill", statusLbl, statusTone)
	if rep.Status == "running" {
		statusPill.Props["spinning"] = true
	}

	metaLeft := sdui.Row("su-meta-l", 6, "", "center",
		sdui.Badge("su-provider", strings.ToUpper(firstNonEmpty(rep.Provider, "AGENT")), sdui.ToneNeutral),
		sdui.Text("su-model", formatModelWithEffort(firstNonEmpty(rep.DisplayModel, rep.Model), rep.Effort), 11.5, true),
	)
	metaLeft.Props["fit_content"] = true

	metaRight := sdui.Row("su-meta-r", 6, "", "center",
		statusPill,
		sdui.Button("su-refresh", "刷新", "ghost", "refresh"),
	)
	metaRight.Props["fit_content"] = true

	topStrip := sdui.Row("su-top-strip", 8, "between", "center", metaLeft, metaRight)

	// Sub-tab switcher matching antigravity-usage-monitor: `按步查看 (14)` | `总汇总`.
	tabs := sdui.Segmented(
		"su-tab-seg",
		"su-tab",
		[]any{fmt.Sprintf("按步查看 (%d)", len(rep.Steps)), "总汇总"},
		tab,
		"switch_tab",
	)
	tabs.Props["stretch"] = true

	var body sdui.UINode
	if tab == 1 {
		body = renderSummaryTab(rep)
	} else {
		body = renderStepsTab(rep, filter, compact)
	}

	footer := sdui.Text("su-source-note", "口径: "+firstNonEmpty(rep.SourceQuality, "实时会话"), 11, true)
	if rep.hasEstimates() {
		footer.Props["text"] = timingLegend
	}
	return sdui.Column("su-popover-root", 9, topStrip, tabs, body, footer)
}

func filterSteps(steps []StepRecord, filter string) []StepRecord {
	if filter == "" || filter == "all" {
		return steps
	}
	out := make([]StepRecord, 0, len(steps))
	for _, st := range steps {
		switch filter {
		case "slow_ttft":
			if !st.EstimatedTTFT && st.TTFTMs >= 10000 {
				out = append(out, st)
			}
		case "low_cache":
			if st.ContextUsed > 0 && st.CachePct < 60 {
				out = append(out, st)
			}
		case "compact":
			if st.IsCompact {
				out = append(out, st)
			}
		case "main":
			if st.AgentRole != "subagent" {
				out = append(out, st)
			}
		case "subagent":
			if st.AgentRole == "subagent" {
				out = append(out, st)
			}
		default:
			out = append(out, st)
		}
	}
	return out
}

func renderStepsTab(rep StepReport, filter string, compact bool) sdui.UINode {
	if len(rep.Steps) == 0 {
		return sdui.EmptyState(
			"su-steps-empty",
			"暂无每步调用记录",
			"完成至少一次模型请求后，将按倒序展示每一步的 t/s、首字、上下文/思考/正文、缓存命中率与费用。",
		)
	}

	// Quick filter chips.
	chips := []sdui.UINode{
		sdui.PillButton("su-f-all", fmt.Sprintf("全部 (%d)", rep.Summary.StepCount), "filter:all", filter == "all", sdui.ToneAccent),
	}
	if rep.Summary.SlowTTFTCount > 0 || filter == "slow_ttft" {
		chips = append(chips, sdui.PillButton("su-f-slow", fmt.Sprintf("慢首字 %d", rep.Summary.SlowTTFTCount), "filter:slow_ttft", filter == "slow_ttft", sdui.ToneWarning))
	}
	if rep.Summary.LowCacheCount > 0 || filter == "low_cache" {
		chips = append(chips, sdui.PillButton("su-f-cache", fmt.Sprintf("低缓存 %d", rep.Summary.LowCacheCount), "filter:low_cache", filter == "low_cache", sdui.ToneDanger))
	}
	if rep.Summary.CompactCount > 0 || filter == "compact" {
		chips = append(chips, sdui.PillButton("su-f-compact", fmt.Sprintf("压缩 %d", rep.Summary.CompactCount), "filter:compact", filter == "compact", sdui.ToneWarning))
	}
	if rep.Summary.SubStepCount > 0 || filter == "subagent" || filter == "main" {
		chips = append(chips,
			sdui.PillButton("su-f-main", fmt.Sprintf("主 %d", rep.Summary.MainStepCount), "filter:main", filter == "main", sdui.ToneAccent),
			sdui.PillButton("su-f-sub", fmt.Sprintf("子 %d", rep.Summary.SubStepCount), "filter:subagent", filter == "subagent", sdui.ToneAccent),
		)
	}
	filterRow := sdui.Row("su-filter-row", 5, "", "center", chips...)
	filterRow.Props["wrap"] = true

	visible := filterSteps(rep.Steps, filter)
	if len(visible) == 0 {
		return sdui.Column("su-steps-col", 8, filterRow, sdui.EmptyState("su-filter-empty", "当前筛选无匹配步骤", "切换为「全部」可查看完整调用明细。"))
	}

	cols := []string{"步骤", "模型", "速度", "首字", "上下文 / 思考 / 正文", "缓存", "费用"}
	weights := []float64{0.56, 1.76, 0.96, 0.62, 1.78, 0.72, 0.76}
	aligns := []string{"start", "start", "right", "right", "right", "right", "right"}
	if compact {
		cols = []string{"步", "速度", "首字", "上下文/输出", "缓存"}
		weights = []float64{0.52, 1.02, 0.68, 1.48, 0.78}
		aligns = []string{"start", "right", "right", "right", "right"}
	}

	// Reverse chronological order (newest step #N at top, matching antigravity-usage-monitor).
	rows := make([]any, 0, len(visible))
	for i := len(visible) - 1; i >= 0; i-- {
		st := visible[i]
		stepLbl := fmt.Sprintf("#%d", st.StepNumber)
		if st.AgentRole == "subagent" {
			stepLbl += "·" + firstNonEmpty(st.AgentLabel, "子")
		}
		if st.IsCompact {
			stepLbl += "·压"
		}

		ttftTone := sdui.ToneNeutral
		if !st.EstimatedTTFT && st.TTFTMs >= 20000 {
			ttftTone = sdui.ToneDanger
		} else if !st.EstimatedTTFT && st.TTFTMs >= 12000 {
			ttftTone = sdui.ToneWarning
		}

		// 4-tier cache hit color coding matching screenshot (green >=85%, blue >=75%, orange >=40%, red <40%).
		cacheTone := sdui.ToneNeutral
		if st.ContextUsed > 0 {
			switch {
			case st.CachePct >= 85:
				cacheTone = sdui.ToneSuccess
			case st.CachePct >= 75:
				cacheTone = sdui.ToneAccent
			case st.CachePct >= 40:
				cacheTone = sdui.ToneWarning
			default:
				cacheTone = sdui.ToneDanger
			}
		}

		ctxCombo := fmt.Sprintf("%s / %s / %s",
			formatCompactTokens(st.ContextUsed),
			formatCompactTokens(st.ThinkingTokens),
			formatCompactTokens(st.OutputTokens),
		)

		rowTip := buildStepTooltip(st)
		ttftCell := map[string]any{"text": formatDurationSec(st.TTFTMs), "mono": true, "tone": string(ttftTone), "tooltip": rowTip}

		if compact {
			shortCombo := fmt.Sprintf("%s/%s", formatCompactTokens(st.ContextUsed), formatCompactTokens(st.OutputTokens+st.ThinkingTokens))
			rows = append(rows, []any{
				map[string]any{"text": stepLbl, "mono": true, "muted": true, "tooltip": rowTip},
				stepTPSCell(st, rowTip),
				ttftCell,
				map[string]any{"text": shortCombo, "mono": true, "tooltip": rowTip},
				map[string]any{"text": formatPercent(st.CachePct), "mono": true, "tone": string(cacheTone), "tooltip": rowTip},
			})
			continue
		}

		modelText := formatModelWithEffort(firstNonEmpty(st.DisplayModel, st.Model, st.ShortModel), st.Effort)
		rows = append(rows, []any{
			map[string]any{"text": stepLbl, "mono": true, "muted": true, "tooltip": rowTip},
			map[string]any{"text": modelText, "mono": false, "tooltip": rowTip},
			stepTPSCell(st, rowTip),
			ttftCell,
			map[string]any{"text": ctxCombo, "mono": true, "tooltip": rowTip},
			map[string]any{"text": formatPercent(st.CachePct), "mono": true, "tone": string(cacheTone), "tooltip": rowTip},
			map[string]any{"text": formatUSD(st.CostUSD), "mono": true, "weight": "medium", "tooltip": rowTip},
		})
	}

	tbl := sdui.UINode{
		ID:   "su-steps-table",
		Kind: sdui.NodeDataTable,
		Props: map[string]any{
			"columns":        cols,
			"rows":           rows,
			"column_weights": weights,
			"column_aligns":  aligns,
			"compact":        true,
		},
	}

	return sdui.Column("su-steps-col", 7, filterRow, sdui.Scroll("su-steps-scroll", 380, 4, tbl))
}

func formatStreamDuration(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return formatDurationSec(ms)
}

func markEstimate(value string, estimated bool) string {
	if estimated && value != "—" && value != "" {
		return "≈" + value
	}
	return value
}

func (r StepReport) hasEstimates() bool {
	return r.Summary.EstimatedTPSCount > 0 || r.Summary.EstimatedTTFTCount > 0
}

func (r StepReport) latestSpeedText() string {
	return markEstimate(formatTPS(r.LatestTPS), r.Summary.LatestTPSEstimated)
}

func (r StepReport) latestTTFTText() string {
	return markEstimate(formatDurationSec(r.LatestTTFTMs), r.Summary.LatestTTFTEstimated)
}

func isShortOutputSample(st StepRecord) bool {
	windowMs := st.StreamingMs
	if windowMs <= 0 {
		windowMs = st.DurationMs
	}
	return windowMs >= sessionlog.MinStreamingTPSWindowMs &&
		st.ThinkingTokens+st.OutputTokens < sessionlog.MinStreamingTPSOutputTokens
}

func stepTPSCell(st StepRecord, rowTip string) map[string]any {
	if st.TokensPerSec <= 0 {
		if st.BufferedBurst {
			label := "缓冲"
			if isShortOutputSample(st) {
				label = "短输出"
			}
			return map[string]any{"text": label, "mono": false, "muted": true, "tooltip": rowTip}
		}
		return map[string]any{"text": "—", "mono": true, "muted": true, "tooltip": rowTip}
	}
	return map[string]any{"text": formatTPS(st.TokensPerSec), "mono": true, "weight": "medium", "tooltip": rowTip}
}

func buildStepTooltip(st StepRecord) string {
	var lines []string
	disp := firstNonEmpty(st.DisplayModel, formatDisplayModel(st.Model), st.ShortModel)
	if effLbl := formatEffortLabel(st.Effort); effLbl != "" {
		lines = append(lines, fmt.Sprintf("步骤 #%d · %s（推理等级：%s）", st.StepNumber, disp, effLbl))
	} else {
		lines = append(lines, fmt.Sprintf("步骤 #%d · %s", st.StepNumber, disp))
	}
	if raw := strings.TrimSpace(st.Model); raw != "" && !strings.EqualFold(raw, disp) {
		lines = append(lines, "原始模型: "+raw)
	}
	lines = append(lines, fmt.Sprintf("上下文: %s（新增 %s + 缓存 %s · 命中 %s）",
		formatCompactTokens(st.ContextUsed),
		formatCompactTokens(st.InputTokens),
		formatCompactTokens(st.CachedTokens),
		formatPercent(st.CachePct),
	))
	if st.BufferedBurst {
		reason := "缓冲返回，不计入流式速率"
		if isShortOutputSample(st) {
			reason = "短输出样本，不计入流式速率"
		}
		lines = append(lines, fmt.Sprintf("输出: 思考 %s + 正文 %s（%s）",
			formatCompactTokens(st.ThinkingTokens),
			formatCompactTokens(st.OutputTokens),
			reason,
		))
	} else {
		lines = append(lines, fmt.Sprintf("输出: 思考 %s + 正文 %s（速度 %s）",
			formatCompactTokens(st.ThinkingTokens),
			formatCompactTokens(st.OutputTokens),
			markEstimate(formatTPS(st.TokensPerSec), st.EstimatedTPS),
		))
	}
	if st.TTFTMs > 0 || st.StreamingMs > 0 || st.DurationMs > 0 {
		if st.StreamingMs > 0 {
			lines = append(lines, fmt.Sprintf("耗时: 首字 %s · 流式 %s · 总耗时 %s",
				markEstimate(formatDurationSec(st.TTFTMs), st.EstimatedTTFT),
				formatStreamDuration(st.StreamingMs),
				formatDurationSec(st.DurationMs),
			))
		} else {
			lines = append(lines, fmt.Sprintf("耗时: 首字 %s · 总耗时 %s", markEstimate(formatDurationSec(st.TTFTMs), st.EstimatedTTFT), formatDurationSec(st.DurationMs)))
		}
	}
	lines = append(lines, fmt.Sprintf("估算费用: %s", formatUSD(st.CostUSD)))
	if st.RetryCount > 0 {
		lines = append(lines, fmt.Sprintf("重试次数: %d", st.RetryCount))
	}
	if st.SourceTag != "" {
		lines = append(lines, "来源: "+st.SourceTag)
	}
	return strings.Join(lines, "\n")
}

func renderSummaryTab(rep StepReport) sdui.UINode {
	sum := rep.Summary
	cacheTone := sdui.ToneSuccess
	if sum.CacheHitPct < 40 {
		cacheTone = sdui.ToneDanger
	} else if sum.CacheHitPct < 75 {
		cacheTone = sdui.ToneWarning
	}

	avgTPSSub := fmt.Sprintf("共 %d 步 · 最新 %s", sum.StepCount, rep.latestSpeedText())
	if sum.ValidTPSStepCount < sum.StepCount {
		avgTPSSub = fmt.Sprintf("有效 %d/%d 步（加权）· 最新 %s", sum.ValidTPSStepCount, sum.StepCount, rep.latestSpeedText())
	}
	avgTTFTSub := fmt.Sprintf("最新 %s · 慢首字 %d 步", rep.latestTTFTText(), sum.SlowTTFTCount)
	if sum.ValidTTFTStepCount < sum.StepCount {
		avgTTFTSub = fmt.Sprintf("有效 %d/%d 步 · 最新 %s", sum.ValidTTFTStepCount, sum.StepCount, rep.latestTTFTText())
	}
	kpis := sdui.Grid("su-sum-kpis", 2, 8,
		sdui.KpiMetric("su-kpi-tps", "平均输出速度", formatTPS(sum.AvgTPS), avgTPSSub, sdui.ToneAccent),
		sdui.KpiMetric("su-kpi-ttft", "平均首字耗时", formatDurationSec(sum.AvgTTFTMs), avgTTFTSub, sdui.ToneNeutral),
		sdui.KpiMetric("su-kpi-cache", "总缓存命中率", formatPercent(sum.CacheHitPct), "约省 "+formatUSD(sum.CacheSavingsUSD), cacheTone),
		sdui.KpiMetric("su-kpi-cost", "会话估算费用", formatUSD(sum.TotalCostUSD), "峰值上下文 "+formatCompactTokens(sum.PeakContext), sdui.ToneNeutral),
	)

	totalTok := sum.TotalCached + sum.TotalInput + sum.TotalThinking + sum.TotalOutput
	var segs []sdui.StackedBarSegment
	if sum.TotalCached > 0 {
		segs = append(segs, sdui.StackedBarSegment{Label: "缓存命中", Value: float64(sum.TotalCached), Color: "#34D399", Tooltip: "缓存命中: " + formatCompactTokens(sum.TotalCached)})
	}
	if sum.TotalInput > 0 {
		segs = append(segs, sdui.StackedBarSegment{Label: "新增输入", Value: float64(sum.TotalInput), Color: "#60A5FA", Tooltip: "新增输入: " + formatCompactTokens(sum.TotalInput)})
	}
	if sum.TotalThinking > 0 {
		segs = append(segs, sdui.StackedBarSegment{Label: "思考 Token", Value: float64(sum.TotalThinking), Color: "#C084FC", Tooltip: "思考过程: " + formatCompactTokens(sum.TotalThinking)})
	}
	if sum.TotalOutput > 0 {
		segs = append(segs, sdui.StackedBarSegment{Label: "正文输出", Value: float64(sum.TotalOutput), Color: "#F59E0B", Tooltip: "正文输出: " + formatCompactTokens(sum.TotalOutput)})
	}

	breakdownCard := sdui.Card("su-sum-tokens", "累计 Token 分布", fmt.Sprintf("全步累计 %s tokens", formatCompactTokens(totalTok)),
		sdui.StackedBar("su-sum-bar", float64(max(1, totalTok)), 8, segs),
		sdui.KeyValueRowDetailed("su-kv-cache", "缓存命中", formatCompactTokens(sum.TotalCached), "#34D399", "", false, true, true, sdui.ToneSuccess),
		sdui.KeyValueRowDetailed("su-kv-in", "新增输入", formatCompactTokens(sum.TotalInput), "#60A5FA", "", false, true, true, sdui.ToneNeutral),
		sdui.KeyValueRowDetailed("su-kv-think", "思考过程", formatCompactTokens(sum.TotalThinking), "#C084FC", "", false, true, true, sdui.ToneAccent),
		sdui.KeyValueRowDetailed("su-kv-out", "正文回复", formatCompactTokens(sum.TotalOutput), "#F59E0B", "", false, true, true, sdui.ToneNeutral),
	)

	children := []sdui.UINode{kpis, breakdownCard}
	if len(sum.ByModel) > 0 {
		mRows := make([]any, 0, len(sum.ByModel))
		for _, m := range sum.ByModel {
			mRows = append(mRows, []any{
				map[string]any{"text": firstNonEmpty(m.DisplayModel, m.ShortModel), "mono": false, "weight": "medium"},
				map[string]any{"text": fmt.Sprintf("%d", m.StepCount), "mono": true},
				map[string]any{"text": formatTPS(m.AvgTPS), "mono": true},
				map[string]any{"text": formatDurationSec(m.AvgTTFTMs), "mono": true},
				map[string]any{"text": formatPercent(m.CacheHitPct), "mono": true},
				map[string]any{"text": formatUSD(m.TotalCostUSD), "mono": true, "weight": "medium"},
			})
		}
		mTbl := sdui.UINode{
			ID:   "su-model-table",
			Kind: sdui.NodeDataTable,
			Props: map[string]any{
				"columns":        []string{"模型", "步数", "均速", "均首字", "缓存", "费用"},
				"rows":           mRows,
				"column_weights": []float64{1.75, 0.52, 0.95, 0.72, 0.72, 0.84},
				"column_aligns":  []string{"start", "right", "right", "right", "right", "right"},
				"compact":        true,
			},
		}
		children = append(children, sdui.Card("su-model-card", "按模型汇总", "按累计费用降序排列", mTbl))
	}

	return sdui.Column("su-sum-section", 10, children...)
}

func renderPageRoot(rep StepReport, prefs *stepViewPrefs, prefKey string) sdui.UINode {
	_, filter := prefs.snapshot(prefKey)
	subtitle := sdui.Bi("按倒序追踪每次模型调用的速度、首字耗时、上下文压缩与费用明细", "Track per-step t/s, TTFT, cache efficiency, and cost in reverse chronological order")
	if rep.hasEstimates() {
		subtitle = timingLegend
	}
	hdr := sdui.PageHeader(
		"su-page-hdr",
		sdui.Bi("Token 每步调用明细监控", "Per-Step Token & Latency Monitor"),
		subtitle,
		sdui.ButtonL("su-page-refresh", sdui.Bi("刷新数据", "Refresh"), "secondary", "refresh"),
	)
	if !rep.HasSession {
		return sdui.Column("su-page-root", 16, hdr, sdui.EmptyState("su-page-empty", sdui.Bi("暂无活跃会话", "No active session"), sdui.Bi("打开任意对话后即可查看每步 Token 耗时与费用明细。", "Open any conversation to inspect per-step token timing and cost.")))
	}
	return sdui.Column("su-page-root", 16,
		hdr,
		sdui.Card("su-page-steps-card", fmt.Sprintf("调用明细 (%d)", len(rep.Steps)), rep.Title, renderStepsTab(rep, filter, false)),
		renderSummaryTab(rep),
	)
}

func main() {
	home, _ := os.UserHomeDir()
	if err := buildServer(os.Stdin, os.Stdout, home, nil).Serve(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "mycode-step-usage: %v\n", err)
		os.Exit(1)
	}
}

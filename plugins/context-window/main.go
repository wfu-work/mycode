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
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

const (
	pluginID      = "mycode-context-window"
	popoverViewID = "popover:context"
)

type sessionReader interface {
	SessionInfo(ctx context.Context, threadID string) (*sidecar.SessionSnapshot, error)
}

type viewPrefs struct {
	mu              sync.Mutex
	activeTab       int    // 0 = 上下文窗口, 1 = 调用明细, 2 = 总汇总
	selectedAgent   string // "auto", "main", or subagent ID
	expandSubagents bool
}

func (p *viewPrefs) snapshot() (tab int, agentID string, expand bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.selectedAgent == "" {
		p.selectedAgent = "auto"
	}
	return p.activeTab, p.selectedAgent, p.expandSubagents
}

func (p *viewPrefs) setTab(tab int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if tab < 0 || tab > 2 {
		tab = 0
	}
	p.activeTab = tab
}

func (p *viewPrefs) setAgent(agentID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if strings.TrimSpace(agentID) == "" {
		agentID = "auto"
	}
	p.selectedAgent = agentID
}

func (p *viewPrefs) toggleExpand() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expandSubagents = !p.expandSubagents
}

func buildServer(in io.Reader, out io.Writer, home string, reader sessionReader) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	if reader == nil {
		reader = srv.Host()
	}
	analyzer := newSessionAnalyzer(home)
	prefs := &viewPrefs{selectedAgent: "auto"}

	loadReport := func(ctx context.Context, threadID string) SessionReport {
		snap, err := reader.SessionInfo(ctx, threadID)
		if err != nil || snap == nil {
			return SessionReport{}
		}
		return analyzer.Analyze(snap)
	}

	srv.Handle("context.report", func(ctx context.Context, params json.RawMessage) (any, error) {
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
			case action == "toggle_popover":
				rep := loadReport(ctx, ev.ContextID)
				title := "上下文窗口与每步用量"
				if rep.HasSession && rep.Title != "" {
					title = fmt.Sprintf("当前窗口 (%s)", truncateRunes(rep.Title, 26))
				}
				return &sdui.UIResponse{
					OpenPopover: &sdui.PopoverTarget{
						PluginID: pluginID,
						ViewID:   popoverViewID,
						Title:    title,
						Width:    560,
					},
				}, nil

			case action == "open_steps_popover":
				prefs.setTab(1)
				rep := loadReport(ctx, ev.ContextID)
				title := "调用明细"
				if rep.HasSession && rep.Title != "" {
					title = fmt.Sprintf("当前窗口 (%s)", truncateRunes(rep.Title, 26))
				}
				return &sdui.UIResponse{
					OpenPopover: &sdui.PopoverTarget{
						PluginID: pluginID,
						ViewID:   popoverViewID,
						Title:    title,
						Width:    560,
					},
				}, nil

			case action == "switch_tab":
				if raw, ok := ev.FormValues["cw-tab"]; ok {
					switch v := raw.(type) {
					case float64:
						prefs.setTab(int(v))
					case int:
						prefs.setTab(v)
					}
				}
				rep := loadReport(ctx, ev.ContextID)
				root := renderPanelRoot(ev.ViewID, rep, prefs, false)
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "select_agent:"):
				agentID := strings.TrimPrefix(action, "select_agent:")
				prefs.setAgent(agentID)
				rep := loadReport(ctx, ev.ContextID)
				root := renderPanelRoot(ev.ViewID, rep, prefs, false)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "toggle_expand_subs":
				prefs.toggleExpand()
				rep := loadReport(ctx, ev.ContextID)
				root := renderPanelRoot(ev.ViewID, rep, prefs, false)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "refresh":
				rep := loadReport(ctx, ev.ContextID)
				if strings.HasPrefix(ev.ViewID, "slot:") {
					root := renderTopBarSlot(rep)
					return &sdui.UIResponse{Root: &root}, nil
				}
				root := renderPanelRoot(ev.ViewID, rep, prefs, strings.HasPrefix(ev.ViewID, "inspector:"))
				return &sdui.UIResponse{
					Root: &root,
					Toast: &sdui.ToastMessage{
						Text: "已刷新上下文与每步记录",
						Tone: sdui.ToneSuccess,
					},
				}, nil
			}
			return &sdui.UIResponse{}, nil
		},
	)
	return srv
}

func renderView(req sdui.ViewRequest, rep SessionReport, prefs *viewPrefs) *sdui.UIResponse {
	if req.Kind == "slot" || req.SlotID == sdui.SlotTopBarRightActions {
		root := renderTopBarSlot(rep)
		return &sdui.UIResponse{Root: &root}
	}
	if req.Kind == "inspector" {
		root := renderPanelRoot("inspector:context_panel", rep, prefs, true)
		return &sdui.UIResponse{Root: &root}
	}
	if req.Kind == "popover" {
		root := renderPanelRoot(popoverViewID, rep, prefs, false)
		return &sdui.UIResponse{Root: &root}
	}
	root := renderPageRoot(rep, prefs)
	return &sdui.UIResponse{Root: &root}
}

// renderTopBarSlot builds the compact top-right status bar capsules modeled on
// antigravity-usage-monitor: live speed/TTFT capsule + context window % capsule.
func renderTopBarSlot(rep SessionReport) sdui.UINode {
	if !rep.HasSession || len(rep.Agents) == 0 {
		return sdui.CapsuleButton(
			"cw-topbar-ctx",
			"◎ 上下文",
			"toggle_popover",
			"",
			"点击查看当前会话上下文窗口构成与每步 Token 记录",
			sdui.ToneNeutral,
		)
	}

	mainAg := rep.Agents[0]
	ctxTone := contextTone(mainAg.Percent)
	ctxLabel := fmt.Sprintf("◎ %s", formatPercent(mainAg.Percent))
	ctxDot := contextDotColor(mainAg.Percent)

	var tipParts []string
	tipParts = append(tipParts, fmt.Sprintf("上下文: %s / %s (%s)", formatCompactTokens(mainAg.UsedTokens), formatCompactTokens(mainAg.LimitTokens), formatPercent(mainAg.Percent)))
	if rep.Model != "" {
		tipParts = append(tipParts, "模型: "+rep.Model)
	}
	if rep.Summary.StepCount > 0 {
		tipParts = append(tipParts, fmt.Sprintf("调用: %d 步 · 缓存 %s · %s", rep.Summary.StepCount, formatPercent(rep.Summary.CacheHitPct), formatUSD(rep.Summary.TotalCostUSD)))
	}
	tip := strings.Join(tipParts, "\n")

	ctxBtn := sdui.CapsuleButton("cw-topbar-ctx", ctxLabel, "toggle_popover", ctxDot, tip, ctxTone)

	// Build optional live speed / running capsule right alongside context capsule.
	var perfParts []string
	if rep.RunningThreads > 0 || rep.Status == "running" {
		runCount := max(1, rep.RunningThreads)
		if rep.RunningSubs > 0 {
			perfParts = append(perfParts, fmt.Sprintf("%d 运行 · %d 子", runCount, rep.RunningSubs))
		} else {
			perfParts = append(perfParts, fmt.Sprintf("%d 运行", runCount))
		}
	}
	if rep.LatestTPS > 0 {
		perfParts = append(perfParts, formatShortTPS(rep.LatestTPS))
	}
	if rep.LatestTTFTMs > 0 {
		perfParts = append(perfParts, formatDurationSec(rep.LatestTTFTMs))
	}

	if len(perfParts) == 0 {
		return ctxBtn
	}

	perfDot := ""
	perfTone := sdui.ToneNeutral
	if rep.RunningThreads > 0 || rep.Status == "running" {
		perfDot = "#F59E0B"
		perfTone = sdui.ToneWarning
	} else if rep.LatestTPS > 0 {
		perfTone = sdui.ToneAccent
	}
	perfBtn := sdui.CapsuleButton(
		"cw-topbar-perf",
		strings.Join(perfParts, " · "),
		"open_steps_popover",
		perfDot,
		"点击直接打开每步 Token 调用明细",
		perfTone,
	)

	row := sdui.Row("cw-topbar-row", 4, "", "center", perfBtn, ctxBtn)
	row.Props["fit_content"] = true
	return row
}

func renderPanelRoot(viewID string, rep SessionReport, prefs *viewPrefs, compactInspector bool) sdui.UINode {
	tab, selAgent, expandSubs := prefs.snapshot()

	if !rep.HasSession || len(rep.Agents) == 0 {
		return sdui.EmptyState(
			"cw-empty",
			"暂无活跃会话数据",
			"在任意对话中发送消息后，此处会实时展示上下文窗口构成与每步 Token 耗时记录。",
			sdui.Button("cw-empty-refresh", "刷新", "secondary", "refresh"),
		)
	}

	// Status & Refresh header strip
	statusLbl := "就绪"
	statusTone := sdui.ToneSuccess
	if rep.Status == "running" {
		statusLbl = "生成中"
		statusTone = sdui.ToneWarning
	} else if rep.Status == "waiting" {
		statusLbl = "等待审批"
		statusTone = sdui.ToneWarning
	}
	statusPill := sdui.StatusPill("cw-status-pill", statusLbl, statusTone)
	if rep.Status == "running" {
		statusPill.Props["spinning"] = true
	}

	metaLeft := sdui.Row("cw-meta-left", 6, "", "center",
		sdui.Badge("cw-provider-badge", strings.ToUpper(firstNonEmpty(rep.Provider, "AGENT")), sdui.ToneNeutral),
		sdui.Text("cw-model-lbl", formatShortModel(rep.Model), 11.5, true),
	)
	metaLeft.Props["fit_content"] = true

	metaRight := sdui.Row("cw-meta-right", 6, "", "center",
		statusPill,
		sdui.Button("cw-refresh-btn", "刷新", "ghost", "refresh"),
	)
	metaRight.Props["fit_content"] = true

	topStrip := sdui.Row("cw-top-strip", 8, "between", "center", metaLeft, metaRight)

	// Segmented tab switcher: 上下文窗口 | 调用明细 (N) | 总汇总
	stepTabLabel := fmt.Sprintf("调用明细 (%d)", len(rep.Steps))
	tabs := sdui.Segmented(
		"cw-tab-seg",
		"cw-tab",
		[]any{"上下文窗口", stepTabLabel, "总汇总"},
		tab,
		"switch_tab",
	)
	tabs.Props["stretch"] = true

	var body sdui.UINode
	switch tab {
	case 1:
		body = renderStepsSection(rep, compactInspector)
	case 2:
		body = renderSummarySection(rep)
	default:
		body = renderContextWindowSection(rep, selAgent, expandSubs)
	}

	return sdui.Column("cw-popover-root", 10, topStrip, tabs, body)
}

func renderContextWindowSection(rep SessionReport, selAgent string, expandSubs bool) sdui.UINode {
	activeAg := resolveSelectedAgent(rep.Agents, selAgent)
	pctTone := contextTone(activeAg.Percent)

	// Header: 上下文窗口 [主代理]    507.0k / 512.0k (99%)
	hdrLeft := sdui.Row("cw-ctx-hdr-l", 6, "", "center",
		sdui.Text("cw-ctx-title", "上下文窗口", 13.5, false),
		sdui.Badge("cw-ctx-role", activeAg.RoleBadge, sdui.ToneAccent),
	)
	hdrLeft.Props["fit_content"] = true
	hdrLeft.Children[0].Props["weight"] = "semibold"

	usageText := fmt.Sprintf("%s / %s (%s)",
		formatCompactTokens(activeAg.UsedTokens),
		formatCompactTokens(activeAg.LimitTokens),
		formatPercent(activeAg.Percent),
	)
	usageNode := sdui.Text("cw-ctx-usage", usageText, 12.5, false)
	usageNode.Tone = pctTone
	usageNode.Props["mono"] = true
	usageNode.Props["weight"] = "semibold"

	hdrRow := sdui.Row("cw-ctx-hdr", 8, "between", "center", hdrLeft, usageNode)

	// Agent switcher pills: 跟随活跃 (主) | 主 99% | 子1 94.3% | +N 展开 ▾
	pills := make([]sdui.UINode, 0, len(rep.Agents)+2)
	followLabel := "跟随活跃 (主)"
	if len(rep.Agents) > 1 {
		for _, ag := range rep.Agents[1:] {
			if ag.Status == "running" {
				followLabel = fmt.Sprintf("跟随活跃 (%s)", ag.ShortLabel)
				break
			}
		}
	}
	pills = append(pills, sdui.PillButton("cw-pill-auto", followLabel, "select_agent:auto", selAgent == "auto", sdui.ToneAccent))

	visibleLimit := 3 // main + first 2 subagents before collapse
	if expandSubs || len(rep.Agents) <= visibleLimit {
		visibleLimit = len(rep.Agents)
	}
	for i := 0; i < visibleLimit; i++ {
		ag := rep.Agents[i]
		lbl := fmt.Sprintf("%s %s", ag.ShortLabel, formatPercent(ag.Percent))
		isActive := selAgent == ag.ID
		pills = append(pills, sdui.PillButton("cw-pill-"+ag.ID, lbl, "select_agent:"+ag.ID, isActive, sdui.ToneAccent))
	}
	if len(rep.Agents) > 3 {
		hidden := len(rep.Agents) - 3
		expLbl := fmt.Sprintf("+%d 展开 ▾", hidden)
		if expandSubs {
			expLbl = "收起 ▴"
		}
		pills = append(pills, sdui.PillButton("cw-pill-expand", expLbl, "toggle_expand_subs", false, sdui.ToneNeutral))
	}
	pillRow := sdui.Row("cw-agent-pills", 5, "", "center", pills...)
	pillRow.Props["wrap"] = true

	// Multi-color stacked bar
	segs := make([]sdui.StackedBarSegment, 0, len(activeAg.Buckets))
	for _, b := range activeAg.Buckets {
		if b.Tokens <= 0 {
			continue
		}
		segs = append(segs, sdui.StackedBarSegment{
			Label:   b.LabelZH,
			Value:   float64(b.Tokens),
			Color:   b.Color,
			Tooltip: fmt.Sprintf("%s: %s (%s)", b.LabelZH, formatCompactTokens(b.Tokens), formatPercent(calcPct(b.Tokens, activeAg.LimitTokens))),
		})
	}
	bar := sdui.StackedBar("cw-stacked-bar", float64(activeAg.LimitTokens), 8, segs)

	// 10-category breakdown rows
	rows := make([]sdui.UINode, 0, len(activeAg.Buckets))
	for _, b := range activeAg.Buckets {
		if b.Tokens <= 0 && activeAg.UsedTokens > 0 {
			// Keep all 10 categories visible when total is small or show zero-token channels muted?
			// Show all non-zero buckets first, and show zero buckets only if total is 0 so the card stays clean & scannable.
			continue
		}
		tip := fmt.Sprintf("%s: %s tokens (%s)", b.LabelZH, formatCompactTokens(b.Tokens), formatPercent(calcPct(b.Tokens, activeAg.LimitTokens)))
		if len(b.Details) > 0 {
			tip = b.LabelZH + " 明细:\n• " + strings.Join(b.Details, "\n• ")
		}
		dotted := b.HasChannel && len(b.Details) > 0
		rows = append(rows, sdui.KeyValueRowDetailed(
			"cw-b-"+string(b.Key),
			b.LabelZH,
			formatCompactTokens(b.Tokens),
			b.Color,
			tip,
			dotted,
			true,
			true,
			sdui.ToneNeutral,
		))
	}
	if len(rows) == 0 {
		rows = append(rows, sdui.Text("cw-no-buckets", "等待本会话首次模型返回后展示上下文构成…", 12, true))
	}

	breakdownCol := sdui.Column("cw-breakdown-list", 3, rows...)
	footerNote := sdui.Text("cw-source-note", "口径: "+activeAg.SourceQuality, 11, true)

	return sdui.Column("cw-ctx-section", 9, hdrRow, pillRow, bar, breakdownCol, footerNote)
}

func renderStepsSection(rep SessionReport, compact bool) sdui.UINode {
	if len(rep.Steps) == 0 {
		return sdui.EmptyState(
			"cw-steps-empty",
			"暂无调用步骤记录",
			"完成模型调用后，将按倒序展示每一步的速度、首字耗时、上下文/思考/正文、缓存与费用。",
		)
	}

	cols := []string{"步骤", "模型", "速度", "首字", "上下文 / 思考 / 正文", "缓存", "费用"}
	weights := []float64{0.6, 1.35, 1.05, 0.68, 1.95, 0.78, 0.82}
	aligns := []string{"start", "start", "right", "right", "right", "right", "right"}
	if compact {
		cols = []string{"步", "速度", "首字", "上下文/输出", "缓存"}
		weights = []float64{0.5, 1.0, 0.7, 1.5, 0.8}
		aligns = []string{"start", "right", "right", "right", "right"}
	}

	// Reverse chronological order (newest step #N at top, matching antigravity-usage-monitor).
	rows := make([]any, 0, len(rep.Steps))
	for i := len(rep.Steps) - 1; i >= 0; i-- {
		st := rep.Steps[i]
		stepLbl := fmt.Sprintf("#%d", st.StepNumber)
		if st.IsCompact {
			stepLbl += "·压"
		}
		ttftTone := sdui.ToneNeutral
		if st.TTFTMs >= 15000 {
			ttftTone = sdui.ToneWarning
		}
		cacheTone := sdui.ToneDanger
		if st.CachePct >= 80 {
			cacheTone = sdui.ToneSuccess
		} else if st.CachePct >= 40 {
			cacheTone = sdui.ToneWarning
		} else if st.ContextUsed == 0 {
			cacheTone = sdui.ToneNeutral
		}

		ctxCombo := fmt.Sprintf("%s / %s / %s",
			formatCompactTokens(st.ContextUsed),
			formatCompactTokens(st.ThinkingTokens),
			formatCompactTokens(st.OutputTokens),
		)

		if compact {
			shortCombo := fmt.Sprintf("%s/%s", formatCompactTokens(st.ContextUsed), formatCompactTokens(st.OutputTokens+st.ThinkingTokens))
			rows = append(rows, []any{
				map[string]any{"text": stepLbl, "mono": true, "muted": true},
				map[string]any{"text": formatTPS(st.TokensPerSec), "mono": true, "weight": "medium"},
				map[string]any{"text": formatDurationSec(st.TTFTMs), "mono": true, "tone": string(ttftTone)},
				map[string]any{"text": shortCombo, "mono": true},
				map[string]any{"text": formatPercent(st.CachePct), "mono": true, "tone": string(cacheTone)},
			})
			continue
		}

		rows = append(rows, []any{
			map[string]any{"text": stepLbl, "mono": true, "muted": true},
			map[string]any{"text": st.ShortModel, "mono": true},
			map[string]any{"text": formatTPS(st.TokensPerSec), "mono": true, "weight": "medium"},
			map[string]any{"text": formatDurationSec(st.TTFTMs), "mono": true, "tone": string(ttftTone)},
			map[string]any{"text": ctxCombo, "mono": true},
			map[string]any{"text": formatPercent(st.CachePct), "mono": true, "tone": string(cacheTone)},
			map[string]any{"text": formatUSD(st.CostUSD), "mono": true, "weight": "medium"},
		})
	}

	tbl := sdui.UINode{
		ID:   "cw-steps-table",
		Kind: sdui.NodeDataTable,
		Props: map[string]any{
			"columns":        cols,
			"rows":           rows,
			"column_weights": weights,
			"column_aligns":  aligns,
			"compact":        true,
		},
	}

	return sdui.Scroll("cw-steps-scroll", 360, 4, tbl)
}

func renderSummarySection(rep SessionReport) sdui.UINode {
	sum := rep.Summary
	cacheTone := sdui.ToneSuccess
	if sum.CacheHitPct < 40 {
		cacheTone = sdui.ToneWarning
	}
	kpis := sdui.Grid("cw-sum-kpis", 2, 8,
		sdui.KpiMetric("cw-kpi-tps", "平均输出速度", formatTPS(sum.AvgTPS), fmt.Sprintf("共 %d 步调用", sum.StepCount), sdui.ToneAccent),
		sdui.KpiMetric("cw-kpi-ttft", "平均首字耗时", formatDurationSec(sum.AvgTTFTMs), "最新 "+formatDurationSec(rep.LatestTTFTMs), sdui.ToneNeutral),
		sdui.KpiMetric("cw-kpi-cache", "缓存命中率", formatPercent(sum.CacheHitPct), "约省 "+formatUSD(sum.CacheSavingsUSD), cacheTone),
		sdui.KpiMetric("cw-kpi-cost", "会话估算费用", formatUSD(sum.TotalCostUSD), "峰值上下文 "+formatCompactTokens(sum.PeakContext), sdui.ToneNeutral),
	)

	totals := sdui.Card("cw-sum-card", "Token 累计拆解", "当前活跃会话全步累计",
		sdui.KeyValueRow("cw-sum-in", "新增输入 Token", formatCompactTokens(sum.TotalInput), true, sdui.ToneNeutral),
		sdui.KeyValueRow("cw-sum-cache", "缓存命中 Token", formatCompactTokens(sum.TotalCached), true, sdui.ToneSuccess),
		sdui.KeyValueRow("cw-sum-think", "思考过程 Token", formatCompactTokens(sum.TotalThinking), true, sdui.ToneAccent),
		sdui.KeyValueRow("cw-sum-out", "正文回复 Token", formatCompactTokens(sum.TotalOutput), true, sdui.ToneNeutral),
	)
	return sdui.Column("cw-sum-section", 10, kpis, totals)
}

func renderPageRoot(rep SessionReport, prefs *viewPrefs) sdui.UINode {
	_, selAgent, expandSubs := prefs.snapshot()
	hdr := sdui.Row("cw-page-hdr", 8, "between", "center",
		sdui.Text("cw-page-title", "上下文窗口与每步 Token 监控", 15, false),
		sdui.Button("cw-page-refresh", "刷新", "secondary", "refresh"),
	)
	if !rep.HasSession || len(rep.Agents) == 0 {
		return sdui.Column("cw-page-root", 14, hdr, sdui.EmptyState("cw-page-empty", "暂无活跃会话", "打开任意对话后即可查看上下文窗口与每步调用明细。"))
	}
	return sdui.Column("cw-page-root", 14,
		hdr,
		sdui.Card("cw-page-ctx-card", "上下文窗口构成", rep.Title, renderContextWindowSection(rep, selAgent, expandSubs)),
		sdui.Card("cw-page-steps-card", fmt.Sprintf("调用明细 (%d)", len(rep.Steps)), "按步查看模型速度、首字耗时、上下文/思考/正文、缓存与费用", renderStepsSection(rep, false)),
		renderSummarySection(rep),
	)
}

func resolveSelectedAgent(agents []AgentContextReport, sel string) AgentContextReport {
	if len(agents) == 0 {
		return AgentContextReport{ID: "main", ShortLabel: "主", RoleBadge: "主代理"}
	}
	if sel == "" || sel == "auto" {
		for _, ag := range agents[1:] {
			if ag.Status == "running" {
				return ag
			}
		}
		return agents[0]
	}
	for _, ag := range agents {
		if ag.ID == sel {
			return ag
		}
	}
	return agents[0]
}

func contextTone(pct float64) sdui.Tone {
	switch {
	case pct >= 85:
		return sdui.ToneDanger
	case pct >= 60:
		return sdui.ToneWarning
	default:
		return sdui.ToneAccent
	}
}

func contextDotColor(pct float64) string {
	switch {
	case pct >= 85:
		return "#EF4444"
	case pct >= 60:
		return "#F59E0B"
	default:
		return "#38BDF8"
	}
}

func main() {
	home, _ := os.UserHomeDir()
	srv := buildServer(os.Stdin, os.Stdout, home, nil)
	if err := srv.Serve(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "mycode-context-window: %v\n", err)
		os.Exit(1)
	}
}

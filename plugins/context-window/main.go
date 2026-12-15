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
	selectedAgent   string // "auto", "main", or subagent ID
	expandSubagents bool
}

func (p *viewPrefs) snapshot() (agentID string, expand bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.selectedAgent == "" {
		p.selectedAgent = "auto"
	}
	return p.selectedAgent, p.expandSubagents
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
				title := "上下文窗口"
				if rep.HasSession && rep.Title != "" {
					title = fmt.Sprintf("当前窗口 (%s)", truncateRunes(rep.Title, 16))
				}
				return &sdui.UIResponse{
					OpenPopover: &sdui.PopoverTarget{
						PluginID: pluginID,
						ViewID:   popoverViewID,
						Title:    title,
						Width:    336,
					},
				}, nil

			case strings.HasPrefix(action, "select_agent:"):
				agentID := strings.TrimPrefix(action, "select_agent:")
				prefs.setAgent(agentID)
				rep := loadReport(ctx, ev.ContextID)
				var root sdui.UINode
				if strings.HasPrefix(ev.ViewID, "page:") {
					root = renderPageRoot(rep, prefs)
				} else {
					root = renderPanelRoot(ev.ViewID, rep, prefs)
				}
				return &sdui.UIResponse{Root: &root}, nil

			case action == "toggle_expand_subs":
				prefs.toggleExpand()
				rep := loadReport(ctx, ev.ContextID)
				var root sdui.UINode
				if strings.HasPrefix(ev.ViewID, "page:") {
					root = renderPageRoot(rep, prefs)
				} else {
					root = renderPanelRoot(ev.ViewID, rep, prefs)
				}
				return &sdui.UIResponse{Root: &root}, nil

			case action == "refresh":
				rep := loadReport(ctx, ev.ContextID)
				if strings.HasPrefix(ev.ViewID, "slot:") {
					root := renderTopBarSlot(rep)
					return &sdui.UIResponse{Root: &root}, nil
				}
				var root sdui.UINode
				if strings.HasPrefix(ev.ViewID, "page:") {
					root = renderPageRoot(rep, prefs)
				} else {
					root = renderPanelRoot(ev.ViewID, rep, prefs)
				}
				return &sdui.UIResponse{
					Root: &root,
					Toast: &sdui.ToastMessage{
						Text: "已刷新上下文窗口",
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
		root := renderPanelRoot("inspector:context_panel", rep, prefs)
		return &sdui.UIResponse{Root: &root}
	}
	if req.Kind == "popover" {
		root := renderPanelRoot(popoverViewID, rep, prefs)
		return &sdui.UIResponse{Root: &root}
	}
	root := renderPageRoot(rep, prefs)
	return &sdui.UIResponse{Root: &root}
}

// renderTopBarSlot builds the compact top-bar context window % segment (`◎ 90%`).
// Speed / TTFT telemetry lives in the standalone `mycode-step-usage` plugin so
// both plugins compose cleanly without duplicating metrics in the top status strip.
func renderTopBarSlot(rep SessionReport) sdui.UINode {
	if !rep.HasSession || len(rep.Agents) == 0 {
		btn := sdui.CapsuleButton(
			"cw-topbar-ctx",
			"0%",
			"toggle_popover",
			"",
			"点击查看当前会话上下文窗口 10 类构成",
			sdui.ToneNeutral,
		)
		btn.Props["ring_percent"] = 0.0
		btn.Props["metric_key"] = sdui.MetricKeyContextUsage
		return btn
	}

	mainAg := rep.Agents[0]
	ctxTone := contextTopBarTone(mainAg.Percent)
	ctxLabel := formatPercent(mainAg.Percent)

	var tipParts []string
	tipParts = append(tipParts, fmt.Sprintf("上下文: %s / %s (%s)", formatCompactTokens(mainAg.UsedTokens), formatCompactTokens(mainAg.LimitTokens), formatPercent(mainAg.Percent)))
	if rep.Model != "" {
		tipParts = append(tipParts, "模型: "+rep.Model)
	}
	tip := strings.Join(tipParts, "\n")

	btn := sdui.CapsuleButton("cw-topbar-ctx", ctxLabel, "toggle_popover", "", tip, ctxTone)
	btn.Props["ring_percent"] = mainAg.Percent
	btn.Props["metric_key"] = sdui.MetricKeyContextUsage
	return btn
}

func renderPanelRoot(_ string, rep SessionReport, prefs *viewPrefs) sdui.UINode {
	selAgent, expandSubs := prefs.snapshot()

	if !rep.HasSession || len(rep.Agents) == 0 {
		return sdui.EmptyState(
			"cw-empty",
			"暂无活跃会话数据",
			"在任意对话中发送消息后，此处会实时展示当前会话的上下文窗口构成与主/子代理占用。",
			sdui.Button("cw-empty-refresh", "刷新", "secondary", "refresh"),
		)
	}

	return renderContextWindowSection(rep, selAgent, expandSubs, true)
}

func renderContextWindowSection(rep SessionReport, selAgent string, expandSubs, showRefresh bool) sdui.UINode {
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
	usageNode := sdui.Text("cw-ctx-usage", usageText, 12, false)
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
	footer := footerNote
	if showRefresh {
		footer = sdui.Row("cw-footer-row", 8, "between", "center",
			footerNote,
			sdui.Button("cw-refresh-btn", "刷新", "ghost", "refresh"),
		)
	}

	return sdui.Column("cw-ctx-section", 9, hdrRow, pillRow, bar, breakdownCol, footer)
}

func renderPageRoot(rep SessionReport, prefs *viewPrefs) sdui.UINode {
	selAgent, expandSubs := prefs.snapshot()
	hdr := sdui.PageHeader(
		"cw-page-hdr",
		sdui.Bi("上下文窗口监控", "Context Window Monitor"),
		sdui.Bi("实时透视主代理与子代理的上下文窗口容量与 10 类 Token 构成分布", "Inspect live main and subagent context window usage and 10-category token breakdown"),
		sdui.ButtonL("cw-page-refresh", sdui.Bi("刷新数据", "Refresh"), "secondary", "refresh"),
	)
	if !rep.HasSession || len(rep.Agents) == 0 {
		return sdui.Column("cw-page-root", 16, hdr, sdui.EmptyState("cw-page-empty", sdui.Bi("暂无活跃会话", "No active session"), sdui.Bi("打开任意对话后即可查看当前上下文窗口构成。", "Open any conversation to view context window composition.")))
	}
	return sdui.Column("cw-page-root", 16,
		hdr,
		sdui.Card("cw-page-ctx-card", "上下文窗口构成", rep.Title, renderContextWindowSection(rep, selAgent, expandSubs, false)),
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

func contextTopBarTone(pct float64) sdui.Tone {
	switch {
	case pct >= 85:
		return sdui.ToneDanger
	case pct >= 60:
		return sdui.ToneWarning
	default:
		return sdui.ToneNeutral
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

package mycodeui

import (
	"cmp"
	"fmt"
	"slices"

	"mycode/internal/components"
	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	workflowNodeHeight = 68
	workflowRowStep    = 108
)

// Put independent tasks on the same level. Wrap wide levels in pairs when there
// is room for two legible cards, and stack cleanly on narrow compact viewports.
func layoutWorkflow(nodes []workflow.NodeState, width float32) (map[string]ui.Rect, float32) {
	levels := map[string]int{}
	for range nodes {
		changed := false
		for _, n := range nodes {
			for _, dep := range n.DependsOn {
				if depth := levels[dep] + 1; depth > levels[n.ID] {
					levels[n.ID] = depth
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
	ordered := slices.Clone(nodes)
	slices.SortStableFunc(ordered, func(a, b workflow.NodeState) int { return cmp.Compare(levels[a.ID], levels[b.ID]) })
	rects := make(map[string]ui.Rect, len(nodes))
	canPair := width >= 290
	pairGap := float32(10)
	pairW := min(float32(196), max(float32(130), (width-28-pairGap)/2))
	soloW := min(float32(236), max(float32(160), width-36))
	y := float32(16)
	for i := 0; i < len(ordered); i++ {
		n := ordered[i]
		if canPair && i+1 < len(ordered) && levels[n.ID] == levels[ordered[i+1].ID] {
			r := ui.Rect{X: width/2 - pairW - pairGap/2, Y: y, W: pairW, H: workflowNodeHeight}
			rects[n.ID] = r
			r.X = width/2 + pairGap/2
			i++
			rects[ordered[i].ID] = r
		} else {
			rects[n.ID] = ui.Rect{X: (width - soloW) / 2, Y: y, W: soloW, H: workflowNodeHeight}
		}
		y += workflowRowStep
	}
	return rects, y + 12
}

func drawWorkflowEdges(p *ui.Painter, bounds ui.Rect, pal components.Palette, nodes []workflow.NodeState, rects map[string]ui.Rect, selected string) {
	tok := components.MesoSettingsTokens()
	for _, n := range nodes {
		dst := rects[n.ID]
		x, y := bounds.X+dst.X+dst.W/2, bounds.Y+dst.Y-3
		for _, dep := range n.DependsOn {
			src, ok := rects[dep]
			if !ok {
				continue
			}
			u, v := bounds.X+src.X+src.W/2, bounds.Y+src.Y+src.H
			ink := s.LightDark(s.RGBA(0, 0, 0, 0.16), s.RGBA(255, 255, 255, 0.20))
			strokeW := float32(1.3)
			if n.ID == selected || dep == selected {
				ink = tok.AccentSolid
				strokeW = 1.65
			}
			path := new(ui.Path).MoveTo(u, v)
			if dst.Y-src.Y > workflowRowStep {
				// Edges crossing intervening rows run in the outside gutter.
				lane := bounds.X + 10
				if u > bounds.X+bounds.W/2 {
					lane = bounds.X + bounds.W - 10
				}
				path.CubeTo(u, v+26, lane, v+8, lane, v+32).LineTo(lane, y-32).CubeTo(lane, y-8, x, y-26, x, y)
			} else {
				path.CubeTo(u, v+20, x, y-20, x, y)
			}
			path.MoveTo(x-3.5, y-4).LineTo(x, y).LineTo(x+3.5, y-4)
			p.StrokePath(path, strokeW, ink)
		}
	}
}

func (a *App) workflowStatus(pal components.Palette, status task.Status) (string, s.Color) {
	switch status {
	case task.Running:
		return a.t("status.running"), pal.Link
	case task.Waiting:
		return a.t("status.waiting"), pal.Warning
	case task.Succeeded:
		return a.t("workflow.succeeded"), pal.Success
	case task.Failed:
		return a.t("pr.failed"), pal.Danger
	case task.Cancelled:
		return a.t("workflow.cancelled"), pal.TextMuted
	case task.Skipped:
		return a.t("pr.skipped"), pal.TextMuted
	case task.Interrupted:
		return a.t("status.interrupted"), pal.Warning
	default:
		return a.t("workflow.queued"), pal.TextSecondary
	}
}

func (a *App) renderWorkflowGraph(pal components.Palette, nodes []workflow.NodeState, width float32, selected string) {
	w := &a.workflows
	tok := components.MesoSettingsTokens()
	rects, height := layoutWorkflow(nodes, width)
	ui.Box().Key("workflow-graph").Style(s.Width(width), s.Height(height), s.NoShrink(true)).Draw(func(p *ui.Painter, bounds ui.Rect) {
		drawWorkflowEdges(p, bounds, pal, nodes, rects, selected)
	}).Children(func() {
		for i, n := range nodes {
			r := rects[n.ID]
			title := a.workflowTaskName(i, n.Title)
			isSel := n.ID == selected
			borderW := float32(0.5)
			borderCol := s.LightDark(s.RGBA(0, 0, 0, 0.085), s.RGBA(255, 255, 255, 0.10))
			shadow := s.BoxShadow{Y: 1, Blur: 4, Color: s.LightDark(s.RGBA(0, 0, 0, 0.045), s.RGBA(0, 0, 0, 0.22))}
			idxBg := tok.ControlBg
			idxFg := pal.TextMuted
			if isSel {
				borderW = 1.5
				borderCol = tok.AccentSolid
				shadow = s.BoxShadow{Y: 3, Blur: 12, Color: tok.AccentSolid.Alpha(0.16)}
				idxBg = tok.AccentTint
				idxFg = tok.AccentSolid
			}
			ui.ButtonBase().Key("workflow-node-"+n.ID).Label(title).Style(
				s.Position(s.Absolute), s.Left(r.X), s.Top(r.Y), s.Width(r.W), s.Height(r.H),
				s.Padding(9, 10), s.Align(s.Center), s.Gap(8), s.Background(tok.GroupBg),
				s.BorderWidth(borderW), s.BorderColor(borderCol), s.Radius(11), s.Shadow(shadow), s.Cursor(s.CursorPointer),
				s.Hover(s.BorderColor(tok.AccentSolid.Alpha(0.75))), components.HoverTransition,
			).OnClick(func() { w.choose(n.ID) }).Children(func() {
				ui.Box().Style(s.Width(24), s.Height(24), s.Radius(7), s.Background(tok.InputBg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
					a.renderProviderIcon(Provider(n.Provider), 15, pal)
				})
				ui.Column().Style(s.Gap(3), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Text(title).Style(s.FontWeight(components.WeightSemibold), s.FontSize(12.5), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).Children(func() {
						detail, ink := a.workflowStatus(pal, n.Status)
						if n.Status == "" {
							detail, ink = a.providerDisplayName(Provider(n.Provider)), pal.TextMuted
						}
						ui.Text(detail).Style(s.FontSize(11), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
						ui.Box().Style(s.Padding(0, 5), s.Radius(4), s.Background(idxBg), s.NoShrink(true)).Children(func() {
							ui.Text(fmt.Sprintf("%02d", i+1)).Style(s.FontSize(9.5), s.FontWeight(components.WeightSemibold), s.TextColor(idxFg), s.FontFeatures(components.TabularNums), s.SingleLine(true))
						})
					})
				})
			})
		}
	})
}

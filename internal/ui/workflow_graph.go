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

// Put independent tasks on the same level. Wrap wide levels in pairs rather
// than shrinking labels or requiring a horizontal scroll gesture.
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
	w := min(float32(196), (width-60)/2)
	y := float32(20)
	for i := 0; i < len(ordered); i++ {
		n := ordered[i]
		r := ui.Rect{X: (width - w) / 2, Y: y, W: w, H: workflowNodeHeight}
		if i+1 < len(ordered) && levels[n.ID] == levels[ordered[i+1].ID] {
			r.X = width/2 - w - 8
			rects[n.ID] = r
			r.X = width/2 + 8
			i++
		}
		rects[ordered[i].ID] = r
		y += workflowRowStep
	}
	return rects, y
}

func drawWorkflowEdges(p *ui.Painter, bounds ui.Rect, pal components.Palette, nodes []workflow.NodeState, rects map[string]ui.Rect, selected string) {
	for _, n := range nodes {
		dst := rects[n.ID]
		x, y := bounds.X+dst.X+dst.W/2, bounds.Y+dst.Y-3
		for _, dep := range n.DependsOn {
			src, ok := rects[dep]
			if !ok {
				continue
			}
			u, v := bounds.X+src.X+src.W/2, bounds.Y+src.Y+src.H
			ink := pal.BorderStrong
			if n.ID == selected || dep == selected {
				ink = pal.TextSecondary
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
			p.StrokePath(path, 1.4, ink)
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
	rects, height := layoutWorkflow(nodes, width)
	ui.Box().Key("workflow-graph").Style(s.Width(width), s.Height(height), s.NoShrink(true)).Draw(func(p *ui.Painter, bounds ui.Rect) {
		drawWorkflowEdges(p, bounds, pal, nodes, rects, selected)
	}).Children(func() {
		for i, n := range nodes {
			r := rects[n.ID]
			title := a.workflowTaskName(i, n.Title)
			border := pal.BorderStrong
			if n.ID == selected {
				border = pal.Text
			}
			ui.ButtonBase().Key("workflow-node-"+n.ID).Label(title).Style(
				s.Position(s.Absolute), s.Left(r.X), s.Top(r.Y), s.Width(r.W), s.Height(r.H),
				s.Padding(10, 12), s.Align(s.Center), s.Gap(10), s.Background(pal.Surface),
				s.BorderWidth(1), s.BorderColor(border), s.Radius(components.RadiusPanel), s.Cursor(s.CursorPointer),
				s.Hover(s.BorderColor(pal.TextSecondary), s.Background(pal.SurfaceMuted)), components.HoverTransition,
			).OnClick(func() { w.choose(n.ID) }).Children(func() {
				a.renderProviderIcon(Provider(n.Provider), 20, pal)
				ui.Column().Style(s.Gap(4), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Text(title).Style(s.FontWeight(components.WeightMedium), s.FontSize(13), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
					detail, ink := a.workflowStatus(pal, n.Status)
					if n.Status == "" {
						detail, ink = a.providerDisplayName(Provider(n.Provider)), pal.TextSecondary
					}
					ui.Text(detail).Style(s.FontSize(11), s.TextColor(ink), s.SingleLine(true), s.MinWidth(0))
				})
				ui.Text(fmt.Sprintf("%02d", i+1)).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.FontFeatures(components.TabularNums), s.NoShrink(true))
			})
		}
	})
}

package mycodeui

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"mycode/internal/components"
	"mycode/internal/core"
)

type insightDialog struct {
	open          *ui.Signal[bool]
	tab, scope    *ui.Signal[int]
	text          *ui.Signal[string]
	source        *Thread
	profile       string
	seq           int
	busy, problem string
	cancel        context.CancelFunc
	preview       core.InsightPage
	report        *core.ModelReport
}

func (a *App) openInsights(th *Thread) {
	f := &a.insights
	if f.open == nil {
		f.open = ui.NewSignal(false)
	}
	if f.cancel != nil {
		f.cancel()
	}
	*f = insightDialog{open: f.open, profile: a.PrefsPath, source: th, tab: ui.NewSignal(0), scope: ui.NewSignal(0), text: ui.NewSignal(""), seq: f.seq}
	f.open.Set(true)
	a.fetchInsights("preview")
}

func (a *App) fetchInsights(action string) {
	f := &a.insights
	if f.source == nil || f.source != a.activeThread() || f.profile != a.PrefsPath || f.busy == "continue" {
		return
	}
	if f.cancel != nil {
		f.cancel()
	}
	f.seq++
	seq, id := f.seq, f.source.ID
	f.busy, f.problem = action, ""
	in := core.InsightCommand{Action: action, Chinese: strings.HasPrefix(a.lang(), "zh"), Revision: f.preview.Revision}
	timeout := 40 * time.Second
	switch action {
	case "analysis":
		in.Scope = []string{"session", "project", "workflows"}[f.scope.Peek()]
		f.report = nil
	case "refine":
		in.Text, in.Planner = f.text.Peek(), f.preview.Planner
		timeout = 145 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	f.cancel = cancel
	a.markOverlays()
	go func() {
		defer cancel()
		page, err := core.SessionInsights(ctx, &desktopRemoteAdapter{app: a}, id, in)
		a.runOnUI(func() {
			if f.seq != seq || !f.open.Peek() {
				return
			}
			f.busy = ""
			defer a.markOverlays()
			if a.PrefsPath != f.profile || f.source != a.activeThread() {
				f.open.Set(false)
				return
			}
			if err != nil {
				f.problem = "insight.error"
				if action == "refine" {
					f.problem = "rules.aiError"
				}
				return
			}
			switch action {
			case "analysis":
				f.report = page.Report
			case "refine":
				f.text.Set(page.Summary)
			case "preview":
				f.preview = page
				f.text.Set(page.Summary)
			case "continue":
				f.open.Set(false)
				a.selectThread(page.NewThread)
				if tab := a.activeTab(); tab != nil && tab.ThreadID == page.NewThread && tab.ensureComposerSig().Peek() == "" {
					tab.ComposerInput = f.text.Peek()
					tab.ensureComposerSig().Set(tab.ComposerInput)
				}
				a.Sync()
			}
		})
	}()
}

func (a *App) renderInsights(p components.Palette) {
	f := &a.insights
	if f.open == nil {
		f.open = ui.NewSignal(false)
	}
	components.Modal(p, f.open, 640, "", func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			if f.source == nil {
				return
			}
			tr := func(k string) string { return a.t("insight." + k) }
			note := func(text string) { ui.Text(text).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(p.TextSecondary)) }
			row := func(children func()) {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(children)
			}
			row(func() {
				ui.Text(tr("title")).Style(s.FontWeight(components.WeightMedium), s.FontSize(15), s.TextColor(p.Text))
				ui.Text(f.source.displayTitle()).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(p.TextMuted), s.FontSize(12))
				components.GhostButton(p, a.t("turnReview.refresh"), nil, p.Link, false).Key("insight-refresh").Disabled(func() bool { return f.busy != "" }).OnClick(func() {
					if f.tab.Peek() == 1 {
						a.fetchInsights("analysis")
					} else {
						a.fetchInsights("preview")
					}
				})
			})
			components.SegmentedOnChange(p, f.tab, true, func(idx int) {
				if idx == 1 {
					a.fetchInsights("analysis")
					return
				}
				if f.busy == "continue" {
					return
				}
				if f.cancel != nil {
					f.cancel()
				}
				f.seq++
				f.busy, f.problem = "", ""
				if f.preview.Revision == "" {
					a.fetchInsights("preview")
				} else {
					a.markOverlays()
				}
			}, tr("compact"), tr("analysis"))
			if f.tab.Get() == 1 && f.source.RepoID != "" {
				components.SegmentedOnChange(p, f.scope, true, func(_ int) { a.fetchInsights("analysis") }, tr("session"), tr("project"), tr("workflows"))
			}
			if f.problem != "" {
				ui.Text(a.t(f.problem)).Style(s.FontSize(12), s.TextColor(p.Warning))
			}
			if f.busy != "" {
				note(a.t("rules.waiting"))
			} else if f.tab.Get() == 1 {
				if f.report != nil {
					a.renderModelReport(p, f.report, note)
				}
			} else if f.preview.Revision != "" {
				v := f.preview
				if v.Summary == "" {
					note(tr("empty"))
				} else {
					ui.Dynamic(func() {
						count := utf8.RuneCountInString(f.text.Get())
						stats := fmt.Sprintf("%s  %d → %d", tr("chars"), v.Characters, count)
						if v.Characters > count {
							stats += fmt.Sprintf("  (−%.0f%%)", 100*float64(v.Characters-count)/float64(v.Characters))
						}
						if v.ContextWindow > 0 {
							stats += fmt.Sprintf("     ·     %s  %.1f%%", tr("context"), 100*float64(v.ContextUsed)/float64(v.ContextWindow))
						}
						note(stats)
					})
					components.TextArea(p, "insight-summary", f.text, tr("compact")).Lines(8, 13).Label(tr("compact"))
					note(tr("hint"))
					if !v.Ready {
						note(tr("busy"))
					} else if v.Planner != "" {
						note(tr("aiHint"))
					}
				}
			}
			row(func() {
				components.GhostButton(p, a.t("rules.cancel"), nil, p.Link, false).Key("insight-cancel").Disabled(func() bool { return f.busy == "continue" }).OnClick(func() {
					if f.cancel != nil {
						f.cancel()
					}
					f.seq++
					if f.busy == "refine" {
						f.busy = ""
						a.markOverlays()
						return
					}
					f.open.Set(false)
				})
				if f.busy != "" || f.tab.Get() != 0 || f.preview.Summary == "" {
					return
				}
				ui.Spacer()
				components.GhostButton(p, tr("restore"), nil, p.Link, false).Key("insight-restore").Disabled(func() bool { return f.text.Get() == f.preview.Summary }).OnClick(func() { f.text.Set(f.preview.Summary) })
				if f.preview.Planner != "" {
					components.SecondaryButton(p, tr("refine")+" · "+f.preview.Planner, icons.sparkles).Key("insight-refine").Disabled(func() bool {
						return !f.preview.Ready || strings.TrimSpace(f.text.Get()) == "" || utf8.RuneCountInString(f.text.Get()) > 6000
					}).OnClick(func() { a.fetchInsights("refine") })
				}
				components.PrimaryButton(p, tr("continue"), icons.branch).Key("insight-new").Disabled(func() bool { return !f.preview.Ready || strings.TrimSpace(f.text.Get()) == "" }).OnClick(func() { a.fetchInsights("continue") })
			})
		})
	})
}

func (a *App) renderModelReport(p components.Palette, r *core.ModelReport, note func(string)) {
	tr := func(k string) string { return a.t("insight." + k) }
	if r.Partial {
		note(tr("partial"))
	}
	if len(r.Models) == 0 {
		note(tr("none"))
		return
	}
	unit := "units"
	if r.Scope == "workflows" {
		unit = "nodes"
	}
	note(tr(unit) + " " + tr("coverage"))

	cell := func(text string, width int, head bool) {
		label := ui.Text(text).Style(s.FontFeatures(components.TabularNums), s.SingleLine(true), s.MinWidth(0))
		if head {
			label.Style(s.FontSize(11), s.TextColor(p.TextSecondary))
		} else {
			label.Style(s.FontSize(13), s.TextColor(p.Text), s.FontWeight(components.WeightMedium))
		}
		if width == 0 {
			label.Style(s.Grow(1))
		} else {
			label.Style(s.Width(float32(width)), s.NoShrink(true))
		}
	}
	line := func(render func()) { ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(render) }
	stats := func(n core.ModelStats, total bool) {
		name := n.Model
		if name == "" {
			name = tr("unknown")
		} else if name == "mixed" {
			name = tr("mixed")
		}
		if total {
			name = tr("total")
		}
		metric := func(v string, count int) string {
			if count == 0 {
				return "—"
			}
			if count < n.Completed {
				return fmt.Sprintf("%s (%d)", v, count)
			}
			return v
		}
		line(func() {
			cell(name, 0, false)
			cell(fmt.Sprintf("%d / %d", n.Succeeded, n.Completed), 119, false)
			cell(metric(fmt.Sprintf("%.1fs", float64(n.DurationMS)/float64(max(1, n.Timed))/1000), n.Timed), 93, false)
			cell(metric(fmt.Sprintf("$%.4f", n.Cost), n.Priced), 113, false)
			cell(metric(formatUsageCompactTokens(n.Tokens), n.Metered), 83, false)
		})
		bits := []string{}
		if !total && n.Provider != "" {
			bits = append(bits, n.Provider)
		}
		if n.Completed > 0 {
			bits = append(bits, fmt.Sprintf("%.0f%%", float64(n.Succeeded)*100/float64(n.Completed)))
		}
		for j, num := range []int{n.Failed, n.Stopped, n.Pending, n.Skipped} {
			if num > 0 {
				bits = append(bits, fmt.Sprintf("%s %d", tr([]string{"failure", "stop", "pending", "skip"}[j]), num))
			}
		}
		if n.Estimated > 0 {
			bits = append(bits, tr("estimate"))
		}
		if len(bits) > 0 {
			note(strings.Join(bits, "  ·  "))
		}
	}
	line(func() {
		cell(a.t("model.pickerTitle"), 0, true)
		cell(tr("rate"), 119, true)
		cell(tr("avg"), 93, true)
		cell(tr("cost"), 113, true)
		cell("Token", 83, true)
	})
	ui.Column().Style(s.Width(s.Fill), s.Padding(7, 0), s.Gap(4)).Children(func() { stats(r.Total, true) })
	components.Divider(p)
	ui.ScrollView().Key("insight-models-"+r.Scope).Style(s.Width(s.Fill), s.MaxHeight(265)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			for j, n := range r.Models {
				if j > 0 {
					components.Divider(p)
				}
				stats(n, false)
			}
		})
	})
}

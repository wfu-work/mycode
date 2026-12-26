package mycodeui

import (
	"context"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mycode/internal/components"
	"mycode/internal/core"
)

type projectRuleDialog struct {
	cross                                              *ui.Signal[bool]
	ai                                                 bool
	cancel                                             context.CancelFunc
	open                                               *ui.Signal[bool]
	tab                                                *ChatTab
	thread, profile, original, source, editID, confirm string
	goal, check, target, text, keys, scope             *ui.Signal[string]
	duration                                           *ui.Signal[string]
	current                                            core.RulePage
	selected                                           map[string]*ui.Signal[bool]
	seq                                                int
	busy, editing, failed                              bool
	query, child                                       string
}

func (f *projectRuleDialog) edit(rule core.ProjectRule) {
	f.editID = rule.ID
	f.editing = true
	f.text = ui.NewSignal(rule.Text)
	f.keys = ui.NewSignal(rule.Keywords)
	f.scope = ui.NewSignal(rule.Scope)
	if rule.ID != "" {
		f.duration = ui.NewSignal("keep")
		f.source = ""
	} else {
		f.duration = ui.NewSignal("forever")
	}
}

func (a *App) openRules(tab *ChatTab, th *Thread, source, text string) {
	if tab == nil || th == nil || tab.ThreadID != th.ID {
		return
	}
	f := &a.rulesDialog
	if f.open == nil {
		f.open = ui.NewSignal(false)
	}
	draft := tab.ensureComposerSig().Peek()
	if f.cancel != nil {
		f.cancel()
	}
	*f = projectRuleDialog{cross: ui.NewSignal(false), open: f.open, seq: f.seq, tab: tab, thread: th.ID, profile: a.PrefsPath, source: source, original: draft,
		goal: ui.NewSignal(draft), check: ui.NewSignal(""), target: ui.NewSignal("")}
	if source != "" {
		runes := []rune(strings.TrimSpace(text))
		f.edit(core.ProjectRule{Text: string(runes[:min(len(runes), 2000)]), Scope: "project"})
	}
	f.open.Set(true)
	a.fetchRules("list")
}

func (a *App) fetchRules(action string) {
	f := &a.rulesDialog
	if f.busy || f.profile != a.PrefsPath || f.tab == nil || f.thread != f.tab.ThreadID {
		return
	}
	in := core.RuleCommand{Action: action, Revision: f.current.Revision, Query: f.goal.Peek(), Target: f.target.Peek(), Chinese: strings.HasPrefix(a.lang(), "zh")}
	switch action {
	case "save", "extract":
		in.ID, in.Source, in.Text, in.Keywords, in.Scope = f.editID, f.source, f.text.Peek(), f.keys.Peek(), f.scope.Peek()
		in.Days = map[string]int{"keep": -1, "month": 30}[f.duration.Peek()]
	case "delete":
		in.ID = f.confirm
	case "apply", "draft", "plan":
		if f.tab.ensureComposerSig().Peek() != f.original {
			f.failed = true
			a.markOverlays()
			return
		}
		in.Check = f.check.Peek()
		in.CrossReview = action != "apply" && f.current.CanCross && f.cross != nil && f.cross.Peek()
		for _, rule := range f.current.Rules {
			if sig := f.selected[rule.ID]; sig != nil && sig.Peek() {
				if in.Query != f.query || in.Target != f.child {
					f.failed = true
					a.markOverlays()
					return
				}
				in.Selected = append(in.Selected, rule.ID)
			}
		}
	}
	f.ai = action == "plan" || action == "extract"
	timeout := 20 * time.Second
	if f.ai {
		in.Planner = f.current.Planner
		timeout = 145 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	f.cancel = cancel
	f.seq++
	seq, id := f.seq, f.thread
	f.busy, f.failed = true, false
	a.markOverlays()
	go func() {
		defer cancel()
		page, err := core.ProjectRules(ctx, &desktopRemoteAdapter{app: a}, id, in)
		a.runOnUI(func() {
			if f.seq != seq || a.PrefsPath != f.profile || !f.open.Peek() {
				return
			}
			defer a.markOverlays()
			f.busy = false
			if err != nil || f.tab.ThreadID != id {
				f.failed = true
				return
			}
			if page.Suggestion != nil {
				f.text.Set(page.Suggestion.Text)
				f.keys.Set(page.Suggestion.Keywords)
				return
			}
			if action == "apply" {
				if f.tab.ensureComposerSig().Peek() != f.original {
					f.failed = true
					return
				}
				next := strings.TrimSpace(in.Query + "\n\n" + page.Context)
				f.tab.ComposerInput = next
				f.tab.ensureComposerSig().Set(next)
				f.open.Set(false)
				a.markChat()
				return
			}
			if page.Draft != nil {
				if f.tab.ensureComposerSig().Peek() != f.original {
					f.failed = true
					return
				}
				f.open.Set(false)
				a.openWorkflowPanel()
				w := &a.workflows
				if w.library != nil {
					w.library.replace = draftFromWorkflow(*page.Draft)
					w.run.Set("")
					bumpSig(w.rev)
				}
				return
			}
			if action == "save" || action == "delete" {
				f.editing = false
				f.source = ""
				f.confirm = ""
			}
			f.current = page
			f.query, f.child = in.Query, in.Target
			f.selected = map[string]*ui.Signal[bool]{}
			for _, rule := range page.Rules {
				if rule.Matched {
					f.selected[rule.ID] = ui.NewSignal(true)
				}
			}
		})
	}()
}

func (a *App) renderRulesDialog(p components.Palette) {
	f := &a.rulesDialog
	if f.open == nil {
		f.open = ui.NewSignal(false)
	}
	components.Modal(p, f.open, 560, "", func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			if f.goal == nil {
				return
			}
			tr := func(k string) string { return a.t("rules." + k) }
			note := func(t string) { ui.Text(t).Style(s.FontSize(12), s.TextColor(p.TextSecondary), s.Width(s.Fill)) }
			btn := func(id, label string, fn func()) {
				components.GhostButton(p, label, nil, p.Link, false).Key("rules-" + id).Disabled(func() bool { return f.busy }).OnClick(fn)
			}
			row := func(render func()) {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(render)
			}
			title := "title"
			if f.editing {
				title = "saveAs"
			}
			row(func() {
				ui.Text(tr(title)).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.TextColor(p.Text))
				ui.Text(f.current.Project).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.SingleLine(true), s.TextColor(p.TextMuted))
				btn("refresh", a.t("turnReview.refresh"), func() { a.fetchRules("list") })
			})
			components.Divider(p)
			if f.failed {
				key := "error"
				if f.ai {
					key = "aiError"
				}
				ui.Text(tr(key)).Style(s.FontSize(12), s.TextColor(p.Warning))
			}
			if f.busy {
				if f.ai {
					row(func() {
						note(tr("waiting"))
						components.GhostButton(p, tr("cancel"), nil, p.Link, false).Key("rules-stop").OnClick(func() { f.cancel(); f.seq++; f.busy = false; a.markOverlays() })
					})
				} else {
					note("…")
				}
				return
			}
			scopeLabel := func(k string) string {
				if strings.HasPrefix(k, "child:") {
					return strings.TrimPrefix(k, "child:")
				}
				if k == "" {
					return tr("project")
				}
				return tr(k)
			}
			if f.editing {
				components.TextArea(p, "rules-text", f.text, tr("title")).Lines(4, 7).Label(tr("title"))
				components.TextField(p, "rules-keys", f.keys, tr("keywords")).Label(tr("keywords")).Style(s.Height(34))
				choices := []string{"project", "worktree"}
				for _, c := range f.current.Children {
					choices = append(choices, "child:"+c)
				}
				row(func() {
					ui.Text(tr("scope")).Style(s.FontSize(12), s.TextColor(p.TextSecondary))
					ui.SelectNamed(f.scope, choices, scopeLabel).Key("rules-scope").Label(tr("scope")).Style(workflowSelectStyle(p), s.Width(185))
					ui.Spacer()
					durations := []string{"forever", "month"}
					if f.editID != "" {
						durations = append(durations, "keep")
					}
					ui.Text(tr("expiry")).Style(s.FontSize(12), s.TextColor(p.TextSecondary))
					ui.SelectNamed(f.duration, durations, tr).Key("rules-expiry").Label(tr("expiry")).Style(workflowSelectStyle(p), s.Width(136))
				})
				if f.editID == "" && f.current.Planner != "" {
					note(tr("extractHint"))
				}
				if f.source != "" {
					note(tr("source") + " · " + f.source)
				}
				row(func() {
					if f.editID == "" && f.current.Planner != "" {
						btn("extract", tr("extract")+" · "+f.current.Planner, func() { a.fetchRules("extract") })
					}
					btn("cancel", tr("cancel"), func() { f.editing = false; f.source = ""; a.markOverlays() })
					ui.Spacer()
					components.PrimaryButton(p, tr("save"), icons.check).Key("rules-save").OnClick(func() { a.fetchRules("save") })
				})
				return
			}
			components.TextArea(p, "rules-goal", f.goal, tr("goal")).Lines(2, 3).Label(tr("goal"))
			row(func() {
				if len(f.current.Children) > 0 {
					ui.SelectNamed(f.target, append([]string{""}, f.current.Children...), func(v string) string {
						if v == "" {
							return tr("project")
						}
						return v
					}).Key("rules-target").Style(workflowSelectStyle(p), s.Width(175))
				}
				btn("match", tr("match"), func() { a.fetchRules("list") })
				ui.Spacer()
				btn("add", tr("add"), func() { f.edit(core.ProjectRule{Scope: "project"}); a.markOverlays() })
			})
			note(tr("selected"))
			if len(f.current.Rules) == 0 && len(f.current.Suggestions) == 0 {
				note(tr("noRules"))
			} else {
				ui.ScrollView().Key("rules-list").Style(s.Width(s.Fill), s.MaxHeight(170)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						if len(f.current.Suggestions) > 0 {
							note(tr("candidates"))
						}
						for _, suggestion := range f.current.Suggestions {
							row(func() {
								ui.Text(suggestion.Text).Style(s.Grow(1), s.MinWidth(0), s.TextColor(p.Text), s.FontSize(13))
								btn("adopt-"+suggestion.SourceMessage, tr("adopt"), func() { f.edit(suggestion); f.source = suggestion.SourceMessage; a.markOverlays() })
							})
						}
						for _, r := range f.current.Rules {
							ui.Column().Key("rule-"+r.ID).Style(s.Width(s.Fill), s.Padding(9), s.Radius(8), s.Gap(4), s.Background(p.SurfaceMuted)).Children(func() {
								row(func() {
									if sig := f.selected[r.ID]; sig != nil {
										components.Switch(p, "rules-on-"+r.ID, sig, r.Text)
									}
									status := scopeLabel(r.Scope)
									if r.Expired {
										status += " · " + tr("expired")
									} else if r.Expires > 0 {
										status += " · " + time.Unix(r.Expires, 0).Format("2006-01-02")
									}
									ui.Text(status).Style(s.TextColor(p.TextSecondary), s.FontSize(12), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
									if f.confirm == r.ID {
										btn("cancel-"+r.ID, tr("cancel"), func() { f.confirm = ""; a.markOverlays() })
										components.SecondaryButton(p, tr("remove"), icons.trash).Key("rules-confirm-" + r.ID).OnClick(func() { a.fetchRules("delete") })
									} else {
										btn("edit-"+r.ID, tr("edit"), func() { f.edit(r); a.markOverlays() })
										btn("remove-"+r.ID, tr("remove"), func() { f.confirm = r.ID; a.markOverlays() })
									}
								})
								ui.Text(r.Text).Style(s.FontSize(13), s.TextColor(p.Text), s.Width(s.Fill))
								if r.Keywords != "" {
									note(r.Keywords)
								}
								if r.SourceMessage != "" {
									note(tr("source") + " · " + r.SourceThread + " / " + r.SourceMessage)
								}
							})
						}
					})
				})
			}
			if f.current.CanPlan {
				components.TextField(p, "rules-check", f.check, tr("check")).Label(tr("check")).Style(s.Height(32))
				if f.current.CanCross && f.cross != nil {
					row(func() {
						components.Switch(p, "rules-cross", f.cross, tr("cross"))
						ui.Text(tr("cross")).Style(s.FontSize(12), s.TextColor(p.TextSecondary))
					})
				}
				note(tr("hint"))
				if f.current.Planner != "" {
					note(tr("planHint"))
				}
			}
			row(func() {
				btn("close", tr("cancel"), func() { f.open.Set(false) })
				ui.Spacer()
				changed := func() bool { return f.goal.Get() != f.query || f.target.Get() != f.child }
				if f.current.CanPlan {
					canNotPlan := func() bool {
						if f.target.Get() != "" || strings.TrimSpace(f.goal.Get()) == "" {
							return true
						}
						for _, r := range f.current.Rules {
							if (changed() || r.Scope != "project") && f.selected[r.ID] != nil && f.selected[r.ID].Get() {
								return true
							}
						}
						return false
					}
					if f.current.Planner != "" {
						components.SecondaryButton(p, tr("plan")+" · "+f.current.Planner, nil).Key("rules-plan").Disabled(canNotPlan).OnClick(func() { a.fetchRules("plan") })
					}
					components.SecondaryButton(p, tr("draft"), icons.branch).Key("rules-draft").Disabled(canNotPlan).OnClick(func() { a.fetchRules("draft") })
				}
				components.PrimaryButton(p, tr("apply"), icons.check).Key("rules-apply").Disabled(func() bool {
					if changed() {
						return true
					}
					for _, sig := range f.selected {
						if sig.Get() {
							return false
						}
					}
					return true
				}).OnClick(func() { a.fetchRules("apply") })
			})
		})
	})
}

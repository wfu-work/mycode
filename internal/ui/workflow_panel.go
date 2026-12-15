package mycodeui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"mycode/internal/components"
	"mycode/internal/contract/task"
	"mycode/internal/core"
	"mycode/internal/core/workflow"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type workflowPanel struct {
	workflowBackground
	worktree          workflowTreePanel
	library           *workflowLibrary
	open              *ui.Signal[bool]
	run               *ui.Signal[string]
	rev, history      *ui.Signal[int]
	graphScroll       *ui.ScrollState
	draft             *workflowDraft
	selected, problem string
	profile           string
	submitting        bool
}

func (w *workflowPanel) choose(id string) {
	w.selected, w.problem = id, ""
	bumpSig(w.rev)
}

func (a *App) workflowChanged() {
	w := &a.workflows
	if w.open != nil && w.open.Peek() {
		bumpSig(w.history)
		if w.run.Peek() != "" {
			bumpSig(w.rev)
		}
	}
}

func (a *App) openWorkflowPanel() {
	if a.ShowOnboarding {
		return
	}
	a.CloseTaskOverview()
	a.ClosePluginPopover()
	a.closeTopBarMenu()
	a.closeModelPicker()
	w := &a.workflows
	if w.draft == nil || w.profile != a.PrefsPath {
		a.flushWorkflowDraft()
		w.profile = a.PrefsPath
		w.background = false
		w.run.Set("")
		w.choose("")
		a.openWorkflowLibrary(w.profile)
		w.graphScroll = ui.NewScrollState()
	}
	w.library.manage = false
	w.library.replace = nil
	w.library.confirmDelete = 0
	a.refreshWorkflowBackground()
	for _, g := range a.workflowRuns() {
		if !g.Paused && (g.Status == task.Running || g.Status == task.Waiting) {
			w.run.Set(g.ID)
			break
		}
	}
	w.open.Set(true)
}

func (a *App) addWorkflowTask(parent string) {
	w := &a.workflows
	id := w.draft.add(a.preferredAgent(a.selectableAgents()).Provider, parent)
	w.choose(id)
	// The layout wraps at two cards regardless of width.
	rects, _ := layoutWorkflow(a.workflowGraphDraft(w.draft), 400)
	w.graphScroll.ScrollTo(0, max(0, rects[id].Y-workflowRowStep))
}

func (a *App) startWorkflow() {
	w := &a.workflows
	if w.submitting {
		return
	}
	spec, id, key := a.workflowInput(w.draft)
	if key != "" {
		if id != "" {
			w.selected = id
		}
		w.problem = key
		bumpSig(w.rev)
		return
	}
	a.submitWorkflow(spec, "", "start")
}

// Capture the selected host before leaving the UI thread. Each action may
// synchronously persist a checkpoint, including for a still-queued graph.
func (a *App) submitWorkflow(spec workflow.Spec, id, action string) {
	w := &a.workflows
	if w.submitting || w.profile != a.PrefsPath {
		return
	}
	w.problem = ""
	w.submitting = true
	bumpSig(w.rev)
	service := a.workflowControl()
	profile, background := w.profile, w.background
	go func() {
		var result workflow.Snapshot
		var err error
		switch action {
		case "cancel":
			err = service.Cancel(id)
		case "pause":
			result, err = service.Pause(context.Background(), id)
		case "resume":
			result, err = service.Resume(context.Background(), id)
		case "start":
			result, err = service.Start(context.Background(), spec)
		default:
			err = core.ErrWorkflowInvalid
		}
		a.postOnUI(func() {
			if a.closing.Load() {
				return
			}
			w.submitting = false
			if profile != w.profile || background != w.background || a.PrefsPath != profile {
				bumpSig(w.rev)
				return
			}
			switch {
			case err == nil && action != "start":
			case err == nil:
				w.run.Set(result.ID)
				w.selected = ""
			case errors.Is(err, core.ErrWorkflowResume):
				w.problem = "workflow.resumeError"
			case action != "start":
				w.problem = "workflow.controlError"
			case errors.Is(err, core.ErrWorkflowBusy):
				w.problem = "workflow.busy"
			case errors.Is(err, core.ErrWorkflowInvalid):
				w.problem = "workflow.invalid"
			default:
				w.problem = "workflow.startError"
			}
			a.refreshWorkflowBackground()
			bumpSig(w.history)
			bumpSig(w.rev)
		})
	}()
}

func (a *App) renderWorkflowPanel(pal components.Palette) {
	w := &a.workflows
	if w.open == nil {
		w.open = ui.NewSignal(false)
		w.run = ui.NewSignal("")
	}
	ui.DialogBase(w.open, func(backdrop, panel ui.Element) {
		ui.Effect(func() {
			trackRev(&w.rev)
			if w.draft != nil && w.library != nil && !w.library.loading && !w.library.loadFailed && w.library.path != "" {
				a.persistWorkflowDraft(w.library, w.draft.data())
			}
		})
		backdrop.Style(s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(0, 0, 0, 0.42))), s.Align(s.Center), s.Justify(s.Center), components.ModalBackdropTransition)
		viewport := a.uiCtx.Size()
		width := func() float32 { return min(1020, viewport.Get().Width-40) }
		panel.Key("workflow-panel").Label(a.t("workflow.title")).Style(
			s.Width(width), s.Height(func() float32 { return min(696, viewport.Get().Height-40) }),
			s.Background(pal.Surface), s.Radius(components.RadiusSurface), s.BorderWidth(1), s.BorderColor(pal.Border),
			s.Shadow(s.BoxShadow{Y: 16, Blur: 40, Color: pal.ShadowSoft}), s.Overflow(s.Clip), components.ModalPanelTransition,
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(56), s.NoShrink(true), s.Padding(0, 18), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Icon(icons.branch).Style(s.FontSize(18), s.TextColor(pal.TextSecondary))
				ui.Text(a.t("workflow.title")).Style(s.Grow(1), s.FontSize(15), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				a.renderWorkflowNavigation(pal)
				components.IconButton(pal, a.t("menu.close"), icons.closeX, false).Key("workflow-close").OnClick(func() { w.open.Set(false) })
			})
			components.Divider(pal)
			ui.Dynamic(func() {
				trackRev(&w.rev)
				_ = a.sig.locale.Get()
				runID := w.run.Get()
				if w.library.loading {
					components.StatusPill(pal.SurfaceMuted, pal.TextSecondary, nil, true, a.t("workflow.loading"))
					return
				}
				if w.library.manage || w.library.replace != nil {
					a.renderWorkflowTemplates(pal)
					return
				}
				if w.library.loadFailed {
					workflowLabel(pal, a.t("workflow.loadFailed"))
				}
				if runID != "" {
					g, err := a.workflowRun(runID)
					if err == nil {
						a.renderWorkflowBody(pal, width()-2, &g)
						return
					}
				}
				a.renderWorkflowBody(pal, width()-2, nil)
			})
		})
	})
}

func workflowSelectStyle(pal components.Palette) s.Attr {
	return s.Of(s.Width(s.Fill), s.MinWidth(0), s.Height(34), s.Padding(0, 10), s.Radius(components.RadiusControl), s.BorderColor(pal.Border), s.Background(pal.Background), s.TextColor(pal.Text), s.FontSize(12), s.Justify(s.SpaceBetween))
}

func workflowLabel(pal components.Palette, text string) {
	ui.Text(text).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.SingleLine(true), s.MinWidth(0))
}

func workflowField(pal components.Palette, caption string, grow float32, body func()) {
	ui.Column().Style(s.Basis(0), s.Grow(grow), s.MinWidth(0), s.Gap(6)).Children(func() { workflowLabel(pal, caption); body() })
}

func workflowInputField(pal components.Palette, key, label, placeholder string, value *ui.Signal[string], grow float32) {
	workflowField(pal, label, grow, func() {
		components.TextField(pal, "workflow-input-"+key, value, placeholder).Label(label).Style(s.Height(34))
	})
}

func (a *App) renderWorkflowBody(pal components.Palette, width float32, run *workflow.Snapshot) {
	w := &a.workflows
	d := w.draft
	leftWidth := width * 0.48
	selected := 0
	if run == nil {
		for i, n := range d.nodes {
			if n.id == w.selected {
				selected = i
				break
			}
		}
		a.renderWorkflowLimits(pal)
	} else {
		for i, n := range run.Nodes {
			if n.ID == w.selected {
				selected = i
				break
			}
		}
		a.renderWorkflowUsage(pal, *run)
	}
	components.Divider(pal)
	ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Width(leftWidth), s.Height(s.Fill), s.Background(pal.Stage)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(14, 18, 6, 18), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(a.t("workflow.graph")).Style(s.FontSize(13), s.Grow(1), s.TextColor(pal.Text), s.FontWeight(components.WeightMedium), s.SingleLine(true))
				if run == nil {
					components.SecondaryButton(pal, a.t("workflow.add"), icons.plus).Key("workflow-add").Disabled(len(d.nodes) >= workflow.MaxNodes).OnClick(func() {
						a.addWorkflowTask("")
					})
				}
			})
			ui.ScrollView().Key("workflow-canvas").TrackScroll(w.graphScroll).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Dynamic(func() {
					var nodes []workflow.NodeState
					if run == nil {
						nodes = a.workflowGraphDraft(d)
					} else {
						nodes = run.Nodes
					}
					if len(nodes) > 0 {
						a.renderWorkflowGraph(pal, nodes, leftWidth, nodes[selected].ID)
					}
				})
			})
			if run == nil {
				ui.Row().Style(s.Width(s.Fill), s.Padding(12, 16), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
					components.GhostButton(pal, a.t("workflow.follow"), icons.arrowDown, pal.TextSecondary, false).Key("workflow-follow").Disabled(len(d.nodes) >= workflow.MaxNodes).OnClick(func() {
						a.addWorkflowTask(d.nodes[selected].id)
					})
				})
			}
		})
		ui.ScrollView().Key("workflow-inspector").Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(16), s.Padding(20, 24)).Children(func() {
				if run == nil {
					a.renderWorkflowEditor(pal, selected)
				} else if len(run.Nodes) > 0 {
					a.renderWorkflowNode(pal, *run, selected)
				}
			})
		})
	})
	components.Divider(pal)
	ui.Row().Style(s.Width(s.Fill), s.Padding(12, 20), s.Align(s.Center), s.Gap(12), s.NoShrink(true)).Children(func() {
		if run == nil {
			ink := pal.TextSecondary
			if w.problem != "" {
				ink = pal.Danger
			}
			ui.Text(func() string {
				if w.problem != "" {
					return a.t(w.problem)
				}
				if d.repo.Get() != "" {
					return a.t("workflow.worktrees")
				}
				return a.t("workflow.limitsHint")
			}).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(ink))
			start := "workflow.start"
			if w.background {
				start = "workflow.startBackground"
			}
			components.PrimaryButton(pal, a.t(start), icons.resume).Key("workflow-start").Disabled(w.submitting).OnClick(a.startWorkflow)
		} else {
			components.GhostButton(pal, a.t("workflow.edit"), icons.arrowLeft, pal.TextSecondary, false).Key("workflow-edit").OnClick(func() { w.run.Set(""); w.choose("") })
			if spec, err := a.workflowSpec(run.ID); err == nil {
				components.SecondaryButton(pal, a.t("workflow.duplicate"), icons.copyIcon).Key("workflow-copy").OnClick(func() {
					w.library.replace = draftFromWorkflow(spec)
					w.choose("")
				})
			}
			if w.problem != "" {
				ui.Text(a.t(w.problem)).Style(s.FontSize(12), s.TextColor(pal.Danger), s.Grow(1), s.MinWidth(0))
			} else if run.Paused {
				ui.Text(a.t("workflow.pauseHint")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.Grow(1), s.MinWidth(0))
			} else if run.ResumeAvailable {
				ui.Text(a.t("workflow.resumeHint")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.Grow(1), s.MinWidth(0))
			} else {
				ui.Box().Style(s.Grow(1))
			}
			if run.FinishedAt.IsZero() {
				if run.Paused {
					components.PrimaryButton(pal, a.t("workflow.continue"), icons.resume).Key("workflow-continue").Disabled(w.submitting).OnClick(func() {
						a.submitWorkflow(workflow.Spec{}, run.ID, "resume")
					})
				} else {
					components.SecondaryButton(pal, a.t("workflow.pause"), icons.pause).Key("workflow-pause").Tooltip(a.t("workflow.pauseHint")).Disabled(w.submitting || run.Reason != "").OnClick(func() {
						a.submitWorkflow(workflow.Spec{}, run.ID, "pause")
					})
				}
				components.SecondaryButton(pal, a.t("workflow.stop"), icons.stopSquare).Key("workflow-stop").Disabled(w.submitting).OnClick(func() {
					a.submitWorkflow(workflow.Spec{}, run.ID, "cancel")
				})
			} else if run.ResumeAvailable {
				components.PrimaryButton(pal, a.t("workflow.resume"), icons.resume).Key("workflow-resume").Disabled(w.submitting).OnClick(func() {
					a.submitWorkflow(workflow.Spec{}, run.ID, "resume")
				})
			}
		}
	})
}

func (a *App) renderWorkflowLimits(pal components.Palette) {
	d := a.workflows.draft
	ui.Row().Style(s.Width(s.Fill), s.Padding(16, 20), s.Gap(12), s.NoShrink(true)).Children(func() {
		workflowInputField(pal, "title", a.t("workflow.name"), a.t("workflow.title"), d.title, 2)
		workflowField(pal, a.t("settings.general.kpiWorkspace"), 1.8, func() {
			ids := []string{""}
			names := map[string]string{"": a.t("blank.modeQuickChat")}
			for _, r := range a.Repos {
				if !r.IsDemo && !r.NonGit {
					ids = append(ids, r.ID)
					names[r.ID] = r.Name
				}
			}
			ui.SelectNamed(d.repo, ids, func(id string) string { return cmp.Or(names[id], id) }).Key("workflow-repo").Label(a.t("settings.general.kpiWorkspace")).Style(workflowSelectStyle(pal))
		})
		workflowInputField(pal, "priority", a.t("workflow.priority"), "−10…10", d.priority, 1)
		workflowInputField(pal, "parallel", a.t("workflow.parallel"), strconv.Itoa(workflow.DefaultParallelism), d.parallel, 1)
		workflowInputField(pal, "tokens", a.t("workflow.tokens"), a.t("workflow.unlimited"), d.tokens, 1.25)
		workflowInputField(pal, "cost", a.t("workflow.cost"), a.t("workflow.unlimited"), d.cost, 1.2)
	})
}

func (a *App) renderWorkflowEditor(pal components.Palette, index int) {
	w := &a.workflows
	d := w.draft
	n := d.nodes[index]
	id := n.id
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(a.workflowTaskName(index, "")).Style(s.FontSize(14), s.TextColor(pal.Text), s.FontWeight(components.WeightMedium), s.Grow(1))
		if len(d.nodes) > 1 {
			components.IconButton(pal, a.t("workflow.remove"), icons.trash, false).Key("workflow-remove-" + id).Tooltip(a.t("workflow.remove")).OnClick(func() { w.choose(d.remove(id)) })
		}
	})
	components.TextField(pal, "workflow-name-"+id, n.title, a.t("workflow.taskName")).Label(a.t("workflow.taskName"))
	ui.Row().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		workflowField(pal, a.t("newWorktree.agentLabel"), 1, func() {
			var providers []string
			for _, opt := range a.selectableAgents() {
				providers = append(providers, string(opt.Provider))
			}
			ui.SelectNamed(n.provider, providers, func(p string) string {
				if p == "" {
					return a.t("cli.noAvailableAgent")
				}
				return a.providerDisplayName(Provider(p))
			}).Key("workflow-provider-" + id).Label(a.t("newWorktree.agentLabel")).Style(workflowSelectStyle(pal))
			ui.Watch(n.provider.Get, func(p, prev string) {
				if prev != "" && p != prev {
					n.model.Set("")
				}
			})
		})
		workflowInputField(pal, "model-"+id, a.t("model.pickerTitle"), a.t("settings.agents.defaultModel"), n.model, 1)
	})
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		workflowLabel(pal, a.t("workflow.prompt"))
		components.TextArea(pal, "workflow-prompt-"+id, n.prompt, a.t("blank.placeholder")).Lines(3, 6).Label(a.t("workflow.prompt"))
	})
	if len(d.nodes) > 1 {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			workflowLabel(pal, a.t("workflow.deps"))
			blocked := d.downstream(n.id)
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
				for i, other := range d.nodes {
					if i == index {
						continue
					}
					active := slices.Contains(n.deps, other.id)
					title := a.workflowTaskName(i, other.title.Peek())
					ui.ButtonBase().Key("workflow-dep-"+id+"-"+other.id).Label(a.t("workflow.deps")+" · "+title).Disabled(blocked[other.id]).Style(
						s.Padding(6, 8), s.Gap(6), s.Align(s.Center), s.Background(pal.SurfaceMuted), s.Radius(8), s.Hover(s.Background(pal.SurfaceActive)), s.Cursor(s.CursorPointer), s.Disabled(s.Opacity(0.5)),
					).OnClick(func() {
						if active {
							n.unlink(other.id)
						} else {
							n.deps = append(n.deps, other.id)
						}
						w.choose(id)
					}).Children(func() {
						components.SelectionIndicator(pal, active, true, icons.check)
						ui.Text(title).Style(s.FontSize(12), s.TextColor(pal.Text), s.MaxWidth(180), s.SingleLine(true))
					})
				}
			})
			if len(n.deps) > 0 {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
					components.Switch(pal, "workflow-share-"+id, n.share, a.t("workflow.share"))
					ui.Text(a.t("workflow.share")).Style(s.FontSize(12), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0))
				})
			}
		})
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		workflowInputField(pal, "retry-"+id, a.t("workflow.retries"), "0", n.retries, 1)
		workflowInputField(pal, "timeout-"+id, a.t("workflow.timeout"), a.t("workflow.unlimited"), n.timeout, 1)
	})
}

func (a *App) renderWorkflowUsage(pal components.Palette, run workflow.Snapshot) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(16, 20), s.Gap(16), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Text(cmp.Or(run.Title, a.t("workflow.title"))).Style(s.Grow(1), s.MinWidth(0), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.FontSize(14), s.SingleLine(true))
		text, ink := a.workflowStatus(pal, run.Status)
		if run.Paused {
			text, ink = a.t("workflow.paused"), pal.Warning
		} else if run.Reason == "cost_budget" || run.Reason == "token_budget" {
			text, ink = a.t("goal.budgetLimited"), pal.Warning
		}
		components.StatusPill(pal.SurfaceMuted, ink, nil, !run.Paused && run.Status == task.Running, text)
		tokens, cost := strconv.Itoa(run.Usage.TotalTokens), fmt.Sprintf("$%.4f", run.Usage.CostUSD)
		if run.TokenBudget > 0 {
			tokens += " / " + strconv.Itoa(run.TokenBudget)
		}
		if run.CostBudgetUSD > 0 {
			cost += fmt.Sprintf(" / $%g", run.CostBudgetUSD)
		}
		workflowLabel(pal, tokens+" "+a.t("usageModal.metricTokens"))
		workflowLabel(pal, cost)
	})
	a.workflowMetrics(pal, run)
}

func (a *App) renderWorkflowNode(pal components.Palette, run workflow.Snapshot, index int) {
	n := run.Nodes[index]
	title := a.workflowTaskName(index, n.Title)
	ui.Text(title).Style(s.FontWeight(components.WeightMedium), s.FontSize(16), s.TextColor(pal.Text), s.Width(s.Fill), s.SingleLine(true))
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		a.renderProviderIcon(Provider(n.Provider), 18, pal)
		ui.Text(strings.TrimSpace(a.providerDisplayName(Provider(n.Provider))+"   "+n.Model)).Style(s.FontSize(13), s.Grow(1), s.MinWidth(0), s.TextColor(pal.Text), s.SingleLine(true))
		text, ink := a.workflowStatus(pal, n.Status)
		if n.Reason == "timeout" {
			text = a.t("workflow.timedOut")
		}
		components.StatusPill(pal.SurfaceMuted, ink, nil, false, text)
	})
	components.Inset(pal).Style(s.Padding(14), s.Gap(12)).Children(func() {
		row := func(label, value string) {
			ui.Row().Key("workflow-usage-"+label).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
				workflowLabel(pal, a.t(label))
				ui.Box().Style(s.Grow(1))
				ui.Text(value).Style(s.FontSize(12), s.TextColor(pal.Text), s.FontFeatures(components.TabularNums))
			})
		}
		row("workflow.attempts", strconv.Itoa(n.Attempts))
		if !n.StartedAt.IsZero() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				workflowLabel(pal, a.t("workflow.elapsed"))
				ui.Box().Style(s.Grow(1))
				a.workflowElapsed(pal, n.StartedAt, n.FinishedAt)
			})
		}
		if n.Reason != "" {
			row("workflow.reason", a.workflowReason(n.Reason))
		}
		row("usageModal.metricTokens", strconv.Itoa(n.Usage.TotalTokens))
		row("usageModal.metricCost", fmt.Sprintf("$%.4f", n.Usage.CostUSD))
	})
	if len(n.DependsOn) > 0 {
		workflowLabel(pal, a.t("workflow.deps"))
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
			for i, dep := range run.Nodes {
				if slices.Contains(n.DependsOn, dep.ID) {
					components.GhostButton(pal, a.workflowTaskName(i, dep.Title), icons.arrowUp, pal.TextSecondary, true).Key("workflow-parent-" + dep.ID).OnClick(func() { a.workflows.choose(dep.ID) })
				}
			}
		})
		if n.IncludeContext {
			workflowLabel(pal, a.t("workflow.share"))
		}
	}
	if a.workflows.background {
		a.renderBackgroundWorkflowNode(pal, run.ID, n)
	} else if n.ThreadID != "" && a.threadByID(n.ThreadID) != nil {
		components.SecondaryButton(pal, a.t("workflow.open"), icons.chatIcon).Key("workflow-open-thread").OnClick(func() {
			a.workflows.open.Set(false)
			a.ShowSettings = false
			a.selectThread(n.ThreadID)
			a.Sync()
		})
	}
	a.renderWorkflowWorktree(pal, run, n)
}

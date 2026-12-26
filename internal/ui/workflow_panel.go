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
	templateTab       *ui.Signal[int] // 0 = built-in plugin templates, 1 = manual local templates
	rev, history      *ui.Signal[int]
	graphScroll       *ui.ScrollState
	templateScroll    *ui.ScrollState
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

func (a *App) ensureWorkflowSignals() *workflowPanel {
	w := &a.workflows
	if w.open == nil {
		w.open = ui.NewSignal(false)
	}
	if w.run == nil {
		w.run = ui.NewSignal("")
	}
	if w.templateTab == nil {
		w.templateTab = ui.NewSignal(0)
	}
	if w.templateScroll == nil {
		w.templateScroll = ui.NewScrollState()
	}
	return w
}

func (a *App) isWorkflowPageActive() bool {
	return !a.ShowSettings && !a.ShowOnboarding && !a.ShowPluginCenter && a.workflows.open != nil && a.workflows.open.Peek()
}

func (a *App) closeWorkflowPage() {
	if a.workflows.open != nil && a.workflows.open.Peek() {
		a.workflows.open.Set(false)
		a.markScreen()
		a.markSidebar()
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
	a.ShowSettings = false
	a.ShowPluginCenter = false
	w := a.ensureWorkflowSignals()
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
	a.markScreen()
	a.markSidebar()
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

func (a *App) renderWorkflowPage(pal components.Palette) {
	c := ui.Current()
	bar := c.TitleBar()
	w := a.ensureWorkflowSignals()
	if w.draft == nil {
		w.profile = a.PrefsPath
		a.openWorkflowLibrary(w.profile)
		w.graphScroll = ui.NewScrollState()
	}

	ui.Effect(func() {
		trackRev(&w.rev)
		if w.draft != nil && w.library != nil && !w.library.loading && !w.library.loadFailed && w.library.path != "" {
			a.persistWorkflowDraft(w.library, w.draft.data())
		}
	})

	viewport := a.uiCtx.Size()
	pageEl := ui.Column().Key("workflow-panel").Label(a.t("workflow.title")).Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(pal.Background),
		components.PageEnterTransition,
	)
	pageWidth := func() float32 {
		if sz := pageEl.Size().Get(); sz.Width > 0 {
			return sz.Width
		}
		vw := viewport.Get().Width
		if !a.sig.sidebarHidden.Get() {
			vw -= a.sig.sidebarWidth.Get()
		}
		return max(360, vw-12)
	}

	pageEl.Children(func() {
		// Match Scheduled Tasks & Plugin Center pixel-for-pixel: a borderless
		// 24px draggable top strip in floating-card mode with sidebar visible,
		// or full titlebar clearance + expand-sidebar button when sidebar is hidden.
		ui.Row().Key("workflow-drag-strip").DragWindow().Style(
			s.Width(s.Fill),
			s.Height(func() s.Length {
				if a.sig.floatingCanvas.Get() && !a.sig.sidebarHidden.Get() {
					return s.Px(24)
				}
				return s.Px(max(float32(28), bar.Get().Height-6))
			}),
			s.Padding(func() s.Edges {
				padL := float32(16)
				if a.sig.sidebarHidden.Get() {
					if l := bar.Get().Left; l > 0 {
						padL = l + 10
					}
				}
				return s.Pad(0, 16, 0, padL)
			}),
			s.Align(s.Center),
			s.NoShrink(true),
		).Children(func() {
			ui.Show(func() bool { return a.sig.sidebarHidden.Get() }, func() {
				expBtn := ui.ButtonBase().Key("workflow-expand-sb").Label(a.t("tab.toggleSidebarLabel")).Style(
					s.Width(26),
					s.Height(26),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.HoverTransition,
				).OnClick(func() {
					a.SidebarHidden = false
					a.markScreen()
				})
				expBtn.Children(func() {
					ui.Icon(icons.panelLeft).Style(s.FontSize(15), s.TextColor(pal.IconMuted))
				})
			})
		})

		// Hero Page Header matching Scheduled Tasks & Plugin Center (draggable on empty space).
		ui.Row().Key("workflow-header").DragWindow().Style(
			s.Width(s.Fill),
			s.Padding(0, 28, 12, 28),
			s.Gap(12),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.NoShrink(true),
		).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(140), s.Gap(2)).Children(func() {
				ui.Text(a.t("workflow.title")).Style(
					s.FontSize(18),
					s.FontWeight(components.WeightSemibold),
					s.LetterSpacing(components.TrackingHeading),
					s.TextColor(pal.Text),
					s.SingleLine(true),
				)
				ui.Text(a.t("workflow.subtitle")).Style(
					s.FontSize(12),
					s.TextColor(pal.TextMuted),
					s.SingleLine(true),
				)
			})
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				a.renderWorkflowNavigation(pal)
			})
		})

		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Dynamic(func() {
				trackRev(&w.rev)
				_ = a.sig.locale.Get()
				runID := w.run.Get()
				if w.library.loading {
					ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						components.StatusPill(pal.SurfaceMuted, pal.TextSecondary, nil, true, a.t("workflow.loading"))
					})
					return
				}
				if w.library.manage || w.library.replace != nil {
					a.renderWorkflowTemplates(pal)
					return
				}
				if w.library.loadFailed {
					ui.Box().Style(s.Padding(0, 28, 8, 28)).Children(func() {
						workflowLabel(pal, a.t("workflow.loadFailed"))
					})
				}
				if runID != "" {
					g, err := a.workflowRun(runID)
					if err == nil {
						a.renderWorkflowBody(pal, pageWidth(), &g)
						return
					}
				}
				a.renderWorkflowBody(pal, pageWidth(), nil)
			})
		})
	})
}

func workflowCardStyle() s.Attr {
	tok := components.MesoSettingsTokens()
	rim := s.LightDark(s.RGBA(0, 0, 0, 0.075), s.RGBA(255, 255, 255, 0.085))
	return s.Of(
		s.Background(tok.GroupBg),
		s.Radius(12),
		s.BorderWidth(0.5),
		s.BorderColor(rim),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.LightDark(s.RGBA(0, 0, 0, 0.025), s.RGBA(0, 0, 0, 0.14))}),
	)
}

func workflowCanvasCardStyle() s.Attr {
	bg := s.LightDark(s.Hex("#F7F8FA"), s.Hex("#1E1E21"))
	rim := s.LightDark(s.RGBA(0, 0, 0, 0.068), s.RGBA(255, 255, 255, 0.08))
	return s.Of(
		s.Background(bg),
		s.Radius(12),
		s.BorderWidth(0.5),
		s.BorderColor(rim),
		s.Overflow(s.Clip),
	)
}

func workflowSelectStyle(pal components.Palette) s.Attr {
	tok := components.MesoSettingsTokens()
	return s.Of(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Height(32),
		s.Padding(0, 10),
		s.Radius(8),
		s.BorderWidth(1),
		s.BorderColor(tok.InputBorder),
		s.Background(tok.InputBg),
		s.TextColor(pal.Text),
		s.FontSize(12),
		s.Justify(s.SpaceBetween),
		s.Hover(s.Background(tok.InputHoverBg), s.BorderColor(tok.InputHoverBorder)),
		components.HoverTransition,
	)
}

func workflowLabel(pal components.Palette, text string) {
	ui.Text(text).Style(s.FontSize(11.5), s.TextColor(components.MesoSettingsTokens().SectionLabel), s.SingleLine(true), s.MinWidth(0))
}

func workflowField(pal components.Palette, caption string, grow float32, body func()) {
	ui.Column().Style(s.Basis(0), s.Grow(grow), s.MinWidth(0), s.Gap(4)).Children(func() { workflowLabel(pal, caption); body() })
}

func workflowInputField(pal components.Palette, key, label, placeholder string, value *ui.Signal[string], grow float32) {
	workflowField(pal, label, grow, func() {
		components.TextField(pal, "workflow-input-"+key, value, placeholder).Label(label).Style(s.Height(32))
	})
}

func (a *App) renderWorkflowBody(pal components.Palette, width float32, run *workflow.Snapshot) {
	w := &a.workflows
	d := w.draft
	tok := components.MesoSettingsTokens()
	contentW := max(float32(360), width-56)
	maxLeft := float32(364)
	if contentW >= 1120 {
		maxLeft = 420
	}
	leftWidth := max(float32(256), min(maxLeft, contentW*0.36))
	selected := 0
	if run == nil {
		for i, n := range d.nodes {
			if n.id == w.selected {
				selected = i
				break
			}
		}
	} else {
		for i, n := range run.Nodes {
			if n.ID == w.selected {
				selected = i
				break
			}
		}
	}

	ui.Column().Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
		s.Padding(0, 28, 14, 28),
		s.Gap(12),
	).Children(func() {
		if run == nil {
			a.renderWorkflowLimits(pal)
		} else {
			a.renderWorkflowUsage(pal, *run)
		}

		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(14)).Children(func() {
			// Left rounded DAG Canvas Card
			ui.Column().Key("workflow-canvas-card").Style(s.Width(leftWidth), s.Height(s.Fill), workflowCanvasCardStyle()).Children(func() {
				nodeCnt := len(d.nodes)
				if run != nil {
					nodeCnt = len(run.Nodes)
				}
				ui.Row().Style(s.Width(s.Fill), s.Padding(10, 12, 6, 14), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
					ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text(a.t("workflow.graph")).Style(s.FontSize(12.5), s.TextColor(pal.Text), s.FontWeight(components.WeightSemibold), s.SingleLine(true))
						ui.Box().Style(s.Padding(1, 6), s.Radius(components.RadiusPill), s.Background(tok.ControlBg), s.NoShrink(true)).Children(func() {
							ui.Text(strconv.Itoa(nodeCnt)).Style(s.FontSize(10.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.FontFeatures(components.TabularNums), s.SingleLine(true))
						})
					})
					if run == nil {
						components.SecondaryButton(pal, a.t("workflow.add"), icons.plus).Key("workflow-add").Disabled(len(d.nodes) >= workflow.MaxNodes).OnClick(func() {
							a.addWorkflowTask("")
						})
					}
				})
				ui.ScrollView().Key("workflow-canvas").TrackScroll(w.graphScroll).Scrollbars(false).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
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
					ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12, 10, 12), s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(pal.BorderSubtle), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						components.GhostButton(pal, a.t("workflow.follow"), icons.arrowDown, pal.TextSecondary, false).Key("workflow-follow").Disabled(len(d.nodes) >= workflow.MaxNodes).OnClick(func() {
							a.addWorkflowTask(d.nodes[selected].id)
						})
					})
				}
			})

			// Right rounded Node Configuration / Inspector Card
			ui.Box().Key("workflow-inspector-card").Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(s.Fill), workflowCardStyle(), s.Overflow(s.Clip)).Children(func() {
				ui.ScrollView().Key("workflow-inspector").Scrollbars(false).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(14), s.Padding(16, 20)).Children(func() {
						if run == nil {
							a.renderWorkflowEditor(pal, selected)
						} else if len(run.Nodes) > 0 {
							a.renderWorkflowNode(pal, *run, selected)
						}
					})
				})
			})
		})

		// Clean aligned action footer (no harsh full-bleed modal bar)
		ui.Row().Key("workflow-footer").Style(s.Width(s.Fill), s.Padding(2, 2, 0, 2), s.Align(s.Center), s.Gap(12), s.NoShrink(true)).Children(func() {
			if run == nil {
				ink := pal.TextMuted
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
					ui.Text(a.t("workflow.pauseHint")).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.Grow(1), s.MinWidth(0))
				} else if run.ResumeAvailable {
					ui.Text(a.t("workflow.resumeHint")).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.Grow(1), s.MinWidth(0))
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
	})
}

func (a *App) renderWorkflowLimits(pal components.Palette) {
	d := a.workflows.draft
	ui.Column().Key("workflow-config-card").Style(s.Width(s.Fill), workflowCardStyle(), s.Padding(12, 16), s.Gap(10), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
			workflowInputField(pal, "title", a.t("workflow.name"), a.t("workflow.title"), d.title, 2.5)
			workflowField(pal, a.t("settings.general.kpiWorkspace"), 1.5, func() {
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
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
			workflowInputField(pal, "priority", a.t("workflow.priority"), "−10…10", d.priority, 1)
			workflowInputField(pal, "parallel", a.t("workflow.parallel"), strconv.Itoa(workflow.DefaultParallelism), d.parallel, 1)
			workflowInputField(pal, "tokens", a.t("workflow.tokens"), a.t("workflow.unlimited"), d.tokens, 1.2)
			workflowInputField(pal, "cost", a.t("workflow.cost"), a.t("workflow.unlimited"), d.cost, 1.2)
		})
	})
}

func (a *App) renderWorkflowEditor(pal components.Palette, index int) {
	w := &a.workflows
	d := w.draft
	n := d.nodes[index]
	id := n.id
	tok := components.MesoSettingsTokens()
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Box().Style(s.Padding(2, 7), s.Radius(6), s.Background(tok.AccentTint), s.NoShrink(true)).Children(func() {
			ui.Text(fmt.Sprintf("%02d", index+1)).Style(s.FontSize(11), s.FontWeight(components.WeightSemibold), s.TextColor(tok.AccentSolid), s.FontFeatures(components.TabularNums), s.SingleLine(true))
		})
		ui.Text(a.workflowTaskName(index, "")).Style(s.FontSize(14), s.TextColor(pal.Text), s.FontWeight(components.WeightSemibold), s.Grow(1))
		if len(d.nodes) > 1 {
			components.IconButton(pal, a.t("workflow.remove"), icons.trash, false).Key("workflow-remove-" + id).Tooltip(a.t("workflow.remove")).OnClick(func() { w.choose(d.remove(id)) })
		}
	})
	components.TextField(pal, "workflow-name-"+id, n.title, a.t("workflow.taskName")).Label(a.t("workflow.taskName")).Style(s.Height(32))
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
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		workflowLabel(pal, a.t("workflow.prompt"))
		components.TextArea(pal, "workflow-prompt-"+id, n.prompt, a.t("blank.placeholder")).Lines(3, 6).Label(a.t("workflow.prompt"))
	})
	if n.stage != "" {
		workflowLabel(pal, a.t("rules.cross"))
	}
	if d.repo.Get() != "" || n.codeFrom.Get() != "" || n.check.Get() != "" {
		if len(n.deps) > 0 {
			workflowLabel(pal, a.t("rules.code"))
			ui.SelectNamed(n.codeFrom, append([]string{""}, n.deps...), func(source string) string {
				for j, candidate := range d.nodes {
					if candidate.id == source {
						return a.workflowTaskName(j, candidate.title.Peek())
					}
				}
				return a.t("rules.base")
			}).Key("workflow-code-" + id).Label(a.t("rules.code")).Style(workflowSelectStyle(pal))
		}
		if n.stage == "" || n.stage == workflow.Verify {
			components.TextField(pal, "workflow-check-"+id, n.check, a.t("rules.check")).Label(a.t("rules.check")).Style(s.Height(32))
		}
	}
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
					chipBg := tok.InputBg
					chipBorder := tok.InputBorder
					if active {
						chipBg = tok.AccentTint
						chipBorder = tok.AccentSolid.Alpha(0.45)
					}
					ui.ButtonBase().Key("workflow-dep-"+id+"-"+other.id).Label(a.t("workflow.deps")+" · "+title).Disabled(blocked[other.id]).Style(
						s.Padding(5, 10), s.Gap(6), s.Align(s.Center), s.Background(chipBg), s.BorderWidth(0.5), s.BorderColor(chipBorder), s.Radius(8), s.Hover(s.Background(pal.SurfaceHover)), s.Cursor(s.CursorPointer), s.Disabled(s.Opacity(0.45)), components.HoverTransition,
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
			if len(n.deps) > 0 && n.stage == "" {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Padding(8, 12), s.Radius(8), s.Background(tok.InputBg), s.BorderWidth(0.5), s.BorderColor(tok.GroupRim)).Children(func() {
					components.Switch(pal, "workflow-share-"+id, n.share, a.t("workflow.share"))
					ui.Text(a.t("workflow.share")).Style(s.FontSize(12), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0))
				})
			}
		})
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		if n.stage == "" {
			workflowInputField(pal, "retry-"+id, a.t("workflow.retries"), "0", n.retries, 1)
		}
		workflowInputField(pal, "timeout-"+id, a.t("workflow.timeout"), a.t("workflow.unlimited"), n.timeout, 1)
	})
}

func (a *App) renderWorkflowUsage(pal components.Palette, run workflow.Snapshot) {
	tok := components.MesoSettingsTokens()
	ui.Column().Key("workflow-run-summary-card").Style(s.Width(s.Fill), workflowCardStyle(), s.Padding(10, 16), s.Gap(6), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
			ui.Text(cmp.Or(run.Title, a.t("workflow.title"))).Style(s.Grow(1), s.MinWidth(0), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text), s.FontSize(14), s.SingleLine(true))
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
			ui.Box().Style(s.Padding(2, 8), s.Radius(components.RadiusPill), s.Background(tok.ControlBg), s.NoShrink(true)).Children(func() {
				ui.Text(tokens+" "+a.t("usageModal.metricTokens")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.FontFeatures(components.TabularNums), s.SingleLine(true))
			})
			ui.Box().Style(s.Padding(2, 8), s.Radius(components.RadiusPill), s.Background(tok.ControlBg), s.NoShrink(true)).Children(func() {
				ui.Text(cost).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.FontFeatures(components.TabularNums), s.SingleLine(true))
			})
		})
		a.workflowMetrics(pal, run)
	})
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
		if n.Verdict == workflow.Pass {
			workflowLabel(pal, a.t("rules.passed"))
		}
		if n.Verdict == workflow.Changes {
			workflowLabel(pal, a.t("rules.changes"))
		}
		if n.CodeFrom != "" {
			workflowLabel(pal, a.t("rules.code")+" · "+cmp.Or(n.UsedCodeFrom, n.CodeFrom)+"  "+n.InputVersion[:min(len(n.InputVersion), 12)])
		}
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

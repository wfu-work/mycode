package mycodeui

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/contract/sdui"
	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"
	"mycode/internal/pluginhost"
	uisdui "mycode/internal/ui/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderWorkflowNavigation(pal components.Palette) {
	w := &a.workflows
	ui.DynamicOn(func() [3]bool {
		trackRev(&w.rev)
		return [3]bool{w.background, w.library.manage, w.submitting}
	}, func(_ [3]bool) {
		tok := components.MesoSettingsTokens()
		navPill := func(key, label string, icon *ui.SVG, active bool, tooltip string, onClick func()) {
			bg := tok.InputBg
			border := tok.InputBorder
			fg := pal.TextSecondary
			weight := components.WeightRegular
			if active {
				bg = tok.AccentTint
				border = tok.AccentSolid.Alpha(0.45)
				fg = tok.AccentSolid
				weight = components.WeightMedium
			}
			btn := ui.ButtonBase().Group().Key(key).Label(label).Disabled(w.submitting).Style(
				s.Height(30),
				s.Padding(0, 10),
				s.Radius(8),
				s.Gap(6),
				s.Align(s.Center),
				s.Background(bg),
				s.BorderWidth(0.5),
				s.BorderColor(border),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				s.Disabled(s.Opacity(0.5)),
				components.PressScale(0.97),
				components.HoverTransition,
			).OnClick(onClick)
			if tooltip != "" {
				btn.Tooltip(tooltip)
			}
			btn.Children(func() {
				ui.Icon(icon).Style(s.FontSize(13.5), s.TextColor(fg), s.NoShrink(true))
				ui.Text(label).Style(s.FontSize(12), s.FontWeight(weight), s.TextColor(fg), s.SingleLine(true))
			})
		}
		if a.workflowBackgroundSupported() {
			navPill("workflow-background", a.t("workflow.background"), icons.terminalBox, w.background, a.t("workflow.backgroundHint"), func() {
				w.background = !w.background
				w.run.Set("")
				w.library.manage = false
				w.library.replace = nil
				w.choose("")
				bumpSig(w.history)
				a.refreshWorkflowBackground()
			})
		}
		navPill("workflow-templates", a.t("workflow.templates"), icons.folder, w.library.manage, "", func() {
			lib := w.library
			lib.manage = !lib.manage
			lib.notice, w.problem = "", ""
			lib.confirmDelete = 0
			lib.replace = nil
			bumpSig(w.rev)
		})
	})
	// Keep the menu open across token reports. A submitted run can move
	// between the queue, the active slot and history without changing ID.
	ui.DynamicOn(func() string {
		trackRev(&w.history)
		var key strings.Builder
		for _, g := range a.workflowRuns() {
			key.WriteString(g.ID)
			key.WriteString(string(g.Status))
			if g.Paused {
				key.WriteString("paused")
			}
			key.WriteByte(0)
		}
		return key.String()
	}, func(_ string) {
		runs := a.workflowRuns()
		if len(runs) == 0 {
			return
		}
		ids := []string{""}
		names := map[string]string{"": a.t("pr.draft")}
		for _, g := range runs {
			ids = append(ids, g.ID)
			status, _ := a.workflowStatus(pal, g.Status)
			if g.Paused {
				status = a.t("workflow.paused")
			} else if g.Status == task.Queued {
				status += " #" + strconv.Itoa(workflowQueuePosition(g, runs))
			}
			names[g.ID] = status + " · " + cmp.Or(g.Title, a.t("workflow.title")) + " · " + g.StartedAt.Local().Format("01/02 15:04")
		}
		ui.SelectNamed(w.run, ids, func(id string) string { return names[id] }).Key("workflow-history").Label(a.t("workflow.runs")).Style(workflowSelectStyle(pal), s.Width(200))
	})
	ui.Watch(w.run.Get, func(id, prev string) {
		if prev == id {
			return
		}
		w.library.manage = false
		w.library.replace = nil
		w.graphScroll.ScrollTo(0, 0)
		w.choose("")
	})
}

func (a *App) renderWorkflowTemplates(pal components.Palette) {
	w := a.ensureWorkflowSignals()
	lib := w.library
	tok := components.MesoSettingsTokens()
	tp := mesoPluginTilePalette()
	if d := lib.replace; d != nil {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(28)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(480), workflowCardStyle(), s.Padding(24), s.Gap(14), s.Align(s.Center)).Children(func() {
				components.AppIconTile(icons.branch, tp.indigoBg, tp.indigoFg, 40)
				ui.Text(cmp.Or(d.title.Peek(), a.t("workflow.title"))).Style(s.FontSize(15.5), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text), s.SingleLine(true))
				ui.Text(a.t("workflow.replaceHint")).Style(s.FontSize(12.5), s.TextColor(pal.TextSecondary))
				ui.Row().Style(s.Gap(10), s.Padding(4, 0, 0, 0)).Children(func() {
					components.SecondaryButton(pal, a.t("rename.cancel"), nil).Key("workflow-replace-cancel").OnClick(func() { lib.replace = nil; bumpSig(w.rev) })
					components.PrimaryButton(pal, a.t("workflow.replace"), icons.copyIcon).Key("workflow-replace").OnClick(func() { a.replaceWorkflowDraft(d) })
				})
			})
		})
		return
	}
	busy := lib.saving || lib.importing
	pluginEntry := a.workflowTemplatesPluginEntry()
	hasBuiltin := pluginEntry != nil

	ui.Watch(w.templateTab.Get, func(cur, prev int) {
		if cur != prev && w.templateScroll != nil {
			w.templateScroll.ScrollTo(0, 0)
		}
	})

	ui.ScrollView().Key("workflow-template-list").TrackScroll(w.templateScroll).Scrollbars(false).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(pal.Background), s.Padding(2, 28, 28, 28)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(1040), s.Gap(14)).Children(func() {
				// Unified top toolbar: Back to draft + Built-in/Manual segmented switcher on left, actions on right
				ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Wrap(true)).Children(func() {
					ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Wrap(true)).Children(func() {
						components.GhostButton(pal, a.t("workflow.edit"), icons.arrowLeft, pal.TextSecondary, false).Key("workflow-templates-exit").OnClick(func() { lib.manage = false; w.run.Set(""); w.choose("") })
						if hasBuiltin {
							manualLabel := a.t("workflow.templatesManual")
							if len(lib.templates) > 0 {
								manualLabel = fmt.Sprintf("%s (%d)", manualLabel, len(lib.templates))
							}
							components.Segmented(pal, w.templateTab, false,
								a.t("workflow.templatesBuiltin"),
								manualLabel,
							)
						} else {
							ui.Box().Style(s.Padding(2, 8), s.Radius(components.RadiusPill), s.Background(tok.ControlBg), s.NoShrink(true)).Children(func() {
								ui.Text(fmt.Sprintf("%s · %d", a.t("workflow.templates"), len(lib.templates))).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.FontFeatures(components.TabularNums), s.SingleLine(true))
							})
						}
					})
					ui.Dynamic(func() {
						showManualActs := !hasBuiltin || w.templateTab.Get() == 1
						ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
							if showManualActs {
								components.SecondaryButton(pal, a.t("workflow.importJSON"), icons.arrowDown).Key("workflow-import").Disabled(busy).OnClick(func() { a.pickWorkflowFile(nil) })
								components.SecondaryButton(pal, a.t("workflow.exportJSON"), icons.arrowUp).Key("workflow-export").Disabled(busy).OnClick(func() {
									spec, id, key := a.workflowSpecFromDraft(w.draft, false)
									if key != "" {
										w.selected, w.problem = id, key
										bumpSig(w.rev)
										return
									}
									a.pickWorkflowFile(&spec)
								})
							}
							components.PrimaryButton(pal, a.t("workflow.saveTemplate"), icons.plus).Key("workflow-save-template").Disabled(busy || lib.loadFailed).OnClick(a.saveWorkflowTemplate)
						})
					})
				})

				// Inline status feedback (only shown when non-empty)
				switch {
				case lib.loadFailed:
					ui.Row().Style(s.Width(s.Fill), s.Padding(10, 14), s.Radius(10), s.Background(pal.DangerBg), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(a.t("workflow.loadFailed")).Style(s.FontSize(12), s.TextColor(pal.Danger))
					})
				case w.problem != "":
					ui.Row().Style(s.Width(s.Fill), s.Padding(10, 14), s.Radius(10), s.Background(pal.DangerBg), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(a.t(w.problem)).Style(s.FontSize(12), s.TextColor(pal.Danger))
					})
				case lib.notice != "":
					ui.Row().Style(s.Width(s.Fill), s.Padding(10, 14), s.Radius(10), s.Background(pal.SuccessBg), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(a.t(lib.notice)).Style(s.FontSize(12), s.TextColor(pal.Success))
					})
				}

				ui.Dynamic(func() {
					activeTab := 1
					if hasBuiltin {
						activeTab = w.templateTab.Get()
					}
					if activeTab == 0 && pluginEntry != nil {
						a.renderEmbeddedWorkflowTemplatesPlugin(pal, *pluginEntry)
						return
					}

					// Manual locally saved templates view
					ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Padding(2, 2, 0, 2), s.Align(s.Center)).Children(func() {
							ui.Text(a.t("workflow.templateHint")).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted))
						})

						if len(lib.templates) == 0 {
							emptyBg := s.LightDark(s.Hex("#FAFAFC"), s.Hex("#232325"))
							emptyRim := s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(255, 255, 255, 0.07))
							ui.Column().Key("workflow-templates-empty").Style(s.Width(s.Fill), s.Background(emptyBg), s.Radius(12), s.BorderWidth(0.5), s.BorderColor(emptyRim), s.Padding(36, 24), s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
								components.AppIconTile(icons.branch, tok.ControlBg, pal.TextMuted, 38)
								ui.Text(a.t("workflow.noTemplates")).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary))
							})
						}

						for i, spec := range lib.templates {
							key := "workflow-template-" + strconv.Itoa(i)
							ui.Row().Key(key).Style(s.Width(s.Fill), workflowCardStyle(), s.Padding(14, 18), s.Gap(14), s.Align(s.Center)).Children(func() {
								components.AppIconTile(icons.branch, tp.blueBg, tp.blueFg, 34)
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
										ui.Text(spec.Title).Style(s.FontSize(13.5), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text), s.SingleLine(true))
										ui.Box().Style(s.Padding(1, 7), s.Radius(components.RadiusPill), s.Background(tok.ControlBg), s.NoShrink(true)).Children(func() {
											ui.Text(strconv.Itoa(len(spec.Nodes))).Style(s.FontSize(10.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.FontFeatures(components.TabularNums), s.SingleLine(true))
										})
									})
									names := make([]string, len(spec.Nodes))
									for j, n := range spec.Nodes {
										names[j] = cmp.Or(n.Title, n.ID)
									}
									ui.Text(strings.Join(names, "  →  ")).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.SingleLine(true))
								})
								components.SecondaryButton(pal, a.t("workflow.duplicate"), icons.copyIcon).Key(key + "-copy").Disabled(busy).OnClick(func() {
									lib.replace = draftFromWorkflow(spec)
									bumpSig(w.rev)
								})
								components.IconButton(pal, a.t("workflow.exportJSON")+" · "+spec.Title, icons.arrowUp, false).Key(key + "-export").Disabled(busy).Tooltip(a.t("workflow.exportJSON")).OnClick(func() { a.pickWorkflowFile(&spec) })
								if lib.confirmDelete == i+1 {
									components.GhostButton(pal, a.t("rename.cancel"), nil, pal.TextSecondary, false).Key(key + "-cancel").OnClick(func() { lib.confirmDelete = 0; bumpSig(w.rev) })
									components.GhostButton(pal, a.t("confirm.deleteAction"), icons.trash, pal.Danger, false).Key(key + "-confirm").Disabled(busy).OnClick(func() {
										next := append([]workflow.Spec{}, lib.templates[:i]...)
										a.writeWorkflowTemplates(append(next, lib.templates[i+1:]...))
									})
								} else {
									components.IconButton(pal, a.t("confirm.deleteAction")+" · "+spec.Title, icons.trash, false).Key(key + "-delete").Disabled(busy).Tooltip(a.t("confirm.deleteAction")).OnClick(func() { lib.confirmDelete = i + 1; bumpSig(w.rev) })
								}
							})
						}
					})
				})
			})
		})
	})
}

func (a *App) renderEmbeddedWorkflowTemplatesPlugin(pal components.Palette, entry pluginSettingsEntry) {
	w := a.ensureWorkflowSignals()
	scopeKey := "workflow-inline-templates:" + entry.PluginID
	viewID := "settings:embedded"
	vs := a.ensurePluginViewLoaded(scopeKey, entry.PluginID, viewID, func(ctx context.Context, mgr *pluginhost.Manager) (*sdui.UIResponse, error) {
		return mgr.RenderSettingsTab(ctx, entry.PluginID, "embedded")
	})
	ui.Watch(func() string {
		if root := vs.Root.Get(); root != nil {
			return root.ID
		}
		return ""
	}, func(cur, prev string) {
		if cur != "" && prev != "" && cur != prev && w.templateScroll != nil {
			w.templateScroll.ScrollTo(0, 0)
		}
	})
	ui.Column().Key("workflow-builtin-templates").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Dynamic(func() {
			_ = a.sig.locale.Get()
			if vs.Loading.Get() && vs.Root.Get() == nil {
				ui.Row().Style(s.Padding(24, 0), s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					components.Spinner(12.5, pal.TextMuted)
					ui.Text(a.t("plugins.loadingView")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				})
				return
			}
			if errMsg := strings.TrimSpace(vs.LastErr.Get()); errMsg != "" && vs.Root.Get() == nil {
				ui.Row().Style(s.Width(s.Fill), s.Padding(12, 14), s.Radius(10), s.Background(pal.DangerBg), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Icon(icons.alertCircle).Style(s.FontSize(14), s.TextColor(pal.Danger), s.NoShrink(true))
					ui.Text(errMsg).Style(s.FontSize(12), s.TextColor(pal.Danger))
				})
				return
			}
			if root := vs.Root.Get(); root != nil {
				opts := a.buildSDUIRenderOptions(pal, scopeKey, entry.PluginID, viewID, "", vs)
				uisdui.RenderNode(opts, root)
			}
		})
	})
}

func (a *App) workflowReason(code string) string {
	switch code {
	case "review_passed":
		return a.t("rules.reviewPassed")
	case "review_failed":
		return a.t("rules.reviewFailed")
	case "check_failed":
		return a.t("rules.checkFailed")
	case "agent_failed":
		return a.t("workflow.agentFailed")
	case "session_changed":
		return a.t("workflow.sessionChanged")
	case "prepare_failed":
		return a.t("workflow.prepareFailed")
	case "dispatch_failed":
		return a.t("workflow.dispatchFailed")
	case "dependency_failed":
		return a.t("workflow.dependencyFailed")
	case "timeout":
		return a.t("workflow.timedOut")
	case "interrupted":
		return a.t("status.interrupted")
	case "token_budget", "cost_budget":
		return a.t("goal.budgetLimited")
	case "cancelled":
		return a.t("workflow.cancelled")
	default:
		return a.t("pr.failed")
	}
}

func (a *App) workflowElapsed(pal components.Palette, start, finish time.Time) {
	if start.IsZero() {
		return
	}
	value := ui.NewSignal("")
	var cancel func()
	var tick func()
	tick = func() {
		now := finish
		if now.IsZero() {
			now = time.Now()
			cancel = a.uiCtx.After(time.Second, tick)
		}
		value.Set(max(time.Duration(0), now.Sub(start)).Round(time.Second).String())
	}
	tick()
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	ui.Text(value).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.FontFeatures(components.TabularNums), s.NoShrink(true))
}

// History is newest first. A resumed graph returns to its front, so
// StartedAt (the original submission time) cannot be used to rank ties.
func workflowQueuePosition(g workflow.Snapshot, runs []workflow.Snapshot) int {
	position := 1
	older := false
	for _, other := range runs {
		if other.ID == g.ID {
			older = true
			continue
		}
		if !other.Paused && other.Status == task.Queued && (other.Priority > g.Priority || (older && other.Priority == g.Priority)) {
			position++
		}
	}
	return position
}

func (a *App) workflowMetrics(pal components.Palette, g workflow.Snapshot) {
	done := 0
	for _, n := range g.Nodes {
		if n.Status == task.Succeeded {
			done++
		}
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center), s.NoShrink(true), s.Wrap(true)).Children(func() {
		workflowLabel(pal, fmt.Sprintf("%s  %d/%d  ·  %.0f%%", a.t("workflow.successRate"), done, len(g.Nodes), 100*float64(done)/float64(max(1, len(g.Nodes)))))
		workflowLabel(pal, a.t("workflow.elapsed"))
		a.workflowElapsed(pal, g.StartedAt, g.FinishedAt)
		workflowLabel(pal, a.t("workflow.priority")+"  "+strconv.Itoa(g.Priority))
		if !g.Paused && g.Status == task.Queued {
			workflowLabel(pal, a.t("chat.queue")+"  #"+strconv.Itoa(workflowQueuePosition(g, a.workflowRuns())))
		}
		if g.Reason != "" {
			workflowLabel(pal, a.t("workflow.reason")+"  "+a.workflowReason(g.Reason))
		}
	})
}

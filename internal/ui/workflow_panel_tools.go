package mycodeui

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderWorkflowNavigation(pal components.Palette) {
	w := &a.workflows
	ui.DynamicOn(func() [3]bool {
		trackRev(&w.rev)
		return [3]bool{w.background, w.library.manage, w.submitting}
	}, func(_ [3]bool) {
		if a.workflowBackgroundSupported() {
			components.GhostButton(pal, a.t("workflow.background"), icons.terminalBox, pal.TextSecondary, w.background).Key("workflow-background").Tooltip(a.t("workflow.backgroundHint")).Disabled(w.submitting).OnClick(func() {
				w.background = !w.background
				w.run.Set("")
				w.library.manage = false
				w.library.replace = nil
				w.choose("")
				bumpSig(w.history)
				a.refreshWorkflowBackground()
			})
		}
		components.GhostButton(pal, a.t("workflow.templates"), icons.folder, pal.TextSecondary, w.library.manage).Key("workflow-templates").Disabled(w.submitting).OnClick(func() {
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
			names[g.ID] = status + "   " + cmp.Or(g.Title, a.t("workflow.title")) + "   " + g.StartedAt.Local().Format("01/02 15:04")
		}
		ui.SelectNamed(w.run, ids, func(id string) string { return names[id] }).Key("workflow-history").Label(a.t("workflow.runs")).Style(workflowSelectStyle(pal), s.Width(240))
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
	w := &a.workflows
	lib := w.library
	if d := lib.replace; d != nil {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(16), s.Padding(24)).Children(func() {
			ui.Text(cmp.Or(d.title.Peek(), a.t("workflow.title"))).Style(s.FontSize(16), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.MaxWidth(600), s.SingleLine(true))
			ui.Text(a.t("workflow.replaceHint")).Style(s.MaxWidth(620), s.FontSize(13), s.TextColor(pal.TextSecondary))
			ui.Row().Style(s.Gap(12)).Children(func() {
				components.SecondaryButton(pal, a.t("rename.cancel"), nil).Key("workflow-replace-cancel").OnClick(func() { lib.replace = nil; bumpSig(w.rev) })
				components.PrimaryButton(pal, a.t("workflow.replace"), icons.copyIcon).Key("workflow-replace").OnClick(func() { a.replaceWorkflowDraft(d) })
			})
		})
		return
	}
	busy := lib.saving || lib.importing
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Padding(16, 20), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Text(a.t("workflow.templates")).Style(s.Grow(1), s.MinWidth(0), s.FontWeight(components.WeightMedium), s.FontSize(14), s.TextColor(pal.Text), s.SingleLine(true))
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
		components.PrimaryButton(pal, a.t("workflow.saveTemplate"), icons.plus).Key("workflow-save-template").Disabled(busy || lib.loadFailed).OnClick(a.saveWorkflowTemplate)
	})
	ui.Column().Style(s.Width(s.Fill), s.Padding(0, 20, 16, 20), s.Gap(8), s.NoShrink(true)).Children(func() {
		ui.Text(a.t("workflow.templateHint")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
		switch {
		case lib.loadFailed:
			workflowLabel(pal, a.t("workflow.loadFailed"))
		case w.problem != "":
			ui.Text(a.t(w.problem)).Style(s.FontSize(12), s.TextColor(pal.Danger))
		case lib.notice != "":
			workflowLabel(pal, a.t(lib.notice))
		}
	})
	components.Divider(pal)
	ui.ScrollView().Key("workflow-template-list").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(pal.Stage)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(12), s.Padding(20)).Children(func() {
			if len(lib.templates) == 0 {
				workflowLabel(pal, a.t("workflow.noTemplates"))
			}
			for i, spec := range lib.templates {
				key := "workflow-template-" + strconv.Itoa(i)
				ui.Row().Key(key).Style(s.Width(s.Fill), s.Background(pal.Surface), s.Radius(components.RadiusPanel), s.BorderWidth(1), s.BorderColor(pal.Border), s.Padding(16), s.Gap(12), s.Align(s.Center)).Children(func() {
					ui.Icon(icons.branch).Style(s.FontSize(16), s.TextColor(pal.TextSecondary))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
						ui.Text(spec.Title).Style(s.FontSize(14), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
						names := make([]string, len(spec.Nodes))
						for j, n := range spec.Nodes {
							names[j] = cmp.Or(n.Title, n.ID)
						}
						workflowLabel(pal, strings.Join(names, "  ·  "))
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
	components.Divider(pal)
	ui.Row().Style(s.Width(s.Fill), s.Padding(12, 20), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		components.GhostButton(pal, a.t("workflow.edit"), icons.arrowLeft, pal.TextSecondary, false).Key("workflow-templates-exit").OnClick(func() { lib.manage = false; w.run.Set(""); w.choose("") })
	})
}

func (a *App) workflowReason(code string) string {
	switch code {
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
	ui.Row().Style(s.Width(s.Fill), s.Padding(0, 20, 16, 20), s.Gap(12), s.Align(s.Center), s.NoShrink(true), s.Wrap(true)).Children(func() {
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

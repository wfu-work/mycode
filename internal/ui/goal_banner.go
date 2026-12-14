package mycodeui

import (
	"fmt"
	"strings"
	"time"

	"mycode/internal/components"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderGoal(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread) {
	trackRev(&t.sessionRev)
	g := t.goal
	if g == nil || tab.pendingSwitch != nil || tab.edit != nil || t.SessionID == "" {
		return
	}
	status := g.Status
	if status == "active" && t.RunHandle == nil {
		status = "idle"
	}
	key := "goal-" + pane.ID + "-" + tab.ID + "-"
	button := func(name string, icon *ui.SVG, active bool, click func()) ui.Element {
		label := a.t("goal." + name)
		return components.IconButton(pal, label, icon, active).Key(key+name).Tooltip(label).Style(style.Width(24), style.Height(24)).OnClick(func() {
			if t.goal == g && t.ID == tab.ThreadID {
				a.focusPane(pane)
				click()
				a.bumpThreadGoalRev(t)
			}
		})
	}
	ui.Column().Key(key+"banner").Style(style.Width(style.Fill), style.Gap(4), style.Padding(0, 6, 0, 10)).Children(func() {
		ui.Row().Key(key+"status").Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
			icon, color := icons.goal, pal.TextSecondary
			if status == "complete" && t.Provider != ProviderClaude {
				icon, color = icons.check, pal.Success
			}
			ui.Icon(icon).Style(style.FontSize(14), style.TextColor(color), style.NoShrink(true))
			label := a.t(goalStatusKey(t.Provider, status))
			ui.Text(label).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true), style.MinWidth(0))
			preview := strings.Join(strings.Fields(g.Objective), " ")
			if tab.goalExpanded {
				preview = ""
			}
			ui.Text(preview).Tooltip(g.Objective).Style(style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.FontSize(12), style.TextColor(pal.TextSecondary))
			a.renderGoalElapsed(pal, t, status == "active")
			// On restore, allow the CLI to rediscover its commands. An explicitly
			// empty list means this session no longer accepts goal commands.
			if t.supportsGoal() || t.AvailableCommands == nil && t.Provider != ProviderCodex {
				if status == "usageLimited" && t.Provider == ProviderCodex && a.quota.tracked[ProviderCodex] && t.RunHandle == nil {
					name := "autoResume"
					if t.resumeOnQuota {
						name = "cancelAutoResume"
					}
					button(name, icons.refresh, t.resumeOnQuota, func() { t.resumeOnQuota = !t.resumeOnQuota })
				}
				for _, control := range t.goalControls() {
					key := control.LabelKey
					if !goalActionVisible(key, status) {
						continue
					}
					button(strings.TrimPrefix(key, "goal."), goalControlIcon(key), false, func() {
						if !a.isRemovingWorktree(t) && a.checkAgentCLI(t.Provider) {
							a.sendGoalCommand(tab, t, control.Prompt)
							a.syncThreadTurn(t)
						}
					}).Disabled(t.goalActionPending(key) || t.Provider == ProviderCodex && t.pendingGoal != "")
				}
			}
			if tab.goalExpanded {
				button("collapse", icons.chevronsIn, false, func() { tab.goalExpanded = false })
			} else {
				button("expand", icons.chevronD, false, func() { tab.goalExpanded = true })
			}
		})
		if tab.goalExpanded {
			ui.ScrollView().Key(key+"details").Style(style.Width(style.Fill), style.MaxHeight(144)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(4, 10, 8, 18), style.Gap(6)).Children(func() {
					ui.Text(g.Objective).Style(style.Width(style.Fill), style.FontSize(13), style.TextColor(pal.Text)).Selectable()
					if g.TokensUsed > 0 || g.TokenBudget > 0 {
						count := fmt.Sprint(g.TokensUsed)
						if g.TokenBudget > 0 {
							count += fmt.Sprintf(" / %d", g.TokenBudget)
						}
						ui.Text(a.tf("chat.tokensUsed", map[string]any{"count": count})).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
					}
					if g.LastCheck != "" {
						ui.Text(a.tf("goal.checkNumber", map[string]any{"count": g.Checks})).Style(style.FontSize(12), style.TextColor(pal.TextMuted))
						ui.Text(g.LastCheck).Style(style.Width(style.Fill), style.FontSize(12), style.TextColor(pal.TextSecondary)).Selectable()
					}
				})
			})
		}
	})
}

func goalActionVisible(key, status string) bool {
	switch key {
	case "goal.pause":
		return status == "active"
	case "goal.resume":
		return status == "paused" || status == "idle" || status == "blocked" || status == "usageLimited"
	case "goal.clear", "goal.off":
		return true
	}
	return false
}

func (a *App) renderGoalElapsed(pal components.Palette, t *Thread, active bool) {
	g := t.goal
	if active || g.TimeUsedSeconds > 0 {
		elapsed := ui.NewSignal("")
		var cancel func()
		var tick func()
		tick = func() {
			if t.goal != g {
				return
			}
			elapsed.Set((time.Duration(t.goalSeconds(time.Now())) * time.Second).String())
			if active {
				cancel = a.uiCtx.After(time.Second, tick)
			}
		}
		tick()
		ui.OnCleanup(func() {
			if cancel != nil {
				cancel()
			}
		})
		ui.Text(elapsed).Style(style.FontSize(11), style.FontFeatures(components.TabularNums), style.TextColor(pal.TextMuted), style.NoShrink(true))
	}
}

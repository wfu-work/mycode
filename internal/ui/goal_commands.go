package mycodeui

import (
	"slices"
	"strings"
	"unicode"

	"mycode/internal/agent"
	"mycode/internal/components"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) goalHint(p Provider, available bool) string {
	if p == ProviderDroid {
		return a.t("goal.missions")
	}
	if !available && (p == ProviderPi || p == ProviderCline) {
		return a.t("goal.plugin")
	}
	if !available {
		return a.t("goal.check")
	}
	return a.t("goal.mode")
}

func (a *App) renderGoalFallback(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread) {
	if tab.pendingSwitch != nil || tab.edit != nil {
		return
	}
	a.trackChat(&t.turnRev)
	trackRev(&t.sessionRev)
	if t.goalFallback == "" {
		return
	}
	key := "goal-fallback-" + pane.ID + "-" + tab.ID
	ui.Row().Key(key).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(4)).Children(func() {
		ui.Icon(icons.info).Style(style.FontSize(13), style.TextColor(pal.TextMuted))
		hint := a.t("goal.tuiOnly")
		ui.Text(hint).Style(style.Grow(1), style.MinWidth(0), style.SingleLine(true), style.FontSize(12), style.TextColor(pal.TextSecondary)).Tooltip(hint)
		components.GhostButton(pal, a.t("goal.openTUI"), icons.terminal, pal.TextSecondary, false).Key(key + "-open").OnClick(func() {
			a.focusPane(pane)
			tab.ensureViewModeSig().Set(1)
		})
		components.IconButton(pal, a.t("rename.cancel"), icons.closeX, false).Key(key + "-dismiss").OnClick(func() { t.goalFallback = ""; a.markChat() })
	})
}

func goalControlIcon(key string) *ui.SVG {
	switch key {
	case "goal.pause":
		return icons.pause
	case "goal.resume":
		return icons.resume
	case "goal.clear":
		return icons.trash
	case "goal.off":
		return icons.stopSquare
	default:
		return icons.goal
	}
}

// Command-based agents report capabilities per session, even while the menu is open.
func (a *App) renderGoalMenu(pal components.Palette, pane *ChatPane, tab *ChatTab, bounds ui.Rect) {
	t := a.threadByID(tab.ThreadID)
	if t == nil {
		return
	}
	trackRev(&t.sessionRev)
	key := "goal-menu-" + pane.ID + "-" + tab.ID
	dismiss := func() { a.SimplePicker.Open = false; a.markOverlays() }
	components.MenuBackdrop(key+"-backdrop", 80, dismiss)
	card, _, _ := anchoredPopoverCard(pal, key, a.SimplePicker.Anchor, 260, 200, 81, bounds)
	card.Children(func() {
		if t.supportsGoal() {
			controls := t.goalControls()
			for _, control := range controls {
				prompt := strings.Replace(control.Prompt, "/goal", goalPrefix(t.Provider, t), 1)
				components.MenuItem(pal, key+control.LabelKey, goalControlIcon(control.LabelKey), a.t(control.LabelKey), prompt, nil).OnClick(func() {
					dismiss()
					if a.checkAgentCLI(t.Provider) && !a.isRemovingWorktree(t) {
						a.sendGoalCommand(tab, t, prompt)
						a.Sync()
					}
				})
			}
			if len(controls) > 0 {
				components.MenuDivider(pal)
			}
		} else {
			ui.Text(a.goalHint(t.Provider, false)).Style(style.Padding(6, 10), style.FontSize(12), style.TextColor(pal.TextSecondary))
		}
		components.MenuItem(pal, key+"-open", icons.terminal, a.t("goal.openTUI"), "", nil).OnClick(func() {
			dismiss()
			tab.ensureViewModeSig().Set(1)
		})
	})
}

// Insert only on an explicit click, once the terminal is ready. A multiline
// paste may submit commands in a CLI without bracketed paste support.
func (a *App) renderTerminalGoals(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread) {
	key := "goal-terminal-" + pane.ID + "-" + tab.ID
	provider := agent.Provider(t.Provider)
	prompt := t.goalFallback
	if agent.IsGoalCommand(provider, tab.ComposerInput) {
		prompt = tab.ComposerInput
	}
	if prompt == "" {
		prompt = goalPrefix(t.Provider, nil) + " "
	}
	var objective string
	if t.Provider == ProviderDroid {
		_, objective = agent.SplitSlashCommand(prompt)
		prompt = "/missions"
	}
	ui.Row().Key(key).Style(style.Width(style.Fill), style.Padding(4, 12), style.Align(style.Center), style.Gap(4), style.Wrap(true), style.Background(pal.SurfaceMuted)).Children(func() {
		hint := a.goalHint(t.Provider, t.supportsGoal())
		if t.Provider != ProviderDroid && t.Provider != ProviderPi && t.Provider != ProviderCline {
			hint = prompt
		}
		ui.Text(hint).Tooltip(prompt).Style(style.FontSize(12), style.TextColor(pal.TextSecondary), style.Grow(1), style.MinWidth(0), style.SingleLine(true))
		insert := func(label, text string) {
			components.GhostButton(pal, a.t(label), nil, pal.TextSecondary, false).Key(key + label).Tooltip(text).OnClick(func() {
				a.focusPane(pane)
				if term := t.AgentTerm; term != nil {
					term.Paste(text)
				}
			})
		}
		pasteOrCopy := func(label, text string) {
			if t.AgentTerm != nil && strings.IndexFunc(text, unicode.IsControl) < 0 {
				insert(label, text)
				return
			}
			if label == "goal.insert" {
				label = "goal.copy"
			}
			components.GhostButton(pal, a.t(label), icons.copyIcon, pal.TextSecondary, false).Key(key + label).Tooltip(text).OnClick(func() { a.writeClipboardText(text) })
		}
		pasteOrCopy("goal.insert", prompt)
		if objective != "" {
			pasteOrCopy("goal.objective", objective)
		}
		if t.AgentTerm != nil {
			for _, c := range agent.GoalControls(provider) {
				insert(c.LabelKey, c.Prompt)
			}
		}
	})
}

// Grok versions reporting structured goals also accept clear. Keep the
// command-only fallback limited to the older command set.
func (t *Thread) goalControls() []agent.GoalControl {
	controls := agent.GoalControls(agent.Provider(t.Provider))
	if t.Provider == ProviderGrok && t.goal != nil {
		controls = append(controls, agent.GoalControl{LabelKey: "goal.clear", Prompt: "/goal clear"})
	}
	return controls
}

// Only exact control arguments are actions. An objective like "pause the
// mock job" must remain a regular draft, even when the old goal is cleared.
func (t *Thread) goalControlKey(text string) string {
	if !agent.IsGoalCommand(agent.Provider(t.Provider), text) {
		return ""
	}
	_, args := agent.SplitSlashCommand(text)
	for _, c := range t.goalControls() {
		_, arg := agent.SplitSlashCommand(c.Prompt)
		if args == arg {
			return c.LabelKey
		}
	}
	return ""
}

func (t *Thread) goalActionPending(key string) bool {
	return key != "" && (t.pendingGoal == key || slices.ContainsFunc(t.Queue, func(m QueuedMessage) bool {
		return t.goalControlKey(m.Text) == key
	}))
}

func (a *App) discardGoalControls(t *Thread, all bool) {
	before := len(t.Queue)
	t.Queue = slices.DeleteFunc(t.Queue, func(m QueuedMessage) bool {
		key := t.goalControlKey(m.Text)
		return key != "" && (all || key == "goal.pause" || key == "goal.resume")
	})
	if len(t.Queue) != before {
		if a.canSyncSignals() {
			bumpSig(t.turnRev)
		}
		a.publishQueue(t)
	}
}

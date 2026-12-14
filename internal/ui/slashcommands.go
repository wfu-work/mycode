package mycodeui

import (
	"fmt"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type slashCommandOption struct {
	Name        string
	Description string
	InputHint   string
	LocalAction func()
}

func (a *App) slashCommandsForThread(pane *ChatPane, tab *ChatTab, t *Thread) []slashCommandOption {
	seen := map[string]bool{}
	var out []slashCommandOption

	add := func(opt slashCommandOption) {
		opt.Name = strings.TrimPrefix(strings.TrimSpace(opt.Name), "/")
		key := strings.ToLower(opt.Name)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, opt)
	}

	if t != nil {
		if t.supportsGoal() && (tab == nil || tab.pendingSwitch == nil) {
			description := a.t("goal.description")
			if t.Provider == ProviderDroid {
				description = a.t("goal.missions")
			}
			add(slashCommandOption{Name: goalPrefix(t.Provider, t), Description: description})
		}
		for _, c := range t.AvailableCommands {
			if tab != nil && tab.pendingSwitch != nil && agent.IsGoalCommand(agent.Provider(t.Provider), "/"+c.Name) {
				continue
			}
			add(slashCommandOption{
				Name:        c.Name,
				Description: c.Description,
				InputHint:   c.InputHint,
			})
		}
		switch t.Provider {
		case ProviderClaude, ProviderCodex, ProviderPi:
			add(slashCommandOption{Name: "compact", Description: a.t("chat.slashCompactDesc")})
		}
	} else if tab != nil && tab.NewProvider != "" {
		description := a.t("goal.description")
		if tab.NewProvider == ProviderDroid {
			description = a.t("goal.missions")
		}
		add(slashCommandOption{Name: goalPrefix(tab.NewProvider, nil), Description: description})
	}

	add(slashCommandOption{
		Name:        "review",
		Description: a.t("chat.slashReviewDesc"),
	})
	if a.Plugins != nil && !a.Plugins.SafeMode() {
		for _, pcmd := range a.Plugins.ComposerCommands() {
			add(slashCommandOption{
				Name:        pcmd.Spec.Name,
				Description: pcmd.Spec.Description.Resolve(a.lang(), ""),
				InputHint:   pcmd.Spec.InputHint,
			})
		}
	}
	if t != nil && t.canFork() {
		add(slashCommandOption{
			Name:        "fork",
			Description: a.t("chat.slashForkDesc"),
			LocalAction: func() {
				if tab != nil {
					tab.ComposerInput = ""
					tab.ensureComposerSig().Set("")
				}
				a.forkThreadToNewTab(pane, t)
			},
		})
	}
	return out
}

func slashCommandPrompt(t *Thread, prompt string) string {
	name, args := agent.SplitSlashCommand(prompt)
	if name != "review" || t.Provider == ProviderCodex {
		return prompt
	}
	for _, command := range t.AvailableCommands {
		if command.Name == name {
			return prompt
		}
	}
	const review = "Review the changes on the current branch. Report actionable findings with file and line references where available. Do not edit files."
	if args != "" {
		return review + "\n\n" + args
	}
	return review
}

func filterSlashCommands(all []slashCommandOption, input string) []slashCommandOption {
	raw := strings.TrimLeft(input, " \t")
	if !strings.HasPrefix(raw, "/") || strings.ContainsAny(raw, " \t\n\r") {
		return nil
	}
	query := strings.ToLower(strings.TrimPrefix(raw, "/"))
	var matched []slashCommandOption
	for _, opt := range all {
		if query == "" || strings.Contains(opt.Name, query) || strings.Contains(strings.ToLower(opt.Description), query) {
			matched = append(matched, opt)
			if len(matched) >= 6 {
				break
			}
		}
	}
	return matched
}

func (a *App) renderSlashCommandMenu(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, composerSig *ui.Signal[string]) {
	if tab == nil || composerSig == nil {
		return
	}
	_ = a.sig.chatRev.Get()
	cur := composerSig.Get()
	trimmed := strings.TrimLeft(cur, " \t")
	forced := tab.slashMenuForced
	if forced && (strings.TrimSpace(cur) == "" || strings.HasPrefix(trimmed, "/")) {
		tab.slashMenuForced = false
		forced = false
	}
	if !forced && !strings.HasPrefix(trimmed, "/") {
		return
	}
	if t != nil {
		trackRev(&t.sessionRev)
		if !forced && tab.pendingSwitch == nil && tab.edit == nil && agent.IsGoalCommand(agent.Provider(t.Provider), cur) {
			return
		}
	} else if !forced && agent.IsGoalCommand(agent.Provider(tab.NewProvider), cur) {
		return
	}
	filterInput := cur
	if forced {
		filterInput = "/"
	}
	matches := filterSlashCommands(a.slashCommandsForThread(pane, tab, t), filterInput)
	if len(matches) == 0 {
		return
	}

	components.Card(pal).Key("slash-menu-"+tab.ID).Style(style.Width(style.Fill), style.Padding(6), style.Gap(2), components.PopoverUpTransition).Children(func() {
		ui.Text(a.t("chat.slashCommands")).
			Style(style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted), style.Padding(2, 8))

		for idx, item := range matches {
			opt := item
			row := ui.ButtonBase().Key(fmt.Sprintf("slash-opt-%s-%s-%d", tab.ID, opt.Name, idx)).
				Label("/"+opt.Name).
				Style(
					style.Width(style.Fill),
					style.Padding(6, 8),
					style.Radius(8),
					style.Justify(style.SpaceBetween),
					style.Align(style.Center),
					style.Gap(10),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(pal.SurfaceHover)),
					components.HoverTransition,
				).
				OnClick(func() {
					a.focusPane(pane)
					tab.slashMenuForced = false
					if opt.LocalAction != nil {
						opt.LocalAction()
						return
					}
					next := "/" + opt.Name + " "
					if forced && strings.TrimSpace(cur) != "" {
						next = "/" + opt.Name + " " + trimmed
					}
					if t == nil {
						tab.NewPrompt = next
					} else {
						tab.ComposerInput = next
					}
					composerSig.Set(next)
					a.markChat()
				})
			row.Children(func() {
				ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
					ui.Text("/"+opt.Name).
						Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true), style.NoShrink(true))
					if opt.Description != "" {
						ui.Text(opt.Description).
							Style(style.FontSize(11.5), style.TextColor(pal.TextMuted), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
					}
				})
				if opt.InputHint != "" {
					ui.Text(opt.InputHint).
						Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(10.5), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
				}
			})
		}
	})
}

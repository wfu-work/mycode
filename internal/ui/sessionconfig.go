package mycodeui

import (
	"strconv"

	"mycode/internal/agent"
	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) applySessionConfig(th *Thread, msg *Message, config *agent.SessionConfig) {
	if th.Provider == ProviderHermes {
		th.ServiceTiers = config.ServiceTiers
		th.CurrentTier = config.CurrentTier
		if !agent.HasServiceTier(th.ServiceTiers, th.ServiceTier) {
			th.ServiceTier = ""
		}
	}
	if config.Mode != "" {
		th.SessionMode = config.Mode
	}
	if window := config.ContextWindow; window != nil && th.Provider == ProviderCodeBuddy {
		th.ContextOptions = window
		if size, err := strconv.Atoi(window.Current); err == nil && size > 0 {
			th.ContextWindow = size
			if msg.Usage != nil {
				msg.Usage.ContextWindow = size
			}
		}
	}
}

func (a *App) renderContextWindowChoices(pal components.Palette, th *Thread) {
	trackRev(&th.sessionRev)
	window := th.ContextOptions
	if window == nil || len(window.Choices) < 2 {
		return
	}
	selected := th.ContextWindowID
	if selected == "" {
		selected = window.Current
	}
	components.MenuDivider(pal)
	ui.Text(a.t("picker.contextWindow")).
		Style(s.Padding(2, 4), s.FontSize(12), s.TextColor(pal.TextMuted), s.SingleLine(true))
	ui.ScrollView().Key("context-window-scroll").Style(s.Width(s.Fill), s.MaxHeight(82)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
			for _, choice := range window.Choices {
				components.GhostButton(pal, choice.Label, nil, pal.Text, choice.Value == selected).
					Key("context-window-" + choice.Value).OnClick(func() {
					th.ContextWindowID = choice.Value
					a.savePreferences()
					a.closeModelPicker()
					a.markChat()
				})
			}
		})
	})
}

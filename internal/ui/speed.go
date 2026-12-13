package mycodeui

import (
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (th *Thread) setModelID(id string) {
	if th.ModelID != id {
		th.ServiceTier = ""
		th.ServiceTiers = nil
		th.CurrentTier = ""
	}
	th.ModelID = id
}

// A staged handoff can still be cancelled. Keep the original thread untouched until send.
func (tab *ChatTab) composerTier(th *Thread) *string {
	if tab.pendingSwitch != nil {
		return &tab.pendingSwitch.serviceTier
	}
	if th == nil {
		return &tab.NewServiceTier
	}
	return &th.ServiceTier
}

func speedModel(models []agent.ModelChoice, id string) agent.ModelChoice {
	for _, m := range models {
		if m.ID == id {
			return m
		}
	}
	return agent.ModelChoice{}
}

func (a *App) speedLabel(tier agent.ServiceTier) string {
	switch strings.ToLower(tier.ID) {
	case "":
		return a.t("speed.inherit")
	case "default", "normal":
		return a.t("speed.standard")
	case "priority", "fast":
		return a.t("speed.fast")
	case "ultrafast":
		return a.t("speed.ultrafast")
	case "auto":
		return a.t("speed.auto")
	case "cold":
		return a.t("speed.cold")
	}
	if tier.Name != "" {
		return tier.Name
	}
	return tier.ID
}

func (a *App) speedSuffix(tier string) string {
	if tier == "" {
		return ""
	}
	return " · " + a.speedLabel(agent.ServiceTier{ID: tier})
}

func (a *App) renderSpeedChoices(pal components.Palette, key string, tiers []agent.ServiceTier, current, selected string, pick func(string)) {
	// Keep a saved override removable even if the provider is temporarily offline.
	if len(tiers) == 0 && selected == "" {
		return
	}
	components.MenuDivider(pal)
	title := a.t("speed.title")
	if current != "" {
		title = a.tf("speed.configured", map[string]any{"tier": a.speedLabel(agent.ServiceTier{ID: current})})
	}
	ui.Text(title).Style(s.Padding(2, 4), s.FontSize(12), s.TextColor(pal.TextMuted), s.SingleLine(true))
	ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Wrap(true)).Children(func() {
		for _, tier := range append([]agent.ServiceTier{{}}, tiers...) {
			components.GhostButton(pal, a.speedLabel(tier), nil, pal.Text, selected == tier.ID).Key(key + "-" + tier.ID).OnClick(func() { pick(tier.ID) })
		}
	})
}

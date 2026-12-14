package mycodeui

import (
	"context"
	"strings"

	"mycode/internal/components"
	"mycode/internal/contract/sdui"
	uisdui "mycode/internal/ui/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) findPluginPage(pluginID, route string) *sdui.PageDeclaration {
	bundle := a.pluginBundle()
	if bundle == nil {
		return nil
	}
	for i := range bundle.Pages {
		p := &bundle.Pages[i]
		if p.PluginID == pluginID && p.Route == route {
			return p
		}
	}
	return nil
}

func (a *App) pluginTabTitle(locale string, tab *ChatTab) string {
	if tab == nil {
		return ""
	}
	if p := a.findPluginPage(tab.PluginID, tab.PluginRoute); p != nil {
		if t := p.Title.Resolve(locale, ""); t != "" {
			return t
		}
	}
	if tab.PluginRoute != "" {
		return tab.PluginRoute
	}
	return tab.PluginID
}

func (a *App) pluginTabIcon(tab *ChatTab) *ui.SVG {
	if tab != nil {
		if p := a.findPluginPage(tab.PluginID, tab.PluginRoute); p != nil && strings.TrimSpace(p.IconSVG) != "" {
			if parsed := cachedDynamicBrandSVG(p.IconSVG); parsed != nil {
				return parsed
			}
		}
		if icon, _, _ := pluginVisualStyle(tab.PluginID, ""); icon != nil {
			return icon
		}
	}
	return icons.sparkles
}

// OpenPluginTab focuses an existing ChatTab for (pluginID, route) if already open
// in any pane, or opens a new native ChatTab in the focused pane (supporting
// pinning, color tags, and 4-way split panes identically to chat tabs).
func (a *App) OpenPluginTab(pluginID, route string) *ChatTab {
	pluginID = strings.TrimSpace(pluginID)
	route = strings.TrimSpace(route)
	if pluginID == "" || route == "" {
		return nil
	}
	a.ShowSettings = false
	a.ShowPluginCenter = false
	for pi, pane := range a.Panes {
		for ti, tab := range pane.Tabs {
			if tab.PluginID == pluginID && tab.PluginRoute == route {
				a.FocusedPane = pi
				pane.ActiveTab = ti
				a.markScreen()
				a.markTabs()
				a.markChat()
				return tab
			}
		}
	}
	pane := a.focusedPane()
	tab := &ChatTab{
		ID:          a.nextID("tab"),
		PluginID:    pluginID,
		PluginRoute: route,
	}
	pane.Tabs = append(pane.Tabs, tab)
	pane.ActiveTab = len(pane.Tabs) - 1
	a.markScreen()
	a.markTabs()
	a.markChat()
	return tab
}

func (a *App) renderPluginTab(pal components.Palette, pane *ChatPane, tab *ChatTab) {
	if pane == nil || tab == nil {
		return
	}
	scopeKey := pane.ID + ":" + tab.ID + ":page:" + tab.PluginID + ":" + tab.PluginRoute
	viewID := "page:" + tab.PluginRoute

	if a.Plugins == nil || a.Plugins.SafeMode() {
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Padding(24)).Children(func() {
			ui.Text(a.t("plugins.safeModeBanner")).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
			ui.Text(a.t("plugins.safeModeDesc")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
		return
	}

	vs := a.ensurePluginViewLoaded(scopeKey, tab.PluginID, viewID, func(ctx context.Context) (*sdui.UIResponse, error) {
		return a.Plugins.RenderPage(ctx, tab.PluginID, tab.PluginRoute)
	})

	ui.ScrollView().Key("plugin-tab-scroll-"+pane.ID+"-"+tab.ID).Scrollbars(false).Style(
		s.Grow(1),
		s.Width(s.Fill),
		s.Background(pal.Background),
		s.Padding(20, 28, 36, 28),
	).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(1040), s.Gap(14)).Children(func() {
				ui.Dynamic(func() {
					_ = a.sig.chatRev.Get()
					_ = a.sig.locale.Get()
					loading := vs.Loading.Get()
					errMsg := vs.LastErr.Get()
					root := vs.Root.Get()
					if loading && root == nil {
						ui.Row().Style(s.Padding(24, 0), s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							ui.Spinner().Style(s.FontSize(13), s.TextColor(pal.TextMuted))
							ui.Text(a.t("plugins.loadingView")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						})
						return
					}
					if errMsg != "" && root == nil {
						errNode := sdui.UINode{
							ID:   "page-err",
							Kind: sdui.NodeCard,
							Tone: sdui.ToneDanger,
							Children: []sdui.UINode{
								{Kind: sdui.NodeText, Tone: sdui.ToneDanger, Props: map[string]any{"text": errMsg, "weight": "medium"}},
							},
						}
						opts := a.buildSDUIRenderOptions(pal, scopeKey, tab.PluginID, viewID, a.ActiveThreadID, vs)
						uisdui.RenderNode(opts, &errNode)
						return
					}
					if root != nil {
						opts := a.buildSDUIRenderOptions(pal, scopeKey, tab.PluginID, viewID, a.ActiveThreadID, vs)
						uisdui.RenderNode(opts, root)
					}
				})
			})
		})
	})
}

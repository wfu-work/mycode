package mycodeui

import (
	"context"
	"strings"

	"mycode/internal/components"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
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

func (a *App) sidebarNavPluginPages() []sdui.PageDeclaration {
	if a.Plugins == nil || a.cachedPluginSafeMode() {
		return nil
	}
	bundle := a.pluginBundle()
	if bundle == nil || len(bundle.Pages) == 0 {
		return nil
	}
	var out []sdui.PageDeclaration
	for _, p := range bundle.Pages {
		if p.SidebarNav && strings.TrimSpace(p.PluginID) != "" && strings.TrimSpace(p.Route) != "" {
			out = append(out, p)
		}
	}
	return out
}

func resolveNamedPluginIcon(name string) *ui.SVG {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "calendar-clock", "calendarclock", "schedule", "cron":
		return icons.calendarClock
	case "clock", "timer":
		return icons.clock
	case "list", "tasks":
		return icons.listChecks
	case "sync", "radio", "relay":
		return icons.radioSync
	case "screen-cast":
		return icons.screenCast
	case "monitor", "desktop", "computer":
		return icons.monitor
	case "server", "ssh", "host":
		return icons.server
	case "bot", "agent":
		return icons.bot
	case "users", "persona", "bots", "team":
		return icons.users
	case "smartphone", "mobile", "phone":
		return icons.smartphone
	case "globe", "browser", "web", "network":
		return icons.globe
	case "megaphone", "broadcast", "webhook":
		return icons.megaphone
	case "bell", "notify", "notification":
		return icons.bell
	case "activity", "pulse", "live":
		return icons.activity
	case "kanban", "board", "issue", "issues", "tracker":
		return icons.kanban
	case "layers", "context", "stack":
		return icons.layers
	case "plug", "mcp", "connector":
		return icons.plug
	case "chart", "chart-line", "metrics":
		return icons.chartLine
	case "gauge", "quota", "meter":
		return icons.gauge
	case "shield", "security", "guard":
		return icons.shield
	case "brain", "ai":
		return icons.brain
	case "terminal", "cli", "device":
		return icons.terminal
	case "send", "paper-plane", "paperplane", "im":
		return icons.paperPlane
	case "chat", "message":
		return icons.chatIcon
	case "folder", "files":
		return icons.folderTree
	case "sparkles", "prompt":
		return icons.sparkles
	case "plugin":
		return icons.plugin
	case "workflow", "dag", "pipeline":
		return icons.workflow
	default:
		return nil
	}
}

func (a *App) pluginPageIcon(p *sdui.PageDeclaration) *ui.SVG {
	if p != nil {
		switch strings.ToLower(strings.TrimSpace(p.PluginID)) {
		case "mycode-scheduled-tasks":
			return icons.calendarClock
		case "mycode-im-channels":
			return icons.paperPlane
		case "mycode-notify-bots":
			return icons.megaphone
		case "mycode-live-tasks":
			return icons.activity
		case "mycode-linear-tracker":
			return icons.kanban
		case "mycode-agent-bots":
			return icons.users
		}
		if strings.TrimSpace(p.IconSVG) != "" {
			if parsed := cachedDynamicBrandSVG(p.IconSVG); parsed != nil {
				return parsed
			}
		}
		if named := resolveNamedPluginIcon(p.Icon); named != nil {
			return named
		}
		if icon, _, _ := pluginVisualStyle(p.PluginID, ""); icon != nil {
			return icon
		}
	}
	return icons.sparkles
}

func (a *App) pluginTabIcon(tab *ChatTab) *ui.SVG {
	if tab != nil {
		if p := a.findPluginPage(tab.PluginID, tab.PluginRoute); p != nil {
			return a.pluginPageIcon(p)
		}
		if icon, _, _ := pluginVisualStyle(tab.PluginID, ""); icon != nil {
			return icon
		}
	}
	return icons.sparkles
}

func (a *App) isSidebarNavPluginTab(tab *ChatTab) bool {
	if tab == nil || !tab.isPluginTab() {
		return false
	}
	p := a.findPluginPage(tab.PluginID, tab.PluginRoute)
	return p != nil && p.SidebarNav
}

func (a *App) isPluginPageActive(pluginID, route string) bool {
	if a.ShowSettings || a.isPluginCenterActive() || a.isWorkflowPageActive() {
		return false
	}
	tab := a.activeTab()
	return tab != nil && tab.PluginID == pluginID && tab.PluginRoute == route
}

func (a *App) reloadPluginPageViews(pluginID, route string) {
	if a == nil {
		return
	}
	suffix := ":page:" + strings.TrimSpace(pluginID) + ":" + strings.TrimSpace(route)
	a.pluginUI.loads.InvalidateMatching(func(k string) bool { return strings.HasSuffix(k, suffix) })
	a.markChat()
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
	a.closeWorkflowPage()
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

	pluginID, route := tab.PluginID, tab.PluginRoute
	loadPage := func(ctx context.Context, mgr *pluginhost.Manager) (*sdui.UIResponse, error) {
		return mgr.RenderPage(ctx, pluginID, route)
	}
	vs := a.ensurePluginViewLoaded(scopeKey, pluginID, viewID, loadPage)

	isFullHeight := func() bool {
		_ = a.sig.chatRev.Get()
		_ = a.ensurePluginViewLoaded(scopeKey, pluginID, viewID, loadPage)
		root := vs.Root.Get()
		if root == nil || root.Props == nil {
			return false
		}
		v, _ := root.Props["full_height"].(bool)
		return v
	}

	ui.Column().Key("plugin-tab-wrap-"+pane.ID+"-"+tab.ID).Style(
		s.Grow(1),
		s.Width(s.Fill),
		s.MinHeight(0),
		s.Background(pal.Background),
	).Children(func() {
		// In floating-card mode with the sidebar visible, sidebar-nav plugin pages
		// (e.g. Scheduled Tasks) hide the chat tab bar so the card sits directly below
		// a 6px stage gutter. Provide a seamless 24px draggable top strip above the
		// scroll viewport so grabbing the top of the card always drags the window.
		ui.Show(func() bool {
			_ = a.sig.panesRev.Get()
			return a.sig.floatingCanvas.Get() && !a.sig.sidebarHidden.Get() && a.isSidebarNavPluginTab(tab) && len(a.Panes) == 1
		}, func() {
			ui.Box().Key("plugin-tab-drag-strip-"+pane.ID+"-"+tab.ID).DragWindow().Style(
				s.Width(s.Fill),
				s.Height(24),
				s.Background(pal.Background),
				s.NoShrink(true),
			)
		})
		ui.Show(isFullHeight, func() {
			ui.Column().Key("plugin-tab-full-"+pane.ID+"-"+tab.ID).Style(
				s.Grow(1),
				s.Width(s.Fill),
				s.MinHeight(0),
				s.Background(pal.Background),
			).Children(func() {
				ui.Dynamic(func() {
					_ = a.sig.chatRev.Get()
					_ = a.sig.panesRev.Get()
					_ = a.sig.locale.Get()
					root := vs.Root.Get()
					if root == nil {
						return
					}
					opts := a.buildSDUIRenderOptions(pal, scopeKey, tab.PluginID, viewID, a.ActiveThreadID, vs)
					opts.DragTopHeader = a.isSidebarNavPluginTab(tab) && len(a.Panes) == 1
					uisdui.RenderNode(opts, root)
				})
			})
		})
		ui.Show(func() bool { return !isFullHeight() }, func() {
			ui.ScrollView().Key("plugin-tab-scroll-"+pane.ID+"-"+tab.ID).TrackScroll(tab.ensurePageScroll()).Scrollbars(false).Style(
				s.Grow(1),
				s.Width(s.Fill),
				s.Background(pal.Background),
				s.Dynamic(func() s.Attr {
					_ = a.sig.panesRev.Get()
					padTop := float32(20)
					if a.isSidebarNavPluginTab(tab) && len(a.Panes) == 1 {
						if a.sig.floatingCanvas.Get() && !a.sig.sidebarHidden.Get() {
							padTop = 0
						} else if !a.sig.floatingCanvas.Get() {
							padTop = 4
						}
					}
					return s.Padding(padTop, 28, 36, 28)
				}),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.MaxWidth(1040), s.Gap(14)).Children(func() {
						ui.Dynamic(func() {
							_ = a.sig.chatRev.Get()
							_ = a.sig.panesRev.Get()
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
								opts.DragTopHeader = a.isSidebarNavPluginTab(tab) && len(a.Panes) == 1
								uisdui.RenderNode(opts, root)
							}
						})
					})
				})
			})
		})
	})
}

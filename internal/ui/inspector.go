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

func inspectorPanelKey(pluginID, panelID string) string {
	return "plugin:" + pluginID + ":" + panelID
}

func (a *App) inspectorPanels() []sdui.InspectorPanelDeclaration {
	if a.Plugins == nil || a.Plugins.SafeMode() {
		return nil
	}
	bundle := a.pluginBundle()
	if bundle == nil || len(bundle.InspectorPanels) == 0 {
		return nil
	}
	return bundle.InspectorPanels
}

func (a *App) findInspectorPanelByKey(key string) *sdui.InspectorPanelDeclaration {
	for _, p := range a.inspectorPanels() {
		if inspectorPanelKey(p.PluginID, p.ID) == key {
			cp := p
			return &cp
		}
	}
	return nil
}

// OpenPluginInspector opens the collapsible right-hand Inspector drawer and
// switches directly to the specified plugin panel.
func (a *App) OpenPluginInspector(pluginID, panelID string) {
	if strings.TrimSpace(panelID) == "" {
		return
	}
	for _, p := range a.inspectorPanels() {
		if p.ID == panelID && (pluginID == "" || p.PluginID == pluginID) {
			a.closePRPanel()
			a.openRightPanelPlugin(p.PluginID, p.ID)
			if pane := a.focusedPane(); pane != nil && pane.ActiveTab == len(pane.Tabs)-1 && len(pane.Tabs) > 1 {
				pane.tabScroll().ScrollTo(1e9, 0)
			}
			return
		}
	}
}

func (a *App) renderInspectorPanelTabs(pal components.Palette) {
	allPanels := a.inspectorPanels()
	panels := make([]sdui.InspectorPanelDeclaration, 0, len(allPanels))
	for _, p := range allPanels {
		if (p.PluginID == fileExplorerPluginID && p.ID == fileExplorerPanelID) ||
			(p.PluginID == deviceMirrorPluginID && p.ID == deviceMirrorPanelID) {
			continue
		}
		panels = append(panels, p)
	}
	if len(panels) == 0 {
		return
	}
	ui.Row().Key("inspector-tab-strip").Style(
		s.Width(s.Fill),
		s.Height(44),
		s.Padding(0, 12),
		s.Gap(6),
		s.Background(pal.Stage),
		s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(pal.BorderSubtle),
		s.Align(s.Center),
		s.NoShrink(true),
	).Children(func() {
		renderPill := func(key, label string, active bool, onClick func()) {
			attrs := []s.Attr{
				s.Padding(4, 9),
				s.Radius(components.RadiusControl),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				components.HoverTransition,
			}
			fg := pal.TextMuted
			if active {
				attrs = append(attrs, s.Background(pal.Surface), s.BorderWidth(1), s.BorderColor(pal.Border), s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: pal.ShadowSoft}))
				fg = pal.Text
			} else {
				attrs = append(attrs, s.Hover(s.Background(pal.SurfaceHover)))
			}
			btn := ui.ButtonBase().Key("insp-tab-" + key).Label(label).Style(attrs...).OnClick(onClick)
			btn.Children(func() {
				ui.Text(label).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(fg), s.SingleLine(true))
			})
		}

		renderPill("changes", a.t("diff.changes"), a.pluginUI.activeInspectorKey == "", func() {
			a.openRightPanelDiff()
		})
		for _, panel := range panels {
			p := panel
			pkey := inspectorPanelKey(p.PluginID, p.ID)
			label := p.Title.Resolve(a.lang(), p.ID)
			renderPill(pkey, label, a.pluginUI.activeInspectorKey == pkey, func() {
				a.openRightPanelPlugin(p.PluginID, p.ID)
			})
		}
	})
}

func (a *App) renderPluginInspectorBody(pal components.Palette, panel *sdui.InspectorPanelDeclaration) {
	if panel == nil || a.Plugins == nil {
		return
	}
	ctxID := a.ActiveThreadID
	scopeKey := "inspector:" + panel.PluginID + ":" + panel.ID + ":" + ctxID
	if panel.PluginID == fileExplorerPluginID && panel.ID == fileExplorerPanelID {
		scopeKey += ":" + a.activeWorkspaceRoot()
	} else if panel.PluginID == deviceMirrorPluginID && panel.ID == deviceMirrorPanelID {
		scopeKey = "inspector:" + panel.PluginID + ":" + panel.ID
	}
	viewID := "inspector:" + panel.ID

	vs := a.ensurePluginViewLoaded(scopeKey, panel.PluginID, viewID, func(ctx context.Context, mgr *pluginhost.Manager) (*sdui.UIResponse, error) {
		return mgr.RenderInspectorPanel(ctx, panel.PluginID, panel.ID, ctxID)
	})

	scrollPadTop, scrollPadRight, scrollPadBottom, scrollPadLeft := float32(12), float32(14), float32(12), float32(14)
	if panel.PluginID == fileExplorerPluginID && panel.ID == fileExplorerPanelID {
		// Reserve a clean 14 DIP right gutter so the floating slim scrollbar
		// never overlaps the header refresh icon or row hover actions.
		scrollPadTop, scrollPadRight, scrollPadBottom, scrollPadLeft = 10, 14, 10, 10
	}
	scrollSt := vs.ScrollState()
	wrapHovered := vs.ScrollHovered()
	scrollWrap := ui.Box().
		Key("inspector-scroll-wrap-"+scopeKey).
		Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).
		OnHover(func(in bool) {
			wrapHovered.Set(in)
		})
	wrapSize := scrollWrap.Size()
	scrollWrap.Children(func() {
		ui.ScrollView().
			Key("inspector-scroll-"+scopeKey).
			TrackScroll(scrollSt).
			Scrollbars(false).
			Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Padding(scrollPadTop, scrollPadRight, scrollPadBottom, scrollPadLeft),
			).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				ui.Dynamic(func() {
					_ = a.sig.diffRev.Get()
					_ = a.sig.locale.Get()
					if vs.Loading.Get() && vs.Root.Get() == nil {
						ui.Row().Style(s.Padding(20, 0), s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							ui.Spinner().Style(s.FontSize(12), s.TextColor(pal.TextMuted))
							ui.Text(a.t("plugins.loadingView")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						})
						return
					}
					if root := vs.Root.Get(); root != nil {
						opts := a.buildSDUIRenderOptions(pal, scopeKey, panel.PluginID, viewID, ctxID, vs)
						uisdui.RenderNode(opts, root)
					}
				})
			})
		})
		components.SlimVerticalScrollbar(pal, "inspector-slim-bar-"+scopeKey, scrollSt, func() float32 {
			return wrapSize.Get().Height
		}, wrapHovered)
	})
}

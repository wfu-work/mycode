package mycodeui

import (
	"context"
	"slices"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
	uisdui "mycode/internal/ui/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) sidebarPluginSections() []sdui.SidebarSectionDeclaration {
	if a == nil || a.Plugins == nil || a.cachedPluginSafeMode() {
		return nil
	}
	bundle := a.pluginBundle()
	if bundle == nil || len(bundle.SidebarSections) == 0 {
		return nil
	}
	out := make([]sdui.SidebarSectionDeclaration, 0, len(bundle.SidebarSections))
	for _, sec := range bundle.SidebarSections {
		if strings.TrimSpace(sec.ID) == "" || strings.TrimSpace(sec.PluginID) == "" {
			continue
		}
		out = append(out, sec)
	}
	return out
}

func (a *App) isPluginSectionCollapsed(secID string) bool {
	if a == nil || a.PluginSectionCollapsed == nil {
		return false
	}
	return a.PluginSectionCollapsed[secID]
}

func (a *App) togglePluginSectionCollapsed(secID string) {
	if a == nil || strings.TrimSpace(secID) == "" {
		return
	}
	if a.PluginSectionCollapsed == nil {
		a.PluginSectionCollapsed = make(map[string]bool)
	}
	a.PluginSectionCollapsed[secID] = !a.PluginSectionCollapsed[secID]
	a.markSidebar()
	a.SaveSettings()
}

func (a *App) invalidateSidebarSectionViews() {
	if a == nil {
		return
	}
	a.pluginUI.loads.InvalidateMatching(func(k string) bool { return strings.HasPrefix(k, "sidebar-sec:") })
	a.markSidebar()
}

func (a *App) loadSidebarSectionItems(sec sdui.SidebarSectionDeclaration) *uisdui.ViewState {
	if a == nil || a.Plugins == nil || strings.TrimSpace(sec.ItemsViewID) == "" {
		return nil
	}
	scopeKey := "sidebar-sec:" + sec.PluginID + ":" + sec.ID
	threadID := a.ActiveThreadID
	return a.ensurePluginViewLoaded(scopeKey, sec.PluginID, sec.ItemsViewID, func(ctx context.Context, mgr *pluginhost.Manager) (*sdui.UIResponse, error) {
		return mgr.RenderSidebarView(ctx, sec.PluginID, sec.ItemsViewID, threadID)
	})
}

func collectSidebarListItems(node *sdui.UINode, out *[]sdui.UINode) {
	if node == nil {
		return
	}
	if node.Kind == sdui.NodeListItem {
		*out = append(*out, *node)
		return
	}
	for i := range node.Children {
		collectSidebarListItems(&node.Children[i], out)
	}
}

func sidebarPropString(props map[string]any, key, lang string) string {
	if len(props) == 0 {
		return ""
	}
	v, ok := props[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case sdui.LocalizedText:
		return strings.TrimSpace(x.Resolve(lang, ""))
	case map[string]any:
		if s, ok := x[lang].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
		if s, ok := x["zh-Hans"].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
		if s, ok := x["en"].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func sidebarPropBool(props map[string]any, key string) bool {
	if len(props) == 0 {
		return false
	}
	b, _ := props[key].(bool)
	return b
}

func (a *App) appendPluginSidebarSections(
	pal components.Palette,
	byGroup map[string][]*Thread,
	q string,
	statusFilter int,
	activeID string,
	add func(string, func()),
) {
	sections := a.sidebarPluginSections()
	if len(sections) == 0 {
		return
	}
	lang := a.lang()
	pe := a.pluginPatchEngine()
	for _, rawSec := range sections {
		sec := rawSec
		secKey := strings.ToLower(strings.TrimSpace(sec.ID))
		if pe.IsHidden("v1:sidebar:sections", secKey) {
			continue
		}

		var vs *uisdui.ViewState
		var dynamicItems []sdui.UINode
		sectionHidden := false
		if strings.TrimSpace(sec.ItemsViewID) != "" {
			vs = a.loadSidebarSectionItems(sec)
			if vs != nil {
				if root := vs.Root.Get(); root != nil {
					if sidebarPropBool(root.Props, "hidden") {
						sectionHidden = true
					}
					var raw []sdui.UINode
					collectSidebarListItems(root, &raw)
					for _, item := range raw {
						if q != "" {
							title := strings.ToLower(sidebarPropString(item.Props, "title", lang))
							sub := strings.ToLower(sidebarPropString(item.Props, "subtitle", lang))
							meta := strings.ToLower(sidebarPropString(item.Props, "meta", lang))
							if !strings.Contains(title, q) && !strings.Contains(sub, q) && !strings.Contains(meta, q) {
								continue
							}
						}
						if statusFilter == 2 && sidebarPropString(item.Props, "dot_tone", lang) != "success" {
							continue
						}
						dynamicItems = append(dynamicItems, item)
					}
				}
			}
		}
		if sectionHidden {
			continue
		}

		groupThreads := byGroup[sec.ID]
		totalCount := len(dynamicItems) + len(groupThreads)
		folded := q == "" && a.isPluginSectionCollapsed(sec.ID)

		secLabel := pe.Rename("v1:sidebar:sections", secKey, lang, sec.Title.Resolve(lang, sec.ID))
		addLabel := sec.AddTitle.Resolve(lang, "")
		if addLabel == "" && strings.TrimSpace(sec.AddViewID) != "" {
			addLabel = secLabel
		}
		manageLabel := sec.ManageTitle.Resolve(lang, secLabel)
		emptyText := sec.EmptyText.Resolve(lang, a.t("sidebar.emptySessionsShort"))
		if q != "" || statusFilter != 0 {
			emptyText = a.t("sidebar.noMatches")
		}

		var onAdd func()
		if strings.TrimSpace(sec.AddViewID) != "" {
			onAdd = func() {
				a.openOrToggleSidebarPluginPopover(sec.PluginID, sec.AddViewID, addLabel, 316, a.ActiveThreadID)
			}
		}

		var beforeAdd func()
		if strings.TrimSpace(sec.ManageRoute) != "" {
			beforeAdd = func() {
				manageBtn := ui.ButtonBase().Group().Key("sec-manage-"+secKey).
					Label(manageLabel).
					Tooltip(manageLabel).
					Style(
						s.Width(22),
						s.Height(22),
						s.Radius(6),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
						s.Opacity(0.65),
						s.GroupHover(s.Opacity(1)),
						s.Hover(s.Opacity(1), s.Background(pal.SurfaceHover), s.Scale(1.05)),
						components.PressScale(0.92),
						ui.Animate(&ui.Transition{Animation: components.AnimFast, Colors: true, Opacity: true, Pose: true}),
					).OnClick(func() {
					a.ClosePluginPopover()
					if vs != nil && strings.TrimSpace(sec.ItemsViewID) != "" {
						a.dispatchPluginUIEvent(vs, sec.PluginID, sec.ItemsViewID, "open_full_workbench", a.ActiveThreadID, nil)
					} else {
						a.OpenPluginTab(sec.PluginID, sec.ManageRoute)
						a.Sync()
					}
				})
				manageBtn.Children(func() {
					ui.Icon(icons.sliders).Style(s.FontSize(13.5), s.TextColor(pal.IconMuted), s.GroupHover(s.TextColor(pal.Text)), components.IconHoverAttr(icons.sliders))
				})
			}
		}

		add("psec-hdr-"+secKey, func() {
			hasUnread := ui.NewMemo(func() bool {
				return folded && slices.ContainsFunc(groupThreads, (*Thread).watchUnread)
			})
			ui.Column().Style(s.Width(s.Fill), s.Padding(12, 0, 0, 0), s.Gap(3)).Children(func() {
				a.renderSidebarSectionHeader(
					pal,
					"psec-"+secKey,
					secLabel,
					secLabel,
					sectionBadge(totalCount, folded),
					hasUnread,
					addLabel,
					onAdd,
					func() { a.togglePluginSectionCollapsed(sec.ID) },
					beforeAdd,
				)
				if !folded && totalCount == 0 {
					ui.Text(emptyText).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.Opacity(0.65), s.Padding(2, 8, 2, 8))
				}
			})
		})

		if folded || totalCount == 0 {
			continue
		}

		isManageTabActive := strings.TrimSpace(sec.ManageRoute) != "" && a.isPluginPageActive(sec.PluginID, sec.ManageRoute)
		for idx, rawItem := range dynamicItems {
			item := rawItem
			i := idx
			itemKey := item.ID
			if itemKey == "" {
				itemKey = secKey + "-item-" + item.ActionID
			}
			add("psec-item-"+secKey+"-"+itemKey, func() {
				top := float32(2)
				if i == 0 {
					top = 4
				}
				ui.Box().Style(s.Width(s.Fill), s.Padding(top, 0, 0, 0)).Children(func() {
					a.renderPluginSidebarItemRow(pal, sec, vs, item, isManageTabActive)
				})
			})
		}

		for idx, rawTh := range groupThreads {
			th := rawTh
			i := idx
			add("psec-th-"+secKey+"-"+th.ID, func() {
				top := float32(2)
				if i == 0 && len(dynamicItems) == 0 {
					top = 4
				}
				ui.Box().Style(s.Width(s.Fill), s.Padding(top, 0, 0, 0)).Children(func() {
					a.renderSessionRow(pal, "psec-"+secKey+"-", th, nil, "", th.ID == activeID, true, "")
				})
			})
		}
	}
}

func (a *App) renderPluginSidebarItemRow(
	pal components.Palette,
	sec sdui.SidebarSectionDeclaration,
	vs *uisdui.ViewState,
	item sdui.UINode,
	sectionPageActive bool,
) {
	lang := a.lang()
	title := sidebarPropString(item.Props, "title", lang)
	if title == "" {
		title = item.ID
	}
	meta := sidebarPropString(item.Props, "meta", lang)
	iconName := sidebarPropString(item.Props, "icon", lang)
	dotTone := sidebarPropString(item.Props, "dot_tone", lang)
	active := sectionPageActive && sidebarPropBool(item.Props, "selected")

	padV := float32(6)
	if a.CompactDensity {
		padV = 4
	}
	attrs := []s.Attr{
		s.Width(s.Fill),
		s.Padding(padV, 8),
		s.Radius(8),
		s.Gap(6),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.BorderWidth(1),
		s.BorderColor(s.Transparent),
		s.Cursor(s.CursorPointer),
		components.PressScale(0.985),
		components.HoverTransition,
	}
	if active {
		attrs = append(attrs, s.Background(pal.SurfaceActive))
	} else {
		attrs = append(attrs, s.Hover(s.Background(pal.SurfaceHover)))
	}

	row := ui.ButtonBase().Group().Key("psec-row-" + sec.ID + "-" + item.ID).Label(title).Style(attrs...).OnClick(func() {
		a.ClosePluginPopover()
		if item.ActionID != "" {
			a.dispatchPluginUIEvent(vs, sec.PluginID, sec.ItemsViewID, item.ActionID, a.ActiveThreadID, nil)
		} else if strings.TrimSpace(sec.ManageRoute) != "" {
			a.OpenPluginTab(sec.PluginID, sec.ManageRoute)
			a.Sync()
		}
	})
	row.Children(func() {
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Center), s.Justify(s.Start)).Children(func() {
			ui.Box().Style(s.Width(18), s.Height(18), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				ic := resolveNamedPluginIcon(iconName)
				if ic == nil {
					ic = icons.users
				}
				icCol := pal.IconMuted
				if active {
					icCol = components.MesoSettingsTokens().ActiveIcon
				}
				ui.Icon(ic).Style(s.FontSize(14.5), s.TextColor(icCol), components.IconHoverAttr(ic))
			})
			txtWeight := components.WeightRegular
			txtCol := pal.Text.Alpha(0.88)
			if active {
				txtWeight = components.WeightMedium
				txtCol = pal.Text
			}
			ui.Text(title).Style(
				s.FontSize(12.5),
				s.FontWeight(txtWeight),
				s.TextColor(txtCol),
				s.SingleLine(true),
				s.Grow(1),
				s.MinWidth(0),
			)
		})
		if dotTone != "" || meta != "" {
			ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				if dotTone == "success" {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Success), s.NoShrink(true))
				} else if dotTone == "warning" {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Warning), s.NoShrink(true))
				}
				if meta != "" {
					ui.Text(meta).Style(
						s.Font(pal.EffectiveMonoFont()),
						s.FontSize(10),
						s.FontFeatures(components.TabularNums),
						s.TextColor(pal.TextMuted),
						s.Opacity(0.75),
						s.SingleLine(true),
					)
				}
			})
		}
	})
}

func (a *App) openNewPersonaSessionTab(sourcePluginID string, target *sdui.NewSessionTarget) *ChatTab {
	if a == nil || target == nil {
		return nil
	}
	cp := *target
	if strings.TrimSpace(cp.PluginID) == "" {
		cp.PluginID = strings.TrimSpace(sourcePluginID)
	}
	cp.GroupKey = strings.TrimSpace(cp.GroupKey)
	cp.Title = strings.TrimSpace(cp.Title)
	cp.Badge = strings.TrimSpace(cp.Badge)
	cp.Avatar = strings.TrimSpace(cp.Avatar)
	cp.Subtitle = strings.TrimSpace(cp.Subtitle)
	cp.SystemPrompt = strings.TrimSpace(cp.SystemPrompt)
	cp.Provider = strings.TrimSpace(cp.Provider)
	cp.ModelID = strings.TrimSpace(cp.ModelID)
	cp.WorkDir = strings.TrimSpace(cp.WorkDir)
	if len(target.Suggestions) > 0 {
		cp.Suggestions = slices.Clone(target.Suggestions)
	}

	a.ClosePluginPopover()
	a.ShowSettings = false
	a.ShowPluginCenter = false
	a.closeWorkflowPage()

	pane := a.focusedPane()
	mode := NewSessionQuick
	repoIdx := 0
	if cp.WorkDir != "" && len(a.Repos) > 0 {
		for idx, r := range a.Repos {
			if strings.EqualFold(r.Name, cp.WorkDir) || r.Path == cp.WorkDir || r.ID == cp.WorkDir {
				mode = NewSessionMainRepo
				repoIdx = idx
				break
			}
		}
	}

	tab := a.newBlankTab()
	tab.NewSessionMode = mode
	tab.NewRepoIdx = repoIdx
	tab.NewSessionPersona = &cp
	if cp.Provider != "" {
		prov := Provider(cp.Provider)
		if _, ok := a.providerRegistry().Get(agent.Provider(prov)); ok {
			tab.NewProvider = prov
		}
	}
	if cp.ModelID != "" {
		tab.NewModelID = cp.ModelID
	}

	pane.Tabs = append(pane.Tabs, tab)
	pane.ActiveTab = len(pane.Tabs) - 1
	a.ActiveThreadID = ""
	a.markScreen()
	a.markTabs()
	a.markChat()
	a.markSidebar()
	return tab
}

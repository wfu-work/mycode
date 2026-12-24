package mycodeui

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
	uisdui "mycode/internal/ui/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func pluginConfigSettingsKey(pluginID string) string {
	return "plugin-cfg:" + pluginID
}

// pluginSettingsEntry unifies explicit manifest settings_tabs (Arc SDUI) and
// declarative config_schema plugins into a single Settings navigation model.
type pluginSettingsEntry struct {
	Key       string
	PluginID  string
	Title     string
	Subtitle  string
	IconName  string
	Keywords  string
	Priority  int
	HasSDUI   bool
	HasConfig bool
	Tab       *sdui.SettingsTabDeclaration
	Installed *plugin.InstalledPlugin
}

// allPluginSettingsEntries returns every enabled plugin that exposes either an
// explicit settings_tabs view or a declarative config_schema, sorted stably.
func (a *App) allPluginSettingsEntries() []pluginSettingsEntry {
	if a.Plugins == nil || a.cachedPluginSafeMode() {
		return nil
	}

	installed := a.cachedInstalledPlugins()
	installedByID := make(map[string]plugin.InstalledPlugin, len(installed))
	for _, pl := range installed {
		installedByID[pl.ID] = pl
	}

	lang := a.lang()
	explicitPlugin := make(map[string]bool)
	configAttached := make(map[string]bool)
	var entries []pluginSettingsEntry

	// 1. Explicit settings_tabs contributed by enabled plugins.
	for _, rawTab := range a.pluginSettingsTabs() {
		tab := rawTab
		explicitPlugin[tab.PluginID] = true
		entry := pluginSettingsEntry{
			Key:      pluginSettingsTabKey(tab.PluginID, tab.ID),
			PluginID: tab.PluginID,
			Title:    tab.Title.Resolve(lang, tab.ID),
			IconName: strings.TrimSpace(tab.Icon),
			Keywords: strings.TrimSpace(tab.Keywords),
			Priority: tab.Priority,
			HasSDUI:  true,
			Tab:      &tab,
		}
		if pl, ok := installedByID[tab.PluginID]; ok {
			plCopy := pl
			entry.Installed = &plCopy
			entry.Subtitle = pl.Manifest.Description.Resolve(lang, "")
			if !configAttached[tab.PluginID] && len(pl.Manifest.ConfigSchema) > 0 {
				entry.HasConfig = true
				configAttached[tab.PluginID] = true
			}
		}
		entries = append(entries, entry)
	}

	// 2. Enabled plugins that declare config_schema without explicit settings_tabs.
	for _, pl := range installed {
		if !pl.Enabled || explicitPlugin[pl.ID] || len(pl.Manifest.ConfigSchema) == 0 {
			continue
		}
		plCopy := pl
		entries = append(entries, pluginSettingsEntry{
			Key:       pluginConfigSettingsKey(pl.ID),
			PluginID:  pl.ID,
			Title:     pl.Manifest.Name.Resolve(lang, pl.ID),
			Subtitle:  pl.Manifest.Description.Resolve(lang, ""),
			Keywords:  pl.ID,
			Priority:  100,
			HasSDUI:   false,
			HasConfig: true,
			Installed: &plCopy,
		})
	}

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Priority != entries[j].Priority {
			return entries[i].Priority < entries[j].Priority
		}
		ti, tj := strings.ToLower(entries[i].Title), strings.ToLower(entries[j].Title)
		if ti != tj {
			return ti < tj
		}
		return entries[i].Key < entries[j].Key
	})
	return entries
}

func (a *App) findPluginSettingsEntryByKey(key string) *pluginSettingsEntry {
	if strings.TrimSpace(key) == "" {
		return nil
	}
	for _, item := range a.allPluginSettingsEntries() {
		if item.Key == key {
			cp := item
			return &cp
		}
	}
	return nil
}

func resolvePluginSettingsVisual(entry pluginSettingsEntry) (*ui.SVG, s.Color, s.Color) {
	rt := plugin.RuntimeSidecar
	if entry.Installed != nil {
		rt = entry.Installed.Manifest.Runtime
	}
	fallbackIcon, bg, fg := pluginVisualStyle(entry.PluginID, rt)

	// Keep official plugin icons consistent with their dedicated visual identities
	// so no two Settings sidebar entries share an identical icon.
	switch strings.ToLower(strings.TrimSpace(entry.PluginID)) {
	case desktopPluginID:
		return icons.screenCast, bg, fg
	case "mycode-mobile-sync":
		return icons.radioSync, bg, fg
	case "mycode-prompt-library":
		return icons.file, bg, fg
	case "mycode-workflow-templates":
		return icons.workflow, bg, fg
	case "mycode-notify-bots":
		return icons.megaphone, bg, fg
	case "mycode-im-channels":
		return icons.paperPlane, bg, fg
	case "mycode-scheduled-tasks":
		return icons.calendarClock, bg, fg
	case "mycode-live-tasks":
		return icons.activity, bg, fg
	case "mycode-linear-tracker":
		return icons.kanban, bg, fg
	case "mycode-agent-bots":
		return icons.users, bg, fg
	case "mycode-ssh-remote":
		return icons.server, bg, fg
	case "mycode-model-catalog":
		return icons.sparkles, bg, fg
	case "mycode-step-usage":
		return icons.chartLine, bg, fg
	case "mycode-context-window":
		return icons.layers, bg, fg
	case "mycode-mcp-hub", pluginhost.UniversalPluginID:
		return icons.plug, bg, fg
	case "mycode-ui-customize":
		return icons.paintbrush, bg, fg
	}

	switch strings.ToLower(strings.TrimSpace(entry.IconName)) {
	case "sync", "radio", "relay":
		return icons.radioSync, bg, fg
	case "screen-cast":
		return icons.screenCast, bg, fg
	case "monitor", "desktop", "computer":
		return icons.monitor, bg, fg
	case "server", "ssh", "host":
		return icons.server, bg, fg
	case "bot", "agent":
		return icons.bot, bg, fg
	case "users", "persona", "bots", "team":
		return icons.users, bg, fg
	case "smartphone", "mobile", "phone":
		return icons.smartphone, bg, fg
	case "globe", "browser", "web", "network":
		return icons.globe, bg, fg
	case "megaphone", "broadcast", "webhook":
		return icons.megaphone, bg, fg
	case "bell", "notify", "notification":
		return icons.bell, bg, fg
	case "activity", "pulse", "live", "monitor-pulse":
		return icons.activity, bg, fg
	case "kanban", "board", "issue", "issues", "tracker":
		return icons.kanban, bg, fg
	case "layers", "context", "stack":
		return icons.layers, bg, fg
	case "plug", "mcp", "connector":
		return icons.plug, bg, fg
	case "chart", "chart-line", "metrics":
		return icons.chartLine, bg, fg
	case "gauge", "quota", "meter":
		return icons.gauge, bg, fg
	case "shield", "security", "guard":
		return icons.shield, bg, fg
	case "brain", "ai":
		return icons.brain, bg, fg
	case "terminal", "cli", "device":
		return icons.terminal, bg, fg
	case "send", "paper-plane", "paperplane", "im":
		return icons.paperPlane, bg, fg
	case "chat", "message":
		return icons.chatIcon, bg, fg
	case "calendar-clock", "calendarclock", "schedule", "cron":
		return icons.calendarClock, bg, fg
	case "clock", "timer":
		return icons.clock, bg, fg
	case "list", "tasks":
		return icons.listChecks, bg, fg
	case "wrench", "tool", "tools":
		return icons.wrench, bg, fg
	case "folder", "files":
		return icons.folderTree, bg, fg
	case "file", "prompt", "doc":
		return icons.file, bg, fg
	case "code":
		return icons.fileCode, bg, fg
	case "sparkles":
		return icons.sparkles, bg, fg
	case "sliders", "settings":
		return icons.sliders, bg, fg
	case "qr", "qrcode":
		return icons.qrCode, bg, fg
	case "paintbrush", "brush":
		return icons.paintbrush, bg, fg
	case "palette", "theme":
		return icons.paletteIcon, bg, fg
	case "plugin":
		return icons.plugin, bg, fg
	case "workflow", "dag", "pipeline":
		return icons.workflow, bg, fg
	default:
		return fallbackIcon, bg, fg
	}
}

func resolvePluginSettingsIcon(entry pluginSettingsEntry) *ui.SVG {
	ic, _, _ := resolvePluginSettingsVisual(entry)
	return ic
}

// pluginSettingsNavSignature returns a compact structural fingerprint for the
// Plugin Settings navigation group so unrelated settingsRev bumps (like toggling
// switches in General or switching tabs) never tear down or flicker the nav rail.
func (a *App) pluginSettingsNavSignature() string {
	_ = a.sig.settingsRev.Get()
	loc := a.sig.locale.Get()
	activeKey := a.sig.activePluginSettingsKey.Get()
	if a.Plugins == nil {
		return "none"
	}
	safeMode := a.cachedPluginSafeMode()
	entries := a.allPluginSettingsEntries()
	collapsed := a.pluginUI.settingsGroupCollapsed
	if activeKey != "" {
		collapsed = false
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%t|%t|", loc, safeMode, collapsed)
	for _, e := range entries {
		b.WriteString(e.Key)
		b.WriteByte(':')
		b.WriteString(e.Title)
		b.WriteByte(',')
	}
	return b.String()
}

// renderPluginSettingsNavItems renders the dedicated "Plugin Settings" group in
// the Settings left navigation rail.
func (a *App) renderPluginSettingsNavItems(pal components.Palette) {
	if a.Plugins == nil {
		return
	}
	safeMode := a.cachedPluginSafeMode()
	entries := a.allPluginSettingsEntries()
	if !safeMode && len(entries) == 0 {
		return
	}

	collapsed := a.pluginUI.settingsGroupCollapsed
	if a.pluginUI.activeSettingsKey != "" {
		collapsed = false
	}

	ui.Column().Key("set-grp-plugin-settings").Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		// Group header row with count pill and collapse chevron.
		hdrBtn := ui.ButtonBase().
			Key("set-grp-plugins-toggle").
			Label(a.t("settings.group.pluginSettings")).
			Style(
				s.ZIndex(1),
				s.Width(s.Fill),
				s.Padding(2, 10, 3, 10),
				s.Radius(6),
				s.Gap(6),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).OnClick(func() {
			a.pluginUI.settingsGroupCollapsed = !a.pluginUI.settingsGroupCollapsed
			a.markSettings()
		})
		hdrBtn.Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
				ui.Text(a.t("settings.group.pluginSettings")).Style(
					s.FontSize(11),
					s.FontWeight(components.WeightRegular),
					s.TextColor(pal.TextMuted.Alpha(0.86)),
					s.SingleLine(true),
				)
				if len(entries) > 0 {
					ui.Box().Style(
						s.Padding(0, 5),
						s.Height(15),
						s.Radius(999),
						s.Background(pal.SurfaceHover),
						s.Align(s.Center),
						s.Justify(s.Center),
					).Children(func() {
						ui.Text(fmt.Sprintf("%d", len(entries))).Style(
							s.FontSize(10),
							s.FontWeight(components.WeightMedium),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
						)
					})
				}
			})
			chev := icons.chevronD
			if collapsed {
				chev = icons.chevronR
			}
			ui.Icon(chev).Style(s.FontSize(10), s.TextColor(pal.TextMuted.Alpha(0.75)), s.NoShrink(true))
		})

		if collapsed {
			return
		}

		if safeMode {
			ui.Text(a.t("settings.pluginSettings.safeMode")).Style(
				s.FontSize(11),
				s.TextColor(pal.TextMuted),
				s.Padding(4, 10, 4, 10),
			)
		} else {
			for _, item := range entries {
				entry := item
				components.NavItem(pal, "settings-plugin-tab-"+entry.Key, resolvePluginSettingsIcon(entry), entry.Title, func() bool {
					return a.sig.settingsSearch.Get() == "" && a.sig.activePluginSettingsKey.Get() == entry.Key
				}).OnClick(func() {
					a.selectPluginSettingsEntry(entry.Key)
				})
			}
		}
	})
}

// renderPluginSettingsEntryBody renders the unified right-hand Settings canvas
// for any plugin settings entry (pure SDUI, pure config_schema, or hybrid).
func (a *App) renderPluginSettingsEntryBody(pal components.Palette, entry *pluginSettingsEntry) {
	if entry == nil || a.Plugins == nil {
		return
	}

	var scopeKey string
	if entry.HasSDUI && entry.Tab != nil {
		scopeKey = "settings:" + entry.Tab.PluginID + ":" + entry.Tab.ID
	}

	icon, iconBg, iconFg := resolvePluginSettingsVisual(*entry)
	subtitle := strings.TrimSpace(entry.Subtitle)
	if subtitle == "" {
		if !entry.HasSDUI {
			subtitle = a.t("settings.pluginSettings.autoGenerated")
		} else {
			subtitle = entry.PluginID
		}
	}

	ui.Column().Key("sec-plugin-entry-"+entry.Key).Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
		// 1. Unified plugin header row with icon tile, status badges, refresh & details link.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(12), s.Grow(1), s.MinWidth(0)).Children(func() {
				components.AppIconTile(icon, iconBg, iconFg, 36)
				ui.Column().Style(s.Gap(3), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						ui.Text(entry.Title).Style(
							s.FontSize(15),
							s.FontWeight(components.WeightSemibold),
							s.LetterSpacing(components.TrackingHeading),
							s.TextColor(pal.Text),
						)
						if entry.Installed != nil {
							if v := strings.TrimSpace(entry.Installed.CurrentVersion); v != "" {
								components.Badge(pal.SurfaceHover, pal.TextMuted, "v"+v)
							}
							stBg, stFg := pluginStateColors(pal, entry.Installed.State)
							components.Badge(stBg, stFg, a.pluginStateLabel(entry.Installed.State))
						}
					})
					ui.Text(subtitle).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				})
			})

			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				if entry.HasSDUI && entry.Tab != nil {
					components.IconButton(pal, a.t("diff.refresh"), icons.refresh, false).
						Key("plugin-settings-refresh-" + entry.Tab.PluginID + "-" + entry.Tab.ID).
						OnClick(func() { a.reloadPluginView(scopeKey) })
				}
				if entry.Installed != nil {
					plID := entry.PluginID
					components.GhostButton(pal, a.t("settings.pluginSettings.openDetails"), icons.external, pal.TextSecondary, false).
						Key("plugin-settings-details-" + plID).
						OnClick(func() {
							a.OpenPluginCenter()
							a.openInstalledPluginDetail(plID)
							a.Sync()
						})
				}
			})
		})

		// 2. Custom Arc SDUI view (when declared via settings_tabs).
		if entry.HasSDUI && entry.Tab != nil {
			tab := entry.Tab
			viewID := "settings:" + tab.ID
			vs := a.ensurePluginViewLoaded(scopeKey, tab.PluginID, viewID, func(ctx context.Context, mgr *pluginhost.Manager) (*sdui.UIResponse, error) {
				return mgr.RenderSettingsTab(ctx, tab.PluginID, tab.ID)
			})
			ui.Watch(func() string {
				if root := vs.Root.Get(); root != nil {
					return root.ID
				}
				return ""
			}, func(cur, prev string) {
				if cur != "" && prev != "" && cur != prev && a.pluginUI.settingsScroll != nil {
					a.pluginUI.settingsScroll.ScrollTo(0, 0)
				}
			})
			ui.Dynamic(func() {
				_ = a.sig.locale.Get()
				if vs.Loading.Get() && vs.Root.Get() == nil {
					ui.Row().Style(s.Padding(20, 0), s.Gap(8), s.Align(s.Center)).Children(func() {
						components.Spinner(12.5, pal.TextMuted)
						ui.Text(a.t("plugins.loadingView")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					})
					return
				}
				if errMsg := strings.TrimSpace(vs.LastErr.Get()); errMsg != "" && vs.Root.Get() == nil {
					components.GroupedSection(pal, "plugin-settings-err-"+tab.PluginID, "", "", func() {
						ui.Row().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Align(s.Center)).Children(func() {
							ui.Icon(icons.alertCircle).Style(s.FontSize(14), s.TextColor(pal.Danger), s.NoShrink(true))
							ui.Text(errMsg).Style(s.FontSize(12), s.TextColor(pal.Danger))
						})
					})
					return
				}
				if root := vs.Root.Get(); root != nil {
					opts := a.buildSDUIRenderOptions(pal, scopeKey, tab.PluginID, viewID, "", vs)
					uisdui.RenderNode(opts, root)
				}
			})
		}

		// 2b. Native live subscription quota polling switches for Quota & Cost plugin.
		if entry.PluginID == quotaMonitorPluginID {
			components.GroupedSection(
				pal,
				"plugin-settings-live-quota",
				a.t("usageModal.settingsLiveQuotaTitle"),
				a.t("usageModal.settingsLiveQuotaDesc"),
				func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
						a.renderQuotaControlsEmbedded(pal)
						for _, model := range a.providerCatalog() {
							if !a.providerRegistry().SupportsQuota(agent.Provider(model.Provider)) {
								continue
							}
							installed := a.CLIStatus[agent.Provider(model.Provider)].Installed
							a.renderAgentQuotaStandalone(pal, model, installed)
						}
						a.renderQuotaTopBarSettingsRow(pal)
					})
				},
			)
		}

		// 3. Host-managed Configuration & Secrets section (for both Hybrid and config_schema-only plugins).
		if entry.HasConfig && entry.Installed != nil {
			pl := *entry.Installed
			st := a.ensurePluginCenterState()
			components.GroupedSection(
				pal,
				"plugin-settings-cfg-"+pl.ID,
				a.t("settings.pluginSettings.configSection"),
				a.t("settings.pluginSettings.configSectionDesc"),
				func() {
					ui.Box().Style(s.Width(s.Fill), s.Padding(12, 14)).Children(func() {
						a.renderPluginConfigFormBody(pal, st, pl)
					})
				},
			)
		}
	})
}

// renderPluginSettingsSearchResults surfaces matching plugin settings pages in
// the Settings top search box across titles, keywords, and config_schema fields.
func (a *App) renderPluginSettingsSearchResults(pal components.Palette, q string) bool {
	if q == "" || a.Plugins == nil {
		return false
	}
	entries := a.allPluginSettingsEntries()
	if len(entries) == 0 {
		return false
	}

	lang := a.lang()
	groupTitle := a.t("settings.group.pluginSettings")
	type matchedEntry struct {
		entry       pluginSettingsEntry
		matchedHint string
	}
	var matched []matchedEntry

	for _, entry := range entries {
		hit := matchesQuery(q, entry.Title, entry.Subtitle, entry.PluginID, entry.Keywords, groupTitle)
		hint := ""
		if entry.Installed != nil {
			for _, f := range entry.Installed.Manifest.ConfigSchema {
				lbl := f.Label.Resolve(lang, f.Key)
				desc := f.Description.Resolve(lang, "")
				if matchesQuery(q, f.Key, lbl, desc) {
					hit = true
					if hint == "" {
						hint = lbl
					}
					break
				}
			}
		}
		if hit {
			matched = append(matched, matchedEntry{entry: entry, matchedHint: hint})
		}
	}
	if len(matched) == 0 {
		return false
	}

	ui.Column().Key("sec-plugin-settings-search").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		renderSettingsSectionHeader(pal, groupTitle, a.t("settings.pluginSettings.configSectionDesc"))
		components.GroupedSection(pal, "sec-plugin-settings-search-list", "", "", func() {
			for idx, item := range matched {
				m := item
				if idx > 0 {
					components.Divider(pal)
				}
				icon, iconBg, iconFg := resolvePluginSettingsVisual(m.entry)
				sub := m.entry.Subtitle
				if m.matchedHint != "" {
					if sub != "" {
						sub = m.matchedHint + " · " + sub
					} else {
						sub = m.matchedHint
					}
				}
				if sub == "" {
					sub = m.entry.PluginID
				}
				rowBtn := ui.ButtonBase().
					Key("settings-search-plugin-"+m.entry.Key).
					Label(groupTitle+" "+m.entry.Title).
					Style(
						s.Width(s.Fill),
						s.Padding(10, 12),
						s.Gap(10),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.SurfaceHover)),
						components.HoverTransition,
					).OnClick(func() {
					a.SettingsSearch = ""
					a.pluginUI.settingsGroupCollapsed = false
					a.pluginUI.activeSettingsKey = m.entry.Key
					a.markSettings()
				})
				rowBtn.Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(10), s.Grow(1), s.MinWidth(0)).Children(func() {
						components.AppIconTile(icon, iconBg, iconFg, 28)
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text(m.entry.Title).Style(
								s.FontSize(13),
								s.FontWeight(components.WeightMedium),
								s.TextColor(pal.Text),
								s.SingleLine(true),
							)
							ui.Text(sub).Style(
								s.FontSize(11.5),
								s.TextColor(pal.TextMuted),
								s.SingleLine(true),
							)
						})
					})
					ui.Icon(icons.chevronR).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.NoShrink(true))
				})
			}
		})
	})
	return true
}

// renderPluginSettingsTabBody delegates to renderPluginSettingsEntryBody for
// callers holding a direct SettingsTabDeclaration.
func (a *App) renderPluginSettingsTabBody(pal components.Palette, tab *sdui.SettingsTabDeclaration) {
	if tab == nil {
		return
	}
	if entry := a.findPluginSettingsEntryByKey(pluginSettingsTabKey(tab.PluginID, tab.ID)); entry != nil {
		a.renderPluginSettingsEntryBody(pal, entry)
		return
	}
	cp := *tab
	a.renderPluginSettingsEntryBody(pal, &pluginSettingsEntry{
		Key:      pluginSettingsTabKey(tab.PluginID, tab.ID),
		PluginID: tab.PluginID,
		Title:    tab.Title.Resolve(a.lang(), tab.ID),
		IconName: tab.Icon,
		Keywords: tab.Keywords,
		Priority: tab.Priority,
		HasSDUI:  true,
		Tab:      &cp,
	})
}

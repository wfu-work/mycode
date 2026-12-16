package mycodeui

import (
	"fmt"
	"strings"

	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	settingsSecGeneral       = 0
	settingsSecAppearance    = 1
	settingsSecAgents        = 2
	settingsSecWorktrees     = 3
	settingsSecNotifications = 4
	settingsSecRemote        = 5
	settingsSecChat          = 6
	settingsSecAbout         = 7
	settingsSecLicenses      = 8
	settingsSecShortcuts     = 9
	settingsSecMsgNotify     = 10
)

func (a *App) closeSettings() {
	a.ShowSettings = false
	a.LangPicker.Open = false
	a.MobileQRModalOpen = false
	a.cancelRecordingShortcut()
	a.closeFontPicker()
	a.closeModelPicker()
	a.clearAutoUnreadVisibleThreads()
	if a.Win != nil && strings.TrimSpace(a.WorkspaceName) != "" {
		a.Win.SetTitle(strings.TrimSpace(a.WorkspaceName))
	}
	a.savePreferences()
	a.markScreen()
}

func (a *App) selectSettingsSection(sec int) {
	a.pluginUI.activeSettingsKey = ""
	a.SettingsSection = sec
	a.SettingsSearch = ""
	a.LangPicker.Open = false
	a.cancelRecordingShortcut()
	a.closeFontPicker()
	a.closeModelPicker()
	if a.sig.activePluginSettingsKey != nil {
		a.sig.activePluginSettingsKey.Set("")
	}
	if a.sig.settingsSearch != nil {
		a.sig.settingsSearch.Set("")
	}
	if a.sig.settingsSection != nil {
		a.sig.settingsSection.Set(sec)
	}
}

func (a *App) selectPluginSettingsEntry(key string) {
	a.pluginUI.activeSettingsKey = key
	a.SettingsSearch = ""
	a.LangPicker.Open = false
	a.cancelRecordingShortcut()
	a.closeFontPicker()
	a.closeModelPicker()
	if a.sig.settingsSearch != nil {
		a.sig.settingsSearch.Set("")
	}
	if a.sig.activePluginSettingsKey != nil {
		a.sig.activePluginSettingsKey.Set(key)
	}
}

func (a *App) renderSettingsPage(pal components.Palette) {
	c := ui.Current()
	bar := c.TitleBar()

	topH := func() s.Length { return s.Px(max(float32(34), bar.Get().Height)) }

	tok := components.MesoSettingsTokens()
	shellBg := pal.Stage

	settingsScroll := ui.NewScrollState()
	a.pluginUI.settingsScroll = settingsScroll
	ui.Watch(func() string {
		sec := a.sig.settingsSection.Get()
		pk := a.sig.activePluginSettingsKey.Get()
		return fmt.Sprintf("%d:%s", sec, pk)
	}, func(cur, prev string) {
		if cur != prev {
			settingsScroll.ScrollTo(0, 0)
		}
	})

	sectionMeta := func(sec int, pluginKey string) (*ui.SVG, string, string) {
		if pluginKey != "" {
			if entry := a.findPluginSettingsEntryByKey(pluginKey); entry != nil {
				return resolvePluginSettingsIcon(*entry), a.t("settings.group.pluginSettings"), entry.Title
			}
		}
		switch sec {
		case settingsSecAppearance:
			return icons.paletteIcon, "", a.t("settings.nav.appearance")
		case settingsSecShortcuts:
			return icons.keyboard, "", a.t("settings.nav.shortcuts")
		case settingsSecMsgNotify, settingsSecNotifications:
			return icons.bell, "", a.t("settings.nav.messageNotifications")
		case settingsSecAgents:
			return icons.bot, "", a.t("settings.nav.agents")
		case settingsSecRemote:
			if a.Plugins != nil && !a.RemoteRunning() {
				return icons.sliders, "", a.t("settings.nav.general")
			}
			return icons.server, "", a.t("settings.nav.remote")
		case settingsSecChat:
			return icons.chatIcon, "", a.t("settings.nav.chat")
		case settingsSecAbout:
			return icons.info, a.t("settings.group.about"), a.t("settings.nav.about")
		case settingsSecLicenses:
			return icons.scale, a.t("settings.group.about"), a.t("settings.nav.licenses")
		default:
			return icons.sliders, "", a.t("settings.nav.general")
		}
	}

	// Meso-style Settings shell: calm neutral outer canvas with left 232px
	// grouped navigation rail and right full-height left-rounded Settings sheet.
	// Keep the outer shell crisp (no opacity-0 frame-0 fade) so entering Settings
	// and switching tabs or toggles never flashes.
	ui.Row().Key("settings-page").Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(shellBg),
		s.Font(pal.EffectiveUIFont()),
		s.FontWeight(components.WeightRegular),
		s.LetterSpacing(components.TrackingBody),
		s.Align(s.Stretch),
	).Children(func() {
		// Left navigation sidebar (full window height, seamless under traffic lights).
		ui.Column().Style(
			s.Width(232),
			s.Height(s.Fill),
			s.Background(shellBg),
			s.NoShrink(true),
		).Children(func() {
			// Clean draggable chrome bar aligned with macOS traffic lights.
			ui.Box().DragWindow().Style(
				s.Height(topH),
				s.Width(s.Fill),
				s.NoShrink(true),
			)

			// Dedicated borderless "← Back to app" row directly above the search box.
			ui.Box().Style(s.Width(s.Fill), s.Padding(0, 12, 6, 12), s.NoShrink(true)).Children(func() {
				backBtn := ui.ButtonBase().
					Key("settings-back").
					Group().
					Label(a.t("settings.back")).
					Style(
						s.Width(s.Fill),
						s.Height(30),
						s.Padding(0, 8),
						s.Radius(8),
						s.Gap(6),
						s.Align(s.Center),
						s.Justify(s.Start),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.SurfaceHover)),
						components.PressScale(0.985),
						components.HoverTransition,
					).OnClick(func() {
					a.closeSettings()
				})
				backBtn.Children(func() {
					ui.Icon(icons.arrowLeft).Style(
						s.FontSize(14),
						s.TextColor(pal.TextSecondary),
						s.GroupHover(s.TextColor(pal.Text)),
						components.IconHoverAttr(icons.arrowLeft),
						s.NoShrink(true),
					)
					ui.Text(a.t("settings.backToApp")).Style(
						s.FontSize(13),
						s.FontWeight(components.WeightMedium),
						s.TextColor(pal.Text),
						s.SingleLine(true),
					)
				})
			})

			// Unified Settings search input: compact sunken capsule with whisper hairline rim.
			ui.Box().Style(s.Width(s.Fill), s.Padding(0, 12, 6, 12), s.NoShrink(true)).Children(func() {
				ui.Row().Key("settings-search-box").Group().Style(
					s.Width(s.Fill),
					s.Height(26),
					s.Padding(0, 9, 0, 10),
					s.Gap(5),
					s.Radius(components.RadiusPill),
					s.Background(tok.SearchBg),
					s.BorderWidth(0.5),
					s.BorderColor(s.LightDark(s.RGBA(0, 0, 0, 0.055), s.RGBA(255, 255, 255, 0.065))),
					s.Hover(
						s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.062), s.Hex("#343437"))),
						s.BorderColor(s.LightDark(s.RGBA(0, 0, 0, 0.095), s.RGBA(255, 255, 255, 0.11))),
					),
					s.FocusWithin(
						s.Background(tok.InputFocusBg),
						s.BorderColor(s.LightDark(s.RGBA(0, 122, 255, 0.42), s.RGBA(61, 139, 255, 0.48))),
					),
					components.HoverTransition,
					s.Align(s.Center),
				).Children(func() {
					ui.Icon(icons.search).Style(s.FontSize(12.5), s.TextColor(pal.IconMuted), s.GroupFocusWithin(s.TextColor(pal.TextSecondary)), s.NoShrink(true))
					ui.TextInputBase(a.sig.settingsSearch).
						Placeholder(a.t("settings.searchPlaceholder")).
						Key("settings-search").
						Style(s.PlaceholderColor(pal.TextMuted), s.FontSize(11.5), s.TextColor(pal.Text), s.Padding(0), s.Grow(1), s.MinWidth(0))
					ui.Show(func() bool { return a.sig.settingsSearch.Get() != "" }, func() {
						clearBtn := ui.ButtonBase().Key("settings-search-clear").Label("Clear search").Style(
							s.Width(15),
							s.Height(15),
							s.Radius(components.RadiusPill),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Background(pal.SurfaceActive),
							s.Cursor(s.CursorPointer),
							s.NoShrink(true),
							components.PressScale(0.9),
							components.HoverTransition,
						).OnClick(func() {
							a.sig.settingsSearch.Set("")
						})
						clearBtn.Children(func() {
							ui.Text("×").Style(s.FontSize(10.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
						})
					}, func() {
						caps := []string{"⌘", "K"}
						if !isMacOSKeys() {
							caps = []string{"Ctrl", "K"}
						}
						ui.Row().Style(
							s.Gap(2),
							s.Align(s.Center),
							s.NoShrink(true),
						).Children(func() {
							for _, capText := range caps {
								ui.Text(capText).Style(
									s.FontSize(10.5),
									s.FontWeight(components.WeightMedium),
									s.TextColor(pal.TextMuted.Alpha(0.78)),
									s.GroupHover(s.TextColor(pal.TextSecondary)),
									s.SingleLine(true),
									components.HoverTransition,
								)
							}
						})
					})
				})
			})

			// Grouped section navigation menu rail.
			ui.ScrollView().Key("settings-nav-scroll").Scrollbars(false).Style(
				s.Grow(1),
				s.Width(s.Fill),
				s.MinHeight(0),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(2, 10, 16, 10), s.Gap(12)).Children(func() {
					type navDef struct {
						id   int
						key  string
						icon *ui.SVG
					}
					type navGroup struct {
						titleKey string
						items    []navDef
					}
					workspaceItems := []navDef{
						{settingsSecAgents, "settings.nav.agents", icons.bot},
						{settingsSecChat, "settings.nav.chat", icons.chatIcon},
					}
					if a.Plugins == nil || a.RemoteRunning() {
						workspaceItems = append(workspaceItems, navDef{settingsSecRemote, "settings.nav.remote", icons.server})
					}
					groups := []navGroup{
						{
							titleKey: "settings.group.general",
							items: []navDef{
								{settingsSecGeneral, "settings.nav.general", icons.sliders},
								{settingsSecAppearance, "settings.nav.appearance", icons.paletteIcon},
								{settingsSecShortcuts, "settings.nav.shortcuts", icons.keyboard},
								{settingsSecMsgNotify, "settings.nav.messageNotifications", icons.bell},
							},
						},
						{
							titleKey: "settings.group.workspace",
							items:    workspaceItems,
						},
					}
					for _, grp := range groups {
						g := grp
						ui.Column().Key("set-grp-"+g.titleKey).Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
							ui.Text(a.t(g.titleKey)).Style(
								s.ZIndex(1),
								s.FontSize(11),
								s.FontWeight(components.WeightRegular),
								s.TextColor(pal.TextMuted.Alpha(0.86)),
								s.Padding(0, 10, 3, 10),
								s.SingleLine(true),
							)
							for _, item := range g.items {
								it := item
								components.NavItem(pal, it.key, it.icon, a.t(it.key), func() bool {
									return a.sig.settingsSearch.Get() == "" && a.sig.activePluginSettingsKey.Get() == "" && a.sig.settingsSection.Get() == it.id
								}).OnClick(func() {
									a.selectSettingsSection(it.id)
								})
							}
						})
					}
					ui.DynamicOn(a.pluginSettingsNavSignature, func(_ string) {
						a.renderPluginSettingsNavItems(pal)
					})
					aboutGroup := navGroup{
						titleKey: "settings.group.about",
						items: []navDef{
							{settingsSecAbout, "settings.nav.about", icons.info},
							{settingsSecLicenses, "settings.nav.licenses", icons.scale},
						},
					}
					ui.Column().Key("set-grp-"+aboutGroup.titleKey).Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						ui.Text(a.t(aboutGroup.titleKey)).Style(
							s.ZIndex(1),
							s.FontSize(11),
							s.FontWeight(components.WeightRegular),
							s.TextColor(pal.TextMuted.Alpha(0.86)),
							s.Padding(0, 10, 3, 10),
							s.SingleLine(true),
						)
						for _, item := range aboutGroup.items {
							it := item
							components.NavItem(pal, it.key, it.icon, a.t(it.key), func() bool {
								return a.sig.settingsSearch.Get() == "" && a.sig.activePluginSettingsKey.Get() == "" && a.sig.settingsSection.Get() == it.id
							}).OnClick(func() {
								a.selectSettingsSection(it.id)
							})
						}
					})
				})
			})
		})

		// Right Meso Settings column: adapts live to FloatingCanvas (detached
		// breadcrumb bar on shellBg + rounded floating card with 6px right/bottom
		// inset, or classic full-height left-rounded sheet when disabled).
		ui.Column().Style(
			s.Grow(1),
			s.Height(s.Fill),
			s.MinWidth(0),
			s.Dynamic(func() s.Attr {
				if a.sig.floatingCanvas.Get() {
					return s.Of(
						s.Background(shellBg),
						s.Radius(0),
						s.BorderWidth(0),
					)
				}
				return s.Of(
					s.Radius(12, 0, 0, 12),
					s.Background(pal.Background),
					s.BorderWidth(0, 0, 0, 0.5),
					s.BorderColor(tok.FrameRim),
				)
			}),
			s.Overflow(s.Clip),
		).Children(func() {
			// Fine-grained reactive breadcrumb header (`[Icon] 设置 › <Section>`)
			// so switching tabs or toggling switches never rebuilds or flashes the header.
			type breadcrumbState struct {
				icon     *ui.SVG
				midCrumb string
				title    string
			}
			crumbMemo := ui.NewMemo(func() breadcrumbState {
				_ = a.sig.locale.Get()
				sec := a.sig.settingsSection.Get()
				pk := a.sig.activePluginSettingsKey.Get()
				q := strings.TrimSpace(a.sig.settingsSearch.Get())
				ic, mid, title := sectionMeta(sec, pk)
				if q != "" {
					ic = icons.search
					mid = ""
					title = a.t("settings.searchPlaceholder")
				}
				return breadcrumbState{icon: ic, midCrumb: mid, title: title}
			})
			hasMidCrumb := ui.NewMemo(func() bool { return crumbMemo.Get().midCrumb != "" })

			ui.Row().DragWindow().Style(
				s.Width(s.Fill),
				s.Height(topH),
				s.Dynamic(func() s.Attr {
					if a.sig.floatingCanvas.Get() {
						return s.Padding(0, floatingCardInset+8, 0, 8)
					}
					return s.Padding(0, 24)
				}),
				s.Gap(6),
				s.Align(s.Center),
				s.NoShrink(true),
			).Children(func() {
				ui.Icon(func() *ui.SVG { return crumbMemo.Get().icon }).Style(s.FontSize(14), s.TextColor(pal.TextMuted), s.NoShrink(true))
				ui.Text(func() string {
					_ = a.sig.locale.Get()
					return a.t("settings.title")
				}).Style(
					s.FontSize(12.5),
					s.FontWeight(components.WeightRegular),
					s.TextColor(pal.TextMuted),
					s.SingleLine(true),
				)
				ui.Show(hasMidCrumb, func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						ui.Icon(icons.chevronR).Style(s.FontSize(10), s.TextColor(pal.TextMuted.Alpha(0.65)), s.NoShrink(true))
						ui.Text(func() string { return crumbMemo.Get().midCrumb }).Style(
							s.FontSize(12.5),
							s.FontWeight(components.WeightRegular),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
						)
					})
				})
				ui.Icon(icons.chevronR).Style(s.FontSize(10), s.TextColor(pal.TextMuted.Alpha(0.65)), s.NoShrink(true))
				ui.Text(func() string { return crumbMemo.Get().title }).Style(
					s.FontSize(12.5),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.Text),
					s.SingleLine(true),
				)
			})

			type settingsPaneRoute struct {
				sec       int
				pluginKey string
				query     string
				locale    string
			}
			settingsNavRank := func(sec int, pluginKey string) int {
				if pluginKey != "" {
					for i, entry := range a.allPluginSettingsEntries() {
						if entry.Key == pluginKey {
							return 100 + i
						}
					}
					return 100
				}
				switch sec {
				case settingsSecGeneral:
					return 0
				case settingsSecAppearance:
					return 1
				case settingsSecShortcuts:
					return 2
				case settingsSecMsgNotify, settingsSecNotifications:
					return 3
				case settingsSecAgents:
					return 4
				case settingsSecChat:
					return 5
				case settingsSecRemote:
					return 6
				case settingsSecAbout:
					return 200
				case settingsSecLicenses:
					return 201
				default:
					return 0
				}
			}
			prevNavRank := -1
			lastPaneKey := ""

			ui.Box().Key("settings-card-shell").Style(
				s.Grow(1),
				s.Width(s.Fill),
				s.MinHeight(0),
				s.Dynamic(func() s.Attr {
					if !a.sig.floatingCanvas.Get() {
						return s.Padding(0)
					}
					return s.Padding(0, floatingCardInset, floatingCardInset, 0)
				}),
			).Children(func() {
				ui.Box().Key("settings-card-surface").Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Dynamic(func() s.Attr {
						if !a.sig.floatingCanvas.Get() {
							return s.Of(
								s.Background(pal.Background),
								s.Radius(0),
								s.BorderWidth(0),
							)
						}
						return s.Of(
							s.Background(pal.Background),
							s.Radius(floatingCardRadius),
							s.BorderWidth(0.5),
							s.BorderColor(tok.FrameRim),
							s.Overflow(s.Clip),
						)
					}),
				).Children(func() {
					ui.ScrollView().Key("settings-scroll").TrackScroll(settingsScroll).Scrollbars(false).Style(
						s.Width(s.Fill),
						s.Height(s.Fill),
						s.Dynamic(func() s.Attr {
							if a.sig.floatingCanvas.Get() {
								return s.Padding(16, 28, 28, 28)
							}
							return s.Padding(4, 28, 28, 28)
						}),
					).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.MaxWidth(760), s.Gap(16), s.Padding(0, 0, 24, 0)).Children(func() {
								ui.DynamicOn(func() settingsPaneRoute {
									sec := a.sig.settingsSection.Get()
									if sec == settingsSecWorktrees {
										sec = settingsSecGeneral
									} else if sec == settingsSecNotifications {
										sec = settingsSecMsgNotify
									} else if sec == settingsSecRemote && a.Plugins != nil && !a.RemoteRunning() {
										sec = settingsSecGeneral
									}
									return settingsPaneRoute{
										sec:       sec,
										pluginKey: a.sig.activePluginSettingsKey.Get(),
										query:     strings.ToLower(strings.TrimSpace(a.sig.settingsSearch.Get())),
										locale:    a.sig.locale.Get(),
									}
								}, func(route settingsPaneRoute) {
									sec := route.sec
									q := route.query
									matchedAny := false

									showSec := func(target int) bool {
										if q != "" {
											return true
										}
										return sec == target
									}

									paneKey := "settings-search-results"
									if q == "" {
										paneKey = fmt.Sprintf("settings-pane-%d-%s", sec, route.pluginKey)
									}
									curRank := settingsNavRank(sec, route.pluginKey)
									paneAttrs := []s.Attr{s.Width(s.Fill), s.Gap(16)}
									if lastPaneKey != "" && lastPaneKey != paneKey {
										dir := 0
										if q == "" && prevNavRank >= 0 {
											if curRank > prevNavRank {
												dir = 1
											} else if curRank < prevNavRank {
												dir = -1
											}
										}
										paneAttrs = append(paneAttrs, components.SettingsPaneEnterTransition(dir))
									}
									lastPaneKey = paneKey
									if q == "" {
										prevNavRank = curRank
									}
									ui.Column().Key(paneKey).Style(paneAttrs...).Children(func() {
										if q == "" && route.pluginKey != "" {
											if entry := a.findPluginSettingsEntryByKey(route.pluginKey); entry != nil {
												a.renderPluginSettingsEntryBody(pal, entry)
												return
											}
										}
										if showSec(settingsSecGeneral) {
											if a.renderSettingsGeneral(pal, q) {
												matchedAny = true
											}
										}
										if showSec(settingsSecAppearance) {
											if a.renderSettingsAppearance(pal, q) {
												matchedAny = true
											}
										}
										if showSec(settingsSecShortcuts) {
											if a.renderSettingsShortcuts(pal, q) {
												matchedAny = true
											}
										}
										if showSec(settingsSecMsgNotify) {
											if a.renderSettingsMessageNotifications(pal, q) {
												matchedAny = true
											}
										}
										if showSec(settingsSecAgents) {
											if a.renderSettingsAgents(pal, q) {
												matchedAny = true
											}
										}
										if showSec(settingsSecRemote) {
											if a.renderSettingsRemote(pal, q) {
												matchedAny = true
											}
										}
										if showSec(settingsSecChat) {
											if a.renderSettingsChat(pal, q) {
												matchedAny = true
											}
										}
										if showSec(settingsSecAbout) {
											if a.renderSettingsAbout(pal, q) {
												matchedAny = true
											}
										}
										if showSec(settingsSecLicenses) {
											if a.renderSettingsLicenses(pal, q) {
												matchedAny = true
											}
										}
										if q != "" {
											if a.renderPluginSettingsSearchResults(pal, q) {
												matchedAny = true
											}
										}

										if !matchedAny && q != "" {
											ui.Column().Style(s.Width(s.Fill), s.Padding(40, 0), s.Align(s.Center)).Children(func() {
												ui.Text(a.t("settings.noResults")).Style(s.FontSize(13), s.TextColor(pal.TextMuted))
											})
										}
									})
								})
							})
						})
					})
				})
			})
		})
	})
}

func matchesQuery(q string, fields ...string) bool {
	if q == "" {
		return true
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
}

func renderSettingsSectionHeader(pal components.Palette, title, subtitle string) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(3), s.Padding(0, 0, 2, 0)).Children(func() {
		ui.Text(title).Style(s.FontSize(15), s.FontWeight(components.WeightSemibold), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
		ui.Text(subtitle).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
	})
}

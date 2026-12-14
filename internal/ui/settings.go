package mycodeui

import (
	"fmt"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/i18n"
	"mycode/internal/remote"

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
)

func (a *App) closeSettings() {
	a.ShowSettings = false
	a.LangPicker.Open = false
	a.MobileQRModalOpen = false
	a.closeFontPicker()
	a.closeModelPicker()
	a.clearAutoUnreadVisibleThreads()
	if a.Win != nil && strings.TrimSpace(a.WorkspaceName) != "" {
		a.Win.SetTitle(strings.TrimSpace(a.WorkspaceName))
	}
	a.savePreferences()
	a.markScreen()
}

func (a *App) renderSettingsPage(pal components.Palette) {
	c := ui.Current()
	bar := c.TitleBar()

	topH := func() s.Length { return s.Px(max(float32(40), bar.Get().Height)) }

	tok := components.MesoSettingsTokens()
	shellBg := tok.ShellBg
	searchBg := tok.SearchBg

	sectionMeta := func(sec int) (*ui.SVG, string) {
		if a.pluginUI.activeSettingsKey != "" {
			if tab := a.findSettingsTabByKey(a.pluginUI.activeSettingsKey); tab != nil {
				return icons.sparkles, tab.Title.Resolve(a.lang(), tab.ID)
			}
		}
		switch sec {
		case settingsSecAppearance:
			return icons.paletteIcon, a.t("settings.nav.appearance")
		case settingsSecAgents:
			return icons.terminal, a.t("settings.nav.agents")
		case settingsSecWorktrees:
			return icons.branch, a.t("settings.nav.worktrees")
		case settingsSecRemote:
			return icons.globe, a.t("settings.nav.remote")
		case settingsSecChat:
			return icons.chatIcon, a.t("settings.nav.chat")
		case settingsSecNotifications:
			return icons.bell, a.t("settings.nav.notifications")
		default:
			return icons.sliders, a.t("settings.nav.general")
		}
	}

	// Meso-style Settings shell: calm neutral outer canvas with left 232px
	// grouped navigation rail and right 8px-inset 12px-radius Settings sheet.
	ui.Row().Style(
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

			// Dedicated borderless "‹ Back to app" row directly above the search box.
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
					ui.Icon(icons.chevronL).Style(
						s.FontSize(12.5),
						s.TextColor(pal.IconMuted),
						s.GroupHover(s.TextColor(pal.Text)),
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

			// Immersive borderless Settings search input.
			ui.Box().Style(s.Width(s.Fill), s.Padding(0, 12, 8, 12), s.NoShrink(true)).Children(func() {
				ui.Row().Group().Style(
					s.Width(s.Fill),
					s.Height(30),
					s.Padding(0, 9),
					s.Gap(6),
					s.Radius(8),
					s.Background(searchBg),
					s.Align(s.Center),
					s.Hover(s.Background(pal.SurfaceActive)),
					s.FocusWithin(s.Background(pal.SurfaceActive)),
					components.HoverTransition,
				).Children(func() {
					ui.Icon(icons.search).Style(s.FontSize(13.5), s.TextColor(pal.IconMuted), s.GroupFocusWithin(s.TextColor(pal.TextSecondary)), s.NoShrink(true))
					ui.TextInputBase(a.sig.settingsSearch).
						Placeholder(a.t("settings.searchPlaceholder")).
						Key("settings-search").
						Style(s.PlaceholderColor(pal.TextMuted), s.FontSize(12), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0))
					ui.Show(func() bool { return a.sig.settingsSearch.Get() != "" }, func() {
						clearBtn := ui.ButtonBase().Key("settings-search-clear").Label("Clear search").Style(
							s.Width(16),
							s.Height(16),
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
							ui.Text("×").Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
						})
					}, func() {
						ui.Text("⌘K").Style(
							s.Font(pal.EffectiveMonoFont()),
							s.FontSize(10),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
							s.NoShrink(true),
						)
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
					groups := []navGroup{
						{
							titleKey: "settings.group.general",
							items: []navDef{
								{settingsSecGeneral, "settings.nav.general", icons.sliders},
								{settingsSecAppearance, "settings.nav.appearance", icons.paletteIcon},
							},
						},
						{
							titleKey: "settings.group.workspace",
							items: []navDef{
								{settingsSecAgents, "settings.nav.agents", icons.terminal},
								{settingsSecWorktrees, "settings.nav.worktrees", icons.branch},
							},
						},
						{
							titleKey: "settings.group.connectivity",
							items: []navDef{
								{settingsSecChat, "settings.nav.chat", icons.chatIcon},
								{settingsSecRemote, "settings.nav.remote", icons.globe},
								{settingsSecNotifications, "settings.nav.notifications", icons.bell},
							},
						},
					}
					for _, grp := range groups {
						g := grp
						ui.Column().Key("set-grp-"+g.titleKey).Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
							ui.Text(a.t(g.titleKey)).Style(
								s.FontSize(11),
								s.FontWeight(components.WeightRegular),
								s.TextColor(pal.TextMuted.Alpha(0.86)),
								s.Padding(0, 10, 3, 10),
								s.SingleLine(true),
							)
							for _, item := range g.items {
								it := item
								components.NavItem(pal, it.key, it.icon, a.t(it.key), func() bool {
									return a.sig.settingsSearch.Get() == "" && a.pluginUI.activeSettingsKey == "" && a.sig.settingsSection.Get() == it.id
								}).OnClick(func() {
									a.pluginUI.activeSettingsKey = ""
									a.SettingsSection = it.id
									a.SettingsSearch = ""
									a.LangPicker.Open = false
									a.closeFontPicker()
									a.closeModelPicker()
									a.markSettings()
								})
							}
						})
					}
					ui.Dynamic(func() {
						a.sig.settingsRev.Get()
						a.sig.locale.Get()
						a.renderPluginSettingsNavItems(pal)
					})
				})
			})
		})

		// Right 8px-inset 12px-radius Meso Settings sheet with breadcrumb topbar.
		ui.Column().Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0), s.Padding(8, 8, 8, 0)).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Radius(12),
				s.Background(pal.Background),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Overflow(s.Clip),
			).Children(func() {
				// Breadcrumb header (`[Icon] 设置 › <Section>`) aligned with top drag bar.
				ui.Row().DragWindow().Style(
					s.Width(s.Fill),
					s.Height(38),
					s.Padding(0, 24),
					s.Gap(6),
					s.Align(s.Center),
					s.NoShrink(true),
				).Children(func() {
					ui.Dynamic(func() {
						a.sig.settingsRev.Get()
						a.sig.locale.Get()
						sec := a.sig.settingsSection.Get()
						q := strings.TrimSpace(a.sig.settingsSearch.Get())
						ic, secTitle := sectionMeta(sec)
						if q != "" {
							ic = icons.search
							secTitle = a.t("settings.searchPlaceholder")
						}
						ui.Icon(ic).Style(s.FontSize(14), s.TextColor(pal.TextMuted), s.NoShrink(true))
						ui.Text(a.t("settings.title")).Style(
							s.FontSize(12.5),
							s.FontWeight(components.WeightRegular),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
						)
						ui.Icon(icons.chevronR).Style(s.FontSize(10), s.TextColor(pal.TextMuted.Alpha(0.65)), s.NoShrink(true))
						ui.Text(secTitle).Style(
							s.FontSize(12.5),
							s.FontWeight(components.WeightMedium),
							s.TextColor(pal.Text),
							s.SingleLine(true),
						)
					})
				})

				ui.ScrollView().Key("settings-scroll").Scrollbars(false).Style(s.Grow(1), s.Width(s.Fill), s.Padding(4, 28, 28, 28)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.MaxWidth(760), s.Gap(16), s.Padding(0, 0, 24, 0)).Children(func() {
							ui.Dynamic(func() {
								a.sig.settingsRev.Get()
								a.sig.overlayRev.Get()
								sec := a.sig.settingsSection.Get()
								q := strings.ToLower(strings.TrimSpace(a.sig.settingsSearch.Get()))
								matchedAny := false

								showSec := func(target int) bool {
									if q != "" {
										return true
									}
									// Match reference layout: General view shows General followed by
									// Appearance right below; other tabs focus their own section cleanly.
									if sec == settingsSecGeneral {
										return target == settingsSecGeneral || target == settingsSecAppearance
									}
									return sec == target
								}

								if q == "" && a.pluginUI.activeSettingsKey != "" {
									if tab := a.findSettingsTabByKey(a.pluginUI.activeSettingsKey); tab != nil {
										a.renderPluginSettingsTabBody(pal, tab)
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
								if showSec(settingsSecAgents) {
									if a.renderSettingsAgents(pal, q) {
										matchedAny = true
									}
								}
								if showSec(settingsSecWorktrees) {
									if a.renderSettingsWorktrees(pal, q) {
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
								if showSec(settingsSecNotifications) {
									if a.renderSettingsNotifications(pal, q) {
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

func (a *App) renderSettingsGeneral(pal components.Palette, q string) bool {
	c := ui.Current()
	nameTitle, nameDesc := a.t("settings.general.workspaceName"), a.t("settings.general.workspaceNameDesc")
	langTitle, langDesc := a.t("settings.general.language"), a.t("settings.general.languageDesc")
	edTitle, edDesc := a.t("settings.general.editor"), a.t("settings.general.editorDesc")
	backgroundTitle, backgroundDesc := a.t("settings.general.backgroundRuns"), a.t("settings.general.backgroundRunsDesc")
	keepMenuTitle, keepMenuDesc := a.t("settings.general.keepInMenuBar"), a.t("settings.general.keepInMenuBarDesc")
	updTitle := a.t("settings.general.updates")
	updDesc := a.tf("settings.general.updatesDesc", map[string]any{"version": a.currentAppVersion()})
	autoUpdTitle, autoUpdDesc := a.t("settings.general.autoUpdate"), a.t("settings.general.autoUpdateDesc")
	obTitle, obDesc := a.t("settings.general.setupGuide"), a.t("settings.general.setupGuideDesc")

	showName := matchesQuery(q, nameTitle, nameDesc)
	showLang := matchesQuery(q, langTitle, langDesc, "english", "中文", "简体", "繁體", "日本語", "한국어", "español", "français", "deutsch", "language", "locale")
	showEd := matchesQuery(q, edTitle, edDesc, "vscode", "cursor", "zed")
	showBackground := a.background.client != nil && matchesQuery(q, backgroundTitle, backgroundDesc, "background", "quit")
	showKeepMenu := matchesQuery(q, keepMenuTitle, keepMenuDesc, "tray", "menu bar", "menubar", "托盘", "菜单栏", "常驻")
	showUpd := matchesQuery(q, updTitle, updDesc, "update", "version", "release", "更新", "版本")
	showAutoUpd := matchesQuery(q, autoUpdTitle, autoUpdDesc, "update", "auto", "更新")
	showOb := matchesQuery(q, obTitle, obDesc, "onboarding", "wizard")
	if !showName && !showLang && !showEd && !showBackground && !showKeepMenu && !showUpd && !showAutoUpd && !showOb {
		return false
	}

	ui.Column().Key("sec-general").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		if q != "" {
			renderSettingsSectionHeader(pal, a.t("settings.nav.general"), a.t("settings.general.subtitle"))
		}

		if q == "" {
			wsVal := strings.TrimSpace(a.WorkspaceName)
			if wsVal == "" {
				wsVal = "MyCode"
			}
			edNames := []string{"VS Code", "Cursor", "Zed"}
			edName := edNames[0]
			if a.ExternalEditor >= 0 && a.ExternalEditor < len(edNames) {
				edName = edNames[a.ExternalEditor]
			}
			menuSub := a.t("settings.general.kpiMenuBarOff")
			if a.KeepInMenuBar {
				menuSub = a.t("settings.general.kpiMenuBarOn")
			}
			tok := components.MesoSettingsTokens()
			renderSettingsKPIStrip(pal, "gen-kpi-strip", []settingsMetricCard{
				{
					key:   "gen-kpi-ws",
					icon:  icons.folder,
					bg:    tok.AccentTint,
					fg:    pal.Link,
					label: a.t("settings.general.kpiWorkspace"),
					value: wsVal,
					sub:   a.tf("settings.general.kpiProjects", map[string]any{"count": len(a.Repos)}),
				},
				{
					key:   "gen-kpi-agents",
					icon:  icons.terminal,
					bg:    pal.SuccessBg,
					fg:    pal.Success,
					label: a.t("settings.general.kpiAgents"),
					value: a.tf("settings.general.kpiEnabled", map[string]any{"count": a.enabledAgentCount()}),
					sub:   edName,
				},
				{
					key:   "gen-kpi-ver",
					icon:  icons.sparkles,
					bg:    tok.IndigoBg,
					fg:    tok.Indigo,
					label: a.t("settings.general.kpiVersion"),
					value: "v" + strings.TrimPrefix(a.currentAppVersion(), "v"),
					sub:   menuSub,
				},
			})
		}

		if showName || showLang || showEd || showBackground || showKeepMenu {
			components.GroupedSection(pal, "set-grp-gen-ws", a.t("settings.general.groupWorkspace"), "", func() {
				first := true
				if showName {
					components.InsetSettingRow(pal, !first, nameTitle, nameDesc, func() {
						ui.Box().Style(s.Width(240)).Children(func() {
							components.ImmersiveTextField(pal, "set-ws-name", a.sig.workspaceName, "MyCode Workspace").OnSubmit(func() {
								a.WorkspaceName = a.sig.workspaceName.Peek()
								if a.Win != nil && strings.TrimSpace(a.WorkspaceName) != "" {
									a.Win.SetTitle(strings.TrimSpace(a.WorkspaceName))
								}
								a.savePreferences()
							})
						})
					})
					first = false
				}

				if showLang {
					components.InsetSettingRow(pal, !first, langTitle, langDesc, func() {
						curLabel := a.t("settings.general.langAuto") + " (" + i18n.NativeName(c.Locale()) + ")"
						if a.LocaleOverride != "" {
							curLabel = i18n.NativeName(a.LocaleOverride)
						}
						renderImmersiveDropdownTrigger(pal, "set-lang-trig", langTitle+" "+curLabel, curLabel, "", 188, 0, a.LangPicker.Open, func(bounds ui.Rect) {
							a.closeFontPicker()
							a.closeModelPicker()
							a.LangPicker.Anchor = bounds
							a.LangPicker.Open = !a.LangPicker.Open
							a.markOverlays()
						})
					})
					first = false
				}

				if showEd {
					components.InsetSettingRow(pal, !first, edTitle, edDesc, func() {
						edSig := ui.NewSignal(a.ExternalEditor)
						ui.Watch(edSig.Get, func(v, _ int) {
							if a.ExternalEditor != v {
								a.ExternalEditor = v
								a.sig.externalEditor.Set(v)
								a.savePreferences()
							}
						})
						components.Segmented(pal, edSig, false, "VS Code", "Cursor", "Zed")
					})
					first = false
				}

				if showBackground {
					components.InsetSettingRow(pal, !first, backgroundTitle, backgroundDesc, func() {
						enabled := ui.NewSignal(a.BackgroundRuns)
						components.Switch(pal, "set-background-runs", enabled, backgroundTitle, a.setBackgroundRuns)
					})
					first = false
				}

				if showKeepMenu {
					components.InsetSettingRow(pal, !first, keepMenuTitle, keepMenuDesc, func() {
						keepSig := ui.NewSignal(a.KeepInMenuBar)
						components.Switch(pal, "set-keep-in-menubar", keepSig, keepMenuTitle, a.SetKeepInMenuBar)
					})
				}
			})
		}

		if showUpd || showAutoUpd || showOb {
			components.GroupedSection(pal, "set-grp-gen-upd", a.t("settings.general.groupUpdates"), "", func() {
				first := true
				if showUpd {
					components.InsetSettingRow(pal, !first, updTitle, updDesc, func() {
						switch a.Update.Phase {
						case UpdateReady:
							components.PrimaryButton(pal, a.t("update.restartAndUpdate"), icons.refresh).OnClick(func() {
								a.ApplyStagedUpdate()
								a.markOverlays()
							})
						case UpdateAvailable:
							ver := ""
							if a.Update.Release != nil {
								ver = a.Update.Release.Version
							}
							components.PrimaryButton(pal, a.tf("update.sidebarPill", map[string]any{"version": ver}), icons.arrowDown).OnClick(func() {
								a.Update.ModalOpen = true
								a.markOverlays()
							})
						case UpdateDownloading, UpdateVerifying:
							components.SecondaryButton(pal, a.tf("update.sidebarDownloading", map[string]any{"pct": a.updateProgressPct()}), nil).OnClick(func() {
								a.Update.ModalOpen = true
								a.markOverlays()
							})
						default:
							components.SecondaryButton(pal, a.t("update.checkNow"), icons.refresh).OnClick(func() {
								a.CheckForUpdates(true)
								a.markOverlays()
							})
						}
					})
					first = false
				}

				if showAutoUpd {
					components.InsetSettingRow(pal, !first, autoUpdTitle, autoUpdDesc, func() {
						autoSig := ui.NewSignal(!a.DisableAutoUpdate)
						components.Switch(pal, "set-auto-update", autoSig, "Toggle "+autoUpdTitle, func(on bool) {
							a.DisableAutoUpdate = !on
							a.sig.disableAutoUpdate.Set(a.DisableAutoUpdate)
							a.savePreferences()
						})
					})
					first = false
				}

				if showOb {
					components.InsetSettingRow(pal, !first, obTitle, obDesc, func() {
						components.SecondaryButton(pal, a.t("settings.general.reopenGuide"), nil).OnClick(func() {
							a.ShowSettings = false
							a.OpenOnboarding()
							a.Sync()
						})
					})
				}
			})
		}
	})
	return true
}

func (a *App) renderSettingsRemote(pal components.Palette, q string) bool {
	c := ui.Current()
	mobileTitle := a.t("settings.general.mobileSync")
	mobileDesc := a.t("settings.general.mobileSyncOffline")
	if a.RemoteRunning() {
		mobileDesc = a.tf("settings.general.mobileSyncDesc", map[string]any{
			"url":     a.RemotePairingURL(),
			"code":    a.RemotePairingCode(),
			"devices": fmt.Sprintf("%d", a.RemotePairedDeviceCount()),
		})
	} else if errMsg := a.RemoteError(); errMsg != "" {
		mobileDesc = mobileDesc + " (" + errMsg + ")"
	}
	tsURL := a.RemoteTailscaleURL()
	tsTitle := a.t("settings.remote.tailscaleTitle")
	tsDesc := a.t("settings.general.mobileSyncTailscaleMissing")
	if tsURL != "" {
		tsDesc = a.tf("settings.remote.tailscaleDetected", map[string]any{"url": tsURL})
	}
	customTitle := a.t("settings.remote.customTitle")
	customDesc := a.tf("settings.remote.customDesc", map[string]any{"port": a.remoteListenPort()})
	relayTitle, relayDesc := a.t("settings.general.relayTitle"), a.t("settings.general.relayDesc")
	sshTitle, sshDesc := a.t("settings.remote.sshTitle"), a.t("settings.remote.sshDesc")

	showMobile := matchesQuery(q, mobileTitle, mobileDesc, "mobile", "iphone", "android", "lan", "sync", "pair", "remote", "qr", "手机", "同步", "局域网", "配对", "远程", "二维码")
	showTailscale := matchesQuery(q, tsTitle, tsDesc, tsURL, "tailscale", "tailnet", "vpn", "remote", "远程", "跨网")
	showCustom := matchesQuery(q, customTitle, customDesc, a.CustomSyncURL, "custom", "tcp", "frp", "ssh", "proxy", "forward", "port", "tunnel", "ddns", "自定义", "端口", "转发", "穿透", "反代")
	showRelay := matchesQuery(q, relayTitle, relayDesc, a.RelayURL, "relay", "tunnel", "remote", "vps", "vpn", "中转", "穿透", "远程", "服务器")
	showSSH := matchesQuery(q, sshTitle, sshDesc, "ssh", "server", "remote", "tunnel", "linux", "dev", "config", "远程", "开发机", "服务器", "隧道")
	if !showMobile && !showTailscale && !showCustom && !showRelay && !showSSH {
		return false
	}

	ui.Column().Key("sec-remote").Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.remote"), a.t("settings.remote.subtitle"))

		if a.Plugins != nil && !a.RemoteRunning() {
			if showMobile || showTailscale || showCustom || showRelay {
				a.renderMobileSyncPluginCard(pal)
			}
		} else {
			if showMobile {
				components.GroupedSection(pal, "set-grp-remote-lan", mobileTitle, "", func() {
					components.InsetSettingRow(pal, false, mobileTitle, mobileDesc, func() {
						mobileSig := ui.NewSignal(a.MobileSyncEnabled && a.RemoteRunning())
						components.Switch(pal, "set-mobile-sync", mobileSig, "Toggle "+mobileTitle, func(on bool) {
							_ = a.SetMobileSyncEnabled(on)
						})
					})
					if a.RemoteRunning() {
						ui.Box().Style(
							s.Width(s.Fill),
							s.Padding(10, 12),
							s.Margin(0, 0, 10, 0),
							s.Radius(10),
							s.Background(pal.Background),
						).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
								ui.Row().Style(
									s.Width(s.Fill),
									s.Align(s.Center),
									s.Justify(s.SpaceBetween),
									s.Gap(12),
								).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
										ui.Box().Style(
											s.Width(7),
											s.Height(7),
											s.Radius(components.RadiusPill),
											s.Background(pal.Success),
											s.NoShrink(true),
										)
										ui.Text(a.RemotePairingURL()).Style(
											s.Font(pal.EffectiveMonoFont()),
											s.FontSize(11),
											s.TextColor(pal.TextSecondary),
											s.SingleLine(true),
											s.Grow(1),
											s.MinWidth(0),
										)
										ui.Box().Style(
											s.Padding(2, 8),
											s.Radius(components.RadiusPill),
											s.Background(pal.SurfaceHover),
											s.NoShrink(true),
										).Children(func() {
											ui.Text(a.RemotePairingCode()).Style(
												s.Font(pal.EffectiveMonoFont()),
												s.FontSize(11),
												s.FontWeight(components.WeightMedium),
												s.TextColor(pal.Text),
												s.SingleLine(true),
											)
										})
									})
									ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
										components.SecondaryButton(pal, a.t("settings.general.mobileSyncShowQR"), icons.qrCode).Key("set-mobile-qr").OnClick(func() {
											a.MobileQRModalOpen = true
											a.markOverlays()
											a.refreshTailscaleAsync()
										})
										components.SecondaryButton(pal, a.t("settings.general.mobileSyncCopy"), icons.copyIcon).Key("set-mobile-copy").OnClick(func() {
											c.WriteClipboard(a.RemotePairingURL())
											c.Toast(a.RemotePairingURL())
										})
										components.SecondaryButton(pal, a.t("settings.general.mobileSyncNewCode"), icons.refresh).Key("set-mobile-newcode").OnClick(func() {
											a.RegenerateRemotePairingCode()
										})
									})
								})
								a.renderMobileSyncNetworkRow(pal, "set-mobile-net", false)
							})
						})
					} else if a.MobileSyncEnabled && a.RemoteError() != "" {
						ui.Box().Style(
							s.Width(s.Fill),
							s.Padding(10, 12),
							s.Margin(0, 0, 10, 0),
							s.Radius(10),
							s.Background(pal.Background),
						).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
								ui.Text(a.RemoteError()).Style(s.FontSize(11), s.TextColor(pal.Danger), s.Grow(1), s.MinWidth(0))
								components.SecondaryButton(pal, a.t("settings.general.mobileSyncNewCode"), icons.refresh).Key("set-mobile-start").OnClick(func() {
									_ = a.SetMobileSyncEnabled(true)
								})
							})
						})
					}
				})
			}

			if showTailscale || showCustom || showRelay {
				components.GroupedSection(pal, "set-grp-remote-wan", a.t("settings.group.connectivity"), "", func() {
					first := true
					if showTailscale {
						a.renderMobileSyncTailscaleRow(pal, !first)
						first = false
					}
					if showCustom {
						a.renderMobileSyncCustomRow(pal, !first)
						first = false
					}
					if showRelay {
						a.renderMobileSyncRelayRow(pal, !first)
					}
				})
			}
		}

		if showSSH {
			a.renderSettingsSSHServers(pal)
		}
	})
	return true
}

func (a *App) renderSettingsAppearance(pal components.Palette, q string) bool {
	themeTitle, themeDesc := a.t("settings.appearance.theme"), a.t("settings.appearance.themeDesc")
	densTitle, densDesc := a.t("settings.appearance.density"), a.t("settings.appearance.densityDesc")
	diffTitle, diffDesc := a.t("settings.appearance.diffLayout"), a.t("settings.appearance.diffLayoutDesc")
	sizeTitle, sizeDesc := a.t("settings.appearance.fontSize"), a.t("settings.appearance.fontSizeDesc")
	uiFontTitle, uiFontDesc := a.t("settings.appearance.uiFont"), a.t("settings.appearance.uiFontDesc")
	monoFontTitle, monoFontDesc := a.t("settings.appearance.monoFont"), a.t("settings.appearance.monoFontDesc")

	showTheme := matchesQuery(q, themeTitle, themeDesc, "light", "dark", "system")
	showDens := matchesQuery(q, densTitle, densDesc, "compact", "comfortable")
	showDiff := matchesQuery(q, diffTitle, diffDesc, "unified", "split", "diff")
	showSize := matchesQuery(q, sizeTitle, sizeDesc, "font", "size", "zoom", "scale", "typography", "字号", "字体", "大小")
	showUIFont := matchesQuery(q, uiFontTitle, uiFontDesc, a.UIFont, "font", "family", "typeface", "interface", "sans", "字体")
	showMonoFont := matchesQuery(q, monoFontTitle, monoFontDesc, a.MonoFont, "font", "code", "mono", "monospace", "terminal", "代码", "等宽", "字体")
	if !showTheme && !showDens && !showDiff && !showSize && !showUIFont && !showMonoFont {
		return false
	}

	ui.Column().Key("sec-appearance").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.appearance"), a.t("settings.appearance.subtitle"))

		if showTheme {
			components.GroupedSection(pal, "set-grp-app-theme", "", "", func() {
				a.renderAppearanceThemeCards(pal)
			})
		}

		if showDens || showDiff {
			components.GroupedSection(pal, "set-grp-app-layout", a.t("settings.appearance.groupLayout"), "", func() {
				first := true
				if showDens {
					components.InsetSettingRow(pal, !first, densTitle, densDesc, func() {
						densIdx := 0
						if a.CompactDensity {
							densIdx = 1
						}
						densSeg := ui.NewSignal(densIdx)
						ui.Watch(densSeg.Get, func(idx, _ int) {
							next := idx == 1
							if a.CompactDensity != next {
								a.CompactDensity = next
								a.sig.compactDensity.Set(next)
								a.savePreferences()
							}
						})
						components.Segmented(pal, densSeg, false,
							a.t("settings.appearance.comfortable"),
							a.t("settings.appearance.compact"),
						)
					})
					first = false
				}

				if showDiff {
					components.InsetSettingRow(pal, !first, diffTitle, diffDesc, func() {
						diffSeg := ui.NewSignal(a.DiffLayout)
						ui.Watch(diffSeg.Get, func(idx, _ int) {
							if a.DiffLayout != idx {
								a.DiffLayout = idx
								a.sig.diffLayout.Set(idx)
								a.savePreferences()
							}
						})
						components.Segmented(pal, diffSeg, false, a.t("diff.unified"), a.t("diff.split"))
					})
				}
			})
		}

		if showSize || showUIFont || showMonoFont {
			components.GroupedSection(pal, "set-grp-app-typo", a.t("settings.appearance.groupTypography"), "", func() {
				first := true
				if showSize {
					curSize := a.EffectiveFontSize()
					stepperBg := components.MesoSettingsTokens().ControlBg
					components.InsetSettingRow(pal, !first, sizeTitle, sizeDesc, func() {
						ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
							if curSize != config.DefaultFontSize {
								components.GhostButton(pal, a.t("settings.appearance.fontSizeReset"), nil, pal.TextMuted, false).
									Key("set-font-size-reset").
									OnClick(func() { a.ResetFontSize() })
							}
							ui.Row().Style(
								s.Padding(2),
								s.Gap(2),
								s.Radius(8),
								s.Background(stepperBg),
								s.Align(s.Center),
							).Children(func() {
								canDec := curSize > config.MinFontSize
								decAttrs := []s.Attr{
									s.Width(26),
									s.Height(26),
									s.Radius(6),
									s.Align(s.Center),
									s.Justify(s.Center),
								}
								if canDec {
									decAttrs = append(decAttrs,
										s.Cursor(s.CursorPointer),
										s.Hover(s.Background(pal.SurfaceActive)),
										components.HoverTransition,
										components.PressScale(0.94),
									)
								}
								decBtn := ui.ButtonBase().Key("set-font-size-dec").
									Label(a.t("settings.appearance.fontSizeDecrease")).
									Disabled(!canDec).
									Style(decAttrs...)
								if canDec {
									decBtn.OnClick(func() { a.AdjustFontSize(-1) })
								}
								decBtn.Children(func() {
									fg := pal.Text
									if !canDec {
										fg = pal.TextMuted.Alpha(0.45)
									}
									ui.Icon(icons.minus).Style(s.FontSize(12), s.TextColor(fg))
								})

								ui.Box().Style(s.MinWidth(48), s.Align(s.Center), s.Justify(s.Center), s.Padding(0, 4)).Children(func() {
									ui.Text(fmt.Sprintf("%d px", curSize)).Style(
										s.FontSize(12),
										s.FontWeight(components.WeightMedium),
										s.FontFeatures(components.TabularNums),
										s.TextColor(pal.Text),
										s.SingleLine(true),
									)
								})

								canInc := curSize < config.MaxFontSize
								incAttrs := []s.Attr{
									s.Width(26),
									s.Height(26),
									s.Radius(6),
									s.Align(s.Center),
									s.Justify(s.Center),
								}
								if canInc {
									incAttrs = append(incAttrs,
										s.Cursor(s.CursorPointer),
										s.Hover(s.Background(pal.SurfaceActive)),
										components.HoverTransition,
										components.PressScale(0.94),
									)
								}
								incBtn := ui.ButtonBase().Key("set-font-size-inc").
									Label(a.t("settings.appearance.fontSizeIncrease")).
									Disabled(!canInc).
									Style(incAttrs...)
								if canInc {
									incBtn.OnClick(func() { a.AdjustFontSize(1) })
								}
								incBtn.Children(func() {
									fg := pal.Text
									if !canInc {
										fg = pal.TextMuted.Alpha(0.45)
									}
									ui.Icon(icons.plus).Style(s.FontSize(12), s.TextColor(fg))
								})
							})
						})
					})
					first = false
				}

				if showUIFont {
					components.InsetSettingRow(pal, !first, uiFontTitle, uiFontDesc, func() {
						curLabel := a.UIFont
						if curLabel == "" {
							curLabel = a.t("settings.appearance.fontDefault")
						}
						open := a.FontPicker.Open && !a.FontPicker.MonospacedOnly
						renderImmersiveDropdownTrigger(pal, "set-ui-font-trig", uiFontTitle+" "+curLabel, curLabel, pal.EffectiveUIFont(), 210, 270, open, func(bounds ui.Rect) {
							a.openFontPicker(false, bounds)
						})
					})
					first = false
				}

				if showMonoFont {
					components.InsetSettingRow(pal, !first, monoFontTitle, monoFontDesc, func() {
						curLabel := a.MonoFont
						if curLabel == "" {
							curLabel = a.t("settings.appearance.fontDefault")
						}
						open := a.FontPicker.Open && a.FontPicker.MonospacedOnly
						renderImmersiveDropdownTrigger(pal, "set-mono-font-trig", monoFontTitle+" "+curLabel, curLabel, pal.EffectiveMonoFont(), 210, 270, open, func(bounds ui.Rect) {
							a.openFontPicker(true, bounds)
						})
					})
				}

				previewBg := components.MesoSettingsTokens().NestedCardBg
				ui.Box().Style(s.Width(s.Fill), s.Padding(6, 0, 12, 0)).Children(func() {
					ui.Column().Key("settings-font-preview").Style(
						s.Width(s.Fill),
						s.Padding(12, 14),
						s.Radius(10),
						s.Background(previewBg),
						s.Gap(6),
					).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
							ui.Text(a.t("settings.appearance.fontPreview")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
							ui.Text(fmt.Sprintf("%d px", a.EffectiveFontSize())).Style(s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted), s.SingleLine(true))
						})
						ui.Text(a.t("settings.appearance.fontPreviewText")).Style(
							s.Font(pal.EffectiveUIFont()),
							s.FontSize(13),
							s.TextColor(pal.Text),
						)
						ui.Text(`git worktree add ~/.worktrees/feat/typography -b feat/typography`).Style(
							s.Font(pal.EffectiveMonoFont()),
							s.FontSize(12),
							s.TextColor(pal.TextSecondary),
							s.SingleLine(true),
						)
					})
				})
			})
		}
	})
	return true
}

func (a *App) renderSettingsAgents(pal components.Palette, q string) bool {
	c := ui.Current()
	if a.Win != nil && !a.agentUpdateChecked {
		a.CheckAgentUpdates(false)
	}
	defaultModelLabel := a.t("settings.agents.defaultModel")
	quotaMatch := matchesQuery(q, a.t("quota.title"), a.t("quota.tracking"), "quota", "usage")
	catalog := a.providerCatalog()
	anyMatch := false
	for _, m := range catalog {
		modelText, _, _ := a.settingsDefaultModelDisplay(pal, m.Provider)
		if quotaMatch || matchesQuery(q, m.Name, m.CLI, a.modelDescText(m), defaultModelLabel, modelText, "agent", "model", "default", "update", "version", "install", "更新", "版本", "安装") {
			anyMatch = true
			break
		}
	}
	if !anyMatch {
		return false
	}

	availUpdates := a.availableAgentUpdates()
	checkingAny := a.isAnyAgentChecking()

	ui.Column().Key("sec-agents").Style(s.Width(s.Fill)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12), s.Padding(0, 0, 6, 0)).Children(func() {
			ui.Column().Style(s.Gap(4), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(a.t("settings.nav.agents")).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
				ui.Text(a.t("settings.agents.subtitle")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			})
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				if len(availUpdates) >= 2 {
					components.PrimaryButton(pal, a.tf("settings.agents.updateAll", map[string]any{"count": len(availUpdates)}), icons.arrowDown).
						Key("agents-update-all").
						OnClick(func() { a.UpdateAllAgents() })
				}
				checkLabel := a.t("settings.agents.checkUpdates")
				checkAttrs := []s.Attr{
					s.Padding(6, 11),
					s.Radius(components.RadiusControl),
					s.Background(pal.Surface),
					s.BorderWidth(1),
					s.BorderColor(pal.Border),
					s.Gap(6),
					s.Align(s.Center),
					s.Cursor(s.CursorPointer),
					components.HoverTransition,
				}
				if !checkingAny {
					checkAttrs = append(checkAttrs,
						s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: pal.ShadowSoft})),
						components.PressScale(0.975),
					)
				}
				checkBtn := ui.ButtonBase().Key("agents-check-updates").Label(checkLabel).Style(checkAttrs...)
				if !checkingAny {
					checkBtn.OnClick(func() { a.CheckAgentUpdates(true) })
				}
				checkBtn.Children(func() {
					if checkingAny {
						ui.Spinner().Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						ui.Text(a.t("settings.agents.checking")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true))
					} else {
						ui.Icon(icons.refresh).Style(s.FontSize(13), s.TextColor(pal.TextMuted))
						ui.Text(checkLabel).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					}
				})
				components.GhostButton(pal, a.t("settings.agents.redetect"), nil, pal.TextMuted, false).
					Key("agents-redetect").
					OnClick(func() {
						a.RefreshCLIStatus()
						a.markSettings()
					})
			})
		})

		a.renderQuotaControls(pal)

		for _, item := range catalog {
			m := item
			desc := a.modelDescText(m)
			prov := m.Provider
			modelText, modelIcon, modelIconColor := a.settingsDefaultModelDisplay(pal, prov)
			if !quotaMatch && !matchesQuery(q, m.Name, m.CLI, desc, defaultModelLabel, modelText, "agent", "model", "default", "update", "version", "install", "更新", "版本", "安装") {
				continue
			}
			known, installed := a.isCLIInstalled(prov)
			// A missing CLI appears off while its saved preference survives re-detection.
			enabled := installed && a.EnabledAgents[prov]
			pickerOpen := installed && a.ModelPicker.Open && a.ModelPicker.ForSettings && a.ModelPicker.Provider == prov
			updEntry := a.AgentUpdates[prov]
			inWSL := a.CLIStatus[agent.Provider(prov)].InWSL()

			ui.Column().Key("agent-row-"+string(prov)).Style(
				s.Width(s.Fill),
				s.Padding(11, 0),
				s.BorderColor(pal.BorderSubtle),
				s.Gap(8),
				s.BorderWidth(0, 0, 1, 0),
			).Children(func() {
				// Row 1: Identity + inline version/update state on the left; contextual action + toggle on the right.
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(16)).Children(func() {
					ui.Row().Style(s.Gap(12), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Box().Style(
							s.Width(32),
							s.Height(32),
							s.Radius(9),
							s.Background(pal.Surface),
							s.BorderWidth(1),
							s.BorderColor(pal.BorderSubtle),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.NoShrink(true),
						).Children(func() {
							a.renderProviderIcon(prov, 17, pal)
						})
						ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Text(m.Name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
								ui.Box().Style(s.Padding(1, 6), s.Radius(components.RadiusPill), s.Background(pal.SurfaceMuted), s.BorderWidth(1), s.BorderColor(pal.BorderSubtle), s.NoShrink(true)).Children(func() {
									ui.Text(m.CLI).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
								})
								if installed && !inWSL {
									a.renderAgentInlineVersionMeta(pal, updEntry)
									if auth, ok := a.CLIAuth[agent.Provider(prov)]; ok {
										switch auth.State {
										case agent.AuthStateAuthenticated:
											components.Badge(pal.SuccessBg, pal.Success, a.t("settings.agents.authReady"))
										case agent.AuthStateUnauthenticated:
											components.Badge(pal.WarningBg, pal.Warning, a.t("settings.agents.authMissing"))
										}
									}
								} else if !installed && !inWSL && known {
									a.renderAgentInlineInstallMeta(pal, updEntry)
								}
							})
							ui.Text(desc).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.SingleLine(true))
						})
					})
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						if inWSL {
							components.Badge(pal.SuccessBg, pal.Success, a.t("cli.installed"))
						} else if installed {
							a.renderAgentInlineUpdateControls(pal, m, known, updEntry)
						} else if known {
							a.renderAgentInlineInstallControls(pal, m, updEntry)
						}
						ui.Box().Key("agent-toggle").Disabled(!installed).Style(s.NoShrink(true)).Children(func() {
							swSig := ui.NewSignal(enabled)
							label := a.tf("settings.agents.toggle", map[string]any{"agent": m.Name})
							components.Switch(pal, "sw-agent-"+string(prov), swSig, label, func(next bool) {
								if !next && a.enabledAgentCount() <= 1 {
									swSig.Set(true)
									c.Toast(a.t("settings.agents.keepOne"))
									return
								}
								a.EnabledAgents[prov] = next
								a.savePreferences()
								a.markSettings()
							})
						})
					})
				})

				// Row 2: Default model selector (omitted for uninstalled CLIs to keep the list compact).
				if installed {
					ui.Row().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 44), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(16)).Children(func() {
						ui.Text(defaultModelLabel).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.SingleLine(true))

						ui.Box().Key("agent-model-wrap-" + string(prov)).Style(s.NoShrink(true)).Children(func() {
							trigAttrs := []s.Attr{
								s.MinWidth(204),
								s.MaxWidth(268),
								s.Padding(5, 10),
								s.Radius(components.RadiusControl),
								s.Background(pal.Surface),
								s.BorderWidth(1),
								s.Justify(s.SpaceBetween),
								s.Align(s.Center),
								s.Gap(8),
								s.Cursor(s.CursorPointer),
								components.HoverTransition,
							}
							if pickerOpen {
								trigAttrs = append(trigAttrs, s.BorderColor(pal.BorderStrong))
							} else {
								trigAttrs = append(trigAttrs, s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover)))
							}
							var modelTrig ui.Element
							modelTrig = ui.ButtonBase().Key("set-agent-model-" + string(prov)).
								Label(m.Name + " " + defaultModelLabel).
								Style(trigAttrs...).
								OnClick(func() {
									a.openSettingsModelPicker(prov, modelTrig.Bounds())
								})
							modelTrig.Children(func() {
								ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
									renderBrandIcon(modelIcon, 13, modelIconColor)
									ui.Text(modelText).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
								})
								ui.Icon(icons.chevronD).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
							})
						})
					})
				}
				a.renderAgentQuota(pal, m, installed)
				if !inWSL {
					a.renderSettingsAgentUpdateLogs(pal, prov, updEntry)
				}
			})
		}
	})
	return true
}

// renderAgentInlineVersionMeta draws compact version/method/status metadata
// right beside the CLI pill on row 1, avoiding a dedicated third row.
func (a *App) renderAgentInlineVersionMeta(pal components.Palette, entry *AgentUpdateEntry) {
	if entry == nil {
		return
	}
	methodLbl := agentInstallMethodLabel(entry.InstallMethod)

	switch entry.Phase {
	case AgentUpdateChecking:
		ui.Spinner().Style(s.FontSize(10), s.TextColor(pal.TextMuted))
		ui.Text(a.t("settings.agents.checking")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))

	case AgentUpdateAvailable:
		curV := formatAgentVersion(entry.CurrentVersion)
		latV := formatAgentVersion(entry.LatestVersion)
		trans := a.tf("update.versionTransition", map[string]any{"current": curV, "latest": latV})
		ui.Box().Style(s.Padding(1, 6), s.Radius(components.RadiusPill), s.Background(pal.SuccessBg), s.NoShrink(true)).Children(func() {
			ui.Text(trans).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Success), s.SingleLine(true))
		})
		if methodLbl != "" {
			ui.Text(methodLbl).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
		}

	case AgentUpdateUpdating:
		ui.Spinner().Style(s.FontSize(10), s.TextColor(pal.TextSecondary))
		ui.Text(a.t("settings.agents.updating")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true))

	case AgentUpdateUpdated:
		ui.Icon(icons.check).Style(s.FontSize(11), s.TextColor(pal.Success))
		ver := formatAgentVersion(entry.CurrentVersion)
		ui.Text(a.tf("settings.agents.updatedTo", map[string]any{"version": ver})).Style(
			s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Success), s.SingleLine(true),
		)

	case AgentUpdateInstalled:
		ui.Icon(icons.check).Style(s.FontSize(11), s.TextColor(pal.Success))
		ver := formatAgentVersion(entry.CurrentVersion)
		lbl := a.t("cli.installed")
		if ver != "" {
			lbl = a.tf("settings.agents.installedVersion", map[string]any{"version": ver})
		}
		ui.Text(lbl).Style(
			s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.Success), s.SingleLine(true),
		)

	case AgentUpdateUpToDate:
		meta := formatAgentVersion(entry.CurrentVersion)
		if methodLbl != "" && meta != "" {
			meta += " · " + methodLbl
		} else if methodLbl != "" {
			meta = methodLbl
		}
		if meta != "" {
			ui.Text(meta).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
		}

	case AgentUpdateError:
		ui.Icon(icons.alertCircle).Style(s.FontSize(11), s.TextColor(pal.Danger))
		ui.Text(a.t("settings.agents.updateFailed")).Style(s.FontSize(11), s.TextColor(pal.Danger), s.SingleLine(true))

	default:
		if entry.CurrentVersion != "" {
			meta := formatAgentVersion(entry.CurrentVersion)
			if methodLbl != "" {
				meta += " · " + methodLbl
			}
			ui.Text(meta).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
		}
	}
}

// renderAgentInlineUpdateControls draws compact update actions (Update / Cancel
// / Retry / Check / Logs / Release Notes) right beside the enable toggle.
func (a *App) renderAgentInlineUpdateControls(pal components.Palette, m modelOption, known bool, entry *AgentUpdateEntry) {
	prov := m.Provider
	phase := AgentUpdateIdle
	if entry != nil {
		phase = entry.Phase
	}

	if entry != nil && len(entry.Logs) > 0 {
		logLbl := a.t("settings.agents.showLogs")
		if entry.LogsOpen {
			logLbl = a.t("settings.agents.hideLogs")
		}
		logBtn := ui.ButtonBase().Key("agent-upd-logs-toggle-"+string(prov)).
			Label(m.Name+" "+logLbl).
			Style(
				s.Padding(3, 7),
				s.Radius(7),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).
			OnClick(func() {
				entry.LogsOpen = !entry.LogsOpen
				a.markSettings()
			})
		logBtn.Children(func() {
			ui.Text(logLbl).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
		})
	}

	if entry != nil && entry.ReleaseURL != "" && (phase == AgentUpdateAvailable || phase == AgentUpdateUpdated) {
		notesBtn := ui.ButtonBase().Key("agent-upd-notes-"+string(prov)).
			Label(a.tf("settings.agents.releaseNotesLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Width(24),
				s.Height(24),
				s.Radius(7),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).
			OnClick(func() {
				a.openExternalURL(entry.ReleaseURL)
			})
		notesBtn.Children(func() {
			ui.Icon(icons.external).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
	}

	switch phase {
	case AgentUpdateAvailable:
		updBtn := ui.ButtonBase().Key("agent-upd-run-"+string(prov)).
			Label(a.tf("settings.agents.updateAgentLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Padding(4, 10),
				s.Radius(8),
				s.Background(pal.PrimaryBg),
				s.TextColor(pal.PrimaryText),
				s.Gap(5),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: pal.ShadowSoft}),
				s.Hover(s.Background(pal.PrimaryBg.Alpha(0.88))),
				components.HoverTransition,
				components.PressScale(0.97),
			).
			OnClick(func() {
				a.UpdateAgent(prov)
			})
		updBtn.Children(func() {
			ui.Icon(icons.arrowDown).Style(s.FontSize(11), s.TextColor(pal.PrimaryText))
			ui.Text(a.t("settings.agents.updateNow")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.PrimaryText), s.SingleLine(true))
		})

	case AgentUpdateUpdating:
		cancelBtn := ui.ButtonBase().Key("agent-upd-cancel-"+string(prov)).
			Label(a.tf("settings.agents.cancelUpdateLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Padding(4, 9),
				s.Radius(8),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)),
				components.HoverTransition,
			).
			OnClick(func() {
				a.CancelAgentUpdate(prov)
			})
		cancelBtn.Children(func() {
			ui.Text(a.t("rename.cancel")).Style(s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true))
		})

	case AgentUpdateError:
		retryBtn := ui.ButtonBase().Key("agent-upd-retry-"+string(prov)).
			Label(a.tf("settings.agents.retryAgentLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Padding(4, 9),
				s.Radius(8),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Gap(4),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)),
				components.HoverTransition,
			).
			OnClick(func() {
				if entry != nil && entry.LatestVersion != "" && agent.IsNewerVersion(entry.CurrentVersion, entry.LatestVersion) {
					a.UpdateAgent(prov)
				} else {
					a.CheckAgentUpdate(prov, true)
				}
			})
		retryBtn.Children(func() {
			ui.Icon(icons.refresh).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			ui.Text(a.t("update.retry")).Style(s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true))
		})

	case AgentUpdateChecking:
		// Inline spinner already shown beside the CLI pill.

	case AgentUpdateUpToDate:
		components.Badge(pal.SuccessBg, pal.Success, a.t("settings.agents.upToDate"))
		a.renderAgentCheckIconButton(pal, m)

	case AgentUpdateUpdated, AgentUpdateInstalled:
		a.renderAgentCheckIconButton(pal, m)

	default:
		if known {
			components.Badge(pal.SuccessBg, pal.Success, a.t("cli.installed"))
		}
		a.renderAgentCheckIconButton(pal, m)
	}
}

func (a *App) renderAgentCheckIconButton(pal components.Palette, m modelOption) {
	prov := m.Provider
	chkBtn := ui.ButtonBase().Key("agent-upd-check-"+string(prov)).
		Label(a.tf("settings.agents.checkAgentLabel", map[string]any{"agent": m.Name})).
		Style(
			s.Width(24),
			s.Height(24),
			s.Radius(7),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(pal.SurfaceHover)),
			components.HoverTransition,
		).
		OnClick(func() {
			a.CheckAgentUpdate(prov, true)
		})
	chkBtn.Children(func() {
		ui.Icon(icons.refresh).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
	})
}

func (a *App) renderAgentInlineInstallMeta(pal components.Palette, entry *AgentUpdateEntry) {
	phase := AgentUpdateIdle
	if entry != nil {
		phase = entry.Phase
	}
	switch phase {
	case AgentUpdateInstalling:
		ui.Spinner().Style(s.FontSize(10), s.TextColor(pal.TextSecondary))
		ui.Text(a.t("settings.agents.installing")).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true))
	case AgentUpdateError:
		ui.Icon(icons.alertCircle).Style(s.FontSize(11), s.TextColor(pal.Danger))
		ui.Text(a.t("settings.agents.installFailed")).Style(s.FontSize(11), s.TextColor(pal.Danger), s.SingleLine(true))
	default:
		ui.Text(a.t("cli.missing")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
	}
}

func (a *App) renderAgentInlineInstallControls(pal components.Palette, m modelOption, entry *AgentUpdateEntry) {
	c := ui.Current()
	prov := m.Provider
	phase := AgentUpdateIdle
	if entry != nil {
		phase = entry.Phase
	}

	if entry != nil && len(entry.Logs) > 0 {
		logLbl := a.t("settings.agents.showLogs")
		if entry.LogsOpen {
			logLbl = a.t("settings.agents.hideLogs")
		}
		logBtn := ui.ButtonBase().Key("agent-upd-logs-toggle-"+string(prov)).
			Label(m.Name+" "+logLbl).
			Style(
				s.Padding(3, 7),
				s.Radius(7),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).
			OnClick(func() {
				entry.LogsOpen = !entry.LogsOpen
				a.markSettings()
			})
		logBtn.Children(func() {
			ui.Text(logLbl).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
		})
	}

	if phase != AgentUpdateInstalling {
		if installCmd := a.AgentInstallCommandPreview(prov); installCmd != "" {
			copyKey := "copy-install-cmd-" + string(prov)
			copied := a.isCopied(copyKey)
			copyBtn := ui.ButtonBase().Key("agent-inst-copy-"+string(prov)).
				Label(a.tf("settings.agents.copyInstallCmdLabel", map[string]any{"agent": m.Name})).
				Style(
					s.Width(24),
					s.Height(24),
					s.Radius(7),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.HoverTransition,
				).
				OnClick(func() {
					c.WriteClipboard(installCmd)
					a.markCopied(copyKey)
					c.Toast(a.t("toast.installCmdCopied"))
				})
			copyBtn.Children(func() {
				ic := icons.copyIcon
				col := pal.TextMuted
				if copied {
					ic = icons.check
					col = pal.Success
				}
				ui.Icon(ic).ContentTransition(ui.ContentTransition{}).Style(s.FontSize(12), s.TextColor(col))
			})
		}
	}

	switch phase {
	case AgentUpdateInstalling:
		cancelBtn := ui.ButtonBase().Key("agent-inst-cancel-"+string(prov)).
			Label(a.tf("settings.agents.cancelInstallLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Padding(4, 9),
				s.Radius(8),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)),
				components.HoverTransition,
			).
			OnClick(func() {
				a.CancelAgentInstall(prov)
			})
		cancelBtn.Children(func() {
			ui.Text(a.t("rename.cancel")).Style(s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true))
		})

	case AgentUpdateError:
		retryBtn := ui.ButtonBase().Key("agent-inst-retry-"+string(prov)).
			Label(a.tf("settings.agents.retryInstallLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Padding(4, 9),
				s.Radius(8),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Gap(4),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)),
				components.HoverTransition,
			).
			OnClick(func() {
				a.InstallAgent(prov)
			})
		retryBtn.Children(func() {
			ui.Icon(icons.refresh).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			ui.Text(a.t("update.retry")).Style(s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true))
		})

	default:
		instBtn := ui.ButtonBase().Key("agent-inst-run-"+string(prov)).
			Label(a.tf("settings.agents.installAgentLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Padding(4, 10),
				s.Radius(8),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Gap(5),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: pal.ShadowSoft})),
				components.HoverTransition,
				components.PressScale(0.97),
			).
			OnClick(func() {
				a.InstallAgent(prov)
			})
		instBtn.Children(func() {
			ui.Icon(icons.arrowDown).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			ui.Text(a.t("settings.agents.installNow")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
		})
	}
}

func (a *App) renderSettingsAgentUpdateLogs(pal components.Palette, prov Provider, entry *AgentUpdateEntry) {
	if entry == nil {
		return
	}
	showError := entry.Phase == AgentUpdateError && entry.ErrorMsg != ""
	showLogs := entry.LogsOpen && len(entry.Logs) > 0
	if !showError && !showLogs {
		return
	}
	ui.Box().Key("agent-upd-inset-wrap-"+string(prov)).Style(s.Width(s.Fill), s.Padding(0, 0, 0, 44)).Children(func() {
		components.Inset(pal).Key("agent-upd-inset-"+string(prov)).Style(s.Width(s.Fill), s.Padding(7, 10)).Children(func() {
			ui.ScrollView().Key("agent-upd-log-scroll-"+string(prov)).Style(s.MaxHeight(96), s.Width(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					if showError {
						ui.Text(entry.ErrorMsg).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Danger))
					}
					if showLogs {
						for i, line := range entry.Logs {
							ui.Text(line).Key(fmt.Sprintf("log-%s-%d", prov, i)).Style(
								s.Font(pal.EffectiveMonoFont()),
								s.FontSize(11),
								s.TextColor(pal.TextSecondary),
							)
						}
					}
				})
			})
		})
	})
}

func (a *App) renderSettingsWorktrees(pal components.Palette, q string) bool {
	rootT, rootD := a.t("settings.worktrees.root"), a.t("settings.worktrees.rootDesc")
	baseT, baseD := a.t("settings.worktrees.baseBranch"), a.t("settings.worktrees.baseBranchDesc")
	setupT, setupD := a.t("settings.worktrees.setupScript"), a.t("settings.worktrees.setupScriptDesc")

	sRoot := matchesQuery(q, rootT, rootD, "worktree", "git")
	sBase := matchesQuery(q, baseT, baseD, "branch", "main")
	sSetup := matchesQuery(q, setupT, setupD, "setup.sh")
	if !sRoot && !sBase && !sSetup {
		return false
	}

	ui.Column().Key("sec-worktrees").Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.worktrees"), a.t("settings.worktrees.subtitle"))

		components.GroupedSection(pal, "set-grp-wt", a.t("settings.worktrees.groupRepo"), "", func() {
			first := true
			if sRoot {
				components.InsetSettingRow(pal, !first, rootT, rootD, func() {
					ui.Box().Style(s.Width(240)).Children(func() {
						components.ImmersiveTextField(pal, "set-wt-root", a.sig.worktreeRoot, "~/.worktrees").OnSubmit(func() {
							a.WorktreeRoot = a.sig.worktreeRoot.Peek()
							a.savePreferences()
						})
					})
				})
				first = false
			}
			if sBase {
				components.InsetSettingRow(pal, !first, baseT, baseD, func() {
					ui.Box().Style(s.Width(240)).Children(func() {
						components.ImmersiveTextField(pal, "set-base-branch", a.sig.defaultBaseBranch, "main").OnSubmit(func() {
							a.DefaultBaseBranch = a.sig.defaultBaseBranch.Peek()
							a.savePreferences()
						})
					})
				})
				first = false
			}
			if sSetup {
				components.InsetSettingRow(pal, !first, setupT, setupD, func() {
					components.Switch(pal, "sw-setup", a.sig.runSetupScript, setupT, func(next bool) {
						a.RunSetupScript = next
						a.savePreferences()
					})
				})
			}
		})
	})
	return true
}

func (a *App) claudeHookSnippet() string {
	defaultHookURL := "http://127.0.0.1:" + a.HookPort + "/hook/default"
	if a.HookServer != nil {
		defaultHookURL = a.HookServer.ThreadURL("default")
	}
	return `{
  "hooks": {
    "PreToolUse": [{
      "hooks": [{
        "type": "command",
        "command": "curl -sS -X POST \"${MYCODE_HOOK_URL:-` + defaultHookURL + `}?wait=1\" -H 'Content-Type: application/json' -d @-"
      }]
    }],
    "Stop": [{
      "hooks": [{
        "type": "command",
        "command": "curl -sS -X POST \"${MYCODE_HOOK_URL:-` + defaultHookURL + `}\" -H 'Content-Type: application/json' -d '{\"event\":\"Stop\"}'"
      }]
    }]
  }
}`
}

func (a *App) renderSettingsChat(pal components.Palette, q string) bool {
	shT, shD := a.t("settings.chat.showHookOutput"), a.t("settings.chat.showHookOutputDesc")

	sSh := matchesQuery(q, shT, shD, "hook", "output", "runs", "chat", "reply")
	if !sSh {
		return false
	}

	ui.Column().Key("sec-chat").Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.chat"), a.t("settings.chat.subtitle"))

		if sSh {
			components.GroupedSection(pal, "set-grp-chat", "", "", func() {
				components.InsetSettingRow(pal, false, shT, shD, func() {
					showSig := ui.NewSignal(!a.HideHookOutput)
					components.Switch(pal, "sw-show-hook-output", showSig, "Toggle "+shT, func(on bool) {
						if a.HideHookOutput == !on {
							return
						}
						a.HideHookOutput = !on
						a.savePreferences()
						a.markChat()
					})
				})
			})
		}
	})
	return true
}

func (a *App) renderSettingsNotifications(pal components.Palette, q string) bool {
	c := ui.Current()
	apT, apD := a.t("settings.notifications.approval"), a.t("settings.notifications.approvalDesc")
	cpT, cpD := a.t("settings.notifications.complete"), a.t("settings.notifications.completeDesc")
	ptT, ptD := a.t("settings.notifications.hookPort"), a.t("settings.notifications.hookPortDesc")
	hkT, hkD := a.t("settings.notifications.hookSetup"), a.t("settings.notifications.hookSetupDesc")

	sAp := matchesQuery(q, apT, apD, "approval", "hook")
	sCp := matchesQuery(q, cpT, cpD, "complete")
	sPt := matchesQuery(q, ptT, ptD, "port", "hook")
	sHk := matchesQuery(q, hkT, hkD, "hook", "claude", "json")
	if !sAp && !sCp && !sPt && !sHk {
		return false
	}

	ui.Column().Key("sec-notifications").Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.notifications"), a.t("settings.notifications.subtitle"))

		if sAp || sCp {
			components.GroupedSection(pal, "set-grp-noti-alerts", a.t("settings.notifications.groupAlerts"), "", func() {
				first := true
				if sAp {
					components.InsetSettingRow(pal, !first, apT, apD, func() {
						components.Switch(pal, "sw-notify-ap", a.sig.notifyApproval, apT, func(next bool) {
							a.NotifyApproval = next
							a.savePreferences()
						})
					})
					first = false
				}
				if sCp {
					components.InsetSettingRow(pal, !first, cpT, cpD, func() {
						components.Switch(pal, "sw-notify-cp", a.sig.notifyComplete, cpT, func(next bool) {
							a.NotifyComplete = next
							a.savePreferences()
						})
					})
				}
			})
		}

		if sPt || sHk {
			components.GroupedSection(pal, "set-grp-noti-hooks", a.t("settings.notifications.groupHooks"), "", func() {
				first := true
				if sPt {
					components.InsetSettingRow(pal, !first, ptT, ptD, func() {
						ui.Box().Style(s.Width(140)).Children(func() {
							components.ImmersiveTextField(pal, "set-hook-port", a.sig.hookPort, "54912").OnSubmit(func() {
								a.HookPort = a.sig.hookPort.Peek()
								a.savePreferences()
							})
						})
					})
					first = false
				}
				if sHk {
					endpoint := "http://127.0.0.1:" + a.HookPort + "/hook/<thread-id>"
					if a.HookServer != nil {
						endpoint = a.HookServer.BaseURL() + "/hook/<thread-id>"
					}
					components.InsetSettingRow(pal, !first, hkT, hkD+"\n"+endpoint, func() {
						hookCopied := a.isCopied("copy-hook-json")
						btnAttrs := []s.Attr{
							s.Padding(6, 11),
							s.Radius(8),
							s.BorderWidth(1),
							s.Gap(6),
							s.Align(s.Center),
							s.Cursor(s.CursorPointer),
							components.PressScale(0.97),
							components.StatusMorphTransition,
						}
						if hookCopied {
							btnAttrs = append(btnAttrs, s.Background(pal.SuccessBg), s.BorderColor(pal.Success.Alpha(0.35)))
						} else {
							btnAttrs = append(btnAttrs, s.Background(pal.Background), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)))
						}
						copyBtn := ui.ButtonBase().Key("copy-hook-json").Label(a.t("settings.notifications.copyHookConfig")).Style(btnAttrs...).OnClick(func() {
							c.WriteClipboard(a.claudeHookSnippet())
							a.markCopied("copy-hook-json")
						})
						copyBtn.Children(func() {
							ic := icons.copyIcon
							fg := pal.Text
							icCol := pal.TextMuted
							lbl := a.t("settings.notifications.copyHookConfig")
							if hookCopied {
								ic = icons.check
								fg = pal.Success
								icCol = pal.Success
								lbl = a.t("common.copied")
							}
							ui.Icon(ic).ContentTransition(ui.ContentTransition{}).Style(s.FontSize(13), s.TextColor(icCol))
							ui.Text(lbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(fg), s.SingleLine(true))
						})
					})
				}
			})
		}
	})
	return true
}

// renderMobileSyncNetworkRow shows the Relay / Tailscale / LAN pairing switch
// when remote routes are available, or (when showMissingHint is true, such as
// inside the QR modal) a Tailscale hint with a re-detect action otherwise.
// keyPrefix scopes widget keys because Settings and the QR modal render this
// row at the same time.
func (a *App) renderMobileSyncNetworkRow(pal components.Palette, keyPrefix string, showMissingHint bool) {
	tsURL := a.RemoteTailscaleURL()
	customURL := a.RemoteCustomURL()
	relayURL := a.RemoteRelayURL()
	if tsURL == "" && customURL == "" && relayURL == "" {
		if !showMissingHint {
			return
		}
		ui.Row().Key(keyPrefix+"-missing").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			ui.Text(a.t("settings.general.mobileSyncTailscaleMissing")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.Grow(1), s.MinWidth(0))
			components.GhostButton(pal, a.t("settings.general.mobileSyncDetect"), icons.refresh, pal.TextSecondary, false).Key(keyPrefix + "-detect").OnClick(func() {
				a.refreshTailscaleAsync()
			})
		})
		return
	}

	type netChoice struct {
		mode  string
		label string
	}
	var choices []netChoice
	if relayURL != "" {
		choices = append(choices, netChoice{mode: mobileSyncNetworkRelay, label: a.t("settings.general.mobileSyncViaRelay")})
	}
	if customURL != "" {
		choices = append(choices, netChoice{mode: mobileSyncNetworkCustom, label: a.t("settings.remote.mobileSyncViaCustom")})
	}
	if tsURL != "" {
		tsMode := ""
		if relayURL != "" || customURL != "" {
			tsMode = mobileSyncNetworkTailscale
		}
		choices = append(choices, netChoice{mode: tsMode, label: a.t("settings.general.mobileSyncViaTailscale")})
	}
	choices = append(choices, netChoice{mode: mobileSyncNetworkLAN, label: a.t("settings.general.mobileSyncViaLAN")})

	activeIdx := 0
	activeURL := a.RemotePairingURL()
	for i, ch := range choices {
		switch ch.mode {
		case mobileSyncNetworkRelay:
			if activeURL == relayURL {
				activeIdx = i
			}
		case mobileSyncNetworkCustom:
			if activeURL == customURL {
				activeIdx = i
			}
		case mobileSyncNetworkLAN:
			if activeURL == a.RemoteLANURL() {
				activeIdx = i
			}
		default:
			if activeURL == tsURL {
				activeIdx = i
			}
		}
	}

	labels := make([]string, len(choices))
	for i, ch := range choices {
		labels[i] = ch.label
	}

	ui.Column().Key(keyPrefix).Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			ui.Text(a.t("settings.general.mobileSyncVia")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
			netSeg := ui.NewSignal(activeIdx)
			ui.Watch(netSeg.Get, func(next, _ int) {
				if next >= 0 && next < len(choices) {
					a.SetMobileSyncNetwork(choices[next].mode)
				}
			})
			components.Segmented(pal, netSeg, false, labels...)
		})
		// Plain-HTTP tailnet URLs work, but HTTPS via `tailscale serve` avoids
		// iOS ATS edge cases, so nudge users toward it until it is detected.
		if showMissingHint && tsURL != "" && activeURL == tsURL && strings.HasPrefix(tsURL, "http://") {
			ui.Text(a.tf("settings.general.mobileSyncServeTip", map[string]any{"port": a.remoteListenPort()})).
				Style(s.FontSize(11), s.TextColor(pal.TextMuted))
		}
	})
}

func (a *App) renderMobileSyncTailscaleRow(pal components.Palette, dividerAbove bool) {
	tsURL := a.RemoteTailscaleURL()
	statusText := a.t("settings.remote.tailscaleStatusMissing")
	statusCol := pal.TextMuted
	desc := a.t("settings.general.mobileSyncTailscaleMissing")
	if tsURL != "" {
		statusText = a.t("settings.remote.tailscaleStatusReady")
		statusCol = pal.Success
		desc = a.tf("settings.remote.tailscaleDetected", map[string]any{"url": tsURL})
		if strings.HasPrefix(tsURL, "http://") {
			desc += "\n" + a.tf("settings.general.mobileSyncServeTip", map[string]any{"port": a.remoteListenPort()})
		}
	}

	ui.Column().Key("set-mobile-tailscale").Style(s.Width(s.Fill)).Children(func() {
		components.InsetSettingRow(pal, dividerAbove, a.t("settings.remote.tailscaleTitle"), desc, func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
					ui.Box().Style(
						s.Width(6),
						s.Height(6),
						s.Radius(components.RadiusPill),
						s.Background(statusCol),
						s.NoShrink(true),
					)
					ui.Text(statusText).Style(
						s.FontSize(11),
						s.TextColor(statusCol),
						s.SingleLine(true),
					)
				})
				components.SecondaryButton(pal, a.t("settings.general.mobileSyncDetect"), icons.refresh).Key("set-ts-detect").OnClick(func() {
					a.refreshTailscaleAsync()
				})
			})
		})
	})
}

func (a *App) renderMobileSyncCustomRow(pal components.Palette, dividerAbove bool) {
	customURL := a.RemoteCustomURL()
	statusText := a.t("settings.remote.customStatusOff")
	statusCol := pal.TextMuted
	if customURL != "" {
		statusText = a.t("settings.remote.customStatusReady")
		statusCol = pal.Success
	}
	applyCustom := func() {
		_ = a.ConfigureCustomSyncURL(a.sig.customSyncURL.Peek())
	}

	ui.Column().Key("set-mobile-custom").Style(s.Width(s.Fill)).Children(func() {
		components.InsetSettingRow(pal, dividerAbove, a.t("settings.remote.customTitle"), a.tf("settings.remote.customDesc", map[string]any{"port": a.remoteListenPort()}), func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
				ui.Box().Style(
					s.Width(6),
					s.Height(6),
					s.Radius(components.RadiusPill),
					s.Background(statusCol),
					s.NoShrink(true),
				)
				ui.Text(statusText).Style(
					s.FontSize(11),
					s.TextColor(statusCol),
					s.SingleLine(true),
				)
			})
		})

		ui.Box().Key("set-custom-card").Style(
			s.Width(s.Fill),
			s.Padding(10, 12),
			s.Margin(0, 0, 10, 0),
			s.Radius(10),
			s.Background(pal.Background),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				ui.Row().Key("set-custom-form").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						components.ImmersiveTextField(pal, "set-custom-url", a.sig.customSyncURL, a.t("settings.remote.customURLPlaceholder")).OnSubmit(applyCustom)
					})
					components.SecondaryButton(pal, a.t("settings.remote.customApply"), icons.check).Key("set-custom-apply").OnClick(applyCustom)
					if customURL != "" {
						components.GhostButton(pal, a.t("settings.remote.customClear"), icons.closeX, pal.TextMuted, false).Key("set-custom-clear").OnClick(func() {
							_ = a.ConfigureCustomSyncURL("")
						})
					}
				})
				if errMsg := a.RemoteCustomError(); errMsg != "" {
					ui.Text(errMsg).Style(s.FontSize(11), s.TextColor(pal.Danger))
				}
			})
		})
	})
}

func (a *App) renderMobileSyncRelayRow(pal components.Palette, dividerAbove bool) {
	st := a.RemoteRelayStatus()
	statusText := a.t("settings.general.relayStatusOff")
	statusCol := pal.TextMuted
	if a.RelayEnabled {
		switch st.State {
		case remote.RelayConnected:
			statusText = a.t("settings.general.relayStatusConnected")
			statusCol = pal.Success
		case remote.RelayConnecting:
			statusText = a.t("settings.general.relayStatusConnecting")
			statusCol = pal.Warning
		case remote.RelayReconnecting:
			statusText = a.t("settings.general.relayStatusReconnecting")
			statusCol = pal.Warning
		case remote.RelayAuthError:
			statusText = a.t("settings.general.relayStatusAuthError")
			statusCol = pal.Danger
		}
	}

	ui.Column().Key("set-mobile-relay").Style(s.Width(s.Fill)).Children(func() {
		components.InsetSettingRow(pal, dividerAbove, a.t("settings.general.relayTitle"), a.t("settings.general.relayDesc"), func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
					ui.Box().Style(
						s.Width(6),
						s.Height(6),
						s.Radius(components.RadiusPill),
						s.Background(statusCol),
						s.NoShrink(true),
					)
					ui.Text(statusText).Style(
						s.FontSize(11),
						s.TextColor(statusCol),
						s.SingleLine(true),
					)
				})
				relaySig := ui.NewSignal(a.RelayEnabled)
				components.Switch(pal, "set-relay-toggle", relaySig, a.t("settings.general.relayTitle"), func(on bool) {
					if on {
						a.RelayEnabled = true
						a.savePreferences()
						if strings.TrimSpace(a.RelayURL) != "" && strings.TrimSpace(a.RelaySecret) != "" {
							_ = a.ConfigureRelay(a.RelayURL, a.RelaySecret, true)
						} else {
							a.markSettings()
						}
					} else {
						_ = a.ConfigureRelay(a.RelayURL, a.RelaySecret, false)
					}
				})
			})
		})

		if a.RelayEnabled {
			applyRelay := func() {
				_ = a.ConfigureRelay(a.sig.relayURL.Peek(), a.sig.relaySecret.Peek(), true)
			}
			pairRelay := func() {
				_ = a.PairRelayWithCode(a.sig.relayURL.Peek(), a.sig.relayPairCode.Peek())
			}
			ui.Box().Key("set-relay-card").Style(
				s.Width(s.Fill),
				s.Padding(10, 12),
				s.Margin(0, 0, 10, 0),
				s.Radius(10),
				s.Background(pal.Background),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					ui.Row().Key("set-relay-form").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							components.ImmersiveTextField(pal, "set-relay-url", a.sig.relayURL, a.t("settings.general.relayURLPlaceholder")).OnSubmit(applyRelay)
						})
						ui.Box().Style(s.Width(180), s.NoShrink(true)).Children(func() {
							components.ImmersiveTextField(pal, "set-relay-secret", a.sig.relaySecret, a.t("settings.general.relaySecretPlaceholder")).OnSubmit(applyRelay)
						})
						btnLabel := a.t("settings.general.relayConnect")
						if st.State == remote.RelayConnected || st.State == remote.RelayReconnecting {
							btnLabel = a.t("settings.general.relayReconnect")
						}
						components.SecondaryButton(pal, btnLabel, icons.refresh).Key("set-relay-apply").OnClick(applyRelay)
					})
					ui.Row().Key("set-relay-onboard").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							components.ImmersiveTextField(pal, "set-relay-pair-code", a.sig.relayPairCode, a.t("settings.general.relayPairPlaceholder")).OnSubmit(pairRelay)
						})
						components.SecondaryButton(pal, a.t("settings.general.relayPairBtn"), icons.qrCode).Key("set-relay-pair-apply").OnClick(pairRelay)
						oauthLabel := a.t("settings.general.relayOAuthBtn")
						if a.RelayOAuthPending {
							oauthLabel = a.t("settings.general.relayOAuthCancel")
						}
						components.SecondaryButton(pal, oauthLabel, icons.globe).Key("set-relay-oauth").OnClick(func() {
							if a.RelayOAuthPending {
								a.CancelRelayOAuth()
							} else {
								_ = a.ConnectRelayViaOAuth(a.sig.relayURL.Peek())
							}
						})
					})
					if a.RelayOAuthPending {
						ui.Text(a.t("settings.general.relayOAuthWaiting")).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
					}
					if st.PublicURL != "" && st.State == remote.RelayConnected {
						ui.Row().Key("set-relay-public").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
							ui.Text(st.PublicURL).Style(
								s.FontSize(11),
								s.Font(pal.EffectiveMonoFont()),
								s.TextColor(pal.TextSecondary),
								s.SingleLine(true),
							)
							components.SecondaryButton(pal, a.t("settings.general.mobileSyncCopy"), icons.copyIcon).Key("set-relay-copy-url").OnClick(func() {
								ui.Current().WriteClipboard(st.PublicURL)
							})
						})
					}
					if errMsg := a.RemoteRelayError(); errMsg != "" {
						ui.Text(errMsg).Style(s.FontSize(11), s.TextColor(pal.Danger))
					}
				})
			})
		}
	})
}

package mycodeui

import (
	"fmt"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderSettingsAgents(pal components.Palette, q string) bool {
	c := ui.Current()
	if a.Win != nil && !a.agentUpdateChecked {
		a.CheckAgentUpdates(false)
	}
	defaultModelLabel := a.t("settings.agents.defaultModel")
	quotaMatch := matchesQuery(q, a.t("quota.title"), a.t("quota.tracking"), "quota", "usage")
	catalog := a.providerCatalog()
	var matchedModels []modelOption
	for _, m := range catalog {
		modelText, _, _ := a.settingsDefaultModelDisplay(pal, m.Provider)
		if quotaMatch || matchesQuery(q, m.Name, m.CLI, a.modelDescText(m), a.t("settings.nav.agents"), defaultModelLabel, modelText, "agent", "智能体", "model", "default", "update", "version", "install", "更新", "版本", "安装") {
			matchedModels = append(matchedModels, m)
		}
	}
	if len(matchedModels) == 0 {
		return false
	}

	tok := components.MesoSettingsTokens()

	renderToggle := func(m modelOption) {
		prov := m.Provider
		// Keep sw-agent-<prov> permanently mounted across enable/disable
		// clicks (only re-keyed when CLI install availability changes) so
		// the Arc switch press-stretch & glide animation plays smoothly.
		ui.DynamicOn(func() bool {
			_ = a.sig.settingsRev.Get()
			_, inst := a.isCLIInstalled(prov)
			return inst
		}, func(installed bool) {
			swSig := ui.NewSignal(installed && a.EnabledAgents[prov])
			ui.Effect(func() {
				_ = a.sig.settingsRev.Get()
				cur := installed && a.EnabledAgents[prov]
				if swSig.Peek() != cur {
					swSig.Set(cur)
				}
			})
			ui.Box().Key("agent-toggle").Disabled(!installed).Style(s.NoShrink(true)).Children(func() {
				label := a.tf("settings.agents.toggle", map[string]any{"agent": m.Name})
				components.Switch(pal, "sw-agent-"+string(prov), swSig, label, func(next bool) {
					if !next && a.enabledAgentCount() <= 1 {
						swSig.Set(true)
						c.Toast(a.t("settings.agents.keepOne"))
						return
					}
					a.EnabledAgents[prov] = next
					a.SaveSettings()
					a.markSettings()
				})
			})
		})
	}

	renderAgentIdentity := func(m modelOption, installedCard bool) {
		prov := m.Provider
		desc := a.modelDescText(m)
		iconBoxSize := float32(30)
		iconGlyphSize := float32(15.5)
		titleSize := float32(13)
		if installedCard {
			iconBoxSize = 34
			iconGlyphSize = 18
			titleSize = 13.5
		}
		ui.Row().Style(s.Gap(11), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Box().Style(
				s.Width(iconBoxSize),
				s.Height(iconBoxSize),
				s.Radius(9),
				s.Background(tok.NestedCardBg),
				s.BorderWidth(0.5),
				s.BorderColor(tok.GroupRim),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
			).Children(func() {
				a.renderProviderIcon(prov, iconGlyphSize, pal)
			})
			ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Text(m.Name).Style(s.FontSize(titleSize), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text), s.SingleLine(true))
					if m.CLI != "" {
						ui.Box().Style(s.Padding(1, 6), s.Radius(components.RadiusPill), s.Background(tok.ControlBg), s.NoShrink(true)).Children(func() {
							ui.Text(m.CLI).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
						})
					}
					ui.Dynamic(func() {
						_ = a.sig.settingsRev.Get()
						known, installed := a.isCLIInstalled(prov)
						updEntry := a.AgentUpdates[prov]
						inWSL := a.CLIStatus[agent.Provider(prov)].InWSL()
						if installed && !inWSL {
							if m.CLI != "" {
								a.renderAgentInlineVersionMeta(pal, updEntry)
							}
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
				})
				ui.Text(desc).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
			})
		})
	}

	renderAgentActions := func(m modelOption) {
		prov := m.Provider
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Dynamic(func() {
				_ = a.sig.settingsRev.Get()
				known, installed := a.isCLIInstalled(prov)
				updEntry := a.AgentUpdates[prov]
				inWSL := a.CLIStatus[agent.Provider(prov)].InWSL()
				if m.Provider == "universal" {
					components.SecondaryButton(pal, a.t("plugins.configure"), icons.settings).Key("universal-agent-config").OnClick(func() { a.selectPluginSettingsEntry(pluginConfigSettingsKey(m.PluginID)) })
				} else if inWSL {
					components.Badge(pal.SuccessBg, pal.Success, a.t("cli.installed"))
				} else if installed {
					a.renderAgentInlineUpdateControls(pal, m, known, updEntry)
				} else if known {
					a.renderAgentInlineInstallControls(pal, m, updEntry)
				}
			})
			renderToggle(m)
		})
	}

	renderSectionTitle := func(title string, count int, topPad float32) {
		ui.Row().Style(s.Width(s.Fill), s.Padding(topPad, 4, 0, 4), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(title).Style(
				s.FontSize(12),
				s.FontWeight(components.WeightMedium),
				s.TextColor(pal.TextMuted),
				s.SingleLine(true),
			)
			ui.Text(fmt.Sprintf("%d", count)).Style(
				s.FontSize(11),
				s.FontFeatures(components.TabularNums),
				s.TextColor(pal.TextMuted),
				s.Opacity(0.6),
				s.SingleLine(true),
			)
		})
	}

	ui.Column().Key("sec-agents").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		// 1. Clean page header matching Appearance / General / Shortcuts / Notifications.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12), s.Padding(0, 0, 2, 0)).Children(func() {
			ui.Column().Style(s.Gap(3), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(a.t("settings.nav.agents")).Style(s.FontSize(15), s.FontWeight(components.WeightSemibold), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
				ui.Text(a.t("settings.agents.subtitle")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			})
			ui.Dynamic(func() {
				_ = a.sig.settingsRev.Get()
				availUpdates := a.availableAgentUpdates()
				checkingAny := a.isAnyAgentChecking()
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					if len(availUpdates) >= 2 {
						updAllBtn := ui.ButtonBase().Key("agents-update-all").
							Label(a.tf("settings.agents.updateAll", map[string]any{"count": len(availUpdates)})).
							Style(
								s.Height(28),
								s.Padding(0, 10),
								s.Radius(8),
								s.Background(pal.PrimaryBg),
								s.TextColor(pal.PrimaryText),
								s.Gap(5),
								s.Align(s.Center),
								s.Cursor(s.CursorPointer),
								s.Hover(s.Background(pal.PrimaryBg.Alpha(0.88))),
								components.PressScale(0.97),
								components.HoverTransition,
							).OnClick(func() { a.UpdateAllAgents() })
						updAllBtn.Children(func() {
							ui.Icon(icons.arrowDown).Style(s.FontSize(11.5), s.TextColor(pal.PrimaryText))
							ui.Text(a.tf("settings.agents.updateAll", map[string]any{"count": len(availUpdates)})).Style(
								s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.PrimaryText), s.SingleLine(true),
							)
						})
					}
					checkLabel := a.t("settings.agents.checkUpdates")
					checkAttrs := []s.Attr{
						s.Height(28),
						s.Padding(0, 10),
						s.Radius(8),
						s.Background(tok.ControlBg),
						s.BorderWidth(0.5),
						s.BorderColor(tok.GroupRim),
						s.Gap(5),
						s.Align(s.Center),
						s.Cursor(s.CursorPointer),
						components.HoverTransition,
					}
					if !checkingAny {
						checkAttrs = append(checkAttrs,
							s.Hover(s.Background(pal.SurfaceHover)),
							components.PressScale(0.975),
						)
					}
					checkBtn := ui.ButtonBase().Key("agents-check-updates").Label(checkLabel).Style(checkAttrs...)
					if !checkingAny {
						checkBtn.OnClick(func() { a.CheckAgentUpdates(true) })
					}
					checkBtn.Children(func() {
						if checkingAny {
							components.Spinner(12, pal.TextMuted)
							ui.Text(a.t("settings.agents.checking")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true))
						} else {
							ui.Icon(icons.refresh).Style(s.FontSize(12.5), s.TextColor(pal.TextMuted))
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
		})

		// 2. Calm Meso card for Account Quota refresh controls.
		a.renderQuotaControls(pal)

		// 3. Partition matched agents into Installed (individual Meso cards) and
		//    More Agents (compact grouped card). Keyed by catalog & installed-state
		//    fingerprint so toggle/update/quota animations never remount cards while
		//    plugin agent install/uninstall updates the list live.
		ui.DynamicOn(func() string {
			_ = a.sig.settingsRev.Get()
			var sb strings.Builder
			for _, m := range a.providerCatalog() {
				modelText, _, _ := a.settingsDefaultModelDisplay(pal, m.Provider)
				if !quotaMatch && !matchesQuery(q, m.Name, m.CLI, a.modelDescText(m), a.t("settings.nav.agents"), defaultModelLabel, modelText, "agent", "智能体", "model", "default", "update", "version", "install", "更新", "版本", "安装") {
					continue
				}
				_, inst := a.isCLIInstalled(m.Provider)
				sb.WriteString(string(m.Provider))
				if inst {
					sb.WriteString(":1;")
				} else {
					sb.WriteString(":0;")
				}
			}
			return sb.String()
		}, func(_ string) {
			var installedModels, availableModels []modelOption
			for _, m := range a.providerCatalog() {
				modelText, _, _ := a.settingsDefaultModelDisplay(pal, m.Provider)
				if !quotaMatch && !matchesQuery(q, m.Name, m.CLI, a.modelDescText(m), a.t("settings.nav.agents"), defaultModelLabel, modelText, "agent", "智能体", "model", "default", "update", "version", "install", "更新", "版本", "安装") {
					continue
				}
				if _, inst := a.isCLIInstalled(m.Provider); inst {
					installedModels = append(installedModels, m)
				} else {
					availableModels = append(availableModels, m)
				}
			}

			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				if len(installedModels) > 0 {
					ui.Column().Key("agents-installed-sec").Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						renderSectionTitle(a.t("settings.agents.groupInstalled"), len(installedModels), 2)
						for _, item := range installedModels {
							m := item
							prov := m.Provider
							ui.Column().Key("agent-row-"+string(prov)).Style(
								s.Width(s.Fill),
								s.Radius(12),
								s.Background(tok.GroupBg),
								s.BorderWidth(0.5),
								s.BorderColor(tok.GroupRim),
								s.Padding(13, 16),
								s.Gap(0),
							).Children(func() {
								// Header row: icon + name/CLI/version/desc on left, update action + switch on right.
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
									renderAgentIdentity(m, true)
									renderAgentActions(m)
								})

								// Delicate separator before card configuration rows.
								ui.Box().Style(s.Width(s.Fill), s.Padding(11, 0, 9, 0)).Children(func() {
									ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(pal.BorderSubtle))
								})

								// Default model selector row (aligned cleanly edge-to-edge).
								ui.Dynamic(func() {
									_ = a.sig.settingsRev.Get()
									_ = a.sig.overlayRev.Get()
									modelText, modelIcon, modelIconColor := a.settingsDefaultModelDisplay(pal, prov)
									pickerOpen := a.ModelPicker.Open && a.ModelPicker.ForSettings && a.ModelPicker.Provider == prov
									ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
										ui.Text(defaultModelLabel).Style(s.FontSize(12.5), s.TextColor(pal.TextSecondary), s.SingleLine(true))

										ui.Box().Key("agent-model-wrap-" + string(prov)).Style(s.NoShrink(true)).Children(func() {
											trigAttrs := []s.Attr{
												s.MinWidth(196),
												s.MaxWidth(264),
												s.Height(28),
												s.Padding(0, 10),
												s.Radius(8),
												s.Background(tok.ControlBg),
												s.BorderWidth(0.5),
												s.Justify(s.SpaceBetween),
												s.Align(s.Center),
												s.Gap(8),
												s.Cursor(s.CursorPointer),
												components.HoverTransition,
											}
											if pickerOpen {
												trigAttrs = append(trigAttrs, s.BorderColor(pal.BorderStrong))
											} else {
												trigAttrs = append(trigAttrs, s.BorderColor(tok.GroupRim), s.Hover(s.Background(pal.SurfaceHover)))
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
												ui.Icon(icons.chevronD).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted))
											})
										})
									})
								})

								// Quota tracking toggle (right-aligned) & compact 2-column meter grid.
								a.renderAgentQuota(pal, m, true)

								// Optional collapsible update logs / error banner.
								ui.Dynamic(func() {
									_ = a.sig.settingsRev.Get()
									if !a.CLIStatus[agent.Provider(prov)].InWSL() {
										a.renderSettingsAgentUpdateLogs(pal, prov, a.AgentUpdates[prov])
									}
								})
							})
						}
					})
				}

				if len(availableModels) > 0 {
					ui.Column().Key("agents-available-sec").Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						renderSectionTitle(a.t("settings.agents.groupAvailable"), len(availableModels), 4)
						ui.Column().Style(
							s.Width(s.Fill),
							s.Radius(12),
							s.Background(tok.GroupBg),
							s.BorderWidth(0.5),
							s.BorderColor(tok.GroupRim),
							s.Overflow(s.Clip),
						).Children(func() {
							for idx, item := range availableModels {
								m := item
								prov := m.Provider
								if idx > 0 {
									ui.Box().Style(s.Width(s.Fill), s.Padding(0, 16)).Children(func() {
										ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(pal.BorderSubtle))
									})
								}
								ui.Column().Key("agent-row-"+string(prov)).Style(
									s.Width(s.Fill),
									s.Padding(11, 16),
									s.Gap(0),
								).Children(func() {
									ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
										renderAgentIdentity(m, false)
										renderAgentActions(m)
									})
									a.renderAgentQuota(pal, m, false)
									ui.Dynamic(func() {
										_ = a.sig.settingsRev.Get()
										if !a.CLIStatus[agent.Provider(prov)].InWSL() {
											a.renderSettingsAgentUpdateLogs(pal, prov, a.AgentUpdates[prov])
										}
									})
								})
							}
						})
					})
				}
			})
		})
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
		components.Spinner(11, pal.TextMuted)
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
		components.Spinner(11, pal.TextSecondary)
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
				s.Height(26),
				s.Padding(0, 10),
				s.Radius(7),
				s.Background(pal.PrimaryBg),
				s.TextColor(pal.PrimaryText),
				s.Gap(4),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.PrimaryBg.Alpha(0.88))),
				components.HoverTransition,
				components.PressScale(0.97),
			).
			OnClick(func() {
				a.UpdateAgent(prov)
			})
		updBtn.Children(func() {
			ui.Icon(icons.arrowDown).Style(s.FontSize(11), s.TextColor(pal.PrimaryText))
			ui.Text(a.t("settings.agents.updateNow")).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.PrimaryText), s.SingleLine(true))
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
		components.Spinner(11, pal.TextSecondary)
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
			components.CopyIconButton(pal, "agent-inst-copy-"+string(prov),
				a.tf("settings.agents.copyInstallCmdLabel", map[string]any{"agent": m.Name}),
				icons.copyIcon, icons.check, a.isCopied(copyKey)).
				OnClick(func() {
					c.WriteClipboard(installCmd)
					a.markCopied(copyKey)
					c.Toast(a.t("toast.installCmdCopied"))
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
		tok := components.MesoSettingsTokens()
		instBtn := ui.ButtonBase().Key("agent-inst-run-"+string(prov)).
			Label(a.tf("settings.agents.installAgentLabel", map[string]any{"agent": m.Name})).
			Style(
				s.Height(26),
				s.Padding(0, 10),
				s.Radius(7),
				s.Background(tok.ControlBg),
				s.BorderWidth(0.5),
				s.BorderColor(tok.GroupRim),
				s.Gap(4),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.HoverTransition,
				components.PressScale(0.97),
			).
			OnClick(func() {
				a.InstallAgent(prov)
			})
		instBtn.Children(func() {
			ui.Icon(icons.arrowDown).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			ui.Text(a.t("settings.agents.installNow")).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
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
	ui.Box().Key("agent-upd-inset-wrap-"+string(prov)).Style(s.Width(s.Fill), s.Padding(10, 0, 0, 0)).Children(func() {
		components.Inset(pal).Key("agent-upd-inset-"+string(prov)).Style(s.Width(s.Fill), s.Padding(8, 10)).Children(func() {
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

package mycodeui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderPluginConfigFormBody(pal components.Palette, st *pluginCenterState, pl plugin.InstalledPlugin) {
	if len(pl.Manifest.ConfigSchema) == 0 {
		return
	}
	if st.configDrafts[pl.ID] == nil {
		st.configDrafts[pl.ID] = make(map[string]*ui.Signal[string])
	}
	if st.configBools[pl.ID] == nil {
		st.configBools[pl.ID] = make(map[string]*ui.Signal[bool])
	}
	if pl.ID == pluginhost.UniversalPluginID {
		ui.Dynamic(func() { a.renderConfigInputs(pal, st, pl) })
		return
	}
	a.renderConfigInputs(pal, st, pl)
}

func (a *App) renderConfigInputs(pal components.Palette, st *pluginCenterState, pl plugin.InstalledPlugin) {
	forUniversal := pl.ID == pluginhost.UniversalPluginID
	fields := pl.Manifest.ConfigSchema
	visible := fields
	if forUniversal {
		fields, visible = a.universalServiceFields(pal, st, pl)
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		for _, field := range visible {
			f := field
			lbl := f.Label.Resolve(a.lang(), f.Key)
			sub := f.Description.Resolve(a.lang(), "")
			if strings.EqualFold(f.Type, "bool") {
				sig, ok := st.configBools[pl.ID][f.Key]
				if !ok {
					initVal := false
					if v, exists := pl.ConfigPlain[f.Key]; exists {
						if b, ok := v.(bool); ok {
							initVal = b
						}
					} else if b, ok := f.DefaultVal.(bool); ok {
						initVal = b
					}
					sig = ui.NewSignal(initVal)
					st.configBools[pl.ID][f.Key] = sig
				}
				ui.Row().Key("pcfg-b-"+pl.ID+"-"+f.Key).Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(lbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
						if sub != "" {
							ui.Text(sub).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
						}
					})
					components.Switch(pal, "pcfg-sw-"+pl.ID+"-"+f.Key, sig, lbl)
				})
			} else {
				sig, ok := st.configDrafts[pl.ID][f.Key]
				if !ok {
					initVal := ""
					if v, exists := pl.ConfigPlain[f.Key]; exists && v != nil {
						initVal = fmt.Sprint(v)
					} else if f.DefaultVal != nil {
						initVal = fmt.Sprint(f.DefaultVal)
					}
					sig = ui.NewSignal(initVal)
					st.configDrafts[pl.ID][f.Key] = sig
				}
				ui.Column().Key("pcfg-s-"+pl.ID+"-"+f.Key).Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text(lbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
						if f.Secret {
							components.Badge(pal.SurfaceHover, pal.TextMuted, "AES-256-GCM")
						}
					})
					if sub != "" {
						ui.Text(sub).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
					}
					if strings.EqualFold(f.Type, "select") && len(f.Options) > 0 {
						tok := components.MesoSettingsTokens()
						ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Padding(2, 0)).Children(func() {
							for _, rawOpt := range f.Options {
								opt := rawOpt
								optBtn := ui.ButtonBase().
									Key("pcfg-opt-"+pl.ID+"-"+f.Key+"-"+opt).
									Label(opt).
									Style(
										s.Padding(4, 10),
										s.Radius(7),
										s.BorderWidth(1),
										s.Cursor(s.CursorPointer),
										s.BorderColor(func() s.Color {
											if sig.Get() == opt {
												return pal.Link
											}
											return pal.Border
										}),
										s.Background(func() s.Color {
											if sig.Get() == opt {
												return tok.AccentTint
											}
											return pal.Background
										}),
										s.TextColor(func() s.Color {
											if sig.Get() == opt {
												return pal.Link
											}
											return pal.TextSecondary
										}),
										s.Hover(s.Background(pal.SurfaceHover)),
										components.PressScale(0.985),
										components.HoverTransition,
									).OnClick(func() {
									sig.Set(opt)
								})
								optBtn.Children(func() {
									ui.Text(opt).Style(
										s.FontSize(12),
										s.FontWeight(components.WeightMedium),
										s.SingleLine(true),
									)
								})
							}
						})
					} else {
						placeholder := f.Key
						if forUniversal {
							placeholder = lbl
							switch {
							case strings.HasPrefix(f.Key, "base_url"):
								placeholder = "https://api.example.com/v1"
							case f.Secret:
								placeholder = "sk-…"
							case strings.HasPrefix(f.Key, "models"):
								placeholder = "model-a, model-b"
							}
						}
						in := components.ImmersiveTextField(pal, "pcfg-in-"+pl.ID+"-"+f.Key, sig, placeholder)
						if f.Secret {
							in.Password(true)
						}
					}
				})
			}
		}
		ui.Row().Style(s.Width(s.Fill), s.Padding(4, 0, 2, 0), s.Justify(s.End)).Children(func() {
			components.PrimaryButton(pal, a.t("plugins.saveConfig"), icons.check).
				Key("pcfg-save-" + pl.ID).
				OnClick(func() {
					nextCfg := make(map[string]any, len(fields))
					if forUniversal {
						for k, v := range pl.ConfigPlain {
							nextCfg[k] = v
						}
					}
					for _, f := range fields {
						if strings.EqualFold(f.Type, "bool") {
							if sig := st.configBools[pl.ID][f.Key]; sig != nil {
								nextCfg[f.Key] = sig.Peek()
							}
						} else if sig := st.configDrafts[pl.ID][f.Key]; sig != nil {
							raw := sig.Peek()
							if strings.EqualFold(f.Type, "int") {
								if num, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
									nextCfg[f.Key] = num
								} else {
									nextCfg[f.Key] = raw
								}
							} else if strings.EqualFold(f.Type, "number") {
								if num, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil {
									nextCfg[f.Key] = num
								} else {
									nextCfg[f.Key] = raw
								}
							} else {
								nextCfg[f.Key] = raw
							}
						}
					}
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					mgr := a.Plugins
					save := func() error {
						defer cancel()
						return mgr.UpdateConfig(ctx, pl.ID, nextCfg)
					}
					finish := func(err error) {
						if err != nil {
							if forUniversal && errors.Is(err, plugin.ErrInvalidInput) {
								a.toast(a.t("universal.invalidURL"))
							} else if pl.ID == mobileSyncPluginID && errors.Is(err, plugin.ErrInvalidInput) {
								a.toast(a.t("settings.mypush.invalid"))
							} else {
								a.toast(err.Error())
							}
							return
						}
						for _, f := range fields {
							if sig := st.configDrafts[pl.ID][f.Key]; (forUniversal || pl.ID == mobileSyncPluginID) && f.Secret && sig != nil && sig.Peek() == nextCfg[f.Key] {
								sig.Set("")
							}
						}
						if forUniversal {
							a.reloadUniversalModels()
						} else {
							a.toast(a.t("plugins.configSaved"))
						}
						a.RefreshPluginUI()
					}
					if (forUniversal || pl.ID == mobileSyncPluginID) && a.Win != nil {
						go func() { err := save(); a.runOnUI(func() { finish(err) }) }()
					} else {
						finish(save())
					}
				})
		})
	})
}

// renderPluginModals mounts the three immutable ProtectedSurfaceIDs host dialogs:
// - security:plugin_permission_review
// - security:plugin_uninstall_confirm
// - security:plugin_rollback_confirm
func (a *App) renderPluginModals(pal components.Palette) {
	st := a.ensurePluginCenterState()

	// 0. Unified Install Plugin Modal (Online GitHub/URL + Local .mcpkg)
	a.renderPluginInstallModal(pal)

	// 1. Permission Review Modal (security:plugin_permission_review)
	components.Modal(pal, st.permModalOpen, 500, a.t("plugins.permReviewTitle"), func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			if st.permEntry == nil {
				return
			}
			entry := *st.permEntry
			name := entry.Manifest.Name.Resolve(a.lang(), entry.Manifest.ID)
			isRemote := entry.Source == "github" || entry.Source == "remote_url"
			ui.Column().Key("security:plugin_permission_review").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				ui.Text(a.tf("plugins.permReviewDesc", map[string]any{"name": name, "version": entry.Manifest.Version})).
					Style(s.FontSize(13), s.TextColor(pal.TextSecondary))

				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
					components.Badge(pal.SurfaceMuted, pal.TextMuted, string(entry.Manifest.Runtime))
					if entry.Source != "" {
						components.Badge(pal.SurfaceHover, pal.TextSecondary, a.pluginSourceLabel(entry.Source))
					}
					if st.permIsUpgrade && entry.InstalledVer != "" {
						components.Badge(pal.SurfaceHover, pal.Link, fmt.Sprintf("v%s → v%s", entry.InstalledVer, entry.Manifest.Version))
					}
					if entry.Verified {
						components.Badge(pal.SuccessBg, pal.Success, a.t("plugins.verified"))
					} else {
						components.Badge(pal.WarningBg, pal.Warning, a.t("plugins.unsigned"))
					}
				})

				if entry.SourceURL != "" || entry.ArchiveSHA256 != "" {
					components.Inset(pal).Key("perm-review-origin").Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(5)).Children(func() {
						if entry.SourceURL != "" {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
								ui.Text(a.t("plugins.fieldSourceURL")).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.NoShrink(true))
								ui.Text(entry.SourceURL).Selectable().Style(
									s.Font(pal.EffectiveMonoFont()),
									s.FontSize(11),
									s.TextColor(pal.TextSecondary),
									s.SingleLine(true),
									s.MinWidth(0),
								)
							})
						}
						if entry.ArchiveSHA256 != "" {
							shortSHA := entry.ArchiveSHA256
							if len(shortSHA) > 16 {
								shortSHA = shortSHA[:16] + "…"
							}
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
								ui.Text("SHA-256").Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.NoShrink(true))
								ui.Text(shortSHA).Selectable().Style(
									s.Font(pal.EffectiveMonoFont()),
									s.FontSize(11),
									s.TextColor(pal.TextSecondary),
									s.SingleLine(true),
								)
							})
						}
					})
				}

				if !entry.Verified {
					warnMsg := a.t("plugins.permUnsignedWarn")
					if isRemote {
						warnMsg = a.t("plugins.permRemoteUnsignedWarn")
					}
					components.Inset(pal).Style(s.Background(pal.WarningBg), s.Padding(8, 10)).Children(func() {
						ui.Text(warnMsg).Style(s.FontSize(12), s.LineHeight(1.45), s.TextColor(pal.Warning))
					})
				}

				newPermCount := 0
				if st.permIsUpgrade {
					for _, perm := range entry.Manifest.Permissions {
						if !st.permPrevGranted[perm] {
							newPermCount++
						}
					}
				}
				tp := mesoPluginTilePalette()
				if st.permIsUpgrade && newPermCount > 0 {
					components.Inset(pal).Key("perm-upgrade-new-hint").Style(s.Background(tp.blueBg), s.Padding(8, 10)).Children(func() {
						ui.Text(a.tf("plugins.permUpgradeNewHint", map[string]any{"count": newPermCount})).
							Style(s.FontSize(12), s.LineHeight(1.45), s.TextColor(tp.blueFg))
					})
				}

				components.Inset(pal).Style(s.Padding(10, 12), s.Gap(6)).Children(func() {
					if len(entry.Manifest.Permissions) == 0 {
						ui.Text(a.t("plugins.permNone")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					} else {
						for _, perm := range entry.Manifest.Permissions {
							pm := perm
							checked := st.permGranted[pm]
							isNewPerm := st.permIsUpgrade && !st.permPrevGranted[pm]
							swSig := ui.NewSignal(checked)
							ui.Row().Key("perm-req-"+string(pm)).Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
								ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
									ui.Text(string(pm)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(12), s.TextColor(pal.Text), s.SingleLine(true))
									if isNewPerm {
										components.Badge(tp.blueBg, tp.blueFg, a.t("plugins.permNewBadge"))
									}
									if plugin.IsHighRiskPermission(pm) {
										components.Badge(pal.WarningBg, pal.Warning, a.t("plugins.devGuideHighRisk"))
									}
								})
								components.Switch(pal, "perm-sw-"+string(pm), swSig, string(pm), func(next bool) {
									st.permGranted[pm] = next
								})
							})
						}
					}
				})

				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
					components.GhostButton(pal, a.t("rename.cancel"), nil, pal.TextSecondary, false).
						Key("perm-review-cancel").
						OnClick(func() {
							if st.permStagedPath != "" && a.Plugins != nil {
								a.Plugins.CleanupStagedArchive(st.permStagedPath)
								st.permStagedPath = ""
							}
							st.permModalOpen.Set(false)
							st.permEntry = nil
							a.markOverlays()
						})
					approveLbl := a.t("plugins.approveInstall")
					if st.permIsUpgrade {
						approveLbl = a.t("plugins.approveUpgrade")
					}
					components.PrimaryButton(pal, approveLbl, icons.check).
						Key("perm-review-approve").
						OnClick(func() {
							a.confirmInstallReviewedPlugin()
						})
				})
			})
		})
	})

	// 2. Uninstall Confirmation Modal (security:plugin_uninstall_confirm)
	components.Modal(pal, st.uninstallOpen, 440, a.t("plugins.uninstallTitle"), func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			if st.uninstallTarget == nil {
				return
			}
			pl := *st.uninstallTarget
			name := pl.Manifest.Name.Resolve(a.lang(), pl.ID)
			ui.Column().Key("security:plugin_uninstall_confirm").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				ui.Text(a.tf("plugins.uninstallDesc", map[string]any{"name": name})).Style(s.FontSize(13), s.TextColor(pal.TextSecondary))
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					ui.Text(a.t("plugins.purgeKV")).Style(s.FontSize(12), s.TextColor(pal.Text))
					components.Switch(pal, "plugin-purge-kv-sw", st.uninstallPurgeKV, a.t("plugins.purgeKV"))
				})
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
					components.GhostButton(pal, a.t("rename.cancel"), nil, pal.TextSecondary, false).
						Key("plugin-uninstall-cancel").
						OnClick(func() {
							st.uninstallOpen.Set(false)
							st.uninstallTarget = nil
							a.markOverlays()
						})
					components.PrimaryButton(pal, a.t("plugins.uninstall"), icons.trash).
						Key("plugin-uninstall-confirm").
						OnClick(func() {
							purge := st.uninstallPurgeKV.Peek()
							st.uninstallOpen.Set(false)
							st.uninstallTarget = nil
							ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
							err := a.Plugins.Uninstall(ctx, pl.ID, purge)
							cancel()
							if err != nil {
								a.toast(err.Error())
							} else {
								a.toast(a.tf("plugins.uninstalledToast", map[string]any{"name": name}))
								if st.detailModeSig.Peek() == "installed:"+pl.ID {
									a.closePluginDetail()
								}
							}
							a.RefreshPluginUI()
						})
				})
			})
		})
	})

	// 3. Rollback Confirmation Modal (security:plugin_rollback_confirm)
	components.Modal(pal, st.rollbackOpen, 440, a.t("plugins.rollbackTitle"), func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			if st.rollbackTarget == nil {
				return
			}
			pl := *st.rollbackTarget
			name := pl.Manifest.Name.Resolve(a.lang(), pl.ID)
			ui.Column().Key("security:plugin_rollback_confirm").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				ui.Text(a.tf("plugins.rollbackDesc", map[string]any{
					"name":     name,
					"current":  pl.CurrentVersion,
					"previous": pl.PreviousVersion,
				})).Style(s.FontSize(13), s.TextColor(pal.TextSecondary))
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
					components.GhostButton(pal, a.t("rename.cancel"), nil, pal.TextSecondary, false).
						Key("plugin-rollback-cancel").
						OnClick(func() {
							st.rollbackOpen.Set(false)
							st.rollbackTarget = nil
							a.markOverlays()
						})
					components.PrimaryButton(pal, a.t("plugins.rollback"), icons.refresh).
						Key("plugin-rollback-confirm").
						OnClick(func() {
							st.rollbackOpen.Set(false)
							st.rollbackTarget = nil
							ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
							rolled, err := a.Plugins.Rollback(ctx, pl.ID)
							cancel()
							if err != nil {
								a.toast(err.Error())
							} else {
								a.toast(a.tf("plugins.rolledBackToast", map[string]any{"name": name, "version": rolled.CurrentVersion}))
							}
							a.RefreshPluginUI()
						})
				})
			})
		})
	})
}

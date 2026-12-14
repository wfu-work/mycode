package mycodeui

import (
	"fmt"
	"strings"

	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderSettingsShortcuts(pal components.Palette, q string) bool {
	mac := isMacOSKeys()

	type renderedGroup struct {
		cat   shortcutCategoryDef
		items []shortcutSpec
	}
	collectGroups := func() []renderedGroup {
		if a.customizedShortcutCount() == 0 && a.shortcutModifiedOnly {
			a.shortcutModifiedOnly = false
		}
		activeCatID := ""
		if q == "" && a.shortcutCatFilter > 0 && a.shortcutCatFilter <= len(shortcutCategories) {
			activeCatID = shortcutCategories[a.shortcutCatFilter-1].ID
		}
		var groups []renderedGroup
		for _, cat := range shortcutCategories {
			if activeCatID != "" && cat.ID != activeCatID {
				continue
			}
			var matched []shortcutSpec
			for _, sp := range shortcutCatalog {
				if sp.Category != cat.ID {
					continue
				}
				if q == "" && a.shortcutModifiedOnly && !a.isShortcutCustomized(sp.ID) {
					continue
				}
				if q != "" {
					title := a.t(sp.TitleKey)
					desc := a.t(sp.DescKey)
					catName := a.t(cat.TitleKey)
					disp := ""
					if sp.Customizable {
						disp = shortcutDisplayString(a.effectiveShortcut(sp.ID), mac)
					} else {
						disp = strings.Join(sp.BuiltinKeycaps, " ")
					}
					fields := make([]string, 0, 5+len(sp.Keywords))
					fields = append(fields, title, desc, catName, disp, a.t("settings.nav.shortcuts"), "shortcut", "hotkey", "keybinding", "快捷键")
					fields = append(fields, sp.Keywords...)
					if !matchesQuery(q, fields...) {
						continue
					}
				}
				matched = append(matched, sp)
			}
			if len(matched) > 0 {
				groups = append(groups, renderedGroup{cat: cat, items: matched})
			}
		}
		return groups
	}

	if q != "" && len(collectGroups()) == 0 {
		return false
	}

	tok := components.MesoSettingsTokens()
	catSig := ui.NewSignal(a.shortcutCatFilter)
	ui.Effect(func() {
		_ = a.sig.settingsRev.Get()
		_ = a.sig.shortcutsRev.Get()
		if catSig.Peek() != a.shortcutCatFilter {
			catSig.Set(a.shortcutCatFilter)
		}
	})

	ui.Column().Key("sec-shortcuts").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.shortcuts"), a.t("settings.shortcuts.subtitle"))

		if q == "" {
			// Category filter strip (kept mounted so Magic Move glides smoothly)
			// + reactive Modified-only toggle & Reset All actions.
			ui.Row().Key("sc-toolbar").Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(10),
			).Children(func() {
				catLabels := make([]string, 0, len(shortcutCategories)+1)
				catLabels = append(catLabels, a.t("settings.shortcuts.tabAll"))
				for _, cat := range shortcutCategories {
					catLabels = append(catLabels, a.t(cat.TabKey))
				}
				components.SegmentedOnChange(pal, catSig, false, func(v int) {
					if a.shortcutCatFilter != v {
						a.shortcutCatFilter = v
						a.markSettings()
					}
				}, catLabels...)

				ui.Dynamic(func() {
					_ = a.sig.settingsRev.Get()
					_ = a.sig.shortcutsRev.Get()
					customCount := a.customizedShortcutCount()
					if customCount == 0 && a.shortcutModifiedOnly {
						a.shortcutModifiedOnly = false
					}
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						if customCount > 0 {
							modBg := tok.ControlBg
							modFg := pal.TextSecondary
							if a.shortcutModifiedOnly {
								modBg = tok.AccentTint
								modFg = pal.Link
							}
							modBtn := ui.ButtonBase().Key("sc-filter-modified").
								Label(a.t("settings.shortcuts.filterModified")).
								Style(
									s.Height(28),
									s.Padding(0, 10),
									s.Radius(8),
									s.Align(s.Center),
									s.Justify(s.Center),
									s.Background(modBg),
									s.Cursor(s.CursorPointer),
									s.Hover(s.Background(pal.SurfaceActive)),
									components.PressScale(0.97),
									components.HoverTransition,
								).OnClick(func() {
								a.shortcutModifiedOnly = !a.shortcutModifiedOnly
								a.markSettings()
							})
							modBtn.Children(func() {
								ui.Text(fmt.Sprintf("%s (%d)", a.t("settings.shortcuts.filterModified"), customCount)).Style(
									s.FontSize(12),
									s.FontWeight(components.WeightMedium),
									s.TextColor(modFg),
									s.SingleLine(true),
								)
							})

							components.SecondaryButton(pal, a.t("settings.shortcuts.resetAll"), icons.refresh).
								Key("sc-reset-all").
								OnClick(func() {
									a.ResetAllShortcuts()
								})
						}
					})
				})
			})
		}

		// 3-5. Reactive recording banner, conflict banner, and categorized shortcut groups.
		ui.Dynamic(func() {
			_ = a.sig.settingsRev.Get()
			_ = a.sig.shortcutsRev.Get()
			groups := collectGroups()
			ui.Column().Key("sc-dynamic-body").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				// 3. Active recording guidance banner (with Clear/Cancel controls).
				if a.shortcutRecordingID != "" {
					if recSpec := shortcutSpecByID(a.shortcutRecordingID); recSpec != nil {
						sub := a.t("settings.shortcuts.recordingHint")
						subCol := pal.TextSecondary
						if a.shortcutRecordError != "" {
							sub = a.shortcutRecordError
							subCol = pal.Warning
						}
						components.NoticeBanner(pal, "sc-recording-banner", components.NoticeInfo, nil,
							a.tf("settings.shortcuts.recordingPrompt", map[string]any{"action": a.t(recSpec.TitleKey)}),
							sub, subCol,
							func() {
								components.GhostButton(pal, a.t("settings.shortcuts.unbind"), nil, pal.Danger, false).
									Key("sc-recording-unbind").
									OnClick(func() {
										a.UnbindShortcut(recSpec.ID)
									})
								components.SecondaryButton(pal, a.t("rename.cancel"), nil).
									Key("sc-recording-cancel").
									OnClick(func() {
										a.cancelRecordingShortcut()
									})
							},
						)
					}
				}

				// 4. Conflict resolution banner when a newly recorded chord collides.
				if cf := a.shortcutConflict; cf != nil {
					targetSpec := shortcutSpecByID(cf.TargetID)
					conflictSpec := shortcutSpecByID(cf.ConflictID)
					if targetSpec != nil && conflictSpec != nil {
						components.NoticeBanner(pal, "sc-conflict-banner", components.NoticeWarning, icons.alertCircle,
							a.tf("settings.shortcuts.conflictTitle", map[string]any{
								"shortcut": shortcutDisplayString(cf.Chord, mac),
								"existing": a.t(conflictSpec.TitleKey),
							}),
							a.tf("settings.shortcuts.conflictDesc", map[string]any{
								"target":   a.t(targetSpec.TitleKey),
								"existing": a.t(conflictSpec.TitleKey),
							}),
							pal.TextSecondary,
							func() {
								components.SecondaryButton(pal, a.t("rename.cancel"), nil).
									Key("sc-conflict-cancel").
									OnClick(func() {
										a.cancelRecordingShortcut()
									})
								components.PrimaryButton(pal, a.t("settings.shortcuts.conflictReplace"), nil).
									Key("sc-conflict-replace").
									OnClick(func() {
										a.ForceSetShortcutBinding(cf.TargetID, cf.Chord)
									})
							},
						)
					}
				}

				// 5. Categorized shortcut groups.
				for _, grp := range groups {
					g := grp
					components.GroupedSection(pal, "set-grp-sc-"+g.cat.ID, a.t(g.cat.TitleKey), "", func() {
						for idx, item := range g.items {
							sp := item
							a.renderShortcutRow(pal, tok, sp, idx > 0, mac)
						}
					})
				}
			})
		})

		// 6. Quiet footer tip when viewing the Shortcuts page directly.
		if q == "" {
			ui.Row().Key("sc-footer-tip").Style(
				s.Width(s.Fill),
				s.Padding(2, 4),
				s.Align(s.Center),
				s.Gap(6),
			).Children(func() {
				ui.Icon(icons.info).Style(s.FontSize(13), s.TextColor(pal.TextMuted), s.NoShrink(true))
				ui.Text(a.t("settings.shortcuts.footerTip")).Style(
					s.FontSize(11.5),
					s.TextColor(pal.TextMuted),
				)
			})
		}
	})
	return true
}

func (a *App) renderShortcutRow(pal components.Palette, tok components.SettingsTokens, sp shortcutSpec, dividerAbove, mac bool) {
	if dividerAbove {
		ui.Box().Style(
			s.Width(s.Fill),
			s.Height(1),
			s.Background(pal.BorderSubtle),
			s.NoShrink(true),
		)
	}
	title := a.t(sp.TitleKey)
	desc := a.t(sp.DescKey)
	isModified := sp.Customizable && a.isShortcutCustomized(sp.ID)
	isRecording := sp.Customizable && a.shortcutRecordingID == sp.ID

	ui.Row().Key("sc-row-"+sp.ID).Style(
		s.Width(s.Fill),
		s.Padding(9, 0),
		s.Gap(16),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
	).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(title).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				if isModified {
					components.Badge(tok.AccentTint, pal.Link, a.t("settings.shortcuts.badgeModified"))
				} else if !sp.Customizable {
					components.Badge(tok.ControlBg, pal.TextMuted, a.t("settings.shortcuts.badgeBuiltin"))
				}
			})
			if desc != "" {
				ui.Text(desc).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted))
			}
		})

		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
			if !sp.Customizable {
				caps := sp.BuiltinKeycaps
				if mac && len(sp.BuiltinMacCaps) > 0 {
					caps = sp.BuiltinMacCaps
				}
				components.KeycapRow(pal, caps, false, true)
				return
			}

			if isRecording {
				recBox := ui.Box().Key("sc-rec-"+sp.ID).
					Label(a.t("settings.shortcuts.recordingInput")).
					Focusable().
					AutoFocus().
					OnKey(a.handleShortcutRecordKey).
					Style(
						s.Height(28),
						s.MinWidth(132),
						s.Padding(0, 10),
						s.Radius(8),
						s.Background(tok.AccentTint),
						s.BorderWidth(1.5),
						s.BorderColor(pal.Link),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
					)
				recBox.Children(func() {
					ui.Text(a.t("settings.shortcuts.recordingInput")).Style(
						s.FontSize(12),
						s.FontWeight(components.WeightMedium),
						s.TextColor(pal.Link),
						s.SingleLine(true),
					)
				})
				return
			}

			chord := a.effectiveShortcut(sp.ID)
			caps := shortcutKeycaps(chord, mac)
			btn := ui.ButtonBase().Key("sc-bind-"+sp.ID).
				Label(a.tf("settings.shortcuts.editAria", map[string]any{"action": title})).
				Tooltip(a.t("settings.shortcuts.clickToRebind")).
				Style(
					s.Height(28),
					s.Padding(0, 8),
					s.Radius(8),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Background(s.Transparent),
					s.BorderWidth(1),
					s.BorderColor(s.Transparent),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(tok.ControlBg), s.BorderColor(pal.Border)),
					components.PressScale(0.97),
					components.HoverTransition,
				).OnClick(func() {
				a.startRecordingShortcut(sp.ID)
			})
			btn.Children(func() {
				if len(caps) == 0 {
					ui.Text(a.t("settings.shortcuts.unbound")).Style(
						s.FontSize(11.5),
						s.FontWeight(components.WeightMedium),
						s.TextColor(pal.TextMuted),
						s.SingleLine(true),
					)
				} else {
					components.KeycapRow(pal, caps, isModified, false)
				}
			})

			if isModified {
				components.IconButton(pal, a.tf("settings.shortcuts.resetOne", map[string]any{"action": title}), icons.refresh, false).
					Key("sc-reset-" + sp.ID).
					Tooltip(a.t("settings.shortcuts.resetTooltip")).
					OnClick(func() {
						a.ResetShortcut(sp.ID)
					})
			}
		})
	})
}

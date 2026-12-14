package mycodeui

import (
	"fmt"

	"mycode/internal/components"
	"mycode/internal/config"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderSettingsAppearance(pal components.Palette, q string) bool {
	themeTitle, themeDesc := a.t("settings.appearance.theme"), a.t("settings.appearance.themeDesc")
	floatingTitle, floatingDesc := a.t("settings.appearance.floatingCanvas"), a.t("settings.appearance.floatingCanvasDesc")
	densTitle, densDesc := a.t("settings.appearance.density"), a.t("settings.appearance.densityDesc")
	diffTitle, diffDesc := a.t("settings.appearance.diffLayout"), a.t("settings.appearance.diffLayoutDesc")
	motionTitle, motionDesc := a.t("settings.appearance.motion"), a.t("settings.appearance.motionDesc")
	sizeTitle, sizeDesc := a.t("settings.appearance.fontSize"), a.t("settings.appearance.fontSizeDesc")
	uiFontTitle, uiFontDesc := a.t("settings.appearance.uiFont"), a.t("settings.appearance.uiFontDesc")
	monoFontTitle, monoFontDesc := a.t("settings.appearance.monoFont"), a.t("settings.appearance.monoFontDesc")

	showTheme := matchesQuery(q, themeTitle, themeDesc, "light", "dark", "system")
	showFloating := matchesQuery(q, floatingTitle, floatingDesc, "floating", "card", "topbar", "header", "gutter", "margin", "layout", "悬浮", "卡片", "状态栏", "顶部", "间距")
	showDens := matchesQuery(q, densTitle, densDesc, "compact", "comfortable")
	showDiff := matchesQuery(q, diffTitle, diffDesc, "unified", "split", "diff")
	showMotion := matchesQuery(q, motionTitle, motionDesc, "motion", "animation", "reduce", "spring", "transition", "动效", "动画", "过渡", "减弱")
	showSize := matchesQuery(q, sizeTitle, sizeDesc, "font", "size", "zoom", "scale", "typography", "字号", "字体", "大小")
	showUIFont := matchesQuery(q, uiFontTitle, uiFontDesc, a.UIFont, "font", "family", "typeface", "interface", "sans", "字体")
	showMonoFont := matchesQuery(q, monoFontTitle, monoFontDesc, a.MonoFont, "font", "code", "mono", "monospace", "terminal", "代码", "等宽", "字体")
	if !showTheme && !showFloating && !showDens && !showDiff && !showMotion && !showSize && !showUIFont && !showMonoFont {
		return false
	}

	ui.Column().Key("sec-appearance").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.appearance"), a.t("settings.appearance.subtitle"))

		if showTheme {
			components.GroupedSection(pal, "set-grp-app-theme", "", "", func() {
				ui.Dynamic(func() {
					_ = a.sig.themeMode.Get()
					_ = a.sig.settingsRev.Get()
					a.renderAppearanceThemeCards(pal)
				})
			})
		}

		if showFloating || showDens || showDiff || showMotion {
			components.GroupedSettings(pal, "set-grp-app-layout", a.t("settings.appearance.groupLayout"), "", func(g *components.SettingGroup) {
				if showFloating {
					g.SwitchRowSignal("set-floating-canvas", floatingTitle, floatingDesc, a.sig.floatingCanvas, func(next bool) {
						a.FloatingCanvas = next
						a.sig.floatingCanvas.Set(next)
						a.savePreferences()
						a.markScreen()
						a.markTabs()
						a.markRightPanel()
					})
				}

				if showDens {
					densIdx := 0
					if a.CompactDensity {
						densIdx = 1
					}
					g.SegmentedRow(densTitle, densDesc, densIdx, func(idx int) {
						next := idx == 1
						a.CompactDensity = next
						a.sig.compactDensity.Set(next)
						a.savePreferences()
					}, a.t("settings.appearance.comfortable"), a.t("settings.appearance.compact"))
				}

				if showDiff {
					g.SegmentedRow(diffTitle, diffDesc, a.DiffLayout, func(idx int) {
						a.DiffLayout = idx
						a.sig.diffLayout.Set(idx)
						a.savePreferences()
					}, a.t("diff.unified"), a.t("diff.split"))
				}

				if showMotion {
					g.SegmentedRow(motionTitle, motionDesc, config.NormalizeMotionMode(a.MotionMode), func(idx int) {
						next := config.NormalizeMotionMode(idx)
						a.MotionMode = next
						a.sig.motionMode.Set(next)
						a.savePreferences()
					}, a.t("settings.appearance.motionSystem"), a.t("settings.appearance.motionFull"), a.t("settings.appearance.motionReduced"))
				}
			})
		}

		if showSize || showUIFont || showMonoFont {
			components.GroupedSettings(pal, "set-grp-app-typo", a.t("settings.appearance.groupTypography"), "", func(g *components.SettingGroup) {
				if showSize {
					g.Row(sizeTitle, sizeDesc, func() {
						ui.Dynamic(func() {
							_ = a.sig.fontSize.Get()
							curSize := a.EffectiveFontSize()
							ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
								if curSize != config.DefaultFontSize {
									components.GhostButton(pal, a.t("settings.appearance.fontSizeReset"), nil, pal.TextMuted, false).
										Key("set-font-size-reset").
										OnClick(func() { a.ResetFontSize() })
								}
								components.NumericStepper(
									pal, "set-font-size", fmt.Sprintf("%d px", curSize),
									a.t("settings.appearance.fontSizeDecrease"), a.t("settings.appearance.fontSizeIncrease"),
									icons.minus, icons.plus,
									curSize > config.MinFontSize, curSize < config.MaxFontSize,
									func() { a.AdjustFontSize(-1) }, func() { a.AdjustFontSize(1) },
								)
							})
						})
					})
				}

				if showUIFont {
					g.Row(uiFontTitle, uiFontDesc, func() {
						ui.Dynamic(func() {
							_ = a.sig.uiFont.Get()
							_ = a.sig.overlayRev.Get()
							curLabel := firstNonEmptyStr(a.UIFont, a.t("settings.appearance.fontDefault"))
							open := a.FontPicker.Open && !a.FontPicker.MonospacedOnly
							renderImmersiveDropdownTrigger(pal, "set-ui-font-trig", uiFontTitle+" "+curLabel, curLabel, a.EffectiveUIFont(), 210, 270, open, func(bounds ui.Rect) {
								a.openFontPicker(false, bounds)
							})
						})
					})
				}

				if showMonoFont {
					g.Row(monoFontTitle, monoFontDesc, func() {
						ui.Dynamic(func() {
							_ = a.sig.monoFont.Get()
							_ = a.sig.overlayRev.Get()
							curLabel := firstNonEmptyStr(a.MonoFont, a.t("settings.appearance.fontDefault"))
							open := a.FontPicker.Open && a.FontPicker.MonospacedOnly
							renderImmersiveDropdownTrigger(pal, "set-mono-font-trig", monoFontTitle+" "+curLabel, curLabel, a.EffectiveMonoFont(), 210, 270, open, func(bounds ui.Rect) {
								a.openFontPicker(true, bounds)
							})
						})
					})
				}

				previewBg := components.MesoSettingsTokens().NestedCardBg
				ui.Box().Style(s.Width(s.Fill), s.Padding(6, 0, 12, 0)).Children(func() {
					ui.Dynamic(func() {
						_ = a.sig.fontSize.Get()
						_ = a.sig.uiFont.Get()
						_ = a.sig.monoFont.Get()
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
								s.Font(a.EffectiveUIFont()),
								s.FontSize(13),
								s.TextColor(pal.Text),
							)
							ui.Text(`git status -sb && go test ./...`).Style(
								s.Font(a.EffectiveMonoFont()),
								s.FontSize(12),
								s.TextColor(pal.TextSecondary),
								s.SingleLine(true),
							)
						})
					})
				})
			})
		}
	})
	return true
}

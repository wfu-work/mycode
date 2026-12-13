package mycodeui

import (
	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type settingsMetricCard struct {
	key   string
	icon  *ui.SVG
	bg    s.Color
	fg    s.Color
	label string
	value string
	sub   string
}

func renderSettingsKPIStrip(pal components.Palette, key string, items []settingsMetricCard) {
	ui.Row().Key(key).Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Stretch)).Children(func() {
		for _, it := range items {
			card := it
			ui.Row().Key(card.key).Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Padding(10, 12),
				s.Radius(13),
				s.Background(components.SettingsGroupBg(pal)),
				s.Align(s.Center),
				s.Gap(10),
			).Children(func() {
				components.AppIconTile(card.icon, card.bg, card.fg, 30)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6), s.MinWidth(0)).Children(func() {
						ui.Text(card.label).Style(
							s.FontSize(11),
							s.FontWeight(components.WeightMedium),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
							s.MinWidth(0),
						)
						if card.sub != "" {
							ui.Text(card.sub).Style(
								s.FontSize(10.5),
								s.TextColor(pal.TextMuted),
								s.SingleLine(true),
								s.NoShrink(true),
							)
						}
					})
					ui.Text(card.value).Style(
						s.FontSize(13.5),
						s.FontWeight(components.WeightSemibold),
						s.TextColor(pal.Text),
						s.SingleLine(true),
						s.MinWidth(0),
					)
				})
			})
		}
	})
}

func renderImmersiveDropdownTrigger(pal components.Palette, key, accessibilityLabel, curText, fontFamily string, minW, maxW float32, open bool, onClick func(bounds ui.Rect)) {
	bg := components.MesoSettingsTokens().ControlBg
	if open {
		bg = pal.SurfaceActive
	}
	attrs := []s.Attr{
		s.MinWidth(minW),
		s.Padding(7, 11),
		s.Radius(8),
		s.Background(bg),
		s.Justify(s.SpaceBetween),
		s.Align(s.Center),
		s.Gap(10),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(pal.SurfaceActive)),
		components.HoverTransition,
	}
	if maxW > 0 {
		attrs = append(attrs, s.MaxWidth(maxW))
	}
	var trig ui.Element
	trig = ui.ButtonBase().Key(key).Label(accessibilityLabel).Style(attrs...).OnClick(func() {
		onClick(trig.Bounds())
	})
	trig.Children(func() {
		txtAttrs := []s.Attr{
			s.FontSize(12),
			s.FontWeight(components.WeightMedium),
			s.TextColor(pal.Text),
			s.SingleLine(true),
			s.Grow(1),
			s.MinWidth(0),
		}
		if fontFamily != "" {
			txtAttrs = append(txtAttrs, s.Font(fontFamily))
		}
		ui.Text(curText).Style(txtAttrs...)
		ui.Icon(icons.chevronD).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.NoShrink(true))
	})
}

func (a *App) renderAppearanceThemeCards(pal components.Palette) {
	type themeCardOpt struct {
		mode     int
		titleKey string
		descKey  string
	}
	opts := []themeCardOpt{
		{1, "settings.appearance.themeLight", "settings.appearance.themeLightDesc"},
		{2, "settings.appearance.themeDark", "settings.appearance.themeDarkDesc"},
		{0, "settings.appearance.themeSystem", "settings.appearance.themeSystemDesc"},
	}

	curLabel := a.t("settings.appearance.themeSystem")
	switch a.ThemeMode {
	case 1:
		curLabel = a.t("settings.appearance.themeLight")
	case 2:
		curLabel = a.t("settings.appearance.themeDark")
	}

	tok := components.MesoSettingsTokens()
	accent := pal.Link
	pillBg := tok.AccentTint
	cardIdleBg := tok.NestedCardBg
	cardIdleRim := pal.Border
	cardSelBg := tok.AccentTint
	cardSelRim := accent
	radioIdleRim := tok.RadioIdleRim

	ui.Column().Style(s.Width(s.Fill), s.Padding(8, 0, 10, 0), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(a.t("settings.appearance.theme")).Style(
					s.FontSize(13),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.Text),
				)
				ui.Text(a.t("settings.appearance.themeDesc")).Style(
					s.FontSize(11.5),
					s.TextColor(pal.TextMuted),
				)
			})
			ui.Box().Style(
				s.Padding(4, 10),
				s.Radius(components.RadiusPill),
				s.Background(pillBg),
				s.NoShrink(true),
			).Children(func() {
				ui.Text(curLabel).Style(
					s.FontSize(11.5),
					s.FontWeight(components.WeightMedium),
					s.TextColor(accent),
					s.SingleLine(true),
				)
			})
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Stretch)).Children(func() {
			for _, o := range opts {
				opt := o
				selected := a.ThemeMode == opt.mode
				title := a.t(opt.titleKey)
				desc := a.t(opt.descKey)

				cardAttrs := []s.Attr{
					s.Grow(1),
					s.MinWidth(0),
					s.Padding(8),
					s.Radius(11),
					s.Align(s.Stretch),
					s.Cursor(s.CursorPointer),
					components.PressScale(0.985),
					components.HoverTransition,
				}
				titleCol := pal.Text
				titleWeight := components.WeightMedium
				if selected {
					cardAttrs = append(cardAttrs,
						s.Background(cardSelBg),
						s.BorderWidth(1.5),
						s.BorderColor(cardSelRim),
					)
					titleCol = accent
					titleWeight = components.WeightSemibold
				} else {
					cardAttrs = append(cardAttrs,
						s.Background(cardIdleBg),
						s.BorderWidth(1),
						s.BorderColor(cardIdleRim),
						s.Hover(s.Background(pal.SurfaceHover)),
					)
				}

				card := ui.ButtonBase().
					Key("set-theme-card-"+opt.titleKey).
					Label(title).
					Style(cardAttrs...).
					OnClick(func() {
						if a.ThemeMode != opt.mode || a.sig.themeMode.Peek() != opt.mode {
							a.ThemeMode = opt.mode
							a.sig.themeMode.Set(opt.mode)
							a.savePreferences()
							a.markSettings()
						}
					})
				card.Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(7)).Children(func() {
						ui.Box().Style(s.Width(s.Fill), s.Height(54), s.Radius(7), s.Overflow(s.Clip)).Draw(func(p *ui.Painter, r ui.Rect) {
							p.Clip(r, 7, func() {
								switch opt.mode {
								case 0:
									half := float32(int(r.W / 2))
									drawMiniThemeWindow(p, ui.Rect{X: r.X, Y: r.Y, W: half, H: r.H}, false)
									drawMiniThemeWindow(p, ui.Rect{X: r.X + half, Y: r.Y, W: r.W - half, H: r.H}, true)
									p.Fill(ui.Rect{X: r.X + half - 0.5, Y: r.Y, W: 1, H: r.H}, s.RGBA(0, 0, 0, 0.22), 0)
								case 2:
									drawMiniThemeWindow(p, r, true)
								default:
									drawMiniThemeWindow(p, r, false)
								}
							})
							p.Border(r, tok.FrameRim, 1, 7)
						})

						ui.Row().Style(s.Width(s.Fill), s.Padding(0, 2, 1, 2), s.Gap(8), s.Align(s.Center)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Text(title).Style(
									s.FontSize(12.5),
									s.FontWeight(titleWeight),
									s.TextColor(titleCol),
									s.SingleLine(true),
								)
								ui.Text(desc).Style(
									s.FontSize(11),
									s.TextColor(pal.TextMuted),
									s.SingleLine(true),
								)
							})
							ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
								if selected {
									p.Fill(r, cardSelRim, r.W/2)
									dot := float32(6)
									p.Fill(ui.Rect{
										X: r.X + (r.W-dot)/2,
										Y: r.Y + (r.H-dot)/2,
										W: dot,
										H: dot,
									}, s.Hex("#FFFFFF"), dot/2)
								} else {
									p.Border(r, radioIdleRim, 1.25, r.W/2)
								}
							})
						})
					})
				})
			}
		})
	})
}

func drawMiniThemeWindow(p *ui.Painter, r ui.Rect, dark bool) {
	sidebarBg := s.Hex("#F1F1F4")
	canvasBg := s.Hex("#FFFFFF")
	sepCol := s.RGBA(0, 0, 0, 0.07)
	barMuted := s.Hex("#D1D5DB")
	cardBg := s.Hex("#F4F5F8")
	cardRim := s.RGBA(0, 0, 0, 0.05)
	accent := s.Hex("#007AFF")
	badgeFill := s.RGBA(0, 122, 255, 0.20)
	if dark {
		sidebarBg = s.Hex("#252627")
		canvasBg = s.Hex("#1E1E20")
		sepCol = s.RGBA(255, 255, 255, 0.07)
		barMuted = s.Hex("#3E4046")
		cardBg = s.Hex("#2A2A2C")
		cardRim = s.RGBA(255, 255, 255, 0.07)
		accent = s.Hex("#5289F7")
		badgeFill = s.RGBA(82, 137, 247, 0.18)
	}

	sbW := r.W * 0.28
	if sbW < 28 {
		sbW = min(r.W*0.40, 32)
	} else if sbW > 46 {
		sbW = 46
	}
	contentX := r.X + sbW
	contentW := r.W - sbW

	p.Fill(ui.Rect{X: r.X, Y: r.Y, W: sbW, H: r.H}, sidebarBg, 0)
	p.Fill(ui.Rect{X: contentX, Y: r.Y, W: contentW, H: r.H}, canvasBg, 0)
	p.Fill(ui.Rect{X: contentX, Y: r.Y, W: 0.5, H: r.H}, sepCol, 0)

	// Miniature macOS traffic lights.
	dotD := float32(4.2)
	dotY := r.Y + 6.5
	dotX := r.X + 6
	dotGap := float32(6.5)
	p.Fill(ui.Rect{X: dotX, Y: dotY, W: dotD, H: dotD}, s.Hex("#FF5F56"), dotD/2)
	p.Fill(ui.Rect{X: dotX + dotGap, Y: dotY, W: dotD, H: dotD}, s.Hex("#FFBD2E"), dotD/2)
	p.Fill(ui.Rect{X: dotX + dotGap*2, Y: dotY, W: dotD, H: dotD}, s.Hex("#27C93F"), dotD/2)

	// Mini sidebar nav bars.
	barX := r.X + 6
	barW := max(float32(10), sbW-12)
	p.Fill(ui.Rect{X: barX, Y: r.Y + 18, W: barW, H: 4}, accent, 2)
	p.Fill(ui.Rect{X: barX, Y: r.Y + 27, W: barW * 0.72, H: 3.4}, barMuted, 1.7)
	p.Fill(ui.Rect{X: barX, Y: r.Y + 35, W: barW * 0.84, H: 3.4}, barMuted, 1.7)

	// Mini content header + inset card.
	pad := float32(7)
	if contentW > 26 {
		hdrW := min(contentW*0.36, 36)
		p.Fill(ui.Rect{X: contentX + pad, Y: r.Y + 8, W: hdrW, H: 4}, barMuted, 2)
		btnW := min(float32(13), contentW*0.24)
		p.Fill(ui.Rect{X: contentX + contentW - pad - btnW, Y: r.Y + 7.5, W: btnW, H: 5}, accent, 2.5)
	}
	cardRect := ui.Rect{
		X: contentX + pad,
		Y: r.Y + 20,
		W: max(float32(10), contentW-pad*2),
		H: max(float32(16), r.H-27),
	}
	p.Fill(cardRect, cardBg, 5)
	p.Border(cardRect, cardRim, 0.75, 5)

	sq := min(float32(15), min(cardRect.W-8, cardRect.H-8))
	if sq >= 8 {
		sqRect := ui.Rect{
			X: cardRect.X + (cardRect.W-sq)/2,
			Y: cardRect.Y + (cardRect.H-sq)/2,
			W: sq,
			H: sq,
		}
		p.Fill(sqRect, badgeFill, 4)
		p.Border(sqRect, accent, 1.2, 4)
	}
}

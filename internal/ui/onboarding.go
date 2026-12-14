package mycodeui

import (
	"mycode/internal/components"
	"mycode/internal/i18n"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) enabledModels() []modelOption {
	catalog := a.providerCatalog()
	var out []modelOption
	for _, m := range catalog {
		if a.EnabledAgents[m.Provider] {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return catalog
	}
	return out
}

func (a *App) enabledAgentCount() int {
	n := 0
	for _, m := range a.providerCatalog() {
		if a.canSelectAgent(m.Provider) {
			n++
		}
	}
	return n
}

func (a *App) completeOnboarding() {
	c := ui.Current()
	if a.enabledAgentCount() == 0 {
		// Finishing setup must still be possible when every Agent card is disabled.
		for _, m := range a.providerCatalog() {
			if _, installed := a.isCLIInstalled(m.Provider); installed {
				if c != nil {
					c.Toast(a.t("onboarding.selectAtLeastOne"))
				}
				return
			}
		}
	}
	a.ShowOnboarding = false
	a.OnboardingStep = 0
	a.savePreferences()
	a.markScreen()
}

func (a *App) renderOnboarding(pal components.Palette) {
	c := ui.Current()
	ui.Box().DragWindow().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(pal.Stage),
		s.Font(pal.EffectiveUIFont()),
		s.FontWeight(components.WeightRegular),
		s.LetterSpacing(components.TrackingBody),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Padding(24),
	).Children(func() {
		ui.Column().Style(
			s.Width(520),
			s.Padding(28),
			s.Gap(22),
			s.Radius(components.RadiusSurface),
			s.Background(pal.Surface),
			s.BorderWidth(1),
			s.BorderColor(pal.Border),
			s.Shadow(s.BoxShadow{X: 0, Y: 14, Blur: 36, Spread: 0, Color: pal.ShadowSoft}),
		).Children(func() {
			ui.Dynamic(func() {
				a.sig.onboardingRev.Get()
				isDark := c.Theme().Dark
				// Top header: MyCode mark + step pills + theme toggle.
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
					ui.Row().Style(s.Gap(9), s.Align(s.Center)).Children(func() {
						ui.Image(icons.logo).Style(s.Width(28), s.Height(28), s.NoShrink(true))
						ui.Text("MyCode").Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text), s.SingleLine(true))
					})

					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						a.renderOnboardingSteps(pal)
						themeIcon := icons.moon
						if isDark {
							themeIcon = icons.sun
						}
						components.IconButton(pal, a.t("tab.toggleThemeLabel"), themeIcon, false).OnClick(func() {
							if c.Theme().Dark {
								a.ThemeMode = 1
							} else {
								a.ThemeMode = 2
							}
							a.markOnboarding()
						})
					})
				})

				if a.OnboardingStep == 0 {
					ui.Column().Key("ob-step-body-0").Style(s.Width(s.Fill), s.Gap(14), components.PageEnterTransition).Children(func() {
						a.renderOnboardingLanguageStep(pal)
					})
				} else {
					ui.Column().Key("ob-step-body-1").Style(s.Width(s.Fill), s.Gap(14), components.PageEnterTransition).Children(func() {
						a.renderOnboardingAgentsStep(pal)
					})
				}
			})
		})
	})
}

func (a *App) renderOnboardingSteps(pal components.Palette) {
	steps := []string{
		"1 · " + a.t("onboarding.stepLang"),
		"2 · " + a.t("onboarding.stepAgents"),
	}
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		for i, lbl := range steps {
			active := a.OnboardingStep == i
			bg := pal.SurfaceMuted
			fg := pal.TextMuted
			if active {
				bg = pal.PrimaryBg
				fg = pal.PrimaryText
			}
			ui.Box().Key("ob-step-"+lbl).Style(
				s.Padding(3, 9),
				s.Radius(components.RadiusPill),
				s.Background(bg),
				components.HoverTransition,
			).Children(func() {
				ui.Text(lbl).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(fg), s.SingleLine(true))
			})
		}
	})
}

func (a *App) renderOnboardingLanguageStep(pal components.Palette) {
	c := ui.Current()
	detected := i18n.NativeName(c.Locale())

	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Text(a.t("onboarding.langTitle")).Style(s.FontSize(18), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
		ui.Text(a.t("onboarding.langSubtitle")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
	})

	renderRadio := func(selected bool) {
		if selected {
			ui.Box().Style(
				s.Width(16),
				s.Height(16),
				s.Radius(components.RadiusPill),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
				s.Background(pal.PrimaryBg),
			).Children(func() {
				ui.Box().Style(s.Width(5), s.Height(5), s.Radius(components.RadiusPill), s.Background(pal.PrimaryText))
			})
		} else {
			ui.Box().Style(
				s.Width(16),
				s.Height(16),
				s.Radius(components.RadiusPill),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
				s.BorderWidth(1.5),
				s.BorderColor(pal.BorderStrong),
			)
		}
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		// Full-width "Follow System" option.
		sysSelected := a.LocaleOverride == ""
		sysTitle := a.t("onboarding.langSystem")
		sysAttrs := []s.Attr{
			s.Width(s.Fill),
			s.Padding(11, 14),
			s.Radius(13),
			s.Justify(s.SpaceBetween),
			s.Align(s.Center),
			s.Gap(12),
			s.Cursor(s.CursorPointer),
			components.PressScale(0.985),
			components.HoverTransition,
		}
		if sysSelected {
			sysAttrs = append(sysAttrs, s.Background(pal.SurfaceMuted), s.BorderWidth(1.5), s.BorderColor(pal.Text))
		} else {
			sysAttrs = append(sysAttrs, s.Background(pal.Surface), s.BorderWidth(1), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)))
		}
		sysCard := ui.ButtonBase().Key("ob-lang-Auto").Label(sysTitle).Style(sysAttrs...).OnClick(func() {
			a.SetLocale("")
			a.markScreen()
		})
		sysCard.Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(sysTitle).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					ui.Box().Style(s.Padding(1, 6), s.Radius(components.RadiusPill), s.Background(pal.Background), s.BorderWidth(1), s.BorderColor(pal.BorderSubtle)).Children(func() {
						ui.Text("Auto").Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.SingleLine(true))
					})
				})
				ui.Text(a.tf("onboarding.langSystemDesc", map[string]any{"detected": detected})).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			})
			renderRadio(sysSelected)
		})

		// Compact 2-column grid of all bundled display languages.
		locales := i18n.AllLocales()
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			for i := 0; i < len(locales); i += 2 {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					for j := i; j < i+2 && j < len(locales); j++ {
						loc := locales[j]
						selected := a.LocaleOverride == loc.Tag
						cardAttrs := []s.Attr{
							s.Grow(1),
							s.MinWidth(0),
							s.Padding(10, 12),
							s.Radius(12),
							s.Justify(s.SpaceBetween),
							s.Align(s.Center),
							s.Gap(8),
							s.Cursor(s.CursorPointer),
							components.PressScale(0.985),
							components.HoverTransition,
						}
						if selected {
							cardAttrs = append(cardAttrs, s.Background(pal.SurfaceMuted), s.BorderWidth(1.5), s.BorderColor(pal.Text))
						} else {
							cardAttrs = append(cardAttrs, s.Background(pal.Surface), s.BorderWidth(1), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)))
						}
						card := ui.ButtonBase().Key("ob-lang-" + loc.Tag).Label(loc.NativeName).Style(cardAttrs...).OnClick(func() {
							a.SetLocale(loc.Tag)
							a.markScreen()
						})
						card.Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Text(loc.NativeName).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
								ui.Text(loc.Tag).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.SingleLine(true))
							})
							renderRadio(selected)
						})
					}
				})
			}
		})
	})

	ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Padding(4, 0, 0, 0)).Children(func() {
		components.PrimaryButton(pal, a.t("onboarding.continue"), icons.arrowRight).OnClick(func() {
			a.OnboardingStep = 1
			a.markOnboarding()
		})
	})
}

func (a *App) renderOnboardingAgentsStep(pal components.Palette) {
	selectedCount := a.enabledAgentCount()

	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
			ui.Text(a.t("onboarding.agentsTitle")).Style(s.FontSize(18), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
			ui.Text(a.t("onboarding.agentsSubtitle")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
		components.Badge(pal.SurfaceMuted, pal.TextSecondary, a.tf("onboarding.selectedCount", map[string]any{"count": selectedCount}))
	})

	// Keep the footer visible when the list needs to scroll in a short window.
	maxListHeight := min(float32(460), max(float32(120), ui.Current().Size().Get().Height-276))
	ui.ScrollView().Key("ob-agents-scroll").Style(s.Width(s.Fill), s.MaxHeight(maxListHeight)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			for _, item := range a.providerCatalog() {
				m := item
				known, installed := a.isCLIInstalled(m.Provider)
				checked := installed && a.EnabledAgents[m.Provider]
				cardAttrs := []s.Attr{
					s.Width(s.Fill),
					s.Padding(10, 14),
					s.Radius(13),
					s.Justify(s.SpaceBetween),
					s.Align(s.Center),
					s.Gap(12),
					components.PressScale(0.985),
					components.HoverTransition,
				}
				if installed {
					cardAttrs = append(cardAttrs, s.Cursor(s.CursorPointer))
				}
				if checked {
					cardAttrs = append(cardAttrs, s.Background(pal.SurfaceMuted), s.BorderWidth(1.5), s.BorderColor(pal.Text))
				} else {
					cardAttrs = append(cardAttrs, s.Background(pal.Surface), s.BorderWidth(1), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)))
				}
				card := ui.ButtonBase().Key("ob-agent-" + string(m.Provider)).
					Disabled(!installed).
					DimDisabled(false).
					Label(m.Name).
					Style(cardAttrs...).
					OnClick(func() {
						a.EnabledAgents[m.Provider] = !checked
						a.markOnboarding()
					})
				card.Children(func() {
					ui.Row().Style(s.Gap(12), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Box().Style(
							s.Width(34),
							s.Height(34),
							s.Radius(10),
							s.Background(pal.Background),
							s.BorderWidth(1),
							s.BorderColor(pal.BorderSubtle),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.NoShrink(true),
						).Children(func() {
							a.renderProviderIcon(m.Provider, 18, pal)
						})

						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
							ui.Row().Style(s.Gap(7), s.Align(s.Center)).Children(func() {
								ui.Text(m.Name).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
								if m.CLI != "" {
									ui.Box().Style(s.Padding(1, 6), s.Radius(components.RadiusPill), s.Background(pal.Background), s.BorderWidth(1), s.BorderColor(pal.BorderSubtle)).Children(func() {
										ui.Text(m.CLI).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
									})
								}
								if known {
									if installed {
										components.Badge(pal.SuccessBg, pal.Success, a.t("cli.installed"))
									} else {
										components.Badge(pal.WarningBg, pal.Warning, a.t("cli.missing"))
									}
								}
							})
							if desc := a.modelDescText(m); desc != "" {
								ui.Text(desc).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
							}
						})
					})

					// Multi-select monochrome checkbox.
					chkAttrs := []s.Attr{
						s.Width(20),
						s.Height(20),
						s.Radius(6),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.NoShrink(true),
					}
					if !installed {
						chkAttrs = append(chkAttrs, s.Opacity(0.5))
					}
					if checked {
						chkAttrs = append(chkAttrs, s.Background(pal.PrimaryBg))
						ui.Box().Style(chkAttrs...).Children(func() {
							ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.PrimaryText))
						})
					} else {
						chkAttrs = append(chkAttrs, s.BorderWidth(1.5), s.BorderColor(pal.BorderStrong))
						ui.Box().Style(chkAttrs...)
					}
				})
			}
		})
	})

	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Padding(4, 0, 0, 0)).Children(func() {
		components.SecondaryButton(pal, a.t("onboarding.back"), icons.arrowLeft).OnClick(func() {
			a.OnboardingStep = 0
			a.markOnboarding()
		})
		finishLabel := a.tf("onboarding.finish", map[string]any{"count": selectedCount})
		components.PrimaryButton(pal, finishLabel, icons.arrowRight).OnClick(func() {
			a.completeOnboarding()
		})
	})
}

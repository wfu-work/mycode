package mycodeui

import (
	"slices"
	"strings"

	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// FontPickerState tracks the floating searchable font selector popover used in
// Settings -> Appearance for both Interface font and Code font.
type FontPickerState struct {
	Open           bool
	MonospacedOnly bool
	Anchor         ui.Rect
	Query          string
	JustOpened     bool
}

var fallbackFontFamilies = []ui.FontFamily{
	{Name: "Inter", Registered: true},
	{Name: "SF Pro"},
	{Name: "PingFang SC"},
	{Name: "Hiragino Sans GB"},
	{Name: "Helvetica Neue"},
	{Name: "Segoe UI"},
	{Name: "Georgia"},
	{Name: "SF Mono", Monospaced: true},
	{Name: "Menlo", Monospaced: true},
	{Name: "Monaco", Monospaced: true},
	{Name: "JetBrains Mono", Monospaced: true},
	{Name: "Fira Code", Monospaced: true},
	{Name: "Consolas", Monospaced: true},
	{Name: "Courier New", Monospaced: true},
}

func (a *App) openFontPicker(monospaced bool, anchor ui.Rect) {
	if a.FontPicker.Open && a.FontPicker.MonospacedOnly == monospaced {
		a.closeFontPicker()
		return
	}
	a.LangPicker.Open = false
	a.closeModelPicker()
	a.FontPicker = FontPickerState{
		Open:           true,
		MonospacedOnly: monospaced,
		Anchor:         anchor,
		Query:          "",
		JustOpened:     true,
	}
	a.ensureFontFamiliesAsync()
	a.markOverlays()
}

func (a *App) closeFontPicker() {
	a.FontPicker.Open = false
	a.FontPicker.Query = ""
	a.FontPicker.JustOpened = false
	a.markOverlays()
}

// ensureFontFamiliesAsync loads system font families off the UI thread so the
// first open never stalls a frame on machines with hundreds of installed fonts.
func (a *App) ensureFontFamiliesAsync() {
	if a.listFontFamiliesFunc != nil {
		list := normalizeFontFamilies(a.listFontFamiliesFunc())
		a.fontFamiliesMu.Lock()
		a.fontFamilies = list
		a.fontFamiliesLoaded = true
		a.fontFamiliesMu.Unlock()
		return
	}
	a.fontFamiliesMu.Lock()
	if a.fontFamiliesLoaded || a.fontFamiliesLoading {
		a.fontFamiliesMu.Unlock()
		return
	}
	a.fontFamiliesLoading = true
	a.fontFamiliesMu.Unlock()

	go func() {
		list := normalizeFontFamilies(ui.FontFamilies())
		a.fontFamiliesMu.Lock()
		a.fontFamilies = list
		a.fontFamiliesLoaded = true
		a.fontFamiliesLoading = false
		a.fontFamiliesMu.Unlock()
		a.runOnUI(func() {
			a.markOverlays()
		})
	}()
}

func (a *App) availableFontFamilies(monospacedOnly bool) []ui.FontFamily {
	a.fontFamiliesMu.Lock()
	loaded := a.fontFamiliesLoaded
	all := a.fontFamilies
	a.fontFamiliesMu.Unlock()

	if !loaded || len(all) == 0 {
		all = fallbackFontFamilies
	}
	out := make([]ui.FontFamily, 0, len(all))
	for _, f := range all {
		if monospacedOnly && !f.Monospaced {
			continue
		}
		out = append(out, f)
	}
	// If a minimal environment reports zero monospaced system fonts, fall back to
	// the curated monospace list so the code-font picker is never empty.
	if monospacedOnly && len(out) == 0 {
		for _, f := range fallbackFontFamilies {
			if f.Monospaced {
				out = append(out, f)
			}
		}
	}
	return out
}

func normalizeFontFamilies(raw []ui.FontFamily) []ui.FontFamily {
	seen := make(map[string]bool, len(raw))
	out := make([]ui.FontFamily, 0, len(raw))
	for _, f := range raw {
		name := strings.TrimSpace(f.Name)
		// Skip internal/hidden macOS system dot-prefixed families (e.g. ".SF NS").
		if name == "" || strings.HasPrefix(name, ".") {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		f.Name = name
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b ui.FontFamily) int {
		if a.Registered != b.Registered {
			if a.Registered {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

func (a *App) renderFontPickerPopover(pal components.Palette) {
	ui.Show(func() bool { return a.sig.fontPickerOpen.Get() }, func() {
		winBounds := a.currentWinBounds()
		const cardW float32 = 276
		const estH float32 = 344
		anchor := a.FontPicker.Anchor
		// Right-align to the trigger so the popover stays flush with the right edge
		// of the Settings column instead of jutting out into the margin.
		rawX := anchor.X
		if anchor.W > 0 {
			rawX = anchor.X + anchor.W - cardW
		}
		rawY := anchor.Y + anchor.H + 6
		if rawY < 12 {
			rawY = 46
		}
		px, py := components.ClampPosition(rawX, rawY, cardW, estH, 12, winBounds)

		ui.Overlay(func() {
			components.MenuBackdrop("font-picker-backdrop", 115, func() {
				a.closeFontPicker()
			})

			components.MenuCard(pal, "font-picker-card", px, py, cardW, 116).Style(s.Gap(4)).Children(func() {
				// Search input at top of popover (retained while popover stays open so typing keeps focus).
				ui.Box().Style(s.Width(s.Fill), s.Padding(2, 2, 2, 2)).Children(func() {
					searchIn := components.SearchInput(pal, a.sig.fontPickerSearch, a.t("settings.appearance.fontSearchPlaceholder"), icons.search)
					searchIn.Key("font-picker-search-wrap").AutoFocus()
					a.FontPicker.JustOpened = false
				})

				ui.Dynamic(func() {
					q := strings.ToLower(strings.TrimSpace(a.sig.fontPickerSearch.Get()))
					a.sig.overlayRev.Get()

					monoOnly := a.FontPicker.MonospacedOnly
					current := a.UIFont
					fallbackStack := components.UIFont
					if monoOnly {
						current = a.MonoFont
						fallbackStack = components.MonoFont
					}

					defaultLabel := a.t("settings.appearance.fontDefault")
					showDefault := q == "" || strings.Contains(strings.ToLower(defaultLabel), q) || strings.Contains("default system", q)

					if showDefault {
						isDefault := strings.TrimSpace(current) == ""
						defAttrs := []s.Attr{
							s.Width(s.Fill),
							s.Padding(7, 10),
							s.Radius(9),
							s.Justify(s.SpaceBetween),
							s.Align(s.Center),
							s.Gap(8),
							s.Cursor(s.CursorPointer),
							components.HoverTransition,
						}
						if isDefault {
							defAttrs = append(defAttrs, s.Background(pal.SurfaceMuted))
						} else {
							defAttrs = append(defAttrs, s.Hover(s.Background(pal.SurfaceHover)))
						}
						defRow := ui.ButtonBase().Key("font-opt-default").Label(defaultLabel).Style(defAttrs...).OnClick(func() {
							if monoOnly {
								a.SetMonoFont("")
							} else {
								a.SetUIFont("")
							}
							a.closeFontPicker()
						})
						defRow.Children(func() {
							weight := components.WeightRegular
							if isDefault {
								weight = components.WeightMedium
							}
							ui.Text(defaultLabel).Style(s.Font(fallbackStack), s.FontSize(13), s.FontWeight(weight), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							if isDefault {
								ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Text))
							}
						})
						components.MenuDivider(pal)
					}

					families := a.availableFontFamilies(monoOnly)
					var filtered []ui.FontFamily
					for _, f := range families {
						if q == "" || strings.Contains(strings.ToLower(f.Name), q) {
							filtered = append(filtered, f)
						}
					}

					if len(filtered) == 0 {
						ui.Box().Style(s.Width(s.Fill), s.Padding(18, 10), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							ui.Text(a.t("settings.appearance.fontNoMatches")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						})
						return
					}

					ui.ScrollView().Key("font-picker-scroll").Style(s.Width(s.Fill), s.MaxHeight(248)).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
							for _, fam := range filtered {
								name := fam.Name
								selected := strings.EqualFold(strings.TrimSpace(current), name)
								rowAttrs := []s.Attr{
									s.Width(s.Fill),
									s.Padding(7, 10),
									s.Radius(8),
									s.Justify(s.SpaceBetween),
									s.Align(s.Center),
									s.Gap(8),
									s.Cursor(s.CursorPointer),
									components.HoverTransition,
								}
								if selected {
									rowAttrs = append(rowAttrs, s.Background(pal.SurfaceMuted))
								} else {
									rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)))
								}
								row := ui.ButtonBase().Key("font-opt-" + name).Label(name).Style(rowAttrs...).OnClick(func() {
									if monoOnly {
										a.SetMonoFont(name)
									} else {
										a.SetUIFont(name)
									}
									a.closeFontPicker()
								})
								row.Children(func() {
									weight := components.WeightRegular
									if selected {
										weight = components.WeightMedium
									}
									previewStack := components.ComposeFontStack(name, fallbackStack)
									ui.Text(name).Style(
										s.Font(previewStack),
										s.FontSize(13),
										s.FontWeight(weight),
										s.TextColor(pal.Text),
										s.SingleLine(true),
										s.Grow(1),
										s.MinWidth(0),
									)
									if selected {
										ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Text))
									}
								})
							}
						})
					})
				})
			})
		})
	})
}

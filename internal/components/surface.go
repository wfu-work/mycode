package components

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Card creates a rounded surface container separated by a crisp 1px hairline
// border (border-first, zero resting shadow per Arc UI). Callers may chain
// layout modifiers before .Children(...).
func Card(pal Palette) ui.Element {
	return ui.Column().Style(
		s.Width(s.Fill),
		s.Radius(RadiusPanel),
		s.Background(pal.Surface),
		s.BorderWidth(0.5),
		s.BorderColor(pal.Border),
	)
}

// Inset creates a muted nested container used for parameter tables, tool
// details, and resolved summaries with a concentric inner radius.
func Inset(pal Palette) ui.Element {
	return ui.Column().Style(
		s.Width(s.Fill),
		s.Radius(10),
		s.Background(pal.SurfaceMuted),
		s.BorderWidth(0.5),
		s.BorderColor(pal.BorderSubtle),
	)
}

// ComposerSurface creates the floating rounded composer container pinned at
// the bottom of a chat workspace, subtly elevating its border when focused.
func ComposerSurface(pal Palette) ui.Element {
	return ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(12, 14, 10, 14),
		s.Gap(10),
		s.Radius(RadiusSurface),
		s.Background(pal.Surface),
		s.BorderWidth(0.5),
		s.BorderColor(pal.Border),
		s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Color: pal.ShadowSoft}),
		s.FocusWithin(
			s.BorderColor(pal.BorderStrong),
			s.Shadow(s.BoxShadow{Y: 8, Blur: 26, Color: pal.ShadowSoft}),
		),
		HoverTransition,
	)
}

// TooltipSurface supplies the chrome that MyGo leaves to custom tooltip builders,
// paired with a gentle fade+scale entrance so tooltips never snap abruptly.
func TooltipSurface(pal Palette) s.Attr {
	return s.Of(
		s.Radius(8),
		s.Background(pal.SurfaceMuted),
		s.BorderWidth(1),
		s.BorderColor(pal.Border),
		s.Shadow(s.BoxShadow{Y: 6, Blur: 18, Color: pal.ShadowSoft}),
		TooltipTransition,
	)
}

// Divider renders a subtle 0.5px horizontal Retina hairline separator.
func Divider(pal Palette) ui.Element {
	return ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(pal.BorderSubtle))
}

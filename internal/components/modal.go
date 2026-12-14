package components

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Modal renders an Arc-styled centered modal dialog with a dimmed backdrop,
// hairline border, and soft floating shadow. Pressing Escape closes open via
// DialogBase's overlay shortcut stack so nested dropdown overlays dismiss first.
func Modal(pal Palette, open *ui.Signal[bool], width float32, title string, body func()) {
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(
			s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(0, 0, 0, 0.42))),
			s.Align(s.Center),
			s.Justify(s.Center),
			ModalBackdropTransition,
		)
		panel.Style(
			s.Width(width),
			s.Padding(20),
			s.Radius(RadiusSurface),
			s.Background(pal.Surface),
			s.BorderWidth(1),
			s.BorderColor(pal.Border),
			s.Shadow(s.BoxShadow{Y: 16, Blur: 40, Color: pal.ShadowSoft}),
			ModalPanelTransition,
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				if title != "" {
					ui.Text(title).Style(
						s.FontSize(15),
						s.FontWeight(WeightSemibold),
						s.LetterSpacing(TrackingHeading),
						s.TextColor(pal.Text),
					)
				}
				if body != nil {
					body()
				}
			})
		})
	})
}

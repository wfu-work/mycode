package components

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// SettingGroup builds rows inside a Meso GroupedSection and automatically
// inserts hairline dividers between consecutive visible rows, avoiding manual
// `first := true` bookkeeping at call sites.
type SettingGroup struct {
	pal   Palette
	count int
}

// GroupedSettings renders a Meso GroupedSection backed by a SettingGroup
// builder whose row helpers handle automatic divider insertion and safe
// non-panicking signal wiring.
func GroupedSettings(pal Palette, key, title, footer string, fn func(*SettingGroup)) {
	GroupedSection(pal, key, title, footer, func() {
		g := &SettingGroup{pal: pal}
		fn(g)
	})
}

// Row appends a generic two-column setting row with an automatic divider above
// every row after the first.
func (g *SettingGroup) Row(title, description string, control func()) {
	InsetSettingRow(g.pal, g.count > 0, title, description, control)
	g.count++
}

// SwitchRow appends a boolean toggle row initialized from checked.
func (g *SettingGroup) SwitchRow(key, title, description string, checked bool, onChange func(bool)) {
	g.Row(title, description, func() {
		sig := ui.NewSignal(checked)
		Switch(g.pal, key, sig, title, onChange)
	})
}

// SwitchRowSignal appends a boolean toggle row bound directly to an existing signal.
func (g *SettingGroup) SwitchRowSignal(key, title, description string, sig *ui.Signal[bool], onChange func(bool)) {
	g.Row(title, description, func() {
		Switch(g.pal, key, sig, title, onChange)
	})
}

// SegmentedRow appends a multi-option segmented control row backed by a local
// signal initialized from selected. SegmentedOnChange already guards against
// redundant callbacks when clicking the already-selected option, so toggling
// back and forth works smoothly without requiring an outer page rebuild.
func (g *SettingGroup) SegmentedRow(title, description string, selected int, onChange func(int), labels ...string) {
	g.Row(title, description, func() {
		sig := ui.NewSignal(selected)
		SegmentedOnChange(g.pal, sig, false, onChange, labels...)
	})
}

// SegmentedRowSignal appends a multi-option segmented control row bound directly
// to an existing signal so sibling controls can react without rebuilding the row.
func (g *SettingGroup) SegmentedRowSignal(title, description string, sig *ui.Signal[int], onChange func(int), labels ...string) {
	g.Row(title, description, func() {
		SegmentedOnChange(g.pal, sig, false, onChange, labels...)
	})
}

// TextApplyRow appends a single-line tonal text field paired with an Apply
// button (and Enter-to-submit), commonly used for custom commands and URLs.
func (g *SettingGroup) TextApplyRow(inputKey, applyKey, title, description string, value *ui.Signal[string], placeholder string, width float32, applyLabel string, onApply func(string)) {
	if width <= 0 {
		width = 220
	}
	g.Row(title, description, func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(width)).Children(func() {
				ImmersiveTextField(g.pal, inputKey, value, placeholder).OnSubmit(func() {
					if onApply != nil {
						onApply(value.Peek())
					}
				})
			})
			SecondaryButton(g.pal, applyLabel, nil).
				Key(applyKey).
				OnClick(func() {
					if onApply != nil {
						onApply(value.Peek())
					}
				})
		})
	})
}

// MetricCard describes one KPI summary tile inside MetricStrip.
type MetricCard struct {
	Key   string
	Icon  *ui.SVG
	Bg    s.Color
	Fg    s.Color
	Label string
	Value string
	Sub   string
}

// MetricStrip renders an equal-width horizontal strip of calm tonal KPI tiles.
func MetricStrip(pal Palette, key string, items []MetricCard) {
	ui.Row().Key(key).Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Stretch)).Children(func() {
		for _, it := range items {
			card := it
			ui.Row().Key(card.Key).Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Padding(10, 12),
				s.Radius(13),
				SettingsGroupSurface(pal),
				s.Align(s.Center),
				s.Gap(10),
			).Children(func() {
				AppIconTile(card.Icon, card.Bg, card.Fg, 30)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6), s.MinWidth(0)).Children(func() {
						ui.Text(card.Label).Style(
							s.FontSize(11),
							s.FontWeight(WeightMedium),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
							s.MinWidth(0),
						)
						if card.Sub != "" {
							ui.Text(card.Sub).Style(
								s.FontSize(10.5),
								s.TextColor(pal.TextMuted),
								s.SingleLine(true),
								s.NoShrink(true),
							)
						}
					})
					ui.Text(card.Value).Style(
						s.FontSize(13.5),
						s.FontWeight(WeightSemibold),
						s.TextColor(pal.Text),
						s.SingleLine(true),
						s.MinWidth(0),
					)
				})
			})
		}
	})
}

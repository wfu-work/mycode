package sdui

import (
	"fmt"
	"math"
	"strings"
	"sync"

	"mycode/internal/components"
	contractsdui "mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type barDatum struct {
	label      string
	value      float64
	valueLabel string
	sublabel   string
	tone       contractsdui.Tone
	highlight  bool
}

func parseBarChartItems(props map[string]any, locale string) []barDatum {
	if props == nil {
		return nil
	}
	raw, ok := props["items"].([]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make([]barDatum, 0, len(raw))
	for _, entry := range raw {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, barDatum{
			label:      resolveAnyString(m["label"], locale),
			value:      float64(propFloat(m, "value", 0)),
			valueLabel: resolveAnyString(m["value_label"], locale),
			sublabel:   resolveAnyString(m["sublabel"], locale),
			tone:       contractsdui.Tone(strings.ToLower(strings.TrimSpace(resolveAnyString(m["tone"], locale)))),
			highlight:  propBool(m, "highlight", false),
		})
	}
	return out
}

func barFillColor(pal components.Palette, tone contractsdui.Tone, highlight bool) s.Color {
	tok := mesoSDUITokens()
	switch tone {
	case contractsdui.ToneSuccess:
		if highlight {
			return pal.Success
		}
		return pal.Success.Alpha(0.76)
	case contractsdui.ToneWarning:
		if highlight {
			return pal.Warning
		}
		return pal.Warning.Alpha(0.78)
	case contractsdui.ToneDanger:
		if highlight {
			return pal.Danger
		}
		return pal.Danger.Alpha(0.78)
	case contractsdui.ToneNeutral:
		if highlight {
			return pal.TextSecondary
		}
		return pal.TextMuted.Alpha(0.5)
	default:
		if highlight {
			return tok.barAccent
		}
		return tok.barMuted
	}
}

func renderBarChartNode(opts RenderOptions, node contractsdui.UINode, key string) {
	pal := opts.Palette
	tok := mesoSDUITokens()
	items := parseBarChartItems(node.Props, opts.Locale)
	orientation := strings.ToLower(strings.TrimSpace(propString(node.Props, "orientation", opts.Locale)))
	emptyText := propString(node.Props, "empty_text", opts.Locale)

	if len(items) == 0 {
		if emptyText == "" {
			emptyText = "—"
		}
		ui.Row().Key(key).Style(s.Width(s.Fill), s.Padding(18, 0), s.Justify(s.Center), s.Align(s.Center)).Children(func() {
			ui.Text(emptyText).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		})
		return
	}

	maxVal := 0.0
	for _, it := range items {
		if it.value > maxVal {
			maxVal = it.value
		}
	}

	if orientation == "horizontal" {
		ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(11)).Children(func() {
			for i, it := range items {
				pct := float32(0)
				if maxVal > 0 && it.value > 0 {
					pct = float32(math.Max(3, math.Min(100, it.value/maxVal*100)))
				}
				valTxt := it.valueLabel
				if valTxt == "" {
					valTxt = fmt.Sprintf("%.0f", it.value)
				}
				fill := barFillColor(pal, it.tone, true)
				ui.Column().Key(fmt.Sprintf("%s-h-%d", key, i)).Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6)).Children(func() {
							ui.Text(it.label).Style(s.FontSize(12.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
							if it.sublabel != "" {
								ui.Text(it.sublabel).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.NoShrink(true))
							}
						})
						ui.Text(valTxt).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.FontFeatures(components.TabularNums), s.TextColor(pal.Text), s.SingleLine(true), s.NoShrink(true))
					})
					ui.Box().Style(s.Width(s.Fill), s.Height(7), s.Radius(components.RadiusPill), s.Background(tok.barTrack), s.Overflow(s.Clip)).Children(func() {
						if pct > 0 {
							ui.Box().Style(s.Width(s.Percent(pct)), s.Height(s.Fill), s.Radius(components.RadiusPill), s.Background(fill))
						}
					})
				})
			}
		})
		return
	}

	// Vertical bar chart (time-series / daily activity)
	barH := propFloat(node.Props, "height", 136)
	if barH < 72 {
		barH = 72
	}
	if barH > 260 {
		barH = 260
	}
	showAllValues := len(items) <= 10
	gap := float32(8)
	if len(items) > 16 {
		gap = 3
	} else if len(items) > 10 {
		gap = 5
	}
	labelStride := 1
	if len(items) > 20 {
		labelStride = 4
	} else if len(items) > 12 {
		labelStride = 2
	}

	ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Gap(gap),
			s.Align(s.End),
			s.Padding(6, 4, 0, 4),
		).Children(func() {
			for i, it := range items {
				var hPx float32 = 3
				fill := tok.barTrack
				if maxVal > 0 && it.value > 0 {
					ratio := it.value / maxVal
					hPx = float32(math.Max(6, math.Round(ratio*float64(barH))))
					fill = barFillColor(pal, it.tone, it.highlight)
				}
				showVal := it.valueLabel != "" && (it.highlight || (showAllValues && it.value > 0))
				showLbl := i == 0 || i == len(items)-1 || it.highlight || i%labelStride == 0

				ui.Column().Key(fmt.Sprintf("%s-v-%d", key, i)).Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Align(s.Center),
					s.Gap(5),
				).Children(func() {
					// Top value label slot (fixed height so all baselines align cleanly).
					ui.Box().Style(s.Height(14), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						if showVal {
							col := pal.TextMuted
							wt := components.WeightRegular
							if it.highlight {
								col = toneTextColor(pal, contractsdui.ToneAccent)
								wt = components.WeightMedium
							}
							ui.Text(it.valueLabel).Style(
								s.FontSize(10),
								s.FontWeight(wt),
								s.FontFeatures(components.TabularNums),
								s.TextColor(col),
								s.SingleLine(true),
							)
						}
					})
					// Bar plot column
					ui.Column().Style(
						s.Width(s.Fill),
						s.Height(barH),
						s.Justify(s.End),
						s.Align(s.Center),
						s.BorderWidth(0, 0, 1, 0),
						s.BorderColor(pal.BorderSubtle),
						s.Padding(0, 0, 2, 0),
					).Children(func() {
						barW := s.Percent(62)
						if len(items) > 14 {
							barW = s.Percent(78)
						}
						ui.Box().Style(
							s.Width(barW),
							s.MaxWidth(34),
							s.Height(hPx),
							s.Radius(5),
							s.Background(fill),
						)
					})
					// X-axis label
					lblCol := pal.TextMuted
					lblWt := components.WeightRegular
					if it.highlight {
						lblCol = pal.Text
						lblWt = components.WeightMedium
					}
					lblTxt := " "
					if showLbl {
						lblTxt = it.label
					}
					ui.Text(lblTxt).Style(
						s.FontSize(10.5),
						s.FontWeight(lblWt),
						s.FontFeatures(components.TabularNums),
						s.TextColor(lblCol),
						s.SingleLine(true),
					)
				})
			}
		})
	})
}

type stackedSegmentDatum struct {
	label   string
	value   float64
	color   string
	tone    contractsdui.Tone
	tooltip string
}

func parseStackedBarSegments(props map[string]any, locale string) []stackedSegmentDatum {
	if props == nil {
		return nil
	}
	raw, ok := props["segments"].([]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make([]stackedSegmentDatum, 0, len(raw))
	for _, entry := range raw {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		val := float64(propFloat(m, "value", 0))
		if val <= 0 {
			continue
		}
		out = append(out, stackedSegmentDatum{
			label:   resolveAnyString(m["label"], locale),
			value:   val,
			color:   strings.TrimSpace(resolveAnyString(m["color"], locale)),
			tone:    contractsdui.Tone(strings.ToLower(strings.TrimSpace(resolveAnyString(m["tone"], locale)))),
			tooltip: resolveAnyString(m["tooltip"], locale),
		})
	}
	return out
}

func renderStackedBarNode(opts RenderOptions, node contractsdui.UINode, key string) {
	pal := opts.Palette
	tok := mesoSDUITokens()
	barH := propFloat(node.Props, "height", 7)
	if barH < 4 {
		barH = 4
	}
	if barH > 20 {
		barH = 20
	}
	segs := parseStackedBarSegments(node.Props, opts.Locale)
	total := float64(propFloat(node.Props, "total", 0))
	sum := 0.0
	for _, seg := range segs {
		sum += seg.value
	}
	ui.Row().Key(key).Style(
		s.Width(s.Fill),
		s.Height(barH),
		s.Radius(components.RadiusPill),
		s.Background(tok.barTrack),
		s.Overflow(s.Clip),
		s.Gap(2),
		s.Align(s.Stretch),
	).Children(func() {
		if len(segs) == 0 || sum <= 0 {
			return
		}
		for i, seg := range segs {
			fill, ok := parseHexColor(seg.color)
			if !ok {
				fill = barFillColor(pal, seg.tone, true)
			}
			box := ui.Box().Key(fmt.Sprintf("%s-s%d", key, i)).Style(
				s.Grow(float32(seg.value)),
				s.MinWidth(3),
				s.Height(s.Fill),
				s.Radius(components.RadiusPill),
				s.Background(fill),
			)
			tip := seg.tooltip
			if tip == "" {
				tip = seg.label
			}
			if tip != "" {
				box.Tooltip(tip)
			}
		}
		if total > sum {
			ui.Box().Key(key+"-rem").Style(
				s.Grow(float32(total-sum)),
				s.MinWidth(0),
				s.Height(s.Fill),
			)
		}
	})
}

type capsuleSegSpec struct {
	text         string
	metricKey    string
	tone         contractsdui.Tone
	color        s.Color
	hasColor     bool
	dotColor     s.Color
	hasDot       bool
	dotPulse     bool
	ringPct      float64
	hasRing      bool
	ringColor    s.Color
	hasRingColor bool
	divider      bool
	primary      bool
	muted        bool
}

var (
	capsuleRingTrackOnce sync.Once
	capsuleRingTrackSVG  *ui.SVG
	capsuleRingArcCache  sync.Map // int (1..100) -> *ui.SVG
	folderPickerOnce     sync.Once
	folderPickerIconSVG  *ui.SVG
)

func folderPickerSVG() *ui.SVG {
	folderPickerOnce.Do(func() {
		svg, _ := ui.ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round"><path d="M3.2 6.6a2.2 2.2 0 0 1 2.2-2.2h4.2l2.0 2.4h7.0a2.2 2.2 0 0 1 2.2 2.2v8.4a2.2 2.2 0 0 1-2.2 2.2H5.4a2.2 2.2 0 0 1-2.2-2.2V6.6z"/></svg>`))
		folderPickerIconSVG = svg
	})
	return folderPickerIconSVG
}

func capsuleRingTrack() *ui.SVG {
	capsuleRingTrackOnce.Do(func() {
		svg, _ := ui.ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2.1"><circle cx="8" cy="8" r="5.6"/></svg>`))
		capsuleRingTrackSVG = svg
	})
	return capsuleRingTrackSVG
}

func capsuleRingArc(pct int) *ui.SVG {
	if pct <= 0 {
		return nil
	}
	if pct >= 100 {
		return capsuleRingTrack()
	}
	if v, ok := capsuleRingArcCache.Load(pct); ok {
		return v.(*ui.SVG)
	}
	theta := float64(pct) / 100.0 * 2.0 * math.Pi
	ex := 8.0 + 5.6*math.Sin(theta)
	ey := 8.0 - 5.6*math.Cos(theta)
	largeArc := 0
	if pct > 50 {
		largeArc = 1
	}
	src := fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round"><path d="M8 2.4 A5.6 5.6 0 %d 1 %.3f %.3f"/></svg>`,
		largeArc, ex, ey,
	)
	svg, err := ui.ParseSVG([]byte(src))
	if err != nil {
		return nil
	}
	capsuleRingArcCache.Store(pct, svg)
	return svg
}

func renderCapsuleRing(pal components.Palette, key string, pct float64, col s.Color) {
	ipct := int(math.Round(math.Max(0, math.Min(100, pct))))
	track := capsuleRingTrack()
	arc := capsuleRingArc(ipct)
	if track == nil {
		return
	}
	ui.Box().Key(key).Style(s.Width(13), s.Height(13), s.NoShrink(true)).Children(func() {
		ui.Icon(track).Style(
			s.Position(s.Absolute),
			s.Top(0),
			s.Left(0),
			s.FontSize(13),
			s.TextColor(pal.TextMuted.Alpha(0.28)),
		)
		if arc != nil {
			ui.Icon(arc).Style(
				s.Position(s.Absolute),
				s.Top(0),
				s.Left(0),
				s.FontSize(13),
				s.TextColor(col),
			)
		}
	})
}

func parseOptionalFloat(props map[string]any, key string) (float64, bool) {
	if props == nil {
		return 0, false
	}
	v, ok := props[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func parseLeadingPercent(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if !strings.HasSuffix(s, "%") {
		return 0, false
	}
	numStr := strings.TrimSpace(strings.TrimSuffix(s, "%"))
	if numStr == "" {
		return 0, false
	}
	var val float64
	if _, err := fmt.Sscanf(numStr, "%f", &val); err != nil {
		return 0, false
	}
	return val, true
}

func parseCapsuleSegments(props map[string]any, locale string) []capsuleSegSpec {
	if props == nil {
		return nil
	}
	raw, ok := props["segments"].([]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make([]capsuleSegSpec, 0, len(raw))
	for _, entry := range raw {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		txt := resolveAnyString(m["text"], locale)
		if txt == "" {
			continue
		}
		col, hasCol := parseHexColor(resolveAnyString(m["color"], locale))
		dot, hasDot := parseHexColor(resolveAnyString(m["dot_color"], locale))
		rp, hasRing := parseOptionalFloat(m, "ring_percent")
		rc, hasRingCol := parseHexColor(resolveAnyString(m["ring_color"], locale))
		mk := normalizeMetricKey(resolveAnyString(m["metric_key"], locale))
		if mk == "" && hasDot && looksLikeLegacyRunningSegment(txt) {
			// Seamless backwards compatibility for older un-rebuilt plugin binaries
			// that emit a running-count dot segment without explicit metric_key.
			mk = contractsdui.MetricKeyRunningCount
		}
		_, hasExplicitDotPulse := m["dot_pulse"]
		dotPulse := propBool(m, "dot_pulse", false)
		if !hasExplicitDotPulse && hasDot && mk == contractsdui.MetricKeyRunningCount {
			dotPulse = true
		}
		out = append(out, capsuleSegSpec{
			text:         txt,
			metricKey:    mk,
			tone:         contractsdui.Tone(strings.ToLower(strings.TrimSpace(resolveAnyString(m["tone"], locale)))),
			color:        col,
			hasColor:     hasCol,
			dotColor:     dot,
			hasDot:       hasDot,
			dotPulse:     dotPulse,
			ringPct:      rp,
			hasRing:      hasRing,
			ringColor:    rc,
			hasRingColor: hasRingCol,
			divider:      propBool(m, "divider", false),
			primary:      propBool(m, "primary", false),
			muted:        propBool(m, "muted", false),
		})
	}
	return out
}

func normalizeMetricKey(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func looksLikeLegacyRunningSegment(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	return strings.Contains(trimmed, "运行") || strings.Contains(lower, "running")
}

func filterCapsuleSegments(segs []capsuleSegSpec, claimed map[string]bool) []capsuleSegSpec {
	if len(segs) == 0 || len(claimed) == 0 {
		return segs
	}
	filtered := make([]capsuleSegSpec, 0, len(segs))
	for _, seg := range segs {
		if seg.metricKey != "" && claimed[seg.metricKey] {
			continue
		}
		filtered = append(filtered, seg)
	}
	return filtered
}

func capsuleMetricKeys(pluginID string, node *contractsdui.UINode) []string {
	if node == nil {
		return nil
	}
	var keys []string
	add := func(raw string) {
		k := normalizeMetricKey(raw)
		if k == "" {
			return
		}
		for _, existing := range keys {
			if existing == k {
				return
			}
		}
		keys = append(keys, k)
	}
	if node.Props != nil {
		if raw, ok := node.Props["metric_key"].(string); ok {
			add(raw)
		}
		switch rawList := node.Props["metric_keys"].(type) {
		case []string:
			for _, item := range rawList {
				add(item)
			}
		case []any:
			for _, item := range rawList {
				if sVal, ok := item.(string); ok {
					add(sVal)
				}
			}
		}
	}
	if len(keys) == 0 && node.Kind == contractsdui.NodeButton && strings.EqualFold(propString(node.Props, "variant", ""), "capsule") {
		// Legacy compatibility for older official plugin binaries that haven't
		// declared metric_key yet.
		switch {
		case pluginID == "mycode-live-tasks" || node.ID == "lt-topbar-cap":
			add(contractsdui.MetricKeyRunningCount)
		case pluginID == "mycode-context-window" || node.ID == "cw-topbar-ctx":
			add(contractsdui.MetricKeyContextUsage)
		}
	}
	return keys
}

func allMetricsClaimed(keys []string, claimed map[string]bool) bool {
	if len(keys) == 0 || len(claimed) == 0 {
		return false
	}
	for _, k := range keys {
		if !claimed[k] {
			return false
		}
	}
	return true
}

// IsTopBarSlotHidden reports whether a top-bar slot contribution should be
// omitted from the status strip because it explicitly requested hidden=true or
// because every metric it renders has already been claimed by higher-priority
// sibling plugins (and no fallback_label was provided).
func IsTopBarSlotHidden(pluginID string, root *contractsdui.UINode, locale string, claimed map[string]bool) bool {
	if root == nil {
		return true
	}
	if root.Props != nil {
		if hidden, _ := root.Props["hidden"].(bool); hidden {
			return true
		}
	}
	if root.Kind != contractsdui.NodeButton || !strings.EqualFold(propString(root.Props, "variant", locale), "capsule") {
		return false
	}
	if len(claimed) == 0 {
		return false
	}
	fallbackLbl := strings.TrimSpace(propString(root.Props, "fallback_label", locale))
	rawSegs := parseCapsuleSegments(root.Props, locale)
	if len(rawSegs) > 0 {
		filtered := filterCapsuleSegments(rawSegs, claimed)
		return len(filtered) == 0 && fallbackLbl == ""
	}
	keys := capsuleMetricKeys(pluginID, root)
	return allMetricsClaimed(keys, claimed) && fallbackLbl == ""
}

// CollectTopBarClaimedMetrics records every metric_key displayed by a visible
// top-bar slot subtree into out so lower-priority sibling plugins can omit
// duplicate metrics automatically.
func CollectTopBarClaimedMetrics(pluginID string, root *contractsdui.UINode, locale string, out map[string]bool) {
	if root == nil || out == nil {
		return
	}
	var walk func(n *contractsdui.UINode, depth int)
	walk = func(n *contractsdui.UINode, depth int) {
		if n == nil || depth > 4 {
			return
		}
		if n.Props != nil {
			if hidden, _ := n.Props["hidden"].(bool); hidden {
				return
			}
		}
		if n.Kind == contractsdui.NodeButton && strings.EqualFold(propString(n.Props, "variant", locale), "capsule") {
			for _, k := range capsuleMetricKeys(pluginID, n) {
				out[k] = true
			}
			for _, seg := range parseCapsuleSegments(n.Props, locale) {
				if seg.metricKey != "" {
					out[seg.metricKey] = true
				}
			}
		}
		for i := range n.Children {
			walk(&n.Children[i], depth+1)
		}
	}
	walk(root, 0)
}

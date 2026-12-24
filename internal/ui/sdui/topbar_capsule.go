package sdui

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"mycode/internal/components"
	contractsdui "mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type resolvedCapsuleSegment struct {
	text      string
	textColor s.Color
	divider   bool
	hasRing   bool
	ringPct   float64
	ringColor s.Color
	hasDot    bool
	dotColor  s.Color
	dotPulse  bool
}

type resolvedCapsuleModel struct {
	hidden       bool
	isCapsule    bool
	key          string
	actionID     string
	disabled     bool
	tooltip      string
	accessLabel  string
	displayLabel string
	fg           s.Color
	hasRing      bool
	ringPct      float64
	ringColor    s.Color
	hasDot       bool
	dotColor     s.Color
	dotPulse     bool
	segs         []resolvedCapsuleSegment
}

func resolveCapsuleModel(opts RenderOptions, node *contractsdui.UINode, pal components.Palette) resolvedCapsuleModel {
	if node == nil || node.Kind != contractsdui.NodeButton {
		return resolvedCapsuleModel{}
	}
	variant := strings.ToLower(propString(node.Props, "variant", opts.Locale))
	if variant != "capsule" {
		return resolvedCapsuleModel{}
	}
	// Folder-picker buttons stay on the general RenderNode path.
	if strings.EqualFold(strings.TrimSpace(propString(node.Props, "picker", opts.Locale)), "folder") {
		return resolvedCapsuleModel{}
	}
	if node.Props != nil {
		if hidden, _ := node.Props["hidden"].(bool); hidden {
			return resolvedCapsuleModel{hidden: true, isCapsule: true}
		}
	}

	label := propString(node.Props, "label", opts.Locale)
	disabled := propBool(node.Props, "disabled", false)
	tooltip := propString(node.Props, "tooltip", opts.Locale)
	fg := pal.TextSecondary
	if node.Tone != "" && node.Tone != contractsdui.ToneNeutral {
		_, fg = toneColors(pal, node.Tone)
	}
	dotCol, hasDot := parseHexColor(propString(node.Props, "dot_color", opts.Locale))
	if !hasDot {
		if rawTone := strings.TrimSpace(propString(node.Props, "dot_tone", opts.Locale)); rawTone != "" {
			hasDot = true
			switch contractsdui.Tone(strings.ToLower(rawTone)) {
			case contractsdui.ToneWarning:
				dotCol = pal.Warning
			case contractsdui.ToneDanger:
				dotCol = pal.Danger
			case contractsdui.ToneSuccess:
				dotCol = pal.Success
			case contractsdui.ToneAccent:
				dotCol = pal.Link
			default:
				dotCol = pal.TextMuted
			}
		}
	}
	dotPulse := propBool(node.Props, "dot_pulse", false)
	if node.Props != nil {
		if _, explicit := node.Props["dot_pulse"]; !explicit && hasDot &&
			(opts.PluginID == "mycode-live-tasks" || node.ID == "lt-topbar-cap") &&
			strings.EqualFold(propString(node.Props, "dot_tone", opts.Locale), string(contractsdui.ToneWarning)) {
			dotPulse = true
		}
	}
	ringPct, hasRing := parseOptionalFloat(node.Props, "ring_percent")
	ringCol, hasRingCol := parseHexColor(propString(node.Props, "ring_color", opts.Locale))
	displayLabel := label
	if !hasRing && strings.HasPrefix(displayLabel, "◎ ") {
		trimmed := strings.TrimSpace(strings.TrimPrefix(displayLabel, "◎ "))
		if pct, ok := parseLeadingPercent(trimmed); ok {
			hasRing = true
			ringPct = pct
			displayLabel = trimmed
			hasDot = false
			if pct < 60 && node.Tone == contractsdui.ToneAccent {
				fg = pal.TextSecondary
			}
		}
	}
	if hasRing && !hasRingCol {
		if ringPct <= 0 {
			ringCol = pal.TextMuted
		} else if node.Tone != "" && node.Tone != contractsdui.ToneNeutral {
			ringCol = fg
		} else {
			ringCol = pal.Success
		}
	}

	rawSegs := parseCapsuleSegments(node.Props, opts.Locale)
	filtered := filterCapsuleSegments(rawSegs, opts.ClaimedMetrics)
	dedupedAllSegs := len(rawSegs) > 0 && len(filtered) == 0
	dedupedSingleMetric := len(rawSegs) == 0 && allMetricsClaimed(capsuleMetricKeys(opts.PluginID, node), opts.ClaimedMetrics)
	accessLabel := label
	if dedupedAllSegs || dedupedSingleMetric {
		fallbackLbl := strings.TrimSpace(propString(node.Props, "fallback_label", opts.Locale))
		if fallbackLbl == "" {
			return resolvedCapsuleModel{hidden: true, isCapsule: true}
		}
		displayLabel = fallbackLbl
		accessLabel = fallbackLbl
		hasDot = false
		hasRing = false
		dotPulse = false
		fg = pal.TextSecondary
		filtered = nil
	} else if len(filtered) > 0 && len(filtered) < len(rawSegs) {
		remTexts := make([]string, 0, len(filtered))
		for _, seg := range filtered {
			remTexts = append(remTexts, seg.text)
		}
		accessLabel = strings.Join(remTexts, " · ")
	}

	segs := make([]resolvedCapsuleSegment, 0, len(filtered))
	for _, seg := range filtered {
		rc := pal.TextMuted
		if seg.hasRingColor {
			rc = seg.ringColor
		} else if seg.hasColor {
			rc = seg.color
		} else if seg.tone != "" && seg.tone != contractsdui.ToneNeutral {
			_, rc = toneColors(pal, seg.tone)
		} else if seg.ringPct > 0 {
			rc = pal.Success
		}
		segCol := pal.TextSecondary
		if seg.hasColor {
			segCol = seg.color
		} else if seg.tone != "" && seg.tone != contractsdui.ToneNeutral {
			_, segCol = toneColors(pal, seg.tone)
		} else if seg.muted {
			segCol = pal.TextMuted
		} else if seg.primary {
			segCol = pal.Text
		}
		segs = append(segs, resolvedCapsuleSegment{
			text:      seg.text,
			textColor: segCol,
			divider:   seg.divider,
			hasRing:   seg.hasRing,
			ringPct:   seg.ringPct,
			ringColor: rc,
			hasDot:    seg.hasDot,
			dotColor:  seg.dotColor,
			dotPulse:  seg.dotPulse,
		})
	}

	return resolvedCapsuleModel{
		isCapsule:    true,
		key:          nodeKey(opts, *node, "root"),
		actionID:     node.ActionID,
		disabled:     disabled,
		tooltip:      tooltip,
		accessLabel:  accessLabel,
		displayLabel: displayLabel,
		fg:           fg,
		hasRing:      hasRing,
		ringPct:      ringPct,
		ringColor:    ringCol,
		hasDot:       hasDot,
		dotColor:     dotCol,
		dotPulse:     dotPulse,
		segs:         segs,
	}
}

func (m resolvedCapsuleModel) shapeKey(hasPrev bool, allowTooltip bool) string {
	var sb strings.Builder
	sb.WriteString("cap|")
	if hasPrev {
		sb.WriteByte('1')
	} else {
		sb.WriteByte('0')
	}
	sb.WriteByte('|')
	sb.WriteString(m.key)
	sb.WriteByte('|')
	sb.WriteString(m.actionID)
	sb.WriteByte('|')
	if m.disabled {
		sb.WriteByte('d')
	} else {
		sb.WriteByte('e')
	}
	if allowTooltip && m.tooltip != "" {
		sb.WriteByte('t')
	} else {
		sb.WriteByte('n')
	}
	if len(m.segs) > 0 {
		sb.WriteString("|s:")
		sb.WriteString(strconv.Itoa(len(m.segs)))
		for _, seg := range m.segs {
			sb.WriteByte(',')
			writeBoolBit(&sb, seg.divider)
			writeBoolBit(&sb, seg.hasRing)
			writeBoolBit(&sb, seg.hasDot)
			writeBoolBit(&sb, seg.dotPulse)
			if seg.hasDot && seg.dotPulse {
				writeColorTag(&sb, seg.dotColor)
			}
		}
		return sb.String()
	}
	sb.WriteString("|1:")
	writeBoolBit(&sb, m.hasRing)
	writeBoolBit(&sb, m.hasDot)
	writeBoolBit(&sb, m.dotPulse)
	if m.hasDot && m.dotPulse {
		writeColorTag(&sb, m.dotColor)
	}
	return sb.String()
}

func writeBoolBit(sb *strings.Builder, v bool) {
	if v {
		sb.WriteByte('1')
	} else {
		sb.WriteByte('0')
	}
}

func writeColorTag(sb *strings.Builder, c s.Color) {
	sb.WriteByte('#')
	sb.WriteString(strconv.FormatUint(uint64(c.R), 16))
	sb.WriteByte('.')
	sb.WriteString(strconv.FormatUint(uint64(c.G), 16))
	sb.WriteByte('.')
	sb.WriteString(strconv.FormatUint(uint64(c.B), 16))
	sb.WriteByte('.')
	sb.WriteString(strconv.FormatUint(uint64(c.A), 16))
}

// renderReactiveCapsuleRing draws the 13x13 circular progress ring and smoothly
// sweeps its arc angle and color whenever pctFn or colFn changes, requesting
// zero frames while at rest and snapping cleanly under ReduceMotion.
func renderReactiveCapsuleRing(pal components.Palette, key string, pctFn func() float64, colFn func() s.Color) {
	animPct := ui.AnimateTo(func() float32 {
		v := pctFn()
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0
		}
		return float32(math.Max(0, math.Min(100, v)))
	}, components.AnimNumeric)
	animCol := ui.AnimateColorTo(colFn, components.AnimFast)
	trackCol := pal.TextMuted.Alpha(0.28)

	ringEl := ui.Box().Key(key).Style(s.Width(13), s.Height(13), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
		diameter := min(r.W, r.H)
		if diameter <= 0 {
			return
		}
		center := r.Center()
		scale := diameter / 16.0
		radius := float32(5.6) * scale
		stroke := float32(2.1) * scale

		track := new(ui.Path).Circle(center.X, center.Y, radius)
		p.StrokePath(track, stroke, trackCol)

		pct := animPct.Peek()
		if pct <= 0.1 {
			return
		}
		col := animCol.Peek()
		if pct >= 99.9 {
			p.StrokePath(track, stroke, col)
			return
		}
		frac := pct / 100.0
		arc := new(ui.Path).Circle(center.X, center.Y, radius).Trim(0, frac).Cap(ui.RoundCap)
		p.Transform(ui.Rotation(-90).Around(center.X, center.Y), func() {
			p.StrokePath(arc, stroke, col)
		})
	})
	ui.Effect(func() {
		_ = animPct.Get()
		_ = animCol.Get()
		ringEl.Repaint()
	})
}

// RenderTopBarSlot mounts a top-bar plugin status slot with structural stability
// so live metric updates (running counts, tok/s, TTFT, context %, quota %) flow
// reactively into already-mounted rolling numeric texts and animated rings
// without tearing down the capsule or flickering open hover previews.
func RenderTopBarSlot(
	opts RenderOptions,
	scope string,
	resolveRoot func() *contractsdui.UINode,
	hasPrevFn func() bool,
	claimedFn func() map[string]bool,
	onCleanup func(),
) {
	pal := opts.Palette
	if opts.State == nil {
		opts.State = NewViewState(opts.ScopeKey, opts.PluginID, opts.ViewID)
	}
	allowTooltip := opts.OnCapsuleHover == nil

	resolveWithClaimed := func() (*contractsdui.UINode, RenderOptions, bool) {
		hasPrev := hasPrevFn != nil && hasPrevFn()
		var claimed map[string]bool
		if claimedFn != nil {
			claimed = claimedFn()
		}
		root := resolveRoot()
		ro := opts
		if len(claimed) > 0 {
			ro.ClaimedMetrics = claimed
		}
		return root, ro, hasPrev
	}

	shapeFn := func() string {
		root, ro, hasPrev := resolveWithClaimed()
		if IsTopBarSlotHidden(ro.PluginID, root, ro.Locale, ro.ClaimedMetrics) {
			return "hidden"
		}
		if err := contractsdui.ValidateTree(root); err == nil {
			m := resolveCapsuleModel(ro, root, pal)
			if m.isCapsule {
				if m.hidden {
					return "hidden"
				}
				return m.shapeKey(hasPrev, allowTooltip)
			}
		}
		if hasPrev {
			return "other|1"
		}
		return "other|0"
	}

	ui.DynamicOn(shapeFn, func(shape string) {
		if onCleanup != nil {
			ui.OnCleanup(onCleanup)
		}
		if shape == "hidden" {
			return
		}
		if strings.HasPrefix(shape, "other|") {
			ui.Dynamic(func() {
				root, ro, hasPrev := resolveWithClaimed()
				if IsTopBarSlotHidden(ro.PluginID, root, ro.Locale, ro.ClaimedMetrics) {
					return
				}
				ui.Row().Key("slot-inline-"+scope).Style(s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
					if hasPrev {
						ui.Box().Key("topbar-plugin-sep-"+ro.PluginID).Style(
							s.Width(1),
							s.Height(11),
							s.Background(pal.Border),
							s.NoShrink(true),
						)
					}
					RenderNode(ro, root)
				})
			})
			return
		}

		// Retained reactive capsule: structure matches shape, values stream in-place.
		readModel := func() resolvedCapsuleModel {
			root, ro, _ := resolveWithClaimed()
			return resolveCapsuleModel(ro, root, pal)
		}
		initial := ui.Untrack(readModel)
		hasPrev := strings.HasPrefix(shape, "cap|1|")
		key := initial.key
		actionID := initial.actionID
		disabled := initial.disabled
		isCapActive := func() bool {
			return opts.IsCapsuleActive != nil && opts.IsCapsuleActive()
		}

		ui.Row().Key("slot-inline-"+scope).Style(s.Align(s.Center), s.Gap(2), s.NoShrink(true)).Children(func() {
			if hasPrev {
				ui.Box().Key("topbar-plugin-sep-"+opts.PluginID).Style(
					s.Width(1),
					s.Height(11),
					s.Background(pal.Border),
					s.NoShrink(true),
				)
			}
			btn := ui.ButtonBase().
				Key(key).
				Label(func() string { return readModel().accessLabel }).
				Style(
					s.Height(24),
					s.Padding(0, 8),
					s.Radius(components.RadiusPill),
					s.Gap(5),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.NoShrink(true),
					s.Cursor(s.CursorPointer),
					s.ZIndex(func() int {
						if isCapActive() {
							return 0
						}
						return 1
					}),
					s.Dynamic(func() s.Attr {
						if isCapActive() {
							return s.Background(s.Transparent)
						}
						return s.Of(
							s.Background(s.Transparent),
							s.Hover(s.Background(pal.SurfaceHover)),
						)
					}),
					components.PressScale(0.97),
					components.HoverTransition,
				).
				OnHover(func(in bool) {
					if !disabled && opts.OnCapsuleHover != nil {
						opts.OnCapsuleHover(actionID, in)
					}
				})
			if allowTooltip && initial.tooltip != "" {
				btn.Tooltip(func() string { return readModel().tooltip })
			}
			if !disabled {
				btn.OnClick(func() { fireAction(opts, actionID) })
			}
			btn.Children(func() {
				ui.Show(isCapActive, func() {
					ui.Box().Key("topbar-cap-pill").PassThrough(true).Style(
						s.Position(s.Absolute),
						s.Left(0),
						s.Top(0),
						s.Right(0),
						s.Bottom(0),
						s.ZIndex(-1),
						s.Radius(components.RadiusPill),
						s.Background(pal.SurfaceActive),
						s.BorderWidth(1),
						s.BorderColor(pal.BorderStrong),
						s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: pal.ShadowSoft}),
						components.MatchPillTransition(topbarCapsuleMatch{}),
					)
				})
				if len(initial.segs) > 0 {
					for i, initSeg := range initial.segs {
						si := i
						if si > 0 && initSeg.divider {
							ui.Box().Key(fmt.Sprintf("%s-div-%d", key, si)).Style(
								s.Width(1),
								s.Height(11),
								s.Background(pal.Border),
								s.NoShrink(true),
							)
						}
						if initSeg.hasRing {
							renderReactiveCapsuleRing(
								pal,
								fmt.Sprintf("%s-ring-%d", key, si),
								func() float64 {
									m := readModel()
									if si < len(m.segs) {
										return m.segs[si].ringPct
									}
									return 0
								},
								func() s.Color {
									m := readModel()
									if si < len(m.segs) {
										return m.segs[si].ringColor
									}
									return pal.TextMuted
								},
							)
						} else if initSeg.hasDot {
							if initSeg.dotPulse {
								components.BreathingDot(fmt.Sprintf("%s-dot-pulse-%d", key, si), initSeg.dotColor, 6)
							} else {
								ui.Box().Key(fmt.Sprintf("%s-dot-%d", key, si)).Style(
									s.Width(6),
									s.Height(6),
									s.Radius(components.RadiusPill),
									s.Background(func() s.Color {
										m := readModel()
										if si < len(m.segs) {
											return m.segs[si].dotColor
										}
										return initSeg.dotColor
									}),
									components.ColorTransition,
									s.NoShrink(true),
								)
							}
						}
						ui.Text(func() string {
							m := readModel()
							if si < len(m.segs) {
								return m.segs[si].text
							}
							return ""
						}).Key(fmt.Sprintf("%s-seg-%d", key, si)).
							ContentTransition(components.NumericContentTransition).
							Style(
								s.FontSize(11.5),
								s.FontWeight(components.WeightRegular),
								s.FontFeatures(components.TabularNums),
								s.TextColor(func() s.Color {
									m := readModel()
									if si < len(m.segs) {
										return m.segs[si].textColor
									}
									return pal.TextSecondary
								}),
								components.ColorTransition,
								s.SingleLine(true),
							)
					}
					return
				}
				if initial.hasRing {
					renderReactiveCapsuleRing(
						pal,
						key+"-ring",
						func() float64 { return readModel().ringPct },
						func() s.Color { return readModel().ringColor },
					)
				} else if initial.hasDot {
					if initial.dotPulse {
						components.BreathingDot(key+"-dot-pulse", initial.dotColor, 6)
					} else {
						ui.Box().Key(key + "-dot").Style(
							s.Width(6),
							s.Height(6),
							s.Radius(components.RadiusPill),
							s.Background(func() s.Color { return readModel().dotColor }),
							components.ColorTransition,
							s.NoShrink(true),
						)
					}
				}
				ui.Text(func() string { return readModel().displayLabel }).
					Key(key + "-lbl").
					ContentTransition(components.NumericContentTransition).
					Style(
						s.FontSize(11.5),
						s.FontWeight(components.WeightRegular),
						s.FontFeatures(components.TabularNums),
						s.TextColor(func() s.Color { return readModel().fg }),
						components.ColorTransition,
						s.SingleLine(true),
					)
			})
		})
	})
}

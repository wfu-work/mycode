package sdui

import (
	"fmt"
	"strings"

	"mycode/internal/components"
	contractsdui "mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func renderInputNode(opts RenderOptions, node contractsdui.UINode, pathID string, depth int, pal components.Palette, key string) bool {
	switch node.Kind {
	// ---------------- Interactive & Form Primitives (6) ----------------
	case contractsdui.NodeButton:
		label := propString(node.Props, "label", opts.Locale)
		variant := strings.ToLower(propString(node.Props, "variant", opts.Locale))
		disabled := propBool(node.Props, "disabled", false)
		tooltip := propString(node.Props, "tooltip", opts.Locale)
		var btn ui.Element
		switch variant {
		case "capsule":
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
			// Seamlessly upgrade legacy "◎ 30%" context labels into the vector circular ring icon
			// and suppress duplicate dot indicators even before older plugin binaries are rebuilt.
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
			segs := filterCapsuleSegments(rawSegs, opts.ClaimedMetrics)
			dedupedAllSegs := len(rawSegs) > 0 && len(segs) == 0
			dedupedSingleMetric := len(rawSegs) == 0 && allMetricsClaimed(capsuleMetricKeys(opts.PluginID, &node), opts.ClaimedMetrics)
			accessLabel := label
			if dedupedAllSegs || dedupedSingleMetric {
				fallbackLbl := strings.TrimSpace(propString(node.Props, "fallback_label", opts.Locale))
				if fallbackLbl == "" {
					return true
				}
				displayLabel = fallbackLbl
				accessLabel = fallbackLbl
				hasDot = false
				hasRing = false
				fg = pal.TextSecondary
			} else if len(segs) > 0 && len(segs) < len(rawSegs) {
				remTexts := make([]string, 0, len(segs))
				for _, seg := range segs {
					remTexts = append(remTexts, seg.text)
				}
				accessLabel = strings.Join(remTexts, " · ")
			}
			isCapActive := func() bool {
				return opts.IsCapsuleActive != nil && opts.IsCapsuleActive()
			}
			btn = ui.ButtonBase().Key(key).Label(accessLabel).Style(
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
			).OnHover(func(in bool) {
				if !disabled && opts.OnCapsuleHover != nil {
					opts.OnCapsuleHover(node.ActionID, in)
				}
			}).Children(func() {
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
				if len(segs) > 0 {
					for si, seg := range segs {
						if si > 0 && seg.divider {
							ui.Box().Key(fmt.Sprintf("%s-div-%d", key, si)).Style(
								s.Width(1),
								s.Height(11),
								s.Background(pal.Border),
								s.NoShrink(true),
							)
						}
						if seg.hasRing {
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
							renderCapsuleRing(pal, fmt.Sprintf("%s-ring-%d", key, si), seg.ringPct, rc)
						} else if seg.hasDot {
							if seg.dotPulse {
								components.BreathingDot(fmt.Sprintf("%s-dot-pulse-%d", key, si), seg.dotColor, 6)
							} else {
								ui.Box().Key(fmt.Sprintf("%s-dot-%d", key, si)).Style(
									s.Width(6),
									s.Height(6),
									s.Radius(components.RadiusPill),
									s.Background(seg.dotColor),
									s.NoShrink(true),
								)
							}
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
						txtAttrs := []s.Attr{
							s.FontSize(11.5),
							s.FontWeight(components.WeightRegular),
							s.FontFeatures(components.TabularNums),
							s.TextColor(segCol),
							s.SingleLine(true),
						}
						ui.Text(seg.text).Key(fmt.Sprintf("%s-seg-%d", key, si)).ContentTransition(components.NumericContentTransition).Style(txtAttrs...)
					}
					return
				}
				if hasRing {
					renderCapsuleRing(pal, key+"-ring", ringPct, ringCol)
				} else if hasDot {
					if dotPulse {
						components.BreathingDot(key+"-dot-pulse", dotCol, 6)
					} else {
						ui.Box().Key(key+"-dot").Style(
							s.Width(6),
							s.Height(6),
							s.Radius(components.RadiusPill),
							s.Background(dotCol),
							s.NoShrink(true),
						)
					}
				}
				ui.Text(displayLabel).ContentTransition(components.NumericContentTransition).Style(
					s.FontSize(11.5),
					s.FontWeight(components.WeightRegular),
					s.FontFeatures(components.TabularNums),
					s.TextColor(fg),
					s.SingleLine(true),
				)
			})
		case "pill":
			active := propBool(node.Props, "active", false)
			bg, fg := pal.SurfaceMuted, pal.TextSecondary
			borderCol := pal.BorderSubtle
			if active {
				tone := node.Tone
				if tone == "" || tone == contractsdui.ToneNeutral {
					tone = contractsdui.ToneAccent
				}
				bg, fg = toneColors(pal, tone)
				borderCol = fg.Alpha(0.32)
			}
			btn = ui.ButtonBase().Key(key).Label(label).Style(
				s.Height(24),
				s.Padding(0, 9),
				s.Radius(components.RadiusPill),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
				s.Background(bg),
				s.BorderWidth(1),
				s.BorderColor(borderCol),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.PressScale(0.96),
				components.HoverTransition,
			).Children(func() {
				ui.Text(label).Style(
					s.FontSize(11.5),
					s.FontWeight(components.WeightMedium),
					s.FontFeatures(components.TabularNums),
					s.TextColor(fg),
					s.SingleLine(true),
				)
			})
		case "inline":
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
			inlineAttrs := []s.Attr{
				s.Padding(2, 4),
				s.Radius(6),
				s.Gap(6),
				s.Align(s.Center),
				s.Justify(s.Start),
				s.MinWidth(0),
				s.Shrink(1),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.PressScale(0.985),
				components.HoverTransition,
			}
			if propBool(node.Props, "grow", false) {
				inlineAttrs = append(inlineAttrs, s.Grow(1))
			}
			btn = ui.ButtonBase().Key(key).Label(label).Style(inlineAttrs...).Children(func() {
				if hasDot {
					ui.Box().Style(
						s.Width(7),
						s.Height(7),
						s.Radius(components.RadiusPill),
						s.Background(dotCol),
						s.NoShrink(true),
					)
				}
				ui.Text(label).Style(
					s.FontSize(12.5),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.Text),
					s.SingleLine(true),
					s.MinWidth(0),
					s.Shrink(1),
				)
			})
		case "danger_compact":
			btn = ui.ButtonBase().Key(key).Label(label).Style(
				s.Height(22),
				s.Padding(0, 7),
				s.Radius(6),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.DangerBg)),
				components.PressScale(0.96),
				components.HoverTransition,
			).Children(func() {
				ui.Text(label).Style(
					s.FontSize(11.5),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.Danger),
					s.SingleLine(true),
				)
			})
		case "icon":
			tok := mesoSDUITokens()
			active := propBool(node.Props, "active", false)
			iconName := propString(node.Props, "icon", opts.Locale)
			fg := pal.TextSecondary
			bg := s.Transparent
			if active {
				bg = tok.accentBg
				fg = tok.accentFg
			} else if node.Tone != "" && node.Tone != contractsdui.ToneNeutral {
				_, fg = toneColors(pal, node.Tone)
			}
			iconAttrs := []s.Attr{
				s.Width(24),
				s.Height(24),
				s.Radius(6),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
				s.Background(bg),
			}
			if disabled {
				iconAttrs = append(iconAttrs, s.Opacity(0.42), s.Cursor(s.CursorDefault))
			} else {
				iconAttrs = append(iconAttrs, s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.SurfaceHover)), components.PressScale(0.94), components.HoverTransition)
			}
			accessLbl := label
			if accessLbl == "" {
				accessLbl = tooltip
			}
			if accessLbl == "" {
				accessLbl = iconName
			}
			btn = ui.ButtonBase().Key(key).Label(accessLbl).Style(iconAttrs...).Children(func() {
				if svg, _, ok := resolveSDUIIcon(iconName, pal); ok {
					ui.Icon(svg).Style(s.FontSize(13), s.TextColor(fg))
				} else if label != "" {
					ui.Text(label).Style(s.FontSize(12), s.TextColor(fg), s.SingleLine(true))
				}
			})
		case "primary":
			var primSVG *ui.SVG
			if svg, _, ok := resolveSDUIIcon(propString(node.Props, "icon", opts.Locale), pal); ok {
				primSVG = svg
			}
			btn = components.PrimaryButton(pal, label, primSVG)
		case "accent":
			var accSVG *ui.SVG
			if svg, _, ok := resolveSDUIIcon(propString(node.Props, "icon", opts.Locale), pal); ok {
				accSVG = svg
			}
			btn = ui.ButtonBase().Key(key).Label(label).Style(
				s.Padding(7, 13),
				s.Radius(components.RadiusControl),
				s.Background(s.LightDark(s.Hex("#1677FF"), s.Hex("#2563EB"))),
				s.Hover(s.Background(s.LightDark(s.Hex("#0958D9"), s.Hex("#1D4ED8")))),
				s.Gap(6),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
				s.Cursor(s.CursorPointer),
				components.PressScale(0.97),
				components.HoverTransition,
			).Children(func() {
				if accSVG != nil {
					ui.Icon(accSVG).Style(s.FontSize(13.5), s.TextColor(s.Hex("#FFFFFF")), s.NoShrink(true))
				}
				ui.Text(label).Style(s.FontSize(12.5), s.FontWeight(components.WeightMedium), s.TextColor(s.Hex("#FFFFFF")), s.SingleLine(true))
			})
		case "danger_outline":
			var dSVG *ui.SVG
			if svg, _, ok := resolveSDUIIcon(propString(node.Props, "icon", opts.Locale), pal); ok {
				dSVG = svg
			}
			btn = ui.ButtonBase().Key(key).Label(label).Style(
				s.Padding(6, 12),
				s.Radius(components.RadiusControl),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(s.LightDark(s.RGBA(220, 38, 38, 0.28), s.RGBA(248, 113, 113, 0.34))),
				s.Hover(s.Background(pal.DangerBg)),
				s.Gap(5),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
				s.Cursor(s.CursorPointer),
				components.PressScale(0.97),
				components.HoverTransition,
			).Children(func() {
				if dSVG != nil {
					ui.Icon(dSVG).Style(s.FontSize(12.5), s.TextColor(pal.Danger), s.NoShrink(true))
				}
				ui.Text(label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Danger), s.SingleLine(true))
			})
		case "link":
			btn = ui.ButtonBase().Key(key).Label(label).Style(
				s.Padding(2, 6),
				s.Radius(6),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(s.LightDark(s.RGBA(22, 119, 255, 0.08), s.RGBA(96, 165, 250, 0.14)))),
				components.PressScale(0.97),
				components.HoverTransition,
			).Children(func() {
				ui.Text(label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Link), s.SingleLine(true))
			})
		case "ghost":
			col := pal.TextSecondary
			if node.Tone == contractsdui.ToneDanger {
				col = pal.Danger
			} else if node.Tone == contractsdui.ToneNeutral {
				col = pal.TextMuted
			}
			var ghostSVG *ui.SVG
			if svg, _, ok := resolveSDUIIcon(propString(node.Props, "icon", opts.Locale), pal); ok {
				ghostSVG = svg
			}
			btn = components.GhostButton(pal, label, ghostSVG, col, false)
		case "subtle":
			var subSVG *ui.SVG
			if svg, _, ok := resolveSDUIIcon(propString(node.Props, "icon", opts.Locale), pal); ok {
				subSVG = svg
			}
			icCol := pal.TextMuted
			icHoverCol := pal.TextSecondary
			if node.Tone != "" && node.Tone != contractsdui.ToneNeutral {
				_, icCol = toneColors(pal, node.Tone)
				icHoverCol = icCol
			}
			subPadH := float32(10)
			if label == "" {
				subPadH = 7
			}
			accessLbl := label
			if accessLbl == "" {
				accessLbl = tooltip
			}
			btn = ui.ButtonBase().Group().Key(key).Label(accessLbl).Style(
				s.Padding(5, subPadH),
				s.Radius(components.RadiusControl),
				s.Background(s.LightDark(pal.Background.Alpha(0.76), pal.SurfaceHover.Alpha(0.62))),
				s.BorderWidth(0.5),
				s.BorderColor(pal.BorderSubtle),
				s.Gap(5),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
				s.Cursor(s.CursorPointer),
				s.Hover(
					s.Background(pal.Surface),
					s.BorderColor(pal.Border),
				),
				components.PressScale(0.97),
				components.HoverTransition,
			).Children(func() {
				if subSVG != nil {
					ui.Icon(subSVG).Style(s.FontSize(12.5), s.TextColor(icCol), s.GroupHover(s.TextColor(icHoverCol)), s.NoShrink(true))
				}
				if label != "" {
					ui.Text(label).Style(
						s.FontSize(11.5),
						s.FontWeight(components.WeightMedium),
						s.TextColor(pal.TextSecondary),
						s.GroupHover(s.TextColor(pal.Text)),
						s.SingleLine(true),
						components.HoverTransition,
					)
				}
			})
		case "send_circle":
			icName := propString(node.Props, "icon", opts.Locale)
			if icName == "" {
				icName = "arrow_up"
			}
			var sendSVG *ui.SVG
			if svg, _, ok := resolveSDUIIcon(icName, pal); ok {
				sendSVG = svg
			}
			bindInputKey := strings.TrimSpace(propString(node.Props, "bind_input_key", opts.Locale))
			var inSig *ui.Signal[string]
			if bindInputKey != "" {
				inSig = opts.State.StringSignal(bindInputKey, "")
			}
			ui.Dynamic(func() {
				muted := disabled
				if !muted && inSig != nil {
					muted = strings.TrimSpace(inSig.Get()) == ""
				}
				cbtn := components.CirclePrimaryIconButton(pal, label, sendSVG, muted).Key(key)
				if tooltip != "" {
					cbtn.Tooltip(tooltip)
				}
				if !disabled && node.ActionID != "" {
					cbtn.OnClick(func() {
						fireAction(opts, node.ActionID)
					})
				}
			})
			return true
		case "prompt_card":
			icName := propString(node.Props, "icon", opts.Locale)
			if icName == "" {
				icName = "sparkles"
			}
			icTone := strings.ToLower(strings.TrimSpace(propString(node.Props, "icon_tone", opts.Locale)))
			badgeBg := s.LightDark(s.RGBA(59, 130, 246, 0.10), s.RGBA(96, 165, 250, 0.16))
			badgeFg := s.LightDark(s.Hex("#2563EB"), s.Hex("#60A5FA"))
			switch icTone {
			case "warning", "amber":
				badgeBg = s.LightDark(s.RGBA(245, 158, 11, 0.11), s.RGBA(251, 191, 36, 0.16))
				badgeFg = s.LightDark(s.Hex("#D97706"), s.Hex("#FBBF24"))
			case "success", "green":
				badgeBg = s.LightDark(s.RGBA(16, 185, 129, 0.10), s.RGBA(52, 211, 153, 0.16))
				badgeFg = s.LightDark(s.Hex("#059669"), s.Hex("#34D399"))
			case "purple", "violet":
				badgeBg = s.LightDark(s.RGBA(139, 92, 246, 0.10), s.RGBA(167, 139, 250, 0.16))
				badgeFg = s.LightDark(s.Hex("#7C3AED"), s.Hex("#A78BFA"))
			}
			btn = ui.ButtonBase().Group().Key(key).Label(label).Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Padding(12, 14),
				s.Radius(14),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.BorderSubtle),
				s.Gap(11),
				s.Align(s.Center),
				s.Justify(s.Start),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)),
				components.HoverTransition,
				components.PressScale(0.985),
			).Children(func() {
				ui.Box().Style(
					s.Width(30),
					s.Height(30),
					s.Radius(9),
					s.Background(badgeBg),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.NoShrink(true),
				).Children(func() {
					if svg, _, ok := resolveSDUIIcon(icName, pal); ok {
						ui.Icon(svg).Style(s.FontSize(14), s.TextColor(badgeFg))
					}
				})
				ui.Text(label).Style(
					s.FontSize(12.5),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.Text),
					s.Grow(1),
					s.MinWidth(0),
				)
				if arrSVG, _, ok := resolveSDUIIcon("arrow_right", pal); ok {
					ui.Icon(arrSVG).Style(
						s.FontSize(12),
						s.TextColor(pal.TextMuted),
						s.NoShrink(true),
						s.Opacity(0),
						s.GroupHover(s.Opacity(0.85)),
						components.HoverTransition,
					)
				}
			})
		case "composer_chip":
			btn = ui.ButtonBase().Group().Key(key).Label(label).Style(
				s.Height(24),
				s.Padding(0, 8),
				s.Radius(components.RadiusPill),
				s.Background(s.LightDark(pal.SurfaceMuted.Alpha(0.75), pal.SurfaceHover.Alpha(0.55))),
				s.Gap(4),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceActive)),
				components.PressScale(0.96),
				components.HoverTransition,
			).Children(func() {
				ui.Text(label).Style(
					s.FontSize(11.5),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.TextSecondary),
					s.GroupHover(s.TextColor(pal.Text)),
					s.SingleLine(true),
				)
			})
		case "danger":
			btn = components.GhostButton(pal, label, nil, pal.Danger, false)
		default:
			var secSVG *ui.SVG
			if svg, _, ok := resolveSDUIIcon(propString(node.Props, "icon", opts.Locale), pal); ok {
				secSVG = svg
			}
			btn = components.SecondaryButton(pal, label, secSVG)
		}
		btn.Key(key)
		// Top-bar hover-popover capsules already open a rich interactive popover on
		// hover; suppress redundant floating text tooltips that would overlap and
		// flicker over the open popover header whenever slot metrics refresh.
		if tooltip != "" && !(variant == "capsule" && opts.OnCapsuleHover != nil) {
			btn.Tooltip(tooltip)
		}
		if !disabled {
			btnPicker := strings.ToLower(strings.TrimSpace(propString(node.Props, "picker", opts.Locale)))
			if btnPicker == "folder" && opts.OnPickFolder != nil {
				bindKey := bindKeyFor(node, key)
				dirSig := opts.State.StringSignal(bindKey, "")
				btn.OnClick(func() {
					opts.OnPickFolder(label, func(dir string) {
						trimmed := strings.TrimSpace(dir)
						if trimmed == "" {
							return
						}
						dirSig.Set(trimmed)
						fireAction(opts, node.ActionID)
					})
				})
			} else {
				btn.OnClick(func() { fireAction(opts, node.ActionID) })
			}
		}

	case contractsdui.NodeSegmented:
		options := propStringSlice(node.Props, "options", opts.Locale)
		if len(options) == 0 {
			return true
		}
		bindKey := bindKeyFor(node, key)
		selSig := opts.State.IntSignal(bindKey, int(propFloat(node.Props, "selected", 0)))
		stretch := propBool(node.Props, "stretch", false)
		actionID := node.ActionID
		ui.Box().Key(key).Children(func() {
			components.SegmentedOnChange(pal, selSig, stretch, func(int) {
				if actionID != "" {
					fireAction(opts, actionID)
				}
			}, options...)
		})

	case contractsdui.NodeSwitch:
		label := propString(node.Props, "label", opts.Locale)
		subtitle := propString(node.Props, "subtitle", opts.Locale)
		bindKey := bindKeyFor(node, key)
		valSig := opts.State.BoolSignal(bindKey, propBool(node.Props, "checked", false))
		ui.Row().Key(key).Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(12), s.Padding(4, 0)).Children(func() {
			if _, withIcon := node.Props["icon_src"]; withIcon {
				renderSwitchIcon(opts, key, label, propString(node.Props, "icon_src", opts.Locale))
			}
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				if label != "" {
					ui.Text(label).Style(s.FontSize(13), s.TextColor(pal.Text))
				}
				if subtitle != "" {
					ui.Text(subtitle).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				}
			})
			if status := propString(node.Props, "state_label", opts.Locale); status != "" {
				bg, fg := toneColors(pal, contractsdui.ToneNeutral)
				components.Badge(bg, fg, status)
			}
			components.Switch(pal, key+"-sw", valSig, label, func(bool) {
				if node.ActionID != "" {
					fireAction(opts, node.ActionID)
				}
			})
		})

	case contractsdui.NodeInput, contractsdui.NodeSecretInput:
		label := propString(node.Props, "label", opts.Locale)
		placeholder := propString(node.Props, "placeholder", opts.Locale)
		initial := propString(node.Props, "value", opts.Locale)
		picker := strings.ToLower(strings.TrimSpace(propString(node.Props, "picker", opts.Locale)))
		multiline := node.Kind == contractsdui.NodeInput && propBool(node.Props, "multiline", false)
		bindKey := bindKeyFor(node, key)

		if node.Kind == contractsdui.NodeInput && picker == "datetime" {
			tz := propString(node.Props, "timezone", opts.Locale)
			dtSig := opts.State.TimeSignal(bindKey, parseSDUIDateTime(initial, tz))
			ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				if label != "" {
					ui.Text(label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary))
				}
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.DateInput(dtSig).Key(key+"-date").Style(
						s.Grow(1),
						s.MinWidth(140),
						s.Padding(7, 11),
						s.Radius(components.RadiusControl),
						components.InputFieldSurface(pal),
						s.FontSize(13),
						s.TextColor(pal.Text),
					)
					ui.TimeInput(dtSig).Key(key+"-time").Style(
						s.Padding(7, 11),
						s.Radius(components.RadiusControl),
						components.InputFieldSurface(pal),
						s.FontSize(13),
						s.TextColor(pal.Text),
						s.NoShrink(true),
					)
				})
			})
			return true
		}

		strSig := opts.State.StringSignal(bindKey, initial)
		variant := strings.ToLower(strings.TrimSpace(propString(node.Props, "variant", opts.Locale)))
		if variant == "composer" {
			var area *ui.TextAreaElement
			area = ui.TextAreaBase(strSig).
				Placeholder(placeholder).
				Lines(2, 5).
				OnTextKey(func(k ui.TextKey) bool {
					if k.Key != ui.KeyEnter {
						return false
					}
					if k.Mods == ui.Cmd {
						selStart, selEnd := area.TextSelection()
						area.ReplaceText(selStart, selEnd, "\n")
						return true
					}
					if k.Mods != 0 {
						return false
					}
					if node.ActionID != "" && strings.TrimSpace(strSig.Peek()) != "" {
						fireAction(opts, node.ActionID)
					}
					return true
				})
			area.Key(key+"-composer-ta").Style(
				s.Width(s.Fill),
				s.FontSize(13.5),
				s.TextColor(pal.Text),
				s.PlaceholderColor(pal.TextMuted),
			)
			return true
		}
		if node.Kind == contractsdui.NodeInput && variant == "search" {
			clearActionID := strings.TrimSpace(propString(node.Props, "clear_action_id", opts.Locale))
			if clearActionID == "" {
				clearActionID = node.ActionID
			}
			appliedTrim := strings.TrimSpace(initial)
			ui.Row().Key(key).Group().Style(
				s.Width(s.Fill),
				s.Padding(5, 8),
				s.Gap(6),
				s.Radius(components.RadiusControl),
				components.SearchFieldSurface(pal),
				s.Align(s.Center),
			).Children(func() {
				if svg, _, ok := resolveSDUIIcon("search", pal); ok {
					ui.Icon(svg).Style(
						s.FontSize(12.5),
						s.TextColor(pal.TextMuted),
						s.GroupFocusWithin(s.TextColor(pal.TextSecondary)),
						s.NoShrink(true),
					)
				}
				in := ui.TextInputBase(strSig).Placeholder(placeholder)
				in.Key(key+"-in").Style(
					s.PlaceholderColor(pal.TextMuted),
					s.FontSize(12),
					s.TextColor(pal.Text),
					s.Grow(1),
					s.MinWidth(0),
				)
				if node.ActionID != "" {
					in.OnSubmit(func() { fireAction(opts, node.ActionID) })
				}
				if node.ActionID != "" {
					ui.Show(func() bool {
						cur := strings.TrimSpace(strSig.Get())
						return cur != "" && cur != appliedTrim
					}, func() {
						applyBtn := ui.ButtonBase().Key(key+"-apply").Label("Apply filter").Style(
							s.Width(18),
							s.Height(18),
							s.Radius(5),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Background(mesoSDUITokens().accentBg),
							s.Cursor(s.CursorPointer),
							s.NoShrink(true),
							s.Hover(s.Background(pal.SurfaceActive)),
							components.PressScale(0.92),
							components.HoverTransition,
						).OnClick(func() {
							fireAction(opts, node.ActionID)
						})
						applyBtn.Children(func() {
							if svg, _, ok := resolveSDUIIcon("corner_enter", pal); ok {
								ui.Icon(svg).Style(s.FontSize(11), s.TextColor(mesoSDUITokens().accentFg))
							}
						})
					})
				}
				ui.Show(func() bool { return strSig.Get() != "" }, func() {
					clearBtn := ui.ButtonBase().Key(key+"-clear").Label("Clear search").Style(
						s.Width(16),
						s.Height(16),
						s.Radius(components.RadiusPill),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Background(pal.SurfaceActive),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
						s.Hover(s.Background(pal.BorderStrong)),
						components.PressScale(0.9),
						components.HoverTransition,
					).OnClick(func() {
						strSig.Set("")
						if clearActionID != "" {
							fireAction(opts, clearActionID)
						}
					})
					clearBtn.Children(func() {
						if svg, _, ok := resolveSDUIIcon("x", pal); ok {
							ui.Icon(svg).Style(s.FontSize(9.5), s.TextColor(pal.TextSecondary))
						} else {
							ui.Text("×").Style(s.FontSize(10.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true))
						}
					})
				})
			})
			return true
		}
		ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(5), s.NoShrink(true)).Children(func() {
			if label != "" {
				ui.Text(label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.NoShrink(true))
			}
			if node.Kind == contractsdui.NodeInput && picker == "folder" {
				browseLbl := propString(node.Props, "browse_label", opts.Locale)
				if browseLbl == "" {
					if strings.HasPrefix(strings.ToLower(strings.TrimSpace(opts.Locale)), "zh") {
						browseLbl = "选择文件夹"
					} else {
						browseLbl = "Choose Folder"
					}
				}
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						in := components.TextField(pal, key+"-in", strSig, placeholder)
						if node.ActionID != "" {
							in.OnSubmit(func() { fireAction(opts, node.ActionID) })
						}
					})
					if opts.OnPickFolder != nil {
						pickBtn := components.SecondaryButton(pal, browseLbl, folderPickerSVG()).
							Key(key+"-pick-folder").
							Style(s.Padding(8, 12), s.NoShrink(true))
						pickBtn.OnClick(func() {
							opts.OnPickFolder(browseLbl, func(dir string) {
								trimmed := strings.TrimSpace(dir)
								if trimmed == "" {
									return
								}
								strSig.Set(trimmed)
								if node.ActionID != "" {
									fireAction(opts, node.ActionID)
								}
							})
						})
					}
				})
				return
			}
			if multiline {
				components.TextArea(pal, key+"-ta", strSig, placeholder)
			} else {
				in := components.TextField(pal, key+"-in", strSig, placeholder)
				if node.Kind == contractsdui.NodeSecretInput {
					in.Password(true)
				}
				if node.ActionID != "" {
					in.OnSubmit(func() { fireAction(opts, node.ActionID) })
				}
			}
		})

	case contractsdui.NodeSelect:
		label := propString(node.Props, "label", opts.Locale)
		options := propStringSlice(node.Props, "options", opts.Locale)
		variant := strings.ToLower(strings.TrimSpace(propString(node.Props, "variant", opts.Locale)))
		bindKey := bindKeyFor(node, key)
		selSig := opts.State.IntSignal(bindKey, int(propFloat(node.Props, "selected", 0)))
		if variant == "composer_dropdown" {
			ddKey := "dd:" + key
			openSig := opts.State.OpenSignal(ddKey, false)
			iconName := propString(node.Props, "icon", opts.Locale)
			placeholder := propString(node.Props, "placeholder", opts.Locale)
			if placeholder == "" {
				placeholder = "—"
			}
			trigger := ui.ButtonBase().Group().Key(key+"-cdd-btn").Label(func() string {
				idx := selSig.Get()
				if idx >= 0 && idx < len(options) {
					return options[idx]
				}
				if len(options) > 0 {
					return options[0]
				}
				return placeholder
			}).Style(
				s.Height(26),
				s.Padding(0, 8),
				s.Radius(8),
				s.Background(s.Transparent),
				s.Align(s.Center),
				s.Gap(5),
				s.NoShrink(true),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.PressScale(0.97),
				components.HoverTransition,
			).OnClick(func() {
				if len(options) > 0 {
					next := !openSig.Peek()
					if next {
						opts.State.CloseOtherDropdowns(ddKey)
					}
					openSig.Set(next)
				}
			})
			trigger.Children(func() {
				if svg, _, ok := resolveSDUIIcon(iconName, pal); ok {
					ui.Icon(svg).Style(s.FontSize(12.5), s.TextColor(pal.IconMuted), s.GroupHover(s.TextColor(pal.TextSecondary)), s.NoShrink(true))
				}
				ui.Text(func() string {
					idx := selSig.Get()
					if idx >= 0 && idx < len(options) {
						return options[idx]
					}
					if len(options) > 0 {
						return options[0]
					}
					return placeholder
				}).Style(
					s.FontSize(12),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.TextSecondary),
					s.GroupHover(s.TextColor(pal.Text)),
					s.SingleLine(true),
				)
				if svg, _, ok := resolveSDUIIcon("chevron_down", pal); ok {
					ui.Icon(svg).Style(s.FontSize(10), s.TextColor(pal.IconMuted), s.NoShrink(true))
				}
			})
			trigSz := trigger.Size()
			ui.PopoverBase(trigger, openSig, func(panel ui.Element) {
				panel.Key(key+"-cdd-pop").Style(
					components.MenuSurface(pal),
					components.PopoverUpTransition,
					s.MinWidth(func() float32 {
						return max(float32(180), trigSz.Get().Width)
					}),
					s.MaxWidth(280),
					s.Padding(5),
					s.Gap(2),
				).Children(func() {
					ui.ScrollView().Key(key+"-cdd-scroll").Scrollbars(false).Style(
						s.Width(s.Fill),
						s.MaxHeight(220),
					).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
							tok := mesoSDUITokens()
							for i, opt := range options {
								idx := i
								optLbl := opt
								active := selSig.Get() == idx
								rowAttrs := []s.Attr{
									s.Width(s.Fill),
									s.Padding(6, 9),
									s.Radius(7),
									s.Gap(8),
									s.Align(s.Center),
									s.Justify(s.SpaceBetween),
									s.Cursor(s.CursorPointer),
									components.HoverTransition,
								}
								if active {
									rowAttrs = append(rowAttrs, s.Background(tok.accentBg))
								} else {
									rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)))
								}
								itemBtn := ui.ButtonBase().Key(fmt.Sprintf("%s-cdd-opt-%d", key, idx)).Label(optLbl).Style(rowAttrs...).OnClick(func() {
									selSig.Set(idx)
									openSig.Set(false)
									if node.ActionID != "" {
										fireAction(opts, node.ActionID)
									}
								})
								itemBtn.Children(func() {
									txtCol := pal.Text
									txtWeight := components.WeightRegular
									if active {
										txtCol = tok.accentFg
										txtWeight = components.WeightMedium
									}
									ui.Text(optLbl).Style(
										s.FontSize(12),
										s.FontWeight(txtWeight),
										s.TextColor(txtCol),
										s.SingleLine(true),
										s.Grow(1),
										s.MinWidth(0),
									)
									if active {
										if svg, _, ok := resolveSDUIIcon("check", pal); ok {
											ui.Icon(svg).Style(s.FontSize(11.5), s.TextColor(tok.accentFg), s.NoShrink(true))
										}
									}
								})
							}
						})
					})
				})
			}, ui.Placement{Side: ui.SideTop, Align: s.Start, Offset: 6, EdgeMargin: 8})
			return true
		}
		ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(6), s.NoShrink(true)).Children(func() {
			if label != "" {
				ui.Text(label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.NoShrink(true))
			}
			if variant == "dropdown" {
				ddKey := "dd:" + key
				openSig := opts.State.OpenSignal(ddKey, false)
				placeholder := propString(node.Props, "placeholder", opts.Locale)
				if placeholder == "" {
					placeholder = "—"
				}
				trigger := ui.ButtonBase().Key(key+"-dd-btn").Label(func() string {
					idx := selSig.Get()
					if idx >= 0 && idx < len(options) {
						return options[idx]
					}
					if len(options) > 0 {
						return options[0]
					}
					return placeholder
				}).Style(
					s.Width(s.Fill),
					s.Height(34),
					s.Padding(0, 11),
					s.Radius(components.RadiusControl),
					components.InputFieldSurface(pal),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(8),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.PressScale(0.99),
					components.HoverTransition,
				).OnClick(func() {
					if len(options) > 0 {
						next := !openSig.Peek()
						if next {
							opts.State.CloseOtherDropdowns(ddKey)
						}
						openSig.Set(next)
					}
				})
				trigger.Children(func() {
					ui.Text(func() string {
						idx := selSig.Get()
						if idx >= 0 && idx < len(options) {
							return options[idx]
						}
						if len(options) > 0 {
							return options[0]
						}
						return placeholder
					}).Style(
						s.FontSize(12.5),
						s.FontWeight(components.WeightRegular),
						s.TextColor(pal.Text),
						s.SingleLine(true),
						s.Grow(1),
						s.MinWidth(0),
					)
					if svg, _, ok := resolveSDUIIcon("chevron_down", pal); ok {
						ui.Icon(svg).Style(s.FontSize(11.5), s.TextColor(pal.IconMuted), s.NoShrink(true))
					}
				})
				trigSz := trigger.Size()
				ui.PopoverBase(trigger, openSig, func(panel ui.Element) {
					panel.Key(key+"-dd-pop").Style(
						components.MenuSurface(pal),
						components.PopoverDownTransition,
						s.MinWidth(func() float32 {
							return max(float32(220), trigSz.Get().Width)
						}),
						s.MaxWidth(func() float32 {
							return max(float32(340), trigSz.Get().Width)
						}),
						s.Padding(5),
						s.Gap(2),
					).Children(func() {
						ui.ScrollView().Key(key+"-dd-scroll").Scrollbars(false).Style(
							s.Width(s.Fill),
							s.MaxHeight(240),
						).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
								tok := mesoSDUITokens()
								for i, opt := range options {
									idx := i
									optLbl := opt
									active := selSig.Get() == idx
									rowAttrs := []s.Attr{
										s.Width(s.Fill),
										s.Padding(6, 9),
										s.Radius(7),
										s.Gap(8),
										s.Align(s.Center),
										s.Justify(s.SpaceBetween),
										s.Cursor(s.CursorPointer),
										components.HoverTransition,
									}
									if active {
										rowAttrs = append(rowAttrs, s.Background(tok.accentBg))
									} else {
										rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)))
									}
									itemBtn := ui.ButtonBase().Key(fmt.Sprintf("%s-dd-opt-%d", key, idx)).Label(optLbl).Style(rowAttrs...).OnClick(func() {
										selSig.Set(idx)
										openSig.Set(false)
										if node.ActionID != "" {
											fireAction(opts, node.ActionID)
										}
									})
									itemBtn.Children(func() {
										txtCol := pal.Text
										txtWeight := components.WeightRegular
										if active {
											txtCol = tok.accentFg
											txtWeight = components.WeightMedium
										}
										ui.Text(optLbl).Style(
											s.FontSize(12.5),
											s.FontWeight(txtWeight),
											s.TextColor(txtCol),
											s.SingleLine(true),
											s.Grow(1),
											s.MinWidth(0),
										)
										if active {
											if svg, _, ok := resolveSDUIIcon("check", pal); ok {
												ui.Icon(svg).Style(s.FontSize(12), s.TextColor(tok.accentFg), s.NoShrink(true))
											}
										}
									})
								}
							})
						})
					})
				}, ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: 4, EdgeMargin: 8})
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
				for i, opt := range options {
					idx := i
					optLbl := opt
					active := selSig.Get() == idx
					attrs := []s.Attr{
						s.Padding(5, 10),
						s.Radius(components.RadiusControl),
						s.BorderWidth(1),
						s.Cursor(s.CursorPointer),
						components.HoverTransition,
					}
					tok := mesoSDUITokens()
					if active {
						attrs = append(attrs, s.Background(tok.accentBg), s.BorderColor(tok.accentFg.Alpha(0.5)))
					} else {
						attrs = append(attrs, s.Background(pal.Surface), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover)))
					}
					txtCol := pal.TextSecondary
					if active {
						txtCol = tok.accentFg
					}
					btn := ui.ButtonBase().Key(fmt.Sprintf("%s-opt-%d", key, idx)).Label(optLbl).Style(attrs...).OnClick(func() {
						selSig.Set(idx)
						if node.ActionID != "" {
							fireAction(opts, node.ActionID)
						}
					})
					btn.Children(func() {
						ui.Text(optLbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(txtCol), s.SingleLine(true))
					})
				}
			})
		})

	default:
		return false
	}
	return true
}

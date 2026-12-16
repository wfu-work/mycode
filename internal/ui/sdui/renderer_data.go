package sdui

import (
	"fmt"
	"math"
	"strings"

	"mycode/internal/components"
	contractsdui "mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

func renderDataNode(opts RenderOptions, node contractsdui.UINode, pathID string, depth int, pal components.Palette, key string) bool {
	switch node.Kind {
	case contractsdui.NodeText:
		txt := propString(node.Props, "text", opts.Locale)
		size := propFloat(node.Props, "size", 13)
		iconName := propString(node.Props, "icon", opts.Locale)
		col := toneTextColor(pal, node.Tone)
		if propBool(node.Props, "muted", false) && node.Tone == "" {
			col = pal.TextMuted
		} else if propBool(node.Props, "secondary", false) && node.Tone == "" {
			col = pal.TextSecondary
		}
		weight := components.WeightRegular
		switch strings.ToLower(strings.TrimSpace(propString(node.Props, "weight", opts.Locale))) {
		case "semibold", "bold":
			weight = components.WeightSemibold
		case "medium":
			weight = components.WeightMedium
		}
		attrs := []s.Attr{s.FontSize(size), s.FontWeight(weight), s.TextColor(col)}
		if propBool(node.Props, "mono", false) {
			attrs = append(attrs, s.Font(pal.EffectiveMonoFont()))
		}
		if propBool(node.Props, "single_line", false) {
			attrs = append(attrs, s.SingleLine(true))
		}
		if propBool(node.Props, "grow", false) {
			attrs = append(attrs, s.Grow(1), s.MinWidth(0))
		}
		if propBool(node.Props, "no_shrink", false) {
			attrs = append(attrs, s.NoShrink(true))
		}
		if svg, defCol, ok := resolveSDUIIcon(iconName, pal); ok {
			icCol := defCol
			if hexCol, okHex := parseHexColor(propString(node.Props, "icon_color", opts.Locale)); okHex {
				icCol = hexCol
			} else if propBool(node.Props, "muted", false) && node.Tone == "" {
				icCol = pal.TextMuted
			}
			rowAttrs := []s.Attr{s.Align(s.Center), s.Gap(5), s.MinWidth(0)}
			if propBool(node.Props, "grow", false) {
				rowAttrs = append(rowAttrs, s.Grow(1))
			} else if !propBool(node.Props, "no_shrink", false) {
				rowAttrs = append(rowAttrs, s.Shrink(1))
			}
			if propBool(node.Props, "no_shrink", false) {
				rowAttrs = append(rowAttrs, s.NoShrink(true))
			}
			ui.Row().Key(key).Style(rowAttrs...).Children(func() {
				ui.Icon(svg).Style(s.FontSize(size+1), s.TextColor(icCol), s.NoShrink(true))
				ui.Text(txt).Style(attrs...)
			})
			return true
		}
		ui.Text(txt).Key(key).Style(attrs...)

	case contractsdui.NodeKpiMetric:
		tok := mesoSDUITokens()
		label := propString(node.Props, "label", opts.Locale)
		val := propString(node.Props, "value", opts.Locale)
		delta := propString(node.Props, "delta", opts.Locale)
		caption := propString(node.Props, "caption", opts.Locale)
		hasProgress := node.Props != nil && node.Props["progress"] != nil
		progPct := float32(math.Max(0, math.Min(100, float64(propFloat(node.Props, "progress", 0)))))

		valColor := pal.Text
		if node.Tone == contractsdui.ToneDanger {
			valColor = pal.Danger
		} else if node.Tone == contractsdui.ToneWarning {
			valColor = pal.Warning
		}
		_, fillCol := toneColors(pal, node.Tone)
		if node.Tone == "" || node.Tone == contractsdui.ToneNeutral {
			fillCol = tok.barAccent
		}

		ui.Column().Key(key).Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Justify(s.SpaceBetween),
			s.Padding(14, 16),
			s.Radius(13),
			s.Background(components.SettingsGroupBg(pal)),
			s.BorderWidth(0.5),
			s.BorderColor(tok.hairline),
			s.Gap(8),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				if label != "" || delta != "" {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(6)).Children(func() {
						if label != "" {
							ui.Row().Style(s.Align(s.Center), s.Gap(6), s.MinWidth(0), s.Shrink(1)).Children(func() {
								showDot := (node.Tone != "" && node.Tone != contractsdui.ToneNeutral) || propBool(node.Props, "show_dot", false)
								if showDot {
									dotCol := fillCol
									if node.Tone == "" || node.Tone == contractsdui.ToneNeutral {
										dotCol = pal.TextMuted
									}
									ui.Box().Style(
										s.Width(6),
										s.Height(6),
										s.Radius(components.RadiusPill),
										s.Background(dotCol),
										s.NoShrink(true),
									)
								}
								ui.Text(label).Style(
									s.FontSize(11.5),
									s.FontWeight(components.WeightMedium),
									s.TextColor(pal.TextSecondary),
									s.SingleLine(true),
									s.MinWidth(0),
								)
							})
						}
						if delta != "" {
							bg, fg := toneColors(pal, node.Tone)
							components.Badge(bg, fg, delta)
						}
					})
				}
				ui.Text(val).Style(
					s.FontSize(22),
					s.FontWeight(components.WeightSemibold),
					s.FontFeatures(components.TabularNums),
					s.LetterSpacing(components.TrackingHeading),
					s.TextColor(valColor),
					s.SingleLine(true),
				)
			})
			if hasProgress || caption != "" {
				ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
					if hasProgress {
						ui.Box().Style(s.Width(s.Fill), s.Height(4), s.Radius(components.RadiusPill), s.Background(tok.barTrack), s.Overflow(s.Clip)).Children(func() {
							if progPct > 0 {
								ui.Box().Style(s.Width(s.Percent(progPct)), s.Height(s.Fill), s.Radius(components.RadiusPill), s.Background(fillCol))
							}
						})
					}
					if caption != "" {
						ui.Text(caption).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
					}
				})
			}
		})

	case contractsdui.NodeStatusPill:
		label := propString(node.Props, "label", opts.Locale)
		tooltip := propString(node.Props, "tooltip", opts.Locale)
		bg, fg := toneColors(pal, node.Tone)
		spinning := propBool(node.Props, "spinning", false)
		box := ui.Box().Key(key).Style(s.NoShrink(true))
		if tooltip != "" {
			box.Tooltip(tooltip)
		}
		box.Children(func() {
			components.StatusPill(bg, fg, nil, spinning, label)
		})

	case contractsdui.NodeBadge:
		label := propString(node.Props, "label", opts.Locale)
		tooltip := propString(node.Props, "tooltip", opts.Locale)
		iconName := propString(node.Props, "icon", opts.Locale)
		variant := strings.ToLower(strings.TrimSpace(propString(node.Props, "variant", opts.Locale)))
		if variant == "keycap" {
			box := ui.Box().Key(key).Style(s.NoShrink(true))
			if tooltip != "" {
				box.Tooltip(tooltip)
			}
			box.Children(func() {
				components.Keycap(pal, label, false)
			})
			return true
		}
		bg, fg := toneColors(pal, node.Tone)
		box := ui.Box().Key(key).Style(s.NoShrink(true))
		if tooltip != "" {
			box.Tooltip(tooltip)
		}
		box.Children(func() {
			if svg, _, ok := resolveSDUIIcon(iconName, pal); ok {
				ui.Row().Style(
					s.Padding(2, 7),
					s.Radius(components.RadiusPill),
					s.Background(bg),
					s.Align(s.Center),
					s.Gap(4),
					s.NoShrink(true),
				).Children(func() {
					ui.Icon(svg).Style(s.FontSize(11), s.TextColor(fg), s.NoShrink(true))
					if label != "" {
						ui.Text(label).Style(
							s.FontSize(11),
							s.FontWeight(components.WeightMedium),
							s.TextColor(fg),
							s.SingleLine(true),
						)
					}
				})
				return
			}
			components.Badge(bg, fg, label)
		})

	case contractsdui.NodeKeyValueRow:
		kLabel := propString(node.Props, "label", opts.Locale)
		vLabel := propString(node.Props, "value", opts.Locale)
		dotColor, hasDot := parseHexColor(propString(node.Props, "dot_color", opts.Locale))
		tooltip := propString(node.Props, "tooltip", opts.Locale)
		dotted := propBool(node.Props, "dotted", false)
		asPill := propBool(node.Props, "pill", false) || propBool(node.Props, "badge", false)
		hasDivider := propBool(node.Props, "divider", false)
		copyText := strings.TrimSpace(propString(node.Props, "copy_text", opts.Locale))
		if copyText == "" && propBool(node.Props, "copyable", false) {
			trimmed := strings.TrimSpace(vLabel)
			if trimmed != "" && trimmed != "—" && trimmed != "-" {
				copyText = trimmed
			}
		}
		valAttrs := []s.Attr{s.FontSize(12.5), s.TextColor(toneTextColor(pal, node.Tone)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0), s.FontFeatures(components.TabularNums)}
		if propBool(node.Props, "mono", false) {
			valAttrs = append(valAttrs, s.Font(pal.EffectiveMonoFont()), s.FontSize(12))
		}
		if propBool(node.Props, "bold_value", false) {
			valAttrs = append(valAttrs, s.FontWeight(components.WeightSemibold))
		}
		rowAttrs := []s.Attr{s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(12), s.Padding(6, 2), s.Overflow(s.Clip)}
		if hasDivider {
			rowAttrs = append(rowAttrs, s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle))
		}
		row := ui.Row().Key(key).Style(rowAttrs...)
		if tooltip != "" {
			row.Tooltip(tooltip)
		}
		row.Children(func() {
			lblRowAttrs := []s.Attr{s.Align(s.Center), s.Gap(7), s.MinWidth(0)}
			if len([]rune(kLabel)) <= 16 {
				lblRowAttrs = append(lblRowAttrs, s.NoShrink(true))
			} else {
				lblRowAttrs = append(lblRowAttrs, s.Shrink(1))
			}
			ui.Row().Style(lblRowAttrs...).Children(func() {
				if hasDot {
					ui.Box().Style(
						s.Width(8),
						s.Height(8),
						s.Radius(2.5),
						s.Background(dotColor),
						s.NoShrink(true),
					)
				}
				if dotted {
					ui.Box().Style(
						s.BorderWidth(0, 0, 1, 0),
						s.BorderColor(pal.TextMuted.Alpha(0.45)),
						s.Padding(0, 0, 1, 0),
						s.MinWidth(0),
						s.Shrink(1),
					).Children(func() {
						ui.Text(kLabel).Style(s.FontSize(12.5), s.TextColor(pal.TextSecondary), s.SingleLine(true))
					})
				} else {
					ui.Text(kLabel).Style(s.FontSize(12.5), s.TextColor(pal.TextSecondary), s.SingleLine(true))
				}
			})
			ui.Row().Style(s.Align(s.Center), s.Justify(s.End), s.Gap(6), s.MinWidth(0), s.Shrink(1)).Children(func() {
				if asPill {
					bg, fg := toneColors(pal, node.Tone)
					components.Badge(bg, fg, vLabel)
				} else {
					ui.Text(vLabel).Style(valAttrs...)
				}
				if copyText != "" && opts.OnCopyText != nil {
					copyTip := opts.CopyLabel
					if copyTip == "" {
						copyTip = "Copy"
					}
					btnLabel := copyTip
					if kLabel != "" {
						btnLabel = copyTip + " " + kLabel
					}
					copyBtn := ui.ButtonBase().Group().
						Key(key+"-copy").
						Label(btnLabel).
						Tooltip(copyTip).
						Style(
							s.Width(22),
							s.Height(22),
							s.Radius(6),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.NoShrink(true),
							s.Cursor(s.CursorPointer),
							s.Hover(s.Background(pal.SurfaceHover)),
							components.PressScale(0.92),
							components.HoverTransition,
						).
						OnClick(func() {
							opts.OnCopyText(copyText)
						})
					copyBtn.Children(func() {
						if svg, _, ok := resolveSDUIIcon("copy", pal); ok {
							ui.Icon(svg).Style(
								s.FontSize(12.5),
								s.TextColor(pal.TextMuted),
								s.GroupHover(s.TextColor(pal.Text)),
								components.HoverTransition,
							)
						}
					})
				}
			})
		})

	case contractsdui.NodeListItem:
		tok := mesoSDUITokens()
		title := propString(node.Props, "title", opts.Locale)
		subtitle := propString(node.Props, "subtitle", opts.Locale)
		meta := propString(node.Props, "meta", opts.Locale)
		tooltip := propString(node.Props, "tooltip", opts.Locale)
		dense := propBool(node.Props, "dense", false)
		indent := float32(propFloat(node.Props, "indent", 0))
		treeDepth := int(propFloat(node.Props, "depth", 0))
		treeGuides := propBool(node.Props, "tree_guides", false)
		chevron := strings.ToLower(strings.TrimSpace(propString(node.Props, "chevron", opts.Locale)))
		iconName := propString(node.Props, "icon", opts.Locale)
		iconHex, hasIconHex := parseHexColor(propString(node.Props, "icon_color", opts.Locale))
		selected := propBool(node.Props, "selected", false)
		mutedTitle := propBool(node.Props, "muted_title", false)
		metaBadge := propBool(node.Props, "meta_badge", false)
		listVariant := strings.ToLower(strings.TrimSpace(propString(node.Props, "variant", opts.Locale)))
		channelPill := listVariant == "channel_pill"
		hoverActions := propBool(node.Props, "hover_actions", false)
		dotToneRaw := strings.ToLower(strings.TrimSpace(propString(node.Props, "dot_tone", opts.Locale)))
		secActionID := strings.TrimSpace(propString(node.Props, "secondary_action_id", opts.Locale))
		secLabel := propString(node.Props, "secondary_label", opts.Locale)
		secIconName := propString(node.Props, "secondary_icon", opts.Locale)
		secTooltip := propString(node.Props, "secondary_tooltip", opts.Locale)
		tertActionID := strings.TrimSpace(propString(node.Props, "tertiary_action_id", opts.Locale))
		tertLabel := propString(node.Props, "tertiary_label", opts.Locale)
		tertIconName := propString(node.Props, "tertiary_icon", opts.Locale)
		tertTooltip := propString(node.Props, "tertiary_tooltip", opts.Locale)
		actionID := strings.TrimSpace(node.ActionID)

		padV := float32(8)
		padH := float32(10)
		titleSize := float32(13)
		if dense {
			padV = 4.5
			padH = 7
			titleSize = 12.5
		} else if channelPill {
			padV = 9
			padH = 11
			titleSize = 13
		}
		if treeDepth > 0 && indent == 0 {
			indent = float32(treeDepth * 14)
		}

		titleWeight := components.WeightMedium
		switch strings.ToLower(strings.TrimSpace(propString(node.Props, "title_weight", opts.Locale))) {
		case "regular", "normal":
			titleWeight = components.WeightRegular
		case "semibold", "bold":
			titleWeight = components.WeightSemibold
		case "medium":
			titleWeight = components.WeightMedium
		}
		if selected {
			titleWeight = components.WeightMedium
		}

		titleColor := pal.Text
		if selected {
			titleColor = tok.accentFg
		} else if !channelPill && node.Tone != "" && node.Tone != contractsdui.ToneNeutral {
			titleColor = toneTextColor(pal, node.Tone)
		} else if mutedTitle {
			titleColor = pal.TextSecondary
		}
		metaColor := pal.TextMuted
		if node.Tone != "" && node.Tone != contractsdui.ToneNeutral {
			metaColor = toneTextColor(pal, node.Tone)
		}

		var dotCol s.Color
		hasDot := false
		if dotToneRaw != "" {
			hasDot = true
			switch contractsdui.Tone(dotToneRaw) {
			case contractsdui.ToneSuccess:
				dotCol = pal.Success
			case contractsdui.ToneWarning:
				dotCol = pal.Warning
			case contractsdui.ToneDanger:
				dotCol = pal.Danger
			case contractsdui.ToneAccent:
				dotCol = tok.accentFg
			default:
				dotCol = pal.TextMuted
			}
		}

		renderLeadingVisuals := func() {
			if chevron != "" {
				ui.Box().Style(s.Width(13), s.Height(14), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
					switch chevron {
					case "down":
						if svg, _, ok := resolveSDUIIcon("chevron_down", pal); ok {
							ui.Icon(svg).Style(s.FontSize(10.5), s.TextColor(pal.TextMuted))
						}
					case "right":
						if svg, _, ok := resolveSDUIIcon("chevron_right", pal); ok {
							ui.Icon(svg).Style(s.FontSize(10.5), s.TextColor(pal.TextMuted))
						}
					}
				})
			}
			if svg, defCol, ok := resolveSDUIIcon(iconName, pal); ok {
				icSize := propFloat(node.Props, "icon_size", 13.5)
				if channelPill && (node.Props == nil || node.Props["icon_size"] == nil) {
					icSize = 22
				}
				if isFullColorBrandIcon(iconName) {
					ui.Image(svg).Style(s.Width(icSize), s.Height(icSize), s.NoShrink(true))
				} else {
					icCol := defCol
					if hasIconHex {
						icCol = iconHex
					} else if selected {
						icCol = tok.accentFg
					}
					ui.Icon(svg).Style(s.FontSize(icSize), s.TextColor(icCol), s.NoShrink(true))
				}
			}
		}

		renderTitleCol := func() {
			titleGap := float32(6)
			if channelPill {
				titleGap = 9
			}
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(titleGap)).Children(func() {
				if chevron != "" || iconName != "" {
					ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(renderLeadingVisuals)
				}
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(title).Style(s.FontSize(titleSize), s.FontWeight(titleWeight), s.TextColor(titleColor), s.SingleLine(true))
					if subtitle != "" {
						ui.Text(subtitle).Style(s.FontSize(10.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
					}
				})
			})
		}

		renderMetaAndDot := func() {
			if !hasDot && meta == "" {
				return
			}
			attrs := []s.Attr{s.Gap(5), s.Align(s.Center), s.NoShrink(true)}
			if hoverActions && (secActionID != "" || tertActionID != "") {
				attrs = append(attrs, s.Opacity(1), s.GroupHover(s.Opacity(0)), components.HoverTransition)
			}
			ui.Row().Style(attrs...).Children(func() {
				if hasDot {
					ui.Box().Style(
						s.Width(6),
						s.Height(6),
						s.Radius(components.RadiusPill),
						s.Background(dotCol),
						s.NoShrink(true),
					)
				}
				if meta != "" {
					if metaBadge {
						mBg, mFg := toneColors(pal, node.Tone)
						ui.Box().Style(
							s.Padding(1, 5),
							s.Radius(4),
							s.Background(mBg),
							s.NoShrink(true),
						).Children(func() {
							ui.Text(meta).Style(
								s.Font(pal.EffectiveMonoFont()),
								s.FontSize(10),
								s.FontWeight(components.WeightSemibold),
								s.FontFeatures(components.TabularNums),
								s.TextColor(mFg),
								s.SingleLine(true),
							)
						})
					} else {
						ui.Text(meta).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.FontWeight(components.WeightMedium), s.FontFeatures(components.TabularNums), s.TextColor(metaColor), s.SingleLine(true))
					}
				}
			})
		}

		renderActionBtn := func(btnKey, aID, lbl, icName, tip string) {
			if aID == "" || (lbl == "" && icName == "") {
				return
			}
			accessLbl := lbl
			if accessLbl == "" {
				accessLbl = tip
			}
			if accessLbl == "" {
				accessLbl = icName
			}
			btn := ui.ButtonBase().Key(btnKey).Label(accessLbl).Style(
				s.Height(20),
				s.MinWidth(20),
				s.Padding(0, 5),
				s.Radius(5),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceActive)),
				components.PressScale(0.94),
				components.HoverTransition,
			).OnClick(func() {
				fireAction(opts, aID)
			})
			if tip != "" {
				btn.Tooltip(tip)
			}
			btn.Children(func() {
				if svg, _, ok := resolveSDUIIcon(icName, pal); ok {
					ui.Icon(svg).Style(s.FontSize(11.5), s.TextColor(pal.TextSecondary), s.Hover(s.TextColor(pal.Text)))
					return
				}
				ui.Text(lbl).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true))
			})
		}

		renderIndentGuides := func() {
			if !treeGuides || treeDepth <= 0 {
				return
			}
			for lvl := 0; lvl < treeDepth; lvl++ {
				x := padH + float32(lvl*14) + 6.5
				ui.Box().Key(fmt.Sprintf("%s-g%d", key, lvl)).PassThrough(true).Style(
					s.Position(s.Absolute),
					s.Left(x),
					s.Top(0),
					s.Bottom(0),
					s.Width(1),
					s.Background(pal.BorderSubtle.Alpha(0.75)),
				)
			}
		}

		rowAttrs := []s.Attr{
			s.Width(s.Fill),
			s.Padding(padV, padH, padV, padH+indent),
			s.Radius(components.RadiusControl),
			s.Justify(s.SpaceBetween),
			s.Align(s.Center),
			s.Gap(6),
		}
		if channelPill {
			rowAttrs = append(rowAttrs, s.Radius(12), s.BorderWidth(1))
			if selected {
				rowAttrs = append(rowAttrs,
					s.Background(s.LightDark(s.Hex("#EDF4FF"), s.RGBA(59, 130, 246, 0.18))),
					s.BorderColor(s.LightDark(s.Hex("#93C5FD"), s.RGBA(96, 165, 250, 0.55))),
				)
			} else {
				rowAttrs = append(rowAttrs,
					components.SettingsGroupSurface(pal),
				)
			}
		} else {
			if selected {
				rowAttrs = append(rowAttrs, s.Background(tok.accentBg))
			}
			if !dense {
				rowAttrs = append(rowAttrs, s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle))
			}
		}
		hasInlineActions := (secActionID != "" && (secLabel != "" || secIconName != "")) || (tertActionID != "" && (tertLabel != "" || tertIconName != ""))
		if hasInlineActions {
			if !selected {
				rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition)
			}
			row := ui.Row().Key(key).Group().Style(rowAttrs...)
			if tooltip != "" {
				row.Tooltip(tooltip)
			}
			row.Children(func() {
				renderIndentGuides()
				if actionID != "" {
					ui.ButtonBase().Key(key+"-main").Label(title).Style(
						s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Justify(s.Start), s.Cursor(s.CursorPointer),
					).OnClick(func() {
						fireAction(opts, actionID)
					}).Children(renderTitleCol)
				} else {
					renderTitleCol()
				}
				if hoverActions {
					renderMetaAndDot()
					overlayBg := pal.SurfaceHover
					if selected {
						overlayBg = tok.accentBg
					}
					ui.Row().Key(key+"-hover-acts").Style(
						s.Position(s.Absolute),
						s.Right(4),
						s.Top(0),
						s.Bottom(0),
						s.Padding(0, 4, 0, 10),
						s.Radius(6),
						s.Background(overlayBg),
						s.Gap(2),
						s.Align(s.Center),
						s.Opacity(0),
						s.GroupHover(s.Opacity(1)),
						s.GroupFocusWithin(s.Opacity(1)),
						s.Hover(s.Opacity(1)),
						components.HoverTransition,
					).Children(func() {
						renderActionBtn(key+"-tert", tertActionID, tertLabel, tertIconName, tertTooltip)
						renderActionBtn(key+"-sec", secActionID, secLabel, secIconName, secTooltip)
					})
				} else {
					ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						renderMetaAndDot()
						renderActionBtn(key+"-tert", tertActionID, tertLabel, tertIconName, tertTooltip)
						renderActionBtn(key+"-sec", secActionID, secLabel, secIconName, secTooltip)
					})
				}
			})
		} else if actionID != "" {
			if !selected {
				rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition)
			}
			rowAttrs = append(rowAttrs, s.Cursor(s.CursorPointer))
			btn := ui.ButtonBase().Key(key).Label(title).Style(rowAttrs...).OnClick(func() {
				fireAction(opts, actionID)
			})
			if tooltip != "" {
				btn.Tooltip(tooltip)
			}
			btn.Children(func() {
				renderIndentGuides()
				renderTitleCol()
				renderMetaAndDot()
			})
		} else {
			row := ui.Row().Key(key).Style(rowAttrs...)
			if tooltip != "" {
				row.Tooltip(tooltip)
			}
			row.Children(func() {
				renderIndentGuides()
				renderTitleCol()
				renderMetaAndDot()
			})
		}

	case contractsdui.NodeDataTable:
		tok := mesoSDUITokens()
		cols := propStringSlice(node.Props, "columns", opts.Locale)
		rows := propTableRows(node.Props, "rows", opts.Locale)
		weights := propFloatSlice(node.Props, "column_weights")
		aligns := propStringSlice(node.Props, "column_aligns", opts.Locale)
		compact := propBool(node.Props, "compact", false)
		hdrPadV, hdrPadH := float32(7), float32(10)
		rowPadV, rowPadH := float32(8), float32(10)
		colGap := float32(10)
		cellFontSize, monoFontSize := float32(12), float32(11.5)
		if compact {
			hdrPadV, hdrPadH = 5, 6
			rowPadV, rowPadH = 5, 6
			colGap = 6
			cellFontSize, monoFontSize = 11.5, 11
		}
		colWeight := func(idx int) float32 {
			if idx < len(weights) && weights[idx] > 0 {
				return weights[idx]
			}
			return 1
		}
		colJustify := func(idx int) s.Attr {
			if idx < len(aligns) {
				switch strings.ToLower(strings.TrimSpace(aligns[idx])) {
				case "right", "end":
					return s.Justify(s.End)
				case "center":
					return s.Justify(s.Center)
				}
			}
			return s.Justify(s.Start)
		}

		emptyTitle := propString(node.Props, "empty_title", opts.Locale)
		emptySubtitle := propString(node.Props, "empty_subtitle", opts.Locale)

		ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			if len(cols) > 0 {
				ui.Row().Key(key+"-hdr").Style(
					s.Width(s.Fill),
					s.Padding(hdrPadV, hdrPadH),
					s.Radius(8),
					s.Background(tok.tableHdrBg),
					s.Gap(colGap),
					s.Align(s.Center),
				).Children(func() {
					for ci, cName := range cols {
						ui.Row().Key(fmt.Sprintf("%s-h%d", key, ci)).Style(
							s.Grow(colWeight(ci)),
							s.MinWidth(0),
							colJustify(ci),
							s.Align(s.Center),
						).Children(func() {
							ui.Text(cName).Style(
								s.FontSize(11),
								s.FontWeight(components.WeightMedium),
								s.TextColor(pal.TextMuted),
								s.SingleLine(true),
							)
						})
					}
				})
			}
			if len(rows) == 0 && (emptyTitle != "" || emptySubtitle != "") {
				ui.Column().Key(key+"-empty").Style(
					s.Width(s.Fill),
					s.Margin(6, 0, 0, 0),
					s.Padding(22, 16),
					s.Radius(10),
					components.SettingsGroupSurface(pal),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Gap(4),
				).Children(func() {
					if emptyTitle != "" {
						ui.Text(emptyTitle).Style(s.FontSize(12.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary))
					}
					if emptySubtitle != "" {
						ui.Text(emptySubtitle).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted))
					}
				})
			}
			for ri, row := range rows {
				rowAttrs := []s.Attr{
					s.Width(s.Fill),
					s.Padding(rowPadV, rowPadH),
					s.Radius(8),
					s.Gap(colGap),
					s.Align(s.Center),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.HoverTransition,
				}
				if ri < len(rows)-1 {
					rowAttrs = append(rowAttrs, s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle))
				}
				ui.Row().Key(fmt.Sprintf("%s-r%d", key, ri)).Style(rowAttrs...).Children(func() {
					for ci, cell := range row {
						cellRow := ui.Row().Key(fmt.Sprintf("%s-r%d-c%d", key, ri, ci)).Style(
							s.Grow(colWeight(ci)),
							s.MinWidth(0),
							colJustify(ci),
							s.Align(s.Center),
						)
						if cell.tooltip != "" {
							cellRow.Tooltip(cell.tooltip)
						}
						cellRow.Children(func() {
							if cell.badge {
								bg, fg := toneColors(pal, cell.tone)
								components.Badge(bg, fg, cell.text)
								return
							}
							col := pal.Text
							if cell.tone != "" && cell.tone != contractsdui.ToneNeutral {
								col = toneTextColor(pal, cell.tone)
							} else if cell.muted {
								col = pal.TextMuted
							}
							txtAttrs := []s.Attr{
								s.FontSize(cellFontSize),
								s.FontFeatures(components.TabularNums),
								s.TextColor(col),
								s.SingleLine(true),
							}
							if cell.mono {
								txtAttrs = append(txtAttrs, s.Font(pal.EffectiveMonoFont()), s.FontSize(monoFontSize))
							}
							if cell.weight == "medium" {
								txtAttrs = append(txtAttrs, s.FontWeight(components.WeightMedium))
							}
							ui.Text(cell.text).Style(txtAttrs...)
						})
					}
				})
			}
		})

	case contractsdui.NodeProgress:
		tok := mesoSDUITokens()
		val := propFloat(node.Props, "value", 0)
		pct := float32(math.Max(0, math.Min(100, float64(val))))
		label := propString(node.Props, "label", opts.Locale)
		valLabel := propString(node.Props, "value_label", opts.Locale)
		caption := propString(node.Props, "caption", opts.Locale)
		if valLabel == "" {
			valLabel = fmt.Sprintf("%.0f%%", pct)
		}
		_, fillColor := toneColors(pal, node.Tone)
		if node.Tone == "" || node.Tone == contractsdui.ToneNeutral {
			fillColor = tok.barAccent
		}
		ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			if label != "" || valLabel != "" {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true), s.MinWidth(0))
					ui.Text(valLabel).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.FontFeatures(components.TabularNums), s.TextColor(pal.Text), s.SingleLine(true), s.NoShrink(true))
				})
			}
			ui.Box().Style(s.Width(s.Fill), s.Height(7), s.Radius(components.RadiusPill), s.Background(tok.barTrack), s.Overflow(s.Clip)).Children(func() {
				if pct > 0 {
					ui.Box().Style(s.Width(s.Percent(pct)), s.Height(s.Fill), s.Radius(components.RadiusPill), s.Background(fillColor), components.ProgressTransition)
				}
			})
			if caption != "" {
				ui.Text(caption).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			}
		})

	case contractsdui.NodeMarkdown:
		md := propString(node.Props, "text", opts.Locale)
		if md == "" {
			md = propString(node.Props, "markdown", opts.Locale)
		}
		mdOpts := opts.MarkdownOpts
		if mdOpts == nil {
			mdOpts = &markdown.Options{}
		}
		markdown.View(md, mdOpts).Key(key).Style(s.Width(s.Fill), s.FontSize(13), s.FontWeight(components.WeightRegular), s.TextColor(pal.Text))

	// ---------------- MyCode Developer Primitives (4) ----------------
	case contractsdui.NodeCodeBlock:
		code := propString(node.Props, "code", opts.Locale)
		lang := propString(node.Props, "language", opts.Locale)
		copyable := propBool(node.Props, "copyable", true)
		copyLbl := opts.CopyLabel
		if copyLbl == "" {
			copyLbl = "Copy"
		}
		components.Inset(pal).Key(key).Style(s.Padding(10, 12), s.Gap(6)).Children(func() {
			if lang != "" || (copyable && opts.OnCopyText != nil) {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
					ui.Text(lang).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
					if copyable && opts.OnCopyText != nil {
						components.GhostButton(pal, copyLbl, nil, pal.TextMuted, false).
							Key(key + "-copy").
							OnClick(func() { opts.OnCopyText(code) })
					}
				})
			}
			ui.Text(code).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(12), s.TextColor(pal.Text))
		})

	case contractsdui.NodeDiffViewer:
		filePath := propString(node.Props, "path", opts.Locale)
		oldText := propString(node.Props, "old", opts.Locale)
		newText := propString(node.Props, "new", opts.Locale)
		h := propFloat(node.Props, "height", 200)
		if h <= 0 {
			h = 200
		}
		if h > 420 {
			h = 420
		}
		oldBuf := editor.NewBuffer(oldText)
		newBuf := editor.NewBuffer(newText)
		if lang := editor.LanguageForText(filePath, newText); lang != nil {
			oldBuf.SetLanguage(lang)
			newBuf.SetLanguage(lang)
		}
		ds := &editor.DiffState{
			Old:        oldBuf,
			New:        newBuf,
			Layout:     editor.DiffUnified,
			Inline:     editor.DiffInlineWordAlt,
			Indicators: editor.DiffClassic,
			Wrap:       true,
		}
		components.Card(pal).Key(key).Style(s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			if filePath != "" {
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Background(pal.Stage), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle)).Children(func() {
					ui.Text(filePath).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true))
				})
			}
			editor.DiffView(ds).Key(key+"-diff").Style(s.Width(s.Fill), s.Height(h))
		})

	case contractsdui.NodeFileChip:
		filePath := propString(node.Props, "path", opts.Locale)
		line := int(propFloat(node.Props, "line", 0))
		label := propString(node.Props, "label", opts.Locale)
		if label == "" {
			label = filePath
			if line > 0 {
				label = fmt.Sprintf("%s:%d", filePath, line)
			}
		}
		btn := ui.ButtonBase().Key(key).Label(label).Style(
			s.Padding(3, 9),
			s.Radius(components.RadiusPill),
			s.Background(pal.SurfaceMuted),
			s.BorderWidth(1),
			s.BorderColor(pal.Border),
			s.Align(s.Center),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)),
			components.HoverTransition,
		).OnClick(func() {
			if opts.OnOpenFile != nil && filePath != "" {
				opts.OnOpenFile(filePath, line)
			} else if node.ActionID != "" {
				fireAction(opts, node.ActionID)
			}
		})
		btn.Children(func() {
			ui.Text(label).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Link), s.SingleLine(true))
		})

	default:
		return false
	}
	return true
}

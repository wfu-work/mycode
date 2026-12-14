package sdui

import (
	"fmt"
	"strings"

	"mycode/internal/components"
	contractsdui "mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func renderLayoutNode(opts RenderOptions, node contractsdui.UINode, pathID string, depth int, pal components.Palette, key string) bool {
	switch node.Kind {
	// ---------------- Layout Primitives (9) ----------------
	case contractsdui.NodeColumn:
		gap := propFloat(node.Props, "gap", 8)
		pad := propFloat(node.Props, "padding", 0)
		attrs := []s.Attr{s.Gap(gap)}
		switch {
		case propBool(node.Props, "grow", false):
			attrs = append(attrs, s.Grow(1), s.MinWidth(0))
		case propBool(node.Props, "fit_content", false) || propBool(node.Props, "hug", false):
			attrs = append(attrs, s.NoShrink(true))
		default:
			attrs = append(attrs, s.Width(s.Fill))
		}
		if pad > 0 {
			attrs = append(attrs, s.Padding(pad))
		}
		ui.Column().Key(key).Style(attrs...).Children(func() {
			renderChildren(opts, node.Children, pathID, depth)
		})

	case contractsdui.NodeRow:
		gap := propFloat(node.Props, "gap", 8)
		pad := propFloat(node.Props, "padding", 0)
		attrs := []s.Attr{s.Gap(gap), alignAttr(propString(node.Props, "align", opts.Locale))}
		switch {
		case propBool(node.Props, "grow", false):
			attrs = append(attrs, s.Grow(1), s.MinWidth(0))
		case propBool(node.Props, "fit_content", false) || propBool(node.Props, "hug", false):
			attrs = append(attrs, s.NoShrink(true))
		default:
			attrs = append(attrs, s.Width(s.Fill))
		}
		if jAttr, ok := justifyAttr(propString(node.Props, "justify", opts.Locale)); ok {
			attrs = append(attrs, jAttr)
		}
		if propBool(node.Props, "wrap", false) {
			attrs = append(attrs, s.Wrap(true))
		}
		if pad > 0 {
			attrs = append(attrs, s.Padding(pad))
		}
		ui.Row().Key(key).Style(attrs...).Children(func() {
			renderChildren(opts, node.Children, pathID, depth)
		})

	case contractsdui.NodeGrid:
		cols := int(propFloat(node.Props, "columns", 2))
		if cols < 1 {
			cols = 1
		}
		if cols > 6 {
			cols = 6
		}
		gap := propFloat(node.Props, "gap", 10)
		ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(gap)).Children(func() {
			for i := 0; i < len(node.Children); i += cols {
				end := min(i+cols, len(node.Children))
				rowIdx := i / cols
				ui.Row().Key(fmt.Sprintf("%s-r%d", key, rowIdx)).Style(s.Width(s.Fill), s.Gap(gap), s.Align(s.Stretch)).Children(func() {
					for j := i; j < end; j++ {
						ui.Column().Key(fmt.Sprintf("%s-c%d", key, j)).Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
							renderNodeRec(opts, node.Children[j], fmt.Sprintf("%s.%d", pathID, j), depth+1)
						})
					}
					for pad := end - i; pad < cols; pad++ {
						ui.Box().Key(fmt.Sprintf("%s-pad%d-%d", key, rowIdx, pad)).Style(s.Grow(1), s.MinWidth(0))
					}
				})
			}
		})

	case contractsdui.NodeSplitPane:
		gap := propFloat(node.Props, "gap", 12)
		vertical := propBool(node.Props, "vertical", false)
		leftWidth := propFloat(node.Props, "left_width", 0)
		if vertical {
			ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(gap)).Children(func() {
				for i, ch := range node.Children {
					ui.Column().Key(fmt.Sprintf("%s-v%d", key, i)).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
						renderNodeRec(opts, ch, fmt.Sprintf("%s.%d", pathID, i), depth+1)
					})
				}
			})
		} else {
			ui.Row().Key(key).Style(s.Width(s.Fill), s.Gap(gap), s.Align(s.Start)).Children(func() {
				for i, ch := range node.Children {
					colAttrs := []s.Attr{s.Grow(1), s.MinWidth(0)}
					if i == 0 && leftWidth > 0 {
						colAttrs = []s.Attr{s.Width(leftWidth), s.NoShrink(true)}
					}
					ui.Column().Key(fmt.Sprintf("%s-h%d", key, i)).Style(colAttrs...).Children(func() {
						renderNodeRec(opts, ch, fmt.Sprintf("%s.%d", pathID, i), depth+1)
					})
				}
			})
		}

	case contractsdui.NodeScroll:
		maxH := propFloat(node.Props, "max_height", 360)
		attrs := []s.Attr{s.Width(s.Fill)}
		if maxH > 0 {
			attrs = append(attrs, s.MaxHeight(maxH))
		}
		ui.ScrollView().Key(key).Scrollbars(propBool(node.Props, "scrollbars", false)).Style(attrs...).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(propFloat(node.Props, "gap", 8))).Children(func() {
				renderChildren(opts, node.Children, pathID, depth)
			})
		})

	case contractsdui.NodeCard:
		tok := mesoSDUITokens()
		hasPad := node.Props != nil && node.Props["padding"] != nil
		pad := propFloat(node.Props, "padding", 16)
		title := propString(node.Props, "title", opts.Locale)
		subtitle := propString(node.Props, "subtitle", opts.Locale)
		badge := propString(node.Props, "badge", opts.Locale)
		badgeTone := contractsdui.Tone(strings.ToLower(strings.TrimSpace(propString(node.Props, "badge_tone", opts.Locale))))
		variant := strings.ToLower(strings.TrimSpace(propString(node.Props, "variant", opts.Locale)))
		headerIcon := propString(node.Props, "icon", opts.Locale)
		headerIconSize := propFloat(node.Props, "icon_size", 32)
		badgeDot := propBool(node.Props, "badge_dot", false)

		cardAttrs := []s.Attr{
			s.Width(s.Fill),
			s.Radius(14),
			s.Gap(propFloat(node.Props, "gap", 10)),
		}
		if propBool(node.Props, "fill_height", false) {
			cardAttrs = append(cardAttrs, s.Height(s.Fill))
		}
		if hasPad {
			cardAttrs = append(cardAttrs, s.Padding(pad))
		} else {
			cardAttrs = append(cardAttrs, s.Padding(16, 18))
		}
		switch {
		case node.Tone == contractsdui.ToneDanger:
			cardAttrs = append(cardAttrs, s.Background(pal.DangerBg), s.BorderWidth(1), s.BorderColor(pal.Danger))
		case node.Tone == contractsdui.ToneWarning:
			cardAttrs = append(cardAttrs, s.Background(pal.WarningBg), s.BorderWidth(1), s.BorderColor(pal.Warning.Alpha(0.35)))
		case variant == "tonal":
			cardAttrs = append(cardAttrs, components.SettingsGroupSurface(pal))
		case variant == "quiet":
			cardAttrs = append(cardAttrs,
				s.Background(s.LightDark(pal.SurfaceMuted.Alpha(0.42), pal.SurfaceMuted.Alpha(0.32))),
				s.BorderWidth(0.5),
				s.BorderColor(pal.BorderSubtle.Alpha(0.85)),
				s.Hover(
					s.Background(s.LightDark(pal.SurfaceMuted.Alpha(0.75), pal.SurfaceMuted.Alpha(0.55))),
					s.BorderColor(pal.Border),
				),
				components.HoverTransition,
			)
		default:
			cardAttrs = append(cardAttrs, s.Background(tok.cardSubtle), s.BorderWidth(0.5), s.BorderColor(tok.hairline))
		}
		ui.Column().Key(key).Style(cardAttrs...).Children(func() {
			if title != "" || subtitle != "" || badge != "" {
				hdrAttrs := []s.Attr{s.Width(s.Fill), s.Gap(3)}
				if len(node.Children) > 0 {
					hdrAttrs = append(hdrAttrs, s.Padding(0, 0, 4, 0))
				}
				if propBool(node.Props, "header_divider", false) && len(node.Children) > 0 {
					hdrAttrs = append(hdrAttrs, s.Padding(0, 0, 10, 0), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(pal.BorderSubtle))
				}
				ui.Column().Style(hdrAttrs...).Children(func() {
					if title != "" || badge != "" || headerIcon != "" {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(10), s.Grow(1), s.MinWidth(0)).Children(func() {
								if headerIcon != "" {
									if svg, defCol, ok := resolveSDUIIcon(headerIcon, pal); ok {
										if strings.HasPrefix(strings.ToLower(strings.TrimSpace(headerIcon)), "im_") {
											ui.Image(svg).Style(s.Width(headerIconSize), s.Height(headerIconSize), s.NoShrink(true))
										} else {
											ui.Icon(svg).Style(s.FontSize(headerIconSize), s.TextColor(defCol), s.NoShrink(true))
										}
									}
								}
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
									if title != "" {
										tSize := float32(14)
										tWeight := components.WeightSemibold
										tCol := pal.Text
										if variant == "quiet" {
											tSize = 13
											tWeight = components.WeightMedium
											tCol = pal.TextSecondary
										}
										ui.Text(title).Style(
											s.FontSize(tSize),
											s.FontWeight(tWeight),
											s.LetterSpacing(components.TrackingHeading),
											s.TextColor(tCol),
											s.SingleLine(true),
											s.MinWidth(0),
										)
									}
									if subtitle != "" && headerIcon != "" {
										subAttrs := []s.Attr{s.FontSize(11.5), s.TextColor(pal.TextMuted), s.SingleLine(true)}
										if propBool(node.Props, "subtitle_mono", false) {
											subAttrs = append(subAttrs, s.Font(pal.EffectiveMonoFont()))
										}
										ui.Text(subtitle).Style(subAttrs...)
									}
								})
							})
							if badge != "" {
								bg, fg := toneColors(pal, badgeTone)
								if badgeDot {
									ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
										ui.Box().Style(s.Width(7), s.Height(7), s.Radius(components.RadiusPill), s.Background(fg), s.NoShrink(true))
										ui.Text(badge).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true))
									})
								} else {
									components.Badge(bg, fg, badge)
								}
							}
						})
					}
					if subtitle != "" && headerIcon == "" {
						ui.Text(subtitle).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					}
				})
			}
			renderChildren(opts, node.Children, pathID, depth)
		})

	case contractsdui.NodeInset:
		pad := propFloat(node.Props, "padding", 10)
		inVar := strings.ToLower(strings.TrimSpace(propString(node.Props, "variant", opts.Locale)))
		if inVar == "quiet" {
			ui.Column().Key(key).Style(
				s.Width(s.Fill),
				s.Radius(8),
				s.Background(s.LightDark(pal.Background.Alpha(0.58), pal.Background.Alpha(0.28))),
				s.BorderWidth(0.5),
				s.BorderColor(pal.BorderSubtle.Alpha(0.55)),
				s.Padding(pad),
				s.Gap(propFloat(node.Props, "gap", 6)),
			).Children(func() {
				renderChildren(opts, node.Children, pathID, depth)
			})
			break
		}
		components.Inset(pal).Key(key).Style(s.Padding(pad), s.Gap(propFloat(node.Props, "gap", 6))).Children(func() {
			renderChildren(opts, node.Children, pathID, depth)
		})

	case contractsdui.NodeDivider:
		components.Divider(pal).Key(key)

	case contractsdui.NodeSpacer:
		if propBool(node.Props, "grow", false) {
			ui.Box().Key(key).Style(s.Grow(1))
		} else {
			sz := propFloat(node.Props, "size", 8)
			ui.Box().Key(key).Style(s.Width(sz), s.Height(sz), s.NoShrink(true))
		}

	// ---------------- Data Display Primitives (10) ----------------

	case contractsdui.NodeEmptyState:
		title := propString(node.Props, "title", opts.Locale)
		subtitle := propString(node.Props, "subtitle", opts.Locale)
		ui.Column().Key(key).Style(
			s.Width(s.Fill),
			s.Padding(24, 18),
			s.Radius(10),
			components.SettingsGroupSurface(pal),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Gap(5),
		).Children(func() {
			if title != "" {
				ui.Text(title).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
			}
			if subtitle != "" {
				ui.Text(subtitle).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			}
			renderChildren(opts, node.Children, pathID, depth)
		})

	case contractsdui.NodeCollapsible:
		title := propString(node.Props, "title", opts.Locale)
		openSig := opts.State.OpenSignal(key, propBool(node.Props, "default_open", false))
		ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			hdr := ui.ButtonBase().Key(key+"-toggle").Label(title).Style(
				s.Width(s.Fill),
				s.Padding(6, 8),
				s.Radius(components.RadiusControl),
				s.Justify(s.SpaceBetween),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).OnClick(func() {
				openSig.Set(!openSig.Peek())
			})
			hdr.Children(func() {
				ui.Text(title).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				ui.Text(func() string {
					if openSig.Get() {
						return "▾"
					}
					return "▸"
				}).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			})
			ui.Show(openSig, func() {
				ui.Column().Key(key+"-body").Style(s.Width(s.Fill), s.Padding(0, 0, 0, 12), s.BorderWidth(0, 0, 0, 2), s.BorderColor(pal.BorderSubtle), s.Gap(6)).Children(func() {
					renderChildren(opts, node.Children, pathID, depth)
				})
			})
		})

	default:
		return false
	}
	return true
}

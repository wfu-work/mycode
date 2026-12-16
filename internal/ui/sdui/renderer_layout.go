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
		padX := propFloat(node.Props, "pad_x", -1)
		padY := propFloat(node.Props, "pad_y", -1)
		padTop := propFloat(node.Props, "pad_top", -1)
		padBottom := propFloat(node.Props, "pad_bottom", -1)
		attrs := []s.Attr{s.Gap(gap)}
		switch {
		case propBool(node.Props, "full_height", false):
			attrs = append(attrs, s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0))
		case propBool(node.Props, "grow", false):
			attrs = append(attrs, s.Grow(1), s.MinWidth(0))
		case propBool(node.Props, "fit_content", false) || propBool(node.Props, "hug", false):
			attrs = append(attrs, s.NoShrink(true))
		default:
			attrs = append(attrs, s.Width(s.Fill))
		}
		if propBool(node.Props, "no_shrink", false) {
			attrs = append(attrs, s.NoShrink(true))
		}
		if mw := propFloat(node.Props, "max_width", 0); mw > 0 {
			attrs = append(attrs, s.MaxWidth(mw))
		}
		if al := strings.TrimSpace(propString(node.Props, "align", opts.Locale)); al != "" {
			attrs = append(attrs, alignAttr(al))
		}
		if jAttr, ok := justifyAttr(propString(node.Props, "justify", opts.Locale)); ok {
			attrs = append(attrs, jAttr)
		}
		if padTop >= 0 || padBottom >= 0 || padX >= 0 || padY >= 0 {
			top := pad
			bottom := pad
			horiz := pad
			if padY >= 0 {
				top, bottom = padY, padY
			}
			if padX >= 0 {
				horiz = padX
			}
			if padTop >= 0 {
				top = padTop
			}
			if padBottom >= 0 {
				bottom = padBottom
			}
			attrs = append(attrs, s.Padding(top, horiz, bottom, horiz))
		} else if pad > 0 {
			attrs = append(attrs, s.Padding(pad))
		}
		if propBool(node.Props, "bottom_divider", false) {
			attrs = append(attrs, s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(pal.BorderSubtle))
		}
		ui.Column().Key(key).Style(attrs...).Children(func() {
			renderChildren(opts, node.Children, pathID, depth)
		})

	case contractsdui.NodeRow:
		gap := propFloat(node.Props, "gap", 8)
		pad := propFloat(node.Props, "padding", 0)
		padX := propFloat(node.Props, "pad_x", -1)
		padY := propFloat(node.Props, "pad_y", -1)
		attrs := []s.Attr{s.Gap(gap), alignAttr(propString(node.Props, "align", opts.Locale))}
		switch {
		case propBool(node.Props, "grow", false):
			attrs = append(attrs, s.Grow(1), s.MinWidth(0))
		case propBool(node.Props, "fit_content", false) || propBool(node.Props, "hug", false):
			attrs = append(attrs, s.NoShrink(true))
		default:
			attrs = append(attrs, s.Width(s.Fill))
		}
		if propBool(node.Props, "no_shrink", false) {
			attrs = append(attrs, s.NoShrink(true))
		}
		if mw := propFloat(node.Props, "max_width", 0); mw > 0 {
			attrs = append(attrs, s.MaxWidth(mw))
		}
		if jAttr, ok := justifyAttr(propString(node.Props, "justify", opts.Locale)); ok {
			attrs = append(attrs, jAttr)
		}
		if propBool(node.Props, "wrap", false) {
			attrs = append(attrs, s.Wrap(true))
		}
		if padX >= 0 || padY >= 0 {
			py := pad
			px := pad
			if padY >= 0 {
				py = padY
			}
			if padX >= 0 {
				px = padX
			}
			attrs = append(attrs, s.Padding(py, px))
		} else if pad > 0 {
			attrs = append(attrs, s.Padding(pad))
		}
		if propBool(node.Props, "bottom_divider", false) {
			attrs = append(attrs, s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(pal.BorderSubtle))
		}
		row := ui.Row().Key(key).Style(attrs...)
		if propBool(node.Props, "drag_window", false) || (opts.DragTopHeader && depth == 1 && pathID == "root.0") {
			row.DragWindow()
		}
		row.Children(func() {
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
		ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(gap), s.NoShrink(true)).Children(func() {
			for i := 0; i < len(node.Children); i += cols {
				end := min(i+cols, len(node.Children))
				rowIdx := i / cols
				ui.Row().Key(fmt.Sprintf("%s-r%d", key, rowIdx)).Style(s.Width(s.Fill), s.Gap(gap), s.Align(s.Stretch), s.NoShrink(true)).Children(func() {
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
		grow := propBool(node.Props, "grow", false)
		centerContent := propBool(node.Props, "center_content", false)
		maxW := propFloat(node.Props, "max_width", 0)
		padX := propFloat(node.Props, "pad_x", 0)
		padY := propFloat(node.Props, "pad_y", 0)
		minH := propFloat(node.Props, "min_height", 0)
		maxH := propFloat(node.Props, "max_height", 360)
		attrs := []s.Attr{s.Width(s.Fill)}
		if grow {
			attrs = append(attrs, s.Grow(1), s.MinHeight(0))
		} else {
			if minH > 0 {
				attrs = append(attrs, s.MinHeight(minH))
			}
			if maxH > 0 {
				attrs = append(attrs, s.MaxHeight(maxH))
			}
		}
		if padX > 0 || padY > 0 {
			attrs = append(attrs, s.Padding(padY, padX))
		}
		scrollEl := ui.ScrollView().Key(key).Scrollbars(propBool(node.Props, "scrollbars", false)).Style(attrs...)
		scrollSz := scrollEl.Size()
		scrollEl.Children(func() {
			innerGap := propFloat(node.Props, "gap", 8)
			if centerContent || maxW > 0 {
				wrapAttrs := []s.Attr{s.Width(s.Fill), s.Align(s.Center)}
				if centerContent {
					wrapAttrs = append(wrapAttrs,
						s.MinHeight(func() float32 {
							if h := scrollSz.Get().Height - padY*2; h > 0 {
								return h
							}
							return 0
						}),
						s.Justify(s.Center),
						s.Padding(0, 0, 20, 0),
					)
				}
				ui.Column().Style(wrapAttrs...).Children(func() {
					colAttrs := []s.Attr{s.Width(s.Fill), s.Gap(innerGap)}
					if maxW > 0 {
						colAttrs = append(colAttrs, s.MaxWidth(maxW))
					}
					if centerContent {
						colAttrs = append(colAttrs, s.Align(s.Center))
					}
					ui.Column().Style(colAttrs...).Children(func() {
						renderChildren(opts, node.Children, pathID, depth)
					})
				})
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Gap(innerGap)).Children(func() {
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
		if variant == "composer" {
			components.ComposerSurface(pal).Key(key).Style(s.NoShrink(true)).Children(func() {
				renderChildren(opts, node.Children, pathID, depth)
			})
			return true
		}
		if variant == "user_bubble" {
			ts := propString(node.Props, "timestamp", opts.Locale)
			ui.Column().Key(key).Style(s.Width(s.Fill), s.Align(s.End), s.Gap(4)).Children(func() {
				ui.Column().Style(
					s.MaxWidth(580),
					s.Padding(10, 14),
					s.Radius(16),
					s.Background(pal.SurfaceMuted),
					s.BorderWidth(0.5),
					s.BorderColor(pal.BorderSubtle),
					s.Gap(4),
				).Children(func() {
					renderChildren(opts, node.Children, pathID, depth)
				})
				if ts != "" {
					ui.Text(ts).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.Padding(0, 6, 0, 0), s.SingleLine(true))
				}
			})
			return true
		}
		if variant == "assistant_msg" {
			ui.Column().Key(key).Style(
				s.Width(s.Fill),
				s.Padding(6, 2, 10, 2),
				s.Gap(8),
			).Children(func() {
				renderChildren(opts, node.Children, pathID, depth)
			})
			return true
		}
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
										if isFullColorBrandIcon(headerIcon) {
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
		growInset := propBool(node.Props, "grow", false)
		if inVar == "quiet" {
			qAttrs := []s.Attr{
				s.Width(s.Fill),
				s.Radius(8),
				s.Background(s.LightDark(pal.Background.Alpha(0.58), pal.Background.Alpha(0.28))),
				s.BorderWidth(0.5),
				s.BorderColor(pal.BorderSubtle.Alpha(0.55)),
				s.Padding(pad),
				s.Gap(propFloat(node.Props, "gap", 6)),
			}
			if growInset {
				qAttrs = append(qAttrs, s.Grow(1))
			}
			ui.Column().Key(key).Style(qAttrs...).Children(func() {
				renderChildren(opts, node.Children, pathID, depth)
			})
			break
		}
		inAttrs := []s.Attr{s.Padding(pad), s.Gap(propFloat(node.Props, "gap", 6))}
		if growInset {
			inAttrs = append(inAttrs, s.Grow(1))
		}
		components.Inset(pal).Key(key).Style(inAttrs...).Children(func() {
			renderChildren(opts, node.Children, pathID, depth)
		})

	case contractsdui.NodeDivider:
		if propBool(node.Props, "vertical", false) {
			h := propFloat(node.Props, "height", 12)
			ui.Box().Key(key).Style(s.Width(1), s.Height(h), s.Background(pal.Border), s.NoShrink(true))
		} else {
			components.Divider(pal).Key(key)
		}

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
		variant := strings.ToLower(strings.TrimSpace(propString(node.Props, "variant", opts.Locale)))
		if variant == "hero" {
			emblemIcon := propString(node.Props, "icon", opts.Locale)
			emblemText := propString(node.Props, "emblem_text", opts.Locale)
			pillText := propString(node.Props, "pill_text", opts.Locale)
			pillIcon := propString(node.Props, "pill_icon", opts.Locale)
			accentFg := components.MesoSettingsTokens().ActiveIcon
			ui.Column().Key(key).Style(
				s.Width(s.Fill),
				s.MaxWidth(640),
				s.Gap(20),
				s.Padding(12, 0),
				s.Align(s.Center),
			).Children(func() {
				// Elevated 56x56 hero emblem card matching native blank-session canvas.
				ui.Box().Style(
					s.Width(56),
					s.Height(56),
					s.Radius(16),
					s.Background(pal.Surface),
					s.BorderWidth(1),
					s.BorderColor(pal.Border),
					s.Shadow(
						s.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: -2, Color: pal.ShadowSoft},
						s.BoxShadow{X: 0, Y: 1, Blur: 2, Color: pal.ShadowSoft},
					),
					s.Align(s.Center),
					s.Justify(s.Center),
				).Children(func() {
					if emblemText != "" {
						ui.Text(emblemText).Style(
							s.Font(pal.EffectiveMonoFont()),
							s.FontSize(15),
							s.FontWeight(components.WeightSemibold),
							s.TextColor(accentFg),
							s.SingleLine(true),
						)
					} else if svg, _, ok := resolveSDUIIcon(emblemIcon, pal); ok {
						ui.Icon(svg).Style(s.FontSize(24), s.TextColor(accentFg))
					} else if svg, _, ok := resolveSDUIIcon("users", pal); ok {
						ui.Icon(svg).Style(s.FontSize(24), s.TextColor(accentFg))
					}
				})

				ui.Column().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					if title != "" {
						ui.Text(title).Style(
							s.FontSize(21),
							s.FontWeight(components.WeightSemibold),
							s.LetterSpacing(components.TrackingHeading),
							s.TextColor(pal.Text),
						)
					}
					if pillText != "" {
						ui.Row().Style(
							s.Padding(4, 11),
							s.Gap(6),
							s.Radius(components.RadiusPill),
							s.Background(pal.SurfaceMuted),
							s.BorderWidth(1),
							s.BorderColor(pal.BorderSubtle),
							s.Align(s.Center),
						).Children(func() {
							if svg, _, ok := resolveSDUIIcon(pillIcon, pal); ok {
								ui.Icon(svg).Style(s.FontSize(11.5), s.TextColor(pal.IconMuted), s.NoShrink(true))
							}
							ui.Text(pillText).Style(
								s.FontSize(11.5),
								s.FontWeight(components.WeightMedium),
								s.TextColor(pal.TextSecondary),
								s.SingleLine(true),
							)
						})
					}
					if subtitle != "" {
						ui.Text(subtitle).Style(
							s.MaxWidth(480),
							s.FontSize(12.5),
							s.TextColor(pal.TextMuted),
							s.TextAlign(s.Center),
						)
					}
				})

				if len(node.Children) > 0 {
					renderChildren(opts, node.Children, pathID, depth)
				}
			})
			return true
		}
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
		leadIcon := propString(node.Props, "icon", opts.Locale)
		openSig := opts.State.OpenSignal(key, propBool(node.Props, "default_open", false))
		ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			hdr := ui.ButtonBase().Key(key+"-toggle").Label(title).Style(
				s.Width(s.Fill),
				s.Padding(6, 8),
				s.Radius(components.RadiusControl),
				s.Justify(s.SpaceBetween),
				s.Align(s.Center),
				s.Gap(8),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).OnClick(func() {
				openSig.Set(!openSig.Peek())
			})
			hdr.Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Grow(1), s.MinWidth(0)).Children(func() {
					if svg, _, ok := resolveSDUIIcon(leadIcon, pal); ok {
						ui.Icon(svg).Style(s.FontSize(13.5), s.TextColor(pal.TextMuted), s.NoShrink(true))
					}
					ui.Text(title).Style(s.FontSize(12.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
				})
				chevOpen, _, okDown := resolveSDUIIcon("chevron_down", pal)
				chevClosed, _, okRight := resolveSDUIIcon("chevron_right", pal)
				if okDown && okRight {
					ui.Icon(func() *ui.SVG {
						if openSig.Get() {
							return chevOpen
						}
						return chevClosed
					}).Style(s.FontSize(13), s.TextColor(pal.TextMuted), s.NoShrink(true))
				} else {
					ui.Text(func() string {
						if openSig.Get() {
							return "▾"
						}
						return "▸"
					}).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.NoShrink(true))
				}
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

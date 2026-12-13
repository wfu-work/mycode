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

// RenderOptions configures native Arc SDUI rendering for one mounted plugin surface.
type RenderOptions struct {
	Palette         components.Palette
	Locale          string
	ScopeKey        string // Unique host scope (e.g. pane.ID+":"+tab.ID, "slot:...", "inspector:...")
	PluginID        string
	ViewID          string
	State           *ViewState
	MarkdownOpts    *markdown.Options
	RetryLabel      string
	DisableLabel    string
	CopyLabel       string
	OnAction        func(actionID string, formValues map[string]any)
	OnOpenFile      func(path string, line int)
	OnCopyText      func(text string)
	OnRetry         func()
	OnDisablePlugin func(pluginID string)
	RunOnUI         func(func())

	// testNodeHook is used exclusively by white-box tests (e.g. panic boundary verification).
	testNodeHook func(node contractsdui.UINode)
}

// RenderNode validates and renders a complete Arc SDUI tree with scoped keys
// and a panic isolation boundary so a broken plugin never crashes MyCode.
func RenderNode(opts RenderOptions, root *contractsdui.UINode) {
	if root == nil {
		return
	}
	if err := contractsdui.ValidateTree(root); err != nil {
		renderIsolatedErrorCard(opts, fmt.Sprintf("Invalid plugin UI: %v", err))
		return
	}
	if opts.State == nil {
		opts.State = NewViewState(opts.ScopeKey, opts.PluginID, opts.ViewID)
	}
	renderWithBoundary(opts, func() {
		renderNodeRec(opts, *root, "root", 0)
	})
}

func renderWithBoundary(opts RenderOptions, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			renderIsolatedErrorCard(opts, fmt.Sprintf("Plugin UI panic recovered: %v", r))
		}
	}()
	fn()
}

func renderIsolatedErrorCard(opts RenderOptions, detail string) {
	pal := opts.Palette
	retryLbl := opts.RetryLabel
	if retryLbl == "" {
		retryLbl = "Retry"
	}
	disableLbl := opts.DisableLabel
	if disableLbl == "" {
		disableLbl = "Disable Plugin"
	}
	title := "Plugin UI error"
	if opts.PluginID != "" {
		title = fmt.Sprintf("Plugin UI isolated (%s)", opts.PluginID)
	}

	components.Card(pal).Key(scopedKey(opts, "err-boundary")).Style(
		s.Width(s.Fill),
		s.Background(pal.DangerBg),
		s.BorderWidth(1),
		s.BorderColor(pal.Danger),
		s.Padding(12, 14),
		s.Gap(8),
	).Children(func() {
		ui.Text(title).Style(
			s.FontSize(13),
			s.FontWeight(components.WeightMedium),
			s.TextColor(pal.Danger),
		)
		ui.Text(detail).Style(
			s.FontSize(12),
			s.TextColor(pal.TextSecondary),
		)
		if opts.OnRetry != nil || (opts.OnDisablePlugin != nil && opts.PluginID != "") {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				if opts.OnRetry != nil {
					components.SecondaryButton(pal, retryLbl, nil).
						Key(scopedKey(opts, "err-retry")).
						OnClick(func() { opts.OnRetry() })
				}
				if opts.OnDisablePlugin != nil && opts.PluginID != "" {
					components.GhostButton(pal, disableLbl, nil, pal.Danger, false).
						Key(scopedKey(opts, "err-disable")).
						OnClick(func() { opts.OnDisablePlugin(opts.PluginID) })
				}
			})
		}
	})
}

func scopedKey(opts RenderOptions, local string) string {
	return fmt.Sprintf("sdui:%s:%s:%s:%s", opts.ScopeKey, opts.PluginID, opts.ViewID, local)
}

func nodeKey(opts RenderOptions, node contractsdui.UINode, pathID string) string {
	if id := strings.TrimSpace(node.ID); id != "" {
		return scopedKey(opts, id+"@"+pathID)
	}
	return scopedKey(opts, pathID)
}

func toneColors(pal components.Palette, tone contractsdui.Tone) (bg, fg s.Color) {
	switch tone {
	case contractsdui.ToneSuccess:
		return pal.SuccessBg, pal.Success
	case contractsdui.ToneWarning:
		return pal.WarningBg, pal.Warning
	case contractsdui.ToneDanger:
		return pal.DangerBg, pal.Danger
	case contractsdui.ToneAccent:
		return pal.SurfaceMuted, pal.Link
	default:
		return pal.SurfaceMuted, pal.TextSecondary
	}
}

func toneTextColor(pal components.Palette, tone contractsdui.Tone) s.Color {
	switch tone {
	case contractsdui.ToneSuccess:
		return pal.Success
	case contractsdui.ToneWarning:
		return pal.Warning
	case contractsdui.ToneDanger:
		return pal.Danger
	case contractsdui.ToneAccent:
		return pal.Link
	default:
		return pal.Text
	}
}

func fireAction(opts RenderOptions, actionID string) {
	if opts.OnAction == nil || strings.TrimSpace(actionID) == "" {
		return
	}
	opts.OnAction(actionID, opts.State.SnapshotFormValues())
}

func renderChildren(opts RenderOptions, children []contractsdui.UINode, parentPath string, depth int) {
	for i, ch := range children {
		renderNodeRec(opts, ch, fmt.Sprintf("%s.%d", parentPath, i), depth+1)
	}
}

func renderNodeRec(opts RenderOptions, node contractsdui.UINode, pathID string, depth int) {
	if depth > contractsdui.MaxTreeDepth {
		return
	}
	if opts.testNodeHook != nil {
		opts.testNodeHook(node)
	}
	pal := opts.Palette
	key := nodeKey(opts, node, pathID)

	switch node.Kind {
	// ---------------- Layout Primitives (9) ----------------
	case contractsdui.NodeColumn:
		gap := propFloat(node.Props, "gap", 8)
		pad := propFloat(node.Props, "padding", 0)
		attrs := []s.Attr{s.Width(s.Fill), s.Gap(gap)}
		if pad > 0 {
			attrs = append(attrs, s.Padding(pad))
		}
		ui.Column().Key(key).Style(attrs...).Children(func() {
			renderChildren(opts, node.Children, pathID, depth)
		})

	case contractsdui.NodeRow:
		gap := propFloat(node.Props, "gap", 8)
		pad := propFloat(node.Props, "padding", 0)
		attrs := []s.Attr{s.Width(s.Fill), s.Gap(gap), alignAttr(propString(node.Props, "align", opts.Locale))}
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
						ui.Column().Key(fmt.Sprintf("%s-c%d", key, j)).Style(s.Grow(1), s.MinWidth(0)).Children(func() {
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
		if vertical {
			ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(gap)).Children(func() {
				for i, ch := range node.Children {
					ui.Column().Key(fmt.Sprintf("%s-v%d", key, i)).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
						renderNodeRec(opts, ch, fmt.Sprintf("%s.%d", pathID, i), depth+1)
					})
				}
			})
		} else {
			ui.Row().Key(key).Style(s.Width(s.Fill), s.Gap(gap), s.Align(s.Stretch)).Children(func() {
				for i, ch := range node.Children {
					ui.Column().Key(fmt.Sprintf("%s-h%d", key, i)).Style(s.Grow(1), s.MinWidth(0)).Children(func() {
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
		ui.ScrollView().Key(key).Style(attrs...).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(propFloat(node.Props, "gap", 8))).Children(func() {
				renderChildren(opts, node.Children, pathID, depth)
			})
		})

	case contractsdui.NodeCard:
		pad := propFloat(node.Props, "padding", 14)
		title := propString(node.Props, "title", opts.Locale)
		subtitle := propString(node.Props, "subtitle", opts.Locale)
		cardAttrs := []s.Attr{s.Padding(pad), s.Gap(propFloat(node.Props, "gap", 8))}
		if node.Tone == contractsdui.ToneDanger {
			cardAttrs = append(cardAttrs, s.Background(pal.DangerBg), s.BorderColor(pal.Danger))
		} else if node.Tone == contractsdui.ToneWarning {
			cardAttrs = append(cardAttrs, s.Background(pal.WarningBg))
		}
		components.Card(pal).Key(key).Style(cardAttrs...).Children(func() {
			if title != "" || subtitle != "" {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					if title != "" {
						ui.Text(title).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.LetterSpacing(components.TrackingHeading), s.TextColor(pal.Text))
					}
					if subtitle != "" {
						ui.Text(subtitle).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					}
				})
			}
			renderChildren(opts, node.Children, pathID, depth)
		})

	case contractsdui.NodeInset:
		pad := propFloat(node.Props, "padding", 10)
		components.Inset(pal).Key(key).Style(s.Padding(pad), s.Gap(propFloat(node.Props, "gap", 6))).Children(func() {
			renderChildren(opts, node.Children, pathID, depth)
		})

	case contractsdui.NodeDivider:
		components.Divider(pal).Key(key)

	case contractsdui.NodeSpacer:
		sz := propFloat(node.Props, "size", 8)
		ui.Box().Key(key).Style(s.Width(sz), s.Height(sz), s.NoShrink(true))

	// ---------------- Data Display Primitives (10) ----------------
	case contractsdui.NodeText:
		txt := propString(node.Props, "text", opts.Locale)
		size := propFloat(node.Props, "size", 13)
		col := toneTextColor(pal, node.Tone)
		if propBool(node.Props, "muted", false) && node.Tone == "" {
			col = pal.TextMuted
		} else if propBool(node.Props, "secondary", false) && node.Tone == "" {
			col = pal.TextSecondary
		}
		weight := components.WeightRegular
		if strings.EqualFold(propString(node.Props, "weight", opts.Locale), "medium") {
			weight = components.WeightMedium
		}
		attrs := []s.Attr{s.FontSize(size), s.FontWeight(weight), s.TextColor(col)}
		if propBool(node.Props, "mono", false) {
			attrs = append(attrs, s.Font(pal.EffectiveMonoFont()))
		}
		if propBool(node.Props, "single_line", false) {
			attrs = append(attrs, s.SingleLine(true))
		}
		ui.Text(txt).Key(key).Style(attrs...)

	case contractsdui.NodeKpiMetric:
		label := propString(node.Props, "label", opts.Locale)
		val := propString(node.Props, "value", opts.Locale)
		delta := propString(node.Props, "delta", opts.Locale)
		caption := propString(node.Props, "caption", opts.Locale)
		components.Inset(pal).Key(key).Style(s.Padding(10, 12), s.Gap(4)).Children(func() {
			if label != "" {
				ui.Text(label).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
			}
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(val).Style(
					s.FontSize(18),
					s.FontWeight(components.WeightMedium),
					s.FontFeatures(components.TabularNums),
					s.LetterSpacing(components.TrackingHeading),
					s.TextColor(toneTextColor(pal, node.Tone)),
					s.SingleLine(true),
				)
				if delta != "" {
					bg, fg := toneColors(pal, node.Tone)
					components.Badge(bg, fg, delta)
				}
			})
			if caption != "" {
				ui.Text(caption).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			}
		})

	case contractsdui.NodeStatusPill:
		label := propString(node.Props, "label", opts.Locale)
		bg, fg := toneColors(pal, node.Tone)
		spinning := propBool(node.Props, "spinning", false)
		ui.Box().Key(key).Children(func() {
			components.StatusPill(bg, fg, nil, spinning, label)
		})

	case contractsdui.NodeBadge:
		label := propString(node.Props, "label", opts.Locale)
		bg, fg := toneColors(pal, node.Tone)
		ui.Box().Key(key).Children(func() {
			components.Badge(bg, fg, label)
		})

	case contractsdui.NodeKeyValueRow:
		kLabel := propString(node.Props, "label", opts.Locale)
		vLabel := propString(node.Props, "value", opts.Locale)
		valAttrs := []s.Attr{s.FontSize(12), s.TextColor(toneTextColor(pal, node.Tone)), s.SingleLine(true)}
		if propBool(node.Props, "mono", false) {
			valAttrs = append(valAttrs, s.Font(pal.EffectiveMonoFont()))
		}
		ui.Row().Key(key).Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(10), s.Padding(3, 0)).Children(func() {
			ui.Text(kLabel).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.SingleLine(true))
			ui.Text(vLabel).Style(valAttrs...)
		})

	case contractsdui.NodeListItem:
		title := propString(node.Props, "title", opts.Locale)
		subtitle := propString(node.Props, "subtitle", opts.Locale)
		meta := propString(node.Props, "meta", opts.Locale)
		dense := propBool(node.Props, "dense", false)
		indent := float32(propFloat(node.Props, "indent", 0))
		secActionID := strings.TrimSpace(propString(node.Props, "secondary_action_id", opts.Locale))
		secLabel := propString(node.Props, "secondary_label", opts.Locale)
		actionID := strings.TrimSpace(node.ActionID)

		padV := float32(8)
		padH := float32(10)
		titleSize := float32(13)
		if dense {
			padV = 4
			padH = 8
			titleSize = 12
		}
		titleColor := pal.Text
		if node.Tone != "" && node.Tone != contractsdui.ToneNeutral {
			titleColor = toneTextColor(pal, node.Tone)
		}
		metaColor := pal.TextMuted
		if node.Tone != "" && node.Tone != contractsdui.ToneNeutral {
			metaColor = toneTextColor(pal, node.Tone)
		}

		renderTitleCol := func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(title).Style(s.FontSize(titleSize), s.FontWeight(components.WeightMedium), s.TextColor(titleColor), s.SingleLine(true))
				if subtitle != "" {
					ui.Text(subtitle).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
				}
			})
		}

		rowAttrs := []s.Attr{
			s.Width(s.Fill),
			s.Padding(padV, padH, padV, padH+indent),
			s.Radius(components.RadiusControl),
			s.Justify(s.SpaceBetween),
			s.Align(s.Center),
			s.Gap(8),
		}
		if !dense {
			rowAttrs = append(rowAttrs, s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle))
		}
		if secActionID != "" && secLabel != "" {
			rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition)
			ui.Row().Key(key).Style(rowAttrs...).Children(func() {
				if actionID != "" {
					ui.ButtonBase().Key(key+"-main").Label(title).Style(
						s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Justify(s.Start), s.Cursor(s.CursorPointer),
					).OnClick(func() {
						fireAction(opts, actionID)
					}).Children(renderTitleCol)
				} else {
					renderTitleCol()
				}
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					if meta != "" {
						ui.Text(meta).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.FontWeight(components.WeightMedium), s.FontFeatures(components.TabularNums), s.TextColor(metaColor), s.SingleLine(true))
					}
					ui.ButtonBase().Key(key+"-sec").Label(secLabel).Style(
						s.Padding(2, 6),
						s.Radius(5),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.SurfaceActive)),
						components.HoverTransition,
					).OnClick(func() {
						fireAction(opts, secActionID)
					}).Children(func() {
						ui.Text(secLabel).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.SingleLine(true))
					})
				})
			})
		} else if actionID != "" {
			rowAttrs = append(rowAttrs, s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition)
			ui.ButtonBase().Key(key).Label(title).Style(rowAttrs...).OnClick(func() {
				fireAction(opts, actionID)
			}).Children(func() {
				renderTitleCol()
				if meta != "" {
					ui.Text(meta).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(metaColor), s.SingleLine(true), s.NoShrink(true))
				}
			})
		} else {
			ui.Row().Key(key).Style(rowAttrs...).Children(func() {
				renderTitleCol()
				if meta != "" {
					ui.Text(meta).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(metaColor), s.SingleLine(true), s.NoShrink(true))
				}
			})
		}

	case contractsdui.NodeDataTable:
		cols := propStringSlice(node.Props, "columns", opts.Locale)
		rows := propMatrix(node.Props, "rows")
		components.Inset(pal).Key(key).Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(4)).Children(func() {
			if len(cols) > 0 {
				ui.Row().Key(key+"-hdr").Style(s.Width(s.Fill), s.Padding(4, 0), s.Gap(8), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.Border)).Children(func() {
					for ci, cName := range cols {
						ui.Text(cName).Key(fmt.Sprintf("%s-h%d", key, ci)).Style(
							s.Grow(1), s.MinWidth(0), s.FontSize(11), s.FontWeight(components.WeightMedium),
							s.TextColor(pal.TextSecondary), s.SingleLine(true),
						)
					}
				})
			}
			for ri, row := range rows {
				ui.Row().Key(fmt.Sprintf("%s-r%d", key, ri)).Style(s.Width(s.Fill), s.Padding(4, 0), s.Gap(8), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle)).Children(func() {
					for ci, cell := range row {
						ui.Text(cell).Key(fmt.Sprintf("%s-r%d-c%d", key, ri, ci)).Style(
							s.Grow(1), s.MinWidth(0), s.FontSize(12), s.FontFeatures(components.TabularNums),
							s.TextColor(pal.Text), s.SingleLine(true),
						)
					}
				})
			}
		})

	case contractsdui.NodeProgress:
		val := propFloat(node.Props, "value", 0)
		pct := float32(math.Max(0, math.Min(100, float64(val))))
		label := propString(node.Props, "label", opts.Locale)
		_, fillColor := toneColors(pal, node.Tone)
		if node.Tone == "" || node.Tone == contractsdui.ToneNeutral {
			fillColor = pal.PrimaryBg
		}
		ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			if label != "" {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
					ui.Text(label).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.SingleLine(true))
					ui.Text(fmt.Sprintf("%.0f%%", pct)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted))
				})
			}
			ui.Box().Style(s.Width(s.Fill), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.SurfaceMuted), s.Overflow(s.Clip)).Children(func() {
				ui.Box().Style(s.Width(s.Percent(pct)), s.Height(s.Fill), s.Radius(components.RadiusPill), s.Background(fillColor))
			})
		})

	case contractsdui.NodeMarkdown:
		md := propString(node.Props, "text", opts.Locale)
		mdOpts := opts.MarkdownOpts
		if mdOpts == nil {
			mdOpts = &markdown.Options{}
		}
		markdown.View(md, mdOpts).Key(key).Style(s.Width(s.Fill), s.FontSize(13), s.FontWeight(components.WeightRegular), s.TextColor(pal.Text))

	case contractsdui.NodeEmptyState:
		title := propString(node.Props, "title", opts.Locale)
		subtitle := propString(node.Props, "subtitle", opts.Locale)
		ui.Column().Key(key).Style(s.Width(s.Fill), s.Padding(24, 16), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
			if title != "" {
				ui.Text(title).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
			}
			if subtitle != "" {
				ui.Text(subtitle).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			}
			renderChildren(opts, node.Children, pathID, depth)
		})

	case contractsdui.NodeImage:
		renderImageNode(opts, node, key)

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

	// ---------------- Interactive & Form Primitives (6) ----------------
	case contractsdui.NodeButton:
		label := propString(node.Props, "label", opts.Locale)
		variant := strings.ToLower(propString(node.Props, "variant", opts.Locale))
		disabled := propBool(node.Props, "disabled", false)
		var btn ui.Element
		switch variant {
		case "primary":
			btn = components.PrimaryButton(pal, label, nil)
		case "ghost":
			col := pal.TextSecondary
			if node.Tone == contractsdui.ToneDanger {
				col = pal.Danger
			}
			btn = components.GhostButton(pal, label, nil, col, false)
		case "danger":
			btn = components.GhostButton(pal, label, nil, pal.Danger, false)
		default:
			btn = components.SecondaryButton(pal, label, nil)
		}
		btn.Key(key)
		if !disabled {
			btn.OnClick(func() { fireAction(opts, node.ActionID) })
		}

	case contractsdui.NodeSegmented:
		options := propStringSlice(node.Props, "options", opts.Locale)
		if len(options) == 0 {
			return
		}
		bindKey := bindKeyFor(node, key)
		selSig := opts.State.IntSignal(bindKey, int(propFloat(node.Props, "selected", 0)))
		stretch := propBool(node.Props, "stretch", false)
		ui.Box().Key(key).Children(func() {
			components.Segmented(pal, selSig, stretch, options...)
		})
		if node.ActionID != "" {
			ui.Watch(selSig.Get, func(next, prev int) {
				if next != prev {
					fireAction(opts, node.ActionID)
				}
			})
		}

	case contractsdui.NodeSwitch:
		label := propString(node.Props, "label", opts.Locale)
		subtitle := propString(node.Props, "subtitle", opts.Locale)
		bindKey := bindKeyFor(node, key)
		valSig := opts.State.BoolSignal(bindKey, propBool(node.Props, "checked", false))
		ui.Row().Key(key).Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(12), s.Padding(4, 0)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				if label != "" {
					ui.Text(label).Style(s.FontSize(13), s.TextColor(pal.Text))
				}
				if subtitle != "" {
					ui.Text(subtitle).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				}
			})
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
		multiline := node.Kind == contractsdui.NodeInput && propBool(node.Props, "multiline", false)
		bindKey := bindKeyFor(node, key)
		strSig := opts.State.StringSignal(bindKey, initial)
		ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			if label != "" {
				ui.Text(label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary))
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
		bindKey := bindKeyFor(node, key)
		selSig := opts.State.IntSignal(bindKey, int(propFloat(node.Props, "selected", 0)))
		ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			if label != "" {
				ui.Text(label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary))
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
					if active {
						attrs = append(attrs, s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong))
					} else {
						attrs = append(attrs, s.Background(pal.Surface), s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover)))
					}
					btn := ui.ButtonBase().Key(fmt.Sprintf("%s-opt-%d", key, idx)).Label(optLbl).Style(attrs...).OnClick(func() {
						selSig.Set(idx)
						if node.ActionID != "" {
							fireAction(opts, node.ActionID)
						}
					})
					btn.Children(func() {
						ui.Text(optLbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					})
				}
			})
		})
	}
}

// ---------------------------------------------------------------------------
// Prop Helpers (handles localized maps, numeric JSON float64, slices)
// ---------------------------------------------------------------------------

func bindKeyFor(node contractsdui.UINode, fallbackKey string) string {
	if k := strings.TrimSpace(node.BindKey); k != "" {
		return k
	}
	if id := strings.TrimSpace(node.ID); id != "" {
		return id
	}
	return fallbackKey
}

func propString(props map[string]any, key, locale string) string {
	if props == nil {
		return ""
	}
	v, ok := props[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case contractsdui.LocalizedText:
		return x.Resolve(locale, "")
	case map[string]string:
		return contractsdui.LocalizedText(x).Resolve(locale, "")
	case map[string]any:
		lt := make(contractsdui.LocalizedText, len(x))
		for k, val := range x {
			if s, ok := val.(string); ok {
				lt[k] = s
			}
		}
		return lt.Resolve(locale, "")
	default:
		return fmt.Sprint(x)
	}
}

func propBool(props map[string]any, key string, def bool) bool {
	if props == nil {
		return def
	}
	v, ok := props[key]
	if !ok || v == nil {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

func propFloat(props map[string]any, key string, def float32) float32 {
	if props == nil {
		return def
	}
	v, ok := props[key]
	if !ok || v == nil {
		return def
	}
	switch x := v.(type) {
	case float64:
		return float32(x)
	case float32:
		return x
	case int:
		return float32(x)
	case int64:
		return float32(x)
	default:
		return def
	}
}

func propStringSlice(props map[string]any, key, locale string) []string {
	if props == nil {
		return nil
	}
	v, ok := props[key]
	if !ok || v == nil {
		return nil
	}
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			switch it := item.(type) {
			case string:
				out = append(out, it)
			case map[string]any:
				lt := make(contractsdui.LocalizedText, len(it))
				for k, val := range it {
					if str, ok := val.(string); ok {
						lt[k] = str
					}
				}
				out = append(out, lt.Resolve(locale, ""))
			default:
				out = append(out, fmt.Sprint(it))
			}
		}
		return out
	default:
		return nil
	}
}

func propMatrix(props map[string]any, key string) [][]string {
	if props == nil {
		return nil
	}
	v, ok := props[key]
	if !ok || v == nil {
		return nil
	}
	switch x := v.(type) {
	case [][]string:
		return x
	case []any:
		out := make([][]string, 0, len(x))
		for _, rowAny := range x {
			switch row := rowAny.(type) {
			case []string:
				out = append(out, row)
			case []any:
				r := make([]string, 0, len(row))
				for _, cell := range row {
					r = append(r, fmt.Sprint(cell))
				}
				out = append(out, r)
			}
		}
		return out
	default:
		return nil
	}
}

func alignAttr(raw string) s.Attr {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "start":
		return s.Align(s.Start)
	case "end":
		return s.Align(s.End)
	case "stretch":
		return s.Align(s.Stretch)
	default:
		return s.Align(s.Center)
	}
}

func justifyAttr(raw string) (s.Attr, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "between", "space_between":
		return s.Justify(s.SpaceBetween), true
	case "center":
		return s.Justify(s.Center), true
	case "end":
		return s.Justify(s.End), true
	case "start":
		return s.Justify(s.Start), true
	default:
		return s.Attr{}, false
	}
}

package mycodeui

import (
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const (
	lightboxMinZoom float32 = 0.25
	lightboxMaxZoom float32 = 4.0
)

func normalizeLightboxTarget(target string) string {
	s := strings.TrimSpace(target)
	if s == "" {
		return ""
	}
	if isRemoteOrDataImageURL(s) {
		return s
	}
	return filepath.Clean(expandHome(s))
}

// collectThreadImages gathers all viewable images in chronological order across
// a conversation (user image attachments, inline Markdown images, and linked
// local image previews), deduplicated by canonical target so Left/Right
// navigation steps cleanly through distinct images.
func collectThreadImages(t *Thread) []string {
	if t == nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	appendUnique := func(raw string) {
		target := normalizeLightboxTarget(raw)
		if target == "" || seen[target] {
			return
		}
		seen[target] = true
		out = append(out, target)
	}

	for _, m := range t.Messages {
		if m == nil {
			continue
		}
		if m.IsUser {
			for _, att := range m.Attachments {
				if att.IsImage && strings.TrimSpace(att.Path) != "" {
					appendUnique(att.Path)
				}
			}
			continue
		}
		if m.Tools != nil {
			for _, it := range m.Tools.Items {
				if it == nil || it.Kind == "reasoning" || it.Kind == "status" {
					continue
				}
				sem := resolveToolSemantic(it)
				switch sem.Action {
				case agent.ToolActionRead, agent.ToolActionEdit, agent.ToolActionWrite:
					raw := agent.RecoverTruncatedPath(sem.Target, it.Detail)
					rel := agent.RelativizeToolTarget(raw, expandHome(t.WorktreePath), userHomeDir())
					if ref, ok := parseToolFileRef(rel); ok && isSupportedImageExt(ref.Name) {
						abs := resolveToolFilePath(t.WorktreePath, &ref)
						if st, err := os.Stat(abs); err == nil && !st.IsDir() && st.Size() > 0 && st.Size() <= maxLocalImageBytes {
							appendUnique(abs)
						}
					}
				}
			}
		}
		displayText := displayMessageText(t, m)
		if strings.TrimSpace(displayText) == "" {
			continue
		}
		doc := parser.New(parser.Default)
		doc.Set(displayText)
		for bi := 1; bi < doc.Len(); bi++ {
			b := doc.Block(bi)
			if b.Kind != parser.Paragraph && b.Kind != parser.Heading && b.Kind != parser.TableCell {
				continue
			}
			for _, in := range doc.Inlines(bi) {
				if in.Kind != parser.Image {
					continue
				}
				cleaned := cleanMarkdownDest(in.Dest)
				if isRemoteOrDataImageURL(cleaned) {
					appendUnique(cleaned)
					continue
				}
				if p := existingLocalImagePath(in.Dest, t.WorktreePath); p != "" {
					appendUnique(p)
				}
			}
		}
		for _, linked := range extractLinkedLocalImages(displayText, t.WorktreePath) {
			appendUnique(linked)
		}
	}
	return out
}

func (a *App) openImageLightbox(target string) {
	a.openImageLightboxWithList(collectThreadImages(a.currentRenderThread()), target)
}

func (a *App) openImageLightboxWithList(rawList []string, target string) {
	normTarget := normalizeLightboxTarget(target)
	if normTarget == "" {
		return
	}
	seen := make(map[string]bool, len(rawList)+1)
	imgs := make([]string, 0, len(rawList)+1)
	idx := -1
	for _, item := range rawList {
		norm := normalizeLightboxTarget(item)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		if norm == normTarget {
			idx = len(imgs)
		}
		imgs = append(imgs, norm)
	}
	if idx < 0 {
		idx = len(imgs)
		imgs = append(imgs, normTarget)
	}
	a.LightboxImages = imgs
	a.LightboxIndex = idx
	a.lightboxImage = nil
	a.LightboxImagePath = imgs[idx]
	a.LightboxZoom = 0
}

func (a *App) stepLightboxImage(delta int) {
	if len(a.LightboxImages) <= 1 || delta == 0 {
		return
	}
	next := a.LightboxIndex + delta
	if next < 0 {
		next = 0
	}
	if next >= len(a.LightboxImages) {
		next = len(a.LightboxImages) - 1
	}
	if next == a.LightboxIndex {
		return
	}
	a.LightboxIndex = next
	a.lightboxImage = nil
	a.LightboxImagePath = a.LightboxImages[next]
	a.LightboxZoom = 0
}

func (a *App) closeImageLightbox() {
	a.lightboxImage = nil
	a.LightboxImagePath = ""
	a.LightboxImages = nil
	a.LightboxIndex = 0
	a.LightboxZoom = 0
}

func isRemoteOrDataImageURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "data:")
}

func lightboxDisplayTitle(target string) string {
	lower := strings.ToLower(strings.TrimSpace(target))
	if strings.HasPrefix(lower, "data:") {
		if strings.HasPrefix(lower, "data:image/svg+xml") {
			return "diagram.svg"
		}
		return "image"
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if u, err := url.Parse(target); err == nil {
			if base := filepath.Base(u.Path); base != "" && base != "/" && base != "." {
				return base
			}
			if u.Host != "" {
				return u.Host
			}
		}
		return target
	}
	return filepath.Base(target)
}

func stepLightboxZoom(current float32, dir int) float32 {
	steps := []float32{0.25, 0.5, 0.75, 1.0, 1.25, 1.5, 2.0, 2.5, 3.0, 4.0}
	if dir > 0 {
		for _, s := range steps {
			if s > current+0.01 {
				return s
			}
		}
		return lightboxMaxZoom
	}
	for i := len(steps) - 1; i >= 0; i-- {
		if steps[i] < current-0.01 {
			return steps[i]
		}
	}
	return lightboxMinZoom
}

func wheelZoomFactor(dy, sensitivity float32) float32 {
	f := float32(math.Exp(float64(-dy * sensitivity)))
	if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) || f <= 0 {
		return 1
	}
	if f < 0.5 {
		return 0.5
	}
	if f > 2.0 {
		return 2.0
	}
	return f
}

func (a *App) applyLightboxZoomFactor(fitScale, factor float32) {
	if math.IsNaN(float64(factor)) || math.IsInf(float64(factor), 0) || factor <= 0 || factor == 1 {
		return
	}
	// Read live LightboxZoom instead of a frame-captured scalar so multiple rapid
	// 120Hz trackpad pinch events delivered before the next frame compound cleanly.
	cur := a.LightboxZoom
	if cur <= 0 {
		cur = fitScale
	}
	next := cur * factor
	if next < lightboxMinZoom {
		next = lightboxMinZoom
	}
	if next > lightboxMaxZoom {
		next = lightboxMaxZoom
	}
	a.LightboxZoom = next
}

func (a *App) renderImageLightbox(pal components.Palette) {
	ui.DialogBase(a.sig.lightboxOpen, func(backdrop, panel ui.Element) {
		var curFitScale float32 = 1
		var curEffectiveScale float32 = 1
		var hasImage bool
		zoomIn := func() {
			if !hasImage {
				return
			}
			a.LightboxZoom = stepLightboxZoom(curEffectiveScale, +1)
			a.markOverlays()
		}
		backdrop.
			// Register Lightbox keyboard controls as OverlayShortcuts on the modal
			// backdrop so DialogBase's modal focus trap delivers arrow and zoom keys.
			OverlayShortcut(0, ui.KeyLeft, func() {
				if len(a.LightboxImages) > 1 {
					a.stepLightboxImage(-1)
					a.markOverlays()
				}
			}).
			OverlayShortcut(0, ui.KeyRight, func() {
				if len(a.LightboxImages) > 1 {
					a.stepLightboxImage(+1)
					a.markOverlays()
				}
			}).
			OverlayShortcut(0, ui.KeyEqual, zoomIn).
			OverlayShortcut(ui.Shift, ui.KeyEqual, zoomIn).
			OverlayShortcut(0, ui.KeyMinus, func() {
				if !hasImage {
					return
				}
				a.LightboxZoom = stepLightboxZoom(curEffectiveScale, -1)
				a.markOverlays()
			}).
			OverlayShortcut(0, ui.Key0, func() {
				if !hasImage {
					return
				}
				a.LightboxZoom = 0
				a.markOverlays()
			}).
			Style(
				style.Background(style.RGBA(0, 0, 0, 0.72)),
				style.Align(style.Center),
				style.Justify(style.Center),
				components.ModalBackdropTransition,
			).OnPinch(func(p ui.Pinch) {
			if !hasImage {
				return
			}
			a.applyLightboxZoomFactor(curFitScale, p.Scale)
			a.markOverlays()
		}).OnScroll(func(ev ui.ScrollEvent) bool {
			if !hasImage {
				return false
			}
			// Handle mouse scroll wheel zoom and Cmd/Ctrl + trackpad scroll zoom.
			// Plain two-finger trackpad scroll returns false so ScrollBoth pans
			// smoothly when the image is zoomed larger than the viewport.
			switch {
			case !ev.Precise:
				if ev.DY != 0 {
					a.applyLightboxZoomFactor(curFitScale, wheelZoomFactor(ev.DY, 0.004))
					a.markOverlays()
				}
				return true
			case ev.Precise && ev.Mods&(ui.Cmd|ui.Ctrl) != 0:
				if !ev.Momentum && ev.DY != 0 {
					a.applyLightboxZoomFactor(curFitScale, wheelZoomFactor(ev.DY, 0.006))
					a.markOverlays()
				}
				return true
			default:
				return false
			}
		})
		panel.Style(
			style.Radius(14),
			style.Background(pal.Surface),
			style.BorderWidth(1),
			style.BorderColor(pal.Border),
			style.Shadow(style.BoxShadow{Y: 18, Blur: 48, Color: style.RGBA(0, 0, 0, 0.45)}),
			style.Overflow(style.Clip),
			components.ModalPanelTransition,
		).Children(func() {
			ui.Dynamic(func() {
				a.sig.overlayRev.Get()
				imgTarget := a.LightboxImagePath
				if imgTarget == "" {
					hasImage = false
					return
				}
				winBounds := a.currentWinBounds()
				isRemoteOrData := isRemoteOrDataImageURL(imgTarget)
				isDataURI := strings.HasPrefix(strings.ToLower(strings.TrimSpace(imgTarget)), "data:")
				baseName := lightboxDisplayTitle(imgTarget)

				entry := a.loadLightboxImage(imgTarget, isRemoteOrData)
				entry.mu.Lock()
				src, natW, natH := entry.src, entry.w, entry.h
				entry.mu.Unlock()

				maxW := float32(840)
				maxH := float32(620)
				if winBounds.W > 240 {
					maxW = winBounds.W * 0.88
				}
				if winBounds.H > 240 {
					maxH = winBounds.H*0.86 - 56
				}
				if maxW < 280 {
					maxW = 280
				}
				if maxH < 220 {
					maxH = 220
				}

				fitW, fitH := fitImageSize(natW, natH, maxW, maxH)
				fitScale := float32(1)
				if natW > 0 {
					fitScale = fitW / natW
				}
				effectiveScale := fitScale
				if a.LightboxZoom > 0 {
					effectiveScale = a.LightboxZoom
				}
				dispW, dispH := fitW, fitH
				if natW > 0 && natH > 0 {
					dispW = max(1, natW*effectiveScale)
					dispH = max(1, natH*effectiveScale)
				}
				toggleZoom := func() {
					if a.LightboxZoom > 0 {
						a.LightboxZoom = 0
					} else if fitScale < 0.99 {
						a.LightboxZoom = 1.0
					} else {
						a.LightboxZoom = 2.0
					}
					a.markOverlays()
				}

				curFitScale = fitScale
				curEffectiveScale = effectiveScale
				hasImage = src != nil

				ui.Column().Key("img-lightbox-card").Children(func() {
					// Header toolbar: filename + dimensions + Prev/Next + Zoom + Reveal / Open / Close.
					ui.Row().Key("img-lightbox-head").Style(
						style.Width(style.Fill),
						style.Padding(10, 14),
						style.Gap(10),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Background(pal.Surface),
						style.BorderColor(pal.BorderSubtle),
						style.BorderWidth(0, 0, 1, 0),
					).Children(func() {
						ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
							ui.Text(baseName).Style(style.FontSize(12.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
							if natW > 0 && natH > 0 {
								ui.Textf("%.0f×%.0f", natW, natH).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
							}
						})
						ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
							if len(a.LightboxImages) > 1 {
								hasPrev := a.LightboxIndex > 0
								prevAttrs := []style.Attr{
									style.Width(24),
									style.Height(24),
									style.Radius(7),
									style.Align(style.Center),
									style.Justify(style.Center),
									components.HoverTransition,
								}
								if hasPrev {
									prevAttrs = append(prevAttrs, style.Cursor(style.CursorPointer), style.Hover(style.Background(pal.SurfaceHover)))
								} else {
									prevAttrs = append(prevAttrs, style.Opacity(0.32))
								}
								prevBtn := ui.ButtonBase().Key("img-lightbox-prev").Label("‹").Style(prevAttrs...).OnClick(func() {
									if hasPrev {
										a.stepLightboxImage(-1)
										a.markOverlays()
									}
								})
								prevBtn.Children(func() {
									ui.Icon(icons.chevronL).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
								})

								ui.Textf("%d / %d", a.LightboxIndex+1, len(a.LightboxImages)).Style(
									style.Font(pal.EffectiveMonoFont()),
									style.FontSize(11),
									style.TextColor(pal.TextMuted),
									style.Padding(0, 4),
									style.SingleLine(true),
								)

								hasNext := a.LightboxIndex < len(a.LightboxImages)-1
								nextAttrs := []style.Attr{
									style.Width(24),
									style.Height(24),
									style.Radius(7),
									style.Align(style.Center),
									style.Justify(style.Center),
									components.HoverTransition,
								}
								if hasNext {
									nextAttrs = append(nextAttrs, style.Cursor(style.CursorPointer), style.Hover(style.Background(pal.SurfaceHover)))
								} else {
									nextAttrs = append(nextAttrs, style.Opacity(0.32))
								}
								nextBtn := ui.ButtonBase().Key("img-lightbox-next").Label("›").Style(nextAttrs...).OnClick(func() {
									if hasNext {
										a.stepLightboxImage(+1)
										a.markOverlays()
									}
								})
								nextBtn.Children(func() {
									ui.Icon(icons.chevronR).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
								})

								ui.Box().Style(style.Width(1), style.Height(14), style.Margin(0, 4), style.Background(pal.BorderSubtle))
							}

							if src != nil {
								zoomOutBtn := ui.ButtonBase().Key("img-lightbox-zoom-out").Label("−").Style(
									style.Width(24),
									style.Height(24),
									style.Radius(7),
									style.Align(style.Center),
									style.Justify(style.Center),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover)),
									components.HoverTransition,
								).OnClick(func() {
									a.LightboxZoom = stepLightboxZoom(effectiveScale, -1)
									a.markOverlays()
								})
								zoomOutBtn.Children(func() {
									ui.Text("−").Style(style.FontSize(13), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextSecondary), style.SingleLine(true))
								})

								pctLabel := fmt.Sprintf("%.0f%%", effectiveScale*100)
								zoomResetBtn := ui.ButtonBase().Key("img-lightbox-zoom-reset").Label(pctLabel).Style(
									style.Padding(3, 7),
									style.Radius(7),
									style.Align(style.Center),
									style.Justify(style.Center),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover)),
									components.HoverTransition,
								).OnClick(toggleZoom)
								zoomResetBtn.Children(func() {
									ui.Text(pctLabel).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextSecondary), style.SingleLine(true))
								})

								zoomInBtn := ui.ButtonBase().Key("img-lightbox-zoom-in").Label("+").Style(
									style.Width(24),
									style.Height(24),
									style.Radius(7),
									style.Align(style.Center),
									style.Justify(style.Center),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover)),
									components.HoverTransition,
								).OnClick(func() {
									a.LightboxZoom = stepLightboxZoom(effectiveScale, +1)
									a.markOverlays()
								})
								zoomInBtn.Children(func() {
									ui.Text("+").Style(style.FontSize(13), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextSecondary), style.SingleLine(true))
								})

								ui.Box().Style(style.Width(1), style.Height(14), style.Margin(0, 4), style.Background(pal.BorderSubtle))
							}

							if !isRemoteOrData {
								revealBtn := ui.ButtonBase().Key("img-lightbox-reveal").Label("Reveal "+baseName).Style(
									style.Padding(4, 8),
									style.Radius(7),
									style.Gap(5),
									style.Align(style.Center),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover)),
									components.HoverTransition,
								).OnClick(func() {
									a.revealLocalFile(imgTarget)
								})
								revealBtn.Children(func() {
									ui.Icon(icons.folder).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
								})
							}

							if !isDataURI {
								openBtn := ui.ButtonBase().Key("img-lightbox-open").Label("Open "+baseName).Style(
									style.Padding(4, 8),
									style.Radius(7),
									style.Gap(5),
									style.Align(style.Center),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover)),
									components.HoverTransition,
								).OnClick(func() {
									a.openExternalURL(imgTarget)
								})
								openBtn.Children(func() {
									ui.Icon(icons.external).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
								})
							}

							closeBtn := ui.ButtonBase().Key("img-lightbox-close").Label(a.t("menu.close")).Style(
								style.Width(26),
								style.Height(26),
								style.Radius(7),
								style.Align(style.Center),
								style.Justify(style.Center),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Background(pal.SurfaceHover)),
								components.HoverTransition,
							).OnClick(func() {
								a.closeImageLightbox()
								a.markOverlays()
							})
							closeBtn.Children(func() {
								ui.Icon(icons.closeX).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
							})
						})
					})

					// Image viewport: click image to toggle Fit vs 100% (or 200%), with
					// 2D scrolling when zoomed larger than the available viewport.
					if src != nil {
						imgSrc := src
						renderImg := func() {
							ui.Image(func() ui.ImageSource { return imgSrc }).Key("img-lightbox-img").
								Label(baseName).
								Style(style.Width(dispW), style.Height(dispH), style.Radius(8), style.Cursor(style.CursorPointer)).
								OnClick(toggleZoom)
						}
						if dispW > maxW+1 || dispH > maxH+1 {
							ui.ScrollView().Key("img-lightbox-scroll").Style(
								style.Overflow(style.ScrollBoth),
								style.Width(maxW),
								style.Height(maxH),
								style.Background(pal.SurfaceMuted),
								style.Padding(14),
							).Children(renderImg)
						} else {
							ui.Box().Key("img-lightbox-body").Style(
								style.Padding(14),
								style.Background(pal.SurfaceMuted),
								style.Align(style.Center),
								style.Justify(style.Center),
							).Children(renderImg)
						}
					} else {
						ui.Box().Key("img-lightbox-loading").Style(
							style.Width(320),
							style.Height(200),
							style.Background(pal.SurfaceMuted),
							style.Align(style.Center),
							style.Justify(style.Center),
						).Children(func() {
							ui.Text(baseName).Style(style.FontSize(12), style.TextColor(pal.TextMuted))
						})
					}
				})
			})
		})
	})
}

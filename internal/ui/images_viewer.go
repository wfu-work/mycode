package mycodeui

import (
	"fmt"
	"image"
	"math"
	"runtime"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"mycode/internal/components"
)

var imageIcons = struct{ picture, download, eraser, background, resize, undo, redo *ui.SVG }{
	svgIcon24(`<rect x="3" y="5" width="18" height="15" rx="3"/><circle cx="9" cy="10" r="1.6"/><path d="m4 18 5-4 3 2 4-5 5 5"/>`),
	svgIcon24(`<path d="M12 3v12m-5-5 5 5 5-5M4 16v2a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-2"/>`),
	svgIcon24(`<path d="m4 16 10-11a2 2 0 0 1 3 0l4 4a2 2 0 0 1 0 3l-8 8H8l-4-4Zm5-6 8 7M12 20h9"/>`),
	svgIcon24(`<rect x="3" y="3" width="18" height="18" rx="4"/><circle cx="12" cy="12" r="4.5"/><path d="m3 11 8-8m2 18 8-8M4 17l4-4m8-2 4-4m-9 9-4 4m6-12 4-4"/>`),
	svgIcon24(`<rect x="3" y="4" width="18" height="16" rx="3"/><path d="M4 12h8v8m2-13h4v4m0-4-5 5"/>`),
	svgIcon24(`<path d="M9 5 4 10l5 5M4 10h11a5 5 0 0 1 0 10h-4"/>`),
	svgIcon24(`<path d="m15 5 5 5-5 5m5-5H9a5 5 0 0 0 0 10h4"/>`),
}

func (a *App) viewerExit(proceed func()) {
	if v := a.viewer; v != nil && (v.busy || (v.pixels != nil && v.pixels != v.saved)) {
		v.discard = proceed
		a.markOverlays()
		return
	}
	proceed()
}

// DialogBase dismisses on Escape before the app-level shortcut. Unwind one
// layer at a time, including when the dismissal comes from the native overlay.
func (a *App) cancelViewerLayer() bool {
	v := a.viewer
	if v == nil {
		return false
	}
	switch {
	case v.discard != nil:
		v.discard = nil
	case v.text != nil:
		v.text, v.tool = nil, ""
	case v.focus:
		v.focus = false
	case v.busy || v.pixels != nil && v.pixels != v.saved:
		v.discard = func() { a.closeImageLightbox(); a.markOverlays() }
	default:
		return false
	}
	return true
}

func (a *App) dismissViewer() {
	a.viewerExit(func() { a.closeImageLightbox(); a.markOverlays() })
}

func (a *App) viewerStep(delta int) {
	next := a.LightboxIndex + delta
	if next < 0 || next >= len(a.LightboxImages) {
		return
	}
	a.viewerExit(func() { a.stepLightboxImage(delta); a.markOverlays() })
}

func (a *App) setViewerZoom(zoom float32) {
	a.LightboxZoom = zoom
	if a.viewer != nil {
		a.viewer.pan = ui.Point{}
	}
	a.markOverlays()
}

func (a *App) renderImageLightbox(_ components.Palette) {
	pal := components.ImageStudio()
	ui.DialogBase(a.sig.lightboxOpen, func(backdrop, panel ui.Element) {
		var fit float32
		zoom := func(dir int) {
			if fit <= 0 {
				return
			}
			current := a.LightboxZoom
			if current <= 0 {
				current = fit
			}
			a.setViewerZoom(stepLightboxZoom(current, dir))
		}
		action := func(run func()) func() {
			return func() {
				if v := a.viewer; v != nil && v.discard == nil && v.text == nil && !v.busy {
					run()
				}
			}
		}
		backdrop.Style(s.Background(pal.Stage), s.Align(s.Center), s.Justify(s.Center), components.ModalBackdropTransition).
			OverlayShortcut(0, ui.KeyLeft, action(func() { a.viewerStep(-1) })).
			OverlayShortcut(0, ui.KeyRight, action(func() { a.viewerStep(1) })).
			OverlayShortcut(0, ui.KeyEqual, action(func() { zoom(1) })).
			OverlayShortcut(ui.Shift, ui.KeyEqual, action(func() { zoom(1) })).
			OverlayShortcut(0, ui.KeyMinus, action(func() { zoom(-1) })).
			OverlayShortcut(0, ui.Key0, action(func() { a.setViewerZoom(0) })).
			OverlayShortcut(ui.Cmd, ui.KeyC, action(func() { a.exportImage(a.LightboxImagePath, a.viewer, false) })).
			OverlayShortcut(ui.Cmd, ui.KeyS, action(func() { a.exportImage(a.LightboxImagePath, a.viewer, true) })).
			OverlayShortcut(ui.Cmd, ui.KeyZ, action(func() { a.changeImage(-1, nil) })).
			OverlayShortcut(ui.Cmd|ui.Shift, ui.KeyZ, action(func() { a.changeImage(1, nil) }))
		panel.Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
			ui.Dynamic(func() {
				a.sig.overlayRev.Get()
				path := a.LightboxImagePath
				if path == "" {
					return
				}
				if a.viewer == nil {
					a.viewer = &imageViewer{}
				}
				v := a.viewer
				size := a.uiCtx.Size().Get()
				entry := a.loadLightboxImage(path, isRemoteOrDataImageURL(path))
				entry.mu.Lock()
				src, done := entry.src, entry.done
				entry.mu.Unlock()
				if v.bitmap != nil {
					src = v.bitmap
				}
				w, h := ui.ImageSize(src)
				compact := size.Width < 850
				top, bottom := float32(54), float32(68)
				if v.focus && v.discard == nil {
					bottom = 10
				}
				viewWidth, viewHeight := max(1, size.Width-32), max(1, size.Height-top-bottom)
				fit = 0
				if w > 0 && h > 0 {
					fit = min(1, viewWidth/w, viewHeight/h)
				}
				ui.Column().Key("img-lightbox-card").Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center)).Children(func() {
					a.imageHeader(pal, path, w, h, fit, compact)
					if src != nil {
						a.imageStage(pal, path, src, viewWidth, viewHeight, fit)
					} else {
						ui.Column().Key("img-lightbox-loading").Style(s.Height(viewHeight), s.Justify(s.Center), s.Align(s.Center), s.Gap(12)).Children(func() {
							ui.Icon(imageIcons.picture).Style(s.FontSize(32), s.TextColor(pal.TextMuted))
							if done {
								ui.Text(a.t("image.unavailable")).Style(s.FontSize(13), s.TextColor(pal.TextSecondary))
								components.SecondaryButton(pal, a.t("image.retry"), icons.refresh).OnClick(func() {
									a.lightboxImage = nil
									a.markOverlays()
								})
							} else {
								ui.Text(a.t("image.loading")).Style(s.FontSize(13), s.TextColor(pal.TextSecondary))
							}
						})
					}
					if !v.focus || v.discard != nil {
						a.imageTools(pal, compact, w, h, fit)
					}
				})
			})
		})
	})
}

type viewerButtonStyle struct {
	text, pill, menu, active bool
}

// viewerButton provides a single optical size for the circular title bar
// buttons, the menu pills and the inline tools in the floating bottom bar.
func viewerButton(p components.Palette, key, label string, icon *ui.SVG, style viewerButtonStyle, enabled bool) ui.Element {
	attrs := []s.Attr{s.Height(32), s.Radius(components.RadiusPill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.NoShrink(true), components.HoverTransition}
	bg := p.SurfaceHover
	if style.pill {
		attrs = append(attrs, s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Border))
		bg = p.Surface.Mix(p.Text, .10)
	}
	if style.text {
		attrs = append(attrs, s.Padding(0, 10))
	} else {
		attrs = append(attrs, s.Width(32))
	}
	fg := p.TextSecondary
	if style.active {
		attrs = append(attrs, s.Background(p.SurfaceActive))
		fg = p.Text
	}
	if style.pill {
		fg = p.Text
	}
	if enabled {
		attrs = append(attrs, s.Cursor(s.CursorPointer), s.Hover(s.Background(bg)))
	} else {
		attrs = append(attrs, s.Opacity(.36))
	}
	btn := ui.ButtonBase().Key("img-lightbox-" + key).Label(label).Style(attrs...).Disabled(!enabled)
	if !style.text {
		btn.Tooltip(label)
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.FontSize(15), s.TextColor(fg))
		}
		if style.text {
			ui.Text(label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(fg), s.SingleLine(true))
		}
		if style.menu {
			ui.Icon(icons.chevronD).Style(s.FontSize(10), s.TextColor(fg))
		}
	})
	return btn
}

func (a *App) imageHeader(p components.Palette, path string, w, h, fit float32, compact bool) {
	v := a.viewer
	pad := float32(12)
	if runtime.GOOS == "darwin" {
		pad = 88
	}
	ready := fit > 0 && !v.busy && v.discard == nil
	ui.Row().Key("img-lightbox-head").Style(s.Width(s.Fill), s.Height(54), s.NoShrink(true), s.Align(s.Center), s.Padding(0, 12, 0, pad), s.Gap(6)).Children(func() {
		viewerButton(p, "actions", a.t("image.title"), imageIcons.picture, viewerButtonStyle{pill: true, text: !compact, menu: !compact}, ready).PopoverMenuButton(a.imageMenu(path, nil, nil))
		if n := len(a.LightboxImages); n > 1 {
			viewerButton(p, "prev", "‹", icons.chevronL, viewerButtonStyle{}, v.discard == nil && a.LightboxIndex > 0).OnClick(func() { a.viewerStep(-1) })
			ui.Textf("%d / %d", a.LightboxIndex+1, n).Style(s.FontSize(12), s.FontFeatures(components.TabularNums), s.TextColor(p.TextSecondary), s.SingleLine(true))
			viewerButton(p, "next", "›", icons.chevronR, viewerButtonStyle{}, v.discard == nil && a.LightboxIndex+1 < n).OnClick(func() { a.viewerStep(1) })
		}
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Overflow(s.Clip)).Children(func() {
			if compact {
				return
			}
			ui.Text(lightboxDisplayTitle(path)).Style(s.MinWidth(0), s.SingleLine(true), s.FontSize(12), s.TextColor(p.TextSecondary))
			if w > 0 {
				ui.Textf("%.0f×%.0f", w, h).Style(s.FontSize(11), s.TextColor(p.TextMuted), s.NoShrink(true), s.SingleLine(true))
			}
		})
		if fit > 0 {
			scale := a.LightboxZoom
			if scale == 0 {
				scale = fit
			}
			viewerButton(p, "zoom-out", "−", icons.minus, viewerButtonStyle{}, ready && scale > lightboxMinZoom).OnClick(func() { a.setViewerZoom(stepLightboxZoom(scale, -1)) })
			label := fmt.Sprintf("%.0f%%", scale*100)
			if a.LightboxZoom == 0 && !compact {
				label = a.t("image.fit")
			}
			viewerButton(p, "zoom-reset", label, nil, viewerButtonStyle{pill: true, text: true, menu: true}, ready).PopoverMenuButton(func(m *ui.Menu) {
				m.Item(a.t("image.fit")).ID("fit").Checked(a.LightboxZoom == 0).OnClick(func() { a.setViewerZoom(0) })
				for _, z := range []float32{.25, .5, .75, 1, 1.5, 2, 3, 4} {
					pct := fmt.Sprintf("%.0f%%", 100*z)
					m.Item(pct).ID(pct).Checked(a.LightboxZoom == z).OnClick(func() { a.setViewerZoom(z) })
				}
			})
			viewerButton(p, "zoom-in", "+", icons.plus, viewerButtonStyle{}, ready && scale < lightboxMaxZoom).OnClick(func() { a.setViewerZoom(stepLightboxZoom(scale, 1)) })
		}
		if !compact && !strings.HasPrefix(strings.ToLower(path), "data:") {
			viewerButton(p, "open", a.t("image.open"), icons.external, viewerButtonStyle{pill: true, text: true, menu: true}, true).PopoverMenuButton(func(m *ui.Menu) {
				if isRemoteOrDataImageURL(path) {
					m.Item(a.t("image.openWeb")).ID("web").OnClick(func() { a.openOriginalImage(path) })
				} else {
					if isSupportedImageExt(path) || isImagePath(path) {
						m.Item(a.t("image.openWith")).ID("default").OnClick(func() { a.openOriginalImage(path) })
					}
					m.Item(a.t("link.revealInFinder")).ID("reveal").OnClick(func() { a.revealLocalFile(path) })
				}
			})
		}
		viewerButton(p, "copy", a.t("image.copy"), icons.copyIcon, viewerButtonStyle{pill: true}, ready).OnClick(func() { a.exportImage(path, v, false) })
		viewerButton(p, "save", a.t("image.save"), imageIcons.download, viewerButtonStyle{pill: true}, ready).OnClick(func() { a.exportImage(path, v, true) })
		icon, title := icons.maximize, "image.expand"
		if v.focus {
			icon, title = icons.minimize, "image.restore"
		}
		viewerButton(p, "focus", a.t(title), icon, viewerButtonStyle{pill: true}, ready).OnClick(func() {
			v.focus = !v.focus
			v.tool = ""
			v.text = nil
			a.markOverlays()
		})
		viewerButton(p, "close", a.t("menu.close"), icons.closeX, viewerButtonStyle{pill: true}, true).OnClick(a.dismissViewer)
	})
}

func (a *App) imageTools(p components.Palette, compact bool, w, h, fit float32) {
	v := a.viewer
	if fit <= 0 && v.discard == nil {
		return
	}
	ui.Row().Key("img-lightbox-tools").Style(s.Margin(12, 0, 0, 0), s.Height(42), s.Padding(4, 6), s.Radius(14), s.Gap(3),
		s.Background(p.Surface), s.BorderColor(p.Border), s.BorderWidth(1), s.Align(s.Center)).Children(func() {
		if v.discard != nil {
			ui.Text(a.t("image.unsaved")).Style(s.FontSize(12), s.TextColor(p.Text), s.Margin(0, 10))
			viewerButton(p, "back", a.t("image.continue"), nil, viewerButtonStyle{text: true}, true).OnClick(func() { v.discard = nil; a.markOverlays() })
			viewerButton(p, "discard", a.t("image.discard"), nil, viewerButtonStyle{text: true, active: true}, true).OnClick(v.discard)
			return
		}
		if v.busy {
			ui.Text(a.t("image.processing")).Style(s.FontSize(12), s.Padding(0, 12), s.TextColor(p.TextSecondary))
			return
		}
		if v.text != nil {
			a.imageField(p, w, h, fit)
			return
		}
		tool := func(key string, icon *ui.SVG, fn func()) {
			viewerButton(p, key, a.t("image."+key), icon, viewerButtonStyle{text: !compact, active: v.tool == key}, true).OnClick(fn)
		}
		toggle := func(key string) func() {
			return func() {
				if v.tool == key {
					v.tool = ""
				} else {
					v.tool = key
				}
				a.markOverlays()
			}
		}
		tool("mark", icons.edit, toggle("mark"))
		if v.tool == "mark" {
			for i, ink := range components.MarkupInks {
				attrs := []s.Attr{s.Width(22), s.Height(22), s.Align(s.Center), s.Justify(s.Center), s.Radius(11), s.Cursor(s.CursorPointer)}
				if v.ink == i {
					attrs = append(attrs, s.BorderWidth(1.5), s.BorderColor(ink))
				}
				ui.ButtonBase().Key(fmt.Sprintf("image-ink-%d", i)).Label(a.t([]string{"image.red", "image.yellow", "image.green", "image.blue"}[i])).
					Style(attrs...).OnClick(func() { v.ink = i; a.markOverlays() }).Children(func() {
					ui.Box().Style(s.Width(14), s.Height(14), s.Radius(7), s.Background(ink))
				})
			}
		}
		tool("comment", icons.chatIcon, func() {
			v.tool = "comment"
			v.note = ui.Point{X: w * .1, Y: h * .1}
			v.text = ui.NewSignal("")
			a.markOverlays()
		})
		tool("background", imageIcons.background, func() {
			v.tool = ""
			a.changeImage(0, clearImageBackground)
		})
		tool("erase", imageIcons.eraser, toggle("erase"))
		tool("resize", imageIcons.resize, func() { v.tool = "resize"; v.text = ui.NewSignal(strconv.Itoa(int(w))); a.markOverlays() })
		ui.Box().Style(s.Width(1), s.Height(16), s.Margin(0, 4), s.Background(p.BorderStrong))
		viewerButton(p, "undo", a.t("image.undo"), imageIcons.undo, viewerButtonStyle{}, len(v.undo) > 0).OnClick(func() { a.changeImage(-1, nil) })
		viewerButton(p, "redo", a.t("image.redo"), imageIcons.redo, viewerButtonStyle{}, len(v.redo) > 0).OnClick(func() { a.changeImage(1, nil) })
	})
}

func (a *App) imageField(p components.Palette, w, h, fit float32) {
	v := a.viewer
	resize := v.tool == "resize"
	closeField := func() { v.text = nil; v.tool = ""; a.markOverlays() }
	apply := func() {
		if v.text == nil {
			return
		}
		value := strings.TrimSpace(v.text.Peek())
		if resize {
			width, err := strconv.Atoi(value)
			height := int(math.Round(float64(width) * float64(h) / float64(w)))
			if err != nil || !canEditSize(width, height) {
				a.toast(a.t("image.invalidSize"))
				return
			}
			a.setViewerZoom(0)
			a.changeImage(0, func(im *image.NRGBA) *image.NRGBA { return rescaleImage(im, width, height) })
		} else {
			if value == "" {
				return
			}
			note := v.note
			scale := a.LightboxZoom
			if scale == 0 {
				scale = fit
			}
			a.changeImage(0, func(im *image.NRGBA) *image.NRGBA { addImageNote(im, note, value, scale); return im })
		}
		closeField()
	}
	label, width := "image.commentHint", float32(228)
	if resize {
		label, width = "image.width", 90
	}
	ui.Text(a.t(label)).Style(s.FontSize(12), s.TextColor(p.TextSecondary), s.Margin(0, 6))
	input := v.text
	field := components.TextField(p, "image-input", input, "").OnSubmit(apply)
	field.Style(s.Width(width), s.Height(30), s.Padding(4, 8)).AutoFocus()
	if resize {
		ui.Dynamic(func() {
			n, _ := strconv.Atoi(input.Get())
			ui.Textf("× %.0f px", float32(n)*h/w).Style(s.FontSize(12), s.TextColor(p.TextSecondary), s.SingleLine(true))
		})
	}
	viewerButton(p, "apply", a.t("image.apply"), icons.check, viewerButtonStyle{text: true, active: true}, true).OnClick(apply)
	viewerButton(p, "cancel", a.t("rename.cancel"), icons.closeX, viewerButtonStyle{}, true).OnClick(closeField)
}

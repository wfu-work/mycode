package mycodeui

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

func (a *App) viewChatImage(thread *Thread, path string) {
	if path == "" {
		return
	}
	a.openImageLightboxWithList(collectThreadImages(thread), path)
	a.markOverlays()
}

// Keep the original gallery and draft callbacks bound to the clicked tile,
// even when another pane has keyboard focus.
func (a *App) imageMenu(path string, view, remove func()) func(*ui.Menu) {
	return func(m *ui.Menu) {
		m.Style(style.Radius(14), style.Padding(5))
		m.ItemStyle(style.Radius(8), style.Padding(7, 10))
		item := func(key string, icon *ui.SVG, fn func()) *ui.MenuItem {
			label := a.t(key)
			return m.Item(label).ID(key).Content(func(_ ui.MenuItemContent) {
				ui.Row().Style(style.Align(style.Center), style.Gap(9)).Children(func() {
					ui.Icon(icon).Style(style.FontSize(15))
					ui.Text(label).Style(style.FontSize(13), style.SingleLine(true))
				})
			}).Disabled(path == "").OnClick(fn)
		}
		if view != nil {
			item("image.view", imageIcons.picture, view)
		}
		var editor *imageViewer
		if view == nil {
			editor = a.viewer
		}
		unavailable := path == "" || editor != nil && (editor.busy || editor.discard != nil)
		item("image.copy", icons.copyIcon, func() { a.exportImage(path, editor, false) }).Disabled(unavailable)
		item("image.save", imageIcons.download, func() { a.exportImage(path, editor, true) }).Disabled(unavailable)
		m.Separator()
		if !isRemoteOrDataImageURL(path) {
			if isSupportedImageExt(path) || isImagePath(path) {
				item("image.openWith", icons.external, func() { a.openOriginalImage(path) })
			}
			item("link.revealInFinder", icons.folder, func() { a.revealLocalFile(path) })
			item("link.copyPath", icons.file, func() { a.uiCtx.WriteClipboard(path) })
		} else if !strings.HasPrefix(strings.ToLower(path), "data:") {
			item("image.openWeb", icons.globe, func() { a.openOriginalImage(path) })
			item("image.copyLink", icons.copyIcon, func() { a.uiCtx.WriteClipboard(path) })
		} else {
			item("image.actual", icons.scale, func() {
				if view != nil {
					view()
				}
				a.setViewerZoom(1)
			})
		}
		if remove != nil {
			m.Separator()
			item("image.remove", icons.closeX, remove).Danger().Disabled(false)
		}
	}
}

func (a *App) openOriginalImage(path string) {
	if path == "" || strings.HasPrefix(strings.ToLower(path), "data:") {
		return
	}
	if a.openURLFunc != nil {
		a.openURLFunc(path)
		return
	}
	if a.Win == nil {
		return
	}
	go func() {
		var err error
		if isRemoteOrDataImageURL(path) {
			err = mygo.Shell.OpenExternal(path)
		} else if isSupportedImageExt(path) || isImagePath(path) {
			err = mygo.Shell.OpenPath(path)
		}
		if err != nil {
			a.runOnUI(func() { a.toast(a.t("image.openFailed")) })
		}
	}()
}

// Read once per action. Never copy a scaled preview or re-fetch the URL
// behind a displayed image, which may now return different bytes.
func (a *App) imageReader(target string) func() ([]byte, error) {
	var entry *cachedImage
	if target == a.LightboxImagePath {
		entry = a.lightboxImage
	}
	if entry == nil && isRemoteOrDataImageURL(target) {
		entry = a.remoteImageCache.entries[imageCacheKey(target)]
	}
	if entry != nil && len(entry.original) > 0 {
		data := entry.original
		return func() ([]byte, error) { return data, nil }
	}
	return func() ([]byte, error) {
		if isRemoteOrDataImageURL(target) {
			return a.readRemoteImage(target)
		}
		if _, _, err := statLocalImageFile(target); err != nil {
			return nil, err
		}
		return os.ReadFile(target)
	}
}

// Headless testers have no native event loop. Real windows do all file,
// network, decoding and encoding work off the rendering thread.
func (a *App) imageJob(job func() func()) {
	if win := a.Win; win != nil {
		go func() { done := job(); win.Update(done) }()
	} else {
		job()()
	}
}

func imageFileType(data []byte) (string, error) {
	if _, format, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		switch format {
		case "jpeg":
			return "jpg", nil
		case "gif", "webp", "bmp", "png", "tiff":
			return format, nil
		}
	}
	if svg, err := ui.ParseSVG(data); err == nil && svg != nil {
		return "svg", nil
	}
	return "", errors.New("unsupported image")
}

func imageExportName(path, ext string, edited bool) string {
	name := lightboxDisplayTitle(path)
	name = strings.TrimSuffix(name, filepath.Ext(name))
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune("/\\:*?\"<>|", r) {
			return '-'
		}
		return r
	}, name)
	name = strings.Trim(name, ". ")
	if name == "" {
		name = "image"
	}
	if edited {
		name += "-edited"
	}
	return name + "." + ext
}

func (a *App) exportImage(path string, editor *imageViewer, save bool) {
	read := a.imageReader(path)
	var pixels *image.NRGBA
	if editor != nil {
		pixels = editor.pixels
	}
	pick, win, title := a.saveFileFunc, a.Win, a.t("image.save")
	if save && pick == nil && win == nil {
		return
	}
	a.imageJob(func() func() {
		data, ext, err := imageExport(read, pixels, save)
		if err == nil && save {
			name := imageExportName(path, ext, pixels != nil)
			var dst string
			if pick != nil {
				dst, err = pick(name)
			} else {
				dst, err = mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: title, DefaultPath: name,
					Filters: []mygo.FileFilter{{Name: strings.ToUpper(ext), Extensions: []string{ext}}}})
			}
			if err == nil && dst == "" {
				return func() {}
			}
			if err == nil {
				err = saveImageCopy(path, dst, data)
			}
		}
		return func() {
			if err == nil && !save {
				clip := transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, data)))
				if win != nil {
					err = mygo.Clipboard.Write(clip)
				} else if a.uiCtx != nil {
					a.uiCtx.Clipboard().SetData(clip)
				}
			}
			switch {
			case err != nil && save:
				a.toast(a.t("image.saveFailed"))
			case err != nil:
				a.toast(a.t("image.copyFailed"))
			case save:
				if editor != nil && editor.pixels == pixels {
					editor.saved = pixels
				}
				a.toast(a.t("image.saved"))
			default:
				a.toast(a.t("image.copied"))
			}
		}
	})
}

func imageExport(read func() ([]byte, error), pixels *image.NRGBA, save bool) ([]byte, string, error) {
	if pixels == nil {
		data, err := read()
		if err != nil {
			return nil, "", err
		}
		ext, err := imageFileType(data)
		if err != nil {
			return nil, "", err
		}
		if save || ext == "png" {
			return data, ext, nil
		}
		pixels, err = decodeEditableImage(data)
		if err != nil {
			return nil, "", err
		}
	}
	var buf bytes.Buffer
	err := png.Encode(&buf, pixels)
	return buf.Bytes(), "png", err
}

func saveImageCopy(src, dst string, data []byte) error {
	if !isRemoteOrDataImageURL(src) {
		if a, err := os.Stat(src); err == nil {
			if b, err := os.Stat(dst); err == nil && os.SameFile(a, b) {
				return errors.New("cannot replace source image")
			}
		}
	}
	f, err := os.CreateTemp(filepath.Dir(dst), ".mycode-image-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), dst)
}

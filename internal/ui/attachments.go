package mycodeui

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mycode/internal/components"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

const maxThumbDecodeBytes = 16 << 20 // 16 MiB guard for thumbnail decoding

// Attachment represents a local file, folder, or pasted image queued in a
// chat composer or sent inside a user message.
type Attachment struct {
	ID      string
	Name    string
	Path    string
	IsImage bool
	IsDir   bool
	Size    int64
	Thumb   ui.ImageSource
}

func isImagePath(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".tif", ".tiff", ".heic":
		return true
	default:
		return false
	}
}

func (a *App) attachmentsCacheDir() string {
	if strings.TrimSpace(a.attachmentDir) != "" {
		return a.attachmentDir
	}
	root, err := os.UserCacheDir()
	if err != nil || root == "" {
		root = os.TempDir()
	}
	return filepath.Join(root, "mycode", "attachments")
}

func (a *App) addAttachmentPathsToTab(tab *ChatTab, paths []string) int {
	if tab == nil || len(paths) == 0 {
		return 0
	}
	added := 0
	for _, raw := range paths {
		p := normalizeLocalFilePath(raw)
		if p == "" {
			continue
		}
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		if slices.ContainsFunc(tab.Attachments, func(att Attachment) bool { return att.Path == p }) {
			continue
		}
		att := Attachment{
			ID:    a.nextID("att"),
			Name:  filepath.Base(p),
			Path:  p,
			IsDir: info.IsDir(),
		}
		if !att.IsDir {
			att.IsImage = isImagePath(p)
			att.Size = info.Size()
		}
		if att.IsImage && att.Size > 0 && att.Size <= maxThumbDecodeBytes {
			if data, err := os.ReadFile(p); err == nil {
				if img, err := ui.DecodeImage(data); err == nil {
					att.Thumb = img
				}
			}
		}
		tab.Attachments = append(tab.Attachments, att)
		added++
	}
	return added
}

func (a *App) addPastedPNGToTab(tab *ChatTab, pngBytes []byte) bool {
	if tab == nil || len(pngBytes) == 0 {
		return false
	}
	dir := a.attachmentsCacheDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	id := a.nextID("img")
	name := fmt.Sprintf("pasted-%s-%s.png", time.Now().Format("150405"), id)
	fullPath := filepath.Join(dir, name)
	if err := os.WriteFile(fullPath, pngBytes, 0o600); err != nil {
		return false
	}
	att := Attachment{
		ID:      id,
		Name:    name,
		Path:    fullPath,
		IsImage: true,
		Size:    int64(len(pngBytes)),
	}
	if len(pngBytes) <= maxThumbDecodeBytes {
		if img, err := ui.DecodeImage(pngBytes); err == nil {
			att.Thumb = img
		}
	}
	tab.Attachments = append(tab.Attachments, att)
	return true
}

func (a *App) removeAttachmentFromTab(tab *ChatTab, id string) {
	if tab == nil || id == "" {
		return
	}
	tab.Attachments = slices.DeleteFunc(tab.Attachments, func(att Attachment) bool { return att.ID == id })
}

// handleComposerPaste intercepts Cmd+V / Ctrl+V / Edit->Paste on chat textareas.
// Copied local files (Finder Cmd+C) and clipboard images (screenshots / Copy Image)
// are attached as composer chips and saved to disk; plain text falls through untouched.
func (a *App) handleComposerPaste(c *ui.Context, tab *ChatTab, text string) bool {
	if tab == nil || c == nil {
		return false
	}
	data := c.Clipboard().Data(transfer.FileList, transfer.URIList, transfer.PNG)
	if files, err := data.Files(); err == nil && len(files) > 0 {
		if a.addAttachmentPathsToTab(tab, files) > 0 {
			a.markChat()
			return true
		}
	}
	if pngBytes, err := data.Read(transfer.PNG); err == nil && len(pngBytes) > 0 {
		// Only intercept image paste when clipboard has no regular text (or just an image URL),
		// so copying styled text from documents/spreadsheets still pastes text as expected.
		trimmed := strings.TrimSpace(text)
		if trimmed == "" || isLikelyImageURL(trimmed) {
			if a.addPastedPNGToTab(tab, pngBytes) {
				a.markChat()
				return true
			}
			return false
		}
	}
	return false
}

func (a *App) openAttachmentPickerForTab(tab *ChatTab) {
	if tab == nil {
		return
	}
	if a.pickFilesFunc != nil {
		paths, err := a.pickFilesFunc()
		if err == nil && len(paths) > 0 {
			if a.addAttachmentPathsToTab(tab, paths) > 0 {
				a.markChat()
			}
		}
		return
	}
	title := a.t("chat.attachFiles")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:   a.Win,
			Title:    title,
			Multiple: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.runOnUI(func() {
			if a.addAttachmentPathsToTab(tab, paths) > 0 {
				a.markChat()
			}
		})
	}()
}

func (a *App) openFolderAttachmentPickerForTab(tab *ChatTab) {
	if tab == nil {
		return
	}
	if a.pickFolderAttachmentsFunc != nil {
		paths, err := a.pickFolderAttachmentsFunc()
		if err == nil && len(paths) > 0 {
			if a.addAttachmentPathsToTab(tab, paths) > 0 {
				a.markChat()
			}
		}
		return
	}
	title := a.t("chat.attachFolders")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    a.Win,
			Title:     title,
			Directory: true,
			Multiple:  true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.runOnUI(func() {
			if a.addAttachmentPathsToTab(tab, paths) > 0 {
				a.markChat()
			}
		})
	}()
}

func normalizeLocalFilePath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "file://") {
		if u, err := url.Parse(s); err == nil && u.Path != "" {
			s = u.Path
		}
	}
	return filepath.Clean(s)
}

func isLikelyImageURL(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "file://") {
		return false
	}
	if idx := strings.IndexAny(lower, "?#"); idx >= 0 {
		lower = lower[:idx]
	}
	return isImagePath(lower)
}

// buildAgentPromptWithAttachments appends canonical local attachment paths to
// the prompt so Claude, Codex, and Antigravity CLIs can inspect every attachment,
// and returns image paths separately for CLIs that accept native image blocks/flags.
func buildAgentPromptWithAttachments(prompt string, atts []Attachment) (string, []string) {
	p, imgs, _ := buildAgentPromptWithFiles(prompt, atts)
	return p, imgs
}

// buildAgentPromptWithFiles returns the formatted prompt text alongside separate
// image paths and non-image local file paths (used for ACP resource_link blocks).
func buildAgentPromptWithFiles(prompt string, atts []Attachment) (string, []string, []string) {
	if len(atts) == 0 {
		return prompt, nil, nil
	}
	var lines []string
	var images []string
	var files []string
	for _, att := range atts {
		if att.Path == "" {
			continue
		}
		switch {
		case att.IsDir:
			// ACP resource links accept files, so directories travel in the prompt.
			lines = append(lines, fmt.Sprintf("[Attached folder: %s]", att.Path))
		case att.IsImage:
			images = append(images, att.Path)
			lines = append(lines, fmt.Sprintf("[Attached image: %s]", att.Path))
		default:
			files = append(files, att.Path)
			lines = append(lines, fmt.Sprintf("[Attached file: %s]", att.Path))
		}
	}
	if len(lines) == 0 {
		return prompt, nil, nil
	}
	block := strings.Join(lines, "\n")
	if strings.TrimSpace(prompt) == "" {
		return block, images, files
	}
	return prompt + "\n\n" + block, images, files
}

func cloneAttachments(atts []Attachment) []Attachment {
	if len(atts) == 0 {
		return nil
	}
	out := make([]Attachment, len(atts))
	copy(out, atts)
	return out
}

// splitAttachmentsByImage partitions atts into image attachments and non-image file/folder attachments
// while preserving original order within each group.
func splitAttachmentsByImage(atts []Attachment) (images []Attachment, files []Attachment) {
	for _, att := range atts {
		if att.IsImage {
			images = append(images, att)
		} else {
			files = append(files, att)
		}
	}
	return images, files
}

func (a *App) attachmentImageSource(att Attachment) ui.ImageSource {
	if att.Thumb != nil {
		return att.Thumb
	}
	if att.IsImage && att.Path != "" {
		entry := a.loadCachedImage(att.Path)
		entry.mu.Lock()
		src := entry.src
		entry.mu.Unlock()
		return src
	}
	return nil
}

// renderUserMessageImageRow renders sent user image attachments outside and above
// the user text bubble as uniform fixed rounded-square thumbnails (no filename label)
// aligned with the right-hand user message column.
func (a *App) renderUserMessageImageRow(pal components.Palette, keyPrefix string, imgAtts []Attachment) {
	if len(imgAtts) == 0 {
		return
	}
	thread := a.currentRenderThread()
	const tileSize float32 = 68
	ui.Row().Key(keyPrefix).Style(
		style.MaxWidth(540),
		style.Gap(8),
		style.Wrap(true),
		style.Justify(style.End),
		style.Align(style.Center),
	).Children(func() {
		for _, item := range imgAtts {
			att := item
			src := a.attachmentImageSource(att)
			tile := ui.ButtonBase().
				Key("open-att-"+keyPrefix+"-"+att.ID).
				Label(att.Name).
				Style(
					style.Width(tileSize),
					style.Height(tileSize),
					style.Radius(10),
					style.Overflow(style.Clip),
					style.Background(pal.SurfaceMuted),
					style.BorderWidth(1),
					style.BorderColor(pal.BorderSubtle),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Cursor(style.CursorPointer),
					style.NoShrink(true),
					style.Hover(style.BorderColor(pal.Border)),
					components.PressScale(0.97),
					components.HoverTransition,
				).
				OnClick(func() { a.viewChatImage(thread, att.Path) })
			tile.PopoverMenu(a.imageMenu(att.Path, func() { a.viewChatImage(thread, att.Path) }, nil))
			tile.Children(func() {
				if src != nil {
					imgSrc := src
					ui.Image(func() ui.ImageSource { return imgSrc }).
						Fit(ui.Cover).
						Style(style.Width(tileSize), style.Height(tileSize))
				} else {
					ui.Icon(icons.file).Style(style.FontSize(18), style.TextColor(pal.TextMuted))
				}
			})
		}
	})
}

// renderAttachmentStrip renders rounded-square image thumbnails (with corner remove
// button when removable, no filename label, click-to-preview) and compact file chips
// inside a composer or user message bubble.
func (a *App) renderAttachmentStrip(pal components.Palette, keyPrefix string, atts []Attachment, removable bool, onRemove func(string)) {
	if len(atts) == 0 {
		return
	}
	thread := a.currentRenderThread()
	var composerImgs []string
	if removable {
		for _, aItem := range atts {
			if aItem.IsImage && strings.TrimSpace(aItem.Path) != "" {
				composerImgs = append(composerImgs, aItem.Path)
			}
		}
	}

	ui.Row().Key(keyPrefix).Style(style.Width(style.Fill), style.Gap(8), style.Wrap(true), style.Align(style.Center)).Children(func() {
		for _, item := range atts {
			att := item
			if att.IsImage {
				const (
					tileSize  float32 = 52
					badgeSize float32 = 18
					padInset  float32 = 5
				)
				src := a.attachmentImageSource(att)
				wrapW := tileSize
				wrapH := tileSize
				if removable {
					wrapW = tileSize + padInset
					wrapH = tileSize + padInset
				}
				wrapAttrs := []style.Attr{
					style.Width(wrapW),
					style.Height(wrapH),
					style.Position(style.Relative),
					style.NoShrink(true),
				}
				if removable {
					wrapAttrs = append(wrapAttrs, style.Padding(padInset, padInset, 0, 0))
				}
				ui.Box().Key(keyPrefix + "-" + att.ID).Style(wrapAttrs...).Children(func() {
					view := func() {
						if removable {
							a.openImageLightboxWithList(composerImgs, att.Path)
							a.markOverlays()
						} else {
							a.viewChatImage(thread, att.Path)
						}
					}
					var remove func()
					if removable && onRemove != nil {
						remove = func() { onRemove(att.ID) }
					}
					previewBtn := ui.ButtonBase().
						Key("open-att-"+keyPrefix+"-"+att.ID).
						Label(att.Name).
						Style(
							style.Width(tileSize),
							style.Height(tileSize),
							style.Radius(10),
							style.Overflow(style.Clip),
							style.Background(pal.SurfaceMuted),
							style.BorderWidth(1),
							style.BorderColor(pal.BorderSubtle),
							style.Align(style.Center),
							style.Justify(style.Center),
							style.Cursor(style.CursorPointer),
							style.Hover(style.BorderColor(pal.Border)),
							components.PressScale(0.97),
							components.HoverTransition,
						).
						OnClick(view)
					previewBtn.PopoverMenu(a.imageMenu(att.Path, view, remove))
					previewBtn.Children(func() {
						if src != nil {
							imgSrc := src
							ui.Image(func() ui.ImageSource { return imgSrc }).
								Fit(ui.Cover).
								Style(style.Width(tileSize), style.Height(tileSize))
						} else {
							ui.Icon(icons.file).Style(style.FontSize(16), style.TextColor(pal.TextMuted))
						}
					})

					if removable {
						attID := att.ID
						rm := ui.ButtonBase().
							Key("rm-att-"+attID).
							Label(a.tf("chat.removeAttachment", map[string]any{"name": att.Name})).
							Style(
								style.Position(style.Absolute),
								style.Top(0),
								style.Right(0),
								style.ZIndex(2),
								style.Width(badgeSize),
								style.Height(badgeSize),
								style.Radius(components.RadiusPill),
								style.Background(style.LightDark(style.RGBA(24, 24, 28, 0.80), style.RGBA(42, 44, 52, 0.92))),
								style.BorderWidth(1),
								style.BorderColor(style.LightDark(style.RGBA(255, 255, 255, 0.85), style.RGBA(255, 255, 255, 0.22))),
								style.Align(style.Center),
								style.Justify(style.Center),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Background(style.RGBA(18, 18, 22, 0.96))),
								components.PressScale(0.9),
								components.HoverTransition,
							).
							OnClick(func() {
								if onRemove != nil {
									onRemove(attID)
								}
							})
						rm.Children(func() {
							ui.Icon(icons.closeX).Style(style.FontSize(9.5), style.TextColor(style.Hex("#FFFFFF")))
						})
					}
				})
				continue
			}

			chip := ui.Row().Key(keyPrefix+"-"+att.ID).
				Style(
					style.Padding(4, 8, 4, 5),
					style.Radius(9),
					style.Gap(7),
					style.Align(style.Center),
					style.Background(pal.SurfaceMuted),
					style.BorderWidth(1),
					style.BorderColor(pal.BorderSubtle),
				)
			chip.Children(func() {
				_, _, isCode := changedFileDirAndExt(att.Name)
				ic := icons.file
				if att.IsDir {
					ic = icons.folder
				} else if isCode {
					ic = icons.fileCode
				}
				ui.Box().Style(
					style.Width(24),
					style.Height(24),
					style.Radius(6),
					style.Background(pal.Surface),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.NoShrink(true),
				).Children(func() {
					ui.Icon(ic).Style(style.FontSize(12), style.TextColor(pal.TextMuted))
				})

				ui.Column().Style(style.Gap(1)).Children(func() {
					ui.Text(truncateRunes(att.Name, 24)).Style(style.FontSize(11.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
					if att.Size > 0 {
						ui.Text(formatByteSize(att.Size)).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(10), style.TextColor(pal.TextMuted), style.SingleLine(true))
					}
				})

				if removable {
					attID := att.ID
					rm := ui.ButtonBase().Key("rm-att-"+attID).
						Label(a.tf("chat.removeAttachment", map[string]any{"name": att.Name})).
						Style(
							style.Width(18),
							style.Height(18),
							style.Radius(components.RadiusPill),
							style.Align(style.Center),
							style.Justify(style.Center),
							style.Cursor(style.CursorPointer),
							style.Hover(style.Background(pal.SurfaceHover)),
							components.HoverTransition,
						).
						OnClick(func() {
							if onRemove != nil {
								onRemove(attID)
							}
						})
					rm.Children(func() {
						ui.Icon(icons.closeX).Style(style.FontSize(10), style.TextColor(pal.TextMuted))
					})
				}
			})
		}
	})
}

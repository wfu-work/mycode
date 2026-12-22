package mycodeui

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"mycode/internal/htmlpreview"

	"github.com/egoist/mygo"
)

const maxPreviewFileBytes = 512 * 1024

func readLocalPreviewFile(absPath, displayPath string) *DiffFile {
	absPath = strings.TrimSpace(absPath)
	st, err := os.Stat(absPath)
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(absPath)
	if err != nil {
		return nil
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, maxPreviewFileBytes+utf8.UTFMax))
	if err != nil {
		return nil
	}
	truncated := len(raw) > maxPreviewFileBytes
	if truncated {
		// Back up to a rune boundary so a multibyte character at the size
		// limit doesn't make the text look like an unsupported encoding.
		end := maxPreviewFileBytes
		for end > maxPreviewFileBytes-utf8.UTFMax+1 && !utf8.RuneStart(raw[end]) {
			end--
		}
		raw = raw[:end]
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return nil
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if truncated {
		text += "\n... (truncated at 512 KiB)\n"
	}
	name := filepath.Base(absPath)
	path := cleanRelPath(displayPath)
	if path == "" {
		path = name
	}
	return newPreviewFile(name, path, text)
}

func (a *App) openMarkdownLink(rawURL string) {
	a.openMarkdownLinkFrom(nil, a.currentRenderThread(), rawURL)
}

func (a *App) openMarkdownLinkFrom(pane *ChatPane, th *Thread, rawURL string) {
	worktree := ""
	if th != nil {
		worktree = th.WorktreePath
	}
	path, line, _ := parseLocalFileRef(rawURL, worktree)
	if path == "" {
		dest := cleanMarkdownDest(rawURL)
		lower := strings.ToLower(dest)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
			a.openExternalURL(dest)
		}
		return
	}
	if line == 0 && htmlpreview.IsHTML(path) && th != nil {
		if pane != nil {
			tab := pane.currentTab()
			if !slices.Contains(a.Panes, pane) || tab == nil || tab.ThreadID != th.ID {
				return
			}
			if a.focusedPane() != pane {
				a.focusPane(pane)
			}
		}
		a.openHTMLFile(worktree, path)
		return
	}
	a.invalidatePreviewRequest()
	req, initialThread := a.previewRequestSeq, a.ActiveThreadID
	live := a.Win != nil
	load := func() {
		st, err := os.Stat(path)
		if err != nil {
			return
		}
		isImage := isSupportedImageExt(path)
		regular := st.Mode().IsRegular()
		image := isImage && regular && st.Size() > 0 && st.Size() <= maxLocalImageBytes
		var preview *DiffFile
		if th != nil && regular && !isImage && !isExternalDocumentExt(path) {
			displayPath := path
			if rel, err := filepath.Rel(worktree, path); err == nil && filepath.IsLocal(rel) {
				displayPath = rel
			}
			preview = readLocalPreviewFile(path, displayPath)
			if preview != nil {
				preview.previewLine = line
			}
		}
		apply := func() {
			// A later click, panel dismissal, or thread switch can supersede this read.
			if req != a.previewRequestSeq || a.ActiveThreadID != initialThread {
				return
			}
			switch {
			case image:
				a.openImageLightboxWithList(collectThreadImages(th), path)
				a.markOverlays()
			case preview != nil:
				if pane != nil {
					tab := pane.currentTab()
					if !slices.Contains(a.Panes, pane) || tab == nil || tab.ThreadID != th.ID {
						return
					}
					if a.focusedPane() != pane {
						a.focusPane(pane)
					}
				}
				a.ActiveThreadID = th.ID
				if preview.previewLine > 0 && canPreviewMarkdown(preview) {
					// An anchored Markdown link starts in source mode to show its line.
					delete(a.mdPreviewOverride, mdPreviewKey(th, preview))
				}
				a.setPreviewFile(th.ID, preview)
				// A browser tab can be active while the Changes tab is already open.
				// Select it explicitly even if ShowDiff hasn't changed.
				a.openRightPanelDiff()
				a.markDiff()
			default:
				a.openExternalURL(path)
			}
		}
		if live {
			a.runOnUI(apply)
		} else {
			apply()
		}
	}
	if live {
		go load()
	} else {
		load()
	}
}

func (a *App) openLocalFileInEditor(path string, line, col int) {
	if a.openEditorFileFunc != nil {
		a.openEditorFileFunc(a.ExternalEditor, path, line, col)
		return
	}
	if err := a.openFileInConfiguredEditor(path, line, col); err != nil {
		a.openExternalURL(path)
	}
}

// Let the platform PDF viewer handle binary documents. Do not route them
// through the source editor's UTF-8 preview or launch other file types.
func (a *App) openOverviewPDF(path string) {
	if a.Win == nil || !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".pdf") {
		return
	}
	go func() {
		info, err := os.Lstat(path)
		if err == nil && info.Mode().IsRegular() && mygo.Shell.OpenPath(path) == nil {
			return
		}
		a.postOnUI(func() { a.toast(a.t("image.openFailed")) })
	}()
}

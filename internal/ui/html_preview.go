package mycodeui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/core"
	"mycode/internal/htmlpreview"
	"mycode/internal/visualization"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// HTML tabs live in the same per-conversation browser strip as ordinary URLs.
// The native browser owns its page until tab close, even while source is shown.
type htmlTab struct {
	key, title, label           string
	read                        func() (htmlpreview.Document, error)
	doc                         htmlpreview.Document
	source                      *DiffFile
	width                       int
	revision                    int
	showSource, changed, failed bool
}

func (a *App) openHTMLFile(root, path string) *RightPanelTab {
	root = filepath.Clean(expandHome(root))
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	path = filepath.Clean(path)
	rel, err := filepath.Rel(root, path)
	standalone := err != nil || !filepath.IsLocal(rel) || !filepath.IsAbs(root)
	if standalone {
		rel = filepath.Base(path)
	}
	p := &htmlTab{key: "file:" + path, title: filepath.Base(path), label: filepath.ToSlash(rel)}
	p.read = func() (htmlpreview.Document, error) {
		if standalone {
			return htmlpreview.Standalone(path)
		}
		return htmlpreview.Read(root, rel)
	}
	tab := a.openHTMLTab(p)
	if tab != nil {
		tab.FilePath, tab.RelPath = path, rel
	}
	return tab
}

func (a *App) openHTMLCode(code string) {
	a.openHTMLTab(&htmlTab{key: fmt.Sprintf("code:%x", sha256.Sum256([]byte(code))), title: "HTML", label: "HTML", read: func() (htmlpreview.Document, error) { return htmlpreview.Inline(code) }})
}

func (a *App) openHTMLVisualization(th *Thread, message string, ref visualization.Reference) {
	profile, thread, root, dark := a.PrefsPath, th.ID, th.WorktreePath, a.isDarkThemeActive()
	title := ref.Title
	if title == "" {
		title = a.t("chat.visualization")
	}
	a.openHTMLTab(&htmlTab{key: "visual:" + thread + ":" + message + ":" + ref.ID(), title: title, label: title, read: func() (htmlpreview.Document, error) {
		src, _, err := core.VisualizationSource(context.Background(), profile, thread, message, root, ref)
		if err != nil {
			return htmlpreview.Document{}, err
		}
		return htmlpreview.Document{Source: src, Document: visualization.Document(src, ref, dark)}, nil
	}})
}

func (a *App) openHTMLTab(p *htmlTab) *RightPanelTab {
	a.invalidatePreviewRequest()
	a.syncRightPanelSessionScope()
	var blank *RightPanelTab
	for _, tab := range a.RightPanel.Tabs {
		b := tab.Browser
		if tab.Kind != RightPanelBrowser || b == nil {
			continue
		}
		if b.html != nil && b.html.key == p.key {
			b.html.showSource = false
			a.activateRightPanelTab(tab.ID)
			if b.html.failed {
				a.loadHTMLTab(tab)
			}
			return tab
		}
		if b.html == nil && b.URL == "" && b.InputURL == "" && b.webview == nil {
			blank = tab
		}
	}
	tab := blank
	if tab == nil {
		tab = a.OpenNewRightPanel(RightPanelBrowser)
	} else {
		a.activateRightPanelTab(tab.ID)
	}
	if tab == nil {
		return nil
	}
	tab.Browser.html = p
	tab.Browser.PageTitle = p.title
	a.loadHTMLTab(tab)
	return tab
}

func (a *App) loadHTMLTab(tab *RightPanelTab) {
	b := tab.Browser
	p := b.html
	p.revision++
	rev := p.revision
	b.Loading = true
	b.Error = ""
	p.failed, p.changed = false, false
	a.markRightPanel()
	live := a.Win != nil
	work := func() {
		doc, err := p.read()
		var source *DiffFile
		if err == nil {
			doc.LimitSource(maxPreviewFileBytes)
			source = newPreviewFile("preview.html", p.label, doc.Source)
			doc.Source = ""
		}
		apply := func() {
			if tab.Browser != b || b.html != p || rev != p.revision {
				return
			}
			b.Loading = false
			p.doc, p.source = doc, source
			p.failed = err != nil
			if err == nil && a.Win != nil {
				if b.webview == nil || b.webview.IsDestroyed() {
					a.attachBrowserView(tab, "")
					p.failed = b.Error != ""
				}
				if !p.failed {
					b.Loading = true
					b.webview.Page().LoadHTML(doc.Document, "")
				}
			}
			a.markRightPanel()
		}
		if !live {
			apply()
		} else {
			a.postOnUI(apply)
		}
	}
	if !live {
		work()
	} else {
		go work()
	}
}

// Resize the sandbox element only. The child document and its state survive
// switching devices, expanding the pane and inspecting the source.
func (b *rightBrowserTabState) sizeHTML() {
	if b.webview == nil || b.webview.IsDestroyed() || b.html == nil {
		return
	}
	page, width := b.webview.Page(), b.html.width
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = page.EvalContext(ctx, fmt.Sprintf(`const f=document.querySelector("iframe"); if(!f)return;
   f.dataset.width="%d"; f.style.maxWidth="none"; f.style.transformOrigin="0 0";
   if(!window.previewObserver){
     window.previewObserver=new ResizeObserver(()=>{
       if(!innerWidth||!innerHeight)return;
       const w=Number(f.dataset.width), scale=w?Math.min(1,innerWidth/w):1;
       f.style.width=w?w+"px":"100%%"; f.style.height=innerHeight/scale+"px";
       f.style.transform="scale("+scale+")";
     });
   }
   window.previewObserver.disconnect();window.previewObserver.observe(document.documentElement);`, width))
	}()
}

func (a *App) watchHTML(p *htmlTab) {
	if a.Win == nil || p.changed || p.failed || !strings.HasPrefix(p.key, "file:") {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	doc, rev := p.doc, p.revision
	go func() {
		timer := time.NewTicker(2 * time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if doc.Changed() {
					a.postOnUI(func() {
						if ctx.Err() == nil && p.revision == rev {
							p.changed = true
							a.markRightPanel()
						}
					})
					return
				}
			}
		}
	}()
}

func htmlTabCopyLink(tab *RightPanelTab) string {
	if tab == nil {
		return ""
	}
	if strings.TrimSpace(tab.FilePath) != "" {
		return localFileURL(tab.FilePath)
	}
	if tab.Browser != nil && strings.TrimSpace(tab.Browser.URL) != "" {
		return strings.TrimSpace(tab.Browser.URL)
	}
	return ""
}

func (a *App) renderHTMLTab(pal components.Palette, tab *RightPanelTab) {
	b := tab.Browser
	p := b.html
	key := "html-" + tab.ID
	ui.Column().Key(key).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(pal.Surface)).Children(func() {
		if !b.Loading {
			a.watchHTML(p)
		}
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(4, 8), s.Gap(4), s.NoShrink(true)).Children(func() {
			components.IconButton(pal, a.t("rightPanel.browserReload"), icons.refresh, false).Key(key + "-reload").OnClick(func() { a.loadHTMLTab(tab) })
			ui.Text(p.label).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(11), s.TextColor(pal.TextSecondary))
			if copyTarget := htmlTabCopyLink(tab); copyTarget != "" {
				a.renderBrowserCopyLinkButton(pal, key+"-copy-link", copyTarget)
			}
			if p.doc.Document != "" {
				components.IconButton(pal, a.t("rightPanel.browserOpenExternal"), icons.external, false).Key(key + "-external").OnClick(func() { a.openVisualization(p.doc.Document) })
			} else if tab.FilePath != "" {
				components.IconButton(pal, a.t("rightPanel.browserOpenExternal"), icons.external, false).Key(key + "-external").OnClick(func() { a.openExternalURL(tab.FilePath) })
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(2, 8, 6, 8), s.Gap(2), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle)).Children(func() {
			for _, src := range []bool{false, true} {
				id := "diff.preview"
				if src {
					id = "diff.source"
				}
				components.GhostButton(pal, a.t(id), nil, pal.Text, p.showSource == src).Key(key + "-" + id).OnClick(func() {
					if src && p.source == nil && !b.Loading && tab.FilePath != "" {
						a.openLocalFileInEditor(tab.FilePath, 0, 0)
						return
					}
					p.showSource = src
					a.markRightPanel()
				})
			}
			ui.Row().Style(s.Grow(1))
			if !p.showSource {
				for _, dev := range []struct {
					w     int
					label string
					icon  *ui.SVG
				}{{0, "html.fit", icons.maximize}, {390, "html.phone", icons.smartphone}, {1280, "html.desktop", icons.monitor}} {
					components.IconButton(pal, a.t(dev.label), dev.icon, p.width == dev.w).Key(key + "-" + dev.label).OnClick(func() { p.width = dev.w; b.sizeHTML(); a.markRightPanel() })
				}
			} else if tab.FilePath != "" {
				components.IconButton(pal, a.t("link.openInEditor"), icons.fileCode, false).Key(key + "-editor").OnClick(func() { a.openLocalFileInEditor(tab.FilePath, 0, 0) })
			}
		})
		note := ""
		switch {
		case b.Loading:
			note = "chat.visualizationLoading"
		case p.changed:
			note = "html.changed"
		case p.showSource && p.doc.Truncated:
			note = "html.truncated"
		case p.doc.Incomplete && !p.showSource:
			note = "html.partial"
		}
		if note != "" {
			ui.Text(a.t(note)).Style(s.Width(s.Fill), s.Padding(6, 12), s.FontSize(12), s.TextColor(pal.TextSecondary))
		}
		if p.showSource && p.source != nil {
			d := p.source.PanelDiff
			d.Font.Family = pal.EffectiveMonoFont()
			editor.DiffView(d).Key(fmt.Sprintf("%s-src-%d", key, p.revision)).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
			return
		}
		if p.failed || b.Error != "" {
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
				ui.Text(a.t("html.unavailable")).Style(s.FontSize(13), s.TextColor(pal.TextSecondary))
				components.GhostButton(pal, a.t("image.retry"), icons.refresh, pal.Link, false).Key(key + "-retry").OnClick(func() { a.loadHTMLTab(tab) })
			})
			return
		}
		if b.webview != nil && !b.webview.IsDestroyed() {
			ui.WebView(b.webview).Key("rp-br-wv-"+tab.ID).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
		} else if a.Win == nil {
			ui.Text(a.t("rightPanel.browserHeadlessHint")).Style(s.Padding(16), s.TextColor(pal.TextSecondary))
		}
	})
}

package mycodeui

import (
	"net/url"
	"path/filepath"
	"strings"

	"mycode/internal/components"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type rightBrowserTabState struct {
	html       *htmlTab
	URL        string
	InputURL   string
	PageTitle  string
	Loading    bool
	CanBack    bool
	CanForward bool
	Error      string

	urlSig  *ui.Signal[string]
	webview *mygo.WebView
}

func (b *rightBrowserTabState) ensureURLSig() *ui.Signal[string] {
	if b.urlSig == nil {
		b.urlSig = ui.NewSignal(b.InputURL)
	}
	return b.urlSig
}

// localFileURL formats a local filesystem path as a browser-openable file:// URL.
func localFileURL(path string) string {
	p := strings.TrimSpace(path)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	slashed := filepath.ToSlash(p)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

func (a *App) renderBrowserCopyLinkButton(pal components.Palette, key, copyTarget string) {
	copyKey := "browser-copy-link:" + key
	copied := a.isCopied(copyKey)
	icon := icons.copyIcon
	label := a.t("rightPanel.browserCopyLink")
	if copied {
		icon = icons.check
		label = a.t("common.copied")
	}
	btn := ui.ButtonBase().Group().Key(key).Label(label).Tooltip(label).Style(
		s.Width(28),
		s.Height(28),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(pal.SurfaceHover)),
		components.PressScale(0.92),
		components.HoverTransition,
	)
	if copyTarget == "" {
		btn.Disabled(true).Style(s.Opacity(0.35))
	} else {
		btn.OnClick(func() {
			ui.Current().WriteClipboard(copyTarget)
			a.markCopied(copyKey)
		})
	}
	btn.Children(func() {
		fg := pal.IconMuted
		if !fg.IsSet() {
			fg = pal.TextMuted
		}
		if copied {
			fg = pal.Success
		}
		ui.Icon(icon).ContentTransition(ui.ContentTransition{}).Style(s.FontSize(15.5), s.TextColor(fg), components.IconHoverAttr(icon))
	})
}

// normalizeBrowserURL canonicalizes user-entered URLs for the embedded browser:
// rewrites 0.0.0.0 / [::] bind addresses to 127.0.0.1 and infers http:// for
// localhost/loopback/port-qualified local addresses vs https:// for public domains.
func normalizeBrowserURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		lower := strings.ToLower(candidate)
		if strings.HasPrefix(lower, "localhost") ||
			strings.HasPrefix(lower, "127.0.0.1") ||
			strings.HasPrefix(lower, "0.0.0.0") ||
			strings.HasPrefix(lower, "[::]") ||
			strings.HasPrefix(lower, "[::1]") ||
			strings.HasPrefix(lower, ":") {
			if strings.HasPrefix(candidate, ":") {
				candidate = "http://127.0.0.1" + candidate
			} else {
				candidate = "http://" + candidate
			}
		} else {
			candidate = "https://" + candidate
		}
	}
	u, err := url.Parse(candidate)
	if err != nil {
		return candidate
	}
	host := u.Hostname()
	if host == "0.0.0.0" || host == "::" {
		port := u.Port()
		if port != "" {
			u.Host = "127.0.0.1:" + port
		} else {
			u.Host = "127.0.0.1"
		}
	}
	return u.String()
}

// OpenURLInBrowserPanel opens (or reuses) a right-sidebar Browser tab and loads rawURL.
func (a *App) OpenURLInBrowserPanel(rawURL string) {
	tab := a.OpenRightPanel(RightPanelBrowser)
	if tab == nil {
		return
	}
	if tab.Browser != nil && tab.Browser.html != nil {
		tab = a.OpenNewRightPanel(RightPanelBrowser)
	}
	a.navigateBrowserTab(tab, rawURL)
}

func (a *App) navigateBrowserTab(tab *RightPanelTab, rawURL string) {
	if tab == nil {
		return
	}
	if tab.Browser == nil {
		tab.Browser = &rightBrowserTabState{}
	}
	target := normalizeBrowserURL(rawURL)
	if target == "" {
		return
	}
	b := tab.Browser
	b.URL = target
	b.InputURL = target
	b.Error = ""
	if b.urlSig != nil {
		b.urlSig.Set(target)
	}
	if a.Win == nil {
		// Headless test mode: update state deterministically without a native WKWebView.
		b.Loading = false
		if u, err := url.Parse(target); err == nil && u.Host != "" {
			b.PageTitle = u.Host
		}
		a.markRightPanel()
		return
	}

	b.Loading = true
	if b.webview == nil || b.webview.IsDestroyed() {
		a.attachBrowserView(tab, target)
	} else {
		if err := b.webview.Page().LoadURL(target); err != nil {
			b.Loading = false
			b.Error = err.Error()
		}
	}
	a.markRightPanel()
}

// HTML previews use the existing browser surface with the app bridge disabled.
func (a *App) attachBrowserView(tab *RightPanelTab, target string) {
	b := tab.Browser
	wv, err := a.Win.NewWebView(mygo.WebViewOptions{URL: target, Page: mygo.PageOptions{Untrusted: b.html != nil}})
	if err != nil {
		b.Loading = false
		b.Error = err.Error()
		return
	}
	b.webview = wv
	a.bindBrowserWebViewEvents(tab, wv)
}

func (a *App) bindBrowserWebViewEvents(tab *RightPanelTab, wv *mygo.WebView) {
	if tab == nil || tab.Browser == nil || wv == nil {
		return
	}
	page := wv.Page()
	if page == nil {
		return
	}
	if tab.Browser.html != nil {
		page.OnWillNavigate(func(ev *mygo.NavigateEvent) {
			if ev.URL != "about:blank" {
				ev.PreventDefault()
			}
		})
		page.OnDidFinishLoad(func() {
			a.postOnUI(func() {
				if tab.Browser != nil && tab.Browser.webview == wv {
					tab.Browser.Loading = false
					tab.Browser.sizeHTML()
					a.markRightPanel()
				}
			})
		})
		page.OnDidFailLoad(func(err *mygo.LoadError) {
			a.postOnUI(func() {
				if tab.Browser != nil && tab.Browser.webview == wv {
					tab.Browser.Loading = false
					tab.Browser.html.failed = true
					a.markRightPanel()
				}
			})
		})
		return
	}
	page.OnDidNavigate(func(newURL string) {
		a.runOnUI(func() {
			if tab.Browser == nil || tab.Browser.webview != wv {
				return
			}
			if strings.TrimSpace(newURL) != "" {
				tab.Browser.URL = newURL
				tab.Browser.InputURL = newURL
				if tab.Browser.urlSig != nil {
					tab.Browser.urlSig.Set(newURL)
				}
			}
			tab.Browser.CanBack = page.CanGoBack()
			tab.Browser.CanForward = page.CanGoForward()
			tab.Browser.Error = ""
			a.markRightPanel()
		})
	})
	page.OnDidFinishLoad(func() {
		a.runOnUI(func() {
			if tab.Browser == nil || tab.Browser.webview != wv {
				return
			}
			tab.Browser.Loading = false
			tab.Browser.CanBack = page.CanGoBack()
			tab.Browser.CanForward = page.CanGoForward()
			if cur := strings.TrimSpace(page.URL()); cur != "" {
				tab.Browser.URL = cur
				tab.Browser.InputURL = cur
				if tab.Browser.urlSig != nil {
					tab.Browser.urlSig.Set(cur)
				}
			}
			a.markRightPanel()
		})
	})
	page.OnPageTitleUpdated(func(ev *mygo.TitleEvent) {
		if ev != nil {
			ev.PreventDefault()
		}
		title := ""
		if ev != nil {
			title = strings.TrimSpace(ev.Title)
		}
		if title == "" {
			return
		}
		a.runOnUI(func() {
			if tab.Browser == nil || tab.Browser.webview != wv {
				return
			}
			tab.Browser.PageTitle = title
			a.markRightPanel()
		})
	})
	page.OnDidFailLoad(func(loadErr *mygo.LoadError) {
		msg := ""
		if loadErr != nil {
			msg = loadErr.Error()
		}
		a.runOnUI(func() {
			if tab.Browser == nil || tab.Browser.webview != wv {
				return
			}
			tab.Browser.Loading = false
			tab.Browser.Error = msg
			a.markRightPanel()
		})
	})
}

func (a *App) destroyRightBrowserTab(tab *RightPanelTab) {
	if tab != nil && tab.Browser != nil && tab.Browser.html != nil {
		tab.Browser.html.revision++
	}
	if tab == nil || tab.Browser == nil || tab.Browser.webview == nil {
		return
	}
	wv := tab.Browser.webview
	tab.Browser.webview = nil
	if !wv.IsDestroyed() {
		wv.Destroy()
	}
}

func (a *App) renderRightBrowserPanel(pal components.Palette, tab *RightPanelTab) {
	if tab.Browser == nil {
		tab.Browser = &rightBrowserTabState{}
	}
	b := tab.Browser
	if b.html != nil {
		a.renderHTMLTab(pal, tab)
		return
	}
	urlSig := b.ensureURLSig()
	if urlSig.Peek() != b.InputURL && b.InputURL != "" {
		// Sync external programmatic URL updates into the input box.
		urlSig.Set(b.InputURL)
	}
	ui.Watch(urlSig.Get, func(v, _ string) {
		b.InputURL = v
	})

	ui.Column().Key("rp-browser-"+tab.ID).Style(
		s.Grow(1),
		s.Width(s.Fill),
		s.MinHeight(0),
		s.Background(pal.Surface),
	).Children(func() {
		// Compact navigation bar: Back, Forward, Reload/Stop, URL input, Open External.
		ui.Row().Style(
			s.Height(38),
			s.Width(s.Fill),
			s.Padding(0, 8),
			s.Gap(4),
			s.Align(s.Center),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(pal.BorderSubtle),
			s.Background(pal.Surface),
			s.NoShrink(true),
		).Children(func() {
			backBtn := components.IconButton(pal, a.t("rightPanel.browserBack"), icons.chevronL, false).Key("rp-br-back-" + tab.ID)
			if !b.CanBack || b.webview == nil {
				backBtn.Disabled(true).Style(s.Opacity(0.35))
			} else {
				backBtn.OnClick(func() {
					b.webview.Page().GoBack()
				})
			}

			fwdBtn := components.IconButton(pal, a.t("rightPanel.browserForward"), icons.chevronR, false).Key("rp-br-fwd-" + tab.ID)
			if !b.CanForward || b.webview == nil {
				fwdBtn.Disabled(true).Style(s.Opacity(0.35))
			} else {
				fwdBtn.OnClick(func() {
					b.webview.Page().GoForward()
				})
			}

			if b.Loading && b.webview != nil {
				components.IconButton(pal, a.t("rightPanel.browserStop"), icons.closeX, false).
					Key("rp-br-stop-" + tab.ID).
					OnClick(func() {
						b.webview.Page().Stop()
						b.Loading = false
						a.markRightPanel()
					})
			} else {
				reloadBtn := components.IconButton(pal, a.t("rightPanel.browserReload"), icons.refresh, false).Key("rp-br-reload-" + tab.ID)
				if b.URL == "" {
					reloadBtn.Disabled(true).Style(s.Opacity(0.35))
				} else {
					reloadBtn.OnClick(func() {
						if b.webview != nil && !b.webview.IsDestroyed() {
							b.Loading = true
							b.webview.Page().Reload()
							a.markRightPanel()
						} else {
							a.navigateBrowserTab(tab, b.URL)
						}
					})
				}
			}

			ui.Row().Group().Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Height(26),
				s.Padding(0, 8),
				s.Radius(7),
				components.SearchFieldSurface(pal),
				s.Align(s.Center),
				s.Gap(6),
			).Children(func() {
				ui.TextInputBase(urlSig).
					Placeholder(func() string {
						_ = a.sig.locale.Get()
						return a.t("rightPanel.browserPlaceholder")
					}).
					OnSubmit(func() {
						a.navigateBrowserTab(tab, urlSig.Peek())
					}).
					Key("rp-br-url-"+tab.ID).
					Style(
						s.Grow(1),
						s.MinWidth(0),
						s.Font(pal.EffectiveMonoFont()),
						s.FontSize(11),
						s.TextColor(pal.Text),
						s.PlaceholderColor(pal.TextMuted),
					)
			})

			a.renderBrowserCopyLinkButton(pal, "rp-br-copy-"+tab.ID, strings.TrimSpace(b.URL))

			extBtn := components.IconButton(pal, a.t("rightPanel.browserOpenExternal"), icons.external, false).Key("rp-br-ext-" + tab.ID)
			if b.URL == "" {
				extBtn.Disabled(true).Style(s.Opacity(0.35))
			} else {
				extBtn.OnClick(func() {
					a.openExternalURL(b.URL)
				})
			}
		})

		// Body: Quick-start page when blank, native WebView when active, or headless/error fallback.
		if b.URL == "" {
			a.renderRightBrowserQuickStart(pal, tab)
			return
		}
		if b.Error != "" {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(8, 12),
				s.Background(pal.Danger.Alpha(0.1)),
				s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(pal.Danger.Alpha(0.25)),
				s.Align(s.Center),
				s.Gap(8),
				s.NoShrink(true),
			).Children(func() {
				ui.Icon(icons.alertCircle).Style(s.FontSize(13), s.TextColor(pal.Danger), s.NoShrink(true))
				ui.Text(b.Error).Style(s.FontSize(11), s.TextColor(pal.Danger), s.Grow(1), s.MinWidth(0))
			})
		}
		if b.webview != nil && !b.webview.IsDestroyed() {
			ui.WebView(b.webview).Key("rp-br-wv-"+tab.ID).Style(
				s.Grow(1),
				s.Width(s.Fill),
				s.MinHeight(0),
			)
			return
		}

		// Headless fallback view (used when App.Win == nil in tests).
		ui.Column().Key("rp-br-headless-"+tab.ID).Style(
			s.Grow(1),
			s.Width(s.Fill),
			s.Padding(20),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Gap(8),
		).Children(func() {
			ui.Icon(icons.globe).Style(s.FontSize(22), s.TextColor(pal.TextMuted))
			ui.Text(b.URL).Style(
				s.Font(pal.EffectiveMonoFont()),
				s.FontSize(12),
				s.TextColor(pal.Text),
			)
			ui.Text(a.t("rightPanel.browserHeadlessHint")).Style(
				s.FontSize(11),
				s.TextColor(pal.TextMuted),
			)
		})
	})
}

func (a *App) renderRightBrowserQuickStart(pal components.Palette, tab *RightPanelTab) {
	shortcuts := []struct {
		label string
		url   string
	}{
		{"localhost:3000", "http://localhost:3000"},
		{"localhost:5173", "http://localhost:5173"},
		{"127.0.0.1:8421", "http://127.0.0.1:8421"},
		{"localhost:8080", "http://localhost:8080"},
	}

	ui.Column().Key("rp-br-start-"+tab.ID).Style(
		s.Grow(1),
		s.Width(s.Fill),
		s.Padding(24, 20),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(12),
	).Children(func() {
		ui.Icon(icons.globe).Style(s.FontSize(24), s.TextColor(pal.TextMuted))
		ui.Text(a.t("rightPanel.browserEmptyTitle")).Style(
			s.FontSize(14),
			s.FontWeight(components.WeightMedium),
			s.TextColor(pal.Text),
		)
		ui.Text(a.t("rightPanel.browserEmptySubtitle")).Style(
			s.FontSize(12),
			s.TextColor(pal.TextMuted),
		)
		ui.Row().Style(s.Gap(6), s.Wrap(true), s.Justify(s.Center), s.Padding(4, 0, 0, 0)).Children(func() {
			for _, sc := range shortcuts {
				target := sc.url
				lbl := sc.label
				btn := ui.ButtonBase().Key("rp-br-quick-"+lbl).Label(lbl).Style(
					s.Padding(5, 10),
					s.Radius(7),
					s.Background(pal.SurfaceMuted),
					s.BorderWidth(1),
					s.BorderColor(pal.BorderSubtle),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.HoverTransition,
				).OnClick(func() {
					a.navigateBrowserTab(tab, target)
				})
				btn.Children(func() {
					ui.Text(lbl).Style(
						s.Font(pal.EffectiveMonoFont()),
						s.FontSize(11),
						s.TextColor(pal.TextSecondary),
						s.SingleLine(true),
					)
				})
			}
		})
	})
}

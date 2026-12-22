package mycodeui

import (
	"encoding/base64"
	"fmt"
	"image/color"
	"math"
	"strings"
	"sync"
	"time"

	"mycode/internal/components"
	"mycode/internal/diagram"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const (
	maxDiagramCacheEntries = 256
	maxDiagramCacheBytes   = 16 << 20
)

type diagramCacheKey struct {
	kind   string
	dark   bool
	sizePx int
	src    string
}

type diagramCacheEntry struct {
	svg     *ui.SVG
	bmp     *ui.Bitmap
	svgText string
	w, h    float32
	depth   float32
	failed  bool
}

type cachedDiagram struct {
	entry *diagramCacheEntry
	used  uint64
	size  int64
}

type diagramCacheStore struct {
	mu      sync.Mutex
	entries map[diagramCacheKey]*cachedDiagram
	tick    uint64
	bytes   int64
}

func (c *diagramCacheStore) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = nil
	c.bytes, c.tick = 0, 0
}

func (c *diagramCacheStore) lookupLocked(key diagramCacheKey) *diagramCacheEntry {
	if item := c.entries[key]; item != nil {
		c.tick++
		item.used = c.tick
		return item.entry
	}
	return nil
}

func (c *diagramCacheStore) getOrBuild(key diagramCacheKey, build func() *diagramCacheEntry) *diagramCacheEntry {
	c.mu.Lock()
	existing := c.lookupLocked(key)
	c.mu.Unlock()
	if existing != nil {
		return existing
	}
	entry := build()
	if entry == nil { // Never cache an unavailable or canceled preview.
		return nil
	}
	// Budget the source, generated SVG text and RGBA bitmap payload. Opaque
	// native paths and Go object overhead are also bounded by the entry cap.
	size := int64(len(key.src) + len(entry.svgText))
	if entry.bmp != nil {
		w, h := entry.bmp.Size()
		size += int64(w) * int64(h) * 4
	}
	if size > maxDiagramCacheBytes {
		return entry
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if existing := c.lookupLocked(key); existing != nil {
		return existing
	}
	if c.entries == nil {
		c.entries = make(map[diagramCacheKey]*cachedDiagram, 32)
	}
	for len(c.entries) >= maxDiagramCacheEntries || c.bytes+size > maxDiagramCacheBytes {
		var oldest diagramCacheKey
		age := c.tick
		for k, item := range c.entries {
			if item.used <= age {
				oldest, age = k, item.used
			}
		}
		c.bytes -= c.entries[oldest].size
		delete(c.entries, oldest)
	}
	// The parser can return a substring of the entire reply.
	key.src = strings.Clone(key.src)
	c.tick++
	c.entries[key] = &cachedDiagram{entry: entry, used: c.tick, size: size}
	c.bytes += size
	return entry
}

func colorToHex(c s.Color) string {
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

func (a *App) isDarkThemeActive() bool {
	mode := a.ThemeMode
	if a.sig.themeMode != nil {
		mode = a.sig.themeMode.Get()
	}
	switch mode {
	case 1:
		return false
	case 2:
		return true
	default:
		if c := ui.Current(); c != nil && c.Theme() != nil {
			return c.Theme().Dark
		}
		return false
	}
}

func (a *App) diagramTheme(dark bool) diagram.Theme {
	pal := components.NewPalette(dark)
	th := diagram.DefaultTheme(dark)
	th.Background = colorToHex(pal.Surface)
	th.Surface = colorToHex(pal.Background)
	th.SurfaceMuted = colorToHex(pal.SurfaceMuted)
	th.Border = colorToHex(pal.Border)
	th.BorderStrong = colorToHex(pal.BorderStrong)
	th.Text = colorToHex(pal.Text)
	th.TextSecondary = colorToHex(pal.TextSecondary)
	th.TextMuted = colorToHex(pal.TextMuted)
	th.Accent = colorToHex(pal.Link)
	th.FontSans = a.EffectiveUIFont()
	th.FontMono = a.EffectiveMonoFont()
	return th
}

func svgDataURI(svgText string) string {
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svgText))
}

func (a *App) openSVGDiagramLightbox(svgText string) {
	if strings.TrimSpace(svgText) == "" {
		return
	}
	uri := svgDataURI(svgText)
	a.openImageLightboxWithList([]string{uri}, uri)
	a.markOverlays()
}

func (a *App) installMarkdownDiagramHooks(opts *markdown.Options) {
	// Enable single-dollar inline math ($x^2$) alongside GFM, footnotes, and
	// display math ($$...$$); ExtDollarMath already guards against currency
	// amounts like "$100 to $200".
	if opts.Extensions == 0 {
		opts.Extensions = parser.Default | parser.ExtDollarMath
	}
	if opts.Code == nil {
		opts.Code = map[string]func(b *markdown.CodeBlockView){
			"mermaid":  a.renderMermaidCodeBlock,
			"svg":      a.renderSVGCodeBlock,
			"dot":      a.renderDOTCodeBlock,
			"graphviz": a.renderDOTCodeBlock,
		}
	}
	if opts.CodeBlock == nil {
		opts.CodeBlock = a.renderCustomCodeBlock
	}
	if opts.HTML == nil {
		opts.HTML = a.renderMarkdownHTMLBlock
	}
	if opts.Math == nil {
		opts.Math = a.renderMarkdownMathBlock
	}
	if opts.InlineMath == nil {
		opts.InlineMath = a.renderMarkdownInlineMath
	}
}

// renderMarkdownBlock dispatches custom block rendering for image-only
// paragraphs (preserving MyCode's mtime-validated local image cache and Lightbox)
// and standalone raw <svg>...</svg> paragraphs (which CommonMark classifies as
// Paragraph rather than HTMLBlock because <svg> is not a Type-6 HTML block tag).
func (a *App) renderMarkdownBlock(d *parser.Document, i int) bool {
	if a.renderMarkdownImageBlock(d, i) {
		return true
	}
	if a.renderMarkdownAgentErrorBlock(d, i) {
		return true
	}
	b := d.Block(i)
	if b.Kind != parser.Paragraph || b.Open {
		return false
	}
	raw := strings.TrimSpace(d.Lines(i))
	lower := strings.ToLower(raw)
	if !strings.HasPrefix(lower, "<svg") || !strings.HasSuffix(lower, "</svg>") {
		return false
	}
	if _, ok := diagram.NormalizeSVG(raw); !ok {
		return false
	}
	a.renderMarkdownHTMLBlock(raw)
	return true
}

func (a *App) renderMermaidCodeBlock(b *markdown.CodeBlockView) {
	a.renderDiagramCodeBlock(b, "mermaid", func(code string, th diagram.Theme) (string, float32, float32, bool) {
		return diagram.RenderMermaid(code, th)
	})
}

func (a *App) renderSVGCodeBlock(b *markdown.CodeBlockView) {
	a.renderDiagramCodeBlock(b, "svg", func(code string, _ diagram.Theme) (string, float32, float32, bool) {
		norm, ok := diagram.NormalizeSVG(code)
		if !ok {
			return "", 0, 0, false
		}
		return norm, 0, 0, true
	})
}

func (a *App) renderDOTCodeBlock(b *markdown.CodeBlockView) {
	a.renderDiagramCodeBlock(b, "graphviz", func(code string, th diagram.Theme) (string, float32, float32, bool) {
		return diagram.RenderDOT(code, th)
	})
}

func (a *App) renderCustomCodeBlock(b *markdown.CodeBlockView) {
	switch strings.ToLower(strings.TrimSpace(b.Language)) {
	case "html", "htm":
		ui.Column().Style(s.AlignSelf(s.Stretch)).Children(func() {
			markdown.DefaultCodeBlock(b)
			ui.Dynamic(func() {
				if !b.Open() && strings.TrimSpace(b.Code()) != "" {
					pal := components.AdaptivePalette()
					components.GhostButton(pal, a.t("diff.preview"), icons.globe, pal.Link, false).OnClick(func() { a.openHTMLCode(b.Code()) })
				}
			})
		})
	case "mermaid":
		a.renderMermaidCodeBlock(b)
		return
	case "svg":
		a.renderSVGCodeBlock(b)
		return
	case "dot", "graphviz":
		a.renderDOTCodeBlock(b)
		return
	case "", "text", "txt", "plaintext", "ascii", "diagram":
		a.renderASCIIDiagramCodeBlock(b)
		return
	default:
		markdown.DefaultCodeBlock(b)
	}
}

func (a *App) renderASCIIDiagramCodeBlock(b *markdown.CodeBlockView) {
	showCode := ui.NewSignal(false)
	ui.Column().Style(s.AlignSelf(s.Stretch)).Children(func() {
		ui.Dynamic(func() {
			open := b.Open()
			code := b.Code()
			if open || !diagram.LooksLikeASCIIDiagram(code) {
				markdown.DefaultCodeBlock(b)
				return
			}
			dark := a.isDarkThemeActive()
			entry := a.cachedDiagramSVG("ascii", dark, code, func(th diagram.Theme) (string, float32, float32, bool) {
				return diagram.RenderASCII(code, th)
			})
			if entry == nil || entry.failed || entry.svg == nil {
				markdown.DefaultCodeBlock(b)
				return
			}
			label := b.Language
			if strings.TrimSpace(label) == "" {
				label = "diagram"
			}
			a.renderDiagramCard(label, entry, showCode, b, "")
		})
	})
}

func (a *App) renderDiagramCodeBlock(
	b *markdown.CodeBlockView,
	kind string,
	renderFn func(code string, th diagram.Theme) (string, float32, float32, bool),
) {
	showCode := ui.NewSignal(false)
	ui.Column().Style(s.AlignSelf(s.Stretch)).Children(func() {
		ui.Dynamic(func() {
			open := b.Open()
			code := b.Code()
			if open {
				markdown.DefaultCodeBlock(b)
				return
			}
			dark := a.isDarkThemeActive()
			entry := a.cachedDiagramSVG(kind, dark, code, func(th diagram.Theme) (string, float32, float32, bool) {
				return renderFn(code, th)
			})
			if entry == nil || entry.failed || entry.svg == nil {
				markdown.DefaultCodeBlock(b)
				return
			}
			a.renderDiagramCard(kind, entry, showCode, b, "")
		})
	})
}

func (a *App) cachedDiagramSVG(
	kind string,
	dark bool,
	src string,
	buildSVG func(th diagram.Theme) (string, float32, float32, bool),
) *diagramCacheEntry {
	key := diagramCacheKey{kind: kind, dark: dark, src: src}
	return a.diagramCache.getOrBuild(key, func() *diagramCacheEntry {
		th := a.diagramTheme(dark)
		svgText, w, h, ok := buildSVG(th)
		if !ok || strings.TrimSpace(svgText) == "" {
			return &diagramCacheEntry{failed: true}
		}
		parsed, err := ui.ParseSVG([]byte(svgText))
		if err != nil {
			return &diagramCacheEntry{failed: true}
		}
		sw, sh := parsed.Size()
		if sw <= 0 || sh <= 0 {
			return &diagramCacheEntry{failed: true}
		}
		if w <= 0 {
			w = sw
		}
		if h <= 0 {
			h = sh
		}
		return &diagramCacheEntry{
			svg:     parsed,
			svgText: svgText,
			w:       w,
			h:       h,
		}
	})
}

func (a *App) renderDiagramCard(
	badge string,
	entry *diagramCacheEntry,
	showCode *ui.Signal[bool],
	codeView *markdown.CodeBlockView,
	rawSource string,
) {
	pal := components.AdaptivePalette()
	if a.sig.locale != nil {
		_ = a.sig.locale.Get()
	}
	copied := ui.NewSignal(false)
	var cancelCopy func()
	ui.OnCleanup(func() {
		if cancelCopy != nil {
			cancelCopy()
		}
	})

	isCode := showCode.Get()
	box := ui.Column().Key("diag-card").
		Style(
			s.Background(pal.Surface),
			s.BorderWidth(1),
			s.BorderColor(pal.Border),
			s.Radius(components.RadiusControl),
			s.Overflow(s.Clip),
			s.AlignSelf(s.Stretch),
		).
		Role(ui.RoleGroup).
		Label(badge)

	box.Children(func() {
		// Header toolbar: badge left; Diagram/Code toggle, Expand, and Copy right.
		ui.Row().Key("diag-header").
			Style(
				s.Align(s.Center),
				s.Padding(6, 10, 6, 12),
				s.Gap(6),
				s.Background(pal.SurfaceMuted),
			).
			Children(func() {
				ui.Text(badge).
					Style(
						s.Font(a.EffectiveMonoFont()),
						s.FontSize(11),
						s.TextColor(pal.TextMuted),
					).
					Unselectable()
				ui.Spacer()

				// Toggle between Diagram preview and raw Code.
				toggleLabel := a.t("diagram.code")
				if isCode {
					toggleLabel = a.t("diagram.preview")
				}
				toggleBtn := ui.Row().Key("diag-toggle").
					Style(
						s.Align(s.Center),
						s.Padding(3, 8),
						s.Radius(6),
						s.Cursor(s.CursorPointer),
						s.TextColor(pal.TextSecondary),
						s.FontSize(11),
						s.FontWeight(components.WeightMedium),
						s.Hover(s.Background(pal.SurfaceHover), s.TextColor(pal.Text)),
					).
					Role(ui.RoleButton).
					Label(toggleLabel).
					Focusable()
				toggleBtn.OnClick(func() {
					showCode.Set(!showCode.Peek())
				})
				toggleBtn.Children(func() {
					ui.Text(toggleLabel).Unselectable()
				})

				// Expand to Lightbox when in diagram preview mode.
				if !isCode && entry.svgText != "" {
					expandLabel := a.t("diagram.expand")
					svgText := entry.svgText
					expandBtn := ui.Row().Key("diag-expand").
						Style(
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Width(24),
							s.Height(24),
							s.Radius(6),
							s.Cursor(s.CursorPointer),
							s.TextColor(pal.TextSecondary),
							s.Hover(s.Background(pal.SurfaceHover), s.TextColor(pal.Text)),
						).
						Role(ui.RoleButton).
						Label(expandLabel).
						Tooltip(expandLabel).
						Focusable()
					expandBtn.OnClick(func() {
						a.openSVGDiagramLightbox(svgText)
					})
					expandBtn.Children(func() {
						ui.Icon(icons.external).Style(s.Width(13), s.Height(13))
					})
				}

				if codeView != nil {
					codeView.CopyButton()
				} else if rawSource != "" {
					srcCopy := rawSource
					copyLabel := a.t("diagram.copy")
					copiedLabel := a.t("diagram.copied")
					c := ui.Current()
					copyBtn := ui.Row().Key("diag-copy").
						Style(
							s.Align(s.Center),
							s.Padding(3, 7),
							s.Radius(6),
							s.Gap(4),
							s.Cursor(s.CursorPointer),
							s.TextColor(pal.TextSecondary),
							s.FontSize(11),
							s.Hover(s.Background(pal.SurfaceHover), s.TextColor(pal.Text)),
						).
						Role(ui.RoleButton).
						Label(copyLabel).
						Focusable()
					copyBtn.OnClick(func() {
						a.writeClipboardText(srcCopy)
						copied.Set(true)
						if cancelCopy != nil {
							cancelCopy()
						}
						if c != nil {
							cancelCopy = c.After(2*time.Second, func() { copied.Set(false) })
						}
					})
					copyBtn.Children(func() {
						ui.Dynamic(func() {
							if copied.Get() {
								ui.Icon(icons.check).Style(s.Width(12), s.Height(12))
								ui.Text(copiedLabel).Unselectable()
							} else {
								ui.Icon(icons.copyIcon).Style(s.Width(12), s.Height(12))
								ui.Text(copyLabel).Unselectable()
							}
						})
					})
				}
			})
		components.Divider(pal)

		// Body: rendered SVG or raw source view.
		if isCode {
			if codeView != nil {
				codeView.Body()
			} else {
				ui.Column().Key("diag-raw-code").
					Style(
						s.Padding(12, 14),
						s.Overflow(s.ScrollX),
					).
					Children(func() {
						ui.Text(rawSource).
							Style(
								s.Font(a.EffectiveMonoFont()),
								s.FontSize(12),
								s.TextColor(pal.TextSecondary),
								s.NoWrap(true),
							).
							Selectable()
					})
			}
			return
		}

		imgSrc := ui.ImageSource(entry.svg)
		svgText := entry.svgText
		imgAttrs := []s.Attr{
			s.MaxWidth(s.Percent(100)),
			s.Radius(6),
			s.Cursor(s.CursorPointer),
		}
		if entry.w > 0 && entry.h > 0 {
			imgAttrs = append(imgAttrs, s.Height(s.Auto), s.AspectRatio(entry.w/entry.h))
		}
		ui.Column().Key("diag-preview").
			Style(
				s.Padding(12, 14),
				s.Align(s.Center),
				s.AlignSelf(s.Stretch),
			).
			Children(func() {
				img := ui.Image(func() ui.ImageSource { return imgSrc }).Key("diag-img").
					Label(badge).
					Style(imgAttrs...)
				img.OnClick(func() {
					a.openSVGDiagramLightbox(svgText)
				})
			})
	})
}

// --- HTML Blocks (<svg>, <details>, <table>) ---

func (a *App) renderMarkdownHTMLBlock(rawHTML string) {
	// 1. Inline <svg>...</svg>
	if norm, ok := diagram.NormalizeSVG(rawHTML); ok {
		showCode := ui.NewSignal(false)
		ui.Column().Style(s.AlignSelf(s.Stretch)).Children(func() {
			ui.Dynamic(func() {
				dark := a.isDarkThemeActive()
				entry := a.cachedDiagramSVG("html-svg", dark, norm, func(_ diagram.Theme) (string, float32, float32, bool) {
					return norm, 0, 0, true
				})
				if entry == nil || entry.failed || entry.svg == nil {
					a.renderHTMLFallbackText(rawHTML)
					return
				}
				a.renderDiagramCard("svg", entry, showCode, nil, rawHTML)
			})
		})
		return
	}

	// 2. Interactive <details><summary>...</summary>...</details>
	if det, ok := diagram.ParseHTMLDetails(rawHTML); ok {
		expanded := ui.NewSignal(det.DefaultOpen)
		pal := components.AdaptivePalette()
		summary := det.Summary
		if summary == "" || summary == "Details" {
			summary = a.t("diagram.details")
		}
		ui.Column().Key("html-details").
			Style(
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Radius(components.RadiusControl),
				s.Overflow(s.Clip),
				s.AlignSelf(s.Stretch),
			).
			Children(func() {
				hdr := ui.Row().Key("html-details-toggle").
					Style(
						s.Align(s.Center),
						s.Gap(8),
						s.Padding(9, 12),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.SurfaceHover)),
					).
					Role(ui.RoleButton).
					Label(summary).
					Focusable()
				hdr.OnClick(func() {
					expanded.Set(!expanded.Peek())
				})
				hdr.Children(func() {
					ui.Dynamic(func() {
						ic := icons.chevronR
						if expanded.Get() {
							ic = icons.chevronD
						}
						ui.Icon(ic).Style(s.Width(13), s.Height(13), s.TextColor(pal.TextMuted))
					})
					ui.Text(summary).
						Style(
							s.FontSize(13),
							s.FontWeight(components.WeightMedium),
							s.TextColor(pal.Text),
						).
						Unselectable()
				})

				ui.Show(expanded, func() {
					if strings.TrimSpace(det.Body) == "" {
						return
					}
					// Build a fresh Options struct instead of value-copying a.MarkdownOpts
					// because markdown.Options embeds a non-copyable sync.Map image cache.
					nestedOpts := &markdown.Options{
						Theme:          a.MarkdownOpts.Theme,
						Extensions:     a.MarkdownOpts.Extensions,
						OnLink:         a.MarkdownOpts.OnLink,
						LinkMenu:       a.MarkdownOpts.LinkMenu,
						Preview:        a.MarkdownOpts.Preview,
						LinkIcon:       a.MarkdownOpts.LinkIcon,
						Resolve:        a.MarkdownOpts.Resolve,
						CodeLink:       a.MarkdownOpts.CodeLink,
						LoadImage:      a.MarkdownOpts.LoadImage,
						Block:          a.MarkdownOpts.Block,
						Code:           a.MarkdownOpts.Code,
						CodeBlock:      a.MarkdownOpts.CodeBlock,
						HTML:           a.MarkdownOpts.HTML,
						Math:           a.MarkdownOpts.Math,
						InlineMath:     a.MarkdownOpts.InlineMath,
						ShareSelection: true,
					}
					components.Divider(pal)
					ui.Column().Key("html-details-body").
						Style(s.Padding(10, 14, 12, 14)).
						Children(func() {
							markdown.View(det.Body, nestedOpts)
						})
				}, nil)
			})
		return
	}

	// 3. HTML <table>...</table>
	if tbl, ok := diagram.ParseHTMLTable(rawHTML); ok {
		a.renderHTMLTable(tbl)
		return
	}

	a.renderHTMLFallbackText(rawHTML)
}

func (a *App) renderHTMLTable(tbl diagram.HTMLTable) {
	pal := components.AdaptivePalette()
	cols := len(tbl.Headers)
	for _, r := range tbl.Rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	if cols == 0 {
		return
	}

	ui.Column().Key("html-table-scroll").
		Style(s.Overflow(s.ScrollX), s.AlignSelf(s.Stretch)).
		Children(func() {
			ui.Column().Key("html-table").
				Style(
					s.Background(pal.Surface),
					s.BorderWidth(1),
					s.BorderColor(pal.Border),
					s.Radius(8),
					s.Overflow(s.Clip),
					s.AlignSelf(s.Stretch),
				).
				Children(func() {
					if len(tbl.Headers) > 0 {
						ui.Row().Key("html-table-hdr").
							Style(
								s.Background(pal.SurfaceMuted),
								s.Align(s.Stretch),
							).
							Children(func() {
								for ci := 0; ci < cols; ci++ {
									if ci > 0 {
										ui.Box().Key(fmt.Sprintf("th-sep-%d", ci)).Style(s.Width(1), s.Background(pal.BorderSubtle))
									}
									cellText := ""
									if ci < len(tbl.Headers) {
										cellText = tbl.Headers[ci]
									}
									ui.Column().Key(fmt.Sprintf("th-%d", ci)).Style(
										s.Grow(1),
										s.MinWidth(80),
										s.Padding(7, 10),
									).Children(func() {
										ui.Text(cellText).Style(
											s.FontSize(12.5),
											s.FontWeight(components.WeightMedium),
											s.TextColor(pal.Text),
										).Selectable()
									})
								}
							})
						ui.Box().Key("html-table-hdr-rule").Style(s.Width(s.Fill), s.Height(1), s.Background(pal.Border))
					}
					for ri, row := range tbl.Rows {
						if ri > 0 {
							ui.Box().Key(fmt.Sprintf("tr-rule-%d", ri)).Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle))
						}
						ui.Row().Key(fmt.Sprintf("tr-%d", ri)).Style(s.Align(s.Stretch)).Children(func() {
							for ci := 0; ci < cols; ci++ {
								if ci > 0 {
									ui.Box().Key(fmt.Sprintf("td-sep-%d-%d", ri, ci)).Style(s.Width(1), s.Background(pal.BorderSubtle))
								}
								cellText := ""
								if ci < len(row) {
									cellText = row[ci]
								}
								ui.Column().Key(fmt.Sprintf("td-%d-%d", ri, ci)).Style(
									s.Grow(1),
									s.MinWidth(80),
									s.Padding(7, 10),
								).Children(func() {
									ui.Text(cellText).Style(
										s.FontSize(12.5),
										s.TextColor(pal.TextSecondary),
									).Selectable()
								})
							}
						})
					}
				})
		})
}

func (a *App) renderHTMLFallbackText(rawHTML string) {
	pal := components.AdaptivePalette()
	ui.Text(rawHTML).
		Style(
			s.Font(a.EffectiveMonoFont()),
			s.FontSize(12),
			s.TextColor(pal.TextMuted),
		).
		Selectable()
}

// --- LaTeX Math (Display & Inline) ---

func (a *App) renderMarkdownMathBlock(tex string) {
	dark := a.isDarkThemeActive()
	pal := components.NewPalette(dark)
	ink := colorToHex(pal.Text)

	key := diagramCacheKey{kind: "math-display", dark: dark, sizePx: 15, src: tex}
	entry := a.diagramCache.getOrBuild(key, func() *diagramCacheEntry {
		svgText, w, above, below, ok := diagram.RenderMathSVG(tex, 15.5, true, ink, "")
		if !ok {
			return &diagramCacheEntry{failed: true}
		}
		parsed, err := ui.ParseSVG([]byte(svgText))
		if err != nil {
			return &diagramCacheEntry{failed: true}
		}
		return &diagramCacheEntry{
			svg:     parsed,
			svgText: svgText,
			w:       w,
			h:       above + below,
			depth:   below,
		}
	})

	if entry == nil || entry.failed || entry.svg == nil {
		ap := components.AdaptivePalette()
		ui.Column().Style(s.Overflow(s.ScrollX), s.Align(s.Center)).Children(func() {
			ui.Text(tex).Style(
				s.Font(a.EffectiveMonoFont()),
				s.FontSize(12.5),
				s.TextColor(ap.TextMuted),
				s.NoWrap(true),
			).Selectable()
		})
		return
	}

	imgSrc := ui.ImageSource(entry.svg)
	attrs := []s.Attr{s.MaxWidth(s.Percent(100))}
	if entry.w > 0 && entry.h > 0 {
		attrs = append(attrs, s.Height(s.Auto), s.AspectRatio(entry.w/entry.h))
	}
	ui.Column().Key("math-block").
		Style(
			s.Overflow(s.ScrollX),
			s.Align(s.Center),
			s.Padding(6, 8),
			s.AlignSelf(s.Stretch),
		).
		Children(func() {
			ui.Image(func() ui.ImageSource { return imgSrc }).Key("math-img").
				Label(tex).
				Style(attrs...)
		})
}

func (a *App) renderMarkdownInlineMath(tex string, size float32) (markdown.InlineObject, bool) {
	if strings.TrimSpace(tex) == "" {
		return markdown.InlineObject{}, false
	}
	dark := a.isDarkThemeActive()
	sizePx := int(math.Round(float64(size) * 10))
	if sizePx <= 0 {
		sizePx = 135
	}
	key := diagramCacheKey{kind: "math-inline", dark: dark, sizePx: sizePx, src: tex}
	entry := a.diagramCache.getOrBuild(key, func() *diagramCacheEntry {
		pal := components.NewPalette(dark)
		ink := colorToHex(pal.Text)
		svgText, w, above, below, ok := diagram.RenderMathSVG(tex, float64(size)*1.02, false, ink, "")
		if !ok {
			return &diagramCacheEntry{failed: true}
		}
		parsed, err := ui.ParseSVG([]byte(svgText))
		if err != nil {
			return &diagramCacheEntry{failed: true}
		}
		// Pre-rasterize SVG text to a 2x bitmap here rather than calling p.Icon
		// inside InlineObject.Draw: Draw runs while mygo's text.System holds its
		// mutex during rich-text painting, so rasterizing an SVG containing
		// <text> inside Draw would re-enter text.System.Shape and deadlock.
		const scale = 2.0
		pw := max(1, int(math.Ceil(float64(w)*scale)))
		ph := max(1, int(math.Ceil(float64(above+below)*scale)))
		inkRGBA := color.NRGBA{R: pal.Text.R, G: pal.Text.G, B: pal.Text.B, A: 255}
		bmp := ui.NewBitmap(parsed.Image(pw, ph, inkRGBA))
		return &diagramCacheEntry{
			svg:   parsed,
			bmp:   bmp,
			w:     w,
			h:     above,
			depth: below,
		}
	})
	if entry == nil || entry.failed || entry.bmp == nil {
		return markdown.InlineObject{}, false
	}

	bmp := entry.bmp
	totalH := entry.h + entry.depth
	return markdown.InlineObject{
		Width:  entry.w,
		Height: entry.h,
		Depth:  entry.depth,
		Draw: func(p *ui.Painter, r ui.Rect) {
			p.Image(bmp, ui.Rect{X: r.X, Y: r.Y, W: entry.w, H: totalH}, ui.Contain)
		},
	}, true
}

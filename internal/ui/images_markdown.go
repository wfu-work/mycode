package mycodeui

import (
	"fmt"
	"path/filepath"
	"strings"

	"mycode/internal/components"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

type markdownImageItem struct {
	dest      string
	alt       string
	title     string
	linkDest  string
	linkTitle string
	pending   bool
}

type markdownParagraphSegment struct {
	markdown string
	images   []markdownImageItem
}

func isMarkdownLineBreakHTML(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	if !strings.HasPrefix(s, "<br") || !strings.HasSuffix(s, ">") {
		return false
	}
	inner := strings.TrimSpace(s[3 : len(s)-1])
	return inner == "" || inner == "/"
}

func isMarkdownSeparatorInline(n *parser.Inline) bool {
	switch n.Kind {
	case parser.SoftBreak, parser.LineBreak:
		return true
	case parser.Text:
		return strings.TrimSpace(n.Text) == ""
	case parser.HTML:
		return isMarkdownLineBreakHTML(n.Text)
	default:
		return false
	}
}

// extractInlineImageItems unwraps an inline range [from, to) when it consists
// solely of Image inlines (optionally wrapped in Link, Emphasis, Strong, or
// Strikethrough, separated only by whitespace/breaks).
func extractInlineImageItems(in []parser.Inline, from, to int, linkDest, linkTitle string, linkPending bool) ([]markdownImageItem, bool) {
	var items []markdownImageItem
	for k := from; k < to; k = in[k].Next {
		n := &in[k]
		switch {
		case n.Kind == parser.Image:
			items = append(items, markdownImageItem{
				dest:      n.Dest,
				alt:       parser.PlainText(in[k+1 : n.Next]),
				title:     n.Title,
				linkDest:  linkDest,
				linkTitle: linkTitle,
				pending:   linkPending || n.Pending,
			})
		case n.Kind == parser.Link:
			sub, ok := extractInlineImageItems(in, k+1, n.Next, n.Dest, n.Title, linkPending || n.Pending)
			if !ok {
				return nil, false
			}
			items = append(items, sub...)
		case n.Kind == parser.Emphasis || n.Kind == parser.Strong || n.Kind == parser.Strikethrough:
			sub, ok := extractInlineImageItems(in, k+1, n.Next, linkDest, linkTitle, linkPending)
			if !ok {
				return nil, false
			}
			items = append(items, sub...)
		case isMarkdownSeparatorInline(n):
		default:
			return nil, false
		}
	}
	return items, len(items) > 0
}

func paragraphLineRawEnd(src, line string, lineStart int) int {
	for pad := 0; pad <= 3 && pad <= len(line); pad++ {
		rawLen := len(line) - pad
		if lineStart+rawLen <= len(src) && src[lineStart:lineStart+rawLen] == line[pad:] {
			return lineStart + rawLen
		}
	}
	return min(lineStart+len(line), len(src))
}

func isAllSameOrSpace(s string, ch byte) bool {
	count := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ch:
			count++
		case ' ', '\t':
		default:
			return false
		}
	}
	return count >= 3
}

func isSetextUnderline(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return false
	}
	ch := trimmed[0]
	if ch != '=' && ch != '-' {
		return false
	}
	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return false
		}
	}
	return true
}

// escapeLeadingParagraphBlockSyntax keeps sliced paragraph text parsed as a
// plain paragraph when re-rendered in a nested markdown.View (e.g. text after
// an inline image starting with "- caption", "1. note", "> text", or "# foo").
func escapeLeadingParagraphBlockSyntax(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	first := lines[0]
	switch {
	case strings.HasPrefix(first, ">"):
		lines[0] = `\` + first
	case strings.HasPrefix(first, "#"):
		hashes := 0
		for hashes < len(first) && first[hashes] == '#' {
			hashes++
		}
		if hashes <= 6 && (hashes == len(first) || first[hashes] == ' ' || first[hashes] == '\t') {
			lines[0] = `\` + first
		}
	case strings.HasPrefix(first, "-"), strings.HasPrefix(first, "+"), strings.HasPrefix(first, "*"):
		if len(first) == 1 || first[1] == ' ' || first[1] == '\t' || isAllSameOrSpace(first, first[0]) {
			lines[0] = `\` + first
		}
	case isAllSameOrSpace(first, '_'):
		lines[0] = `\` + first
	case strings.HasPrefix(first, "~~~"):
		lines[0] = `\` + first
	case strings.HasPrefix(first, "```"):
		// Only escape a fence opener when it is not an inline code span closed on the same line.
		ticks := 0
		for ticks < len(first) && first[ticks] == '`' {
			ticks++
		}
		if !strings.Contains(first[ticks:], strings.Repeat("`", ticks)) {
			lines[0] = `\` + first
		}
	default:
		digits := 0
		for digits < len(first) && digits < 9 && first[digits] >= '0' && first[digits] <= '9' {
			digits++
		}
		if digits > 0 && digits < len(first) && (first[digits] == '.' || first[digits] == ')') &&
			(digits+1 == len(first) || first[digits+1] == ' ' || first[digits+1] == '\t') {
			lines[0] = first[:digits] + `\` + first[digits:]
		}
	}
	for idx := 1; idx < len(lines); idx++ {
		if isSetextUnderline(lines[idx]) {
			lines[idx] = `\` + lines[idx]
		}
	}
	return strings.Join(lines, "\n")
}

// extractParagraphMarkdownRange slices source bytes [segStart, segEnd) across
// the logical content lines of paragraph blockIdx (which already have outer
// blockquote ">" and list indentation stripped by the parser).
func extractParagraphMarkdownRange(d *parser.Document, blockIdx, segStart, segEnd int) string {
	if segStart >= segEnd {
		return ""
	}
	src := d.Source()
	lineCount := d.LineCount(blockIdx)
	var lines []string
	for l := 0; l < lineCount; l++ {
		line, lineStart := d.Line(blockIdx, l)
		rawEnd := paragraphLineRawEnd(src, line, lineStart)
		a := max(lineStart, segStart)
		b := min(rawEnd, segEnd)
		if a >= b {
			continue
		}
		// Trim leading horizontal whitespace on each logical line so continuation
		// lines from deeply indented list items never become indented code blocks.
		piece := strings.TrimLeft(src[a:b], " \t")
		if piece == "" {
			continue
		}
		lines = append(lines, piece)
	}
	if len(lines) == 0 {
		return ""
	}
	// Preserve trailing two-space hard breaks on internal lines, but strip
	// stray trailing spaces on the final line of the segment.
	lines[len(lines)-1] = strings.TrimRight(lines[len(lines)-1], " \t")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return ""
	}
	return escapeLeadingParagraphBlockSyntax(lines)
}

// markdownParagraphSegments splits a Paragraph block into alternating text
// segments and image runs when it contains at least one inline image (including
// linked images like [![alt](img.png)](url)). Returns (_, false) when the
// paragraph contains no renderable images.
func markdownParagraphSegments(d *parser.Document, blockIdx int) ([]markdownParagraphSegment, bool) {
	in := d.Inlines(blockIdx)
	if len(in) == 0 {
		return nil, false
	}
	var (
		segs      []markdownParagraphSegment
		curImages []markdownImageItem
		hasText   bool
		textStart int
		textEnd   int
		hasImage  bool
	)
	flushText := func() {
		if !hasText {
			return
		}
		if md := extractParagraphMarkdownRange(d, blockIdx, textStart, textEnd); md != "" {
			segs = append(segs, markdownParagraphSegment{markdown: md})
		}
		hasText = false
	}
	flushImages := func() {
		if len(curImages) == 0 {
			return
		}
		segs = append(segs, markdownParagraphSegment{images: curImages})
		curImages = nil
	}

	for k := 0; k < len(in); k = in[k].Next {
		n := &in[k]
		if items, ok := extractInlineImageItems(in, k, n.Next, "", "", false); ok {
			flushText()
			curImages = append(curImages, items...)
			hasImage = true
			continue
		}
		if isMarkdownSeparatorInline(n) {
			continue
		}
		flushImages()
		if !hasText {
			textStart = n.Start
			hasText = true
		}
		textEnd = n.End
	}
	flushText()
	flushImages()
	if !hasImage {
		return nil, false
	}
	return segs, true
}

func (a *App) nestedParagraphMarkdownOptions(pane *ChatPane, th *Thread, base *markdown.Options, inQuote bool) *markdown.Options {
	if base == nil {
		base = &a.MarkdownOpts
	}
	opts := a.markdownLinkOptions(base, pane, th)
	opts.Block = nil
	opts.ShareSelection = true
	if inQuote && opts.Theme != nil {
		thCopy := *opts.Theme
		thCopy.Text = thCopy.QuoteText
		opts.Theme = &thCopy
	}
	return opts
}

// renderMarkdownImageBlock implements markdown.Options.Block for paragraphs
// containing images (both image-only paragraphs and mixed text/link + image
// paragraphs such as numbered list items without blank lines). mygo/ui/markdown
// only renders images for image-only paragraphs (falling back to muted "[alt]"
// text for mixed paragraphs) and caches LoadImage forever by raw URL string.
// Rendering paragraph images through MyCode's mtime/size-validated imageCache
// resolves relative paths against the message's own worktree, keeps mixed-list
// images visible inline, and opens MyCode's Lightbox on click.
func (a *App) renderMarkdownImageBlock(d *parser.Document, i int) bool {
	if d.Block(i).Kind != parser.Paragraph {
		return false
	}
	segs, hasImages := markdownParagraphSegments(d, i)
	if !hasImages {
		return false
	}

	// Keep the message's pane/thread/options, reading WorktreePath on each
	// refresh because repository discovery can repair a restored worktree after
	// the first frame.
	pane := a.renderingPane
	thread := a.currentRenderThread()
	baseOpts := a.renderingMDOpts
	if baseOpts == nil {
		baseOpts = &a.MarkdownOpts
	}

	phBg := style.RGBA(0, 0, 0, 0.06)
	phFg := style.RGBA(128, 128, 128, 1)
	if baseOpts.Theme != nil {
		phBg = baseOpts.Theme.CodeBackground
		phFg = baseOpts.Theme.Muted
	}

	// Fast path: image-only paragraph (no sibling text/links).
	if len(segs) == 1 && len(segs[0].images) > 0 {
		a.renderMarkdownImageRow(
			fmt.Sprintf("md-img-row-%d", i),
			fmt.Sprintf("md-img-%d", i),
			pane, thread, phBg, phFg, segs[0].images,
		)
		return true
	}

	inQuote := false
	for p := d.Block(i).Parent; p > 0; p = d.Block(p).Parent {
		if d.Block(p).Kind == parser.Quote && d.Block(p).Alert == parser.NoAlert {
			inQuote = true
			break
		}
	}

	ui.Column().Key(fmt.Sprintf("md-mixed-%d", i)).
		Style(style.Gap(6), style.AlignSelf(style.Stretch)).
		Children(func() {
			for segIdx, seg := range segs {
				if seg.markdown != "" {
					nestedOpts := a.nestedParagraphMarkdownOptions(pane, thread, baseOpts, inQuote)
					markdown.View(seg.markdown, nestedOpts).
						Key(fmt.Sprintf("md-mixed-txt-%d-%d", i, segIdx)).
						Style(style.FontWeight(components.WeightRegular))
					continue
				}
				if len(seg.images) > 0 {
					a.renderMarkdownImageRow(
						fmt.Sprintf("md-img-row-%d-%d", i, segIdx),
						fmt.Sprintf("md-img-%d-%d", i, segIdx),
						pane, thread, phBg, phFg, seg.images,
					)
				}
			}
		})
	return true
}

func (a *App) renderMarkdownImageRow(rowKey, itemKeyPrefix string, pane *ChatPane, thread *Thread, phBg, phFg style.Color, items []markdownImageItem) {
	row := ui.Row().Key(rowKey).Style(style.Wrap(true), style.Gap(6.5), style.AlignSelf(style.Stretch))
	row.Children(func() {
		ui.Dynamic(func() {
			if thread != nil {
				a.trackChat(&thread.turnRev)
			} else {
				_ = a.sig.chatRev.Get()
			}
			var worktree string
			if thread != nil {
				worktree = thread.WorktreePath
			}
			for k, item := range items {
				localPath := resolveLocalFilePath(item.dest, worktree)
				cleanedDest := cleanMarkdownDest(item.dest)
				lightboxTarget := localPath
				if lightboxTarget == "" {
					lightboxTarget = cleanedDest
				}

				var (
					src        ui.ImageSource
					natW, natH float32
				)
				if !item.pending {
					var entry *cachedImage
					if localPath != "" {
						entry = a.loadCachedImage(localPath)
					} else if cleanedDest != "" {
						entry = a.loadCachedRemoteImage(cleanedDest)
					}
					if entry != nil {
						trackRev(&entry.previewRev)
						entry.mu.Lock()
						src, natW, natH = entry.src, entry.w, entry.h
						entry.mu.Unlock()
					}
				}

				if src == nil || item.pending {
					label := item.alt
					if label == "" {
						if localPath != "" {
							label = filepath.Base(localPath)
						} else {
							label = "Image"
						}
					}
					ph := ui.Row().Key(fmt.Sprintf("%s-ph-%d", itemKeyPrefix, k)).
						Style(style.Padding(6.5, 10), style.Radius(4), style.Background(phBg)).
						Role(ui.RoleImage).
						Label(item.alt)
					ph.Children(func() {
						ui.Text(label).Style(style.TextColor(phFg), style.FontSize(12))
					})
					continue
				}

				imgSrc := src
				linkDest := cleanMarkdownDest(item.linkDest)
				clickable := linkDest != "" || lightboxTarget != ""
				imgAttrs := []style.Attr{style.Radius(8), style.MaxWidth(style.Percent(100))}
				if natW > 0 && natH > 0 {
					dispW, dispH := fitImageSize(natW, natH, 360, 240)
					imgAttrs = append(imgAttrs, style.Width(dispW), style.Height(dispH))
				}
				if clickable {
					imgAttrs = append(imgAttrs, style.Cursor(style.CursorPointer))
				}
				img := ui.Image(func() ui.ImageSource { return imgSrc }).Key(fmt.Sprintf("%s-%d", itemKeyPrefix, k)).
					Label(item.alt).
					Style(imgAttrs...)
				tip := item.title
				if tip == "" {
					tip = item.linkTitle
				}
				if tip != "" {
					img.Tooltip(tip)
				}
				if lightboxTarget != "" {
					img.PopoverMenu(a.imageMenu(lightboxTarget, func() { a.viewChatImage(thread, lightboxTarget) }, nil))
				}
				if linkDest != "" {
					dest := linkDest
					img.OnClick(func() {
						a.openMarkdownLinkFrom(pane, thread, dest)
					})
				} else if lightboxTarget != "" {
					img.OnClick(func() { a.viewChatImage(thread, lightboxTarget) })
				}
			}
		})
	})
}

// fitImageSize scales (natW, natH) to fit within (maxW, maxH) preserving aspect
// ratio without enlarging images smaller than the bounding box.
func fitImageSize(natW, natH, maxW, maxH float32) (float32, float32) {
	if natW <= 0 || natH <= 0 {
		return maxW, maxH
	}
	w, h := natW, natH
	if w > maxW {
		scale := maxW / w
		w *= scale
		h *= scale
	}
	if h > maxH {
		scale := maxH / h
		w *= scale
		h *= scale
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return w, h
}

func (a *App) renderToolImages(pal components.Palette, paths []string) {
	for index, path := range paths {
		idx := index
		p := path
		ui.Dynamic(func() {
			entry := a.loadCachedImage(p)
			trackRev(&entry.previewRev)
			entry.mu.Lock()
			src, w, h, done := entry.src, entry.w, entry.h, entry.done
			entry.mu.Unlock()
			label := a.t("pi.tool.image")
			if src == nil {
				if done {
					ui.Text(a.t("pi.tool.imageUnavailable")).Key(fmt.Sprintf("tool-image-%d", idx)).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
				}
				return
			}
			w, h = fitImageSize(w, h, 200, 140)
			view := func() { a.openImageLightboxWithList(paths, p); a.markOverlays() }
			ui.ButtonBase().Key(fmt.Sprintf("tool-image-%d", idx)).Label(label).
				Style(style.AlignSelf(style.Start), style.Cursor(style.CursorPointer), style.Radius(6), style.Overflow(style.Clip)).
				OnClick(view).PopoverMenu(a.imageMenu(p, view, nil)).Children(func() {
				ui.Image(func() ui.ImageSource { return src }).Style(style.Width(w), style.Height(h), style.MaxWidth(style.Percent(100)))
			})
		})
	}
}

type imageGalleryLayoutSpec struct {
	cardW      float32
	stageH     float32
	pad        float32
	showDims   bool
	maxCaption int
	collapseAt int
}

// messageGalleryLayout picks compact, proportional card dimensions by image count:
// single images stay restrained (<= 320x220), 2-3 images sit side-by-side in one row,
// and 4+ images pack 3-4 per row with uniform stage height and Fit framing (never cropping logos/UI).
func messageGalleryLayout(count int) imageGalleryLayoutSpec {
	switch {
	case count <= 1:
		return imageGalleryLayoutSpec{cardW: 320, stageH: 220, pad: 8, showDims: true, maxCaption: 30, collapseAt: 0}
	case count <= 3:
		return imageGalleryLayoutSpec{cardW: 196, stageH: 140, pad: 8, showDims: false, maxCaption: 18, collapseAt: 0}
	default:
		return imageGalleryLayoutSpec{cardW: 172, stageH: 126, pad: 7, showDims: false, maxCaption: 16, collapseAt: 8}
	}
}

func (a *App) renderMessageImageGallery(pal components.Palette, t *Thread, m *Message, displayText string) {
	if t == nil || m == nil || displayText == "" {
		return
	}
	paths := m.linkedLocalImages(displayText, t.WorktreePath)
	if len(paths) == 0 {
		return
	}
	spec := messageGalleryLayout(len(paths))
	expanded := a.expandedImageGalleries != nil && a.expandedImageGalleries[m.ID]
	visibleCount := len(paths)
	hiddenCount := 0
	if spec.collapseAt > 0 && len(paths) > spec.collapseAt && !expanded {
		visibleCount = spec.collapseAt - 1
		hiddenCount = len(paths) - visibleCount
	}

	ui.Column().Key("msg-imgs-wrap-"+m.ID).Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
		ui.Row().Key("msg-imgs-"+m.ID).Style(style.Width(style.Fill), style.Wrap(true), style.Gap(8), style.Align(style.Start)).Children(func() {
			for idx := 0; idx < visibleCount; idx++ {
				cardIdx := idx
				imgPath := paths[cardIdx]
				baseName := filepath.Base(imgPath)
				ui.Dynamic(func() {
					trackRev(&a.sig.localImageRev)
					entry := a.loadCachedImage(imgPath)
					trackRev(&entry.previewRev)
					entry.mu.Lock()
					src, natW, natH, done := entry.src, entry.w, entry.h, entry.done
					entry.mu.Unlock()

					tipText := baseName
					if natW > 0 && natH > 0 {
						tipText = fmt.Sprintf("%s (%.0f×%.0f)", baseName, natW, natH)
					}

					cardW := spec.cardW
					var dispW, dispH float32
					if src != nil {
						dispW, dispH = fitImageSize(natW, natH, spec.cardW-spec.pad*2, spec.stageH-spec.pad*2)
						if len(paths) == 1 {
							// Avoid excess side margins on square/portrait single images while preserving a clean caption bar.
							idealW := dispW + spec.pad*2
							if idealW < 188 {
								idealW = 188
							}
							if idealW < cardW {
								cardW = idealW
							}
						}
					}

					card := ui.Column().Key(fmt.Sprintf("msg-img-%s-%d", m.ID, cardIdx)).
						Style(
							style.Width(cardW),
							style.Radius(10),
							style.Background(pal.Surface),
							style.BorderWidth(1),
							style.BorderColor(pal.BorderSubtle),
							style.Overflow(style.Clip),
						)

					card.Children(func() {
						stageH := spec.stageH
						if len(paths) == 1 && src != nil && dispH > 0 {
							idealH := dispH + spec.pad*2
							if idealH < stageH {
								stageH = idealH
							}
						}

						if src != nil {
							imgSrc := src
							previewBtn := ui.ButtonBase().Key(fmt.Sprintf("msg-img-open-%s-%d", m.ID, cardIdx)).
								Label(baseName).
								Style(
									style.Width(style.Fill),
									style.Height(stageH),
									style.Background(pal.SurfaceMuted),
									style.Align(style.Center),
									style.Justify(style.Center),
									style.Cursor(style.CursorPointer),
								).
								Tooltip(tipText).
								OnClick(func() {
									a.openImageLightboxWithList(paths, imgPath)
									a.markOverlays()
								})

							previewBtn.PopoverMenu(a.imageMenu(imgPath, func() { a.openImageLightboxWithList(paths, imgPath); a.markOverlays() }, nil))
							previewBtn.Children(func() {
								ui.Image(func() ui.ImageSource { return imgSrc }).Style(style.Width(dispW), style.Height(dispH))
							})
						} else if !done {
							ui.Box().Style(
								style.Width(style.Fill),
								style.Height(stageH),
								style.Background(pal.SurfaceMuted),
								style.Align(style.Center),
								style.Justify(style.Center),
							).Children(func() {
								ui.Text(truncateRunes(baseName, spec.maxCaption)).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
							})
						}

						// Compact caption bar with filename, optional dimensions (single image), and external open button.
						barPadV := float32(5)
						if len(paths) == 1 {
							barPadV = 6.5
						}
						ui.Row().Key(fmt.Sprintf("msg-img-bar-%s-%d", m.ID, cardIdx)).
							Style(
								style.Width(style.Fill),
								style.Padding(barPadV, 8),
								style.Gap(6),
								style.Align(style.Center),
								style.Justify(style.SpaceBetween),
								style.BorderColor(pal.BorderSubtle),
								style.BorderWidth(1, 0, 0, 0),
							).
							Children(func() {
								labelBtn := ui.ButtonBase().Key(fmt.Sprintf("msg-img-cap-%s-%d", m.ID, cardIdx)).
									Label(baseName).
									Style(style.Grow(1), style.MinWidth(0), style.Cursor(style.CursorPointer)).
									Tooltip(tipText).
									OnClick(func() {
										a.openImageLightboxWithList(paths, imgPath)
										a.markOverlays()
									})
								labelBtn.Children(func() {
									ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
										ui.Text(truncateRunes(baseName, spec.maxCaption)).
											Style(style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
										if spec.showDims && natW > 0 && natH > 0 {
											ui.Textf("%.0f×%.0f", natW, natH).
												Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(10), style.TextColor(pal.TextMuted), style.SingleLine(true))
										}
									})
								})

								extBtn := ui.ButtonBase().Key(fmt.Sprintf("msg-img-ext-%s-%d", m.ID, cardIdx)).
									Label("Open "+baseName).
									Style(
										style.Width(20),
										style.Height(20),
										style.Radius(5),
										style.Align(style.Center),
										style.Justify(style.Center),
										style.Cursor(style.CursorPointer),
										style.Hover(style.Background(pal.SurfaceHover)),
										components.HoverTransition,
									).
									OnClick(func() {
										a.openExternalURL(imgPath)
									})
								extBtn.Children(func() {
									ui.Icon(icons.external).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
								})
							})
					})
				})
			}

			if hiddenCount > 0 {
				msgID := m.ID
				moreBtn := ui.ButtonBase().Key("msg-img-more-"+msgID).
					Label(fmt.Sprintf("+%d", hiddenCount)).
					Style(
						style.Width(spec.cardW),
						style.Height(spec.stageH+31),
						style.Radius(10),
						style.Background(pal.SurfaceMuted),
						style.BorderWidth(1),
						style.BorderColor(pal.BorderSubtle),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Cursor(style.CursorPointer),
						style.Hover(style.Background(pal.SurfaceHover)),
						components.HoverTransition,
					).
					OnClick(func() {
						if a.expandedImageGalleries == nil {
							a.expandedImageGalleries = make(map[string]bool)
						}
						a.expandedImageGalleries[msgID] = true
						bumpSig(a.sig.localImageRev)
						a.markChat()
					})
				moreBtn.Children(func() {
					ui.Column().Style(style.Align(style.Center), style.Justify(style.Center), style.Gap(3)).Children(func() {
						ui.Textf("+%d", hiddenCount).
							Style(style.FontSize(18), style.FontWeight(components.WeightSemibold), style.TextColor(pal.Text))
						moreHint := "展开全部图片"
						if !strings.HasPrefix(strings.ToLower(a.lang()), "zh") {
							moreHint = "Show all images"
						}
						ui.Text(moreHint).
							Style(style.FontSize(11), style.TextColor(pal.TextMuted))
					})
				})
			}
		})

		if expanded && spec.collapseAt > 0 && len(paths) > spec.collapseAt {
			msgID := m.ID
			collapseLabel := fmt.Sprintf("收起其余 %d 张图片", len(paths)-(spec.collapseAt-1))
			if !strings.HasPrefix(strings.ToLower(a.lang()), "zh") {
				collapseLabel = fmt.Sprintf("Collapse %d extra images", len(paths)-(spec.collapseAt-1))
			}
			ui.ButtonBase().Key("msg-img-collapse-"+msgID).
				Label(collapseLabel).
				Style(
					style.AlignSelf(style.Start),
					style.Padding(3, 8),
					style.Radius(6),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(pal.SurfaceHover)),
					components.HoverTransition,
				).
				OnClick(func() {
					delete(a.expandedImageGalleries, msgID)
					bumpSig(a.sig.localImageRev)
					a.markChat()
				}).
				Children(func() {
					ui.Text(collapseLabel).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
				})
		}
	})
}

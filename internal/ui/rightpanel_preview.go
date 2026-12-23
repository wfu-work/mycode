package mycodeui

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

// PreviewKind categorizes how a file is rendered inside a RightPanelPreview tab.
type PreviewKind string

const (
	PreviewKindText     PreviewKind = "text"
	PreviewKindMarkdown PreviewKind = "markdown"
	PreviewKindCSV      PreviewKind = "csv"
	PreviewKindSVG      PreviewKind = "svg"
	PreviewKindImage    PreviewKind = "image"
	PreviewKindTooLarge PreviewKind = "too_large"
)

const (
	// Circuit-breaker caps protect UI memory when opening very large files in the preview pane.
	maxRightPreviewTextBytes   = 4 << 20  // 4 MiB for text / markdown / CSV / SVG
	maxRightPreviewBinaryBytes = 24 << 20 // 24 MiB for raster images
	maxPreviewCSVRows          = 500
	maxPreviewCSVCols          = 64
)

type rightPreviewState struct {
	Kind         PreviewKind
	ShowPreview  bool
	FileSize     int64
	SizeLimit    int64
	CSVHeaders   []string
	CSVRows      [][]string
	CSVTruncated bool
	CSVDelimiter rune
	ImageSrc     ui.ImageSource
	ImageW       float32
	ImageH       float32
	FormatLabel  string
	Notice       string
	LoadErr      string
}

func (p *rightPreviewState) supportsToggle() bool {
	if p == nil {
		return false
	}
	return p.Kind == PreviewKindMarkdown || p.Kind == PreviewKindCSV || p.Kind == PreviewKindSVG
}

func detectPreviewKind(absPath string) PreviewKind {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(absPath)))
	switch ext {
	case ".md", ".markdown", ".mdx":
		return PreviewKindMarkdown
	case ".csv", ".tsv":
		return PreviewKindCSV
	case ".svg":
		return PreviewKindSVG
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico":
		return PreviewKindImage
	default:
		return PreviewKindText
	}
}

func loadRightPreviewFile(absPath, displayPath string) (*DiffFile, *rightPreviewState) {
	absPath = strings.TrimSpace(absPath)
	st, err := os.Stat(absPath)
	if err != nil || !st.Mode().IsRegular() {
		return nil, nil
	}

	kind := detectPreviewKind(absPath)
	extUpper := strings.ToUpper(strings.TrimPrefix(filepath.Ext(absPath), "."))
	state := &rightPreviewState{
		Kind:        kind,
		FileSize:    st.Size(),
		FormatLabel: extUpper,
	}

	// Enforce memory circuit breakers before reading full file contents.
	if kind == PreviewKindImage {
		state.SizeLimit = maxRightPreviewBinaryBytes
		if st.Size() > maxRightPreviewBinaryBytes {
			state.Kind = PreviewKindTooLarge
			state.Notice = fmt.Sprintf("%s > %s", formatPreviewBytes(st.Size()), formatPreviewBytes(maxRightPreviewBinaryBytes))
			return nil, state
		}
		return nil, loadPreviewRasterImage(absPath, state)
	}

	state.SizeLimit = maxRightPreviewTextBytes
	if st.Size() > maxRightPreviewTextBytes {
		state.Kind = PreviewKindTooLarge
		state.Notice = fmt.Sprintf("%s > %s", formatPreviewBytes(st.Size()), formatPreviewBytes(maxRightPreviewTextBytes))
		return nil, state
	}

	// Read bounded text payload.
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return nil, nil
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return nil, nil
	}

	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	name := filepath.Base(absPath)
	rel := cleanRelPath(displayPath)
	if rel == "" {
		rel = name
	}
	diffFile := newPreviewFile(name, rel, text)

	switch kind {
	case PreviewKindMarkdown:
		state.ShowPreview = true
	case PreviewKindCSV:
		delim := ','
		if strings.EqualFold(filepath.Ext(absPath), ".tsv") {
			delim = '\t'
		}
		state.CSVDelimiter = delim
		headers, rows, truncated, parseErr := parsePreviewCSV(text, delim, maxPreviewCSVRows, maxPreviewCSVCols)
		if parseErr != nil {
			state.LoadErr = parseErr.Error()
			state.ShowPreview = false
		} else {
			state.CSVHeaders = headers
			state.CSVRows = rows
			state.CSVTruncated = truncated
			state.ShowPreview = true
		}
	case PreviewKindSVG:
		res := decodeImage(raw, 0)
		if res.err != nil || res.src == nil {
			if res.err != nil {
				state.LoadErr = res.err.Error()
			}
			state.ShowPreview = false
		} else {
			state.ImageSrc = res.src
			state.ImageW = res.w
			state.ImageH = res.h
			state.ShowPreview = true
		}
	}

	return diffFile, state
}

func loadPreviewRasterImage(absPath string, state *rightPreviewState) *rightPreviewState {
	data, err := os.ReadFile(absPath)
	if err != nil {
		state.LoadErr = err.Error()
		return state
	}
	if strings.EqualFold(filepath.Ext(absPath), ".ico") || looksLikeICO(data) {
		img, err := decodeICOImage(data)
		if err != nil {
			state.LoadErr = err.Error()
			return state
		}
		var pngBuf bytes.Buffer
		if err := png.Encode(&pngBuf, img); err != nil {
			state.LoadErr = err.Error()
			return state
		}
		data = pngBuf.Bytes()
	}
	res := decodeImage(data, imagePreviewSide)
	if res.err != nil || res.src == nil {
		if res.err != nil {
			state.LoadErr = res.err.Error()
		} else {
			state.LoadErr = "unable to decode image"
		}
		return state
	}
	state.ImageSrc = res.src
	state.ImageW = res.w
	state.ImageH = res.h
	state.ShowPreview = true
	return state
}

func parsePreviewCSV(content string, delimiter rune, maxRows, maxCols int) (headers []string, rows [][]string, truncated bool, err error) {
	r := csv.NewReader(strings.NewReader(content))
	r.Comma = delimiter
	r.FieldsPerRecord = -1
	r.LazyQuotes = true

	var all [][]string
	for {
		rec, readErr := r.Read()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, nil, false, readErr
		}
		if len(rec) > maxCols {
			rec = rec[:maxCols]
			truncated = true
		}
		all = append(all, rec)
		// +1 accounts for the header row; read one extra record to detect truncation.
		if len(all) > maxRows+1 {
			all = all[:maxRows+1]
			truncated = true
			break
		}
	}
	if len(all) == 0 {
		return nil, nil, false, nil
	}
	headers = all[0]
	if len(all) > 1 {
		rows = all[1:]
	}
	colCount := len(headers)
	for _, row := range rows {
		if len(row) > colCount {
			colCount = len(row)
		}
	}
	if colCount > maxCols {
		colCount = maxCols
		truncated = true
	}
	// Pad short headers/rows so columns align cleanly.
	for len(headers) < colCount {
		headers = append(headers, fmt.Sprintf("Col %d", len(headers)+1))
	}
	for i := range rows {
		if len(rows[i]) > colCount {
			rows[i] = rows[i][:colCount]
		}
		for len(rows[i]) < colCount {
			rows[i] = append(rows[i], "")
		}
	}
	return headers, rows, truncated, nil
}

func formatPreviewBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/float64(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/float64(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func (a *App) renderRightPreviewPanel(pal components.Palette, tab *RightPanelTab) {
	cur := tab.PreviewFile
	ps := tab.Preview
	if ps == nil {
		// Backward compatibility for any tab constructed without Preview state.
		kind := detectPreviewKind(tab.FilePath)
		ps = &rightPreviewState{
			Kind:        kind,
			ShowPreview: tab.MarkdownMode || kind == PreviewKindMarkdown,
		}
		tab.Preview = ps
	}
	if ps.Kind == PreviewKindMarkdown {
		ps.ShowPreview = tab.MarkdownMode
	}

	ui.Column().Key("rp-preview-"+tab.ID).Style(
		s.Grow(1),
		s.Width(s.Fill),
		s.MinHeight(0),
		s.Background(pal.Surface),
	).Children(func() {
		ui.Row().Style(
			s.Padding(6, 12),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(8),
			s.NoShrink(true),
		).Children(func() {
			ui.Text(tab.RelPath).Style(
				s.Font(pal.EffectiveMonoFont()),
				s.FontSize(11),
				s.TextColor(pal.TextMuted),
				s.SingleLine(true),
				s.Grow(1),
				s.MinWidth(0),
			)
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				if ps.supportsToggle() {
					lbl := a.t("diff.source")
					if !ps.ShowPreview {
						lbl = a.t("diff.preview")
					}
					components.GhostButton(pal, lbl, nil, pal.TextSecondary, false).
						Key("rp-prev-toggle-" + tab.ID).
						OnClick(func() {
							ps.ShowPreview = !ps.ShowPreview
							if ps.Kind == PreviewKindMarkdown {
								tab.MarkdownMode = ps.ShowPreview
							}
							a.markRightPanel()
						})
				}
				components.GhostButton(pal, a.t("diff.quoteInChat"), nil, pal.Text, false).
					Key("rp-prev-quote-" + tab.ID).
					OnClick(func() {
						a.addQuoteRefToTab(a.activeTab(), tab.RelPath)
						a.markChat()
					})
				components.IconButton(pal, a.t("link.openInEditor"), icons.external, false).
					Key("rp-prev-ext-" + tab.ID).
					OnClick(func() {
						a.openLocalFileInEditor(tab.FilePath, 0, 0)
					})
			})
		})

		// 1. Circuit-breaker state for oversized files.
		if ps.Kind == PreviewKindTooLarge {
			a.renderRightPreviewTooLarge(pal, tab, ps)
			return
		}

		// 2. Raster image preview (PNG / JPEG / GIF / WebP / ICO).
		if ps.Kind == PreviewKindImage {
			a.renderRightPreviewMedia(pal, tab, ps)
			return
		}

		// 3. SVG vector preview when in Preview mode.
		if ps.Kind == PreviewKindSVG && ps.ShowPreview && ps.ImageSrc != nil {
			a.renderRightPreviewMedia(pal, tab, ps)
			return
		}

		// 4. CSV / TSV structured table preview when in Preview mode.
		if ps.Kind == PreviewKindCSV && ps.ShowPreview && len(ps.CSVHeaders) > 0 {
			a.renderRightPreviewCSV(pal, tab, ps)
			return
		}

		if cur == nil || cur.ensurePanelDiff() == nil {
			ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				msg := a.t("diff.emptyTitle")
				if ps.LoadErr != "" {
					msg = ps.LoadErr
				}
				ui.Text(msg).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			})
			return
		}

		// 5. Markdown rendered preview when in Preview mode.
		if ps.Kind == PreviewKindMarkdown && ps.ShowPreview {
			rawMD := cur.PanelDiff.New.String()
			ui.ScrollView().Key("rp-prev-md-scroll-"+tab.ID).Style(
				s.Grow(1),
				s.Width(s.Fill),
				s.MinHeight(0),
				s.Padding(16, 20),
				s.Background(pal.Surface),
			).Children(func() {
				markdown.View(formatMarkdownLinks(rawMD, filepath.Dir(tab.FilePath), false), &a.MarkdownOpts).
					Style(s.Width(s.Fill), s.FontWeight(components.WeightRegular))
			})
			return
		}

		// 6. Default / Source code view.
		prev := cur.PanelDiff
		next := &editor.DiffState{
			Old:             prev.Old,
			New:             prev.New,
			Layout:          editor.DiffUnified,
			Inline:          prev.Inline,
			Indicators:      prev.Indicators,
			LineSelection:   prev.LineSelection,
			Wrap:            prev.Wrap,
			ExpandUnchanged: true,
			Font:            prev.Font,
		}
		next.Font.Family = pal.EffectiveMonoFont()
		next.SetScrollY(prev.ScrollY())
		cur.PanelDiff = next
		editor.DiffView(next).Key("rp-prev-diff-"+tab.ID).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
	})
}

func (a *App) renderRightPreviewTooLarge(pal components.Palette, tab *RightPanelTab, ps *rightPreviewState) {
	ui.Column().Key("rp-prev-large-"+tab.ID).Style(
		s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(24),
	).Children(func() {
		ui.Icon(icons.file).Style(s.FontSize(28), s.TextColor(pal.TextMuted))
		ui.Text(fmt.Sprintf("%s (%s)", filepath.Base(tab.FilePath), formatPreviewBytes(ps.FileSize))).Style(
			s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text),
		)
		ui.Text(fmt.Sprintf("Preview skipped: exceeds %s limit", formatPreviewBytes(ps.SizeLimit))).Style(
			s.FontSize(12), s.TextColor(pal.TextMuted),
		)
		components.GhostButton(pal, a.t("link.openInEditor"), icons.external, pal.Text, false).
			Key("rp-prev-large-open-" + tab.ID).
			OnClick(func() {
				a.openLocalFileInEditor(tab.FilePath, 0, 0)
			})
	})
}

func (a *App) renderRightPreviewMedia(pal components.Palette, tab *RightPanelTab, ps *rightPreviewState) {
	ui.Column().Key("rp-prev-media-"+tab.ID).Style(
		s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Padding(16), s.Gap(12),
		s.Align(s.Center), s.Justify(s.Center), s.Background(pal.Surface),
	).Children(func() {
		if ps.ImageSrc == nil {
			msg := ps.LoadErr
			if msg == "" {
				msg = a.t("diff.emptyTitle")
			}
			ui.Text(msg).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
			return
		}
		metaParts := []string{}
		if ps.FormatLabel != "" {
			metaParts = append(metaParts, ps.FormatLabel)
		}
		if ps.ImageW > 0 && ps.ImageH > 0 {
			metaParts = append(metaParts, fmt.Sprintf("%.0f×%.0f", ps.ImageW, ps.ImageH))
		}
		if ps.FileSize > 0 {
			metaParts = append(metaParts, formatPreviewBytes(ps.FileSize))
		}
		if len(metaParts) > 0 {
			ui.Text(strings.Join(metaParts, " · ")).Style(
				s.Font(pal.EffectiveMonoFont()),
				s.FontSize(11),
				s.TextColor(pal.TextMuted),
			)
		}
		ui.Box().Style(
			s.Grow(1), s.Width(s.Fill), s.MinHeight(120),
			s.Padding(16), s.Radius(10),
			s.Background(pal.SurfaceMuted),
			s.BorderWidth(1), s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center), s.Justify(s.Center),
			s.Overflow(s.Clip),
		).Children(func() {
			src := ps.ImageSrc
			ui.Image(func() ui.ImageSource { return src }).
				Fit(ui.Contain).
				Key("rp-prev-img-"+tab.ID).
				Style(s.Width(s.Fill), s.Height(s.Fill))
		})
	})
}

func (a *App) renderRightPreviewCSV(pal components.Palette, tab *RightPanelTab, ps *rightPreviewState) {
	colCount := len(ps.CSVHeaders)
	summary := fmt.Sprintf("%s · %d rows × %d cols", ps.FormatLabel, len(ps.CSVRows), colCount)
	if ps.CSVTruncated {
		summary += fmt.Sprintf(" (capped at %d×%d)", maxPreviewCSVRows, maxPreviewCSVCols)
	}

	ui.Column().Key("rp-prev-csv-"+tab.ID).Style(
		s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Background(pal.Surface),
	).Children(func() {
		ui.Row().Style(
			s.Padding(6, 12),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(pal.BorderSubtle),
			s.Background(pal.SurfaceMuted),
			s.Align(s.Center),
			s.NoShrink(true),
		).Children(func() {
			ui.Text(summary).Style(
				s.Font(pal.EffectiveMonoFont()),
				s.FontSize(11),
				s.TextColor(pal.TextMuted),
			)
		})

		ui.ScrollView().Key("rp-prev-csv-scroll-"+tab.ID).Style(
			s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Padding(8, 12),
		).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.BorderWidth(1), s.BorderColor(pal.BorderSubtle),
				s.Radius(6),
				s.Overflow(s.Clip),
			).Children(func() {
				// Header row
				ui.Row().Style(
					s.Width(s.Fill),
					s.Background(pal.SurfaceMuted),
					s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(pal.Border),
				).Children(func() {
					ui.Box().Style(s.Width(38), s.Padding(6, 8), s.NoShrink(true)).Children(func() {
						ui.Text("#").Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted))
					})
					for _, h := range ps.CSVHeaders {
						ui.Box().Style(
							s.Grow(1), s.MinWidth(72), s.Padding(6, 8),
							s.BorderWidth(0, 0, 0, 1), s.BorderColor(pal.BorderSubtle),
							s.Overflow(s.Clip),
						).Children(func() {
							ui.Text(h).Style(
								s.FontSize(11.5), s.FontWeight(components.WeightSemibold),
								s.TextColor(pal.Text), s.SingleLine(true),
							).Selectable()
						})
					}
				})

				// Data rows
				for idx, row := range ps.CSVRows {
					bg := pal.Surface
					if idx%2 == 1 {
						bg = pal.SurfaceMuted
					}
					ui.Row().Style(
						s.Width(s.Fill),
						s.Background(bg),
						s.BorderWidth(0, 0, 1, 0),
						s.BorderColor(pal.BorderSubtle),
					).Children(func() {
						ui.Box().Style(s.Width(38), s.Padding(5, 8), s.NoShrink(true)).Children(func() {
							ui.Text(fmt.Sprintf("%d", idx+1)).Style(
								s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted),
							)
						})
						for _, cell := range row {
							ui.Box().Style(
								s.Grow(1), s.MinWidth(72), s.Padding(5, 8),
								s.BorderWidth(0, 0, 0, 1), s.BorderColor(pal.BorderSubtle),
								s.Overflow(s.Clip),
							).Children(func() {
								ui.Text(cell).Style(
									s.FontSize(11.5), s.TextColor(pal.TextSecondary), s.SingleLine(true),
								).Selectable()
							})
						}
					})
				}
			})
		})
	})
}

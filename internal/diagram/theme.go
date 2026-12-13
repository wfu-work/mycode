package diagram

import (
	"fmt"
	"math"
	"strings"
	"unicode"

	"golang.org/x/text/width"
)

// Theme defines the visual palette and typography used to render diagrams into
// self-contained SVGs that match MyCode's Light and Dark modes.
type Theme struct {
	Dark          bool
	Background    string // diagram canvas fill
	Surface       string // primary node / card fill
	SurfaceMuted  string // secondary fill (subgraphs, headers, notes)
	Border        string // subtle outline
	BorderStrong  string // connector / strong outline
	Text          string // primary ink
	TextSecondary string // secondary ink
	TextMuted     string // labels, ticks, captions
	Accent        string // emphasis (active highlights, primary series)
	Series        []string
	FontSans      string
	FontMono      string
}

// DefaultTheme returns a calm monochrome palette calibrated for MyCode's Light
// or Dark surfaces, with restrained functional series tones for charts.
func DefaultTheme(dark bool) Theme {
	if dark {
		return Theme{
			Dark:          true,
			Background:    "#181818",
			Surface:       "#222222",
			SurfaceMuted:  "#2b2b2b",
			Border:        "#3c3c3c",
			BorderStrong:  "#636363",
			Text:          "#f0f0f0",
			TextSecondary: "#c2c2c2",
			TextMuted:     "#9a9a9a",
			Accent:        "#6aa8ff",
			Series:        []string{"#6aa8ff", "#49c99b", "#e9a94a", "#e47272", "#b38df7", "#4fc3c7", "#a0a8b8"},
			FontSans:      "Inter, Hiragino Sans GB, PingFang SC, system-ui, sans-serif",
			FontMono:      "SF Mono, Menlo, Monaco, Consolas, monospace",
		}
	}
	return Theme{
		Dark:          false,
		Background:    "#fafafa",
		Surface:       "#ffffff",
		SurfaceMuted:  "#f3f3f3",
		Border:        "#dcdcdc",
		BorderStrong:  "#8c8c8c",
		Text:          "#1f1f1f",
		TextSecondary: "#5c5c5c",
		TextMuted:     "#767676",
		Accent:        "#2f6fdd",
		Series:        []string{"#2f6fdd", "#2a9d74", "#c98324", "#cf4d4d", "#7c52cc", "#1d8c91", "#687385"},
		FontSans:      "Inter, Hiragino Sans GB, PingFang SC, system-ui, sans-serif",
		FontMono:      "SF Mono, Menlo, Monaco, Consolas, monospace",
	}
}

func (t Theme) normalized() Theme {
	def := DefaultTheme(t.Dark)
	if t.Background == "" {
		t.Background = def.Background
	}
	if t.Surface == "" {
		t.Surface = def.Surface
	}
	if t.SurfaceMuted == "" {
		t.SurfaceMuted = def.SurfaceMuted
	}
	if t.Border == "" {
		t.Border = def.Border
	}
	if t.BorderStrong == "" {
		t.BorderStrong = def.BorderStrong
	}
	if t.Text == "" {
		t.Text = def.Text
	}
	if t.TextSecondary == "" {
		t.TextSecondary = def.TextSecondary
	}
	if t.TextMuted == "" {
		t.TextMuted = def.TextMuted
	}
	if t.Accent == "" {
		t.Accent = def.Accent
	}
	if len(t.Series) == 0 {
		t.Series = def.Series
	}
	if t.FontSans == "" {
		t.FontSans = def.FontSans
	}
	if t.FontMono == "" {
		t.FontMono = def.FontMono
	}
	return t
}

func (t Theme) seriesColor(idx int) string {
	if len(t.Series) == 0 {
		return t.Accent
	}
	return t.Series[idx%len(t.Series)]
}

func xmlEscape(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&#39;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// runeCellWidth returns the terminal-style monospace column width (0, 1, or 2)
// of a single rune so CJK and ASCII align cleanly on a 2:1 grid.
func runeCellWidth(r rune) int {
	if r == 0 || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	default:
		return 1
	}
}

// measureText estimates rendered width in pixels for proportional UI text,
// accounting for wide CJK glyphs and narrow punctuation.
func measureText(s string, fontSize float64) float64 {
	var total float64
	for _, r := range s {
		if r == ' ' {
			total += 0.30
			continue
		}
		if runeCellWidth(r) == 2 {
			total += 1.02
			continue
		}
		switch {
		case strings.ContainsRune("ilI1.,:;|!'`", r):
			total += 0.32
		case strings.ContainsRune("mwMW@#%", r):
			total += 0.82
		case unicode.IsUpper(r):
			total += 0.66
		default:
			total += 0.56
		}
	}
	return total * fontSize
}

// measureMultiline returns the max line width and total height for lines split
// on "\n" or "<br/>".
func splitLabelLines(s string) []string {
	s = strings.ReplaceAll(s, "<br/>", "\n")
	s = strings.ReplaceAll(s, "<br />", "\n")
	s = strings.ReplaceAll(s, "<br>", "\n")
	s = strings.ReplaceAll(s, "\\n", "\n")
	raw := strings.Split(s, "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		out = append(out, strings.TrimSpace(line))
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

func measureLines(lines []string, fontSize, lineHeight float64) (w, h float64) {
	for _, line := range lines {
		if lw := measureText(line, fontSize); lw > w {
			w = lw
		}
	}
	h = float64(len(lines)) * lineHeight
	return w, h
}

func fmtFloat(v float64) string {
	if math.Abs(v-math.Round(v)) < 0.05 {
		return fmt.Sprintf("%.0f", math.Round(v))
	}
	return fmt.Sprintf("%.1f", v)
}

func writeSVGHeader(b *strings.Builder, w, h float64, th Theme) {
	fmt.Fprintf(b, `<svg xmlns="http://www.w3.org/2000/svg" width="%s" height="%s" viewBox="0 0 %s %s">`,
		fmtFloat(w), fmtFloat(h), fmtFloat(w), fmtFloat(h))
	b.WriteByte('\n')
	fmt.Fprintf(b, `<rect x="0" y="0" width="%s" height="%s" rx="8" fill="%s"/>`,
		fmtFloat(w), fmtFloat(h), xmlEscape(th.Background))
	b.WriteByte('\n')
}

func writeArrowDefs(b *strings.Builder, th Theme) {
	fmt.Fprintf(b, `<defs>
<marker id="arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
  <path d="M 1 1.5 L 9 5 L 1 8.5 z" fill="%s"/>
</marker>
<marker id="arrow-open" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
  <path d="M 1.5 1.5 L 9 5 L 1.5 8.5" fill="none" stroke="%s" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>
</marker>
<marker id="arrow-cross" viewBox="0 0 10 10" refX="5" refY="5" markerWidth="7" markerHeight="7" orient="auto">
  <path d="M 2 2 L 8 8 M 8 2 L 2 8" fill="none" stroke="%s" stroke-width="1.6" stroke-linecap="round"/>
</marker>
<marker id="arrow-hollow" viewBox="0 0 12 10" refX="10.5" refY="5" markerWidth="8" markerHeight="8" orient="auto-start-reverse">
  <path d="M 1 1.2 L 10.5 5 L 1 8.8 z" fill="%s" stroke="%s" stroke-width="1.3"/>
</marker>
<marker id="arrow-diamond" viewBox="0 0 12 10" refX="11" refY="5" markerWidth="8" markerHeight="8" orient="auto-start-reverse">
  <path d="M 1 5 L 6 1.5 L 11 5 L 6 8.5 z" fill="%s" stroke="%s" stroke-width="1.2"/>
</marker>
<marker id="arrow-diamond-open" viewBox="0 0 12 10" refX="11" refY="5" markerWidth="8" markerHeight="8" orient="auto-start-reverse">
  <path d="M 1 5 L 6 1.5 L 11 5 L 6 8.5 z" fill="%s" stroke="%s" stroke-width="1.2"/>
</marker>
</defs>
`,
		xmlEscape(th.BorderStrong),
		xmlEscape(th.BorderStrong),
		xmlEscape(th.BorderStrong),
		xmlEscape(th.Background), xmlEscape(th.BorderStrong),
		xmlEscape(th.BorderStrong), xmlEscape(th.BorderStrong),
		xmlEscape(th.Background), xmlEscape(th.BorderStrong),
	)
}

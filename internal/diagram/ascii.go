package diagram

import (
	"fmt"
	"strings"
)

// LooksLikeASCIIDiagram reports whether a plain/text/ascii code block appears
// to be an ASCII or Unicode box-drawing diagram rather than ordinary prose,
// logs, diffs, or Markdown tables.
func LooksLikeASCIIDiagram(code string) bool {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return false
	}
	rawLines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	nonEmpty := make([]string, 0, len(rawLines))
	for _, l := range rawLines {
		if strings.TrimSpace(l) != "" {
			nonEmpty = append(nonEmpty, l)
		}
	}
	if len(nonEmpty) < 3 {
		return false
	}

	// Reject git diffs and Markdown tables explicitly.
	if looksLikeDiffOrTable(nonEmpty) {
		return false
	}

	var (
		unicodeBoxLines int
		unicodeBoxChars int
		unicodeArrows   int
		asciiBoxLines   int
		asciiArrowLines int
		asciiPipeLines  int
	)
	for _, line := range nonEmpty {
		hasUnicodeBox := false
		for _, r := range line {
			switch {
			case isBoxDrawingRune(r):
				unicodeBoxChars++
				hasUnicodeBox = true
			case isArrowGlyphRune(r):
				unicodeArrows++
				hasUnicodeBox = true
			}
		}
		if hasUnicodeBox {
			unicodeBoxLines++
		}
		if hasASCIIBoxPattern(line) {
			asciiBoxLines++
		}
		if hasASCIIArrowPattern(line) {
			asciiArrowLines++
		}
		if strings.ContainsRune(line, '|') && !strings.Contains(line, "||") {
			asciiPipeLines++
		}
	}

	// Strong Unicode box-drawing / sequence-diagram signal (e.g. ─, │, ├, ►).
	if unicodeBoxLines >= 2 && (unicodeBoxChars >= 6 || (unicodeBoxChars >= 3 && unicodeArrows >= 1)) {
		return true
	}
	// Classic ASCII boxes (+---+ and | ... |).
	if asciiBoxLines >= 2 && asciiPipeLines >= 1 {
		return true
	}
	// ASCII flowcharts / sequence arrows (---> / <--- / | / v) across multiple lines.
	if asciiArrowLines >= 2 && (asciiPipeLines >= 1 || asciiBoxLines >= 1) {
		return true
	}
	return false
}

func looksLikeDiffOrTable(lines []string) bool {
	var diffMarkers, tableLines, tableSep int
	for _, l := range lines {
		s := strings.TrimSpace(l)
		if strings.HasPrefix(s, "@@ ") || strings.HasPrefix(s, "diff --git ") ||
			strings.HasPrefix(s, "--- a/") || strings.HasPrefix(s, "+++ b/") {
			diffMarkers++
		}
		if strings.HasPrefix(s, "|") && strings.HasSuffix(s, "|") && strings.Count(s, "|") >= 2 {
			tableLines++
			inner := strings.Trim(s, "| :-")
			if inner == "" && strings.Contains(s, "-") {
				tableSep++
			}
		}
	}
	if diffMarkers >= 2 {
		return true
	}
	if tableSep >= 1 && tableLines >= len(lines)-1 {
		return true
	}
	return false
}

func isBoxDrawingRune(r rune) bool {
	return r >= 0x2500 && r <= 0x257F
}

func isArrowGlyphRune(r rune) bool {
	switch r {
	case '►', '▶', '◄', '◀', '▲', '▼', '▸', '◂', '▴', '▾', '→', '←', '↑', '↓', '↔', '⇒', '⇐':
		return true
	default:
		return false
	}
}

func hasASCIIBoxPattern(line string) bool {
	return strings.Contains(line, "+---") || strings.Contains(line, "---+") ||
		strings.Contains(line, "+===") || strings.Contains(line, "===+")
}

func hasASCIIArrowPattern(line string) bool {
	return strings.Contains(line, "-->") || strings.Contains(line, "<--") ||
		strings.Contains(line, "==>") || strings.Contains(line, "<==")
}

// RenderASCII converts an ASCII/Unicode diagram into a crisp vector SVG on an
// exact 2:1 cell grid (ASCII = 1 cell, CJK/wide = 2 cells) with continuous
// vector box-drawing lines and arrowheads.
func RenderASCII(code string, th Theme) (string, float32, float32, bool) {
	th = th.normalized()
	raw := strings.ReplaceAll(code, "\r\n", "\n")
	raw = strings.TrimRight(raw, "\n")
	if strings.TrimSpace(raw) == "" {
		return "", 0, 0, false
	}
	lines := strings.Split(raw, "\n")

	// Trim leading/trailing blank lines.
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return "", 0, 0, false
	}

	// Expand tabs to 4 spaces and strip common leading spaces.
	for i, l := range lines {
		lines[i] = strings.ReplaceAll(l, "\t", "    ")
	}
	minIndent := -1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		ind := 0
		for ind < len(l) && l[ind] == ' ' {
			ind++
		}
		if minIndent < 0 || ind < minIndent {
			minIndent = ind
		}
	}
	if minIndent > 0 {
		for i, l := range lines {
			if len(l) >= minIndent {
				lines[i] = l[minIndent:]
			} else {
				lines[i] = ""
			}
		}
	}

	maxCols := 0
	for _, l := range lines {
		c := 0
		for _, r := range l {
			c += runeCellWidth(r)
		}
		if c > maxCols {
			maxCols = c
		}
	}
	if maxCols == 0 {
		return "", 0, 0, false
	}

	const (
		cellW    = 7.6
		cellH    = 19.5
		fontSize = 12.2
		padX     = 18.0
		padY     = 16.0
	)
	totalW := padX*2 + float64(maxCols)*cellW
	totalH := padY*2 + float64(len(lines))*cellH

	var b strings.Builder
	writeSVGHeader(&b, totalW, totalH, th)

	lineColor := th.BorderStrong
	textColor := th.Text

	// Track per-row cells so we can emit crisp vector box-drawing lines and
	// exact-column text runs.
	for rowIdx, line := range lines {
		yTop := padY + float64(rowIdx)*cellH
		yMid := yTop + cellH*0.5

		col := 0
		var asciiRun strings.Builder
		asciiStartCol := 0

		flushASCII := func() {
			if asciiRun.Len() == 0 {
				return
			}
			txt := asciiRun.String()
			if strings.TrimSpace(txt) != "" {
				x := padX + float64(asciiStartCol)*cellW
				fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="%s" fill="%s" dominant-baseline="central" xml:space="preserve">%s</text>`+"\n",
					fmtFloat(x), fmtFloat(yMid), xmlEscape(th.FontMono), fmtFloat(fontSize), xmlEscape(textColor), xmlEscape(txt))
			}
			asciiRun.Reset()
		}

		for _, r := range line {
			cw := runeCellWidth(r)
			if cw == 0 {
				continue
			}

			if drawBoxGlyph(&b, r, padX+float64(col)*cellW, yTop, cellW*float64(cw), cellH, lineColor) {
				flushASCII()
				col += cw
				continue
			}

			if cw == 2 {
				flushASCII()
				// Center each East Asian wide glyph inside its exact 2*cellW box
				// so vertical lines and columns to the right align pixel-for-pixel.
				cx := padX + (float64(col)+1.0)*cellW
				fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="%s" fill="%s" text-anchor="middle" dominant-baseline="central">%s</text>`+"\n",
					fmtFloat(cx), fmtFloat(yMid), xmlEscape(th.FontSans), fmtFloat(fontSize), xmlEscape(textColor), xmlEscape(string(r)))
				col += cw
				continue
			}

			if asciiRun.Len() == 0 {
				asciiStartCol = col
			}
			asciiRun.WriteRune(r)
			col += cw
		}
		flushASCII()
	}

	b.WriteString("</svg>")
	return b.String(), float32(totalW), float32(totalH), true
}

// drawBoxGlyph draws Unicode box-drawing connectors and solid arrowheads as
// crisp continuous SVG vector primitives spanning the full cell bounds.
func drawBoxGlyph(b *strings.Builder, r rune, x, y, w, h float64, color string) bool {
	cx := x + w*0.5
	cy := y + h*0.5
	x2 := x + w
	y2 := y + h
	sw := 1.55
	c := xmlEscape(color)

	line := func(ax, ay, bx, by, width float64) {
		fmt.Fprintf(b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="%s" stroke-linecap="square"/>`+"\n",
			fmtFloat(ax), fmtFloat(ay), fmtFloat(bx), fmtFloat(by), c, fmtFloat(width))
	}

	switch r {
	// Horizontal
	case '─', '━':
		if r == '━' {
			sw = 2.2
		}
		line(x, cy, x2, cy, sw)
	case '┄', '┈':
		fmt.Fprintf(b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="%s" stroke-dasharray="3,2.5"/>`+"\n",
			fmtFloat(x), fmtFloat(cy), fmtFloat(x2), fmtFloat(cy), c, fmtFloat(sw))
	case '═':
		line(x, cy-2, x2, cy-2, 1.2)
		line(x, cy+2, x2, cy+2, 1.2)

	// Vertical
	case '│', '┃':
		if r == '┃' {
			sw = 2.2
		}
		line(cx, y, cx, y2, sw)
	case '┆', '┊':
		fmt.Fprintf(b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="%s" stroke-dasharray="3,2.5"/>`+"\n",
			fmtFloat(cx), fmtFloat(y), fmtFloat(cx), fmtFloat(y2), c, fmtFloat(sw))
	case '║':
		line(cx-2, y, cx-2, y2, 1.2)
		line(cx+2, y, cx+2, y2, 1.2)

	// Corners
	case '┌', '┏':
		line(cx, cy, x2, cy, sw)
		line(cx, cy, cx, y2, sw)
	case '┐', '┓':
		line(x, cy, cx, cy, sw)
		line(cx, cy, cx, y2, sw)
	case '└', '┗':
		line(cx, y, cx, cy, sw)
		line(cx, cy, x2, cy, sw)
	case '┘', '┛':
		line(cx, y, cx, cy, sw)
		line(x, cy, cx, cy, sw)
	case '╭':
		fmt.Fprintf(b, `<path d="M %s %s Q %s %s %s %s" fill="none" stroke="%s" stroke-width="%s"/>`+"\n",
			fmtFloat(cx), fmtFloat(y2), fmtFloat(cx), fmtFloat(cy), fmtFloat(x2), fmtFloat(cy), c, fmtFloat(sw))
	case '╮':
		fmt.Fprintf(b, `<path d="M %s %s Q %s %s %s %s" fill="none" stroke="%s" stroke-width="%s"/>`+"\n",
			fmtFloat(x), fmtFloat(cy), fmtFloat(cx), fmtFloat(cy), fmtFloat(cx), fmtFloat(y2), c, fmtFloat(sw))
	case '╰':
		fmt.Fprintf(b, `<path d="M %s %s Q %s %s %s %s" fill="none" stroke="%s" stroke-width="%s"/>`+"\n",
			fmtFloat(cx), fmtFloat(y), fmtFloat(cx), fmtFloat(cy), fmtFloat(x2), fmtFloat(cy), c, fmtFloat(sw))
	case '╯':
		fmt.Fprintf(b, `<path d="M %s %s Q %s %s %s %s" fill="none" stroke="%s" stroke-width="%s"/>`+"\n",
			fmtFloat(x), fmtFloat(cy), fmtFloat(cx), fmtFloat(cy), fmtFloat(cx), fmtFloat(y), c, fmtFloat(sw))

	// Double corners
	case '╔':
		line(cx-2, cy-2, x2, cy-2, 1.2)
		line(cx+2, cy+2, x2, cy+2, 1.2)
		line(cx-2, cy-2, cx-2, y2, 1.2)
		line(cx+2, cy+2, cx+2, y2, 1.2)
	case '╗':
		line(x, cy-2, cx+2, cy-2, 1.2)
		line(x, cy+2, cx-2, cy+2, 1.2)
		line(cx+2, cy-2, cx+2, y2, 1.2)
		line(cx-2, cy+2, cx-2, y2, 1.2)
	case '╚':
		line(cx-2, y, cx-2, cy+2, 1.2)
		line(cx+2, y, cx+2, cy-2, 1.2)
		line(cx-2, cy+2, x2, cy+2, 1.2)
		line(cx+2, cy-2, x2, cy-2, 1.2)
	case '╝':
		line(cx+2, y, cx+2, cy+2, 1.2)
		line(cx-2, y, cx-2, cy-2, 1.2)
		line(x, cy+2, cx+2, cy+2, 1.2)
		line(x, cy-2, cx-2, cy-2, 1.2)

	// Tees and crosses
	case '├', '┣':
		line(cx, y, cx, y2, sw)
		line(cx, cy, x2, cy, sw)
	case '┤', '┫':
		line(cx, y, cx, y2, sw)
		line(x, cy, cx, cy, sw)
	case '┬', '┳':
		line(x, cy, x2, cy, sw)
		line(cx, cy, cx, y2, sw)
	case '┴', '┻':
		line(x, cy, x2, cy, sw)
		line(cx, y, cx, cy, sw)
	case '┼', '╋':
		line(x, cy, x2, cy, sw)
		line(cx, y, cx, y2, sw)

	// Half connectors
	case '╴':
		line(x, cy, cx, cy, sw)
	case '╶':
		line(cx, cy, x2, cy, sw)
	case '╵':
		line(cx, y, cx, cy, sw)
	case '╷':
		line(cx, cy, cx, y2, sw)

	// Solid arrowheads connected cleanly to adjacent box lines
	case '►', '▶', '▸':
		line(x, cy, cx, cy, sw)
		fmt.Fprintf(b, `<polygon points="%s,%s %s,%s %s,%s" fill="%s"/>`+"\n",
			fmtFloat(x+0.5), fmtFloat(cy-3.8), fmtFloat(x2-0.5), fmtFloat(cy), fmtFloat(x+0.5), fmtFloat(cy+3.8), c)
	case '◄', '◀', '◂':
		line(cx, cy, x2, cy, sw)
		fmt.Fprintf(b, `<polygon points="%s,%s %s,%s %s,%s" fill="%s"/>`+"\n",
			fmtFloat(x2-0.5), fmtFloat(cy-3.8), fmtFloat(x+0.5), fmtFloat(cy), fmtFloat(x2-0.5), fmtFloat(cy+3.8), c)
	case '▼', '▾':
		line(cx, y, cx, cy, sw)
		fmt.Fprintf(b, `<polygon points="%s,%s %s,%s %s,%s" fill="%s"/>`+"\n",
			fmtFloat(cx-3.8), fmtFloat(cy-2.5), fmtFloat(cx), fmtFloat(cy+4.2), fmtFloat(cx+3.8), fmtFloat(cy-2.5), c)
	case '▲', '▴':
		line(cx, cy, cx, y2, sw)
		fmt.Fprintf(b, `<polygon points="%s,%s %s,%s %s,%s" fill="%s"/>`+"\n",
			fmtFloat(cx-3.8), fmtFloat(cy+2.5), fmtFloat(cx), fmtFloat(cy-4.2), fmtFloat(cx+3.8), fmtFloat(cy+2.5), c)

	default:
		return false
	}
	return true
}

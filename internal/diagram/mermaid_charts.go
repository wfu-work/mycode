package diagram

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// --- Pie Chart ---

var rePieSlice = regexp.MustCompile(`^"([^"]+)"\s*:\s*([0-9]+(?:\.[0-9]+)?)$`)

func renderMermaidPie(head string, lines []string, th Theme) (string, float32, float32, bool) {
	th = th.normalized()
	title := ""
	showData := strings.Contains(strings.ToLower(head), "showdata")
	if idx := strings.Index(strings.ToLower(head), "title "); idx >= 0 {
		title = strings.TrimSpace(head[idx+len("title "):])
	}

	type sliceItem struct {
		Label string
		Value float64
	}
	var items []sliceItem
	var total float64
	for _, line := range lines {
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "title ") {
			title = strings.TrimSpace(line[len("title "):])
			continue
		}
		if m := rePieSlice.FindStringSubmatch(line); m != nil {
			v, err := strconv.ParseFloat(m[2], 64)
			if err != nil || v <= 0 {
				continue
			}
			items = append(items, sliceItem{Label: m[1], Value: v})
			total += v
		}
	}
	if len(items) == 0 || total <= 0 {
		return "", 0, 0, false
	}

	const (
		radius    = 78.0
		padX      = 24.0
		padY      = 20.0
		legendGap = 28.0
		rowH      = 22.0
	)
	titleH := 0.0
	if title != "" {
		titleH = 26.0
	}

	maxLegendW := 110.0
	for _, it := range items {
		pct := it.Value / total * 100
		lbl := fmt.Sprintf("%s (%.0f%%)", it.Label, pct)
		if showData {
			lbl = fmt.Sprintf("%s: %s (%.0f%%)", it.Label, fmtFloat(it.Value), pct)
		}
		if w := measureText(lbl, 12) + 22; w > maxLegendW {
			maxLegendW = w
		}
	}

	cx := padX + radius
	cy := padY + titleH + radius
	legendX := padX + radius*2 + legendGap
	legendH := float64(len(items)) * rowH
	contentH := math.Max(radius*2, legendH)
	totalW := legendX + maxLegendW + padX
	totalH := padY*2 + titleH + contentH

	var b strings.Builder
	writeSVGHeader(&b, totalW, totalH, th)

	if title != "" {
		fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="13.5" font-weight="500" fill="%s" text-anchor="middle" dominant-baseline="central">%s</text>`+"\n",
			fmtFloat(totalW*0.5), fmtFloat(padY+10), xmlEscape(th.FontSans), xmlEscape(th.Text), xmlEscape(title))
	}

	angle := -math.Pi / 2
	for i, it := range items {
		frac := it.Value / total
		sweep := frac * 2 * math.Pi
		color := th.seriesColor(i)

		if len(items) == 1 || frac >= 0.9999 {
			fmt.Fprintf(&b, `<circle cx="%s" cy="%s" r="%s" fill="%s" stroke="%s" stroke-width="1.5"/>`+"\n",
				fmtFloat(cx), fmtFloat(cy), fmtFloat(radius), xmlEscape(color), xmlEscape(th.Background))
		} else {
			x1 := cx + radius*math.Cos(angle)
			y1 := cy + radius*math.Sin(angle)
			x2 := cx + radius*math.Cos(angle+sweep)
			y2 := cy + radius*math.Sin(angle+sweep)
			largeArc := 0
			if sweep > math.Pi {
				largeArc = 1
			}
			fmt.Fprintf(&b, `<path d="M %s %s L %s %s A %s %s 0 %d 1 %s %s Z" fill="%s" stroke="%s" stroke-width="1.5"/>`+"\n",
				fmtFloat(cx), fmtFloat(cy),
				fmtFloat(x1), fmtFloat(y1),
				fmtFloat(radius), fmtFloat(radius),
				largeArc, fmtFloat(x2), fmtFloat(y2),
				xmlEscape(color), xmlEscape(th.Background))
		}
		angle += sweep
	}

	// Center hole for clean modern donut aesthetic.
	fmt.Fprintf(&b, `<circle cx="%s" cy="%s" r="%s" fill="%s"/>`+"\n",
		fmtFloat(cx), fmtFloat(cy), fmtFloat(radius*0.44), xmlEscape(th.Background))

	// Legend.
	legendStartY := padY + titleH + (contentH-legendH)*0.5
	for i, it := range items {
		ry := legendStartY + float64(i)*rowH + rowH*0.5
		color := th.seriesColor(i)
		pct := it.Value / total * 100
		lbl := fmt.Sprintf("%s (%.0f%%)", it.Label, pct)
		if showData {
			lbl = fmt.Sprintf("%s: %s (%.0f%%)", it.Label, fmtFloat(it.Value), pct)
		}
		fmt.Fprintf(&b, `<rect x="%s" y="%s" width="10" height="10" rx="3" fill="%s"/>`+"\n",
			fmtFloat(legendX), fmtFloat(ry-5), xmlEscape(color))
		fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="12" fill="%s" dominant-baseline="central">%s</text>`+"\n",
			fmtFloat(legendX+16), fmtFloat(ry), xmlEscape(th.FontSans), xmlEscape(th.Text), xmlEscape(lbl))
	}

	b.WriteString("</svg>")
	return b.String(), float32(totalW), float32(totalH), true
}

// --- XY Chart (xychart-beta / xychart) ---

type xySeries struct {
	Kind   string // "bar" or "line"
	Label  string
	Values []float64
}

func renderMermaidXYChart(lines []string, th Theme) (string, float32, float32, bool) {
	th = th.normalized()
	var (
		title     string
		xLabels   []string
		yLabel    string
		yMin      float64
		yMax      float64
		hasYRange bool
		series    []xySeries
	)

	for _, line := range lines {
		lower := strings.ToLower(line)
		switch {
		case strings.HasPrefix(lower, "title "):
			title = unquoteMermaid(strings.TrimSpace(line[len("title "):]))
		case strings.HasPrefix(lower, "x-axis"):
			rest := strings.TrimSpace(line[len("x-axis"):])
			if lb, rb := strings.IndexByte(rest, '['), strings.LastIndexByte(rest, ']'); lb >= 0 && rb > lb {
				for _, part := range splitOutsideQuotes(rest[lb+1:rb], ',') {
					xLabels = append(xLabels, unquoteMermaid(strings.TrimSpace(part)))
				}
			}
		case strings.HasPrefix(lower, "y-axis"):
			rest := strings.TrimSpace(line[len("y-axis"):])
			if idx := strings.Index(rest, "-->"); idx >= 0 {
				left := strings.TrimSpace(rest[:idx])
				right := strings.TrimSpace(rest[idx+3:])
				// Left may contain `"Label" 0`
				if q1 := strings.IndexByte(left, '"'); q1 >= 0 {
					if q2 := strings.IndexByte(left[q1+1:], '"'); q2 >= 0 {
						yLabel = left[q1+1 : q1+1+q2]
						left = strings.TrimSpace(left[q1+1+q2+1:])
					}
				}
				lo, err1 := strconv.ParseFloat(left, 64)
				hi, err2 := strconv.ParseFloat(right, 64)
				if err1 == nil && err2 == nil && hi > lo {
					yMin, yMax, hasYRange = lo, hi, true
				}
			} else {
				yLabel = unquoteMermaid(rest)
			}
		case strings.HasPrefix(lower, "bar") || strings.HasPrefix(lower, "line"):
			kind := "bar"
			rest := strings.TrimSpace(line[3:])
			if strings.HasPrefix(lower, "line") {
				kind = "line"
				rest = strings.TrimSpace(line[4:])
			}
			lbl := ""
			if lb, rb := strings.IndexByte(rest, '['), strings.LastIndexByte(rest, ']'); lb >= 0 && rb > lb {
				lbl = unquoteMermaid(strings.TrimSpace(rest[:lb]))
				var vals []float64
				for _, p := range strings.Split(rest[lb+1:rb], ",") {
					v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
					if err == nil {
						vals = append(vals, v)
					}
				}
				if len(vals) > 0 {
					series = append(series, xySeries{Kind: kind, Label: lbl, Values: vals})
				}
			}
		}
	}

	if len(series) == 0 {
		return "", 0, 0, false
	}

	maxPts := len(xLabels)
	for _, s := range series {
		if len(s.Values) > maxPts {
			maxPts = len(s.Values)
		}
	}
	if maxPts == 0 {
		return "", 0, 0, false
	}
	for len(xLabels) < maxPts {
		xLabels = append(xLabels, strconv.Itoa(len(xLabels)+1))
	}

	if !hasYRange {
		yMin = 0
		yMax = series[0].Values[0]
		for _, s := range series {
			for _, v := range s.Values {
				if v < yMin {
					yMin = v
				}
				if v > yMax {
					yMax = v
				}
			}
		}
		if yMax <= yMin {
			yMax = yMin + 10
		} else {
			yMax = yMax * 1.12
		}
	}

	const (
		plotW = 440.0
		plotH = 210.0
		padL  = 56.0
		padR  = 24.0
		padB  = 40.0
		ticks = 4
	)
	padT := 22.0
	if title != "" {
		padT = 40.0
	}
	totalW := padL + plotW + padR
	totalH := padT + plotH + padB

	yToSVG := func(v float64) float64 {
		ratio := (v - yMin) / (yMax - yMin)
		if ratio < 0 {
			ratio = 0
		}
		if ratio > 1 {
			ratio = 1
		}
		return padT + plotH - ratio*plotH
	}

	var b strings.Builder
	writeSVGHeader(&b, totalW, totalH, th)

	if title != "" {
		fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="13.5" font-weight="500" fill="%s" text-anchor="middle" dominant-baseline="central">%s</text>`+"\n",
			fmtFloat(totalW*0.5), fmtFloat(18), xmlEscape(th.FontSans), xmlEscape(th.Text), xmlEscape(title))
	}

	// Horizontal gridlines & Y ticks.
	for i := 0; i <= ticks; i++ {
		val := yMin + (yMax-yMin)*float64(i)/float64(ticks)
		y := yToSVG(val)
		fmt.Fprintf(&b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="1" stroke-dasharray="3,3"/>`+"\n",
			fmtFloat(padL), fmtFloat(y), fmtFloat(padL+plotW), fmtFloat(y), xmlEscape(th.Border))
		fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="10.5" fill="%s" text-anchor="end" dominant-baseline="central">%s</text>`+"\n",
			fmtFloat(padL-8), fmtFloat(y), xmlEscape(th.FontMono), xmlEscape(th.TextMuted), fmtFloat(val))
	}

	// Axes.
	fmt.Fprintf(&b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
		fmtFloat(padL), fmtFloat(padT), fmtFloat(padL), fmtFloat(padT+plotH), xmlEscape(th.BorderStrong))
	fmt.Fprintf(&b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
		fmtFloat(padL), fmtFloat(padT+plotH), fmtFloat(padL+plotW), fmtFloat(padT+plotH), xmlEscape(th.BorderStrong))

	if yLabel != "" {
		fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="11" fill="%s" text-anchor="middle" transform="rotate(-90 %s %s)">%s</text>`+"\n",
			fmtFloat(16), fmtFloat(padT+plotH*0.5), xmlEscape(th.FontSans), xmlEscape(th.TextSecondary),
			fmtFloat(16), fmtFloat(padT+plotH*0.5), xmlEscape(yLabel))
	}

	slotW := plotW / float64(maxPts)
	// X labels.
	for i, lbl := range xLabels {
		cx := padL + (float64(i)+0.5)*slotW
		fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="11" fill="%s" text-anchor="middle" dominant-baseline="central">%s</text>`+"\n",
			fmtFloat(cx), fmtFloat(padT+plotH+18), xmlEscape(th.FontSans), xmlEscape(th.TextSecondary), xmlEscape(lbl))
	}

	// Count bar series for side-by-side grouping.
	barCount := 0
	for _, s := range series {
		if s.Kind == "bar" {
			barCount++
		}
	}

	barIdx := 0
	for si, s := range series {
		color := th.seriesColor(si)
		if s.Kind == "bar" {
			groupW := math.Min(slotW*0.64, 44*float64(barCount))
			bw := groupW / float64(barCount)
			for i, v := range s.Values {
				cx := padL + (float64(i)+0.5)*slotW
				bx := cx - groupW*0.5 + float64(barIdx)*bw
				by := yToSVG(v)
				baseY := yToSVG(math.Max(0, yMin))
				bh := math.Max(2, baseY-by)
				fmt.Fprintf(&b, `<rect x="%s" y="%s" width="%s" height="%s" rx="3" fill="%s" fill-opacity="0.88"/>`+"\n",
					fmtFloat(bx+1), fmtFloat(by), fmtFloat(math.Max(4, bw-2)), fmtFloat(bh), xmlEscape(color))
			}
			barIdx++
		} else {
			var pts []string
			for i, v := range s.Values {
				cx := padL + (float64(i)+0.5)*slotW
				cy := yToSVG(v)
				pts = append(pts, fmt.Sprintf("%s,%s", fmtFloat(cx), fmtFloat(cy)))
			}
			fmt.Fprintf(&b, `<polyline points="%s" fill="none" stroke="%s" stroke-width="2" stroke-linejoin="round" stroke-linecap="round"/>`+"\n",
				strings.Join(pts, " "), xmlEscape(color))
			for i, v := range s.Values {
				cx := padL + (float64(i)+0.5)*slotW
				cy := yToSVG(v)
				fmt.Fprintf(&b, `<circle cx="%s" cy="%s" r="3.5" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
					fmtFloat(cx), fmtFloat(cy), xmlEscape(color), xmlEscape(th.Background))
			}
		}
	}

	b.WriteString("</svg>")
	return b.String(), float32(totalW), float32(totalH), true
}

// --- Gantt Chart ---

type ganttTask struct {
	Section string
	Name    string
	Status  string // done, active, crit, ""
	Start   float64
	Dur     float64
}

func renderMermaidGantt(lines []string, th Theme) (string, float32, float32, bool) {
	th = th.normalized()
	title := ""
	curSection := ""
	var tasks []ganttTask
	cursor := 0.0

	for _, line := range lines {
		lower := strings.ToLower(line)
		switch {
		case strings.HasPrefix(lower, "title "):
			title = strings.TrimSpace(line[len("title "):])
		case strings.HasPrefix(lower, "dateformat ") || strings.HasPrefix(lower, "axisformat ") || strings.HasPrefix(lower, "excludes "):
			continue
		case strings.HasPrefix(lower, "section "):
			curSection = strings.TrimSpace(line[len("section "):])
		default:
			colon := strings.IndexByte(line, ':')
			if colon <= 0 {
				continue
			}
			name := strings.TrimSpace(line[:colon])
			meta := strings.Split(line[colon+1:], ",")
			status := ""
			dur := 2.0
			for _, tok := range meta {
				t := strings.TrimSpace(tok)
				tl := strings.ToLower(t)
				switch tl {
				case "done", "active", "crit":
					status = tl
				default:
					if d, ok := parseGanttDuration(tl); ok {
						dur = d
					}
				}
			}
			tasks = append(tasks, ganttTask{
				Section: curSection,
				Name:    name,
				Status:  status,
				Start:   cursor,
				Dur:     dur,
			})
			cursor += dur * 0.75
		}
	}
	if len(tasks) == 0 {
		return "", 0, 0, false
	}

	maxEnd := 1.0
	maxLblW := 90.0
	for _, t := range tasks {
		if t.Start+t.Dur > maxEnd {
			maxEnd = t.Start + t.Dur
		}
		if w := measureText(t.Name, 12); w > maxLblW {
			maxLblW = w
		}
	}
	if maxLblW > 180 {
		maxLblW = 180
	}

	const (
		padX   = 20.0
		padY   = 18.0
		rowH   = 28.0
		chartW = 360.0
	)
	titleH := 0.0
	if title != "" {
		titleH = 26.0
	}
	barX := padX + maxLblW + 16
	totalW := barX + chartW + padX
	totalH := padY*2 + titleH + float64(len(tasks))*rowH + 8

	var b strings.Builder
	writeSVGHeader(&b, totalW, totalH, th)

	if title != "" {
		fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="13.5" font-weight="500" fill="%s" text-anchor="middle" dominant-baseline="central">%s</text>`+"\n",
			fmtFloat(totalW*0.5), fmtFloat(padY+10), xmlEscape(th.FontSans), xmlEscape(th.Text), xmlEscape(title))
	}

	// Vertical gridlines.
	for i := 0; i <= 4; i++ {
		gx := barX + chartW*float64(i)/4.0
		fmt.Fprintf(&b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="1" stroke-dasharray="3,3"/>`+"\n",
			fmtFloat(gx), fmtFloat(padY+titleH), fmtFloat(gx), fmtFloat(totalH-padY), xmlEscape(th.Border))
	}

	sectionColor := make(map[string]int)
	nextColor := 0
	for i, t := range tasks {
		if _, ok := sectionColor[t.Section]; !ok {
			sectionColor[t.Section] = nextColor
			nextColor++
		}
		y := padY + titleH + float64(i)*rowH
		fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="12" fill="%s" text-anchor="end" dominant-baseline="central">%s</text>`+"\n",
			fmtFloat(barX-10), fmtFloat(y+rowH*0.5), xmlEscape(th.FontSans), xmlEscape(th.Text), xmlEscape(t.Name))

		bx := barX + (t.Start/maxEnd)*chartW
		bw := math.Max(14, (t.Dur/maxEnd)*chartW)
		fill := th.seriesColor(sectionColor[t.Section])
		opacity := "0.88"
		if t.Status == "done" {
			opacity = "0.45"
		}
		fmt.Fprintf(&b, `<rect x="%s" y="%s" width="%s" height="16" rx="4" fill="%s" fill-opacity="%s"/>`+"\n",
			fmtFloat(bx), fmtFloat(y+(rowH-16)*0.5), fmtFloat(bw), xmlEscape(fill), opacity)
	}

	b.WriteString("</svg>")
	return b.String(), float32(totalW), float32(totalH), true
}

func parseGanttDuration(s string) (float64, bool) {
	if len(s) < 2 {
		return 0, false
	}
	unit := s[len(s)-1]
	if unit != 'd' && unit != 'w' && unit != 'h' {
		return 0, false
	}
	n, err := strconv.ParseFloat(s[:len(s)-1], 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	switch unit {
	case 'w':
		return n * 7, true
	case 'h':
		return math.Max(0.5, n/24.0), true
	default:
		return n, true
	}
}

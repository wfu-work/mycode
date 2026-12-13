package diagram

import (
	"fmt"
	"math"
	"regexp"
	"strings"
)

type seqParticipant struct {
	ID    string
	Label string
	Actor bool
	x     float64
	w     float64
}

type seqEventKind int

const (
	seqMsg seqEventKind = iota
	seqNote
	seqFrameStart
	seqFrameElse
	seqFrameEnd
)

type seqEvent struct {
	Kind      seqEventKind
	From      string
	To        string
	Label     string
	Dotted    bool
	ArrowKind string // "solid", "open", "cross"
	NotePos   string // "left of", "right of", "over"
	NoteB     string // second participant for "over A,B"
	FrameKind string // "loop", "alt", "opt", "par", "rect", "critical"
}

var (
	reSeqPart = regexp.MustCompile(`(?i)^(participant|actor)\s+([^\s]+)(?:\s+as\s+(.+))?$`)
	reSeqMsg  = regexp.MustCompile(`^([^->:]+?)\s*(-->>|->>|-->|->|--x|-x|--\)|-\))\s*([+-]?)([^:]+?)\s*:\s*(.*)$`)
	reSeqNote = regexp.MustCompile(`(?i)^note\s+(left of|right of|over)\s+([^:]+?)\s*:\s*(.+)$`)
)

func renderMermaidSequence(lines []string, th Theme) (string, float32, float32, bool) {
	th = th.normalized()
	var parts []*seqParticipant
	partIdx := make(map[string]int)

	ensurePart := func(id, label string, actor bool) int {
		id = strings.TrimSpace(id)
		if idx, ok := partIdx[id]; ok {
			if label != "" && parts[idx].Label == parts[idx].ID {
				parts[idx].Label = label
			}
			if actor {
				parts[idx].Actor = true
			}
			return idx
		}
		if label == "" {
			label = id
		}
		idx := len(parts)
		parts = append(parts, &seqParticipant{ID: id, Label: label, Actor: actor})
		partIdx[id] = idx
		return idx
	}

	var events []seqEvent
	for _, line := range lines {
		lower := strings.ToLower(line)
		if lower == "autonumber" || strings.HasPrefix(lower, "activate ") || strings.HasPrefix(lower, "deactivate ") {
			continue
		}
		if m := reSeqPart.FindStringSubmatch(line); m != nil {
			actor := strings.EqualFold(m[1], "actor")
			id := strings.TrimSpace(m[2])
			lbl := strings.TrimSpace(m[3])
			ensurePart(id, lbl, actor)
			continue
		}
		if m := reSeqNote.FindStringSubmatch(line); m != nil {
			pos := strings.ToLower(m[1])
			targets := strings.Split(m[2], ",")
			a := strings.TrimSpace(targets[0])
			b := ""
			if len(targets) > 1 {
				b = strings.TrimSpace(targets[1])
			}
			ensurePart(a, a, false)
			if b != "" {
				ensurePart(b, b, false)
			}
			events = append(events, seqEvent{
				Kind:    seqNote,
				From:    a,
				NoteB:   b,
				NotePos: pos,
				Label:   strings.TrimSpace(m[3]),
			})
			continue
		}
		// Combined fragments: loop, alt, opt, par, critical, rect / else, and / end
		fields := strings.Fields(line)
		if len(fields) > 0 {
			kw := strings.ToLower(fields[0])
			switch kw {
			case "loop", "alt", "opt", "par", "critical", "rect":
				lbl := strings.TrimSpace(line[len(fields[0]):])
				events = append(events, seqEvent{Kind: seqFrameStart, FrameKind: kw, Label: lbl})
				continue
			case "else", "and":
				lbl := strings.TrimSpace(line[len(fields[0]):])
				events = append(events, seqEvent{Kind: seqFrameElse, FrameKind: kw, Label: lbl})
				continue
			case "end":
				events = append(events, seqEvent{Kind: seqFrameEnd})
				continue
			}
		}
		if m := reSeqMsg.FindStringSubmatch(line); m != nil {
			from := strings.TrimSpace(m[1])
			op := m[2]
			to := strings.TrimSpace(m[4])
			lbl := strings.TrimSpace(m[5])
			ensurePart(from, from, false)
			ensurePart(to, to, false)
			dotted := strings.HasPrefix(op, "--")
			ak := "solid"
			switch {
			case strings.HasSuffix(op, "x"):
				ak = "cross"
			case strings.HasSuffix(op, ")") || op == "->" || op == "-->":
				ak = "open"
			}
			events = append(events, seqEvent{
				Kind:      seqMsg,
				From:      from,
				To:        to,
				Label:     lbl,
				Dotted:    dotted,
				ArrowKind: ak,
			})
		}
	}

	if len(parts) == 0 {
		return "", 0, 0, false
	}

	const (
		padX      = 28.0
		padY      = 22.0
		headH     = 36.0
		minColGap = 140.0
		msgStep   = 44.0
		selfStep  = 52.0
		noteStep  = 40.0
		framePad  = 18.0
		fontSize  = 12.5
		labelSize = 11.5
		footerGap = 24.0
		selfLoopW = 46.0
	)

	// Measure participant boxes and required inter-column spacing based on message labels.
	for _, p := range parts {
		lines := splitLabelLines(p.Label)
		tw, _ := measureLines(lines, fontSize, 16)
		p.w = math.Max(88, tw+26)
	}

	colGaps := make([]float64, max(0, len(parts)-1))
	for i := range colGaps {
		colGaps[i] = math.Max(minColGap, (parts[i].w+parts[i+1].w)*0.5+36)
	}
	for _, ev := range events {
		if ev.Kind != seqMsg || ev.From == ev.To {
			continue
		}
		a, b := partIdx[ev.From], partIdx[ev.To]
		if a > b {
			a, b = b, a
		}
		span := b - a
		if span <= 0 {
			continue
		}
		needed := measureText(ev.Label, labelSize) + 44
		perGap := needed / float64(span)
		for i := a; i < b; i++ {
			if perGap > colGaps[i] {
				colGaps[i] = perGap
			}
		}
	}

	// Place participants horizontally.
	curX := padX + parts[0].w*0.5
	parts[0].x = curX
	for i := 1; i < len(parts); i++ {
		curX += colGaps[i-1]
		parts[i].x = curX
	}

	// Simulate vertical positions so we know exact frame rectangles and total height.
	type frameBox struct {
		kind   string
		label  string
		yStart float64
		yEnd   float64
		elses  []struct {
			y     float64
			label string
		}
		depth int
	}
	var openFrames []*frameBox
	var closedFrames []*frameBox

	curY := padY + headH + 22
	eventY := make([]float64, len(events))
	for i, ev := range events {
		switch ev.Kind {
		case seqFrameStart:
			fb := &frameBox{kind: ev.FrameKind, label: ev.Label, yStart: curY - 4, depth: len(openFrames)}
			openFrames = append(openFrames, fb)
			curY += 26
		case seqFrameElse:
			if len(openFrames) > 0 {
				top := openFrames[len(openFrames)-1]
				top.elses = append(top.elses, struct {
					y     float64
					label string
				}{y: curY, label: ev.Label})
				curY += 24
			}
		case seqFrameEnd:
			if len(openFrames) > 0 {
				top := openFrames[len(openFrames)-1]
				openFrames = openFrames[:len(openFrames)-1]
				top.yEnd = curY + 4
				closedFrames = append(closedFrames, top)
				curY += 16
			}
		case seqNote:
			eventY[i] = curY
			lines := splitLabelLines(ev.Label)
			curY += math.Max(noteStep, float64(len(lines))*16+22)
		case seqMsg:
			eventY[i] = curY
			if ev.From == ev.To {
				curY += selfStep
			} else {
				curY += msgStep
			}
		}
	}
	for len(openFrames) > 0 {
		top := openFrames[len(openFrames)-1]
		openFrames = openFrames[:len(openFrames)-1]
		top.yEnd = curY + 4
		closedFrames = append(closedFrames, top)
	}

	lifelineTop := padY + headH
	lifelineBot := curY + footerGap*0.5
	footerY := lifelineBot
	totalW := parts[len(parts)-1].x + parts[len(parts)-1].w*0.5 + padX + 24
	totalH := footerY + headH + padY

	var b strings.Builder
	writeSVGHeader(&b, totalW, totalH, th)
	writeArrowDefs(&b, th)

	// Lifelines (behind frames and messages).
	for _, p := range parts {
		fmt.Fprintf(&b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="1.1" stroke-dasharray="4,4"/>`+"\n",
			fmtFloat(p.x), fmtFloat(lifelineTop), fmtFloat(p.x), fmtFloat(lifelineBot), xmlEscape(th.Border))
	}

	// Combined fragment frames.
	leftEdge := parts[0].x - parts[0].w*0.5 - 8
	rightEdge := parts[len(parts)-1].x + parts[len(parts)-1].w*0.5 + 8
	for _, fb := range closedFrames {
		inset := float64(fb.depth) * 6
		fx := leftEdge + inset
		fw := (rightEdge - leftEdge) - inset*2
		fh := fb.yEnd - fb.yStart
		fmt.Fprintf(&b, `<rect x="%s" y="%s" width="%s" height="%s" rx="6" fill="%s" fill-opacity="0.35" stroke="%s" stroke-width="1.1"/>`+"\n",
			fmtFloat(fx), fmtFloat(fb.yStart), fmtFloat(fw), fmtFloat(fh),
			xmlEscape(th.SurfaceMuted), xmlEscape(th.BorderStrong))
		tagW := math.Max(42, measureText(fb.kind, 10.5)+16)
		fmt.Fprintf(&b, `<rect x="%s" y="%s" width="%s" height="19" rx="4" fill="%s" stroke="%s" stroke-width="1"/>`+"\n",
			fmtFloat(fx), fmtFloat(fb.yStart), fmtFloat(tagW), xmlEscape(th.Surface), xmlEscape(th.Border))
		fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="10.5" font-weight="500" fill="%s" text-anchor="middle" dominant-baseline="central">%s</text>`+"\n",
			fmtFloat(fx+tagW*0.5), fmtFloat(fb.yStart+9.5), xmlEscape(th.FontSans), xmlEscape(th.Text), xmlEscape(fb.kind))
		if fb.label != "" {
			fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="11" fill="%s" dominant-baseline="central">[%s]</text>`+"\n",
				fmtFloat(fx+tagW+8), fmtFloat(fb.yStart+9.5), xmlEscape(th.FontSans), xmlEscape(th.TextSecondary), xmlEscape(fb.label))
		}
		for _, el := range fb.elses {
			fmt.Fprintf(&b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="1" stroke-dasharray="4,3"/>`+"\n",
				fmtFloat(fx), fmtFloat(el.y), fmtFloat(fx+fw), fmtFloat(el.y), xmlEscape(th.BorderStrong))
			if el.label != "" {
				fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="11" fill="%s" dominant-baseline="central">[%s]</text>`+"\n",
					fmtFloat(fx+10), fmtFloat(el.y+12), xmlEscape(th.FontSans), xmlEscape(th.TextSecondary), xmlEscape(el.label))
			}
		}
	}

	// Participant header & footer boxes.
	drawPartBox := func(p *seqParticipant, y float64) {
		bx := p.x - p.w*0.5
		fmt.Fprintf(&b, `<rect x="%s" y="%s" width="%s" height="%s" rx="7" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
			fmtFloat(bx), fmtFloat(y), fmtFloat(p.w), fmtFloat(headH), xmlEscape(th.Surface), xmlEscape(th.BorderStrong))
		fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="%s" font-weight="500" fill="%s" text-anchor="middle" dominant-baseline="central">%s</text>`+"\n",
			fmtFloat(p.x), fmtFloat(y+headH*0.5), xmlEscape(th.FontSans), fmtFloat(fontSize), xmlEscape(th.Text), xmlEscape(p.Label))
	}
	for _, p := range parts {
		drawPartBox(p, padY)
		drawPartBox(p, footerY)
	}

	// Messages and Notes.
	for i, ev := range events {
		y := eventY[i]
		switch ev.Kind {
		case seqMsg:
			x1 := parts[partIdx[ev.From]].x
			x2 := parts[partIdx[ev.To]].x
			dash := ""
			if ev.Dotted {
				dash = ` stroke-dasharray="5,3"`
			}
			marker := ` marker-end="url(#arrow)"`
			switch ev.ArrowKind {
			case "open":
				marker = ` marker-end="url(#arrow-open)"`
			case "cross":
				marker = ` marker-end="url(#arrow-cross)"`
			}
			if ev.From == ev.To {
				d := fmt.Sprintf("M %s %s L %s %s L %s %s L %s %s",
					fmtFloat(x1), fmtFloat(y+10),
					fmtFloat(x1+selfLoopW), fmtFloat(y+10),
					fmtFloat(x1+selfLoopW), fmtFloat(y+32),
					fmtFloat(x1+2), fmtFloat(y+32))
				fmt.Fprintf(&b, `<path d="%s" fill="none" stroke="%s" stroke-width="1.4"%s%s/>`+"\n",
					d, xmlEscape(th.BorderStrong), dash, marker)
				if ev.Label != "" {
					fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="%s" fill="%s" dominant-baseline="central">%s</text>`+"\n",
						fmtFloat(x1+selfLoopW+8), fmtFloat(y+21), xmlEscape(th.FontSans), fmtFloat(labelSize), xmlEscape(th.Text), xmlEscape(ev.Label))
				}
			} else {
				ay := y + 18
				fmt.Fprintf(&b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="1.4"%s%s/>`+"\n",
					fmtFloat(x1), fmtFloat(ay), fmtFloat(x2), fmtFloat(ay), xmlEscape(th.BorderStrong), dash, marker)
				if ev.Label != "" {
					midX := (x1 + x2) * 0.5
					fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="%s" fill="%s" text-anchor="middle" dominant-baseline="central">%s</text>`+"\n",
						fmtFloat(midX), fmtFloat(ay-11), xmlEscape(th.FontSans), fmtFloat(labelSize), xmlEscape(th.Text), xmlEscape(ev.Label))
				}
			}
		case seqNote:
			lines := splitLabelLines(ev.Label)
			tw, thTxt := measureLines(lines, 11.5, 15.5)
			nw := math.Max(80, tw+20)
			nh := math.Max(26, thTxt+12)
			ax := parts[partIdx[ev.From]].x
			var nx float64
			switch ev.NotePos {
			case "left of":
				nx = ax - nw - 14
			case "right of":
				nx = ax + 14
			default:
				if ev.NoteB != "" {
					bx := parts[partIdx[ev.NoteB]].x
					minX, maxX := math.Min(ax, bx), math.Max(ax, bx)
					nw = math.Max(nw, maxX-minX+30)
					nx = (minX+maxX)*0.5 - nw*0.5
				} else {
					nx = ax - nw*0.5
				}
			}
			if nx < 8 {
				nx = 8
			}
			fmt.Fprintf(&b, `<rect x="%s" y="%s" width="%s" height="%s" rx="6" fill="%s" stroke="%s" stroke-width="1"/>`+"\n",
				fmtFloat(nx), fmtFloat(y), fmtFloat(nw), fmtFloat(nh), xmlEscape(th.SurfaceMuted), xmlEscape(th.Border))
			startY := y + nh*0.5 - float64(len(lines)-1)*15.5*0.5
			for li, l := range lines {
				fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="11.5" fill="%s" text-anchor="middle" dominant-baseline="central">%s</text>`+"\n",
					fmtFloat(nx+nw*0.5), fmtFloat(startY+float64(li)*15.5), xmlEscape(th.FontSans), xmlEscape(th.TextSecondary), xmlEscape(l))
			}
		}
	}

	b.WriteString("</svg>")
	return b.String(), float32(totalW), float32(totalH), true
}

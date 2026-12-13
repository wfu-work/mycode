package diagram

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

type graphDir int

const (
	dirTB graphDir = iota
	dirBT
	dirLR
	dirRL
)

type nodeShape int

const (
	shapeRect nodeShape = iota
	shapeRounded
	shapeStadium
	shapeDiamond
	shapeCircle
	shapeCylinder
	shapeSubroutine
	shapeHexagon
	shapeStart // filled small circle for stateDiagram [*]
	shapeEnd   // bullseye for stateDiagram [*]
	shapeBoxSections
)

type edgeStyle int

const (
	edgeSolid edgeStyle = iota
	edgeDotted
	edgeThick
)

type edgeArrow int

const (
	arrowEnd edgeArrow = iota
	arrowNone
	arrowBoth
	arrowHollowEnd
	arrowHollowStart
	arrowDiamondStart
	arrowOpenDiamondStart
	arrowOpenEnd
)

type graphNode struct {
	ID       string
	Label    string
	Shape    nodeShape
	Sections [][]string // for classDiagram / erDiagram compartments
	Subgraph string

	// computed layout fields
	rank  int
	order int
	x, y  float64
	w, h  float64
}

type graphEdge struct {
	From  string
	To    string
	Label string
	Style edgeStyle
	Arrow edgeArrow
}

type graphSubgraph struct {
	ID    string
	Title string
	Nodes []string
}

type layoutGraph struct {
	Dir       graphDir
	Nodes     []*graphNode
	NodeByID  map[string]*graphNode
	Edges     []graphEdge
	Subgraphs []*graphSubgraph
}

func newLayoutGraph(dir graphDir) *layoutGraph {
	return &layoutGraph{
		Dir:      dir,
		NodeByID: make(map[string]*graphNode),
	}
}

func (g *layoutGraph) ensureNode(id, label string, shape nodeShape) *graphNode {
	if n, ok := g.NodeByID[id]; ok {
		if label != "" && (n.Label == "" || n.Label == n.ID) {
			n.Label = label
		}
		if shape != shapeRect && n.Shape == shapeRect {
			n.Shape = shape
		}
		return n
	}
	if label == "" {
		label = id
	}
	n := &graphNode{
		ID:    id,
		Label: label,
		Shape: shape,
	}
	g.NodeByID[id] = n
	g.Nodes = append(g.Nodes, n)
	return n
}

func (g *layoutGraph) renderSVG(th Theme) (string, float32, float32, bool) {
	if len(g.Nodes) == 0 {
		return "", 0, 0, false
	}
	th = th.normalized()

	const (
		fontSize   = 12.5
		lineHeight = 17.0
		secFont    = 11.5
		secLineH   = 16.0
		padX       = 28.0
		padY       = 24.0
		rankGap    = 58.0
		nodeGap    = 32.0
	)

	// 1. Measure every node's box size.
	for _, n := range g.Nodes {
		switch n.Shape {
		case shapeStart, shapeEnd:
			n.w, n.h = 22, 22
		case shapeBoxSections:
			titleW := measureText(n.Label, fontSize) + 28
			maxW := math.Max(110, titleW)
			totalH := 30.0
			for _, sec := range n.Sections {
				if len(sec) == 0 {
					continue
				}
				totalH += 10
				for _, line := range sec {
					if lw := measureText(line, secFont) + 24; lw > maxW {
						maxW = lw
					}
					totalH += secLineH
				}
			}
			n.w, n.h = maxW, math.Max(40, totalH)
		default:
			lines := splitLabelLines(n.Label)
			tw, thText := measureLines(lines, fontSize, lineHeight)
			n.w = math.Max(76, tw+28)
			n.h = math.Max(36, thText+18)
			switch n.Shape {
			case shapeDiamond:
				n.w = math.Max(92, tw+46)
				n.h = math.Max(52, thText+30)
			case shapeCircle:
				d := math.Max(52, math.Max(tw, thText)+26)
				n.w, n.h = d, d
			case shapeCylinder:
				n.h += 14
			case shapeHexagon:
				n.w += 22
			case shapeSubroutine:
				n.w += 18
			}
		}
	}

	// 2. Assign topological ranks via cycle-safe longest-path relaxation.
	adj := make(map[string][]string, len(g.Nodes))
	inDeg := make(map[string]int, len(g.Nodes))
	for _, n := range g.Nodes {
		inDeg[n.ID] = 0
	}
	for _, e := range g.Edges {
		if e.From == e.To {
			continue
		}
		adj[e.From] = append(adj[e.From], e.To)
		inDeg[e.To]++
	}

	// Kahn's algorithm with deterministic declaration order; break remaining cycles greedily.
	visited := make(map[string]bool, len(g.Nodes))
	topo := make([]*graphNode, 0, len(g.Nodes))
	queue := make([]*graphNode, 0, len(g.Nodes))
	for _, n := range g.Nodes {
		if inDeg[n.ID] == 0 {
			queue = append(queue, n)
			visited[n.ID] = true
		}
	}
	for len(topo) < len(g.Nodes) {
		if len(queue) == 0 {
			for _, n := range g.Nodes {
				if !visited[n.ID] {
					queue = append(queue, n)
					visited[n.ID] = true
					break
				}
			}
		}
		cur := queue[0]
		queue = queue[1:]
		topo = append(topo, cur)
		for _, nxtID := range adj[cur.ID] {
			inDeg[nxtID]--
			if inDeg[nxtID] <= 0 && !visited[nxtID] {
				visited[nxtID] = true
				queue = append(queue, g.NodeByID[nxtID])
			}
		}
	}

	topoPos := make(map[string]int, len(topo))
	for i, n := range topo {
		topoPos[n.ID] = i
		n.rank = 0
	}
	for _, n := range topo {
		for _, nxtID := range adj[n.ID] {
			// Only push rank forward along DAG edges (ignore back-edges).
			if topoPos[nxtID] > topoPos[n.ID] {
				nxt := g.NodeByID[nxtID]
				if nxt.rank < n.rank+1 {
					nxt.rank = n.rank + 1
				}
			}
		}
	}

	maxRank := 0
	for _, n := range g.Nodes {
		if n.rank > maxRank {
			maxRank = n.rank
		}
	}

	layers := make([][]*graphNode, maxRank+1)
	for _, n := range g.Nodes {
		layers[n.rank] = append(layers[n.rank], n)
	}

	// 3. Light barycenter crossing reduction (2 sweeps).
	preds := make(map[string][]string, len(g.Nodes))
	for _, e := range g.Edges {
		if e.From != e.To && topoPos[e.To] > topoPos[e.From] {
			preds[e.To] = append(preds[e.To], e.From)
		}
	}
	for pass := 0; pass < 2; pass++ {
		for r := 1; r <= maxRank; r++ {
			prevPos := make(map[string]float64, len(layers[r-1]))
			for i, pn := range layers[r-1] {
				prevPos[pn.ID] = float64(i)
			}
			bary := make(map[string]float64, len(layers[r]))
			for i, n := range layers[r] {
				ps := preds[n.ID]
				if len(ps) == 0 {
					bary[n.ID] = float64(i)
					continue
				}
				var sum float64
				var cnt float64
				for _, pid := range ps {
					if v, ok := prevPos[pid]; ok {
						sum += v
						cnt++
					}
				}
				if cnt > 0 {
					bary[n.ID] = sum / cnt
				} else {
					bary[n.ID] = float64(i)
				}
			}
			sort.SliceStable(layers[r], func(i, j int) bool {
				return bary[layers[r][i].ID] < bary[layers[r][j].ID]
			})
		}
	}

	// 4. Compute coordinates for TB/BT vs LR/RL.
	horiz := g.Dir == dirLR || g.Dir == dirRL
	reversed := g.Dir == dirBT || g.Dir == dirRL

	// Extra room if subgraphs exist.
	sgExtra := 0.0
	if len(g.Subgraphs) > 0 {
		sgExtra = 26.0
	}

	layerSizes := make([]float64, maxRank+1) // primary axis thickness per layer
	layerSpans := make([]float64, maxRank+1) // cross axis total span per layer
	maxSpan := 0.0

	for r, layer := range layers {
		var span float64
		var thick float64
		for i, n := range layer {
			if horiz {
				if n.w > thick {
					thick = n.w
				}
				span += n.h
			} else {
				if n.h > thick {
					thick = n.h
				}
				span += n.w
			}
			if i > 0 {
				span += nodeGap
			}
		}
		layerSizes[r] = thick
		layerSpans[r] = span
		if span > maxSpan {
			maxSpan = span
		}
	}

	// Calculate total primary length.
	totalPrimary := 0.0
	for r := 0; r <= maxRank; r++ {
		totalPrimary += layerSizes[r]
		if r < maxRank {
			totalPrimary += rankGap
		}
	}

	// Place nodes centered on the cross axis.
	cursor := 0.0
	for idx := 0; idx <= maxRank; idx++ {
		r := idx
		if reversed {
			r = maxRank - idx
		}
		layer := layers[r]
		crossCursor := (maxSpan - layerSpans[r]) * 0.5
		for _, n := range layer {
			if horiz {
				n.x = padX + sgExtra + cursor + (layerSizes[r]-n.w)*0.5
				n.y = padY + sgExtra + crossCursor
				crossCursor += n.h + nodeGap
			} else {
				n.x = padX + sgExtra + crossCursor
				n.y = padY + sgExtra + cursor + (layerSizes[r]-n.h)*0.5
				crossCursor += n.w + nodeGap
			}
		}
		cursor += layerSizes[r] + rankGap
	}

	var totalW, totalH float64
	if horiz {
		totalW = padX*2 + sgExtra*2 + totalPrimary
		totalH = padY*2 + sgExtra*2 + maxSpan
	} else {
		totalW = padX*2 + sgExtra*2 + maxSpan
		totalH = padY*2 + sgExtra*2 + totalPrimary
	}
	if totalW < 180 {
		totalW = 180
	}
	if totalH < 100 {
		totalH = 100
	}

	// 5. Render SVG.
	var b strings.Builder
	writeSVGHeader(&b, totalW, totalH, th)
	writeArrowDefs(&b, th)

	// Subgraph bounding boxes (drawn behind edges & nodes).
	for _, sg := range g.Subgraphs {
		minX, minY := math.MaxFloat64, math.MaxFloat64
		maxX, maxY := -math.MaxFloat64, -math.MaxFloat64
		count := 0
		for _, nid := range sg.Nodes {
			n, ok := g.NodeByID[nid]
			if !ok {
				continue
			}
			count++
			if n.x < minX {
				minX = n.x
			}
			if n.y < minY {
				minY = n.y
			}
			if n.x+n.w > maxX {
				maxX = n.x + n.w
			}
			if n.y+n.h > maxY {
				maxY = n.y + n.h
			}
		}
		if count == 0 {
			continue
		}
		boxX := minX - 16
		boxY := minY - 30
		boxW := (maxX - minX) + 32
		boxH := (maxY - minY) + 46
		fmt.Fprintf(&b, `<rect x="%s" y="%s" width="%s" height="%s" rx="10" fill="%s" stroke="%s" stroke-width="1" stroke-dasharray="4,3"/>`+"\n",
			fmtFloat(boxX), fmtFloat(boxY), fmtFloat(boxW), fmtFloat(boxH),
			xmlEscape(th.SurfaceMuted), xmlEscape(th.Border))
		if sg.Title != "" {
			fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="11.5" font-weight="500" fill="%s">%s</text>`+"\n",
				fmtFloat(boxX+12), fmtFloat(boxY+18), xmlEscape(th.FontSans), xmlEscape(th.TextSecondary), xmlEscape(sg.Title))
		}
	}

	// Edges.
	for _, e := range g.Edges {
		from, ok1 := g.NodeByID[e.From]
		to, ok2 := g.NodeByID[e.To]
		if !ok1 || !ok2 {
			continue
		}
		drawGraphEdge(&b, from, to, e, horiz, th)
	}

	// Nodes.
	for _, n := range g.Nodes {
		drawGraphNode(&b, n, fontSize, lineHeight, secFont, secLineH, th)
	}

	b.WriteString("</svg>")
	return b.String(), float32(totalW), float32(totalH), true
}

func drawGraphEdge(b *strings.Builder, from, to *graphNode, e graphEdge, horiz bool, th Theme) {
	stroke := th.BorderStrong
	sw := "1.4"
	dash := ""
	switch e.Style {
	case edgeDotted:
		dash = ` stroke-dasharray="4,3"`
	case edgeThick:
		sw = "2.4"
	}

	markerEnd := ""
	markerStart := ""
	switch e.Arrow {
	case arrowEnd:
		markerEnd = ` marker-end="url(#arrow)"`
	case arrowOpenEnd:
		markerEnd = ` marker-end="url(#arrow-open)"`
	case arrowBoth:
		markerStart = ` marker-start="url(#arrow)"`
		markerEnd = ` marker-end="url(#arrow)"`
	case arrowHollowEnd:
		markerEnd = ` marker-end="url(#arrow-hollow)"`
	case arrowHollowStart:
		markerStart = ` marker-start="url(#arrow-hollow)"`
	case arrowDiamondStart:
		markerStart = ` marker-start="url(#arrow-diamond)"`
	case arrowOpenDiamondStart:
		markerStart = ` marker-start="url(#arrow-diamond-open)"`
	}

	var pathD string
	var midX, midY float64

	if from.ID == to.ID {
		// Self-loop on the right edge of the node.
		sx := from.x + from.w
		sy := from.y + from.h*0.3
		ex := from.x + from.w
		ey := from.y + from.h*0.7
		cx := sx + 34
		pathD = fmt.Sprintf("M %s %s C %s %s, %s %s, %s %s",
			fmtFloat(sx), fmtFloat(sy), fmtFloat(cx), fmtFloat(sy-14), fmtFloat(cx), fmtFloat(ey+14), fmtFloat(ex), fmtFloat(ey))
		midX = cx + 6
		midY = from.y + from.h*0.5
	} else {
		fcx, fcy := from.x+from.w*0.5, from.y+from.h*0.5
		tcx, tcy := to.x+to.w*0.5, to.y+to.h*0.5
		dx, dy := tcx-fcx, tcy-fcy

		var sx, sy, ex, ey float64
		if horiz {
			if dx >= 0 {
				sx, sy = from.x+from.w, fcy
				ex, ey = to.x, tcy
			} else {
				sx, sy = from.x, fcy
				ex, ey = to.x+to.w, tcy
			}
			// Back-edge curve above nodes if pointing backwards or same layer.
			if math.Abs(dx) < 8 {
				sx, sy = fcx, from.y+from.h
				ex, ey = tcx, to.y
				if dy < 0 {
					sy, ey = from.y, to.y+to.h
				}
				cpx := (sx+ex)*0.5 + 24
				cpy := (sy + ey) * 0.5
				pathD = fmt.Sprintf("M %s %s Q %s %s %s %s", fmtFloat(sx), fmtFloat(sy), fmtFloat(cpx), fmtFloat(cpy), fmtFloat(ex), fmtFloat(ey))
				midX, midY = cpx, cpy
			} else {
				c1x := sx + (ex-sx)*0.45
				c2x := ex - (ex-sx)*0.45
				if dx < 0 {
					// Back-edge: arc slightly over/under to avoid intersecting intermediate boxes.
					lift := math.Min(from.y, to.y) - 24
					pathD = fmt.Sprintf("M %s %s C %s %s, %s %s, %s %s",
						fmtFloat(sx), fmtFloat(sy), fmtFloat(sx-22), fmtFloat(lift), fmtFloat(ex+22), fmtFloat(lift), fmtFloat(ex), fmtFloat(ey))
					midX = (sx + ex) * 0.5
					midY = lift
				} else {
					pathD = fmt.Sprintf("M %s %s C %s %s, %s %s, %s %s",
						fmtFloat(sx), fmtFloat(sy), fmtFloat(c1x), fmtFloat(sy), fmtFloat(c2x), fmtFloat(ey), fmtFloat(ex), fmtFloat(ey))
					midX = (sx + ex) * 0.5
					midY = (sy + ey) * 0.5
				}
			}
		} else {
			if dy >= 0 {
				sx, sy = fcx, from.y+from.h
				ex, ey = tcx, to.y
			} else {
				sx, sy = fcx, from.y
				ex, ey = tcx, to.y+to.h
			}
			if math.Abs(dy) < 8 {
				if dx >= 0 {
					sx, sy = from.x+from.w, fcy
					ex, ey = to.x, tcy
				} else {
					sx, sy = from.x, fcy
					ex, ey = to.x+to.w, tcy
				}
				pathD = fmt.Sprintf("M %s %s L %s %s", fmtFloat(sx), fmtFloat(sy), fmtFloat(ex), fmtFloat(ey))
				midX, midY = (sx+ex)*0.5, (sy+ey)*0.5-10
			} else if dy < 0 {
				// Back-edge: arc cleanly to the right side of the graph.
				sideX := math.Max(from.x+from.w, to.x+to.w) + 30
				sx, sy = from.x+from.w, fcy
				ex, ey = to.x+to.w, tcy
				pathD = fmt.Sprintf("M %s %s C %s %s, %s %s, %s %s",
					fmtFloat(sx), fmtFloat(sy), fmtFloat(sideX), fmtFloat(sy), fmtFloat(sideX), fmtFloat(ey), fmtFloat(ex), fmtFloat(ey))
				midX = sideX - 4
				midY = (sy + ey) * 0.5
			} else {
				c1y := sy + (ey-sy)*0.45
				c2y := ey - (ey-sy)*0.45
				pathD = fmt.Sprintf("M %s %s C %s %s, %s %s, %s %s",
					fmtFloat(sx), fmtFloat(sy), fmtFloat(sx), fmtFloat(c1y), fmtFloat(ex), fmtFloat(c2y), fmtFloat(ex), fmtFloat(ey))
				midX = (sx + ex) * 0.5
				midY = (sy + ey) * 0.5
			}
		}
	}

	fmt.Fprintf(b, `<path d="%s" fill="none" stroke="%s" stroke-width="%s"%s%s%s/>`+"\n",
		pathD, xmlEscape(stroke), sw, dash, markerStart, markerEnd)

	if strings.TrimSpace(e.Label) != "" {
		lbl := strings.TrimSpace(e.Label)
		lw := measureText(lbl, 11) + 12
		lh := 18.0
		fmt.Fprintf(b, `<rect x="%s" y="%s" width="%s" height="%s" rx="5" fill="%s" stroke="%s" stroke-width="0.8"/>`+"\n",
			fmtFloat(midX-lw*0.5), fmtFloat(midY-lh*0.5), fmtFloat(lw), fmtFloat(lh),
			xmlEscape(th.Background), xmlEscape(th.Border))
		fmt.Fprintf(b, `<text x="%s" y="%s" font-family="%s" font-size="11" fill="%s" text-anchor="middle" dominant-baseline="central">%s</text>`+"\n",
			fmtFloat(midX), fmtFloat(midY), xmlEscape(th.FontSans), xmlEscape(th.TextSecondary), xmlEscape(lbl))
	}
}

func drawGraphNode(b *strings.Builder, n *graphNode, fontSize, lineHeight, secFont, secLineH float64, th Theme) {
	cx := n.x + n.w*0.5
	cy := n.y + n.h*0.5

	switch n.Shape {
	case shapeStart:
		fmt.Fprintf(b, `<circle cx="%s" cy="%s" r="8" fill="%s"/>`+"\n", fmtFloat(cx), fmtFloat(cy), xmlEscape(th.Text))
		return
	case shapeEnd:
		fmt.Fprintf(b, `<circle cx="%s" cy="%s" r="9.5" fill="none" stroke="%s" stroke-width="1.6"/>`+"\n", fmtFloat(cx), fmtFloat(cy), xmlEscape(th.Text))
		fmt.Fprintf(b, `<circle cx="%s" cy="%s" r="5" fill="%s"/>`+"\n", fmtFloat(cx), fmtFloat(cy), xmlEscape(th.Text))
		return
	case shapeBoxSections:
		fmt.Fprintf(b, `<rect x="%s" y="%s" width="%s" height="%s" rx="8" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
			fmtFloat(n.x), fmtFloat(n.y), fmtFloat(n.w), fmtFloat(n.h), xmlEscape(th.Surface), xmlEscape(th.BorderStrong))
		// Header background strip.
		fmt.Fprintf(b, `<rect x="%s" y="%s" width="%s" height="28" rx="8" fill="%s"/>`+"\n",
			fmtFloat(n.x+0.6), fmtFloat(n.y+0.6), fmtFloat(n.w-1.2), xmlEscape(th.SurfaceMuted))
		fmt.Fprintf(b, `<text x="%s" y="%s" font-family="%s" font-size="%s" font-weight="500" fill="%s" text-anchor="middle" dominant-baseline="central">%s</text>`+"\n",
			fmtFloat(cx), fmtFloat(n.y+15), xmlEscape(th.FontSans), fmtFloat(fontSize), xmlEscape(th.Text), xmlEscape(n.Label))
		curY := n.y + 29
		for _, sec := range n.Sections {
			if len(sec) == 0 {
				continue
			}
			fmt.Fprintf(b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="1"/>`+"\n",
				fmtFloat(n.x), fmtFloat(curY), fmtFloat(n.x+n.w), fmtFloat(curY), xmlEscape(th.Border))
			curY += 6
			for _, line := range sec {
				fmt.Fprintf(b, `<text x="%s" y="%s" font-family="%s" font-size="%s" fill="%s" dominant-baseline="central">%s</text>`+"\n",
					fmtFloat(n.x+10), fmtFloat(curY+secLineH*0.5), xmlEscape(th.FontMono), fmtFloat(secFont), xmlEscape(th.TextSecondary), xmlEscape(line))
				curY += secLineH
			}
			curY += 4
		}
		return
	case shapeDiamond:
		pts := fmt.Sprintf("%s,%s %s,%s %s,%s %s,%s",
			fmtFloat(cx), fmtFloat(n.y),
			fmtFloat(n.x+n.w), fmtFloat(cy),
			fmtFloat(cx), fmtFloat(n.y+n.h),
			fmtFloat(n.x), fmtFloat(cy))
		fmt.Fprintf(b, `<polygon points="%s" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
			pts, xmlEscape(th.Surface), xmlEscape(th.BorderStrong))
	case shapeCircle:
		r := n.w * 0.5
		fmt.Fprintf(b, `<circle cx="%s" cy="%s" r="%s" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
			fmtFloat(cx), fmtFloat(cy), fmtFloat(r), xmlEscape(th.Surface), xmlEscape(th.BorderStrong))
	case shapeStadium:
		fmt.Fprintf(b, `<rect x="%s" y="%s" width="%s" height="%s" rx="%s" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
			fmtFloat(n.x), fmtFloat(n.y), fmtFloat(n.w), fmtFloat(n.h), fmtFloat(n.h*0.5), xmlEscape(th.Surface), xmlEscape(th.BorderStrong))
	case shapeCylinder:
		ry := 7.0
		fmt.Fprintf(b, `<path d="M %s %s L %s %s A %s %s 0 0 0 %s %s L %s %s" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
			fmtFloat(n.x), fmtFloat(n.y+ry),
			fmtFloat(n.x), fmtFloat(n.y+n.h-ry),
			fmtFloat(n.w*0.5), fmtFloat(ry),
			fmtFloat(n.x+n.w), fmtFloat(n.y+n.h-ry),
			fmtFloat(n.x+n.w), fmtFloat(n.y+ry),
			xmlEscape(th.Surface), xmlEscape(th.BorderStrong))
		fmt.Fprintf(b, `<ellipse cx="%s" cy="%s" rx="%s" ry="%s" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
			fmtFloat(cx), fmtFloat(n.y+ry), fmtFloat(n.w*0.5), fmtFloat(ry), xmlEscape(th.SurfaceMuted), xmlEscape(th.BorderStrong))
	case shapeHexagon:
		dx := 12.0
		pts := fmt.Sprintf("%s,%s %s,%s %s,%s %s,%s %s,%s %s,%s",
			fmtFloat(n.x+dx), fmtFloat(n.y),
			fmtFloat(n.x+n.w-dx), fmtFloat(n.y),
			fmtFloat(n.x+n.w), fmtFloat(cy),
			fmtFloat(n.x+n.w-dx), fmtFloat(n.y+n.h),
			fmtFloat(n.x+dx), fmtFloat(n.y+n.h),
			fmtFloat(n.x), fmtFloat(cy))
		fmt.Fprintf(b, `<polygon points="%s" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
			pts, xmlEscape(th.Surface), xmlEscape(th.BorderStrong))
	case shapeSubroutine:
		fmt.Fprintf(b, `<rect x="%s" y="%s" width="%s" height="%s" rx="4" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
			fmtFloat(n.x), fmtFloat(n.y), fmtFloat(n.w), fmtFloat(n.h), xmlEscape(th.Surface), xmlEscape(th.BorderStrong))
		fmt.Fprintf(b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="1.1"/>`+"\n",
			fmtFloat(n.x+7), fmtFloat(n.y), fmtFloat(n.x+7), fmtFloat(n.y+n.h), xmlEscape(th.BorderStrong))
		fmt.Fprintf(b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="1.1"/>`+"\n",
			fmtFloat(n.x+n.w-7), fmtFloat(n.y), fmtFloat(n.x+n.w-7), fmtFloat(n.y+n.h), xmlEscape(th.BorderStrong))
	case shapeRounded:
		fmt.Fprintf(b, `<rect x="%s" y="%s" width="%s" height="%s" rx="10" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
			fmtFloat(n.x), fmtFloat(n.y), fmtFloat(n.w), fmtFloat(n.h), xmlEscape(th.Surface), xmlEscape(th.BorderStrong))
	default:
		fmt.Fprintf(b, `<rect x="%s" y="%s" width="%s" height="%s" rx="6" fill="%s" stroke="%s" stroke-width="1.2"/>`+"\n",
			fmtFloat(n.x), fmtFloat(n.y), fmtFloat(n.w), fmtFloat(n.h), xmlEscape(th.Surface), xmlEscape(th.BorderStrong))
	}

	// Centered multi-line label.
	lines := splitLabelLines(n.Label)
	startY := cy - float64(len(lines)-1)*lineHeight*0.5
	if n.Shape == shapeCylinder {
		startY += 4
	}
	for i, line := range lines {
		fmt.Fprintf(b, `<text x="%s" y="%s" font-family="%s" font-size="%s" fill="%s" text-anchor="middle" dominant-baseline="central">%s</text>`+"\n",
			fmtFloat(cx), fmtFloat(startY+float64(i)*lineHeight), xmlEscape(th.FontSans), fmtFloat(fontSize), xmlEscape(th.Text), xmlEscape(line))
	}
}

package diagram

import (
	"regexp"
	"strings"
)

var (
	reDOTHeader   = regexp.MustCompile(`(?is)^\s*(?:strict\s+)?(di)?graph\b[^{]*\{(.*)\}\s*$`)
	reDOTAttrList = regexp.MustCompile(`\[([^\]]*)\]`)
	reDOTAttrKV   = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\s*=\s*("[^"]*"|[^,\s;\]]+)`)
)

// RenderDOT renders common Graphviz digraph/graph code blocks into theme-aware
// SVG via the shared layered layout engine.
func RenderDOT(src string, th Theme) (string, float32, float32, bool) {
	m := reDOTHeader.FindStringSubmatch(src)
	if m == nil {
		return "", 0, 0, false
	}
	directed := strings.EqualFold(m[1], "di")
	body := stripDOTComments(m[2])

	g := newLayoutGraph(dirTB)
	arrow := arrowNone
	if directed {
		arrow = arrowEnd
	}

	var sgStack []*graphSubgraph
	addToSG := func(id string) {
		if len(sgStack) == 0 {
			return
		}
		sg := sgStack[len(sgStack)-1]
		for _, ex := range sg.Nodes {
			if ex == id {
				return
			}
		}
		sg.Nodes = append(sg.Nodes, id)
	}

	// Tokenize statements across newlines and semicolons while handling subgraph braces.
	body = strings.ReplaceAll(body, "{", " {\n")
	body = strings.ReplaceAll(body, "}", "\n}\n")
	for _, rawLine := range strings.Split(body, "\n") {
		for _, stmt := range splitOutsideQuotes(rawLine, ';') {
			s := strings.TrimSpace(stmt)
			if s == "" {
				continue
			}
			lower := strings.ToLower(s)
			if strings.HasPrefix(lower, "subgraph ") && strings.HasSuffix(s, "{") {
				name := strings.TrimSpace(strings.TrimSuffix(s[len("subgraph "):], "{"))
				name = unquoteMermaid(name)
				sg := &graphSubgraph{ID: name, Title: strings.TrimPrefix(name, "cluster_")}
				g.Subgraphs = append(g.Subgraphs, sg)
				sgStack = append(sgStack, sg)
				continue
			}
			if s == "}" {
				if len(sgStack) > 0 {
					sgStack = sgStack[:len(sgStack)-1]
				}
				continue
			}

			// Graph-level attributes like rankdir=LR or label="Cluster".
			if strings.HasPrefix(lower, "rankdir") {
				attrs := parseDOTAttrs(s)
				switch strings.ToUpper(attrs["rankdir"]) {
				case "LR":
					g.Dir = dirLR
				case "RL":
					g.Dir = dirRL
				case "BT":
					g.Dir = dirBT
				case "TB":
					g.Dir = dirTB
				}
				continue
			}
			if strings.HasPrefix(lower, "label") && strings.Contains(s, "=") && !strings.Contains(s, "->") && !strings.Contains(s, "--") {
				if len(sgStack) > 0 {
					attrs := parseDOTAttrs(s)
					if lbl := attrs["label"]; lbl != "" {
						sgStack[len(sgStack)-1].Title = lbl
					}
				}
				continue
			}
			if strings.HasPrefix(lower, "node ") || strings.HasPrefix(lower, "edge ") || strings.HasPrefix(lower, "graph ") ||
				strings.HasPrefix(lower, "node[") || strings.HasPrefix(lower, "edge[") || strings.HasPrefix(lower, "graph[") {
				continue
			}

			attrs := map[string]string{}
			clean := reDOTAttrList.ReplaceAllStringFunc(s, func(block string) string {
				for k, v := range parseDOTAttrs(block) {
					attrs[k] = v
				}
				return ""
			})
			clean = strings.TrimSpace(clean)
			if clean == "" {
				continue
			}

			op := "->"
			if !strings.Contains(clean, "->") && strings.Contains(clean, "--") {
				op = "--"
			}
			if strings.Contains(clean, op) {
				parts := strings.Split(clean, op)
				var prev string
				for idx, p := range parts {
					id := unquoteMermaid(strings.TrimSpace(p))
					if id == "" {
						continue
					}
					g.ensureNode(id, id, shapeRect)
					addToSG(id)
					if idx > 0 && prev != "" {
						st := edgeSolid
						if strings.EqualFold(attrs["style"], "dashed") || strings.EqualFold(attrs["style"], "dotted") {
							st = edgeDotted
						}
						g.Edges = append(g.Edges, graphEdge{
							From:  prev,
							To:    id,
							Label: attrs["label"],
							Style: st,
							Arrow: arrow,
						})
					}
					prev = id
				}
				continue
			}

			// Standalone node declaration.
			if !strings.Contains(clean, "=") {
				id := unquoteMermaid(clean)
				if id != "" {
					lbl := attrs["label"]
					if lbl == "" {
						lbl = id
					}
					sh := mapDOTShape(attrs["shape"])
					n := g.ensureNode(id, lbl, sh)
					n.Label = lbl
					if sh != shapeRect {
						n.Shape = sh
					}
					addToSG(id)
				}
			}
		}
	}

	return g.renderSVG(th)
}

func stripDOTComments(s string) string {
	var out strings.Builder
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for _, l := range lines {
		if idx := indexOutsideQuotes(l, "//"); idx >= 0 {
			l = l[:idx]
		}
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		out.WriteString(l)
		out.WriteByte('\n')
	}
	return out.String()
}

func parseDOTAttrs(s string) map[string]string {
	res := make(map[string]string)
	for _, m := range reDOTAttrKV.FindAllStringSubmatch(s, -1) {
		res[strings.ToLower(m[1])] = unquoteMermaid(m[2])
	}
	return res
}

func mapDOTShape(s string) nodeShape {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "diamond":
		return shapeDiamond
	case "circle", "doublecircle", "ellipse", "oval":
		return shapeCircle
	case "cylinder":
		return shapeCylinder
	case "hexagon":
		return shapeHexagon
	case "box", "rect", "rectangle":
		return shapeRect
	default:
		return shapeRounded
	}
}

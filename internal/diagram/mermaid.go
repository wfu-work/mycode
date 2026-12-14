package diagram

import (
	"regexp"
	"strings"
)

// RenderMermaid parses common Mermaid diagram types (flowchart/graph,
// sequenceDiagram, stateDiagram, classDiagram, erDiagram, pie, xychart, gantt)
// into a theme-aware SVG. Unsupported diagram types return ok=false so callers
// can gracefully fall back to the raw code block.
func RenderMermaid(src string, th Theme) (string, float32, float32, bool) {
	lines := preprocessMermaidLines(src)
	if len(lines) == 0 {
		return "", 0, 0, false
	}
	head := strings.TrimSpace(lines[0])
	lower := strings.ToLower(head)
	rest := lines[1:]

	switch {
	case strings.HasPrefix(lower, "flowchart") || strings.HasPrefix(lower, "graph"):
		return renderMermaidFlowchart(head, rest, th)
	case strings.HasPrefix(lower, "sequencediagram"):
		return renderMermaidSequence(rest, th)
	case strings.HasPrefix(lower, "statediagram"):
		return renderMermaidState(rest, th)
	case strings.HasPrefix(lower, "classdiagram"):
		return renderMermaidClass(rest, th)
	case strings.HasPrefix(lower, "erdiagram"):
		return renderMermaidER(rest, th)
	case strings.HasPrefix(lower, "pie"):
		return renderMermaidPie(head, rest, th)
	case strings.HasPrefix(lower, "xychart"):
		return renderMermaidXYChart(rest, th)
	case strings.HasPrefix(lower, "gantt"):
		return renderMermaidGantt(rest, th)
	default:
		return "", 0, 0, false
	}
}

func preprocessMermaidLines(src string) []string {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	raw := strings.Split(src, "\n")
	out := make([]string, 0, len(raw))
	inFrontmatter := false
	for idx, line := range raw {
		s := strings.TrimSpace(line)
		if idx == 0 && s == "---" {
			inFrontmatter = true
			continue
		}
		if inFrontmatter {
			if s == "---" {
				inFrontmatter = false
			}
			continue
		}
		if s == "" || strings.HasPrefix(s, "%%") {
			continue
		}
		// Strip trailing inline comments outside quotes.
		if ci := indexOutsideQuotes(s, "%%"); ci >= 0 {
			s = strings.TrimSpace(s[:ci])
			if s == "" {
				continue
			}
		}
		// Split semicolon-separated statements on one line if not inside quotes.
		for _, stmt := range splitOutsideQuotes(s, ';') {
			stmt = strings.TrimSpace(stmt)
			if stmt != "" {
				out = append(out, stmt)
			}
		}
	}
	return out
}

func indexOutsideQuotes(s, sub string) int {
	inQuote := byte(0)
	for i := 0; i <= len(s)-len(sub); i++ {
		ch := s[i]
		if inQuote != 0 {
			if ch == inQuote && (i == 0 || s[i-1] != '\\') {
				inQuote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			inQuote = ch
			continue
		}
		if strings.HasPrefix(s[i:], sub) {
			return i
		}
	}
	return -1
}

func splitOutsideQuotes(s string, sep byte) []string {
	var parts []string
	inQuote := byte(0)
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inQuote != 0 {
			if ch == inQuote && (i == 0 || s[i-1] != '\\') {
				inQuote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			inQuote = ch
			continue
		}
		if ch == sep {
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func unquoteMermaid(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

// --- Flowchart / Graph ---

func renderMermaidFlowchart(head string, lines []string, th Theme) (string, float32, float32, bool) {
	dir := dirTB
	fields := strings.Fields(head)
	if len(fields) >= 2 {
		switch strings.ToUpper(fields[1]) {
		case "LR":
			dir = dirLR
		case "RL":
			dir = dirRL
		case "BT":
			dir = dirBT
		case "TD", "TB":
			dir = dirTB
		}
	}

	g := newLayoutGraph(dir)
	var sgStack []*graphSubgraph

	addToSubgraph := func(id string) {
		if len(sgStack) == 0 {
			return
		}
		sg := sgStack[len(sgStack)-1]
		for _, existing := range sg.Nodes {
			if existing == id {
				return
			}
		}
		sg.Nodes = append(sg.Nodes, id)
	}

	for _, line := range lines {
		lower := strings.ToLower(line)
		// Skip styling directives that don't affect topology.
		if strings.HasPrefix(lower, "classdef ") || strings.HasPrefix(lower, "class ") ||
			strings.HasPrefix(lower, "style ") || strings.HasPrefix(lower, "linkstyle ") ||
			strings.HasPrefix(lower, "click ") {
			continue
		}
		if strings.HasPrefix(lower, "direction ") {
			d := strings.ToUpper(strings.TrimSpace(line[len("direction "):]))
			switch d {
			case "LR":
				if len(sgStack) == 0 {
					g.Dir = dirLR
				}
			case "RL":
				if len(sgStack) == 0 {
					g.Dir = dirRL
				}
			case "BT":
				if len(sgStack) == 0 {
					g.Dir = dirBT
				}
			case "TB", "TD":
				if len(sgStack) == 0 {
					g.Dir = dirTB
				}
			}
			continue
		}
		if strings.HasPrefix(lower, "subgraph") {
			rest := strings.TrimSpace(line[len("subgraph"):])
			sgID, sgTitle := parseSubgraphHeader(rest)
			sg := &graphSubgraph{ID: sgID, Title: sgTitle}
			g.Subgraphs = append(g.Subgraphs, sg)
			sgStack = append(sgStack, sg)
			continue
		}
		if lower == "end" {
			if len(sgStack) > 0 {
				sgStack = sgStack[:len(sgStack)-1]
			}
			continue
		}

		// Parse chain of nodes and edges (e.g. A[Start] --> B{Check} -->|Yes| C[Done]).
		tokens, connectors := splitFlowEdges(line)
		if len(connectors) == 0 {
			for _, id := range parseFlowNodeGroup(g, tokens[0]) {
				addToSubgraph(id)
			}
			continue
		}
		var prevIDs []string
		for idx, tok := range tokens {
			curIDs := parseFlowNodeGroup(g, tok)
			for _, id := range curIDs {
				addToSubgraph(id)
			}
			if idx > 0 {
				conn := connectors[idx-1]
				for _, fromID := range prevIDs {
					for _, toID := range curIDs {
						g.Edges = append(g.Edges, graphEdge{
							From:  fromID,
							To:    toID,
							Label: conn.label,
							Style: conn.style,
							Arrow: conn.arrow,
						})
					}
				}
			}
			prevIDs = curIDs
		}
	}

	return g.renderSVG(th)
}

func parseSubgraphHeader(rest string) (id, title string) {
	if rest == "" {
		return "sg", ""
	}
	if i := strings.IndexByte(rest, '['); i >= 0 && strings.HasSuffix(rest, "]") {
		id = strings.TrimSpace(rest[:i])
		title = unquoteMermaid(rest[i+1 : len(rest)-1])
		if id == "" {
			id = title
		}
		return id, title
	}
	unq := unquoteMermaid(rest)
	return unq, unq
}

type flowConnector struct {
	style edgeStyle
	arrow edgeArrow
	label string
}

var reFlowEdge = regexp.MustCompile(
	`(<-->|<-\.->|<==>|--\s+([^-\n]+?)\s+-->|-\.\s+([^.\n]+?)\s+\.->|==\s+([^=\n]+?)\s+==>|-\.+->|-\.+-|==+>|===+|-->+|---+)` +
		`(?:\s*\|([^|]+)\|)?`,
)

func splitFlowEdges(line string) ([]string, []flowConnector) {
	// Find all edge matches outside quoted strings and bracketed node labels.
	matches := findFlowEdgeMatches(line)
	if len(matches) == 0 {
		return []string{line}, nil
	}
	nodes := make([]string, 0, len(matches)+1)
	conns := make([]flowConnector, 0, len(matches))
	pos := 0
	for _, m := range matches {
		nodes = append(nodes, strings.TrimSpace(line[pos:m.start]))
		conns = append(conns, m.conn)
		pos = m.end
	}
	nodes = append(nodes, strings.TrimSpace(line[pos:]))
	return nodes, conns
}

type flowEdgeMatch struct {
	start, end int
	conn       flowConnector
}

func findFlowEdgeMatches(line string) []flowEdgeMatch {
	var out []flowEdgeMatch
	depth := 0
	inQuote := byte(0)
	i := 0
	for i < len(line) {
		ch := line[i]
		if inQuote != 0 {
			if ch == inQuote && (i == 0 || line[i-1] != '\\') {
				inQuote = 0
			}
			i++
			continue
		}
		if ch == '"' {
			inQuote = ch
			i++
			continue
		}
		if ch == '[' || ch == '(' || ch == '{' {
			depth++
			i++
			continue
		}
		if (ch == ']' || ch == ')' || ch == '}') && depth > 0 {
			depth--
			i++
			continue
		}
		if depth == 0 && (ch == '-' || ch == '=' || ch == '<') {
			if loc := reFlowEdge.FindStringSubmatchIndex(line[i:]); loc != nil && loc[0] == 0 {
				sub := line[i : i+loc[1]]
				m := reFlowEdge.FindStringSubmatch(sub)
				conn := parseFlowConnector(m)
				out = append(out, flowEdgeMatch{start: i, end: i + loc[1], conn: conn})
				i += loc[1]
				continue
			}
		}
		i++
	}
	return out
}

func parseFlowConnector(m []string) flowConnector {
	op := m[1]
	label := ""
	for _, idx := range []int{2, 3, 4, 5} {
		if idx < len(m) && strings.TrimSpace(m[idx]) != "" {
			label = unquoteMermaid(m[idx])
			break
		}
	}
	c := flowConnector{label: label, style: edgeSolid, arrow: arrowEnd}
	switch {
	case strings.Contains(op, "."):
		c.style = edgeDotted
	case strings.Contains(op, "="):
		c.style = edgeThick
	}
	switch {
	case strings.HasPrefix(op, "<") && strings.HasSuffix(op, ">"):
		c.arrow = arrowBoth
	case strings.HasSuffix(op, ">"):
		c.arrow = arrowEnd
	default:
		c.arrow = arrowNone
	}
	return c
}

func parseFlowNodeGroup(g *layoutGraph, raw string) []string {
	parts := splitOutsideQuotes(raw, '&')
	ids := make([]string, 0, len(parts))
	for _, p := range parts {
		id, label, shape := parseFlowNodeExpr(strings.TrimSpace(p))
		if id == "" {
			continue
		}
		g.ensureNode(id, label, shape)
		ids = append(ids, id)
	}
	return ids
}

func parseFlowNodeExpr(s string) (id, label string, shape nodeShape) {
	// Strip :::className suffix if present.
	if ci := strings.Index(s, ":::"); ci >= 0 {
		s = strings.TrimSpace(s[:ci])
	}
	if s == "" {
		return "", "", shapeRect
	}
	// Find opening delimiter for shape.
	idx := strings.IndexAny(s, "[({")
	if idx < 0 {
		id = strings.TrimSpace(s)
		return id, id, shapeRect
	}
	id = strings.TrimSpace(s[:idx])
	rest := strings.TrimSpace(s[idx:])
	if id == "" {
		id = rest
	}

	type delim struct {
		open, close string
		shape       nodeShape
	}
	delims := []delim{
		{"([", "])", shapeStadium},
		{"[(", ")]", shapeCylinder},
		{"[[", "]]", shapeSubroutine},
		{"((", "))", shapeCircle},
		{"{{", "}}", shapeHexagon},
		{"[", "]", shapeRect},
		{"(", ")", shapeRounded},
		{"{", "}", shapeDiamond},
	}
	for _, d := range delims {
		if strings.HasPrefix(rest, d.open) && strings.HasSuffix(rest, d.close) && len(rest) >= len(d.open)+len(d.close) {
			inner := rest[len(d.open) : len(rest)-len(d.close)]
			return id, unquoteMermaid(inner), d.shape
		}
	}
	return id, unquoteMermaid(rest), shapeRect
}

// --- State Diagram ---

var reStateTrans = regexp.MustCompile(`^(.+?)\s*-->\s*([^:]+?)(?:\s*:\s*(.+))?$`)
var reStateAlias = regexp.MustCompile(`^state\s+"([^"]+)"\s+as\s+(\S+)$`)

func renderMermaidState(lines []string, th Theme) (string, float32, float32, bool) {
	g := newLayoutGraph(dirTB)
	startCount := 0
	endCount := 0
	for _, line := range lines {
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "direction ") {
			switch strings.ToUpper(strings.TrimSpace(line[len("direction "):])) {
			case "LR":
				g.Dir = dirLR
			case "RL":
				g.Dir = dirRL
			case "BT":
				g.Dir = dirBT
			}
			continue
		}
		if strings.HasPrefix(lower, "note ") || lower == "end note" || lower == "{" || lower == "}" {
			continue
		}
		if m := reStateAlias.FindStringSubmatch(line); m != nil {
			g.ensureNode(m[2], m[1], shapeRounded)
			continue
		}
		if m := reStateTrans.FindStringSubmatch(line); m != nil {
			from := strings.TrimSpace(m[1])
			to := strings.TrimSpace(m[2])
			lbl := strings.TrimSpace(m[3])
			if from == "[*]" {
				startCount++
				from = "__start_" + string(rune('0'+startCount))
				g.ensureNode(from, "", shapeStart)
			} else {
				g.ensureNode(from, from, shapeRounded)
			}
			if to == "[*]" {
				endCount++
				to = "__end_" + string(rune('0'+endCount))
				g.ensureNode(to, "", shapeEnd)
			} else {
				g.ensureNode(to, to, shapeRounded)
			}
			g.Edges = append(g.Edges, graphEdge{
				From:  from,
				To:    to,
				Label: lbl,
				Style: edgeSolid,
				Arrow: arrowEnd,
			})
			continue
		}
		if colon := strings.IndexByte(line, ':'); colon > 0 && !strings.Contains(line, "-->") {
			id := strings.TrimSpace(line[:colon])
			desc := strings.TrimSpace(line[colon+1:])
			if id != "" && !strings.ContainsAny(id, " \t") {
				n := g.ensureNode(id, id, shapeRounded)
				if desc != "" {
					n.Label = id + "\n" + desc
				}
			}
		}
	}
	return g.renderSVG(th)
}

// --- Class Diagram ---

var reClassRel = regexp.MustCompile(`^([A-Za-z0-9_]+)\s*(?:(?:"[^"]*")\s*)?(<\|--|\*--|o--|--\|>|--\*|--o|<--|\.\.\|>|<\|\.\.|\.\.>|\.\.|-->|--)\s*(?:(?:"[^"]*")\s*)?([A-Za-z0-9_]+)(?:\s*:\s*(.+))?$`)

func renderMermaidClass(lines []string, th Theme) (string, float32, float32, bool) {
	g := newLayoutGraph(dirTB)
	var curClass *graphNode
	addMember := func(n *graphNode, member string) {
		member = strings.TrimSpace(member)
		if member == "" {
			return
		}
		if len(n.Sections) < 2 {
			n.Sections = make([][]string, 2)
		}
		if strings.Contains(member, "(") {
			n.Sections[1] = append(n.Sections[1], member)
		} else {
			n.Sections[0] = append(n.Sections[0], member)
		}
	}

	for _, line := range lines {
		if curClass != nil {
			if line == "}" {
				curClass = nil
				continue
			}
			addMember(curClass, line)
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "direction ") {
			if strings.ToUpper(strings.TrimSpace(line[len("direction "):])) == "LR" {
				g.Dir = dirLR
			}
			continue
		}
		if strings.HasPrefix(lower, "class ") {
			rest := strings.TrimSpace(line[len("class "):])
			hasBrace := strings.HasSuffix(rest, "{")
			if hasBrace {
				rest = strings.TrimSpace(strings.TrimSuffix(rest, "{"))
			}
			fields := strings.Fields(rest)
			if len(fields) == 0 {
				continue
			}
			name := fields[0]
			n := g.ensureNode(name, name, shapeBoxSections)
			if hasBrace {
				curClass = n
			}
			continue
		}
		if m := reClassRel.FindStringSubmatch(line); m != nil {
			left, op, right, lbl := m[1], m[2], m[3], strings.TrimSpace(m[4])
			g.ensureNode(left, left, shapeBoxSections)
			g.ensureNode(right, right, shapeBoxSections)
			e := graphEdge{From: left, To: right, Label: lbl, Style: edgeSolid, Arrow: arrowEnd}
			if strings.Contains(op, "..") {
				e.Style = edgeDotted
			}
			switch op {
			case "<|--", "<|..":
				e.Arrow = arrowHollowStart
			case "--|>", "..|>":
				e.Arrow = arrowHollowEnd
			case "*--":
				e.Arrow = arrowDiamondStart
			case "o--":
				e.Arrow = arrowOpenDiamondStart
			case "--", "..":
				e.Arrow = arrowNone
			case "<--":
				e.From, e.To = right, left
				e.Arrow = arrowEnd
			}
			g.Edges = append(g.Edges, e)
			continue
		}
		if colon := strings.IndexByte(line, ':'); colon > 0 {
			name := strings.TrimSpace(line[:colon])
			member := strings.TrimSpace(line[colon+1:])
			if name != "" && !strings.ContainsAny(name, " \t") {
				n := g.ensureNode(name, name, shapeBoxSections)
				addMember(n, member)
			}
		}
	}
	return g.renderSVG(th)
}

// --- ER Diagram ---

var reERRel = regexp.MustCompile(`^([A-Za-z0-9_-]+)\s+([|o}][|o{](?:--|\.\.)[|o}][|o{])\s+([A-Za-z0-9_-]+)\s*:\s*(.+)$`)

func renderMermaidER(lines []string, th Theme) (string, float32, float32, bool) {
	g := newLayoutGraph(dirLR)
	var curEntity *graphNode
	for _, line := range lines {
		if curEntity != nil {
			if line == "}" {
				curEntity = nil
				continue
			}
			if len(curEntity.Sections) == 0 {
				curEntity.Sections = make([][]string, 1)
			}
			curEntity.Sections[0] = append(curEntity.Sections[0], line)
			continue
		}
		if strings.HasSuffix(line, "{") {
			name := strings.TrimSpace(strings.TrimSuffix(line, "{"))
			if name != "" {
				curEntity = g.ensureNode(name, name, shapeBoxSections)
			}
			continue
		}
		if m := reERRel.FindStringSubmatch(line); m != nil {
			left, rel, right, lbl := m[1], m[2], m[3], unquoteMermaid(m[4])
			g.ensureNode(left, left, shapeBoxSections)
			g.ensureNode(right, right, shapeBoxSections)
			st := edgeSolid
			if strings.Contains(rel, "..") {
				st = edgeDotted
			}
			g.Edges = append(g.Edges, graphEdge{
				From:  left,
				To:    right,
				Label: lbl,
				Style: st,
				Arrow: arrowNone,
			})
		}
	}
	return g.renderSVG(th)
}

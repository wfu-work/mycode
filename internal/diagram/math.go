package diagram

import (
	"fmt"
	"math"
	"strings"
	"unicode"
)

// RenderMathSVG parses a TeX math expression and renders it as a crisp vector
// SVG along with its baseline metrics (width, height above baseline, depth
// below baseline). Set inkColor to "currentColor" for inline math painted via
// ui.Painter.Icon.
func RenderMathSVG(tex string, fontSize float64, display bool, inkColor, fontFamily string) (svg string, w, heightAbove, depthBelow float32, ok bool) {
	tex = strings.TrimSpace(tex)
	if tex == "" {
		return "", 0, 0, 0, false
	}
	if fontSize <= 0 {
		fontSize = 14
	}
	if inkColor == "" {
		inkColor = "currentColor"
	}
	if fontFamily == "" {
		fontFamily = "Times New Roman, Georgia, STIXGeneral, serif"
	}

	p := &texParser{src: tex}
	ast := p.parseSeq("")
	if len(ast) == 0 {
		return "", 0, 0, 0, false
	}

	box := layoutMathSeq(ast, fontSize, display)
	padX := 2.0
	padY := 2.0
	if display {
		padX = 12.0
		padY = 8.0
	}

	totalW := math.Max(6, box.w+padX*2)
	above := math.Max(fontSize*0.78, box.ascent) + padY
	below := math.Max(fontSize*0.22, box.descent) + padY
	totalH := above + below

	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%s" height="%s" viewBox="0 0 %s %s">`,
		fmtFloat(totalW), fmtFloat(totalH), fmtFloat(totalW), fmtFloat(totalH))
	b.WriteByte('\n')
	emitMathBox(&b, box, padX, above, inkColor, fontFamily)
	b.WriteString("</svg>")

	return b.String(), float32(totalW), float32(above), float32(below), true
}

// --- TeX AST ---

type mathNodeKind int

const (
	mnText mathNodeKind = iota
	mnOp
	mnSpace
	mnGroup
	mnFrac
	mnSqrt
	mnScript
	mnDelim
	mnAccent
	mnMatrix
)

type mathNode struct {
	kind     mathNodeKind
	text     string
	italic   bool
	bold     bool
	bigOp    bool
	spaceEm  float64
	children []*mathNode
	num      *mathNode
	den      *mathNode
	base     *mathNode
	sup      *mathNode
	sub      *mathNode
	left     string
	right    string
	rows     [][]*mathNode
}

type texParser struct {
	src string
	pos int
}

func (p *texParser) eof() bool { return p.pos >= len(p.src) }

func (p *texParser) skipSpaces() {
	for p.pos < len(p.src) && (p.src[p.pos] == ' ' || p.src[p.pos] == '\t' || p.src[p.pos] == '\n' || p.src[p.pos] == '\r') {
		p.pos++
	}
}

func (p *texParser) parseSeq(stop string) []*mathNode {
	var out []*mathNode
	for !p.eof() {
		p.skipSpaces()
		if p.eof() {
			break
		}
		if stop != "" && strings.HasPrefix(p.src[p.pos:], stop) {
			break
		}
		ch := p.src[p.pos]
		if ch == '}' || ch == '&' {
			break
		}
		if ch == '\\' && strings.HasPrefix(p.src[p.pos:], `\\`) {
			break
		}
		if ch == '\\' && strings.HasPrefix(p.src[p.pos:], `\right`) {
			break
		}
		if ch == '\\' && strings.HasPrefix(p.src[p.pos:], `\end{`) {
			break
		}

		atom := p.parseAtom()
		if atom == nil {
			continue
		}

		// Attach optional _ and ^ scripts to atom.
		var sub, sup *mathNode
		for {
			p.skipSpaces()
			if p.eof() {
				break
			}
			if p.src[p.pos] == '_' && sub == nil {
				p.pos++
				sub = p.parseArg()
			} else if p.src[p.pos] == '^' && sup == nil {
				p.pos++
				sup = p.parseArg()
			} else {
				break
			}
		}
		if sub != nil || sup != nil {
			atom = &mathNode{kind: mnScript, base: atom, sub: sub, sup: sup}
		}
		out = append(out, atom)
	}
	return out
}

func (p *texParser) parseArg() *mathNode {
	p.skipSpaces()
	if p.eof() {
		return &mathNode{kind: mnText, text: ""}
	}
	if p.src[p.pos] == '{' {
		p.pos++
		kids := p.parseSeq("}")
		if !p.eof() && p.src[p.pos] == '}' {
			p.pos++
		}
		return &mathNode{kind: mnGroup, children: kids}
	}
	atom := p.parseAtom()
	if atom == nil {
		return &mathNode{kind: mnText, text: ""}
	}
	return atom
}

func (p *texParser) parseRawBraceArg() string {
	p.skipSpaces()
	if p.eof() {
		return ""
	}
	if p.src[p.pos] != '{' {
		r := p.src[p.pos : p.pos+1]
		p.pos++
		return r
	}
	p.pos++
	depth := 1
	start := p.pos
	for !p.eof() && depth > 0 {
		switch p.src[p.pos] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				res := p.src[start:p.pos]
				p.pos++
				return res
			}
		}
		p.pos++
	}
	return p.src[start:p.pos]
}

func (p *texParser) parseAtom() *mathNode {
	p.skipSpaces()
	if p.eof() {
		return nil
	}
	ch := p.src[p.pos]
	switch ch {
	case '{':
		p.pos++
		kids := p.parseSeq("}")
		if !p.eof() && p.src[p.pos] == '}' {
			p.pos++
		}
		return &mathNode{kind: mnGroup, children: kids}
	case '\\':
		return p.parseCommand()
	case '+', '-', '=', '<', '>':
		p.pos++
		txt := string(ch)
		if ch == '-' {
			txt = "−"
		}
		return &mathNode{kind: mnOp, text: txt}
	case ',', ';', ':':
		p.pos++
		return &mathNode{kind: mnText, text: string(ch) + " "}
	default:
		// Read one rune.
		r := rune(ch)
		size := 1
		if ch >= 0x80 {
			runes := []rune(p.src[p.pos:])
			r = runes[0]
			size = len(string(r))
		}
		p.pos += size
		isLetter := unicode.IsLetter(r) && r < 0x80
		return &mathNode{kind: mnText, text: string(r), italic: isLetter}
	}
}

func (p *texParser) parseCommand() *mathNode {
	p.pos++ // skip '\'
	if p.eof() {
		return nil
	}
	ch := p.src[p.pos]
	// Single non-letter control symbol.
	if !unicode.IsLetter(rune(ch)) {
		p.pos++
		switch ch {
		case ',', ':':
			return &mathNode{kind: mnSpace, spaceEm: 0.22}
		case ';':
			return &mathNode{kind: mnSpace, spaceEm: 0.32}
		case '!':
			return &mathNode{kind: mnSpace, spaceEm: -0.12}
		case ' ':
			return &mathNode{kind: mnSpace, spaceEm: 0.35}
		case '{', '}', '%', '$', '&', '#', '_':
			return &mathNode{kind: mnText, text: string(ch)}
		case '|':
			return &mathNode{kind: mnText, text: "‖"}
		default:
			return &mathNode{kind: mnText, text: string(ch)}
		}
	}

	start := p.pos
	for !p.eof() && unicode.IsLetter(rune(p.src[p.pos])) {
		p.pos++
	}
	cmd := p.src[start:p.pos]

	switch cmd {
	case "frac", "dfrac", "tfrac", "cfrac":
		num := p.parseArg()
		den := p.parseArg()
		return &mathNode{kind: mnFrac, num: num, den: den}
	case "sqrt":
		var idx *mathNode
		p.skipSpaces()
		if !p.eof() && p.src[p.pos] == '[' {
			p.pos++
			idxKids := p.parseSeq("]")
			if !p.eof() && p.src[p.pos] == ']' {
				p.pos++
			}
			idx = &mathNode{kind: mnGroup, children: idxKids}
		}
		rad := p.parseArg()
		return &mathNode{kind: mnSqrt, base: rad, sup: idx}
	case "text", "textrm", "mathrm", "operatorname", "mbox":
		raw := p.parseRawBraceArg()
		return &mathNode{kind: mnText, text: raw, italic: false}
	case "mathbf", "boldsymbol", "bf":
		raw := p.parseRawBraceArg()
		return &mathNode{kind: mnText, text: raw, bold: true}
	case "mathit", "textit":
		raw := p.parseRawBraceArg()
		return &mathNode{kind: mnText, text: raw, italic: true}
	case "mathbb":
		raw := p.parseRawBraceArg()
		return &mathNode{kind: mnText, text: mapBlackboardBold(raw)}
	case "mathcal":
		raw := p.parseRawBraceArg()
		return &mathNode{kind: mnText, text: raw, italic: true}
	case "hat", "bar", "vec", "tilde", "overline", "dot", "ddot":
		arg := p.parseArg()
		return &mathNode{kind: mnAccent, text: cmd, base: arg}
	case "left":
		ld := p.parseDelimiter()
		kids := p.parseSeq(`\right`)
		rd := ""
		if strings.HasPrefix(p.src[p.pos:], `\right`) {
			p.pos += len(`\right`)
			rd = p.parseDelimiter()
		}
		return &mathNode{kind: mnDelim, left: ld, right: rd, children: kids}
	case "begin":
		env := p.parseRawBraceArg()
		return p.parseMatrixEnv(env)
	case "quad":
		return &mathNode{kind: mnSpace, spaceEm: 0.9}
	case "qquad":
		return &mathNode{kind: mnSpace, spaceEm: 1.6}
	case "displaystyle", "textstyle", "scriptstyle", "limits", "nolimits":
		return nil
	case "sin", "cos", "tan", "cot", "sec", "csc", "arcsin", "arccos", "arctan",
		"sinh", "cosh", "tanh", "log", "ln", "exp", "det", "dim", "gcd", "ker",
		"deg", "arg", "Pr", "hom", "mod", "bmod", "pmod":
		return &mathNode{kind: mnText, text: cmd, italic: false}
	case "lim", "limsup", "liminf", "max", "min", "sup", "inf":
		return &mathNode{kind: mnText, text: cmd, bigOp: true}
	case "sum":
		return &mathNode{kind: mnText, text: "∑", bigOp: true}
	case "prod":
		return &mathNode{kind: mnText, text: "∏", bigOp: true}
	case "coprod":
		return &mathNode{kind: mnText, text: "∐", bigOp: true}
	case "int":
		return &mathNode{kind: mnText, text: "∫", bigOp: true}
	case "iint":
		return &mathNode{kind: mnText, text: "∬", bigOp: true}
	case "oint":
		return &mathNode{kind: mnText, text: "∮", bigOp: true}
	case "bigcup":
		return &mathNode{kind: mnText, text: "⋃", bigOp: true}
	case "bigcap":
		return &mathNode{kind: mnText, text: "⋂", bigOp: true}
	}

	if sym, ok := texSymbols[cmd]; ok {
		if texBinaryOps[cmd] {
			return &mathNode{kind: mnOp, text: sym}
		}
		return &mathNode{kind: mnText, text: sym}
	}
	return &mathNode{kind: mnText, text: cmd}
}

func (p *texParser) parseDelimiter() string {
	p.skipSpaces()
	if p.eof() {
		return ""
	}
	if p.src[p.pos] == '.' {
		p.pos++
		return ""
	}
	if p.src[p.pos] == '\\' {
		p.pos++
		if p.eof() {
			return ""
		}
		if !unicode.IsLetter(rune(p.src[p.pos])) {
			c := string(p.src[p.pos])
			p.pos++
			if c == "|" {
				return "‖"
			}
			return c
		}
		start := p.pos
		for !p.eof() && unicode.IsLetter(rune(p.src[p.pos])) {
			p.pos++
		}
		if sym, ok := texSymbols[p.src[start:p.pos]]; ok {
			return sym
		}
		return ""
	}
	c := string(p.src[p.pos])
	p.pos++
	return c
}

func (p *texParser) parseMatrixEnv(env string) *mathNode {
	var rows [][]*mathNode
	var curRow []*mathNode
	for !p.eof() {
		p.skipSpaces()
		if strings.HasPrefix(p.src[p.pos:], `\end{`) {
			p.pos += len(`\end`)
			_ = p.parseRawBraceArg()
			break
		}
		cell := p.parseSeq("")
		curRow = append(curRow, &mathNode{kind: mnGroup, children: cell})
		p.skipSpaces()
		if !p.eof() && p.src[p.pos] == '&' {
			p.pos++
			continue
		}
		if strings.HasPrefix(p.src[p.pos:], `\\`) {
			p.pos += 2
			rows = append(rows, curRow)
			curRow = nil
			continue
		}
		if strings.HasPrefix(p.src[p.pos:], `\end{`) {
			p.pos += len(`\end`)
			_ = p.parseRawBraceArg()
			break
		}
		break
	}
	if len(curRow) > 0 {
		rows = append(rows, curRow)
	}
	left, right := "", ""
	switch env {
	case "pmatrix":
		left, right = "(", ")"
	case "bmatrix":
		left, right = "[", "]"
	case "Bmatrix":
		left, right = "{", "}"
	case "vmatrix":
		left, right = "|", "|"
	case "Vmatrix":
		left, right = "‖", "‖"
	case "cases":
		left, right = "{", ""
	}
	return &mathNode{kind: mnMatrix, left: left, right: right, rows: rows}
}

func mapBlackboardBold(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case 'R':
			b.WriteRune('ℝ')
		case 'Z':
			b.WriteRune('ℤ')
		case 'N':
			b.WriteRune('ℕ')
		case 'Q':
			b.WriteRune('ℚ')
		case 'C':
			b.WriteRune('ℂ')
		case 'E':
			b.WriteRune('𝔼')
		case 'P':
			b.WriteRune('ℙ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

var texSymbols = map[string]string{
	// Greek lowercase
	"alpha": "α", "beta": "β", "gamma": "γ", "delta": "δ", "epsilon": "ϵ",
	"varepsilon": "ε", "zeta": "ζ", "eta": "η", "theta": "θ", "vartheta": "ϑ",
	"iota": "ι", "kappa": "κ", "lambda": "λ", "mu": "μ", "nu": "ν",
	"xi": "ξ", "pi": "π", "varpi": "ϖ", "rho": "ρ", "varrho": "ϱ",
	"sigma": "σ", "varsigma": "ς", "tau": "τ", "upsilon": "υ", "phi": "ϕ",
	"varphi": "φ", "chi": "χ", "psi": "ψ", "omega": "ω",
	// Greek uppercase
	"Gamma": "Γ", "Delta": "Δ", "Theta": "Θ", "Lambda": "Λ", "Xi": "Ξ",
	"Pi": "Π", "Sigma": "Σ", "Upsilon": "Υ", "Phi": "Φ", "Psi": "Ψ", "Omega": "Ω",
	// Operators & relations
	"pm": "±", "mp": "∓", "times": "×", "div": "÷", "cdot": "·", "ast": "∗", "star": "⋆",
	"circ": "∘", "bullet": "•", "oplus": "⊕", "otimes": "⊗", "ominus": "⊖",
	"le": "≤", "leq": "≤", "ge": "≥", "geq": "≥", "neq": "≠", "ne": "≠",
	"approx": "≈", "equiv": "≡", "sim": "∼", "simeq": "≃", "cong": "≅", "propto": "∝",
	"ll": "≪", "gg": "≫", "mid": "∣", "parallel": "∥", "perp": "⊥",
	"in": "∈", "notin": "∉", "ni": "∋", "subset": "⊂", "supset": "⊃",
	"subseteq": "⊆", "supseteq": "⊇", "cup": "∪", "cap": "∩", "setminus": "∖", "emptyset": "∅", "varnothing": "∅",
	"to": "→", "rightarrow": "→", "leftarrow": "←", "leftrightarrow": "↔",
	"Rightarrow": "⇒", "Leftarrow": "⇐", "Leftrightarrow": "⇔", "implies": "⟹", "iff": "⟺",
	"mapsto": "↦", "uparrow": "↑", "downarrow": "↓",
	"forall": "∀", "exists": "∃", "neg": "¬", "lnot": "¬", "land": "∧", "wedge": "∧", "lor": "∨", "vee": "∨",
	"infty": "∞", "partial": "∂", "nabla": "∇", "hbar": "ℏ", "ell": "ℓ",
	"Re": "ℜ", "Im": "ℑ", "aleph": "ℵ", "angle": "∠", "triangle": "△",
	"dots": "…", "ldots": "…", "cdots": "⋯", "vdots": "⋮", "ddots": "⋱",
	"langle": "⟨", "rangle": "⟩", "lfloor": "⌊", "rfloor": "⌋", "lceil": "⌈", "rceil": "⌉",
	"prime": "′", "degree": "°", "therefore": "∴", "because": "∵",
}

var texBinaryOps = map[string]bool{
	"pm": true, "mp": true, "times": true, "div": true, "cdot": true, "oplus": true, "otimes": true,
	"le": true, "leq": true, "ge": true, "geq": true, "neq": true, "ne": true,
	"approx": true, "equiv": true, "sim": true, "simeq": true, "cong": true, "propto": true,
	"in": true, "notin": true, "subset": true, "supset": true, "subseteq": true, "supseteq": true,
	"cup": true, "cap": true, "to": true, "rightarrow": true, "leftarrow": true, "leftrightarrow": true,
	"Rightarrow": true, "Leftarrow": true, "Leftrightarrow": true, "implies": true, "iff": true,
	"mapsto": true, "land": true, "lor": true,
}

// --- Box Layout & SVG Emission ---

type mathBoxKind int

const (
	mbEmpty mathBoxKind = iota
	mbText
	mbHBox
	mbLine
	mbPath
)

type mathChild struct {
	box *mathBox
	dx  float64
	dy  float64 // positive = downward from parent baseline
}

type mathBox struct {
	kind     mathBoxKind
	w        float64
	ascent   float64 // distance above baseline
	descent  float64 // distance below baseline
	text     string
	fontSize float64
	italic   bool
	bold     bool
	strokeW  float64
	pathD    string
	children []mathChild
}

func layoutMathSeq(nodes []*mathNode, fs float64, display bool) *mathBox {
	res := &mathBox{kind: mbHBox}
	curX := 0.0
	for _, n := range nodes {
		child := layoutMathNode(n, fs, display)
		if child.w == 0 && child.ascent == 0 && child.descent == 0 && len(child.children) == 0 {
			continue
		}
		res.children = append(res.children, mathChild{box: child, dx: curX, dy: 0})
		curX += child.w
		if child.ascent > res.ascent {
			res.ascent = child.ascent
		}
		if child.descent > res.descent {
			res.descent = child.descent
		}
	}
	res.w = curX
	return res
}

func layoutMathNode(n *mathNode, fs float64, display bool) *mathBox {
	if n == nil {
		return &mathBox{}
	}
	switch n.kind {
	case mnSpace:
		return &mathBox{w: n.spaceEm * fs}
	case mnText:
		sz := fs
		if n.bigOp && display && len([]rune(n.text)) == 1 {
			sz = fs * 1.45
		}
		w := math.Max(sz*0.32, measureMathString(n.text, sz))
		return &mathBox{
			kind:     mbText,
			text:     n.text,
			fontSize: sz,
			italic:   n.italic,
			bold:     n.bold,
			w:        w,
			ascent:   sz * 0.72,
			descent:  sz * 0.22,
		}
	case mnOp:
		pad := fs * 0.22
		inner := &mathBox{
			kind:     mbText,
			text:     n.text,
			fontSize: fs,
			w:        measureMathString(n.text, fs),
			ascent:   fs * 0.70,
			descent:  fs * 0.20,
		}
		return &mathBox{
			kind:    mbHBox,
			w:       inner.w + pad*2,
			ascent:  inner.ascent,
			descent: inner.descent,
			children: []mathChild{
				{box: inner, dx: pad, dy: 0},
			},
		}
	case mnGroup:
		return layoutMathSeq(n.children, fs, display)
	case mnFrac:
		subFS := fs * 0.82
		if !display {
			subFS = fs * 0.74
		}
		num := layoutMathNode(n.num, subFS, false)
		den := layoutMathNode(n.den, subFS, false)
		w := math.Max(num.w, den.w) + fs*0.36
		axisY := -fs * 0.28 // vertical center of fraction bar above baseline
		gap := fs * 0.14
		numBaselineY := axisY - gap - num.descent
		denBaselineY := axisY + gap + den.ascent
		bar := &mathBox{kind: mbLine, w: w - fs*0.12, strokeW: math.Max(0.9, fs*0.065)}
		return &mathBox{
			kind:    mbHBox,
			w:       w,
			ascent:  math.Max(fs*0.75, -numBaselineY+num.ascent),
			descent: math.Max(fs*0.25, denBaselineY+den.descent),
			children: []mathChild{
				{box: num, dx: (w - num.w) * 0.5, dy: numBaselineY},
				{box: bar, dx: fs * 0.06, dy: axisY},
				{box: den, dx: (w - den.w) * 0.5, dy: denBaselineY},
			},
		}
	case mnSqrt:
		rad := layoutMathNode(n.base, fs, display)
		hookW := fs * 0.65
		topY := -(rad.ascent + fs*0.18)
		botY := rad.descent + fs*0.04
		totalW := hookW + rad.w + fs*0.16
		// Vector radical sign + top vinculum.
		pathD := fmt.Sprintf("M %s %s L %s %s L %s %s L %s %s L %s %s",
			fmtFloat(1), fmtFloat((topY+botY)*0.55),
			fmtFloat(hookW*0.36), fmtFloat((topY+botY)*0.55),
			fmtFloat(hookW*0.62), fmtFloat(botY),
			fmtFloat(hookW), fmtFloat(topY),
			fmtFloat(totalW-1), fmtFloat(topY),
		)
		radPath := &mathBox{kind: mbPath, pathD: pathD, strokeW: math.Max(1.0, fs*0.075)}
		kids := []mathChild{
			{box: radPath, dx: 0, dy: 0},
			{box: rad, dx: hookW + fs*0.08, dy: 0},
		}
		if n.sup != nil {
			idx := layoutMathNode(n.sup, fs*0.58, false)
			kids = append(kids, mathChild{box: idx, dx: 0, dy: topY + idx.ascent*0.5})
		}
		return &mathBox{
			kind:     mbHBox,
			w:        totalW,
			ascent:   -topY + fs*0.08,
			descent:  botY,
			children: kids,
		}
	case mnScript:
		base := layoutMathNode(n.base, fs, display)
		scFS := fs * 0.68
		var supB, subB *mathBox
		if n.sup != nil {
			supB = layoutMathNode(n.sup, scFS, false)
		}
		if n.sub != nil {
			subB = layoutMathNode(n.sub, scFS, false)
		}
		// Stacked limits above/below big operators in display mode.
		if display && n.base != nil && n.base.bigOp {
			w := base.w
			if supB != nil && supB.w > w {
				w = supB.w
			}
			if subB != nil && subB.w > w {
				w = subB.w
			}
			w += fs * 0.16
			kids := []mathChild{{box: base, dx: (w - base.w) * 0.5, dy: 0}}
			ascent, descent := base.ascent, base.descent
			if supB != nil {
				supY := -(base.ascent + supB.descent + fs*0.14)
				kids = append(kids, mathChild{box: supB, dx: (w - supB.w) * 0.5, dy: supY})
				ascent = -supY + supB.ascent
			}
			if subB != nil {
				subY := base.descent + subB.ascent + fs*0.14
				kids = append(kids, mathChild{box: subB, dx: (w - subB.w) * 0.5, dy: subY})
				descent = subY + subB.descent
			}
			return &mathBox{kind: mbHBox, w: w, ascent: ascent, descent: descent, children: kids}
		}

		// Standard side super/subscripts.
		kids := []mathChild{{box: base, dx: 0, dy: 0}}
		extraW := 0.0
		ascent, descent := base.ascent, base.descent
		if supB != nil {
			supY := -math.Max(fs*0.42, base.ascent*0.62)
			kids = append(kids, mathChild{box: supB, dx: base.w + fs*0.04, dy: supY})
			if supB.w > extraW {
				extraW = supB.w
			}
			if -supY+supB.ascent > ascent {
				ascent = -supY + supB.ascent
			}
		}
		if subB != nil {
			subY := math.Max(fs*0.26, base.descent+subB.ascent*0.45)
			kids = append(kids, mathChild{box: subB, dx: base.w + fs*0.04, dy: subY})
			if subB.w > extraW {
				extraW = subB.w
			}
			if subY+subB.descent > descent {
				descent = subY + subB.descent
			}
		}
		return &mathBox{kind: mbHBox, w: base.w + extraW + fs*0.08, ascent: ascent, descent: descent, children: kids}
	case mnDelim:
		inner := layoutMathSeq(n.children, fs, display)
		return wrapDelimiters(inner, n.left, n.right, fs)
	case mnAccent:
		base := layoutMathNode(n.base, fs, display)
		var acc string
		switch n.text {
		case "hat":
			acc = "^"
		case "tilde":
			acc = "~"
		case "vec":
			acc = "→"
		case "dot":
			acc = "˙"
		case "ddot":
			acc = "¨"
		}
		if n.text == "bar" || n.text == "overline" {
			bar := &mathBox{kind: mbLine, w: base.w, strokeW: math.Max(0.9, fs*0.065)}
			barY := -(base.ascent + fs*0.14)
			return &mathBox{
				kind:    mbHBox,
				w:       base.w,
				ascent:  -barY + fs*0.08,
				descent: base.descent,
				children: []mathChild{
					{box: base, dx: 0, dy: 0},
					{box: bar, dx: 0, dy: barY},
				},
			}
		}
		ab := &mathBox{kind: mbText, text: acc, fontSize: fs * 0.85, w: measureMathString(acc, fs*0.85), ascent: fs * 0.5, descent: 0}
		ay := -(base.ascent - fs*0.05)
		return &mathBox{
			kind:    mbHBox,
			w:       math.Max(base.w, ab.w),
			ascent:  base.ascent + fs*0.28,
			descent: base.descent,
			children: []mathChild{
				{box: base, dx: 0, dy: 0},
				{box: ab, dx: (base.w - ab.w) * 0.5, dy: ay},
			},
		}
	case mnMatrix:
		if len(n.rows) == 0 {
			return &mathBox{}
		}
		cols := 0
		for _, r := range n.rows {
			if len(r) > cols {
				cols = len(r)
			}
		}
		cells := make([][]*mathBox, len(n.rows))
		colW := make([]float64, cols)
		rowAsc := make([]float64, len(n.rows))
		rowDesc := make([]float64, len(n.rows))
		for ri, row := range n.rows {
			cells[ri] = make([]*mathBox, len(row))
			rowAsc[ri] = fs * 0.72
			rowDesc[ri] = fs * 0.25
			for ci, cell := range row {
				b := layoutMathNode(cell, fs*0.92, false)
				cells[ri][ci] = b
				if b.w > colW[ci] {
					colW[ci] = b.w
				}
				if b.ascent > rowAsc[ri] {
					rowAsc[ri] = b.ascent
				}
				if b.descent > rowDesc[ri] {
					rowDesc[ri] = b.descent
				}
			}
		}
		colGap := fs * 0.75
		rowGap := fs * 0.36
		totalW := 0.0
		for ci, w := range colW {
			totalW += w
			if ci > 0 {
				totalW += colGap
			}
		}
		totalH := 0.0
		for ri := range n.rows {
			totalH += rowAsc[ri] + rowDesc[ri]
			if ri > 0 {
				totalH += rowGap
			}
		}
		grid := &mathBox{
			kind:    mbHBox,
			w:       totalW,
			ascent:  totalH*0.5 + fs*0.26,
			descent: totalH*0.5 - fs*0.26,
		}
		curY := -grid.ascent
		for ri, row := range cells {
			baseY := curY + rowAsc[ri]
			curX := 0.0
			for ci, b := range row {
				dx := curX + (colW[ci]-b.w)*0.5
				grid.children = append(grid.children, mathChild{box: b, dx: dx, dy: baseY})
				curX += colW[ci] + colGap
			}
			curY += rowAsc[ri] + rowDesc[ri] + rowGap
		}
		return wrapDelimiters(grid, n.left, n.right, fs)
	}
	return &mathBox{}
}

func wrapDelimiters(inner *mathBox, left, right string, fs float64) *mathBox {
	h := inner.ascent + inner.descent
	delimFS := math.Max(fs, math.Min(h*0.88, fs*2.6))
	var kids []mathChild
	curX := 0.0
	ascent, descent := inner.ascent, inner.descent

	addDelim := func(sym string) {
		if sym == "" {
			return
		}
		dw := measureMathString(sym, delimFS) + fs*0.1
		// Vertically center scaled delimiter over inner box.
		midY := (inner.descent - inner.ascent) * 0.5
		db := &mathBox{kind: mbText, text: sym, fontSize: delimFS, w: dw, ascent: delimFS * 0.45, descent: delimFS * 0.45}
		kids = append(kids, mathChild{box: db, dx: curX, dy: midY + delimFS*0.32})
		curX += dw
	}

	addDelim(left)
	kids = append(kids, mathChild{box: inner, dx: curX, dy: 0})
	curX += inner.w
	addDelim(right)

	return &mathBox{kind: mbHBox, w: curX, ascent: ascent, descent: descent, children: kids}
}

func measureMathString(s string, fs float64) float64 {
	var total float64
	for _, r := range s {
		switch {
		case r == ' ':
			total += 0.28
		case runeCellWidth(r) == 2:
			total += 1.0
		case strings.ContainsRune("ilI1.,:;|!'`()", r):
			total += 0.36
		case strings.ContainsRune("∑∏∫∬∮⋃⋂", r):
			total += 0.78
		case strings.ContainsRune("mwMW", r):
			total += 0.84
		default:
			total += 0.58
		}
	}
	return total * fs
}

func emitMathBox(b *strings.Builder, box *mathBox, x, baseY float64, ink, fontFamily string) {
	if box == nil {
		return
	}
	switch box.kind {
	case mbText:
		if box.text == "" {
			return
		}
		styleAttr := ""
		if box.italic {
			styleAttr += ` font-style="italic"`
		}
		if box.bold {
			styleAttr += ` font-weight="600"`
		}
		fmt.Fprintf(b, `<text x="%s" y="%s" font-family="%s" font-size="%s"%s fill="%s">%s</text>`+"\n",
			fmtFloat(x), fmtFloat(baseY), xmlEscape(fontFamily), fmtFloat(box.fontSize), styleAttr, xmlEscape(ink), xmlEscape(box.text))
	case mbLine:
		fmt.Fprintf(b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="%s" stroke-linecap="round"/>`+"\n",
			fmtFloat(x), fmtFloat(baseY), fmtFloat(x+box.w), fmtFloat(baseY), xmlEscape(ink), fmtFloat(box.strokeW))
	case mbPath:
		fmt.Fprintf(b, `<g transform="translate(%s %s)"><path d="%s" fill="none" stroke="%s" stroke-width="%s" stroke-linecap="round" stroke-linejoin="round"/></g>`+"\n",
			fmtFloat(x), fmtFloat(baseY), box.pathD, xmlEscape(ink), fmtFloat(box.strokeW))
	case mbHBox:
		for _, ch := range box.children {
			emitMathBox(b, ch.box, x+ch.dx, baseY+ch.dy, ink, fontFamily)
		}
	}
}

package diagram

import (
	"fmt"
	"strings"
	"testing"
)

func TestThemeAndHelpers(t *testing.T) {
	light := DefaultTheme(false)
	dark := DefaultTheme(true)
	if light.Dark || !dark.Dark {
		t.Fatalf("unexpected theme polarity: light.Dark=%v dark.Dark=%v", light.Dark, dark.Dark)
	}
	if light.Background == dark.Background || light.Text == dark.Text || light.Surface == dark.Surface {
		t.Fatalf("expected distinct Light vs Dark theme colors: light=%+v dark=%+v", light, dark)
	}

	// Zero-value Theme should normalize to DefaultTheme(false); Dark:true to DefaultTheme(true).
	normLight := (Theme{}).normalized()
	if normLight.Background != light.Background || normLight.FontSans != light.FontSans || len(normLight.Series) == 0 {
		t.Fatalf("Theme{}.normalized() did not populate light defaults: %+v", normLight)
	}
	normDark := (Theme{Dark: true}).normalized()
	if normDark.Background != dark.Background || normDark.Text != dark.Text {
		t.Fatalf("Theme{Dark:true}.normalized() did not populate dark defaults: %+v", normDark)
	}

	// seriesColor fallback when Series is empty and wrap-around when populated.
	emptySeries := Theme{Accent: "#123456"}
	if got := emptySeries.seriesColor(0); got != "#123456" {
		t.Fatalf("expected empty seriesColor fallback to Accent, got %q", got)
	}
	if got := light.seriesColor(len(light.Series) + 2); got != light.Series[2] {
		t.Fatalf("expected seriesColor modulo wrap-around, got %q want %q", got, light.Series[2])
	}

	// xmlEscape must escape all 5 XML special characters.
	escaped := xmlEscape(`<tag attr="a&b" single='c'>`)
	wantEsc := `&lt;tag attr=&quot;a&amp;b&quot; single=&#39;c&#39;&gt;`
	if escaped != wantEsc {
		t.Fatalf("xmlEscape mismatch:\ngot:  %s\nwant: %s", escaped, wantEsc)
	}

	// runeCellWidth: NUL & combining mark = 0, ASCII = 1, CJK = 2.
	if runeCellWidth(0) != 0 || runeCellWidth('\u0301') != 0 {
		t.Fatalf("expected zero-width for NUL and combining acute accent")
	}
	if runeCellWidth('A') != 1 || runeCellWidth('中') != 2 {
		t.Fatalf("unexpected cell widths: A=%d 中=%d", runeCellWidth('A'), runeCellWidth('中'))
	}

	// measureText covers spaces, CJK, narrow, wide, upper, default.
	if w := measureText("Hello 世界 iW!", 12); w <= 0 {
		t.Fatalf("expected positive measured text width, got %v", w)
	}

	// splitLabelLines normalizes <br>, <br/>, <br />, and literal \n.
	lines := splitLabelLines(`Line1<br>Line2<br/>Line3<br />Line4\nLine5`)
	if len(lines) != 5 || lines[0] != "Line1" || lines[4] != "Line5" {
		t.Fatalf("unexpected splitLabelLines result: %#v", lines)
	}
}

func TestNormalizeSVGEdgeCases(t *testing.T) {
	t.Run("missing-dims-no-viewbox-defaults", func(t *testing.T) {
		raw := `prefix text <svg><rect x="0" y="0" width="10" height="10" fill="#000"/></svg> trailing`
		got, ok := NormalizeSVG(raw)
		if !ok {
			t.Fatalf("expected NormalizeSVG to succeed")
		}
		if !strings.Contains(got, `xmlns="http://www.w3.org/2000/svg"`) {
			t.Fatalf("expected xmlns injection: %s", got)
		}
		if !strings.Contains(got, `width="480"`) || !strings.Contains(got, `height="300"`) || !strings.Contains(got, `viewBox="0 0 480 300"`) {
			t.Fatalf("expected default 480x300 dims and viewBox: %s", got)
		}
		assertValidSVG(t, "default-dims-svg", got)
	})

	t.Run("px-and-pt-units-and-multiline-script-stripped", func(t *testing.T) {
		raw := `<svg xmlns="http://www.w3.org/2000/svg" width="240px" height="120pt">
<SCRIPT type="text/javascript">
  alert("<xss>");
</SCRIPT>
<circle cx="50" cy="50" r="30" fill="#ef4444"/>
</svg>`
		got, ok := NormalizeSVG(raw)
		if !ok {
			t.Fatalf("expected NormalizeSVG to succeed")
		}
		if strings.Contains(strings.ToLower(got), "<script") {
			t.Fatalf("expected multiline uppercase <SCRIPT> to be stripped: %s", got)
		}
		assertValidSVG(t, "px-pt-svg", got)
	})

	t.Run("invalid-viewbox-and-negative-dims", func(t *testing.T) {
		raw := `<svg width="-10" height="0" viewBox="0 0 -5 10"><rect x="0" y="0" width="5" height="5" fill="#111"/></svg>`
		got, ok := NormalizeSVG(raw)
		if !ok {
			t.Fatalf("expected NormalizeSVG to recover with fallback dims")
		}
		if !strings.Contains(got, `width="480"`) || !strings.Contains(got, `height="300"`) {
			t.Fatalf("expected fallback 480x300 dims: %s", got)
		}
		assertValidSVG(t, "invalid-vb-svg", got)
	})

	t.Run("invalid-inputs-rejected", func(t *testing.T) {
		for _, bad := range []string{"", "   ", "<svg><rect/>", "plain text"} {
			if _, ok := NormalizeSVG(bad); ok {
				t.Errorf("expected NormalizeSVG(%q) to return ok=false", bad)
			}
		}
	})
}

func TestMermaidFlowchartComprehensive(t *testing.T) {
	// Frontmatter, comments (full-line, inline, and %% inside quotes), semicolons,
	// all directions, styling directives skipped, all shapes, all connector variants,
	// self-loop, back-edge, XML escaping, and Light/Dark theme polarity.
	src := `---
title: Ignored Frontmatter
---
%% Leading comment
flowchart LR
    classDef hot fill:#f96
    style A fill:#eee
    linkStyle 0 stroke:#333
    click A "https://example.com"
    subgraph "Ingress & <Auth>"
        direction TB
        A[Start &amp; "Init"]:::hot --> B(Validate <User>) ; B ==> C([Token])
        C -.->|Cache Miss| D[(DB <Primary>)]
        D -- "retry" --> B
        D -. "fallback" .-> E{{Hexagon}}
        E == "sync" ==> F[[Subroutine]]
        F <--> G((Hub))
        G <-.-> H[End]
        G <==> I[Mirror]
        H --- J[Plain]
        I === K[Thick]
        J -.- L[Dotted]
        L --> L
    end
    subgraph
        M["Quoted %% NotComment"]
    end
    subgraph [BracketOnly]
        N[LoneNode]
    end
    A --> M %% trailing comment
    M --> N
    end`

	lightTh := DefaultTheme(false)
	darkTh := DefaultTheme(true)

	svgLight, wL, hL, ok := RenderMermaid(src, lightTh)
	if !ok || wL <= 0 || hL <= 0 {
		t.Fatalf("RenderMermaid light failed: ok=%v w=%.1f h=%.1f", ok, wL, hL)
	}
	assertValidSVG(t, "flowchart-comprehensive-light", svgLight)

	svgDark, wD, hD, ok := RenderMermaid(src, darkTh)
	if !ok || wD <= 0 || hD <= 0 {
		t.Fatalf("RenderMermaid dark failed: ok=%v w=%.1f h=%.1f", ok, wD, hD)
	}
	assertValidSVG(t, "flowchart-comprehensive-dark", svgDark)

	// Theme polarity check.
	if !strings.Contains(svgLight, lightTh.Background) || !strings.Contains(svgDark, darkTh.Background) {
		t.Fatalf("expected distinct light/dark background fills in SVG")
	}
	if strings.Contains(svgLight, darkTh.Background) {
		t.Fatalf("light SVG unexpectedly contains dark background color")
	}

	// XML escaping & preserved quoted %% check.
	for _, want := range []string{
		"Ingress &amp; &lt;Auth&gt;",
		"Validate &lt;User&gt;",
		"DB &lt;Primary&gt;",
		"Quoted %% NotComment",
		"Cache Miss",
		"retry",
		"fallback",
		"sync",
		"LoneNode",
	} {
		if !strings.Contains(svgLight, want) {
			t.Errorf("flowchart SVG missing expected text %q", want)
		}
	}
	if strings.Contains(svgLight, "trailing comment") || strings.Contains(svgLight, "Leading comment") {
		t.Errorf("flowchart SVG leaked Mermaid comments into output")
	}

	// Cover all top-level directions (BT, RL, TD, and direction directive).
	for _, dirCase := range []string{
		"flowchart BT\nA --> B\nB --> C\nC --> A",
		"flowchart RL\nA --> B\nB --> C\nC --> A",
		"flowchart TD\ndirection LR\nA --> B",
		"flowchart TD\ndirection RL\nA --> B",
		"flowchart TD\ndirection BT\nA --> B",
		"flowchart LR\ndirection TB\nA --> B\nA --> C\nB --> C",
	} {
		svg, w, h, ok := RenderMermaid(dirCase, lightTh)
		if !ok || w <= 0 || h <= 0 {
			t.Fatalf("direction case failed (%s)", dirCase)
		}
		assertValidSVG(t, "flowchart-dir", svg)
	}

	// Same-rank edge in both TB and LR, plus unbalanced node delimiter fallback.
	sameRank := `flowchart TD
A[NodeA] --> B[NodeB]
A --> C[NodeC]
B --> C
D[Unbalanced`
	svgSR, _, _, ok := RenderMermaid(sameRank, lightTh)
	if !ok {
		t.Fatalf("expected same-rank + unbalanced node flowchart to render")
	}
	assertValidSVG(t, "flowchart-same-rank", svgSR)
}

func TestMermaidSequenceStateClassERComprehensive(t *testing.T) {
	t.Run("sequence-all-features", func(t *testing.T) {
		src := `sequenceDiagram
    autonumber
    actor U as User <Admin>
    participant G as Gateway
    participant S as Service &amp; DB
    activate G
    U->G: Open Arrow
    G-->U: Dotted Open
    U-xG: Cross Solid
    G--xU: Cross Dotted
    U-)S: Async Solid
    S--)U: Async Dotted
    S->>U: Reverse Spanning Long Message Label For Column Gap Expansion
    Note left of U: Left Note
    Note right of S: Right<br/>Multiline Note
    Note over G,S: Spanning Note
    loop Retry 3x
        alt OK
            G->>S: Write <data>
        else Error
            G->>G: Self retry
        end
    end
    opt Unclosed Frame
        U->>G: Final ping
    deactivate G`

		svg, w, h, ok := RenderMermaid(src, DefaultTheme(false))
		if !ok || w <= 0 || h <= 0 {
			t.Fatalf("sequence render failed")
		}
		assertValidSVG(t, "seq-all", svg)
		for _, want := range []string{
			"User &lt;Admin&gt;",
			"Open Arrow",
			"Cross Solid",
			"Left Note",
			"Spanning Note",
			"Write &lt;data&gt;",
			"marker-end=\"url(#arrow-open)\"",
			"marker-end=\"url(#arrow-cross)\"",
			"loop",
			"alt",
			"opt",
		} {
			if !strings.Contains(svg, want) {
				t.Errorf("sequence SVG missing %q", want)
			}
		}

		// Empty sequence diagram returns ok=false.
		if _, _, _, ok := RenderMermaid("sequenceDiagram\nautonumber", DefaultTheme(false)); ok {
			t.Fatalf("expected empty sequence diagram to return ok=false")
		}
	})

	t.Run("state-all-features", func(t *testing.T) {
		src := `stateDiagram-v2
    direction LR
    state "Initializing <Boot>" as Boot
    Boot : Check hardware & config
    note right of Boot
    end note
    [*] --> Boot
    Boot --> Active : ready
    Active --> Active : tick
    Active --> [*] : shutdown`

		svg, _, _, ok := RenderMermaid(src, DefaultTheme(true))
		if !ok {
			t.Fatalf("state render failed")
		}
		assertValidSVG(t, "state-all", svg)
		if !strings.Contains(svg, "Check hardware &amp; config") {
			t.Errorf("state SVG missing escaped description")
		}

		for _, dir := range []string{"RL", "BT"} {
			s, _, _, ok := RenderMermaid("stateDiagram\ndirection "+dir+"\nA --> B", DefaultTheme(false))
			if !ok {
				t.Fatalf("state direction %s failed", dir)
			}
			assertValidSVG(t, "state-dir-"+dir, s)
		}
	})

	t.Run("class-all-relations", func(t *testing.T) {
		src := `classDiagram
    direction LR
    class Solo
    Solo : +int count
    Solo : +Reset()
    class Base {
        +string name
        +Init() error
    }
    Base <|-- ChildA : extends
    ChildA --|> InterfaceB : impl
    Base <|.. ChildC : realizes
    ChildC ..|> InterfaceB : binds
    Base *-- Part : composes
    Base o-- Ref : aggregates
    Part -- Peer : links
    Ref .. Note : annotates
    Peer <-- Caller : invokes
    Caller ..> Solo : uses`

		svg, _, _, ok := RenderMermaid(src, DefaultTheme(false))
		if !ok {
			t.Fatalf("class render failed")
		}
		assertValidSVG(t, "class-all", svg)
		for _, marker := range []string{
			`marker-start="url(#arrow-hollow)"`,
			`marker-end="url(#arrow-hollow)"`,
			`marker-start="url(#arrow-diamond)"`,
			`marker-start="url(#arrow-diamond-open)"`,
		} {
			if !strings.Contains(svg, marker) {
				t.Errorf("class SVG missing expected marker %s", marker)
			}
		}
	})

	t.Run("er-dotted-and-solid", func(t *testing.T) {
		src := `erDiagram
    USER ||--o{ ORDER : "places <online>"
    ORDER }|..|{ ITEM : contains
    USER {
        string id PK
        string email
    }`
		svg, _, _, ok := RenderMermaid(src, DefaultTheme(true))
		if !ok {
			t.Fatalf("er render failed")
		}
		assertValidSVG(t, "er-all", svg)
		if !strings.Contains(svg, "places &lt;online&gt;") || !strings.Contains(svg, `stroke-dasharray="4,3"`) {
			t.Errorf("er SVG missing escaped label or dotted line")
		}
	})
}

func TestMermaidChartsComprehensive(t *testing.T) {
	t.Run("pie-single-and-large-arc-and-empty", func(t *testing.T) {
		single := `pie title Inline <Title>
    "Only Slice" : 100
    "Zero Ignored" : 0`
		svg, _, _, ok := RenderMermaid(single, DefaultTheme(false))
		if !ok {
			t.Fatalf("single-slice pie failed")
		}
		assertValidSVG(t, "pie-single", svg)
		if !strings.Contains(svg, "Inline &lt;Title&gt;") || !strings.Contains(svg, "<circle") {
			t.Errorf("single-slice pie missing title or circle")
		}

		largeArc := `pie
    "Majority" : 75
    "Minority" : 25`
		svg2, _, _, ok := RenderMermaid(largeArc, DefaultTheme(true))
		if !ok {
			t.Fatalf("large-arc pie failed")
		}
		assertValidSVG(t, "pie-large-arc", svg2)
		if !strings.Contains(svg2, " 0 1 1 ") {
			t.Errorf("expected largeArc=1 flag for 75%% slice")
		}

		if _, _, _, ok := RenderMermaid("pie\n    \"Empty\" : 0", DefaultTheme(false)); ok {
			t.Fatalf("expected empty pie to return ok=false")
		}
	})

	t.Run("xychart-autoscale-multibar-negative-and-empty", func(t *testing.T) {
		auto := `xychart-beta
    title "Quarterly <Delta>"
    y-axis "Score"
    bar [-10, 20, 50]
    bar [5, 15, 35]
    line [0, 10, 40]`
		svg, _, _, ok := RenderMermaid(auto, DefaultTheme(false))
		if !ok {
			t.Fatalf("autoscale xychart failed")
		}
		assertValidSVG(t, "xy-auto", svg)
		if !strings.Contains(svg, "Quarterly &lt;Delta&gt;") || !strings.Contains(svg, "<polyline") {
			t.Errorf("xychart missing escaped title or polyline")
		}

		// Constant zero values trigger yMax <= yMin branch; values outside explicit range clamp.
		flat := `xychart
    bar [0, 0, 0]`
		svgFlat, _, _, ok := RenderMermaid(flat, DefaultTheme(true))
		if !ok {
			t.Fatalf("flat xychart failed")
		}
		assertValidSVG(t, "xy-flat", svgFlat)

		clamped := `xychart-beta
    x-axis [A, B]
    y-axis 10 --> 20
    bar [0, 100]`
		svgClamp, _, _, ok := RenderMermaid(clamped, DefaultTheme(false))
		if !ok {
			t.Fatalf("clamped xychart failed")
		}
		assertValidSVG(t, "xy-clamped", svgClamp)

		if _, _, _, ok := RenderMermaid("xychart-beta\n    title \"Empty\"", DefaultTheme(false)); ok {
			t.Fatalf("expected empty xychart to return ok=false")
		}
	})

	t.Run("gantt-units-statuses-long-label-and-empty", func(t *testing.T) {
		src := `gantt
    title Roadmap <Q4>
    dateFormat YYYY-MM-DD
    axisFormat %m-%d
    excludes weekends
    section Core
    Very Long Task Name That Exceeds Maximum Label Width Cap Easily :crit, t1, 2026-01-01, 2w
    Quick Fix :done, t2, 12h
    Bad Unit Task :active, t3, 5x
    NoColonIgnored`
		svg, _, _, ok := RenderMermaid(src, DefaultTheme(false))
		if !ok {
			t.Fatalf("gantt render failed")
		}
		assertValidSVG(t, "gantt-all", svg)
		if !strings.Contains(svg, "Roadmap &lt;Q4&gt;") || !strings.Contains(svg, `fill-opacity="0.45"`) {
			t.Errorf("gantt SVG missing title or done opacity")
		}

		if d, ok := parseGanttDuration("2w"); !ok || d != 14 {
			t.Fatalf("parseGanttDuration(2w) = (%v, %v)", d, ok)
		}
		if d, ok := parseGanttDuration("4h"); !ok || d != 0.5 {
			t.Fatalf("parseGanttDuration(4h) = (%v, %v)", d, ok)
		}
		if _, ok := parseGanttDuration("x"); ok {
			t.Fatalf("expected short invalid duration to fail")
		}
		if _, ok := parseGanttDuration("-3d"); ok {
			t.Fatalf("expected negative duration to fail")
		}

		if _, _, _, ok := RenderMermaid("gantt\n    title Empty", DefaultTheme(false)); ok {
			t.Fatalf("expected empty gantt to return ok=false")
		}
	})
}

func TestRenderDOTComprehensive(t *testing.T) {
	// Undirected graph, all shapes, all rankdirs, comments, chained edges, XML escaping.
	undirected := `strict graph "Net <Topo>" {
    # Hash comment line
    // Slash comment line
    rankdir=RL;
    node [fontname="Inter"];
    edge [color="gray"];
    graph [pad="0.5"];
    subgraph cluster_core {
        label="Core & Edge";
        a [label="Oval", shape=oval];
        b [label="Hex", shape=hexagon];
        c [label="DefaultRounded", shape=unknown_shape];
    }
    a -- b -- c [label="A & B", style=dotted];
    d [label="URL // kept", shape=rect];
    c -- d;
}`
	svg, w, h, ok := RenderDOT(undirected, DefaultTheme(false))
	if !ok || w <= 0 || h <= 0 {
		t.Fatalf("RenderDOT undirected failed")
	}
	assertValidSVG(t, "dot-undirected", svg)
	for _, want := range []string{"Core &amp; Edge", "A &amp; B", "URL // kept", `stroke-dasharray="4,3"`} {
		if !strings.Contains(svg, want) {
			t.Errorf("DOT SVG missing %q", want)
		}
	}

	// Verify unquoted trailing attributes before ']' (shape & edge style) without subgraphs.
	shapesDOT := `digraph Shapes {
    n_dia [label="D", shape=diamond];
    n_cyl [label="C", shape=cylinder];
    n_hex [label="H", shape=hexagon];
    n_oval [label="O", shape=oval];
    n_box [label="B", shape=box];
    n_def [label="R", shape=custom];
    n_dia -> n_cyl [style=dashed];
    n_cyl -> n_hex -> n_oval -> n_box -> n_def;
}`
	svgShapes, _, _, ok := RenderDOT(shapesDOT, DefaultTheme(false))
	if !ok {
		t.Fatalf("RenderDOT shapes failed")
	}
	assertValidSVG(t, "dot-shapes", svgShapes)
	for _, want := range []string{"<polygon", "<ellipse", "<circle", `stroke-dasharray="4,3"`} {
		if !strings.Contains(svgShapes, want) {
			t.Errorf("DOT shapes SVG missing %q", want)
		}
	}

	// Cover BT and TB rankdir and Light/Dark polarity.
	for _, rd := range []string{"BT", "TB"} {
		s, _, _, ok := RenderDOT(fmt.Sprintf(`digraph G { rankdir=%s; x -> y; }`, rd), DefaultTheme(true))
		if !ok {
			t.Fatalf("RenderDOT rankdir=%s failed", rd)
		}
		assertValidSVG(t, "dot-"+rd, s)
	}

	// Non-DOT & empty-body inputs must return ok=false without panicking.
	for _, bad := range []string{"", "not a graph", "digraph G { }", "digraph G { // only comment\n }"} {
		if _, _, _, ok := RenderDOT(bad, DefaultTheme(false)); ok {
			t.Errorf("expected RenderDOT(%q) to return ok=false", bad)
		}
	}
}

func TestRenderMathSVGComprehensive(t *testing.T) {
	cases := []struct {
		name    string
		tex     string
		display bool
		wantSub string
	}{
		{"nth-root-and-frac-variants", `\dfrac{a}{b} + \tfrac{c}{d} + \cfrac{1}{2} + \sqrt[3]{x^2 + y}`, true, "<path"},
		{"styles-and-blackboard", `\text{where } \mathbf{v} \in \mathbb{RZNQCEPX}, \mathit{abc}, \mathcal{F}, \mathrm{d}x`, false, "ℝℤℕℚℂ𝔼ℙX"},
		{"accents-all", `\hat{x} + \bar{y} + \overline{z+1} + \vec{v} + \tilde{a} + \dot{q} + \ddot{q}`, true, "→"},
		{"delimiters-all", `\left( \frac{a}{b} \right] + \left\{ x \middle| y \right\} + \left\| v \right\| + \left\langle u, v \right\rangle + \left. f \right|_0^1`, true, "‖"},
		{"spaces-and-escapes", `a\,b\:c\;d\!e\ f\quad g\qquad h \{ \} \% \$ \& \# \_ \| \?`, false, "&amp;"},
		{"bigops-display", `\displaystyle \sum_{i=1}^n \prod_{j=1}^m \coprod_k \int_0^\infty \iint_D \oint_C \bigcup_a \bigcap_b \lim_{x \to 0} \sin(x)`, true, "∮"},
		{"bigops-inline", `\sum_{i=1}^n \max_{x} x_i^2`, false, "∑"},
		{"matrix-variants", `\begin{bmatrix} 1 & 2 \\ 3 & 4 \end{bmatrix} + \begin{Bmatrix} a \\ b \end{Bmatrix} + \begin{vmatrix} 1 & 0 \\ 0 & 1 \end{vmatrix} + \begin{Vmatrix} x \end{Vmatrix} + \begin{cases} 1 & x > 0 \\ 0 & x \le 0 \end{cases}`, true, "≤"},
		{"greek-and-xml-escape", `\alpha + \beta + \Gamma + \Omega < \infty > 0, \text{a < b & c}`, false, "&lt;"},
		{"cjk-and-unicode", `\text{面积} = \pi r^2`, false, "面"},
		{"unknown-command-passthrough", `\unknowncmd + \left\unknown x \right.`, false, "unknowncmd"},
		{"unbalanced-braces-and-trailing-bs", `\frac{1}{2 + {3 + \sqrt{x` + `\`, true, "<line"},
		{"unclosed-left-and-matrix", `\left( x + \begin{pmatrix} 1 & 2 \\ 3`, true, "("},
		{"bare-raw-arg", `\mathbb R + \mathbf v`, false, "ℝ"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Pass 0 fontSize and empty ink/fontFamily on half the cases to exercise defaults.
			fs := 15.0
			ink := "#111111"
			if tc.display {
				fs = 0
				ink = ""
			}
			svg, w, above, below, ok := RenderMathSVG(tc.tex, fs, tc.display, ink, "")
			if !ok || w <= 0 || above <= 0 || below <= 0 {
				t.Fatalf("RenderMathSVG(%q) failed: ok=%v w=%.1f a=%.1f b=%.1f", tc.tex, ok, w, above, below)
			}
			assertValidSVG(t, "math-"+tc.name, svg)
			if tc.wantSub != "" && !strings.Contains(svg, tc.wantSub) {
				t.Errorf("math SVG missing %q:\n%s", tc.wantSub, svg)
			}
		})
	}

	// Empty / whitespace / style-only commands return ok=false cleanly.
	for _, empty := range []string{"", "   \n\t ", `\displaystyle`, `}`, `&`} {
		if _, _, _, _, ok := RenderMathSVG(empty, 14, false, "#000", ""); ok {
			t.Errorf("expected RenderMathSVG(%q) to return ok=false", empty)
		}
	}
}

func TestASCIIAllBoxGlyphsAndEdgeCases(t *testing.T) {
	// Exercise every single box-drawing, corner, double-line, tee, half-connector,
	// arrowhead glyph, tabs, common indentation, CJK wide chars, combining marks, and XML escaping.
	allGlyphs := "\n\n" +
		"    \t┌─━┄┈═┐ ┏━┓ ╭─╮ ╔═╗\n" +
		"    \t│┃┆┊║ │ ┃ ┃ │ │ ║ ║\n" +
		"    \t├┣┤┫┬┳┴┻┼╋ ╴╶╵╷\n" +
		"    \t└─┘ ┗━┛ ╰─╯ ╚═╝\n" +
		"    \t►▶▸ ◄◀◂ ▼▾ ▲▴\n" +
		"    \t<Tag & \"Quote\"> e\u0301 中文\n\n"

	if !LooksLikeASCIIDiagram(allGlyphs) {
		t.Fatalf("expected allGlyphs to be recognized as ASCII diagram")
	}
	for _, dark := range []bool{false, true} {
		th := DefaultTheme(dark)
		svg, w, h, ok := RenderASCII(allGlyphs, th)
		if !ok || w <= 0 || h <= 0 {
			t.Fatalf("RenderASCII(dark=%v) failed", dark)
		}
		assertValidSVG(t, "ascii-all-glyphs", svg)
		if !strings.Contains(svg, th.Background) {
			t.Errorf("RenderASCII(dark=%v) missing theme background", dark)
		}
		if !strings.Contains(svg, "&lt;Tag &amp; &quot;Quote&quot;&gt;") {
			t.Errorf("RenderASCII missing XML-escaped text")
		}
		if !strings.Contains(svg, "<polygon") || !strings.Contains(svg, "<path") {
			t.Errorf("RenderASCII missing arrowhead polygons or rounded-corner paths")
		}
	}

	// ASCII arrow-based flow without classic +---+ box.
	arrowFlow := "Client --> Gateway\n  | \nGateway <== Worker"
	if !LooksLikeASCIIDiagram(arrowFlow) {
		t.Fatalf("expected arrow+pipe flow to be recognized as ASCII diagram")
	}

	// Empty and whitespace inputs return ok=false.
	for _, bad := range []string{"", "   \n\t\n  "} {
		if LooksLikeASCIIDiagram(bad) {
			t.Errorf("LooksLikeASCIIDiagram(%q) should be false", bad)
		}
		if _, _, _, ok := RenderASCII(bad, DefaultTheme(false)); ok {
			t.Errorf("RenderASCII(%q) should return ok=false", bad)
		}
	}
}

func TestParseHTMLEdgeCases(t *testing.T) {
	// Details without <summary> defaults to "Details", closed by default.
	det, ok := ParseHTMLDetails(`<details>Body <script>alert(1)</script> text</details>`)
	if !ok || det.DefaultOpen || det.Summary != "Details" || !strings.Contains(det.Body, "Body") {
		t.Fatalf("unexpected default details parse: %+v ok=%v", det, ok)
	}

	// Empty <summary> falls back to "Details"; tags in summary are stripped.
	detEmptySum, ok := ParseHTMLDetails(`<details open><summary>  <span></span> </summary>Content</details>`)
	if !ok || !detEmptySum.DefaultOpen || detEmptySum.Summary != "Details" || detEmptySum.Body != "Content" {
		t.Fatalf("unexpected empty summary details parse: %+v ok=%v", detEmptySum, ok)
	}

	// Entities and <br/> in summary.
	detEnt, ok := ParseHTMLDetails(`<details><summary>A &amp; B &lt;C&gt;<br/>Sub</summary>Inner</details>`)
	if !ok || detEnt.Summary != "A & B <C>\nSub" {
		t.Fatalf("unexpected entity summary: %q", detEnt.Summary)
	}

	if _, ok := ParseHTMLDetails(`<div>not details</div>`); ok {
		t.Fatalf("expected non-details to fail")
	}

	// Table without <th> header row, mismatched column counts, empty <tr>, nested tags & entities.
	rawTable := `<table>
<tr></tr>
<tr><td><b>Alpha</b> &amp; 1</td><td>Line1<br/>Line2</td><td>Extra</td></tr>
<tr><td>&lt;script&gt;</td></tr>
</table>`
	tbl, ok := ParseHTMLTable(rawTable)
	if !ok {
		t.Fatalf("expected headerless table to parse")
	}
	if len(tbl.Headers) != 0 || len(tbl.Rows) != 2 {
		t.Fatalf("unexpected table shape: headers=%v rows=%v", tbl.Headers, tbl.Rows)
	}
	if tbl.Rows[0][0] != "Alpha & 1" || tbl.Rows[0][1] != "Line1\nLine2" || len(tbl.Rows[0]) != 3 || len(tbl.Rows[1]) != 1 {
		t.Fatalf("unexpected table rows: %#v", tbl.Rows)
	}

	// Empty tables and non-tables rejected.
	for _, bad := range []string{"<table></table>", "<table><tr></tr></table>", "<div>nope</div>"} {
		if _, ok := ParseHTMLTable(bad); ok {
			t.Errorf("expected ParseHTMLTable(%q) to return ok=false", bad)
		}
	}
}

func TestMalformedAndLargeInputsNoPanic(t *testing.T) {
	// Build a moderately large flowchart (80 nodes) and math expression to verify bounded execution.
	var bigFlow strings.Builder
	bigFlow.WriteString("flowchart TD\n")
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&bigFlow, "N%d[Node %d] --> N%d[Node %d]\n", i, i, (i+1)%80, (i+1)%80)
	}

	garbage := []string{
		"",
		"\x00\x01\x02\xff\xfe",
		strings.Repeat("{", 200),
		strings.Repeat("}", 200),
		strings.Repeat(`\frac{`, 60),
		"flowchart TD\n" + strings.Repeat("A --> ", 100),
		"flowchart TD\nsubgraph\nsubgraph\nend\nend\nend",
		"sequenceDiagram\nalt\nelse\nend\nend\nA->>: empty\n: colon",
		"stateDiagram-v2\n[*] --> [*]\n:::\nstate \"x\" as",
		"classDiagram\nclass {\n}\nA <|-- ",
		"erDiagram\nENTITY {\n",
		"pie\n\"bad\" : notanumber\n\"neg\" : -5",
		"xychart-beta\nx-axis [\ny-axis 10 --> 5\nbar [nan, inf]",
		"gantt\n:missingname\ntask :,,,",
		"digraph { subgraph a { subgraph b { x -> ; } ",
		`<svg width="abc" height="def" viewBox="1 2"><script>x</script></svg>`,
		`<details><summary><details></details>`,
		`<table><tr><td>unclosed`,
		bigFlow.String(),
	}

	th := DefaultTheme(false)
	for i, input := range garbage {
		t.Run(fmt.Sprintf("case_%d", i), func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panic on input %d: %v", i, r)
				}
			}()
			if svg, w, h, ok := RenderMermaid(input, th); ok {
				if w <= 0 || h <= 0 || !strings.Contains(svg, "<svg") {
					t.Fatalf("invalid mermaid SVG output for case %d", i)
				}
			}
			if svg, w, h, ok := RenderDOT(input, th); ok {
				if w <= 0 || h <= 0 || !strings.Contains(svg, "<svg") {
					t.Fatalf("invalid DOT SVG output for case %d", i)
				}
			}
			if svg, w, a, b, ok := RenderMathSVG(input, 14, true, "#111", ""); ok {
				if w <= 0 || a <= 0 || b <= 0 || !strings.Contains(svg, "<svg") {
					t.Fatalf("invalid math SVG output for case %d", i)
				}
			}
			_ = LooksLikeASCIIDiagram(input)
			if svg, w, h, ok := RenderASCII(input, th); ok {
				if w <= 0 || h <= 0 || !strings.Contains(svg, "<svg") {
					t.Fatalf("invalid ASCII SVG output for case %d", i)
				}
			}
			_, _ = NormalizeSVG(input)
			_, _ = ParseHTMLDetails(input)
			_, _ = ParseHTMLTable(input)
		})
	}
}

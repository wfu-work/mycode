package diagram

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func assertValidSVG(t *testing.T, name, svgStr string) {
	t.Helper()
	if !strings.Contains(svgStr, "<svg") || !strings.Contains(svgStr, "</svg>") {
		t.Fatalf("%s: output missing <svg> wrapper:\n%s", name, svgStr)
	}
	parsed, err := ui.ParseSVG([]byte(svgStr))
	if err != nil {
		t.Fatalf("%s: ui.ParseSVG failed: %v\nSVG:\n%s", name, err, svgStr)
	}
	w, h := parsed.Size()
	if w <= 0 || h <= 0 {
		t.Fatalf("%s: expected positive SVG size, got %.1fx%.1f", name, w, h)
	}
}

func TestNormalizeSVG(t *testing.T) {
	raw := `<svg viewBox="0 0 200 120"><script>alert(1)</script><rect x="10" y="10" width="180" height="100" fill="#3b82f6"/></svg>`
	got, ok := NormalizeSVG(raw)
	if !ok {
		t.Fatalf("expected NormalizeSVG to succeed")
	}
	if strings.Contains(got, "<script") {
		t.Fatalf("expected script tag to be stripped: %s", got)
	}
	assertValidSVG(t, "normalized-svg", got)

	pct := `<svg width="100%" height="100%" viewBox="0 0 320 180"><circle cx="160" cy="90" r="60" fill="#22c55e"/></svg>`
	gotPct, ok := NormalizeSVG(pct)
	if !ok {
		t.Fatalf("expected percentage-sized SVG to normalize from viewBox")
	}
	assertValidSVG(t, "pct-svg", gotPct)

	if _, ok := NormalizeSVG("<div>not svg</div>"); ok {
		t.Fatalf("expected non-SVG HTML to be rejected")
	}
}

func TestLooksLikeASCIIDiagramAndRender(t *testing.T) {
	unicodeSeq := `Service Alpha                      Service Beta
─────────────────────────          ─────────────────────────
1. Send request ─────────────────► POST /mock/items
   Header: X-Mock-ID: <id>              Validate payload
2. Sync stream ◄────────────────► (Mock multiplexed channel)`

	if !LooksLikeASCIIDiagram(unicodeSeq) {
		t.Fatalf("expected Unicode sequence diagram to be detected")
	}
	for _, dark := range []bool{false, true} {
		svg, w, h, ok := RenderASCII(unicodeSeq, DefaultTheme(dark))
		if !ok || w <= 0 || h <= 0 {
			t.Fatalf("RenderASCII(dark=%v) failed: ok=%v w=%.1f h=%.1f", dark, ok, w, h)
		}
		assertValidSVG(t, "ascii-unicode-seq", svg)
	}

	cjkSeq := `节点甲（模拟环境）                        节点乙（模拟网关）
───────────────────────                  ───────────────────────
1. 发送模拟请求 ───────────────────────► GET /mock/ping
   │
   ├── 转发任务 ───────────────────────► 1. 解析路径 /mock/<id>
   │                                     2. 查询表 items[id]`
	if !LooksLikeASCIIDiagram(cjkSeq) {
		t.Fatalf("expected mixed CJK/ASCII sequence diagram to be detected")
	}
	svgCJK, _, _, ok := RenderASCII(cjkSeq, DefaultTheme(false))
	if !ok {
		t.Fatalf("expected mixed CJK/ASCII diagram to render")
	}
	assertValidSVG(t, "ascii-cjk-seq", svgCJK)

	classicBox := `+----------+     +----------+
|  Client  | --> |  Server  |
+----------+     +----------+`
	if !LooksLikeASCIIDiagram(classicBox) {
		t.Fatalf("expected classic ASCII box diagram to be detected")
	}

	// Negative cases: logs, git diffs, markdown tables, plain text.
	negatives := []struct {
		name string
		src  string
	}{
		{"plain-log", "2026-01-01 INFO starting server\n2026-01-01 INFO listening on :8080\n2026-01-01 INFO ready"},
		{"git-diff", "diff --git a/foo.go b/foo.go\n--- a/foo.go\n+++ b/foo.go\n@@ -1,2 +1,2 @@\n-old\n+new"},
		{"md-table", "| Name | Value |\n| --- | --- |\n| Alpha | 1 |\n| Beta | 2 |"},
		{"short", "a -> b\nc -> d"},
	}
	for _, tc := range negatives {
		if LooksLikeASCIIDiagram(tc.src) {
			t.Errorf("%s: should not be classified as ASCII diagram", tc.name)
		}
	}
}

func TestRenderMermaidAllTypes(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "flowchart-td-subgraph",
			src: `flowchart TD
    subgraph Backend ["API Layer"]
        A[Client Request] --> B{Authenticated?}
        B -->|Yes| C[(Database)]
        B -.->|No| D([401 Unauthorized])
    end
    C ==> E((Response))
    E --> A`,
		},
		{
			name: "graph-lr",
			src: `graph LR
    A[Build] & B[Lint] --> C{Tests Pass?}
    C -->|Yes| D[[Release]]`,
		},
		{
			name: "sequence",
			src: `sequenceDiagram
    participant A as Service A
    participant B as Service B
    participant C as Service C
    A->>B: POST /mock/jobs
    B->>C: Dispatch Job #1
    Note over C: Process mock task
    alt Queue healthy
        C-->>B: Stream chunks
        B-->>A: Progress events
    else Queue full
        B-->>A: 503 Busy
    end
    C->>C: Record metrics`,
		},
		{
			name: "state-v2",
			src: `stateDiagram-v2
    [*] --> Idle
    Idle --> Running : start
    Running --> Waiting : approval_needed
    Waiting --> Running : approved
    Running --> [*] : done`,
		},
		{
			name: "class",
			src: `classDiagram
    class Engine {
        +string id
        +Run() error
    }
    class Worker {
        +Execute()
    }
    Engine *-- Worker : owns`,
		},
		{
			name: "er",
			src: `erDiagram
    REPO ||--o{ WORKTREE : contains
    WORKTREE ||--o{ THREAD : hosts
    REPO {
        string id PK
        string path
    }`,
		},
		{
			name: "pie",
			src: `pie showData
    title Test Coverage
    "Go Core" : 62
    "Native UI" : 28
    "Scripts" : 10`,
		},
		{
			name: "xychart",
			src: `xychart-beta
    title "Latency (ms)"
    x-axis [Mon, Tue, Wed, Thu, Fri]
    y-axis "ms" 0 --> 120
    bar [45, 72, 60, 95, 52]
    line [40, 68, 55, 88, 48]`,
		},
		{
			name: "gantt",
			src: `gantt
    title Release Plan
    dateFormat YYYY-MM-DD
    section Core
    Parser :done, p1, 2026-01-01, 3d
    Layout :active, p2, after p1, 4d
    section UI
    Hooks :p3, after p2, 2d`,
		},
	}

	for _, tc := range cases {
		for _, dark := range []bool{false, true} {
			svg, w, h, ok := RenderMermaid(tc.src, DefaultTheme(dark))
			if !ok || w <= 0 || h <= 0 {
				t.Fatalf("%s (dark=%v): RenderMermaid failed: ok=%v w=%.1f h=%.1f", tc.name, dark, ok, w, h)
			}
			assertValidSVG(t, tc.name, svg)
		}
	}

	if _, _, _, ok := RenderMermaid("mindmap\n  root((Central))\n    Branch", DefaultTheme(false)); ok {
		t.Fatalf("expected unsupported mermaid type to return ok=false")
	}
}

func TestRenderDOT(t *testing.T) {
	src := `digraph G {
    rankdir=LR;
    subgraph cluster_net {
        label="Network";
        client [label="Client", shape=box];
        proxy [label="Proxy", shape=diamond];
    }
    db [label="Storage", shape=cylinder];
    client -> proxy [label="TLS"];
    proxy -> db [label="SQL", style=dashed];
}`
	svg, w, h, ok := RenderDOT(src, DefaultTheme(true))
	if !ok || w <= 0 || h <= 0 {
		t.Fatalf("RenderDOT failed: ok=%v w=%.1f h=%.1f", ok, w, h)
	}
	assertValidSVG(t, "dot-digraph", svg)
}

func TestRenderMathSVG(t *testing.T) {
	exprs := []struct {
		name    string
		tex     string
		display bool
	}{
		{"quadratic", `x = \frac{-b \pm \sqrt{b^2 - 4ac}}{2a}`, true},
		{"sum-limits", `\sum_{i=1}^{n} x_i^2 \le \infty`, true},
		{"matrix", `A = \begin{pmatrix} 1 & 2 \\ 3 & 4 \end{pmatrix}`, true},
		{"inline-euler", `e^{i\pi} + 1 = 0`, false},
		{"inline-set", `\forall x \in \mathbb{R}, \alpha_k \ge 0`, false},
	}
	for _, tc := range exprs {
		svg, w, h, d, ok := RenderMathSVG(tc.tex, 14, tc.display, "#222222", "")
		if !ok || w <= 0 || h <= 0 || d <= 0 {
			t.Fatalf("%s: RenderMathSVG failed: ok=%v w=%.1f h=%.1f d=%.1f", tc.name, ok, w, h, d)
		}
		assertValidSVG(t, tc.name, svg)
	}
}

func TestParseHTMLBlocks(t *testing.T) {
	rawDetails := `<details open><summary>Build <b>Logs</b></summary>
Step 1 passed.
Step 2 passed.
</details>`
	det, ok := ParseHTMLDetails(rawDetails)
	if !ok {
		t.Fatalf("expected ParseHTMLDetails to succeed")
	}
	if !det.DefaultOpen || det.Summary != "Build Logs" || !strings.Contains(det.Body, "Step 1 passed.") {
		t.Fatalf("unexpected details parsed: %+v", det)
	}

	rawTable := `<table>
<thead><tr><th>Feature</th><th>Status</th></tr></thead>
<tbody>
<tr><td>Mermaid</td><td>Supported</td></tr>
<tr><td>SVG</td><td>Supported</td></tr>
</tbody>
</table>`
	tbl, ok := ParseHTMLTable(rawTable)
	if !ok {
		t.Fatalf("expected ParseHTMLTable to succeed")
	}
	if len(tbl.Headers) != 2 || tbl.Headers[0] != "Feature" || len(tbl.Rows) != 2 || tbl.Rows[1][0] != "SVG" {
		t.Fatalf("unexpected table parsed: %+v", tbl)
	}
}

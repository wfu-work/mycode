package mycodeui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMarkdownDiagramsRenderToggleAndLightbox(t *testing.T) {
	diagramMD := strings.Join([]string{
		"### 1. Mermaid 流程图",
		"",
		"```mermaid",
		"flowchart LR",
		"    A[节点甲] --> B{路由判断}",
		"    B -->|分支一| C[(模拟存储)]",
		"```",
		"",
		"### 2. ASCII / Unicode 字符画",
		"",
		"```text",
		"节点甲（模拟客户端）                     节点乙（模拟网关）",
		"───────────────────────                  ──────────────────────",
		"1. 发送模拟握手 ───────────────────────► GET /mock/health",
		"   │                                     校验模拟字段通过",
		"   ├── 派发请求 ───────────────────────► 1. 解析前缀 /mock/<id>",
		"   │                                     2. 查找记录 items[id]",
		"```",
		"",
		"### 3. 内联 SVG、数学公式与 HTML 块",
		"",
		`<svg viewBox="0 0 220 64"><rect x="4" y="4" width="212" height="56" rx="10" fill="#2f6fdd" fill-opacity="0.14" stroke="#2f6fdd" stroke-width="1.5"/><text x="110" y="34" font-size="13" fill="#2f6fdd" text-anchor="middle" dominant-baseline="central">Inline SVG Preview</text></svg>`,
		"",
		`行内公式 $e^{i\pi} + 1 = 0$ 与块级公式：`,
		"",
		"$$",
		`x = \frac{-b \pm \sqrt{b^2 - 4ac}}{2a}`,
		"$$",
		"",
		`<details><summary>构建日志详情</summary>所有 14 项检查全部通过。</details>`,
		"",
		`<table><thead><tr><th>类型</th><th>状态</th></tr></thead><tbody><tr><td>Mermaid</td><td>已支持</td></tr><tr><td>SVG</td><td>已支持</td></tr></tbody></table>`,
	}, "\n")

	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
		code   string
		diag   string
		expand string
	}{
		{"light-zh", false, "zh-Hans", "源码", "图表", "放大查看"},
		{"dark-en", true, "en", "Code", "Diagram", "Expand diagram"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			app.SidebarHidden = true
			app.ShowDiff = false
			th := app.activeThread()
			th.Messages = []*Message{
				{ID: "m-u1", IsUser: true, Text: "展示常见图表"},
				{ID: "m-a1", Text: diagramMD},
			}
			app.Sync()
			tester.Frame()

			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "diagrams-"+tc.name+".png"), tester.Image())
			}

			// Standalone <svg> paragraph must render as an SVG diagram card rather than literal XML text.
			if tester.HasText("<svg viewBox=") {
				t.Fatalf("%s: expected standalone <svg> paragraph to render as SVG card, not raw text", tc.name)
			}
			// Single-dollar inline math must render as an inline object rather than raw TeX delimiters.
			if tester.HasText(`$e^{i\pi}`) {
				t.Fatalf("%s: expected single-dollar inline math to render instead of raw TeX", tc.name)
			}

			// Diagram cards should expose the Diagram/Code toggle and Expand controls.
			if !tester.HasText(tc.code) {
				t.Fatalf("%s: expected diagram card toggle %q to be visible", tc.name, tc.code)
			}
			if _, ok := tester.Find(tc.expand); !ok {
				t.Fatalf("%s: expected expand diagram button %q to be visible", tc.name, tc.expand)
			}

			// Toggle the first diagram card to raw code and back to diagram.
			if err := tester.Click(tc.code); err != nil {
				t.Fatalf("%s: click toggle to code: %v", tc.name, err)
			}
			tester.Frame()
			if !tester.HasText(tc.diag) {
				t.Fatalf("%s: expected toggle label %q after switching to code view", tc.name, tc.diag)
			}
			if err := tester.Click(tc.diag); err != nil {
				t.Fatalf("%s: click toggle back to diagram: %v", tc.name, err)
			}
			tester.Frame()

			// Clicking Expand opens Lightbox with an SVG data URI.
			if err := tester.Click(tc.expand); err != nil {
				t.Fatalf("%s: click expand diagram: %v", tc.name, err)
			}
			tester.Frame()
			if !strings.HasPrefix(app.LightboxImagePath, "data:image/svg+xml;base64,") {
				t.Fatalf("%s: expected LightboxImagePath to be SVG data URI, got %q", tc.name, app.LightboxImagePath)
			}
			if got := lightboxDisplayTitle(app.LightboxImagePath); got != "diagram.svg" {
				t.Fatalf("%s: lightboxDisplayTitle = %q, want diagram.svg", tc.name, got)
			}
			app.closeImageLightbox()
			app.Sync()
			tester.Frame()

			// HTML <details> should start collapsed and reveal body when clicked.
			if tester.HasText("所有 14 项检查全部通过。") {
				t.Fatalf("%s: expected collapsed <details> body to be hidden initially", tc.name)
			}
			if err := tester.Click("构建日志详情"); err != nil {
				t.Fatalf("%s: click <details> summary: %v", tc.name, err)
			}
			tester.Frame()
			if !tester.HasText("所有 14 项检查全部通过。") {
				t.Fatalf("%s: expected <details> body to be visible after clicking summary", tc.name)
			}

			// HTML <table> headers and cells should be rendered.
			if !tester.HasText("Mermaid") || !tester.HasText("已支持") {
				t.Fatalf("%s: expected HTML table cells to render", tc.name)
			}
		})
	}
}

func TestMarkdownMermaidChartsAndDOTShowcase(t *testing.T) {
	showcaseMD := strings.Join([]string{
		"### Sequence Diagram",
		"",
		"```mermaid",
		"sequenceDiagram",
		"    participant A as Service A",
		"    participant B as Service B",
		"    participant C as Service C",
		"    A->>B: POST /mock/jobs",
		"    B->>C: Forward Task #1",
		"    C-->>B: 202 Accepted",
		"    B-->>A: 202 Accepted",
		"```",
		"",
		"### Pie & XY Chart & Graphviz DOT",
		"",
		"```mermaid",
		"pie showData",
		"    title Language Split",
		`    "Go" : 65`,
		`    "Swift" : 20`,
		`    "Kotlin" : 15`,
		"```",
		"",
		"```mermaid",
		"xychart-beta",
		`    title "Build Duration (s)"`,
		"    x-axis [Mon, Tue, Wed, Thu, Fri]",
		`    y-axis "sec" 0 --> 60`,
		"    bar [32, 28, 41, 25, 22]",
		"    line [30, 27, 36, 24, 21]",
		"```",
		"",
		"```dot",
		"digraph G {",
		"    rankdir=LR;",
		`    parse [label="Parse"];`,
		`    layout [label="Layout"];`,
		`    svg [label="SVG"];`,
		"    parse -> layout -> svg;",
		"}",
		"```",
	}, "\n")

	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			app.SidebarHidden = true
			app.ShowDiff = false
			th := app.activeThread()
			th.Messages = []*Message{
				{ID: "m-u1", IsUser: true, Text: "Show sequence, charts, and DOT"},
				{ID: "m-a1", Text: showcaseMD},
			}
			app.Sync()
			tester.Frame()

			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "diagrams-showcase-"+tc.name+".png"), tester.Image())
			}

			if !tester.HasText("mermaid") || !tester.HasText("graphviz") {
				t.Fatalf("%s: expected mermaid and graphviz diagram badges", tc.name)
			}
		})
	}
}

func TestPlainTextLogsDoNotTriggerASCIIDiagramCard(t *testing.T) {
	plainMD := strings.Join([]string{
		"```text",
		"2026-01-01 INFO server started on :8080",
		"2026-01-01 INFO loaded 3 plugins",
		"2026-01-01 INFO ready to accept traffic",
		"```",
	}, "\n")

	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	th.Messages = []*Message{
		{ID: "m-u1", IsUser: true, Text: "Show server logs"},
		{ID: "m-a1", Text: plainMD},
	}
	app.Sync()
	tester.Frame()

	if tester.HasText("Expand diagram") {
		t.Fatalf("ordinary plain-text logs must stay a normal code block, not a diagram card")
	}
	if !tester.HasText("ready to accept traffic") {
		t.Fatalf("expected plain-text log content to render in default code block")
	}
}

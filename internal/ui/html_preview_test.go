package mycodeui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHTMLPreviewRouting(t *testing.T) {
	for _, lang := range []string{"zh-Hans", "en"} {
		t.Run(lang, func(t *testing.T) {
			a, tester := newHeadlessApp(lang == "zh-Hans", lang)
			th := a.activeThread()
			th.WorktreePath = t.TempDir()
			path := filepath.Join(th.WorktreePath, "page one.HTML")
			write := func(s string) {
				if err := os.WriteFile(path, []byte(s), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write("<h1>preview</h1>\n<button>click</button>")
			th.Messages = []*Message{{ID: "reply", Text: "[Open website](page%20one.HTML)"}}
			a.OpenURLInBrowserPanel("localhost:3000")
			old := a.activeRightPanelTab()
			blank := a.OpenNewRightPanel(RightPanelBrowser)
			a.Sync()
			tester.Frame()
			a.openMarkdownLink("page%20one.HTML")
			tester.Frame()
			var linked *overviewArtifactItem
			for _, item := range a.collectOverviewArtifacts(th) {
				if item.title == "Open website" {
					linked = &item
				}
			}
			if linked == nil {
				t.Fatal("missing linked HTML artifact")
			}
			linked.onClick()
			tester.Frame()
			tab := a.activeRightPanelTab()
			if tab != blank || tab.Browser.html == nil || tab.Browser.html.failed || old.Browser.URL != "http://localhost:3000" {
				t.Fatal("HTML did not use blank tab")
			}
			p := tab.Browser.html
			click := func(key string) {
				t.Helper()
				if err := tester.Click(a.t(key)); err != nil {
					t.Fatal(err)
				}
				tester.Frame()
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "html-preview-"+lang+".png"), tester.Image())
			}
			click("html.desktop")
			if p.width != 1280 {
				t.Fatal(p.width)
			}
			click("html.phone")
			if p.width != 390 {
				t.Fatal(p.width)
			}
			click("diff.source")
			if !p.showSource {
				t.Fatal("source not selected")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "html-"+lang+".png"), tester.Image())
			}
			click("diff.preview")
			if a.OpenFileInPreviewPanel(path, "page one.HTML") != tab || p.showSource || p.revision != 1 {
				t.Fatal("preview lost state")
			}
			tester.Frame()
			write("<h2>updated</h2>")
			if !p.doc.Changed() {
				t.Fatal("expected stale preview")
			}
			click("rightPanel.browserReload")
			if !strings.Contains(p.doc.Document, "updated") {
				t.Fatal("stale page after reload")
			}
			a.openMarkdownLink("page%20one.HTML#L2")
			if f := a.activePreviewFile(); f == nil || f.previewLine != 2 || a.activeRightPanelTab().Kind != RightPanelDiff {
				t.Fatal("line link must open source")
			}
			other := filepath.Join(t.TempDir(), "page one.HTML")
			if err := os.WriteFile(other, []byte("<p>other</p>"), 0600); err != nil {
				t.Fatal(err)
			}
			a.openMarkdownLink(other)
			second := a.activeRightPanelTab()
			if second == tab || second.Browser.html.failed || !strings.Contains(second.Browser.html.doc.Document, "other") {
				t.Fatal("same name mixed different files")
			}
			a.openMarkdownLink("page%20one.HTML:1")
			if a.activeRightPanelTab().Kind != RightPanelDiff {
				t.Fatal("line link hidden by HTML")
			}
			a.openHTMLFile(th.WorktreePath, "missing.html")
			if !a.activeRightPanelTab().Browser.html.failed {
				t.Fatal("missing failure")
			}
			a.openHTMLCode("<p>hello</p>")
			if a.activeRightPanelTab().Browser.html.source.PanelDiff.New.String() != "<p>hello</p>" {
				t.Fatal("bad snippet")
			}
		})
	}
}

func TestHTMLPreviewFromCodeBlock(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	a.ShowDiff = false
	th := a.activeThread()
	th.WorktreePath = t.TempDir()
	const code = "<button>Run</button>"
	th.Messages = []*Message{{ID: "reply", Text: "```html\n" + code + "\n```"}}
	a.Sync()
	tester.Frame()
	if err := tester.Click(a.t("diff.preview")); err != nil {
		t.Fatalf("preview button missing: %v (%v)", err, tester.Texts())
	}
	tester.Frame()
	tab := a.activeRightPanelTab()
	if tab == nil || tab.Browser == nil || tab.Browser.html == nil {
		t.Fatal("preview did not open in browser")
	}
	p := tab.Browser.html
	if p.showSource || p.failed || strings.TrimSpace(p.source.PanelDiff.New.String()) != code {
		t.Fatal("code block was not previewed")
	}
}

func TestBrowserAndHTMLPreviewCopyLinkButton(t *testing.T) {
	a, tester := newHeadlessApp(false, "zh-Hans")
	defer a.Close()

	// 1. Web browser tab: copies normalized URL and morphs to copied state.
	a.OpenURLInBrowserPanel("http://localhost:3000/preview?tab=1")
	a.Sync()
	tester.Resize(1280, 820)
	tester.Frame()

	if err := tester.Click(a.t("rightPanel.browserCopyLink")); err != nil {
		t.Fatalf("click browser copy link: %v (texts=%v)", err, tester.Texts())
	}
	tester.Frame()
	if got := tester.Clipboard(); got != "http://localhost:3000/preview?tab=1" {
		t.Fatalf("expected web URL copied to clipboard, got %q", got)
	}
	if _, ok := tester.Find(a.t("common.copied")); !ok {
		t.Fatalf("expected copied checkmark label %q after clicking copy link", a.t("common.copied"))
	}

	// 2. Local HTML preview tab: copies browser-openable file:// URL.
	th := a.activeThread()
	th.WorktreePath = t.TempDir()
	htmlPath := filepath.Join(th.WorktreePath, "appx-review", "16套网站模板预览.html")
	if err := os.MkdirAll(filepath.Dir(htmlPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(htmlPath, []byte("<h1>Templates</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.openHTMLFile(th.WorktreePath, htmlPath)
	a.Sync()
	tester.Frame()

	if err := tester.Click(a.t("rightPanel.browserCopyLink")); err != nil {
		t.Fatalf("click HTML preview copy link: %v", err)
	}
	tester.Frame()
	wantURL := localFileURL(htmlPath)
	if got := tester.Clipboard(); got != wantURL || !strings.HasPrefix(got, "file:///") {
		t.Fatalf("expected file:// URL %q in clipboard, got %q", wantURL, got)
	}
}

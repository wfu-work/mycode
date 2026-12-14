package mycodeui

import (
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mycode/internal/components"
	"mycode/internal/config"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestAbbreviateGitHubURL(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
		ok   bool
	}{
		{
			name: "pull request",
			raw:  "https://github.com/acme/demo/pull/25",
			want: "acme/demo#25",
			ok:   true,
		},
		{
			name: "pull request files tab with fragment",
			raw:  "https://github.com/acme/demo/pull/25/files#diff-1234",
			want: "acme/demo#25",
			ok:   true,
		},
		{
			name: "issue with comment fragment",
			raw:  "https://github.com/acme/demo/issues/108#issuecomment-999",
			want: "acme/demo#108",
			ok:   true,
		},
		{
			name: "discussion",
			raw:  "https://github.com/acme/demo/discussions/7",
			want: "acme/demo#7",
			ok:   true,
		},
		{
			name: "commit full sha",
			raw:  "https://github.com/acme/demo/commit/db3dd8c1234567890abcdef1234567890abcdef1",
			want: "acme/demo@db3dd8c",
			ok:   true,
		},
		{
			name: "release tag",
			raw:  "https://github.com/acme/demo/releases/tag/v0.4.2",
			want: "acme/demo@v0.4.2",
			ok:   true,
		},
		{
			name: "compare",
			raw:  "https://github.com/acme/demo/compare/main...feat/coral-bay",
			want: "acme/demo@main...feat/coral-bay",
			ok:   true,
		},
		{
			name: "actions run",
			raw:  "https://github.com/acme/demo/actions/runs/987654321",
			want: "acme/demo#run-987654321",
			ok:   true,
		},
		{
			name: "blob with short path and line range",
			raw:  "https://github.com/acme/demo/blob/main/cmd/app.go#L12-L34",
			want: "acme/demo/cmd/app.go#L12-L34",
			ok:   true,
		},
		{
			name: "blob with deep path elides middle segments",
			raw:  "https://github.com/acme/demo/blob/main/internal/pkg/sub/ui/chat.go#L42",
			want: "acme/demo/…/ui/chat.go#L42",
			ok:   true,
		},
		{
			name: "repo root",
			raw:  "https://github.com/acme/demo",
			want: "acme/demo",
			ok:   true,
		},
		{
			name: "www host supported",
			raw:  "https://www.github.com/acme/demo/pull/9",
			want: "acme/demo#9",
			ok:   true,
		},
		{
			name: "reserved non-repo top-level route not shortened",
			raw:  "https://github.com/settings/tokens",
			want: "",
			ok:   false,
		},
		{
			name: "non-github url ignored",
			raw:  "https://example.com/acme/demo/pull/25",
			want: "",
			ok:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := abbreviateGitHubURL(tc.raw)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("abbreviateGitHubURL(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestAbbreviateGitLabAndLongWebURL(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
		ok   bool
	}{
		{
			name: "gitlab merge request with subgroup",
			raw:  "https://gitlab.com/team/sub/service/-/merge_requests/12",
			want: "team/sub/service!12",
			ok:   true,
		},
		{
			name: "gitlab issue",
			raw:  "https://gitlab.com/team/service/-/issues/88#note_123",
			want: "team/service#88",
			ok:   true,
		},
		{
			name: "gitlab commit",
			raw:  "https://gitlab.com/team/service/-/commit/abcdef1234567890",
			want: "team/service@abcdef1",
			ok:   true,
		},
		{
			name: "gitlab release",
			raw:  "https://gitlab.com/team/service/-/releases/v1.4.0",
			want: "team/service@v1.4.0",
			ok:   true,
		},
		{
			name: "gitlab blob with deep path",
			raw:  "https://gitlab.com/team/service/-/blob/main/a/b/c/handler.go#L18",
			want: "team/service/…/c/handler.go#L18",
			ok:   true,
		},
		{
			name: "gitlab repo root",
			raw:  "https://gitlab.com/team/service",
			want: "team/service",
			ok:   true,
		},
		{
			name: "gitlab reserved route ignored",
			raw:  "https://gitlab.com/explore/projects",
			want: "",
			ok:   false,
		},
		{
			name: "long web url elides middle path segments and keeps fragment",
			raw:  "https://pkg.go.dev/github.com/egoist/mygo/ui/markdown#Options",
			want: "pkg.go.dev/…/ui/markdown#Options",
			ok:   true,
		},
		{
			name: "long web url strips www prefix",
			raw:  "https://www.example.org/docs/v2/reference/configuration/advanced/networking",
			want: "example.org/…/advanced/networking",
			ok:   true,
		},
		{
			name: "short web url stays unshortened",
			raw:  "https://go.dev/doc",
			want: "",
			ok:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := abbreviateWebURL(tc.raw)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("abbreviateWebURL(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestAbbreviateLocalFileURL(t *testing.T) {
	wt := t.TempDir()
	codePath := filepath.Join(wt, "internal", "ui", "chat.go")
	urlInWT := testFileURL(codePath) + "#L120-L140"

	got, ok := abbreviateLocalFileURL(urlInWT, wt)
	if !ok || got != "internal/ui/chat.go#L120-L140" {
		t.Fatalf("abbreviateLocalFileURL(in worktree) = (%q, %v), want (%q, true)", got, ok, "internal/ui/chat.go#L120-L140")
	}

	// Deep external path collapses middle segments cleanly.
	root := filepath.VolumeName(wt) + string(filepath.Separator)
	external := filepath.Join(root, "opt", "very", "deep", "nested", "workspace", "pkg", "server.go")
	extURL := testFileURL(external) + "#L42"
	gotExt, okExt := abbreviateLocalFileURL(extURL, wt)
	if !okExt || gotExt != "…/pkg/server.go#L42" {
		t.Fatalf("abbreviateLocalFileURL(external deep) = (%q, %v), want (%q, true)", gotExt, okExt, "…/pkg/server.go#L42")
	}

	if _, ok := abbreviateLocalFileURL("https://github.com/acme/demo", wt); ok {
		t.Fatalf("abbreviateLocalFileURL must ignore https URLs")
	}
}

func TestFormatMarkdownLinks(t *testing.T) {
	wt := t.TempDir()
	localFile := filepath.Join(wt, "internal", "ui", "chat.go")
	fileURL := "file://" + filepath.ToSlash(localFile) + "#L88"
	longDoc := "https://pkg.go.dev/github.com/egoist/mygo/ui/markdown#Options"

	src := strings.Join([]string{
		"- **PR**: https://github.com/acme/demo/pull/25",
		"- Angle: <https://github.com/acme/demo/issues/14>",
		"- Redundant: [https://github.com/acme/demo/commit/db3dd8c999999](https://github.com/acme/demo/commit/db3dd8c999999)",
		"- GitLab MR: https://gitlab.com/team/service/-/merge_requests/12",
		"- Local file: " + fileURL,
		"- Long docs: " + longDoc,
		"- Short docs: https://go.dev/doc",
		"- Custom label kept: [Review PR #25](https://github.com/acme/demo/pull/25)",
		"- Inline code untouched: `https://github.com/acme/demo/pull/25`",
		"- CJK punctuation: （https://github.com/acme/demo/pull/31）。",
		"",
		"| Kind | Link |",
		"| :--- | :--- |",
		"| PR | https://github.com/acme/demo/pull/99 |",
		"",
		"```",
		"https://github.com/acme/demo/pull/77",
		"```",
	}, "\n")

	got := formatMarkdownLinks(src, wt, false)

	wantContains := []string{
		"- **PR**: [acme/demo#25](https://github.com/acme/demo/pull/25)",
		"- Angle: [acme/demo#14](https://github.com/acme/demo/issues/14)",
		"- Redundant: [acme/demo@db3dd8c](https://github.com/acme/demo/commit/db3dd8c999999)",
		"- GitLab MR: [team/service!12](https://gitlab.com/team/service/-/merge_requests/12)",
		"- Local file: [internal/ui/chat.go#L88](" + fileURL + ")",
		"- Long docs: [pkg.go.dev/…/ui/markdown#Options](" + longDoc + ")",
		"- Short docs: https://go.dev/doc",
		"- Custom label kept: [Review PR #25](https://github.com/acme/demo/pull/25)",
		"- Inline code untouched: `https://github.com/acme/demo/pull/25`",
		"- CJK punctuation: （[acme/demo#31](https://github.com/acme/demo/pull/31)）。",
		"| PR | [acme/demo#99](https://github.com/acme/demo/pull/99) |",
		"```\nhttps://github.com/acme/demo/pull/77\n```",
	}
	for _, want := range wantContains {
		if !strings.Contains(got, want) {
			t.Errorf("formatted markdown missing %q\nfull output:\n%s", want, got)
		}
	}

	// Streaming guard: an autolink still touching EOF stays untouched until
	// a delimiter arrives or streaming completes.
	partial := "PR: https://github.com/acme/demo/pull/2"
	if s := formatMarkdownLinks(partial, wt, true); s != partial {
		t.Errorf("streaming trailing autolink = %q, want unchanged %q", s, partial)
	}
	if s := formatMarkdownLinks(partial+"5\n", wt, true); s != "PR: [acme/demo#25](https://github.com/acme/demo/pull/25)\n" {
		t.Errorf("streaming completed autolink = %q, want shortened link", s)
	}
	if s := formatMarkdownLinks(partial+"5", wt, false); s != "PR: [acme/demo#25](https://github.com/acme/demo/pull/25)" {
		t.Errorf("finalized autolink = %q, want shortened link", s)
	}
}

func TestFormatUserMessageLinksAsMarkdown(t *testing.T) {
	wt := t.TempDir()
	if _, ok := formatUserMessageLinksAsMarkdown("普通提问没有链接 foo_bar_baz", wt); ok {
		t.Fatalf("expected plain user message without URLs to skip markdown conversion")
	}

	raw := "帮我看下 https://github.com/acme/demo/pull/25 里的 foo_bar_baz\n第二行 #1 不是标题"
	got, ok := formatUserMessageLinksAsMarkdown(raw, wt)
	if !ok {
		t.Fatalf("expected user message with URL to format as markdown")
	}
	if !strings.Contains(got, "[acme/demo#25](https://github.com/acme/demo/pull/25)") {
		t.Fatalf("expected abbreviated GitHub link in user message, got %q", got)
	}
	// Verify parsed plain text keeps foo_bar_baz and #1 intact without accidental emphasis/heading.
	doc := parser.New(parser.Default)
	doc.Set(got)
	for i := 1; i < doc.Len(); i++ {
		if doc.Block(i).Kind == parser.Heading {
			t.Fatalf("user message #1 must not become a Markdown heading: %q", got)
		}
		for _, in := range doc.Inlines(i) {
			if in.Kind == parser.Emphasis {
				t.Fatalf("user message underscores must not become Markdown emphasis: %q", got)
			}
		}
	}
}

func TestResolveMarkdownReferences(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	app.Repos[0].RemoteHost = "github.com"
	app.Repos[0].RemoteSlug = "acme/demo"
	app.renderingThread = app.Threads[0]

	// Explicit owner/repo#N
	doc := parser.New(parser.Default)
	doc.Set("See other/pkg#99 and #42 and @alice")
	var refs []parser.Inline
	for _, in := range doc.Inlines(1) {
		if in.Kind == parser.Reference || in.Kind == parser.Mention {
			refs = append(refs, in)
		}
	}
	if len(refs) != 3 {
		t.Fatalf("expected 3 parsed refs/mentions, got %d (%+v)", len(refs), refs)
	}
	if dest, ok := app.resolveMarkdownReference(refs[0]); !ok || dest != "https://github.com/other/pkg/issues/99" {
		t.Fatalf("resolve(other/pkg#99) = (%q, %v)", dest, ok)
	}
	if dest, ok := app.resolveMarkdownReference(refs[1]); !ok || dest != "https://github.com/acme/demo/issues/42" {
		t.Fatalf("resolve(#42 on github repo) = (%q, %v)", dest, ok)
	}
	if dest, ok := app.resolveMarkdownReference(refs[2]); ok {
		t.Fatalf("expected @mention not to resolve, got (%q, %v)", dest, ok)
	}

	// GitLab remote resolves bare #42 to GitLab issues URL.
	app.Repos[0].RemoteHost = "gitlab.com"
	app.Repos[0].RemoteSlug = "team/sub/proj"
	if dest, ok := app.resolveMarkdownReference(refs[1]); !ok || dest != "https://gitlab.com/team/sub/proj/-/issues/42" {
		t.Fatalf("resolve(#42 on gitlab repo) = (%q, %v)", dest, ok)
	}

	// Repo without remote leaves bare #42 unlinked.
	app.Repos[0].RemoteHost = ""
	app.Repos[0].RemoteSlug = ""
	if dest, ok := app.resolveMarkdownReference(refs[1]); ok {
		t.Fatalf("expected bare #42 without remote to stay plain text, got (%q, %v)", dest, ok)
	}
}

func markdownIconCenter(app *App, rect ui.Rect) ui.Point {
	// Draw reports content DIPs, while tester pointer input uses window DIPs.
	center := rect.Center()
	zoom := app.uiCtx.Zoom()
	return ui.Point{X: center.X * zoom, Y: center.Y * zoom}
}

func TestRichLinksIconsMenusRefsAndUserBubble(t *testing.T) {
	wt := t.TempDir()
	codeFile := filepath.Join(wt, "internal", "app.go")
	if err := os.MkdirAll(filepath.Dir(codeFile), 0o755); err != nil {
		t.Fatal(err)
	}
	code := "package demo\n" + strings.Repeat("// sample line\n", 70) + "const example = 1\n"
	if err := os.WriteFile(codeFile, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}

	rawGitHubURL := "https://github.com/acme/demo/pull/25"
	rawGitLabURL := "https://gitlab.com/team/service/-/merge_requests/12"
	rawFileURL := "file://" + filepath.ToSlash(codeFile) + "#L72"
	rawLongDoc := "https://pkg.go.dev/github.com/egoist/mygo/ui/markdown#Options"

	rawUserMsg := "请帮我检查 " + rawGitHubURL + " 里的 foo_bar_baz"
	rawAssistantMsg := "已同步到最新的 `origin/main`，并完成相关修改：\n\n" +
		"- **GitHub PR**: " + rawGitHubURL + "（关联 #42）\n" +
		"- **GitLab MR**: " + rawGitLabURL + "\n" +
		"- **关键代码**: " + rawFileURL + "\n" +
		"- **参考文档**: " + rawLongDoc + "\n" +
		"- **自定义链接**: [查看变更](https://github.com/acme/demo/pull/25/files)\n"

	for _, mode := range []struct {
		name string
		dark bool
	}{
		{name: "dark", dark: true},
		{name: "light", dark: false},
	} {
		app, tester := newHeadlessApp(mode.dark, "zh-Hans")
		app.ShowDiff = false

		var openedURLs []string
		var openedEditorPath string
		var openedEditorLine int
		var revealedPaths []string
		app.openURLFunc = func(u string) {
			openedURLs = append(openedURLs, u)
		}
		app.openEditorFileFunc = func(_ int, p string, line, _ int) {
			openedEditorPath = p
			openedEditorLine = line
		}
		app.revealFileFunc = func(p string) {
			revealedPaths = append(revealedPaths, p)
		}

		var ghIconRect, fileIconRect ui.Rect
		baseLinkIcon := app.MarkdownOpts.LinkIcon
		if baseLinkIcon == nil {
			baseLinkIcon = app.markdownLinkIcon
		}
		wrappedIcon := func(dest string, size float32) (markdown.InlineObject, bool) {
			obj, ok := baseLinkIcon(dest, size)
			if !ok {
				return obj, false
			}
			origDraw := obj.Draw
			obj.Draw = func(p *ui.Painter, r ui.Rect) {
				switch dest {
				case rawGitHubURL:
					// Record the last painted rect (assistant message below user bubble).
					ghIconRect = r
				case rawFileURL:
					fileIconRect = r
				}
				origDraw(p, r)
			}
			return obj, true
		}
		app.MarkdownOpts.LinkIcon = wrappedIcon

		th := app.activeThread()
		th.WorktreePath = wt
		if repo := app.repoByID(th.RepoID); repo != nil {
			repo.RemoteHost = "github.com"
			repo.RemoteSlug = "acme/demo"
		}
		th.Messages = []*Message{
			{ID: "u1", IsUser: true, Text: rawUserMsg},
			{ID: "a1", IsUser: false, Text: rawAssistantMsg},
		}
		app.markChat()
		tester.Frame()

		// 1. Assistant & user bubbles abbreviate URLs with inline icons.
		for _, want := range []string{
			"\uFFFC\u2060acme/demo#25",
			"\uFFFC\u2060team/service!12",
			"\uFFFC\u2060internal/app.go#L72",
			"pkg.go.dev/…/ui/markdown#Options",
			"\uFFFC\u2060查看变更",
			"foo_bar_baz",
		} {
			if !tester.HasText(want) {
				t.Fatalf("%s: expected rendered text %q, got texts: %q", mode.name, want, tester.Texts())
			}
		}
		if tester.HasText(rawGitHubURL) || tester.HasText(rawFileURL) {
			t.Fatalf("%s: raw URLs should be abbreviated in rendered view", mode.name)
		}
		if ghIconRect.W <= 0 || fileIconRect.W <= 0 {
			t.Fatalf("%s: expected painted icons (gh=%+v, file=%+v)", mode.name, ghIconRect, fileIconRect)
		}

		// 2. Clicking GitHub icon opens full PR URL.
		openedURLs = nil
		tester.ClickAt(markdownIconCenter(app, ghIconRect))
		if len(openedURLs) != 1 || openedURLs[0] != rawGitHubURL {
			t.Fatalf("%s: clicking GitHub icon opened %v, want [%q]", mode.name, openedURLs, rawGitHubURL)
		}

		// Clicking the file link opens its contents at the referenced line.
		tester.ClickAt(markdownIconCenter(app, fileIconRect))
		tester.Frame()
		pf := app.activePreviewFile()
		if !app.ShowDiff || pf == nil || pf.Path != "internal/app.go" || pf.PanelDiff.New.String() != code || openedEditorPath != "" {
			t.Fatalf("%s: clicking file link should preview internal/app.go, got panel=%v file=%+v external=%q", mode.name, app.ShowDiff, pf, openedEditorPath)
		}
		line, ok := pf.PanelDiff.SelectedLines()
		top := pf.PanelDiff.LineTop(editor.DiffNew, 71)
		scroll := pf.PanelDiff.ScrollY()
		if !ok || line.Start != 71 || line.End != 71 || scroll <= 0 || top < scroll || top >= scroll+pf.PanelDiff.ViewportHeight() {
			t.Fatalf("%s: line 72 not selected and in view: selected=%+v scroll=%v top=%v", mode.name, line, scroll, top)
		}
		if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
			savePNG(t, filepath.Join(dir, "file-link-preview-"+mode.name+".png"), tester.Image())
		}

		// 4. Right-clicking GitHub link shows web link context menu and copies full URL.
		tester.RightClickAt(markdownIconCenter(app, ghIconRect))
		if !slices.Contains(tester.Menu(), "复制链接") || !slices.Contains(tester.Menu(), "在浏览器中打开") {
			t.Fatalf("%s: unexpected GitHub link menu: %q", mode.name, tester.Menu())
		}
		if err := tester.ChooseMenuItem("复制链接"); err != nil {
			t.Fatalf("%s: choose 复制链接: %v", mode.name, err)
		}
		if got := tester.Clipboard(); got != rawGitHubURL {
			t.Fatalf("%s: link menu copy URL = %q, want %q", mode.name, got, rawGitHubURL)
		}

		// 5. Right-clicking local file link shows file context menu and reveals/copies path.
		tester.RightClickAt(markdownIconCenter(app, fileIconRect))
		if !slices.Contains(tester.Menu(), "在右侧预览") || !slices.Contains(tester.Menu(), "在编辑器中打开") || !slices.Contains(tester.Menu(), "在文件夹中显示") || !slices.Contains(tester.Menu(), "复制路径") {
			t.Fatalf("%s: unexpected file link menu: %q", mode.name, tester.Menu())
		}
		if err := tester.ChooseMenuItem("在编辑器中打开"); err != nil {
			t.Fatalf("%s: choose 在编辑器中打开: %v", mode.name, err)
		}
		if openedEditorPath != codeFile || openedEditorLine != 72 {
			t.Fatalf("%s: editor opened (%q, %d), want (%q, 72)", mode.name, openedEditorPath, openedEditorLine, codeFile)
		}
		tester.RightClickAt(markdownIconCenter(app, fileIconRect))
		if err := tester.ChooseMenuItem("在文件夹中显示"); err != nil {
			t.Fatalf("%s: choose 在文件夹中显示: %v", mode.name, err)
		}
		if len(revealedPaths) != 1 || revealedPaths[0] != codeFile {
			t.Fatalf("%s: revealLocalFile called with %v, want [%q]", mode.name, revealedPaths, codeFile)
		}

		// 6. Clicking message Copy button still copies unmodified original Markdown.
		if err := tester.Click("复制"); err != nil {
			t.Fatalf("%s: click copy button: %v", mode.name, err)
		}
		if got := tester.Clipboard(); got != rawAssistantMsg {
			t.Fatalf("%s: copy response clipboard = %q, want original rawAssistantMsg %q", mode.name, got, rawAssistantMsg)
		}

		if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
			savePNG(t, filepath.Join(dir, "rich_links_"+mode.name+".png"), tester.Image())
		}
	}
}

func TestMarkdownFileLinksPreviewTextAndOpenBinaryExternally(t *testing.T) {
	dir := t.TempDir()
	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	th.Workspace = WorkspaceQuick
	th.WorktreePath = dir
	th.Files = nil
	var external []string
	app.openURLFunc = func(path string) { external = append(external, path) }
	app.openEditorFileFunc = func(_ int, path string, _, _ int) { external = append(external, path) }

	for _, tc := range []struct {
		name, disk, want string
	}{
		{"README", "sample text\r\n", "sample text\n"},
		{"empty.txt", "", ""},
		{"guide.markdown", "# Example guide\n", "# Example guide\n"},
	} {
		if err := os.WriteFile(filepath.Join(dir, tc.name), []byte(tc.disk), 0o644); err != nil {
			t.Fatal(err)
		}
		app.openMarkdownLink(tc.name)
		tester.Frame()
		pf := app.activePreviewFile()
		if !app.ShowDiff || pf == nil || pf.Path != tc.name || pf.PanelDiff.New.String() != tc.want || len(th.Files) != 0 || len(external) != 0 {
			t.Fatalf("%s: want read-only preview, got panel=%v file=%+v changed files=%d external=%v", tc.name, app.ShowDiff, pf, len(th.Files), external)
		}
		if _, ok := tester.Find("Commit & Push"); ok {
			t.Fatal("expected quick chat preview to omit Git actions")
		}
		if tc.name == "guide.markdown" && !tester.HasText("Example guide") {
			t.Fatal("expected rendered Markdown preview")
		}
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "file-link-preview-markdown-en.png"), tester.Image())
	}

	for _, tc := range []struct{ name, content string }{
		{"opaque.bin", "\xff\xfe"},
		{"manual.pdf", "%PDF-1.4\n"},
	} {
		binaryPath := filepath.Join(dir, tc.name)
		if err := os.WriteFile(binaryPath, []byte(tc.content), 0o644); err != nil {
			t.Fatal(err)
		}
		app.openMarkdownLink(tc.name)
		if len(external) != 1 || external[0] != binaryPath || app.activePreviewFile().Path != "guide.markdown" {
			t.Fatalf("expected %s to open externally with the current preview retained, got %v", tc.name, external)
		}
		external = nil
	}
}

func TestMarkdownFileLinkUsesItsPaneWorktree(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	first, second := app.Threads[0], app.Threads[1]
	first.WorktreePath, second.WorktreePath = t.TempDir(), t.TempDir()
	for _, tc := range []struct{ dir, content string }{
		{first.WorktreePath, "text from the first worktree\n"},
		{second.WorktreePath, "text from the second worktree\n"},
	} {
		if err := os.WriteFile(filepath.Join(tc.dir, "notes.txt"), []byte(tc.content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	app.openEditorFileFunc = func(_ int, path string, _, _ int) {
		t.Errorf("file link launched an external editor for %q", path)
	}
	var linkRect ui.Rect
	icon := app.MarkdownOpts.LinkIcon
	app.MarkdownOpts.LinkIcon = func(dest string, size float32) (markdown.InlineObject, bool) {
		obj, ok := icon(dest, size)
		if ok && dest == "notes.txt" {
			draw := obj.Draw
			obj.Draw = func(p *ui.Painter, rect ui.Rect) {
				linkRect = rect
				draw(p, rect)
			}
		}
		return obj, ok
	}
	first.Messages = []*Message{{ID: "m-file-link", Text: "[Example notes](notes.txt)"}}
	second.Messages = nil
	left := app.focusedPane()
	app.openThreadInPane(left, first.ID)
	app.openThreadInPane(left, second.ID)
	app.moveTabToSplit(left, left.ActiveTab, SplitRight)
	tester.Frame()
	if app.activeThread() != second || linkRect.W == 0 {
		t.Fatalf("expected the second pane focused with the first pane link visible, got thread=%s link=%+v", app.activeThread().ID, linkRect)
	}

	tester.ClickAt(markdownIconCenter(app, linkRect))
	pf := app.activePreviewFile()
	if app.focusedPane() != left || app.activeThread() != first || pf == nil || pf.PanelDiff.New.String() != "text from the first worktree\n" {
		t.Fatalf("expected preview from the clicked pane, got thread=%s file=%+v", app.activeThread().ID, pf)
	}
}

func TestChatLinkColors(t *testing.T) {
	for _, mode := range []struct {
		name string
		dark bool
	}{
		{name: "light"},
		{name: "dark", dark: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			// Pixel checks need text that renders even on CI hosts without CJK fonts.
			app, tester := newHeadlessApp(mode.dark, "en")
			app.ShowDiff = false
			app.activeThread().Messages = []*Message{
				{ID: "user-links", IsUser: true, Text: "Summarize the changes using https://example.com/guide"},
				{
					ID:       "assistant-links",
					WorkOpen: true,
					Reasoning: &ReasoningBlock{
						ID:    "reasoning-links",
						Open:  true,
						Steps: []string{"Check the [API reference and developer guide](https://example.com/api) for examples."},
					},
					Text: "Here are the links for this change.\n\n" +
						"Documentation: [User guide](https://example.com/guide)\n\n" +
						"Code changes: [View pull request](https://github.com/sample-project/demo/pull/42)\n\n" +
						"Local file: [internal/app.go:15](file:///demo/internal/app.go#L15)",
					CreatedPR: &PRBadge{
						Repo: "demo", Number: "42", URL: "https://github.com/sample-project/demo/pull/42",
					},
				},
			}
			app.markChat()
			tester.Frame()
			frame := tester.Image()

			pal := components.NewPalette(mode.dark)
			neutralBlueLead := max(
				max(0, int(pal.Background.B)-max(int(pal.Background.R), int(pal.Background.G))),
				max(0, int(pal.Text.B)-max(int(pal.Text.R), int(pal.Text.G))),
			)

			for _, row := range []struct {
				text string
				blue bool
			}{
				{"Summarize the changes using https://example.com/guide", true},
				{"Check the API reference and developer guide for examples.", true},
				{"Documentation: User guide", true},
				{"Created demo#42", true},
				{"Here are the links for this change.", false},
			} {
				rect, ok := tester.Find(row.text)
				if !ok {
					t.Errorf("missing chat row %q in %q", row.text, tester.Texts())
					continue
				}
				bounds := image.Rect(int(rect.X), int(rect.Y), int(math.Ceil(float64(rect.X+rect.W))), int(math.Ceil(float64(rect.Y+rect.H))))
				var red, green, blue int
				for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
					for x := bounds.Min.X; x < bounds.Max.X; x++ {
						pixel := frame.RGBAAt(x, y)
						red += int(pixel.R)
						green += int(pixel.G)
						blue += int(pixel.B)
					}
				}
				// ClearType's colored glyph edges balance out across neutral text.
				// Subtract the canvas/body neutral cool tint (e.g. #232325 / #F2F2F5)
				// so only genuine blue link ink leads both other channels.
				blueLead := (blue - max(red, green)) - neutralBlueLead*bounds.Dx()*bounds.Dy()
				if (blueLead > 4*bounds.Dx()) != row.blue {
					t.Errorf("chat row %q has a blue channel lead of %d, want blue text: %t", row.text, blueLead, row.blue)
				}
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "chat-links-"+mode.name+".png"), frame)
			}
		})
	}
}

func TestRepoRemotePersistsForColdStartReferences(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
	app1 := NewApp()
	app1.DisableLiveTerminal()
	app1.PrefsPath = prefsPath
	repoDir := t.TempDir()
	app1.Repos = []Repo{{
		ID:         "repo-1",
		Name:       "acme/demo",
		Path:       repoDir,
		BaseBranch: "main",
		Branches:   []string{"main"},
		RemoteHost: "github.com",
		RemoteSlug: "acme/demo",
		IsDemo:     false,
	}}
	app1.Threads = []*Thread{{
		ID:           "th-1",
		RepoID:       "repo-1",
		Title:        "Cold start refs",
		Branch:       "main",
		BaseBranch:   "main",
		WorktreePath: repoDir,
		Messages:     []*Message{{ID: "m-1", Text: "参考 #42"}},
	}}
	app1.ActiveThreadID = "th-1"
	app1.savePreferences()

	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	app2 := NewApp()
	app2.DisableLiveTerminal()
	app2.ApplyPreferences(prefsPath, loaded)
	if len(app2.Repos) != 1 || app2.Repos[0].RemoteHost != "github.com" || app2.Repos[0].RemoteSlug != "acme/demo" {
		t.Fatalf("expected reloaded app to keep RemoteHost/RemoteSlug, got %+v", app2.Repos)
	}
	app2.renderingThread = app2.Threads[0]
	doc := parser.New(parser.Default)
	doc.Set("参考 #42")
	var ref parser.Inline
	for _, in := range doc.Inlines(1) {
		if in.Kind == parser.Reference {
			ref = in
			break
		}
	}
	if dest, ok := app2.resolveMarkdownReference(ref); !ok || dest != "https://github.com/acme/demo/issues/42" {
		t.Fatalf("cold-start resolve(#42) = (%q, %v), want github issues/42", dest, ok)
	}
}

func TestMarkdownLinkPreviewForLocalFileAndCreatedPR(t *testing.T) {
	for _, tc := range []struct {
		name, locale string
		dark         bool
	}{
		{name: "light-en", locale: "en"},
		{name: "dark-zh", locale: "zh-Hans", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testMarkdownLinkPreviews(t, tc.dark, tc.locale)
		})
	}
}

func testMarkdownLinkPreviews(t *testing.T, dark bool, locale string) {
	wt := t.TempDir()
	spacedFile := filepath.Join(wt, "my docs", "guide.go")
	if err := os.MkdirAll(filepath.Dir(spacedFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spacedFile, []byte("package docs\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rawFileURL := "file://" + filepath.ToSlash(filepath.Join(wt, "my%20docs", "guide.go")) + "#L12-L20"
	rawPRURL := "https://github.com/acme/demo/pull/28"
	const prTitle = "Add link previews for project files and show the pull request title on hover"

	app, tester := newHeadlessApp(dark, locale)
	app.ShowDiff = false

	var fileIconRect, prIconRect ui.Rect
	baseLinkIcon := app.MarkdownOpts.LinkIcon
	if baseLinkIcon == nil {
		baseLinkIcon = app.markdownLinkIcon
	}
	app.MarkdownOpts.LinkIcon = func(dest string, size float32) (markdown.InlineObject, bool) {
		obj, ok := baseLinkIcon(dest, size)
		if !ok {
			return obj, false
		}
		origDraw := obj.Draw
		obj.Draw = func(p *ui.Painter, r ui.Rect) {
			switch dest {
			case rawFileURL:
				fileIconRect = r
			case rawPRURL:
				prIconRect = r
			}
			origDraw(p, r)
		}
		return obj, true
	}

	th := app.activeThread()
	th.WorktreePath = wt
	th.Messages = []*Message{
		{
			ID: "a1",
			Text: "本次修改已提交。The project notes explain how to review the changes.\n\n" +
				"- File: " + rawFileURL + "\n- PR: " + rawPRURL + "\n",
			CreatedPR: &PRBadge{
				Repo:   "demo",
				Number: "28",
				Title:  prTitle,
				URL:    rawPRURL,
			},
		},
	}
	app.markChat()
	tester.Frame()

	checkBackground := func(name string) {
		t.Helper()
		tip, ok := tester.AccessByRole(ui.RoleTooltip, "")
		if !ok {
			t.Fatalf("%s: tooltip not found", name)
		}
		img := tester.Image()
		if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
			savePNG(t, filepath.Join(dir, "link-preview-"+name+"-"+locale+".png"), img)
		}
		fill := components.NewPalette(dark).SurfaceMuted
		want := color.RGBA{R: fill.R, G: fill.G, B: fill.B, A: fill.A}
		// Sample the top padding to check the painted fill away from the text and border.
		x, y := int(tip.Bounds.Center().X), int(tip.Bounds.Y)+3
		if got := img.RGBAAt(x, y); got != want {
			t.Errorf("%s: tooltip background at (%d, %d) = %v, want %v", name, x, y, got, want)
		}
	}

	// Hover the local file link -> tooltip should display decoded path + line range, not raw %20 URI.
	tester.MoveTo(markdownIconCenter(app, fileIconRect))
	tester.Advance(time.Second)
	tester.Frame()
	if !tester.HasText("my docs/guide.go#L12-L20") {
		t.Fatalf("expected decoded local file preview in tooltip, got texts: %q", tester.Texts())
	}
	if tester.HasText("my%20docs") {
		t.Fatalf("expected percent-encoded file URI not to appear in preview tooltip: %q", tester.Texts())
	}
	checkBackground("file")

	// Hover the PR link matching CreatedPR -> tooltip should show the PR title alongside the full URL.
	tester.MoveTo(markdownIconCenter(app, prIconRect))
	tester.Advance(time.Second)
	tester.Frame()
	if !tester.HasText(prTitle) || !tester.HasText(rawPRURL) {
		t.Fatalf("expected CreatedPR title + URL in preview tooltip, got texts: %q", tester.Texts())
	}
	checkBackground("pr")
}

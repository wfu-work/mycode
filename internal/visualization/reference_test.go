package visualization

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseLine(t *testing.T) {
	raw := `{"path":"output/权限 demo.html","mode":"wide","title":"访问权限"}`
	for _, line := range []string{" \ue200visualize\ue202" + raw + "\ue201 ", "visualize  " + raw, "visualize" + raw} {
		ref, ok := ParseLine(line)
		if !ok || ref.Path != "output/权限 demo.html" || ref.Title != "访问权限" || ref.Mode != "wide" {
			t.Fatalf("%q => %+v", line, ref)
		}
	}
	for _, line := range []string{"visualize this", "visualize {", "visualize {}", "visualize " + raw + " more", "before visualize " + raw, "`visualize " + raw + "`", "\ue200visualize\ue202" + raw} {
		if _, ok := ParseLine(line); ok {
			t.Errorf("unexpected reference in %q", line)
		}
	}
}

func TestReadConfinedToWorktree(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "other.html")
	for name, contents := range map[string]string{"chart.html": "<b>ok</b>", ".env.html": "no", "chart.txt": "not html", "huge.html": strings.Repeat("x", MaxBytes+1), "empty.html": "  ", "invalid.html": "\xff"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"chart.html", filepath.Join(root, "chart.html")} {
		if s, err := Read(root, Reference{Path: name}); err != nil || s != "<b>ok</b>" {
			t.Fatalf("read %q: %q %v", name, s, err)
		}
	}
	_ = os.Symlink(outside, filepath.Join(root, "link.html"))
	_ = os.Symlink("chart.txt", filepath.Join(root, "alias.html"))
	for _, name := range []string{outside, "link.html", "alias.html", "../chart.html", ".env.html", "chart.txt", "huge.html", "empty.html", "invalid.html", "https://host/chart.html", "file://" + outside, "missing.html"} {
		if _, err := Read(root, Reference{Path: name}); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}

func TestDocumentIsolation(t *testing.T) {
	doc := Document(`</iframe><script>alert(1)</script>`, Reference{Title: `</title><img>`, Mode: "wide"}, true)
	for _, want := range []string{`sandbox="allow-scripts"`, `default-src 'none'`, `&lt;/iframe&gt;`, `&lt;/title&gt;`, `max-width:1024px`, `class=&#34;dark&#34;`} {
		if !strings.Contains(doc, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(doc, "allow-same-origin") || strings.Contains(doc, "<script>alert(1)") || strings.Contains(doc, "</title><img>") {
		t.Fatal("untrusted input escaped sandbox")
	}
}

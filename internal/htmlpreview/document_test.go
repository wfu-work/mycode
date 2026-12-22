package htmlpreview

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPageBundle(t *testing.T) {
	root := t.TempDir()
	put := func(name, text string) {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	source := `<!doctype html><link rel="stylesheet" href="css/site.css"><img src="../pic%20a.svg?test=1"><script src="hello.js"></script><script>if (1 < 2) alert("ok")</script>` + strings.Repeat(" ", 600<<10) + "<!--end-->"
	put("out/page.HTM", source)
	put("out/css/site.css", "body{background:url('../../pic%20a.svg')}")
	put("pic a.svg", "<svg/>")
	put("out/hello.js", "document.title='hello'")
	doc, err := Read(root, "out/page.HTM")
	if err != nil || doc.Incomplete || doc.Changed() || doc.Source != source {
		t.Fatalf("unexpected document, %v", err)
	}
	for _, want := range []string{`sandbox="allow-scripts"`, "data:image/svg+xml;base64,", "data:text/javascript;base64,", "data:text/css;base64," + base64.StdEncoding.EncodeToString([]byte(`body{background:url("data:image/svg+xml;base64,PHN2Zy8+")}`)), "&lt;!--end--&gt;", "1 &lt; 2"} {
		if !strings.Contains(doc.Document, want) {
			t.Fatalf("missing %q", want)
		}
	}
	doc.LimitSource(512 << 10)
	if !doc.Truncated || len(doc.Source) > 512<<10 || !strings.Contains(doc.Document, "&lt;!--end--&gt;") {
		t.Fatal("source cap affected rendering")
	}
	standalone, err := Standalone(filepath.Join(root, "out/page.HTM"))
	if err != nil || !standalone.Incomplete || strings.Contains(standalone.Document, "data:text/javascript") {
		t.Fatal("standalone page could read siblings")
	}
	put("out/hello.js", "changed")
	if !doc.Changed() {
		t.Fatal("update not detected")
	}
}

func TestConfined(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{".secret.js", "key.txt", "other.css"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("secret"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Symlink("other.css", filepath.Join(root, "x.css"))
	raw := `<script src=".secret.js"></script><img src="key.txt"><link rel="stylesheet" href="x.css"><img src="../out.png"><script src="https://example.test/test.js"></script>`
	if err := os.WriteFile(filepath.Join(root, "page.html"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := Read(root, "page.html")
	if err != nil || !d.Incomplete || strings.Contains(d.Document, "c2VjcmV0") || strings.Contains(d.Document, "allow-same-origin") {
		t.Fatalf("unexpected preview: %v", err)
	}
	for _, name := range []string{"../outside.html", "x.css", "key.txt", "/page.html"} {
		if _, err := Read(root, name); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

// Package htmlpreview packages a workspace page for the browser and paired devices.
// The page sees an opaque sandbox origin, never a file URL or an authenticated host.
package htmlpreview

import (
	"bytes"
	"encoding/base64"
	"errors"
	"html"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
)

const (
	MaxSource = 12 << 20
	maxAssets = 16 << 20
	maxRefs   = 256
)

var ErrUnavailable = errors.New("HTML preview unavailable")

func IsHTML(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".html", ".htm":
		return true
	}
	return false
}

type Document struct {
	Source     string `json:"source"`
	Document   string `json:"document"`
	Incomplete bool   `json:"incomplete,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	root       string
	files      map[string]os.FileInfo
}

// LimitSource bounds only the optional code viewer. The browser always
// receives the complete page, even for large self-contained reports.
func (d *Document) LimitSource(limit int) {
	if len(d.Source) <= limit {
		return
	}
	end := max(0, limit)
	for end > 0 && !utf8.RuneStart(d.Source[end]) {
		end--
	}
	d.Source = strings.Clone(d.Source[:end])
	d.Truncated = true
}

// Changed is called off the UI thread while this preview is visible.
func (d Document) Changed() bool {
	if d.root == "" {
		return false
	}
	root, err := os.OpenRoot(d.root)
	if err != nil {
		return true
	}
	defer root.Close()
	for name, old := range d.files {
		info, err := root.Lstat(name)
		if old == nil {
			if err == nil {
				return true
			}
			continue
		}
		if err != nil || !os.SameFile(old, info) || info.Size() != old.Size() || !info.ModTime().Equal(old.ModTime()) {
			return true
		}
	}
	return false
}

func wrap(src string) string {
	return `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline' data:; style-src 'unsafe-inline' data:; img-src data: blob:; font-src data:; media-src data: blob:; base-uri 'none'; form-action 'none'"><meta name="referrer" content="no-referrer"><style>html,body{margin:0;width:100%;height:100%;overflow:hidden;background:white}iframe{display:block;border:0;width:100%;height:100%;margin:auto;transform-origin:0 0}</style><iframe title="HTML" sandbox="allow-scripts" srcdoc="` + html.EscapeString(src) + `"></iframe>`
}

func Inline(src string) (Document, error) {
	if !valid(src) {
		return Document{}, ErrUnavailable
	}
	return Document{Source: src, Document: wrap(src)}, nil
}

func valid(src string) bool {
	return len(src) <= MaxSource && utf8.ValidString(src) && strings.TrimSpace(src) != "" && !strings.ContainsRune(src, 0)
}

type bundle struct {
	root         *os.Root
	doc          Document
	budget, refs int
}

// Standalone is only for explicit desktop clicks outside the active worktree.
// Never grant the containing directory as a resource origin for such a page.
func Standalone(path string) (Document, error) {
	if !filepath.IsAbs(path) {
		return Document{}, ErrUnavailable
	}
	return readPage(filepath.Dir(path), filepath.Base(path), 0)
}

func Read(dir, rel string) (Document, error) {
	return readPage(dir, rel, maxAssets)
}

func readPage(dir, rel string, budget int) (Document, error) {
	rel = filepath.Clean(rel)
	if !filepath.IsAbs(dir) || !IsHTML(rel) || !allowed(rel) {
		return Document{}, ErrUnavailable
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Document{}, ErrUnavailable
	}
	defer root.Close()
	b := bundle{root: root, doc: Document{root: dir, files: make(map[string]os.FileInfo)}, budget: budget}
	raw, ok := b.read(rel, MaxSource)
	if !ok {
		return Document{}, ErrUnavailable
	}
	b.doc.Source = string(raw)
	if !valid(b.doc.Source) {
		return Document{}, ErrUnavailable
	}
	src, err := b.rewrite(raw, filepath.Dir(rel))
	if err != nil {
		return Document{}, err
	}
	b.doc.Document = wrap(src)
	return b.doc, nil
}

func allowed(name string) bool {
	if !filepath.IsLocal(name) || strings.Contains(name, ":") {
		return false
	}
	for _, seg := range strings.Split(filepath.ToSlash(name), "/") {
		if strings.HasPrefix(seg, ".") || seg == "" {
			return false
		}
	}
	return true
}

func (b *bundle) read(name string, limit int) ([]byte, bool) {
	if !allowed(name) {
		return nil, false
	}
	for path := name; path != "."; path = filepath.Dir(path) {
		info, err := b.root.Lstat(path)
		if os.IsNotExist(err) {
			b.doc.files[name] = nil
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil, false
		}
		if path == name && (!info.Mode().IsRegular() || info.Size() > int64(limit)) {
			return nil, false
		}
	}
	f, err := b.root.Open(name)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > int64(limit) {
		return nil, false
	}
	b.doc.files[name] = st
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	return data, err == nil && len(data) <= limit
}

var types = map[string]string{
	".js": "text/javascript", ".mjs": "text/javascript", ".css": "text/css",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif", ".svg": "image/svg+xml", ".avif": "image/avif", ".ico": "image/x-icon",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf",
}

func (b *bundle) asset(dir, ref, kind string, depth int) string {
	raw := strings.TrimSpace(ref)
	if raw == "" || strings.HasPrefix(raw, "#") || strings.HasPrefix(strings.ToLower(raw), "data:") {
		return ref
	}
	b.refs++
	if depth > 6 || b.refs > maxRefs || b.budget <= 0 || len(raw) > 4096 {
		b.doc.Incomplete = true
		return ref
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" || strings.HasPrefix(u.Path, "/") || strings.Contains(u.Path, `\`) {
		b.doc.Incomplete = true
		return ref
	}
	name := filepath.Join(dir, filepath.FromSlash(u.Path))
	typ := types[strings.ToLower(filepath.Ext(name))]
	if !allowed(name) || typ == "" || !strings.HasPrefix(typ, kind) || (kind == "" && typ == "text/javascript") {
		b.doc.Incomplete = true
		return ref
	}
	data, ok := b.read(name, b.budget)
	if !ok {
		b.doc.Incomplete = true
		return ref
	}
	b.budget -= len(data)
	if typ == "text/css" {
		data = []byte(b.css(filepath.Dir(name), string(data), depth+1))
	}
	if base64.StdEncoding.EncodedLen(len(data)) > maxAssets*2 {
		b.doc.Incomplete = true
		return ref
	}
	out := "data:" + typ + ";base64," + base64.StdEncoding.EncodeToString(data)
	if u.Fragment != "" {
		out += "#" + u.EscapedFragment()
	}
	return out
}

var cssURL = regexp.MustCompile(`(?i)(url\(\s*|@import\s+)("([^"]*)"|'([^']*)'|([^\s)'"]+))`)

func (b *bundle) css(dir, css string, depth int) string {
	return cssURL.ReplaceAllStringFunc(css, func(s string) string {
		m := cssURL.FindStringSubmatch(s)
		ref := m[3] + m[4] + m[5]
		target := b.asset(dir, ref, "", depth)
		if ref == target {
			return s
		}
		return m[1] + `"` + target + `"`
	})
}

// Preserve the original bytes of scripts and text. A data URI
// keeps a stylesheet or script in its original execution position.
func (b *bundle) rewrite(input []byte, dir string) (string, error) {
	z := xhtml.NewTokenizer(bytes.NewReader(input))
	var out strings.Builder
	inStyle := false
	for {
		tt := z.Next()
		if out.Len() > MaxSource+maxAssets*2 {
			return "", ErrUnavailable
		}
		if tt == xhtml.ErrorToken {
			if z.Err() != io.EOF {
				return "", ErrUnavailable
			}
			return out.String(), nil
		}
		switch tt {
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			t := z.Token()
			inStyle = t.Data == "style"
			stylesheet := false
			if t.Data == "link" {
				for _, attr := range t.Attr {
					if attr.Key == "rel" && strings.EqualFold(attr.Val, "stylesheet") {
						stylesheet = true
					}
				}
			}
			for i, attr := range t.Attr {
				switch {
				case attr.Key == "style":
					t.Attr[i].Val = b.css(dir, attr.Val, 0)
				case attr.Key == "src" && t.Data == "script":
					t.Attr[i].Val = b.asset(dir, attr.Val, "text/javascript", 0)
				case attr.Key == "href" && stylesheet:
					t.Attr[i].Val = b.asset(dir, attr.Val, "text/css", 0)
				case attr.Key == "src" && t.Data == "img", attr.Key == "poster" && t.Data == "video", attr.Key == "href" && (t.Data == "image" || t.Data == "use"):
					t.Attr[i].Val = b.asset(dir, attr.Val, "image/", 0)
				case attr.Key == "srcset" && (t.Data == "source" || t.Data == "img") && !strings.Contains(strings.ToLower(attr.Val), "data:"):
					refs := strings.Split(attr.Val, ",")
					for j, s := range refs {
						parts := strings.Fields(s)
						if len(parts) > 0 {
							parts[0] = b.asset(dir, parts[0], "image/", 0)
							refs[j] = strings.Join(parts, " ")
						}
					}
					t.Attr[i].Val = strings.Join(refs, ", ")
				}
			}
			out.WriteString(t.String())
		case xhtml.TextToken:
			if inStyle {
				out.WriteString(b.css(dir, string(z.Raw()), 0))
			} else {
				out.Write(z.Raw())
			}
		default:
			if tt == xhtml.EndTagToken {
				inStyle = false
			}
			out.Write(z.Raw())
		}
	}
}

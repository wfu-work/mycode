// Package visualization handles the local HTML fragments referenced by agent replies.
package visualization

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/markdown/parser"
)

const MaxBytes = 1 << 20

type Reference struct {
	Path  string `json:"path"`
	Title string `json:"title"`
	Mode  string `json:"mode"`
}

// ParseLine accepts the Codex delimiters and the plain-text form left by
// clients that strip private-use characters. Only consider entire prose lines.
func ParseLine(line string) (Reference, bool) {
	s := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(s, "\ue200visualize\ue202") && strings.HasSuffix(s, "\ue201"):
		s = strings.TrimSuffix(strings.TrimPrefix(s, "\ue200visualize\ue202"), "\ue201")
	case strings.HasPrefix(s, "visualize"):
		s = strings.TrimSpace(strings.TrimPrefix(s, "visualize"))
	default:
		return Reference{}, false
	}
	var ref Reference
	if len(s) > 8192 || json.Unmarshal([]byte(s), &ref) != nil || ref.Path == "" {
		return Reference{}, false
	}
	ref.Title = strings.Join(strings.Fields(ref.Title), " ")
	return ref, true
}

// ParagraphReferences maps complete references to their line number. An
// empty reference reserves the last line while a streamed path is incomplete.
func ParagraphReferences(doc *parser.Document, i int) map[int]Reference {
	b := doc.Block(i)
	if b.Kind != parser.Paragraph {
		return nil
	}
	var refs map[int]Reference
	count := doc.LineCount(i)
	for n := 0; n < count; n++ {
		line, _ := doc.Line(i, n)
		line = strings.TrimSpace(line)
		ref, ok := ParseLine(line)
		if !ok {
			if !b.Open || n != count-1 {
				continue
			}
			plain, hasPrefix := strings.CutPrefix(line, "visualize")
			if !strings.HasPrefix(line, "\ue200visualize") && !(hasPrefix && strings.HasPrefix(strings.TrimSpace(plain), "{")) {
				continue
			}
		}
		if refs == nil {
			refs = make(map[int]Reference)
		}
		refs[n] = ref
	}
	return refs
}

func (r Reference) ID() string {
	sum := sha256.Sum256([]byte(r.Path))
	return hex.EncodeToString(sum[:])
}

var errUnavailable = errors.New("visualization unavailable")

// Read restricts automatic previews to regular HTML files under this thread's
// own worktree. Never follow aliases to unrelated files or accept a URL.
func Read(worktree string, ref Reference) (string, error) {
	name := filepath.FromSlash(ref.Path)
	if !filepath.IsAbs(worktree) || strings.Contains(name, "://") {
		return "", errUnavailable
	}
	if filepath.IsAbs(name) {
		rel, err := filepath.Rel(worktree, name)
		if err != nil {
			return "", errUnavailable
		}
		name = rel
	}
	name = filepath.Clean(name)
	if !filepath.IsLocal(name) || strings.Contains(name, ":") || !strings.EqualFold(filepath.Ext(name), ".html") {
		return "", errUnavailable
	}
	root, err := os.OpenRoot(worktree)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for path := name; path != "."; path = filepath.Dir(path) {
		if strings.HasPrefix(filepath.Base(path), ".") {
			return "", errUnavailable
		}
		info, err := root.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || path == name && (!info.Mode().IsRegular() || info.Size() > MaxBytes) {
			return "", errUnavailable
		}
	}
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil || len(data) > MaxBytes || !utf8.Valid(data) || strings.TrimSpace(string(data)) == "" {
		return "", errUnavailable
	}
	return string(data), nil
}

// Block keeps the exact source line available to native renderers that split
// a message around tools and questions. Code examples do not become assets.
type Block struct {
	Reference
	Markup string
}

func Blocks(text string) []Block {
	if !strings.Contains(text, "visualize") {
		return nil
	}
	doc := parser.Parse(text)
	var blocks []Block
	for i := 0; i < doc.Len(); i++ {
		refs := ParagraphReferences(doc, i)
		if len(refs) == 0 {
			continue
		}
		for n := 0; n < doc.LineCount(i); n++ {
			if ref := refs[n]; ref.Path != "" {
				line, _ := doc.Line(i, n)
				blocks = append(blocks, Block{ref, strings.TrimSpace(line)})
			}
		}
	}
	return blocks
}

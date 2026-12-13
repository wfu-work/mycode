package agent

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"mycode/internal/config"
)

const maxInlineMediaBytes = 15 << 20 // 15 MiB

func acpImageMIME(path string) string {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	default:
		return ""
	}
}

func readPromptImage(path string) (string, []byte, error) {
	mime := acpImageMIME(path)
	if mime == "" {
		return "", nil, fmt.Errorf("unsupported image format: %s", path)
	}
	const maxPromptImageBytes = 10 << 20
	info, err := os.Stat(path)
	if err != nil {
		return "", nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxPromptImageBytes {
		return "", nil, fmt.Errorf("cannot attach image %s: expected a regular file up to 10 MiB", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxPromptImageBytes+1))
	if err != nil {
		return "", nil, err
	}
	if len(raw) == 0 || len(raw) > maxPromptImageBytes {
		return "", nil, fmt.Errorf("cannot attach image %s: expected 1 byte to 10 MiB", path)
	}
	return mime, raw, nil
}

// mediaDirOverride lets unit tests redirect saved inline media to t.TempDir().
var mediaDirOverride string

func inlineMediaDir() (string, error) {
	if mediaDirOverride != "" {
		return mediaDirOverride, nil
	}
	prefsPath, err := config.DefaultPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(prefsPath), "media"), nil
}

func extForImageMIME(mime string) string {
	m := strings.ToLower(strings.TrimSpace(mime))
	if semi := strings.IndexByte(m, ';'); semi >= 0 {
		m = strings.TrimSpace(m[:semi])
	}
	switch m {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/bmp":
		return ".bmp"
	case "image/svg+xml":
		return ".svg"
	default:
		return ""
	}
}

func isImagePathExt(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".svg":
		return true
	default:
		return false
	}
}

// saveBase64Image decodes an inline base64 image block into a content-addressed
// file alongside MyCode's persisted history so its Markdown reference survives
// temporary-directory cleanup without embedding base64 in the history.
func saveBase64Image(mimeType, b64 string) string {
	s := strings.TrimSpace(b64)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(s), "data:") {
		if comma := strings.IndexByte(s, ','); comma > 0 {
			meta := s[5:comma]
			if semi := strings.IndexByte(meta, ';'); semi >= 0 {
				if mimeType == "" {
					mimeType = meta[:semi]
				}
			}
			s = s[comma+1:]
		}
	}
	ext := extForImageMIME(mimeType)
	if ext == "" {
		return ""
	}
	// Quick pre-check before allocating decode buffer.
	if len(s) > (maxInlineMediaBytes*4)/3+1024 {
		return ""
	}
	cleaned := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
	raw, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil || len(raw) == 0 || len(raw) > maxInlineMediaBytes {
		return ""
	}
	sum := sha256.Sum256(raw)
	dir, err := inlineMediaDir()
	if err != nil {
		return ""
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	target := filepath.Join(dir, "img-"+hex.EncodeToString(sum[:8])+ext)
	if _, err := os.Stat(target); err == nil {
		return target
	}
	f, err := os.CreateTemp(dir, "img-*.tmp")
	if err != nil {
		return ""
	}
	tmp := f.Name()
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return ""
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return ""
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		// Another goroutine may have won the race for the identical content hash.
		if _, statErr := os.Stat(target); statErr == nil {
			return target
		}
		return ""
	}
	return target
}

type mediaBlock struct {
	Type      string          `json:"type"`
	MimeType  string          `json:"mimeType"`
	MediaType string          `json:"media_type"`
	Data      string          `json:"data"`
	URI       string          `json:"uri"`
	Content   json.RawMessage `json:"content"`
	Source    *struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		MimeType  string `json:"mimeType"`
		Data      string `json:"data"`
	} `json:"source"`
	Resource *struct {
		URI      string `json:"uri"`
		MimeType string `json:"mimeType"`
		Blob     string `json:"blob"`
	} `json:"resource"`
}

// extractContentImages inspects ACP, Claude, or MCP JSON content payloads
// (single object or array of blocks), persists any base64 image blocks to local
// content-addressed files, and returns deduplicated local image paths/URIs.
func extractContentImages(raw json.RawMessage) []string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var blocks []mediaBlock
	if trimmed[0] == '[' {
		if json.Unmarshal(raw, &blocks) != nil {
			return nil
		}
	} else if trimmed[0] == '{' {
		var single mediaBlock
		if json.Unmarshal(raw, &single) != nil {
			return nil
		}
		blocks = []mediaBlock{single}
	} else {
		return nil
	}

	seen := make(map[string]bool)
	var out []string
	add := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}

	var inspect func(b mediaBlock)
	inspect = func(b mediaBlock) {
		switch strings.ToLower(strings.TrimSpace(b.Type)) {
		case "image":
			mime := firstNonEmpty(b.MimeType, b.MediaType)
			data := b.Data
			if b.Source != nil {
				mime = firstNonEmpty(mime, b.Source.MediaType, b.Source.MimeType)
				if data == "" {
					data = b.Source.Data
				}
			}
			if p := saveBase64Image(mime, data); p != "" {
				add(p)
			} else if isImageURI(b.URI) {
				add(b.URI)
			}
		case "resource_link":
			if isImageURI(b.URI) || extForImageMIME(firstNonEmpty(b.MimeType, b.MediaType)) != "" {
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(b.URI)), "file://") {
					add(strings.TrimSpace(b.URI))
				}
			}
		case "resource":
			if b.Resource != nil {
				if p := saveBase64Image(b.Resource.MimeType, b.Resource.Blob); p != "" {
					add(p)
				} else if isImageURI(b.Resource.URI) {
					add(b.Resource.URI)
				}
			}
		case "content":
			if len(b.Content) > 0 {
				for _, p := range extractContentImages(b.Content) {
					add(p)
				}
			}
		default:
			if len(b.Content) > 0 && (b.Content[0] == '{' || b.Content[0] == '[') {
				for _, p := range extractContentImages(b.Content) {
					add(p)
				}
			}
		}
	}
	for _, b := range blocks {
		inspect(b)
	}
	return out
}

func isImageURI(raw string) bool {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(s), "file://") {
		return false
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	return isImagePathExt(u.Path)
}

func markdownImageBlock(pathOrURI string) string {
	s := strings.TrimSpace(pathOrURI)
	if s == "" {
		return ""
	}
	dest := s
	if !strings.HasPrefix(strings.ToLower(dest), "file://") {
		slash := filepath.ToSlash(dest)
		if !strings.HasPrefix(slash, "/") {
			slash = "/" + slash
		}
		dest = (&url.URL{Scheme: "file", Path: slash}).String()
	}
	return "\n\n![image](" + dest + ")\n\n"
}

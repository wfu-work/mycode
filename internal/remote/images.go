package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/core"

	"github.com/egoist/mygo/ui/markdown/parser"
)

const maxMessageImageBytes = 10 << 20

var reBareFileImageURL = regexp.MustCompile(`(?i)file://[^\s)>"'` + "`" + `]+`)

type messageImage struct {
	core.MessageImage
	root string
	path string
}

func allowedMessageImageRoots(worktreePath string) []string {
	var candidates []string
	if worktreePath != "" {
		candidates = append(candidates, worktreePath)
	}
	if prefs, err := config.DefaultPath(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(prefs), "media"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates,
			filepath.Join(home, ".codex", "generated_images"),
			filepath.Join(home, ".gemini", "antigravity-cli", "brain"),
			filepath.Join(home, ".gemini", "antigravity", "brain"),
			filepath.Join(home, ".gemini", "tmp"),
			filepath.Join(home, ".claude"),
		)
	}
	seen := make(map[string]struct{}, len(candidates))
	roots := make([]string, 0, len(candidates))
	for _, root := range candidates {
		if !filepath.IsAbs(root) {
			continue
		}
		clean := filepath.Clean(root)
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		roots = append(roots, clean)
	}
	return roots
}

func isSupportedImageExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		return true
	default:
		return false
	}
}

func expandHomePath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[min(2, len(p)):])
		}
	}
	return p
}

func resolveLocalImageCandidate(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	trimmed = strings.TrimPrefix(trimmed, "<")
	trimmed = strings.TrimSuffix(trimmed, ">")
	if strings.HasPrefix(strings.ToLower(trimmed), "file://") {
		dest, err := url.Parse(trimmed)
		if err != nil {
			return "", false
		}
		if dest.Host != "" && !strings.EqualFold(dest.Host, "localhost") {
			return "", false
		}
		path := dest.Path
		if runtime.GOOS == "windows" && len(path) > 2 && path[0] == '/' && path[2] == ':' {
			path = path[1:]
		}
		if !isSupportedImageExt(path) {
			return "", false
		}
		return filepath.FromSlash(path), true
	}
	// Strip optional #fragment or ?query before inspecting extension.
	cleanRaw := trimmed
	if idx := strings.IndexAny(cleanRaw, "#?"); idx >= 0 {
		cleanRaw = cleanRaw[:idx]
	}
	if unescaped, err := url.PathUnescape(cleanRaw); err == nil {
		cleanRaw = unescaped
	}
	cleanRaw = expandHomePath(cleanRaw)
	if !isSupportedImageExt(cleanRaw) {
		return "", false
	}
	return filepath.FromSlash(cleanRaw), true
}

func messageImages(thread core.Thread, message core.Message) []messageImage {
	var images []messageImage
	positions := make(map[string]int)
	appendImage := func(key, alt, remoteURL, root, path, markup string) {
		if index, ok := positions[key]; ok {
			// Tool output or an earlier link may already have registered this file.
			// Prefer inline `![...]` markup over `[...]` link markup or empty markup.
			existing := images[index].Markdown
			shouldReplace := (existing == "" && markup != "") ||
				(!strings.HasPrefix(existing, "![") && strings.HasPrefix(markup, "!["))
			if shouldReplace {
				images[index].Markdown = markup
				if alt != "" {
					images[index].Alt = alt
				}
			}
			return
		}
		positions[key] = len(images)
		hash := sha256.Sum256([]byte(key))
		images = append(images, messageImage{
			MessageImage: core.MessageImage{ID: hex.EncodeToString(hash[:16]), Alt: alt, URL: remoteURL, Markdown: markup},
			root:         root, path: path,
		})
	}

	roots := allowedMessageImageRoots(thread.WorktreePath)
	appendLocal := func(path, alt, markup string, attached bool) {
		path = expandHomePath(path)
		if !filepath.IsAbs(path) {
			if !filepath.IsAbs(thread.WorktreePath) {
				return
			}
			path = filepath.Join(thread.WorktreePath, path)
		}
		path = filepath.Clean(path)
		if alt == "" {
			alt = filepath.Base(path)
		}
		if attached {
			appendImage(path, alt, "", filepath.Dir(path), filepath.Base(path), markup)
			return
		}
		// An Agent can write arbitrary Markdown. Resolve its images through a
		// scoped directory handle so paths and symlinks cannot escape that root.
		for _, root := range roots {
			rel, err := filepath.Rel(root, path)
			if err == nil && filepath.IsLocal(rel) && rel != "." {
				appendImage(path, alt, "", root, rel, markup)
				return
			}
		}
	}
	for i, path := range message.ImageFiles {
		var name string
		if i < len(message.ImageAttachments) && message.ImageAttachments[i].Path == path {
			name = message.ImageAttachments[i].Name
		}
		appendLocal(path, name, "", message.Role == "user")
	}
	if strings.TrimSpace(message.Text) == "" {
		return images
	}
	if !strings.Contains(message.Text, "[") &&
		!strings.Contains(message.Text, "`") &&
		!strings.Contains(strings.ToLower(message.Text), "file://") {
		return images
	}
	doc := parser.Parse(message.Text)
	for i := 0; i < doc.Len(); i++ {
		inlines := doc.Inlines(i)
		for j, node := range inlines {
			if node.Pending {
				continue
			}
			switch node.Kind {
			case parser.Image, parser.Link:
				markup := ""
				if node.Start >= 0 && node.End > node.Start && node.End <= len(message.Text) {
					markup = message.Text[node.Start:node.End]
				}
				alt := parser.PlainText(inlines[j+1 : node.Next])
				dest, err := url.Parse(node.Dest)
				if err != nil {
					continue
				}
				if node.Kind == parser.Link {
					if !isSupportedImageExt(dest.Path) {
						continue
					}
					if dest.Scheme != "" && !strings.EqualFold(dest.Scheme, "file") {
						continue
					}
				}
				switch strings.ToLower(dest.Scheme) {
				case "https":
					if dest.Hostname() != "" && dest.User == nil {
						appendImage(dest.String(), alt, dest.String(), "", "", markup)
					}
				case "file":
					if dest.Host == "" || strings.EqualFold(dest.Host, "localhost") {
						path := dest.Path
						if runtime.GOOS == "windows" && len(path) > 2 && path[0] == '/' && path[2] == ':' {
							path = path[1:]
						}
						appendLocal(filepath.FromSlash(path), alt, markup, false)
					}
				case "":
					if dest.Host == "" && dest.Path != "" {
						appendLocal(filepath.FromSlash(dest.Path), alt, markup, false)
					}
				}
			case parser.Code:
				candidate := strings.TrimSpace(node.Text)
				if strings.Contains(candidate, "/") || strings.Contains(candidate, `\`) || strings.HasPrefix(strings.ToLower(candidate), "file://") {
					if localPath, ok := resolveLocalImageCandidate(candidate); ok {
						appendLocal(localPath, "", "", false)
					}
				}
			case parser.Text:
				if !strings.Contains(strings.ToLower(node.Text), "file://") {
					continue
				}
				for _, raw := range reBareFileImageURL.FindAllString(node.Text, -1) {
					trimmed := strings.TrimRight(raw, ".,;:!?")
					if localPath, ok := resolveLocalImageCandidate(trimmed); ok {
						appendLocal(localPath, "", "", false)
					}
				}
			}
		}
	}
	return images
}

func (s *Server) handleMessageImage(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	thread, err := s.resourceThread(r, r.PathValue("id"))
	if err == nil {
		for _, message := range thread.Messages {
			if message.ID != r.PathValue("message") {
				continue
			}
			id := r.PathValue("image")
			if path := agent.BrowserFramePath(id); path != "" {
				for _, tool := range message.Tools {
					if b := tool.Browser; b != nil && !b.Paused && b.Frame == id && serveMessageImage(w, messageImage{root: filepath.Dir(path), path: filepath.Base(path)}) {
						return
					}
				}
				break
			}
			for _, image := range messageImages(thread, message) {
				if image.ID == r.PathValue("image") && image.root != "" && serveMessageImage(w, image) {
					return
				}
			}
			break
		}
	}
	writeJSONError(w, http.StatusNotFound, "image not found")
}

func serveMessageImage(w http.ResponseWriter, image messageImage) bool {
	root, err := os.OpenRoot(image.root)
	if err != nil {
		return false
	}
	defer root.Close()
	info, err := root.Stat(image.path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxMessageImageBytes {
		return false
	}
	file, err := root.Open(image.path)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxMessageImageBytes {
		return false
	}
	var header [512]byte
	n, err := io.ReadFull(file, header[:min(int64(len(header)), info.Size())])
	if err != nil {
		return false
	}
	mime := http.DetectContentType(header[:n])
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp":
	default:
		return false
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	if _, err := w.Write(header[:n]); err != nil {
		return true
	}
	// Bound the response to the validated size even if the file grows during transfer.
	_, _ = io.CopyN(w, file, info.Size()-int64(n))
	return true
}

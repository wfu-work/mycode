package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"mycode/internal/config"
	"mycode/internal/core"

	"github.com/egoist/mygo/ui/markdown/parser"
)

const maxMessageImageBytes = 10 << 20

type messageImage struct {
	core.MessageImage
	root string
	path string
}

func messageImages(thread core.Thread, message core.Message) []messageImage {
	var images []messageImage
	positions := make(map[string]int)
	appendImage := func(key, alt, remoteURL, root, path, markup string) {
		if index, ok := positions[key]; ok {
			// Tool output may already have registered this file before the prose.
			if images[index].Markdown == "" && markup != "" {
				images[index].Markdown = markup
				images[index].Alt = alt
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

	roots := []string{thread.WorktreePath}
	if prefs, err := config.DefaultPath(); err == nil {
		roots = append(roots, filepath.Join(filepath.Dir(prefs), "media"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, ".codex", "generated_images"))
	}
	appendLocal := func(path, alt, markup string, attached bool) {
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
			if !filepath.IsAbs(root) {
				continue
			}
			rel, err := filepath.Rel(root, path)
			if err == nil && filepath.IsLocal(rel) && rel != "." {
				appendImage(path, alt, "", root, rel, markup)
				return
			}
		}
	}
	for _, path := range message.ImageFiles {
		appendLocal(path, "", "", message.Role == "user")
	}
	if !strings.Contains(message.Text, "[") {
		return images
	}
	doc := parser.Parse(message.Text)
	for i := 0; i < doc.Len(); i++ {
		inlines := doc.Inlines(i)
		for j, node := range inlines {
			if (node.Kind != parser.Image && node.Kind != parser.Link) || node.Pending {
				continue
			}
			markup := ""
			if node.Kind == parser.Image {
				markup = message.Text[node.Start:node.End]
			}
			alt := parser.PlainText(inlines[j+1 : node.Next])
			dest, err := url.Parse(node.Dest)
			if err != nil {
				continue
			}
			if node.Kind == parser.Link {
				switch strings.ToLower(filepath.Ext(dest.Path)) {
				case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
				default:
					continue
				}
				if dest.Scheme != "" && dest.Scheme != "file" {
					continue
				}
			}
			switch dest.Scheme {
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
		}
	}
	return images
}

func (s *Server) handleMessageImage(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	thread, err := s.engine.ThreadByID(r.PathValue("id"))
	if err == nil {
		for _, message := range thread.Messages {
			if message.ID != r.PathValue("message") {
				continue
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

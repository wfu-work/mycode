package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/htmlpreview"

	"github.com/egoist/mygo/ui/markdown/parser"
)

const maxDownloadFileBytes = 256 << 20 // 256 MiB ceiling for mobile artifact downloads.

var htmlLineSuffix = regexp.MustCompile(`(?i)(\.html?):[1-9][0-9]*(?::[1-9][0-9]*)?$`)

var reBareFileURL = regexp.MustCompile(`(?i)file://[^\s)>"'` + "`" + `]+`)

type messageFile struct {
	core.MessageFile
	root string
	path string
}

func allowedDownloadRoots(worktreePath string, repoPaths []string, includeArtifactDirs bool) []string {
	var candidates []string
	if worktreePath != "" {
		candidates = append(candidates, worktreePath)
	}
	candidates = append(candidates, repoPaths...)
	if includeArtifactDirs {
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
	}
	seen := make(map[string]struct{}, len(candidates))
	roots := make([]string, 0, len(candidates))
	for _, root := range candidates {
		root = expandHomePath(strings.TrimSpace(root))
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

// isSensitiveFilePath blocks credentials, signing keys, and environment secret files
// from ever being served over the mobile download endpoints.
func isSensitiveFilePath(relPath string) bool {
	slashed := filepath.ToSlash(filepath.Clean(relPath))
	segments := strings.Split(slashed, "/")
	for _, seg := range segments {
		lower := strings.ToLower(strings.TrimSpace(seg))
		switch lower {
		case ".git", ".ssh", ".gnupg", ".aws", ".kube", ".docker", ".npmrc", ".netrc", ".pypirc":
			return true
		}
	}
	base := strings.ToLower(filepath.Base(slashed))
	if base == "" || base == "." || base == "/" {
		return true
	}
	if strings.HasSuffix(base, ".example") || strings.HasSuffix(base, ".sample") || strings.HasSuffix(base, ".template") {
		return false
	}
	if base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasSuffix(base, ".env") {
		return true
	}
	switch base {
	case "id_rsa", "id_ed25519", "id_ecdsa", "id_dsa", "authorized_keys", "known_hosts",
		"credentials", "credentials.json", "service-account.json", "keystore.properties",
		"local.properties", "cookies.sqlite":
		return true
	}
	switch strings.ToLower(filepath.Ext(base)) {
	case ".keystore", ".jks", ".p12", ".pfx", ".pem", ".key", ".p8", ".mobileprovision", ".kdbx":
		return true
	}
	return false
}

// isDownloadableArtifactExt reports whether a file is a valuable user-facing deliverable
// (installer/app package, archive, rich document/report, video, or audio) that should be
// exposed for mobile download inside assistant replies. Source code, Markdown, plain text,
// and config files intentionally return false so chat prose is never cluttered with download
// affordances for normal code references.
func isDownloadableArtifactExt(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, suffix := range []string{".tar.gz", ".tar.xz", ".tar.bz2", ".tar.zst"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	switch strings.ToLower(filepath.Ext(lower)) {
	case ".html", ".htm", ".apk", ".aab", ".xapk", ".apks", ".ipa", ".dmg", ".pkg", ".exe", ".msi", ".msix",
		".appimage", ".deb", ".rpm", ".mcpkg", ".vsix",
		".zip", ".tar", ".gz", ".tgz", ".xz", ".bz2", ".zst", ".7z", ".rar",
		".pdf", ".epub", ".mobi", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx",
		".odt", ".ods", ".odp", ".pages", ".numbers", ".key", ".rtf", ".csv",
		".mp4", ".mov", ".m4v", ".webm", ".mkv", ".avi", ".flv", ".wmv",
		".mp3", ".wav", ".m4a", ".flac", ".aac", ".ogg", ".opus":
		return true
	default:
		return false
	}
}

func detectDownloadMimeType(name string, header []byte) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".apk":
		return "application/vnd.android.package-archive"
	case ".aab", ".xapk", ".apks", ".ipa", ".mcpkg", ".vsix":
		return "application/octet-stream"
	case ".dmg":
		return "application/x-apple-diskimage"
	case ".pkg":
		return "application/octet-stream"
	case ".exe":
		return "application/vnd.microsoft.portable-executable"
	case ".msi":
		return "application/x-msi"
	case ".deb":
		return "application/vnd.debian.binary-package"
	case ".rpm":
		return "application/x-rpm"
	case ".pdf":
		return "application/pdf"
	case ".epub":
		return "application/epub+zip"
	case ".doc":
		return "application/msword"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".xls":
		return "application/vnd.ms-excel"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case ".ppt":
		return "application/vnd.ms-powerpoint"
	case ".pptx":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case ".zip":
		return "application/zip"
	case ".gz", ".tgz":
		return "application/gzip"
	case ".7z":
		return "application/x-7z-compressed"
	case ".rar":
		return "application/vnd.rar"
	case ".txt", ".log", ".md", ".csv", ".yaml", ".yml", ".toml", ".xml", ".go", ".kt", ".swift", ".ts", ".js", ".py", ".sh":
		return "text/plain; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".mkv":
		return "video/x-matroska"
	case ".avi":
		return "video/x-msvideo"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".m4a":
		return "audio/mp4"
	case ".flac":
		return "audio/flac"
	case ".aac":
		return "audio/aac"
	case ".ogg":
		return "audio/ogg"
	case ".opus":
		return "audio/opus"
	}
	if byExt := mime.TypeByExtension(filepath.Ext(name)); byExt != "" {
		return byExt
	}
	if len(header) > 0 {
		return http.DetectContentType(header)
	}
	return "application/octet-stream"
}

// Markdown links may use a plain path (Codex) or a file:// URL (Gemini).
// Let url.Parse decode the path once and separate any query or fragment.
func parseLocalArtifactPath(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "<")
	trimmed = strings.TrimSuffix(trimmed, ">")
	if runtime.GOOS == "windows" && filepath.IsAbs(trimmed) && len(filepath.VolumeName(trimmed)) == 2 {
		// Prevent url.Parse from treating a drive letter as a URL scheme.
		trimmed = "/" + trimmed
	}
	trimmed = htmlLineSuffix.ReplaceAllString(trimmed, "$1")
	dest, err := url.Parse(trimmed)
	if err != nil || dest.Path == "" || dest.User != nil {
		return "", false
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "file://") {
		if dest.Host != "" && !strings.EqualFold(dest.Host, "localhost") {
			return "", false
		}
	} else if dest.Scheme != "" || dest.Host != "" {
		return "", false
	}
	p := dest.Path
	if runtime.GOOS == "windows" && len(p) > 2 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	p = filepath.FromSlash(p)
	if strings.HasPrefix(p, "//") || strings.HasPrefix(p, `\\`) {
		return "", false
	}
	return p, true
}

func resolveScopedFileStat(absPath string, roots []string) (root string, rel string, info os.FileInfo, sensitive bool, ok bool) {
	clean := filepath.Clean(expandHomePath(absPath))
	if !filepath.IsAbs(clean) {
		return "", "", nil, false, false
	}
	for _, r := range roots {
		relPath, err := filepath.Rel(r, clean)
		if err != nil || !filepath.IsLocal(relPath) || relPath == "." {
			continue
		}
		if isSensitiveFilePath(relPath) {
			return r, relPath, nil, true, false
		}
		handle, err := os.OpenRoot(r)
		if err != nil {
			continue
		}
		st, statErr := handle.Stat(relPath)
		_ = handle.Close()
		if statErr != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > maxDownloadFileBytes {
			continue
		}
		return r, relPath, st, false, true
	}
	return "", "", nil, false, false
}

func messageFiles(thread core.Thread, message core.Message, repoPaths []string) []messageFile {
	if strings.TrimSpace(message.Text) == "" {
		return nil
	}
	if !strings.Contains(message.Text, "[") && !strings.Contains(strings.ToLower(message.Text), "file://") {
		return nil
	}

	roots := allowedDownloadRoots(thread.WorktreePath, repoPaths, true)
	if len(roots) == 0 {
		return nil
	}

	var files []messageFile
	positions := make(map[string]int)
	appendLocal := func(rawPath, displayName, markup string) {
		if isSupportedImageExt(rawPath) {
			return
		}
		if !isDownloadableArtifactExt(rawPath) {
			return
		}
		clean := filepath.Clean(expandHomePath(rawPath))
		if !filepath.IsAbs(clean) {
			if !filepath.IsLocal(clean) || !filepath.IsAbs(thread.WorktreePath) {
				return
			}
			clean = filepath.Join(thread.WorktreePath, clean)
		}
		if idx, exists := positions[clean]; exists {
			if files[idx].Markdown == "" && markup != "" {
				files[idx].Markdown = markup
			}
			return
		}
		scope := roots
		if htmlpreview.IsHTML(clean) {
			scope = allowedDownloadRoots(thread.WorktreePath, repoPaths, false)
		}
		root, rel, info, _, ok := resolveScopedFileStat(clean, scope)
		if !ok {
			return
		}
		name := filepath.Base(clean)
		if name == "" || name == "." {
			name = strings.TrimSpace(displayName)
		}
		if !isDownloadableArtifactExt(name) {
			return
		}
		ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
		hash := sha256.Sum256([]byte(clean))
		positions[clean] = len(files)
		files = append(files, messageFile{
			MessageFile: core.MessageFile{
				ID:        hex.EncodeToString(hash[:16]),
				Name:      name,
				Size:      info.Size(),
				MimeType:  detectDownloadMimeType(name, nil),
				Ext:       ext,
				Markdown:  markup,
				ModTimeMs: info.ModTime().UnixMilli(),
				Featured:  true,
			},
			root: root,
			path: rel,
		})
	}

	doc := parser.Parse(message.Text)
	for i := 0; i < doc.Len(); i++ {
		inlines := doc.Inlines(i)
		for j, node := range inlines {
			if node.Pending {
				continue
			}
			switch node.Kind {
			case parser.Link:
				localPath, ok := parseLocalArtifactPath(node.Dest)
				if !ok {
					continue
				}
				markup := ""
				if node.Start >= 0 && node.End > node.Start && node.End <= len(message.Text) {
					markup = message.Text[node.Start:node.End]
				}
				label := parser.PlainText(inlines[j+1 : node.Next])
				appendLocal(localPath, label, markup)
			case parser.Text:
				if !strings.Contains(strings.ToLower(node.Text), "file://") {
					continue
				}
				for _, raw := range reBareFileURL.FindAllString(node.Text, -1) {
					trimmed := strings.TrimRight(raw, ".,;:!?")
					if localPath, ok := parseLocalArtifactPath(trimmed); ok {
						appendLocal(localPath, "", trimmed)
					}
				}
			}
		}
	}
	return files
}

type sessionReader interface{ Sessions() core.SessionService }

func (s *Server) resourceThread(r *http.Request, id string) (core.Thread, error) {
	if h, ok := s.engine.(sessionReader); ok {
		return h.Sessions().MessageByID(r.Context(), id, r.PathValue("message"))
	}
	return s.engine.ThreadByID(id)
}

func (s *Server) registeredRepoPaths() (paths []string) {
	if s.engine == nil {
		return nil
	}
	defer func() {
		if recover() != nil {
			paths = nil
		}
	}()
	var repos []core.Repo
	if h, ok := s.engine.(interface{ Repos() []core.Repo }); ok {
		repos = h.Repos()
	} else {
		repos = s.engine.Snapshot().Repos
	}
	paths = make([]string, 0, len(repos))
	for _, repo := range repos {
		if p := strings.TrimSpace(repo.Path); p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

func (s *Server) handleMessageFile(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	thread, err := s.resourceThread(r, r.PathValue("id"))
	if err == nil {
		repoPaths := s.registeredRepoPaths()
		for _, message := range thread.Messages {
			if message.ID != r.PathValue("message") {
				continue
			}
			for _, f := range messageFiles(thread, message, repoPaths) {
				if f.ID == r.PathValue("file") && f.root != "" {
					if serveScopedFile(w, r, f.root, f.path, f.Name) {
						return
					}
					break
				}
			}
			break
		}
	}
	writeJSONError(w, http.StatusNotFound, "file not found")
}

func (s *Server) handleDownloadWorkspaceFile(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" {
		writeJSONError(w, http.StatusBadRequest, "path is required")
		return
	}
	var worktreePath string
	if tid := strings.TrimSpace(r.URL.Query().Get("thread_id")); tid != "" {
		if th, err := s.resourceThread(r, tid); err == nil {
			worktreePath = th.WorktreePath
		}
	}
	roots := allowedDownloadRoots(worktreePath, s.registeredRepoPaths(), false)
	if len(roots) == 0 {
		writeJSONError(w, http.StatusNotFound, "workspace root not found")
		return
	}
	clean := filepath.Clean(expandHomePath(rawPath))
	if !filepath.IsAbs(clean) && filepath.IsAbs(worktreePath) {
		clean = filepath.Clean(filepath.Join(worktreePath, clean))
	}
	for _, root := range roots {
		rel, err := filepath.Rel(root, clean)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			continue
		}
		if isSensitiveFilePath(rel) {
			writeJSONError(w, http.StatusForbidden, "sensitive file blocked")
			return
		}
		handle, err := os.OpenRoot(root)
		if err != nil {
			continue
		}
		info, statErr := handle.Stat(rel)
		_ = handle.Close()
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		if info.Size() <= 0 {
			writeJSONError(w, http.StatusNotFound, "file is empty")
			return
		}
		if info.Size() > maxDownloadFileBytes {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "file exceeds 256MB limit")
			return
		}
		if serveScopedFile(w, r, root, rel, filepath.Base(clean)) {
			return
		}
	}
	writeJSONError(w, http.StatusNotFound, "file not found")
}

func sanitizeDownloadFilename(name string) string {
	clean := filepath.Base(strings.TrimSpace(name))
	clean = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' || r == '/' {
			return '_'
		}
		return r
	}, clean)
	if clean == "" || clean == "." || clean == ".." {
		return "download"
	}
	return clean
}

func serveScopedFile(w http.ResponseWriter, r *http.Request, rootDir, relPath, filename string) bool {
	if r.URL.Query().Get("preview") == "html" {
		doc, err := htmlpreview.Read(rootDir, relPath)
		if err != nil {
			return false
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		doc.LimitSource(512 << 10)
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(doc)
		return true
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return false
	}
	defer root.Close()

	file, err := root.Open(relPath)
	if err != nil {
		return false
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxDownloadFileBytes {
		return false
	}

	var sniff [512]byte
	n, _ := io.ReadFull(file, sniff[:min(int64(len(sniff)), info.Size())])
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return false
	}

	safeName := sanitizeDownloadFilename(filename)
	mimeType := detectDownloadMimeType(safeName, sniff[:n])
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": safeName}))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-MyCode-File-Size", strconv.FormatInt(info.Size(), 10))
	http.ServeContent(w, r, safeName, info.ModTime(), file)
	return true
}

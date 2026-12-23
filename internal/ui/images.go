package mycodeui

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"mycode/internal/config"
	"mycode/internal/process"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const (
	maxLocalImageBytes    = 20 << 20 // 20 MiB
	maxRemoteImageBytes   = 15 << 20 // 15 MiB
	maxGalleryImages      = 8
	imageStatInterval     = 15 * time.Second
	avatarRetryInterval   = time.Minute
	localStatCacheTTL     = 2 * time.Second
	localStatNegCacheTTL  = 250 * time.Millisecond
	localStatCacheMaxSize = 512
)

type cachedFileStat struct {
	exists    bool
	isDir     bool
	isRegular bool
	size      int64
	expiresAt time.Time
}

var (
	localStatMu    sync.RWMutex
	localStatCache = make(map[string]cachedFileStat, 64)
)

func cachedLocalStat(path string) cachedFileStat {
	return cachedLocalStatAt(path, time.Now())
}

func cachedLocalStatAt(path string, now time.Time) cachedFileStat {
	if path == "" {
		return cachedFileStat{}
	}
	localStatMu.RLock()
	if ent, ok := localStatCache[path]; ok && now.Before(ent.expiresAt) {
		localStatMu.RUnlock()
		return ent
	}
	localStatMu.RUnlock()

	var ent cachedFileStat
	if st, err := os.Stat(path); err == nil {
		ent = cachedFileStat{
			exists:    true,
			isDir:     st.IsDir(),
			isRegular: st.Mode().IsRegular(),
			size:      st.Size(),
			expiresAt: now.Add(localStatCacheTTL),
		}
	} else {
		ent.expiresAt = now.Add(localStatNegCacheTTL)
	}

	localStatMu.Lock()
	if len(localStatCache) >= localStatCacheMaxSize {
		for k, v := range localStatCache {
			if !now.Before(v.expiresAt) {
				delete(localStatCache, k)
			}
		}
		if len(localStatCache) >= localStatCacheMaxSize {
			clear(localStatCache)
		}
	}
	localStatCache[path] = ent
	localStatMu.Unlock()
	return ent
}

func clearLocalStatCache() {
	localStatMu.Lock()
	clear(localStatCache)
	localStatMu.Unlock()
}

var (
	// Matches bare file:// URLs inside plain Markdown text runs.
	reBareFileURL = regexp.MustCompile(`file://[^\s)>"'` + "`" + `]+`)
	// Matches #L12, #L12-L34, or #L12:5 line/column fragments.
	reHashLineFrag = regexp.MustCompile(`^L?(\d+)(?::(\d+))?(?:-L?\d+(?::\d+)?)?$`)
	// Matches trailing :12, :12:5, or :12-34 line/column/range suffixes on file paths.
	reColonLineSuffix = regexp.MustCompile(`^(.*?):(\d+)(?::(\d+)|-(\d+))?$`)
)

func isSupportedImageExt(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".svg":
		return true
	default:
		return false
	}
}

// cleanMarkdownDest strips optional `<...>` angle brackets and trailing title
// text from a Markdown link/image destination.
func cleanMarkdownDest(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "<") {
		if end := strings.Index(s, ">"); end > 1 {
			return strings.TrimSpace(s[1:end])
		}
	}
	// Strip optional title separated by whitespace ("title" or 'title').
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' || s[i] == '\t' {
			rest := strings.TrimSpace(s[i+1:])
			if strings.HasPrefix(rest, `"`) || strings.HasPrefix(rest, `'`) || strings.HasPrefix(rest, "(") {
				s = s[:i]
				break
			}
		}
	}
	return strings.TrimSpace(s)
}

// resolveLocalFilePath converts a file:// URL, ~/ path, absolute path, or
// worktree-relative path into a clean OS filesystem path. Returns "" for web
// URLs, data URIs, anchors, or empty inputs.
func resolveLocalFilePath(rawURL, worktreePath string) string {
	p, _, _ := parseLocalFileRef(rawURL, worktreePath)
	return p
}

// parseLocalFileRef resolves a local file reference and extracts optional line
// and column numbers from either `#L10-L20` fragments or `:10:5` suffixes.
func parseLocalFileRef(rawURL, worktreePath string) (string, int, int) {
	s := cleanMarkdownDest(rawURL)
	if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "data:") {
		return "", 0, 0
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
		return "", 0, 0
	}

	var (
		path       string
		rawNonFile string
		line, col  int
	)
	if strings.HasPrefix(lower, "file://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", 0, 0
		}
		urlPath := u.Path
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			prefix := "/"
			if runtime.GOOS == "windows" && !(len(u.Host) == 2 && u.Host[1] == ':') {
				prefix = "//"
			}
			urlPath = prefix + u.Host + urlPath
		}
		// On Windows file:///C:/foo parses with a leading slash before drive letter.
		if runtime.GOOS == "windows" && len(urlPath) >= 3 && urlPath[0] == '/' && urlPath[2] == ':' {
			urlPath = urlPath[1:]
		}
		path = filepath.FromSlash(urlPath)
		if u.Fragment != "" {
			line, col = parseLineFragment(u.Fragment)
		}
	} else {
		raw := s
		if hashIdx := strings.IndexByte(raw, '#'); hashIdx > 0 {
			line, col = parseLineFragment(raw[hashIdx+1:])
			raw = raw[:hashIdx]
		}
		rawNonFile = raw
		path = expandHome(raw)
	}

	if line == 0 {
		if stripped, l, c := splitColonLineSuffix(path); stripped != "" && l > 0 {
			path, line, col = stripped, l, c
			if rawNonFile != "" {
				if rawStripped, _, _ := splitColonLineSuffix(rawNonFile); rawStripped != "" {
					rawNonFile = rawStripped
				}
			}
		}
	}
	if path == "" {
		return "", 0, 0
	}
	resolveAgainstWorktree := func(p string) string {
		if !filepath.IsAbs(p) && worktreePath != "" {
			p = filepath.Join(expandHome(worktreePath), filepath.FromSlash(p))
		}
		return filepath.Clean(p)
	}
	cleaned := resolveAgainstWorktree(path)
	// Markdown destinations without file:// often percent-encode spaces/UTF-8
	// (e.g. "dir%20space/%E6%88%AA%E5%9B%BE.png") or carry cache-busting query
	// strings ("shot.png?v=1"). Fall back to those decoded variants only when the
	// literal path does not exist, so filenames containing literal "%" or "?"
	// keep working.
	if rawNonFile != "" && (strings.Contains(rawNonFile, "%") || strings.Contains(rawNonFile, "?")) {
		if !cachedLocalStat(cleaned).exists {
			if alt := resolveEncodedOrQueryLocalPath(rawNonFile, resolveAgainstWorktree); alt != "" {
				cleaned = alt
			}
		}
	}
	return cleaned, line, col
}

func resolveEncodedOrQueryLocalPath(raw string, resolve func(string) string) string {
	candidates := make([]string, 0, 3)
	noQuery := ""
	if qIdx := strings.IndexByte(raw, '?'); qIdx > 0 {
		noQuery = raw[:qIdx]
		candidates = append(candidates, noQuery)
	}
	if strings.Contains(raw, "%") {
		if unescaped, err := url.PathUnescape(raw); err == nil && unescaped != raw {
			candidates = append(candidates, unescaped)
		}
		if noQuery != "" && strings.Contains(noQuery, "%") {
			if unescaped, err := url.PathUnescape(noQuery); err == nil && unescaped != noQuery {
				candidates = append(candidates, unescaped)
			}
		}
	}
	for _, cand := range candidates {
		full := resolve(expandHome(cand))
		if cachedLocalStat(full).exists {
			return full
		}
	}
	return ""
}

func parseLineFragment(frag string) (int, int) {
	m := reHashLineFrag.FindStringSubmatch(strings.TrimSpace(frag))
	if m == nil {
		return 0, 0
	}
	line, _ := strconv.Atoi(m[1])
	var col int
	if m[2] != "" {
		col, _ = strconv.Atoi(m[2])
	}
	return line, col
}

func splitColonLineSuffix(p string) (string, int, int) {
	path, line, col, _ := splitColonLineRangeSuffix(p)
	return path, line, col
}

func splitColonLineRangeSuffix(p string) (string, int, int, int) {
	m := reColonLineSuffix.FindStringSubmatch(p)
	if m == nil || m[1] == "" {
		return "", 0, 0, 0
	}
	// Avoid misinterpreting a bare Windows drive prefix like "C:" as a line suffix.
	if len(m[1]) == 1 && ((m[1][0] >= 'A' && m[1][0] <= 'Z') || (m[1][0] >= 'a' && m[1][0] <= 'z')) {
		return "", 0, 0, 0
	}
	line, _ := strconv.Atoi(m[2])
	var col, endLine int
	if m[3] != "" {
		col, _ = strconv.Atoi(m[3])
	}
	if m[4] != "" {
		endLine, _ = strconv.Atoi(m[4])
	}
	return m[1], line, col, endLine
}

func isEditableCodeExt(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".py", ".rs", ".java", ".kt", ".swift",
		".c", ".cc", ".cpp", ".h", ".hpp", ".cs", ".rb", ".php", ".sh", ".bash", ".zsh", ".fish", ".ps1",
		".md", ".mdx", ".txt", ".json", ".jsonc", ".yaml", ".yml", ".toml", ".ini", ".env", ".xml",
		".css", ".scss", ".less", ".html", ".htm", ".sql", ".graphql", ".proto", ".dockerfile", ".vue", ".svelte":
		return true
	}
	base := strings.ToLower(filepath.Base(p))
	switch base {
	case "makefile", "dockerfile", "justfile", "gemfile", "rakefile", "procfile":
		return true
	}
	return false
}

// resolveCodeLink implements markdown.Options.CodeLink so inline code spans
// like `internal/ui/chat.go:120` become clickable local file links.
func (a *App) resolveCodeLink(code string) (string, bool) {
	return resolveCodeLinkAt(code, a.currentRenderWorktreePath())
}

func resolveCodeLinkAt(code, worktree string) (string, bool) {
	s := strings.TrimSpace(code)
	if s == "" || len(s) > 260 || strings.ContainsAny(s, " \t\r\n") {
		return "", false
	}
	path, line, col := parseLocalFileRef(s, worktree)
	if path == "" {
		return "", false
	}
	hasSep := strings.ContainsAny(s, `/\`)
	if !hasSep && !isEditableCodeExt(path) && !isSupportedImageExt(path) {
		return "", false
	}
	st := cachedLocalStat(path)
	if !st.exists || st.isDir {
		return "", false
	}
	u := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
	_, _, _, endLine := splitColonLineRangeSuffix(s)
	if line > 0 {
		if col > 0 {
			u += fmt.Sprintf("#L%d:%d", line, col)
		} else if endLine > line {
			u += fmt.Sprintf("#L%d-L%d", line, endLine)
		} else {
			u += fmt.Sprintf("#L%d", line)
		}
	}
	return u, true
}

func existingLocalImagePath(rawURL, worktreePath string) string {
	p := resolveLocalFilePath(rawURL, worktreePath)
	if p == "" || !isSupportedImageExt(p) {
		return ""
	}
	st := cachedLocalStat(p)
	if !st.exists || st.isDir || st.size <= 0 || st.size > maxLocalImageBytes {
		return ""
	}
	return p
}

// textMayContainLocalImage performs a zero-allocation ASCII case-insensitive
// scan for any supported image extension (".png", ".jpg", ".jpeg", ".gif",
// ".webp", ".bmp", ".svg") so messages with no image references skip Markdown
// parsing and regex scanning completely.
func textMayContainLocalImage(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '.' {
			continue
		}
		rem := len(s) - i - 1
		if rem < 3 {
			return false
		}
		c0 := s[i+1] | 0x20
		c1 := s[i+2] | 0x20
		c2 := s[i+3] | 0x20
		switch {
		case c0 == 'p' && c1 == 'n' && c2 == 'g':
			return true
		case c0 == 'j' && c1 == 'p' && c2 == 'g':
			return true
		case c0 == 'g' && c1 == 'i' && c2 == 'f':
			return true
		case c0 == 'b' && c1 == 'm' && c2 == 'p':
			return true
		case c0 == 's' && c1 == 'v' && c2 == 'g':
			return true
		case rem >= 4 && c0 == 'j' && c1 == 'p' && c2 == 'e' && (s[i+4]|0x20) == 'g':
			return true
		case rem >= 4 && c0 == 'w' && c1 == 'e' && c2 == 'b' && (s[i+4]|0x20) == 'p':
			return true
		}
	}
	return false
}

func parseLinkedImageCandidates(mdText string) (inlineDests, candidates []string) {
	if strings.TrimSpace(mdText) == "" || !textMayContainLocalImage(mdText) {
		return nil, nil
	}
	doc := parser.New(parser.Default)
	doc.Set(mdText)

	for bi := 1; bi < doc.Len(); bi++ {
		b := doc.Block(bi)
		switch b.Kind {
		case parser.Paragraph:
			if segs, ok := markdownParagraphSegments(doc, bi); ok {
				for _, seg := range segs {
					for _, img := range seg.images {
						inlineDests = append(inlineDests, img.dest)
					}
				}
			}
			in := doc.Inlines(bi)
			for k := 0; k < len(in); k++ {
				n := &in[k]
				switch n.Kind {
				case parser.Link:
					if _, isImgLink := extractInlineImageItems(in, k, n.Next, "", "", false); !isImgLink {
						candidates = append(candidates, n.Dest)
					}
				case parser.Image:
					// Any image inside a Paragraph that wasn't extracted (e.g.
					// embedded inside a mixed text+image link) still qualifies
					// for the fallback gallery if not already rendered inline.
					candidates = append(candidates, n.Dest)
				case parser.Code:
					candidate := strings.TrimSpace(n.Text)
					if strings.Contains(candidate, "/") || strings.Contains(candidate, `\`) || strings.HasPrefix(strings.ToLower(candidate), "file://") {
						candidates = append(candidates, candidate)
					}
				case parser.Text:
					if strings.Contains(n.Text, "file://") {
						for _, raw := range reBareFileURL.FindAllString(n.Text, -1) {
							candidates = append(candidates, strings.TrimRight(raw, ".,;:"))
						}
					}
				}
			}
		case parser.Heading, parser.TableCell:
			in := doc.Inlines(bi)
			for k := 0; k < len(in); k++ {
				n := &in[k]
				switch n.Kind {
				case parser.Image, parser.Link:
					candidates = append(candidates, n.Dest)
				case parser.Code:
					candidate := strings.TrimSpace(n.Text)
					if strings.Contains(candidate, "/") || strings.Contains(candidate, `\`) || strings.HasPrefix(strings.ToLower(candidate), "file://") {
						candidates = append(candidates, candidate)
					}
				case parser.Text:
					if strings.Contains(n.Text, "file://") {
						for _, raw := range reBareFileURL.FindAllString(n.Text, -1) {
							candidates = append(candidates, strings.TrimRight(raw, ".,;:"))
						}
					}
				}
			}
		}
	}
	return inlineDests, candidates
}

func resolveLinkedLocalImages(inlineDests, candidates []string, worktreePath string) []string {
	if len(candidates) == 0 {
		return nil
	}
	var inlineRendered map[string]bool
	if len(inlineDests) > 0 {
		inlineRendered = make(map[string]bool, len(inlineDests))
		for _, dest := range inlineDests {
			if p := existingLocalImagePath(dest, worktreePath); p != "" {
				inlineRendered[p] = true
			}
		}
	}
	seen := make(map[string]bool, len(candidates))
	var out []string
	for _, raw := range candidates {
		if len(out) >= maxGalleryImages {
			break
		}
		p := existingLocalImagePath(raw, worktreePath)
		if p == "" || inlineRendered[p] || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// extractLinkedLocalImages finds unique existing local image files referenced
// in an assistant Markdown message (via [name](file:///...), bare file:// URLs,
// backtick paths, or `![alt](...)` inside non-paragraph containers like tables
// that mygo cannot render as inline bitmaps) that are NOT already rendered
// inline by renderMarkdownImageBlock.
func extractLinkedLocalImages(mdText, worktreePath string) []string {
	inlineDests, candidates := parseLinkedImageCandidates(mdText)
	return resolveLinkedLocalImages(inlineDests, candidates, worktreePath)
}

func (m *Message) linkedLocalImages(displayText, worktreePath string) []string {
	if m == nil || displayText == "" {
		return nil
	}
	if m.linkedImgCachedText != displayText {
		m.linkedImgInline, m.linkedImgCandidates = parseLinkedImageCandidates(displayText)
		m.linkedImgCachedText = displayText
	}
	return resolveLinkedLocalImages(m.linkedImgInline, m.linkedImgCandidates, worktreePath)
}

// loadMarkdownImage implements markdown.Options.LoadImage for MyCode: unlike
// markdown.FileImages (which rejects file:// URLs), this loader supports
// file:// URLs, ~/ and absolute/worktree-relative paths, data:image URIs, and
// remote http(s) images.
func (a *App) loadMarkdownImage(rawURL string) (ui.ImageSource, error) {
	s := cleanMarkdownDest(rawURL)
	if s == "" {
		return nil, os.ErrNotExist
	}
	if isRemoteOrDataImageURL(s) {
		data, err := a.readRemoteImage(s)
		if err != nil {
			return nil, err
		}
		return ui.DecodeImage(data)
	}

	var worktree string
	if th := a.activeThread(); th != nil {
		worktree = th.WorktreePath
	}
	localPath := resolveLocalFilePath(s, worktree)
	if localPath == "" {
		return nil, os.ErrNotExist
	}
	return decodeLocalImageFile(localPath)
}

func (a *App) readRemoteImage(s string) ([]byte, error) {
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "data:image/") {
		comma := strings.IndexByte(s, ',')
		if comma < 0 {
			return nil, fmt.Errorf("invalid data URI")
		}
		meta := strings.ToLower(s[:comma])
		payload := s[comma+1:]
		var data []byte
		var err error
		if strings.Contains(meta, ";base64") {
			data, err = base64.StdEncoding.DecodeString(payload)
		} else {
			unescaped, uerr := url.QueryUnescape(payload)
			if uerr != nil {
				return nil, uerr
			}
			data = []byte(unescaped)
		}
		if err != nil {
			return nil, err
		}
		return data, nil
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		client := a.remoteImageClient
		if client == nil {
			client = config.NewProxyHTTPClient(10*time.Second, a.ProxyMode, a.ProxyURL, a.NoProxy)
		}
		resp, err := client.Get(s)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("image HTTP %d", resp.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxRemoteImageBytes+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxRemoteImageBytes {
			return nil, fmt.Errorf("remote image exceeds size limit")
		}
		return data, nil
	}
	return nil, os.ErrNotExist
}

func (a *App) currentRenderThread() *Thread {
	if a.renderingThread != nil {
		return a.renderingThread
	}
	return a.activeThread()
}

func (a *App) currentRenderWorktreePath() string {
	if a.renderingWorktreePath != "" {
		return a.renderingWorktreePath
	}
	if th := a.activeThread(); th != nil {
		return th.WorktreePath
	}
	return ""
}

func statLocalImageFile(path string) (time.Time, int64, error) {
	st, err := os.Stat(path)
	if err != nil {
		return time.Time{}, 0, err
	}
	if st.IsDir() || st.Size() <= 0 || st.Size() > maxLocalImageBytes {
		return st.ModTime(), st.Size(), fmt.Errorf("invalid image file size: %d", st.Size())
	}
	return st.ModTime(), st.Size(), nil
}

func decodeLocalImageFile(path string) (ui.ImageSource, error) {
	result := readLocalImage(path, 0, time.Time{}, 0)
	return result.src, result.err
}

func (a *App) revealLocalFile(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	if a.revealFileFunc != nil {
		a.revealFileFunc(path)
		return
	}
	go func() {
		var cmd *exec.Cmd
		switch runtime.GOOS {
		case "darwin":
			cmd = exec.Command("open", "-R", path)
		case "windows":
			cmd = exec.Command("explorer", "/select,"+path)
			process.HideConsoleWindow(cmd)
		default:
			cmd = exec.Command("xdg-open", filepath.Dir(path))
		}
		_ = cmd.Start()
	}()
}

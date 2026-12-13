package mycodeui

import (
	"encoding/base64"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/process"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const (
	maxLocalImageBytes  = 20 << 20 // 20 MiB
	maxRemoteImageBytes = 15 << 20 // 15 MiB
	maxGalleryImages    = 8
	imageStatInterval   = time.Second
	avatarRetryInterval = time.Minute
)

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
		if _, err := os.Stat(cleaned); err != nil {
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
		if _, err := os.Stat(full); err == nil {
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
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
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
	st, err := os.Stat(p)
	if err != nil || st.IsDir() || st.Size() <= 0 || st.Size() > maxLocalImageBytes {
		return ""
	}
	return p
}

// extractLinkedLocalImages finds unique existing local image files referenced
// in an assistant Markdown message (via [name](file:///...), bare file:// URLs,
// backtick paths, or `![alt](...)` inside non-paragraph containers like tables
// that mygo cannot render as inline bitmaps) that are NOT already rendered
// inline by renderMarkdownImageBlock.
func extractLinkedLocalImages(mdText, worktreePath string) []string {
	if strings.TrimSpace(mdText) == "" {
		return nil
	}
	doc := parser.New(parser.Default)
	doc.Set(mdText)

	inlineRendered := make(map[string]bool)
	seen := make(map[string]bool)
	var out []string
	var candidates []string

	appendIfNew := func(raw string) {
		if len(out) >= maxGalleryImages {
			return
		}
		p := existingLocalImagePath(raw, worktreePath)
		if p == "" || inlineRendered[p] || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}

	for bi := 1; bi < doc.Len(); bi++ {
		b := doc.Block(bi)
		switch b.Kind {
		case parser.Paragraph:
			if segs, ok := markdownParagraphSegments(doc, bi); ok {
				for _, seg := range segs {
					for _, img := range seg.images {
						if p := existingLocalImagePath(img.dest, worktreePath); p != "" {
							inlineRendered[p] = true
						}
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
					for _, raw := range reBareFileURL.FindAllString(n.Text, -1) {
						candidates = append(candidates, strings.TrimRight(raw, ".,;:"))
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
					for _, raw := range reBareFileURL.FindAllString(n.Text, -1) {
						candidates = append(candidates, strings.TrimRight(raw, ".,;:"))
					}
				}
			}
		}
	}

	for _, raw := range candidates {
		appendIfNew(raw)
	}
	return out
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
			client = &http.Client{Timeout: 10 * time.Second}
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

type markdownImageItem struct {
	dest      string
	alt       string
	title     string
	linkDest  string
	linkTitle string
	pending   bool
}

type markdownParagraphSegment struct {
	markdown string
	images   []markdownImageItem
}

func isMarkdownLineBreakHTML(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	if !strings.HasPrefix(s, "<br") || !strings.HasSuffix(s, ">") {
		return false
	}
	inner := strings.TrimSpace(s[3 : len(s)-1])
	return inner == "" || inner == "/"
}

func isMarkdownSeparatorInline(n *parser.Inline) bool {
	switch n.Kind {
	case parser.SoftBreak, parser.LineBreak:
		return true
	case parser.Text:
		return strings.TrimSpace(n.Text) == ""
	case parser.HTML:
		return isMarkdownLineBreakHTML(n.Text)
	default:
		return false
	}
}

// extractInlineImageItems unwraps an inline range [from, to) when it consists
// solely of Image inlines (optionally wrapped in Link, Emphasis, Strong, or
// Strikethrough, separated only by whitespace/breaks).
func extractInlineImageItems(in []parser.Inline, from, to int, linkDest, linkTitle string, linkPending bool) ([]markdownImageItem, bool) {
	var items []markdownImageItem
	for k := from; k < to; k = in[k].Next {
		n := &in[k]
		switch {
		case n.Kind == parser.Image:
			items = append(items, markdownImageItem{
				dest:      n.Dest,
				alt:       parser.PlainText(in[k+1 : n.Next]),
				title:     n.Title,
				linkDest:  linkDest,
				linkTitle: linkTitle,
				pending:   linkPending || n.Pending,
			})
		case n.Kind == parser.Link:
			sub, ok := extractInlineImageItems(in, k+1, n.Next, n.Dest, n.Title, linkPending || n.Pending)
			if !ok {
				return nil, false
			}
			items = append(items, sub...)
		case n.Kind == parser.Emphasis || n.Kind == parser.Strong || n.Kind == parser.Strikethrough:
			sub, ok := extractInlineImageItems(in, k+1, n.Next, linkDest, linkTitle, linkPending)
			if !ok {
				return nil, false
			}
			items = append(items, sub...)
		case isMarkdownSeparatorInline(n):
		default:
			return nil, false
		}
	}
	return items, len(items) > 0
}

func paragraphLineRawEnd(src, line string, lineStart int) int {
	for pad := 0; pad <= 3 && pad <= len(line); pad++ {
		rawLen := len(line) - pad
		if lineStart+rawLen <= len(src) && src[lineStart:lineStart+rawLen] == line[pad:] {
			return lineStart + rawLen
		}
	}
	return min(lineStart+len(line), len(src))
}

func isAllSameOrSpace(s string, ch byte) bool {
	count := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ch:
			count++
		case ' ', '\t':
		default:
			return false
		}
	}
	return count >= 3
}

func isSetextUnderline(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return false
	}
	ch := trimmed[0]
	if ch != '=' && ch != '-' {
		return false
	}
	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return false
		}
	}
	return true
}

// escapeLeadingParagraphBlockSyntax keeps sliced paragraph text parsed as a
// plain paragraph when re-rendered in a nested markdown.View (e.g. text after
// an inline image starting with "- caption", "1. note", "> text", or "# foo").
func escapeLeadingParagraphBlockSyntax(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	first := lines[0]
	switch {
	case strings.HasPrefix(first, ">"):
		lines[0] = `\` + first
	case strings.HasPrefix(first, "#"):
		hashes := 0
		for hashes < len(first) && first[hashes] == '#' {
			hashes++
		}
		if hashes <= 6 && (hashes == len(first) || first[hashes] == ' ' || first[hashes] == '\t') {
			lines[0] = `\` + first
		}
	case strings.HasPrefix(first, "-"), strings.HasPrefix(first, "+"), strings.HasPrefix(first, "*"):
		if len(first) == 1 || first[1] == ' ' || first[1] == '\t' || isAllSameOrSpace(first, first[0]) {
			lines[0] = `\` + first
		}
	case isAllSameOrSpace(first, '_'):
		lines[0] = `\` + first
	case strings.HasPrefix(first, "~~~"):
		lines[0] = `\` + first
	case strings.HasPrefix(first, "```"):
		// Only escape a fence opener when it is not an inline code span closed on the same line.
		ticks := 0
		for ticks < len(first) && first[ticks] == '`' {
			ticks++
		}
		if !strings.Contains(first[ticks:], strings.Repeat("`", ticks)) {
			lines[0] = `\` + first
		}
	default:
		digits := 0
		for digits < len(first) && digits < 9 && first[digits] >= '0' && first[digits] <= '9' {
			digits++
		}
		if digits > 0 && digits < len(first) && (first[digits] == '.' || first[digits] == ')') &&
			(digits+1 == len(first) || first[digits+1] == ' ' || first[digits+1] == '\t') {
			lines[0] = first[:digits] + `\` + first[digits:]
		}
	}
	for idx := 1; idx < len(lines); idx++ {
		if isSetextUnderline(lines[idx]) {
			lines[idx] = `\` + lines[idx]
		}
	}
	return strings.Join(lines, "\n")
}

// extractParagraphMarkdownRange slices source bytes [segStart, segEnd) across
// the logical content lines of paragraph blockIdx (which already have outer
// blockquote ">" and list indentation stripped by the parser).
func extractParagraphMarkdownRange(d *parser.Document, blockIdx, segStart, segEnd int) string {
	if segStart >= segEnd {
		return ""
	}
	src := d.Source()
	lineCount := d.LineCount(blockIdx)
	var lines []string
	for l := 0; l < lineCount; l++ {
		line, lineStart := d.Line(blockIdx, l)
		rawEnd := paragraphLineRawEnd(src, line, lineStart)
		a := max(lineStart, segStart)
		b := min(rawEnd, segEnd)
		if a >= b {
			continue
		}
		// Trim leading horizontal whitespace on each logical line so continuation
		// lines from deeply indented list items never become indented code blocks.
		piece := strings.TrimLeft(src[a:b], " \t")
		if piece == "" {
			continue
		}
		lines = append(lines, piece)
	}
	if len(lines) == 0 {
		return ""
	}
	// Preserve trailing two-space hard breaks on internal lines, but strip
	// stray trailing spaces on the final line of the segment.
	lines[len(lines)-1] = strings.TrimRight(lines[len(lines)-1], " \t")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return ""
	}
	return escapeLeadingParagraphBlockSyntax(lines)
}

// markdownParagraphSegments splits a Paragraph block into alternating text
// segments and image runs when it contains at least one inline image (including
// linked images like [![alt](img.png)](url)). Returns (_, false) when the
// paragraph contains no renderable images.
func markdownParagraphSegments(d *parser.Document, blockIdx int) ([]markdownParagraphSegment, bool) {
	in := d.Inlines(blockIdx)
	if len(in) == 0 {
		return nil, false
	}
	var (
		segs      []markdownParagraphSegment
		curImages []markdownImageItem
		hasText   bool
		textStart int
		textEnd   int
		hasImage  bool
	)
	flushText := func() {
		if !hasText {
			return
		}
		if md := extractParagraphMarkdownRange(d, blockIdx, textStart, textEnd); md != "" {
			segs = append(segs, markdownParagraphSegment{markdown: md})
		}
		hasText = false
	}
	flushImages := func() {
		if len(curImages) == 0 {
			return
		}
		segs = append(segs, markdownParagraphSegment{images: curImages})
		curImages = nil
	}

	for k := 0; k < len(in); k = in[k].Next {
		n := &in[k]
		if items, ok := extractInlineImageItems(in, k, n.Next, "", "", false); ok {
			flushText()
			curImages = append(curImages, items...)
			hasImage = true
			continue
		}
		if isMarkdownSeparatorInline(n) {
			continue
		}
		flushImages()
		if !hasText {
			textStart = n.Start
			hasText = true
		}
		textEnd = n.End
	}
	flushText()
	flushImages()
	if !hasImage {
		return nil, false
	}
	return segs, true
}

func (a *App) nestedParagraphMarkdownOptions(pane *ChatPane, th *Thread, base *markdown.Options, inQuote bool) *markdown.Options {
	if base == nil {
		base = &a.MarkdownOpts
	}
	opts := a.markdownLinkOptions(base, pane, th)
	opts.Block = nil
	opts.ShareSelection = true
	if inQuote && opts.Theme != nil {
		thCopy := *opts.Theme
		thCopy.Text = thCopy.QuoteText
		opts.Theme = &thCopy
	}
	return opts
}

// renderMarkdownImageBlock implements markdown.Options.Block for paragraphs
// containing images (both image-only paragraphs and mixed text/link + image
// paragraphs such as numbered list items without blank lines). mygo/ui/markdown
// only renders images for image-only paragraphs (falling back to muted "[alt]"
// text for mixed paragraphs) and caches LoadImage forever by raw URL string.
// Rendering paragraph images through MyCode's mtime/size-validated imageCache
// resolves relative paths against the message's own worktree, keeps mixed-list
// images visible inline, and opens MyCode's Lightbox on click.
func (a *App) renderMarkdownImageBlock(d *parser.Document, i int) bool {
	if d.Block(i).Kind != parser.Paragraph {
		return false
	}
	segs, hasImages := markdownParagraphSegments(d, i)
	if !hasImages {
		return false
	}

	// Keep the message's pane/thread/options, reading WorktreePath on each
	// refresh because repository discovery can repair a restored worktree after
	// the first frame.
	pane := a.renderingPane
	thread := a.currentRenderThread()
	baseOpts := a.renderingMDOpts
	if baseOpts == nil {
		baseOpts = &a.MarkdownOpts
	}

	phBg := style.RGBA(0, 0, 0, 0.06)
	phFg := style.RGBA(128, 128, 128, 1)
	if baseOpts.Theme != nil {
		phBg = baseOpts.Theme.CodeBackground
		phFg = baseOpts.Theme.Muted
	}

	// Fast path: image-only paragraph (no sibling text/links).
	if len(segs) == 1 && len(segs[0].images) > 0 {
		a.renderMarkdownImageRow(
			fmt.Sprintf("md-img-row-%d", i),
			fmt.Sprintf("md-img-%d", i),
			pane, thread, phBg, phFg, segs[0].images,
		)
		return true
	}

	inQuote := false
	for p := d.Block(i).Parent; p > 0; p = d.Block(p).Parent {
		if d.Block(p).Kind == parser.Quote && d.Block(p).Alert == parser.NoAlert {
			inQuote = true
			break
		}
	}

	ui.Column().Key(fmt.Sprintf("md-mixed-%d", i)).
		Style(style.Gap(6), style.AlignSelf(style.Stretch)).
		Children(func() {
			for segIdx, seg := range segs {
				if seg.markdown != "" {
					nestedOpts := a.nestedParagraphMarkdownOptions(pane, thread, baseOpts, inQuote)
					markdown.View(seg.markdown, nestedOpts).
						Key(fmt.Sprintf("md-mixed-txt-%d-%d", i, segIdx)).
						Style(style.FontWeight(components.WeightRegular))
					continue
				}
				if len(seg.images) > 0 {
					a.renderMarkdownImageRow(
						fmt.Sprintf("md-img-row-%d-%d", i, segIdx),
						fmt.Sprintf("md-img-%d-%d", i, segIdx),
						pane, thread, phBg, phFg, seg.images,
					)
				}
			}
		})
	return true
}

func (a *App) renderMarkdownImageRow(rowKey, itemKeyPrefix string, pane *ChatPane, thread *Thread, phBg, phFg style.Color, items []markdownImageItem) {
	row := ui.Row().Key(rowKey).Style(style.Wrap(true), style.Gap(6.5), style.AlignSelf(style.Stretch))
	row.Children(func() {
		ui.Dynamic(func() {
			_ = a.sig.chatRev.Get()
			var worktree string
			if thread != nil {
				worktree = thread.WorktreePath
			}
			for k, item := range items {
				localPath := resolveLocalFilePath(item.dest, worktree)
				cleanedDest := cleanMarkdownDest(item.dest)
				lightboxTarget := localPath
				if lightboxTarget == "" {
					lightboxTarget = cleanedDest
				}

				var (
					src        ui.ImageSource
					natW, natH float32
				)
				if !item.pending {
					var entry *cachedImage
					if localPath != "" {
						entry = a.loadCachedImage(localPath)
					} else if cleanedDest != "" {
						entry = a.loadCachedRemoteImage(cleanedDest)
					}
					if entry != nil {
						entry.mu.Lock()
						src, natW, natH = entry.src, entry.w, entry.h
						entry.mu.Unlock()
					}
				}

				if src == nil || item.pending {
					label := item.alt
					if label == "" {
						if localPath != "" {
							label = filepath.Base(localPath)
						} else {
							label = "Image"
						}
					}
					ph := ui.Row().Key(fmt.Sprintf("%s-ph-%d", itemKeyPrefix, k)).
						Style(style.Padding(6.5, 10), style.Radius(4), style.Background(phBg)).
						Role(ui.RoleImage).
						Label(item.alt)
					ph.Children(func() {
						ui.Text(label).Style(style.TextColor(phFg), style.FontSize(12))
					})
					continue
				}

				imgSrc := src
				linkDest := cleanMarkdownDest(item.linkDest)
				clickable := linkDest != "" || lightboxTarget != ""
				imgAttrs := []style.Attr{style.Radius(4), style.MaxWidth(style.Percent(100))}
				if natW > 0 && natH > 0 {
					// Override ui.Image's natural height so it follows the clamped width.
					imgAttrs = append(imgAttrs, style.Width(natW), style.Height(style.Auto), style.AspectRatio(natW/natH))
				}
				if clickable {
					imgAttrs = append(imgAttrs, style.Cursor(style.CursorPointer))
				}
				img := ui.Image(func() ui.ImageSource { return imgSrc }).Key(fmt.Sprintf("%s-%d", itemKeyPrefix, k)).
					Label(item.alt).
					Style(imgAttrs...)
				tip := item.title
				if tip == "" {
					tip = item.linkTitle
				}
				if tip != "" {
					img.Tooltip(tip)
				}
				if linkDest != "" {
					dest := linkDest
					img.OnClick(func() {
						a.openMarkdownLinkFrom(pane, thread, dest)
					})
				} else if lightboxTarget != "" {
					target := lightboxTarget
					img.OnClick(func() {
						a.openImageLightboxWithList(collectThreadImages(thread), target)
						a.markOverlays()
					})
				}
			}
		})
	})
}

// fitImageSize scales (natW, natH) to fit within (maxW, maxH) preserving aspect
// ratio without enlarging images smaller than the bounding box.
func fitImageSize(natW, natH, maxW, maxH float32) (float32, float32) {
	if natW <= 0 || natH <= 0 {
		return maxW, maxH
	}
	w, h := natW, natH
	if w > maxW {
		scale := maxW / w
		w *= scale
		h *= scale
	}
	if h > maxH {
		scale := maxH / h
		w *= scale
		h *= scale
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return w, h
}

func (a *App) renderToolImages(pal components.Palette, paths []string) {
	for index, path := range paths {
		entry := a.loadCachedImage(path)
		entry.mu.Lock()
		src, w, h, done := entry.src, entry.w, entry.h, entry.done
		entry.mu.Unlock()
		label := a.t("pi.tool.image")
		if src == nil {
			if done {
				ui.Text(a.t("pi.tool.imageUnavailable")).Key(fmt.Sprintf("tool-image-%d", index)).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
			}
			continue
		}
		w, h = fitImageSize(w, h, 200, 140)
		ui.ButtonBase().Key(fmt.Sprintf("tool-image-%d", index)).Label(label).
			Style(style.AlignSelf(style.Start), style.Cursor(style.CursorPointer), style.Radius(6), style.Overflow(style.Clip)).
			OnClick(func() { a.openImageLightboxWithList(paths, path); a.markOverlays() }).Children(func() {
			ui.Image(func() ui.ImageSource { return src }).Style(style.Width(w), style.Height(h), style.MaxWidth(style.Percent(100)))
		})
	}
}

func (a *App) renderMessageImageGallery(pal components.Palette, t *Thread, m *Message, displayText string) {
	if t == nil || m == nil || displayText == "" {
		return
	}
	paths := extractLinkedLocalImages(displayText, t.WorktreePath)
	if len(paths) == 0 {
		return
	}
	ui.Row().Key("msg-imgs-"+m.ID).Style(style.Width(style.Fill), style.Wrap(true), style.Gap(10), style.Align(style.Start)).Children(func() {
		for idx, p := range paths {
			imgPath := p
			entry := a.loadCachedImage(imgPath)
			entry.mu.Lock()
			src, natW, natH, done := entry.src, entry.w, entry.h, entry.done
			entry.mu.Unlock()

			baseName := filepath.Base(imgPath)
			card := ui.Column().Key(fmt.Sprintf("msg-img-%s-%d", m.ID, idx)).
				Style(style.Radius(12), style.Background(pal.Surface), style.BorderWidth(1), style.BorderColor(pal.BorderSubtle), style.Overflow(style.Clip), style.MaxWidth(360))

			card.Children(func() {
				if src != nil {
					imgSrc := src
					dispW, dispH := fitImageSize(natW, natH, 340, 380)
					previewBtn := ui.ButtonBase().Key(fmt.Sprintf("msg-img-open-%s-%d", m.ID, idx)).
						Label(baseName).
						Style(style.Cursor(style.CursorPointer), style.Background(pal.SurfaceMuted)).
						OnClick(func() {
							a.openImageLightbox(imgPath)
							a.markOverlays()
						})

					previewBtn.Children(func() {
						ui.Image(func() ui.ImageSource { return imgSrc }).Style(style.Width(dispW), style.Height(dispH))
					})
				} else if !done {
					ui.Box().Style(style.Width(220), style.Height(140), style.Background(pal.SurfaceMuted), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
						ui.Text(baseName).Style(style.FontSize(11.5), style.TextColor(pal.TextMuted))
					})
				}

				// Compact caption bar with filename, dimensions, and external open button.
				ui.Row().Key(fmt.Sprintf("msg-img-bar-%s-%d", m.ID, idx)).
					Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(8), style.Align(style.Center), style.Justify(style.SpaceBetween), style.BorderColor(pal.BorderSubtle), style.BorderWidth(1, 0, 0, 0)).
					Children(func() {
						labelBtn := ui.ButtonBase().Key(fmt.Sprintf("msg-img-cap-%s-%d", m.ID, idx)).
							Label(baseName).
							Style(style.Grow(1), style.MinWidth(0), style.Cursor(style.CursorPointer)).
							OnClick(func() {
								a.openImageLightbox(imgPath)
								a.markOverlays()
							})
						labelBtn.Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.Text(truncateRunes(baseName, 30)).
									Style(style.FontSize(11.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
								if natW > 0 && natH > 0 {
									ui.Textf("%.0f×%.0f", natW, natH).
										Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(10.5), style.TextColor(pal.TextMuted), style.SingleLine(true))
								}
							})
						})

						extBtn := ui.ButtonBase().Key(fmt.Sprintf("msg-img-ext-%s-%d", m.ID, idx)).
							Label("Open "+baseName).
							Style(
								style.Width(22),
								style.Height(22),
								style.Radius(6),
								style.Align(style.Center),
								style.Justify(style.Center),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Background(pal.SurfaceHover)),
								components.HoverTransition,
							).
							OnClick(func() {
								a.openExternalURL(imgPath)
							})
						extBtn.Children(func() {
							ui.Icon(icons.external).Style(style.FontSize(12), style.TextColor(pal.TextMuted))
						})
					})
			})
		}
	})
}

const (
	lightboxMinZoom float32 = 0.25
	lightboxMaxZoom float32 = 4.0
)

func normalizeLightboxTarget(target string) string {
	s := strings.TrimSpace(target)
	if s == "" {
		return ""
	}
	if isRemoteOrDataImageURL(s) {
		return s
	}
	return filepath.Clean(expandHome(s))
}

// collectThreadImages gathers all viewable images in chronological order across
// a conversation (user image attachments, inline Markdown images, and linked
// local image previews), deduplicated by canonical target so Left/Right
// navigation steps cleanly through distinct images.
func collectThreadImages(t *Thread) []string {
	if t == nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	appendUnique := func(raw string) {
		target := normalizeLightboxTarget(raw)
		if target == "" || seen[target] {
			return
		}
		seen[target] = true
		out = append(out, target)
	}

	for _, m := range t.Messages {
		if m == nil {
			continue
		}
		if m.IsUser {
			for _, att := range m.Attachments {
				if att.IsImage && strings.TrimSpace(att.Path) != "" {
					appendUnique(att.Path)
				}
			}
			continue
		}
		if m.Tools != nil {
			for _, it := range m.Tools.Items {
				if it == nil || it.Kind == "reasoning" || it.Kind == "status" {
					continue
				}
				sem := resolveToolSemantic(it)
				switch sem.Action {
				case agent.ToolActionRead, agent.ToolActionEdit, agent.ToolActionWrite:
					raw := agent.RecoverTruncatedPath(sem.Target, it.Detail)
					rel := agent.RelativizeToolTarget(raw, expandHome(t.WorktreePath), userHomeDir())
					if ref, ok := parseToolFileRef(rel); ok && isSupportedImageExt(ref.Name) {
						abs := resolveToolFilePath(t.WorktreePath, &ref)
						if st, err := os.Stat(abs); err == nil && !st.IsDir() && st.Size() > 0 && st.Size() <= maxLocalImageBytes {
							appendUnique(abs)
						}
					}
				}
			}
		}
		displayText := displayMessageText(t, m)
		if strings.TrimSpace(displayText) == "" {
			continue
		}
		doc := parser.New(parser.Default)
		doc.Set(displayText)
		for bi := 1; bi < doc.Len(); bi++ {
			b := doc.Block(bi)
			if b.Kind != parser.Paragraph && b.Kind != parser.Heading && b.Kind != parser.TableCell {
				continue
			}
			for _, in := range doc.Inlines(bi) {
				if in.Kind != parser.Image {
					continue
				}
				cleaned := cleanMarkdownDest(in.Dest)
				if isRemoteOrDataImageURL(cleaned) {
					appendUnique(cleaned)
					continue
				}
				if p := existingLocalImagePath(in.Dest, t.WorktreePath); p != "" {
					appendUnique(p)
				}
			}
		}
		for _, linked := range extractLinkedLocalImages(displayText, t.WorktreePath) {
			appendUnique(linked)
		}
	}
	return out
}

func (a *App) openImageLightbox(target string) {
	a.openImageLightboxWithList(collectThreadImages(a.currentRenderThread()), target)
}

func (a *App) openImageLightboxWithList(rawList []string, target string) {
	normTarget := normalizeLightboxTarget(target)
	if normTarget == "" {
		return
	}
	seen := make(map[string]bool, len(rawList)+1)
	imgs := make([]string, 0, len(rawList)+1)
	idx := -1
	for _, item := range rawList {
		norm := normalizeLightboxTarget(item)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		if norm == normTarget {
			idx = len(imgs)
		}
		imgs = append(imgs, norm)
	}
	if idx < 0 {
		idx = len(imgs)
		imgs = append(imgs, normTarget)
	}
	a.LightboxImages = imgs
	a.LightboxIndex = idx
	a.lightboxImage = nil
	a.LightboxImagePath = imgs[idx]
	a.LightboxZoom = 0
}

func (a *App) stepLightboxImage(delta int) {
	if len(a.LightboxImages) <= 1 || delta == 0 {
		return
	}
	next := a.LightboxIndex + delta
	if next < 0 {
		next = 0
	}
	if next >= len(a.LightboxImages) {
		next = len(a.LightboxImages) - 1
	}
	if next == a.LightboxIndex {
		return
	}
	a.LightboxIndex = next
	a.lightboxImage = nil
	a.LightboxImagePath = a.LightboxImages[next]
	a.LightboxZoom = 0
}

func (a *App) closeImageLightbox() {
	a.lightboxImage = nil
	a.LightboxImagePath = ""
	a.LightboxImages = nil
	a.LightboxIndex = 0
	a.LightboxZoom = 0
}

func isRemoteOrDataImageURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "data:")
}

func lightboxDisplayTitle(target string) string {
	lower := strings.ToLower(strings.TrimSpace(target))
	if strings.HasPrefix(lower, "data:") {
		if strings.HasPrefix(lower, "data:image/svg+xml") {
			return "diagram.svg"
		}
		return "image"
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if u, err := url.Parse(target); err == nil {
			if base := filepath.Base(u.Path); base != "" && base != "/" && base != "." {
				return base
			}
			if u.Host != "" {
				return u.Host
			}
		}
		return target
	}
	return filepath.Base(target)
}

func stepLightboxZoom(current float32, dir int) float32 {
	steps := []float32{0.25, 0.5, 0.75, 1.0, 1.25, 1.5, 2.0, 2.5, 3.0, 4.0}
	if dir > 0 {
		for _, s := range steps {
			if s > current+0.01 {
				return s
			}
		}
		return lightboxMaxZoom
	}
	for i := len(steps) - 1; i >= 0; i-- {
		if steps[i] < current-0.01 {
			return steps[i]
		}
	}
	return lightboxMinZoom
}

func wheelZoomFactor(dy, sensitivity float32) float32 {
	f := float32(math.Exp(float64(-dy * sensitivity)))
	if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) || f <= 0 {
		return 1
	}
	if f < 0.5 {
		return 0.5
	}
	if f > 2.0 {
		return 2.0
	}
	return f
}

func (a *App) applyLightboxZoomFactor(fitScale, factor float32) {
	if math.IsNaN(float64(factor)) || math.IsInf(float64(factor), 0) || factor <= 0 || factor == 1 {
		return
	}
	// Read live LightboxZoom instead of a frame-captured scalar so multiple rapid
	// 120Hz trackpad pinch events delivered before the next frame compound cleanly.
	cur := a.LightboxZoom
	if cur <= 0 {
		cur = fitScale
	}
	next := cur * factor
	if next < lightboxMinZoom {
		next = lightboxMinZoom
	}
	if next > lightboxMaxZoom {
		next = lightboxMaxZoom
	}
	a.LightboxZoom = next
}

func (a *App) renderImageLightbox(pal components.Palette) {
	ui.DialogBase(a.sig.lightboxOpen, func(backdrop, panel ui.Element) {
		var curFitScale float32 = 1
		var curEffectiveScale float32 = 1
		var hasImage bool
		zoomIn := func() {
			if !hasImage {
				return
			}
			a.LightboxZoom = stepLightboxZoom(curEffectiveScale, +1)
			a.markOverlays()
		}
		backdrop.
			// Register Lightbox keyboard controls as OverlayShortcuts on the modal
			// backdrop so DialogBase's modal focus trap delivers arrow and zoom keys.
			OverlayShortcut(0, ui.KeyLeft, func() {
				if len(a.LightboxImages) > 1 {
					a.stepLightboxImage(-1)
					a.markOverlays()
				}
			}).
			OverlayShortcut(0, ui.KeyRight, func() {
				if len(a.LightboxImages) > 1 {
					a.stepLightboxImage(+1)
					a.markOverlays()
				}
			}).
			OverlayShortcut(0, ui.KeyEqual, zoomIn).
			OverlayShortcut(ui.Shift, ui.KeyEqual, zoomIn).
			OverlayShortcut(0, ui.KeyMinus, func() {
				if !hasImage {
					return
				}
				a.LightboxZoom = stepLightboxZoom(curEffectiveScale, -1)
				a.markOverlays()
			}).
			OverlayShortcut(0, ui.Key0, func() {
				if !hasImage {
					return
				}
				a.LightboxZoom = 0
				a.markOverlays()
			}).
			Style(
				style.Background(style.RGBA(0, 0, 0, 0.72)),
				style.Align(style.Center),
				style.Justify(style.Center),
				components.ModalBackdropTransition,
			).OnPinch(func(p ui.Pinch) {
			if !hasImage {
				return
			}
			a.applyLightboxZoomFactor(curFitScale, p.Scale)
			a.markOverlays()
		}).OnScroll(func(ev ui.ScrollEvent) bool {
			if !hasImage {
				return false
			}
			// Handle mouse scroll wheel zoom and Cmd/Ctrl + trackpad scroll zoom.
			// Plain two-finger trackpad scroll returns false so ScrollBoth pans
			// smoothly when the image is zoomed larger than the viewport.
			switch {
			case !ev.Precise:
				if ev.DY != 0 {
					a.applyLightboxZoomFactor(curFitScale, wheelZoomFactor(ev.DY, 0.004))
					a.markOverlays()
				}
				return true
			case ev.Precise && ev.Mods&(ui.Cmd|ui.Ctrl) != 0:
				if !ev.Momentum && ev.DY != 0 {
					a.applyLightboxZoomFactor(curFitScale, wheelZoomFactor(ev.DY, 0.006))
					a.markOverlays()
				}
				return true
			default:
				return false
			}
		})
		panel.Style(
			style.Radius(14),
			style.Background(pal.Surface),
			style.BorderWidth(1),
			style.BorderColor(pal.Border),
			style.Shadow(style.BoxShadow{Y: 18, Blur: 48, Color: style.RGBA(0, 0, 0, 0.45)}),
			style.Overflow(style.Clip),
			components.ModalPanelTransition,
		).Children(func() {
			ui.Dynamic(func() {
				a.sig.overlayRev.Get()
				imgTarget := a.LightboxImagePath
				if imgTarget == "" {
					hasImage = false
					return
				}
				winBounds := a.currentWinBounds()
				isRemoteOrData := isRemoteOrDataImageURL(imgTarget)
				isDataURI := strings.HasPrefix(strings.ToLower(strings.TrimSpace(imgTarget)), "data:")
				baseName := lightboxDisplayTitle(imgTarget)

				entry := a.loadLightboxImage(imgTarget, isRemoteOrData)
				entry.mu.Lock()
				src, natW, natH := entry.src, entry.w, entry.h
				entry.mu.Unlock()

				maxW := float32(840)
				maxH := float32(620)
				if winBounds.W > 240 {
					maxW = winBounds.W * 0.88
				}
				if winBounds.H > 240 {
					maxH = winBounds.H*0.86 - 56
				}
				if maxW < 280 {
					maxW = 280
				}
				if maxH < 220 {
					maxH = 220
				}

				fitW, fitH := fitImageSize(natW, natH, maxW, maxH)
				fitScale := float32(1)
				if natW > 0 {
					fitScale = fitW / natW
				}
				effectiveScale := fitScale
				if a.LightboxZoom > 0 {
					effectiveScale = a.LightboxZoom
				}
				dispW, dispH := fitW, fitH
				if natW > 0 && natH > 0 {
					dispW = max(1, natW*effectiveScale)
					dispH = max(1, natH*effectiveScale)
				}
				toggleZoom := func() {
					if a.LightboxZoom > 0 {
						a.LightboxZoom = 0
					} else if fitScale < 0.99 {
						a.LightboxZoom = 1.0
					} else {
						a.LightboxZoom = 2.0
					}
					a.markOverlays()
				}

				curFitScale = fitScale
				curEffectiveScale = effectiveScale
				hasImage = src != nil

				ui.Column().Key("img-lightbox-card").Children(func() {
					// Header toolbar: filename + dimensions + Prev/Next + Zoom + Reveal / Open / Close.
					ui.Row().Key("img-lightbox-head").Style(
						style.Width(style.Fill),
						style.Padding(10, 14),
						style.Gap(10),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Background(pal.Surface),
						style.BorderColor(pal.BorderSubtle),
						style.BorderWidth(0, 0, 1, 0),
					).Children(func() {
						ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
							ui.Text(baseName).Style(style.FontSize(12.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
							if natW > 0 && natH > 0 {
								ui.Textf("%.0f×%.0f", natW, natH).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
							}
						})
						ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
							if len(a.LightboxImages) > 1 {
								hasPrev := a.LightboxIndex > 0
								prevAttrs := []style.Attr{
									style.Width(24),
									style.Height(24),
									style.Radius(7),
									style.Align(style.Center),
									style.Justify(style.Center),
									components.HoverTransition,
								}
								if hasPrev {
									prevAttrs = append(prevAttrs, style.Cursor(style.CursorPointer), style.Hover(style.Background(pal.SurfaceHover)))
								} else {
									prevAttrs = append(prevAttrs, style.Opacity(0.32))
								}
								prevBtn := ui.ButtonBase().Key("img-lightbox-prev").Label("‹").Style(prevAttrs...).OnClick(func() {
									if hasPrev {
										a.stepLightboxImage(-1)
										a.markOverlays()
									}
								})
								prevBtn.Children(func() {
									ui.Icon(icons.chevronL).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
								})

								ui.Textf("%d / %d", a.LightboxIndex+1, len(a.LightboxImages)).Style(
									style.Font(pal.EffectiveMonoFont()),
									style.FontSize(11),
									style.TextColor(pal.TextMuted),
									style.Padding(0, 4),
									style.SingleLine(true),
								)

								hasNext := a.LightboxIndex < len(a.LightboxImages)-1
								nextAttrs := []style.Attr{
									style.Width(24),
									style.Height(24),
									style.Radius(7),
									style.Align(style.Center),
									style.Justify(style.Center),
									components.HoverTransition,
								}
								if hasNext {
									nextAttrs = append(nextAttrs, style.Cursor(style.CursorPointer), style.Hover(style.Background(pal.SurfaceHover)))
								} else {
									nextAttrs = append(nextAttrs, style.Opacity(0.32))
								}
								nextBtn := ui.ButtonBase().Key("img-lightbox-next").Label("›").Style(nextAttrs...).OnClick(func() {
									if hasNext {
										a.stepLightboxImage(+1)
										a.markOverlays()
									}
								})
								nextBtn.Children(func() {
									ui.Icon(icons.chevronR).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
								})

								ui.Box().Style(style.Width(1), style.Height(14), style.Margin(0, 4), style.Background(pal.BorderSubtle))
							}

							if src != nil {
								zoomOutBtn := ui.ButtonBase().Key("img-lightbox-zoom-out").Label("−").Style(
									style.Width(24),
									style.Height(24),
									style.Radius(7),
									style.Align(style.Center),
									style.Justify(style.Center),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover)),
									components.HoverTransition,
								).OnClick(func() {
									a.LightboxZoom = stepLightboxZoom(effectiveScale, -1)
									a.markOverlays()
								})
								zoomOutBtn.Children(func() {
									ui.Text("−").Style(style.FontSize(13), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextSecondary), style.SingleLine(true))
								})

								pctLabel := fmt.Sprintf("%.0f%%", effectiveScale*100)
								zoomResetBtn := ui.ButtonBase().Key("img-lightbox-zoom-reset").Label(pctLabel).Style(
									style.Padding(3, 7),
									style.Radius(7),
									style.Align(style.Center),
									style.Justify(style.Center),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover)),
									components.HoverTransition,
								).OnClick(toggleZoom)
								zoomResetBtn.Children(func() {
									ui.Text(pctLabel).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextSecondary), style.SingleLine(true))
								})

								zoomInBtn := ui.ButtonBase().Key("img-lightbox-zoom-in").Label("+").Style(
									style.Width(24),
									style.Height(24),
									style.Radius(7),
									style.Align(style.Center),
									style.Justify(style.Center),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover)),
									components.HoverTransition,
								).OnClick(func() {
									a.LightboxZoom = stepLightboxZoom(effectiveScale, +1)
									a.markOverlays()
								})
								zoomInBtn.Children(func() {
									ui.Text("+").Style(style.FontSize(13), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextSecondary), style.SingleLine(true))
								})

								ui.Box().Style(style.Width(1), style.Height(14), style.Margin(0, 4), style.Background(pal.BorderSubtle))
							}

							if !isRemoteOrData {
								revealBtn := ui.ButtonBase().Key("img-lightbox-reveal").Label("Reveal "+baseName).Style(
									style.Padding(4, 8),
									style.Radius(7),
									style.Gap(5),
									style.Align(style.Center),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover)),
									components.HoverTransition,
								).OnClick(func() {
									a.revealLocalFile(imgTarget)
								})
								revealBtn.Children(func() {
									ui.Icon(icons.folder).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
								})
							}

							if !isDataURI {
								openBtn := ui.ButtonBase().Key("img-lightbox-open").Label("Open "+baseName).Style(
									style.Padding(4, 8),
									style.Radius(7),
									style.Gap(5),
									style.Align(style.Center),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover)),
									components.HoverTransition,
								).OnClick(func() {
									a.openExternalURL(imgTarget)
								})
								openBtn.Children(func() {
									ui.Icon(icons.external).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
								})
							}

							closeBtn := ui.ButtonBase().Key("img-lightbox-close").Label(a.t("menu.close")).Style(
								style.Width(26),
								style.Height(26),
								style.Radius(7),
								style.Align(style.Center),
								style.Justify(style.Center),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Background(pal.SurfaceHover)),
								components.HoverTransition,
							).OnClick(func() {
								a.closeImageLightbox()
								a.markOverlays()
							})
							closeBtn.Children(func() {
								ui.Icon(icons.closeX).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
							})
						})
					})

					// Image viewport: click image to toggle Fit vs 100% (or 200%), with
					// 2D scrolling when zoomed larger than the available viewport.
					if src != nil {
						imgSrc := src
						renderImg := func() {
							ui.Image(func() ui.ImageSource { return imgSrc }).Key("img-lightbox-img").
								Label(baseName).
								Style(style.Width(dispW), style.Height(dispH), style.Radius(8), style.Cursor(style.CursorPointer)).
								OnClick(toggleZoom)
						}
						if dispW > maxW+1 || dispH > maxH+1 {
							ui.ScrollView().Key("img-lightbox-scroll").Style(
								style.Overflow(style.ScrollBoth),
								style.Width(maxW),
								style.Height(maxH),
								style.Background(pal.SurfaceMuted),
								style.Padding(14),
							).Children(renderImg)
						} else {
							ui.Box().Key("img-lightbox-body").Style(
								style.Padding(14),
								style.Background(pal.SurfaceMuted),
								style.Align(style.Center),
								style.Justify(style.Center),
							).Children(renderImg)
						}
					} else {
						ui.Box().Key("img-lightbox-loading").Style(
							style.Width(320),
							style.Height(200),
							style.Background(pal.SurfaceMuted),
							style.Align(style.Center),
							style.Justify(style.Center),
						).Children(func() {
							ui.Text(baseName).Style(style.FontSize(12), style.TextColor(pal.TextMuted))
						})
					}
				})
			})
		})
	})
}

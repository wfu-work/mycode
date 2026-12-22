package mycodeui

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"mycode/internal/components"
	"mycode/internal/htmlpreview"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const longWebURLThreshold = 52

var (
	reDigitsOnly       = regexp.MustCompile(`^[1-9][0-9]*$`)
	reGitHubHexSHA     = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)
	reGitHubLineFrag   = regexp.MustCompile(`^L[1-9][0-9]*(?:-L?[1-9][0-9]*)?$`)
	reUserInlineURL    = regexp.MustCompile(`(?i)\b(?:https?|file)://[^\s<>"]+`)
	reBareFileURLInTxt = regexp.MustCompile(`(?i)file://[^\s<>"]+`)
)

// githubReservedTopRoutes lists top-level GitHub paths that are platform pages
// rather than repository owners, so URLs like github.com/settings/tokens are
// never misrepresented as owner/repo shorthand.
var githubReservedTopRoutes = map[string]struct{}{
	"about":            {},
	"advisories":       {},
	"apps":             {},
	"codespaces":       {},
	"collections":      {},
	"contact":          {},
	"copilot":          {},
	"customer-stories": {},
	"enterprise":       {},
	"events":           {},
	"explore":          {},
	"features":         {},
	"issues":           {},
	"join":             {},
	"login":            {},
	"marketplace":      {},
	"new":              {},
	"notifications":    {},
	"orgs":             {},
	"pricing":          {},
	"pulls":            {},
	"readme":           {},
	"search":           {},
	"security":         {},
	"sessions":         {},
	"settings":         {},
	"site":             {},
	"sponsors":         {},
	"team":             {},
	"topics":           {},
	"users":            {},
}

var gitlabReservedTopRoutes = map[string]struct{}{
	"-":         {},
	"admin":     {},
	"api":       {},
	"dashboard": {},
	"explore":   {},
	"groups":    {},
	"help":      {},
	"oauth":     {},
	"profile":   {},
	"projects":  {},
	"search":    {},
	"snippets":  {},
	"users":     {},
}

func parseWebHostURL(rawURL string, hosts ...string) (*url.URL, bool) {
	s := cleanMarkdownDest(rawURL)
	if s == "" {
		return nil, false
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, false
	}
	host := strings.ToLower(u.Hostname())
	host = strings.TrimPrefix(host, "www.")
	if len(hosts) == 0 {
		return u, host != ""
	}
	for _, want := range hosts {
		if host == want {
			return u, true
		}
	}
	return nil, false
}

func isGitHubURL(rawURL string) bool {
	_, ok := parseWebHostURL(rawURL, "github.com")
	return ok
}

func isGitLabURL(rawURL string) bool {
	_, ok := parseWebHostURL(rawURL, "gitlab.com")
	return ok
}

// abbreviateGitHubURL formats common GitHub resource URLs (PRs, issues,
// discussions, commits, releases, compares, actions runs, blobs/trees, and
// repository roots) into compact shorthand while leaving unknown or platform
// pages unshortened.
func abbreviateGitHubURL(rawURL string) (string, bool) {
	u, ok := parseWebHostURL(rawURL, "github.com")
	if !ok {
		return "", false
	}
	trimmed := strings.Trim(u.Path, "/")
	if trimmed == "" {
		return "", false
	}
	segs := strings.Split(trimmed, "/")
	if len(segs) < 2 || segs[0] == "" || segs[1] == "" {
		return "", false
	}
	owner, repo := segs[0], segs[1]
	if _, reserved := githubReservedTopRoutes[strings.ToLower(owner)]; reserved {
		return "", false
	}
	repoRef := owner + "/" + repo

	if len(segs) == 2 {
		return repoRef, true
	}

	switch segs[2] {
	case "pull", "issues", "discussions":
		if len(segs) >= 4 && reDigitsOnly.MatchString(segs[3]) {
			return repoRef + "#" + segs[3], true
		}
	case "commit":
		if len(segs) >= 4 && reGitHubHexSHA.MatchString(segs[3]) {
			return repoRef + "@" + strings.ToLower(segs[3][:7]), true
		}
	case "releases":
		if len(segs) >= 5 && segs[3] == "tag" {
			tag := strings.Join(segs[4:], "/")
			if tag != "" {
				return repoRef + "@" + truncateLinkRunes(tag, 32), true
			}
		}
	case "compare":
		if len(segs) >= 4 {
			spec := strings.Join(segs[3:], "/")
			if spec != "" {
				return repoRef + "@" + truncateLinkRunes(spec, 32), true
			}
		}
	case "actions":
		if len(segs) >= 5 && segs[3] == "runs" && reDigitsOnly.MatchString(segs[4]) {
			return repoRef + "#run-" + segs[4], true
		}
	case "blob", "tree":
		if len(segs) >= 5 {
			shortPath := elidePathSegments(segs[4:], 2)
			frag := ""
			if reGitHubLineFrag.MatchString(u.Fragment) {
				frag = "#" + u.Fragment
			}
			return repoRef + "/" + shortPath + frag, true
		}
	}
	return "", false
}

// abbreviateGitLabURL formats common GitLab resource URLs (including nested
// subgroups like group/sub/project/-/merge_requests/12) into compact shorthand.
func abbreviateGitLabURL(rawURL string) (string, bool) {
	u, ok := parseWebHostURL(rawURL, "gitlab.com")
	if !ok {
		return "", false
	}
	trimmed := strings.Trim(u.Path, "/")
	if trimmed == "" {
		return "", false
	}
	segs := strings.Split(trimmed, "/")
	if len(segs) < 2 || segs[0] == "" || segs[1] == "" {
		return "", false
	}
	if _, reserved := gitlabReservedTopRoutes[strings.ToLower(segs[0])]; reserved {
		return "", false
	}

	// GitLab separates the project path (which may include subgroups) from
	// resource routes with a "/-/" segment.
	dashIdx := slices.Index(segs, "-")
	if dashIdx < 0 {
		if len(segs) == 2 {
			return segs[0] + "/" + segs[1], true
		}
		return "", false
	}
	if dashIdx < 2 || dashIdx+1 >= len(segs) {
		return "", false
	}
	projRef := strings.Join(segs[:dashIdx], "/")
	rest := segs[dashIdx+1:]

	switch rest[0] {
	case "merge_requests":
		if len(rest) >= 2 && reDigitsOnly.MatchString(rest[1]) {
			return projRef + "!" + rest[1], true
		}
	case "issues":
		if len(rest) >= 2 && reDigitsOnly.MatchString(rest[1]) {
			return projRef + "#" + rest[1], true
		}
	case "commit":
		if len(rest) >= 2 && reGitHubHexSHA.MatchString(rest[1]) {
			return projRef + "@" + strings.ToLower(rest[1][:7]), true
		}
	case "releases", "tags":
		if len(rest) >= 2 && rest[1] != "" {
			tag := strings.Join(rest[1:], "/")
			return projRef + "@" + truncateLinkRunes(tag, 32), true
		}
	case "pipelines":
		if len(rest) >= 2 && reDigitsOnly.MatchString(rest[1]) {
			return projRef + "#pipeline-" + rest[1], true
		}
	case "jobs":
		if len(rest) >= 2 && reDigitsOnly.MatchString(rest[1]) {
			return projRef + "#job-" + rest[1], true
		}
	case "blob", "tree":
		if len(rest) >= 3 {
			shortPath := elidePathSegments(rest[2:], 2)
			frag := ""
			if reGitHubLineFrag.MatchString(u.Fragment) {
				frag = "#" + u.Fragment
			}
			return projRef + "/" + shortPath + frag, true
		}
	}
	return "", false
}

// abbreviateWebURL shortens GitHub, GitLab, and overlong generic http(s) URLs.
// Short generic URLs return ("", false) so readable addresses like go.dev/doc
// stay unchanged.
func abbreviateWebURL(rawURL string) (string, bool) {
	if isGitHubURL(rawURL) {
		return abbreviateGitHubURL(rawURL)
	}
	if isGitLabURL(rawURL) {
		return abbreviateGitLabURL(rawURL)
	}
	u, ok := parseWebHostURL(rawURL)
	if !ok {
		return "", false
	}
	s := cleanMarkdownDest(rawURL)
	if utf8.RuneCountInString(s) <= longWebURLThreshold {
		return "", false
	}
	host := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	if host == "" {
		return "", false
	}
	trimmedPath := strings.Trim(u.Path, "/")
	var short string
	if trimmedPath == "" {
		short = host
	} else {
		segs := strings.Split(trimmedPath, "/")
		short = host + "/" + elidePathSegments(segs, 2)
	}
	if u.Fragment != "" && utf8.RuneCountInString(u.Fragment) <= 24 {
		short += "#" + u.Fragment
	} else if u.RawQuery != "" && trimmedPath == "" {
		short += "/…"
	}
	short = truncateLinkRunes(short, longWebURLThreshold)
	if short == "" || utf8.RuneCountInString(short) >= utf8.RuneCountInString(s) {
		return "", false
	}
	return short, true
}

// abbreviateLocalFileURL formats a file:// URL into a compact worktree-relative
// path, ~/ home path, or elided tail path while preserving line anchors.
func abbreviateLocalFileURL(rawURL, worktreePath string) (string, bool) {
	s := cleanMarkdownDest(rawURL)
	if !strings.HasPrefix(strings.ToLower(s), "file://") {
		return "", false
	}
	localPath, line, col := parseLocalFileRef(s, worktreePath)
	if localPath == "" {
		return "", false
	}

	// Preserve original #L12-L34 range fragment when present.
	anchor := ""
	if u, err := url.Parse(s); err == nil && reGitHubLineFrag.MatchString(u.Fragment) {
		anchor = "#" + u.Fragment
	} else if line > 0 {
		if col > 0 {
			anchor = fmt.Sprintf(":%d:%d", line, col)
		} else {
			anchor = fmt.Sprintf("#L%d", line)
		}
	}

	display := shortenLocalDisplayPath(localPath, worktreePath)
	if display == "" {
		return "", false
	}
	return display + anchor, true
}

func shortenLocalDisplayPath(localPath, worktreePath string) string {
	cleanPath := filepath.Clean(localPath)
	if wt := strings.TrimSpace(worktreePath); wt != "" {
		cleanWT := filepath.Clean(expandHome(wt))
		if rel, err := filepath.Rel(cleanWT, cleanPath); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}

	if home := userHomeDir(); home != "" {
		cleanHome := filepath.Clean(home)
		if rel, err := filepath.Rel(cleanHome, cleanPath); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			slashRel := filepath.ToSlash(rel)
			segs := strings.Split(slashRel, "/")
			if len(segs) > 3 {
				return "~/" + elidePathSegments(segs, 2)
			}
			return "~/" + slashRel
		}
	}

	slash := filepath.ToSlash(cleanPath)
	trimmed := strings.TrimPrefix(slash, "/")
	if trimmed == "" {
		return slash
	}
	segs := strings.Split(trimmed, "/")
	if len(segs) > 3 {
		return elidePathSegments(segs, 2)
	}
	return slash
}

func elidePathSegments(segs []string, keepTail int) string {
	if len(segs) <= keepTail {
		return strings.Join(segs, "/")
	}
	return "…/" + strings.Join(segs[len(segs)-keepTail:], "/")
}

func abbreviateDisplayURL(rawURL, worktreePath string) (string, bool) {
	if short, ok := abbreviateLocalFileURL(rawURL, worktreePath); ok {
		return short, true
	}
	return abbreviateWebURL(rawURL)
}

func truncateLinkRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes-1 {
			break
		}
		b.WriteRune(r)
		count++
	}
	b.WriteRune('…')
	return b.String()
}

func normalizeURLForCompare(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, "/")
	return s
}

func escapeMarkdownLinkLabel(label string) string {
	r := strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`)
	return r.Replace(label)
}

func formatMarkdownLink(label, dest string) string {
	escaped := escapeMarkdownLinkLabel(label)
	if strings.ContainsAny(dest, "() \t<>") {
		return "[" + escaped + "](<" + dest + ">)"
	}
	return "[" + escaped + "](" + dest + ")"
}

type mdReplacement struct {
	start int
	end   int
	text  string
}

func hasLinkCandidate(src string) bool {
	lower := strings.ToLower(src)
	return strings.Contains(lower, "http://") ||
		strings.Contains(lower, "https://") ||
		strings.Contains(lower, "file://")
}

// trimURLTrailingPunct strips sentence-ending ASCII/CJK punctuation and
// unbalanced closing parentheses from a raw URL matched inside plain text.
func trimURLTrailingPunct(raw string) string {
	openParens, closeParens := 0, 0
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '(':
			openParens++
		case ')':
			closeParens++
		}
	}
	end := len(raw)
	for end > 0 {
		r, size := utf8.DecodeLastRuneInString(raw[:end])
		switch {
		case r == ')' && closeParens > openParens:
			closeParens--
			end -= size
		case r == '.' || r == ',' || r == ';' || r == ':' || r == '!' || r == '?' || r == '\'' || r == '"' || r == ']' || r == '}':
			end -= size
		case r >= utf8.RuneSelf && unicode.IsPunct(r) && !unicode.In(r, unicode.Pd, unicode.Pc):
			end -= size
		default:
			return raw[:end]
		}
	}
	return raw[:end]
}

// formatMarkdownLinks rewrites bare GitHub, GitLab, file://, and long web URLs
// (plus redundant links whose label repeats the raw URL) into compact Markdown
// links for display. Parsing with mygo's Markdown parser guarantees code
// blocks, inline code, custom link labels, and surrounding CJK punctuation stay
// untouched.
func formatMarkdownLinks(src, worktreePath string, streaming bool) string {
	if !hasLinkCandidate(src) {
		return src
	}

	doc := parser.New(parser.Default)
	doc.Set(src)

	var reps []mdReplacement
	for bi := 1; bi < doc.Len(); bi++ {
		in := doc.Inlines(bi)
		if len(in) == 0 {
			continue
		}
		for k := 0; k < len(in); k++ {
			switch in[k].Kind {
			case parser.Image:
				// Never touch link-like text inside image alt/dest.
				if in[k].Next > k {
					k = in[k].Next - 1
				}
			case parser.Link:
				linkIdx := k
				n := &in[linkIdx]
				next := n.Next
				if next > k {
					k = next - 1
				}
				if n.Pending || n.Start < 0 || n.End > len(src) || n.Start >= n.End {
					continue
				}
				// While streaming tokens, leave an autolink that still touches the
				// end of the buffer untouched so partial URLs (e.g. /pull/2 -> /pull/25)
				// do not churn markdown.Stream's prefix before the URL finishes.
				if streaming && n.Auto && n.End == len(src) {
					continue
				}
				// Never rewrite multi-line spans that could cross blockquote prefixes.
				if strings.ContainsAny(src[n.Start:n.End], "\r\n") {
					continue
				}
				shouldShorten := n.Auto
				if !shouldShorten && next > linkIdx+1 {
					label := parser.PlainText(in[linkIdx+1 : next])
					if normalizeURLForCompare(label) == normalizeURLForCompare(n.Dest) {
						shouldShorten = true
					}
				}
				if !shouldShorten {
					continue
				}
				short, ok := abbreviateDisplayURL(n.Dest, worktreePath)
				if !ok {
					continue
				}
				reps = append(reps, mdReplacement{
					start: n.Start,
					end:   n.End,
					text:  formatMarkdownLink(short, n.Dest),
				})
			case parser.Text:
				// mygo's GFM autolink parser only autolinks http/https/ftp, so
				// detect bare file:// URLs inside plain text spans and turn them
				// into clickable abbreviated links.
				n := &in[k]
				if n.Start < 0 || n.End > len(src) || n.Start >= n.End {
					continue
				}
				seg := src[n.Start:n.End]
				if !strings.Contains(strings.ToLower(seg), "file://") {
					continue
				}
				for _, loc := range reBareFileURLInTxt.FindAllStringIndex(seg, -1) {
					raw := trimURLTrailingPunct(seg[loc[0]:loc[1]])
					if raw == "" {
						continue
					}
					start := n.Start + loc[0]
					end := start + len(raw)
					if streaming && end == len(src) {
						continue
					}
					if short, ok := abbreviateLocalFileURL(raw, worktreePath); ok {
						reps = append(reps, mdReplacement{
							start: start,
							end:   end,
							text:  formatMarkdownLink(short, raw),
						})
					}
				}
			}
		}
	}

	if len(reps) == 0 {
		return src
	}

	slices.SortFunc(reps, func(a, b mdReplacement) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})

	var b strings.Builder
	b.Grow(len(src))
	pos := 0
	for _, r := range reps {
		if r.start < pos || r.end > len(src) {
			continue
		}
		b.WriteString(src[pos:r.start])
		b.WriteString(r.text)
		pos = r.end
	}
	b.WriteString(src[pos:])
	return b.String()
}

// formatMarkdownGitHubLinks preserves backward compatibility for call sites
// without a worktree context (e.g. GitHub release notes in the updater modal).
func formatMarkdownGitHubLinks(src string) string {
	return formatMarkdownLinks(src, "", false)
}

var mdTextEscaper = strings.NewReplacer(
	`\`, `\\`,
	`*`, `\*`,
	`_`, `\_`,
	"`", "\\`",
	`[`, `\[`,
	`]`, `\]`,
	`<`, `\<`,
	`>`, `\>`,
	`~`, `\~`,
	`#`, `\#`,
	`|`, `\|`,
	`!`, `\!`,
	`$`, `\$`,
	`-`, `\-`,
	`+`, `\+`,
	`=`, `\=`,
)

func escapeUserPlainSegment(seg string) string {
	escaped := mdTextEscaper.Replace(seg)
	// Preserve explicit line breaks inside user messages as CommonMark hard breaks.
	escaped = strings.ReplaceAll(escaped, "\r\n", "\n")
	escaped = strings.ReplaceAll(escaped, "\n", "  \n")
	return escaped
}

// formatUserMessageLinksAsMarkdown converts a user message containing http(s)://
// or file:// URLs into safe Markdown where only the URLs render as clickable
// abbreviated links with icons, while all surrounding user text keeps its exact
// literal characters (underscores, hashes, bullets, line breaks).
func formatUserMessageLinksAsMarkdown(raw, worktreePath string) (string, bool) {
	if !hasLinkCandidate(raw) {
		return "", false
	}
	locs := reUserInlineURL.FindAllStringIndex(raw, -1)
	if len(locs) == 0 {
		return "", false
	}

	var b strings.Builder
	b.Grow(len(raw) + 32)
	pos := 0
	matched := false
	for _, loc := range locs {
		if loc[0] < pos {
			continue
		}
		candidate := trimURLTrailingPunct(raw[loc[0]:loc[1]])
		if candidate == "" {
			continue
		}
		urlEnd := loc[0] + len(candidate)
		b.WriteString(escapeUserPlainSegment(raw[pos:loc[0]]))
		label := candidate
		if short, ok := abbreviateDisplayURL(candidate, worktreePath); ok {
			label = short
		}
		b.WriteString(formatMarkdownLink(label, candidate))
		pos = urlEnd
		matched = true
	}
	if !matched {
		return "", false
	}
	b.WriteString(escapeUserPlainSegment(raw[pos:]))
	return b.String(), true
}

func (a *App) currentRenderRepo() *Repo {
	th := a.renderingThread
	if th == nil {
		th = a.activeThread()
	}
	if th == nil || th.RepoID == "" {
		return nil
	}
	return a.repoByID(th.RepoID)
}

// resolveMarkdownReference implements markdown.Options.Resolve so GitHub/GitLab
// issue and PR references (e.g. owner/repo#25 or #42 inside a GitHub/GitLab
// repository) become clickable links. @mentions are intentionally left unlinked
// because coding chats frequently contain @decorators, @file citations, and
// scoped packages like @types/node.
func (a *App) resolveMarkdownReference(in parser.Inline) (string, bool) {
	if in.Kind != parser.Reference {
		return "", false
	}
	repoSlug, num := in.Ref()
	if num <= 0 {
		return "", false
	}
	numStr := strconv.Itoa(num)
	if repoSlug != "" {
		parts := strings.Split(repoSlug, "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return "", false
		}
		if _, reserved := githubReservedTopRoutes[strings.ToLower(parts[0])]; reserved {
			return "", false
		}
		return "https://github.com/" + repoSlug + "/issues/" + numStr, true
	}

	repo := a.currentRenderRepo()
	if repo == nil || repo.RemoteSlug == "" {
		return "", false
	}
	switch repo.RemoteHost {
	case "github.com":
		return "https://github.com/" + repo.RemoteSlug + "/issues/" + numStr, true
	case "gitlab.com":
		return "https://gitlab.com/" + repo.RemoteSlug + "/-/issues/" + numStr, true
	default:
		return "", false
	}
}

func (a *App) linkIconSVG(dest string) *ui.SVG {
	if isGitHubURL(dest) {
		return icons.github
	}
	if isGitLabURL(dest) {
		return icons.gitlab
	}
	s := cleanMarkdownDest(dest)
	localPath, line, _ := parseLocalFileRef(s, a.currentRenderWorktreePath())
	if line == 0 && htmlpreview.IsHTML(localPath) {
		return icons.globe
	}
	if strings.HasPrefix(strings.ToLower(s), "file://") {
		if isEditableCodeExt(localPath) {
			return icons.fileCode
		}
		return icons.file
	}
	if localPath != "" {
		if st := cachedLocalStat(localPath); st.exists && !st.isDir {
			if isEditableCodeExt(localPath) {
				return icons.fileCode
			}
			return icons.file
		}
	}
	return nil
}

// markdownLinkIcon implements markdown.Options.LinkIcon so GitHub, GitLab, and
// local file links show crisp inline icons aligned to the text baseline.
// Because each icon lives inside the link via mygo's InlineObject, clicking it
// opens the target, line wrapping keeps it attached to the link label, and
// copying omits it.
func (a *App) markdownLinkIcon(dest string, size float32) (markdown.InlineObject, bool) {
	svg := a.linkIconSVG(dest)
	if svg == nil {
		return markdown.InlineObject{}, false
	}
	iconSize := size * 0.96
	gap := max(float32(3.5), size*0.28)
	color := components.AdaptivePalette().Link
	return markdown.InlineObject{
		Width:  iconSize + gap,
		Height: iconSize * 0.80,
		Depth:  iconSize * 0.20,
		Draw: func(p *ui.Painter, r ui.Rect) {
			p.Icon(svg, ui.Rect{X: r.X, Y: r.Y, W: iconSize, H: iconSize}, color)
		},
	}, true
}

func (a *App) writeClipboardText(s string) {
	if c := ui.Current(); c != nil {
		c.WriteClipboard(s)
		return
	}
	if a.uiCtx != nil {
		a.uiCtx.WriteClipboard(s)
	}
}

// A link click can occur after another pane has become active. Keep the
// originating thread with the retained Markdown view for relative file links.
func (a *App) markdownLinkOptions(base *markdown.Options, pane *ChatPane, th *Thread) *markdown.Options {
	return a.messageMarkdownOptions(base, pane, th, "")
}

func (a *App) messageMarkdownOptions(base *markdown.Options, pane *ChatPane, th *Thread, messageID string) *markdown.Options {
	// Markdown options own a mutable image cache. Copy the chat configuration
	// into a fresh instance so each view can retain its own link callbacks.
	opts := &markdown.Options{
		Theme:      base.Theme,
		Extensions: base.Extensions,
		Preview:    base.Preview,
		LinkIcon:   base.LinkIcon,
		Resolve:    base.Resolve,
		CodeLink:   base.CodeLink,
		LoadImage:  base.LoadImage,
		Block:      base.Block,
		Code:       base.Code,
		CodeBlock:  base.CodeBlock,
		HTML:       base.HTML,
		Math:       base.Math,
		InlineMath: base.InlineMath,
	}
	opts.OnLink = func(dest string) { a.openMarkdownLinkFrom(pane, th, dest) }
	opts.LinkMenu = func(m *ui.Menu, dest string) { a.buildMarkdownLinkMenuFrom(m, pane, th, dest) }
	if block := base.Block; block != nil {
		// Stream can build new blocks on later frames, after renderMessage
		// has restored the previous thread and focus has moved to another pane.
		opts.Block = func(d *parser.Document, i int) bool {
			defer a.bindRenderMarkdownContext(pane, th, base)()
			if base == &a.MarkdownOpts && a.renderVisualizationParagraph(d, i, pane, th, messageID) {
				return true
			}
			return block(d, i)
		}
	}
	if base.CodeLink != nil && th != nil {
		opts.CodeLink = func(code string) (string, bool) { return resolveCodeLinkAt(code, th.WorktreePath) }
	}
	return opts
}

// buildMarkdownLinkMenu implements markdown.Options.LinkMenu, giving web links
// and local file links tailored right-click actions alongside standard Copy and
// Select All items.
func (a *App) buildMarkdownLinkMenu(m *ui.Menu, rawURL string) {
	a.buildMarkdownLinkMenuFrom(m, nil, a.currentRenderThread(), rawURL)
}

func (a *App) buildMarkdownLinkMenuFrom(m *ui.Menu, pane *ChatPane, th *Thread, rawURL string) {
	dest := cleanMarkdownDest(rawURL)
	if dest == "" || strings.HasPrefix(dest, "#") {
		return
	}
	lower := strings.ToLower(dest)
	worktree := ""
	if th != nil {
		worktree = th.WorktreePath
	}
	localPath, line, col := parseLocalFileRef(dest, worktree)
	isLocal := false
	canPreview := false
	if localPath != "" {
		isLocal = strings.HasPrefix(lower, "file://")
		if st := cachedLocalStat(localPath); st.exists && !st.isDir {
			isLocal = true
			canPreview = th != nil && st.isRegular &&
				!isSupportedImageExt(localPath) && !isExternalDocumentExt(localPath)
		}
	}

	if isLocal {
		openLabel := a.t("link.openFile")
		if canPreview {
			openLabel = a.t("link.previewInPanel")
		}
		m.Item(openLabel).OnClick(func() {
			a.openMarkdownLinkFrom(pane, th, dest)
		})
		if canPreview && (line > 0 || isEditableCodeExt(localPath)) {
			m.Item(a.t("link.openInEditor")).OnClick(func() {
				a.openLocalFileInEditor(localPath, line, col)
			})
		}
		m.Item(a.t("link.revealInFinder")).OnClick(func() {
			a.revealLocalFile(localPath)
		})
		m.Item(a.t("link.copyPath")).OnClick(func() {
			pathCopy := localPath
			if runtime.GOOS == "windows" {
				pathCopy = filepath.FromSlash(localPath)
			}
			a.writeClipboardText(pathCopy)
		})
		m.Separator()
		m.EditItems()
		return
	}

	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
		m.Item(a.t("link.openInBrowser")).OnClick(func() {
			a.openExternalURL(dest)
		})
		m.Item(a.t("link.copyURL")).OnClick(func() {
			a.writeClipboardText(dest)
		})
		m.Separator()
		m.EditItems()
	}
}

func (a *App) findKnownPRByURL(dest string) *PRBadge {
	norm := normalizeURLForCompare(dest)
	if norm == "" {
		return nil
	}
	th := a.currentRenderThread()
	if th == nil {
		return nil
	}
	for i := len(th.Messages) - 1; i >= 0; i-- {
		pr := th.Messages[i].CreatedPR
		if pr != nil && strings.TrimSpace(pr.Title) != "" && normalizeURLForCompare(pr.URL) == norm {
			return pr
		}
	}
	return nil
}

// buildMarkdownLinkPreview implements markdown.Options.Preview so hovering a
// local file:// link shows a clean decoded path + line anchor (instead of a
// percent-encoded file:// URI) and hovering a known CreatedPR link shows the
// PR title above the full URL. Other URLs return nil to use MyGo's native tip.
func (a *App) buildMarkdownLinkPreview(rawURL string) func(tip ui.Element) {
	dest := cleanMarkdownDest(rawURL)
	if dest == "" || strings.HasPrefix(dest, "#") {
		return nil
	}
	lower := strings.ToLower(dest)
	worktree := a.currentRenderWorktreePath()
	localPath, line, col := parseLocalFileRef(dest, worktree)
	isLocal := false
	if localPath != "" {
		if strings.HasPrefix(lower, "file://") {
			isLocal = true
		} else if st := cachedLocalStat(localPath); st.exists && !st.isDir {
			isLocal = true
		}
	}

	if isLocal {
		displayPath := shortenLocalDisplayPath(localPath, worktree)
		if displayPath == "" {
			displayPath = filepath.ToSlash(localPath)
		}
		anchor := ""
		if u, err := url.Parse(dest); err == nil && reGitHubLineFrag.MatchString(u.Fragment) {
			anchor = "#" + u.Fragment
		} else if line > 0 {
			if col > 0 {
				anchor = fmt.Sprintf(":%d:%d", line, col)
			} else {
				anchor = fmt.Sprintf("#L%d", line)
			}
		}
		ic := icons.file
		if isEditableCodeExt(localPath) {
			ic = icons.fileCode
		}
		label := displayPath + anchor
		return func(tip ui.Element) {
			pal := a.resolvePalette()
			tip.Style(components.TooltipSurface(pal), style.Padding(6, 10))
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Icon(ic).Style(style.FontSize(12), style.TextColor(pal.TextSecondary), style.NoShrink(true))
				ui.Text(label).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.Text))
			})
		}
	}

	if pr := a.findKnownPRByURL(dest); pr != nil {
		ic := a.linkIconSVG(dest)
		title := pr.Title
		return func(tip ui.Element) {
			pal := a.resolvePalette()
			tip.Style(components.TooltipSurface(pal), style.Padding(7, 10), style.MaxWidth(360))
			ui.Column().Style(style.Gap(3)).Children(func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					if ic != nil {
						ui.Icon(ic).Style(style.FontSize(12), style.TextColor(pal.Text), style.NoShrink(true))
					}
					ui.Text(title).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text))
				})
				ui.Text(dest).Style(style.Font(components.MonoFont), style.FontSize(10.5), style.TextColor(pal.TextMuted))
			})
		}
	}
	return nil
}

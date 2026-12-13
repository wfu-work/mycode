package mycodeui

import (
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"mycode/internal/components"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// toolFileRef represents a parsed file reference for rich inline display on
// tool rows: [file-type badge] filename #L120-271  parent/dir
type toolFileRef struct {
	Name       string // Basename, e.g. "chat.go"
	Dir        string // Optional relative parent directory, e.g. "internal/ui"
	RelPath    string // Clean relative path without line anchor, e.g. "internal/ui/chat.go"
	LineAnchor string // Optional formatted line range, e.g. "#L1-200" or "#L42+"
	Note       string // Optional trailing count note, e.g. "(+2)"
}

func (r toolFileRef) headline() string {
	var parts []string
	if r.Name != "" {
		parts = append(parts, r.Name)
	}
	if r.LineAnchor != "" {
		parts = append(parts, r.LineAnchor)
	}
	if r.Note != "" {
		parts = append(parts, r.Note)
	}
	return strings.Join(parts, " ")
}

type fileBadgeTone int

const (
	badgeToneMuted fileBadgeTone = iota
	badgeToneBlue
	badgeToneCyan
	badgeToneOrange
	badgeToneAmber
	badgeToneEmerald
	badgeTonePurple
	badgeToneRed
	badgeTonePink
	badgeToneSlate
)

type fileTypeSpec struct {
	Glyph  string
	Tone   fileBadgeTone
	IsTest bool
}

var (
	fileMultiCountRe = regexp.MustCompile(`\s+(\(\+\d+\))$`)
	fileHashLineRe   = regexp.MustCompile(`\s*(#L\d+(?:-\d+|\+)?)$`)
	fileColonLineRe  = regexp.MustCompile(`:(\d+(?:-\d+|\+)?)$`)
)

// parseToolFileRef splits a relativized file target such as
// "internal/ui/chat.go:1-200" or "src/app.ts #L12-40" into basename, parent
// dir, and a clean "#L..." line anchor.
func parseToolFileRef(raw string) (toolFileRef, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "." || s == ".." {
		return toolFileRef{}, false
	}

	var note string
	if m := fileMultiCountRe.FindStringSubmatchIndex(s); m != nil {
		note = s[m[2]:m[3]]
		s = strings.TrimSpace(s[:m[0]])
	}

	var lineAnchor string
	if m := fileHashLineRe.FindStringSubmatchIndex(s); m != nil {
		lineAnchor = s[m[2]:m[3]]
		s = strings.TrimSpace(s[:m[0]])
	} else if m := fileColonLineRe.FindStringSubmatchIndex(s); m != nil && m[0] > 1 {
		lineAnchor = "#L" + s[m[2]:m[3]]
		s = strings.TrimSpace(s[:m[0]])
	}

	// Legacy persisted labels truncated at 54 chars end with "…" or "..."; keep
	// them as a single plain path rather than splitting "…" as a fake filename.
	if strings.HasSuffix(s, "…") || strings.HasSuffix(s, "...") {
		return toolFileRef{}, false
	}

	cleaned := strings.ReplaceAll(s, "\\", "/")
	cleaned = strings.TrimPrefix(cleaned, "./")
	cleaned = strings.TrimSuffix(cleaned, "/")
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return toolFileRef{}, false
	}

	name := path.Base(cleaned)
	if name == "" || name == "." || name == "/" {
		return toolFileRef{}, false
	}
	dir := path.Dir(cleaned)
	if dir == "." || dir == "/" {
		dir = ""
	}
	return toolFileRef{
		Name:       name,
		Dir:        dir,
		RelPath:    cleaned,
		LineAnchor: lineAnchor,
		Note:       note,
	}, true
}

func isTestFileName(lowerName string) bool {
	if strings.HasSuffix(lowerName, "_test.go") ||
		strings.HasSuffix(lowerName, "_test.py") ||
		strings.HasSuffix(lowerName, "_test.rs") ||
		strings.HasSuffix(lowerName, "_spec.rb") {
		return true
	}
	if strings.HasPrefix(lowerName, "test_") && strings.HasSuffix(lowerName, ".py") {
		return true
	}
	for _, marker := range []string{".test.", ".spec.", ".e2e."} {
		if strings.Contains(lowerName, marker) {
			return true
		}
	}
	return false
}

// fileTypeSpecFor maps a filename to a crisp language/file-type glyph and
// semantic color tone (with test files highlighted in warm orange).
func fileTypeSpecFor(name string) fileTypeSpec {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "" {
		return fileTypeSpec{}
	}
	isTest := isTestFileName(low)

	// Special extensionless / named config files.
	switch {
	case low == "dockerfile" || strings.HasPrefix(low, "dockerfile."):
		return fileTypeSpec{Glyph: "DKR", Tone: badgeToneBlue}
	case low == "makefile" || low == "gnumakefile":
		return fileTypeSpec{Glyph: "MK", Tone: badgeToneAmber}
	case low == ".env" || strings.HasPrefix(low, ".env."):
		return fileTypeSpec{Glyph: "ENV", Tone: badgeToneAmber}
	case low == "go.mod" || low == "go.sum":
		return fileTypeSpec{Glyph: "GO", Tone: badgeToneCyan}
	}

	ext := strings.TrimPrefix(path.Ext(low), ".")
	var spec fileTypeSpec
	switch ext {
	case "ts", "mts", "cts":
		spec = fileTypeSpec{Glyph: "TS", Tone: badgeToneBlue}
	case "tsx":
		spec = fileTypeSpec{Glyph: "TSX", Tone: badgeToneCyan}
	case "js", "mjs", "cjs":
		spec = fileTypeSpec{Glyph: "JS", Tone: badgeToneAmber}
	case "jsx":
		spec = fileTypeSpec{Glyph: "JSX", Tone: badgeToneCyan}
	case "go":
		spec = fileTypeSpec{Glyph: "GO", Tone: badgeToneCyan}
	case "py", "pyi":
		spec = fileTypeSpec{Glyph: "PY", Tone: badgeToneBlue}
	case "rs":
		spec = fileTypeSpec{Glyph: "RS", Tone: badgeToneOrange}
	case "json", "jsonc", "jsonl":
		spec = fileTypeSpec{Glyph: "{}", Tone: badgeToneAmber}
	case "md", "mdx":
		spec = fileTypeSpec{Glyph: "MD", Tone: badgeToneSlate}
	case "yml", "yaml":
		spec = fileTypeSpec{Glyph: "YML", Tone: badgeTonePurple}
	case "toml":
		spec = fileTypeSpec{Glyph: "TML", Tone: badgeTonePurple}
	case "css":
		spec = fileTypeSpec{Glyph: "CSS", Tone: badgeToneBlue}
	case "scss", "sass", "less":
		spec = fileTypeSpec{Glyph: "CSS", Tone: badgeTonePink}
	case "html", "htm", "xml", "svg":
		spec = fileTypeSpec{Glyph: "<>", Tone: badgeToneOrange}
	case "sh", "bash", "zsh", "fish":
		spec = fileTypeSpec{Glyph: "SH", Tone: badgeToneEmerald}
	case "sql":
		spec = fileTypeSpec{Glyph: "SQL", Tone: badgeTonePurple}
	case "vue":
		spec = fileTypeSpec{Glyph: "VUE", Tone: badgeToneEmerald}
	case "svelte":
		spec = fileTypeSpec{Glyph: "SV", Tone: badgeToneOrange}
	case "rb":
		spec = fileTypeSpec{Glyph: "RB", Tone: badgeToneRed}
	case "swift":
		spec = fileTypeSpec{Glyph: "SW", Tone: badgeToneOrange}
	case "kt", "kts":
		spec = fileTypeSpec{Glyph: "KT", Tone: badgeTonePurple}
	case "java":
		spec = fileTypeSpec{Glyph: "JV", Tone: badgeToneRed}
	case "c", "h":
		spec = fileTypeSpec{Glyph: "C", Tone: badgeToneBlue}
	case "cc", "cpp", "cxx", "hpp":
		spec = fileTypeSpec{Glyph: "C++", Tone: badgeToneBlue}
	case "proto":
		spec = fileTypeSpec{Glyph: "PB", Tone: badgeToneCyan}
	case "png", "jpg", "jpeg", "webp", "gif", "ico":
		spec = fileTypeSpec{Glyph: "IMG", Tone: badgeToneEmerald}
	case "pdf":
		spec = fileTypeSpec{Glyph: "PDF", Tone: badgeToneRed}
	case "csv", "tsv":
		spec = fileTypeSpec{Glyph: "CSV", Tone: badgeToneEmerald}
	case "doc", "docx":
		spec = fileTypeSpec{Glyph: "DOC", Tone: badgeToneBlue}
	case "xls", "xlsx":
		spec = fileTypeSpec{Glyph: "XLS", Tone: badgeToneEmerald}
	case "ppt", "pptx":
		spec = fileTypeSpec{Glyph: "PPT", Tone: badgeToneOrange}
	case "mp4", "mov", "webm", "mkv":
		spec = fileTypeSpec{Glyph: "VID", Tone: badgeTonePurple}
	case "mp3", "wav", "m4a", "flac", "ogg":
		spec = fileTypeSpec{Glyph: "AUD", Tone: badgeTonePink}
	default:
		return fileTypeSpec{IsTest: isTest}
	}
	spec.IsTest = isTest
	if isTest {
		spec.Tone = badgeToneOrange
	}
	return spec
}

// fileBadgeColor resolves calibrated OKLCH ink colors for Light and Dark modes
// so language glyphs stay crisp and restrained without neon glare.
func fileBadgeColor(pal components.Palette, tone fileBadgeTone) style.Color {
	if pal.Dark {
		switch tone {
		case badgeToneBlue:
			return style.Oklch(0.75, 0.145, 252)
		case badgeToneCyan:
			return style.Oklch(0.78, 0.12, 210)
		case badgeToneOrange:
			return style.Oklch(0.78, 0.15, 52)
		case badgeToneAmber:
			return style.Oklch(0.82, 0.135, 86)
		case badgeToneEmerald:
			return style.Oklch(0.78, 0.13, 158)
		case badgeTonePurple:
			return style.Oklch(0.76, 0.135, 304)
		case badgeToneRed:
			return style.Oklch(0.74, 0.15, 22)
		case badgeTonePink:
			return style.Oklch(0.76, 0.14, 348)
		case badgeToneSlate:
			return style.Oklch(0.74, 0.06, 248)
		default:
			return pal.TextMuted
		}
	}
	switch tone {
	case badgeToneBlue:
		return style.Oklch(0.53, 0.165, 255)
	case badgeToneCyan:
		return style.Oklch(0.53, 0.125, 214)
	case badgeToneOrange:
		return style.Oklch(0.59, 0.165, 48)
	case badgeToneAmber:
		return style.Oklch(0.58, 0.14, 80)
	case badgeToneEmerald:
		return style.Oklch(0.50, 0.125, 160)
	case badgeTonePurple:
		return style.Oklch(0.52, 0.145, 304)
	case badgeToneRed:
		return style.Oklch(0.54, 0.165, 22)
	case badgeTonePink:
		return style.Oklch(0.55, 0.15, 348)
	case badgeToneSlate:
		return style.Oklch(0.47, 0.075, 250)
	default:
		return pal.TextMuted
	}
}

// renderFileTypeBadge renders the compact color-coded language emblem (e.g.
// bold blue "TS", orange "TS" for test files, cyan "GO", amber "{}") inline
// directly ahead of a filename. Unknown extensions omit the extra icon because
// the tool rail already displays a leading action icon.
func renderFileTypeBadge(pal components.Palette, fileName string) {
	spec := fileTypeSpecFor(fileName)
	if spec.Glyph == "" {
		return
	}
	col := fileBadgeColor(pal, spec.Tone)
	fs := float32(9.5)
	if len(spec.Glyph) >= 3 {
		fs = 8.5
	}
	ui.Text(spec.Glyph).Style(
		style.FontSize(fs),
		style.FontWeight(style.Medium),
		style.TextColor(col),
		style.SingleLine(true),
		style.NoShrink(true),
	)
}

func parseFileStartLine(lineAnchor string) int {
	s := strings.TrimSpace(lineAnchor)
	if !strings.HasPrefix(s, "#L") {
		return 0
	}
	rest := s[2:]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0
	}
	n, err := strconv.Atoi(rest[:end])
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func isExternalDocumentExt(p string) bool {
	switch strings.ToLower(path.Ext(strings.TrimSpace(p))) {
	case ".pdf", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx",
		".mp4", ".mov", ".webm", ".mkv", ".mp3", ".wav", ".m4a", ".flac", ".ogg":
		return true
	default:
		return false
	}
}

func resolveToolFilePath(worktreePath string, ref *toolFileRef) string {
	if ref == nil || strings.TrimSpace(ref.RelPath) == "" {
		return ""
	}
	p := expandHome(strings.TrimSpace(ref.RelPath))
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	wt := expandHome(strings.TrimSpace(worktreePath))
	if wt == "" {
		return filepath.Clean(p)
	}
	return filepath.Clean(filepath.Join(wt, filepath.FromSlash(p)))
}

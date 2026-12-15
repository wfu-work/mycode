package core

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"mycode/internal/git"
)

const (
	// MaxDiffLinesPerFile bounds inline lines included per file in multi-file diffs.
	MaxDiffLinesPerFile = 1200
	// MaxDiffTotalLinesPerThread bounds total inline diff lines across all files in one thread.
	MaxDiffTotalLinesPerThread = 4000
	// MaxDiffFilesPerThread bounds the file list returned in one thread diff snapshot.
	MaxDiffFilesPerThread = 200
	// MaxDiffLineChars bounds a single diff line (e.g. minified bundles) to prevent UI/JSON spikes.
	MaxDiffLineChars = 2000
	// MaxDiffPageLines bounds a single paginated file diff request (?file=...&offset=...&limit=...).
	MaxDiffPageLines = 1000
	// MaxDiffPagedWindow bounds the furthest line index reachable via single-file paging.
	MaxDiffPagedWindow = 20000
)

// BuildDiffFiles converts raw git.FileChange records into structured DiffFiles
// with sequential IDs, aggregated added/deleted counts, and hard memory bounds so
// giant untracked or generated files cannot exhaust host or mobile RAM.
func BuildDiffFiles(idPrefix string, changes []git.FileChange) ([]DiffFile, int, int) {
	if idPrefix == "" {
		idPrefix = "df"
	}
	capFiles := len(changes)
	if capFiles > MaxDiffFilesPerThread {
		capFiles = MaxDiffFilesPerThread
	}
	diffs := make([]DiffFile, 0, capFiles)
	totalAdd, totalDel := 0, 0
	remainingLineBudget := MaxDiffTotalLinesPerThread

	for i, ch := range changes {
		if i < MaxDiffFilesPerThread {
			fileLimit := MaxDiffLinesPerFile
			if fileLimit > remainingLineBudget {
				fileLimit = remainingLineBudget
			}
			df := BuildDiffFileRange(fmt.Sprintf("%s-%d", idPrefix, i+1), ch, 0, fileLimit)
			totalAdd += df.Added
			totalDel += df.Deleted
			remainingLineBudget -= len(df.Lines)
			if remainingLineBudget < 0 {
				remainingLineBudget = 0
			}
			diffs = append(diffs, df)
		} else {
			// Keep repository-wide totals even after the preview budget is exhausted.
			plan := prepareLineDiff(ch)
			totalAdd += plan.added
			totalDel += plan.deleted
		}
	}
	return diffs, totalAdd, totalDel
}

// FindDiffFile normalizes relPath (rejecting path traversal) and returns the
// matching DiffFile from diffs.
func FindDiffFile(diffs []DiffFile, relPath string) (DiffFile, error) {
	cleaned, err := NormalizeDiffRelPath(relPath)
	if err != nil {
		return DiffFile{}, err
	}
	for _, d := range diffs {
		if filepath.ToSlash(filepath.Clean(d.Path)) == cleaned {
			return d, nil
		}
	}
	return DiffFile{}, fmt.Errorf("file %q not found in thread diffs", cleaned)
}

// BuildDiffFile converts raw old/new file contents from internal/git into a
// structured single-column Unified Diff suitable for mobile review.
func BuildDiffFile(id string, fc git.FileChange) DiffFile {
	return BuildDiffFileRange(id, fc, 0, MaxDiffLinesPerFile)
}

// BuildDiffFileRange computes a paginated slice [offset, offset+limit) of a single
// file's unified diff with bounded line length and accurate TotalLines/Truncated metadata.
func BuildDiffFileRange(id string, fc git.FileChange, offset, limit int) DiffFile {
	if offset < 0 {
		offset = 0
	}
	if limit < 0 {
		limit = 0
	}
	if limit > MaxDiffLinesPerFile && offset == 0 {
		limit = MaxDiffLinesPerFile
	}
	plan := prepareLineDiff(fc)
	diffLines := plan.window(fc, offset, limit)
	hunk := fmt.Sprintf("@@ -1,%d +1,%d @@ %s", plan.oldCount, plan.newCount, fc.Path)

	return DiffFile{
		ID:         id,
		Name:       fc.Name,
		Path:       fc.Path,
		ChangeKind: fc.ChangeKind,
		Added:      plan.added,
		Deleted:    plan.deleted,
		HunkHeader: hunk,
		Lines:      diffLines,
		TotalLines: plan.total,
		Truncated:  offset+len(diffLines) < plan.total,
	}
}

// SliceDiffFile returns a paginated window [offset, offset+limit) of an already-built DiffFile.
func SliceDiffFile(df DiffFile, offset, limit int) DiffFile {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = MaxDiffPageLines
	}
	if limit > MaxDiffPageLines {
		limit = MaxDiffPageLines
	}
	total := df.TotalLines
	if total < len(df.Lines) {
		total = len(df.Lines)
	}
	out := df
	out.TotalLines = total
	if offset >= len(df.Lines) {
		out.Lines = nil
		out.Truncated = offset < total
		return out
	}
	end := offset + limit
	if end > len(df.Lines) {
		end = len(df.Lines)
	}
	out.Lines = append([]DiffLine(nil), df.Lines[offset:end]...)
	out.Truncated = offset+len(out.Lines) < total
	return out
}

func truncateDiffLine(s string) string {
	if len(s) <= MaxDiffLineChars {
		return s
	}
	cut := MaxDiffLineChars
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// A plan is immutable and keyed by file contents. Normal files share the
// computed LCS across previews and pages. Large or one-sided inputs use
// counts and a streaming page reader, never a slice per line of the input.
type lineDiffPlan struct {
	oldCount, newCount, added, deleted, total int
	lines                                     []DiffLine
}

var lineDiffs = diffCache[lineDiffPlan]{budget: 12 << 20}

func lineCount(text string) int {
	n := strings.Count(text, "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}

func prepareLineDiff(fc git.FileChange) lineDiffPlan {
	m, n := lineCount(fc.OldContent), lineCount(fc.NewContent)
	if m == 0 || n == 0 || m+n > MaxDiffLinesPerFile*3 || m*n > 400_000 {
		return lineDiffPlan{oldCount: m, newCount: n, deleted: m, added: n, total: m + n}
	}
	// The pure renderer has no cancellation path. Its work is bounded above.
	plan, _ := lineDiffs.get(context.Background(), fileChangeSignature(fc), func() (lineDiffPlan, int, error) {
		lines, added, deleted := computeLineDiff(splitLines(fc.OldContent), splitLines(fc.NewContent))
		plan := lineDiffPlan{m, n, added, deleted, len(lines), lines}
		cost := cap(lines) * 48
		for i := range lines {
			// Retain only displayed text, not the complete original buffers.
			lines[i].Text = strings.Clone(lines[i].Text)
			cost += len(lines[i].Text)
		}
		return plan, cost, nil
	})
	return plan
}

func (p lineDiffPlan) window(fc git.FileChange, offset, limit int) []DiffLine {
	if limit <= 0 || offset >= p.total || offset >= MaxDiffPagedWindow {
		return nil
	}
	length := min(limit, p.total-offset, MaxDiffPagedWindow-offset)
	if p.lines != nil {
		// Results are owned by the caller, even on cache hits.
		return slices.Clone(p.lines[offset : offset+length])
	}
	out := make([]DiffLine, 0, length)
	if offset < p.oldCount {
		out = appendPageLines(out, fc.OldContent, "deletion", offset, length)
	}
	return appendPageLines(out, fc.NewContent, "addition", max(0, offset-p.oldCount), length)
}

func appendPageLines(out []DiffLine, text, kind string, skip, length int) []DiffLine {
	for i := 0; text != "" && len(out) < length; i++ {
		line, rest, hasNewline := strings.Cut(text, "\n")
		text = rest
		if i < skip {
			continue
		}
		if hasNewline {
			line = strings.TrimSuffix(line, "\r")
		}
		out = append(out, DiffLine{Kind: kind, LineNumber: i + 1, Text: truncateDiffLine(line)})
	}
	return out
}

// computeLineDiff is called only for inputs with at most 3600 combined
// lines, so a compact contiguous uint16 matrix holds every LCS length.
func computeLineDiff(oldLines, newLines []string) ([]DiffLine, int, int) {
	m, n := len(oldLines), len(newLines)
	stride := n + 1
	dp := make([]uint16, (m+1)*stride)
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			idx := i*stride + j
			if oldLines[i] == newLines[j] {
				dp[idx] = dp[idx+stride+1] + 1
			} else {
				dp[idx] = max(dp[idx+stride], dp[idx+1])
			}
		}
	}
	out := make([]DiffLine, 0, m+n)
	var added, deleted int
	i, j := 0, 0
	for i < m || j < n {
		var dl DiffLine
		switch {
		case i < m && j < n && oldLines[i] == newLines[j]:
			dl = DiffLine{Kind: "context", LineNumber: j + 1, Text: truncateDiffLine(newLines[j])}
			i++
			j++
		case j < n && (i == m || dp[i*stride+j+1] >= dp[(i+1)*stride+j]):
			dl = DiffLine{Kind: "addition", LineNumber: j + 1, Text: truncateDiffLine(newLines[j])}
			added++
			j++
		default:
			dl = DiffLine{Kind: "deletion", LineNumber: i + 1, Text: truncateDiffLine(oldLines[i])}
			deleted++
			i++
		}
		out = append(out, dl)
	}
	return out, added, deleted
}

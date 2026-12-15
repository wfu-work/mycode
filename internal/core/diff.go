package core

import (
	"fmt"
	"path/filepath"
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
			// Still accumulate exact repository-wide +/- stats without allocating line slices.
			_, added, deleted, _ := computeLineDiffRange(splitLines(ch.OldContent), splitLines(ch.NewContent), 0, 0)
			totalAdd += added
			totalDel += deleted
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
	oldLines := splitLines(fc.OldContent)
	newLines := splitLines(fc.NewContent)

	diffLines, added, deleted, totalLines := computeLineDiffRange(oldLines, newLines, offset, limit)

	oldCount := len(oldLines)
	newCount := len(newLines)
	hunk := fmt.Sprintf("@@ -1,%d +1,%d @@ %s", oldCount, newCount, fc.Path)

	return DiffFile{
		ID:         id,
		Name:       fc.Name,
		Path:       fc.Path,
		ChangeKind: fc.ChangeKind,
		Added:      added,
		Deleted:    deleted,
		HunkHeader: hunk,
		Lines:      diffLines,
		TotalLines: totalLines,
		Truncated:  offset+len(diffLines) < totalLines,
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

// computeLineDiffRange produces a clean LCS-based unified line diff for normal files
// and an O(limit)-memory fallback for huge or untracked files (including 0*N cases).
func computeLineDiffRange(oldLines, newLines []string, offset, limit int) ([]DiffLine, int, int, int) {
	m, n := len(oldLines), len(newLines)
	// Fast path when only counting stats / metadata (limit == 0) on large or one-sided files.
	if m == 0 || n == 0 || m*n > 400_000 || m+n > MaxDiffLinesPerFile*3 {
		return fallbackLineDiffRange(oldLines, newLines, offset, limit)
	}

	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	var out []DiffLine
	if limit > 0 {
		out = make([]DiffLine, 0, min(limit, m+n))
	}
	var added, deleted, total int
	i, j := 0, 0
	for i < m || j < n {
		var dl DiffLine
		switch {
		case i < m && j < n && oldLines[i] == newLines[j]:
			dl = DiffLine{Kind: "context", LineNumber: j + 1, Text: truncateDiffLine(newLines[j])}
			i++
			j++
		case j < n && (i == m || dp[i][j+1] >= dp[i+1][j]):
			dl = DiffLine{Kind: "addition", LineNumber: j + 1, Text: truncateDiffLine(newLines[j])}
			added++
			j++
		default:
			dl = DiffLine{Kind: "deletion", LineNumber: i + 1, Text: truncateDiffLine(oldLines[i])}
			deleted++
			i++
		}
		if limit > 0 && total >= offset && len(out) < limit {
			out = append(out, dl)
		}
		total++
	}
	return out, added, deleted, total
}

func fallbackLineDiffRange(oldLines, newLines []string, offset, limit int) ([]DiffLine, int, int, int) {
	m, n := len(oldLines), len(newLines)
	total := m + n
	if limit <= 0 || offset >= total || offset >= MaxDiffPagedWindow {
		return nil, n, m, total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	if end > MaxDiffPagedWindow {
		end = MaxDiffPagedWindow
	}
	if end <= offset {
		return nil, n, m, total
	}
	out := make([]DiffLine, 0, end-offset)
	for idx := offset; idx < end; idx++ {
		if idx < m {
			out = append(out, DiffLine{Kind: "deletion", LineNumber: idx + 1, Text: truncateDiffLine(oldLines[idx])})
		} else {
			ni := idx - m
			out = append(out, DiffLine{Kind: "addition", LineNumber: ni + 1, Text: truncateDiffLine(newLines[ni])})
		}
	}
	return out, n, m, total
}

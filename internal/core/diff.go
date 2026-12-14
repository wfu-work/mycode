package core

import (
	"fmt"
	"path/filepath"
	"strings"

	"mycode/internal/git"
)

// BuildDiffFiles converts raw git.FileChange records into structured DiffFiles
// with sequential IDs and aggregated added/deleted line counts.
func BuildDiffFiles(idPrefix string, changes []git.FileChange) ([]DiffFile, int, int) {
	if idPrefix == "" {
		idPrefix = "df"
	}
	diffs := make([]DiffFile, 0, len(changes))
	totalAdd, totalDel := 0, 0
	for i, ch := range changes {
		df := BuildDiffFile(fmt.Sprintf("%s-%d", idPrefix, i+1), ch)
		totalAdd += df.Added
		totalDel += df.Deleted
		diffs = append(diffs, df)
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
	oldLines := splitLines(fc.OldContent)
	newLines := splitLines(fc.NewContent)

	diffLines, added, deleted := computeLineDiff(oldLines, newLines)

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
	}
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

// computeLineDiff produces a clean LCS-based unified line diff with a bounded
// fallback for very large files so mobile diff inspection never stalls CPU/RAM.
func computeLineDiff(oldLines, newLines []string) ([]DiffLine, int, int) {
	// Guard against O(N*M) memory explosion on giant generated files.
	if len(oldLines)*len(newLines) > 400_000 {
		return fallbackLineDiff(oldLines, newLines)
	}

	m, n := len(oldLines), len(newLines)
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
	var added, deleted int
	i, j := 0, 0
	for i < m || j < n {
		switch {
		case i < m && j < n && oldLines[i] == newLines[j]:
			out = append(out, DiffLine{Kind: "context", LineNumber: j + 1, Text: newLines[j]})
			i++
			j++
		case j < n && (i == m || dp[i][j+1] >= dp[i+1][j]):
			out = append(out, DiffLine{Kind: "addition", LineNumber: j + 1, Text: newLines[j]})
			added++
			j++
		default:
			out = append(out, DiffLine{Kind: "deletion", LineNumber: i + 1, Text: oldLines[i]})
			deleted++
			i++
		}
	}
	return out, added, deleted
}

func fallbackLineDiff(oldLines, newLines []string) ([]DiffLine, int, int) {
	const capLines = 400
	var out []DiffLine
	for i, l := range oldLines {
		if i >= capLines {
			break
		}
		out = append(out, DiffLine{Kind: "deletion", LineNumber: i + 1, Text: l})
	}
	for i, l := range newLines {
		if i >= capLines {
			break
		}
		out = append(out, DiffLine{Kind: "addition", LineNumber: i + 1, Text: l})
	}
	return out, len(newLines), len(oldLines)
}

package git

import (
	"context"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// WorktreeOverlap describes uncommitted edits to one repository-relative path.
// Lines counts shared original lines only when both edits have the same base.
type WorktreeOverlap struct {
	Left, Right, Path string
	Lines             int
}

// WorktreeOverlaps returns shared paths in lexical order for checkouts of
// one repository. Missing worktrees don't prevent checking the other pairs.
func WorktreeOverlaps(ctx context.Context, dirs []string) []WorktreeOverlap {
	type change struct {
		dir     string
		tracked bool
		edits   editRanges
	}
	files := make(map[string][]change)
	var shared []string
	seen := make(map[string]bool)
	for _, dir := range dirs {
		if ctx.Err() != nil {
			return nil
		}
		root, err := filepath.EvalSymlinks(expandHome(dir))
		if err != nil || seen[root] {
			continue
		}
		seen[root] = true
		// NUL separators preserve unusual file names. Treat a rename as a
		// delete and an add so edits at either end can be noticed.
		status, err := runGit(ctx, root, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all")
		if err != nil {
			continue
		}
		for entry := range strings.SplitSeq(status, "\x00") {
			if len(entry) < 4 {
				continue
			}
			path := entry[3:]
			// A staged deletion and its untracked replacement can share a path.
			if edits := files[path]; len(edits) > 0 && edits[len(edits)-1].dir == dir {
				continue
			}
			tracked := strings.ContainsAny(entry[:2], "MD")
			files[path] = append(files[path], change{dir: dir, tracked: tracked})
			if len(files[path]) == 2 {
				shared = append(shared, strings.Clone(path))
			}
		}
	}

	var overlaps []WorktreeOverlap
	// Keep a large refactor from spawning a git diff for every shared file.
	// All shared paths still get a warning.
	budget := 8
	slices.Sort(shared)
	for _, path := range shared {
		if ctx.Err() != nil {
			return nil
		}
		changes := files[path]
		for i := range changes {
			c := &changes[i]
			if !c.tracked || budget == 0 || ctx.Err() != nil {
				continue
			}
			budget--
			patch, err := runGit(ctx, expandHome(c.dir), "--no-optional-locks", "--literal-pathspecs", "diff",
				"--no-ext-diff", "--no-textconv", "--no-renames", "--no-color", "--full-index", "--unified=0", "--inter-hunk-context=0", "HEAD", "--", path)
			if err == nil {
				c.edits = parseEditRanges(patch)
			}
		}
		for i, left := range changes {
			for _, right := range changes[i+1:] {
				overlaps = append(overlaps, WorktreeOverlap{left.dir, right.dir, path, overlapLines(left.edits, right.edits)})
			}
		}
	}
	return overlaps
}

type editRanges struct {
	base  string
	spans [][2]int
}

var (
	oldBlob = regexp.MustCompile(`(?m)^index ([0-9a-f]+)\.\.`)
	oldHunk = regexp.MustCompile(`(?m)^@@ -([0-9]+)(?:,([0-9]+))? [+]`)
)

func parseEditRanges(patch string) editRanges {
	index := oldBlob.FindStringSubmatch(patch)
	if index == nil || strings.Trim(index[1], "0") == "" {
		return editRanges{}
	}
	r := editRanges{base: strings.Clone(index[1])}
	for _, match := range oldHunk.FindAllStringSubmatch(patch, -1) {
		start, _ := strconv.Atoi(match[1])
		count := 1
		if match[2] != "" {
			count, _ = strconv.Atoi(match[2])
		}
		if count > 0 {
			r.spans = append(r.spans, [2]int{start, start + count})
		}
	}
	return r
}

func overlapLines(a, b editRanges) int {
	if a.base == "" || a.base != b.base {
		return 0
	}
	// Zero-context hunks are sorted and disjoint. Insertions consume no
	// original lines, so they cannot inflate the intersection.
	total := 0
	for len(a.spans) != 0 && len(b.spans) != 0 {
		x, y := a.spans[0], b.spans[0]
		total += max(0, min(x[1], y[1])-max(x[0], y[0]))
		if x[1] < y[1] {
			a.spans = a.spans[1:]
		} else {
			b.spans = b.spans[1:]
		}
	}
	return total
}

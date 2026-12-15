package core

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"mycode/internal/git"
)

// DiffSource captures worktree metadata under the owning host's lock. The
// expensive Git and line-diff operations then run outside the lock/UI thread.
type DiffSource struct {
	Path, BaseBranch, IDPrefix string
	NonGit                     bool
	SubRepos                   []string
}

func (src DiffSource) Changes(ctx context.Context) ([]git.FileChange, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(src.Path) == "" || (src.NonGit && len(src.SubRepos) == 0) {
		return nil, nil
	}
	return FetchWorktreeChanges(ctx, src.Path, src.BaseBranch, src.NonGit, src.SubRepos)
}

// FilePreview preserves the desktop preview size for non-paginated requests.
func (src DiffSource) FilePreview(ctx context.Context, relPath string) (DiffFile, error) {
	return src.fileRange(ctx, relPath, 0, MaxDiffLinesPerFile)
}

// FilePage always pages the original file, even beyond inline preview budgets.
func (src DiffSource) FilePage(ctx context.Context, relPath string, offset, limit int) (DiffFile, error) {
	if limit <= 0 || limit > MaxDiffPageLines {
		limit = MaxDiffPageLines
	}
	return src.fileRange(ctx, relPath, max(0, offset), limit)
}

func (src DiffSource) fileRange(ctx context.Context, relPath string, offset, limit int) (DiffFile, error) {
	cleaned, err := NormalizeDiffRelPath(relPath)
	if err != nil {
		return DiffFile{}, err
	}
	changes, err := src.Changes(ctx)
	if err != nil {
		return DiffFile{}, err
	}
	for i, change := range changes {
		if filepath.ToSlash(filepath.Clean(change.Path)) == cleaned {
			return BuildDiffFileRange(fmt.Sprintf("%s-%d", src.IDPrefix, i+1), change, offset, limit), nil
		}
	}
	return DiffFile{}, fmt.Errorf("file %q not found in thread diffs", cleaned)
}

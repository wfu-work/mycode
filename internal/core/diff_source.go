package core

import (
	"context"
	"fmt"
	"os"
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
	entries, err := src.entries(ctx)
	if err != nil {
		return nil, err
	}
	return loadDiffEntries(ctx, entries)
}

var baseBlobs = diffCache[string]{budget: 12 << 20}

// Each request needs a status started after it arrived. A previous Git
// process may have already scanned a file edited before this request.
// Immutable base blobs and content-keyed line plans can still be shared.
func worktreeStatus(ctx context.Context, dir string) ([]git.WorktreeEntry, error) {
	if err := AcquireDiffWorker(ctx); err != nil {
		return nil, err
	}
	defer ReleaseDiffWorker()
	entries, err := git.WorktreeStatus(ctx, dir)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return entries, err
}

func (src DiffSource) entries(ctx context.Context) ([]git.WorktreeEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(src.Path) == "" || (src.NonGit && len(src.SubRepos) == 0) {
		return nil, nil
	}
	if !src.NonGit {
		return worktreeStatus(ctx, src.Path)
	}
	root := expandHomeDir(src.Path)
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("workspace directory not found: %s", root)
	}
	var entries []git.WorktreeEntry
	for _, rel := range src.SubRepos {
		prefix := strings.Trim(filepath.ToSlash(strings.TrimSpace(rel)), "/")
		if prefix == "" || !filepath.IsLocal(prefix) {
			continue
		}
		sub, err := worktreeStatus(ctx, filepath.Join(root, filepath.FromSlash(prefix)))
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue // a removed sub-repo must not hide other projects
		}
		for _, entry := range sub {
			entry.Path = prefix + "/" + entry.Path
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

func loadDiffEntries(ctx context.Context, entries []git.WorktreeEntry) ([]git.FileChange, error) {
	if len(entries) == 0 {
		return nil, ctx.Err()
	}
	if err := AcquireDiffWorker(ctx); err != nil {
		return nil, err
	}
	defer ReleaseDiffWorker()
	var blobs git.WorktreeBlobs
	defer blobs.Close()
	changes := make([]git.FileChange, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var old string
		if oid := entry.BlobID(); oid != "" {
			var err error
			old, err = baseBlobs.get(ctx, strings.Clone(oid), func() (string, int, error) {
				blob, err := blobs.ReadBase(ctx, entry)
				return blob, len(blob), err
			})
			if err != nil {
				return nil, err
			}
		}
		changes = append(changes, git.FileChange{Path: entry.Path, Name: filepath.Base(entry.Path), ChangeKind: entry.ChangeKind, OldContent: old, NewContent: entry.ReadCurrent()})
	}
	return changes, ctx.Err()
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
	entries, err := src.entries(ctx)
	if err != nil {
		return DiffFile{}, err
	}
	for i, entry := range entries {
		if filepath.ToSlash(filepath.Clean(entry.Path)) == cleaned {
			// Keep IDs consistent with the full snapshot without opening siblings.
			changes, err := loadDiffEntries(ctx, entries[i:i+1])
			if err != nil {
				return DiffFile{}, err
			}
			return BuildDiffFileRange(fmt.Sprintf("%s-%d", src.IDPrefix, i+1), changes[0], offset, limit), nil
		}
	}
	return DiffFile{}, fmt.Errorf("file %q not found in thread diffs", cleaned)
}

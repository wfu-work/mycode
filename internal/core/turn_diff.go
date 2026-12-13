package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"time"

	"mycode/internal/git"
)

// Share a single bounded worker budget across headless refreshes, desktop UI
// refreshes, remote requests, and turn baselines so concurrent git subprocesses
// never saturate CPU/disk I/O.
var diffWorkers = make(chan struct{}, 4)

// AcquireDiffWorker reserves one slot from the shared Git diff worker pool.
func AcquireDiffWorker(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case diffWorkers <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ReleaseDiffWorker returns a slot previously obtained from AcquireDiffWorker.
func ReleaseDiffWorker() { <-diffWorkers }

// NormalizeDiffRelPath validates and normalizes a workspace-relative diff path,
// rejecting empty or traversal paths.
func NormalizeDiffRelPath(relPath string) (string, error) {
	cleaned := filepath.ToSlash(filepath.Clean(strings.TrimSpace(relPath)))
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "..") || strings.HasPrefix(cleaned, "/") {
		return "", ErrInvalidFilePath
	}
	return cleaned, nil
}

// FetchWorktreeChanges reads live Git file changes for a single-repo worktree
// or a multi-repo parent folder under the shared diff worker budget.
func FetchWorktreeChanges(ctx context.Context, wtPath, baseBranch string, isMultiRepo bool, subRepos []string) ([]git.FileChange, error) {
	if err := AcquireDiffWorker(ctx); err != nil {
		return nil, err
	}
	defer ReleaseDiffWorker()
	if isMultiRepo {
		return git.MultiRepoStatusAndDiffs(ctx, wtPath, subRepos)
	}
	return git.StatusAndDiffs(ctx, wtPath, baseBranch)
}

// TurnDiffBaseline captures the pre-turn Git state of a worktree so post-turn
// attribution isolates edits and local commits authored during that turn.
type TurnDiffBaseline struct {
	Head        string
	ReflogCount int
	StartedAt   time.Time
	Snap        map[string]string
	Valid       bool
}

// CaptureTurnDiffBaseline snapshots the worktree's pre-turn HEAD, reflog depth,
// and uncommitted content hashes without blocking if Git is unavailable.
func CaptureTurnDiffBaseline(ctx context.Context, wtPath, baseBranch string, isMultiRepo bool, subRepos []string, startedAt time.Time) TurnDiffBaseline {
	baseline := TurnDiffBaseline{StartedAt: startedAt}
	if strings.TrimSpace(wtPath) == "" {
		return baseline
	}
	if AcquireDiffWorker(ctx) != nil {
		return baseline
	}
	defer ReleaseDiffWorker()
	if isMultiRepo {
		if changes, err := git.MultiRepoStatusAndDiffs(ctx, wtPath, subRepos); err == nil {
			baseline.Snap = FileChangesSnapshot(changes)
			baseline.Valid = true
		}
		return baseline
	}
	baseline.Head = git.HeadSHA(ctx, wtPath)
	baseline.ReflogCount = git.HeadReflogCount(ctx, wtPath)
	if changes, err := git.StatusAndDiffs(ctx, wtPath, baseBranch); err == nil {
		baseline.Snap = FileChangesSnapshot(changes)
		baseline.Valid = true
	}
	return baseline
}

type commitSpan struct {
	from string
	to   string
}

// ComputeTurnChanges derives the exact file changes produced by a turn.
//
// When HEAD moved during the turn, it inspects HEAD's reflog transitions instead
// of blindly diffing beforeHead..HEAD: fast-forward merges, pulls, checkouts,
// resets, and rebases advance HEAD without local authoring and must not
// attribute upstream commits to the turn's Changed Files summary.
func ComputeTurnChanges(ctx context.Context, wtPath string, base TurnDiffBaseline, afterChanges []git.FileChange) []git.FileChange {
	afterHead := git.HeadSHA(ctx, wtPath)
	if afterHead == base.Head {
		return FilterChangedFromBaseline(base.Snap, afterChanges)
	}

	afterReflogCount := git.HeadReflogCount(ctx, wtPath)
	if afterReflogCount > base.ReflogCount {
		entries := git.HeadReflogRecent(ctx, wtPath, afterReflogCount-base.ReflogCount)
		if len(entries) > 0 && entries[len(entries)-1].SHA == afterHead {
			spans := extractLocalCommitSpans(base.Head, entries)
			if len(spans) == 0 {
				// HEAD only moved via upstream sync / branch switch / reset / rebase.
				// Still surface any uncommitted edits authored after the sync.
				return FilterChangedFromBaseline(base.Snap, afterChanges)
			}
			return diffLocalCommitSpans(ctx, wtPath, spans, afterHead, base.Snap, afterChanges)
		}
	}

	// Fallback when reflogs are disabled (core.logAllRefUpdates=false): avoid
	// attributing pre-existing upstream commits whose committer timestamp
	// predates the turn.
	if afterCT, ok := git.CommitTimestamp(ctx, wtPath, afterHead); ok && !base.StartedAt.IsZero() && afterCT < base.StartedAt.Unix()-1 {
		return FilterChangedFromBaseline(base.Snap, afterChanges)
	}
	ref := base.Head
	if ref == "" {
		ref = git.EmptyTreeSHA
	}
	committed, err := git.DiffSinceRef(ctx, wtPath, ref)
	if err != nil {
		return FilterChangedFromBaseline(base.Snap, afterChanges)
	}
	return filterUnchangedPreexistingDirty(committed, base.Snap, afterChanges)
}

func extractLocalCommitSpans(beforeHead string, entries []git.ReflogEntry) []commitSpan {
	var spans []commitSpan
	prevSHA := beforeHead
	for _, e := range entries {
		if git.IsLocalCommitReflog(e.Subject) {
			from := prevSHA
			if from == "" {
				from = git.EmptyTreeSHA
			}
			if len(spans) > 0 && spans[len(spans)-1].to == prevSHA {
				spans[len(spans)-1].to = e.SHA
			} else {
				spans = append(spans, commitSpan{from: from, to: e.SHA})
			}
		}
		prevSHA = e.SHA
	}
	return spans
}

func diffLocalCommitSpans(ctx context.Context, wtPath string, spans []commitSpan, afterHead string, beforeSnap map[string]string, afterChanges []git.FileChange) []git.FileChange {
	// Common case: one contiguous local-commit span ending at HEAD (covers
	// single/multi commit, amend, pull-then-commit, and commit+uncommitted edit).
	if len(spans) == 1 && spans[0].to == afterHead {
		committed, err := git.DiffSinceRef(ctx, wtPath, spans[0].from)
		if err != nil {
			return FilterChangedFromBaseline(beforeSnap, afterChanges)
		}
		return filterUnchangedPreexistingDirty(committed, beforeSnap, afterChanges)
	}

	// Mixed sequence (e.g. local commit followed by upstream merge/checkout):
	// diff each local span independently so intervening upstream commits stay excluded.
	byPath := make(map[string]git.FileChange)
	var order []string
	upsert := func(list []git.FileChange) {
		for _, ch := range list {
			if _, exists := byPath[ch.Path]; !exists {
				order = append(order, ch.Path)
			}
			byPath[ch.Path] = ch
		}
	}

	endedAtHead := false
	for i, sp := range spans {
		if i == len(spans)-1 && sp.to == afterHead {
			endedAtHead = true
			if committed, err := git.DiffSinceRef(ctx, wtPath, sp.from); err == nil {
				upsert(filterUnchangedPreexistingDirty(committed, beforeSnap, afterChanges))
			}
			continue
		}
		if committed, err := git.DiffBetweenRefs(ctx, wtPath, sp.from, sp.to); err == nil {
			upsert(committed)
		}
	}
	if !endedAtHead {
		upsert(FilterChangedFromBaseline(beforeSnap, afterChanges))
	}

	out := make([]git.FileChange, 0, len(order))
	for _, p := range order {
		out = append(out, byPath[p])
	}
	return out
}

// FilterChangedFromBaseline returns only the entries in afterChanges whose path
// or content signature changed relative to beforeSnap.
func FilterChangedFromBaseline(beforeSnap map[string]string, afterChanges []git.FileChange) []git.FileChange {
	changedSet := make(map[string]struct{})
	for _, p := range diffChangedPaths(beforeSnap, afterChanges) {
		changedSet[p] = struct{}{}
	}
	var out []git.FileChange
	for _, ch := range afterChanges {
		if _, ok := changedSet[ch.Path]; ok {
			out = append(out, ch)
		}
	}
	return out
}

// filterUnchangedPreexistingDirty excludes files that were already dirty before
// the turn AND remain uncommitted with the exact same content signature after
// the turn (so unrelated pre-existing edits aren't swept into a committed turn).
func filterUnchangedPreexistingDirty(committed []git.FileChange, beforeSnap map[string]string, afterChanges []git.FileChange) []git.FileChange {
	if len(beforeSnap) == 0 || len(afterChanges) == 0 {
		return committed
	}
	stillUnchanged := make(map[string]struct{})
	for _, ch := range afterChanges {
		if prevSig, existed := beforeSnap[ch.Path]; existed && fileChangeSignature(ch) == prevSig {
			stillUnchanged[ch.Path] = struct{}{}
		}
	}
	if len(stillUnchanged) == 0 {
		return committed
	}
	out := make([]git.FileChange, 0, len(committed))
	for _, ch := range committed {
		if _, skip := stillUnchanged[ch.Path]; !skip {
			out = append(out, ch)
		}
	}
	return out
}

func fileChangeSignature(ch git.FileChange) string {
	h := sha256.New()
	_, _ = h.Write([]byte(ch.ChangeKind))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(ch.OldContent))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(ch.NewContent))
	return hex.EncodeToString(h.Sum(nil))
}

// FileChangesSnapshot hashes each file change's kind and old/new content by path.
func FileChangesSnapshot(changes []git.FileChange) map[string]string {
	snap := make(map[string]string, len(changes))
	for _, ch := range changes {
		snap[ch.Path] = fileChangeSignature(ch)
	}
	return snap
}

func diffChangedPaths(before map[string]string, after []git.FileChange) []string {
	var changed []string
	for _, ch := range after {
		sig := fileChangeSignature(ch)
		if prev, ok := before[ch.Path]; !ok || prev != sig {
			changed = append(changed, ch.Path)
		}
	}
	return changed
}

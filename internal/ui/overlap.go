package mycodeui

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mycode/internal/git"
)

type overlapState struct {
	byRepo   map[string][]git.WorktreeOverlap
	nextIdle time.Time
	timer    *time.Timer
	cancel   context.CancelFunc
	closed   bool
}

func (a *App) StartOverlapPolling() {
	if a.Win == nil || a.overlaps.closed {
		return
	}
	a.pollOverlaps()
	a.overlaps.timer = time.AfterFunc(5*time.Second, func() { a.Win.Update(a.StartOverlapPolling) })
}

func (a *App) stopOverlapPolling() {
	a.overlaps.closed = true
	if a.overlaps.timer != nil {
		a.overlaps.timer.Stop()
	}
	if a.overlaps.cancel != nil {
		a.overlaps.cancel()
	}
}

func (a *App) overlapTargets(includeIdle bool) map[string][]string {
	dirs := make(map[string][]string)
	active := make(map[string]bool)
	for _, th := range a.Threads {
		if !th.hasWorkspaceDir() || th.WorktreeCreating || th.IsDemo || a.isRemovingWorktree(th) {
			continue
		}
		id := th.RepoID
		repo := a.repoByID(id)
		if repo == nil || repo.IsDemo || !repo.isGitRepo() {
			continue
		}
		dirs[id] = append(dirs[id], filepath.Clean(expandHome(th.WorktreePath)))
		if th.Status == StatusRunning || th.RunHandle != nil || th.AgentTerm != nil {
			active[id] = true
		}
	}
	for id, paths := range dirs {
		slices.Sort(paths)
		dirs[id] = slices.Compact(paths)
		if len(dirs[id]) < 2 || (!includeIdle && !active[id]) {
			delete(dirs, id)
		}
	}
	return dirs
}

// Read live status separately from turn history: an in-progress edit may not
// have a chat card yet, and a completed turn can contain already committed files.
func (a *App) pollOverlaps() {
	state := &a.overlaps
	if state.closed || state.cancel != nil {
		return
	}
	full := !time.Now().Before(state.nextIdle)
	targets := a.overlapTargets(full)
	if full {
		state.nextIdle = time.Now().Add(30 * time.Second)
		for id := range state.byRepo {
			if targets[id] == nil {
				delete(state.byRepo, id)
				bumpSig(a.sig.overlapRev)
			}
		}
	}
	if len(targets) == 0 {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	state.cancel = cancel
	go func() {
		defer cancel()
		results := make(map[string][]git.WorktreeOverlap)
		for id, dirs := range targets {
			if ctx.Err() != nil {
				return
			}
			scan, stop := context.WithTimeout(ctx, 10*time.Second)
			matches := git.WorktreeOverlaps(scan, dirs)
			if scan.Err() == nil {
				results[id] = matches
			}
			stop()
		}
		a.postOnUI(func() {
			state.cancel = nil
			if state.closed {
				return
			}
			current := a.overlapTargets(true)
			changed := false
			for id, matches := range results {
				if !slices.Equal(current[id], targets[id]) || slices.Equal(state.byRepo[id], matches) {
					continue
				}
				if state.byRepo == nil {
					state.byRepo = make(map[string][]git.WorktreeOverlap)
				}
				state.byRepo[id] = matches
				changed = true
			}
			if changed && a.canSyncSignals() {
				bumpSig(a.sig.overlapRev)
			}
		})
	}()
}

// More than one conversation can use the checkout. In that case the branch
// identifies the edits without guessing which conversation made them.
func (a *App) overlapTask(repoID, dir string) string {
	var first *Thread
	for _, th := range a.Threads {
		if th.RepoID != repoID || !th.hasWorkspaceDir() || th.WorktreeCreating || th.IsDemo || a.isRemovingWorktree(th) || filepath.Clean(expandHome(th.WorktreePath)) != dir {
			continue
		}
		if first != nil {
			if first.Branch != "" {
				return first.Branch
			}
			return filepath.Base(dir)
		}
		first = th
	}
	if first == nil {
		return ""
	}
	if title := first.displayTitle(); title != "" {
		return title
	}
	return filepath.Base(dir)
}

func (a *App) overlapWarning(th *Thread, path string) string {
	if !th.hasWorkspaceDir() || th.IsDemo || th.WorktreeCreating || len(a.overlaps.byRepo[th.RepoID]) == 0 || a.isRemovingWorktree(th) {
		return ""
	}
	matches := a.overlaps.byRepo[th.RepoID]
	if path != "" {
		// The diff inspector asks once per file. Jump to that path in the
		// sorted scan instead of walking the full result for every row.
		i, found := slices.BinarySearchFunc(matches, path, func(m git.WorktreeOverlap, path string) int {
			return strings.Compare(m.Path, path)
		})
		if !found {
			return ""
		}
		matches = matches[i:]
	}
	dir := filepath.Clean(expandHome(th.WorktreePath))
	var notices []string
	for _, match := range matches {
		if path != "" && match.Path != path {
			break
		}
		other := match.Left
		if dir == match.Left {
			other = match.Right
		} else if dir != match.Right {
			continue
		}
		task := a.overlapTask(th.RepoID, other)
		if task == "" {
			continue
		}
		if len(notices) == 4 {
			notices = append(notices, "…")
			break
		}
		text := a.tf("overlap.file", map[string]any{"file": match.Path, "task": task})
		if match.Lines == 1 {
			text += " · " + a.t("overlap.line")
		} else if match.Lines > 1 {
			text += " · " + a.tf("overlap.lines", map[string]any{"count": match.Lines})
		}
		notices = append(notices, text)
	}
	return strings.Join(notices, "\n")
}

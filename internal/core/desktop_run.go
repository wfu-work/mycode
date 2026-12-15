package core

import (
	"errors"
	"path/filepath"
)

// A background handle is cleared by the desktop only after it has consumed
// the daemon's journal. The standalone engine cannot tell if that turn is
// still writing, waiting for input or finished but not yet acknowledged.
var ErrDesktopRunPending = errors.New("a desktop background run is pending. Reopen the desktop app to finish recovery, then reload the standalone service")

func (th *Thread) hasDesktopRun() bool {
	for i := range th.Messages {
		if th.Messages[i].BackgroundRun != nil {
			return true
		}
	}
	return false
}

// Check all threads sharing a path before changing or removing the worktree.
// Quick chats intentionally have no path and are independent of one another.
func (e *Engine) desktopOwnsWorktreeLocked(path string) bool {
	if path == "" {
		return false
	}
	path = filepath.Clean(expandHomeDir(path))
	for _, other := range e.threads {
		if other.WorktreePath != "" && filepath.Clean(expandHomeDir(other.WorktreePath)) == path && other.hasDesktopRun() {
			return true
		}
	}
	return false
}

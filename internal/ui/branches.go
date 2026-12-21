package mycodeui

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"mycode/internal/git"
)

// One snapshot per checkout, shared by conversations and split panes. A
// multi-repo folder uses the same snapshots as its individually opened repos.
type checkoutBranches struct {
	list               git.BranchList
	err                error
	checked            time.Time
	loading, switching bool
	generation         uint64
	rev                *ui.Signal[int]
}

type branchTarget struct {
	dir, rel string
	state    *checkoutBranches
}

func checkoutDir(path string) string { return filepath.Clean(expandHome(path)) }

func (a *App) branchTargets(th *Thread) []branchTarget {
	if !th.hasWorkspaceDir() || th.WorktreeCreating {
		return nil
	}
	repo := a.repoByID(th.RepoID)
	if repo == nil || repo.NonGit && !repo.isMultiRepo() {
		return nil
	}
	root := checkoutDir(th.WorktreePath)
	rels := []string{""}
	if repo.isMultiRepo() {
		rels = repo.SubRepos
	}
	if a.checkouts == nil {
		a.checkouts = make(map[string]*checkoutBranches)
	}
	var targets []branchTarget
	for _, rel := range rels {
		if rel != "" && !filepath.IsLocal(rel) {
			continue
		}
		dir := filepath.Join(root, filepath.FromSlash(rel))
		s := a.checkouts[dir]
		if s == nil {
			s = &checkoutBranches{}
			a.checkouts[dir] = s
		}
		targets = append(targets, branchTarget{dir, rel, s})
	}
	return targets
}

func (a *App) refreshVisibleBranches() {
	for _, pane := range a.Panes {
		if tab := pane.currentTab(); tab != nil {
			th := a.threadByID(tab.ThreadID)
			if th != nil && !th.IsDemo {
				for _, target := range a.branchTargets(th) {
					a.readCheckout(target)
				}
			}
		}
	}
}

var branchReaders = make(chan struct{}, 4)

func (a *App) readCheckout(target branchTarget) {
	s := target.state
	if s.loading || s.switching {
		return
	}
	s.loading = true
	generation := s.generation
	go func() {
		branchReaders <- struct{}{}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		list, err := git.ReadBranches(ctx, target.dir)
		cancel()
		<-branchReaders
		a.postOnUI(func() {
			s.loading = false
			if !s.switching && generation == s.generation {
				a.applyCheckout(target, list, err, false)
			}
		})
	}()
}

// A selection is local to the checkout that supplied the row, even if focus
// moves before Git returns. Re-read HEAD on failure as hooks can move it.
func (a *App) switchCheckout(th *Thread, target branchTarget, b git.Branch) {
	s := target.state
	if s.switching || b.InUse || (b.Remote == "" && b.Name == s.list.Current) {
		return
	}
	if th.IsDemo || a.threadByID(th.ID) != th || !a.threadUsesCheckout(th, target.dir) {
		return
	}
	for _, other := range a.Threads {
		if !a.threadUsesCheckout(other, target.dir) {
			continue
		}
		if busy, _ := threadActiveRun(other); busy || other.Status == StatusRunning || other.Status == StatusWaiting || other.WorktreeCreating || a.isRemovingWorktree(other) {
			a.toast(a.t("branch.busy"))
			return
		}
	}
	// Invalidate an older menu refresh even if it returns after the switch.
	s.generation++
	s.switching = true
	bumpSig(s.rev)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		switchErr := git.SwitchBranch(ctx, target.dir, b)
		cancel()
		ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
		list, err := git.ReadBranches(ctx, target.dir)
		cancel()
		a.postOnUI(func() {
			s.switching = false
			a.applyCheckout(target, list, err, switchErr == nil)
			switch {
			case errors.Is(switchErr, git.ErrBranchChanged):
				a.toast(a.t("branch.changed"))
			case switchErr != nil && strings.Contains(switchErr.Error(), "would be overwritten by checkout"):
				a.toast(a.t("branch.conflict"))
			case switchErr != nil:
				a.toast(a.tf("toast.gitError", map[string]any{"err": switchErr.Error()}))
			case err != nil:
				a.toast(a.tf("toast.gitError", map[string]any{"err": err.Error()}))
			default:
				a.toast(a.tf("branch.switched", map[string]any{"branch": list.Current}))
			}
		})
	}()
}

func (a *App) threadUsesCheckout(th *Thread, dir string) bool {
	if !th.hasWorkspaceDir() || th.IsDemo {
		return false
	}
	root := checkoutDir(th.WorktreePath)
	if dir == root {
		return true
	}
	if repo := a.repoByID(th.RepoID); repo != nil && repo.isMultiRepo() {
		for _, rel := range repo.SubRepos {
			if filepath.Join(root, filepath.FromSlash(rel)) == dir {
				return true
			}
		}
	}
	return false
}

func (a *App) applyCheckout(target branchTarget, list git.BranchList, err error, switched bool) {
	s := target.state
	s.checked, s.err = time.Now(), err
	defer bumpSig(s.rev)
	if err != nil {
		return
	}
	moved := switched || (s.list.Current != "" || s.list.Detached != "") && (s.list.Current != list.Current || s.list.Detached != list.Detached)
	s.list = list
	var locals []string
	for _, b := range list.Choices {
		if b.Remote == "" {
			locals = append(locals, b.Name)
		}
	}
	changed := false
	for _, th := range a.Threads {
		if th == nil || th.IsDemo || !th.hasWorkspaceDir() {
			continue
		}
		direct := checkoutDir(th.WorktreePath) == target.dir
		if !direct && (!moved || !a.threadUsesCheckout(th, target.dir)) {
			continue
		}
		if direct {
			if r := a.repoByID(th.RepoID); r != nil && !r.NonGit && len(locals) > 0 {
				r.Branches = locals
			}
		}
		updated := direct && th.Branch != list.Current
		if updated {
			th.Branch = list.Current
			bumpSig(th.sessionRev)
			changed = true
			key := threadWorktreeKey(th)
			if link := a.prs.worktrees[key]; link != nil && link.branch != list.Current {
				a.linkWorktreePR(th, link.slug, nil)
				a.markPR("")
			}
		}
		if moved || updated {
			if a.PreviewThreadID == th.ID {
				a.clearPreviewFile()
			}
			if a.ActiveThreadID == th.ID {
				a.ActiveFileIdx = 0
			}
			if a.Win != nil {
				a.refreshThreadDiffsAsync(th, nil, false)
			}
		}
	}
	if changed || moved {
		a.markChat()
		a.markSidebar()
		a.markDiff()
		if changed {
			a.SaveSettings()
		}
		if switched {
			a.discoverPRs("")
		}
	}
}

func (s *checkoutBranches) title(fallback string) string {
	if s.list.Detached != "" {
		return "HEAD · " + s.list.Detached
	}
	if s.list.Current != "" {
		return s.list.Current
	}
	return strings.TrimSpace(fallback)
}

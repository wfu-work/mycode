package mycodeui

import (
	"context"
	"strings"
	"time"

	"mycode/internal/git"
)

// Conversations share the checkout's current PR. CreatedPR on a message is a
// historical link and must survive switching branches or reusing a branch name.
type prWorktree struct {
	slug, branch, head string
	badge              *PRBadge
	next               time.Time
	cancel             context.CancelFunc
}

func (a *App) currentPR(th *Thread) *PRBadge {
	if th == nil {
		return nil
	}
	link := a.prs.worktrees[threadWorktreeKey(th)]
	if link == nil {
		return latestSessionPR(th)
	}
	if link.badge == nil || link.branch == "" || link.branch != th.Branch {
		return nil
	}
	return link.badge
}

// Drop a rejected association itself. A cache eviction must not resurrect a
// link to another fork, or a merged PR from an earlier use of this branch.
func (link *prWorktree) validate(pr git.PullRequest) {
	if link.badge == nil || pr.State == "" {
		return
	}
	if !prSourceMatches(link.slug, link.branch, link.badge.URL, pr) ||
		(pr.State != "OPEN" && link.head != "" && pr.HeadRefOID != "" && link.head != pr.HeadRefOID) {
		link.badge = nil
	}
}

func (a *App) setCheckoutBranch(key, branch string) (found, changed bool) {
	for _, th := range a.Threads {
		if threadWorktreeKey(th) != key {
			continue
		}
		found = true
		if th.Branch != branch {
			th.Branch = branch
			// CI polling also observes external checkouts while the window stays active.
			dir := checkoutDir(th.WorktreePath)
			if state := a.checkouts[dir]; state != nil && state.list.Current != branch {
				a.readCheckout(branchTarget{dir: dir, state: state})
			}
			changed = true
		}
	}
	return found, changed
}

func (a *App) discoverPRs(refreshRepoID string) {
	if a.prs.closed || (a.Win == nil && a.prs.find == nil) {
		return
	}
	seen := make(map[string]bool)
	for _, th := range a.Threads {
		if !th.hasWorkspaceDir() || th.WorktreeCreating || (th.IsDemo && a.prs.find == nil) {
			continue
		}
		key := threadWorktreeKey(th)
		if seen[key] {
			continue
		}
		repo := a.repoByID(th.RepoID)
		if repo == nil || !repo.isGitRepo() || !strings.EqualFold(repo.RemoteHost, "github.com") || repo.RemoteSlug == "" {
			continue
		}
		seen[key] = true
		if refreshRepoID != "" && refreshRepoID != th.RepoID {
			continue
		}
		link := a.prs.worktrees[key]
		if link == nil || link.slug != repo.RemoteSlug {
			link = a.linkWorktreePR(th, repo.RemoteSlug, latestSessionPR(th))
			a.markPR("")
		}
		if refreshRepoID != "" {
			link.next = time.Time{}
		}
		if link.cancel == nil {
			a.inspectPRBranch(th, link)
		}
	}
	for key, link := range a.prs.worktrees {
		if !seen[key] {
			if link.cancel != nil {
				link.cancel()
			}
			delete(a.prs.worktrees, key)
			a.markPR("")
		}
	}
}

func (a *App) linkWorktreePR(th *Thread, slug string, badge *PRBadge) *prWorktree {
	if a.prs.worktrees == nil {
		a.prs.slots = make(chan struct{}, 3)
		a.prs.worktrees = make(map[string]*prWorktree)
	}
	key := threadWorktreeKey(th)
	if old := a.prs.worktrees[key]; old != nil && old.cancel != nil {
		old.cancel()
	}
	link := &prWorktree{slug: slug, branch: th.Branch, badge: badge}
	a.prs.worktrees[key] = link
	return link
}

// Inspect local HEAD even when the next GitHub lookup isn't due. Checking out a
// different branch can leave the commit unchanged, including on detached HEAD.
func (a *App) inspectPRBranch(th *Thread, link *prWorktree) {
	key, dir := threadWorktreeKey(th), th.WorktreePath
	slots := a.prs.slots
	ctx, cancel := context.WithCancel(context.Background())
	link.cancel = cancel
	go func() {
		defer cancel()
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-ctx.Done():
			return
		}
		local, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		branch, head, err := git.CheckoutHead(local, dir)
		a.postOnUI(func() {
			if a.prs.closed || a.prs.worktrees[key] != link {
				return
			}
			link.cancel = nil
			if err != nil {
				return
			}
			if branch != link.branch {
				link.badge = nil
				link.next = time.Time{}
				a.markPR("")
			}
			if head != link.head {
				link.next = time.Time{}
			}
			link.branch, link.head = branch, head
			found, changed := a.setCheckoutBranch(key, branch)
			if changed {
				a.SaveSettings()
				a.Sync()
			}
			if !found || branch == "" {
				return
			}
			if link.badge != nil {
				if entry := a.prs.entries[link.badge.URL]; entry != nil {
					link.validate(entry.pr)
					if link.badge == nil {
						a.markPR("")
					} else if entry.pr.State == "OPEN" {
						return
					}
				}
			}
			if time.Now().Before(link.next) {
				return
			}
			a.findBranchPR(key, link)
		})
	}()
}

func (a *App) findBranchPR(key string, link *prWorktree) {
	find := a.prs.find
	if find == nil {
		find = git.FindBranchPR
	}
	slots, slug, branch := a.prs.slots, link.slug, link.branch
	ctx, cancel := context.WithCancel(context.Background())
	link.cancel = cancel
	go func() {
		defer cancel()
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-ctx.Done():
			return
		}
		request, stop := context.WithTimeout(ctx, 20*time.Second)
		defer stop()
		raw, err := find(request, slug, branch)
		a.postOnUI(func() {
			if a.prs.closed || a.prs.worktrees[key] != link {
				return
			}
			link.cancel = nil
			link.next = time.Now().Add(5 * time.Minute)
			if err != nil {
				return
			}
			if active := a.activeThread(); active != nil && threadWorktreeKey(active) == key {
				link.next = time.Now().Add(time.Minute)
			}
			if _, number, ok := git.ParseGitHubPR(raw); ok {
				link.badge = &PRBadge{Number: number, URL: raw}
				a.refreshPR(raw)
				a.markPR(raw)
			}
		})
	}()
}

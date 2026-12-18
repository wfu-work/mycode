package mycodeui

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"mycode/internal/config"
	"mycode/internal/git"
)

var (
	pushCommand = regexp.MustCompile(`^(?:(?:/[^\s'"]*/)?(?:sh|bash|zsh)[\t ]+-(?:l)?c[\t ]+['"])?(?:/[^\s'"]*/)?git[\t ]+push(?:[\t ]|['"]?$)`)
	pushPreview = regexp.MustCompile(`[\t ]-[a-zA-Z]*n[a-zA-Z]*(?:[\t ]|['"]?$)`)
	pushUpdate  = regexp.MustCompile(`^[+*]?\s*(?:[0-9a-f]{4,64}\.{2,3}([0-9a-f]{4,64})|\[new branch\])\s+\S+\s+->\s+(\S+)(?:\s+\(forced update\))?$`)
)

// Require Git's ref update, not just a successful command. A no-op push, a
// preview or output quoting another repository must not claim a CI result.
func pushedBranch(command, output, slug string) (branch, oid string) {
	command = strings.TrimSpace(command)
	if !pushCommand.MatchString(command) || prPreviewFlagRe.MatchString(command) || pushPreview.MatchString(command) {
		return "", ""
	}
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		if remote, ok := strings.CutPrefix(line, "To "); ok {
			if strings.HasPrefix(remote, "github.com:") {
				remote = "git@" + remote
			}
			host, dest := git.ParseGitRemote(remote)
			if host != "github.com" || !strings.EqualFold(dest, slug) {
				return "", ""
			}
		}
		if match := pushUpdate.FindStringSubmatch(line); match != nil {
			if branch != "" {
				return "", ""
			}
			branch, oid = strings.TrimPrefix(match[2], "refs/heads/"), match[1]
		}
	}
	return branch, oid
}

func (th *Thread) latestReply() *Message {
	for _, msg := range slices.Backward(th.Messages) {
		if !msg.IsUser {
			return msg
		}
	}
	return nil
}

func (a *App) watchCI(th *Thread, msg *Message, created *PRBadge, pushed, oid string) {
	repo := a.repoByID(th.RepoID)
	if a.prs.closed || !th.hasWorkspaceDir() || repo == nil || !repo.isGitRepo() || !strings.EqualFold(repo.RemoteHost, "github.com") || repo.RemoteSlug == "" || (a.Win == nil && a.prs.find == nil) {
		if created != nil {
			a.refreshPR(created.URL)
		}
		return
	}
	slug, dir := repo.RemoteSlug, th.WorktreePath
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		branch, head, err := git.CheckoutHead(ctx, dir)
		a.postOnUI(func() {
			if a.prs.closed || a.threadByID(th.ID) != th || th.WorktreePath != dir || err != nil || branch == "" || (pushed != "" && pushed != branch) || !strings.HasPrefix(head, oid) {
				return
			}
			badge := created
			if badge == nil && th.Branch == branch {
				badge = a.currentPR(th)
				if badge != nil {
					if entry := a.prs.entries[badge.URL]; entry != nil && (entry.pr.State == "CLOSED" || entry.pr.State == "MERGED") {
						badge = nil
					}
				}
			}
			link := a.linkWorktreePR(th, slug, badge)
			link.branch, link.head = branch, head
			if _, changed := a.setCheckoutBranch(threadWorktreeKey(th), branch); changed {
				a.Sync()
			} else {
				a.markPR("")
			}
			watch := config.SavedCI{Branch: branch, Head: head, Started: time.Now().Unix()}
			// Until GitHub confirms the source branch, a newly created PR may
			// target a different checkout (for example gh pr create --head).
			if badge != nil {
				if entry := a.prs.entries[badge.URL]; entry != nil && a.prMatchesWorkspace(th, badge.URL, entry.pr) {
					watch.URL = badge.URL
				}
			}
			if msg != nil && slices.Contains(th.Messages, msg) {
				rememberCI(th, msg, watch)
			}
			a.saveReply(th, msg)
			if badge != nil {
				a.refreshPR(badge.URL)
			} else {
				a.findBranchPR(threadWorktreeKey(th), link)
			}
		})
	}()
}

func rememberCI(th *Thread, msg *Message, watch config.SavedCI) {
	for pos, reply := range th.Messages {
		for i, prev := range reply.CI {
			if prev.Branch == watch.Branch && prev.Head == watch.Head && (prev.URL == watch.URL || prev.URL == "" || watch.URL == "") {
				if prev.URL == "" {
					reply.CI[i].URL = watch.URL
					th.dirtyRow(pos)
				}
				return
			}
		}
	}
	msg.CI = append(msg.CI, watch)
}

func (a *App) recordCI(raw string, pr git.PullRequest) {
	a.applyCI(raw, pr.HeadRefOID, pr.CI, &pr)
}

// A nil current PR means this is a late commit-only response. It can finish
// an existing watch but must never claim a new one or replace a newer result.
func (a *App) applyCI(raw, head string, result git.CheckState, current *git.PullRequest) {
	if head == "" {
		return
	}
	var changed []*Thread
	for _, th := range a.Threads {
		dirty := false
		if current != nil && !a.prMatchesWorkspace(th, raw, *current) {
			continue
		}
		for pos, msg := range th.Messages {
			for i := range msg.CI {
				w := &msg.CI[i]
				if w.Head != head {
					continue
				}
				if current != nil && w.Branch == current.HeadRefName && w.URL == "" {
					w.URL = raw
					th.dirtyRow(pos)
					dirty = true
				}
				if w.URL != raw || (current == nil && w.Result != "") {
					continue
				}
				if (result == git.CheckPassed || result == git.CheckFailed) && w.Result != string(result) {
					w.Result = string(result)
					if !a.threadIsVisible(th.ID) {
						th.Unread = true
					}
					if a.canSyncSignals() {
						bumpSig(th.turnRev)
					}
					th.dirtyRow(pos)
					dirty = true
				}
			}
		}
		if dirty {
			changed = append(changed, th)
		}
	}
	if len(changed) > 0 {
		a.saveWorkspace(changed, true, nil)
	}
}

// The PR rollup follows only the latest commit. Keep checking earlier pushes
// separately for up to a day, without changing the PR panel's current head.
func (a *App) pollPriorCI(active map[string]bool) {
	read := a.prs.readCI
	if a.prs.closed || a.prs.priorCancel != nil || (read == nil && a.Win == nil) {
		return
	}
	if read == nil {
		read = git.ReadCommitCI
	}
	type commit struct{ url, head string }
	var due []commit
	seen := make(map[commit]bool)
	cutoff := time.Now().Add(-24 * time.Hour).Unix()
	for _, th := range a.Threads {
		for _, msg := range th.Messages {
			for _, w := range msg.CI {
				k := commit{w.URL, w.Head}
				if w.URL == "" || w.Result != "" || w.Started < cutoff || seen[k] {
					continue
				}
				entry := a.prs.entries[w.URL]
				if active[w.URL] && (entry == nil || entry.pr.HeadRefOID == "" || (entry.pr.HeadRefOID == w.Head && entry.pr.State == "OPEN")) {
					continue
				}
				seen[k] = true
				due = append(due, k)
			}
		}
	}
	if len(due) == 0 {
		return
	}
	key := due[a.prs.priorIndex%len(due)]
	a.prs.priorIndex++
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	a.prs.priorCancel = cancel
	go func() {
		defer cancel()
		result, err := read(ctx, key.url, key.head)
		a.postOnUI(func() {
			a.prs.priorCancel = nil
			if a.prs.closed || err != nil || (result != git.CheckFailed && result != git.CheckPassed) {
				return
			}
			a.applyCI(key.url, key.head, result, nil)
		})
	}()
}

package mycodeui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"mycode/internal/git"
)

type prEntry struct {
	pr     git.PullRequest
	err    error
	next   time.Time
	cancel context.CancelFunc
}

type prPanel struct {
	threadID, url                  string
	runID, log, notice, confirmRun string
	cancel                         context.CancelFunc
}

type prState struct {
	readCI      func(context.Context, string, string) (git.CheckState, error)
	priorCancel context.CancelFunc
	priorIndex  int
	worktrees   map[string]*prWorktree
	slots       chan struct{}
	find        func(context.Context, string, string) (string, error)
	entries     map[string]*prEntry
	panel       *prPanel
	timer       *time.Timer
	closed      bool
	read        func(context.Context, string) (git.PullRequest, error)
	workflow    func(context.Context, string, string, bool) (string, error)
}

func (a *App) StartPRPolling() {
	if a.prs.closed || a.Win == nil {
		return
	}
	a.pollPRs()
	a.prs.timer = time.AfterFunc(30*time.Second, func() { a.Win.Update(a.StartPRPolling) })
}

func (a *App) stopPRPolling() {
	a.prs.closed = true
	if a.prs.priorCancel != nil {
		a.prs.priorCancel()
	}
	if a.prs.timer != nil {
		a.prs.timer.Stop()
	}
	for _, link := range a.prs.worktrees {
		if link.cancel != nil {
			link.cancel()
		}
	}
	for _, entry := range a.prs.entries {
		if entry.cancel != nil {
			entry.cancel()
		}
	}
	a.closePRPanel()
}

func (a *App) pollPRs() {
	a.discoverPRs("")
	seen := make(map[string]bool)
	now := time.Now()
	type request struct {
		url string
		at  time.Time
	}
	var due []request
	for _, th := range a.Threads {
		badge := a.currentPR(th)
		if badge == nil || seen[badge.URL] {
			continue
		}
		if _, _, ok := git.ParseGitHubPR(badge.URL); !ok {
			continue
		}
		seen[badge.URL] = true
		entry := a.prs.entries[badge.URL]
		if entry != nil && (entry.cancel != nil || entry.next.IsZero() || now.Before(entry.next)) {
			continue
		}
		r := request{url: badge.URL}
		if entry != nil {
			r.at = entry.next
		}
		due = append(due, r)
	}
	// Give unseen and overdue PRs a turn even when the first rows have
	// continuously pending checks. Limit the startup burst of gh processes.
	slices.SortStableFunc(due, func(a, b request) int { return a.at.Compare(b.at) })
	for _, r := range due[:min(3, len(due))] {
		a.refreshPR(r.url)
	}
	a.pollPriorCI(seen)
	for raw, entry := range a.prs.entries {
		if !seen[raw] {
			if entry.cancel != nil {
				entry.cancel()
			}
			delete(a.prs.entries, raw)
		}
	}
}

func (a *App) refreshPR(raw string) {
	if a.prs.closed {
		return
	}
	read := a.prs.read
	if read == nil {
		if a.Win == nil {
			return
		}
		read = git.ReadPullRequest
	}
	if a.prs.entries == nil {
		a.prs.entries = make(map[string]*prEntry)
	}
	entry := a.prs.entries[raw]
	if entry == nil {
		entry = &prEntry{}
		a.prs.entries[raw] = entry
	}
	if entry.cancel != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	entry.cancel = cancel
	go func() {
		defer cancel()
		pr, err := read(ctx, raw)
		a.postOnUI(func() {
			if a.prs.closed || a.prs.entries[raw] != entry {
				return
			}
			defer a.markPR(raw)
			entry.cancel = nil
			entry.err = err
			entry.next = time.Now().Add(5 * time.Minute)
			if err != nil {
				return
			}
			if panel := a.prs.panel; panel != nil && panel.url == raw && entry.pr.HeadRefOID != pr.HeadRefOID {
				panel.resetRun()
			}
			entry.pr = pr
			for _, link := range a.prs.worktrees {
				if link.badge != nil && link.badge.URL == raw {
					link.validate(pr)
				}
			}
			a.recordCI(raw, pr)
			switch {
			case pr.State == "MERGED" || pr.State == "CLOSED":
				entry.next = time.Time{}
			case pr.CI == git.CheckPending || (a.prs.panel != nil && a.prs.panel.url == raw):
				entry.next = time.Now().Add(25 * time.Second)
			default:
				entry.next = time.Now().Add(2 * time.Minute)
			}
		})
	}()
}

func (a *App) openPRPanel(th *Thread, raw string) {
	a.selectThread(th.ID)
	a.clearPreviewFile()
	a.prs.panel = &prPanel{threadID: th.ID, url: raw}
	a.openRightPanelPR(th, raw)
	if entry := a.prs.entries[raw]; entry == nil || (entry.err == nil && entry.pr.State == "OPEN") {
		a.refreshPR(raw)
	}
	a.Sync()
}

func (a *App) matchesPRPanel(p *prPanel, t *Thread) bool {
	if t == nil || t.ID != p.threadID {
		return false
	}
	badge := a.currentPR(t)
	return badge != nil && badge.URL == p.url
}

func (a *App) closePRPanel() {
	if p := a.prs.panel; p != nil {
		p.resetRun()
		a.prs.panel = nil
	}
}

func (p *prPanel) resetRun() {
	if p.cancel != nil {
		p.cancel()
	}
	*p = prPanel{threadID: p.threadID, url: p.url}
}

func (a *App) prWorkflow(p *prPanel, id string, rerun bool) {
	entry := a.prs.entries[p.url]
	if p != a.prs.panel || p.cancel != nil || entry == nil || entry.err != nil {
		return
	}
	// Refreshes can change which workflow is actionable between clicks.
	if (rerun && entry.pr.State != "OPEN") || id == "" || !slices.ContainsFunc(entry.pr.Checks, func(c git.PRCheck) bool {
		return c.RunID == id && c.State == git.CheckFailed
	}) {
		return
	}
	run := a.prs.workflow
	if run == nil {
		if a.Win == nil {
			return
		}
		run = git.FailedRun
	}
	if rerun && p.confirmRun != id {
		p.confirmRun = id
		a.markDiff()
		return
	}
	p.resetRun()
	p.runID = id
	raw := p.url
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	p.cancel = cancel
	a.markDiff()
	go func() {
		log, err := run(ctx, raw, id, rerun)
		a.postOnUI(func() {
			defer cancel()
			if a.prs.panel != p || p.runID != id || ctx.Err() == context.Canceled {
				return
			}
			defer a.markDiff()
			p.cancel = nil
			switch {
			case err != nil:
				p.notice = "pr.runError"
			case rerun:
				p.notice = "pr.rerunSent"
				a.refreshPR(raw)
			case log == "":
				p.notice = "pr.emptyLog"
			default:
				p.log = log
			}
		})
	}()
}

func prLocation(c git.PRComment) string {
	if c.Line > 0 && !c.Outdated {
		return fmt.Sprintf("%s:%d", c.Path, c.Line)
	}
	return c.Path
}

func (a *App) prMatchesWorkspace(t *Thread, raw string, pr git.PullRequest) bool {
	if !t.hasWorkspaceDir() {
		return false
	}
	r := a.repoByID(t.RepoID)
	return r != nil && r.isGitRepo() && strings.EqualFold(r.RemoteHost, "github.com") && prSourceMatches(r.RemoteSlug, t.Branch, raw, pr)
}

func prSourceMatches(remote, branch, raw string, pr git.PullRequest) bool {
	// A fork's branch belongs to the head repository, not the PR URL's owner.
	slug := pr.HeadRepo
	if slug == "" {
		slug, _, _ = git.ParseGitHubPR(raw)
	}
	return branch != "" && branch == pr.HeadRefName && strings.EqualFold(remote, slug)
}

func (a *App) fixPR(p *prPanel) {
	t, tab := a.activeThread(), a.activeTab()
	entry := a.prs.entries[p.url]
	if p != a.prs.panel || t == nil || tab == nil || tab.ThreadID != p.threadID || t.ID != p.threadID || entry == nil || entry.err != nil || entry.pr.State != "OPEN" {
		return
	}
	pr := entry.pr
	if !a.prMatchesWorkspace(t, p.url, pr) || a.isRemovingWorktree(t) {
		return
	}
	// Link to external evidence instead of silently embedding arbitrary CI
	// logs or review bodies in the user's instructions and saved transcript.
	var prompt strings.Builder
	prompt.WriteString(a.t("pr.prompt"))
	fmt.Fprintf(&prompt, "\n%s @ %s", p.url, pr.HeadRefOID)
	for _, check := range pr.Checks {
		if check.State == git.CheckFailed {
			fmt.Fprintf(&prompt, "\n- %q %s", check.Name, check.URL)
		}
	}
	for _, comment := range pr.Comments {
		if !comment.Outdated {
			fmt.Fprintf(&prompt, "\n- %q %s", prLocation(comment), comment.URL)
		}
	}
	if tab.ViewMode == 1 {
		a.writeClipboardText(prompt.String())
		a.toast(a.t("pr.copied"))
		return
	}
	if t.Status == StatusWaiting {
		a.toast(a.t("review.agentWaiting"))
		return
	}
	if a.checkAgentCLI(t.Provider) {
		a.sendOrQueuePrompt(tab, t, prompt.String(), nil, nil)
		a.Sync()
	}
}

package mycodeui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"mycode/internal/git"
)

const mockPRURL = "https://github.com/example-owner/mock-project/pull/42"

func mockPullRequest() git.PullRequest {
	return git.PullRequest{
		State: "OPEN", Title: "Validate widget settings", HeadRefName: "fix/widgets", HeadRefOID: "abc123", CI: git.CheckFailed, ReviewDecision: "CHANGES_REQUESTED",
		Checks: []git.PRCheck{
			{Name: "Unit tests", State: git.CheckFailed, URL: mockPRURL + "/checks", RunID: "123"},
			{Name: "Formatting", State: git.CheckPassed},
		},
		Comments: []git.PRComment{{Path: "pkg/widget.go", Line: 17, Body: "Can we cover an empty input?", URL: mockPRURL + "#discussion_r1"}},
	}
}

func setupPRApp(t *testing.T, locale string, theme int) (*App, *ui.Tester) {
	t.Helper()
	a := NewApp()
	a.DisableLiveTerminal()
	t.Cleanup(a.Close)
	a.LocaleOverride = locale
	a.ThemeMode = theme
	a.Repos = []Repo{{ID: "repo", Name: "mock-project", Path: "/tmp/mock-project", RemoteHost: "github.com", RemoteSlug: "example-owner/mock-project", IsDemo: true}}
	a.Threads = []*Thread{{ID: "widgets", RepoID: "repo", WorktreePath: "/tmp/mock-project/feature", Branch: "fix/widgets", Title: "Validate widgets", IsDemo: true, Provider: ProviderCodex, Status: StatusReady,
		Messages: []*Message{{ID: "reply", CreatedPR: &PRBadge{Number: "42", URL: mockPRURL}}}},
		{ID: "unrelated", RepoID: "repo", WorktreePath: "/tmp/mock-project/other", Branch: "other", Title: "Other work", IsDemo: true, Provider: ProviderClaude}}
	a.resetChatPanes()
	a.prs.read = func(context.Context, string) (git.PullRequest, error) { return mockPullRequest(), nil }
	return a, ui.NewTester(a.View, 1320, 840)
}

func TestPullRequestPanel(t *testing.T) {
	for _, tc := range []struct {
		locale string
		theme  int
	}{{"en", 1}, {"zh-Hans", 2}} {
		t.Run(tc.locale, func(t *testing.T) {
			a, tester := setupPRApp(t, tc.locale, tc.theme)
			if tc.theme == 2 {
				tester.Resize(940, 620)
			}
			var reruns atomic.Int32
			a.prs.workflow = func(_ context.Context, raw, id string, rerun bool) (string, error) {
				if raw != mockPRURL || id != "123" {
					return "", errors.New("wrong run")
				}
				if rerun {
					reruns.Add(1)
					return "", nil
				}
				return "FAIL: TestWidget\nexpected an empty result", nil
			}
			a.pollPRs()
			frameUntil(t, tester, "CI status", func() bool { return tester.HasText(a.t("pr.failed")) })
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatalf("click %s: %v %q", label, err, tester.Texts())
				}
			}
			click(a.t("pr.failed"))
			tester.Advance(260 * time.Millisecond)
			for _, s := range []string{"Unit tests", "Formatting", "pkg/widget.go:17", "Can we cover an empty input?", a.t("pr.changesRequested")} {
				if !tester.HasText(s) {
					t.Fatalf("missing %s in %q", s, tester.Texts())
				}
			}
			click(a.t("pr.logs"))
			frameUntil(t, tester, "failed step log", func() bool { return tester.HasText("TestWidget") })
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				tester.Advance(260 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "pr-"+tc.locale+".png"), tester.Image())
			}
			th := a.activeThread()
			th.Status = StatusRunning
			th.Messages[0].ThinkingLive = true
			a.activeTab().ensureComposerSig().Set("existing draft")
			tester.Frame()
			click(a.t("pr.fix"))
			if len(th.Queue) != 1 || !strings.Contains(th.Queue[0].Text, "Unit tests") || !strings.Contains(th.Queue[0].Text, mockPRURL) || strings.Contains(th.Queue[0].Text, "Formatting") || !strings.Contains(th.Queue[0].Text, "widget.go:17") || a.activeTab().ComposerInput != "existing draft" {
				t.Fatalf("wrong handoff %+v", th.Queue)
			}
			click(a.t("pr.rerun"))
			if reruns.Load() != 0 {
				t.Fatal("missing rerun confirmation")
			}
			click(a.t("pr.confirmRerun"))
			frameUntil(t, tester, "rerun", func() bool { return reruns.Load() == 1 && tester.HasText(a.t("pr.rerunSent")) })
			a.selectThread("unrelated")
			tester.Frame()
			if tester.HasText("Unit tests") || tester.HasText(a.t("pr.fix")) {
				t.Fatal("details leaked to a different session")
			}
		})
	}
}

func TestPullRequestPollingAndRecovery(t *testing.T) {
	a, tester := setupPRApp(t, "en", 1)
	a.Threads[1].Messages = []*Message{{ID: "other-reply", CreatedPR: &PRBadge{Number: "42", URL: mockPRURL}}}
	var reads atomic.Int32
	a.prs.read = func(_ context.Context, raw string) (git.PullRequest, error) {
		if raw != mockPRURL || reads.Add(1) == 1 {
			return git.PullRequest{}, errors.New("offline")
		}
		return git.PullRequest{State: "MERGED", HeadRefName: "fix/widgets", Title: "Merged example"}, nil
	}
	a.pollPRs()
	a.pollPRs()
	frameUntil(t, tester, "load error", func() bool { return tester.HasText(a.t("pr.unavailable")) })
	if reads.Load() != 1 {
		t.Fatal("did not coalesce shared PR reads")
	}
	if err := tester.Click(a.t("pr.unavailable")); err != nil {
		t.Fatal(err)
	}
	if !tester.HasText(a.t("pr.loadError")) {
		t.Fatal("no recovery instructions")
	}
	if err := tester.Click(a.t("pr.refresh")); err != nil {
		t.Fatal(err)
	}
	frameUntil(t, tester, "merge status", func() bool { return tester.HasText("Merged example") })
	if err := tester.Click(a.t("pr.cleanup")); err != nil {
		t.Fatal(err)
	}
	if !a.ConfirmDelete.Open || a.ConfirmDelete.ThreadID != "widgets" || len(a.Threads) != 2 {
		t.Fatal("must use the existing deletion confirmation")
	}
}

func TestPullRequestPollFairness(t *testing.T) {
	a, _ := setupPRApp(t, "en", 1)
	a.prs.entries = make(map[string]*prEntry)
	// A few pending runs at the front must not starve other sessions forever.
	for _, id := range []string{"1", "2", "3"} {
		raw := "https://github.com/example-owner/mock-project/pull/" + id
		a.Threads = append([]*Thread{{ID: "t" + id, Messages: []*Message{{CreatedPR: &PRBadge{Number: id, URL: raw}}}}}, a.Threads...)
		a.prs.entries[raw] = &prEntry{pr: git.PullRequest{State: "OPEN", CI: git.CheckPending}, next: time.Now().Add(-time.Minute)}
	}
	a.pollPRs()
	if a.prs.entries[mockPRURL] == nil {
		t.Error("unseen PR starved by pending runs")
	}
}

func TestPullRequestScopeAndDiffSwitch(t *testing.T) {
	a, tester := setupPRApp(t, "en", 1)
	th := a.activeThread()
	a.openPRPanel(th, mockPRURL)
	frameUntil(t, tester, "PR details", func() bool { return tester.HasText("Unit tests") })
	th.Status = StatusWaiting
	a.fixPR(a.prs.panel)
	if len(th.Messages) != 1 || len(th.Queue) != 0 {
		t.Fatal("sent while waiting for approval")
	}
	tester.Key(ui.Cmd, ui.KeyD)
	if a.prs.panel != nil || !tester.HasText(a.t("diff.changes")) {
		t.Error("Diff shortcut should go directly from PR to changes")
	}
	a.openPRPanel(th, mockPRURL)
	a.openBlankTab(a.focusedPane())
	tester.Frame()
	if a.prs.panel != nil || tester.HasText("Unit tests") {
		t.Error("blank tab retained the previous session's PR actions")
	}
}

func TestPullRequestNewHeadDiscardsOldRun(t *testing.T) {
	a, tester := setupPRApp(t, "en", 1)
	a.openPRPanel(a.activeThread(), mockPRURL)
	frameUntil(t, tester, "initial checks", func() bool { return tester.HasText("Unit tests") })
	p := a.prs.panel
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.cancel = cancel
	p.runID, p.confirmRun = "123", "123"
	a.prs.read = func(context.Context, string) (git.PullRequest, error) {
		pr := mockPullRequest()
		pr.HeadRefOID = "def456"
		pr.HeadRefName = "different-branch"
		return pr, nil
	}
	a.refreshPR(mockPRURL)
	frameUntil(t, tester, "new head", func() bool { return tester.HasText("def456") })
	if ctx.Err() == nil || p.runID != "" || p.confirmRun != "" || tester.HasText(a.t("pr.fix")) {
		t.Fatal("stale workflow or wrong branch still actionable")
	}
}

func TestPullRequestForkUsesHeadRepository(t *testing.T) {
	a, tester := setupPRApp(t, "en", 1)
	a.prs.read = func(context.Context, string) (git.PullRequest, error) {
		pr := mockPullRequest()
		pr.HeadRepo = "fixture-fork/mock-project"
		return pr, nil
	}
	a.openPRPanel(a.activeThread(), mockPRURL)
	frameUntil(t, tester, "pull request", func() bool { return tester.HasText("Unit tests") })
	if tester.HasText(a.t("pr.fix")) {
		t.Fatal("offered repairs in another repository with the same branch name")
	}
	a.Repos[0].RemoteSlug = "fixture-fork/mock-project"
	a.Sync()
	tester.Frame()
	if !tester.HasText(a.t("pr.fix")) {
		t.Fatal("matching fork should allow local repair")
	}
}

func TestPullRequestWorkflowScope(t *testing.T) {
	a, tester := setupPRApp(t, "en", 1)
	a.openPRPanel(a.activeThread(), mockPRURL)
	frameUntil(t, tester, "pull request", func() bool { return tester.HasText("Unit tests") })
	a.prs.workflow = func(context.Context, string, string, bool) (string, error) { return "", nil }
	p := a.prs.panel
	a.prWorkflow(p, "999", true)
	if p.confirmRun != "" {
		t.Fatal("offered rerun for unrelated workflow")
	}
	a.prs.entries[mockPRURL].pr.State = "MERGED"
	a.prWorkflow(p, "123", true)
	if p.confirmRun != "" {
		t.Fatal("offered rerun for merged pull request")
	}
}

package mycodeui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/git"
)

func TestPushEvidence(t *testing.T) {
	const slug = "example-owner/mock-project"
	const push = "git push -u origin HEAD"
	const output = "To git@github.com:example-owner/mock-project.git\n   1234567..89abcde  HEAD -> fix/widgets"
	for _, tc := range []struct{ command, detail, branch, head string }{
		{push, output, "fix/widgets", "89abcde"},
		{"/bin/zsh -lc 'git push --force-with-lease'", " + 1234567...abc1234 fix/widgets -> fix/widgets (forced update)", "fix/widgets", "abc1234"},
		{"git push", " * [new branch] fix/widgets -> fix/widgets", "fix/widgets", ""},
		{"cat sample.txt", output, "", ""},
		{"git push --dry-run", output, "", ""},
		{"git push -n origin HEAD", output, "", ""},
		{push, strings.ReplaceAll(output, "example-owner", "other-fork"), "", ""},
		{push, "Everything up-to-date", "", ""},
		{push, " ! [rejected] HEAD -> fix/widgets", "", ""},
		{push, " - [deleted] fix/widgets", "", ""},
	} {
		branch, head := pushedBranch(tc.command, tc.detail, slug)
		if branch != tc.branch || head != tc.head {
			t.Errorf("%q %q: got %q %q", tc.command, tc.detail, branch, head)
		}
	}
}

func emitPRTool(a *App, th *Thread, msg *Message, id, command, output string, failed bool) {
	a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventToolStart, ToolID: id, ToolCommand: command, ToolKind: "command"}, nil, false)
	a.applyAgentEvent(th, msg, agent.Event{Kind: agent.EventToolEnd, ToolID: id, ToolDetail: output, ToolError: failed}, nil, false)
}

func TestCIResultFollowsPushingChat(t *testing.T) {
	for _, tc := range []struct {
		locale string
		theme  int
		state  git.CheckState
	}{{"en", 1, git.CheckFailed}, {"zh-Hans", 2, git.CheckPassed}} {
		t.Run(tc.locale, func(t *testing.T) {
			a, tester, dir := setupSharedPR(t)
			a.LocaleOverride, a.ThemeMode = tc.locale, tc.theme
			creator, pusher := a.Threads[0], a.Threads[1]
			head := runSyntheticGit(t, dir, "rev-parse", "HEAD")
			pr := mockPullRequest()
			pr.CI, pr.HeadRefOID = git.CheckPending, head
			a.prs.find = func(context.Context, string, string) (string, error) { return mockPRURL, nil }
			read := func(snapshot git.PullRequest) {
				a.prs.read = func(context.Context, string) (git.PullRequest, error) { return snapshot, nil }
			}
			read(pr)
			emitPRTool(a, creator, creator.Messages[0], "create", "gh pr create --fill", mockPRURL, false)
			frameUntil(t, tester, "PR creation watch", func() bool {
				return a.currentPR(pusher) != nil && len(creator.Messages[0].CI) == 1 && a.prs.entries[mockPRURL] != nil && a.prs.entries[mockPRURL].cancel == nil
			})
			if creator.Messages[0].CI[0].Head != head || creator.Messages[0].CI[0].Result != "" {
				t.Fatal("pending creation marked complete")
			}
			runSyntheticGit(t, dir, "commit", "--allow-empty", "-m", "fixture")
			next := runSyntheticGit(t, dir, "rev-parse", "HEAD")
			msg := pusher.Messages[0]
			msg.ThinkingLive = true
			output := "  " + head[:7] + ".." + next[:7] + " HEAD -> fix/widgets"
			emitPRTool(a, pusher, msg, "rejected", "git push", output, true)
			if len(msg.CI) > 0 {
				t.Fatal("failed push recorded")
			}
			emitPRTool(a, pusher, msg, "push", "git push", output, false)
			frameUntil(t, tester, "new push watch", func() bool { return len(msg.CI) == 1 && a.prs.entries[mockPRURL].cancel == nil })
			if msg.CI[0].Head != next || msg.CI[0].Result != "" {
				t.Fatalf("wrong pending push %+v", msg.CI)
			}
			pr.HeadRefOID, pr.CI = next, tc.state
			pr.ReviewDecision = ""
			pr.Checks[0].State = tc.state
			read(pr)
			before := threadMessagesFingerprint(pusher)
			a.refreshPR(mockPRURL)
			frameUntil(t, tester, "checks complete", func() bool { return msg.CI[0].Result == string(tc.state) })
			if threadMessagesFingerprint(pusher) == before || creator.Messages[0].CI[0].Result != "" || len(pusher.Messages) != 1 || msg.Text != "Widget update" {
				t.Fatal("wrong attribution, persistence or changed conversation")
			}
			a.selectThread(pusher.ID)
			tester.Frame()
			if tester.HasText(next[:7]) {
				t.Fatal("interrupted streaming reply")
			}
			pusher.Status = StatusReady
			msg.ThinkingLive = false
			a.Sync()
			tester.Frame()
			tester.Advance(300 * time.Millisecond)
			if !tester.HasText(next[:7]) {
				t.Fatalf("missing inline result %q", tester.Texts())
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "ci-"+tc.locale+".png"), tester.Image())
			}
			saved := buildSavedMessages(pusher)
			a.refreshPR(mockPRURL)
			frameUntil(t, tester, "repeat poll", func() bool { return a.prs.entries[mockPRURL].cancel == nil })
			if len(msg.CI) != 1 || len(saved[0].CI) != 1 {
				t.Fatal("duplicate CI notices")
			}
			if err := tester.Click(a.ciLabel(msg.CI[0])); err != nil || a.prs.panel == nil || a.prs.panel.threadID != pusher.ID {
				t.Fatalf("open CI from result: %v", err)
			}
		})
	}
}

func TestPRPushBeforeDiscoveryAndRestart(t *testing.T) {
	a, tester, dir := setupSharedPR(t)
	head := runSyntheticGit(t, dir, "rev-parse", "HEAD")
	pr := mockPullRequest()
	pr.CI, pr.HeadRefOID = git.CheckPending, head
	a.prs.read = func(context.Context, string) (git.PullRequest, error) { return pr, nil }
	a.prs.find = func(context.Context, string, string) (string, error) { return mockPRURL, nil }
	th := a.Threads[1]
	emitPRTool(a, th, th.Messages[0], "new", "git push -u origin HEAD", " * [new branch] HEAD -> fix/widgets", false)
	frameUntil(t, tester, "new PR resolved", func() bool { return len(th.Messages[0].CI) == 1 && th.Messages[0].CI[0].URL == mockPRURL })
	saved := buildSavedMessages(th)
	app := NewApp()
	app.DisableLiveTerminal()
	t.Cleanup(app.Close)
	app.ApplyPreferences(filepath.Join(t.TempDir(), "prefs.json"), config.Preferences{Onboarded: true,
		Repos:   []config.SavedRepo{{ID: "repo", Path: dir, RemoteHost: "github.com", RemoteSlug: "example-owner/mock-project"}},
		Threads: []config.SavedThread{{ID: th.ID, RepoID: "repo", Branch: th.Branch, WorktreePath: dir, Messages: saved}}})
	pr.CI = git.CheckPassed
	app.recordCI(mockPRURL, pr)
	app.recordCI(mockPRURL, pr)
	got := app.Threads[0].Messages[0].CI
	if len(got) != 1 || got[0].Result != "passed" || saved[0].CI[0].Result != "" {
		t.Fatalf("restored watch or snapshot isolation: %+v", got)
	}
}

func TestPreviousCommitCIFinishesAfterSwitch(t *testing.T) {
	a, tester := setupPRApp(t, "en", 1)
	th := a.Threads[0]
	msg := th.Messages[0]
	old := strings.Repeat("a", 40)
	newHead := strings.Repeat("b", 40)
	msg.CI = []config.SavedCI{
		{Head: old, Branch: th.Branch, URL: mockPRURL, Started: time.Now().Unix()},
		{Head: newHead, Branch: th.Branch, URL: mockPRURL, Started: time.Now().Unix()},
		{Head: strings.Repeat("c", 40), Branch: th.Branch, URL: mockPRURL, Started: time.Now().Add(-48 * time.Hour).Unix()},
	}
	pr := mockPullRequest()
	pr.HeadRefOID = newHead
	a.prs.entries = map[string]*prEntry{mockPRURL: {pr: pr, next: time.Now().Add(time.Minute)}}
	a.recordCI(mockPRURL, pr)
	th.Branch = "other"
	a.prs.readCI = func(_ context.Context, raw, head string) (git.CheckState, error) {
		if raw != mockPRURL || head != old {
			t.Errorf("unexpected prior commit request %q %q", raw, head)
		}
		return git.CheckPassed, nil
	}
	a.pollPRs()
	frameUntil(t, tester, "late CI", func() bool { return msg.CI[0].Result == "passed" })
	if msg.CI[1].Result != "failed" || msg.CI[2].Result != "" || a.prs.entries[mockPRURL].pr.HeadRefOID != newHead {
		t.Fatal("older verdict replaced current PR status")
	}
}

func TestCommitAndPushTracksInitiatingReply(t *testing.T) {
	a, tester, dir := setupSharedPR(t)
	origin := t.TempDir()
	runSyntheticGit(t, origin, "init", "--bare")
	runSyntheticGit(t, dir, "remote", "add", "origin", origin)
	th := a.Threads[0]
	th.IsDemo = false
	defer func() { th.IsDemo = true }()
	msg := th.Messages[0]
	pr := mockPullRequest()
	pr.HeadRefOID = runSyntheticGit(t, dir, "rev-parse", "HEAD")
	a.prs.read = func(context.Context, string) (git.PullRequest, error) { return pr, nil }
	a.prs.find = func(context.Context, string, string) (string, error) { return mockPRURL, nil }
	a.commitAndPushThread(th, "fixture", true)
	th.Messages = append(th.Messages, &Message{ID: "later", Text: "later reply"})
	frameUntil(t, tester, "push recorded", func() bool { return len(msg.CI) == 1 && msg.CI[0].Result == "failed" })
	if len(th.Messages[1].CI) != 0 {
		t.Fatal("push assigned to later reply")
	}
}

func TestOldCIResultOpensSpecificCommit(t *testing.T) {
	a, tester := setupPRApp(t, "en", 1)
	th := a.Threads[0]
	check := config.SavedCI{Head: strings.Repeat("d", 40), URL: mockPRURL, Result: "passed"}
	th.Messages[0].CI = []config.SavedCI{check}
	a.prs.entries = map[string]*prEntry{mockPRURL: {pr: mockPullRequest()}}
	var opened string
	a.openURLFunc = func(raw string) { opened = raw }
	a.Sync()
	tester.Frame()
	if err := tester.Click(a.ciLabel(check)); err != nil || a.prs.panel != nil || !strings.Contains(opened, check.Head) {
		t.Fatalf("historical CI linked to current PR actions: %q %v", opened, err)
	}
}

func TestCIResultSharesTurnHeader(t *testing.T) {
	for _, tc := range []struct {
		locale string
		theme  int
	}{{"en", 1}, {"zh-Hans", 2}} {
		t.Run(tc.locale, func(t *testing.T) {
			a, tester := setupPRApp(t, tc.locale, tc.theme)
			th := a.activeThread()
			msg := th.Messages[0]
			msg.Text = "Synthetic change summary"
			msg.WorkDuration = "12s"
			msg.Tools = &ToolCallGroup{ID: "fixture-tools", Items: []*ToolCallItem{{ID: "fixture-push", Kind: "command", Label: "git push"}}}
			check := config.SavedCI{Head: strings.Repeat("b", 40), URL: mockPRURL, Result: "failed"}
			msg.CI = []config.SavedCI{check}
			a.Sync()
			tester.Frame()
			tester.Advance(300 * time.Millisecond)
			duration := a.workCompletedLabel(msg)
			header, hasHeader := tester.Find(duration)
			status, hasStatus := tester.Find(a.ciLabel(check))
			// Adjacent layout edges can differ by a float32 rounding unit after scaling.
			const edgeTolerance = 0.01
			if !hasHeader || !hasStatus || status.Center().Y < header.Y || status.Center().Y > header.Y+header.H || status.X+edgeTolerance < header.X+header.W {
				t.Fatalf("expected CI next to work duration, got header=%v status=%v", header, status)
			}
			if err := tester.Click(duration); err != nil || !msg.WorkOpen || a.prs.panel != nil {
				t.Fatalf("expanding the work log should be independent of CI: %v", err)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				tester.Advance(300 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "ci-header-"+tc.locale+".png"), tester.Image())
			}
		})
	}
}

func TestCIHeaderNarrowSplit(t *testing.T) {
	a, tester := setupPRApp(t, "zh-Hans", 2)
	th := a.activeThread()
	msg := th.Messages[0]
	msg.Text = "Synthetic change summary"
	msg.CreatedPR = nil
	msg.WorkDuration = "24s"
	msg.Tools = &ToolCallGroup{ID: "commands", Items: []*ToolCallItem{{ID: "push", Kind: "command", Label: "git push"}}}
	msg.CI = []config.SavedCI{
		{Head: strings.Repeat("a", 40), URL: mockPRURL, Result: "failed"},
		{Head: strings.Repeat("b", 40), URL: mockPRURL, Result: "passed"},
	}
	a.splitPane(a.Panes[0], &ChatPane{ID: "second", Tabs: []*ChatTab{{ID: "second-tab", ThreadID: th.ID}}}, SplitRight)
	tester.Resize(964, 680)
	tester.Advance(300 * time.Millisecond)
	first, ok1 := tester.Find(a.ciLabel(msg.CI[0]))
	second, ok2 := tester.Find(a.ciLabel(msg.CI[1]))
	body, ok3 := tester.Find(msg.Text)
	if !ok1 || !ok2 || !ok3 || first.Y+first.H > second.Y || second.Y+second.H > body.Y || second.X+second.W > body.X+body.W+1 {
		t.Fatalf("multiple CI results should wrap inside the focused turn header: %v %v body=%v", first, second, body)
	}
	duration, ok := tester.Find(a.workCompletedLabel(msg))
	if !ok || duration.W < body.W/3 {
		t.Fatalf("CI crowded out the work duration in a narrow pane: %v in %v", duration, body)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "ci-split.png"), tester.Image())
	}
}

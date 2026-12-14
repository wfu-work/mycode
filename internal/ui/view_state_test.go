package mycodeui

import (
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
)

func TestUIViewStateSideTableCachingAndLifecycleCleanup(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()

	th := &Thread{
		ID:           "th-vs-1",
		RepoID:       "repo-1",
		Title:        "Side table test",
		WorktreePath: "/tmp/wt-vs",
		Workspace:    WorkspaceQuick,
		Provider:     ProviderClaude,
		Status:       StatusReady,
		Messages: []*Message{
			{ID: "msg-vs-1", Text: "See `README.md`"},
			{ID: "msg-vs-2", Text: "Updated `main.go`"},
		},
	}
	app.Threads = append(app.Threads, th)

	// 1. Thread scroll state is retained stably across calls.
	sc1 := app.threadDiffScroll(th)
	sc2 := app.threadDiffScroll(th)
	if sc1 == nil || sc1 != sc2 {
		t.Fatalf("expected threadDiffScroll to retain same ScrollState pointer across calls")
	}

	// 2. Message markdown display cache stores & hits per messageID.
	out1 := app.formatMessageDisplayMarkdown(th.Messages[0], "hello", th.WorktreePath, false)
	out2 := app.formatMessageDisplayMarkdown(th.Messages[0], "hello", th.WorktreePath, false)
	if out1 != out2 {
		t.Fatalf("cached display markdown mismatch: %q vs %q", out1, out2)
	}
	_ = app.formatMessageDisplayMarkdown(th.Messages[1], "world", th.WorktreePath, false)
	if len(app.viewState.threads) == 0 || len(app.viewState.messages) < 2 {
		t.Fatalf("expected side-table entries populated, got threads=%d messages=%d", len(app.viewState.threads), len(app.viewState.messages))
	}

	// 3. Deleting the session evicts both threadViewState and all messageViewState entries.
	app.deleteSessionOnly(th.ID)
	if _, ok := app.viewState.threads[th.ID]; ok {
		t.Fatalf("expected threadViewState[%q] evicted on deleteSessionOnly", th.ID)
	}
	for _, mid := range []string{"msg-vs-1", "msg-vs-2"} {
		if _, ok := app.viewState.messages[mid]; ok {
			t.Fatalf("expected messageViewState[%q] evicted on deleteSessionOnly", mid)
		}
	}
}

func TestProjectUIThreadToCorePreservesDomainAndTelemetry(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()

	now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	exitCode := 1
	th := &Thread{
		ID:              "th-proj-1",
		RepoID:          "r-proj",
		Title:           "Original title",
		CustomTitle:     "Custom title",
		Branch:          "feat/proj",
		BaseBranch:      "main",
		WorktreePath:    "/tmp/wt-proj",
		Workspace:       WorkspaceWorktree,
		Provider:        ProviderClaude,
		ModelID:         "claude-sonnet-4",
		ModelLabel:      "Claude Sonnet 4",
		Effort:          "high",
		ServiceTier:     "fast",
		SessionID:       "sess-proj",
		Unread:          true,
		Pinned:          true,
		goal:            &agent.Goal{Objective: "ship", Status: "active"},
		HandoffSource:   "codex",
		HandoffGoal:     "continue",
		ContextWindowID: "1m",
		Mode:            agent.ModeAuto,
		Status:          StatusWaiting,
		ContextUsed:     32000,
		ContextWindow:   200000,
		StartedAt:       now,
		LastActiveAt:    now.Add(5 * time.Minute),
		ReviewNotes:     []config.SavedReviewNote{{ID: "rn-1", Anchor: config.SavedReviewAnchor{Path: "a.go", Start: 10, End: 10}, Text: "check"}},
		Messages: []*Message{
			{
				ID:               "m-1",
				IsUser:           false,
				Text:             "Done",
				SentAt:           now,
				finishedAt:       now.Add(10 * time.Second),
				HandoffFrom:      ProviderCodex,
				HandoffTo:        ProviderClaude,
				autoHandoff:      true,
				outcome:          agent.TurnCancelled,
				WorkDuration:     "10s",
				timelineRecorded: true,
				Usage:            &MessageUsage{InputTokens: 1000, OutputTokens: 250, CachedTokens: 5000, CostUSD: 0.02},
				UsageSteps:       []UsageStep{{StepID: "s-1", Model: "claude-sonnet-4", InputTokens: 1000, OutputTokens: 250}},
				CreatedPR:        &PRBadge{Repo: "acme/app", Number: "#7", Title: "Proj", URL: "https://example.test/pr/7"},
				CI:               []config.SavedCI{{Started: now.Unix(), Branch: "feat/proj", Head: "abc", Result: "pass"}},
				Reasoning:        &ReasoningBlock{ID: "rs-1", Duration: "2s", Steps: []string{"step A"}},
				PlanSteps:        []PlanStep{{Title: "Implement", Status: "done"}},
				Approvals:        []*ApprovalCard{{ID: "ap-1", ToolID: "tc-1", Headline: "Run go test", State: ApprovalApproved}},
				Tools: &ToolCallGroup{
					ID: "tg-1",
					Items: []*ToolCallItem{{
						ID:         "tc-1",
						ParentID:   "p-0",
						Kind:       "command",
						Action:     agent.ToolAction("command"),
						Target:     "go test",
						Summary:    "Run tests",
						command:    "go test ./...",
						Label:      "Bash",
						HookName:   "PreToolUse",
						Meta:       "1.2s",
						Detail:     "FAIL",
						Failed:     true,
						ExitCode:   &exitCode,
						Approval:   "approved",
						textOffset: 4,
					}},
				},
			},
		},
	}

	ct := app.projectUIThreadToCore(th, threadProjectOptions{
		includeMessages: true,
		forPersist:      true,
	})
	if ct.ID != "th-proj-1" || ct.Title != "Original title" || ct.CustomTitle != "Custom title" || !ct.Pinned || ct.ServiceTier != "fast" || ct.Goal == nil || ct.Goal.Objective != "ship" {
		t.Fatalf("thread metadata mismatch: %+v", ct)
	}
	if len(ct.Messages) != 1 {
		t.Fatalf("expected 1 projected message, got %d", len(ct.Messages))
	}
	m := ct.Messages[0]
	if m.Usage == nil || m.Usage.CostUSD != 0.02 || len(m.UsageSteps) != 1 || m.CreatedPR == nil || m.CreatedPR.Number != "#7" || len(m.CI) != 1 || !m.TimelineRecorded {
		t.Fatalf("message telemetry/meta mismatch: %+v", m)
	}
	if len(m.Tools) != 1 || m.Tools[0].ParentID != "p-0" || m.Tools[0].ExitCode == nil || *m.Tools[0].ExitCode != 1 || m.Tools[0].Command != "go test ./..." {
		t.Fatalf("tool projection mismatch: %+v", m.Tools)
	}
}

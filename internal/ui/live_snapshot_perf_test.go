package mycodeui

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core"
)

func TestProjectThreadsForLiveSnapshotMatchesFullProjection(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	now := time.Now().Truncate(time.Second)

	runningTh := &Thread{
		ID:            "th-running",
		RepoID:        app.Repos[0].ID,
		Title:         "Live Build",
		Provider:      ProviderAntigravity,
		ModelLabel:    "Gemini Neon",
		ModelID:       "gemini-neon",
		Status:        StatusRunning,
		ContextUsed:   64000,
		ContextWindow: 200000,
		StartedAt:     now.Add(-45 * time.Second),
		Messages: []*Message{
			{ID: "m-u1", IsUser: true, Text: "start"},
			{ID: "m-a1", Text: strings.Repeat("old historical prose ", 200), Tools: &ToolCallGroup{
				Items: []*ToolCallItem{
					{ID: "old-cmd", Kind: "command", Target: "go test ./...", fullOutput: strings.Repeat("ok\n", 500)},
				},
			}},
			{
				ID:           "m-a2",
				ThinkingLive: true,
				startedAt:    now.Add(-20 * time.Second),
				Text:         "Working on patch...",
				Reasoning:    &ReasoningBlock{Steps: []string{"step 1", "final step reasoning"}},
				Usage:        &MessageUsage{DurationMs: 18000, TokensPerSec: 120.5},
				UsageSteps:   []UsageStep{{TokensPerSec: 185.2}},
				Tools: &ToolCallGroup{
					Items: []*ToolCallItem{
						{ID: "t-done", Kind: "file", Target: "main.go", Running: false},
						{ID: "t-sub", Kind: "subagent", Action: agent.ToolActionSubagent, Target: "Researcher", Label: "Codebase Analyst", Running: true, workerText: "inspecting cache"},
						{ID: "t-cmd", Kind: "command", Target: "go test ./...", Summary: "Run tests", Running: true},
					},
				},
			},
		},
	}

	waitingTh := &Thread{
		ID:         "th-waiting",
		RepoID:     app.Repos[0].ID,
		Title:      "Approval Needed",
		Provider:   ProviderCodex,
		ModelLabel: "gpt-5.4",
		Status:     StatusWaiting,
		StartedAt:  now.Add(-90 * time.Second),
		Messages: []*Message{
			{
				ID:   "m-w1",
				Text: "Need permission to run command.",
				Approvals: []*ApprovalCard{
					{ID: "ap-old", State: ApprovalApproved, Headline: "old approved"},
					{ID: "ap-1", State: ApprovalPending, Headline: "Run rm -rf build", Note: "clean build dir"},
				},
			},
		},
	}

	idleTh := &Thread{
		ID:         "th-idle",
		RepoID:     app.Repos[0].ID,
		Title:      "Done Session",
		Provider:   ProviderClaude,
		ModelLabel: "Claude Opus",
		Status:     StatusReady,
		StartedAt:  now.Add(-5 * time.Minute),
		Messages: []*Message{
			{ID: "m-i1", IsUser: true, Text: "hi"},
			{ID: "m-i2", Text: "Completed cleanly.", Usage: &MessageUsage{DurationMs: 12000, TokensPerSec: 94.0}},
		},
	}

	app.Threads = []*Thread{runningTh, waitingTh, idleTh}
	app.ActiveThreadID = runningTh.ID

	fullSnap := core.BuildLiveSessionsSnapshot(app.projectThreadsForSnapshot(true), app.ActiveThreadID, now)
	fastSnap := core.BuildLiveSessionsSnapshot(app.projectThreadsForLiveSnapshot(), app.ActiveThreadID, now)

	if !reflect.DeepEqual(fastSnap, fullSnap) {
		t.Fatalf("lightweight live snapshot diverged from full projection:\ngot:  %+v\nwant: %+v", fastSnap, fullSnap)
	}
}

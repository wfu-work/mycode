package core

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
)

func TestFirstItemTimeSurvivesHistoryAndSnapshot(t *testing.T) {
	base := time.Unix(1700000000, 0)
	th := &Thread{ID: "th-1", Provider: "codex"}
	msg := Message{ID: "m-1", Role: "assistant", StartedAt: base, StepFirstTokenAt: base.Add(4 * time.Second)}
	step := &agent.StepUsage{StepID: "codex-step-1", FirstItemMs: 1500, OutputTokens: 200}
	RecordMessageUsageStep(&msg, th, step, base.Add(5*time.Second))
	step.FirstItemMs = 0
	RecordMessageUsageStep(&msg, th, step, base.Add(5*time.Second))
	th.Messages = []Message{msg}
	saved := ExportWorkspaceMessages(th)
	th.Messages[0] = HydrateSavedMessage(saved[0])
	snap := BuildSessionSnapshot([]*Thread{th}, th.ID, th.ID)
	if len(snap.Steps) != 1 || snap.Steps[0].FirstItemMs != 1500 || snap.Steps[0].TTFTMs != 0 || snap.Steps[0].TokensPerSec != 40 {
		t.Fatalf("item timing must stay separate from measured TTFT: %+v", snap.Steps)
	}
}

func TestPopulateUsageTiming(t *testing.T) {
	now := time.Date(2026, 4, 10, 12, 0, 10, 0, time.UTC)

	msg := &Message{
		StartedAt:    now.Add(-4 * time.Second),
		FirstTokenAt: now.Add(-2 * time.Second),
		Usage: &MessageUsage{
			OutputTokens:   100,
			ThinkingTokens: 20,
		},
	}
	PopulateUsageTiming(msg, &Thread{Provider: "claude"}, now)
	if msg.Usage.DurationMs != 4000 {
		t.Fatalf("DurationMs = %d, want 4000", msg.Usage.DurationMs)
	}
	if msg.Usage.TTFTMs != 2000 {
		t.Fatalf("TTFTMs = %d, want 2000", msg.Usage.TTFTMs)
	}
	if msg.Usage.TokensPerSec < 59.9 || msg.Usage.TokensPerSec > 60.1 {
		t.Fatalf("TokensPerSec = %.2f, want ~60.0", msg.Usage.TokensPerSec)
	}

	// Fallback to Thread.StartedAt when Message.StartedAt is zero and no FirstTokenAt.
	fallbackMsg := &Message{
		Usage: &MessageUsage{OutputTokens: 200},
	}
	PopulateUsageTiming(fallbackMsg, &Thread{StartedAt: now.Add(-5 * time.Second)}, now)
	if fallbackMsg.Usage.DurationMs != 5000 {
		t.Fatalf("fallback DurationMs = %d, want 5000", fallbackMsg.Usage.DurationMs)
	}
	if fallbackMsg.Usage.TokensPerSec < 39.9 || fallbackMsg.Usage.TokensPerSec > 40.1 {
		t.Fatalf("fallback TokensPerSec = %.2f, want ~40.0", fallbackMsg.Usage.TokensPerSec)
	}

	// Short buffered streaming window (<500ms), small sample (<30 tok), and
	// physically implausible burst (>600 t/s) must suppress TokensPerSec to 0.
	burstShort := &Message{
		StartedAt:    now.Add(-8132 * time.Millisecond),
		FirstTokenAt: now.Add(-72 * time.Millisecond),
		Usage:        &MessageUsage{ThinkingTokens: 54, OutputTokens: 66},
	}
	PopulateUsageTiming(burstShort, &Thread{Provider: "antigravity"}, now)
	if burstShort.Usage.TTFTMs != 8060 || burstShort.Usage.DurationMs != 8132 || burstShort.Usage.TokensPerSec != 0 {
		t.Fatalf("short 72ms burst should keep TTFT/Duration and zero TPS, got %+v", burstShort.Usage)
	}

	smallOut := &Message{
		StartedAt:    now.Add(-3 * time.Second),
		FirstTokenAt: now.Add(-1 * time.Second),
		Usage:        &MessageUsage{OutputTokens: 15},
	}
	PopulateUsageTiming(smallOut, &Thread{Provider: "antigravity"}, now)
	if smallOut.Usage.TokensPerSec != 0 {
		t.Fatalf("small output (<30 tok) should zero TPS, got %.2f", smallOut.Usage.TokensPerSec)
	}

	multiChunkBurst := &Message{
		StartedAt:    now.Add(-32 * time.Second),
		FirstTokenAt: now.Add(-2 * time.Second),
		Usage:        &MessageUsage{OutputTokens: 5000},
	}
	PopulateUsageTiming(multiChunkBurst, &Thread{Provider: "antigravity"}, now)
	if multiChunkBurst.Usage.TokensPerSec != 0 {
		t.Fatalf("2500 t/s multi-chunk burst should zero TPS, got %.2f", multiChunkBurst.Usage.TokensPerSec)
	}
}

func TestRecordMessageUsageStepBurstSanitizationAndActiveSessionFallback(t *testing.T) {
	base := time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC)
	th := &Thread{ID: "th-burst", Provider: "antigravity", Status: "running", ModelID: "gemini-4-neon"}
	msg := &Message{ID: "a-1", Role: "assistant", StartedAt: base, FirstTokenAt: base.Add(1 * time.Second)}

	// Valid step 1.
	RecordMessageUsageStep(msg, th, &agent.StepUsage{
		StepID:       "s-1",
		OutputTokens: 310,
		TokensPerSec: 154.9,
	}, base.Add(3*time.Second))

	// Provider-reported buffered burst step 2 (>600 t/s) must be sanitized to 0.
	RecordMessageUsageStep(msg, th, &agent.StepUsage{
		StepID:       "s-2",
		OutputTokens: 120,
		TokensPerSec: 1666.7,
	}, base.Add(11*time.Second))

	if len(msg.UsageSteps) != 2 || msg.UsageSteps[1].TokensPerSec != 0 {
		t.Fatalf("expected step 2 burst TPS sanitized to 0, got %+v", msg.UsageSteps)
	}

	// Live sessions snapshot should skip trailing 0-TPS buffered step and retain 154.9.
	th.Messages = []Message{*msg}
	active := BuildLiveSessionsSnapshot([]*Thread{th}, "th-burst", base.Add(12*time.Second))
	if len(active.Sessions) != 1 || active.Sessions[0].TokensPerSec < 154.8 || active.Sessions[0].TokensPerSec > 155.0 {
		t.Fatalf("expected active session TPS to fall back to latest valid step 154.9, got %+v", active.Sessions)
	}
}

func TestRecordMessageUsageStepDeduplicationAndTiming(t *testing.T) {
	base := time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC)
	th := &Thread{
		ID:            "th-steps",
		Provider:      "claude",
		ModelID:       "claude-sonnet-4",
		ContextWindow: 200000,
	}
	msg := &Message{
		ID:           "a-1",
		Role:         "assistant",
		StartedAt:    base,
		FirstTokenAt: base.Add(1200 * time.Millisecond),
	}

	// Step 1 initial record derives TTFT/Duration/TPS from message timestamps.
	RecordMessageUsageStep(msg, th, &agent.StepUsage{
		StepID:       "msg_1",
		InputTokens:  2000,
		CachedTokens: 18000,
		OutputTokens: 140,
		ContextUsed:  20000,
	}, base.Add(4*time.Second))

	if len(msg.UsageSteps) != 1 {
		t.Fatalf("expected 1 step, got %d", len(msg.UsageSteps))
	}
	if msg.UsageSteps[0].Model != "claude-sonnet-4" || msg.UsageSteps[0].ContextWindow != 200000 {
		t.Fatalf("expected thread fallback model/window, got %+v", msg.UsageSteps[0])
	}
	if msg.UsageSteps[0].TTFTMs != 1200 || msg.UsageSteps[0].DurationMs != 4000 {
		t.Fatalf("unexpected derived timing: %+v", msg.UsageSteps[0])
	}
	if msg.UsageSteps[0].TokensPerSec < 49.9 || msg.UsageSteps[0].TokensPerSec > 50.1 {
		t.Fatalf("unexpected derived TPS: %.2f", msg.UsageSteps[0].TokensPerSec)
	}

	// Upsert on msg_1 preserves TTFT/Duration/TPS while updating OutputTokens and CostUSD.
	RecordMessageUsageStep(msg, th, &agent.StepUsage{
		StepID:       "msg_1",
		Model:        "claude-sonnet-4",
		InputTokens:  2000,
		CachedTokens: 18000,
		OutputTokens: 180,
		ContextUsed:  20000,
		CostUSD:      0.015,
	}, base.Add(5*time.Second))

	if len(msg.UsageSteps) != 1 {
		t.Fatalf("expected deduplicated upsert (1 step), got %d", len(msg.UsageSteps))
	}
	if msg.UsageSteps[0].TTFTMs != 1200 || msg.UsageSteps[0].OutputTokens != 180 || msg.UsageSteps[0].CostUSD != 0.015 {
		t.Fatalf("upsert did not preserve/update fields: %+v", msg.UsageSteps[0])
	}

	// Step 2 appends after step 1 and advances StepStartedAt.
	RecordMessageUsageStep(msg, th, &agent.StepUsage{
		StepID:       "msg_2",
		InputTokens:  1200,
		OutputTokens: 210,
		ContextUsed:  26000,
		TTFTMs:       1850,
		DurationMs:   5200,
		TokensPerSec: 62.7,
		CostUSD:      0.019,
	}, base.Add(9*time.Second))

	if len(msg.UsageSteps) != 2 {
		t.Fatalf("expected 2 steps, got %d", len(msg.UsageSteps))
	}
	if !msg.StepStartedAt.Equal(base.Add(9*time.Second)) || !msg.StepFirstTokenAt.IsZero() {
		t.Fatalf("expected StepStartedAt advanced and StepFirstTokenAt reset, got start=%v first=%v", msg.StepStartedAt, msg.StepFirstTokenAt)
	}
}

func TestBuildSessionSnapshotExpansionAndTelemetry(t *testing.T) {
	base := time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC)
	th := &Thread{
		ID:            "th-1",
		Title:         "Auto Title",
		CustomTitle:   "Pinned Custom Title",
		Provider:      "claude",
		SessionID:     "sess-1",
		ModelID:       "claude-sonnet-4",
		Model:         "Claude Sonnet 4",
		WorktreePath:  "/tmp/wt",
		Status:        "running",
		ContextUsed:   0, // Should infer from steps
		ContextWindow: 200000,
		Messages: []Message{
			{
				ID:     "u-1",
				Role:   "user",
				Text:   "/compact summarize context",
				SentAt: base,
			},
			{
				ID:             "a-1",
				Role:           "assistant",
				Text:           "Final response body",
				StartedAt:      base.Add(time.Second),
				IsStreaming:    true,
				ReasoningSteps: []string{"plan step A", "plan step B"},
				Tools: []ToolCall{
					{ID: "t-mcp", Kind: "mcp", Label: "mcp__github__list", Target: "prs", Output: "payload"},
					{ID: "t-sub", Kind: "subagent", Label: "Researcher", Target: "Audit API", Output: "findings", DurationText: ""},
				},
				UsageSteps: []UsageStep{
					{StepID: "s-1", InputTokens: 1000, OutputTokens: 100, ContextUsed: 15000, CostUSD: 0.01},
					{StepID: "s-2", InputTokens: 500, OutputTokens: 150, ContextUsed: 22000, CostUSD: 0.02},
				},
			},
		},
	}
	other := &Thread{ID: "th-2", Status: "running"}

	snap := BuildSessionSnapshot([]*Thread{th, other}, "th-1", "")
	if snap.RunningThreads != 2 {
		t.Fatalf("RunningThreads = %d, want 2", snap.RunningThreads)
	}
	if snap.ThreadID != "th-1" || snap.Title != "Pinned Custom Title" || snap.Status != "running" {
		t.Fatalf("unexpected header: %+v", snap)
	}
	if snap.ContextUsed != 15000 || snap.ContextWindow != 200000 {
		t.Fatalf("unexpected context inference: used=%d win=%d", snap.ContextUsed, snap.ContextWindow)
	}
	if len(snap.Steps) != 3 {
		t.Fatalf("expected 3 steps (1 user + 2 assistant sub-steps), got %d: %+v", len(snap.Steps), snap.Steps)
	}
	if !snap.Steps[0].IsCompact || snap.Steps[0].Role != "user" {
		t.Fatalf("expected compact user step, got %+v", snap.Steps[0])
	}
	if !snap.Steps[1].IsSubStep || snap.Steps[1].TextBytes != 0 || snap.Steps[1].ToolCount != 0 {
		t.Fatalf("expected first sub-step without turn byte totals, got %+v", snap.Steps[1])
	}
	last := snap.Steps[2]
	if !last.IsSubStep || last.TextBytes != len("Final response body") || last.ToolCount != 2 || last.MCPToolCount != 1 || last.SubagentCount != 1 {
		t.Fatalf("expected final sub-step to carry turn byte/tool totals, got %+v", last)
	}
	if len(snap.Subagents) != 1 || snap.Subagents[0].Status != "running" || snap.Subagents[0].Label != "Audit API" {
		t.Fatalf("unexpected subagents: %+v", snap.Subagents)
	}
}

func TestBuildLiveSessionsSnapshotRankingAndActivities(t *testing.T) {
	now := time.Date(2026, 4, 10, 12, 1, 0, 0, time.UTC)

	readyTh := &Thread{
		ID:       "th-ready",
		RepoName: "alpha",
		Title:    "Done task",
		Provider: "codex",
		Status:   "ready",
		Messages: []Message{
			{
				ID:        "a-ready",
				Role:      "assistant",
				Text:      "All tests pass.",
				StartedAt: now.Add(-30 * time.Second),
				Usage:     &MessageUsage{DurationMs: 12000, TokensPerSec: 44.2},
			},
		},
	}
	waitingTh := &Thread{
		ID:       "th-waiting",
		RepoName: "alpha",
		Title:    "Needs approval",
		Provider: "claude",
		Status:   "waiting",
		Messages: []Message{
			{
				ID:   "a-wait",
				Role: "assistant",
				Approvals: []MessageApproval{
					{ID: "ap-1", Headline: "Run rm -rf build", Decision: ""},
				},
			},
		},
	}
	runningTh := &Thread{
		ID:            "th-running",
		RepoName:      "beta",
		Title:         "Live build",
		Provider:      "claude",
		Model:         "Claude Sonnet 4",
		Status:        "running",
		ContextUsed:   50000,
		ContextWindow: 200000,
		Messages: []Message{
			{
				ID:          "a-run",
				Role:        "assistant",
				IsStreaming: true,
				StartedAt:   now.Add(-15 * time.Second),
				Tools: []ToolCall{
					{ID: "cmd-1", Kind: "command", Command: "go test ./...", IsRunning: true},
					{ID: "sub-1", Kind: "subagent", Label: "Verifier", Target: "Check arch", WorkerText: "scanning imports", IsRunning: true},
				},
				UsageSteps: []UsageStep{{TokensPerSec: 71.5}},
			},
		},
	}

	snap := BuildLiveSessionsSnapshot([]*Thread{readyTh, waitingTh, runningTh}, "th-waiting", now)
	if snap.RunningThreads != 1 || snap.WaitingThreads != 1 {
		t.Fatalf("counts running=%d waiting=%d, want 1,1", snap.RunningThreads, snap.WaitingThreads)
	}
	if snap.TotalSubagents != 1 || snap.RunningSubagents != 1 {
		t.Fatalf("subagent counts total=%d running=%d, want 1,1", snap.TotalSubagents, snap.RunningSubagents)
	}
	if len(snap.Sessions) != 3 {
		t.Fatalf("expected 3 sessions, got %d", len(snap.Sessions))
	}
	// Running -> Waiting -> Ready ordering.
	if snap.Sessions[0].ThreadID != "th-running" || snap.Sessions[1].ThreadID != "th-waiting" || snap.Sessions[2].ThreadID != "th-ready" {
		t.Fatalf("unexpected ranking order: %s, %s, %s", snap.Sessions[0].ThreadID, snap.Sessions[1].ThreadID, snap.Sessions[2].ThreadID)
	}
	if snap.Sessions[0].ActivityKind != "subagent" || snap.Sessions[0].ContextPct != 25 || snap.Sessions[0].TokensPerSec != 71.5 || snap.Sessions[0].ElapsedSec != 15 {
		t.Fatalf("unexpected running session summary: %+v", snap.Sessions[0])
	}
	if snap.Sessions[1].ActivityKind != "waiting_approval" || snap.Sessions[1].PendingApprovals != 1 || !snap.Sessions[1].IsActive {
		t.Fatalf("unexpected waiting session summary: %+v", snap.Sessions[1])
	}
	if snap.Sessions[2].ActivityKind != "idle" || snap.Sessions[2].ElapsedSec != 12 || snap.Sessions[2].TokensPerSec != 44.2 {
		t.Fatalf("unexpected ready session summary: %+v", snap.Sessions[2])
	}
}

func TestEngineSessionAndLiveSnapshotsHeadless(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	doRelease := func() { releaseOnce.Do(func() { close(release) }) }
	runner := funcRunner{
		start: func(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
			done := make(chan struct{})
			go func() {
				defer close(done)
				onEvent(agent.Event{Kind: agent.EventText, Text: "Working on headless task"})
				onEvent(agent.Event{
					Kind:   agent.EventToolStart,
					ToolID: "sub-1", ToolKind: "subagent", ToolLabel: "Explorer", ToolTarget: "Inspect core",
				})
				onEvent(agent.Event{
					Kind: agent.EventUsage,
					Usage: &agent.UsageStats{
						InputTokens:   500,
						OutputTokens:  120,
						ContextUsed:   12000,
						ContextWindow: 200000,
						Step: &agent.StepUsage{
							StepID:        "st-1",
							InputTokens:   500,
							OutputTokens:  120,
							ContextUsed:   12000,
							ContextWindow: 200000,
						},
					},
				})
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
				}
				onEvent(agent.Event{Kind: agent.EventDone})
			}()
			return agent.NewRunHandle(doRelease, done), nil
		},
	}

	eng, err := NewEngine(Options{
		PrefsPath:         filepath.Join(t.TempDir(), "preferences.json"),
		DisableHookServer: true,
		Runner:            runner,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	th, err := eng.CreateThread(context.Background(), CreateThreadInput{
		WorkspaceMode: "quick",
		Provider:      "claude",
		Prompt:        "Inspect headless telemetry",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	<-started

	sessSnap := eng.SessionSnapshot(th.ID)
	if sessSnap.ThreadID != th.ID || sessSnap.ContextUsed != 12000 || sessSnap.ContextWindow != 200000 {
		t.Fatalf("unexpected Engine.SessionSnapshot: %+v", sessSnap)
	}
	if len(sessSnap.Subagents) != 1 || sessSnap.Subagents[0].Label != "Inspect core" {
		t.Fatalf("expected subagent in Engine.SessionSnapshot, got %+v", sessSnap.Subagents)
	}
	var foundStep *plugin.SessionUsageStep
	for i := range sessSnap.Steps {
		if sessSnap.Steps[i].StepID == "st-1" {
			foundStep = &sessSnap.Steps[i]
		}
	}
	if foundStep == nil || foundStep.OutputTokens != 120 {
		t.Fatalf("expected recorded usage step st-1 in Engine.SessionSnapshot, got %+v", sessSnap.Steps)
	}

	liveSnap := eng.LiveSessionsSnapshot(th.ID)
	if liveSnap.RunningThreads != 1 || liveSnap.RunningSubagents != 1 || len(liveSnap.Sessions) != 1 {
		t.Fatalf("unexpected Engine.LiveSessionsSnapshot: %+v", liveSnap)
	}
	if liveSnap.Sessions[0].ActivityKind != "subagent" || liveSnap.Sessions[0].ContextPct != 6 {
		t.Fatalf("unexpected live session summary: %+v", liveSnap.Sessions[0])
	}

	doRelease()
}

func TestSubagentRunningCountAndControlToolExclusion(t *testing.T) {
	now := time.Now()
	th := &Thread{
		ID:        "th-agy",
		Title:     "Android App Feasibility Analysis",
		Provider:  "antigravity",
		Status:    "running",
		StartedAt: now.Add(-2 * time.Minute),
		Messages: []Message{
			{
				ID:          "m-live",
				Role:        "assistant",
				IsStreaming: true,
				StartedAt:   now.Add(-2 * time.Minute),
				Tools: []ToolCall{
					{ID: "sub-1", Kind: "subagent", Action: agent.ToolActionSubagent, Target: "Service Auditor", IsRunning: true, DurationText: "running"},
					{ID: "sub-2", Kind: "subagent", Action: agent.ToolActionSubagent, Target: "Domain Auditor", IsRunning: true, DurationText: "running"},
					{ID: "sub-3", Kind: "subagent", Action: agent.ToolActionSubagent, Target: "Native Auditor", IsRunning: true, DurationText: "running"},
					// Control calls must not be counted as extra worker subagents.
					{ID: "ctrl-1", Kind: "subagent", Action: agent.ToolActionSubagent, Target: "manage_subagents", Label: "subagent · manage_subagents", DurationText: "0.1s"},
					{ID: "ctrl-2", Kind: "subagent", Action: agent.ToolActionSubagent, Target: "send_message", Label: "send_message", DurationText: "0.1s"},
				},
			},
		},
	}

	sessSnap := BuildSessionSnapshot([]*Thread{th}, th.ID, th.ID)
	runningInSession := 0
	for _, s := range sessSnap.Subagents {
		if s.Status == "running" {
			runningInSession++
		}
	}
	if len(sessSnap.Subagents) != 3 || runningInSession != 3 {
		t.Fatalf("BuildSessionSnapshot subagents: total=%d running=%d, want 3,3 (%+v)", len(sessSnap.Subagents), runningInSession, sessSnap.Subagents)
	}

	liveSnap := BuildLiveSessionsSnapshot([]*Thread{th}, th.ID, now)
	if liveSnap.RunningThreads != 1 || liveSnap.RunningSubagents != 3 || liveSnap.TotalSubagents != 3 {
		t.Fatalf("BuildLiveSessionsSnapshot: running=%d subRunning=%d totalSub=%d, want 1,3,3",
			liveSnap.RunningThreads, liveSnap.RunningSubagents, liveSnap.TotalSubagents)
	}
}

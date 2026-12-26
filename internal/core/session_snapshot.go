package core

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
)

func compactLiveSnippet(raw string, maxRunes int) string {
	s := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if s == "" || maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(runes[:maxRunes-1])) + "…"
}

const (
	minStreamingTPSWindow      = 500 * time.Millisecond
	minStreamingTPSOutputToken = 30
	maxPlausibleStreamingTPS   = 600.0
)

func deriveStreamingTPS(outTok int, genDur time.Duration) float64 {
	if outTok < minStreamingTPSOutputToken || genDur < minStreamingTPSWindow {
		return 0
	}
	tps := float64(outTok) / genDur.Seconds()
	if tps > maxPlausibleStreamingTPS {
		return 0
	}
	return tps
}

// ApplyUsageTiming fills DurationMs, TTFTMs, and TokensPerSec on usage from the
// turn's start and first-token timestamps.
func ApplyUsageTiming(usage *MessageUsage, startedAt, firstTokenAt, now time.Time) {
	if usage == nil || startedAt.IsZero() {
		return
	}
	if now.After(startedAt) {
		usage.DurationMs = now.Sub(startedAt).Milliseconds()
	}
	if !firstTokenAt.IsZero() && firstTokenAt.After(startedAt) {
		usage.TTFTMs = firstTokenAt.Sub(startedAt).Milliseconds()
	}
	outTok := usage.OutputTokens + usage.ThinkingTokens
	if outTok <= 0 {
		return
	}
	var genDur time.Duration
	if !firstTokenAt.IsZero() && now.After(firstTokenAt) {
		genDur = now.Sub(firstTokenAt)
	} else if now.After(startedAt) {
		genDur = now.Sub(startedAt)
	}
	usage.TokensPerSec = deriveStreamingTPS(outTok, genDur)
}

// PopulateUsageTiming computes duration, TTFT, and tokens/sec on msg.Usage
// using msg.StartedAt (falling back to th.StartedAt) and msg.FirstTokenAt.
func PopulateUsageTiming(msg *Message, th *Thread, now time.Time) {
	if msg == nil || msg.Usage == nil {
		return
	}
	start := msg.StartedAt
	if start.IsZero() && th != nil {
		start = th.StartedAt
	}
	ApplyUsageTiming(msg.Usage, start, msg.FirstTokenAt, now)
}

// RecordMessageUsageStep appends or upserts an individual LLM API call step
// onto msg.UsageSteps, deriving timing metrics when the provider omitted them.
func RecordMessageUsageStep(msg *Message, th *Thread, step *agent.StepUsage, now time.Time) {
	if msg == nil || step == nil {
		return
	}
	us := UsageStep{
		StepID:         strings.TrimSpace(step.StepID),
		Model:          strings.TrimSpace(step.Model),
		Effort:         strings.TrimSpace(step.Effort),
		StartedAtUnix:  now.Unix(),
		DurationMs:     step.DurationMs,
		TTFTMs:         step.TTFTMs,
		FirstItemMs:    step.FirstItemMs,
		TokensPerSec:   step.TokensPerSec,
		InputTokens:    step.InputTokens,
		OutputTokens:   step.OutputTokens,
		CachedTokens:   step.CachedTokens,
		ThinkingTokens: step.ThinkingTokens,
		TotalTokens:    step.TotalTokens,
		ContextUsed:    step.ContextUsed,
		ContextWindow:  step.ContextWindow,
		CostUSD:        step.CostUSD,
		IsCompact:      step.IsCompact,
	}
	if us.Model == "" && th != nil {
		us.Model = firstNonEmptyStr(th.ModelID, th.Model)
	}
	if us.Effort == "" && th != nil && strings.TrimSpace(th.Effort) != "" {
		if us.Model == "" || strings.EqualFold(us.Model, strings.TrimSpace(th.ModelID)) || strings.EqualFold(us.Model, strings.TrimSpace(th.Model)) {
			us.Effort = strings.TrimSpace(th.Effort)
		}
	}
	if us.ContextWindow == 0 && th != nil {
		us.ContextWindow = th.ContextWindow
	}
	providerBurst := false
	if us.TokensPerSec > maxPlausibleStreamingTPS {
		us.TokensPerSec = 0
		providerBurst = true
	}
	start := msg.StepStartedAt
	if start.IsZero() {
		start = msg.StartedAt
	}
	if start.IsZero() && th != nil {
		start = th.StartedAt
	}
	if !start.IsZero() {
		us.StartedAtUnix = start.Unix()
		if us.DurationMs <= 0 && now.After(start) {
			us.DurationMs = now.Sub(start).Milliseconds()
		}
		firstTok := msg.StepFirstTokenAt
		if firstTok.IsZero() && len(msg.UsageSteps) == 0 {
			firstTok = msg.FirstTokenAt
		}
		if us.FirstItemMs > 0 && us.TTFTMs <= 0 {
			// The provider saw an item but no delta. A completed message or
			// tool-generated text can still have set the generic text timer.
			firstTok = time.Time{}
		}
		if us.TTFTMs <= 0 && !firstTok.IsZero() && firstTok.After(start) {
			us.TTFTMs = firstTok.Sub(start).Milliseconds()
		}
		outTok := us.OutputTokens + us.ThinkingTokens
		if !providerBurst && us.TokensPerSec <= 0 && outTok > 0 {
			var genDur time.Duration
			if !firstTok.IsZero() && now.After(firstTok) {
				genDur = now.Sub(firstTok)
			} else if now.After(start) {
				genDur = now.Sub(start)
			}
			us.TokensPerSec = deriveStreamingTPS(outTok, genDur)
		}
	}

	if us.StepID != "" {
		for i := len(msg.UsageSteps) - 1; i >= 0; i-- {
			if msg.UsageSteps[i].StepID == us.StepID {
				prev := msg.UsageSteps[i]
				if us.TTFTMs <= 0 {
					us.TTFTMs = prev.TTFTMs
				}
				if us.FirstItemMs <= 0 {
					us.FirstItemMs = prev.FirstItemMs
				}
				if us.DurationMs <= 0 {
					us.DurationMs = prev.DurationMs
				}
				if us.TokensPerSec <= 0 {
					us.TokensPerSec = prev.TokensPerSec
				}
				if us.CostUSD <= 0 {
					us.CostUSD = prev.CostUSD
				}
				if us.Effort == "" {
					us.Effort = prev.Effort
				}
				msg.UsageSteps[i] = us
				return
			}
		}
	}
	msg.UsageSteps = append(msg.UsageSteps, us)
	msg.StepStartedAt = now
	msg.StepFirstTokenAt = time.Time{}
}

// ApplyUsageStats merges an agent.UsageStats event onto msg and th, updating
// per-step telemetry, aggregate turn usage, timing, and thread context stats.
func ApplyUsageStats(msg *Message, th *Thread, stats *agent.UsageStats, now time.Time) {
	if msg == nil || stats == nil {
		return
	}
	if stats.Step != nil {
		RecordMessageUsageStep(msg, th, stats.Step, now)
	}
	ctxUsed := stats.ContextUsed
	ctxWin := stats.ContextWindow
	if ctxUsed == 0 && stats.Step != nil {
		ctxUsed = stats.Step.ContextUsed
	}
	if ctxWin == 0 && stats.Step != nil {
		ctxWin = stats.Step.ContextWindow
	}
	if !stats.StepOnly {
		inTok := stats.InputTokens
		outTok := stats.OutputTokens
		cachedTok := stats.CachedTokens
		thinkTok := stats.ThinkingTokens
		totalTok := stats.TotalTokens
		costUSD := stats.CostUSD
		if msg.Usage != nil {
			if ctxUsed == 0 {
				ctxUsed = msg.Usage.ContextUsed
			}
			if ctxWin == 0 {
				ctxWin = msg.Usage.ContextWindow
			}
			if inTok == 0 && outTok == 0 && cachedTok == 0 && thinkTok == 0 {
				inTok = msg.Usage.InputTokens
				outTok = msg.Usage.OutputTokens
				cachedTok = msg.Usage.CachedTokens
				thinkTok = msg.Usage.ThinkingTokens
			}
			if totalTok == 0 {
				totalTok = msg.Usage.TotalTokens
			}
			if costUSD == 0 {
				costUSD = msg.Usage.CostUSD
			}
		}
		msg.Usage = &MessageUsage{
			InputTokens:    inTok,
			OutputTokens:   outTok,
			CachedTokens:   cachedTok,
			ThinkingTokens: thinkTok,
			TotalTokens:    totalTok,
			ContextUsed:    ctxUsed,
			ContextWindow:  ctxWin,
			CostUSD:        costUSD,
		}
		PopulateUsageTiming(msg, th, now)
	}
	if th != nil {
		if ctxUsed > 0 {
			th.ContextUsed = ctxUsed
		}
		if ctxWin > 0 {
			th.ContextWindow = ctxWin
		}
	}
}

func isSubagentControlTool(it ToolCall) bool {
	for _, cand := range []string{it.Target, it.Label} {
		low := strings.ToLower(strings.TrimSpace(cand))
		if low == "" {
			continue
		}
		if _, after, ok := strings.Cut(low, "·"); ok {
			low = strings.TrimSpace(after)
		}
		fields := strings.Fields(low)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "manage_subagents", "define_subagent", "send_message", "wait", "wait_agent", "close_agent", "send_input":
			return true
		}
	}
	return false
}

func isSubagentWorkerTool(it ToolCall) bool {
	if it.Kind != "subagent" && it.Action != agent.ToolActionSubagent {
		return false
	}
	return !isSubagentControlTool(it)
}

func isSubagentToolRunning(it ToolCall, msgStreaming bool) bool {
	if it.Failed || it.DurationText == "stopped" || it.DurationText == "denied" {
		return false
	}
	if it.IsRunning {
		return true
	}
	return msgStreaming && (it.DurationText == "" || it.DurationText == "running")
}

// BuildSessionSnapshot constructs a sanitized read-only session.read telemetry
// snapshot for requestedThreadID (falling back to activeThreadID or the first
// thread) across both headless mycode-serve and Desktop MyCode.
func BuildSessionSnapshot(threads []*Thread, activeThreadID, requestedThreadID string) *plugin.SessionSnapshot {
	th, running := SelectSession(SessionQuery{ID: requestedThreadID, View: SessionTelemetry}, threads, activeThreadID, sessionHeader)
	return buildSessionSnapshot(th, running)
}

func buildSessionSnapshot(th *Thread, running int) *plugin.SessionSnapshot {
	snap := &plugin.SessionSnapshot{RunningThreads: running}
	if th == nil {
		return snap
	}
	snap.ThreadID = th.ID
	execution := BuildTask(th)
	snap.Task = &execution
	snap.Title = th.DisplayTitle()
	snap.Provider = th.Provider
	snap.SessionID = th.SessionID
	snap.ModelID = th.ModelID
	snap.ModelLabel = th.Model
	snap.Effort = strings.TrimSpace(th.Effort)
	snap.WorktreePath = th.WorktreePath
	switch th.Status {
	case "running":
		snap.Status = "running"
	case "waiting":
		snap.Status = "waiting"
	default:
		snap.Status = "ready"
	}
	snap.ContextUsed = th.ContextUsed
	snap.ContextWindow = th.ContextWindow

	subIdx := 0
	for i := range th.Messages {
		m := &th.Messages[i]
		isUser := m.Role == "user"
		step := plugin.SessionUsageStep{
			Index:     i + 1,
			MessageID: m.ID,
			Role:      "assistant",
			Model:     firstNonEmptyStr(th.ModelID, th.Model),
			Effort:    strings.TrimSpace(th.Effort),
			TextBytes: len(m.Text),
		}
		if isUser {
			step.Role = "user"
			if strings.Contains(m.Text, "<CONTEXT_SUMMARY>") || strings.HasPrefix(strings.TrimSpace(m.Text), "/compact") {
				step.IsCompact = true
			}
		}
		if !m.StartedAt.IsZero() {
			step.StartedAtUnix = m.StartedAt.Unix()
		}
		for _, rs := range m.ReasoningSteps {
			step.ThinkingBytes += len(rs)
		}
		for _, it := range m.Tools {
			if it.Kind == "reasoning" {
				if step.ThinkingBytes == 0 {
					step.ThinkingBytes += len(it.Output)
				}
				continue
			}
			step.ToolCount++
			detailLen := len(it.Output) + len(it.Command) + len(it.Target)
			if it.Kind == "mcp" || strings.HasPrefix(strings.ToLower(it.Label), "mcp") {
				step.MCPToolCount++
			}
			if isSubagentWorkerTool(it) {
				step.SubagentCount++
				step.SubagentBytes += detailLen
				subIdx++
				st := "done"
				if it.Failed {
					st = "error"
				} else if isSubagentToolRunning(it, m.IsStreaming) {
					st = "running"
				}
				id := it.ID
				if id == "" {
					id = fmt.Sprintf("sub-%d", subIdx)
				}
				lbl := strings.TrimSpace(firstNonEmptyStr(it.Target, it.Summary, it.Label))
				if lbl == "" {
					lbl = fmt.Sprintf("Subagent %d", subIdx)
				}
				snap.Subagents = append(snap.Subagents, plugin.SessionSubagentSummary{
					ID:          id,
					Label:       lbl,
					Status:      st,
					Meta:        it.DurationText,
					OutputBytes: detailLen,
				})
			} else {
				step.ToolBytes += detailLen
			}
		}
		if len(m.UsageSteps) > 0 && !isUser {
			for si, us := range m.UsageSteps {
				sub := plugin.SessionUsageStep{
					Index:          len(snap.Steps) + 1,
					StepID:         us.StepID,
					MessageID:      m.ID,
					Role:           "assistant",
					AgentRole:      "main",
					IsSubStep:      true,
					Model:          firstNonEmptyStr(us.Model, th.ModelID, th.Model),
					Effort:         strings.TrimSpace(us.Effort),
					StartedAtUnix:  us.StartedAtUnix,
					DurationMs:     us.DurationMs,
					TTFTMs:         us.TTFTMs,
					FirstItemMs:    us.FirstItemMs,
					TokensPerSec:   us.TokensPerSec,
					InputTokens:    us.InputTokens,
					OutputTokens:   us.OutputTokens,
					CachedTokens:   us.CachedTokens,
					ThinkingTokens: us.ThinkingTokens,
					TotalTokens:    us.TotalTokens,
					ContextUsed:    us.ContextUsed,
					ContextWindow:  us.ContextWindow,
					CostUSD:        us.CostUSD,
					IsCompact:      us.IsCompact,
				}
				if sub.StartedAtUnix == 0 && !m.StartedAt.IsZero() {
					sub.StartedAtUnix = m.StartedAt.Unix()
				}
				if sub.ContextWindow == 0 {
					sub.ContextWindow = th.ContextWindow
				}
				// Attach turn-level text/tool payload byte counts once on the final recorded step
				// so context estimators never double-count message bytes across sub-steps.
				if si == len(m.UsageSteps)-1 {
					sub.TextBytes = step.TextBytes
					sub.ThinkingBytes = step.ThinkingBytes
					sub.ToolBytes = step.ToolBytes
					sub.ToolCount = step.ToolCount
					sub.MCPToolCount = step.MCPToolCount
					sub.SubagentCount = step.SubagentCount
					sub.SubagentBytes = step.SubagentBytes
				}
				if snap.ContextUsed == 0 && sub.ContextUsed > 0 {
					snap.ContextUsed = sub.ContextUsed
				}
				if snap.ContextWindow == 0 && sub.ContextWindow > 0 {
					snap.ContextWindow = sub.ContextWindow
				}
				snap.Steps = append(snap.Steps, sub)
			}
			continue
		}
		if m.Usage != nil {
			step.InputTokens = m.Usage.InputTokens
			step.OutputTokens = m.Usage.OutputTokens
			step.CachedTokens = m.Usage.CachedTokens
			step.ThinkingTokens = m.Usage.ThinkingTokens
			step.TotalTokens = m.Usage.TotalTokens
			step.ContextUsed = m.Usage.ContextUsed
			step.ContextWindow = m.Usage.ContextWindow
			step.CostUSD = m.Usage.CostUSD
			step.DurationMs = m.Usage.DurationMs
			step.TTFTMs = m.Usage.TTFTMs
			step.TokensPerSec = m.Usage.TokensPerSec
			if snap.ContextUsed == 0 && m.Usage.ContextUsed > 0 {
				snap.ContextUsed = m.Usage.ContextUsed
			}
			if snap.ContextWindow == 0 && m.Usage.ContextWindow > 0 {
				snap.ContextWindow = m.Usage.ContextWindow
			}
		}
		step.Index = len(snap.Steps) + 1
		if !isUser {
			step.AgentRole = "main"
		}
		snap.Steps = append(snap.Steps, step)
	}
	return snap
}

// BuildLiveSessionsSnapshot aggregates running, waiting, and recent sessions
// across all threads, ranking active and urgent sessions first.
func BuildLiveSessionsSnapshot(threads []*Thread, activeThreadID string, now time.Time) *plugin.LiveSessionsSnapshot {
	if now.IsZero() {
		now = time.Now()
	}
	snap := &plugin.LiveSessionsSnapshot{
		ActiveThreadID: activeThreadID,
	}
	type rankedSession struct {
		summary plugin.LiveSessionSummary
		bucket  int
		order   int
	}
	ranked := make([]rankedSession, 0, len(threads))

	for idx, th := range threads {
		if th == nil {
			continue
		}
		var liveMsg *Message
		for mi := len(th.Messages) - 1; mi >= 0; mi-- {
			if th.Messages[mi].IsStreaming {
				liveMsg = &th.Messages[mi]
				break
			}
		}
		activeRun := liveMsg != nil || th.Status == "running"

		pendingApprovals := 0
		var pendingHeadline string
		for mi := len(th.Messages) - 1; mi >= 0; mi-- {
			m := &th.Messages[mi]
			for _, ap := range m.Approvals {
				if ap.Decision == "" || ap.Decision == "pending" {
					pendingApprovals++
					if pendingHeadline == "" {
						pendingHeadline = firstNonEmptyStr(ap.Headline, ap.Note)
					}
				}
			}
		}

		status := "ready"
		bucket := 2
		if pendingApprovals > 0 || th.Status == "waiting" {
			status = "waiting"
			bucket = 1
			snap.WaitingThreads++
		} else if activeRun {
			status = "running"
			bucket = 0
			snap.RunningThreads++
		}

		var lastAssist *Message
		if liveMsg != nil {
			lastAssist = liveMsg
		} else {
			for mi := len(th.Messages) - 1; mi >= 0; mi-- {
				if th.Messages[mi].Role != "user" {
					lastAssist = &th.Messages[mi]
					break
				}
			}
		}

		var startedUnix, updatedUnix, elapsedSec int64
		if liveMsg != nil && !liveMsg.StartedAt.IsZero() {
			startedUnix = liveMsg.StartedAt.Unix()
			updatedUnix = now.Unix()
			if d := int64(now.Sub(liveMsg.StartedAt).Seconds()); d > 0 {
				elapsedSec = d
			}
		} else if !th.StartedAt.IsZero() {
			startedUnix = th.StartedAt.Unix()
			updatedUnix = startedUnix
			if status == "running" || status == "waiting" {
				if d := int64(now.Sub(th.StartedAt).Seconds()); d > 0 {
					elapsedSec = d
				}
				updatedUnix = now.Unix()
			}
		}
		if lastAssist != nil {
			if !lastAssist.StartedAt.IsZero() && startedUnix == 0 {
				startedUnix = lastAssist.StartedAt.Unix()
				updatedUnix = startedUnix
			}
			if elapsedSec == 0 && lastAssist.Usage != nil && lastAssist.Usage.DurationMs > 0 {
				elapsedSec = lastAssist.Usage.DurationMs / 1000
			}
		}

		var tps float64
		if lastAssist != nil {
			for i := len(lastAssist.UsageSteps) - 1; i >= 0; i-- {
				st := lastAssist.UsageSteps[i]
				if !st.IsCompact && st.TokensPerSec > 0 && st.TokensPerSec <= maxPlausibleStreamingTPS {
					tps = st.TokensPerSec
					break
				}
			}
			if tps <= 0 && lastAssist.Usage != nil && lastAssist.Usage.TokensPerSec <= maxPlausibleStreamingTPS {
				tps = lastAssist.Usage.TokensPerSec
			}
		}
		ctxPct := 0
		if th.ContextWindow > 0 && th.ContextUsed > 0 {
			ctxPct = min(100, (th.ContextUsed*100)/th.ContextWindow)
		}

		// Collect subagents from the active turn or the most recent message containing subagents.
		var subMsg *Message
		if liveMsg != nil && len(liveMsg.Tools) > 0 {
			subMsg = liveMsg
		} else {
			for mi := len(th.Messages) - 1; mi >= 0; mi-- {
				m := &th.Messages[mi]
				for _, it := range m.Tools {
					if isSubagentWorkerTool(it) {
						subMsg = m
						break
					}
				}
				if subMsg != nil {
					break
				}
			}
		}

		var subagents []plugin.LiveSubagentSummary
		var runningSubLabel string
		if subMsg != nil {
			subIdx := 0
			for _, it := range subMsg.Tools {
				if !isSubagentWorkerTool(it) {
					continue
				}
				subIdx++
				subStatus := "done"
				if it.Failed {
					subStatus = "error"
				} else if activeRun && isSubagentToolRunning(it, subMsg.IsStreaming) {
					subStatus = "running"
				}
				id := strings.TrimSpace(it.ID)
				if id == "" {
					id = fmt.Sprintf("%s-sub-%d", th.ID, subIdx)
				}
				lbl := compactLiveSnippet(firstNonEmptyStr(it.Target, it.Summary, it.Label, fmt.Sprintf("Subagent %d", subIdx)), 72)
				role := compactLiveSnippet(it.Label, 48)
				if role == lbl {
					role = ""
				}
				detail := compactLiveSnippet(firstNonEmptyStr(it.WorkerText, it.Output, it.Summary), 96)
				if detail == lbl {
					detail = ""
				}
				subagents = append(subagents, plugin.LiveSubagentSummary{
					ID:         id,
					Index:      subIdx,
					Label:      lbl,
					Role:       role,
					Status:     subStatus,
					Detail:     detail,
					Meta:       strings.TrimSpace(it.DurationText),
					ElapsedSec: elapsedSec,
				})
				snap.TotalSubagents++
				if subStatus == "running" {
					snap.RunningSubagents++
					if runningSubLabel == "" {
						runningSubLabel = lbl
					}
				}
			}
		}

		// Determine current live activity kind and concise summary.
		actKind := "idle"
		actSummary := ""
		switch {
		case pendingApprovals > 0:
			actKind = "waiting_approval"
			actSummary = compactLiveSnippet(pendingHeadline, 90)
		case runningSubLabel != "":
			actKind = "subagent"
			actSummary = runningSubLabel
		case lastAssist != nil:
			for ti := len(lastAssist.Tools) - 1; ti >= 0; ti-- {
				it := lastAssist.Tools[ti]
				if !it.IsRunning {
					continue
				}
				if it.Kind == "command" {
					actKind = "command"
					actSummary = compactLiveSnippet(firstNonEmptyStr(it.Summary, it.Command, it.Target, it.Label), 90)
				} else {
					actKind = "tool"
					actSummary = compactLiveSnippet(firstNonEmptyStr(it.Summary, it.Target, it.Label), 90)
				}
				break
			}
			if actKind == "idle" && (lastAssist.IsStreaming || status == "running") {
				if len(lastAssist.ReasoningSteps) > 0 {
					actKind = "reasoning"
					actSummary = compactLiveSnippet(lastAssist.ReasoningSteps[len(lastAssist.ReasoningSteps)-1], 90)
				} else if strings.TrimSpace(lastAssist.Text) != "" {
					actKind = "streaming"
					actSummary = compactLiveSnippet(lastAssist.Text, 90)
				} else {
					actKind = "reasoning"
					actSummary = compactLiveSnippet(firstNonEmptyStr(th.Model, th.Provider), 60)
				}
			} else if actKind == "idle" {
				actSummary = compactLiveSnippet(lastAssist.Text, 84)
			}
		}

		ranked = append(ranked, rankedSession{
			bucket: bucket,
			order:  idx,
			summary: plugin.LiveSessionSummary{
				ThreadID:         th.ID,
				RepoName:         th.RepoName,
				Title:            th.DisplayTitle(),
				IsActive:         th.ID == activeThreadID,
				Provider:         th.Provider,
				ModelLabel:       strings.TrimSpace(th.Model),
				Status:           status,
				PendingApprovals: pendingApprovals,
				StartedAtUnix:    startedUnix,
				UpdatedAtUnix:    updatedUnix,
				ElapsedSec:       elapsedSec,
				ActivityKind:     actKind,
				ActivitySummary:  actSummary,
				TokensPerSec:     tps,
				ContextPct:       ctxPct,
				Subagents:        subagents,
			},
		})
	}

	slices.SortStableFunc(ranked, func(x, y rankedSession) int {
		if x.bucket != y.bucket {
			if x.bucket < y.bucket {
				return -1
			}
			return 1
		}
		if x.summary.IsActive != y.summary.IsActive {
			if x.summary.IsActive {
				return -1
			}
			return 1
		}
		if x.summary.UpdatedAtUnix != y.summary.UpdatedAtUnix {
			if x.summary.UpdatedAtUnix > y.summary.UpdatedAtUnix {
				return -1
			}
			return 1
		}
		if x.order < y.order {
			return -1
		}
		if x.order > y.order {
			return 1
		}
		return 0
	})

	snap.Sessions = make([]plugin.LiveSessionSummary, 0, len(ranked))
	for _, r := range ranked {
		snap.Sessions = append(snap.Sessions, r.summary)
	}
	return snap
}

// SessionSnapshotContext lets session.read callers cancel history reads and
// distinguish an unavailable transcript from a complete result.
func (e *Engine) SessionSnapshotContext(ctx context.Context, threadID string) (*plugin.SessionSnapshot, error) {
	return e.Sessions().Snapshot(ctx, threadID)
}

// SessionSnapshot retains the legacy best-effort fallback to the resident tail.
func (e *Engine) SessionSnapshot(threadID string) *plugin.SessionSnapshot {
	snap, err := e.SessionSnapshotContext(e.closeCtx, threadID)
	if err == nil {
		return snap
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return BuildSessionSnapshot(e.threads, "", threadID)
}

// LiveSessionsSnapshot returns a sanitized read-only snapshot of all tracked
// threads, active phases, telemetry, and nested subagents for session.read plugins.
func (e *Engine) LiveSessionsSnapshot(activeThreadID string) *plugin.LiveSessionsSnapshot {
	e.mu.RLock()
	threads := make([]*Thread, 0, len(e.threads))
	for _, th := range e.threads {
		if th == nil {
			continue
		}
		var pending []MessageApproval
		for _, ap := range e.approvals {
			if ap != nil && ap.ThreadID == th.ID && ap.Decision == "" {
				pending = append(pending, MessageApproval{
					ID:       ap.ID,
					Headline: firstNonEmptyStr(ap.Command, ap.ToolName),
				})
			}
		}
		if len(pending) == 0 {
			threads = append(threads, th)
			continue
		}
		cp := *th
		cp.Messages = slices.Clone(th.Messages)
		attached := false
		for mi := len(cp.Messages) - 1; mi >= 0; mi-- {
			if cp.Messages[mi].Role != "user" {
				cp.Messages[mi].Approvals = append(slices.Clone(cp.Messages[mi].Approvals), pending...)
				attached = true
				break
			}
		}
		if !attached {
			cp.Messages = append(cp.Messages, Message{
				Role:      "assistant",
				Approvals: pending,
			})
		}
		threads = append(threads, &cp)
	}
	snap := BuildLiveSessionsSnapshot(threads, activeThreadID, time.Now())
	profile := e.prefsPath
	e.mu.RUnlock()
	DecorateReviews(snap, profile)
	return snap
}

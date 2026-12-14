package mycodeui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/core"
)

// engineIfInit returns the embedded core.Engine without lazily constructing one.
func (a *App) engineIfInit() *core.Engine {
	if a == nil {
		return nil
	}
	a.engineMu.Lock()
	eng := a.Engine
	a.engineMu.Unlock()
	return eng
}

// ensureEngine returns Desktop MyCode's embedded core.Engine, creating it lazily
// for zero-value &App{} test fixtures and keeping runtime pointers synchronized.
func (a *App) ensureEngine() *core.Engine {
	if a == nil {
		return nil
	}
	a.engineMu.Lock()
	eng := a.Engine
	if eng == nil {
		eng, _ = core.NewEngine(core.Options{
			PrefsPath:            a.PrefsPath,
			HostName:             a.WorkspaceName,
			Version:              a.AppVersion,
			HookPort:             a.HookPort,
			Runner:               a.Runner,
			Registry:             a.Registry,
			PluginManager:        a.Plugins,
			DisableAutoLoad:      true,
			DisableHookServer:    true,
			DisablePersist:       true,
			DisableRegistryWatch: true,
		})
		a.Engine = eng
	}
	a.engineMu.Unlock()
	if eng == nil {
		return nil
	}
	a.syncEngineRuntime(eng)
	return eng
}

func (a *App) syncEngineRuntime(eng *core.Engine) {
	if eng == nil {
		return
	}
	if a.Registry != nil && eng.Registry() != a.Registry {
		eng.SetRegistry(a.Registry)
	}
	if eng.Plugins() != a.Plugins {
		eng.SetPluginManager(a.Plugins)
	}
	eng.SetRunner(a.Runner)
	if eng.HookServer() != a.HookServer {
		eng.SetHookServer(a.HookServer)
	}
	eng.SetWorktreeConfig(a.WorktreeRoot, a.RunSetupScript)
}

func toCoreRepo(r Repo) core.Repo {
	return core.Repo{
		ID:         r.ID,
		Name:       r.Name,
		Path:       r.Path,
		BaseBranch: r.BaseBranch,
		Branches:   slices.Clone(r.Branches),
		NonGit:     r.NonGit,
		SubRepos:   slices.Clone(r.SubRepos),
		RemoteHost: r.RemoteHost,
		RemoteSlug: r.RemoteSlug,
		AvatarPath: r.AvatarPath,
	}
}

// syncEngineRepos mirrors Desktop's non-demo repository entries into the
// embedded core.Engine so PluginHost WorkspaceSnapshot and Engine queries share
// a single repository view.
func (a *App) syncEngineRepos() {
	eng := a.ensureEngine()
	if eng == nil {
		return
	}
	repos := make([]core.Repo, 0, len(a.Repos))
	for _, r := range a.Repos {
		if r.IsDemo {
			continue
		}
		repos = append(repos, toCoreRepo(r))
	}
	eng.SyncRepos(repos)
}

// WorkspaceSnapshot returns a sanitized read-only snapshot of registered repos
// and the active conversation worktree for PluginHost reverse workspace callbacks.
func (a *App) WorkspaceSnapshot(ctx context.Context) (*plugin.WorkspaceSnapshot, error) {
	var snap *plugin.WorkspaceSnapshot
	build := func() {
		a.syncEngineRepos()
		snap = a.ensureEngine().WorkspaceSnapshot()
		if snap == nil {
			snap = &plugin.WorkspaceSnapshot{}
		}
		snap.ActiveThreadID = a.ActiveThreadID
		snap.ActiveWorktreePath = a.activeWorkspaceRoot()
		if th := a.activeThread(); th != nil && len(th.Files) > 0 {
			changed := make(map[string]string, len(th.Files))
			for _, f := range th.Files {
				if f != nil && f.Path != "" {
					changed[filepath.ToSlash(f.Path)] = f.ChangeKind
				}
			}
			snap.ActiveChangedFiles = changed
		}
	}
	if a.Win != nil {
		if err := a.runOnUISync(ctx, false, build); err != nil {
			return nil, err
		}
		return snap, nil
	}
	build()
	return snap, nil
}

// SessionSnapshot returns a sanitized read-only telemetry snapshot of the active
// (or requested) thread for plugins holding the session.read permission.
func (a *App) SessionSnapshot(ctx context.Context, threadID string) (*plugin.SessionSnapshot, error) {
	var snap *plugin.SessionSnapshot
	build := func() {
		snap = a.buildSessionSnapshot(threadID)
	}
	if a.Win != nil {
		if err := a.runOnUISync(ctx, false, build); err != nil {
			return nil, err
		}
		return snap, nil
	}
	build()
	return snap, nil
}

// LiveSessionsSnapshot returns a sanitized read-only snapshot of all workspace
// threads, active phases, telemetry, and nested subagents for session.read plugins.
func (a *App) LiveSessionsSnapshot(ctx context.Context) (*plugin.LiveSessionsSnapshot, error) {
	var snap *plugin.LiveSessionsSnapshot
	build := func() {
		snap = a.buildLiveSessionsSnapshot()
	}
	if a.Win != nil {
		if err := a.runOnUISync(ctx, false, build); err != nil {
			return nil, err
		}
		return snap, nil
	}
	build()
	return snap, nil
}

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

func (a *App) buildLiveSessionsSnapshot() *plugin.LiveSessionsSnapshot {
	now := time.Now()
	snap := &plugin.LiveSessionsSnapshot{
		ActiveThreadID: a.ActiveThreadID,
	}
	type rankedSession struct {
		summary plugin.LiveSessionSummary
		bucket  int
		order   int
	}
	ranked := make([]rankedSession, 0, len(a.Threads))

	for idx, th := range a.Threads {
		if th == nil {
			continue
		}
		activeRun, liveMsg := threadActiveRun(th)
		pendingApprovals := 0
		var pendingHeadline string
		for mi := len(th.Messages) - 1; mi >= 0; mi-- {
			m := th.Messages[mi]
			if m == nil {
				continue
			}
			for _, ap := range m.Approvals {
				if ap != nil && ap.State == ApprovalPending {
					pendingApprovals++
					if pendingHeadline == "" {
						pendingHeadline = firstNonEmptyStr(ap.Headline, ap.Note)
					}
				}
			}
		}

		status := "ready"
		bucket := 2
		if pendingApprovals > 0 || th.Status == StatusWaiting {
			status = "waiting"
			bucket = 1
			snap.WaitingThreads++
		} else if activeRun || th.Status == StatusRunning {
			status = "running"
			bucket = 0
			snap.RunningThreads++
		}

		repoName := ""
		if r := a.repoByID(th.RepoID); r != nil {
			repoName = r.Name
		}

		var lastAssist *Message
		if liveMsg != nil {
			lastAssist = liveMsg
		} else {
			for mi := len(th.Messages) - 1; mi >= 0; mi-- {
				if m := th.Messages[mi]; m != nil && !m.IsUser {
					lastAssist = m
					break
				}
			}
		}

		var startedUnix, updatedUnix, elapsedSec int64
		if liveMsg != nil && !liveMsg.startedAt.IsZero() {
			startedUnix = liveMsg.startedAt.Unix()
			updatedUnix = now.Unix()
			if d := int64(now.Sub(liveMsg.startedAt).Seconds()); d > 0 {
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
			if !lastAssist.startedAt.IsZero() && startedUnix == 0 {
				startedUnix = lastAssist.startedAt.Unix()
				updatedUnix = startedUnix
			}
			if elapsedSec == 0 && lastAssist.Usage != nil && lastAssist.Usage.DurationMs > 0 {
				elapsedSec = lastAssist.Usage.DurationMs / 1000
			}
		}

		var tps float64
		if lastAssist != nil {
			if n := len(lastAssist.UsageSteps); n > 0 {
				tps = lastAssist.UsageSteps[n-1].TokensPerSec
			}
			if tps <= 0 && lastAssist.Usage != nil {
				tps = lastAssist.Usage.TokensPerSec
			}
		}
		ctxPct := 0
		if th.ContextWindow > 0 && th.ContextUsed > 0 {
			ctxPct = min(100, (th.ContextUsed*100)/th.ContextWindow)
		}

		// Collect subagents from the active turn or the most recent message containing subagents.
		var subMsg *Message
		if liveMsg != nil && liveMsg.Tools != nil {
			subMsg = liveMsg
		} else {
			for mi := len(th.Messages) - 1; mi >= 0; mi-- {
				m := th.Messages[mi]
				if m == nil || m.Tools == nil {
					continue
				}
				for _, it := range m.Tools.Items {
					if it != nil && it.Kind == "subagent" {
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
		if subMsg != nil && subMsg.Tools != nil {
			subIdx := 0
			for _, it := range subMsg.Tools.Items {
				if it == nil || it.Kind != "subagent" {
					continue
				}
				subIdx++
				subStatus := "done"
				if it.Failed {
					subStatus = "error"
				} else if it.Running || (subMsg.ThinkingLive && it.Meta == "") {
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
				detail := compactLiveSnippet(firstNonEmptyStr(it.workerText, it.Detail, it.Summary), 96)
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
					Meta:       strings.TrimSpace(it.Meta),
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
			if lastAssist.Tools != nil {
				for ti := len(lastAssist.Tools.Items) - 1; ti >= 0; ti-- {
					it := lastAssist.Tools.Items[ti]
					if it == nil || !it.Running {
						continue
					}
					if it.Kind == "command" {
						actKind = "command"
						actSummary = compactLiveSnippet(firstNonEmptyStr(it.Summary, it.command, it.Target, it.Label), 90)
					} else {
						actKind = "tool"
						actSummary = compactLiveSnippet(firstNonEmptyStr(it.Summary, it.Target, it.Label), 90)
					}
					break
				}
			}
			if actKind == "idle" && (lastAssist.ThinkingLive || status == "running") {
				if lastAssist.Reasoning != nil && len(lastAssist.Reasoning.Steps) > 0 {
					actKind = "reasoning"
					actSummary = compactLiveSnippet(lastAssist.Reasoning.Steps[len(lastAssist.Reasoning.Steps)-1], 90)
				} else if strings.TrimSpace(lastAssist.Text) != "" {
					actKind = "streaming"
					actSummary = compactLiveSnippet(lastAssist.Text, 90)
				} else {
					actKind = "reasoning"
					actSummary = compactLiveSnippet(firstNonEmptyStr(th.ModelLabel, string(th.Provider)), 60)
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
				RepoName:         repoName,
				Title:            th.displayTitle(),
				IsActive:         th.ID == a.ActiveThreadID,
				Provider:         string(th.Provider),
				ModelLabel:       strings.TrimSpace(th.ModelLabel),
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

func (a *App) buildSessionSnapshot(threadID string) *plugin.SessionSnapshot {
	snap := &plugin.SessionSnapshot{}
	for _, t := range a.Threads {
		if t != nil && t.Status == StatusRunning {
			snap.RunningThreads++
		}
	}
	var th *Thread
	if id := strings.TrimSpace(threadID); id != "" {
		th = a.threadByID(id)
	}
	if th == nil {
		th = a.activeThread()
	}
	if th == nil {
		return snap
	}

	snap.ThreadID = th.ID
	snap.Title = th.displayTitle()
	snap.Provider = string(th.Provider)
	snap.SessionID = th.SessionID
	snap.ModelID = th.ModelID
	snap.ModelLabel = th.ModelLabel
	snap.WorktreePath = th.WorktreePath
	switch th.Status {
	case StatusRunning:
		snap.Status = "running"
	case StatusWaiting:
		snap.Status = "waiting"
	default:
		snap.Status = "ready"
	}
	snap.ContextUsed = th.ContextUsed
	snap.ContextWindow = th.ContextWindow

	subIdx := 0
	for i, m := range th.Messages {
		if m == nil {
			continue
		}
		step := plugin.SessionUsageStep{
			Index:     i + 1,
			MessageID: m.ID,
			Role:      "assistant",
			Model:     firstNonEmptyStr(th.ModelID, th.ModelLabel),
			TextBytes: len(m.Text),
		}
		if m.IsUser {
			step.Role = "user"
			if strings.Contains(m.Text, "<CONTEXT_SUMMARY>") || strings.HasPrefix(strings.TrimSpace(m.Text), "/compact") {
				step.IsCompact = true
			}
		}
		if !m.startedAt.IsZero() {
			step.StartedAtUnix = m.startedAt.Unix()
		}
		if m.Reasoning != nil {
			for _, rs := range m.Reasoning.Steps {
				step.ThinkingBytes += len(rs)
			}
		}
		if m.Tools != nil {
			for _, it := range m.Tools.Items {
				if it == nil {
					continue
				}
				if it.Kind == "reasoning" {
					if step.ThinkingBytes == 0 {
						step.ThinkingBytes += len(it.Detail)
					}
					continue
				}
				step.ToolCount++
				detailLen := len(it.Detail) + len(it.command) + len(it.Target)
				if it.Kind == "mcp" || strings.HasPrefix(strings.ToLower(it.Label), "mcp") {
					step.MCPToolCount++
				}
				if it.Kind == "subagent" {
					step.SubagentCount++
					step.SubagentBytes += detailLen
					subIdx++
					st := "done"
					if it.Failed {
						st = "error"
					} else if m.ThinkingLive && it.Meta == "" {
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
						Meta:        it.Meta,
						OutputBytes: detailLen,
					})
				} else {
					step.ToolBytes += detailLen
				}
			}
		}
		if len(m.UsageSteps) > 0 && !m.IsUser {
			for si, us := range m.UsageSteps {
				sub := plugin.SessionUsageStep{
					Index:          len(snap.Steps) + 1,
					StepID:         us.StepID,
					MessageID:      m.ID,
					Role:           "assistant",
					AgentRole:      "main",
					IsSubStep:      true,
					Model:          firstNonEmptyStr(us.Model, th.ModelID, th.ModelLabel),
					StartedAtUnix:  us.StartedAtUnix,
					DurationMs:     us.DurationMs,
					TTFTMs:         us.TTFTMs,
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
				if sub.StartedAtUnix == 0 && !m.startedAt.IsZero() {
					sub.StartedAtUnix = m.startedAt.Unix()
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
		if !m.IsUser {
			step.AgentRole = "main"
		}
		snap.Steps = append(snap.Steps, step)
	}
	return snap
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func populateUsageTiming(msg *Message, th *Thread, now time.Time) {
	if msg == nil || msg.Usage == nil {
		return
	}
	start := msg.startedAt
	if start.IsZero() && th != nil {
		start = th.StartedAt
	}
	if start.IsZero() {
		return
	}
	if now.After(start) {
		msg.Usage.DurationMs = now.Sub(start).Milliseconds()
	}
	if !msg.firstTokenAt.IsZero() && msg.firstTokenAt.After(start) {
		msg.Usage.TTFTMs = msg.firstTokenAt.Sub(start).Milliseconds()
	}
	outTok := msg.Usage.OutputTokens + msg.Usage.ThinkingTokens
	if outTok <= 0 {
		return
	}
	var genDur time.Duration
	if !msg.firstTokenAt.IsZero() && now.After(msg.firstTokenAt) {
		genDur = now.Sub(msg.firstTokenAt)
	} else if now.After(start) {
		genDur = now.Sub(start)
	}
	if genDur >= 50*time.Millisecond {
		msg.Usage.TokensPerSec = float64(outTok) / genDur.Seconds()
	}
}

func recordMessageUsageStep(msg *Message, th *Thread, step *agent.StepUsage, now time.Time) {
	if msg == nil || step == nil {
		return
	}
	us := UsageStep{
		StepID:         strings.TrimSpace(step.StepID),
		Model:          strings.TrimSpace(step.Model),
		StartedAtUnix:  now.Unix(),
		DurationMs:     step.DurationMs,
		TTFTMs:         step.TTFTMs,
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
		us.Model = firstNonEmptyStr(th.ModelID, th.ModelLabel)
	}
	if us.ContextWindow == 0 && th != nil {
		us.ContextWindow = th.ContextWindow
	}
	start := msg.stepStartedAt
	if start.IsZero() {
		start = msg.startedAt
	}
	if start.IsZero() && th != nil {
		start = th.StartedAt
	}
	if !start.IsZero() {
		us.StartedAtUnix = start.Unix()
		if us.DurationMs <= 0 && now.After(start) {
			us.DurationMs = now.Sub(start).Milliseconds()
		}
		firstTok := msg.stepFirstTokenAt
		if firstTok.IsZero() && len(msg.UsageSteps) == 0 {
			firstTok = msg.firstTokenAt
		}
		if us.TTFTMs <= 0 && !firstTok.IsZero() && firstTok.After(start) {
			us.TTFTMs = firstTok.Sub(start).Milliseconds()
		}
		outTok := us.OutputTokens + us.ThinkingTokens
		if us.TokensPerSec <= 0 && outTok > 0 {
			var genDur time.Duration
			if !firstTok.IsZero() && now.After(firstTok) {
				genDur = now.Sub(firstTok)
			} else if now.After(start) {
				genDur = now.Sub(start)
			}
			if genDur >= 50*time.Millisecond {
				us.TokensPerSec = float64(outTok) / genDur.Seconds()
			}
		}
	}

	if us.StepID != "" {
		for i := len(msg.UsageSteps) - 1; i >= 0; i-- {
			if msg.UsageSteps[i].StepID == us.StepID {
				prev := msg.UsageSteps[i]
				if us.TTFTMs <= 0 {
					us.TTFTMs = prev.TTFTMs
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
				msg.UsageSteps[i] = us
				return
			}
		}
	}
	msg.UsageSteps = append(msg.UsageSteps, us)
	msg.stepStartedAt = now
	msg.stepFirstTokenAt = time.Time{}
}

func (a *App) evaluatePluginHook(ctx context.Context, req plugin.HookRequest) (*plugin.HookDecision, error) {
	if a == nil || a.Plugins == nil {
		return &plugin.HookDecision{Allow: true}, nil
	}
	return a.ensureEngine().EvaluatePluginHook(ctx, req)
}

func (a *App) firePluginHookAsync(req plugin.HookRequest) {
	if a == nil || a.Plugins == nil {
		return
	}
	a.ensureEngine().FirePluginHookAsync(req)
}

func (a *App) computeWorktreePath(repo Repo, slug string) string {
	return a.ensureEngine().ComputeWorktreePath(repo.Path, repo.Name, slug)
}

package mycodeui

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/core"
	"mycode/internal/git"
	"mycode/internal/i18n"
)

// startRealWorktreeAndAgent creates an isolated Git worktree in the background
// and immediately launches the selected CLI agent inside it.
func (a *App) startRealWorktreeAndAgent(repo Repo, th *Thread, msg *Message, prompt string) {
	a.startRealWorktreeAndAgentWithImages(repo, th, msg, prompt, nil)
}

func (a *App) startRealWorktreeAndAgentWithImages(repo Repo, th *Thread, msg *Message, prompt string, images []string) {
	a.publishRemoteEvent("thread.created", map[string]string{"thread_id": th.ID})
	runSetup := a.RunSetupScript
	eng := a.ensureEngine()
	go func() {
		finalBranch, finalWt, logs, err := eng.CreateWorktree(
			context.Background(),
			core.CreateWorktreeRequest{
				RepoID:         repo.ID,
				RepoName:       repo.Name,
				RepoPath:       repo.Path,
				ThreadID:       th.ID,
				WorktreePath:   th.WorktreePath,
				Branch:         th.Branch,
				BaseBranch:     th.BaseBranch,
				Provider:       string(th.Provider),
				RunSetupScript: &runSetup,
			},
		)
		a.runOnUI(func() {
			th.TerminalLogs = append(th.TerminalLogs, logs...)
			if err != nil {
				msg.ThinkingLive = false
				msg.outcome = agent.TurnFailed
				msg.Text = i18n.Tf(a.currentLocaleTag(), "reply.worktreeFailed", map[string]any{"err": err.Error()})
				th.Status = StatusReady
				a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.gitError", map[string]any{"err": err.Error()})
				return
			}
			th.Branch = finalBranch
			th.WorktreePath = finalWt
			a.savePreferences()
			a.launchAgentTurnWithImages(th, msg, prompt, images)
		})
	}()
}

// launchAgentTurn starts a streaming CLI turn for th and updates msg live.
func (a *App) launchAgentTurn(th *Thread, msg *Message, prompt string) {
	a.launchAgentTurnWithImages(th, msg, prompt, nil)
}

// effectiveWorkDir returns the directory on disk where th's agent CLI or
// terminal should execute. Quick chats have no repo/worktree path and default
// to the user's home directory so Finder-launched .app bundles never run in "/".
func (a *App) effectiveWorkDir(th *Thread) string {
	if th != nil && strings.TrimSpace(th.WorktreePath) != "" {
		return expandHome(th.WorktreePath)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	return ""
}

func (a *App) launchAgentTurnWithImages(th *Thread, msg *Message, prompt string, images []string, files ...[]string) {
	useBackground := a.BackgroundRuns && a.background.client != nil && !th.IsDemo && a.PrefsPath != ""
	if a.Runner == nil && !useBackground {
		return
	}
	th.cancelTurn()
	terminalDone := th.closeAgentTUI()
	// A preview or failed launch can also hold a now-stale resume command.
	th.AgentTermCmd = ""
	th.AgentTermErr = ""

	th.Status = StatusRunning
	a.syncSleepInhibitor()
	now := time.Now()
	th.StartedAt = now
	if msg.execution.ID == "" {
		msg.execution = core.NewExecution(executionID(th, msg), string(th.Provider), th.ModelID, th.ModelLabel, "")
	}
	th.LastActiveAt = now
	th.resumeOnQuota = false
	th.pendingGoal = th.goalControlKey(prompt)
	th.Elapsed = "0m 00s"
	msg.ThinkingLive = true
	msg.activityComplete = false
	a.publishRemoteEvent("thread.updated", map[string]string{"thread_id": th.ID})

	var filePaths []string
	for _, list := range files {
		filePaths = append(filePaths, list...)
	}
	wtPath := a.effectiveWorkDir(th)
	hasGitDiffs := a.threadHasGitDiffs(th)
	isMultiRepo, multiSubRepos := a.threadMultiSubRepos(th)
	baseBranch := th.BaseBranch
	isDemo := th.IsDemo
	req := agent.RunRequest{
		MonitorTasks: true,
		Provider:     agent.Provider(th.Provider),
		WorktreePath: wtPath,
		Prompt:       slashCommandPrompt(th, prompt),
		Images:       images,
		Files:        filePaths,
		SessionID:    th.SessionID,
		ForkSession:  th.ForkPending && strings.TrimSpace(th.SessionID) != "",
		Model:        th.ModelID,
		Effort:       th.Effort,
		ServiceTier:  th.ServiceTier,
		Mode:         th.Mode,
		ThreadID:     th.ID,

		ContextWindow:          th.ContextWindowID,
		SessionCacheGeneration: a.background.sessionCacheGeneration + th.cacheGeneration,
	}
	if !req.ForkSession && th.SessionID != "" && (th.Provider == ProviderClaude || th.Provider == ProviderCodex && th.pendingGoal != "") {
		req.SessionGoal = th.goal
	}
	// Decorate only the outgoing request. The visible message, retry text
	// and terminal log must never acquire another copy of the transcript.
	if h := msg.handoff; h != nil {
		req.Prompt = h.prompt(req.Prompt)
		req.HandoffSnapshot = h.snapshot
	}
	if hs := a.hookServer(); hs != nil {
		req.HookURL = hs.ThreadURL(th.ID)
	}
	if a.ProxyMode != config.ProxyModeSystem {
		req.Environment = config.ApplyProxyEnv(os.Environ(), a.ProxyMode, a.ProxyURL, a.NoProxy)
	}

	th.TerminalLogs = append(th.TerminalLogs, fmt.Sprintf("$ %s %q", a.providerRegistry().BinaryName(req.Provider), prompt))

	startedAt := th.StartedAt
	if msg != nil && msg.startedAt.IsZero() {
		if !startedAt.IsZero() {
			msg.startedAt = startedAt
		} else {
			msg.startedAt = time.Now()
		}
		if msg.stepStartedAt.IsZero() {
			msg.stepStartedAt = msg.startedAt
		}
	}
	a.checkpointTurnStart(th, msg, prompt, images, filePaths, startedAt)
	captureBaseline := func(ctx context.Context) turnDiffBaseline {
		if isDemo || !hasGitDiffs || wtPath == "" {
			return turnDiffBaseline{StartedAt: startedAt}
		}
		return core.CaptureTurnDiffBaseline(ctx, wtPath, baseBranch, isMultiRepo, multiSubRepos, startedAt)
	}
	if useBackground {
		a.launchBackgroundRun(th, msg, req, terminalDone, captureBaseline)
		return
	}
	if !th.IsDemo && a.PrefsPath != "" {
		a.savePreferences()
	}

	// Snapshot the worktree's pre-turn diff strictly before spawning the agent CLI
	// (in the same goroutine to guarantee happens-before ordering without blocking
	// the UI frame). Wrapping cancellation lets Stop abort even during snapshot capture.
	runner := a.Runner
	turnCtx, cancelTurn := context.WithCancel(context.Background())
	turnDone := make(chan struct{})
	var (
		handleMu    sync.Mutex
		childHandle *agent.RunHandle
		cancelled   bool
		closeOnce   sync.Once
	)
	finishTurn := func() {
		closeOnce.Do(func() { close(turnDone) })
	}
	wrapperHandle := agent.NewInteractiveRunHandle(func() {
		handleMu.Lock()
		cancelled = true
		ch := childHandle
		handleMu.Unlock()
		cancelTurn()
		if ch != nil {
			ch.Cancel()
		}
	}, turnDone, func(approvalID string, decision agent.ApprovalDecision) bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		if ch != nil {
			return ch.ResolveApproval(approvalID, decision)
		}
		return false
	}).WithTaskStop(func(id string) bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		return ch.StopTask(id)
	}).WithUserInputResolver(func(questionID string, answer string) bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		if ch != nil {
			return ch.ResolveUserInput(questionID, answer)
		}
		return false
	}).WithSteer(func(steerPrompt string, steerImages []string) bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		if ch != nil {
			return ch.Steer(steerPrompt, steerImages)
		}
		return false
	}).WithSteerCheck(func() bool {
		handleMu.Lock()
		ch := childHandle
		handleMu.Unlock()
		return ch != nil && ch.CanSteer()
	})
	th.RunHandle = wrapperHandle
	th.runningMessage = msg
	a.scheduleTopBarPluginRefreshDebounced()

	go func() {
		// The TUI may still be writing its transcript while the PTY shuts down.
		if terminalDone != nil {
			select {
			case <-terminalDone:
			case <-turnCtx.Done():
				finishTurn()
				return
			}
		}
		baseline := captureBaseline(turnCtx)

		handleMu.Lock()
		aborted := cancelled || turnCtx.Err() != nil
		handleMu.Unlock()
		if aborted {
			finishTurn()
			return
		}

		// Stage: pre_prompt (can block or mutate prompt before launching the agent CLI).
		if mutated, allowed, reason := a.ensureEngine().EvaluatePrePrompt(turnCtx, plugin.HookRequest{
			Stage:        plugin.HookPrePrompt,
			RepoID:       th.RepoID,
			ThreadID:     req.ThreadID,
			SessionID:    req.SessionID,
			WorktreePath: req.WorktreePath,
			Branch:       th.Branch,
			BaseBranch:   baseBranch,
			Provider:     string(req.Provider),
			Prompt:       req.Prompt,
		}); !allowed {
			a.postOnUI(func() {
				if th.RunHandle != wrapperHandle {
					return
				}
				th.finishGoalTurn()
				th.RunHandle = nil
				th.runningMessage = nil
				msg.outcome = agent.TurnFailed
				msg.lastError = reason
				msg.finishStream()
				msg.Text = reason
				th.Status = StatusReady
				a.pendingToast = reason
				a.syncThreadTurn(th)
			})
			finishTurn()
			return
		} else if mutated != req.Prompt {
			req.Prompt = mutated
		}

		if req.SessionMCP == nil {
			req.SessionMCP = a.buildSessionMCPConfig(turnCtx, isDemo, req.ThreadID, req.Provider)
		}

		var deltas streamDeltas
		postEvent := func(ev agent.Event, batch *deltaBatch) {
			a.postOnUI(func() {
				if batch != nil {
					ev.Text = deltas.take(batch)
				}
				targetMsg := th.runningMessage
				if targetMsg == nil {
					targetMsg = msg
				}
				// A cancelled process can still deliver frames after a new turn starts.
				if th.RunHandle == wrapperHandle {
					a.applyAgentEventWithBaseline(th, targetMsg, ev, baseline)
				} else if ev.Kind == agent.EventDone && th.RunHandle == nil &&
					th.StartedAt == startedAt && a.threadByID(th.ID) == th {
					a.refreshThreadDiffsWithBaselineAsync(th, targetMsg, baseline, false)
				}
			})
		}
		handle, err := runner.Start(turnCtx, req, func(ev agent.Event) {
			batch, joined := deltas.add(&ev)
			if joined {
				return
			}
			postEvent(ev, batch)
			// Queue the final update before signaling completion so a caller can
			// drain it with the next frame after RunHandle.Done().
			if ev.Kind == agent.EventDone {
				finishTurn()
			}
		})
		if err != nil {
			a.postOnUI(func() {
				if th.RunHandle != wrapperHandle {
					return
				}
				th.finishGoalTurn()
				th.RunHandle = nil
				th.runningMessage = nil
				msg.outcome = agent.TurnFailed
				msg.lastError = err.Error()
				msg.finishStream()
				msg.Text = i18n.Tf(a.currentLocaleTag(), "reply.agentFailed", map[string]any{"err": msg.lastError})
				th.Status = StatusReady
				a.markThreadUnreadAuto(th, true, true)
				th.TerminalLogs = append(th.TerminalLogs, "✕ "+msg.lastError)
				a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": msg.lastError})
				if a.NotifyError {
					a.notifyThreadFailed(th, msg, msg.lastError)
				}
				a.syncThreadTurn(th)
			})
			finishTurn()
			return
		}

		handleMu.Lock()
		childHandle = handle
		abortedAfterStart := cancelled
		handleMu.Unlock()
		if abortedAfterStart && handle != nil {
			handle.Cancel()
		}
	}()
}

type turnDiffBaseline = core.TurnDiffBaseline

func (a *App) applyAgentEvent(th *Thread, msg *Message, ev agent.Event, beforeDiffSnap map[string]string, hasDiffBaseline bool) {
	a.applyAgentEventWithBaseline(th, msg, ev, turnDiffBaseline{
		Snap:  beforeDiffSnap,
		Valid: hasDiffBaseline,
	})
}

func (a *App) applyAgentEventWithBaseline(th *Thread, msg *Message, ev agent.Event, baseline turnDiffBaseline) {
	// A follow-up moves runningMessage, but live task events still belong
	// to the original reply. Route before syncing that reply's signals.
	if th != nil && (ev.Kind == agent.EventToolUpdate || ev.Kind == agent.EventToolEnd) {
		for _, task := range th.tasks {
			if matchesTask(ev.ToolID, task) {
				if owner, _ := th.taskTool(task, ev.ToolID); owner != nil {
					msg = owner
				}
				break
			}
		}
	}
	if ev.Kind == agent.EventGoal {
		a.applyGoalReport(th, msg, ev)
		return
	}
	// Claude repeats the session ID on each chunk. A pending fork still
	// needs the acknowledgement even when the ID happens to be unchanged.
	if ev.Kind == agent.EventSession && ev.SessionID == th.SessionID && !th.ForkPending {
		return
	}
	defer func() {
		if th != nil {
			switch ev.Kind {
			case agent.EventText, agent.EventThinking, agent.EventToolUpdate:
				a.publishRemoteDelta(th.ID)
			case agent.EventDone:
				a.publishRemoteEvent("thread.finished", map[string]string{"thread_id": th.ID})
			case agent.EventQuestions:
				a.publishRemoteEvent("question.updated", map[string]string{"thread_id": th.ID})
			case agent.EventApproval:
				a.publishRemoteEvent("approval.requested", map[string]string{"thread_id": th.ID})
			case agent.EventToolStart, agent.EventToolEnd, agent.EventToolDiscard, agent.EventPlan, agent.EventStatus, agent.EventError:
				a.publishRemoteEvent("thread.updated", map[string]string{"thread_id": th.ID})
			}
		}
		a.syncAgentEvent(th, msg, ev.Kind)
	}()
	wasMonitoring := th.monitoringTasks()
	if !th.StartedAt.IsZero() {
		d := time.Since(th.StartedAt).Round(time.Second)
		th.Elapsed = fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
	}

	if msg.retry != nil {
		switch ev.Kind {
		case agent.EventText, agent.EventThinking, agent.EventToolStart, agent.EventTurnCompleted:
			// Pi may stream a partial response before auto_retry_end reports failure.
			if msg.retryNeedsResult {
				break
			}
			a.settleRetry(msg, a.t("chat.retryRecovered"), false)
			if a.canSyncSignals() {
				bumpSig(msg.activityRev)
			}
		case agent.EventError:
			a.settleRetry(msg, ev.Err, true)
		}
	}
	switch ev.Kind {
	case agent.EventSession:
		// Keep a failed fork pending for the next attempt.
		if ev.SessionID != "" {
			th.ForkPending = false
			msg.handoff = nil
		}
		a.setThreadSession(th, ev.SessionID)

	case agent.EventSessionConfig:
		if ev.SessionConfig != nil && ev.SessionID == th.SessionID {
			a.applySessionConfig(th, msg, ev.SessionConfig)
		}

	case agent.EventThinking:
		if strings.TrimSpace(ev.Text) != "" {
			now := time.Now()
			if msg.firstTokenAt.IsZero() {
				msg.firstTokenAt = now
			}
			if msg.stepFirstTokenAt.IsZero() {
				msg.stepFirstTokenAt = now
			}
		}
		if ev.BlockID != "" {
			a.applyThinkingBlock(th, msg, ev)
			return
		}
		if strings.TrimSpace(ev.Text) == "" {
			return
		}
		if msg.Reasoning == nil {
			msg.Reasoning = &ReasoningBlock{
				ID:       a.nextID("rs"),
				Duration: "1s",
				Open:     false,
			}
		}
		// Coalesce streaming thinking chunks cleanly while preserving distinct
		// reasoning phases interleaved between tool calls in chronological order.
		if msg.Tools == nil {
			msg.Tools = &ToolCallGroup{
				ID:   a.nextID("tg"),
				Open: true,
			}
		}
		if n := len(msg.Tools.Items); n > 0 && msg.Tools.Items[n-1].Kind == "reasoning" && msg.Tools.Items[n-1].textOffset == len(msg.Text) {
			last := msg.Tools.Items[n-1]
			// Always concatenate contiguous streaming thinking chunks verbatim;
			// separate reasoning phases after tool calls create a new item below.
			last.Detail += ev.Text
			if len(msg.Reasoning.Steps) > 0 {
				msg.Reasoning.Steps[len(msg.Reasoning.Steps)-1] = last.Detail
			} else {
				msg.Reasoning.Steps = append(msg.Reasoning.Steps, last.Detail)
			}
		} else {
			msg.appendActivity(&ToolCallItem{
				ID:     a.nextID("rs"),
				Kind:   "reasoning",
				Label:  "Reasoning",
				Detail: ev.Text,
				Open:   false,
			})
			msg.Reasoning.Steps = append(msg.Reasoning.Steps, ev.Text)
		}
		if !th.StartedAt.IsZero() {
			sec := max(1, int(time.Since(th.StartedAt).Seconds()))
			msg.Reasoning.Duration = fmt.Sprintf("%ds", sec)
		}

	case agent.EventText:
		if ev.Text != "" {
			now := time.Now()
			if msg.firstTokenAt.IsZero() {
				msg.firstTokenAt = now
			}
			if msg.stepFirstTokenAt.IsZero() {
				msg.stepFirstTokenAt = now
			}
		}
		if ev.BlockID != "" {
			msg.applyTextBlock(ev)
			return
		}
		var items []*ToolCallItem
		if msg.Tools != nil {
			items = msg.Tools.Items
		}
		msg.Text = msg.textStream.Append(msg.Text, ev, len(items), func(i int) (string, *int) {
			return items[i].Kind, &items[i].textOffset
		})

	case agent.EventToolStart, agent.EventToolUpdate, agent.EventToolEnd:
		var target *ToolCallItem
		if msg.Tools != nil {
			for i := len(msg.Tools.Items) - 1; i >= 0; i-- {
				it := msg.Tools.Items[i]
				if (ev.ToolID != "" && it.ID == ev.ToolID) ||
					(ev.ToolID == "" && ev.Kind != agent.EventToolStart && it.Running) {
					target = it
					break
				}
			}
		}
		if target == nil {
			if ev.Kind == agent.EventToolUpdate && ev.ToolKind != "subagent" {
				return
			}
			// Some providers emit a file change only when it completes.
			if msg.Tools == nil {
				msg.Tools = &ToolCallGroup{ID: a.nextID("tg"), Open: true}
			}
			target = &ToolCallItem{
				ID:       ev.ToolID,
				ParentID: ev.ToolParentID,
				Kind:     ev.ToolKind,
				Label:    i18n.T(a.currentLocaleTag(), "chat.toolCall"),
				Meta:     "running",
				Running:  true,
				blockID:  ev.BlockID,
			}
			if target.ID == "" {
				target.ID = a.nextID("tc")
			}
			if target.Kind == "" {
				target.Kind = "file"
			}
			msg.appendActivity(target)
		}
		if ev.ToolKind != "" {
			target.Kind = ev.ToolKind
		}
		if ev.ToolAction != "" {
			target.Action = ev.ToolAction
		}
		if ev.ToolTarget != "" {
			target.Target = ev.ToolTarget
		}
		if ev.ToolSummary != "" {
			target.Summary = ev.ToolSummary
		}
		if ev.ToolCommand != "" {
			target.command = ev.ToolCommand
		}
		if ev.ToolLabel != "" {
			target.Label = ev.ToolLabel
		}
		if ev.ToolHookName != "" {
			target.HookName = ev.ToolHookName
		}
		if ev.ToolParentID != "" {
			target.ParentID = ev.ToolParentID
		}
		if ev.ToolDetail != "" || ev.ToolImages != nil {
			target.Detail = ev.ToolDetail
			target.fullOutput = ev.ToolFullOutput
		}
		if ev.ToolImages != nil {
			target.Images = ev.ToolImages
		}
		if target.Kind == "subagent" && ev.ToolDetail != "" {
			if ev.Kind == agent.EventToolUpdate {
				target.workerText = ev.ToolDetail
			}
			if ev.Kind == agent.EventToolEnd && target.workerText != "" && !strings.Contains(ev.ToolDetail, target.workerText) {
				target.Detail = agent.WorkerPreview(target.workerText + "\n\n" + ev.ToolDetail)
			}
		}
		if ev.Kind == agent.EventToolStart || target.Kind == "subagent" {
			a.scheduleTopBarPluginRefreshDebounced()
		}
		if ev.Kind == agent.EventToolUpdate && ev.ToolMeta != "" && target.Running {
			target.Meta = ev.ToolMeta
		}
		if ev.Kind == agent.EventToolEnd {
			target.Running = false
			msg.stepStartedAt = time.Now()
			msg.stepFirstTokenAt = time.Time{}
			target.Failed = ev.ToolError || (ev.ToolExitCode != nil && *ev.ToolExitCode != 0)
			target.Meta = ev.ToolMeta
			if target.Meta == "" {
				target.Meta = "done"
			}
			if ev.ToolExitCode != nil {
				code := *ev.ToolExitCode
				target.ExitCode = &code
			}
			a.scheduleTopBarPluginRefreshDebounced()
			a.firePluginHookAsync(plugin.HookRequest{
				Stage:        plugin.HookPostToolUse,
				RepoID:       th.RepoID,
				ThreadID:     th.ID,
				SessionID:    th.SessionID,
				WorktreePath: th.WorktreePath,
				Branch:       th.Branch,
				Provider:     string(th.Provider),
				ToolName:     target.Label,
				ToolCommand:  target.command,
				ToolOutput:   ev.ToolDetail,
			})
			if !target.Failed && target.Meta != "denied" && target.Meta != "stopped" {
				if pr := extractCreatedPR(target.command, ev.ToolDetail); pr != nil {
					// A reply can create several PRs. Keep its most recent creation.
					msg.CreatedPR = pr
					if a.canSyncSignals() {
						bumpSig(th.sessionRev)
					}
					a.watchCI(th, msg, pr, "", "")
				} else if r := a.repoByID(th.RepoID); r != nil {
					if branch, oid := pushedBranch(target.command, ev.ToolDetail, r.RemoteSlug); branch != "" {
						a.watchCI(th, msg, nil, branch, oid)
					}
				}
			}
		}
		updateToolGroupLabel(msg.Tools)

	case agent.EventToolDiscard:
		if msg.Tools != nil {
			msg.Tools.Items = slices.DeleteFunc(msg.Tools.Items, func(item *ToolCallItem) bool { return item.ID == ev.ToolID })
			updateToolGroupLabel(msg.Tools)
		}

	case agent.EventPlan:
		if len(ev.PlanSteps) > 0 {
			steps := make([]PlanStep, len(ev.PlanSteps))
			for i, s := range ev.PlanSteps {
				steps[i] = PlanStep{Title: s.Title, Status: s.Status}
			}
			if len(msg.PlanSteps) == 0 {
				msg.PlanOpen = true
			}
			msg.PlanSteps = steps
		}

	case agent.EventQuestions:
		if len(ev.Questions) > 0 {
			card := newQuestionCardState(ev.Questions, true)
			card.QuestionID = ev.QuestionID
			card.toolID = ev.ToolID
			card.offset = len(msg.Text)
			if msg.Tools != nil {
				card.toolIndex = len(msg.Tools.Items)
			}
			if ev.AsyncQuestionID != "" {
				card.ID = "async-" + ev.AsyncQuestionID
				card.ReplyAsMessage = true
				if ev.Text != "" && strings.HasSuffix(msg.Text, ev.Text) {
					card.SourceText = ev.Text
					card.SourceEnd = len(msg.Text)
				}
				msg.LiveQuestions = append(msg.LiveQuestions, card)
			} else if ev.QuestionRequest != nil {
				card.ID = a.nextID("q")
				card.Responder = ev.QuestionRequest
				card.backgroundPending = th.background != nil
				msg.LiveQuestions = append(msg.LiveQuestions, card)
			} else {
				msg.Questions = card
				card.backgroundPending = th.background != nil && ev.QuestionID != ""
			}
			if card.ReplyAsMessage || card.blocking(msg) {
				a.notifyThreadQuestion(th, msg, card)
			}
			a.markThreadUnreadAuto(th, true, false)
		} else {
			for _, card := range msg.LiveQuestions {
				if card.Responder != nil && !card.Responder.Pending() && !card.Submitted {
					a.applyQuestionDecision(th, card, nil, true)
				}
			}
		}
		// Set the state before syncAgentEvent publishes the sidebar signal.
		th.refreshRequestStatus()
		a.scheduleTopBarPluginRefreshDebounced()

	case agent.EventUsage:
		if ev.Usage != nil {
			now := time.Now()
			if ev.Usage.Step != nil {
				recordMessageUsageStep(msg, th, ev.Usage.Step, now)
			}
			ctxUsed := ev.Usage.ContextUsed
			ctxWin := ev.Usage.ContextWindow
			if ctxUsed == 0 && ev.Usage.Step != nil {
				ctxUsed = ev.Usage.Step.ContextUsed
			}
			if ctxWin == 0 && ev.Usage.Step != nil {
				ctxWin = ev.Usage.Step.ContextWindow
			}
			if ctxWin == 0 && th.Provider == ProviderCodeBuddy && th.ContextOptions != nil {
				ctxWin = th.ContextWindow
			}
			if !ev.Usage.StepOnly {
				inTok := ev.Usage.InputTokens
				outTok := ev.Usage.OutputTokens
				cachedTok := ev.Usage.CachedTokens
				thinkTok := ev.Usage.ThinkingTokens
				totalTok := ev.Usage.TotalTokens
				costUSD := ev.Usage.CostUSD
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
				populateUsageTiming(msg, th, now)
			}
			if ctxUsed > 0 {
				th.ContextUsed = ctxUsed
			}
			if ctxWin > 0 {
				th.ContextWindow = ctxWin
			}
			if th.ID == a.ActiveThreadID {
				a.scheduleTopBarPluginRefresh()
			}
		}

	case agent.EventCommands:
		// A reported empty list differs from a session that has not reported yet.
		th.AvailableCommands = append([]agent.SlashCommand{}, ev.Commands...)
		if th.supportsGoal() {
			th.goalFallback = ""
		} else {
			a.discardGoalControls(th, true)
		}

	case agent.EventSessionInfo:
		if title := ev.TitleForSession(th.SessionID); title != "" && title != th.Title {
			th.Title = title
			if !th.IsDemo {
				a.savePreferences()
			}
			if th.CustomTitle == "" {
				// Session bindings update the labels without replacing a pressed tab.
				if a.CommandPalette.Open {
					a.markOverlays()
				}
				a.publishRemoteEvent("thread.updated", map[string]string{"thread_id": th.ID})
			}
		}

	case agent.EventSuggestions:
		if len(ev.Suggestions) > 0 {
			msg.Suggestions = append([]string(nil), ev.Suggestions...)
		}

	case agent.EventGoalFallback:
		th.goalFallback = ev.Text
		msg.outcome = core.TurnOutcome(msg.outcome, ev)
		msg.lastError = a.t("goal.tuiOnly")
		msg.Text = msg.lastError
		msg.syncSignals()
	case agent.EventStatus:
		if ev.StatusKey != "" {
			// An explicit Codex action can echo the transition already recorded
			// from the goal notification. Keep the objective-bearing entry.
			if strings.HasPrefix(ev.StatusKey, "goal.") && msg.Tools != nil && len(msg.Tools.Items) > 0 {
				last := msg.Tools.Items[len(msg.Tools.Items)-1]
				if last.Kind == "status" && last.Label == a.t(ev.StatusKey) {
					return
				}
			}
			a.updateStatus(msg, ev)
			return
		}
		a.appendAgentStatus(msg, ev.Text)

	case agent.EventApproval:
		th.Status = StatusWaiting
		var params []ApprovalParam
		for _, p := range ev.ApprovalParams {
			params = append(params, ApprovalParam{Key: p.Key, Value: p.Value})
		}
		msg.Approvals = append(msg.Approvals, &ApprovalCard{
			ID:             a.nextID("ap"),
			HookApprovalID: ev.ApprovalID,
			ToolID:         ev.ToolID,
			Risk:           ev.ApprovalRisk,
			Headline:       ev.ApprovalHeadline,
			Note:           ev.ApprovalNote,
			Params:         params,
			Options:        ev.ApprovalOptions,
			State:          ApprovalPending,
		})
		a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.hookWaiting", map[string]any{"title": th.displayTitle()})
		if a.NotifyApproval {
			a.notifyThreadApproval(th, ev.ApprovalID, ev.ApprovalHeadline, ev.ApprovalNote, params)
		}
		a.markThreadUnreadAuto(th, true, false)

	case agent.EventLog:
		if ev.Text != "" {
			th.TerminalLogs = append(th.TerminalLogs, ev.Text)
			if len(th.TerminalLogs) > 300 {
				th.TerminalLogs = th.TerminalLogs[len(th.TerminalLogs)-300:]
			}
		}

	case agent.EventError:
		msg.outcome = core.TurnOutcome(msg.outcome, ev)
		if ev.Err != "" {
			msg.lastError = ev.Err
			if msg.Text != "" {
				msg.Text += "\n\n"
			}
			msg.Text += i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": ev.Err})
			th.TerminalLogs = append(th.TerminalLogs, "✕ "+ev.Err)
			a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": ev.Err})
		}

	case agent.EventBackgroundTasks:
		th.updateTasks(msg, ev.Tasks)
		a.publishRemoteEvent("thread.updated", map[string]string{"thread_id": th.ID})
	case agent.EventTurnCompleted:
		msg.completeActivity()
		a.invalidateLocalImageChecks()

	case agent.EventDone:
		th.tasks = nil
		a.invalidateLocalImageChecks()
		msg.outcome = core.TurnOutcome(msg.outcome, ev)
		if msg.outcome != agent.TurnFailed {
			msg.handoff = nil
		}
		if a.closing.Load() {
			a.checkpointInterruptedOnClose(th, msg)
		} else if msg.outcome == agent.TurnInterrupted && ev.Text == "" && !th.IsDemo {
			if msg.recovery != nil {
				msg.recovery.Pending = false
				msg.recovery.InterruptedAt = time.Now()
				if msg.recovery.Reason == "" {
					msg.recovery.Reason = "interrupted"
				}
				if strings.TrimSpace(msg.recovery.SessionID) == "" {
					msg.recovery.SessionID = strings.TrimSpace(th.SessionID)
				}
			}
		} else {
			msg.recovery = nil
		}
		msg.finishStream()
		now := a.sidebarNow()
		msg.finishedAt = now
		if msg.Usage != nil {
			populateUsageTiming(msg, th, now)
		}
		if len(msg.PlanSteps) > 0 {
			allDone := true
			for _, st := range msg.PlanSteps {
				if st.Status != "done" && st.Status != "skipped" {
					allDone = false
					break
				}
			}
			if allDone {
				msg.PlanOpen = false
			}
		}
		start := msg.startedAt
		if start.IsZero() {
			start = th.StartedAt
		}
		if !start.IsZero() && msg.WorkDuration == "" {
			msg.WorkDuration = formatElapsedSince(start)
		}
		th.finishGoalTurn()
		th.RunHandle = nil
		th.runningMessage = nil
		th.LastActiveAt = time.Now()
		th.Status = StatusReady
		if th.pendingApproval() != nil {
			th.Status = StatusWaiting
		}
		locale := a.currentLocaleTag()
		var interruptedReason string
		switch msg.outcome {
		case agent.TurnFailed:
			th.TerminalLogs = append(th.TerminalLogs, "✕ "+i18n.T(locale, "reply.turnFailed"))
		case agent.TurnCancelled, agent.TurnInterrupted:
			key := "reply.turnCancelled"
			if msg.outcome == agent.TurnInterrupted {
				key = "reply.turnInterrupted"
			}
			switch ev.Text {
			case "max_tokens":
				key = "reply.turnTokenLimit"
			case "max_turn_requests":
				key = "reply.turnRequestLimit"
			case "refusal":
				key = "reply.turnRefused"
			}
			status := i18n.T(locale, key)
			interruptedReason = status
			th.TerminalLogs = append(th.TerminalLogs, "■ "+status)
			a.appendAgentStatus(msg, status)
		default:
			th.TerminalLogs = append(th.TerminalLogs, "✓ "+i18n.Tf(locale, "toast.agentFinished", map[string]any{
				"model": th.ModelLabel, "title": th.displayTitle(),
			}))
		}
		// A queued follow-up keeps the session running until its final turn settles.
		a.scheduleTopBarPluginRefresh()
		// Explicitly cancelled turns should not trigger a new unread indicator.
		if msg.outcome != agent.TurnCancelled &&
			(len(th.Queue) == 0 || th.Queue[0].paused || msg.outcome != "" || th.pendingApproval() != nil) {
			a.markThreadUnreadAuto(th, false, false)
		}
		if !th.IsDemo {
			a.savePreferences()
			if a.threadHasGitDiffs(th) {
				a.refreshThreadDiffsWithBaselineAsync(th, msg, baseline, false)
			}
		}
		replyText := ""
		if msg != nil {
			replyText = strings.TrimSpace(msg.Text)
			if replyText == "" {
				replyText = strings.TrimSpace(msg.lastError)
			}
		}
		a.firePluginHookAsync(plugin.HookRequest{
			Stage:        plugin.HookOnTurnCompleted,
			RepoID:       th.RepoID,
			ThreadID:     th.ID,
			SessionID:    th.SessionID,
			WorktreePath: th.WorktreePath,
			Branch:       th.Branch,
			Provider:     string(th.Provider),
			Outcome:      string(msg.outcome),
			Meta: map[string]any{
				"reply":             replyText,
				"title":             th.displayTitle(),
				"model":             th.ModelLabel,
				"sidebar_group":     th.SidebarGroup,
				"source_plugin":     th.SourcePlugin,
				"persona_entity_id": th.PersonaEntityID,
			},
		})
		if len(th.Queue) > 0 && !th.Queue[0].paused && core.CanAdvanceQueue(msg.outcome, th.pendingApproval() != nil) {
			next := th.Queue[0]
			th.Queue = th.Queue[1:]
			a.dispatchQueuedMessage(nil, th, next)
			return
		}
		// Tool updates and Markdown choices only become interactive after streaming.
		// The transcript resolver also filters out echoes of live questions.
		var question *QuestionCardState
		if msg.outcome == "" {
			_, question = pendingTextQuestion(msg, th)
			if question != nil {
				a.notifyThreadQuestion(th, msg, question)
			}
		}
		if question == nil || !a.NotifyApproval {
			switch msg.outcome {
			case "":
				if a.NotifyComplete {
					a.notifyThreadCompleted(th, msg)
				}
			case agent.TurnFailed:
				if a.NotifyError {
					a.notifyThreadFailed(th, msg, msg.lastError)
				}
			case agent.TurnInterrupted:
				if a.NotifyError {
					a.notifyThreadInterrupted(th, msg, interruptedReason)
				}
			}
		}
	}
	// Claude may announce tasks before turn completion, Codex after it.
	// Drain exactly one queued prompt when both signals have arrived.
	if !wasMonitoring && th.monitoringTasks() && len(th.Queue) > 0 && !th.Queue[0].paused && core.CanAdvanceQueue(msg.outcome, th.pendingApproval() != nil) {
		if a.continueWithTasks(nil, th, th.Queue[0]) {
			th.Queue = th.Queue[1:]
			a.publishQueue(th)
		}
	}
}

func (a *App) appendAgentStatus(msg *Message, text string) {
	if text = strings.TrimSpace(text); text == "" {
		return
	}
	a.addStatusItem(msg, text, "")
}

func (m *Message) completeActivity() {
	// The provider can finish before its process exits. Preserve any group
	// the user reopens between those two events.
	if m.activityComplete {
		return
	}
	m.activityComplete = true
	if m.Reasoning != nil {
		m.Reasoning.Open = false
	}
	if m.Tools != nil {
		m.Tools.Open = false
		for _, item := range m.Tools.Items {
			item.groupOpen = nil
			if item.Kind == "reasoning" {
				item.Open = false
			}
		}
	}
}

func (m *Message) finishStream() {
	m.finishOutput()
	m.clearAgentRequests()
}

func (m *Message) clearAgentRequests() {
	for _, card := range m.LiveQuestions {
		// Only a successful reply may keep its optional questions actionable.
		if m.outcome != "" && card.ReplyAsMessage && !card.Submitted {
			card.Skipped = true
			clear(card.Answers)
		}
		card.Responder = nil
		card.backgroundPending = false
	}
	if m.Questions != nil {
		m.Questions.backgroundPending = false
	}
	for _, ap := range m.Approvals {
		if ap.State == ApprovalPending {
			ap.State = ApprovalCancelled
		}
	}
}

func (m *Message) finishOutput() {
	m.textBlocks = nil
	m.ThinkingLive = false
	m.completeActivity()
	m.WorkOpen = false
	m.WorkLiveCollapsed = false
	if m.Tools == nil {
		return
	}
	for _, it := range m.Tools.Items {
		if it.Running {
			it.Running = false
			it.Meta = "stopped"
		}
	}
	updateToolGroupLabel(m.Tools)
}

func updateToolGroupLabel(g *ToolCallGroup) {
	if g == nil {
		return
	}
	running := 0
	for _, it := range g.Items {
		if it.Running {
			running++
		}
	}
	n := len(g.Items)
	if running > 0 {
		if n == 1 {
			g.Label = "Using 1 tool"
		} else {
			g.Label = fmt.Sprintf("Using %d tools", n)
		}
		return
	}
	if n == 1 {
		g.Label = "Used 1 tool"
	} else {
		g.Label = fmt.Sprintf("Used %d tools", n)
	}
}

var (
	// shortcut: matches direct gh invocations, including a standard shell wrapper, until a provider reports PR creation explicitly.
	prCreateCommandRe = regexp.MustCompile(`^(?:(?:/[^\s'"]*/)?(?:sh|bash|zsh)[\t ]+-(?:l)?c[\t ]+['"])?(?:/[^\s'"]*/)?gh[\t ]+pr[\t ]+create(?:[\t ]|['"]?$)`)
	prPreviewFlagRe   = regexp.MustCompile(`[\t ]--(?:dry-run|help)(?:[\t =]|['"]?$)`)
	prTitleFlagRe     = regexp.MustCompile(`--title(?:=|\s+)(?:"([^"]+)"|'([^']+)')`)
)

func extractCreatedPR(command, output string) *PRBadge {
	command = strings.TrimSpace(command)
	if !prCreateCommandRe.MatchString(command) || prPreviewFlagRe.MatchString(command) {
		return nil
	}

	// Command output can quote source code or mention an unrelated PR. Only
	// accept the standalone URL returned by the creation command.
	var badge *PRBadge
	for line := range strings.SplitSeq(output, "\n") {
		raw := strings.TrimSpace(line)
		if slug, number, ok := git.ParseGitHubPR(raw); ok {
			if badge != nil && badge.URL != raw {
				return nil
			}
			_, repo, _ := strings.Cut(slug, "/")
			badge = &PRBadge{Repo: repo, Number: number, URL: raw}
		}
	}
	if badge != nil {
		if tm := prTitleFlagRe.FindStringSubmatch(command); tm != nil {
			badge.Title = strings.TrimSpace(tm[1] + tm[2])
		}
	}
	return badge
}

func (th *Thread) cancelTurn() {
	if th.RunHandle == nil {
		return
	}
	th.sessionRelease = th.RunHandle.Done()
	th.RunHandle.Cancel()
	th.tasks = nil
	th.finishGoalTurn()
	th.RunHandle = nil
	if msg := th.runningMessage; msg != nil {
		msg.outcome = agent.TurnCancelled
		msg.finishStream()
		if msg.finishedAt.IsZero() {
			msg.finishedAt = time.Now()
		}
		th.runningMessage = nil
	}
	th.Status = StatusReady
}

func (a *App) stopThreadRun(th *Thread, m *Message) {
	if th.background != nil {
		th.RunHandle.Cancel()
		return
	}
	if th.runningMessage != nil {
		m = th.runningMessage
	}
	th.cancelTurn()
	if m != nil {
		m.outcome = agent.TurnCancelled
		m.finishStream()
		if m.finishedAt.IsZero() {
			m.finishedAt = a.sidebarNow()
		}
		a.appendAgentStatus(m, a.t("reply.agentStopped"))
	}
	th.Status = StatusReady
	th.TerminalLogs = append(th.TerminalLogs, "■ "+a.t("reply.agentStopped"))
	a.scheduleTopBarPluginRefreshDebounced()
	if !th.IsDemo {
		a.savePreferences()
	}
}

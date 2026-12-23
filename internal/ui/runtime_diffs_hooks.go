package mycodeui

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core"
	"mycode/internal/git"
	"mycode/internal/i18n"
	"mycode/internal/process"
	"mycode/internal/ui/diff"

	"github.com/egoist/mygo/plugins/terminal"
)

// refreshThreadDiffsAsync re-reads Git status & diffs for a real worktree and
// updates the right-hand Changes inspector (never attaching an inline card).
func (a *App) refreshThreadDiffsAsync(th *Thread, attachToMsg *Message, notify bool) {
	a.refreshThreadDiffsWithBaselineAsync(th, attachToMsg, turnDiffBaseline{}, notify)
}

// openToolFileInRightPanelAsync resolves a clicked tool-row file off the UI
// thread in priority order:
//  1. Live uncommitted diff via core.FetchWorktreeChanges -> select in th.Files.
//  2. Committed branch diff via git.FileDiffAgainstBase -> display in PreviewFile.
//  3. Unchanged local file on disk -> read-only syntax-highlighted PreviewFile.
//
// Using previewRequestSeq prevents an older slow git call from overwriting a
// newer file click when the user clicks multiple rows rapidly.
func (a *App) openToolFileInRightPanelAsync(th *Thread, ref toolFileRef) {
	if th == nil || th.IsDemo || !a.threadHasGitDiffs(th) {
		return
	}
	wtPath := th.WorktreePath
	baseBranch := th.BaseBranch
	isMultiRepo, multiSubRepos := a.threadMultiSubRepos(th)
	relPath := ref.RelPath
	a.invalidatePreviewRequest()
	reqSeq := a.previewRequestSeq

	a.diffRefreshWG.Add(1)
	go func() {
		defer a.diffRefreshWG.Done()
		ctx := context.Background()
		changes, statusErr := core.FetchWorktreeChanges(ctx, wtPath, baseBranch, isMultiRepo, multiSubRepos)
		var files []*DiffFile
		matchedIdx := -1
		if statusErr == nil {
			files = buildDiffFiles(changes)
			matchedIdx = findDiffFileIndex(files, relPath)
		}

		var fallbackPreview *DiffFile
		if matchedIdx < 0 {
			if core.AcquireDiffWorker(ctx) != nil {
				return
			}
			defer core.ReleaseDiffWorker()
			var branchCh *git.FileChange
			var branchErr error
			if isMultiRepo {
				branchCh, branchErr = git.MultiRepoFileDiffAgainstBase(ctx, wtPath, multiSubRepos, relPath)
			} else {
				branchCh, branchErr = git.FileDiffAgainstBase(ctx, wtPath, baseBranch, relPath)
			}
			if branchErr == nil && branchCh != nil {
				fallbackPreview = newDiffFile(branchCh.Name, branchCh.Path, branchCh.ChangeKind, branchCh.OldContent, branchCh.NewContent)
			} else if absPath := resolveToolFilePath(wtPath, &ref); absPath != "" {
				fallbackPreview = readLocalPreviewFile(absPath, relPath)
			}
		}

		a.runOnUI(func() {
			if statusErr == nil {
				th.Files = files
			}
			if a.ActiveThreadID != th.ID || reqSeq != a.previewRequestSeq {
				a.markDiff()
				return
			}
			if matchedIdx >= 0 {
				a.clearPreviewFile()
				a.ActiveFileIdx = matchedIdx
			} else if fallbackPreview != nil {
				a.setPreviewFile(th.ID, fallbackPreview)
			}
			a.markDiff()
			a.markChat()
		})
	}()
}

// Capture lightweight content digests on the UI thread without materializing
// editor buffers so an unchanged refresh preserves scroll and syntax state.
type diffInputs []struct {
	path, kind       string
	oldHash, newHash [32]byte
	valid            bool
}

func captureDiffInputs(files []*DiffFile) diffInputs {
	inputs := make(diffInputs, len(files))
	for i, file := range files {
		if file == nil {
			continue
		}
		oh, nh, ok := file.contentHashes()
		if !ok {
			continue
		}
		inputs[i].path, inputs[i].kind = file.Path, file.ChangeKind
		inputs[i].oldHash, inputs[i].newHash, inputs[i].valid = oh, nh, true
	}
	return inputs
}

func (inputs diffInputs) matches(changes []git.FileChange) bool {
	if len(inputs) != len(changes) {
		return false
	}
	for i, ch := range changes {
		before := inputs[i]
		if !before.valid || before.path != ch.Path || before.kind != ch.ChangeKind ||
			before.oldHash != sha256.Sum256([]byte(ch.OldContent)) ||
			before.newHash != sha256.Sum256([]byte(ch.NewContent)) {
			return false
		}
	}
	return true
}

func buildDiffFiles(changes []git.FileChange) []*DiffFile {
	var enc diff.Encoder
	files := make([]*DiffFile, 0, len(changes))
	for _, ch := range changes {
		files = append(files, newLazyDiffFile(&enc, ch.Name, ch.Path, ch.ChangeKind, ch.OldContent, ch.NewContent))
	}
	return files
}

// refreshThreadDiffsWithBaselineAsync refreshes th.Files and attaches a
// self-contained changed-files card to attachToMsg whenever files were actually
// modified or locally committed during the turn — ignoring upstream syncs
// (`git pull`, `git merge --ff-only`, `git checkout`, `git reset`, `git rebase`)
// that move HEAD without local file edits.
func (a *App) refreshThreadDiffsWithBaselineAsync(th *Thread, attachToMsg *Message, baseline turnDiffBaseline, notify bool) {
	if th == nil || th.IsDemo || !a.threadHasGitDiffs(th) {
		return
	}
	wtPath := th.WorktreePath
	baseBranch := th.BaseBranch
	isMultiRepo, multiSubRepos := a.threadMultiSubRepos(th)
	previous := captureDiffInputs(th.Files)
	a.diffRefreshWG.Add(1)
	go func() {
		defer a.diffRefreshWG.Done()
		ctx := context.Background()
		changes, err := core.FetchWorktreeChanges(ctx, wtPath, baseBranch, isMultiRepo, multiSubRepos)
		if err != nil {
			a.postOnUI(func() {
				th.diffsLoading = false
				if notify {
					a.toast(i18n.Tf(a.currentLocaleTag(), "toast.gitError", map[string]any{"err": err.Error()}))
				}
				if a.onDiffRefreshDone != nil {
					a.onDiffRefreshDone()
				}
			})
			return
		}

		var turnChanges []git.FileChange
		if attachToMsg != nil && baseline.Valid {
			if isMultiRepo {
				turnChanges = core.FilterChangedFromBaseline(baseline.Snap, changes)
			} else {
				if core.AcquireDiffWorker(ctx) != nil {
					return
				}
				turnChanges = core.ComputeTurnChanges(ctx, wtPath, baseline, changes)
				core.ReleaseDiffWorker()
			}
		}

		changed := !previous.matches(changes)
		var files []*DiffFile
		if changed {
			files = buildDiffFiles(changes)
		}
		snapshot := snapshotChanges(turnChanges, files)
		a.postOnUI(func() {
			th.diffsLoading = false
			th.diffsLoaded = true
			if changed {
				th.Files = files
			}
			a.overlaps.nextIdle = time.Time{}
			if snapshot != nil && attachToMsg.InlineDiff == nil {
				attachToMsg.InlineDiff = snapshot
				a.saveReply(th, attachToMsg)
			}
			if (changed || snapshot != nil) && a.canSyncSignals() {
				bumpSig(th.filesRev)
				if th == a.activeThread() && a.shouldShowDiffPanel() {
					a.markDiff()
				}
			}
			if a.onDiffRefreshDone != nil {
				a.onDiffRefreshDone()
			}
			if changed {
				a.events().Thread("diff.updated", th.ID)
			}
		})
	}()
}

func (a *App) commitAndPushThread(th *Thread, message string, push bool) {
	if th == nil || !a.threadCanCommit(th) {
		return
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		msg = th.Title
	}
	if th.IsDemo {
		if push {
			a.toast(a.tf("toast.committed", map[string]any{"branch": th.Branch}))
		} else {
			a.toast(a.tf("toast.committedLocal", map[string]any{"branch": th.Branch}))
		}
		return
	}
	wt := th.WorktreePath
	branch := th.Branch
	repoID := th.RepoID
	repoName := ""
	if r := a.repoByID(repoID); r != nil {
		repoName = r.Name
	}
	threadID := th.ID
	provider := string(th.Provider)
	baseBranch := th.BaseBranch
	reply := th.latestReply()
	eng := a.ensureEngine()
	go func() {
		summary, pushed, err := eng.CommitWorktree(context.Background(), core.CommitWorktreeRequest{
			RepoID:       repoID,
			RepoName:     repoName,
			ThreadID:     threadID,
			WorktreePath: wt,
			Branch:       branch,
			BaseBranch:   baseBranch,
			Provider:     provider,
			Message:      msg,
			Push:         push,
		})
		a.runOnUI(func() {
			if err != nil {
				th.TerminalLogs = append(th.TerminalLogs, "✕ "+err.Error())
				a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.gitError", map[string]any{"err": err.Error()})
				return
			}
			th.TerminalLogs = append(th.TerminalLogs, "✓ "+summary)
			a.pendingToast = summary
			if pushed {
				a.watchCI(th, reply, nil, branch, "")
			}
			a.refreshThreadDiffsAsync(th, nil, false)
		})
	}()
}

func (a *App) openThreadInIDE(th *Thread) {
	if th == nil || th.IsDemo || !th.hasWorkspaceDir() {
		return
	}
	a.openThreadInInstalledEditor(th, a.activeSelectedEditor())
}

func (a *App) setThreadSession(th *Thread, sessionID string) {
	if sessionID != "" && sessionID != th.SessionID {
		// Pi and ZCode discover worktree commands before the new session ID.
		if th.SessionID != "" && th.Provider != ProviderPi && th.Provider != ProviderZCode {
			th.AvailableCommands = nil
		}
		if th.SessionID != "" {
			a.discardGoalControls(th, true)
			th.pendingGoal = ""
		}
		th.SessionID = sessionID
		if th.runningMessage != nil && th.runningMessage.recovery != nil {
			th.runningMessage.recovery.SessionID = sessionID
		}
		th.goal, th.goalUnsupported, th.resumeOnQuota = nil, false, false
		th.goalFallback = ""
		th.SessionMode = ""
		// A replacement session must report its own capabilities. The explicit
		// choice stays pending until the agent validates it against that list.
		th.ServiceTiers = nil
		th.CurrentTier = ""
		th.ContextOptions = nil
		if th.Provider == ProviderCodeBuddy {
			th.ContextWindow = 0
			th.ContextUsed = 0
		}
		if !th.IsDemo {
			a.saveReply(th, th.runningMessage)
		}
	}
}

func (a *App) handleHookEvent(ev agent.HookEvent) {
	// Stage: pre_tool_use runs off the UI thread BEFORE presenting approval cards
	// via core.Engine.EvaluatePreToolUse.
	// Security invariant: plugins may Deny or Annotate risk, never bypass approval.
	var (
		preToolBlocked     bool
		preToolBlockReason string
		preToolAnnotations []string
	)
	if ev.SessionToken == "" && strings.EqualFold(ev.EventName, "PreToolUse") && a.Plugins != nil {
		res := a.ensureEngine().EvaluatePreToolUse(context.Background(), ev)
		preToolAnnotations = res.Annotations
		if !res.Allowed {
			preToolBlocked = true
			preToolBlockReason = res.BlockReason
		}
	}

	a.postOnUI(func() {
		th := a.threadByID(ev.ThreadID)
		if ev.SessionToken != "" {
			// A closing terminal can report Stop after a new launch in the same tab.
			if th != nil && th.agentTermToken == ev.SessionToken && strings.EqualFold(ev.EventName, "Stop") {
				a.setThreadSession(th, strings.TrimSpace(ev.SessionID))
			}
			return
		}
		if th == nil {
			th = a.activeThread()
		}
		if th == nil {
			return
		}
		locale := a.currentLocaleTag()

		switch strings.ToLower(ev.EventName) {
		case "pretooluse":
			headline := ev.Command
			if headline == "" {
				headline = "Tool · " + ev.ToolName
			} else {
				headline = "Run " + headline
			}
			note := i18n.T(locale, "reply.hookPushNote")
			if len(preToolAnnotations) > 0 {
				note = strings.Join(preToolAnnotations, " · ") + "\n" + note
			}
			if preToolBlocked {
				card := &ApprovalCard{
					ID:             a.nextID("ap"),
					HookApprovalID: ev.ApprovalID,
					RequestedAt:    time.Now().UTC(),
					Risk:           "high",
					Headline:       headline,
					Note:           preToolBlockReason,
					Params: []ApprovalParam{
						{Key: "Worktree", Value: th.WorktreePath},
						{Key: "Branch", Value: th.Branch},
						{Key: "Hook", Value: ev.EventName + " · " + ev.ToolName},
					},
					State: ApprovalDenied,
				}
				th.Messages = append(th.Messages, &Message{
					ID:        a.nextID("msg-hook"),
					Text:      preToolBlockReason,
					Approvals: []*ApprovalCard{card},
				})
				a.pendingToast = preToolBlockReason
				a.syncThreadTurn(th)
				return
			}
			th.Status = StatusWaiting
			th.reportWorkflowProgress()
			th.Messages = append(th.Messages, &Message{
				ID:   a.nextID("msg-hook"),
				Text: i18n.T(locale, "reply.hookPushPrompt"),
				Approvals: []*ApprovalCard{{
					ID:             a.nextID("ap"),
					HookApprovalID: ev.ApprovalID,
					RequestedAt:    time.Now().UTC(),
					Risk:           "high",
					Headline:       headline,
					Note:           note,
					Params: []ApprovalParam{
						{Key: "Worktree", Value: th.WorktreePath},
						{Key: "Branch", Value: th.Branch},
						{Key: "Hook", Value: ev.EventName + " · " + ev.ToolName},
					},
					State: ApprovalPending,
				}},
			})
			a.pendingToast = i18n.Tf(locale, "toast.hookWaiting", map[string]any{"title": th.displayTitle()})
			if a.NotifyApproval {
				a.notifyThreadApproval(th, ev.ApprovalID, headline, ev.Message, nil)
			}
			a.markThreadUnreadAuto(th, true, false)
			a.events().Publish("approval.requested", map[string]string{"thread_id": th.ID, "id": ev.ApprovalID})
			a.syncThreadTurn(th)

		case "stop":
			// The stream runner owns completion while it still has a live turn.
			last := latestAssistantMessage(th)
			if th.RunHandle != nil || (last != nil && last.execution.ID != "" && !last.finishedAt.IsZero() && th.Status == StatusReady && th.AgentTerm == nil) {
				return
			}
			if th.Status == StatusRunning {
				th.Status = StatusReady
			}
			a.markThreadUnreadAuto(th, true, true)
			a.refreshThreadDiffsAsync(th, nil, false)
			if a.NotifyComplete {
				a.notifyThreadCompleted(th, last)
			}
			a.events().Finish(core.TurnReport{ThreadID: th.ID, Status: th.Status.Wire()})
			a.syncThreadTurn(th)

		default:
			msg := ev.Message
			if msg == "" {
				msg = ev.Command
			}
			if msg != "" {
				th.TerminalLogs = append(th.TerminalLogs, "[hook] "+msg)
				a.toast(i18n.Tf(locale, "reply.hookNotification", map[string]any{
					"event": ev.EventName,
					"msg":   msg,
				}))
				if a.canSyncSignals() {
					bumpSig(th.terminalRev)
				}
			}
		}
	})
}

func (a *App) runFallbackShellCommand(th *Thread, cmdLine string) {
	if th == nil {
		return
	}
	th.TerminalLogs = append(th.TerminalLogs, "$ "+cmdLine)
	if th.IsDemo || a.Runner == nil {
		th.TerminalLogs = append(th.TerminalLogs, "✓ exited 0 (in "+th.WorktreePath+")")
		return
	}
	wt := a.effectiveWorkDir(th)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := process.ShellCommand(ctx, cmdLine)
		cmd.Dir = wt
		out, err := cmd.CombinedOutput()
		a.runOnUI(func() {
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if line != "" {
					th.TerminalLogs = append(th.TerminalLogs, line)
				}
			}
			if err != nil {
				th.TerminalLogs = append(th.TerminalLogs, "✕ "+err.Error())
			} else {
				th.TerminalLogs = append(th.TerminalLogs, "✓ exited 0")
			}
			if a.threadHasGitDiffs(th) {
				a.refreshThreadDiffsAsync(th, nil, false)
			}
		})
	}()
}

// isCLIInstalled reports whether provider's binary was found on PATH (defaults
// to true when CLI detection has not been populated in headless tests).
func (a *App) isCLIInstalled(p Provider) (known bool, installed bool) {
	if !a.providerRegistered(p) {
		return true, false
	}
	if len(a.CLIStatus) == 0 {
		return false, true
	}
	st, ok := a.CLIStatus[agent.Provider(p)]
	if !ok {
		return false, true
	}
	return true, st.Installed
}

func (a *App) checkAgentCLI(p Provider) bool {
	if !a.providerRegistered(p) {
		a.toast(a.tf("chat.missingProviderTitle", map[string]any{"agent": a.providerDisplayName(p)}))
		return false
	}
	_, installed := a.isCLIInstalled(p)
	if !installed {
		a.toast(a.agentUnavailableLabel(p))
	}
	return installed
}

// ensureSavedReposRemoved helper used when keeping slices clean.
func removeRepoByID(repos []Repo, id string) []Repo {
	return slices.DeleteFunc(repos, func(r Repo) bool { return r.ID == id })
}

func (th *Thread) closeAgentTUI() <-chan struct{} {
	if th.cancelTUIStart != nil {
		th.cancelTUIStart()
		th.cancelTUIStart = nil
	}
	th.agentTermToken = ""
	if th.AgentTerm == nil {
		return nil
	}
	th.sessionRelease = th.AgentTerm.Done()
	th.AgentTerm.Close()
	th.AgentTerm = nil
	return th.sessionRelease
}

func (th *Thread) needsTUISession() bool {
	return !th.IsDemo && len(th.Messages) > 0 && th.SessionID == ""
}

// ensureAgentTUI launches (or restarts) the interactive CLI TUI inside a
// dedicated libghostty-vt PTY for th, resuming th.SessionID when present.
func (a *App) ensureAgentTUI(th *Thread, restart bool) {
	if th == nil || th.ForkPending || a.isRemovingWorktree(th) {
		return
	}
	if busy, _ := threadActiveRun(th); busy {
		return
	}
	// Only an explicit new-session action may start over an existing chat.
	if !restart && th.needsTUISession() {
		return
	}
	if restart {
		th.closeAgentTUI()
	}
	if th.AgentTerm != nil || th.cancelTUIStart != nil {
		return
	}

	req := agent.RunRequest{
		Provider:     agent.Provider(th.Provider),
		WorktreePath: expandHome(th.WorktreePath),
		SessionID:    th.SessionID,
		Model:        th.ModelID,
		Effort:       th.Effort,
		ServiceTier:  th.ServiceTier,
		Mode:         th.Mode,
		ThreadID:     th.ID,
	}

	reg := a.providerRegistry()
	// Show the command preview while the background launch resolves any
	// installation-dependent arguments.
	previewSpec, _ := reg.BuildInteractiveCommand(req, agent.CLIStatus{}, false)
	th.AgentTermCmd = previewSpec.Display

	open := a.openAgentTerminal
	if open == nil || th.WorktreeCreating {
		return
	}

	var sessionToken string
	hs := a.hookServer()
	if req.Provider == agent.ProviderClaude && hs != nil {
		sessionToken = rand.Text()
		req.HookURL = hs.ThreadURL(th.ID) + "?tui=" + sessionToken
	}
	var env []string
	if hs != nil {
		env = append(env,
			"MYCODE_HOOK_URL="+hs.ThreadURL(th.ID),
			"MYCODE_THREAD_ID="+th.ID,
		)
	}
	dir := a.effectiveWorkDir(th)
	cli := a.CLIStatus[req.Provider]
	if cli.InWSL() {
		req.WorktreePath = dir
	}
	ctx, cancel := context.WithCancel(context.Background())
	th.cancelTUIStart = cancel
	th.AgentTermErr = ""
	released := th.sessionRelease

	// CLI lookup and Ghostty library loading can block the window's event loop.
	go func() {
		if released != nil {
			select {
			case <-released:
			case <-ctx.Done():
				return
			}
		}
		spec, err := reg.BuildInteractiveCommand(req, cli, true)
		if ctx.Err() != nil {
			return
		}
		var term *terminal.Terminal
		var stopClosing func() bool
		if err == nil {
			term, err = open(dir, spec.Command, append(env, spec.Env...))
			if term != nil {
				// The terminal can start before the UI takes ownership. Release it
				// on cancellation even if the window stops processing updates.
				stopClosing = context.AfterFunc(ctx, func() { term.Close() })
			}
		}
		a.runOnUI(func() {
			if ctx.Err() != nil {
				return
			}
			th.cancelTUIStart = nil
			if spec.Display != "" {
				th.AgentTermCmd = spec.Display
			}
			if err != nil {
				cancel()
				th.AgentTermErr = err.Error()
				a.toast(i18n.Tf(a.currentLocaleTag(), "toast.tuiError", map[string]any{"err": err.Error()}))
				return
			}
			if term != nil {
				stopClosing()
				// Font preferences can change while the terminal is opening.
				term.SetFont(terminal.Font{Family: a.EffectiveMonoFont()})
			}
			cancel()
			th.AgentTerm = term
			th.agentTermToken = sessionToken
			th.TerminalLogs = append(th.TerminalLogs, "$ "+spec.Display)
		})
	}()
}

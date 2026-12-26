package mycodeui

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/core"
	"mycode/internal/git"
	"mycode/internal/pluginhost"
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
// for zero-value &App{} test fixtures. Runtime infrastructure pointers (Registry,
// Runner, Plugins, HookServer) are owned canonically by Engine and updated only
// at initialization or via explicit setters (SetRegistry, SetRunner, setPlugins,
// setHookServer).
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
		if eng != nil {
			if a.HookServer != nil {
				eng.SetHookServer(a.HookServer)
			}
			eng.SetWorktreeConfig(a.WorktreeRoot, a.RunSetupScript)
			eng.BindWorkflowHost(&desktopRemoteAdapter{app: a}, a.PrefsPath)
		}
		a.Engine = eng
	}
	a.engineMu.Unlock()
	return eng
}

// SetRegistry updates the ProviderRegistry once on Engine (single source of truth)
// and keeps App's compatibility field synchronized.
func (a *App) SetRegistry(reg *agent.ProviderRegistry) {
	if a == nil {
		return
	}
	a.Registry = reg
	if eng := a.ensureEngine(); eng != nil && reg != nil {
		local, builtin := a.Runner.(*agent.ExecRunner)
		syncRunner := builtin && eng.Runner() == local
		eng.SetRegistry(reg)
		if syncRunner {
			a.Runner = eng.Runner()
		}
	}
}

// SetRunner updates the agent.Runner once on Engine (single source of truth)
// and keeps App's compatibility field synchronized.
func (a *App) SetRunner(r agent.Runner) {
	if a == nil {
		return
	}
	a.Runner = r
	if eng := a.ensureEngine(); eng != nil {
		eng.SetRunner(r)
	}
}

func (a *App) runner() agent.Runner {
	return a.agentService().Runner
}

func (a *App) setPlugins(mgr *pluginhost.Manager) {
	if a == nil {
		return
	}
	if a.Plugins != mgr {
		a.pluginUI.loads.Reset()
		a.pluginUI.views = nil
		a.pluginUI.viewLastUsed = nil
	}
	a.Plugins = mgr
	if eng := a.ensureEngine(); eng != nil {
		eng.SetPluginManager(mgr)
	}
}

func (a *App) pluginManager() *pluginhost.Manager {
	if a == nil {
		return nil
	}
	if eng := a.engineIfInit(); eng != nil {
		if pm := eng.Plugins(); pm != nil {
			return pm
		}
	}
	return a.Plugins
}

func (a *App) setHookServer(hs *agent.HookServer) {
	if a == nil {
		return
	}
	a.HookServer = hs
	if eng := a.ensureEngine(); eng != nil && eng.HookServer() != hs {
		eng.SetHookServer(hs)
	}
}

func (a *App) hookServer() *agent.HookServer {
	return a.agentService().HookServer
}

func (a *App) syncEngineWorktreeConfig() {
	if eng := a.engineIfInit(); eng != nil {
		eng.SetWorktreeConfig(a.WorktreeRoot, a.RunSetupScript)
	}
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
		AvatarPath: r.AvatarPath, ProjectMemory: r.ProjectMemory,
	}
}

func fromCoreRepo(r core.Repo) Repo {
	return Repo{
		ID:         r.ID,
		Name:       r.Name,
		Path:       r.Path,
		BaseBranch: r.BaseBranch,
		Branches:   slices.Clone(r.Branches),
		NonGit:     r.NonGit,
		SubRepos:   slices.Clone(r.SubRepos),
		RemoteHost: r.RemoteHost,
		RemoteSlug: r.RemoteSlug,
		AvatarPath: r.AvatarPath, ProjectMemory: r.ProjectMemory,
		IsDemo: false,
	}
}

func repoToGitInfo(r Repo) git.RepoInfo {
	var subs []git.RepoInfo
	if len(r.SubRepos) > 0 {
		subs = make([]git.RepoInfo, 0, len(r.SubRepos))
		for _, rel := range r.SubRepos {
			subs = append(subs, git.RepoInfo{RelPath: rel})
		}
	}
	return git.RepoInfo{
		Root:       r.Path,
		Name:       r.Name,
		BaseBranch: r.BaseBranch,
		Branches:   slices.Clone(r.Branches),
		IsGit:      !r.NonGit,
		SubRepos:   subs,
		RemoteHost: r.RemoteHost,
		RemoteSlug: r.RemoteSlug,
	}
}

func (a *App) workspaceRepos() []core.Repo {
	repos := make([]core.Repo, 0, len(a.Repos))
	for _, r := range a.Repos {
		if !r.IsDemo {
			repos = append(repos, toCoreRepo(r))
		}
	}
	return repos
}

func (a *App) syncEngineRepos() { a.ensureEngine().SyncRepos(a.workspaceRepos()) }

func (a *App) reposDivergedFromEngine(eng *core.Engine) bool {
	return eng != nil && !eng.Workspaces().Matches(a.workspaceRepos())
}

// WorkspaceSnapshot returns a sanitized read-only snapshot of registered repos
// and the active conversation worktree for PluginHost reverse workspace callbacks.
func (a *App) WorkspaceSnapshot(ctx context.Context) (*plugin.WorkspaceSnapshot, error) {
	var snap *plugin.WorkspaceSnapshot
	build := func() {
		eng := a.ensureEngine()
		eng.SyncRepos(a.workspaceRepos())
		snap = eng.WorkspaceSnapshot()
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
		if agents := a.selectableAgents(); len(agents) > 0 {
			enabled := make([]plugin.EnabledAgentSummary, 0, len(agents))
			for _, opt := range agents {
				entry := plugin.EnabledAgentSummary{
					ID:           string(opt.Provider),
					Name:         cmp.Or(strings.TrimSpace(opt.Name), strings.TrimSpace(opt.Label), string(opt.Provider)),
					DefaultModel: strings.TrimSpace(a.defaultModelIDFor(opt.Provider)),
				}
				seenModel := make(map[string]bool)
				for _, m := range a.modelsForProvider(opt.Provider) {
					mid := strings.TrimSpace(m.ID)
					if mid == "" || seenModel[mid] {
						continue
					}
					seenModel[mid] = true
					lbl := strings.TrimSpace(m.Label)
					if lbl == "" {
						lbl = mid
					}
					entry.Models = append(entry.Models, plugin.AgentModelSummary{
						ID:    mid,
						Label: lbl,
					})
				}
				enabled = append(enabled, entry)
			}
			snap.EnabledAgents = enabled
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
	return a.sessionService().Snapshot(ctx, threadID)
}

// LiveSessionsSnapshot returns a sanitized read-only snapshot of all workspace
// threads, active phases, telemetry, and nested subagents for session.read plugins.
func (a *App) LiveSessionsSnapshot(ctx context.Context) (*plugin.LiveSessionsSnapshot, error) {
	var snap *plugin.LiveSessionsSnapshot
	var profile string
	build := func() {
		profile = a.PrefsPath
		snap = a.buildLiveSessionsSnapshot()
	}
	if a.Win != nil {
		if err := a.runOnUISync(ctx, false, build); err != nil {
			return nil, err
		}
	} else {
		build()
	}
	core.DecorateReviews(snap, profile)
	return snap, nil
}

type threadProjectOptions struct {
	page              *core.MessagePage
	repoNameByID      map[string]string
	includeActiveRun  bool
	includeMessages   bool
	includeDiffLines  bool
	includeDiffTotals bool
	forRemote         bool
	forPersist        bool
}

func cloneScalar[T any](v *T) *T {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func projectUIToolToCore(item *ToolCallItem, forRemote bool) core.ToolCall {
	lbl := item.Label
	hName := item.HookName
	action := item.Action
	target := item.Target
	summary := item.Summary
	if forRemote {
		lbl = cmp.Or(strings.TrimSpace(item.Label), strings.TrimSpace(item.Target), strings.TrimSpace(item.Summary), item.Kind)
		hName = hookName(item)
		if item.Kind != "reasoning" && item.Kind != "status" {
			sem := resolveToolSemantic(item)
			action = sem.Action
			if strings.TrimSpace(target) == "" {
				target = sem.Target
			}
			if strings.TrimSpace(summary) == "" {
				summary = sem.Summary
			}
		}
	}
	return core.ToolCall{
		ID:             item.ID,
		ParentID:       item.ParentID,
		Kind:           item.Kind,
		Action:         action,
		Target:         target,
		Summary:        summary,
		Command:        item.command,
		WorkerText:     item.workerText,
		Label:          lbl,
		HookName:       hName,
		DurationText:   item.Meta,
		IsRunning:      item.Running,
		Failed:         item.Failed,
		Output:         item.Detail,
		ImportedOutput: item.importedOutput,
		Images:         slices.Clone(item.Images),
		Browser:        item.Browser,
		StagePlan:      item.StagePlan,
		PublicSummary:  item.PublicSummary,
		SummaryPending: item.summaryPending,
		Retry:          item.Retry,

		ExitCode:   cloneScalar(item.ExitCode),
		Approval:   item.Approval,
		TextOffset: item.textOffset,
	}
}

func projectUIMessageToCore(th *Thread, m *Message, opts threadProjectOptions) core.Message {
	role := "assistant"
	if m.IsUser {
		role = "user"
	}
	startedAt := m.startedAt
	if startedAt.IsZero() && m.ThinkingLive && th != nil && !th.StartedAt.IsZero() {
		startedAt = th.StartedAt
	}
	if !startedAt.IsZero() {
		startedAt = startedAt.UTC()
	}
	cm := core.Message{
		Execution:        m.execution,
		ID:               m.ID,
		Role:             role,
		Text:             m.Text,
		StartedAt:        startedAt,
		IsStreaming:      m.ThinkingLive,
		HandoffFrom:      string(m.HandoffFrom),
		HandoffTo:        string(m.HandoffTo),
		AutoHandoff:      m.autoHandoff,
		Outcome:          string(m.outcome),
		WorkDuration:     m.WorkDuration,
		Usage:            m.Usage,
		UsageSteps:       m.UsageSteps,
		CreatedPR:        m.CreatedPR,
		CI:               slices.Clone(m.CI),
		BackgroundRun:    m.backgroundRun,
		Recovery:         cloneSavedTurnRecovery(m.recovery),
		TimelineRecorded: m.timelineRecorded,
	}
	if !m.SentAt.IsZero() {
		cm.SentAt = m.SentAt.UTC()
	}
	if !m.finishedAt.IsZero() {
		cm.FinishedAt = m.finishedAt.UTC()
	}
	if opts.forPersist {
		cm.SavedQuestions = m.savedQuestions()
	}
	if m.InlineDiff != nil {
		var files []*DiffFile
		if opts.forPersist && th != nil {
			files = inlineDiffFiles(th, m.InlineDiff)
		} else {
			files = m.InlineDiff.Files
		}
		for _, f := range files {
			if f == nil {
				continue
			}
			cm.ChangedFiles = append(cm.ChangedFiles, core.DiffFile{
				ID: f.Path, Name: f.Name, Path: f.Path, ChangeKind: f.ChangeKind,
				Added: f.Added, Deleted: f.Deleted,
			})
		}
	}
	if len(m.Attachments) != 0 {
		names := make([]string, 0, len(m.Attachments))
		for _, attachment := range m.Attachments {
			names = append(names, attachment.Name)
			if attachment.IsImage && attachment.Path != "" {
				cm.AddImageAttachment(config.SavedImageAttachment{
					ID: attachment.ID, Name: attachment.Name, Path: attachment.Path, Size: attachment.Size,
				})
			}
		}
		cm.AttachedSummary = strings.Join(names, " · ")
	}
	if m.Reasoning != nil && (len(m.Reasoning.Steps) > 0 || opts.forRemote) {
		cm.ReasoningDuration = m.Reasoning.Duration
		cm.ReasoningSteps = append([]string(nil), m.Reasoning.Steps...)
	}
	for i, ps := range m.PlanSteps {
		cm.PlanSteps = append(cm.PlanSteps, core.PlanStep{
			ID:     fmt.Sprintf("%s-p%d", m.ID, i+1),
			Title:  ps.Title,
			Status: ps.Status,
		})
	}
	if m.Tools != nil && len(m.Tools.Items) > 0 {
		cm.Tools = make([]core.ToolCall, 0, len(m.Tools.Items))
		var activities []core.ToolCall
		if opts.forRemote {
			activities = make([]core.ToolCall, 0, len(m.Tools.Items))
		}
		for _, it := range m.Tools.Items {
			if it == nil {
				continue
			}
			ct := projectUIToolToCore(it, opts.forRemote)
			if opts.forRemote {
				activities = append(activities, ct)
				if it.Kind == "reasoning" {
					continue
				}
				cm.ImageFiles = append(cm.ImageFiles, it.Images...)
			}
			cm.Tools = append(cm.Tools, ct)
		}
		if opts.forRemote {
			cm.SetTimelineActivities(activities, m.timelineRecorded)
		}
	}
	if len(m.Approvals) > 0 {
		cm.Approvals = make([]core.MessageApproval, 0, len(m.Approvals))
		for _, ap := range m.Approvals {
			if ap == nil {
				continue
			}
			dec := ""
			switch ap.State {
			case ApprovalApproved:
				dec = "approved"
			case ApprovalDenied:
				dec = "denied"
			case ApprovalCancelled:
				dec = "cancelled"
			}
			cm.Approvals = append(cm.Approvals, core.MessageApproval{
				ID:       ap.ID,
				ToolID:   ap.ToolID,
				Headline: ap.Headline,
				Note:     ap.Note,
				Decision: dec,
			})
		}
	}
	if opts.forRemote && th != nil && len(th.Messages) > 0 {
		last := m == th.Messages[len(th.Messages)-1]
		if last || th.background != nil {
			for _, card := range th.pendingQuestionCards(m) {
				if card.ReplyAsMessage {
					cm.AddAsyncQuestion(questionCardID(m, card), card.Questions, card.SourceText, card.SourceEnd)
				} else {
					cm.Questions = append(cm.Questions, core.Questionnaire{
						ID:        questionCardID(m, card),
						Items:     card.Questions,
						CanCancel: card.Responder != nil,
					})
				}
			}
		}
		if last {
			if prompt, _ := pendingTextQuestion(m, th); prompt != nil {
				cm.PresentTextQuestion(*prompt)
			}
		}
	}
	return cm
}

func projectUIDiffsToCore(files []*DiffFile, includeLines, includeTotals bool) []core.DiffFile {
	out := make([]core.DiffFile, 0, len(files))
	for i, f := range files {
		if f == nil {
			continue
		}
		id := fmt.Sprintf("df-%d", i+1)
		if !includeLines && !includeTotals {
			out = append(out, core.DiffFile{
				ID:         id,
				Name:       f.Name,
				Path:       f.Path,
				ChangeKind: f.ChangeKind,
				Added:      f.Added,
				Deleted:    f.Deleted,
			})
			continue
		}
		oldText, newText, _ := f.diffTexts()
		limit := core.MaxDiffLinesPerFile
		if !includeLines {
			limit = 0
		}
		df := core.BuildDiffFileRange(id, git.FileChange{
			Name:       f.Name,
			Path:       f.Path,
			ChangeKind: f.ChangeKind,
			OldContent: oldText,
			NewContent: newText,
		}, 0, limit)
		if df.Added == 0 && df.Deleted == 0 {
			df.Added = f.Added
			df.Deleted = f.Deleted
		}
		out = append(out, df)
	}
	return out
}

func projectUIPendingApprovalsToCore(th *Thread, repoName string) []core.Approval {
	var out []core.Approval
	for _, m := range th.Messages {
		if m == nil {
			continue
		}
		for _, ap := range m.Approvals {
			if ap == nil || ap.State != ApprovalPending {
				continue
			}
			id := ap.HookApprovalID
			if id == "" {
				id = ap.ID
			}
			out = append(out, core.Approval{
				ID:                   id,
				ThreadID:             th.ID,
				RepoName:             repoName,
				Branch:               th.Branch,
				WorktreeRelativePath: th.WorktreePath,
				Provider:             string(th.Provider),
				ToolName:             "PreToolUse",
				Command:              strings.TrimPrefix(ap.Headline, "Run "),
				CreatedAt:            ap.RequestedAt,
			})
		}
	}
	return out
}

// projectUIThreadToCore is the single canonical Desktop -> core.Thread projection
// shared by plugin session snapshots, preferences persistence, and remote sync.
func (a *App) projectUIThreadToCore(th *Thread, opts threadProjectOptions) core.Thread {
	if th == nil {
		return core.Thread{}
	}
	status := th.Status.Wire()
	if opts.includeActiveRun && status == "ready" && th.RunHandle != nil {
		status = "running"
	}

	repoName := ""
	if opts.repoNameByID != nil {
		repoName = opts.repoNameByID[th.RepoID]
	}
	if repoName == "" && a != nil {
		if r := a.repoByID(th.RepoID); r != nil {
			repoName = r.Name
		}
	}
	if opts.forRemote {
		if repoName == "" && th.WorktreePath != "" {
			repoName = filepath.Base(expandHome(th.WorktreePath))
		}
		if repoName == "" && a != nil {
			repoName = a.t("chat.quickChatPill")
		}
	}

	title := th.displayTitle()
	if opts.forPersist {
		title = th.Title
	}
	model := th.ModelLabel
	if opts.forRemote {
		model = cmp.Or(strings.TrimSpace(th.ModelLabel), strings.TrimSpace(th.ModelID))
	}
	ws := string(th.workspaceMode())
	if opts.forRemote {
		ws = cmp.Or(string(th.Workspace), "worktree")
	}

	var permMode agent.PermissionMode
	if a != nil {
		permMode = a.providerRegistry().NormalizePermissionMode(agent.Provider(th.Provider), th.Mode)
	} else {
		permMode = th.Mode
	}

	ct := core.Thread{
		History:           th.history,
		ID:                th.ID,
		RepoID:            th.RepoID,
		RepoName:          repoName,
		Title:             title,
		CustomTitle:       th.CustomTitle,
		Branch:            th.Branch,
		BaseBranch:        th.BaseBranch,
		WorktreePath:      th.WorktreePath,
		Workspace:         ws,
		Provider:          string(th.Provider),
		Model:             model,
		ModelID:           th.ModelID,
		Effort:            th.Effort,
		ServiceTier:       th.ServiceTier,
		SessionID:         th.SessionID,
		Unread:            th.Unread,
		Pinned:            th.Pinned,
		Goal:              (*config.SavedGoal)(th.goal),
		HandoffSource:     th.HandoffSource,
		HandoffGoal:       th.HandoffGoal,
		ContextWindowID:   th.ContextWindowID,
		SidebarGroup:      th.SidebarGroup,
		SidebarBadge:      th.SidebarBadge,
		SourcePlugin:      th.SourcePlugin,
		PersonaEntityID:   th.PersonaEntityID,
		HiddenFromSidebar: th.HiddenFromSidebar,
		ReviewNotes:       slices.Clone(th.ReviewNotes),
		PermissionMode:    permMode,
		Status:            status,
		ContextUsed:       th.ContextUsed,
		ContextWindow:     th.ContextWindow,
		StartedAt:         th.StartedAt,
	}
	if opts.forPersist {
		// Legacy sessions may have no activity timestamps on the thread.
		// Derive the fallback on hydration or a transcript edit, never on a settings save.
		ct.LastActiveUnix = th.savedActivityUnix
		if !th.LastActiveAt.IsZero() || !th.StartedAt.IsZero() {
			ct.LastActiveUnix = threadLastActiveUnix(th)
		} else if opts.includeMessages {
			if opts.page != nil && ct.LastActiveUnix == 0 {
				// A previously undated prefix cannot contribute a timestamp.
				ct.LastActiveUnix = threadLastActiveUnix(&Thread{Messages: th.Messages[opts.page.Start:opts.page.End]})
			} else {
				ct.LastActiveUnix = threadLastActiveUnix(th)
			}
		}
	}

	if opts.forRemote {
		ct.Added, ct.Deleted = th.diffStats()
		if a != nil {
			if pr := a.currentPR(th); pr != nil {
				ct.PRNumber, ct.PRURL = pr.Number, pr.URL
			}
		}
		for i := len(th.Messages) - 1; i >= 0; i-- {
			if m := th.Messages[i]; m != nil && strings.TrimSpace(m.Text) != "" {
				ct.Snippet = collapseRemoteSnippet(m.Text)
				break
			}
		}
		if ct.Snippet == "" {
			switch status {
			case "running":
				ct.Snippet = "Agent 正在运行中…"
			case "waiting":
				ct.Snippet = "等待批准执行命令…"
			default:
				ct.Snippet = "已就绪"
			}
		}
		updatedAt := th.StartedAt
		// Use activity and the timestamp captured during hydration. A mobile
		// refresh must not stat each transcript on the UI thread.
		if th.LastActiveAt.After(updatedAt) {
			updatedAt = th.LastActiveAt.UTC()
		}
		if updatedAt.IsZero() {
			updatedAt = th.restoredModTime
		}
		if updatedAt.IsZero() {
			updatedAt = time.Now().UTC()
		}
		ct.UpdatedAt = updatedAt
		ct.Diffs = projectUIDiffsToCore(th.Files, opts.includeDiffLines, opts.includeDiffTotals)
	}
	if opts.forPersist && opts.includeMessages && len(th.Queue) > 0 {
		projectUIQueue(&ct, th.Queue)
	} else if opts.forRemote || (opts.includeMessages && len(th.Queue) > 0) {
		ct.CanManageQueue = true
		ct.QueuedMessages = make([]core.Message, 0, len(th.Queue))
		for _, msg := range th.Queue {
			ct.QueuedMessages = append(ct.QueuedMessages, remoteQueuedMessage(msg))
		}
	}

	if opts.includeMessages {
		messages := th.Messages
		if p := opts.page; p != nil {
			messages = messages[p.Start:p.End]
		}
		ct.Messages = make([]core.Message, 0, len(messages))
		for _, m := range messages {
			if m == nil {
				continue
			}
			ct.Messages = append(ct.Messages, projectUIMessageToCore(th, m, opts))
		}
	}
	return ct
}

func projectUIQueue(ct *core.Thread, queue []QueuedMessage) {
	var drafts []config.SavedQueuedPrompt
	for _, msg := range queue {
		drafts = append(drafts, config.SavedQueuedPrompt{
			ID: msg.ID, Text: msg.Text, QuotedFiles: msg.QuotedRefs,
			NeedsContext: msg.needsContext || len(msg.Attachments) > 0 || len(msg.MentionChips) > 0,
		})
	}
	core.RestoreQueue(ct, drafts)
}

func (a *App) restoreMessages(messages []core.Message, prov Provider, seenMsgIDs map[string]bool, repairedIDs *bool) []*Message {
	if len(messages) == 0 {
		return nil
	}
	out := make([]*Message, len(messages))
	for i := range messages {
		out[i] = restoreMessage(&messages[i])
		a.finishRestoringMessage(out[i], prov, seenMsgIDs, repairedIDs)
	}
	return out
}

// This part is independent of the app and can run as each row arrives.
func restoreMessage(cm *core.Message) *Message {
	msg := &Message{
		ID:               cm.ID,
		execution:        cm.Execution,
		startedAt:        cm.StartedAt,
		HandoffFrom:      Provider(cm.HandoffFrom),
		HandoffTo:        Provider(cm.HandoffTo),
		autoHandoff:      cm.AutoHandoff,
		outcome:          agent.TurnOutcome(cm.Outcome),
		IsUser:           cm.Role == "user",
		Text:             cm.Text,
		SentAt:           cm.SentAt,
		finishedAt:       cm.FinishedAt,
		WorkDuration:     cm.WorkDuration,
		backgroundRun:    cloneScalar(cm.BackgroundRun),
		recovery:         cloneSavedTurnRecovery(cm.Recovery),
		Usage:            cloneScalar(cm.Usage),
		UsageSteps:       slices.Clone(cm.UsageSteps),
		CreatedPR:        cloneScalar(cm.CreatedPR),
		CI:               slices.Clone(cm.CI),
		timelineRecorded: cm.TimelineRecorded,
	}
	if msg.backgroundRun != nil {
		msg.backgroundRun.Request = slices.Clone(msg.backgroundRun.Request)
	}
	for _, image := range cm.ImageAttachments {
		msg.Attachments = append(msg.Attachments, Attachment{
			ID: image.ID, Name: image.Name, Path: image.Path, Size: image.Size, IsImage: true,
		})
	}
	msg.restoreQuestions(cm.SavedQuestions)
	if len(cm.ChangedFiles) > 0 {
		paths := make([]string, 0, len(cm.ChangedFiles))
		files := make([]*DiffFile, 0, len(cm.ChangedFiles))
		for _, cf := range cm.ChangedFiles {
			paths = append(paths, cf.Path)
			files = append(files, &DiffFile{
				Name:       cf.Name,
				Path:       cf.Path,
				ChangeKind: cf.ChangeKind,
				Added:      cf.Added,
				Deleted:    cf.Deleted,
			})
		}
		msg.InlineDiff = &InlineDiffBlock{Paths: paths, Files: files}
	}
	for _, step := range cm.PlanSteps {
		msg.PlanSteps = append(msg.PlanSteps, PlanStep{Title: step.Title, Status: step.Status})
	}
	for _, saved := range cm.Approvals {
		var state ApprovalState
		switch saved.Decision {
		case "approved":
			state = ApprovalApproved
		case "denied":
			state = ApprovalDenied
		case "cancelled":
			state = ApprovalCancelled
		default:
			continue
		}
		msg.Approvals = append(msg.Approvals, &ApprovalCard{
			ToolID: saved.ToolID, Headline: saved.Headline, State: state,
		})
	}
	if len(cm.ReasoningSteps) > 0 {
		dur := cm.ReasoningDuration
		if dur == "" {
			dur = "1s"
		}
		msg.Reasoning = &ReasoningBlock{
			Duration: dur,
			Steps:    slices.Clone(cm.ReasoningSteps),
		}
	}
	if len(cm.Tools) > 0 {
		items := make([]*ToolCallItem, 0, len(cm.Tools))
		for _, ti := range cm.Tools {
			items = append(items, &ToolCallItem{
				ID:             ti.ID,
				ParentID:       ti.ParentID,
				Kind:           ti.Kind,
				Action:         ti.Action,
				Target:         ti.Target,
				Summary:        ti.Summary,
				command:        ti.Command,
				Failed:         ti.Failed,
				Approval:       ti.Approval,
				Label:          ti.Label,
				HookName:       ti.HookName,
				Meta:           ti.DurationText,
				Detail:         ti.Output,
				importedOutput: ti.ImportedOutput,
				Images:         slices.Clone(ti.Images),
				Browser:        ti.Browser,
				StagePlan:      ti.StagePlan,
				PublicSummary:  ti.PublicSummary,
				summaryPending: ti.SummaryPending,
				Retry:          ti.Retry,

				ExitCode:   cloneScalar(ti.ExitCode),
				textOffset: ti.TextOffset,
			})
		}
		tg := &ToolCallGroup{
			Open:  false,
			Items: items,
		}
		updateToolGroupLabel(tg)
		msg.Tools = tg
	}
	return msg
}

// Allocate IDs on the UI thread, against the current live tail. Presentation
// IDs are transient. A migrated directive changes the saved projection too.
func (a *App) finishRestoringMessage(msg *Message, prov Provider, seenMsgIDs map[string]bool, repairedIDs *bool) (changed bool) {
	if msg.ID == "" || seenMsgIDs[msg.ID] {
		msg.ID = a.nextID("msg")
		*repairedIDs = true
	}
	seenMsgIDs[msg.ID] = true
	for _, ap := range msg.Approvals {
		ap.ID = a.nextID("ap")
	}
	if msg.Reasoning != nil {
		msg.Reasoning.ID = a.nextID("rs")
	}
	if msg.Tools != nil {
		for _, item := range msg.Tools.Items {
			if item.ID == "" {
				item.ID = a.nextID("tc")
				*repairedIDs = true
			}
		}
		msg.Tools.ID = a.nextID("tg")
	}
	// Migrate persisted Codex messages that still contain raw ::browser-complete
	// directives in their saved text into work-log status rows.
	if !msg.IsUser && prov == ProviderCodex && strings.Contains(msg.Text, "::") {
		if clean, dirs := agent.ExtractCodexDirectives(msg.Text); len(dirs) > 0 {
			changed = true
			msg.Text = clean
			for _, d := range dirs {
				if d.Title == "" {
					continue
				}
				if msg.Tools == nil {
					msg.Tools = &ToolCallGroup{ID: a.nextID("tg"), Open: false}
				}
				msg.Tools.Items = append(msg.Tools.Items, &ToolCallItem{
					ID:    a.nextID("st"),
					Kind:  "status",
					Label: d.Title,
				})
			}
			updateToolGroupLabel(msg.Tools)
		}
	}
	return changed
}

func (a *App) hydrateUIThreadFromCore(ct *core.Thread, st config.SavedThread, seenThreadIDs map[string]bool, repairedIDs *bool) *Thread {
	if ct == nil {
		return nil
	}
	wsMode := WorkspaceMode(st.Workspace)
	if wsMode == "" {
		if st.RepoID == "" && strings.TrimSpace(st.WorktreePath) == "" {
			wsMode = WorkspaceQuick
		} else {
			wsMode = WorkspaceWorktree
		}
	}
	// Directory availability is transient (e.g. an unmounted drive).
	// Hydrate the conversation even while its worktree is offline. Omitting it
	// from this projection would delete it on the next preferences save.
	prov := Provider(ct.Provider)
	if prov == "" {
		prov = ProviderClaude
	}
	lbl := st.ModelLabel
	if lbl == "" {
		lbl = a.modelLabelFor(prov)
	}
	restoredMsgs := a.restoreMessages(ct.Messages, prov, make(map[string]bool, len(ct.Messages)), repairedIDs)

	thID := ct.ID
	if thID == "" || seenThreadIDs[thID] {
		thID = a.nextID("th")
		*repairedIDs = true
	}
	seenThreadIDs[thID] = true
	th := &Thread{
		history:           st.History,
		restoredModTime:   ct.UpdatedAt,
		ContextUsed:       ct.ContextUsed,
		ContextWindow:     ct.ContextWindow,
		ID:                thID,
		RepoID:            ct.RepoID,
		Title:             ct.Title,
		CustomTitle:       ct.CustomTitle,
		Branch:            st.Branch,
		BaseBranch:        st.BaseBranch,
		WorktreePath:      ct.WorktreePath,
		Workspace:         wsMode,
		Provider:          prov,
		ModelID:           ct.ModelID,
		Effort:            ct.Effort,
		ServiceTier:       ct.ServiceTier,
		ModelLabel:        lbl,
		SessionID:         ct.SessionID,
		goal:              cloneScalar((*agent.Goal)(ct.Goal)),
		Unread:            ct.Unread,
		Mode:              ct.PermissionMode,
		Status:            StatusReady,
		ReviewNotes:       slices.Clone(ct.ReviewNotes),
		Pinned:            ct.Pinned,
		IsDemo:            false,
		Messages:          restoredMsgs,
		HandoffSource:     ct.HandoffSource,
		HandoffGoal:       ct.HandoffGoal,
		ContextWindowID:   ct.ContextWindowID,
		SidebarGroup:      ct.SidebarGroup,
		SidebarBadge:      ct.SidebarBadge,
		SourcePlugin:      ct.SourcePlugin,
		PersonaEntityID:   ct.PersonaEntityID,
		HiddenFromSidebar: ct.HiddenFromSidebar,
	}
	if ct.LastActiveUnix > 0 {
		th.LastActiveAt = time.Unix(ct.LastActiveUnix, 0)
	} else {
		th.savedActivityUnix = threadLastActiveUnix(th)
	}
	for _, q := range core.QueueCheckpoint(ct) {
		a.bumpSeqFromID(q.ID)
		th.Queue = append(th.Queue, QueuedMessage{ID: q.ID, Text: q.Text, QuotedRefs: q.QuotedFiles, paused: true, needsContext: q.NeedsContext})
	}
	return th
}

func (a *App) projectThreadsForSnapshot(includeActiveRun bool) []*core.Thread {
	out := make([]*core.Thread, 0, len(a.Threads))
	opts := threadProjectOptions{
		includeActiveRun: includeActiveRun,
		includeMessages:  true,
	}
	for _, th := range a.Threads {
		if th == nil {
			continue
		}
		ct := a.projectUIThreadToCore(th, opts)
		out = append(out, &ct)
	}
	return out
}

func (a *App) buildLiveSessionsSnapshot() *plugin.LiveSessionsSnapshot {
	return core.BuildLiveSessionsSnapshot(a.projectThreadsForLiveSnapshot(), a.ActiveThreadID, time.Now())
}

func (a *App) projectThreadsForLiveSnapshot() []*core.Thread {
	repoNameByID := make(map[string]string, len(a.Repos))
	for _, r := range a.Repos {
		repoNameByID[r.ID] = r.Name
	}
	out := make([]*core.Thread, 0, len(a.Threads))
	for _, th := range a.Threads {
		if th == nil {
			continue
		}
		ct := a.projectUIThreadForLiveSnapshot(th, repoNameByID)
		out = append(out, &ct)
	}
	return out
}

func isUISubagentTool(it *ToolCallItem) bool {
	return it != nil && (it.Kind == "subagent" || it.Action == agent.ToolActionSubagent)
}

func clipLiveSnapshotText(s string, maxBytes int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxBytes {
		return s
	}
	return s[:maxBytes]
}

func (a *App) projectUIThreadForLiveSnapshot(th *Thread, repoNameByID map[string]string) core.Thread {
	status := th.Status.Wire()
	if status == "ready" && th.RunHandle != nil {
		status = "running"
	}
	repoName := repoNameByID[th.RepoID]
	if repoName == "" && a != nil {
		if r := a.repoByID(th.RepoID); r != nil {
			repoName = r.Name
		}
	}

	ct := core.Thread{
		ID:            th.ID,
		RepoID:        th.RepoID,
		RepoName:      repoName,
		Title:         th.displayTitle(),
		CustomTitle:   th.CustomTitle,
		Provider:      string(th.Provider),
		Model:         th.ModelLabel,
		ModelID:       th.ModelID,
		Status:        status,
		ContextUsed:   th.ContextUsed,
		ContextWindow: th.ContextWindow,
		StartedAt:     th.StartedAt,
	}

	n := len(th.Messages)
	if n == 0 {
		return ct
	}

	// BuildLiveSessionsSnapshot only inspects:
	//   1) the streaming message (liveMsg),
	//   2) the most recent assistant message (lastAssist),
	//   3) the most recent message containing subagent tools (subMsg), and
	//   4) any message carrying pending approvals.
	// Select only those indices in-place instead of deep-copying the entire history.
	liveIdx := -1
	lastAssistIdx := -1
	subIdx := -1
	var approvalIdxs []int

	for i := n - 1; i >= 0; i-- {
		m := th.Messages[i]
		if m == nil {
			continue
		}
		if liveIdx < 0 && m.ThinkingLive {
			liveIdx = i
		}
		if lastAssistIdx < 0 && !m.IsUser {
			lastAssistIdx = i
		}
		if subIdx < 0 && m.Tools != nil {
			for _, it := range m.Tools.Items {
				if isUISubagentTool(it) {
					subIdx = i
					break
				}
			}
		}
		for _, ap := range m.Approvals {
			if ap != nil && ap.State == ApprovalPending {
				approvalIdxs = append(approvalIdxs, i)
				break
			}
		}
	}
	if liveIdx >= 0 && th.Messages[liveIdx].Tools != nil && len(th.Messages[liveIdx].Tools.Items) > 0 {
		subIdx = liveIdx
	}

	selected := make([]int, 0, 3+len(approvalIdxs))
	addIdx := func(idx int) {
		if idx < 0 || slices.Contains(selected, idx) {
			return
		}
		selected = append(selected, idx)
	}
	addIdx(liveIdx)
	addIdx(lastAssistIdx)
	addIdx(subIdx)
	for _, idx := range approvalIdxs {
		addIdx(idx)
	}
	if len(selected) == 0 {
		return ct
	}
	slices.Sort(selected)

	ct.Messages = make([]core.Message, 0, len(selected))
	for _, idx := range selected {
		m := th.Messages[idx]
		role := "assistant"
		if m.IsUser {
			role = "user"
		}
		cm := core.Message{
			ID:          m.ID,
			Role:        role,
			IsStreaming: m.ThinkingLive,
			StartedAt:   m.startedAt,
		}
		if idx == lastAssistIdx || idx == liveIdx {
			cm.Text = clipLiveSnapshotText(m.Text, 512)
			cm.Usage = m.Usage
			cm.UsageSteps = m.UsageSteps
			if m.Reasoning != nil && len(m.Reasoning.Steps) > 0 {
				cm.ReasoningSteps = []string{clipLiveSnapshotText(m.Reasoning.Steps[len(m.Reasoning.Steps)-1], 256)}
			}
		}
		if len(m.Approvals) > 0 {
			for _, ap := range m.Approvals {
				if ap == nil || ap.State != ApprovalPending {
					continue
				}
				cm.Approvals = append(cm.Approvals, core.MessageApproval{
					ID:       ap.ID,
					ToolID:   ap.ToolID,
					Headline: ap.Headline,
					Note:     ap.Note,
					Decision: "",
				})
			}
		}
		if m.Tools != nil && len(m.Tools.Items) > 0 && (idx == subIdx || idx == lastAssistIdx || idx == liveIdx) {
			for _, it := range m.Tools.Items {
				if it == nil {
					continue
				}
				if !it.Running && !isUISubagentTool(it) {
					continue
				}
				tc := projectUIToolToCore(it, false)
				tc.Output = clipLiveSnapshotText(tc.Output, 256)
				tc.WorkerText = clipLiveSnapshotText(tc.WorkerText, 256)
				cm.Tools = append(cm.Tools, tc)
			}
		}
		ct.Messages = append(ct.Messages, cm)
	}
	return ct
}

func (a *App) buildSessionSnapshot(threadID string) *plugin.SessionSnapshot {
	c := a.captureSessionLocked(core.SessionQuery{ID: threadID, View: core.SessionTelemetry})
	return c.ResidentSnapshot()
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
	core.ApplyUsageTiming(msg.Usage, start, msg.firstTokenAt, now)
}

func recordMessageUsageStep(msg *Message, th *Thread, step *agent.StepUsage, now time.Time) {
	if step != nil {
		applyMessageUsage(msg, th, &agent.UsageStats{Step: step, StepOnly: true}, now)
	}
}

func applyMessageUsage(msg *Message, th *Thread, stats *agent.UsageStats, now time.Time) {
	if msg == nil || stats == nil {
		return
	}
	cm := core.Message{
		StartedAt:        msg.startedAt,
		FirstTokenAt:     msg.firstTokenAt,
		StepStartedAt:    msg.stepStartedAt,
		StepFirstTokenAt: msg.stepFirstTokenAt,
		UsageSteps:       msg.UsageSteps,
		Usage:            msg.Usage,
	}
	var ct *core.Thread
	if th != nil {
		ct = &core.Thread{
			ModelID:       th.ModelID,
			Model:         th.ModelLabel,
			Effort:        th.Effort,
			ContextWindow: th.ContextWindow,
			ContextUsed:   th.ContextUsed,
			StartedAt:     th.StartedAt,
		}
	}
	if th != nil && th.Provider == ProviderCodeBuddy && th.ContextOptions != nil && stats.ContextWindow == 0 && (stats.Step == nil || stats.Step.ContextWindow == 0) {
		copy := *stats
		copy.ContextWindow = th.ContextWindow
		stats = &copy
	}
	core.ApplyUsageStats(&cm, ct, stats, now)
	if ct != nil {
		th.ContextUsed, th.ContextWindow = ct.ContextUsed, ct.ContextWindow
	}
	msg.Usage = cm.Usage
	msg.UsageSteps = cm.UsageSteps
	msg.stepStartedAt = cm.StepStartedAt
	msg.stepFirstTokenAt = cm.StepFirstTokenAt
}

func (a *App) evaluatePluginHook(ctx context.Context, req plugin.HookRequest) (*plugin.HookDecision, error) {
	if a == nil || a.pluginManager() == nil {
		return &plugin.HookDecision{Allow: true}, nil
	}
	return a.ensureEngine().EvaluatePluginHook(ctx, req)
}

func (a *App) firePluginHookAsync(req plugin.HookRequest) {
	if a == nil || a.pluginManager() == nil {
		return
	}
	a.ensureEngine().FirePluginHookAsync(req)
}

func (a *App) computeWorktreePath(repo Repo, slug string) string {
	eng := a.ensureEngine()
	eng.SetWorktreeConfig(a.WorktreeRoot, a.RunSetupScript)
	return eng.ComputeWorktreePath(repo.Path, repo.Name, slug)
}

// StartEngineBusSync subscribes Desktop UI invalidation signals to Engine.Bus()
// so mutations published through core.Engine refresh affected UI regions cleanly.
// Safe to call repeatedly; stopped automatically by StopEngineBusSync / App.Close.
func (a *App) StartEngineBusSync() {
	if a == nil {
		return
	}
	eng := a.ensureEngine()
	if eng == nil {
		return
	}
	a.engineMu.Lock()
	if a.engineBusUnsub != nil {
		a.engineMu.Unlock()
		return
	}
	cursor := eng.Bus().Watch(nil)
	done := make(chan struct{})
	a.engineBusUnsub = func() {
		cursor.Close()
		<-done
	}
	a.engineMu.Unlock()

	go func() {
		defer close(done)
		for range cursor.Ready() {
			if a.closing.Load() {
				return
			}
			events, _, resync := cursor.Read()
			if resync {
				a.postOnUI(func() {
					if !a.closing.Load() {
						a.markChat()
						a.markDiff()
						a.markSidebar()
						a.markTabs()
						a.markSettings()
						a.workflowChanged()
					}
				})
				continue
			}
			for _, ev := range events {
				a.handleEngineBusEvent(ev)
			}
		}
	}()
}

// StopEngineBusSync cancels any active Engine.Bus() UI subscription cleanly.
func (a *App) StopEngineBusSync() {
	if a == nil {
		return
	}
	a.engineMu.Lock()
	unsub := a.engineBusUnsub
	a.engineBusUnsub = nil
	a.engineMu.Unlock()
	if unsub != nil {
		unsub()
	}
}

func (a *App) handleEngineBusEvent(ev core.Event) {
	invalidate := func() {
		if a.closing.Load() {
			return
		}
		switch ev.Kind {
		case "workflow.updated":
			a.workflowChanged()
		case "diff.updated":
			a.markDiff()
			a.markSidebar()
		case "repo.added", "workspace.updated", "thread.created":
			a.markSidebar()
			a.markTabs()
		case "thread.updated", "thread.status", "thread.finished", "thread.queue", "thread.pr_created", "thread.error",
			"approval.requested", "approval.resolved", "question.updated", "question.resolved", "hook.blocked":
			a.markChat()
			a.markSidebar()
			a.markTabs()
		case "agents.changed":
			a.markSettings()
			a.markChat()
			a.markSidebar()
		}
	}
	a.postOnUI(invalidate)
}

// DispatchScheduledTask executes a prompt dispatched by a `task.cron`-permitted
// plugin directly against the live desktop workspace (creating a quick or repo
// thread and launching the chosen Agent, or continuing an existing thread).
func (a *App) DispatchScheduledTask(ctx context.Context, req plugin.TaskDispatchRequest) (*plugin.TaskDispatchResult, error) {
	return core.DispatchScheduledTask(ctx, &desktopRemoteAdapter{app: a}, req)
}

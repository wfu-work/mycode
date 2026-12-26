package mycodeui

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core"
	"mycode/internal/git"
	"mycode/internal/pluginhost"
	"mycode/internal/remote"
)

// desktopRemoteAdapter bridges remote.Server onto live Desktop MyCode App state,
// delegating projection, Git diffs, worktree ops, mentions, and plugin hooks to core.Engine.
type desktopRemoteAdapter struct {
	app *App
}

var _ core.Workspace = (*desktopRemoteAdapter)(nil)

func (d *desktopRemoteAdapter) Bus() *core.EventBus          { return d.app.ensureRemoteBus() }
func (d *desktopRemoteAdapter) Plugins() *pluginhost.Manager { return d.app.ensureEngine().Plugins() }
func (d *desktopRemoteAdapter) ListDirectory(dir string) (core.DirListing, error) {
	return core.ListDirectory(dir)
}

func (d *desktopRemoteAdapter) ListDirectoryEntries(dir string, includeFiles bool) (core.DirListing, error) {
	return core.ListDirectoryWithOptions(dir, includeFiles)
}

func (d *desktopRemoteAdapter) Models(ctx context.Context, q core.ModelQuery) ([]core.ModelOption, error) {
	a := d.app
	var probe *modelProbe
	var scopeErr error
	err := a.runOnUISync(ctx, false, func() {
		if ctx.Err() != nil {
			return
		}
		var dir string
		if q.ThreadID != "" {
			th := a.threadByID(q.ThreadID)
			if th == nil || th.IsDemo || string(th.Provider) != q.Provider {
				scopeErr = core.ErrThreadNotFound
				return
			}
			dir = th.WorktreePath
		} else if q.RepoID != "" {
			repo := a.repoByID(q.RepoID)
			if repo == nil || repo.IsDemo {
				scopeErr = core.ErrRepoNotFound
				return
			}
			dir = repo.Path
		}
		if a.providerRegistered(Provider(q.Provider)) {
			probe = a.startModelProbe(Provider(q.Provider), expandHome(dir), false)
		}
	})
	if err != nil {
		return nil, err
	}
	if scopeErr != nil {
		return nil, scopeErr
	}
	if probe == nil {
		return nil, core.ErrModelsUnavailable
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-probe.done:
		if len(probe.models) == 0 {
			return nil, core.ErrModelsUnavailable
		}
		return core.ConvertAgentModels(probe.models), nil
	}
}

func (d *desktopRemoteAdapter) AccountQuotas(ctx context.Context, refresh bool) core.AccountQuotasSnapshot {
	if ctx == nil {
		ctx = context.Background()
	}
	shouldWait := false
	_ = d.app.runOnUISync(ctx, refresh, func() {
		a := d.app
		if refresh {
			a.refreshAgentQuotas(true)
			shouldWait = d.hasInFlightQuotaProbesLocked()
			return
		}
		needsInitial := false
		for p, on := range a.quota.tracked {
			if on && a.CLIStatus[agent.Provider(p)].Installed && a.quota.entries[p] == nil {
				needsInitial = true
				break
			}
		}
		if needsInitial {
			a.refreshAgentQuotas(false)
			shouldWait = d.hasInFlightQuotaProbesLocked()
		}
	})

	if shouldWait {
		waitCap := 10 * time.Second
		if !refresh {
			waitCap = 5 * time.Second
		}
		deadline := time.NewTimer(waitCap)
		ticker := time.NewTicker(120 * time.Millisecond)
		defer deadline.Stop()
		defer ticker.Stop()
	waitLoop:
		for {
			select {
			case <-ctx.Done():
				break waitLoop
			case <-deadline.C:
				break waitLoop
			case <-ticker.C:
				inFlight := false
				if err := d.app.runOnUISync(ctx, false, func() {
					inFlight = d.hasInFlightQuotaProbesLocked()
				}); err != nil || !inFlight {
					break waitLoop
				}
			}
		}
	}

	var out core.AccountQuotasSnapshot
	_ = d.app.runOnUISync(ctx, false, func() {
		out = d.buildAccountQuotasLocked()
	})
	if out.Providers == nil {
		out.Providers = []core.AccountQuotaProvider{}
	}
	return out
}

func (d *desktopRemoteAdapter) hasInFlightQuotaProbesLocked() bool {
	a := d.app
	for p, on := range a.quota.tracked {
		if !on || !a.CLIStatus[agent.Provider(p)].Installed {
			continue
		}
		if entry := a.quota.entries[p]; entry != nil && entry.cancel != nil {
			return true
		}
	}
	return false
}

func (d *desktopRemoteAdapter) buildAccountQuotasLocked() core.AccountQuotasSnapshot {
	a := d.app
	now := time.Now()
	providers := make([]core.AccountQuotaProvider, 0, len(a.quota.tracked))
	for _, model := range a.providerCatalog() {
		p := model.Provider
		if !a.quota.tracked[p] {
			continue
		}
		installed := a.CLIStatus[agent.Provider(p)].Installed
		item := core.AccountQuotaProvider{
			Provider:  string(p),
			Name:      model.Name,
			Installed: installed,
			Tracked:   true,
			Status:    "unavailable",
		}
		if !installed {
			providers = append(providers, item)
			continue
		}
		entry := a.quota.entries[p]
		retryAt := a.quota.retryAt[p]
		switch {
		case retryAt.After(now):
			item.Status = "rate_limited"
			rt := retryAt.UTC()
			item.RetryAt = &rt
		case entry == nil || entry.cancel != nil:
			item.Status = "loading"
		case errors.Is(entry.err, agent.ErrQuotaUnavailable):
			item.Status = "unavailable"
		case entry.err != nil:
			item.Status = "failed"
		default:
			item.Status = "ok"
		}
		if entry != nil {
			if !entry.checkedAt.IsZero() {
				ct := entry.checkedAt.UTC()
				item.CheckedAt = &ct
			}
			if len(entry.reading.Windows) > 0 || len(entry.reading.Details) > 0 {
				item.Plan = entry.reading.Plan
				item.Windows = core.ConvertQuotaWindows(entry.reading.Windows)
				item.Details = slices.Clone(entry.reading.Details)
			}
		}
		providers = append(providers, item)
	}
	return core.AccountQuotasSnapshot{
		Providers: providers,
		TopBar: &core.QuotaTopBar{
			Periods: append([]string{}, a.effectiveQuotaTopBarWindows()...),
			Metric:  a.effectiveQuotaTopBarMetric(),
		},
	}
}

func (d *desktopRemoteAdapter) withRealThread(ctx context.Context, write bool, id string, fn func(th *Thread) error) error {
	var fnErr error
	found := false
	if err := d.app.runOnUISync(ctx, write, func() {
		th := d.app.threadByID(id)
		if th == nil || th.IsDemo {
			return
		}
		found = true
		fnErr = fn(th)
	}); err != nil {
		return err
	}
	if !found {
		return core.ErrThreadNotFound
	}
	return fnErr
}

func (d *desktopRemoteAdapter) threadRepoName(th *Thread) string {
	if r := d.app.repoByID(th.RepoID); r != nil {
		return r.Name
	}
	return ""
}

func (d *desktopRemoteAdapter) resolveModelLabel(prov Provider, modelID, explicitLabel string) string {
	agents := d.app.agentService()
	label := agents.ModelLabel(agent.Provider(prov), modelID, explicitLabel)
	if label == "" && len(agents.Registry.List()) == 0 {
		// A preview without a configured registry uses the bundled choices.
		for _, m := range availableModels {
			if m.Provider == prov {
				return m.Label
			}
		}
	}
	return label
}

func (d *desktopRemoteAdapter) prepareRemotePrompt(ctx context.Context, threadID, worktreePath, rawText string, mentions []core.MentionRef) (text string, chips []AttachedMention, handledOnly bool, err error) {
	text = rawText
	eng := d.app.ensureEngine()
	if text != "" {
		rewritten, handled, cmdErr := eng.ApplyPluginComposerCommand(ctx, threadID, worktreePath, text)
		if cmdErr != nil {
			return "", nil, false, cmdErr
		}
		if handled {
			return text, nil, true, nil
		}
		if rewritten != text {
			text = rewritten
		}
	}
	resolved := eng.ResolveMentions(ctx, threadID, worktreePath, text, mentions)
	chips = attachedMentionsFromCore(resolved)
	if text == "" && len(resolved) > 0 {
		text = core.FormatMentionTokens(resolved)
	}
	return text, chips, false, nil
}

func (d *desktopRemoteAdapter) Sessions() core.SessionService { return d.app.sessionService() }
func (d *desktopRemoteAdapter) Repos() (repos []core.Repo) {
	_ = d.app.runOnUISync(context.Background(), false, func() {
		for _, r := range d.app.Repos {
			if !r.IsDemo {
				repos = append(repos, core.Repo{Path: r.Path})
			}
		}
	})
	return
}

func (d *desktopRemoteAdapter) Snapshot() core.Snapshot {
	var snap core.Snapshot
	_ = d.app.runOnUISync(context.Background(), false, func() {
		snap = d.buildSnapshotLocked(false)
	})
	return snap
}

func (d *desktopRemoteAdapter) buildSnapshotLocked(includeMessages bool) core.Snapshot {
	a := d.app
	hostName := strings.TrimSpace(a.WorkspaceName)
	if hostName == "" || hostName == "MyCode Workspace" {
		hostName = remote.DefaultHostname()
	}
	hostInfo := core.BuildHostInfo(hostName, cmp.Or(a.RemoteTailscaleURL(), a.RemoteLANURL()), a.currentAppVersion())

	repos := make([]core.Repo, 0, len(a.Repos))
	repoNameByID := make(map[string]string, len(a.Repos))
	for _, r := range a.Repos {
		if !r.IsDemo {
			repoNameByID[r.ID] = r.Name
			repos = append(repos, toCoreRepo(r))
		}
	}

	enabledMap := make(map[string]bool, len(a.EnabledAgents))
	for prov, on := range a.EnabledAgents {
		enabledMap[string(prov)] = on
	}
	defaultLabels := make(map[string]string)
	for _, m := range a.providerCatalog() {
		defaultLabels[string(m.Provider)] = cmp.Or(a.defaultModelIDFor(m.Provider), m.Label)
	}
	agents := a.agentService().Catalog(core.AgentCatalogOptions{
		CLIStatus:     a.CLIStatus,
		Enabled:       enabledMap,
		DefaultModels: defaultLabels,
		Locale:        a.lang(),
		Translate:     a.t,
		ModelsFor:     func(p agent.Provider) []agent.ModelChoice { return a.modelsForProvider(Provider(p)) },
	})

	threads := make([]core.Thread, 0, len(a.Threads))
	var approvals []core.Approval
	questions := []core.PendingQuestion{}
	for _, th := range a.Threads {
		if th == nil || th.IsDemo {
			continue
		}
		ct := d.convertThreadLocked(th, repoNameByID, includeMessages)
		threads = append(threads, ct)
		approvals = append(approvals, projectUIPendingApprovalsToCore(th, ct.RepoName)...)
		questions = appendDesktopQuestions(questions, th)
	}
	bus := a.ensureRemoteBus()
	return core.Snapshot{
		Host: hostInfo, Repos: repos, Agents: agents,
		Threads:   threads,
		Approvals: approvals,
		Questions: questions,
		EventSeq:  bus.Seq(), StreamID: bus.StreamID(),
	}
}

func (d *desktopRemoteAdapter) convertThreadLocked(th *Thread, repoNameByID map[string]string, includeDetail bool) core.Thread {
	return d.app.projectUIThreadToCore(th, threadProjectOptions{
		repoNameByID:     repoNameByID,
		includeMessages:  includeDetail,
		includeDiffLines: includeDetail,
		forRemote:        true,
	})
}

func convertDesktopMessage(m *Message) core.Message {
	return projectUIMessageToCore(nil, m, threadProjectOptions{forRemote: true})
}

func convertDesktopTool(item *ToolCallItem) core.ToolCall {
	return projectUIToolToCore(item, true)
}

func (d *desktopRemoteAdapter) ThreadByID(id string) (core.Thread, error) {
	return d.ThreadPage(context.Background(), id, 0, "")
}

func (d *desktopRemoteAdapter) ThreadPage(ctx context.Context, id string, limit int, before string) (core.Thread, error) {
	return d.app.sessionService().ThreadPage(ctx, id, limit, before)
}

func (d *desktopRemoteAdapter) RefreshAllThreadDiffs(ctx context.Context) {
	var ids []string
	_ = d.app.runOnUISync(ctx, false, func() {
		for _, th := range d.app.Threads {
			if th != nil && !th.IsDemo && d.app.threadHasGitDiffs(th) && expandHome(th.WorktreePath) != "" {
				ids = append(ids, th.ID)
			}
		}
	})
	if len(ids) == 0 {
		return
	}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		sem <- struct{}{}
		go func(tid string) {
			defer wg.Done()
			defer func() { <-sem }()
			_, _ = d.RefreshThreadDiffs(ctx, tid)
		}(id)
	}
	wg.Wait()
	d.app.events().Publish("workspace.updated", nil)
}

func (d *desktopRemoteAdapter) threadDiffSource(ctx context.Context, id string, previous *diffInputs) (core.DiffSource, error) {
	var src core.DiffSource
	err := d.withRealThread(ctx, false, id, func(th *Thread) error {
		if d.app.threadHasGitDiffs(th) {
			src.NonGit, src.SubRepos = d.app.threadMultiSubRepos(th)
			src.Path = expandHome(th.WorktreePath)
			src.BaseBranch = th.BaseBranch
			src.IDPrefix = "df"
			if previous != nil {
				*previous = captureDiffInputs(th.Files)
			}
		}
		return nil
	})
	return src, err
}

func (d *desktopRemoteAdapter) RefreshThreadDiffs(ctx context.Context, id string) ([]core.DiffFile, error) {
	var previous diffInputs
	src, err := d.threadDiffSource(ctx, id, &previous)
	if err != nil {
		return nil, err
	}
	if src.Path == "" {
		return []core.DiffFile{}, nil
	}
	changes, err := src.Changes(ctx)
	if err != nil {
		return nil, err
	}
	coreFiles, _, _ := core.BuildDiffFiles(src.IDPrefix, changes)
	if previous.matches(changes) {
		return coreFiles, nil
	}
	uiFiles := buildDiffFiles(changes)
	if err := d.withRealThread(ctx, true, id, func(th *Thread) error {
		th.Files = uiFiles
		d.app.markSidebar()
		d.app.markDiff()
		return nil
	}); err != nil {
		return nil, err
	}
	return coreFiles, nil
}

func (d *desktopRemoteAdapter) ThreadFileDiff(ctx context.Context, id, relPath string) (core.DiffFile, error) {
	src, err := d.threadDiffSource(ctx, id, nil)
	if err != nil {
		return core.DiffFile{}, err
	}
	return src.FilePreview(ctx, relPath)
}

func (d *desktopRemoteAdapter) ThreadFileDiffPage(ctx context.Context, id, relPath string, offset, limit int) (core.DiffFile, error) {
	src, err := d.threadDiffSource(ctx, id, nil)
	if err != nil {
		return core.DiffFile{}, err
	}
	return src.FilePage(ctx, relPath, offset, limit)
}

func (d *desktopRemoteAdapter) RegisterRepo(ctx context.Context, path string) (core.Repo, error) {
	info, err := git.InspectWorkspace(ctx, expandHome(path))
	if err != nil {
		return core.Repo{}, err
	}
	var out core.Repo
	if err := d.app.runOnUISync(ctx, true, func() {
		r := d.app.registerRealRepo(info)
		d.app.SaveSettings()
		out = toCoreRepo(r)
	}); err != nil {
		return core.Repo{}, err
	}
	d.app.events().Publish("workspace.updated", nil)
	return out, nil
}

func (d *desktopRemoteAdapter) CreateThread(ctx context.Context, in core.CreateThreadInput) (core.Thread, error) {
	prov := Provider(core.NormalizeProvider(in.Provider))
	prompt := strings.TrimSpace(in.Prompt)
	defaults := core.ThreadDefaults{RegisterRepo: d.RegisterRepo}
	var profile string
	var eng *core.Engine
	if err := d.app.runOnUISync(ctx, false, func() {
		a := d.app
		eng = a.ensureEngine()
		profile = a.PrefsPath
		defaults.PermissionMode = a.defaultModeFor(prov)
		if strings.EqualFold(strings.TrimSpace(in.WorkspaceMode), "worktree") {
			if !in.WorkflowNode {
				defaults.BranchSlug = a.branchSlugForPrompt(prompt)
			}
			eng.SetWorktreeConfig(a.WorktreeRoot, a.RunSetupScript)
		}
		if in.RepoPath == "" && a.reposDivergedFromEngine(eng) {
			a.syncEngineRepos()
		}
	}); err != nil {
		return core.Thread{}, err
	}
	draft, err := eng.PrepareThread(ctx, in, defaults)
	if err != nil {
		return core.Thread{}, err
	}

	var initialMentions []AttachedMention
	if prompt != "" || len(in.Mentions) > 0 {
		var handled bool
		var err error
		prompt, initialMentions, handled, err = d.prepareRemotePrompt(ctx, "", draft.WorktreePath, prompt, in.Mentions)
		if err != nil {
			return core.Thread{}, err
		}
		if handled {
			prompt = strings.TrimSpace(in.Prompt)
		}
	}

	// Register a successfully created Git worktree even if the deadline
	// expired during setup. The executor checks cancellation before sending.
	if in.WorkflowNode && draft.Workspace == "worktree" {
		ctx = context.WithoutCancel(ctx)
	}
	var created core.Thread
	if err := d.app.runOnUISync(ctx, true, func() {
		a := d.app
		if in.WorkflowNode && (ctx.Err() != nil || a.closing.Load() || a.PrefsPath != profile) {
			return
		}
		if src := in.BriefSourceID(); src != "" {
			t := a.threadByID(src)
			if ctx.Err() != nil || a.closing.Load() || a.PrefsPath != profile || a.isWorkspaceBusyForHandoffLocked(t) {
				return
			}
			header := a.projectUIThreadToCore(t, threadProjectOptions{})
			header.TotalMessages = len(t.Messages)
			if t.history != nil {
				header.TotalMessages += t.history.Count
			}
			if n := len(t.Messages); n > 0 && t.Messages[n-1] != nil {
				header.Messages = []core.Message{{ID: t.Messages[n-1].ID}}
			}
			if !in.MatchesBrief(header, profile) {
				return
			}
		}
		targetID, runID := core.ReservedIDs(ctx)
		if targetID == "" {
			targetID = a.nextID("th")
		}
		th := &Thread{
			ID: targetID, RepoID: draft.RepoID, HandoffSource: draft.HandoffSource, Title: draft.Title, Branch: draft.Branch, BaseBranch: draft.BaseBranch,
			WorktreePath: draft.WorktreePath, Workspace: WorkspaceMode(draft.Workspace), Provider: prov,
			ModelLabel: d.resolveModelLabel(prov, draft.ModelID, draft.Model), ModelID: draft.ModelID,
			Effort: draft.Effort, Mode: draft.PermissionMode, Status: StatusReady, StartedAt: time.Now(),
			SidebarGroup:      draft.SidebarGroup,
			SidebarBadge:      draft.SidebarBadge,
			SourcePlugin:      draft.SourcePlugin,
			PersonaEntityID:   draft.PersonaEntityID,
			HiddenFromSidebar: draft.HiddenFromSidebar,
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		if a.ActiveThreadID == "" && !th.HiddenFromSidebar {
			a.selectThread(th.ID)
		}
		a.markSidebar()
		a.markTabs()
		a.saveThreads(th)
		a.events().ThreadCreated(th.ID, nil)
		if prompt != "" || len(initialMentions) > 0 || len(in.QuotedFiles) > 0 {
			a.dispatchQueuedMessage(nil, th, QueuedMessage{
				ID: runID, Text: prompt,
				QuotedRefs:   slices.Clone(in.QuotedFiles),
				MentionChips: initialMentions,
			})
		}
		created = d.convertThreadLocked(th, nil, true)
	}); err != nil {
		return core.Thread{}, err
	}
	if created.ID == "" {
		if in.BriefSourceID() != "" {
			return core.Thread{}, core.ErrPreviewChanged
		}
		return core.Thread{}, context.Canceled
	}
	return created, nil
}

func (d *desktopRemoteAdapter) UpdateThread(ctx context.Context, id string, in core.UpdateThreadInput) (core.Thread, error) {
	hasModelPatch := in.HasModelPatch()
	wantMessages := hasModelPatch && !in.MetadataOnly
	var prefix core.Thread
	var target *Thread
	if wantMessages {
		// Read only the immutable prefix off the UI thread. Capture the
		// latest live tail together with the actual model change below.
		var path string
		if err := d.withRealThread(ctx, false, id, func(th *Thread) error {
			target, path = th, d.app.PrefsPath
			prefix.ID, prefix.History = th.ID, th.history
			return nil
		}); err != nil {
			return core.Thread{}, err
		}
		if err := prefix.ResolveHistory(ctx, path); err != nil {
			return core.Thread{}, err
		}
	}
	needsPublish := false
	var updated core.Thread
	err := d.withRealThread(ctx, true, id, func(th *Thread) error {
		if wantMessages && target != th {
			return core.ErrThreadNotFound
		}
		if in.Unread != nil {
			d.app.setThreadUnread(th, *in.Unread)
		}
		if in.Title != nil {
			th.CustomTitle = strings.TrimSpace(*in.Title)
			bumpSig(th.sessionRev)
			d.app.markSidebar()
			d.app.markTabs()
			needsPublish = true
		}
		if in.Pinned != nil {
			th.Pinned = *in.Pinned
			d.app.markSidebar()
			d.app.markTabs()
			needsPublish = true
		}
		if hasModelPatch {
			th.setModelID(strings.TrimSpace(in.ModelID))
			th.ModelLabel = d.resolveModelLabel(th.Provider, th.ModelID, in.ModelLabel)
			th.Effort = strings.TrimSpace(in.Effort)
			d.app.rememberModelSelection(th.Provider, th.ModelID, th.Effort, true)
			d.app.markChat()
			d.app.markTabs()
			d.app.markSidebar()
			needsPublish = true
		}
		if needsPublish {
			d.app.SaveSettings()
		}
		updated = d.convertThreadLocked(th, nil, wantMessages)
		return nil
	})
	if err != nil {
		return core.Thread{}, err
	}
	if wantMessages {
		updated.AttachHistory(prefix.Messages)
	}
	if needsPublish {
		d.app.events().ThreadUpdated(id)
	}
	return updated, nil
}

func (d *desktopRemoteAdapter) DeleteThread(ctx context.Context, id string, removeWorktree, discardIgnored bool) error {
	done := make(chan error, 1)
	if err := d.withRealThread(ctx, true, id, func(th *Thread) error {
		if d.app.isRemovingWorktree(th) {
			return core.ErrWorktreeBusy
		}
		if removeWorktree {
			d.app.deleteThreadByID(ctx, id, discardIgnored, func(_ git.WorktreeRemoval, err error) { done <- err })
		} else {
			remove := func() {
				d.app.deleteSessionOnly(id)
				done <- nil
			}
			if !d.app.stopBackgroundBefore(remove, th) {
				remove()
			}
		}
		d.app.markSidebar()
		d.app.markTabs()
		d.app.markChat()
		return nil
	}); err != nil {
		return err
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *desktopRemoteAdapter) SendMessage(ctx context.Context, threadID string, in core.SendMessageInput) (core.Message, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" && len(in.Attachments) == 0 && len(in.Mentions) == 0 && len(in.QuotedFiles) == 0 {
		return core.Message{}, errors.New("message text is required")
	}
	var worktreePath string
	if err := d.withRealThread(ctx, false, threadID, func(th *Thread) error {
		worktreePath = th.WorktreePath
		return d.validateRetry(th, in.RetryOf)
	}); err != nil {
		return core.Message{}, err
	}

	var mentionChips []AttachedMention
	var handledOnly bool
	var err error
	// A dependency reply is plain input. Never interpret it as a plugin
	// invocation or an implicit request to attach additional context.
	if in.Workflow == nil {
		text, mentionChips, handledOnly, err = d.prepareRemotePrompt(ctx, threadID, worktreePath, text, in.Mentions)
	}
	if err != nil {
		return core.Message{}, err
	}
	if handledOnly {
		return core.Message{ID: d.app.nextID("msg-u"), Role: "user", Text: text, SentAt: d.app.sidebarNow().UTC()}, nil
	}
	if text != "" && len(in.Attachments) > 0 && strings.TrimSpace(in.Text) == "" {
		// Preserve empty prompt when only attachments were sent alongside mentions.
		text = strings.TrimSpace(in.Text)
	}

	staged, cleanup, err := core.StageAttachments(d.app.attachmentsCacheDir(), in.Attachments)
	if err != nil {
		return core.Message{}, err
	}
	var ownership sync.Once
	defer ownership.Do(cleanup)
	attachments := make([]Attachment, 0, len(staged))
	for _, file := range staged {
		attachments = append(attachments, Attachment{Name: file.Name, Path: file.Path, Size: file.Size, IsImage: file.IsImage})
	}

	var out core.Message
	err = d.withRealThread(ctx, true, threadID, func(th *Thread) error {
		if d.app.isRemovingWorktree(th) {
			return core.ErrWorktreeBusy
		}
		if n := len(th.Messages); n > 0 && th.Messages[n-1] != nil && th.Messages[n-1].hasPendingQuestionRPC() {
			return core.ErrQuestionPending
		}
		if err := d.validateRetry(th, in.RetryOf); err != nil {
			return err
		}
		if in.Workflow != nil {
			if ctx.Err() != nil || d.app.closing.Load() {
				return context.Canceled
			}
			if busy, _ := threadActiveRun(th); busy || len(th.Queue) > 0 || in.RetryOf == "" && len(th.Messages) > 0 {
				return core.ErrQueueBusy
			}
			if d.app.Runner == nil {
				return core.ErrWorkflowInvalid
			}
		}
		claimed := false
		ownership.Do(func() { claimed = true })
		if !claimed {
			return core.ErrThreadNotFound
		}
		_, runID := core.ReservedIDs(ctx)
		if runID == "" {
			runID = d.app.nextID("msg-u")
		}
		for i := range attachments {
			attachments[i].ID = d.app.nextID("att")
		}
		msg := QueuedMessage{
			workflow:     in.Workflow,
			retryOf:      in.RetryOf,
			ID:           runID,
			Text:         text,
			QuotedRefs:   slices.Clone(in.QuotedFiles),
			MentionChips: mentionChips,
			Attachments:  attachments,
		}
		if pm := strings.TrimSpace(in.PermissionMode); pm != "" {
			msg.PermissionMode = d.app.agentService().Permission(agent.Provider(th.Provider), th.Mode, pm)
		}
		out = remoteQueuedMessage(msg)
		d.app.setThreadUnread(th, false)
		if busy, _ := threadActiveRun(th); busy {
			if th.monitoringTasks() && d.app.continueWithTasks(nil, th, msg) {
				return nil
			}
			d.app.enqueueMessage(th, msg)
			d.app.markChat()
			return nil
		}
		d.app.dispatchQueuedMessage(nil, th, msg)
		d.app.markChat()
		d.app.markSidebar()
		return nil
	})
	return out, err
}

func (d *desktopRemoteAdapter) UpdateQueue(ctx context.Context, threadID, messageID, action string) (bool, error) {
	var found bool
	err := d.withRealThread(ctx, true, threadID, func(th *Thread) error {
		idx := slices.IndexFunc(th.Queue, func(msg QueuedMessage) bool { return msg.ID == messageID })
		if idx < 0 {
			return nil
		}
		found = true
		switch action {
		case "promote":
			d.app.promoteQueuedMessage(th, idx)
		case "send":
			if err := queueSendError(th, th.Queue[idx]); err != nil {
				return err
			}
			if d.app.isRemovingWorktree(th) {
				return core.ErrWorktreeBusy
			}
			if n := len(th.Messages); n > 0 && th.Messages[n-1] != nil && th.Messages[n-1].hasPendingQuestionRPC() {
				return core.ErrQuestionPending
			}
			if !d.app.steerQueuedMessage(nil, nil, th, idx) {
				return errors.New("agent CLI is unavailable")
			}
		case "remove":
			d.app.removeQueuedMessage(th, idx)
		default:
			return errors.New("unknown queue action")
		}
		return nil
	})
	if errors.Is(err, core.ErrThreadNotFound) {
		return false, nil
	}
	return found, err
}

func remoteQueuedMessage(msg QueuedMessage) core.Message {
	refs := append([]string(nil), msg.QuotedRefs...)
	for _, mc := range msg.MentionChips {
		if mc.Token != "" {
			refs = append(refs, mc.Token)
		}
	}
	m := convertDesktopMessage(&Message{ID: msg.ID, IsUser: true, Text: formatPromptDisplay(msg.Text, refs), SentAt: time.Now().UTC(), Attachments: msg.Attachments})
	m.QueuePaused, m.NeedsContext = msg.paused, msg.needsContext
	return m
}

func (d *desktopRemoteAdapter) AnswerQuestion(ctx context.Context, threadID, questionID string, in core.AnswerQuestionInput) error {
	return d.withRealThread(ctx, true, threadID, func(thread *Thread) error {
		if len(thread.Messages) == 0 {
			return core.ErrQuestionClosed
		}
		message := thread.Messages[len(thread.Messages)-1]
		if message == nil {
			return core.ErrQuestionClosed
		}
		if questionID == message.ID+"-text" {
			prompt, card := pendingTextQuestion(message, thread)
			if prompt == nil {
				return core.ErrQuestionClosed
			}
			if !in.Validate(prompt.Questions, false) {
				return core.ErrQuestionAnswer
			}
			card.Submitted = true
			d.app.dispatchPromptToThread(nil, thread, agent.FormatQuestionReply(prompt.Questions, in.Answers, d.app.t("chat.questionOther")), nil, nil)
			d.app.markChat()
			d.app.markSidebar()
			return nil
		}
		candidates := thread.Messages[len(thread.Messages)-1:]
		if thread.background != nil {
			candidates = thread.Messages
		}
		for _, candidate := range candidates {
			for _, card := range thread.pendingQuestionCards(candidate) {
				if questionCardID(candidate, card) != questionID {
					continue
				}
				if !in.Validate(card.Questions, card.Responder != nil || card.ReplyAsMessage) {
					return core.ErrQuestionAnswer
				}
				if card.ReplyAsMessage {
					if in.Cancel {
						d.app.skipAsyncQuestion(thread, card)
					} else {
						reply := agent.FormatAsyncReply(card.Questions, in.Answers)
						if strings.TrimSpace(reply) == "" {
							return core.ErrQuestionAnswer
						}
						card.setAnswers(in.Answers, false)
						d.app.sendQuestionReply(nil, thread, card, reply)
					}
					return nil
				}
				if d.app.resolveLiveQuestion(thread, card, in.Answers, in.Cancel) {
					return nil
				}
				return core.ErrQuestionClosed
			}
		}
		return core.ErrQuestionClosed
	})
}

func (d *desktopRemoteAdapter) CancelThread(id string) error {
	if err := d.withRealThread(context.Background(), true, id, func(th *Thread) error {
		_, liveMsg := threadActiveRun(th)
		d.app.stopThreadRun(th, liveMsg)
		return nil
	}); err != nil {
		return err
	}
	return nil
}

func (d *desktopRemoteAdapter) ResolveApproval(id, decision string) (core.Approval, error) {
	norm, dec, _ := core.ParseApprovalDecision(decision)
	var resolved core.Approval
	var found bool
	if err := d.app.runOnUISync(context.Background(), true, func() {
		for _, th := range d.app.Threads {
			if th == nil || th.IsDemo {
				continue
			}
			for _, m := range th.Messages {
				if m == nil {
					continue
				}
				for _, ap := range m.Approvals {
					if ap != nil && (ap.ID == id || (ap.HookApprovalID != "" && ap.HookApprovalID == id)) {
						if !d.app.resolveApproval(th, m, ap, dec) {
							return
						}
						found = true
						d.app.markChat()
						d.app.markSidebar()
						d.app.saveReply(th, m)
						resolved = core.Approval{
							ID: id, ThreadID: th.ID, RepoName: d.threadRepoName(th), Branch: th.Branch,
							WorktreeRelativePath: th.WorktreePath, Provider: string(th.Provider), ToolName: "PreToolUse",
							Command: strings.TrimPrefix(ap.Headline, "Run "), CreatedAt: time.Now().UTC(), Decision: norm,
						}
						return
					}
				}
			}
		}
	}); err != nil {
		return core.Approval{}, err
	}
	if !found {
		return core.Approval{}, core.ErrApprovalNotFound
	}
	return resolved, nil
}

type remoteThreadGitMeta struct {
	repoID, repoName, wtPath, branch, baseBranch, provider string
	reply                                                  *Message
}

func (d *desktopRemoteAdapter) threadGitMeta(ctx context.Context, threadID string) (remoteThreadGitMeta, error) {
	var meta remoteThreadGitMeta
	err := d.withRealThread(ctx, false, threadID, func(th *Thread) error {
		meta = remoteThreadGitMeta{
			repoID:     th.RepoID,
			repoName:   d.threadRepoName(th),
			wtPath:     expandHome(th.WorktreePath),
			branch:     th.Branch,
			baseBranch: th.BaseBranch,
			provider:   string(th.Provider),
			reply:      th.latestReply(),
		}
		return nil
	})
	return meta, err
}

func (d *desktopRemoteAdapter) CommitAndPush(ctx context.Context, threadID, message string) (string, error) {
	meta, err := d.threadGitMeta(ctx, threadID)
	if err != nil {
		return "", err
	}
	out, pushed, err := d.app.ensureEngine().CommitWorktree(ctx, core.CommitWorktreeRequest{
		RepoID: meta.repoID, RepoName: meta.repoName, ThreadID: threadID,
		WorktreePath: meta.wtPath, Branch: meta.branch, BaseBranch: meta.baseBranch,
		Provider: meta.provider, Message: message, Push: true,
	})
	if err != nil {
		return "", err
	}
	if pushed {
		_ = d.app.runOnUISync(ctx, true, func() {
			if th := d.app.threadByID(threadID); th != nil {
				d.app.watchCI(th, meta.reply, nil, meta.branch, "")
			}
		})
	}
	_, _ = d.RefreshThreadDiffs(ctx, threadID)
	d.app.events().ThreadUpdated(threadID)
	return out, nil
}

func (d *desktopRemoteAdapter) CreatePR(ctx context.Context, threadID, title, body string) (core.PRResult, error) {
	meta, err := d.threadGitMeta(ctx, threadID)
	if err != nil {
		return core.PRResult{}, err
	}
	res, err := d.app.ensureEngine().CreateWorktreePR(ctx, core.CreatePRRequest{
		RepoID: meta.repoID, RepoName: meta.repoName, ThreadID: threadID,
		WorktreePath: meta.wtPath, Branch: meta.branch, BaseBranch: meta.baseBranch,
		Provider: meta.provider, Title: title, Body: body,
	})
	if err != nil {
		return core.PRResult{}, err
	}
	_ = d.app.runOnUISync(ctx, true, func() {
		if th := d.app.threadByID(threadID); th != nil {
			th.Status = StatusReady
			pr := &PRBadge{Number: res.Number, Title: title, URL: res.URL}
			if meta.reply != nil {
				meta.reply.CreatedPR = pr
			}
			d.app.watchCI(th, meta.reply, pr, "", "")
			d.app.markChat()
			d.app.markSidebar()
			d.app.saveReply(th, meta.reply)
		}
	})
	d.app.events().ThreadUpdated(threadID)
	return res, nil
}

func collapseRemoteSnippet(raw string) string {
	return truncateRunes(strings.Join(strings.Fields(raw), " "), 72)
}

func (d *desktopRemoteAdapter) SubmissionPath(ctx context.Context) (string, error) {
	var path string
	err := d.app.runOnUISync(ctx, false, func() { path = d.app.PrefsPath })
	return path, err
}

// Acknowledge a keyed submission only after a non-replaceable save. Never
// wait for disk on the UI thread, including when a client disconnects.
func (d *desktopRemoteAdapter) ConfirmSubmission(ctx context.Context, path string) error {
	if path == "" {
		return nil
	}
	saved := make(chan error, 1)
	if err := d.app.runOnUISync(context.WithoutCancel(ctx), false, func() {
		if d.app.PrefsPath != path {
			saved <- core.ErrSubmissionPending
			return
		}
		id, _ := core.ReservedIDs(ctx)
		th := d.app.threadByID(id)
		if th == nil {
			saved <- core.ErrSubmissionPending
			return
		}
		d.app.saveThreadAfter(th, func(err error) { saved <- err })
	}); err != nil {
		return err
	}
	return <-saved
}

// PendingSnapshot reads pending gates and the bus watermark together, without
// building repo, agent, message or diff projections for background polling.
func (d *desktopRemoteAdapter) PendingSnapshot(ctx context.Context) (core.Snapshot, error) {
	var snap core.Snapshot
	err := d.app.runOnUISync(ctx, false, func() {
		for _, th := range d.app.Threads {
			if th != nil && !th.IsDemo {
				snap.Approvals = append(snap.Approvals, projectUIPendingApprovalsToCore(th, "")...)
				snap.Questions = appendDesktopQuestions(snap.Questions, th)
			}
		}
		snap.EventSeq = d.app.ensureRemoteBus().Seq()
	})
	return snap, err
}

func appendDesktopQuestions(dst []core.PendingQuestion, th *Thread) []core.PendingQuestion {
	for i := len(th.Messages) - 1; i >= 0; i-- {
		m := th.Messages[i]
		if m == nil || m.IsUser {
			if th.background == nil {
				break
			}
			continue
		}
		for _, card := range th.pendingQuestionCards(m) {
			if card.requestedAt.IsZero() || (card.ID == "" && card.QuestionID == "") {
				continue
			}
			dst = append(dst, core.PendingQuestion{ID: questionCardID(m, card), ThreadID: th.ID, MessageID: m.ID, CreatedAt: card.requestedAt})
		}
		if th.background == nil || m.backgroundRun != nil {
			break
		}
	}
	return dst
}

package mycodeui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/core"
	"mycode/internal/git"
	"mycode/internal/pluginhost"
	"mycode/internal/remote"
)

// desktopRemoteAdapter bridges remote.Server directly onto live Desktop MyCode App state.
type desktopRemoteAdapter struct {
	app *App
}

var _ remote.WorkspaceBackend = (*desktopRemoteAdapter)(nil)

func (d *desktopRemoteAdapter) Bus() *core.EventBus {
	return d.app.ensureRemoteBus()
}

// Plugins implements remote's optional pluginBackend extension so desktop LAN
// and relay sync expose the same /api/v1/plugins/* endpoints as mycode serve.
func (d *desktopRemoteAdapter) Plugins() *pluginhost.Manager {
	return d.app.ensureEngine().Plugins()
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

	advertised := a.RemoteTailscaleURL()
	if advertised == "" {
		advertised = a.RemoteLANURL()
	}
	hostInfo := core.HostInfo{
		ID:            "host-" + strings.ToLower(strings.ReplaceAll(hostName, " ", "-")),
		Name:          hostName,
		TailscaleHost: strings.TrimPrefix(strings.TrimPrefix(advertised, "http://"), "https://"),
		Version:       a.currentAppVersion(),
		Online:        true,
	}

	repos := make([]core.Repo, 0, len(a.Repos))
	repoNameByID := make(map[string]string, len(a.Repos))
	for _, r := range a.Repos {
		if r.IsDemo {
			continue
		}
		repoNameByID[r.ID] = r.Name
		repos = append(repos, toCoreRepo(r))
	}

	enabledMap := make(map[string]bool, len(a.EnabledAgents))
	for prov, on := range a.EnabledAgents {
		enabledMap[string(prov)] = on
	}
	defaultLabels := make(map[string]string)
	for _, m := range a.providerCatalog() {
		defaultLabels[string(m.Provider)] = m.Label
	}
	agents := a.ensureEngine().BuildAgentCatalog(core.AgentCatalogOptions{
		CLIStatus:     a.CLIStatus,
		Enabled:       enabledMap,
		DefaultModels: defaultLabels,
		Locale:        a.lang(),
		Translate:     a.t,
		ModelsFor: func(p agent.Provider) []agent.ModelChoice {
			return a.modelsForProvider(Provider(p))
		},
	})

	threads := make([]core.Thread, 0, len(a.Threads))
	approvals := make([]core.Approval, 0)
	for _, th := range a.Threads {
		if th == nil || th.IsDemo {
			continue
		}
		ct := d.convertThreadLocked(th, repoNameByID, includeMessages)
		threads = append(threads, ct)
		approvals = append(approvals, d.extractApprovalsLocked(th, ct.RepoName)...)
	}

	return core.Snapshot{
		Host:      hostInfo,
		Repos:     repos,
		Agents:    agents,
		Threads:   threads,
		Approvals: approvals,
		EventSeq:  a.ensureRemoteBus().Seq(),
	}
}

func (d *desktopRemoteAdapter) convertThreadLocked(th *Thread, repoNameByID map[string]string, includeDetail bool) core.Thread {
	repoName := repoNameByID[th.RepoID]
	if repoName == "" {
		if r := d.app.repoByID(th.RepoID); r != nil {
			repoName = r.Name
		}
	}
	if repoName == "" && th.WorktreePath != "" {
		repoName = filepath.Base(expandHome(th.WorktreePath))
	}
	if repoName == "" {
		repoName = "快速对话"
	}

	status := "ready"
	switch th.Status {
	case StatusRunning:
		status = "running"
	case StatusWaiting:
		status = "waiting"
	}

	added, deleted := 0, 0
	for _, f := range th.Files {
		if f != nil {
			added += f.Added
			deleted += f.Deleted
		}
	}

	prNumber, prURL := "", ""
	if pr := d.app.currentPR(th); pr != nil {
		prNumber, prURL = pr.Number, pr.URL
	}
	snippet := ""
	for i := len(th.Messages) - 1; i >= 0; i-- {
		m := th.Messages[i]
		if m == nil {
			continue
		}
		if snippet == "" && strings.TrimSpace(m.Text) != "" {
			snippet = collapseRemoteSnippet(m.Text)
		}
	}
	if snippet == "" {
		if status == "running" {
			snippet = "Agent 正在运行中…"
		} else if status == "waiting" {
			snippet = "等待批准执行命令…"
		} else {
			snippet = "已就绪"
		}
	}

	updatedAt := th.StartedAt
	if updatedAt.IsZero() && d.app.PrefsPath != "" {
		if st, err := os.Stat(filepath.Join(filepath.Dir(d.app.PrefsPath), "threads", th.ID+".json")); err == nil {
			updatedAt = st.ModTime().UTC()
		}
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}

	model := strings.TrimSpace(th.ModelLabel)
	if model == "" {
		model = strings.TrimSpace(th.ModelID)
	}

	ws := string(th.Workspace)
	if ws == "" {
		ws = "worktree"
	}

	out := core.Thread{
		Unread:         th.Unread,
		ID:             th.ID,
		RepoID:         th.RepoID,
		RepoName:       repoName,
		Title:          th.displayTitle(),
		Snippet:        snippet,
		Branch:         th.Branch,
		BaseBranch:     th.BaseBranch,
		WorktreePath:   th.WorktreePath,
		Workspace:      ws,
		Provider:       string(th.Provider),
		Model:          model,
		ModelID:        th.ModelID,
		Effort:         th.Effort,
		PermissionMode: d.app.providerRegistry().NormalizePermissionMode(agent.Provider(th.Provider), th.Mode),
		SessionID:      th.SessionID,
		Status:         status,
		UpdatedAt:      updatedAt,
		Added:          added,
		Deleted:        deleted,
		PRNumber:       prNumber,
		PRURL:          prURL,
	}

	out.CanManageQueue = true
	out.QueuedMessages = make([]core.Message, 0, len(th.Queue))
	for _, msg := range th.Queue {
		out.QueuedMessages = append(out.QueuedMessages, remoteQueuedMessage(msg))
	}
	if includeDetail {
		out.Messages = make([]core.Message, 0, len(th.Messages))
		for _, m := range th.Messages {
			if m == nil {
				continue
			}
			message := convertDesktopMessage(m)
			last := m == th.Messages[len(th.Messages)-1]
			if last || th.background != nil {
				for _, card := range th.pendingQuestionCards(m) {
					if card.ReplyAsMessage {
						message.AddAsyncQuestion(questionCardID(m, card), card.Questions, card.SourceText, card.SourceEnd)
					} else {
						message.Questions = append(message.Questions, core.Questionnaire{ID: questionCardID(m, card), Items: card.Questions, CanCancel: card.Responder != nil})
					}
				}
			}
			if last {
				if prompt, _ := pendingTextQuestion(m, th); prompt != nil {
					message.PresentTextQuestion(*prompt)
				}
			}
			if m.Tools != nil {
				activities := make([]core.ToolCall, 0, len(m.Tools.Items))
				for _, item := range m.Tools.Items {
					if item == nil {
						continue
					}
					activities = append(activities, convertDesktopTool(item))
				}
				message.SetTimelineActivities(activities, m.timelineRecorded)
			}
			out.Messages = append(out.Messages, message)
		}
		out.Diffs = convertDesktopDiffs(th.Files)
	} else {
		// Provide lightweight diff file count/meta without heavy unified line payloads.
		out.Diffs = make([]core.DiffFile, 0, len(th.Files))
		for i, f := range th.Files {
			if f == nil {
				continue
			}
			out.Diffs = append(out.Diffs, core.DiffFile{
				ID:         fmt.Sprintf("df-%d", i+1),
				Name:       f.Name,
				Path:       f.Path,
				ChangeKind: f.ChangeKind,
				Added:      f.Added,
				Deleted:    f.Deleted,
			})
		}
	}

	return out
}

func (d *desktopRemoteAdapter) extractApprovalsLocked(th *Thread, repoName string) []core.Approval {
	var out []core.Approval
	for _, m := range th.Messages {
		if m == nil {
			continue
		}
		for _, ap := range m.Approvals {
			if ap == nil {
				continue
			}
			var dec string
			switch ap.State {
			case ApprovalApproved:
				dec = "approved"
			case ApprovalDenied, ApprovalCancelled:
				dec = "denied"
			default:
				dec = ""
			}
			// Only surface pending approvals (resolved ones disappear cleanly).
			if dec != "" {
				continue
			}
			id := ap.HookApprovalID
			if id == "" {
				id = ap.ID
			}
			cmd := strings.TrimPrefix(ap.Headline, "Run ")
			out = append(out, core.Approval{
				ID:                   id,
				ThreadID:             th.ID,
				RepoName:             repoName,
				Branch:               th.Branch,
				WorktreeRelativePath: th.WorktreePath,
				Provider:             string(th.Provider),
				ToolName:             "PreToolUse",
				Command:              cmd,
				CreatedAt:            time.Now().UTC(),
				Decision:             dec,
			})
		}
	}
	return out
}

func convertDesktopMessage(m *Message) core.Message {
	role := "assistant"
	if m.IsUser {
		role = "user"
	}
	cm := core.Message{
		ID:          m.ID,
		Role:        role,
		Text:        m.Text,
		IsStreaming: m.ThinkingLive,
	}
	if !m.SentAt.IsZero() {
		cm.SentAt = m.SentAt.UTC()
	}
	if !m.finishedAt.IsZero() {
		cm.FinishedAt = m.finishedAt.UTC()
	}
	// Use the turn snapshot so later edits to the same path cannot change this summary.
	if m.InlineDiff != nil {
		for _, f := range m.InlineDiff.Files {
			if f != nil {
				cm.ChangedFiles = append(cm.ChangedFiles, core.DiffFile{
					ID: f.Path, Name: f.Name, Path: f.Path, ChangeKind: f.ChangeKind,
					Added: f.Added, Deleted: f.Deleted,
				})
			}
		}
	}
	if len(m.Attachments) != 0 {
		var names []string
		for _, attachment := range m.Attachments {
			names = append(names, attachment.Name)
			if attachment.IsImage && attachment.Path != "" {
				cm.ImageFiles = append(cm.ImageFiles, attachment.Path)
			}
		}
		cm.AttachedSummary = strings.Join(names, " · ")
	}
	if m.Reasoning != nil {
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
	if m.Tools != nil {
		for _, it := range m.Tools.Items {
			if it == nil || it.Kind == "reasoning" {
				continue
			}
			cm.Tools = append(cm.Tools, convertDesktopTool(it))
			cm.ImageFiles = append(cm.ImageFiles, it.Images...)
		}
	}
	return cm
}

func convertDesktopTool(item *ToolCallItem) core.ToolCall {
	return core.ToolCall{
		ID: item.ID, Kind: item.Kind,
		Label:        cmp.Or(strings.TrimSpace(item.Label), strings.TrimSpace(item.Target), strings.TrimSpace(item.Summary), item.Kind),
		HookName:     hookName(item),
		DurationText: item.Meta, IsRunning: item.Running, Failed: item.Failed,
		Output: item.Detail, TextOffset: item.textOffset, Action: item.Action,
	}
}

func convertDesktopDiffs(files []*DiffFile) []core.DiffFile {
	out := make([]core.DiffFile, 0, len(files))
	for i, f := range files {
		if f == nil {
			continue
		}
		var oldText, newText string
		if f.PanelDiff != nil {
			if f.PanelDiff.Old != nil {
				oldText = f.PanelDiff.Old.String()
			}
			if f.PanelDiff.New != nil {
				newText = f.PanelDiff.New.String()
			}
		} else if f.InlineDiff != nil {
			if f.InlineDiff.Old != nil {
				oldText = f.InlineDiff.Old.String()
			}
			if f.InlineDiff.New != nil {
				newText = f.InlineDiff.New.String()
			}
		}
		df := core.BuildDiffFile(fmt.Sprintf("df-%d", i+1), git.FileChange{
			Name:       f.Name,
			Path:       f.Path,
			ChangeKind: f.ChangeKind,
			OldContent: oldText,
			NewContent: newText,
		})
		if df.Added == 0 && df.Deleted == 0 {
			df.Added = f.Added
			df.Deleted = f.Deleted
		}
		out = append(out, df)
	}
	return out
}

func (d *desktopRemoteAdapter) ThreadByID(id string) (core.Thread, error) {
	var out core.Thread
	var found bool
	if err := d.app.runOnUISync(context.Background(), false, func() {
		th := d.app.threadByID(id)
		if th == nil || th.IsDemo {
			return
		}
		found = true
		out = d.convertThreadLocked(th, nil, true)
	}); err != nil {
		return core.Thread{}, err
	}
	if !found {
		return core.Thread{}, core.ErrThreadNotFound
	}
	return out, nil
}

func (d *desktopRemoteAdapter) RefreshAllThreadDiffs(ctx context.Context) {
	type target struct {
		id       string
		wtPath   string
		base     string
		multi    bool
		subRepos []string
	}
	var targets []target
	_ = d.app.runOnUISync(ctx, false, func() {
		for _, th := range d.app.Threads {
			if th == nil || th.IsDemo || !d.app.threadHasGitDiffs(th) {
				continue
			}
			wt := expandHome(th.WorktreePath)
			if wt == "" {
				continue
			}
			multi, subs := d.app.threadMultiSubRepos(th)
			targets = append(targets, target{id: th.ID, wtPath: wt, base: th.BaseBranch, multi: multi, subRepos: subs})
		}
	})
	if len(targets) == 0 {
		return
	}

	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Add(1)
		go func(t target) {
			defer wg.Done()
			changes, err := core.FetchWorktreeChanges(ctx, t.wtPath, t.base, t.multi, t.subRepos)
			if err != nil {
				return
			}
			files := buildDiffFiles(changes)
			_ = d.app.runOnUISync(ctx, true, func() {
				if th := d.app.threadByID(t.id); th != nil {
					th.Files = files
					d.app.markSidebar()
					d.app.markDiff()
				}
			})
		}(t)
	}
	wg.Wait()
	d.app.publishRemoteEvent("workspace.updated", nil)
}

func (d *desktopRemoteAdapter) RefreshThreadDiffs(ctx context.Context, id string) ([]core.DiffFile, error) {
	var wtPath, base string
	var hasGit, isMulti bool
	var subRepos []string
	var found bool
	if err := d.app.runOnUISync(ctx, false, func() {
		th := d.app.threadByID(id)
		if th == nil || th.IsDemo {
			return
		}
		found = true
		hasGit = d.app.threadHasGitDiffs(th)
		isMulti, subRepos = d.app.threadMultiSubRepos(th)
		wtPath = expandHome(th.WorktreePath)
		base = th.BaseBranch
	}); err != nil {
		return nil, err
	}
	if !found {
		return nil, core.ErrThreadNotFound
	}
	if !hasGit || wtPath == "" {
		return []core.DiffFile{}, nil
	}

	changes, err := core.FetchWorktreeChanges(ctx, wtPath, base, isMulti, subRepos)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return []core.DiffFile{}, nil
	}

	uiFiles := buildDiffFiles(changes)
	coreFiles := make([]core.DiffFile, 0, len(changes))
	for i, ch := range changes {
		coreFiles = append(coreFiles, core.BuildDiffFile(fmt.Sprintf("df-%d", i+1), ch))
	}

	_ = d.app.runOnUISync(ctx, true, func() {
		if th := d.app.threadByID(id); th != nil {
			th.Files = uiFiles
			d.app.markSidebar()
			d.app.markDiff()
		}
	})
	return coreFiles, nil
}

func (d *desktopRemoteAdapter) ThreadFileDiff(ctx context.Context, id, relPath string) (core.DiffFile, error) {
	cleaned, err := core.NormalizeDiffRelPath(relPath)
	if err != nil {
		return core.DiffFile{}, err
	}
	diffs, err := d.RefreshThreadDiffs(ctx, id)
	if err != nil {
		return core.DiffFile{}, err
	}
	for _, df := range diffs {
		if filepath.ToSlash(filepath.Clean(df.Path)) == cleaned {
			return df, nil
		}
	}
	return core.DiffFile{}, fmt.Errorf("file %q not found in thread diffs", cleaned)
}

func (d *desktopRemoteAdapter) ListDirectory(dir string) (core.DirListing, error) {
	return core.ListDirectory(dir)
}

func (d *desktopRemoteAdapter) RegisterRepo(ctx context.Context, path string) (core.Repo, error) {
	info, err := git.InspectWorkspace(ctx, expandHome(path))
	if err != nil {
		return core.Repo{}, err
	}
	var out core.Repo
	if err := d.app.runOnUISync(ctx, true, func() {
		r := d.app.registerRealRepo(info)
		d.app.savePreferences()
		out = toCoreRepo(r)
	}); err != nil {
		return core.Repo{}, err
	}
	d.app.publishRemoteEvent("workspace.updated", nil)
	return out, nil
}

func (d *desktopRemoteAdapter) CreateThread(ctx context.Context, in core.CreateThreadInput) (core.Thread, error) {
	mode := strings.ToLower(strings.TrimSpace(in.WorkspaceMode))
	if mode == "" {
		mode = "main"
	}

	prov := Provider(core.NormalizeProvider(in.Provider))
	prompt := strings.TrimSpace(in.Prompt)
	title := prompt
	if title == "" {
		title = "新会话"
	}
	title = promptTitle(title)

	var targetRepo *Repo
	var customDir string
	if mode != "quick" {
		if rawPath := strings.TrimSpace(in.RepoPath); rawPath != "" {
			absPath := expandHome(rawPath)
			if info, err := git.InspectWorkspace(ctx, absPath); err == nil {
				var registered Repo
				_ = d.app.runOnUISync(ctx, true, func() {
					registered = d.app.registerRealRepo(info)
					d.app.savePreferences()
				})
				targetRepo = &registered
				if !info.IsGit {
					mode = "main"
				}
			} else {
				return core.Thread{}, fmt.Errorf("directory not found: %s", rawPath)
			}
		} else {
			_ = d.app.runOnUISync(ctx, false, func() {
				for i := range d.app.Repos {
					r := d.app.Repos[i]
					if r.IsDemo {
						continue
					}
					if in.RepoName == "" || strings.EqualFold(r.Name, in.RepoName) || r.ID == in.RepoName {
						cp := r
						targetRepo = &cp
						break
					}
				}
			})
			if targetRepo == nil {
				return core.Thread{}, core.ErrRepoNotFound
			}
		}
	}

	var (
		wtPath     string
		branch     string
		baseBranch string
		wsMode     WorkspaceMode
		repoID     string
	)
	switch {
	case mode == "quick":
		wsMode = WorkspaceQuick
		branch = "quick"
		baseBranch = "main"
	case targetRepo != nil:
		repoID = targetRepo.ID
		if targetRepo.NonGit {
			mode = "main"
		}
		baseBranch = strings.TrimSpace(in.BaseBranch)
		if baseBranch == "" {
			baseBranch = targetRepo.BaseBranch
		}
		if baseBranch == "" && !targetRepo.NonGit {
			baseBranch = "main"
		}
		if mode == "main" {
			wsMode = WorkspaceMainRepo
			wtPath = targetRepo.Path
			branch = baseBranch
		} else {
			wsMode = WorkspaceWorktree
			slug := d.app.branchSlugForPrompt(prompt)
			if slug == "" {
				slug = fmt.Sprintf("mobile-%d", time.Now().Unix()%10000)
			}
			desiredBranch := "feat/" + slug
			desiredWT := d.app.computeWorktreePath(*targetRepo, slug)
			runSetup := d.app.RunSetupScript
			realBranch, realWT, _, err := d.app.ensureEngine().CreateWorktree(ctx, core.CreateWorktreeRequest{
				RepoID:         targetRepo.ID,
				RepoName:       targetRepo.Name,
				RepoPath:       targetRepo.Path,
				WorktreePath:   desiredWT,
				Branch:         desiredBranch,
				BaseBranch:     baseBranch,
				Provider:       string(prov),
				RunSetupScript: &runSetup,
			})
			if err != nil {
				return core.Thread{}, err
			}
			branch = realBranch
			wtPath = realWT
		}
	default:
		wsMode = WorkspaceMainRepo
		wtPath = customDir
		branch = "local"
		baseBranch = "main"
	}

	var initialMentions []AttachedMention
	if prompt != "" || len(in.Mentions) > 0 {
		eng := d.app.ensureEngine()
		if prompt != "" {
			if rewritten, handledOnly, cmdErr := eng.ApplyPluginComposerCommand(ctx, "", wtPath, prompt); cmdErr != nil {
				return core.Thread{}, cmdErr
			} else if !handledOnly && rewritten != prompt {
				prompt = rewritten
			}
		}
		initialMentions = attachedMentionsFromCore(eng.ResolveMentions(ctx, "", wtPath, prompt, in.Mentions))
		if prompt == "" && len(initialMentions) > 0 {
			toks := make([]string, 0, len(initialMentions))
			for _, m := range initialMentions {
				if m.Token != "" {
					toks = append(toks, "@"+strings.TrimPrefix(m.Token, "@"))
				}
			}
			prompt = strings.Join(toks, " ")
		}
	}

	var created core.Thread
	if err := d.app.runOnUISync(ctx, true, func() {
		a := d.app
		modelLabel := strings.TrimSpace(in.Model)
		var modelID string
		if in.ModelID != nil {
			modelID = strings.TrimSpace(*in.ModelID)
			modelLabel = strings.TrimSpace(in.ModelLabel)
			if modelLabel == "" {
				modelLabel = modelID
			}
		}
		if modelLabel == "" {
			for _, m := range a.providerCatalog() {
				if m.Provider == prov {
					modelLabel = m.Label
					break
				}
			}
		}
		th := &Thread{
			ID:           a.nextID("th"),
			RepoID:       repoID,
			Title:        title,
			Branch:       branch,
			BaseBranch:   baseBranch,
			WorktreePath: wtPath,
			Workspace:    wsMode,
			Provider:     prov,
			ModelLabel:   modelLabel,
			ModelID:      modelID,
			Effort:       strings.TrimSpace(in.Effort),
			Mode:         a.defaultModeFor(prov),
			Status:       StatusReady,
			StartedAt:    time.Now(),
			IsDemo:       false,
		}
		if raw := strings.TrimSpace(in.PermissionMode); raw != "" {
			th.Mode = a.providerRegistry().NormalizePermissionMode(agent.Provider(prov), core.ParsePermissionMode(raw))
		}
		a.Threads = append([]*Thread{th}, a.Threads...)
		// If desktop currently has no active real thread (blank tab), open it automatically.
		if a.ActiveThreadID == "" {
			a.selectThread(th.ID)
		}
		a.markSidebar()
		a.markTabs()
		a.savePreferences()

		if prompt != "" || len(initialMentions) > 0 {
			a.dispatchQueuedMessage(nil, th, QueuedMessage{
				Text:         prompt,
				MentionChips: initialMentions,
			})
		}
		created = d.convertThreadLocked(th, nil, true)
	}); err != nil {
		return core.Thread{}, err
	}

	d.app.publishRemoteEvent("thread.created", map[string]string{"thread_id": created.ID})
	return created, nil
}

func (d *desktopRemoteAdapter) UpdateThread(ctx context.Context, id string, in core.UpdateThreadInput) (core.Thread, error) {
	var updated core.Thread
	var found bool
	if err := d.app.runOnUISync(ctx, true, func() {
		th := d.app.threadByID(id)
		if th == nil || th.IsDemo {
			return
		}
		found = true
		if in.Unread != nil {
			d.app.setThreadUnread(th, *in.Unread)
			updated = d.convertThreadLocked(th, nil, false)
			return
		}
		th.setModelID(strings.TrimSpace(in.ModelID))
		if lbl := strings.TrimSpace(in.ModelLabel); lbl != "" {
			th.ModelLabel = lbl
		} else if th.ModelID != "" {
			th.ModelLabel = th.ModelID
		} else {
			for _, m := range d.app.providerCatalog() {
				if m.Provider == th.Provider {
					th.ModelLabel = m.Label
					break
				}
			}
		}
		th.Effort = strings.TrimSpace(in.Effort)
		d.app.rememberModelSelection(th.Provider, th.ModelID, th.Effort, true)
		d.app.markChat()
		d.app.markTabs()
		d.app.markSidebar()
		d.app.savePreferences()
		updated = d.convertThreadLocked(th, nil, true)
	}); err != nil {
		return core.Thread{}, err
	}
	if !found {
		return core.Thread{}, core.ErrThreadNotFound
	}
	if in.Unread == nil {
		d.app.publishRemoteEvent("thread.updated", map[string]string{"thread_id": id})
	}
	return updated, nil
}

func (d *desktopRemoteAdapter) DeleteThread(ctx context.Context, id string, removeWorktree, discardIgnored bool) error {
	done := make(chan error, 1)
	if err := d.app.runOnUISync(ctx, true, func() {
		th := d.app.threadByID(id)
		if th == nil || th.IsDemo {
			done <- core.ErrThreadNotFound
			return
		}
		if d.app.isRemovingWorktree(th) {
			done <- core.ErrWorktreeBusy
			return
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
	if text == "" && len(in.Attachments) == 0 && len(in.Mentions) == 0 {
		return core.Message{}, errors.New("message text is required")
	}

	var worktreePath string
	var threadFound bool
	if err := d.app.runOnUISync(ctx, false, func() {
		if th := d.app.threadByID(threadID); th != nil && !th.IsDemo {
			threadFound = true
			worktreePath = th.WorktreePath
		}
	}); err != nil {
		return core.Message{}, err
	}
	if !threadFound {
		return core.Message{}, core.ErrThreadNotFound
	}

	eng := d.app.ensureEngine()
	if text != "" {
		rewritten, handledOnly, cmdErr := eng.ApplyPluginComposerCommand(ctx, threadID, worktreePath, text)
		if cmdErr != nil {
			return core.Message{}, cmdErr
		}
		if handledOnly {
			return core.Message{
				ID:     d.app.nextID("msg-u"),
				Role:   "user",
				Text:   text,
				SentAt: d.app.sidebarNow().UTC(),
			}, nil
		}
		if rewritten != text {
			text = rewritten
		}
	}
	mentionChips := attachedMentionsFromCore(eng.ResolveMentions(ctx, threadID, worktreePath, text, in.Mentions))
	if text == "" && len(in.Attachments) == 0 && len(mentionChips) > 0 {
		toks := make([]string, 0, len(mentionChips))
		for _, m := range mentionChips {
			if m.Token != "" {
				toks = append(toks, "@"+strings.TrimPrefix(m.Token, "@"))
			}
		}
		text = strings.Join(toks, " ")
	}

	staged, cleanup, err := core.StageAttachments(d.app.attachmentsCacheDir(), in.Attachments)
	if err != nil {
		return core.Message{}, err
	}
	var ownership sync.Once
	defer ownership.Do(cleanup)
	var attachments []Attachment
	for _, file := range staged {
		attachments = append(attachments, Attachment{
			Name: file.Name, Path: file.Path, Size: file.Size, IsImage: file.IsImage,
		})
	}

	var out core.Message
	result := core.ErrThreadNotFound
	if err := d.app.runOnUISync(ctx, true, func() {
		th := d.app.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		if d.app.isRemovingWorktree(th) {
			result = core.ErrWorktreeBusy
			return
		}
		if n := len(th.Messages); n > 0 && th.Messages[n-1] != nil && th.Messages[n-1].hasPendingQuestionRPC() {
			result = core.ErrQuestionPending
			return
		}
		// A timed-out request may have already cleaned up before the UI callback runs.
		claimed := false
		ownership.Do(func() { claimed = true })
		if !claimed {
			return
		}
		result = nil
		msg := QueuedMessage{
			ID:           d.app.nextID("msg-u"),
			Text:         text,
			QuotedRefs:   slices.Clone(in.QuotedFiles),
			MentionChips: mentionChips,
			Attachments:  attachments,
		}
		if pm := strings.TrimSpace(in.PermissionMode); pm != "" {
			msg.PermissionMode = d.app.providerRegistry().NormalizePermissionMode(agent.Provider(th.Provider), core.ParsePermissionMode(pm))
		}
		out = remoteQueuedMessage(msg)
		d.app.setThreadUnread(th, false)
		if busy, _ := threadActiveRun(th); busy {
			if th.monitoringTasks() && d.app.continueWithTasks(nil, th, msg) {
				return
			}
			d.app.enqueueMessage(th, msg)
			d.app.markChat()
			return
		}
		d.app.dispatchQueuedMessage(nil, th, msg)
		d.app.markChat()
		d.app.markSidebar()
	}); err != nil {
		return core.Message{}, err
	}
	return out, result
}

func (d *desktopRemoteAdapter) UpdateQueue(ctx context.Context, threadID, messageID, action string) (bool, error) {
	var found bool
	var result error
	err := d.app.runOnUISync(ctx, true, func() {
		th := d.app.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		// Resolve the ID on the UI thread because a desktop action can reorder the queue.
		idx := slices.IndexFunc(th.Queue, func(msg QueuedMessage) bool { return msg.ID == messageID })
		if idx < 0 {
			return
		}
		found = true
		switch action {
		case "promote":
			d.app.promoteQueuedMessage(th, idx)
		case "send":
			if d.app.isRemovingWorktree(th) {
				result = core.ErrWorktreeBusy
				return
			}
			if n := len(th.Messages); n > 0 && th.Messages[n-1] != nil && th.Messages[n-1].hasPendingQuestionRPC() {
				result = core.ErrQuestionPending
				return
			}
			if !d.app.steerQueuedMessage(nil, nil, th, idx) {
				result = errors.New("agent CLI is unavailable")
				return
			}
		case "remove":
			d.app.removeQueuedMessage(th, idx)
		}
	})
	if err != nil {
		return false, err
	}
	return found, result
}

func remoteQueuedMessage(msg QueuedMessage) core.Message {
	refs := append([]string(nil), msg.QuotedRefs...)
	for _, mc := range msg.MentionChips {
		if mc.Token != "" {
			refs = append(refs, mc.Token)
		}
	}
	return convertDesktopMessage(&Message{ID: msg.ID, IsUser: true, Text: formatPromptDisplay(msg.Text, refs), SentAt: time.Now().UTC(), Attachments: msg.Attachments})
}

func (d *desktopRemoteAdapter) AnswerQuestion(ctx context.Context, threadID, questionID string, in core.AnswerQuestionInput) error {
	var result error = core.ErrQuestionClosed
	err := d.app.runOnUISync(ctx, true, func() {
		thread := d.app.threadByID(threadID)
		if thread == nil || thread.IsDemo {
			result = core.ErrThreadNotFound
			return
		}
		if len(thread.Messages) == 0 {
			return
		}
		message := thread.Messages[len(thread.Messages)-1]
		if message == nil {
			return
		}
		if questionID == message.ID+"-text" {
			prompt, card := pendingTextQuestion(message, thread)
			if prompt == nil {
				return
			}
			if !in.Validate(prompt.Questions, false) {
				result = core.ErrQuestionAnswer
				return
			}
			card.Submitted = true
			d.app.dispatchPromptToThread(nil, thread, agent.FormatQuestionReply(prompt.Questions, in.Answers, d.app.t("chat.questionOther")), nil, nil)
			d.app.markChat()
			d.app.markSidebar()
			result = nil
			return
		}
		messages := thread.Messages[len(thread.Messages)-1:]
		if thread.background != nil {
			messages = thread.Messages
		}
		for _, candidate := range messages {
			for _, card := range thread.pendingQuestionCards(candidate) {
				if questionCardID(candidate, card) != questionID {
					continue
				}
				if !in.Validate(card.Questions, card.Responder != nil || card.ReplyAsMessage) {
					result = core.ErrQuestionAnswer
					return
				}
				if card.ReplyAsMessage {
					if in.Cancel {
						d.app.skipAsyncQuestion(thread, card)
					} else {
						reply := agent.FormatAsyncReply(card.Questions, in.Answers)
						if strings.TrimSpace(reply) == "" {
							result = core.ErrQuestionAnswer
							return
						}
						card.setAnswers(in.Answers, false)
						d.app.sendQuestionReply(nil, thread, card, reply)
					}
					result = nil
					return
				}
				if d.app.resolveLiveQuestion(thread, card, in.Answers, in.Cancel) {
					result = nil
				}
				return
			}
		}
	})
	if err != nil {
		return err
	}
	return result
}

func (d *desktopRemoteAdapter) CancelThread(id string) error {
	var found bool
	if err := d.app.runOnUISync(context.Background(), true, func() {
		th := d.app.threadByID(id)
		if th == nil || th.IsDemo {
			return
		}
		found = true
		_, liveMsg := threadActiveRun(th)
		d.app.stopThreadRun(th, liveMsg)
	}); err != nil {
		return err
	}
	if !found {
		return core.ErrThreadNotFound
	}
	d.app.publishRemoteEvent("thread.finished", map[string]string{"thread_id": id})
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
					if ap == nil {
						continue
					}
					if ap.ID == id || (ap.HookApprovalID != "" && ap.HookApprovalID == id) {
						found = true
						d.app.resolveApproval(th, m, ap, dec)
						d.app.markChat()
						d.app.markSidebar()
						d.app.savePreferences()
						repoName := ""
						if r := d.app.repoByID(th.RepoID); r != nil {
							repoName = r.Name
						}
						resolved = core.Approval{
							ID:                   id,
							ThreadID:             th.ID,
							RepoName:             repoName,
							Branch:               th.Branch,
							WorktreeRelativePath: th.WorktreePath,
							Provider:             string(th.Provider),
							ToolName:             "PreToolUse",
							Command:              strings.TrimPrefix(ap.Headline, "Run "),
							CreatedAt:            time.Now().UTC(),
							Decision:             norm,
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
	d.app.publishRemoteEvent("approval.resolved", resolved)
	return resolved, nil
}

func (d *desktopRemoteAdapter) CommitAndPush(ctx context.Context, threadID, message string) (string, error) {
	var req core.CommitWorktreeRequest
	var reply *Message
	var found bool
	if err := d.app.runOnUISync(ctx, false, func() {
		th := d.app.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		found = true
		reply = th.latestReply()
		repoName := ""
		if r := d.app.repoByID(th.RepoID); r != nil {
			repoName = r.Name
		}
		req = core.CommitWorktreeRequest{
			RepoID:       th.RepoID,
			RepoName:     repoName,
			ThreadID:     threadID,
			WorktreePath: expandHome(th.WorktreePath),
			Branch:       th.Branch,
			BaseBranch:   th.BaseBranch,
			Provider:     string(th.Provider),
			Message:      message,
			Push:         true,
		}
	}); err != nil {
		return "", err
	}
	if !found {
		return "", core.ErrThreadNotFound
	}
	out, pushed, err := d.app.ensureEngine().CommitWorktree(ctx, req)
	if err != nil {
		return "", err
	}
	if pushed {
		_ = d.app.runOnUISync(ctx, true, func() {
			if th := d.app.threadByID(threadID); th != nil {
				d.app.watchCI(th, reply, nil, req.Branch, "")
			}
		})
	}
	_, _ = d.RefreshThreadDiffs(ctx, threadID)
	d.app.publishRemoteEvent("thread.updated", map[string]string{"thread_id": threadID})
	return out, nil
}

func (d *desktopRemoteAdapter) CreatePR(ctx context.Context, threadID, title, body string) (core.PRResult, error) {
	var req core.CreatePRRequest
	var reply *Message
	var found bool
	if err := d.app.runOnUISync(ctx, false, func() {
		th := d.app.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		found = true
		reply = th.latestReply()
		repoName := ""
		if r := d.app.repoByID(th.RepoID); r != nil {
			repoName = r.Name
		}
		req = core.CreatePRRequest{
			RepoID:       th.RepoID,
			RepoName:     repoName,
			ThreadID:     threadID,
			WorktreePath: expandHome(th.WorktreePath),
			Branch:       th.Branch,
			BaseBranch:   th.BaseBranch,
			Provider:     string(th.Provider),
			Title:        title,
			Body:         body,
		}
	}); err != nil {
		return core.PRResult{}, err
	}
	if !found {
		return core.PRResult{}, core.ErrThreadNotFound
	}
	res, err := d.app.ensureEngine().CreateWorktreePR(ctx, req)
	if err != nil {
		return core.PRResult{}, err
	}
	_ = d.app.runOnUISync(ctx, true, func() {
		if th := d.app.threadByID(threadID); th != nil {
			th.Status = StatusReady
			pr := &PRBadge{Number: res.Number, Title: title, URL: res.URL}
			if reply != nil {
				reply.CreatedPR = pr
			}
			d.app.watchCI(th, reply, pr, "", "")
			d.app.markChat()
			d.app.markSidebar()
			d.app.savePreferences()
		}
	})
	d.app.publishRemoteEvent("thread.updated", map[string]string{"thread_id": threadID})
	return res, nil
}

func collapseRemoteSnippet(raw string) string {
	s := strings.Join(strings.Fields(raw), " ")
	return truncateRunes(s, 72)
}

// DispatchScheduledTask executes a prompt dispatched by a `task.cron`-permitted
// plugin directly against the live desktop workspace (creating a quick or repo
// thread and launching the chosen Agent, or continuing an existing thread).
func (a *App) DispatchScheduledTask(ctx context.Context, req plugin.TaskDispatchRequest) (*plugin.TaskDispatchResult, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return nil, fmt.Errorf("%w: prompt is required", plugin.ErrInvalidInput)
	}
	adapter := &desktopRemoteAdapter{app: a}
	if tid := strings.TrimSpace(req.ThreadID); tid != "" {
		if _, err := adapter.SendMessage(ctx, tid, core.SendMessageInput{Text: prompt}); err != nil {
			return nil, err
		}
		return &plugin.TaskDispatchResult{ThreadID: tid}, nil
	}
	in := core.CreateThreadInput{
		WorkspaceMode: "quick",
		Provider:      strings.TrimSpace(req.Agent),
		Prompt:        prompt,
	}
	if proj := strings.TrimSpace(req.Project); proj != "" {
		in.WorkspaceMode = "main"
		if strings.HasPrefix(proj, "/") || strings.HasPrefix(proj, "~") || strings.Contains(proj, string(filepath.Separator)) {
			in.RepoPath = proj
		} else {
			in.RepoName = proj
		}
	}
	th, err := adapter.CreateThread(ctx, in)
	if err != nil {
		return nil, err
	}
	return &plugin.TaskDispatchResult{ThreadID: th.ID}, nil
}

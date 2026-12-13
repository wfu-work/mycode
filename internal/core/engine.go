package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/git"
	"mycode/internal/i18n"
	"mycode/internal/pluginhost"
)

var (
	ErrThreadNotFound   = errors.New("thread not found")
	ErrWorktreeBusy     = errors.New("worktree is busy")
	ErrRepoNotFound     = errors.New("repo not found")
	ErrApprovalNotFound = errors.New("approval not found")
	ErrInvalidFilePath  = errors.New("invalid file path")
)

// Notifier receives high-priority host events (such as PreToolUse approval gates
// and agent completion) so remote layers can dispatch APNs alerts & Live Activity updates.
type Notifier interface {
	OnApprovalRequested(ap Approval, runningCount, pendingCount int)
	OnThreadStatusChanged(th Thread, runningCount, pendingCount int)
}

// Options configures a headless MyCode Engine instance.
type Options struct {
	PrefsPath     string
	HostName      string
	TailscaleHost string
	Version       string
	HookPort      string
	Runner        agent.Runner
	Registry      *agent.ProviderRegistry
	Notifier      Notifier
	PluginManager *pluginhost.Manager
	CreatePRFunc  func(ctx context.Context, worktreePath, baseBranch, title, body string) (PRResult, error)
}

type queuedMessage struct {
	message     Message
	input       SendMessageInput
	attachments []StagedAttachment
}

type activeRun struct {
	messageID  string
	cancel     context.CancelFunc
	handle     *agent.RunHandle // Set under Engine.mu while this run still owns the thread.
	outcome    agent.TurnOutcome
	startedAt  time.Time
	textBlocks agent.TextBlocks
	textStream agent.TextStream
}

func (r *activeRun) stop() {
	if r != nil {
		r.cancel()
		r.handle.Cancel()
	}
}

// Engine is MyCode's UI-agnostic workspace orchestrator.
type Engine struct {
	mu                sync.RWMutex
	prefsPath         string
	prefs             config.Preferences
	host              HostInfo
	repos             []Repo
	threads           []*Thread
	approvals         []*Approval
	activeRuns        map[string]*activeRun
	removingWorktrees map[string]bool
	runner            agent.Runner
	registry          *agent.ProviderRegistry
	unsubRegistry     func()
	hookServer        *agent.HookServer
	bus               *EventBus
	notifier          Notifier
	plugins           *pluginhost.Manager
	createPRFunc      func(ctx context.Context, worktreePath, baseBranch, title, body string) (PRResult, error)
	closed            bool
	closeCtx          context.Context
	closeCancel       context.CancelFunc
	bgWG              sync.WaitGroup
}

// NewEngine loads persisted MyCode preferences/threads, optionally starts the
// loopback HookServer, and returns a ready headless Engine.
func NewEngine(opts Options) (*Engine, error) {
	prefs := config.DefaultPreferences()
	if opts.PrefsPath != "" {
		loaded, err := config.Load(opts.PrefsPath)
		if err != nil {
			return nil, fmt.Errorf("load preferences: %w", err)
		}
		prefs = loaded
	}

	hostName := strings.TrimSpace(opts.HostName)
	if hostName == "" {
		hostName = prefs.WorkspaceName
		if hostName == "" {
			hostName = "MyCode Host"
		}
	}
	ver := strings.TrimSpace(opts.Version)
	if ver == "" {
		ver = "dev"
	}

	reg := opts.Registry
	if reg == nil {
		reg = agent.DefaultRegistry()
	}

	runner := opts.Runner
	if runner == nil {
		runner = agent.NewExecRunnerWithRegistry(reg)
	}

	closeCtx, closeCancel := context.WithCancel(context.Background())
	e := &Engine{
		prefsPath: opts.PrefsPath,
		prefs:     prefs,
		host: HostInfo{
			ID:            "host-" + shortSlug(hostName),
			Name:          hostName,
			TailscaleHost: strings.TrimSpace(opts.TailscaleHost),
			Version:       ver,
			Online:        true,
		},
		activeRuns:   map[string]*activeRun{},
		runner:       runner,
		registry:     reg,
		bus:          NewEventBus(defaultRingCapacity),
		notifier:     opts.Notifier,
		plugins:      opts.PluginManager,
		createPRFunc: opts.CreatePRFunc,
		closeCtx:     closeCtx,
		closeCancel:  closeCancel,
	}
	e.unsubRegistry = reg.Subscribe(func() {
		e.bus.Publish("agents.changed", map[string]any{"ts": time.Now().UTC().UnixMilli()})
	})
	if e.plugins != nil {
		e.plugins.BindProviderRegistry(reg)
	}
	if e.createPRFunc == nil {
		e.createPRFunc = CreatePRViaGH
	}

	e.hydrateFromPreferences(prefs)

	// Immediately populate live +/- line counts for all hydrated worktrees
	// (matching Desktop MyCode's EnableLiveRuntime) without blocking startup.
	e.bgWG.Add(1)
	go func() {
		defer e.bgWG.Done()
		e.RefreshAllThreadDiffs(e.closeCtx)
	}()

	hookPort := strings.TrimSpace(opts.HookPort)
	if hookPort == "" {
		hookPort = prefs.HookPort
	}
	hs, err := agent.StartHookServer(hookPort, e.handleHookEvent)
	if err == nil {
		e.hookServer = hs
	}

	return e, nil
}

// Close cancels active agent runs, shuts down the loopback hook server, and
// drains background workers so no post-close disk writes race with cleanup.
func (e *Engine) Close() error {
	e.closeCancel()
	e.mu.Lock()
	e.closed = true
	runs := make([]*activeRun, 0, len(e.activeRuns))
	for id, run := range e.activeRuns {
		runs = append(runs, run)
		e.persistThreadMessagesLocked(e.findThreadLocked(id))
		delete(e.activeRuns, id)
	}
	hs := e.hookServer
	unsub := e.unsubRegistry
	e.unsubRegistry = nil
	e.mu.Unlock()

	if unsub != nil {
		unsub()
	}

	for _, run := range runs {
		run.stop()
	}
	var closeErr error
	if hs != nil {
		closeErr = hs.Close()
	}
	e.bgWG.Wait()
	return closeErr
}

// Bus exposes the engine's incremental event ring buffer for SSE streaming.
func (e *Engine) Bus() *EventBus {
	return e.bus
}

// HookServer returns the engine's loopback hook server (may be nil if bind failed).
func (e *Engine) HookServer() *agent.HookServer {
	return e.hookServer
}

// SetNotifier attaches or updates the push notifier (e.g. APNs client).
func (e *Engine) SetNotifier(n Notifier) {
	e.mu.Lock()
	e.notifier = n
	e.mu.Unlock()
}

// SetPluginManager attaches or replaces the shared PluginHost manager.
func (e *Engine) SetPluginManager(mgr *pluginhost.Manager) {
	e.mu.Lock()
	e.plugins = mgr
	reg := e.registry
	e.mu.Unlock()
	if mgr != nil && reg != nil {
		mgr.BindProviderRegistry(reg)
	}
}

// Registry returns the Engine's agent ProviderRegistry.
func (e *Engine) Registry() *agent.ProviderRegistry {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.registry != nil {
		return e.registry
	}
	return agent.DefaultRegistry()
}

// Plugins returns the attached PluginHost manager (may be nil in unit tests).
func (e *Engine) Plugins() *pluginhost.Manager {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.plugins
}

func (e *Engine) firePluginHookAsync(req plugin.HookRequest) {
	e.firePluginHookWithManager(e.Plugins(), req)
}

func (e *Engine) firePluginHookWithManager(pm *pluginhost.Manager, req plugin.HookRequest) {
	if pm == nil {
		return
	}
	e.bgWG.Add(1)
	go func() {
		defer e.bgWG.Done()
		ctx, cancel := context.WithTimeout(e.closeCtx, 5*time.Second)
		defer cancel()
		_, _ = pm.EvaluateHooks(ctx, req)
	}()
}

// WorkspaceSnapshot returns a sanitized read-only workspace summary for plugin callbacks.
func (e *Engine) WorkspaceSnapshot() *plugin.WorkspaceSnapshot {
	e.mu.RLock()
	defer e.mu.RUnlock()
	repos := make([]plugin.RepoSummary, 0, len(e.repos))
	for _, r := range e.repos {
		repos = append(repos, plugin.RepoSummary{
			ID:         r.ID,
			Name:       r.Name,
			Path:       r.Path,
			BaseBranch: r.BaseBranch,
			NonGit:     r.NonGit,
		})
	}
	return &plugin.WorkspaceSnapshot{Repos: repos}
}

func subRepoRelPaths(info git.RepoInfo) []string {
	if len(info.SubRepos) == 0 {
		return nil
	}
	rels := make([]string, 0, len(info.SubRepos))
	for _, sub := range info.SubRepos {
		if rel := strings.TrimSpace(sub.RelPath); rel != "" {
			rels = append(rels, rel)
		}
	}
	return rels
}

// RegisterRepo inspects and registers a local Git repository, multi-repo
// parent folder, or plain non-Git directory if not already tracked.
func (e *Engine) RegisterRepo(ctx context.Context, dir string) (Repo, error) {
	info, err := git.InspectWorkspace(ctx, dir)
	if err != nil {
		return Repo{}, err
	}
	subRels := subRepoRelPaths(info)
	e.mu.Lock()
	for i := range e.repos {
		if filepath.Clean(e.repos[i].Path) == filepath.Clean(info.Root) {
			e.repos[i].Name = info.Name
			e.repos[i].BaseBranch = info.BaseBranch
			e.repos[i].Branches = info.Branches
			e.repos[i].NonGit = !info.IsGit
			e.repos[i].SubRepos = subRels
			rep := e.repos[i]
			e.persistLocked()
			e.mu.Unlock()
			return rep, nil
		}
	}
	repo := Repo{
		ID:         "repo-" + randomHex(4),
		Name:       info.Name,
		Path:       info.Root,
		BaseBranch: info.BaseBranch,
		Branches:   info.Branches,
		NonGit:     !info.IsGit,
		SubRepos:   subRels,
	}
	e.repos = append(e.repos, repo)
	e.persistLocked()
	e.mu.Unlock()

	e.bus.Publish("repo.added", repo)
	return repo, nil
}

// Snapshot returns a consistent copy of all repos, threads, pending/recent approvals, and current event seq.
func (e *Engine) Snapshot() Snapshot {
	// WSL CLI discovery may need to start a distribution. Keep it outside the
	// engine lock so a snapshot cannot stall active turns and approvals.
	cliMap := e.Registry().DetectLocalCLIs(context.Background())
	e.mu.RLock()
	defer e.mu.RUnlock()

	repos := slices.Clone(e.repos)
	threads := make([]Thread, 0, len(e.threads))
	for _, t := range e.threads {
		threads = append(threads, cloneThread(t, false))
	}
	approvals := make([]Approval, 0, len(e.approvals))
	for _, a := range e.approvals {
		approvals = append(approvals, *a)
	}
	return Snapshot{
		Host:      e.host,
		Repos:     repos,
		Agents:    e.agentCatalogLocked(cliMap),
		Threads:   threads,
		Approvals: approvals,
		EventSeq:  e.bus.Seq(),
	}
}

// RefreshAllThreadDiffs concurrently scans git diffs for all threads with a
// worktree path so inbox +/- line counters are accurate immediately on launch.
func (e *Engine) RefreshAllThreadDiffs(ctx context.Context) {
	e.mu.RLock()
	ids := make([]string, 0, len(e.threads))
	for _, t := range e.threads {
		if strings.TrimSpace(t.WorktreePath) != "" {
			ids = append(ids, t.ID)
		}
	}
	e.mu.RUnlock()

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
			scanCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			_, _ = e.RefreshThreadDiffs(scanCtx, tid)
		}(id)
	}
	wg.Wait()
}

// ListDirectory lists subdirectories under dir (defaulting to the user's home
// ListDirectory lists visible subdirectories under dir (defaulting to the user's home
// directory) and marks which directories are Git repositories so mobile users
// can browse and pick any folder on the host Mac.
func ListDirectory(dir string) (DirListing, error) {
	target := strings.TrimSpace(dir)
	if target == "" || target == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return DirListing{}, err
		}
		target = home
	} else {
		target = expandHomeDir(target)
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return DirListing{}, err
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return DirListing{}, err
	}

	var dirs []DirEntry
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(abs, name)
		isDir := ent.IsDir()
		if !isDir && ent.Type()&os.ModeSymlink != 0 {
			if st, statErr := os.Stat(full); statErr == nil && st.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		dirs = append(dirs, DirEntry{
			Name:      name,
			Path:      full,
			IsGitRepo: isGitDir(full),
		})
	}
	sort.Slice(dirs, func(i, j int) bool {
		if dirs[i].IsGitRepo != dirs[j].IsGitRepo {
			return dirs[i].IsGitRepo
		}
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})

	parent := filepath.Dir(abs)
	if parent == abs {
		parent = ""
	}
	return DirListing{
		CurrentPath: abs,
		ParentPath:  parent,
		IsGitRepo:   isGitDir(abs),
		Entries:     dirs,
	}, nil
}

// ListDirectory implements remote.WorkspaceBackend by delegating to core.ListDirectory.
func (e *Engine) ListDirectory(dir string) (DirListing, error) {
	return ListDirectory(dir)
}

func isGitDir(path string) bool {
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}

func (e *Engine) agentCatalogLocked(cliMap map[agent.Provider]agent.CLIStatus) []AgentInfo {
	enabledSet := map[string]bool{}
	for _, id := range e.prefs.EnabledAgents {
		enabledSet[strings.ToLower(strings.TrimSpace(id))] = true
	}
	reg := e.registry
	if reg == nil {
		reg = agent.DefaultRegistry()
	}
	descs := reg.Descriptors()
	locale := e.prefs.Locale
	translate := func(key string) string { return i18n.T(locale, key) }

	out := make([]AgentInfo, 0, len(descs))
	for _, d := range descs {
		idStr := string(d.ID)
		enabled := !d.BuiltIn || len(enabledSet) == 0 || enabledSet[idStr]
		installed := cliMap[d.ID].Installed
		defModel := ""
		if e.prefs.DefaultModels != nil {
			defModel = e.prefs.DefaultModels[idStr]
		}
		models := d.DefaultModels
		if len(models) == 0 {
			models = agent.DefaultModels(d.ID)
		}
		perms := d.Permissions
		if len(perms) == 0 {
			perms = agent.PermissionChoices(d.ID)
		}
		out = append(out, AgentInfo{
			ID:           idStr,
			Name:         d.Name,
			Label:        d.Label,
			Enabled:      enabled,
			Installed:    installed,
			DefaultModel: defModel,
			Models:       ConvertAgentModels(models),
			Permissions:  convertPermissionOptions(perms, locale, translate),
		})
	}
	return out
}

// ConvertPermissionChoices uses the same choices as the desktop composer.
func ConvertPermissionChoices(provider agent.Provider, translate func(string) string) []PermissionOption {
	return convertPermissionOptions(agent.PermissionChoices(provider), "en", translate)
}

func convertPermissionOptions(choices []agent.PermissionOption, locale string, translate func(string) string) []PermissionOption {
	out := make([]PermissionOption, 0, len(choices))
	for _, choice := range choices {
		label := ""
		if choice.LabelKey != "" && translate != nil {
			label = translate(choice.LabelKey)
		}
		if label == "" && len(choice.LabelText) > 0 {
			label = sdui.LocalizedText(choice.LabelText).Resolve(locale, string(choice.ID))
		}
		if label == "" {
			label = string(choice.ID)
		}
		out = append(out, PermissionOption{ID: choice.ID, Label: label})
	}
	return out
}

// ThreadByID returns a full copy of thread id including full message transcript and diff metadata.
func (e *Engine) ThreadByID(id string) (Thread, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, t := range e.threads {
		if t.ID == id {
			snapshot := cloneThread(t, true)
			if e.activeRuns[id] == nil {
				if message, ok := textQuestionMessage(t); ok {
					presentMessage(&message)
					snapshot.Messages[len(snapshot.Messages)-1] = message
				}
			}
			return snapshot, nil
		}
	}
	return Thread{}, ErrThreadNotFound
}

// CreateThread creates a new task thread (with an isolated Git worktree when requested),
// persists it, and launches the initial agent turn when Prompt is non-empty.
func (e *Engine) CreateThread(ctx context.Context, in CreateThreadInput) (Thread, error) {
	provider := NormalizeProvider(in.Provider)
	workspaceMode := strings.TrimSpace(in.WorkspaceMode)
	if workspaceMode == "" {
		workspaceMode = "worktree"
	}

	var targetRepo *Repo
	customPath := strings.TrimSpace(in.RepoPath)
	if workspaceMode != "quick" && customPath != "" {
		expanded := expandHomeDir(customPath)
		if reg, err := e.RegisterRepo(ctx, expanded); err == nil {
			targetRepo = &reg
		} else {
			// Allow launching directly in a non-git folder in main mode.
			abs, absErr := filepath.Abs(expanded)
			if absErr == nil {
				targetRepo = &Repo{
					Name:       filepath.Base(abs),
					Path:       abs,
					BaseBranch: "main",
				}
				workspaceMode = "main"
			}
		}
	}

	e.mu.RLock()
	if targetRepo == nil && workspaceMode != "quick" && in.RepoName != "" {
		for i := range e.repos {
			if e.repos[i].Name == in.RepoName || e.repos[i].ID == in.RepoName || filepath.Base(e.repos[i].Path) == in.RepoName {
				r := e.repos[i]
				targetRepo = &r
				break
			}
		}
	}
	wtRoot := e.prefs.WorktreeRoot
	runSetup := e.prefs.RunSetupScript
	e.mu.RUnlock()

	if targetRepo == nil && workspaceMode != "quick" && in.RepoName != "" {
		return Thread{}, ErrRepoNotFound
	}

	if targetRepo != nil && targetRepo.NonGit && workspaceMode == "worktree" {
		// Non-Git and multi-repo parent folders cannot create Git worktrees; run directly in the directory.
		workspaceMode = "main"
	}

	baseBranch := strings.TrimSpace(in.BaseBranch)
	if baseBranch == "" && targetRepo != nil {
		baseBranch = targetRepo.BaseBranch
	}
	if baseBranch == "" && (targetRepo == nil || !targetRepo.NonGit) {
		baseBranch = "main"
	}

	prompt := strings.TrimSpace(in.Prompt)
	title := strings.Join(strings.Fields(prompt), " ")
	if title == "" {
		title = "新会话"
	}
	if rs := []rune(title); len(rs) > 42 {
		title = string(rs[:42])
	}

	branch := baseBranch
	worktreePath := ""
	repoID := ""
	repoName := in.RepoName

	if targetRepo != nil {
		repoID = targetRepo.ID
		repoName = targetRepo.Name
		if workspaceMode == "worktree" {
			slug := shortSlug(title)
			if slug == "" {
				slug = randomHex(3)
			}
			desiredBranch := "feat/" + slug
			desiredPath := filepath.Join(expandHomeDir(wtRoot), filepath.Base(targetRepo.Path), slug)
			actualBranch, actualPath, _, err := git.CreateWorktree(ctx, targetRepo.Path, desiredPath, desiredBranch, baseBranch, runSetup)
			if err != nil {
				return Thread{}, fmt.Errorf("create worktree: %w", err)
			}
			worktreePath = actualPath
			branch = actualBranch
			e.firePluginHookAsync(plugin.HookRequest{
				Stage:        plugin.HookOnWorktreeCreate,
				RepoID:       repoID,
				RepoName:     repoName,
				WorktreePath: actualPath,
				Branch:       actualBranch,
				BaseBranch:   baseBranch,
				Provider:     string(provider),
			})
		} else {
			worktreePath = targetRepo.Path
		}
	}

	modelLabel := strings.TrimSpace(in.Model)
	modelID := modelLabel
	if in.ModelID != nil {
		modelID = strings.TrimSpace(*in.ModelID)
		modelLabel = strings.TrimSpace(in.ModelLabel)
		if modelLabel == "" {
			modelLabel = modelID
		}
	}

	th := &Thread{
		ID:             "th-" + randomHex(4),
		RepoID:         repoID,
		RepoName:       repoName,
		Title:          title,
		Snippet:        "已创建工作区，准备启动…",
		Branch:         branch,
		BaseBranch:     baseBranch,
		WorktreePath:   worktreePath,
		Workspace:      workspaceMode,
		Provider:       string(provider),
		Model:          modelLabel,
		ModelID:        modelID,
		Effort:         strings.TrimSpace(in.Effort),
		PermissionMode: agent.DefaultPermissionMode(provider),
		Status:         "ready",
		UpdatedAt:      time.Now().UTC(),
	}

	if raw := strings.TrimSpace(in.PermissionMode); raw != "" {
		th.PermissionMode = agent.NormalizePermissionMode(provider, ParsePermissionMode(raw))
	}

	e.mu.Lock()
	e.threads = append([]*Thread{th}, e.threads...)
	e.persistLocked()
	created := cloneThread(th, true)
	e.mu.Unlock()

	e.bus.Publish("thread.created", created)

	if prompt != "" {
		if _, err := e.SendMessage(ctx, th.ID, SendMessageInput{Text: prompt}); err != nil {
			return created, err
		}
		return e.ThreadByID(th.ID)
	}
	return created, nil
}

// SendMessage appends a user turn and starts a streaming agent run in the background.
func (e *Engine) SendMessage(ctx context.Context, threadID string, in SendMessageInput) (Message, error) {
	return e.sendMessage(ctx, threadID, in, "", AnswerQuestionInput{})
}

func (e *Engine) sendMessage(ctx context.Context, threadID string, in SendMessageInput, questionID string, answer AnswerQuestionInput) (Message, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" && questionID == "" && len(in.Attachments) == 0 {
		return Message{}, errors.New("message text is required")
	}

	if pm := e.Plugins(); pm != nil && text != "" && questionID == "" {
		e.mu.RLock()
		thSnap := e.findThreadLocked(threadID)
		hookReq := plugin.HookRequest{
			Stage:    plugin.HookPrePrompt,
			ThreadID: threadID,
			Prompt:   text,
		}
		if thSnap != nil {
			hookReq.RepoID = thSnap.RepoID
			hookReq.RepoName = thSnap.RepoName
			hookReq.WorktreePath = thSnap.WorktreePath
			hookReq.Branch = thSnap.Branch
			hookReq.BaseBranch = thSnap.BaseBranch
			hookReq.Provider = thSnap.Provider
			hookReq.SessionID = thSnap.SessionID
		}
		e.mu.RUnlock()
		dec, err := pm.EvaluateHooks(ctx, hookReq)
		if err == nil && dec != nil {
			if !dec.Allow {
				reason := strings.TrimSpace(dec.BlockReason)
				if reason == "" {
					reason = "blocked by pre_prompt plugin hook"
				}
				return Message{}, errors.New(reason)
			}
			if dec.MutatedPrompt != "" {
				text = dec.MutatedPrompt
				in.Text = text
			}
		}
	}

	root := AttachmentCacheDir()
	if e.prefsPath != "" {
		root = filepath.Join(filepath.Dir(e.prefsPath), "attachments")
	}
	attachments, cleanup, err := StageAttachments(root, in.Attachments)
	if err != nil {
		return Message{}, err
	}
	accepted := false
	defer func() {
		if !accepted {
			cleanup()
		}
	}()

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return Message{}, errors.New("engine is closed")
	}
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Message{}, ErrThreadNotFound
	}
	if e.removingWorktrees[filepath.Clean(th.WorktreePath)] {
		e.mu.Unlock()
		return Message{}, ErrWorktreeBusy
	}
	if strings.HasSuffix(questionID, "-async") && len(th.Messages) > 0 {
		text, err = th.Messages[len(th.Messages)-1].takeAsyncAnswer(questionID, answer)
		if err != nil {
			e.mu.Unlock()
			return Message{}, err
		}
		if answer.Cancel {
			e.mu.Unlock()
			e.bus.Publish("question.resolved", map[string]string{"thread_id": threadID})
			return Message{}, nil
		}
		in.Text = text
	} else if questionID != "" {
		message, ok := textQuestionMessage(th)
		if !ok || e.activeRuns[threadID] != nil || message.Questions[0].ID != questionID {
			e.mu.Unlock()
			return Message{}, ErrQuestionClosed
		}
		question := message.Questions[0]
		if !answer.Validate(question.Items, false) {
			e.mu.Unlock()
			return Message{}, ErrQuestionAnswer
		}
		text = agent.FormatQuestionReply(question.Items, answer.Answers, "Other")
	} else if len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].hasPendingQuestion() {
		e.mu.Unlock()
		return Message{}, ErrQuestionPending
	}

	userMsg := Message{
		ID:              "msg-" + randomHex(4),
		Role:            "user",
		Text:            text,
		AttachedSummary: strings.TrimSpace(in.AttachedSummary),
	}
	for _, attachment := range attachments {
		if attachment.IsImage {
			userMsg.ImageFiles = append(userMsg.ImageFiles, attachment.Path)
		}
	}
	// Keep only staged paths in the queue so accepted uploads survive the request.
	accepted = true
	in.Attachments = nil
	if th.Unread {
		th.Unread = false
		e.persistLocked()
	}
	if e.activeRuns[threadID] != nil {
		in.QuotedFiles = slices.Clone(in.QuotedFiles)
		th.queue = append(th.queue, queuedMessage{message: userMsg, input: in, attachments: attachments})
		e.mu.Unlock()
		e.bus.Publish("thread.queue", map[string]string{"thread_id": threadID})
		return userMsg, nil
	}
	return userMsg, e.startTurnLocked(ctx, th, userMsg, in, attachments)
}

// startTurnLocked reserves the turn before releasing e.mu so concurrent sends queue behind it.
func (e *Engine) startTurnLocked(ctx context.Context, th *Thread, userMsg Message, in SendMessageInput, attachments []StagedAttachment) error {
	threadID := th.ID
	assistantID := "msg-" + randomHex(4)
	assistantMsg := Message{
		ID:          assistantID,
		Role:        "assistant",
		IsStreaming: true,
	}
	// Optional questions stay actionable only on the latest reply.
	if n := len(th.Messages); n > 0 {
		th.Messages[n-1].Questions = nil
	}
	th.Messages = append(th.Messages, userMsg, assistantMsg)
	th.Status = "running"
	th.Snippet = "工作中…"
	th.UpdatedAt = time.Now().UTC()

	promptForAgent := userMsg.Text
	if len(in.QuotedFiles) > 0 {
		promptForAgent = fmt.Sprintf("Referenced files: %s\n\n%s", strings.Join(in.QuotedFiles, ", "), userMsg.Text)
	}

	promptForAgent, images, files := AttachmentPrompt(promptForAgent, attachments)
	provider := NormalizeProvider(th.Provider)
	if raw := strings.TrimSpace(in.PermissionMode); raw != "" {
		th.PermissionMode = agent.NormalizePermissionMode(provider, ParsePermissionMode(raw))
	}
	req := agent.RunRequest{
		Provider:     provider,
		WorktreePath: th.WorktreePath,
		Prompt:       promptForAgent,
		Images:       images,
		Files:        files,
		SessionID:    th.SessionID,
		Model:        th.ModelID,
		Effort:       th.Effort,
		ServiceTier:  th.serviceTier,
		Mode:         agent.NormalizePermissionMode(provider, th.PermissionMode),
		ThreadID:     th.ID,
	}
	if e.hookServer != nil {
		req.HookURL = e.hookServer.ThreadURL(th.ID)
	}
	// Register the turn before Start, which may block or emit events synchronously.
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	run := &activeRun{messageID: assistantID, cancel: cancel, startedAt: th.UpdatedAt}
	e.activeRuns[threadID] = run
	e.bgWG.Add(1)

	e.persistThreadMessagesLocked(th)
	e.persistLocked()
	e.mu.Unlock()

	e.bus.Publish("message.added", map[string]any{
		"thread_id": threadID,
		"message":   userMsg,
	})
	e.bus.Publish("thread.status", map[string]any{
		"thread_id": threadID,
		"status":    "running",
		"snippet":   "工作中…",
	})

	handle, err := e.runner.Start(runCtx, req, func(ev agent.Event) {
		e.applyAgentEvent(threadID, assistantID, ev)
	})
	if err != nil {
		defer e.bgWG.Done()
		defer cancel()
		e.applyAgentEvent(threadID, assistantID, agent.Event{Kind: agent.EventError, Err: err.Error()})
		e.finishTurn(threadID, run)
		return err
	}

	e.mu.Lock()
	stillActive := e.activeRuns[threadID] == run
	if stillActive {
		run.handle = handle
	}
	e.mu.Unlock()
	if !stillActive {
		handle.Cancel()
	}

	go func() {
		defer e.bgWG.Done()
		defer cancel()
		<-handle.Done()
		e.finishTurn(threadID, run)
	}()

	return nil
}

// CancelThread terminates an active background agent run on threadID.
func (e *Engine) CancelThread(threadID string) error {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return ErrThreadNotFound
	}
	run := e.activeRuns[threadID]
	delete(e.activeRuns, threadID)
	th.Status = "ready"
	th.Snippet = "已取消运行"
	th.UpdatedAt = time.Now().UTC()
	if len(th.Messages) > 0 {
		message := &th.Messages[len(th.Messages)-1]
		message.IsStreaming = false
		message.Questions = nil
	}
	e.persistThreadMessagesLocked(th)
	e.persistLocked()
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	stopped := cloneThread(th, false)
	e.mu.Unlock()

	run.stop()
	e.bus.Publish("thread.status", map[string]any{
		"thread_id": threadID,
		"status":    "ready",
		"snippet":   "已取消运行",
	})
	if notifier != nil {
		notifier.OnThreadStatusChanged(stopped, runCount, pendCount)
	}
	return nil
}

// UpdateThread updates a thread's active model and thinking effort.
func (e *Engine) UpdateThread(ctx context.Context, threadID string, in UpdateThreadInput) (Thread, error) {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return Thread{}, ErrThreadNotFound
	}
	if in.Unread != nil {
		th.Unread = *in.Unread
		e.persistLocked()
		updated := cloneThread(th, false)
		e.mu.Unlock()
		e.bus.Publish("thread.updated", map[string]string{"thread_id": threadID})
		return updated, nil
	}
	if th.ModelID != strings.TrimSpace(in.ModelID) {
		th.serviceTier = ""
	}
	th.ModelID = strings.TrimSpace(in.ModelID)
	if lbl := strings.TrimSpace(in.ModelLabel); lbl != "" {
		th.Model = lbl
	} else if th.ModelID != "" {
		th.Model = th.ModelID
	}
	th.Effort = strings.TrimSpace(in.Effort)
	th.UpdatedAt = time.Now().UTC()
	e.persistLocked()
	updated := cloneThread(th, true)
	e.mu.Unlock()

	e.bus.Publish("thread.updated", map[string]any{"thread_id": threadID})
	return updated, nil
}

// DeleteThread deletes threadID from the workspace and removes its persisted
// transcript file (and optionally its isolated Git worktree when removeWorktree is true).
func (e *Engine) DeleteThread(ctx context.Context, threadID string, removeWorktree, discardIgnored bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return ErrThreadNotFound
	}
	path := filepath.Clean(th.WorktreePath)
	if e.removingWorktrees[path] {
		e.mu.Unlock()
		return ErrWorktreeBusy
	}
	removeIDs := map[string]bool{threadID: true}
	if removeWorktree && (th.Workspace == "" || th.Workspace == "worktree") {
		var repoPath string
		base := th.BaseBranch
		for _, r := range e.repos {
			if r.ID == th.RepoID {
				repoPath = r.Path
				base = firstNonEmptyStr(base, r.BaseBranch)
				break
			}
		}
		if repoPath == "" || th.WorktreePath == "" {
			e.mu.Unlock()
			return ErrInvalidFilePath
		}
		for _, other := range e.threads {
			if other.RepoID == th.RepoID && filepath.Clean(other.WorktreePath) == path && (other.Workspace == "" || other.Workspace == "worktree") {
				if e.activeRuns[other.ID] != nil {
					e.mu.Unlock()
					return ErrWorktreeBusy
				}
				removeIDs[other.ID] = true
			}
		}
		if e.removingWorktrees == nil {
			e.removingWorktrees = make(map[string]bool)
		}
		e.removingWorktrees[path] = true
		e.mu.Unlock()
		// A disconnected client must not interrupt Git between removing the
		// checkout and the engine reconciling its saved sessions.
		remove := git.RemoveWorktree
		if discardIgnored {
			remove = git.RemoveWorktreeIncludingIgnored
		}
		_, err := remove(context.WithoutCancel(ctx), repoPath, path, base)
		e.mu.Lock()
		delete(e.removingWorktrees, path)
		if err != nil {
			e.mu.Unlock()
			return err
		}
		e.firePluginHookWithManager(e.plugins, plugin.HookRequest{
			Stage:        plugin.HookOnWorktreeRemove,
			ThreadID:     threadID,
			WorktreePath: path,
			BaseBranch:   base,
		})
	}
	run := e.activeRuns[threadID]
	delete(e.activeRuns, threadID)
	e.threads = slices.DeleteFunc(e.threads, func(t *Thread) bool { return removeIDs[t.ID] })
	prefsPath := e.prefsPath
	e.persistLocked()
	e.mu.Unlock()

	run.stop()
	if prefsPath != "" {
		for id := range removeIDs {
			_ = os.Remove(filepath.Join(filepath.Dir(prefsPath), "threads", id+".json"))
		}
	}
	e.bus.Publish("workspace.updated", map[string]any{"deleted_thread_id": threadID})
	return nil
}

// ConvertAgentModels maps internal/agent.ModelChoice entries to mobile-friendly ModelOption DTOs.
func ConvertAgentModels(choices []agent.ModelChoice) []ModelOption {
	out := make([]ModelOption, 0, len(choices))
	for _, ch := range choices {
		var efforts []string
		for _, ef := range ch.Efforts {
			if ef.Level != "" {
				efforts = append(efforts, ef.Level)
			}
		}
		out = append(out, ModelOption{
			ID:            ch.ID,
			Label:         ch.Label,
			DefaultEffort: ch.DefaultEffort,
			Efforts:       efforts,
		})
	}
	return out
}

// ResolveApproval answers an open PreToolUse hook or interactive runner approval gate.
func (e *Engine) ResolveApproval(approvalID, decision string) (Approval, error) {
	norm := normalizeDecision(decision)
	agentDec := agent.ApprovalAllowOnce
	approvedBool := true
	switch norm {
	case "always_allowed":
		agentDec = agent.ApprovalAllowAlways
	case "denied":
		agentDec = agent.ApprovalDeny
		approvedBool = false
	}

	e.mu.Lock()
	var target *Approval
	for _, a := range e.approvals {
		if a.ID == approvalID {
			target = a
			break
		}
	}
	if target == nil {
		e.mu.Unlock()
		return Approval{}, ErrApprovalNotFound
	}
	target.Decision = norm
	threadID := target.ThreadID
	var handle *agent.RunHandle
	if run := e.activeRuns[threadID]; run != nil {
		handle = run.handle
	}
	hs := e.hookServer
	resolved := *target

	if th := e.findThreadLocked(threadID); th != nil {
		if approvedBool {
			th.Status = "running"
			th.Snippet = "已允许执行，Agent 继续运行中…"
		} else {
			th.Status = "ready"
			th.Snippet = "命令已拒绝，等待进一步指示"
		}
		th.UpdatedAt = time.Now().UTC()
	}
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	thSnap := e.findThreadSnapshotLocked(threadID)
	e.mu.Unlock()

	// Deliver decision to interactive runner first, then loopback hook server.
	if handle == nil || !handle.ResolveApproval(approvalID, agentDec) {
		if hs != nil {
			hs.ResolveApproval(approvalID, approvedBool)
		}
	}

	e.bus.Publish("approval.resolved", resolved)
	if thSnap != nil {
		e.bus.Publish("thread.status", map[string]any{
			"thread_id": thSnap.ID,
			"status":    thSnap.Status,
			"snippet":   thSnap.Snippet,
		})
		if notifier != nil {
			notifier.OnThreadStatusChanged(*thSnap, runCount, pendCount)
		}
	}
	return resolved, nil
}

// ThreadFileDiff computes live Git changes for threadID and returns the single
// structured DiffFile matching relPath (rejecting path traversal attempts).
func (e *Engine) ThreadFileDiff(ctx context.Context, threadID, relPath string) (DiffFile, error) {
	cleaned := filepath.ToSlash(filepath.Clean(strings.TrimSpace(relPath)))
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "..") || strings.HasPrefix(cleaned, "/") {
		return DiffFile{}, ErrInvalidFilePath
	}
	diffs, err := e.RefreshThreadDiffs(ctx, threadID)
	if err != nil {
		return DiffFile{}, err
	}
	for _, d := range diffs {
		if filepath.ToSlash(filepath.Clean(d.Path)) == cleaned {
			return d, nil
		}
	}
	return DiffFile{}, fmt.Errorf("file %q not found in thread diffs", cleaned)
}

// RefreshThreadDiffs inspects live git status/diff in threadID's worktree.
func (e *Engine) RefreshThreadDiffs(ctx context.Context, threadID string) ([]DiffFile, error) {
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return nil, ErrThreadNotFound
	}
	wtPath := th.WorktreePath
	baseBranch := th.BaseBranch
	var nonGit bool
	var subRepos []string
	for i := range e.repos {
		if e.repos[i].ID == th.RepoID {
			nonGit = e.repos[i].NonGit
			subRepos = slices.Clone(e.repos[i].SubRepos)
			break
		}
	}
	e.mu.RUnlock()

	if strings.TrimSpace(wtPath) == "" {
		return nil, nil
	}
	if nonGit && len(subRepos) == 0 {
		return nil, nil
	}

	var (
		changes []git.FileChange
		err     error
	)
	if nonGit {
		changes, err = git.MultiRepoStatusAndDiffs(ctx, wtPath, subRepos)
	} else {
		changes, err = git.StatusAndDiffs(ctx, wtPath, baseBranch)
	}
	if err != nil {
		return nil, err
	}

	diffs := make([]DiffFile, 0, len(changes))
	totalAdd, totalDel := 0, 0
	for i, ch := range changes {
		df := BuildDiffFile(fmt.Sprintf("diff-%d", i+1), ch)
		totalAdd += df.Added
		totalDel += df.Deleted
		diffs = append(diffs, df)
	}

	e.mu.Lock()
	if th := e.findThreadLocked(threadID); th != nil {
		th.Diffs = diffs
		th.Added = totalAdd
		th.Deleted = totalDel
	}
	e.mu.Unlock()

	e.bus.Publish("diff.updated", map[string]any{
		"thread_id": threadID,
		"added":     totalAdd,
		"deleted":   totalDel,
		"files":     len(diffs),
	})
	return diffs, nil
}

// CommitAndPush stages, commits, and pushes changes inside threadID's worktree.
func (e *Engine) CommitAndPush(ctx context.Context, threadID, message string) (string, error) {
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return "", ErrThreadNotFound
	}
	wtPath, branch := th.WorktreePath, th.Branch
	repoID, repoName, baseBranch, provider := th.RepoID, th.RepoName, th.BaseBranch, th.Provider
	e.mu.RUnlock()

	if pm := e.Plugins(); pm != nil {
		dec, err := pm.EvaluateHooks(ctx, plugin.HookRequest{
			Stage:        plugin.HookPreCommit,
			ThreadID:     threadID,
			RepoID:       repoID,
			RepoName:     repoName,
			WorktreePath: wtPath,
			Branch:       branch,
			BaseBranch:   baseBranch,
			Provider:     provider,
			Prompt:       message,
		})
		if err == nil && dec != nil && !dec.Allow {
			reason := strings.TrimSpace(dec.BlockReason)
			if reason == "" {
				reason = "commit blocked by pre_commit plugin hook"
			}
			return "", errors.New(reason)
		}
	}

	out, err := git.CommitAndPush(ctx, wtPath, branch, message)
	if err != nil {
		return "", err
	}
	_, _ = e.RefreshThreadDiffs(ctx, threadID)
	return out, nil
}

// CreatePR creates a GitHub pull request from threadID's branch into BaseBranch.
func (e *Engine) CreatePR(ctx context.Context, threadID, title, body string) (PRResult, error) {
	e.mu.RLock()
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.RUnlock()
		return PRResult{}, ErrThreadNotFound
	}
	wtPath, baseBranch := th.WorktreePath, th.BaseBranch
	repoID, repoName, branch, provider := th.RepoID, th.RepoName, th.Branch, th.Provider
	fn := e.createPRFunc
	e.mu.RUnlock()

	if pm := e.Plugins(); pm != nil {
		dec, err := pm.EvaluateHooks(ctx, plugin.HookRequest{
			Stage:        plugin.HookPreCreatePR,
			ThreadID:     threadID,
			RepoID:       repoID,
			RepoName:     repoName,
			WorktreePath: wtPath,
			Branch:       branch,
			BaseBranch:   baseBranch,
			Provider:     provider,
			Prompt:       title,
			Meta:         map[string]any{"body": body},
		})
		if err == nil && dec != nil && !dec.Allow {
			reason := strings.TrimSpace(dec.BlockReason)
			if reason == "" {
				reason = "pull request blocked by pre_create_pr plugin hook"
			}
			return PRResult{}, errors.New(reason)
		}
	}

	res, err := fn(ctx, wtPath, baseBranch, title, body)
	if err != nil {
		return PRResult{}, err
	}

	e.mu.Lock()
	if th := e.findThreadLocked(threadID); th != nil {
		th.PRNumber = res.Number
		th.PRURL = res.URL
		th.Status = "ready"
		th.Snippet = fmt.Sprintf("PR %s 已创建", res.Number)
		th.UpdatedAt = time.Now().UTC()
		e.persistLocked()
	}
	e.mu.Unlock()

	e.bus.Publish("thread.pr_created", map[string]any{
		"thread_id": threadID,
		"number":    res.Number,
		"url":       res.URL,
	})
	return res, nil
}

// =========================================================================
// Internal Event & Hook Wiring
// =========================================================================

func (e *Engine) handleHookEvent(ev agent.HookEvent) {
	switch ev.EventName {
	case "PreToolUse":
		if pm := e.Plugins(); pm != nil {
			e.mu.RLock()
			thSnap := e.findThreadLocked(ev.ThreadID)
			hookReq := plugin.HookRequest{
				Stage:       plugin.HookPreToolUse,
				ThreadID:    ev.ThreadID,
				SessionID:   ev.SessionID,
				ToolName:    ev.ToolName,
				ToolCommand: ev.Command,
			}
			if thSnap != nil {
				hookReq.RepoID = thSnap.RepoID
				hookReq.RepoName = thSnap.RepoName
				hookReq.WorktreePath = thSnap.WorktreePath
				hookReq.Branch = thSnap.Branch
				hookReq.Provider = thSnap.Provider
			}
			e.mu.RUnlock()
			dec, err := pm.EvaluateHooks(e.closeCtx, hookReq)
			if err == nil && dec != nil && !dec.Allow {
				if e.hookServer != nil && ev.ApprovalID != "" {
					e.hookServer.ResolveApproval(ev.ApprovalID, false)
				}
				e.bus.Publish("hook.blocked", map[string]any{
					"thread_id":    ev.ThreadID,
					"tool_name":    ev.ToolName,
					"command":      ev.Command,
					"block_code":   dec.BlockCode,
					"block_reason": dec.BlockReason,
				})
				return
			}
		}
		e.registerApproval(ev.ThreadID, "", ev.ApprovalID, ev.ToolName, ev.Command)
	case "Stop":
		e.mu.Lock()
		if th := e.findThreadLocked(ev.ThreadID); th != nil {
			th.Status = "ready"
			if ev.Message != "" {
				th.Snippet = ev.Message
			}
			th.UpdatedAt = time.Now().UTC()
		}
		runCount, pendCount := e.countsLocked()
		notifier := e.notifier
		thSnap := e.findThreadSnapshotLocked(ev.ThreadID)
		e.mu.Unlock()
		if thSnap != nil {
			e.bus.Publish("thread.status", map[string]any{
				"thread_id": thSnap.ID,
				"status":    thSnap.Status,
				"snippet":   thSnap.Snippet,
			})
			if notifier != nil {
				notifier.OnThreadStatusChanged(*thSnap, runCount, pendCount)
			}
		}
	}
}

func (e *Engine) registerApproval(threadID, assistantID, approvalID, toolName, command string) {
	if approvalID == "" {
		approvalID = "appr-" + randomHex(4)
	}
	if toolName == "" {
		toolName = "PreToolUse"
	}

	e.mu.Lock()
	if run := e.activeRuns[threadID]; assistantID != "" && (run == nil || run.messageID != assistantID) {
		e.mu.Unlock()
		return
	}
	th := e.findThreadLocked(threadID)
	repoName, branch, relPath, provider := "mycode", "main", ".", "claude"
	if th != nil {
		repoName = th.RepoName
		branch = th.Branch
		provider = th.Provider
		if th.WorktreePath != "" {
			relPath = filepath.Base(th.WorktreePath)
		}
		th.Status = "waiting"
		th.Unread = true
		th.Snippet = "等待批准 " + truncate(command, 36)
		th.UpdatedAt = time.Now().UTC()
		e.persistLocked()
	}

	ap := &Approval{
		ID:                   approvalID,
		ThreadID:             threadID,
		RepoName:             repoName,
		Branch:               branch,
		WorktreeRelativePath: relPath,
		Provider:             provider,
		ToolName:             toolName,
		Command:              command,
		CreatedAt:            time.Now().UTC(),
	}
	e.approvals = append([]*Approval{ap}, e.approvals...)
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	apCopy := *ap
	e.mu.Unlock()

	e.bus.Publish("approval.requested", apCopy)
	if notifier != nil {
		notifier.OnApprovalRequested(apCopy, runCount, pendCount)
	}
}

func (e *Engine) applyAgentEvent(threadID, assistantID string, ev agent.Event) {
	if ev.Kind == agent.EventApproval {
		cmd := ev.ToolCommand
		if cmd == "" {
			cmd = ev.ApprovalHeadline
		}
		e.registerApproval(threadID, assistantID, ev.ApprovalID, ev.ToolLabel, cmd)
		return
	}

	e.mu.Lock()
	run := e.activeRuns[threadID]
	if run == nil || run.messageID != assistantID {
		e.mu.Unlock()
		return
	}
	th := e.findThreadLocked(threadID)
	msg := &th.Messages[len(th.Messages)-1]

	var pubKind string
	var pubPayload any

	switch ev.Kind {
	case agent.EventSession:
		if ev.SessionID != "" && th.SessionID != ev.SessionID {
			th.SessionID = ev.SessionID
			e.persistLocked()
		}
	case agent.EventSessionInfo:
		if title := ev.TitleForSession(th.SessionID); title != "" && title != th.Title {
			th.Title = title
			e.persistLocked()
			if th.customTitle == "" {
				pubKind = "thread.updated"
				pubPayload = map[string]string{"thread_id": threadID}
			}
		}
	case agent.EventThinking:
		if txt := strings.TrimSpace(ev.Text); txt != "" || ev.ReplaceBlock {
			run.applyReasoning(msg, ev)
			pubKind = "message.thinking"
			pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "text": txt}
		}
	case agent.EventText:
		run.applyText(msg, ev)
		th.Snippet = truncate(strings.TrimSpace(msg.Text), 64)
		pubKind = "message.delta"
		pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "delta": ev.Text}
	case agent.EventQuestions:
		e.applyQuestionLocked(th, msg, ev)
		if len(ev.Questions) > 0 {
			th.Unread = true
			e.persistLocked()
		}
		pubKind = "question.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case agent.EventPlan:
		steps := make([]PlanStep, 0, len(ev.PlanSteps))
		for i, st := range ev.PlanSteps {
			steps = append(steps, PlanStep{
				ID:     fmt.Sprintf("step-%d", i+1),
				Title:  st.Title,
				Status: st.Status,
			})
		}
		msg.PlanSteps = steps
		pubKind = "message.plan"
		pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "plan_steps": steps}
	case agent.EventToolStart, agent.EventToolUpdate, agent.EventToolEnd:
		if tool, ok := run.applyTool(msg, ev); ok {
			switch ev.Kind {
			case agent.EventToolStart:
				th.Snippet = "执行 " + truncate(tool.Label, 48)
				pubKind = "tool.started"
			case agent.EventToolUpdate:
				pubKind = "tool.updated"
			case agent.EventToolEnd:
				pubKind = "tool.finished"
				e.firePluginHookWithManager(e.plugins, plugin.HookRequest{
					Stage:        plugin.HookPostToolUse,
					RepoID:       th.RepoID,
					RepoName:     th.RepoName,
					ThreadID:     threadID,
					SessionID:    th.SessionID,
					WorktreePath: th.WorktreePath,
					Branch:       th.Branch,
					Provider:     th.Provider,
					ToolName:     tool.Label,
					ToolCommand:  ev.ToolCommand,
					ToolOutput:   ev.ToolDetail,
				})
			}
			pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "tool": tool}
		}
	case agent.EventToolDiscard:
		msg.Tools = slices.DeleteFunc(msg.Tools, func(tool ToolCall) bool { return tool.ID == ev.ToolID })
		pubKind = "thread.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case agent.EventStatus:
		label := strings.TrimSpace(ev.Text)
		if ev.StatusKey != "" {
			label = i18n.Tf(e.prefs.Locale, ev.StatusKey, ev.StatusArgs)
		}
		if label != "" {
			run.appendActivity(msg, ToolCall{ID: "status-" + randomHex(6), Kind: "status", Label: label, Output: ev.ToolDetail})
			pubKind = "thread.updated"
			pubPayload = map[string]string{"thread_id": threadID}
		}
	case agent.EventDone:
		run.outcome = ev.Outcome
	case agent.EventError:
		msg.IsStreaming = false
		msg.Questions = nil
		if ev.Err != "" {
			if msg.Text != "" {
				msg.Text += "\n\n"
			}
			msg.Text += "Error: " + ev.Err
		}
		th.Status = "ready"
		th.Snippet = "执行失败: " + truncate(ev.Err, 48)
		pubKind = "thread.error"
		pubPayload = map[string]any{"thread_id": threadID, "error": ev.Err}
	}
	th.UpdatedAt = time.Now().UTC()
	e.mu.Unlock()

	if pubKind != "" {
		e.bus.Publish(pubKind, pubPayload)
	}
}

func (e *Engine) finishTurn(threadID string, run *activeRun) {
	e.mu.Lock()
	if e.activeRuns[threadID] != run {
		e.mu.Unlock()
		// A stopped run may have made edits before its process exited.
		_, _ = e.RefreshThreadDiffs(e.closeCtx, threadID)
		return
	}
	delete(e.activeRuns, threadID)
	th := e.findThreadLocked(threadID)
	// A failed or explicitly cancelled turn leaves its follow-ups paused.
	advance := !e.closed && len(th.queue) > 0 && run.outcome == "" && th.Status == "running" && !e.hasPendingApprovalLocked(threadID)
	message := &th.Messages[len(th.Messages)-1]
	if th.Status == "running" || len(message.Questions) > 0 && th.Status == "waiting" && !e.hasPendingApprovalLocked(threadID) {
		th.Status = "ready"
	}
	message.IsStreaming = false
	message.Questions = slices.DeleteFunc(slices.Clone(message.Questions), func(q Questionnaire) bool { return !q.Async || run.outcome != "" || advance })
	th.UpdatedAt = time.Now().UTC()
	if advance {
		next := th.queue[0]
		th.queue = slices.Delete(th.queue, 0, 1)
		_ = e.startTurnLocked(e.closeCtx, th, next.message, next.input, next.attachments)
		return
	}
	if run.outcome != agent.TurnCancelled {
		th.Unread = true
	}
	e.persistThreadMessagesLocked(th)
	e.persistLocked()
	thSnap := cloneThread(th, false)
	runCount, pendCount := e.countsLocked()
	notifier := e.notifier
	e.mu.Unlock()

	// Refresh git diffs asynchronously after turn finishes.
	_, _ = e.RefreshThreadDiffs(e.closeCtx, threadID)

	e.bus.Publish("thread.finished", map[string]any{
		"thread_id": thSnap.ID,
		"status":    thSnap.Status,
		"snippet":   thSnap.Snippet,
	})
	e.firePluginHookAsync(plugin.HookRequest{
		Stage:        plugin.HookOnTurnCompleted,
		RepoID:       thSnap.RepoID,
		RepoName:     thSnap.RepoName,
		ThreadID:     thSnap.ID,
		SessionID:    thSnap.SessionID,
		WorktreePath: thSnap.WorktreePath,
		Branch:       thSnap.Branch,
		Provider:     thSnap.Provider,
		Meta:         map[string]any{"status": thSnap.Status},
	})
	if notifier != nil {
		notifier.OnThreadStatusChanged(thSnap, runCount, pendCount)
	}
}

// =========================================================================
// Preferences Hydration & Atomic Persistence (shared with Desktop MyCode)
// =========================================================================

func (e *Engine) hydrateFromPreferences(p config.Preferences) {
	for _, r := range p.Repos {
		e.repos = append(e.repos, Repo{
			ID:         r.ID,
			Name:       r.Name,
			Path:       r.Path,
			BaseBranch: r.BaseBranch,
			NonGit:     r.NonGit,
			SubRepos:   slices.Clone(r.SubRepos),
		})
	}
	for _, st := range p.Threads {
		repoName := st.RepoID
		for _, r := range e.repos {
			if r.ID == st.RepoID {
				repoName = r.Name
				break
			}
		}
		if repoName == "" {
			if st.Workspace == "quick" {
				repoName = "快速对话"
			} else if st.WorktreePath != "" {
				repoName = filepath.Base(st.WorktreePath)
			}
		}

		msgs := make([]Message, 0, len(st.Messages))
		var savedAdd, savedDel int
		var prNumber, prURL string
		for _, sm := range st.Messages {
			role := "assistant"
			if sm.IsUser {
				role = "user"
			}
			var plan []PlanStep
			for i, ps := range sm.Plan {
				plan = append(plan, PlanStep{ID: fmt.Sprintf("step-%d", i+1), Title: ps.Title, Status: ps.Status})
			}
			var tools []ToolCall
			for _, tl := range sm.Tools {
				lbl := firstNonEmptyStr(tl.Label, tl.Summary, tl.Target, tl.Command, tl.Kind)
				tools = append(tools, ToolCall{
					ID:           tl.ID,
					parentID:     tl.ParentID,
					Kind:         tl.Kind,
					Label:        lbl,
					DurationText: tl.Meta,
					Failed:       tl.Failed,
					Output:       tl.Detail,
					TextOffset:   tl.TextOffset,
					Action:       agent.ToolAction(tl.Action),
				})
			}
			var changedFiles []DiffFile
			if len(sm.ChangedFiles) > 0 {
				savedAdd, savedDel = 0, 0
				for _, cf := range sm.ChangedFiles {
					changedFiles = append(changedFiles, DiffFile{
						ID: cf.Path, Name: cf.Name, Path: cf.Path, ChangeKind: cf.ChangeKind,
						Added: cf.Added, Deleted: cf.Deleted,
					})
					savedAdd += cf.Added
					savedDel += cf.Deleted
				}
			}
			if sm.CreatedPR != nil && sm.CreatedPR.Number != "" {
				prNumber = sm.CreatedPR.Number
				prURL = sm.CreatedPR.URL
			}
			msgs = append(msgs, Message{
				ID:                sm.ID,
				Role:              role,
				Text:              sm.Text,
				ChangedFiles:      changedFiles,
				savedQuestions:    sm.Questions,
				ReasoningDuration: sm.ReasoningDuration,
				ReasoningSteps:    slices.Clone(sm.ReasoningSteps),
				PlanSteps:         plan,
				Tools:             tools,
				timelineRecorded:  sm.TimelineRecorded,
			})
		}

		snippet := cleanSnippet(msgs)
		updatedAt := time.Now().UTC()
		if fp := config.ThreadFilePath(e.prefsPath, st.ID); fp != "" {
			if info, statErr := os.Stat(fp); statErr == nil {
				updatedAt = info.ModTime().UTC()
			}
		}
		modelName := firstNonEmptyStr(st.ModelLabel, st.ModelID)
		branchName := st.Branch
		if branchName == "" {
			if st.Workspace == "quick" {
				branchName = "quick"
			} else {
				branchName = firstNonEmptyStr(st.BaseBranch, "main")
			}
		}

		e.threads = append(e.threads, &Thread{
			ID:             st.ID,
			RepoID:         st.RepoID,
			RepoName:       repoName,
			Title:          st.Title,
			customTitle:    st.CustomTitle,
			Snippet:        snippet,
			Branch:         branchName,
			BaseBranch:     firstNonEmptyStr(st.BaseBranch, "main"),
			WorktreePath:   st.WorktreePath,
			Workspace:      st.Workspace,
			Provider:       st.Provider,
			Model:          modelName,
			ModelID:        st.ModelID,
			Effort:         st.Effort,
			serviceTier:    st.ServiceTier,
			PermissionMode: savedThreadMode(st),
			SessionID:      st.SessionID,
			Unread:         st.Unread,
			Status:         "ready",
			UpdatedAt:      updatedAt,
			Added:          savedAdd,
			Deleted:        savedDel,
			PRNumber:       prNumber,
			PRURL:          prURL,
			Messages:       msgs,
			reviewNotes:    st.ReviewNotes,
		})
	}
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func cleanSnippet(msgs []Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		txt := strings.TrimSpace(msgs[i].Text)
		if txt == "" {
			if len(msgs[i].Tools) > 0 {
				return truncate(msgs[i].Tools[len(msgs[i].Tools)-1].Label, 64)
			}
			continue
		}
		txt = strings.ReplaceAll(txt, "\r\n", " ")
		txt = strings.ReplaceAll(txt, "\n", " ")
		txt = strings.TrimLeft(txt, "#*>- ")
		fields := strings.Fields(txt)
		if len(fields) > 0 {
			return truncate(strings.Join(fields, " "), 64)
		}
	}
	return "已完成"
}

func (e *Engine) persistLocked() {
	if e.closed || e.prefsPath == "" {
		return
	}
	e.prefs.Repos = make([]config.SavedRepo, 0, len(e.repos))
	for _, r := range e.repos {
		e.prefs.Repos = append(e.prefs.Repos, config.SavedRepo{
			ID:         r.ID,
			Name:       r.Name,
			Path:       r.Path,
			BaseBranch: r.BaseBranch,
			NonGit:     r.NonGit,
			SubRepos:   slices.Clone(r.SubRepos),
		})
	}
	e.prefs.Threads = make([]config.SavedThread, 0, len(e.threads))
	for _, t := range e.threads {
		e.prefs.Threads = append(e.prefs.Threads, config.SavedThread{
			ID:           t.ID,
			RepoID:       t.RepoID,
			Title:        t.Title,
			CustomTitle:  t.customTitle,
			Branch:       t.Branch,
			BaseBranch:   t.BaseBranch,
			WorktreePath: t.WorktreePath,
			Workspace:    t.Workspace,
			Provider:     t.Provider,
			ModelID:      t.ModelID,
			Effort:       t.Effort,
			ServiceTier:  t.serviceTier,
			ModeKey:      string(t.PermissionMode),
			ModelLabel:   t.Model,
			SessionID:    t.SessionID,
			Unread:       t.Unread,
			ReviewNotes:  t.reviewNotes,
		})
	}
	_ = config.SaveIndex(e.prefsPath, e.prefs)
}

func (e *Engine) persistThreadMessagesLocked(th *Thread) {
	if e.prefsPath == "" || th == nil {
		return
	}
	saved := make([]config.SavedMessage, 0, len(th.Messages))
	for _, m := range th.Messages {
		var plan []config.SavedPlanStep
		for _, ps := range m.PlanSteps {
			plan = append(plan, config.SavedPlanStep{Title: ps.Title, Status: ps.Status})
		}
		var tools []config.SavedToolItem
		for _, tl := range m.Tools {
			tools = append(tools, config.SavedToolItem{
				ID:         tl.ID,
				ParentID:   tl.parentID,
				Kind:       tl.Kind,
				Label:      tl.Label,
				Meta:       tl.DurationText,
				Detail:     tl.Output,
				Failed:     tl.Failed,
				TextOffset: tl.TextOffset,
				Action:     string(tl.Action),
			})
		}
		// Headless hosts can load and rewrite transcripts created by the desktop.
		var changedFiles []config.SavedChangedFile
		for _, file := range m.ChangedFiles {
			changedFiles = append(changedFiles, config.SavedChangedFile{
				Name: file.Name, Path: file.Path, ChangeKind: file.ChangeKind,
				Added: file.Added, Deleted: file.Deleted,
			})
		}
		saved = append(saved, config.SavedMessage{
			ID:                m.ID,
			IsUser:            m.Role == "user",
			Text:              m.Text,
			ChangedFiles:      changedFiles,
			Questions:         m.savedQuestions,
			ReasoningDuration: m.ReasoningDuration,
			ReasoningSteps:    slices.Clone(m.ReasoningSteps),
			Plan:              plan,
			Tools:             tools,
			TimelineRecorded:  m.timelineRecorded,
		})
	}
	_ = config.SaveThreadMessages(e.prefsPath, th.ID, saved)
}

func (e *Engine) findThreadLocked(id string) *Thread {
	for _, t := range e.threads {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (e *Engine) findThreadSnapshotLocked(id string) *Thread {
	if t := e.findThreadLocked(id); t != nil {
		c := cloneThread(t, false)
		return &c
	}
	return nil
}

func (e *Engine) countsLocked() (running int, pending int) {
	for _, t := range e.threads {
		if t.Status == "running" || t.Status == "waiting" {
			running++
		}
	}
	for _, a := range e.approvals {
		if a.Decision == "" {
			pending++
		}
	}
	return running, pending
}

func cloneThread(t *Thread, includeFull bool) Thread {
	cp := *t
	if t.customTitle != "" {
		cp.Title = t.customTitle
	}
	cp.queue = nil
	// An empty array lets clients clear cached queues and distinguish older hosts.
	cp.QueuedMessages = make([]Message, 0, len(t.queue))
	for _, queued := range t.queue {
		cp.QueuedMessages = append(cp.QueuedMessages, queued.message)
	}
	if includeFull {
		cp.Messages = slices.Clone(t.Messages)
		for i := range cp.Messages {
			presentMessage(&cp.Messages[i])
		}
		cp.Diffs = slices.Clone(t.Diffs)
	} else {
		cp.Messages = nil
		// Keep lightweight file metadata without full line arrays in global snapshots.
		if len(t.Diffs) > 0 {
			cp.Diffs = make([]DiffFile, len(t.Diffs))
			for i, d := range t.Diffs {
				d.Lines = nil
				cp.Diffs[i] = d
			}
		}
	}
	return cp
}

// CreatePRViaGH creates a GitHub pull request using the local `gh` CLI.
func CreatePRViaGH(ctx context.Context, worktreePath, baseBranch, title, body string) (PRResult, error) {
	args := []string{"pr", "create", "--base", baseBranch, "--title", title}
	if strings.TrimSpace(body) != "" {
		args = append(args, "--body", body)
	} else {
		args = append(args, "--fill")
	}
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = worktreePath
	out, err := cmd.CombinedOutput()
	if err != nil {
		return PRResult{}, fmt.Errorf("gh pr create failed: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	urlStr := strings.TrimSpace(string(out))
	num := "#1"
	if idx := strings.LastIndex(urlStr, "/pull/"); idx >= 0 {
		num = "#" + strings.TrimSpace(urlStr[idx+len("/pull/"):])
	}
	return PRResult{Number: num, URL: urlStr}, nil
}

func NormalizeProvider(raw string) agent.Provider {
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch norm {
	case "", "claude":
		return agent.ProviderClaude
	case "codex":
		return agent.ProviderCodex
	case "antigravity", "agy":
		return agent.ProviderAntigravity
	case "opencode":
		return agent.ProviderOpenCode
	case "hermes":
		return agent.ProviderHermes
	case "zcode":
		return agent.ProviderZCode
	case "pi":
		return agent.ProviderPi
	case "grok":
		return agent.ProviderGrok
	case "mimocode", "mimo":
		return agent.ProviderMiMoCode
	case "kimi", "kimi-code", "kimicode":
		return agent.ProviderKimi
	case "dsh", "deepseek", "deepseek-harness":
		return agent.ProviderDSH
	case "droid", "factory", "factory-droid", "factorydroid":
		return agent.ProviderDroid
	case "ohmypi", "oh-my-pi", "oh my pi", "omp":
		return agent.ProviderOhMyPi
	case "codebuddy", "codebuddy-code", "cbc":
		return agent.ProviderCodeBuddy
	case "cursor", "cursor-agent", "cursor agent":
		return agent.ProviderCursor
	case "copilot", "github copilot", "github copilot cli", "github-copilot":
		return agent.ProviderCopilot
	case "qwen", "qwen code", "qwen-code", "qwencode":
		return agent.ProviderQwen
	case "kiro", "kiro-cli", "kiro cli":
		return agent.ProviderKiro
	case "cline":
		return agent.ProviderCline
	default:
		return agent.Provider(norm)
	}
}

func ParsePermissionMode(raw string) agent.PermissionMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto_edit", "autoedit", "auto":
		return agent.ModeAuto
	case "plan_only", "plan":
		return agent.ModePlan
	case "ask":
		return agent.ModeAsk
	default:
		return agent.PermissionMode(strings.TrimSpace(raw))
	}
}

func savedThreadMode(thread config.SavedThread) agent.PermissionMode {
	provider := NormalizeProvider(thread.Provider)
	if thread.ModeKey != "" {
		return agent.NormalizePermissionMode(provider, agent.PermissionMode(thread.ModeKey))
	}
	return agent.PermissionModeFromLegacyInt(provider, thread.Mode)
}

func normalizeDecision(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "always", "always_allowed", "alwaysallowed":
		return "always_allowed"
	case "deny", "denied":
		return "denied"
	default:
		return "approved"
	}
}

var slugCleanRe = regexp.MustCompile(`[^a-z0-9]+`)

func shortSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = slugCleanRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 24 {
		s = strings.Trim(s[:24], "-")
	}
	return s
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func truncate(s string, maxRunes int) string {
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return string(rs[:maxRunes]) + "…"
}

func expandHomeDir(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

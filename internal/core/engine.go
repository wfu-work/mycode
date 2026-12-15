package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
	"mycode/internal/storage"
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

// Options configures a headless or embedded MyCode Engine instance.
type Options struct {
	PrefsPath            string
	HostName             string
	TailscaleHost        string
	Version              string
	HookPort             string
	Runner               agent.Runner
	Registry             *agent.ProviderRegistry
	Notifier             Notifier
	PluginManager        *pluginhost.Manager
	CreatePRFunc         func(ctx context.Context, worktreePath, baseBranch, title, body string) (PRResult, error)
	DisableAutoLoad      bool // Embedded mode: skip reading PrefsPath and startup diff scans.
	DisableHookServer    bool // Embedded mode: do not bind a loopback HookServer in NewEngine.
	DisablePersist       bool // Embedded mode: host owns preferences.json writes.
	DisableRegistryWatch bool // Embedded mode: defer subscribing to ProviderRegistry until WatchRegistry is called.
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
	mu                 sync.RWMutex
	prefsPath          string
	workspaceWriter    *storage.Writer
	pendingTranscripts storage.Transcripts
	persistErr         error
	prefs              config.Preferences
	host               HostInfo
	repos              []Repo
	threads            []*Thread
	approvals          []*Approval
	activeRuns         map[string]*activeRun
	removingWorktrees  map[string]bool
	runner             agent.Runner
	registry           *agent.ProviderRegistry
	unsubRegistry      func()
	hookServer         *agent.HookServer
	bus                *EventBus
	notifier           Notifier
	plugins            *pluginhost.Manager
	sessionMCPBaseURL  string
	sessionMCPToken    string
	createPRFunc       func(ctx context.Context, worktreePath, baseBranch, title, body string) (PRResult, error)
	disablePersist     bool
	closed             bool
	closeCtx           context.Context
	closeCancel        context.CancelFunc
	bgWG               sync.WaitGroup
	quotaMu            sync.Mutex
	quotaEntries       map[agent.Provider]*engineQuotaEntry
	quotaRetryAt       map[agent.Provider]time.Time
}

// detectHostOS returns the canonical OS or Linux distro identifier matching
// mycode-server (`darwin`, `windows`, `ubuntu`, `debian`, `arch`, `linux`).
func detectHostOS() string {
	if runtime.GOOS != "linux" {
		return runtime.GOOS
	}
	if raw, err := os.ReadFile("/etc/os-release"); err == nil {
		lower := strings.ToLower(string(raw))
		switch {
		case strings.Contains(lower, "id=ubuntu") || strings.Contains(lower, "id=\"ubuntu\""):
			return "ubuntu"
		case strings.Contains(lower, "id=debian") || strings.Contains(lower, "id=\"debian\""):
			return "debian"
		case strings.Contains(lower, "id=arch") || strings.Contains(lower, "id=\"arch\"") || strings.Contains(lower, "manjaro"):
			return "arch"
		}
	}
	return "linux"
}

// BuildHostInfo constructs a canonical HostInfo descriptor from host name,
// advertised URL (optional), and version string.
func BuildHostInfo(hostName, advertisedURL, version string) HostInfo {
	name := strings.TrimSpace(hostName)
	if name == "" {
		name = "MyCode Host"
	}
	ver := strings.TrimSpace(version)
	if ver == "" {
		ver = "dev"
	}
	adv := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(advertisedURL), "http://"), "https://")
	return HostInfo{
		ID:            "host-" + shortSlug(name),
		Name:          name,
		TailscaleHost: adv,
		Version:       ver,
		OS:            detectHostOS(),
		Online:        true,
	}
}

// NewEngine loads persisted MyCode preferences/threads, optionally starts the
// loopback HookServer, and returns a ready headless or embedded Engine.
func NewEngine(opts Options) (*Engine, error) {
	prefs := config.DefaultPreferences()
	if !opts.DisableAutoLoad && opts.PrefsPath != "" {
		loaded, err := storage.LoadStartup(opts.PrefsPath)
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
	if runner == nil && !opts.DisableAutoLoad {
		runner = agent.NewExecRunnerWithRegistry(reg)
	}

	closeCtx, closeCancel := context.WithCancel(context.Background())
	e := &Engine{
		prefsPath:      opts.PrefsPath,
		prefs:          prefs,
		host:           BuildHostInfo(hostName, opts.TailscaleHost, ver),
		activeRuns:     map[string]*activeRun{},
		runner:         runner,
		registry:       reg,
		bus:            NewEventBus(defaultRingCapacity),
		notifier:       opts.Notifier,
		plugins:        opts.PluginManager,
		createPRFunc:   opts.CreatePRFunc,
		disablePersist: opts.DisablePersist,
		closeCtx:       closeCtx,
		closeCancel:    closeCancel,
	}
	if !opts.DisableRegistryWatch {
		e.unsubRegistry = reg.Subscribe(func() {
			e.bus.Publish("agents.changed", map[string]any{"ts": time.Now().UTC().UnixMilli()})
		})
	}
	if e.plugins != nil {
		e.plugins.BindProviderRegistry(reg)
	}
	if e.createPRFunc == nil {
		e.createPRFunc = CreatePRViaGH
	}

	if !opts.DisableAutoLoad {
		e.hydrateFromPreferences(prefs)
		// The live engine owns hydrated state. Retaining a second copy of the
		// startup messages would defeat eviction and pin tool payloads.
		e.prefs.Threads = nil

		// Immediately populate live +/- line counts for all hydrated worktrees
		// (matching Desktop MyCode's EnableLiveRuntime) without blocking startup.
		e.bgWG.Add(1)
		go func() {
			defer e.bgWG.Done()
			e.RefreshAllThreadDiffs(e.closeCtx)
		}()
	}

	if !opts.DisableHookServer {
		hookPort := strings.TrimSpace(opts.HookPort)
		if hookPort == "" {
			hookPort = prefs.HookPort
		}
		if hs, err := agent.StartHookServer(hookPort, e.handleHookEvent); err == nil {
			e.hookServer = hs
		}
	}

	return e, nil
}

// Close cancels active agent runs, shuts down the loopback hook server, and
// drains background workers so no post-close disk writes race with cleanup.
func (e *Engine) Close() error {
	e.closeCancel()
	e.mu.Lock()
	runs := make([]*activeRun, 0, len(e.activeRuns))
	for id, run := range e.activeRuns {
		runs = append(runs, run)
		e.stageThreadLocked(e.findThreadLocked(id))
		delete(e.activeRuns, id)
	}
	if len(e.pendingTranscripts) > 0 || e.persistErr != nil {
		e.persistLocked()
	}
	e.closed = true
	saveErr := e.persistErr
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
	return errors.Join(closeErr, saveErr, e.workspaceWriter.Close())
}

// Bus exposes the engine's incremental event ring buffer for SSE streaming.
func (e *Engine) Bus() *EventBus {
	return e.bus
}

// HookServer returns the engine's loopback hook server (may be nil if bind failed).
func (e *Engine) HookServer() *agent.HookServer {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.hookServer
}

// SetHookServer attaches or clears the engine's loopback hook server reference.
func (e *Engine) SetHookServer(hs *agent.HookServer) {
	e.mu.Lock()
	e.hookServer = hs
	e.mu.Unlock()
}

// StartHookServer binds and attaches a loopback HookServer if one is not already
// running on the Engine. When handler is nil, Engine's built-in handleHookEvent is used.
func (e *Engine) StartHookServer(port string, handler func(agent.HookEvent)) (*agent.HookServer, error) {
	e.mu.RLock()
	existing := e.hookServer
	defaultPort := e.prefs.HookPort
	e.mu.RUnlock()
	if existing != nil {
		return existing, nil
	}
	hookPort := strings.TrimSpace(port)
	if hookPort == "" {
		hookPort = defaultPort
	}
	if handler == nil {
		handler = e.handleHookEvent
	}
	hs, err := agent.StartHookServer(hookPort, handler)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	if e.hookServer != nil {
		cur := e.hookServer
		e.mu.Unlock()
		_ = hs.Close()
		return cur, nil
	}
	e.hookServer = hs
	e.mu.Unlock()
	return hs, nil
}

// SetRunner attaches or replaces the Engine's agent.Runner.
func (e *Engine) SetRunner(r agent.Runner) {
	e.mu.Lock()
	e.runner = r
	e.mu.Unlock()
}

// Runner returns the Engine's current agent.Runner (may be nil in embedded test mode).
func (e *Engine) Runner() agent.Runner {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.runner
}

// WatchRegistry enables forwarding ProviderRegistry changes as "agents.changed"
// events on the Engine's EventBus. Safe to call repeatedly.
func (e *Engine) WatchRegistry() {
	e.mu.Lock()
	if e.closed || e.unsubRegistry != nil {
		e.mu.Unlock()
		return
	}
	reg := e.registry
	if reg == nil {
		reg = agent.DefaultRegistry()
		e.registry = reg
	}
	e.unsubRegistry = reg.Subscribe(func() {
		e.bus.Publish("agents.changed", map[string]any{"ts": time.Now().UTC().UnixMilli()})
	})
	e.mu.Unlock()
}

// SetRegistry replaces the Engine's ProviderRegistry, moving any active
// agents.changed subscription and re-binding any attached PluginHost manager.
func (e *Engine) SetRegistry(reg *agent.ProviderRegistry) {
	if reg == nil {
		reg = agent.DefaultRegistry()
	}
	e.mu.Lock()
	if e.registry == reg {
		e.mu.Unlock()
		return
	}
	oldUnsub := e.unsubRegistry
	e.registry = reg
	if oldUnsub != nil && !e.closed {
		e.unsubRegistry = reg.Subscribe(func() {
			e.bus.Publish("agents.changed", map[string]any{"ts": time.Now().UTC().UnixMilli()})
		})
	}
	pm := e.plugins
	e.mu.Unlock()

	if oldUnsub != nil {
		oldUnsub()
	}
	if pm != nil {
		pm.BindProviderRegistry(reg)
	}
}

// SetWorktreeConfig updates the worktree root directory and setup script policy.
func (e *Engine) SetWorktreeConfig(worktreeRoot string, runSetup bool) {
	e.mu.Lock()
	e.prefs.WorktreeRoot = worktreeRoot
	e.prefs.RunSetupScript = runSetup
	e.mu.Unlock()
}

// ComputeWorktreePath resolves the target worktree directory path for a repo and slug.
func (e *Engine) ComputeWorktreePath(repoPath, repoName, slug string) string {
	e.mu.RLock()
	root := strings.TrimSpace(e.prefs.WorktreeRoot)
	e.mu.RUnlock()
	if root == "" {
		return filepath.Join(repoPath, ".worktrees", slug)
	}
	expanded := expandHomeDir(root)
	repoDir := filepath.Base(repoPath)
	if repoDir == "" || repoDir == "." || repoDir == "/" {
		repoDir = shortSlug(repoName)
		if repoDir == "" {
			repoDir = "repo"
		}
	}
	return filepath.Join(expanded, repoDir, slug)
}

// SetHostInfo updates the advertised HostInfo reported by Snapshot().
func (e *Engine) SetHostInfo(info HostInfo) {
	e.mu.Lock()
	e.host = info
	e.mu.Unlock()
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
	return e.registryLocked()
}

func (e *Engine) registryLocked() *agent.ProviderRegistry {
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

// SetSessionMCPTarget configures the loopback HTTP endpoint and bearer token
// used when auto-injecting scoped `mycode mcp` sessions into launched agents.
func (e *Engine) SetSessionMCPTarget(baseURL, token string) {
	e.mu.Lock()
	e.sessionMCPBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	e.sessionMCPToken = strings.TrimSpace(token)
	e.mu.Unlock()
}

func (e *Engine) buildSessionMCPConfigLocked(threadID string, provider agent.Provider) *agent.SessionMCPConfig {
	if e.sessionMCPBaseURL == "" || e.plugins == nil || !e.plugins.HasActivePlugin("mycode-device-mirror") {
		return nil
	}
	return &agent.SessionMCPConfig{
		Enabled:    true,
		WithMobile: true,
		ThreadID:   threadID,
		FromAgent:  string(provider),
		ServerURL:  e.sessionMCPBaseURL,
		Token:      e.sessionMCPToken,
	}
}

// EvaluatePluginHook evaluates workspace plugin hooks for req with a bounded
// 5-second timeout. Returns an allow decision when no PluginHost is attached.
func (e *Engine) EvaluatePluginHook(ctx context.Context, req plugin.HookRequest) (*plugin.HookDecision, error) {
	pm := e.Plugins()
	if pm == nil {
		return &plugin.HookDecision{Allow: true}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return pm.EvaluateHooks(hctx, req)
}

// EvaluatePrePrompt evaluates pre_prompt workspace plugin hooks, returning the
// (possibly mutated) prompt text, whether execution is allowed, and any block reason.
func (e *Engine) EvaluatePrePrompt(ctx context.Context, req plugin.HookRequest) (prompt string, allowed bool, blockReason string) {
	req.Stage = plugin.HookPrePrompt
	prompt = req.Prompt
	dec, err := e.EvaluatePluginHook(ctx, req)
	if err != nil || dec == nil {
		return prompt, true, ""
	}
	if !dec.Allow {
		reason := strings.TrimSpace(dec.BlockReason)
		if reason == "" {
			reason = "blocked by pre_prompt plugin hook"
		}
		return prompt, false, reason
	}
	if strings.TrimSpace(dec.MutatedPrompt) != "" {
		prompt = dec.MutatedPrompt
	}
	return prompt, true, ""
}

// DispatchApprovalDecision delivers an approval decision to an interactive
// runner handle first, falling back to the Engine's loopback HookServer.
func (e *Engine) DispatchApprovalDecision(handle *agent.RunHandle, approvalID string, decision agent.ApprovalDecision) bool {
	if approvalID == "" {
		return false
	}
	if handle != nil && handle.ResolveApproval(approvalID, decision) {
		return true
	}
	if hs := e.HookServer(); hs != nil {
		return hs.ResolveApproval(approvalID, decision != agent.ApprovalDeny)
	}
	return false
}

// ParseApprovalDecision normalizes a wire approval decision string into its
// canonical status label, agent.ApprovalDecision, and boolean approval flag.
func ParseApprovalDecision(raw string) (normalized string, decision agent.ApprovalDecision, approved bool) {
	switch normalizeDecision(raw) {
	case "always_allowed":
		return "always_allowed", agent.ApprovalAllowAlways, true
	case "denied":
		return "denied", agent.ApprovalDeny, false
	default:
		return "approved", agent.ApprovalAllowOnce, true
	}
}

// EvaluatePreToolUse evaluates pre_tool_use workspace plugin hooks for ev.
// Security invariant: plugins may Deny or Annotate risk, never bypass approval.
// When blocked, the pending loopback HookServer approval is immediately denied
// and a canonical "hook.blocked" event is published on the Engine's EventBus.
func (e *Engine) EvaluatePreToolUse(ctx context.Context, ev agent.HookEvent) PreToolUseResult {
	pm := e.Plugins()
	if pm == nil {
		return PreToolUseResult{Allowed: true}
	}
	e.mu.RLock()
	thSnap := e.findThreadLocked(ev.ThreadID)
	hs := e.hookServer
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

	dec, err := e.EvaluatePluginHook(ctx, hookReq)
	if err != nil || dec == nil {
		return PreToolUseResult{Allowed: true}
	}
	res := PreToolUseResult{
		Allowed:     dec.Allow,
		BlockCode:   dec.BlockCode,
		BlockReason: strings.TrimSpace(dec.BlockReason),
		Annotations: slices.Clone(dec.Annotations),
	}
	if !res.Allowed {
		if res.BlockReason == "" {
			res.BlockReason = "Blocked by workspace security plugin"
		}
		if hs != nil && ev.ApprovalID != "" {
			hs.ResolveApproval(ev.ApprovalID, false)
		}
		e.bus.Publish("hook.blocked", map[string]any{
			"thread_id":    ev.ThreadID,
			"tool_name":    ev.ToolName,
			"command":      ev.Command,
			"block_code":   res.BlockCode,
			"block_reason": res.BlockReason,
		})
	}
	return res
}

// FirePluginHookAsync dispatches an asynchronous workspace plugin hook tracked
// by the Engine's shutdown wait group.
func (e *Engine) FirePluginHookAsync(req plugin.HookRequest) {
	e.firePluginHookAsync(req)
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

// Repos returns a shallow snapshot of registered workspace repositories.
func (e *Engine) Repos() []Repo {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]Repo, len(e.repos))
	for i, r := range e.repos {
		r.Branches = slices.Clone(r.Branches)
		r.SubRepos = slices.Clone(r.SubRepos)
		out[i] = r
	}
	return out
}

// SyncRepos replaces the Engine's tracked real repositories (used by embedded
// desktop mode to keep Engine state synchronized with desktop preferences).
func (e *Engine) SyncRepos(repos []Repo) {
	cloned := make([]Repo, len(repos))
	for i, r := range repos {
		r.Branches = slices.Clone(r.Branches)
		r.SubRepos = slices.Clone(r.SubRepos)
		cloned[i] = r
	}
	e.mu.Lock()
	e.repos = cloned
	e.mu.Unlock()
}

// RemoveRepo unregisters repoID from the Engine's repository list.
func (e *Engine) RemoveRepo(repoID string) bool {
	e.mu.Lock()
	previous := e.repos
	e.repos = slices.DeleteFunc(slices.Clone(previous), func(r Repo) bool { return r.ID == repoID })
	removed := len(e.repos) != len(previous)
	if removed {
		if err := e.persistLocked(); !storage.Committed(err) {
			e.repos = previous
			removed = false
		}
	}
	e.mu.Unlock()
	return removed
}

// UpsertRepo inserts or updates a repository from an inspected git.RepoInfo.
// When idHint is non-empty and the repo is new, idHint is used as its ID.
func (e *Engine) UpsertRepo(info git.RepoInfo, idHint string) (Repo, bool) {
	repo, created, _ := e.upsertRepo(info, idHint)
	return repo, created
}

func (e *Engine) upsertRepo(info git.RepoInfo, idHint string) (Repo, bool, error) {
	subRels := subRepoRelPaths(info)
	e.mu.Lock()
	for i := range e.repos {
		if filepath.Clean(e.repos[i].Path) == filepath.Clean(info.Root) {
			previous := e.repos[i]
			e.repos[i].Name = info.Name
			e.repos[i].BaseBranch = info.BaseBranch
			e.repos[i].Branches = slices.Clone(info.Branches)
			e.repos[i].NonGit = !info.IsGit
			e.repos[i].SubRepos = subRels
			e.repos[i].RemoteHost = info.RemoteHost
			e.repos[i].RemoteSlug = info.RemoteSlug
			rep := e.repos[i]
			if err := e.persistLocked(); !storage.Committed(err) {
				e.repos[i] = previous
				e.mu.Unlock()
				return Repo{}, false, fmt.Errorf("persist repository: %w", err)
			}
			e.mu.Unlock()
			return rep, false, nil
		}
	}
	id := strings.TrimSpace(idHint)
	if id == "" {
		id = "repo-" + randomHex(4)
	}
	repo := Repo{
		ID:         id,
		Name:       info.Name,
		Path:       info.Root,
		BaseBranch: info.BaseBranch,
		Branches:   slices.Clone(info.Branches),
		NonGit:     !info.IsGit,
		SubRepos:   subRels,
		RemoteHost: info.RemoteHost,
		RemoteSlug: info.RemoteSlug,
	}
	e.repos = append(e.repos, repo)
	if err := e.persistLocked(); !storage.Committed(err) {
		e.repos = e.repos[:len(e.repos)-1]
		e.mu.Unlock()
		return Repo{}, false, fmt.Errorf("persist repository: %w", err)
	}
	e.mu.Unlock()

	e.bus.Publish("repo.added", repo)
	return repo, true, nil
}

// RegisterRepo inspects and registers a local Git repository, multi-repo
// parent folder, or plain non-Git directory if not already tracked.
func (e *Engine) RegisterRepo(ctx context.Context, dir string) (Repo, error) {
	info, err := git.InspectWorkspace(ctx, dir)
	if err != nil {
		return Repo{}, err
	}
	repo, _, err := e.upsertRepo(info, "")
	return repo, err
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
	return ListDirectoryWithOptions(dir, false)
}

// ListDirectoryWithOptions lists subdirectories of dir (and optionally files when includeFiles is true).
func ListDirectoryWithOptions(dir string, includeFiles bool) (DirListing, error) {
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
	var files []DirEntry
	for _, ent := range entries {
		name := ent.Name()
		if !includeFiles {
			if strings.HasPrefix(name, ".") {
				continue
			}
		} else if name == ".git" || name == ".DS_Store" {
			continue
		}
		full := filepath.Join(abs, name)
		isDir := ent.IsDir()
		var size int64
		if !isDir && ent.Type()&os.ModeSymlink != 0 {
			if st, statErr := os.Stat(full); statErr == nil {
				isDir = st.IsDir()
				if !isDir {
					size = st.Size()
				}
			}
		} else if !isDir && includeFiles {
			if info, infoErr := ent.Info(); infoErr == nil {
				size = info.Size()
			}
		}
		if isDir {
			dirs = append(dirs, DirEntry{
				Name:      name,
				Path:      full,
				IsDir:     true,
				IsGitRepo: isGitDir(full),
			})
		} else if includeFiles {
			files = append(files, DirEntry{
				Name:  name,
				Path:  full,
				IsDir: false,
				Size:  size,
			})
		}
	}
	sort.Slice(dirs, func(i, j int) bool {
		if dirs[i].IsGitRepo != dirs[j].IsGitRepo {
			return dirs[i].IsGitRepo
		}
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})
	if includeFiles && len(files) > 0 {
		sort.Slice(files, func(i, j int) bool {
			return strings.ToLower(files[i].Name) < strings.ToLower(files[j].Name)
		})
		dirs = append(dirs, files...)
	}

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

// ListDirectoryEntries lists directories and optionally regular files for mobile context pickers.
func (e *Engine) ListDirectoryEntries(dir string, includeFiles bool) (DirListing, error) {
	return ListDirectoryWithOptions(dir, includeFiles)
}

func isGitDir(path string) bool {
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}

// AgentCatalogOptions parameterizes BuildAgentCatalog for callers (such as
// desktop UI) that supply live model catalogs, localized labels, or custom
// enabled-agent maps.
type AgentCatalogOptions struct {
	CLIStatus     map[agent.Provider]agent.CLIStatus
	Enabled       map[string]bool
	DefaultModels map[string]string
	Locale        string
	Translate     func(string) string
	ModelsFor     func(agent.Provider) []agent.ModelChoice
}

// BuildAgentCatalog projects the Engine's ProviderRegistry into sorted AgentInfo
// DTOs shared by headless mycode serve and desktop remote snapshots.
func (e *Engine) BuildAgentCatalog(opts AgentCatalogOptions) []AgentInfo {
	return buildAgentCatalog(e.Registry(), opts)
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
	return buildAgentCatalog(reg, AgentCatalogOptions{
		CLIStatus:     cliMap,
		Enabled:       enabledSet,
		DefaultModels: e.prefs.DefaultModels,
		Locale:        e.prefs.Locale,
	})
}

func buildAgentCatalog(reg *agent.ProviderRegistry, opts AgentCatalogOptions) []AgentInfo {
	descs := reg.Descriptors()
	locale := opts.Locale
	translate := opts.Translate
	if translate == nil {
		translate = func(key string) string { return i18n.T(locale, key) }
	}

	out := make([]AgentInfo, 0, len(descs))
	for _, d := range descs {
		idStr := string(d.ID)
		enabled := !d.BuiltIn || len(opts.Enabled) == 0
		if v, exists := opts.Enabled[idStr]; exists {
			enabled = v
		}
		installed := opts.CLIStatus[d.ID].Installed
		defModel := ""
		if opts.DefaultModels != nil {
			defModel = opts.DefaultModels[idStr]
		}
		var models []agent.ModelChoice
		if opts.ModelsFor != nil {
			models = opts.ModelsFor(d.ID)
		}
		if len(models) == 0 {
			models = d.DefaultModels
		}
		if len(models) == 0 {
			models = reg.DefaultModels(d.ID)
		}
		perms := d.Permissions
		if len(perms) == 0 {
			perms = reg.PermissionChoices(d.ID)
		}
		descText := d.Description.Resolve(locale, "")
		if descText == "" && d.DescKey != "" {
			descText = translate(d.DescKey)
		}
		out = append(out, AgentInfo{
			ID:           idStr,
			PluginID:     d.PluginID,
			BuiltIn:      d.BuiltIn,
			Core:         d.Core,
			Name:         d.Name,
			Label:        d.Label,
			Description:  descText,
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

// ConvertPermissionChoicesWithRegistry resolves permission choices from reg
// (supporting both built-in and dynamically loaded plugin agent providers).
func ConvertPermissionChoicesWithRegistry(reg *agent.ProviderRegistry, provider agent.Provider, locale string, translate func(string) string) []PermissionOption {
	if reg == nil {
		reg = agent.DefaultRegistry()
	}
	choices := reg.PermissionChoices(provider)
	if len(choices) == 0 {
		choices = agent.PermissionChoices(provider)
	}
	return convertPermissionOptions(choices, locale, translate)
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

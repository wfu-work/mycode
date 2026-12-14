package mycodeui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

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

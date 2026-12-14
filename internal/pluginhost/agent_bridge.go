package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost/sidecar"
)

const maxBrandSVGBytes = 256 * 1024

type registeredAgentEntry struct {
	providerID agent.Provider
	version    string
	digest     string
	runtime    plugin.RuntimeKind
}

// BindProviderRegistry binds an agent.ProviderRegistry to this Manager and immediately
// synchronizes all active agent.provider plugins (both zero-binary acp_spec and L2 Sidecar).
// Subsequent plugin installs, upgrades, rollbacks, reloads, enables/disables, SafeMode toggles,
// and uninstalls keep the bound registry updated automatically.
func (m *Manager) BindProviderRegistry(reg *agent.ProviderRegistry) {
	if m == nil {
		return
	}
	m.agentRegMu.Lock()
	prev := m.providerReg
	if prev != nil && prev != reg {
		for pluginID := range m.registeredAgents {
			prev.UnregisterByPlugin(pluginID)
		}
		m.registeredAgents = nil
	}
	m.providerReg = reg
	if m.registeredAgents == nil {
		m.registeredAgents = make(map[string]registeredAgentEntry)
	}
	m.agentRegMu.Unlock()

	m.syncAgentProviders()
}

// ProviderRegistry returns the agent.ProviderRegistry bound to this Manager, if any.
func (m *Manager) ProviderRegistry() *agent.ProviderRegistry {
	if m == nil {
		return nil
	}
	m.agentRegMu.Lock()
	defer m.agentRegMu.Unlock()
	return m.providerReg
}

func (m *Manager) clearRegisteredAgents() {
	if m == nil {
		return
	}
	m.agentRegMu.Lock()
	reg := m.providerReg
	ids := make([]string, 0, len(m.registeredAgents))
	for pluginID := range m.registeredAgents {
		ids = append(ids, pluginID)
	}
	m.registeredAgents = make(map[string]registeredAgentEntry)
	m.agentRegMu.Unlock()

	if reg != nil {
		for _, pluginID := range ids {
			reg.UnregisterByPlugin(pluginID)
		}
	}
}

func (m *Manager) syncAgentProviders() {
	if m == nil {
		return
	}
	m.agentRegMu.Lock()
	defer m.agentRegMu.Unlock()

	reg := m.providerReg
	if reg == nil {
		return
	}
	if m.registeredAgents == nil {
		m.registeredAgents = make(map[string]registeredAgentEntry)
	}

	safeMode := m.SafeMode()
	m.mu.RLock()
	closed := m.closed
	desired := make(map[string]plugin.InstalledPlugin)
	if !safeMode && !closed {
		for id, pl := range m.installed {
			if !pl.Enabled {
				continue
			}
			if pl.State != plugin.StateRunning && pl.State != plugin.StateSleeping {
				continue
			}
			if !hasPermission(&pl, plugin.PermAgentProvider) {
				continue
			}
			if pl.Manifest.Agent == nil {
				continue
			}
			if pl.Manifest.Runtime != plugin.RuntimeACPSpec && pl.Manifest.Runtime != plugin.RuntimeSidecar {
				continue
			}
			desired[id] = cloneInstalled(pl)
		}
	}
	m.mu.RUnlock()

	// Unregister plugins that are no longer active.
	for pluginID := range m.registeredAgents {
		if _, keep := desired[pluginID]; !keep {
			reg.UnregisterByPlugin(pluginID)
			delete(m.registeredAgents, pluginID)
		}
	}

	// Register new or updated agent plugins.
	for pluginID, pl := range desired {
		entry := registeredAgentEntry{
			providerID: agent.Provider(strings.TrimSpace(pl.Manifest.Agent.ProviderID)),
			version:    pl.CurrentVersion,
			digest:     pl.ArchiveDigest,
			runtime:    pl.Manifest.Runtime,
		}
		if cur, exists := m.registeredAgents[pluginID]; exists && cur == entry {
			continue
		}
		prov, err := m.buildPluginAgentProvider(pl)
		if err != nil {
			m.appendLog(pluginID, "error", "register agent provider failed: "+err.Error())
			continue
		}
		if err := reg.Register(prov); err != nil {
			m.appendLog(pluginID, "error", "registry.Register failed: "+err.Error())
			continue
		}
		m.registeredAgents[pluginID] = entry
	}
}

func (m *Manager) buildPluginAgentProvider(pl plugin.InstalledPlugin) (agent.AgentProvider, error) {
	if pl.Manifest.Agent == nil {
		return nil, errors.New("manifest missing agent spec")
	}
	spec := *pl.Manifest.Agent
	brandSVG := loadPluginBrandSVG(pl, spec)

	switch pl.Manifest.Runtime {
	case plugin.RuntimeACPSpec:
		return agent.NewACPSpecProvider(pl.ID, spec, brandSVG)
	case plugin.RuntimeSidecar:
		return newSidecarAgentProvider(m, pl, spec, brandSVG)
	default:
		return nil, fmt.Errorf("runtime %q does not support agent.provider bridge", pl.Manifest.Runtime)
	}
}

func loadPluginBrandSVG(pl plugin.InstalledPlugin, spec plugin.AgentManifestSpec) string {
	if inline := strings.TrimSpace(spec.BrandSVG); inline != "" && len(inline) <= maxBrandSVGBytes {
		return inline
	}
	rel := strings.TrimSpace(spec.BrandSVGFile)
	if rel == "" || pl.ExtractDir == "" {
		return ""
	}
	cleaned := path.Clean(strings.ReplaceAll(rel, "\\", "/"))
	if strings.HasPrefix(cleaned, "/") || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ""
	}
	rootReal, err := filepath.EvalSymlinks(pl.ExtractDir)
	if err != nil {
		return ""
	}
	target := filepath.Join(rootReal, filepath.FromSlash(cleaned))
	targetReal, err := filepath.EvalSymlinks(target)
	if err != nil {
		return ""
	}
	relCheck, err := filepath.Rel(rootReal, targetReal)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return ""
	}
	f, err := os.Open(targetReal)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBrandSVGBytes+1))
	if err != nil || len(data) > maxBrandSVGBytes {
		return ""
	}
	svg := strings.TrimSpace(string(data))
	if !strings.Contains(svg, "<svg") {
		return ""
	}
	return svg
}

// ---------------------------------------------------------------------------
// Track B: L2 Sidecar AgentProvider Bridge (JSON-RPC 2.0 over stdio)
// ---------------------------------------------------------------------------

type sidecarAgentProvider struct {
	mgr         *Manager
	pluginID    string
	spec        plugin.AgentManifestSpec
	desc        agent.ProviderDescriptor
	permissions []agent.PermissionOption
	models      []agent.ModelChoice
	runSeq      atomic.Int64
}

func newSidecarAgentProvider(mgr *Manager, pl plugin.InstalledPlugin, spec plugin.AgentManifestSpec, brandSVG string) (*sidecarAgentProvider, error) {
	if err := plugin.ValidateAgentSpec(spec, false); err != nil {
		return nil, err
	}
	pid := agent.Provider(strings.TrimSpace(spec.ProviderID))
	name := strings.TrimSpace(spec.DisplayName)
	if name == "" {
		name = string(pid)
	}
	label := strings.TrimSpace(spec.Label)
	if label == "" {
		label = name
	}
	sortOrder := spec.SortOrder
	if sortOrder == 0 {
		sortOrder = 500
	}
	models := agent.ConvertModelSpecs(spec.DefaultModels, string(pid))
	perms := agent.ConvertPermissionSpecs(spec.Permissions)
	if len(perms) == 0 {
		perms = []agent.PermissionOption{
			{ID: agent.ModeAsk, LabelKey: "perm.ask", DescKey: "perm.askDesc"},
			{ID: agent.ModeAuto, LabelKey: "perm.auto", DescKey: "perm.autoDesc"},
		}
	}
	desc := agent.ProviderDescriptor{
		ID:              pid,
		PluginID:        pl.ID,
		BuiltIn:         false,
		Core:            false,
		Name:            name,
		Label:           label,
		Description:     spec.Description,
		Binary:          strings.TrimSpace(spec.Binary),
		SortOrder:       sortOrder,
		BrandSVG:        brandSVG,
		BrandMonochrome: spec.BrandMonochrome,
		Capabilities:    spec.Capabilities,
		DefaultModels:   models,
		Permissions:     perms,
		InstallSpec:     spec.Install,
		UpdateSpec:      spec.Update,
		AuthProbe:       spec.AuthProbe,
	}
	return &sidecarAgentProvider{
		mgr:         mgr,
		pluginID:    pl.ID,
		spec:        spec,
		desc:        desc,
		permissions: perms,
		models:      models,
	}, nil
}

func (p *sidecarAgentProvider) Descriptor() agent.ProviderDescriptor {
	return p.desc
}

func (p *sidecarAgentProvider) sidecarProcess() (*sidecar.Process, error) {
	proc, ok := p.mgr.SidecarProcess(p.pluginID)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrPluginNotRunning, p.pluginID)
	}
	return proc, nil
}

func isMethodNotFound(err error) bool {
	var rpcErr *sidecar.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == sidecar.CodeMethodNotFound
}

func (p *sidecarAgentProvider) DetectCLI(ctx context.Context, resolve func(string) (string, error)) (agent.CLIStatus, error) {
	if resolve == nil {
		resolve = agent.ResolveCLI
	}
	if proc, err := p.sidecarProcess(); err == nil && proc.State() == plugin.StateRunning {
		dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		var resp struct {
			Installed bool   `json:"installed"`
			Binary    string `json:"binary,omitempty"`
			Path      string `json:"path,omitempty"`
		}
		rpcErr := proc.Call(dctx, "agent.detect", map[string]any{"binary": p.desc.Binary}, &resp)
		cancel()
		if rpcErr == nil {
			bin := resp.Binary
			if bin == "" {
				bin = p.desc.Binary
			}
			return agent.CLIStatus{
				Provider:  p.desc.ID,
				Binary:    bin,
				Installed: resp.Installed,
				Path:      resp.Path,
			}, nil
		}
		if !isMethodNotFound(rpcErr) {
			p.mgr.appendLog(p.pluginID, "warn", "agent.detect failed, falling back to PATH lookup: "+rpcErr.Error())
		}
	}

	if p.desc.Binary == "" {
		return agent.CLIStatus{Provider: p.desc.ID, Installed: true}, nil
	}
	binPath, err := resolve(p.desc.Binary)
	return agent.CLIStatus{
		Provider:  p.desc.ID,
		Binary:    p.desc.Binary,
		Installed: err == nil && binPath != "",
		Path:      binPath,
	}, nil
}

func (p *sidecarAgentProvider) ProbeAuth(ctx context.Context) (agent.AuthStatus, error) {
	if proc, err := p.sidecarProcess(); err == nil && proc.State() == plugin.StateRunning {
		pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		var resp struct {
			State  string `json:"state"`
			Source string `json:"source,omitempty"`
		}
		rpcErr := proc.Call(pctx, "agent.probe_auth", map[string]any{}, &resp)
		cancel()
		if rpcErr == nil && resp.State != "" {
			return agent.AuthStatus{
				Provider: p.desc.ID,
				State:    parseAuthState(resp.State),
				Source:   resp.Source,
			}, nil
		}
		if rpcErr != nil && !isMethodNotFound(rpcErr) {
			p.mgr.appendLog(p.pluginID, "warn", "agent.probe_auth failed: "+rpcErr.Error())
		}
	}
	if p.spec.AuthProbe != nil {
		home, _ := os.UserHomeDir()
		return agent.ProbeAuthFromSpec(p.desc.ID, p.spec.AuthProbe, home, os.Getenv), nil
	}
	return agent.AuthStatus{Provider: p.desc.ID, State: agent.AuthStateUnknown}, nil
}

func (p *sidecarAgentProvider) DefaultModels() []agent.ModelChoice {
	return append([]agent.ModelChoice(nil), p.models...)
}

func (p *sidecarAgentProvider) UsesWorkspaceModels() bool {
	return true
}

func (p *sidecarAgentProvider) FetchModels(ctx context.Context, cli agent.CLIStatus, workDir string) ([]agent.ModelChoice, error) {
	proc, err := p.sidecarProcess()
	if err != nil {
		return p.DefaultModels(), nil
	}
	var resp struct {
		Models []plugin.ModelChoiceSpec `json:"models"`
	}
	if err := proc.Call(ctx, "agent.list_models", map[string]any{
		"work_dir":    workDir,
		"binary_path": cli.Path,
	}, &resp); err != nil {
		if isMethodNotFound(err) {
			return p.DefaultModels(), nil
		}
		return p.DefaultModels(), err
	}
	if len(resp.Models) == 0 {
		return p.DefaultModels(), nil
	}
	return agent.ConvertModelSpecs(resp.Models, string(p.desc.ID)), nil
}

func (p *sidecarAgentProvider) ListSlashCommands(ctx context.Context, cli agent.CLIStatus, workDir, sessionID string) ([]agent.SlashCommand, error) {
	proc, err := p.sidecarProcess()
	if err != nil {
		return nil, nil
	}
	var resp struct {
		Commands []wireSlashCommand `json:"commands"`
	}
	if err := proc.Call(ctx, "agent.list_commands", map[string]any{
		"work_dir":    workDir,
		"session_id":  sessionID,
		"binary_path": cli.Path,
	}, &resp); err != nil {
		if isMethodNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]agent.SlashCommand, 0, len(resp.Commands))
	for _, c := range resp.Commands {
		if name := strings.TrimSpace(c.Name); name != "" {
			out = append(out, agent.SlashCommand{
				Name:        name,
				Description: c.Description,
				InputHint:   c.InputHint,
			})
		}
	}
	return out, nil
}

func (p *sidecarAgentProvider) PermissionChoices() []agent.PermissionOption {
	return append([]agent.PermissionOption(nil), p.permissions...)
}

func (p *sidecarAgentProvider) NormalizePermissionMode(mode agent.PermissionMode) agent.PermissionMode {
	for _, opt := range p.permissions {
		if opt.ID == mode {
			return mode
		}
	}
	if len(p.permissions) > 0 {
		return p.permissions[0].ID
	}
	return agent.ModeAsk
}

func (p *sidecarAgentProvider) BuildInteractiveCommand(req agent.RunRequest, cli agent.CLIStatus, resolvePath bool) (agent.InteractiveSpec, error) {
	if proc, err := p.sidecarProcess(); err == nil && proc.State() == plugin.StateRunning {
		ictx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		var resp struct {
			Command []string `json:"command"`
			Display string   `json:"display"`
			Env     []string `json:"env,omitempty"`
		}
		rpcErr := proc.Call(ictx, "agent.interactive_spec", map[string]any{
			"session_id":    req.SessionID,
			"model":         req.Model,
			"effort":        req.Effort,
			"mode":          string(p.NormalizePermissionMode(req.Mode)),
			"worktree_path": req.WorktreePath,
			"binary_path":   cli.Path,
		}, &resp)
		cancel()
		if rpcErr == nil && len(resp.Command) > 0 {
			display := resp.Display
			if display == "" {
				display = strings.Join(resp.Command, " ")
			}
			return agent.InteractiveSpec{
				Command: resp.Command,
				Display: display,
				Env:     resp.Env,
			}, nil
		}
	}
	return agent.BuildInteractiveFromSpec(p.spec.Interactive, p.desc.Binary, req, cli, resolvePath, p.NormalizePermissionMode)
}

func (p *sidecarAgentProvider) ProbeQuota(ctx context.Context, cli agent.CLIStatus) (agent.Quota, error) {
	if !p.desc.Capabilities.SupportsQuota {
		return agent.Quota{}, agent.ErrQuotaUnavailable
	}
	proc, err := p.sidecarProcess()
	if err != nil {
		return agent.Quota{}, agent.ErrQuotaUnavailable
	}
	var snap plugin.QuotaSnapshot
	if err := proc.Call(ctx, "agent.probe_quota", map[string]any{"binary_path": cli.Path}, &snap); err != nil {
		if isMethodNotFound(err) {
			return agent.Quota{}, agent.ErrQuotaUnavailable
		}
		return agent.Quota{}, err
	}
	if snap.Error != "" {
		return agent.Quota{}, errors.New(snap.Error)
	}
	q := agent.Quota{Plan: snap.Plan}
	if strings.TrimSpace(snap.BalanceText) != "" {
		q.Details = append(q.Details, strings.TrimSpace(snap.BalanceText))
	}
	for _, w := range snap.Windows {
		var resetsAt time.Time
		if w.ResetAtRFC3339 != "" {
			resetsAt, _ = time.Parse(time.RFC3339, w.ResetAtRFC3339)
		}
		q.Windows = append(q.Windows, agent.QuotaWindow{
			Name:        w.Label,
			UsedPercent: w.UsedPercent,
			ResetsAt:    resetsAt,
		})
		if strings.TrimSpace(w.Detail) != "" {
			q.Details = append(q.Details, strings.TrimSpace(w.Detail))
		}
	}
	if len(q.Windows) == 0 && len(q.Details) == 0 {
		return agent.Quota{}, agent.ErrQuotaUnavailable
	}
	return q, nil
}

// CloseThread satisfies agent's threadCloser contract so closing a workspace tab notifies the sidecar.
func (p *sidecarAgentProvider) CloseThread(threadID string) {
	if strings.TrimSpace(threadID) == "" {
		return
	}
	proc, err := p.sidecarProcess()
	if err != nil || proc.State() != plugin.StateRunning {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = proc.Call(ctx, "agent.close_thread", map[string]any{"thread_id": threadID}, nil)
	}()
}

func (p *sidecarAgentProvider) Start(ctx context.Context, cli agent.CLIStatus, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	proc, err := p.sidecarProcess()
	if err != nil {
		return nil, err
	}
	// Ensure lazy sidecars are awake before returning a handle so startup failures surface synchronously.
	if err := proc.EnsureStarted(ctx); err != nil {
		return nil, fmt.Errorf("plugin %s sidecar start failed: %w", p.pluginID, err)
	}

	runID := fmt.Sprintf("run-%s-%d", p.pluginID, p.runSeq.Add(1))
	runCtx, cancelRun := context.WithCancel(ctx)
	done := make(chan struct{})

	var cancelOnce sync.Once
	cancelFn := func() {
		cancelOnce.Do(func() {
			cancelRun()
			go func() {
				cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = proc.Call(cctx, "agent.cancel", map[string]any{"run_id": runID}, nil)
			}()
		})
	}

	resolveApproval := func(approvalID string, decision agent.ApprovalDecision) bool {
		actx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var resp struct {
			OK bool `json:"ok"`
		}
		err := proc.Call(actx, "agent.resolve_approval", map[string]any{
			"run_id":      runID,
			"approval_id": approvalID,
			"decision":    approvalDecisionWire(decision),
		}, &resp)
		return err == nil && resp.OK
	}

	handle := agent.NewInteractiveRunHandle(cancelFn, done, resolveApproval)
	handle.WithUserInputResolver(func(questionID, answer string) bool {
		qctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var resp struct {
			OK bool `json:"ok"`
		}
		err := proc.Call(qctx, "agent.resolve_question", map[string]any{
			"run_id":      runID,
			"question_id": questionID,
			"answer":      answer,
		}, &resp)
		return err == nil && resp.OK
	})
	if p.desc.Capabilities.SupportsSteer {
		handle.WithSteer(func(prompt string, images []string) bool {
			sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var resp struct {
				OK bool `json:"ok"`
			}
			err := proc.Call(sctx, "agent.steer", map[string]any{
				"run_id": runID,
				"prompt": prompt,
				"images": images,
			}, &resp)
			return err == nil && resp.OK
		})
	}
	if p.desc.Capabilities.SupportsTasks {
		handle.WithTaskStop(func(taskID string) bool {
			tctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var resp struct {
				OK bool `json:"ok"`
			}
			err := proc.Call(tctx, "agent.stop_task", map[string]any{
				"run_id":  runID,
				"task_id": taskID,
			}, &resp)
			return err == nil && resp.OK
		})
	}

	params := map[string]any{
		"run_id":        runID,
		"provider":      string(req.Provider),
		"prompt":        req.Prompt,
		"worktree_path": req.WorktreePath,
		"session_id":    req.SessionID,
		"thread_id":     req.ThreadID,
		"model":         req.Model,
		"effort":        req.Effort,
		"mode":          string(p.NormalizePermissionMode(req.Mode)),
		"images":        req.Images,
		"add_dirs":      req.AddDirs,
		"binary_path":   cli.Path,
	}
	if req.SessionMCP != nil && req.SessionMCP.Enabled {
		params["session_mcp"] = req.SessionMCP
	}

	go func() {
		defer close(done)
		defer cancelRun()

		var terminalSent atomic.Bool
		emit := func(ev agent.Event) {
			if ev.Kind == agent.EventDone || ev.Kind == agent.EventError {
				terminalSent.Store(true)
			}
			if onEvent != nil {
				onEvent(ev)
			}
		}

		err := proc.CallStream(runCtx, "agent.run_start", params, func(raw json.RawMessage) error {
			ev, ok := decodeWireAgentEvent(raw)
			if !ok {
				return nil
			}
			emit(ev)
			return nil
		})
		if err != nil && !terminalSent.Load() {
			if errors.Is(err, context.Canceled) || runCtx.Err() != nil {
				emit(agent.Event{Kind: agent.EventDone, Outcome: agent.TurnCancelled})
			} else {
				emit(agent.Event{Kind: agent.EventError, Err: err.Error(), Outcome: agent.TurnFailed})
			}
			return
		}
		if !terminalSent.Load() {
			emit(agent.Event{Kind: agent.EventDone})
		}
	}()

	return handle, nil
}

// ---------------------------------------------------------------------------
// Wire JSON Codecs for Sidecar Agent Protocol
// ---------------------------------------------------------------------------

type wireSlashCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputHint   string `json:"input_hint,omitempty"`
}

type wirePlanStep struct {
	Title  string `json:"title"`
	Status string `json:"status"`
}

type wireApprovalParam struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type wireUsageStats struct {
	InputTokens    int     `json:"input_tokens,omitempty"`
	OutputTokens   int     `json:"output_tokens,omitempty"`
	CachedTokens   int     `json:"cached_tokens,omitempty"`
	ThinkingTokens int     `json:"thinking_tokens,omitempty"`
	TotalTokens    int     `json:"total_tokens,omitempty"`
	ContextUsed    int     `json:"context_used,omitempty"`
	ContextWindow  int     `json:"context_window,omitempty"`
	CostUSD        float64 `json:"cost_usd,omitempty"`
}

type wireAgentEvent struct {
	Kind             string               `json:"kind"`
	SessionID        string               `json:"session_id,omitempty"`
	SessionTitle     string               `json:"session_title,omitempty"`
	Text             string               `json:"text,omitempty"`
	TextID           string               `json:"text_id,omitempty"`
	BlockID          string               `json:"block_id,omitempty"`
	ReplaceBlock     bool                 `json:"replace_block,omitempty"`
	StatusKey        string               `json:"status_key,omitempty"`
	StatusArgs       map[string]any       `json:"status_args,omitempty"`
	ToolID           string               `json:"tool_id,omitempty"`
	ToolParentID     string               `json:"tool_parent_id,omitempty"`
	ToolKind         string               `json:"tool_kind,omitempty"`
	ToolAction       string               `json:"tool_action,omitempty"`
	ToolTarget       string               `json:"tool_target,omitempty"`
	ToolSummary      string               `json:"tool_summary,omitempty"`
	ToolLabel        string               `json:"tool_label,omitempty"`
	ToolMeta         string               `json:"tool_meta,omitempty"`
	ToolDetail       string               `json:"tool_detail,omitempty"`
	ToolFullOutput   string               `json:"tool_full_output,omitempty"`
	ToolCommand      string               `json:"tool_command,omitempty"`
	ToolExitCode     *int                 `json:"tool_exit_code,omitempty"`
	ToolError        bool                 `json:"tool_error,omitempty"`
	PlanSteps        []wirePlanStep       `json:"plan_steps,omitempty"`
	QuestionID       string               `json:"question_id,omitempty"`
	Questions        []agent.QuestionItem `json:"questions,omitempty"`
	Usage            *wireUsageStats      `json:"usage,omitempty"`
	ApprovalID       string               `json:"approval_id,omitempty"`
	ApprovalHeadline string               `json:"approval_headline,omitempty"`
	ApprovalRisk     string               `json:"approval_risk,omitempty"`
	ApprovalNote     string               `json:"approval_note,omitempty"`
	ApprovalParams   []wireApprovalParam  `json:"approval_params,omitempty"`
	ApprovalOptions  []string             `json:"approval_options,omitempty"`
	Commands         []wireSlashCommand   `json:"commands,omitempty"`
	Suggestions      []string             `json:"suggestions,omitempty"`
	Err              string               `json:"err,omitempty"`
	Outcome          string               `json:"outcome,omitempty"`
}

func decodeWireAgentEvent(raw json.RawMessage) (agent.Event, bool) {
	var w wireAgentEvent
	if err := json.Unmarshal(raw, &w); err != nil {
		return agent.Event{}, false
	}
	kind, ok := parseEventKind(w.Kind)
	if !ok {
		return agent.Event{}, false
	}
	ev := agent.Event{
		Kind:             kind,
		SessionID:        w.SessionID,
		SessionTitle:     w.SessionTitle,
		Text:             w.Text,
		TextID:           w.TextID,
		BlockID:          w.BlockID,
		ReplaceBlock:     w.ReplaceBlock,
		StatusKey:        w.StatusKey,
		StatusArgs:       w.StatusArgs,
		ToolID:           w.ToolID,
		ToolParentID:     w.ToolParentID,
		ToolKind:         w.ToolKind,
		ToolAction:       agent.ToolAction(w.ToolAction),
		ToolTarget:       w.ToolTarget,
		ToolSummary:      w.ToolSummary,
		ToolLabel:        w.ToolLabel,
		ToolMeta:         w.ToolMeta,
		ToolDetail:       w.ToolDetail,
		ToolFullOutput:   w.ToolFullOutput,
		ToolCommand:      w.ToolCommand,
		ToolExitCode:     w.ToolExitCode,
		ToolError:        w.ToolError,
		QuestionID:       w.QuestionID,
		Questions:        w.Questions,
		ApprovalID:       w.ApprovalID,
		ApprovalHeadline: w.ApprovalHeadline,
		ApprovalRisk:     w.ApprovalRisk,
		ApprovalNote:     w.ApprovalNote,
		Suggestions:      w.Suggestions,
		Err:              w.Err,
		Outcome:          agent.TurnOutcome(w.Outcome),
	}
	if len(w.PlanSteps) > 0 {
		ev.PlanSteps = make([]agent.PlanStep, 0, len(w.PlanSteps))
		for _, s := range w.PlanSteps {
			ev.PlanSteps = append(ev.PlanSteps, agent.PlanStep{Title: s.Title, Status: s.Status})
		}
	}
	if w.Usage != nil {
		ev.Usage = &agent.UsageStats{
			InputTokens:    w.Usage.InputTokens,
			OutputTokens:   w.Usage.OutputTokens,
			CachedTokens:   w.Usage.CachedTokens,
			ThinkingTokens: w.Usage.ThinkingTokens,
			TotalTokens:    w.Usage.TotalTokens,
			ContextUsed:    w.Usage.ContextUsed,
			ContextWindow:  w.Usage.ContextWindow,
			CostUSD:        w.Usage.CostUSD,
		}
	}
	if len(w.ApprovalParams) > 0 {
		ev.ApprovalParams = make([]agent.ApprovalParam, 0, len(w.ApprovalParams))
		for _, ap := range w.ApprovalParams {
			ev.ApprovalParams = append(ev.ApprovalParams, agent.ApprovalParam{Key: ap.Key, Value: ap.Value})
		}
	}
	if len(w.ApprovalOptions) > 0 {
		ev.ApprovalOptions = make([]agent.ApprovalDecision, 0, len(w.ApprovalOptions))
		for _, opt := range w.ApprovalOptions {
			if dec, ok := parseApprovalDecision(opt); ok {
				ev.ApprovalOptions = append(ev.ApprovalOptions, dec)
			}
		}
	}
	if len(w.Commands) > 0 {
		ev.Commands = make([]agent.SlashCommand, 0, len(w.Commands))
		for _, c := range w.Commands {
			ev.Commands = append(ev.Commands, agent.SlashCommand{
				Name:        c.Name,
				Description: c.Description,
				InputHint:   c.InputHint,
			})
		}
	}
	return ev, true
}

func parseEventKind(s string) (agent.EventKind, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "session":
		return agent.EventSession, true
	case "thinking":
		return agent.EventThinking, true
	case "text":
		return agent.EventText, true
	case "tool_start":
		return agent.EventToolStart, true
	case "tool_update":
		return agent.EventToolUpdate, true
	case "tool_end":
		return agent.EventToolEnd, true
	case "plan":
		return agent.EventPlan, true
	case "questions":
		return agent.EventQuestions, true
	case "usage":
		return agent.EventUsage, true
	case "status":
		return agent.EventStatus, true
	case "approval":
		return agent.EventApproval, true
	case "log":
		return agent.EventLog, true
	case "done":
		return agent.EventDone, true
	case "error":
		return agent.EventError, true
	case "turn_completed":
		return agent.EventTurnCompleted, true
	case "commands":
		return agent.EventCommands, true
	case "session_info":
		return agent.EventSessionInfo, true
	case "suggestions":
		return agent.EventSuggestions, true
	case "tool_discard":
		return agent.EventToolDiscard, true
	case "goal_fallback":
		return agent.EventGoalFallback, true
	default:
		return 0, false
	}
}

func approvalDecisionWire(d agent.ApprovalDecision) string {
	switch d {
	case agent.ApprovalAllowAlways:
		return "allow_always"
	case agent.ApprovalDeny:
		return "deny"
	default:
		return "allow_once"
	}
}

func parseApprovalDecision(s string) (agent.ApprovalDecision, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "allow_once":
		return agent.ApprovalAllowOnce, true
	case "allow_always":
		return agent.ApprovalAllowAlways, true
	case "deny":
		return agent.ApprovalDeny, true
	default:
		return 0, false
	}
}

func parseAuthState(s string) agent.AuthState {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "authenticated", "signed_in", "ok":
		return agent.AuthStateAuthenticated
	case "unauthenticated", "signed_out":
		return agent.AuthStateUnauthenticated
	default:
		return agent.AuthStateUnknown
	}
}

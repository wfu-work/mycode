package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

// ProviderDescriptor is the single source of truth describing one Coding Agent
// across CLI discovery, models, permissions, UI chrome, and headless remote snapshots.
type ProviderDescriptor struct {
	ID              Provider
	PluginID        string // Empty for built-in providers; set for external .mcpkg plugins
	BuiltIn         bool
	Core            bool // True for permanently built-in Top 3 (claude, codex, antigravity)
	Name            string
	Label           string
	DescKey         string             // Optional host i18n key for built-ins
	Description     sdui.LocalizedText // Localized description for plugin providers
	Binary          string
	SortOrder       int
	BrandSVG        string // Inline SVG artwork (from plugin .mcpkg or manifest)
	BrandMonochrome bool
	Capabilities    plugin.AgentCapabilities
	DefaultModels   []ModelChoice
	Permissions     []PermissionOption
	InstallSpec     *plugin.InstallRecipe
	UpdateSpec      *plugin.UpdateRecipe
	AuthProbe       *plugin.AuthProbeSpec
}

// AgentProvider is the unified contract implemented by Core built-in agents (L0),
// zero-binary declarative ACP plugins (acp_spec), and out-of-process Sidecar plugins.
type AgentProvider interface {
	Descriptor() ProviderDescriptor
	DetectCLI(ctx context.Context, resolve func(string) (string, error)) (CLIStatus, error)
	ProbeAuth(ctx context.Context) (AuthStatus, error)
	DefaultModels() []ModelChoice
	UsesWorkspaceModels() bool
	FetchModels(ctx context.Context, cli CLIStatus, workDir string) ([]ModelChoice, error)
	ListSlashCommands(ctx context.Context, cli CLIStatus, workDir, sessionID string) ([]SlashCommand, error)
	PermissionChoices() []PermissionOption
	NormalizePermissionMode(mode PermissionMode) PermissionMode
	BuildInteractiveCommand(req RunRequest, cli CLIStatus, resolvePath bool) (InteractiveSpec, error)
	Start(ctx context.Context, cli CLIStatus, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	ProbeQuota(ctx context.Context, cli CLIStatus) (Quota, error)
}

// pooledStarter is optionally implemented by in-package providers (Core ACP and
// declarative acp_spec drivers) so ExecRunner shares its persistent ACP pool.
type pooledStarter interface {
	startWithPool(ctx context.Context, pool *acpSessionPool, cli CLIStatus, req RunRequest, onEvent func(Event)) (*RunHandle, error)
}

// threadCloser is optionally implemented by providers that keep per-thread subprocess state.
type threadCloser interface {
	CloseThread(threadID string)
}

// acpSessionCapable marks providers that use MyCode's standard ACP CLI session protocol.
type acpSessionCapable interface {
	usesACPSessionProtocol() bool
}

// ProviderRegistry is a thread-safe dynamic registry of Coding Agent providers.
type ProviderRegistry struct {
	mu        sync.RWMutex
	providers map[Provider]AgentProvider
	nextSubID int
	listeners map[int]func()
}

// NewProviderRegistry creates an empty ProviderRegistry.
func NewProviderRegistry() *ProviderRegistry {
	return &ProviderRegistry{
		providers: make(map[Provider]AgentProvider),
		listeners: make(map[int]func()),
	}
}

// NewCoreRegistry creates a ProviderRegistry containing ONLY MyCode's
// permanently retained Core Top-3 built-in agents (claude, codex, antigravity).
// All 16 migrated long-tail agents are supplied dynamically via .mcpkg plugins.
func NewCoreRegistry() *ProviderRegistry {
	r := NewProviderRegistry()
	registerCoreBuiltinProviders(r)
	return r
}

// NewDefaultRegistry creates a fresh ProviderRegistry pre-seeded with Core Top-3 built-in providers.
func NewDefaultRegistry() *ProviderRegistry {
	return NewCoreRegistry()
}

var (
	defaultRegMu sync.Mutex
	defaultReg   atomic.Pointer[ProviderRegistry]
)

// DefaultRegistry returns the process-wide shared ProviderRegistry pre-seeded
// with Core Top-3 built-ins. Call SetDefaultRegistry at process startup so any
// legacy package-level helper resolves against the same registry instance as
// Desktop App, headless core.Engine, and PluginHost.
func DefaultRegistry() *ProviderRegistry {
	if r := defaultReg.Load(); r != nil {
		return r
	}
	defaultRegMu.Lock()
	defer defaultRegMu.Unlock()
	if r := defaultReg.Load(); r != nil {
		return r
	}
	r := NewDefaultRegistry()
	defaultReg.Store(r)
	return r
}

// SetDefaultRegistry binds the process-wide default ProviderRegistry used by
// legacy package-level helper functions and returns the previously active
// registry (may be nil). Passing nil resets to a fresh Core registry on next access.
func SetDefaultRegistry(r *ProviderRegistry) *ProviderRegistry {
	defaultRegMu.Lock()
	defer defaultRegMu.Unlock()
	return defaultReg.Swap(r)
}

// Register adds or replaces an AgentProvider in the registry and notifies subscribers.
func (r *ProviderRegistry) Register(p AgentProvider) error {
	if r == nil || p == nil {
		return errors.New("agent: provider is nil")
	}
	desc := p.Descriptor()
	id := Provider(strings.TrimSpace(string(desc.ID)))
	if id == "" {
		return errors.New("agent: provider descriptor ID is required")
	}
	r.mu.Lock()
	r.providers[id] = p
	listeners := r.snapshotListenersLocked()
	r.mu.Unlock()

	notifyRegistryListeners(listeners)
	return nil
}

// Unregister removes provider id from the registry and notifies subscribers.
func (r *ProviderRegistry) Unregister(id Provider) {
	if r == nil || id == "" {
		return
	}
	r.mu.Lock()
	_, existed := r.providers[id]
	delete(r.providers, id)
	var listeners []func()
	if existed {
		listeners = r.snapshotListenersLocked()
	}
	r.mu.Unlock()

	if existed {
		notifyRegistryListeners(listeners)
	}
}

// SyncPluginProviders atomically removes providers owned by removePluginIDs and
// registers all valid providers in register, notifying subscribers at most once.
func (r *ProviderRegistry) SyncPluginProviders(removePluginIDs []string, register []AgentProvider) []error {
	notify, errs := r.SyncPluginProvidersDeferred(removePluginIDs, register)
	if notify != nil {
		notify()
	}
	return errs
}

// SyncPluginProvidersDeferred atomically applies provider removals and additions
// under the registry lock and returns an optional notify callback so callers can
// invoke registry subscribers after releasing their own mutexes.
func (r *ProviderRegistry) SyncPluginProvidersDeferred(removePluginIDs []string, register []AgentProvider) (func(), []error) {
	if r == nil {
		return nil, nil
	}
	removeSet := make(map[string]struct{}, len(removePluginIDs))
	for _, pid := range removePluginIDs {
		if trimmed := strings.TrimSpace(pid); trimmed != "" {
			removeSet[trimmed] = struct{}{}
		}
	}

	var errs []error
	r.mu.Lock()
	changed := false
	if len(removeSet) > 0 {
		for id, p := range r.providers {
			if _, drop := removeSet[p.Descriptor().PluginID]; drop {
				delete(r.providers, id)
				changed = true
			}
		}
	}
	for _, p := range register {
		if p == nil {
			errs = append(errs, errors.New("agent: provider is nil"))
			continue
		}
		desc := p.Descriptor()
		id := Provider(strings.TrimSpace(string(desc.ID)))
		if id == "" {
			errs = append(errs, errors.New("agent: provider descriptor ID is required"))
			continue
		}
		r.providers[id] = p
		changed = true
	}
	var listeners []func()
	if changed {
		listeners = r.snapshotListenersLocked()
	}
	r.mu.Unlock()

	if len(listeners) == 0 {
		return nil, errs
	}
	return func() {
		notifyRegistryListeners(listeners)
	}, errs
}

// UnregisterByPlugin removes all providers owned by pluginID and notifies subscribers.
func (r *ProviderRegistry) UnregisterByPlugin(pluginID string) {
	if r == nil || strings.TrimSpace(pluginID) == "" {
		return
	}
	r.mu.Lock()
	removed := false
	for id, p := range r.providers {
		if p.Descriptor().PluginID == pluginID {
			delete(r.providers, id)
			removed = true
		}
	}
	var listeners []func()
	if removed {
		listeners = r.snapshotListenersLocked()
	}
	r.mu.Unlock()

	if removed {
		notifyRegistryListeners(listeners)
	}
}

// Get looks up a registered AgentProvider by ID.
func (r *ProviderRegistry) Get(id Provider) (AgentProvider, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	p, ok := r.providers[id]
	r.mu.RUnlock()
	return p, ok
}

// List returns all registered AgentProviders sorted deterministically by SortOrder then ID.
func (r *ProviderRegistry) List() []AgentProvider {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := make([]AgentProvider, 0, len(r.providers))
	for _, p := range r.providers {
		out = append(out, p)
	}
	r.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		di, dj := out[i].Descriptor(), out[j].Descriptor()
		if di.SortOrder != dj.SortOrder {
			return di.SortOrder < dj.SortOrder
		}
		return di.ID < dj.ID
	})
	return out
}

// Descriptors returns sorted ProviderDescriptors for all registered providers.
func (r *ProviderRegistry) Descriptors() []ProviderDescriptor {
	list := r.List()
	out := make([]ProviderDescriptor, len(list))
	for i, p := range list {
		out[i] = p.Descriptor()
	}
	return out
}

// Subscribe registers fn to run whenever providers are added or removed.
// Call the returned function to unsubscribe.
func (r *ProviderRegistry) Subscribe(fn func()) func() {
	if r == nil || fn == nil {
		return func() {}
	}
	r.mu.Lock()
	r.nextSubID++
	id := r.nextSubID
	r.listeners[id] = fn
	r.mu.Unlock()

	return func() {
		r.mu.Lock()
		delete(r.listeners, id)
		r.mu.Unlock()
	}
}

// DetectLocalCLIs probes all providers currently registered in r using the host PATH and WSL.
func (r *ProviderRegistry) DetectLocalCLIs(ctx context.Context) map[Provider]CLIStatus {
	return r.DetectCLIs(ctx, ResolveCLI, func() map[Provider]CLIStatus {
		return detectWSLCLIs(ctx)
	})
}

// BinaryName returns the executable name for id from r, falling back to Core
// built-in names and official migrated agent metadata.
func (r *ProviderRegistry) BinaryName(id Provider) string {
	if prov, ok := r.Get(id); ok {
		if bin := strings.TrimSpace(prov.Descriptor().Binary); bin != "" {
			return bin
		}
	}
	return builtinBinaryName(id)
}

// DefaultModels returns the fallback model catalog for id from r.
func (r *ProviderRegistry) DefaultModels(id Provider) []ModelChoice {
	if prov, ok := r.Get(id); ok {
		return prov.DefaultModels()
	}
	return builtinDefaultModels(id)
}

// UsesWorkspaceModels reports whether id discovers models per workspace directory.
func (r *ProviderRegistry) UsesWorkspaceModels(id Provider) bool {
	if prov, ok := r.Get(id); ok {
		return prov.UsesWorkspaceModels()
	}
	return builtinUsesWorkspaceModels(id)
}

// FetchModels probes dynamic model choices for cli in workDir via r.
func (r *ProviderRegistry) FetchModels(ctx context.Context, cli CLIStatus, workDir string) ([]ModelChoice, error) {
	if prov, ok := r.Get(cli.Provider); ok {
		return prov.FetchModels(ctx, cli, workDir)
	}
	return builtinFetchWorkspaceModels(ctx, cli.Provider, cli.Path, workDir)
}

// PermissionChoices returns the selectable permission options for id from r.
func (r *ProviderRegistry) PermissionChoices(id Provider) []PermissionOption {
	if prov, ok := r.Get(id); ok {
		return prov.PermissionChoices()
	}
	return builtinPermissionChoices(id)
}

// DefaultPermissionMode returns the default permission mode for id from r.
func (r *ProviderRegistry) DefaultPermissionMode(id Provider) PermissionMode {
	if choices := r.PermissionChoices(id); len(choices) > 0 {
		return choices[0].ID
	}
	return ModeAsk
}

// NormalizePermissionMode maps mode to a valid permission option for id via r.
func (r *ProviderRegistry) NormalizePermissionMode(id Provider, mode PermissionMode) PermissionMode {
	if prov, ok := r.Get(id); ok {
		return prov.NormalizePermissionMode(mode)
	}
	return builtinNormalizePermissionMode(id, mode)
}

// PermissionOptionFor returns the normalized PermissionOption metadata for id via r.
func (r *ProviderRegistry) PermissionOptionFor(id Provider, mode PermissionMode) PermissionOption {
	norm := r.NormalizePermissionMode(id, mode)
	for _, opt := range r.PermissionChoices(id) {
		if opt.ID == norm {
			return opt
		}
	}
	return PermissionOption{ID: norm, LabelKey: "perm.claude.default"}
}

// ProbeAuth executes a fast offline credential check for id via r.
func (r *ProviderRegistry) ProbeAuth(ctx context.Context, id Provider) AuthStatus {
	if prov, ok := r.Get(id); ok {
		if st, err := prov.ProbeAuth(ctx); err == nil {
			return st
		}
	}
	home, _ := os.UserHomeDir()
	return probeAuthStatusWithEnv(id, home, os.Getenv)
}

// SupportsQuota reports whether id advertises account quota telemetry in r.
func (r *ProviderRegistry) SupportsQuota(id Provider) bool {
	if prov, ok := r.Get(id); ok {
		return prov.Descriptor().Capabilities.SupportsQuota
	}
	return (quotaSource{}).quotaReader(CLIStatus{Provider: id}) != nil
}

// ReadQuota fetches subscription/balance telemetry for cli via r.
func (r *ProviderRegistry) ReadQuota(ctx context.Context, cli CLIStatus) (Quota, error) {
	if prov, ok := r.Get(cli.Provider); ok {
		if !prov.Descriptor().Capabilities.SupportsQuota {
			return Quota{}, ErrQuotaUnavailable
		}
		return prov.ProbeQuota(ctx, cli)
	}
	return builtinReadQuota(ctx, cli)
}

// BuildInteractiveCommand constructs the interactive TUI argv for req via r.
func (r *ProviderRegistry) BuildInteractiveCommand(req RunRequest, cli CLIStatus, resolvePath bool) (InteractiveSpec, error) {
	if prov, ok := r.Get(req.Provider); ok {
		return prov.BuildInteractiveCommand(req, cli, resolvePath)
	}
	return builtinBuildInteractiveCommand(req, cli, resolvePath)
}

// ResolveInstallPlan chooses the best local non-interactive install command for id via r.
func (r *ProviderRegistry) ResolveInstallPlan(id Provider, lookPath func(string) (string, error)) (UpdatePlan, error) {
	return resolveInstallPlanForOSWithRegistry(r, id, runtime.GOOS, lookPath)
}

// InstallCommandPreview returns a copyable install command preview for id via r.
func (r *ProviderRegistry) InstallCommandPreview(id Provider, lookPath func(string) (string, error)) string {
	return installCommandPreviewForOSWithRegistry(r, id, runtime.GOOS, lookPath)
}

// DetectCLIs probes all providers currently registered in r.
func (r *ProviderRegistry) DetectCLIs(ctx context.Context, resolve func(string) (string, error), probeWSL func() map[Provider]CLIStatus) map[Provider]CLIStatus {
	list := r.List()
	out := make(map[Provider]CLIStatus, len(list))
	missing := false
	for _, p := range list {
		desc := p.Descriptor()
		st, err := p.DetectCLI(ctx, resolve)
		if err != nil {
			st = CLIStatus{Provider: desc.ID, Binary: desc.Binary, Installed: false}
		}
		if st.Provider == "" {
			st.Provider = desc.ID
		}
		if st.Binary == "" {
			st.Binary = desc.Binary
		}
		out[desc.ID] = st
		missing = missing || !st.Installed
	}
	if missing && probeWSL != nil {
		for provider, status := range probeWSL() {
			if cur, exists := out[provider]; exists && !cur.Installed {
				out[provider] = status
			}
		}
	}
	return out
}

func (r *ProviderRegistry) snapshotListenersLocked() []func() {
	if len(r.listeners) == 0 {
		return nil
	}
	out := make([]func(), 0, len(r.listeners))
	for _, fn := range r.listeners {
		out = append(out, fn)
	}
	return out
}

func notifyRegistryListeners(listeners []func()) {
	for _, fn := range listeners {
		fn()
	}
}

// ConvertModelSpecs converts wire plugin.ModelChoiceSpec entries to agent.ModelChoice.
func ConvertModelSpecs(specs []plugin.ModelChoiceSpec, defaultIcon string) []ModelChoice {
	if len(specs) == 0 {
		return []ModelChoice{{Label: "Default (CLI)", IconKind: defaultIcon}}
	}
	out := make([]ModelChoice, 0, len(specs))
	for _, sp := range specs {
		icon := sp.IconKind
		if icon == "" {
			icon = defaultIcon
		}
		var efforts []EffortOption
		for _, ef := range sp.Efforts {
			efforts = append(efforts, EffortOption{
				Level:   ef.Level,
				Label:   ef.Label,
				ModelID: ef.ModelID,
			})
		}
		out = append(out, ModelChoice{
			ID:              sp.ID,
			Label:           sp.Label,
			TokenMultiplier: sp.TokenMultiplier,
			IconKind:        icon,
			DefaultEffort:   sp.DefaultEffort,
			Efforts:         efforts,
		})
	}
	return out
}

// ConvertPermissionSpecs converts wire plugin.PermissionChoiceSpec entries to agent.PermissionOption.
func ConvertPermissionSpecs(specs []plugin.PermissionChoiceSpec) []PermissionOption {
	if len(specs) == 0 {
		return []PermissionOption{
			{ID: ModeAsk, LabelKey: "model.default", DescKey: "perm.cli.defaultDesc"},
		}
	}
	out := make([]PermissionOption, 0, len(specs))
	for _, sp := range specs {
		out = append(out, PermissionOption{
			ID:        PermissionMode(sp.ID),
			FlagHint:  sp.FlagHint,
			LabelKey:  sp.LabelKey,
			DescKey:   sp.DescKey,
			LabelText: sp.Label,
			DescText:  sp.Description,
			Danger:    sp.Danger,
		})
	}
	return out
}

// ProbeAuthFromSpec executes a fast offline credential check driven by plugin.AuthProbeSpec.
func ProbeAuthFromSpec(p Provider, spec *plugin.AuthProbeSpec, home string, getenv func(string) string) AuthStatus {
	if spec == nil {
		return AuthStatus{Provider: p, State: AuthStateUnknown}
	}
	if getenv != nil {
		for _, k := range spec.EnvKeys {
			if strings.TrimSpace(getenv(k)) != "" {
				return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: k}
			}
		}
	}
	for _, f := range spec.Files {
		candidate := strings.TrimSpace(f)
		if candidate == "" {
			continue
		}
		if strings.HasPrefix(candidate, "~/") && home != "" {
			candidate = fmt.Sprintf("%s/%s", strings.TrimRight(home, "/\\"), candidate[2:])
		}
		if nonEmptyRegularFile(candidate) {
			return AuthStatus{Provider: p, State: AuthStateAuthenticated, Source: f}
		}
	}
	return AuthStatus{Provider: p, State: AuthStateUnauthenticated}
}

// BuildInteractiveFromSpec builds an InteractiveSpec from declarative plugin.InteractiveFlagSpec.
func BuildInteractiveFromSpec(spec *plugin.InteractiveFlagSpec, bin string, req RunRequest, cli CLIStatus, resolvePath bool, normMode func(PermissionMode) PermissionMode) (InteractiveSpec, error) {
	execBin := bin
	if cli.InWSL() {
		execBin = cli.Path
	} else if resolvePath {
		p, err := ResolveCLI(bin)
		if err != nil {
			return InteractiveSpec{}, err
		}
		execBin = p
	}
	var args []string
	var env []string
	if spec != nil {
		args = append(args, spec.BaseArgs...)
		env = append(env, spec.ExtraEnv...)
		if req.SessionID != "" && spec.ResumeFlag != "" {
			args = append(args, spec.ResumeFlag, req.SessionID)
		}
		model := strings.TrimSpace(req.Model)
		effort := strings.TrimSpace(req.Effort)
		if model != "" && spec.ModelFlag != "" {
			mVal := model
			if effort != "" && spec.EffortInModel != "" {
				mVal += spec.EffortInModel + effort
			}
			args = append(args, spec.ModelFlag, mVal)
		}
		if effort != "" && spec.EffortFlag != "" && spec.EffortInModel == "" {
			args = append(args, spec.EffortFlag, effort)
		}
		if spec.AddDirFlag != "" {
			for _, dir := range cleanUniqueDirs(req.AddDirs) {
				args = append(args, spec.AddDirFlag, dir)
			}
		}
		if normMode != nil {
			mode := string(normMode(req.Mode))
			if modeEnv := spec.ModeEnv[mode]; len(modeEnv) > 0 {
				env = append(env, modeEnv...)
			}
			if modeArgs := spec.ModeArgs[mode]; len(modeArgs) > 0 {
				args = append(args, modeArgs...)
			} else if spec.ModeFlag != "" {
				skip := false
				for _, sk := range spec.SkipModeValues {
					if mode == sk {
						skip = true
						break
					}
				}
				if mode != "" && !skip {
					args = append(args, spec.ModeFlag, mode)
				}
			}
		}
	}
	cmd := append([]string{execBin}, args...)
	display := bin
	if len(args) > 0 {
		display += " " + strings.Join(args, " ")
	}
	if cli.InWSL() {
		dir, err := cli.wsl.workDir(req.WorktreePath)
		if err != nil {
			return InteractiveSpec{}, err
		}
		cmd = cli.wsl.command(dir, cmd[0], cmd[1:]...)
		env = append(env, wslEnv(os.Getenv("WSLENV"), env))
	} else if resolvePath && runtime.GOOS == "windows" {
		var err error
		cmd, err = windowsInteractiveCommand(req.Provider, cmd)
		if err != nil {
			return InteractiveSpec{}, err
		}
	}
	return InteractiveSpec{
		Command: cmd,
		Display: display,
		Env:     env,
	}, nil
}

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"mycode/internal/contract/plugin"
)

// acpSpecProvider drives zero-binary `acp_spec` .mcpkg agent plugins using
// MyCode's built-in ACP session pool, WSL path translator, and Windows npm/bun launcher.
type acpSpecProvider struct {
	desc        ProviderDescriptor
	spec        plugin.AgentManifestSpec
	acpSpec     plugin.ACPSpec
	permissions []PermissionOption
	models      []ModelChoice
}

// NewACPSpecProvider constructs a declarative ACP AgentProvider from a plugin manifest.
func NewACPSpecProvider(pluginID string, spec plugin.AgentManifestSpec, brandSVG string) (AgentProvider, error) {
	if err := plugin.ValidateAgentSpec(spec, true); err != nil {
		return nil, err
	}
	pid := Provider(strings.TrimSpace(spec.ProviderID))
	name := strings.TrimSpace(spec.DisplayName)
	if name == "" {
		name = string(pid)
	}
	label := strings.TrimSpace(spec.Label)
	if label == "" {
		label = name
	}
	svg := strings.TrimSpace(brandSVG)
	if svg == "" {
		svg = strings.TrimSpace(spec.BrandSVG)
	}
	sortOrder := spec.SortOrder
	if sortOrder == 0 {
		sortOrder = 500
	}
	caps := spec.Capabilities
	caps.SupportsResume = true
	caps.SupportsSlashCmds = true

	models := ConvertModelSpecs(spec.DefaultModels, string(pid))
	perms := ConvertPermissionSpecs(spec.Permissions)

	desc := ProviderDescriptor{
		ID:              pid,
		PluginID:        pluginID,
		BuiltIn:         false,
		Core:            false,
		Name:            name,
		Label:           label,
		Description:     spec.Description,
		Binary:          strings.TrimSpace(spec.Binary),
		SortOrder:       sortOrder,
		BrandSVG:        svg,
		BrandMonochrome: spec.BrandMonochrome,
		Capabilities:    caps,
		DefaultModels:   models,
		Permissions:     perms,
		InstallSpec:     spec.Install,
		UpdateSpec:      spec.Update,
		AuthProbe:       spec.AuthProbe,
	}
	return &acpSpecProvider{
		desc:        desc,
		spec:        spec,
		acpSpec:     *spec.ACP,
		permissions: perms,
		models:      models,
	}, nil
}

func (p *acpSpecProvider) Descriptor() ProviderDescriptor { return p.desc }
func (p *acpSpecProvider) usesACPSessionProtocol() bool   { return true }
func (p *acpSpecProvider) UsesWorkspaceModels() bool      { return true }
func (p *acpSpecProvider) DefaultModels() []ModelChoice {
	return append([]ModelChoice(nil), p.models...)
}
func (p *acpSpecProvider) PermissionChoices() []PermissionOption {
	return append([]PermissionOption(nil), p.permissions...)
}

func (p *acpSpecProvider) DetectCLI(_ context.Context, resolve func(string) (string, error)) (CLIStatus, error) {
	if resolve == nil {
		resolve = ResolveCLI
	}
	bin := p.desc.Binary
	path, err := resolve(bin)
	return CLIStatus{
		Provider:  p.desc.ID,
		Binary:    bin,
		Installed: err == nil && path != "",
		Path:      path,
	}, nil
}

func (p *acpSpecProvider) ProbeAuth(_ context.Context) (AuthStatus, error) {
	home, _ := os.UserHomeDir()
	return ProbeAuthFromSpec(p.desc.ID, p.spec.AuthProbe, home, os.Getenv), nil
}

func (p *acpSpecProvider) NormalizePermissionMode(mode PermissionMode) PermissionMode {
	if mode == "" {
		if p.acpSpec.DefaultModeID != "" {
			return PermissionMode(p.acpSpec.DefaultModeID)
		}
		if len(p.permissions) > 0 {
			return p.permissions[0].ID
		}
		return ModeAsk
	}
	if mapped, ok := p.acpSpec.ModeMap[string(mode)]; ok && mapped != "" {
		return PermissionMode(mapped)
	}
	for _, opt := range p.permissions {
		if opt.ID == mode {
			return mode
		}
	}
	if p.acpSpec.DefaultModeID != "" {
		return PermissionMode(p.acpSpec.DefaultModeID)
	}
	if len(p.permissions) > 0 {
		return p.permissions[0].ID
	}
	return ModeAsk
}

func (p *acpSpecProvider) BuildInteractiveCommand(req RunRequest, cli CLIStatus, resolvePath bool) (InteractiveSpec, error) {
	spec, err := BuildInteractiveFromSpec(p.spec.Interactive, p.desc.Binary, req, cli, resolvePath, p.NormalizePermissionMode)
	if err != nil || !resolvePath || cli.InWSL() || runtime.GOOS != "windows" || p.acpSpec.WindowsNPMEntry == nil {
		return spec, err
	}
	// Use the same manifest launcher as non-interactive ACP. Passing a .cmd
	// wrapper to the terminal would reinterpret spaces and shell characters.
	bin, args, err := p.resolveCommand(spec.Command[0], spec.Command[1:])
	if err != nil {
		return InteractiveSpec{}, err
	}
	spec.Command = append([]string{bin}, args...)
	return spec, nil
}

func (p *acpSpecProvider) FetchModels(ctx context.Context, cli CLIStatus, workDir string) ([]ModelChoice, error) {
	binPath := cli.Path
	if binPath == "" {
		resolved, err := ResolveCLI(p.desc.Binary)
		if err != nil {
			return p.DefaultModels(), err
		}
		binPath = resolved
	}
	bin, args, err := p.resolveCommand(binPath, p.acpSpec.Args)
	if err != nil {
		return p.DefaultModels(), err
	}
	models, err := probeACPModelsInDir(ctx, bin, args, p.desc.ID, workDir, p.acpSpec.ExtraEnv, p.authMethodFunc())
	if err != nil {
		return p.DefaultModels(), err
	}
	return mergeModelChoices(p.desc.ID, string(p.desc.ID), models), nil
}

func (p *acpSpecProvider) ListSlashCommands(_ context.Context, _ CLIStatus, _, _ string) ([]SlashCommand, error) {
	// ACP providers advertise session slash commands dynamically via EventCommands during session setup.
	return nil, nil
}

func (p *acpSpecProvider) Start(ctx context.Context, cli CLIStatus, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	return p.startWithPool(ctx, nil, cli, req, onEvent)
}

func (p *acpSpecProvider) startWithPool(ctx context.Context, pool *acpSessionPool, cli CLIStatus, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	binPath := cli.Path
	if binPath == "" {
		var err error
		binPath, err = req.resolveCLI(p.desc.Binary)
		if err != nil {
			return nil, err
		}
	}
	bin, args, err := p.resolveCommand(binPath, p.acpSpec.Args)
	if err != nil {
		return nil, err
	}
	label := p.acpSpec.Label
	if label == "" {
		label = p.desc.Binary + " " + strings.Join(p.acpSpec.Args, " ")
	}
	normMode := p.NormalizePermissionMode(req.Mode)
	extraEnv := append([]string(nil), p.acpSpec.ExtraEnv...)
	if modeEnv := p.acpSpec.ModeEnv[string(normMode)]; len(modeEnv) > 0 {
		extraEnv = append(extraEnv, modeEnv...)
	}
	cfg := acpConfig{
		Label:          label,
		ProviderName:   p.desc.Label,
		Args:           args,
		ExtraEnv:       extraEnv,
		AuthMethod:     p.authMethodFunc(),
		ModePerTurn:    p.acpSpec.ModePerTurn,
		SendAddDirs:    p.acpSpec.SendAddDirs,
		FormatToolCall: formatToolCall,
	}
	if normMode != ModeAsk {
		cfg.ModeID = string(normMode)
		if p.acpSpec.ModePerTurn || normMode != PermissionMode(p.acpSpec.DefaultModeID) {
			cfg.ModePerTurn = true
		}
	}
	return startACPWithPool(ctx, pool, bin, cfg, req, onEvent)
}

func (p *acpSpecProvider) ProbeQuota(_ context.Context, _ CLIStatus) (Quota, error) {
	return Quota{}, ErrQuotaUnavailable
}

func (p *acpSpecProvider) authMethodFunc() func(json.RawMessage) (string, error) {
	method := strings.TrimSpace(p.acpSpec.AuthMethod)
	if method == "" {
		return nil
	}
	if method == "auto" {
		return func(raw json.RawMessage) (string, error) {
			var init struct {
				AuthMethods []struct {
					ID string `json:"id"`
				} `json:"authMethods"`
				Meta struct {
					DefaultAuthMethodID string `json:"defaultAuthMethodId"`
				} `json:"_meta"`
			}
			if err := json.Unmarshal(raw, &init); err != nil {
				return "", nil
			}
			if init.Meta.DefaultAuthMethodID != "" {
				return init.Meta.DefaultAuthMethodID, nil
			}
			if len(init.AuthMethods) > 0 {
				return init.AuthMethods[0].ID, nil
			}
			return "", nil
		}
	}
	return func(_ json.RawMessage) (string, error) {
		return method, nil
	}
}

func (p *acpSpecProvider) resolveCommand(binPath string, args []string) (string, []string, error) {
	winEntry := p.acpSpec.WindowsNPMEntry
	ext := strings.ToLower(filepath.Ext(binPath))
	if winEntry == nil || runtime.GOOS != "windows" || (ext != ".cmd" && ext != ".bat") {
		return binPath, args, nil
	}
	dir := filepath.Dir(binPath)
	script := filepath.Join(dir, "node_modules", filepath.FromSlash(winEntry.Package), filepath.FromSlash(winEntry.Entry))
	if info, err := os.Stat(script); err != nil || !info.Mode().IsRegular() {
		return "", nil, fmt.Errorf("%s launcher not found next to %s", p.desc.Binary, binPath)
	}
	runtimeName := winEntry.Runtime
	if runtimeName == "" {
		runtimeName = "node"
	}
	runtimePath := filepath.Join(dir, runtimeName+".exe")
	if info, err := os.Stat(runtimePath); err != nil || !info.Mode().IsRegular() {
		resolved, err := ResolveCLI(runtimeName)
		if err != nil {
			return "", nil, err
		}
		runtimePath = resolved
	}
	return runtimePath, append([]string{script}, args...), nil
}

func nonEmptyRegularFile(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Size() > 0
}

var _ AgentProvider = (*acpSpecProvider)(nil)
var _ pooledStarter = (*acpSpecProvider)(nil)
var _ acpSessionCapable = (*acpSpecProvider)(nil)
var _ = errors.Is

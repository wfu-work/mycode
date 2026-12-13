package mycodeui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// AgentUpdatePhase tracks the lifecycle of checking and updating one local CLI agent.
type AgentUpdatePhase int

const (
	AgentUpdateIdle AgentUpdatePhase = iota
	AgentUpdateChecking
	AgentUpdateUpToDate
	AgentUpdateAvailable
	AgentUpdateUpdating
	AgentUpdateUpdated
	AgentUpdateError
	AgentUpdateInstalling
	AgentUpdateInstalled
)

// AgentUpdateEntry holds per-provider version check state and live update logs.
type AgentUpdateEntry struct {
	Phase          AgentUpdatePhase
	CurrentVersion string
	LatestVersion  string
	InstallMethod  agent.InstallMethod
	ReleaseURL     string
	UpdatePlan     agent.UpdatePlan
	PlanError      string
	Logs           []string
	LogsOpen       bool
	ErrorMsg       string
	cancel         context.CancelFunc
}

const maxAgentUpdateLogLines = 80

func (a *App) agentUpdater() *agent.CLIUpdater {
	if a.AgentUpdater != nil {
		if a.AgentUpdater.Registry == nil {
			a.AgentUpdater.Registry = a.providerRegistry()
		}
		return a.AgentUpdater
	}
	return agent.NewCLIUpdaterWithRegistry(a.providerRegistry())
}

func (a *App) agentUpdateEntry(prov Provider) *AgentUpdateEntry {
	if a.AgentUpdates == nil {
		a.AgentUpdates = make(map[Provider]*AgentUpdateEntry, len(a.providerCatalog()))
	}
	entry := a.AgentUpdates[prov]
	if entry == nil {
		entry = &AgentUpdateEntry{}
		a.AgentUpdates[prov] = entry
	}
	return entry
}

func formatAgentVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, "v") || strings.HasPrefix(v, "V") {
		return "v" + v[1:]
	}
	return "v" + v
}

func agentInstallMethodLabel(m agent.InstallMethod) string {
	switch m {
	case agent.InstallMethodHomebrew, agent.InstallMethodHomebrewCask:
		return "Homebrew"
	case agent.InstallMethodNpm:
		return "npm"
	case agent.InstallMethodPnpm:
		return "pnpm"
	case agent.InstallMethodBun:
		return "Bun"
	case agent.InstallMethodYarn:
		return "Yarn"
	case agent.InstallMethodNative:
		return "Native"
	default:
		return ""
	}
}

func (a *App) closeAgentUpdates() {
	for _, entry := range a.AgentUpdates {
		if entry != nil && entry.cancel != nil {
			entry.cancel()
			entry.cancel = nil
		}
	}
}

// StartAutoAgentUpdateCheck runs a single quiet background check for installed
// local CLI agents shortly after launch when auto-updates are enabled.
func (a *App) StartAutoAgentUpdateCheck() {
	if a.DisableAutoUpdate {
		return
	}
	go func() {
		time.Sleep(4 * time.Second)
		a.runOnUI(func() {
			if a.DisableAutoUpdate {
				return
			}
			a.CheckAgentUpdates(false)
		})
	}()
}

// OpenAgentSettingsAndCheckUpdates opens Settings directly to the Agents tab
// and triggers a manual update check for all installed CLI agents.
func (a *App) OpenAgentSettingsAndCheckUpdates() {
	a.SettingsSection = settingsSecAgents
	a.OpenSettings()
	a.CheckAgentUpdates(true)
	a.Sync()
}

// CheckAgentUpdates checks all installed local CLI coding agents for newer
// versions in parallel off the UI thread.
func (a *App) CheckAgentUpdates(manual bool) {
	if manual {
		a.agentUpdateChecked = true
	}
	if a.CLIStatus == nil {
		reg := a.providerRegistry()
		if a.Win != nil {
			go func() {
				agent.HydrateShellPATH()
				status := reg.DetectLocalCLIs(context.Background())
				a.runOnUI(func() {
					a.applyCLIStatus(status)
					a.checkInstalledAgentsNow(manual)
				})
			}()
			return
		}
		a.applyCLIStatus(reg.DetectLocalCLIs(context.Background()))
	}
	a.checkInstalledAgentsNow(manual)
}

func (a *App) checkInstalledAgentsNow(manual bool) {
	a.agentUpdateChecked = true
	for _, m := range a.providerCatalog() {
		if known, installed := a.isCLIInstalled(m.Provider); known && installed {
			a.CheckAgentUpdate(m.Provider, manual)
		}
	}
}

// CheckAgentUpdate probes one provider's installed version and checks upstream
// for a newer release without blocking the UI frame.
func (a *App) CheckAgentUpdate(prov Provider, manual bool) {
	st, ok := a.CLIStatus[agent.Provider(prov)]
	if !ok || !st.Installed || st.InWSL() || strings.TrimSpace(st.Path) == "" {
		return
	}
	entry := a.agentUpdateEntry(prov)
	if entry.Phase == AgentUpdateChecking || entry.Phase == AgentUpdateUpdating || entry.Phase == AgentUpdateInstalling {
		return
	}

	prevVer := entry.CurrentVersion
	entry.Phase = AgentUpdateChecking
	entry.ErrorMsg = ""
	a.markSettings()
	a.markSidebar()
	u := a.agentUpdater()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		info := u.CheckProvider(ctx, st)
		a.runOnUI(func() {
			cur := a.agentUpdateEntry(prov)
			if cur.Phase == AgentUpdateUpdating || cur.Phase == AgentUpdateInstalling {
				return
			}
			if info.CurrentVersion != "" {
				cur.CurrentVersion = info.CurrentVersion
			} else if cur.CurrentVersion == "" {
				cur.CurrentVersion = prevVer
			}
			if info.InstallMethod != "" {
				cur.InstallMethod = info.InstallMethod
			}
			if info.UpdatePlan.Command != "" {
				cur.UpdatePlan = info.UpdatePlan
				cur.PlanError = ""
			} else if info.PlanError != "" {
				cur.PlanError = info.PlanError
			}
			if info.ReleaseURL != "" {
				cur.ReleaseURL = info.ReleaseURL
			}
			if info.CheckError != "" {
				if manual {
					cur.Phase = AgentUpdateError
					cur.ErrorMsg = info.CheckError
				} else {
					cur.Phase = AgentUpdateIdle
				}
				return
			}
			cur.LatestVersion = info.LatestVersion
			cur.ErrorMsg = ""
			if info.UpdateAvailable {
				cur.Phase = AgentUpdateAvailable
			} else {
				cur.Phase = AgentUpdateUpToDate
			}
		})
	}()
}

// UpdateAgent runs the resolved in-place upgrade command for prov in a
// background goroutine, streaming output lines and refreshing CLI state upon
// completion.
func (a *App) UpdateAgent(prov Provider) {
	st, ok := a.CLIStatus[agent.Provider(prov)]
	if !ok || !st.Installed || st.InWSL() || strings.TrimSpace(st.Path) == "" {
		return
	}
	entry := a.agentUpdateEntry(prov)
	if entry.Phase == AgentUpdateUpdating || entry.Phase == AgentUpdateInstalling {
		return
	}

	u := a.agentUpdater()
	plan := entry.UpdatePlan
	if strings.TrimSpace(plan.Command) == "" {
		method := entry.InstallMethod
		if method == "" {
			method = agent.DetectInstallMethod(st.Path)
		}
		var err error
		plan, err = agent.ResolveUpdatePlan(agent.Provider(prov), st.Path, method, u.LookPath)
		if err != nil {
			entry.Phase = AgentUpdateError
			entry.ErrorMsg = err.Error()
			entry.PlanError = err.Error()
			a.markSettings()
			a.markSidebar()
			return
		}
		entry.UpdatePlan = plan
		entry.InstallMethod = method
		entry.PlanError = ""
	}

	if entry.cancel != nil {
		entry.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	entry.cancel = cancel
	entry.Phase = AgentUpdateUpdating
	entry.ErrorMsg = ""
	entry.Logs = nil
	if plan.DisplayCommand != "" {
		entry.Logs = append(entry.Logs, "$ "+plan.DisplayCommand)
	}
	entry.LogsOpen = true
	a.markSettings()
	a.markSidebar()

	agentName := a.modelLabelFor(prov)
	go func() {
		runErr := u.RunUpdate(ctx, plan, func(line string) {
			a.runOnUI(func() {
				cur := a.agentUpdateEntry(prov)
				if len(cur.Logs) >= maxAgentUpdateLogLines {
					cur.Logs = append(cur.Logs[1:], line)
				} else {
					cur.Logs = append(cur.Logs, line)
				}
			})
		})

		if runErr != nil {
			a.runOnUI(func() {
				cur := a.agentUpdateEntry(prov)
				cur.cancel = nil
				if errors.Is(runErr, context.Canceled) {
					if cur.LatestVersion != "" && agent.IsNewerVersion(cur.CurrentVersion, cur.LatestVersion) {
						cur.Phase = AgentUpdateAvailable
					} else {
						cur.Phase = AgentUpdateIdle
					}
					return
				}
				cur.Phase = AgentUpdateError
				cur.ErrorMsg = runErr.Error()
				cur.LogsOpen = true
				a.toast(a.tf("toast.agentUpdateFailed", map[string]any{
					"agent": agentName,
					"err":   runErr.Error(),
				}))
			})
			return
		}

		// Re-detect binary path on live runs (e.g. if a package manager relinked
		// the shim), then probe the newly installed version.
		binPath := st.Path
		var refreshedCLI map[agent.Provider]agent.CLIStatus
		if u.RunUpdateFn == nil {
			agent.HydrateShellPATH()
			refreshedCLI = a.providerRegistry().DetectLocalCLIs(context.Background())
			if next, ok := refreshedCLI[agent.Provider(prov)]; ok && next.Installed && next.Path != "" {
				binPath = next.Path
			}
		}
		probeCtx, probeCancel := context.WithTimeout(context.Background(), 8*time.Second)
		newVer, _ := u.ProbeInstalledVersion(probeCtx, agent.Provider(prov), binPath)
		probeCancel()

		a.runOnUI(func() {
			if refreshedCLI != nil {
				a.applyCLIStatus(refreshedCLI)
			}
			cur := a.agentUpdateEntry(prov)
			cur.cancel = nil
			if newVer != "" {
				cur.CurrentVersion = newVer
			} else if cur.LatestVersion != "" {
				cur.CurrentVersion = cur.LatestVersion
			}
			cur.ErrorMsg = ""
			cur.Phase = AgentUpdateUpdated
			if a.Win != nil {
				a.refreshModelsAsync(prov, "")
			}
			verLabel := formatAgentVersion(cur.CurrentVersion)
			if verLabel == "" {
				verLabel = formatAgentVersion(cur.LatestVersion)
			}
			a.toast(a.tf("toast.agentUpdated", map[string]any{
				"agent":   agentName,
				"version": verLabel,
			}))
		})
	}()
}

// UpdateAllAgents starts in-place updates for all installed agents that
// currently report an available update.
func (a *App) UpdateAllAgents() {
	for _, prov := range a.availableAgentUpdates() {
		a.UpdateAgent(prov)
	}
}

// CancelAgentUpdate aborts an in-flight update or install command for prov.
func (a *App) CancelAgentUpdate(prov Provider) {
	entry := a.AgentUpdates[prov]
	if entry == nil {
		return
	}
	if entry.cancel != nil {
		entry.cancel()
		entry.cancel = nil
	}
}

// CancelAgentInstall aborts an in-flight installation command for prov.
func (a *App) CancelAgentInstall(prov Provider) {
	a.CancelAgentUpdate(prov)
}

// AgentInstallCommandPreview returns the shell command MyCode will run (or
// recommend copying) to install prov locally.
func (a *App) AgentInstallCommandPreview(prov Provider) string {
	return a.providerRegistry().InstallCommandPreview(agent.Provider(prov), a.agentUpdater().LookPath)
}

// InstallAgent runs the resolved vendor install script or package manager
// command for prov off the UI thread, streaming logs and re-detecting the
// installed binary, version, and auth state on completion.
func (a *App) InstallAgent(prov Provider) {
	if st, ok := a.CLIStatus[agent.Provider(prov)]; ok && st.Installed {
		return
	}
	entry := a.agentUpdateEntry(prov)
	if entry.Phase == AgentUpdateInstalling || entry.Phase == AgentUpdateUpdating {
		return
	}

	u := a.agentUpdater()
	plan, err := a.providerRegistry().ResolveInstallPlan(agent.Provider(prov), u.LookPath)
	if err != nil {
		entry.Phase = AgentUpdateError
		entry.ErrorMsg = err.Error()
		entry.PlanError = err.Error()
		entry.Logs = nil
		entry.LogsOpen = false
		a.markSettings()
		a.markSidebar()
		return
	}

	if entry.cancel != nil {
		entry.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	entry.cancel = cancel
	entry.Phase = AgentUpdateInstalling
	entry.ErrorMsg = ""
	entry.PlanError = ""
	entry.Logs = nil
	if plan.DisplayCommand != "" {
		entry.Logs = append(entry.Logs, "$ "+plan.DisplayCommand)
	}
	entry.LogsOpen = true
	a.markSettings()
	a.markSidebar()

	agentName := a.modelLabelFor(prov)
	go func() {
		runErr := u.RunUpdate(ctx, plan, func(line string) {
			a.runOnUI(func() {
				cur := a.agentUpdateEntry(prov)
				if len(cur.Logs) >= maxAgentUpdateLogLines {
					cur.Logs = append(cur.Logs[1:], line)
				} else {
					cur.Logs = append(cur.Logs, line)
				}
			})
		})

		if runErr != nil {
			a.runOnUI(func() {
				cur := a.agentUpdateEntry(prov)
				cur.cancel = nil
				if errors.Is(runErr, context.Canceled) {
					cur.Phase = AgentUpdateIdle
					return
				}
				cur.Phase = AgentUpdateError
				cur.ErrorMsg = runErr.Error()
				cur.LogsOpen = true
				a.toast(a.tf("toast.agentInstallFailed", map[string]any{
					"agent": agentName,
					"err":   runErr.Error(),
				}))
			})
			return
		}

		// Re-hydrate PATH after install because vendor scripts often create
		// new bin directories (e.g. ~/.local/bin or ~/.opencode/bin) that did
		// not exist when MyCode booted.
		var refreshedCLI map[agent.Provider]agent.CLIStatus
		if u.DetectCLIsFn != nil {
			refreshedCLI = u.DetectCLIsFn()
		} else if u.RunUpdateFn == nil {
			agent.HydrateShellPATH()
			refreshedCLI = a.providerRegistry().DetectLocalCLIs(context.Background())
		}

		next, detected := refreshedCLI[agent.Provider(prov)]
		if !detected || !next.Installed || strings.TrimSpace(next.Path) == "" {
			a.runOnUI(func() {
				if refreshedCLI != nil {
					a.applyCLIStatus(refreshedCLI)
				}
				cur := a.agentUpdateEntry(prov)
				cur.cancel = nil
				cur.Phase = AgentUpdateError
				cur.ErrorMsg = a.tf("settings.agents.installNotDetected", map[string]any{
					"cli": a.providerRegistry().BinaryName(agent.Provider(prov)),
				})
				cur.LogsOpen = true
				a.toast(a.tf("toast.agentInstallFailed", map[string]any{
					"agent": agentName,
					"err":   cur.ErrorMsg,
				}))
			})
			return
		}

		binPath := next.Path
		method := agent.DetectInstallMethod(binPath)
		updPlan, _ := agent.ResolveUpdatePlan(agent.Provider(prov), binPath, method, u.LookPath)
		probeCtx, probeCancel := context.WithTimeout(context.Background(), 8*time.Second)
		newVer, _ := u.ProbeInstalledVersion(probeCtx, agent.Provider(prov), binPath)
		probeCancel()

		var authStatus agent.AuthStatus
		var hasAuth bool
		if !next.InWSL() {
			if u.ProbeAuthFn != nil {
				authStatus = u.ProbeAuthFn(agent.Provider(prov))
				hasAuth = true
			} else if u.RunUpdateFn == nil {
				authStatus = a.providerRegistry().ProbeAuth(context.Background(), agent.Provider(prov))
				hasAuth = true
			}
		}

		a.runOnUI(func() {
			if refreshedCLI != nil {
				a.applyCLIStatus(refreshedCLI)
			}
			if hasAuth {
				if a.CLIAuth == nil {
					a.CLIAuth = make(map[agent.Provider]agent.AuthStatus)
				}
				a.CLIAuth[agent.Provider(prov)] = authStatus
			}
			if a.EnabledAgents == nil {
				a.EnabledAgents = make(map[Provider]bool)
			}
			a.EnabledAgents[prov] = true
			a.savePreferences()

			cur := a.agentUpdateEntry(prov)
			cur.cancel = nil
			cur.CurrentVersion = newVer
			cur.InstallMethod = method
			if updPlan.Command != "" {
				cur.UpdatePlan = updPlan
				cur.PlanError = ""
			}
			cur.ErrorMsg = ""
			cur.Phase = AgentUpdateInstalled
			if a.Win != nil {
				a.refreshModelsAsync(prov, "")
			}
			verLabel := formatAgentVersion(cur.CurrentVersion)
			if verLabel != "" {
				a.toast(a.tf("toast.agentInstalled", map[string]any{
					"agent":   agentName,
					"version": verLabel,
				}))
			} else {
				a.toast(a.tf("toast.agentInstalledNoVersion", map[string]any{
					"agent": agentName,
				}))
			}
		})
	}()
}

func (a *App) isAnyAgentChecking() bool {
	for _, entry := range a.AgentUpdates {
		if entry != nil && entry.Phase == AgentUpdateChecking {
			return true
		}
	}
	return false
}

func (a *App) availableAgentUpdates() []Provider {
	var out []Provider
	for _, m := range a.providerCatalog() {
		if a.CLIStatus[agent.Provider(m.Provider)].InWSL() {
			continue
		}
		entry := a.AgentUpdates[m.Provider]
		if entry != nil && entry.Phase == AgentUpdateAvailable {
			if known, installed := a.isCLIInstalled(m.Provider); known && installed {
				out = append(out, m.Provider)
			}
		}
	}
	return out
}

func (a *App) enabledAvailableAgentUpdates() []Provider {
	var out []Provider
	for _, prov := range a.availableAgentUpdates() {
		if a.EnabledAgents[prov] {
			out = append(out, prov)
		}
	}
	return out
}

func (a *App) updatingAgentProviders() []Provider {
	var out []Provider
	for _, m := range a.providerCatalog() {
		entry := a.AgentUpdates[m.Provider]
		if entry != nil && entry.Phase == AgentUpdateUpdating {
			out = append(out, m.Provider)
		}
	}
	return out
}

func (a *App) installingAgentProviders() []Provider {
	var out []Provider
	for _, m := range a.providerCatalog() {
		entry := a.AgentUpdates[m.Provider]
		if entry != nil && entry.Phase == AgentUpdateInstalling {
			out = append(out, m.Provider)
		}
	}
	return out
}

func (a *App) shouldShowSidebarAgentUpdatePill() bool {
	if a.shouldShowSidebarUpdatePill() {
		return false
	}
	return len(a.installingAgentProviders()) > 0 || len(a.updatingAgentProviders()) > 0 || len(a.enabledAvailableAgentUpdates()) > 0
}

// renderSidebarAgentUpdatePill draws a quiet clickable pill above the sidebar
// footer when one or more CLI agents are installing, updating, or have updates
// available. Clicking opens Settings -> Agents.
func (a *App) renderSidebarAgentUpdatePill(pal components.Palette) {
	if !a.shouldShowSidebarAgentUpdatePill() {
		return
	}

	installing := a.installingAgentProviders()
	updating := a.updatingAgentProviders()
	avail := a.enabledAvailableAgentUpdates()

	var label string
	isBusy := len(installing) > 0 || len(updating) > 0
	if len(installing) > 0 {
		if len(installing) == 1 {
			label = a.tf("settings.agents.sidebarInstallingOne", map[string]any{"agent": a.providerDisplayName(installing[0])})
		} else {
			label = a.tf("settings.agents.sidebarInstallingMany", map[string]any{"count": len(installing)})
		}
	} else if len(updating) > 0 {
		if len(updating) == 1 {
			label = a.tf("settings.agents.sidebarUpdatingOne", map[string]any{"agent": a.providerDisplayName(updating[0])})
		} else {
			label = a.tf("settings.agents.sidebarUpdatingMany", map[string]any{"count": len(updating)})
		}
	} else if len(avail) == 1 {
		prov := avail[0]
		ver := ""
		if entry := a.AgentUpdates[prov]; entry != nil {
			ver = formatAgentVersion(entry.LatestVersion)
		}
		label = a.tf("settings.agents.sidebarUpdateOne", map[string]any{
			"agent":   a.providerDisplayName(prov),
			"version": ver,
		})
	} else {
		label = a.tf("settings.agents.sidebarUpdateMany", map[string]any{"count": len(avail)})
	}

	ui.Box().Key("sidebar-agent-update-wrap").Style(s.Width(s.Fill), s.Padding(0, 10, 6, 10), s.NoShrink(true)).Children(func() {
		btn := ui.ButtonBase().Key("sidebar-agent-update-pill").
			Label(label).
			Style(
				s.Width(s.Fill),
				s.Padding(7, 10),
				s.Radius(10),
				s.Background(pal.Surface),
				s.BorderWidth(1),
				s.BorderColor(pal.Border),
				s.Justify(s.SpaceBetween),
				s.Align(s.Center),
				s.Gap(8),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)),
				components.HoverTransition,
				components.PressScale(0.98),
			).
			OnClick(func() {
				a.SettingsSection = settingsSecAgents
				a.OpenSettings()
				a.Sync()
			})
		btn.Children(func() {
			ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
				if isBusy {
					ui.Spinner().Style(s.FontSize(11), s.TextColor(pal.TextSecondary))
				} else {
					ui.Box().Style(s.Width(7), s.Height(7), s.Radius(components.RadiusPill), s.Background(pal.Success), s.NoShrink(true))
				}
				ui.Text(label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			})
			ui.Icon(icons.chevronR).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
		})
	})
}

func providerShortName(p Provider) string {
	if prov, ok := agent.DefaultRegistry().Get(agent.Provider(p)); ok {
		if name := strings.TrimSpace(prov.Descriptor().Name); name != "" {
			return name
		}
	}
	for _, m := range availableModels {
		if m.Provider == p {
			return m.Name
		}
	}
	return fmt.Sprintf("%s", p)
}

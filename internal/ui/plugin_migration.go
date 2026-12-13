package mycodeui

import (
	"context"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// LegacyAgentCandidate identifies a long-tail coding agent migrated out of Core
// that was referenced in legacy preferences/threads or detected on the local PATH.
type LegacyAgentCandidate struct {
	Provider     Provider
	PluginID     string
	DisplayName  string
	Binary       string
	InPrefs      bool
	HasHistory   bool
	CLIInstalled bool
	CatalogEntry *plugin.CatalogEntry
}

// DetectLegacyAgentMigration compares prefs + local PATH against the active
// ProviderRegistry and returns any of the 16 officially migrated agents that
// need plugin installation to restore full interactive functionality.
func DetectLegacyAgentMigration(
	prefs config.Preferences,
	reg *agent.ProviderRegistry,
	lookPath func(string) (string, error),
) []LegacyAgentCandidate {
	if reg == nil {
		reg = agent.DefaultRegistry()
	}
	prefEnabled := make(map[string]bool, len(prefs.EnabledAgents))
	for _, id := range prefs.EnabledAgents {
		prefEnabled[strings.TrimSpace(id)] = true
	}
	histProvs := make(map[string]bool)
	for _, th := range prefs.Threads {
		if pid := strings.TrimSpace(th.Provider); pid != "" {
			histProvs[pid] = true
		}
	}

	var out []LegacyAgentCandidate
	for _, mig := range agent.OfficialMigratedAgents() {
		if _, registered := reg.Get(mig.Provider); registered {
			continue
		}
		inPrefs := prefEnabled[string(mig.Provider)]
		hasHist := histProvs[string(mig.Provider)]
		cliFound := false
		if lookPath != nil && mig.Binary != "" {
			if p, err := lookPath(mig.Binary); err == nil && p != "" {
				cliFound = true
			}
		}
		if !inPrefs && !hasHist && !cliFound {
			continue
		}
		out = append(out, LegacyAgentCandidate{
			Provider:     Provider(mig.Provider),
			PluginID:     mig.PluginID,
			DisplayName:  mig.DisplayName,
			Binary:       mig.Binary,
			InPrefs:      inPrefs,
			HasHistory:   hasHist,
			CLIInstalled: cliFound,
		})
	}
	return out
}

// RefreshLegacyMigration synchronously refreshes detected migrated agent candidates
// (used in headless tests and after plugin install/uninstall transitions).
func (a *App) RefreshLegacyMigration(lookPath func(string) (string, error)) {
	if lookPath == nil {
		lookPath = agent.ResolveCLI
	}
	prefs := a.snapshotLegacyPrefsForMigration()
	candidates := DetectLegacyAgentMigration(prefs, a.providerRegistry(), lookPath)
	a.attachCatalogEntriesToCandidates(context.Background(), candidates)
	a.legacyMigrationCandidates = candidates
	a.markSettings()
	a.markChat()
}

// RefreshLegacyMigrationAsync scans PATH and plugin catalog off the UI thread
// so desktop launch never blocks UI frames.
func (a *App) RefreshLegacyMigrationAsync() {
	prefs := a.snapshotLegacyPrefsForMigration()
	reg := a.providerRegistry()
	mgr := a.Plugins
	go func() {
		candidates := DetectLegacyAgentMigration(prefs, reg, agent.ResolveCLI)
		if mgr != nil && len(candidates) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			entries, _ := mgr.ListCatalog(ctx)
			cancel()
			byID := make(map[string]plugin.CatalogEntry, len(entries))
			for _, e := range entries {
				byID[e.Manifest.ID] = e
			}
			for i := range candidates {
				if e, ok := byID[candidates[i].PluginID]; ok {
					cp := e
					candidates[i].CatalogEntry = &cp
				}
			}
		}
		a.runOnUI(func() {
			a.legacyMigrationCandidates = candidates
			a.markSettings()
			a.markChat()
		})
	}()
}

func (a *App) snapshotLegacyPrefsForMigration() config.Preferences {
	enabled := make([]string, 0, len(a.EnabledAgents))
	for p, on := range a.EnabledAgents {
		if on {
			enabled = append(enabled, string(p))
		}
	}
	threads := make([]config.SavedThread, 0, len(a.Threads))
	for _, th := range a.Threads {
		if th != nil && !th.IsDemo && th.Provider != "" {
			threads = append(threads, config.SavedThread{ID: th.ID, Provider: string(th.Provider)})
		}
	}
	return config.Preferences{
		EnabledAgents: enabled,
		Threads:       threads,
	}
}

func (a *App) attachCatalogEntriesToCandidates(ctx context.Context, candidates []LegacyAgentCandidate) {
	if a.Plugins == nil || len(candidates) == 0 {
		return
	}
	entries, err := a.Plugins.ListCatalog(ctx)
	if err != nil {
		return
	}
	byID := make(map[string]plugin.CatalogEntry, len(entries))
	for _, e := range entries {
		byID[e.Manifest.ID] = e
	}
	for i := range candidates {
		if e, ok := byID[candidates[i].PluginID]; ok {
			cp := e
			candidates[i].CatalogEntry = &cp
		}
	}
}

// openPluginInstallForProvider opens the immutable permission review modal for a
// migrated agent plugin when found in catalog, or opens Settings -> Plugins otherwise.
func (a *App) openPluginInstallForProvider(p Provider) {
	mig, ok := agent.LookupOfficialMigratedAgent(agent.Provider(p))
	if !ok || a.Plugins == nil {
		a.SettingsSearch = ""
		a.SettingsSection = settingsSecPlugins
		a.OpenSettings()
		a.Sync()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	entries, _ := a.Plugins.ListCatalog(ctx)
	cancel()
	for _, e := range entries {
		if e.Manifest.ID == mig.PluginID {
			a.openPluginPermissionModal(e)
			return
		}
	}
	a.SettingsSearch = mig.DisplayName
	a.SettingsSection = settingsSecPlugins
	a.OpenSettings()
	a.Sync()
}

// installLegacyMigrationCandidates installs all matching catalog plugins for detected
// legacy agents (when single candidate, opens permission review; for batch install,
// installs matching catalog entries cleanly and refreshes Registry & UI).
func (a *App) installLegacyMigrationCandidates() {
	if a.Plugins == nil {
		return
	}
	var matching []LegacyAgentCandidate
	for _, c := range a.legacyMigrationCandidates {
		if c.CatalogEntry != nil {
			matching = append(matching, c)
		}
	}
	if len(matching) == 0 {
		a.SettingsSearch = ""
		a.SettingsSection = settingsSecPlugins
		a.OpenSettings()
		a.Sync()
		return
	}
	if len(matching) == 1 {
		a.openPluginPermissionModal(*matching[0].CatalogEntry)
		return
	}

	runInstall := func() (int, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		installed := 0
		var lastErr error
		for _, c := range matching {
			opts := pluginhost.InstallOptions{
				Source:             c.CatalogEntry.Source,
				GrantedPermissions: slices.Clone(c.CatalogEntry.Manifest.Permissions),
				HasGrantedOverride: true,
				Enable:             true,
			}
			if _, err := a.Plugins.InstallFromCatalog(ctx, c.PluginID, opts); err != nil {
				lastErr = err
				continue
			}
			installed++
		}
		return installed, lastErr
	}
	onDone := func(count int, err error) {
		if count > 0 {
			a.toast(a.tf("plugins.migrationInstalledToast", map[string]any{"count": count}))
		} else if err != nil {
			a.toast(err.Error())
		}
		a.RefreshPluginUI()
		a.RefreshLegacyMigration(nil)
	}

	if a.Win != nil {
		go func() {
			n, err := runInstall()
			a.runOnUI(func() { onDone(n, err) })
		}()
		return
	}
	n, err := runInstall()
	onDone(n, err)
}

func (a *App) renderLegacyMigrationBanner(pal components.Palette) {
	if a.PluginMigrationDismissed || len(a.legacyMigrationCandidates) == 0 || a.Plugins == nil || a.Plugins.SafeMode() {
		return
	}
	names := make([]string, 0, len(a.legacyMigrationCandidates))
	hasInstallable := false
	for _, c := range a.legacyMigrationCandidates {
		names = append(names, c.DisplayName)
		if c.CatalogEntry != nil {
			hasInstallable = true
		}
	}
	components.Card(pal).Key("plugins-legacy-migration-banner").Style(
		s.Width(s.Fill),
		s.Background(pal.WarningBg),
		s.BorderWidth(1),
		s.BorderColor(pal.Border),
		s.Padding(12, 14),
		s.Gap(8),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10), s.Wrap(true)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Start)).Children(func() {
				ui.Icon(icons.sparkles).Style(s.FontSize(14), s.TextColor(pal.Warning), s.NoShrink(true))
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					ui.Text(a.tf("plugins.migrationTitle", map[string]any{"count": len(a.legacyMigrationCandidates)})).
						Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
					ui.Text(a.tf("plugins.migrationDesc", map[string]any{"agents": strings.Join(names, ", ")})).
						Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
				})
			})
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				if hasInstallable {
					components.PrimaryButton(pal, a.t("plugins.migrationInstallAll"), icons.arrowDown).
						Key("plugins-migration-install-all").
						OnClick(func() {
							a.installLegacyMigrationCandidates()
						})
				}
				components.GhostButton(pal, a.t("plugins.migrationDismiss"), nil, pal.TextMuted, false).
					Key("plugins-migration-dismiss").
					OnClick(func() {
						a.PluginMigrationDismissed = true
						a.savePreferences()
						a.markSettings()
					})
			})
		})
	})
}

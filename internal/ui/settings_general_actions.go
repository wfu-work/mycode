package mycodeui

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/git"
	"mycode/internal/mcp"
	"mycode/internal/process"
	"mycode/internal/remote"
	"mycode/internal/updater"

	"github.com/egoist/mygo"
)

func isCustomTerminalShell(shell string) bool {
	switch strings.ToLower(strings.TrimSpace(shell)) {
	case "", "zsh", "bash", "fish":
		return false
	default:
		return true
	}
}

func normalizeExternalTerminal(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "terminal":
		return "terminal"
	case "iterm2", "iterm":
		return "iterm2"
	case "ghostty":
		return "ghostty"
	case "warp":
		return "warp"
	default:
		return ""
	}
}

func normalizeStartupBehavior(v int) int {
	if v == 1 {
		return 1
	}
	return 0
}

func (a *App) runningAgentCount() int {
	n := 0
	for _, th := range a.Threads {
		if th != nil && !th.IsDemo && th.Status == StatusRunning {
			n++
		}
	}
	return n
}

func (a *App) syncSleepInhibitor() {
	active := a.PreventSleep && a.runningAgentCount() > 0
	if !active {
		if a.sleepInhibitor != nil {
			a.sleepInhibitor.SetActive(false)
		}
		return
	}
	if a.sleepInhibitor == nil {
		// Headless tests without an explicit hook must not spawn OS caffeinate processes.
		if a.Win == nil {
			return
		}
		a.sleepInhibitor = process.NewSleepInhibitor()
	}
	a.sleepInhibitor.SetActive(true)
}

// SetPreventSleep toggles idle-sleep prevention while coding agents are running.
func (a *App) SetPreventSleep(on bool) {
	if a.PreventSleep == on {
		return
	}
	a.PreventSleep = on
	a.syncSleepInhibitor()
	a.SaveSettings()
	a.markSettings()
}

// SetLaunchAtLogin toggles starting MyCode automatically at user login.
func (a *App) SetLaunchAtLogin(on bool) {
	if a.LaunchAtLogin == on {
		return
	}
	var err error
	if a.setLaunchAtLoginFunc != nil {
		err = a.setLaunchAtLoginFunc(on)
	} else if a.Win != nil {
		err = process.SetLaunchAtLogin(on, "")
	}
	if err != nil {
		a.toast(a.tf("toast.launchAtLoginError", map[string]any{"err": err.Error()}))
		a.markSettings()
		return
	}
	a.LaunchAtLogin = on
	a.SaveSettings()
	a.markSettings()
}

// SetStartupBehavior selects whether MyCode restores the last window layout (0)
// or opens a fresh conversation on launch (1).
func (a *App) SetStartupBehavior(mode int) {
	mode = normalizeStartupBehavior(mode)
	if a.StartupBehavior == mode {
		return
	}
	a.StartupBehavior = mode
	a.SaveSettings()
	a.markSettings()
}

func (a *App) setNextPromptEnabled(enabled bool) {
	a.DisableNextPrompt = !enabled
	if !enabled {
		for _, pane := range a.Panes {
			for _, tab := range pane.Tabs {
				tab.clearNextPrompt()
			}
		}
	}
	a.SaveSettings()
	a.markSettings()
	a.markChat()
}

// SetConfirmOnQuit toggles asking for confirmation before quitting while agents run.
func (a *App) SetConfirmOnQuit(on bool) {
	if a.ConfirmOnQuit == on {
		return
	}
	a.ConfirmOnQuit = on
	a.SaveSettings()
	a.markSettings()
}

// SetCustomEditorCmd updates the custom editor command template used when ExternalEditor == 3.
func (a *App) SetCustomEditorCmd(cmd string) {
	trimmed := strings.TrimSpace(cmd)
	if a.CustomEditorCmd == trimmed {
		return
	}
	a.CustomEditorCmd = trimmed
	a.resetSelectedEditorToSettings()
	if a.sig.customEditorCmd != nil {
		a.sig.customEditorCmd.Set(a.CustomEditorCmd)
	}
	a.SaveSettings()
	a.markSettings()
	a.markChat()
}

// SetTerminalShell updates the preferred shell for new built-in terminal tabs.
func (a *App) SetTerminalShell(shell string) {
	trimmed := strings.TrimSpace(shell)
	if a.TerminalShell == trimmed {
		return
	}
	a.TerminalShell = trimmed
	if a.sig.terminalShell != nil {
		a.sig.terminalShell.Set(a.TerminalShell)
	}
	a.SaveSettings()
	a.markSettings()
}

// SetExternalTerminal updates the preferred external terminal application.
func (a *App) SetExternalTerminal(termID string) {
	norm := normalizeExternalTerminal(termID)
	if a.ExternalTerminal == norm {
		return
	}
	a.ExternalTerminal = norm
	a.SaveSettings()
	a.markSettings()
}

// SetProxyConfig updates MyCode's network proxy mode and endpoints, propagating
// them to subsequent Agent CLI runs, plugin sidecars, and HTTP clients.
func (a *App) SetProxyConfig(mode int, proxyURL, noProxy string) error {
	mode = config.NormalizeProxyMode(mode)
	proxyURL = strings.TrimSpace(proxyURL)
	noProxy = strings.TrimSpace(noProxy)
	if a.ProxyMode == mode && a.ProxyURL == proxyURL && a.NoProxy == noProxy {
		return nil
	}
	if mode == config.ProxyModeCustom && proxyURL != "" {
		if _, err := config.ParseProxyURL(proxyURL); err != nil {
			a.toast(a.tf("toast.proxyInvalid", map[string]any{"err": err.Error()}))
			return err
		}
	}
	a.ProxyMode = mode
	a.ProxyURL = proxyURL
	a.NoProxy = noProxy
	if a.sig.proxyURL != nil {
		a.sig.proxyURL.Set(proxyURL)
	}
	if a.sig.noProxy != nil {
		a.sig.noProxy.Set(noProxy)
	}
	a.applyProxyConfigToSubsystems()
	a.SaveSettings()
	a.markSettings()
	return nil
}

func (a *App) applyProxyConfigToSubsystems() {
	mode := config.NormalizeProxyMode(a.ProxyMode)
	proxyURL := strings.TrimSpace(a.ProxyURL)
	noProxy := strings.TrimSpace(a.NoProxy)
	if a.Plugins != nil {
		if mode == config.ProxyModeSystem {
			a.Plugins.SetHostEnvTransform(nil)
		} else {
			a.Plugins.SetHostEnvTransform(func(base []string) []string {
				return config.ApplyProxyEnv(base, mode, proxyURL, noProxy)
			})
		}
		a.Plugins.SetHTTPClient(config.NewProxyHTTPClient(15*time.Second, mode, proxyURL, noProxy))
	}
	if a.Updater != nil && (strings.TrimSpace(a.Updater.APIBase) == "" || a.Updater.APIBase == updater.DefaultAPIBase) {
		a.Updater.HTTPClient = config.NewProxyHTTPClient(20*time.Second, mode, proxyURL, noProxy)
	}
	if a.AgentUpdater != nil {
		a.AgentUpdater.SetHTTPClient(config.NewProxyHTTPClient(12*time.Second, mode, proxyURL, noProxy))
	}
	agent.SetQuotaHTTPClient(config.NewProxyHTTPClient(10*time.Second, mode, proxyURL, noProxy))
	mcp.SetDefaultHTTPClient(config.NewProxyHTTPClient(30*time.Second, mode, proxyURL, noProxy))
	remote.SetRelayHTTPClient(config.NewProxyHTTPClient(10*time.Second, mode, proxyURL, noProxy))
}

func (a *App) openInExternalTerminal(dir string) {
	target := strings.TrimSpace(dir)
	if target == "" {
		target = a.activeWorkspaceRoot()
	}
	if target == "" {
		if home, err := os.UserHomeDir(); err == nil {
			target = home
		}
	}
	var err error
	if a.openExternalTermFunc != nil {
		err = a.openExternalTermFunc(a.ExternalTerminal, target)
	} else {
		err = git.OpenInExternalTerminal(a.ExternalTerminal, target)
	}
	if err != nil {
		a.toast(a.tf("toast.externalTerminalError", map[string]any{"err": err.Error()}))
	}
}

// ShouldPromptBeforeQuit reports whether the desktop host should pause a quit
// request and ask the user to confirm because active coding agents are running.
func (a *App) ShouldPromptBeforeQuit() bool {
	return a.ConfirmOnQuit && !a.forceQuitOnce && a.runningAgentCount() > 0
}

// OpenConfirmQuitModal displays the quit confirmation dialog.
func (a *App) OpenConfirmQuitModal() {
	a.confirmQuitOpen = true
	if a.sig.confirmQuitOpen != nil {
		a.sig.confirmQuitOpen.Set(true)
	}
	a.markOverlays()
}

// CloseConfirmQuitModal dismisses the quit confirmation dialog and keeps running.
func (a *App) CloseConfirmQuitModal() {
	a.confirmQuitOpen = false
	if a.sig.confirmQuitOpen != nil {
		a.sig.confirmQuitOpen.Set(false)
	}
	a.markOverlays()
}

// ConfirmQuitNow bypasses the quit confirmation guard once and exits MyCode.
func (a *App) ConfirmQuitNow() {
	a.forceQuitOnce = true
	a.CloseConfirmQuitModal()
	if a.quitAppFunc != nil {
		a.quitAppFunc()
		return
	}
	a.Close()
	mygo.App.Quit()
}

func (a *App) effectiveDataDir() string {
	if strings.TrimSpace(a.PrefsPath) != "" {
		return filepath.Dir(a.PrefsPath)
	}
	if dir, err := config.DataDir(); err == nil && strings.TrimSpace(dir) != "" {
		return dir
	}
	return ""
}

func (a *App) openDataDir() {
	dir := a.effectiveDataDir()
	if dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	if a.revealFileFunc != nil {
		a.revealFileFunc(dir)
		return
	}
	a.openExternalURL(dir)
}

func (a *App) copyDataDir() {
	dir := a.effectiveDataDir()
	if dir == "" {
		return
	}
	a.writeClipboardText(dir)
	a.toast(a.t("toast.dataDirCopied"))
}

// ExportPreferencesTo writes a sanitized portable JSON backup of current
// settings, projects, and SSH hosts to path.
func (a *App) ExportPreferencesTo(path string) error {
	data, err := config.MarshalExport(a.currentPreferencesSnapshot())
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// ImportPreferencesFrom reads a previously exported settings JSON bundle,
// merges it onto current state (preserving active conversation threads), and
// persists the result.
func (a *App) ImportPreferencesFrom(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	imported, err := config.UnmarshalImport(raw)
	if err != nil {
		return err
	}
	cur := a.currentPreferencesSnapshot()
	merged := config.MergeImportedPreferences(cur, imported)
	a.applyPortableSettings(merged)

	// MergeImportedPreferences appends only paths missing from the local
	// list. Keep the existing projects and their live branch information.
	additions := merged.Repos[len(cur.Repos):]
	if len(additions) > 0 {
		seen := make(map[string]bool, len(a.Repos)+len(additions))
		for _, repo := range a.Repos {
			seen[repo.ID] = true
			a.bumpSeqFromID(repo.ID)
		}
		for _, repo := range additions {
			a.bumpSeqFromID(repo.ID)
		}
		for _, repo := range additions {
			a.appendRestoredRepo(fromCoreRepo(core.HydrateSavedRepo(repo)), seen)
		}
	}
	a.syncEngineRepos()
	a.syncDockBadge()
	a.Sync()
	a.SaveSettings()
	a.markSettings()
	a.markSidebar()
	return nil
}

func (a *App) exportPreferencesDialog() {
	defaultName := "mycode-settings.json"
	if a.saveFileFunc != nil {
		dest, err := a.saveFileFunc(defaultName)
		if err != nil || strings.TrimSpace(dest) == "" {
			return
		}
		if err := a.ExportPreferencesTo(dest); err != nil {
			a.toast(a.tf("toast.exportFailed", map[string]any{"err": err.Error()}))
			return
		}
		a.toast(a.t("toast.exportSuccess"))
		return
	}
	if a.Win == nil {
		return
	}
	title := a.t("settings.general.exportConfig")
	go func() {
		dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      a.Win,
			Title:       title,
			DefaultPath: defaultName,
			Filters:     []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
		})
		if err != nil || strings.TrimSpace(dest) == "" {
			return
		}
		a.runOnUI(func() {
			if err := a.ExportPreferencesTo(dest); err != nil {
				a.toast(a.tf("toast.exportFailed", map[string]any{"err": err.Error()}))
				return
			}
			a.toast(a.t("toast.exportSuccess"))
		})
	}()
}

func (a *App) importPreferencesDialog() {
	if a.pickFilesFunc != nil {
		paths, err := a.pickFilesFunc()
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		if err := a.ImportPreferencesFrom(paths[0]); err != nil {
			a.toast(a.tf("toast.importFailed", map[string]any{"err": err.Error()}))
			return
		}
		a.toast(a.t("toast.importSuccess"))
		return
	}
	if a.Win == nil {
		return
	}
	title := a.t("settings.general.importConfig")
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:  a.Win,
			Title:   title,
			Filters: []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
		})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		a.runOnUI(func() {
			if err := a.ImportPreferencesFrom(paths[0]); err != nil {
				a.toast(a.tf("toast.importFailed", map[string]any{"err": err.Error()}))
				return
			}
			a.toast(a.t("toast.importSuccess"))
		})
	}()
}

func (a *App) cacheDirs() []string {
	dir := a.effectiveDataDir()
	if dir == "" {
		return nil
	}
	return []string{
		filepath.Join(dir, "cache"),
		filepath.Join(dir, "updates"),
	}
}

func dirSizeBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

func (a *App) refreshCacheSize() int64 {
	var total int64
	for _, d := range a.cacheDirs() {
		total += dirSizeBytes(d)
	}
	a.cacheSizeBytes = total
	a.cacheSizeLoaded = true
	return total
}

// ClearLocalCache removes ephemeral disk caches (avatars/updates) and resets
// in-memory image/diagram caches without touching user settings or threads.
func (a *App) ClearLocalCache() int64 {
	freed := a.refreshCacheSize()
	for _, d := range a.cacheDirs() {
		_ = os.RemoveAll(d)
	}
	a.remoteImageCache = imageCache{}
	a.repoLogoCache = nil
	clearLocalStatCache()
	a.cacheSizeBytes = 0
	a.cacheSizeLoaded = true
	a.markSettings()
	a.markSidebar()
	a.toast(a.tf("toast.cacheCleared", map[string]any{"size": formatByteSize(freed)}))
	return freed
}

func (a *App) refreshCLIInstallStatus() process.CLIInstallStatus {
	if a.cliInstallStatusFunc != nil {
		a.cliStatus = a.cliInstallStatusFunc()
	} else {
		exe, _ := os.Executable()
		a.cliStatus = process.InspectCLIInstall(exe)
	}
	a.cliStatusLoaded = true
	return a.cliStatus
}

func (a *App) installCLICommand() {
	var (
		linkPath string
		err      error
	)
	if a.installCLIFunc != nil {
		linkPath, err = a.installCLIFunc()
	} else {
		linkPath, err = process.InstallCLI("")
	}
	if err != nil {
		a.toast(a.tf("toast.cliInstallFailed", map[string]any{"err": err.Error()}))
		return
	}
	a.refreshCLIInstallStatus()
	a.toast(a.tf("toast.cliInstalled", map[string]any{"path": linkPath}))
	a.markSettings()
}

func (a *App) uninstallCLICommand() {
	var err error
	if a.uninstallCLIFunc != nil {
		err = a.uninstallCLIFunc()
	} else {
		err = process.UninstallCLI()
	}
	if err != nil {
		a.toast(a.tf("toast.cliUninstallFailed", map[string]any{"err": err.Error()}))
		return
	}
	a.refreshCLIInstallStatus()
	a.toast(a.t("toast.cliUninstalled"))
	a.markSettings()
}

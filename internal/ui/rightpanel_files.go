package mycodeui

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"
	"mycode/internal/process"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	fileExplorerPluginID = "mycode-file-explorer"
	fileExplorerPanelID  = "files"
)

type rightTerminalTabState struct {
	WorkDir   string
	Term      *terminal.Terminal
	TermErr   string
	Logs      []string
	Input     string
	inputSig  *ui.Signal[string]
	scroll    *ui.ScrollState
	lastLines int
}

func (ts *rightTerminalTabState) ensureInputSig() *ui.Signal[string] {
	if ts.inputSig == nil {
		ts.inputSig = ui.NewSignal(ts.Input)
	}
	return ts.inputSig
}

func (ts *rightTerminalTabState) ensureScroll() *ui.ScrollState {
	if ts.scroll == nil {
		ts.scroll = ui.NewScrollState()
	}
	return ts.scroll
}

func (a *App) activeWorkspaceRoot() string {
	if th := a.activeThread(); th != nil {
		if dir := expandHome(strings.TrimSpace(th.WorktreePath)); dir != "" {
			if st, err := os.Stat(dir); err == nil && st.IsDir() {
				return dir
			}
		}
		if repo := a.repoByID(th.RepoID); repo != nil {
			if dir := expandHome(strings.TrimSpace(repo.Path)); dir != "" {
				if st, err := os.Stat(dir); err == nil && st.IsDir() {
					return dir
				}
			}
		}
	}
	for _, repo := range a.Repos {
		if dir := expandHome(strings.TrimSpace(repo.Path)); dir != "" {
			if st, err := os.Stat(dir); err == nil && st.IsDir() {
				return dir
			}
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		return cwd
	}
	return ""
}

func (a *App) isFileExplorerPluginTab(tab *RightPanelTab) bool {
	return tab != nil &&
		tab.Kind == RightPanelPlugin &&
		tab.PluginID == fileExplorerPluginID &&
		tab.PluginPanelID == fileExplorerPanelID
}

func (a *App) hasActiveFileExplorerPlugin() bool {
	return a.findInspectorPanelByKey(inspectorPanelKey(fileExplorerPluginID, fileExplorerPanelID)) != nil
}

func (a *App) fileExplorerInstallState() (safeMode, installed, enabled bool) {
	if a.Plugins == nil {
		return false, false, false
	}
	if a.Plugins.SafeMode() {
		return true, false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	inst, err := a.Plugins.Get(ctx, fileExplorerPluginID)
	if err != nil {
		return false, false, false
	}
	return false, true, inst.Enabled
}

func (a *App) enableOrInstallFileExplorerPlugin() {
	mgr := a.Plugins
	if mgr == nil || mgr.SafeMode() {
		return
	}
	run := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if inst, err := mgr.Get(ctx, fileExplorerPluginID); err == nil {
			if !inst.Enabled {
				return mgr.SetEnabled(ctx, fileExplorerPluginID, true)
			}
			return nil
		}
		_, err := mgr.InstallFromCatalog(ctx, fileExplorerPluginID, pluginhost.InstallOptions{
			Source:             "official",
			GrantedPermissions: []plugin.Permission{plugin.PermUISlot, plugin.PermWorkspaceRead},
			HasGrantedOverride: true,
			Enable:             true,
		})
		return err
	}
	finish := func(err error) {
		if err != nil {
			a.toast(err.Error())
			return
		}
		a.RefreshPluginUI()
		if a.hasActiveFileExplorerPlugin() {
			// Replace fallback placeholder tab with the live File Explorer plugin tab.
			for i := len(a.RightPanel.Tabs) - 1; i >= 0; i-- {
				if a.RightPanel.Tabs[i].Kind == RightPanelFiles {
					a.RightPanel.Tabs = append(a.RightPanel.Tabs[:i], a.RightPanel.Tabs[i+1:]...)
				}
			}
			a.openRightPanelPlugin(fileExplorerPluginID, fileExplorerPanelID)
		}
	}
	if a.Win != nil {
		go func() {
			err := run()
			a.runOnUI(func() { finish(err) })
		}()
		return
	}
	finish(run())
}

// renderRightFilesPluginPrompt renders the fallback state when the user opens
// Files (F) while the official mycode-file-explorer plugin is not installed or disabled.
func (a *App) renderRightFilesPluginPrompt(pal components.Palette, tab *RightPanelTab) {
	safeMode, installed, _ := a.fileExplorerInstallState()
	ui.Column().Key("rp-files-missing-"+tab.ID).Style(
		s.Grow(1),
		s.Width(s.Fill),
		s.MinHeight(0),
		s.Padding(24, 20),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(10),
		s.Background(pal.Surface),
	).Children(func() {
		ui.Icon(icons.folderTree).Style(s.FontSize(24), s.TextColor(pal.TextMuted))
		titleKey := "rightPanel.filesPluginMissingTitle"
		descKey := "rightPanel.filesPluginMissingDesc"
		btnKey := "rightPanel.filesPluginInstall"
		if safeMode {
			titleKey = "rightPanel.filesPluginSafeModeTitle"
			descKey = "rightPanel.filesPluginSafeModeDesc"
		} else if installed {
			titleKey = "rightPanel.filesPluginDisabledTitle"
			descKey = "rightPanel.filesPluginDisabledDesc"
			btnKey = "rightPanel.filesPluginEnable"
		}
		ui.Text(a.t(titleKey)).Style(
			s.FontSize(14),
			s.FontWeight(components.WeightMedium),
			s.TextColor(pal.Text),
		)
		ui.Text(a.t(descKey)).Style(
			s.FontSize(12),
			s.TextColor(pal.TextMuted),
		)
		if !safeMode && a.Plugins != nil {
			components.PrimaryButton(pal, a.t(btnKey), nil).
				Key("rp-files-install-btn").
				OnClick(func() {
					a.enableOrInstallFileExplorerPlugin()
				})
		}
	})
}

// OpenFileInPreviewPanel opens a file in a dedicated RightPanelPreview tab (reusing
// an already-open preview tab for the same path).
func (a *App) OpenFileInPreviewPanel(absPath, relPath string) *RightPanelTab {
	absPath = strings.TrimSpace(absPath)
	if absPath == "" {
		return nil
	}
	for _, existing := range a.RightPanel.Tabs {
		if existing.Kind == RightPanelPreview && existing.FilePath == absPath {
			a.activateRightPanelTab(existing.ID)
			return existing
		}
	}
	display := relPath
	if display == "" {
		display = filepath.Base(absPath)
	}
	preview, previewState := loadRightPreviewFile(absPath, display)
	if preview == nil && previewState == nil {
		a.openLocalFileInEditor(absPath, 0, 0)
		return nil
	}
	tab := &RightPanelTab{
		ID:           a.nextRightPanelTabID(RightPanelPreview),
		Kind:         RightPanelPreview,
		Title:        filepath.Base(absPath),
		FilePath:     absPath,
		RelPath:      display,
		PreviewFile:  preview,
		Preview:      previewState,
		MarkdownMode: previewState != nil && previewState.Kind == PreviewKindMarkdown && previewState.ShowPreview,
	}
	a.RightPanel.Visible = true
	a.RightPanel.ShowLauncher = false
	a.RightPanel.Tabs = append(a.RightPanel.Tabs, tab)
	a.RightPanel.ActiveTabID = tab.ID
	a.markRightPanel()
	return tab
}

func (a *App) initRightTerminalTab(tab *RightPanelTab) {
	if tab == nil {
		return
	}
	workDir := a.activeWorkspaceRoot()
	ts := &rightTerminalTabState{WorkDir: workDir}
	tab.Term = ts

	if a.openTerminal == nil {
		return
	}
	var termEnv []string
	if a.HookServer != nil {
		if th := a.activeThread(); th != nil {
			termEnv = append(termEnv,
				"MYCODE_HOOK_URL="+a.HookServer.ThreadURL(th.ID),
				"MYCODE_THREAD_ID="+th.ID,
			)
		}
	}
	term, err := a.openTerminal(workDir, termEnv)
	if err != nil {
		ts.TermErr = err.Error()
		a.toast(a.tf("toast.termFallback", map[string]any{"err": err.Error()}))
		return
	}
	ts.Term = term
}

func (a *App) destroyRightTerminalTab(tab *RightPanelTab) {
	if tab == nil || tab.Term == nil || tab.Term.Term == nil {
		return
	}
	_ = tab.Term.Term.Close()
	tab.Term.Term = nil
}

func (a *App) runRightTerminalFallbackCommand(tab *RightPanelTab, cmdLine string) {
	if tab == nil || tab.Term == nil {
		return
	}
	ts := tab.Term
	ts.Logs = append(ts.Logs, "$ "+cmdLine)
	th := a.activeThread()
	if (th != nil && th.IsDemo) || a.Runner == nil {
		dir := ts.WorkDir
		if dir == "" {
			dir = "~"
		}
		ts.Logs = append(ts.Logs, "✓ exited 0 (in "+dir+")")
		a.markRightPanel()
		return
	}
	workDir := ts.WorkDir
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := process.ShellCommand(ctx, cmdLine)
		if workDir != "" {
			cmd.Dir = workDir
		}
		out, err := cmd.CombinedOutput()
		a.runOnUI(func() {
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if line != "" {
					ts.Logs = append(ts.Logs, line)
				}
			}
			if err != nil {
				ts.Logs = append(ts.Logs, "✕ "+err.Error())
			} else {
				ts.Logs = append(ts.Logs, "✓ exited 0")
			}
			a.markRightPanel()
		})
	}()
}

func compactHomePath(p string) string {
	if p == "" {
		return "~"
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(p, home) {
		return "~" + p[len(home):]
	}
	return p
}

func (a *App) renderRightTerminalPanel(pal components.Palette, tab *RightPanelTab) {
	if tab.Term == nil {
		a.initRightTerminalTab(tab)
	}
	ts := tab.Term
	inputSig := ts.ensureInputSig()
	ui.Watch(inputSig.Get, func(v, _ string) {
		ts.Input = v
	})

	ui.Column().Key("rp-term-"+tab.ID).Style(
		s.Grow(1),
		s.Width(s.Fill),
		s.MinHeight(0),
		s.Background(pal.Surface),
	).Children(func() {
		// Compact subbar: working directory + new terminal button.
		ui.Row().Style(
			s.Height(32),
			s.Width(s.Fill),
			s.Padding(0, 10),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(pal.BorderSubtle),
			s.Background(pal.SurfaceMuted),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(8),
			s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Icon(icons.terminal).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.NoShrink(true))
				ui.Text(compactHomePath(ts.WorkDir)).Style(
					s.Font(pal.EffectiveMonoFont()),
					s.FontSize(11),
					s.TextColor(pal.TextMuted),
					s.SingleLine(true),
					s.MinWidth(0),
				)
			})
			components.IconButton(pal, a.t("rightPanel.newTerminal"), icons.plus, false).
				Key("rp-term-new-" + tab.ID).
				Tooltip(a.t("rightPanel.newTerminal")).
				OnClick(func() {
					a.OpenNewRightPanel(RightPanelTerminal)
				})
		})

		if ts.Term != nil {
			terminal.View(ts.Term).Key("rp-term-pty-"+tab.ID).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
			return
		}

		st := ts.ensureScroll()
		if len(ts.Logs) != ts.lastLines {
			st.ScrollTo(0, math.MaxFloat32)
			ts.lastLines = len(ts.Logs)
		}

		ui.ScrollView().Key("rp-term-scroll-"+tab.ID).TrackScroll(st).Style(
			s.Grow(1),
			s.Width(s.Fill),
			s.MinHeight(0),
			s.Padding(10, 12),
			s.Background(pal.Background),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				if len(ts.Logs) == 0 {
					ui.Text(a.t("rightPanel.terminalReady")).Style(
						s.Font(pal.EffectiveMonoFont()),
						s.FontSize(11),
						s.TextColor(pal.TextMuted),
					)
				}
				for _, line := range ts.Logs {
					col := pal.TextMuted
					if strings.HasPrefix(line, "✓") {
						col = pal.Success
					} else if strings.HasPrefix(line, "✕") {
						col = pal.Danger
					} else if strings.HasPrefix(line, "$") {
						col = pal.Text
					}
					ui.Text(line).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(col)).Selectable()
				}
			})
		})

		ui.Row().Style(
			s.Padding(6, 12),
			s.BorderWidth(1, 0, 0, 0),
			s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center),
			s.Gap(8),
			s.NoShrink(true),
		).Children(func() {
			ui.Text("$").Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(12), s.TextColor(pal.TextMuted))
			ui.TextInputBase(inputSig).
				Placeholder(func() string {
					_ = a.sig.locale.Get()
					return a.t("chat.trayPlaceholder")
				}).
				OnSubmit(func() {
					cmd := strings.TrimSpace(inputSig.Peek())
					if cmd == "" {
						return
					}
					a.runRightTerminalFallbackCommand(tab, cmd)
					ts.Input = ""
					inputSig.Set("")
				}).
				Key("rp-term-in-"+tab.ID).
				Style(
					s.PlaceholderColor(pal.TextMuted),
					s.Font(pal.EffectiveMonoFont()),
					s.FontSize(12),
					s.TextColor(pal.Text),
					s.Grow(1),
				)
		})
	})
}

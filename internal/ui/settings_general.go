package mycodeui

import (
	"slices"
	"strings"

	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/i18n"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderSettingsGeneral(pal components.Palette, q string) bool {
	c := ui.Current()
	// Group 1: Workspace & Language
	nameTitle, nameDesc := a.t("settings.general.workspaceName"), a.t("settings.general.workspaceNameDesc")
	langTitle, langDesc := a.t("settings.general.language"), a.t("settings.general.languageDesc")
	nextTitle, nextDesc := a.t("settings.general.nextPrompt"), a.t("settings.general.nextPromptDesc")

	// Group 2: Tools & Terminal
	edTitle, edDesc := a.t("settings.general.editor"), a.t("settings.general.editorDesc")
	edCustomTitle, edCustomDesc := a.t("settings.general.customEditorCmd"), a.t("settings.general.customEditorCmdDesc")
	shellTitle, shellDesc := a.t("settings.general.terminalShell"), a.t("settings.general.terminalShellDesc")
	shellCustomTitle, shellCustomDesc := a.t("settings.general.customShellPath"), a.t("settings.general.customShellPathDesc")
	termPosTitle, termPosDesc := a.t("settings.general.terminalPosition"), a.t("settings.general.terminalPositionDesc")
	extTermTitle, extTermDesc := a.t("settings.general.externalTerminal"), a.t("settings.general.externalTerminalDesc")

	// Group 3: System & Background
	launchTitle, launchDesc := a.t("settings.general.launchAtLogin"), a.t("settings.general.launchAtLoginDesc")
	startupTitle, startupDesc := a.t("settings.general.startupBehavior"), a.t("settings.general.startupBehaviorDesc")
	backgroundTitle, backgroundDesc := a.t("settings.general.backgroundRuns"), a.t("settings.general.backgroundRunsDesc")
	recoveryTitle, recoveryDesc := a.t("settings.general.restartRecovery"), a.t("settings.general.restartRecoveryDesc")
	keepMenuTitle, keepMenuDesc := a.t("settings.general.keepInMenuBar"), a.t("settings.general.keepInMenuBarDesc")
	sleepTitle, sleepDesc := a.t("settings.general.preventSleep"), a.t("settings.general.preventSleepDesc")
	confirmQuitTitle, confirmQuitDesc := a.t("settings.general.confirmOnQuit"), a.t("settings.general.confirmOnQuitDesc")

	// Group 4: Network & Data
	proxyTitle, proxyDesc := a.t("settings.general.proxy"), a.t("settings.general.proxyDesc")
	proxyURLTitle, proxyURLDesc := a.t("settings.general.proxyURL"), a.t("settings.general.proxyURLDesc")
	noProxyTitle, noProxyDesc := a.t("settings.general.noProxy"), a.t("settings.general.noProxyDesc")
	dataDirTitle, dataDirDesc := a.t("settings.general.dataDir"), a.t("settings.general.dataDirDesc")
	backupTitle, backupDesc := a.t("settings.general.configBackup"), a.t("settings.general.configBackupDesc")
	cacheTitle, cacheDesc := a.t("settings.general.localCache"), a.t("settings.general.localCacheDesc")
	cliTitle, cliDesc := a.t("settings.general.cliTool"), a.t("settings.general.cliToolDesc")

	showName := matchesQuery(q, nameTitle, nameDesc, "workspace", "工作区")
	showLang := matchesQuery(q, langTitle, langDesc, "english", "中文", "简体", "繁體", "日本語", "한국어", "español", "français", "deutsch", "language", "locale")

	showEd := matchesQuery(q, edTitle, edDesc, edCustomTitle, "vscode", "cursor", "zed", "ide", "editor", "编辑器", "自定义")
	showShell := matchesQuery(q, shellTitle, shellDesc, shellCustomTitle, "shell", "zsh", "bash", "fish", "terminal", "终端")
	showTermPos := matchesQuery(q, termPosTitle, termPosDesc, "terminal", "position", "dock", "bottom", "right", "panel", "终端", "位置", "底部", "右侧")
	showExtTerm := matchesQuery(q, extTermTitle, extTermDesc, "terminal", "iterm", "iterm2", "ghostty", "warp", "外部终端")

	showLaunch := matchesQuery(q, launchTitle, launchDesc, "login", "autostart", "startup", "boot", "开机", "自启")
	showStartup := matchesQuery(q, startupTitle, startupDesc, "restore", "startup", "session", "tabs", "启动", "恢复")
	showBackground := a.background.client != nil && matchesQuery(q, backgroundTitle, backgroundDesc, "background", "quit", "后台")
	showRecovery := matchesQuery(q, recoveryTitle, recoveryDesc, "recovery", "restart", "resume", "interrupted", "重启", "恢复", "续跑", "中断")
	showKeepMenu := matchesQuery(q, keepMenuTitle, keepMenuDesc, "tray", "menu bar", "menubar", "托盘", "菜单栏", "常驻")
	showSleep := matchesQuery(q, sleepTitle, sleepDesc, "sleep", "caffeinate", "awake", "休眠", "防休眠")
	showConfirmQuit := matchesQuery(q, confirmQuitTitle, confirmQuitDesc, "quit", "confirm", "exit", "退出", "确认")

	showProxy := matchesQuery(q, proxyTitle, proxyDesc, proxyURLTitle, noProxyTitle, "proxy", "http_proxy", "socks5", "network", "代理", "网络")
	showDataDir := matchesQuery(q, dataDirTitle, dataDirDesc, "data", "config", "folder", "finder", "preferences", "目录", "配置")
	showBackup := matchesQuery(q, backupTitle, backupDesc, "export", "import", "backup", "migrate", "导出", "导入", "备份")
	showCache := matchesQuery(q, cacheTitle, cacheDesc, "cache", "clear", "clean", "缓存", "清理")
	showCLI := matchesQuery(q, cliTitle, cliDesc, "cli", "path", "mycode", "command", "命令行")

	showNext := matchesQuery(q, nextTitle, nextDesc, "composer", "suggestions", "Tab", "追问", "输入框")
	showGroupWS := showName || showLang || showNext
	showGroupTools := showEd || showShell || showTermPos || showExtTerm
	showGroupSys := showLaunch || showStartup || showBackground || showRecovery || showKeepMenu || showSleep || showConfirmQuit
	showGroupData := showProxy || showDataDir || showBackup || showCache || showCLI
	if !showGroupWS && !showGroupTools && !showGroupSys && !showGroupData {
		return false
	}

	if showCache && !a.cacheSizeLoaded {
		a.refreshCacheSize()
	}
	if showCLI && !a.cliStatusLoaded {
		a.refreshCLIInstallStatus()
	}

	ui.Column().Key("sec-general").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.general"), a.t("settings.general.subtitle"))

		// Group 1: Workspace & Language
		if showGroupWS {
			components.GroupedSettings(pal, "set-grp-gen-ws", a.t("settings.general.groupWorkspace"), "", func(g *components.SettingGroup) {
				if showName {
					g.Row(nameTitle, nameDesc, func() {
						ui.Box().Style(s.Width(240)).Children(func() {
							components.ImmersiveTextField(pal, "set-ws-name", a.sig.workspaceName, "MyCode Workspace").OnSubmit(func() {
								a.WorkspaceName = a.sig.workspaceName.Peek()
								if a.Win != nil && strings.TrimSpace(a.WorkspaceName) != "" {
									a.Win.SetTitle(strings.TrimSpace(a.WorkspaceName))
								}
								a.SaveSettings()
								a.markSettings()
							})
						})
					})
				}

				if showLang {
					g.Row(langTitle, langDesc, func() {
						ui.Dynamic(func() {
							_ = a.sig.overlayRev.Get()
							_ = a.sig.locale.Get()
							curLabel := a.t("settings.general.langAuto") + " (" + i18n.NativeName(c.Locale()) + ")"
							if a.LocaleOverride != "" {
								curLabel = i18n.NativeName(a.LocaleOverride)
							}
							renderImmersiveDropdownTrigger(pal, "set-lang-trig", langTitle+" "+curLabel, curLabel, "", 188, 0, a.LangPicker.Open, func(bounds ui.Rect) {
								a.closeFontPicker()
								a.closeModelPicker()
								a.LangPicker.Anchor = bounds
								a.LangPicker.Open = !a.LangPicker.Open
								a.markOverlays()
							})
						})
					})
				}
				if showNext {
					g.SwitchRow("set-next-prompt", nextTitle, nextDesc, !a.DisableNextPrompt, a.setNextPromptEnabled)
				}
			})
		}

		// Group 2: Tools & Terminal
		if showGroupTools {
			components.GroupedSettings(pal, "set-grp-gen-tools", a.t("settings.general.groupTools"), "", func(g *components.SettingGroup) {
				if showEd {
					g.Row(edTitle, edDesc, func() {
						a.renderSettingsEditorDropdown(pal)
					})

					ui.Show(func() bool {
						if a.sig.settingsRev != nil {
							_ = a.sig.settingsRev.Get()
						}
						return a.settingsDefaultEditorID() == "custom"
					}, func() {
						components.InsetSettingRow(pal, true, edCustomTitle, edCustomDesc, func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Box().Style(s.Width(220)).Children(func() {
									components.ImmersiveTextField(pal, "set-custom-editor", a.sig.customEditorCmd, "code -g {file}:{line}").OnSubmit(func() {
										a.SetCustomEditorCmd(a.sig.customEditorCmd.Peek())
									})
								})
								components.SecondaryButton(pal, a.t("settings.general.apply"), nil).
									Key("set-custom-editor-apply").
									OnClick(func() {
										a.SetCustomEditorCmd(a.sig.customEditorCmd.Peek())
									})
							})
						})
					})
				}

				if showShell {
					shellIdx := 0
					if a.customShellSelected || isCustomTerminalShell(a.TerminalShell) {
						shellIdx = 4
					} else {
						switch strings.ToLower(strings.TrimSpace(a.TerminalShell)) {
						case "zsh":
							shellIdx = 1
						case "bash":
							shellIdx = 2
						case "fish":
							shellIdx = 3
						}
					}
					shellSig := ui.NewSignal(shellIdx)
					g.SegmentedRowSignal(shellTitle, shellDesc, shellSig, func(v int) {
						switch v {
						case 0:
							a.customShellSelected = false
							if a.TerminalShell != "" {
								a.SetTerminalShell("")
							} else {
								a.markSettings()
							}
						case 1:
							a.customShellSelected = false
							a.SetTerminalShell("zsh")
						case 2:
							a.customShellSelected = false
							a.SetTerminalShell("bash")
						case 3:
							a.customShellSelected = false
							a.SetTerminalShell("fish")
						case 4:
							if !a.customShellSelected {
								a.customShellSelected = true
								a.markSettings()
							}
						}
					}, a.t("settings.general.shellSystem"), "zsh", "bash", "fish", a.t("settings.general.shellCustom"))

					ui.Show(func() bool { return shellSig.Get() == 4 }, func() {
						components.InsetSettingRow(pal, true, shellCustomTitle, shellCustomDesc, func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Box().Style(s.Width(220)).Children(func() {
									components.ImmersiveTextField(pal, "set-custom-shell", a.sig.terminalShell, "/opt/homebrew/bin/fish").OnSubmit(func() {
										a.SetTerminalShell(a.sig.terminalShell.Peek())
									})
								})
								components.SecondaryButton(pal, a.t("settings.general.apply"), nil).
									Key("set-custom-shell-apply").
									OnClick(func() {
										a.SetTerminalShell(a.sig.terminalShell.Peek())
									})
							})
						})
					})
				}

				if showTermPos {
					posIdx := 0
					if a.isBottomTerminalMode() {
						posIdx = 1
					}
					posSig := ui.NewSignal(posIdx)
					ui.Effect(func() {
						if a.sig.terminalPosition != nil {
							next := 0
							if a.sig.terminalPosition.Get() == config.TerminalPositionBottom {
								next = 1
							}
							if posSig.Peek() != next {
								posSig.Set(next)
							}
						}
					})
					g.SegmentedRowSignal(termPosTitle, termPosDesc, posSig, func(v int) {
						if v == 1 {
							a.SetTerminalPosition(config.TerminalPositionBottom)
						} else {
							a.SetTerminalPosition(config.TerminalPositionRight)
						}
					}, a.t("settings.general.terminalPosRight"), a.t("settings.general.terminalPosBottom"))
				}

				if showExtTerm {
					termIDs := []string{"", "terminal", "iterm2", "ghostty", "warp"}
					termIdx := max(0, slices.Index(termIDs, a.ExternalTerminal))
					g.SegmentedRow(extTermTitle, extTermDesc, termIdx, func(v int) {
						if v >= 0 && v < len(termIDs) {
							a.SetExternalTerminal(termIDs[v])
						}
					}, a.t("settings.general.termSystem"), "Terminal", "iTerm2", "Ghostty", "Warp")
				}
			})
		}

		// Group 3: System & Background
		if showGroupSys {
			components.GroupedSettings(pal, "set-grp-gen-sys", a.t("settings.general.groupSystem"), "", func(g *components.SettingGroup) {
				if showLaunch {
					launchSig := ui.NewSignal(a.LaunchAtLogin)
					g.SwitchRowSignal("set-launch-at-login", launchTitle, launchDesc, launchSig, func(on bool) {
						a.SetLaunchAtLogin(on)
						if a.LaunchAtLogin != on {
							launchSig.Set(a.LaunchAtLogin)
						}
					})
				}
				if showStartup {
					g.SegmentedRow(startupTitle, startupDesc, normalizeStartupBehavior(a.StartupBehavior), a.SetStartupBehavior,
						a.t("settings.general.startupRestore"), a.t("settings.general.startupFresh"))
				}
				if showBackground {
					bgSig := ui.NewSignal(a.BackgroundRuns)
					g.SwitchRowSignal("set-background-runs", backgroundTitle, backgroundDesc, bgSig, func(on bool) {
						a.setBackgroundRuns(on)
						if a.BackgroundRuns != on {
							bgSig.Set(a.BackgroundRuns)
						}
					})
				}
				if showRecovery {
					g.SegmentedRow(recoveryTitle, recoveryDesc, config.NormalizeRestartRecoveryMode(a.RestartRecoveryMode), a.SetRestartRecoveryMode,
						a.t("settings.general.recoveryPrompt"), a.t("settings.general.recoveryAuto"), a.t("settings.general.recoveryOff"))
				}
				if showKeepMenu {
					g.SwitchRow("set-keep-in-menubar", keepMenuTitle, keepMenuDesc, a.KeepInMenuBar, a.SetKeepInMenuBar)
				}
				if showSleep {
					g.SwitchRow("set-prevent-sleep", sleepTitle, sleepDesc, a.PreventSleep, a.SetPreventSleep)
				}
				if showConfirmQuit {
					g.SwitchRow("set-confirm-quit", confirmQuitTitle, confirmQuitDesc, a.ConfirmOnQuit, a.SetConfirmOnQuit)
				}
			})
		}

		// Group 4: Network & Data
		if showGroupData {
			components.GroupedSettings(pal, "set-grp-gen-data", a.t("settings.general.groupNetworkData"), "", func(g *components.SettingGroup) {
				if showProxy {
					proxySig := ui.NewSignal(config.NormalizeProxyMode(a.ProxyMode))
					g.SegmentedRowSignal(proxyTitle, proxyDesc, proxySig, func(v int) {
						_ = a.SetProxyConfig(v, a.ProxyURL, a.NoProxy)
					}, a.t("settings.general.proxySystem"), a.t("settings.general.proxyDirect"), a.t("settings.general.proxyCustom"))

					ui.Show(func() bool { return proxySig.Get() == config.ProxyModeCustom }, func() {
						applyProxy := func(string) {
							_ = a.SetProxyConfig(config.ProxyModeCustom, a.sig.proxyURL.Peek(), a.sig.noProxy.Peek())
						}
						components.InsetSettingRow(pal, true, proxyURLTitle, proxyURLDesc, func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Box().Style(s.Width(220)).Children(func() {
									components.ImmersiveTextField(pal, "set-proxy-url", a.sig.proxyURL, "http://127.0.0.1:7890").OnSubmit(func() {
										applyProxy(a.sig.proxyURL.Peek())
									})
								})
								components.SecondaryButton(pal, a.t("settings.general.apply"), nil).
									Key("set-proxy-apply").
									OnClick(func() {
										applyProxy(a.sig.proxyURL.Peek())
									})
							})
						})
						components.InsetSettingRow(pal, true, noProxyTitle, noProxyDesc, func() {
							ui.Box().Style(s.Width(240)).Children(func() {
								components.ImmersiveTextField(pal, "set-no-proxy", a.sig.noProxy, "localhost,127.0.0.1,.local").OnSubmit(func() {
									applyProxy("")
								})
							})
						})
					})
				}

				if showDataDir {
					dirText := compactDisplayPath(a.effectiveDataDir())
					desc := dataDirDesc
					if dirText != "" {
						desc = dirText
					}
					g.Row(dataDirTitle, desc, func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							components.SecondaryButton(pal, a.t("settings.general.copyPath"), icons.copyIcon).
								Key("set-datadir-copy").
								OnClick(func() {
									a.copyDataDir()
								})
							components.SecondaryButton(pal, a.t("settings.general.openDir"), icons.folder).
								Key("set-datadir-open").
								OnClick(func() {
									a.openDataDir()
								})
						})
					})
				}

				if showBackup {
					g.Row(backupTitle, backupDesc, func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							components.SecondaryButton(pal, a.t("settings.general.exportConfig"), icons.arrowUp).
								Key("set-config-export").
								OnClick(func() {
									a.exportPreferencesDialog()
								})
							components.SecondaryButton(pal, a.t("settings.general.importConfig"), icons.arrowDown).
								Key("set-config-import").
								OnClick(func() {
									a.importPreferencesDialog()
								})
						})
					})
				}

				if showCache {
					g.Row(cacheTitle, cacheDesc, func() {
						ui.Dynamic(func() {
							_ = a.sig.settingsRev.Get()
							ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								components.Badge(pal.Surface, pal.TextSecondary, formatByteSize(a.cacheSizeBytes))
								components.SecondaryButton(pal, a.t("settings.general.clearCache"), icons.trash).
									Key("set-cache-clear").
									OnClick(func() {
										a.ClearLocalCache()
									})
							})
						})
					})
				}

				if showCLI {
					ui.Dynamic(func() {
						_ = a.sig.settingsRev.Get()
						st := a.cliStatus
						desc := cliDesc
						if st.Installed && st.LinkPath != "" {
							desc = a.tf("settings.general.cliInstalledAt", map[string]any{"path": compactDisplayPath(st.LinkPath)})
						}
						components.InsetSettingRow(pal, true, cliTitle, desc, func() {
							ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								if st.Installed {
									components.Badge(pal.SuccessBg, pal.Success, a.t("settings.general.cliStatusInstalled"))
									components.SecondaryButton(pal, a.t("settings.general.cliUninstall"), icons.trash).
										Key("set-cli-uninstall").
										OnClick(func() {
											a.uninstallCLICommand()
										})
								} else {
									components.Badge(pal.Surface, pal.TextMuted, a.t("settings.general.cliStatusNotInstalled"))
									components.SecondaryButton(pal, a.t("settings.general.cliInstall"), icons.terminal).
										Key("set-cli-install").
										OnClick(func() {
											a.installCLICommand()
										})
								}
							})
						})
					})
				}
			})
		}
	})
	return true
}

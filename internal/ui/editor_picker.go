package mycodeui

import (
	"runtime"
	"slices"
	"strings"

	"mycode/internal/components"
	"mycode/internal/git"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) resetSelectedEditorToSettings() {
	a.installedEditorsMu.Lock()
	a.selectedEditorID = ""
	a.installedEditorsMu.Unlock()
}

func (a *App) setSelectedEditorID(id string) {
	a.installedEditorsMu.Lock()
	a.selectedEditorID = strings.TrimSpace(id)
	a.installedEditorsMu.Unlock()
	a.markChat()
}

// ensureInstalledEditorsLoaded discovers locally installed code editors once on
// a background goroutine (or synchronously when a deterministic test hook is
// installed) and pre-decodes their real Retina app icons for instant rendering.
func (a *App) ensureInstalledEditorsLoaded() {
	a.installedEditorsMu.Lock()
	if a.installedEditorsLoaded || a.installedEditorsLoading {
		a.installedEditorsMu.Unlock()
		return
	}
	if a.discoverEditorsFunc != nil {
		fn := a.discoverEditorsFunc
		a.installedEditorsLoaded = true
		a.installedEditorsMu.Unlock()
		eds := fn()
		a.preloadEditorIcons(eds)
		a.installedEditorsMu.Lock()
		a.installedEditors = eds
		a.installedEditorsMu.Unlock()
		return
	}
	if a.Win == nil {
		// Headless tests without an explicit discovery hook should not launch
		// host filesystem scans (/Applications, PATH) that race with frames.
		a.installedEditorsLoaded = true
		a.installedEditorsMu.Unlock()
		return
	}
	a.installedEditorsLoading = true
	a.installedEditorsMu.Unlock()

	a.launchEditorScan()
}

func (a *App) refreshInstalledEditors() {
	a.installedEditorsMu.Lock()
	if a.installedEditorsLoading {
		a.installedEditorsMu.Unlock()
		return
	}
	if a.discoverEditorsFunc != nil {
		fn := a.discoverEditorsFunc
		a.installedEditorsMu.Unlock()
		eds := fn()
		a.preloadEditorIcons(eds)
		a.installedEditorsMu.Lock()
		a.installedEditors = eds
		a.installedEditorsLoaded = true
		a.installedEditorsMu.Unlock()
		a.markSettings()
		a.markChat()
		a.Sync()
		return
	}
	a.installedEditorsLoading = true
	a.installedEditorsMu.Unlock()

	a.launchEditorScan()
}

func (a *App) launchEditorScan() {
	go func() {
		eds := git.DiscoverInstalledEditors()
		a.preloadEditorIcons(eds)
		a.installedEditorsMu.Lock()
		a.installedEditors = eds
		a.installedEditorsLoaded = true
		a.installedEditorsLoading = false
		a.installedEditorsMu.Unlock()
		a.runOnUI(func() {
			a.markSettings()
			a.markChat()
		})
	}()
}

func (a *App) preloadEditorIcons(eds []git.InstalledEditor) {
	all := make([]git.InstalledEditor, 0, len(eds)+1)
	all = append(all, eds...)
	all = append(all, git.SystemFileManagerEditor())
	for _, ed := range all {
		if strings.TrimSpace(ed.IconPath) == "" {
			continue
		}
		a.editorIconsMu.Lock()
		_, cached := a.editorIcons[ed.IconPath]
		a.editorIconsMu.Unlock()
		if cached {
			continue
		}
		pngBytes, err := git.ExtractAppIconPNG(ed.IconPath)
		if err != nil || len(pngBytes) == 0 {
			continue
		}
		bmp, err := ui.DecodeBitmapScaled(pngBytes, 64)
		if err != nil || bmp == nil {
			continue
		}
		a.editorIconsMu.Lock()
		if a.editorIcons == nil {
			a.editorIcons = make(map[string]ui.ImageSource, len(all))
		}
		a.editorIcons[ed.IconPath] = bmp
		a.editorIconsMu.Unlock()
	}
}

func (a *App) editorDisplayName(ed git.InstalledEditor) string {
	if ed.ID == "finder" || ed.IsFileMgr {
		if runtime.GOOS == "darwin" {
			return a.t("header.editorFinder")
		}
		return a.t("header.editorFolder")
	}
	if ed.Name != "" {
		return ed.Name
	}
	return a.t("header.ide")
}

func (a *App) editorIconBitmap(iconPath string) ui.ImageSource {
	if strings.TrimSpace(iconPath) == "" {
		return nil
	}
	a.editorIconsMu.Lock()
	bmp := a.editorIcons[iconPath]
	a.editorIconsMu.Unlock()
	return bmp
}

// editorDropdownItems returns all locally installed editors plus the Settings
// custom editor command when configured.
func (a *App) editorDropdownItems() []git.InstalledEditor {
	a.installedEditorsMu.Lock()
	out := make([]git.InstalledEditor, len(a.installedEditors))
	copy(out, a.installedEditors)
	a.installedEditorsMu.Unlock()

	if a.ExternalEditor == 3 && strings.TrimSpace(a.CustomEditorCmd) != "" {
		out = append([]git.InstalledEditor{{
			ID:        "custom",
			Name:      git.PresetNameForEditor(3, a.CustomEditorCmd),
			PresetIdx: 3,
		}}, out...)
	}
	return out
}

func (a *App) settingsDefaultEditorID() string {
	if id := strings.TrimSpace(a.ExternalEditorID); id != "" {
		// Honor legacy direct assignment `ExternalEditor = 3` (Custom) if
		// ExternalEditorID wasn't explicitly updated to "custom".
		if a.ExternalEditor == 3 && id != "custom" {
			return "custom"
		}
		return id
	}
	return git.DefaultEditorIDForPreset(a.ExternalEditor)
}

// SetExternalEditorChoice updates System Settings' default external editor to
// any locally discovered editor (or "custom"), persists preferences, and syncs
// the chat header dropdown immediately.
func (a *App) SetExternalEditorChoice(ed git.InstalledEditor) {
	id := strings.TrimSpace(ed.ID)
	if id == "" {
		id = git.DefaultEditorIDForPreset(ed.PresetIdx)
	}
	a.ExternalEditorID = id
	switch id {
	case "vscode":
		a.ExternalEditor = 0
	case "cursor":
		a.ExternalEditor = 1
	case "zed":
		a.ExternalEditor = 2
	case "custom":
		a.ExternalEditor = 3
	default:
		a.ExternalEditor = -1
	}
	a.resetSelectedEditorToSettings()
	if a.sig.externalEditor != nil {
		a.sig.externalEditor.Set(a.ExternalEditor)
	}
	a.SaveSettings()
	a.markSettings()
	a.markChat()
	a.Sync()
}

// settingsConfiguredEditor returns the InstalledEditor matching System Settings
// (resolving its real icon and name when installed locally).
func (a *App) settingsConfiguredEditor() git.InstalledEditor {
	defID := a.settingsDefaultEditorID()
	if defID == "custom" {
		lbl := a.t("settings.general.editorCustom")
		if cmd := strings.TrimSpace(a.CustomEditorCmd); cmd != "" {
			if name := git.PresetNameForEditor(3, cmd); name != "" && name != "Custom" {
				lbl = lbl + " (" + name + ")"
			}
		}
		return git.InstalledEditor{
			ID:        "custom",
			Name:      lbl,
			PresetIdx: 3,
		}
	}
	if defID == "finder" {
		fm := git.SystemFileManagerEditor()
		fm.Name = a.editorDisplayName(fm)
		return fm
	}
	a.installedEditorsMu.Lock()
	for _, ed := range a.installedEditors {
		if ed.ID == defID {
			a.installedEditorsMu.Unlock()
			return ed
		}
	}
	a.installedEditorsMu.Unlock()
	if a.ExternalEditor >= 0 && a.ExternalEditor <= 3 {
		return git.InstalledEditor{
			ID:        defID,
			Name:      git.PresetNameForEditor(a.ExternalEditor, a.CustomEditorCmd),
			PresetIdx: a.ExternalEditor,
		}
	}
	return git.InstalledEditor{
		ID:        defID,
		Name:      defID,
		PresetIdx: -1,
	}
}

func (a *App) openFileInConfiguredEditor(path string, line, col int) error {
	a.ensureInstalledEditorsLoaded()
	ed := a.activeSelectedEditor()
	return git.OpenFileInInstalledEditor(ed, a.CustomEditorCmd, path, line, col)
}

// activeSelectedEditor resolves the currently selected editor in the header
// dropdown, defaulting to the editor configured in System Settings.
func (a *App) activeSelectedEditor() git.InstalledEditor {
	items := a.editorDropdownItems()
	a.installedEditorsMu.Lock()
	selID := a.selectedEditorID
	a.installedEditorsMu.Unlock()

	if selID != "" {
		if selID == "finder" {
			fm := git.SystemFileManagerEditor()
			fm.Name = a.editorDisplayName(fm)
			return fm
		}
		for _, ed := range items {
			if ed.ID == selID {
				return ed
			}
		}
	}

	defID := a.settingsDefaultEditorID()
	if defID == "finder" {
		fm := git.SystemFileManagerEditor()
		fm.Name = a.editorDisplayName(fm)
		return fm
	}
	for _, ed := range items {
		if ed.ID == defID {
			return ed
		}
	}

	// Fallback display entry matching System Settings even before scan completes
	// or if the preset app isn't installed in /Applications.
	if a.ExternalEditor >= 0 && a.ExternalEditor <= 3 {
		return git.InstalledEditor{
			ID:        defID,
			Name:      git.PresetNameForEditor(a.ExternalEditor, a.CustomEditorCmd),
			PresetIdx: a.ExternalEditor,
		}
	}
	return git.InstalledEditor{
		ID:        defID,
		Name:      defID,
		PresetIdx: -1,
	}
}

func (a *App) openThreadInInstalledEditor(th *Thread, ed git.InstalledEditor) {
	if th == nil || th.IsDemo || !th.hasWorkspaceDir() {
		return
	}
	if a.openInstalledEditorFunc != nil {
		if err := a.openInstalledEditorFunc(ed, th.WorktreePath); err != nil {
			a.toast(a.tf("toast.editorError", map[string]any{"err": err.Error()}))
		}
		return
	}
	if err := git.OpenInInstalledEditor(ed, a.CustomEditorCmd, th.WorktreePath); err != nil {
		a.toast(a.tf("toast.editorError", map[string]any{"err": err.Error()}))
	}
}

func (a *App) renderEditorIcon(pal components.Palette, ed git.InstalledEditor, size, radius float32) {
	if ed.ID == "custom" {
		ui.Icon(icons.terminal).Style(
			style.FontSize(size-2),
			style.TextColor(pal.IconMuted),
			style.NoShrink(true),
		)
		return
	}
	if bmp := a.editorIconBitmap(ed.IconPath); bmp != nil {
		ui.Image(func() ui.ImageSource { return bmp }).
			Fit(ui.Contain).
			Key("ed-ico-"+ed.ID).
			Style(
				style.Width(size),
				style.Height(size),
				style.Radius(radius),
				style.NoShrink(true),
			)
		return
	}
	fallbackIcon := icons.external
	if ed.ID == "finder" || ed.IsFileMgr {
		fallbackIcon = icons.folder
	}
	ui.Icon(fallbackIcon).Style(
		style.FontSize(size-1),
		style.TextColor(pal.IconMuted),
		style.NoShrink(true),
	)
}

func (a *App) renderEditorDropdown(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, _ bool) {
	a.ensureInstalledEditorsLoaded()
	open := tab.ensureEditorPickerOpenSig()
	tok := components.MesoSettingsTokens()

	rimIdle := style.LightDark(style.RGBA(0, 0, 0, 0.085), style.RGBA(255, 255, 255, 0.10))
	rimOpen := style.LightDark(style.RGBA(0, 122, 255, 0.45), style.RGBA(61, 139, 255, 0.52))
	pillBg := style.LightDark(style.Hex("#FFFFFF"), style.Hex("#28282B"))

	// Compact split button: [ RealAppIcon | v ]
	// Left click directly opens current workspace in the selected app;
	// Right chevron click drops down all installed editors + system Finder/folder.
	splitAnchor := ui.Row().
		Key("open-ide-"+tab.ID).
		Style(
			style.Width(58),
			style.Height(28),
			style.Radius(8),
			style.Overflow(style.Clip),
			style.Align(style.Stretch),
			style.NoShrink(true),
			style.Background(pillBg),
			style.BorderWidth(0.5),
			style.BorderColor(func() style.Color {
				if open.Get() {
					return rimOpen
				}
				return rimIdle
			}),
			components.HoverTransition,
		)

	watchEditors := func() {
		if a.sig.chatRev != nil {
			a.sig.chatRev.Get()
		}
		if a.sig.settingsRev != nil {
			a.sig.settingsRev.Get()
		}
	}
	selected := ui.NewMemo(func() git.InstalledEditor {
		watchEditors()
		return a.activeSelectedEditor()
	})
	splitAnchor.Children(func() {
		// Left half: real app icon — 1-click direct launch.
		ui.DynamicOn(selected.Get, func(cur git.InstalledEditor) {
			dispName := a.editorDisplayName(cur)
			tip := a.tf("header.editorOpenWith", map[string]any{"name": dispName})
			launchBtn := ui.ButtonBase().
				Key("open-ide-launch-"+tab.ID).
				Label(tip).
				Tooltip(tip).
				Style(
					style.Width(35),
					style.Height(style.Fill),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Cursor(style.CursorPointer),
					style.NoShrink(true),
					style.Hover(style.Background(pal.SurfaceHover)),
					components.PressScale(0.95),
					components.HoverTransition,
				).
				OnClick(func() {
					if open.Peek() {
						open.Set(false)
					}
					a.focusPane(pane)
					a.openThreadInInstalledEditor(t, a.activeSelectedEditor())
				})
			launchBtn.Children(func() {
				a.renderEditorIcon(pal, cur, 22, 4.5)
			})
		})

		// Crisp 0.5px vertical center divider.
		ui.Box().Style(
			style.Width(0.5),
			style.Height(style.Fill),
			style.Background(rimIdle),
			style.NoShrink(true),
		)

		// Right half: downward chevron — opens installed editor + system folder menu.
		menuTip := a.t("header.editorSwitchMenu")
		menuBtn := ui.ButtonBase().
			Key("open-ide-menu-"+tab.ID).
			Label(menuTip).
			Tooltip(menuTip).
			Style(
				style.Width(22),
				style.Height(style.Fill),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.Cursor(style.CursorPointer),
				style.NoShrink(true),
				style.Background(func() style.Color {
					if open.Get() {
						return pal.SurfaceHover
					}
					return style.Transparent
				}),
				style.Hover(style.Background(pal.SurfaceHover)),
				components.PressScale(0.95),
				components.HoverTransition,
			).
			OnClick(func() {
				a.focusPane(pane)
				next := !open.Peek()
				if next {
					a.ClosePluginPopover()
					a.CloseTaskOverview()
					a.closeTopBarMenu()
				}
				open.Set(next)
			})
		menuBtn.Children(func() {
			ui.Icon(icons.chevronD).Style(
				style.FontSize(11),
				style.TextColor(pal.TextSecondary),
				style.NoShrink(true),
			)
		})
	})

	ui.PopoverBase(splitAnchor, open, func(panel ui.Element) {
		panel.Key("editor-picker-popover-"+tab.ID).Style(
			components.MenuSurface(pal),
			components.PopoverDownTransition,
			style.Width(248),
			style.Padding(6),
			style.Gap(4),
		).Children(func() {
			// Popover header: "选择编辑器打开" + manual rescan button.
			ui.Row().Style(
				style.Width(style.Fill),
				style.Padding(3, 8, 4, 8),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(8),
			).Children(func() {
				ui.Text(a.t("header.editorOpenIn")).Style(
					style.FontSize(11),
					style.FontWeight(components.WeightSemibold),
					style.TextColor(pal.TextMuted),
					style.SingleLine(true),
				)
				components.IconButton(pal, a.t("header.editorRefresh"), icons.refresh, false).
					Key("editor-picker-refresh-"+tab.ID).
					Tooltip(a.t("header.editorRefresh")).
					Style(style.Width(22), style.Height(22)).
					OnClick(func() {
						a.refreshInstalledEditors()
					})
			})

			ui.Box().Style(
				style.Width(style.Fill),
				style.Height(0.5),
				style.Background(pal.BorderSubtle),
				style.NoShrink(true),
			)

			choices := ui.NewMemoFunc(func() []git.InstalledEditor {
				watchEditors()
				return a.editorDropdownItems()
			}, slices.Equal[[]git.InstalledEditor])
			defaultID := ui.NewMemo(func() string {
				watchEditors()
				return a.settingsDefaultEditorID()
			})
			ui.Dynamic(func() {
				items := choices.Get()
				cur := selected.Get()
				defID := defaultID.Get()
				fm := git.SystemFileManagerEditor()
				fm.Name = a.editorDisplayName(fm)

				renderMenuRow := func(editor git.InstalledEditor, keySuffix string) {
					dispName := a.editorDisplayName(editor)
					isSelected := editor.ID == cur.ID
					isDefault := editor.ID == defID
					rowBg := style.Transparent
					if isSelected {
						rowBg = pal.SurfaceMuted
					}
					itemBtn := ui.ButtonBase().
						Key("editor-item-"+tab.ID+"-"+keySuffix).
						Label(dispName).
						Style(
							style.Width(style.Fill),
							style.Padding(6, 8),
							style.Gap(9),
							style.Radius(7),
							style.Align(style.Center),
							style.Background(rowBg),
							style.Cursor(style.CursorPointer),
							style.Hover(style.Background(pal.SurfaceHover)),
							components.PressScale(0.99),
							components.HoverTransition,
						).
						OnClick(func() {
							open.Set(false)
							a.focusPane(pane)
							a.setSelectedEditorID(editor.ID)
							a.openThreadInInstalledEditor(t, editor)
						})
					itemBtn.Children(func() {
						a.renderEditorIcon(pal, editor, 21, 4.5)
						ui.Text(dispName).Style(
							style.FontSize(12.5),
							style.FontWeight(components.WeightMedium),
							style.TextColor(pal.Text),
							style.SingleLine(true),
							style.Grow(1),
							style.MinWidth(0),
						)
						if isDefault {
							ui.Box().Style(
								style.Padding(1, 5.5),
								style.Radius(components.RadiusPill),
								style.Background(tok.ControlBg),
								style.NoShrink(true),
							).Children(func() {
								ui.Text(a.t("header.editorDefault")).Style(
									style.FontSize(10),
									style.FontWeight(components.WeightMedium),
									style.TextColor(pal.TextMuted),
									style.SingleLine(true),
								)
							})
						}
						if isSelected {
							ui.Icon(icons.check).Style(
								style.FontSize(13),
								style.TextColor(pal.Link),
								style.NoShrink(true),
							)
						}
					})
				}

				ui.ScrollView().
					Key("editor-picker-list-"+tab.ID).
					Scrollbars(false).
					Style(style.Width(style.Fill), style.MaxHeight(320), style.Gap(2)).
					Children(func() {
						for _, ed := range items {
							renderMenuRow(ed, ed.ID)
						}
						if len(items) > 0 {
							ui.Box().Style(
								style.Width(style.Fill),
								style.Height(0.5),
								style.Margin(3, 4),
								style.Background(pal.BorderSubtle),
								style.NoShrink(true),
							)
						}
						// Direct system folder / Finder open option with real Finder icon.
						renderMenuRow(fm, "finder")
					})
			})
		})
	}, ui.Placement{Side: ui.SideBottom, Align: style.End, Offset: 6, EdgeMargin: 12})
}

// renderSettingsEditorDropdown renders the unified real-icon installed-editor
// dropdown select control inside Settings -> General -> External Editor.
func (a *App) renderSettingsEditorDropdown(pal components.Palette) {
	a.ensureInstalledEditorsLoaded()
	open := a.sig.settingsEditorPickerOpen
	if open == nil {
		open = ui.NewSignal(false)
		a.sig.settingsEditorPickerOpen = open
	}
	tok := components.MesoSettingsTokens()
	triggerLabel := func() string {
		if a.sig.settingsRev != nil {
			_ = a.sig.settingsRev.Get()
		}
		if a.sig.chatRev != nil {
			_ = a.sig.chatRev.Get()
		}
		ed := a.settingsConfiguredEditor()
		if ed.Name != "" {
			return ed.Name
		}
		return a.t("header.ide")
	}

	rimIdle := style.LightDark(style.RGBA(0, 0, 0, 0.06), style.RGBA(255, 255, 255, 0.08))
	rimHover := style.LightDark(style.RGBA(0, 0, 0, 0.11), style.RGBA(255, 255, 255, 0.14))
	rimOpen := style.LightDark(style.RGBA(0, 122, 255, 0.42), style.RGBA(61, 139, 255, 0.48))

	trigger := ui.ButtonBase().
		Key("set-external-editor-picker").
		Label(triggerLabel).
		Style(
			style.Width(204),
			style.Height(30),
			style.Padding(0, 10, 0, 10),
			style.Gap(8),
			style.Radius(8),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Cursor(style.CursorPointer),
			style.NoShrink(true),
			style.BorderWidth(0.5),
			style.Background(func() style.Color {
				if open.Get() {
					return tok.InputFocusBg
				}
				return tok.InputBg
			}),
			style.BorderColor(func() style.Color {
				if open.Get() {
					return rimOpen
				}
				return rimIdle
			}),
			style.Hover(style.Background(tok.InputHoverBg), style.BorderColor(rimHover)),
			components.PressScale(0.985),
			components.HoverTransition,
		).
		OnClick(func() {
			open.Set(!open.Peek())
		})

	trigger.Children(func() {
		ui.Dynamic(func() {
			if a.sig.settingsRev != nil {
				_ = a.sig.settingsRev.Get()
			}
			if a.sig.chatRev != nil {
				_ = a.sig.chatRev.Get()
			}
			cur := a.settingsConfiguredEditor()
			lbl := cur.Name
			if lbl == "" {
				lbl = a.t("header.ide")
			}
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Align(style.Center), style.Gap(7)).Children(func() {
				if cur.ID == "custom" {
					ui.Icon(icons.terminal).Style(style.FontSize(14), style.TextColor(pal.IconMuted), style.NoShrink(true))
				} else {
					a.renderEditorIcon(pal, cur, 19, 4)
				}
				ui.Text(lbl).Style(
					style.FontSize(12.5),
					style.FontWeight(components.WeightMedium),
					style.TextColor(pal.Text),
					style.SingleLine(true),
					style.MinWidth(0),
				)
			})
		})
		ui.Icon(icons.chevronD).Style(
			style.FontSize(11),
			style.TextColor(pal.IconMuted),
			style.NoShrink(true),
		)
	})

	ui.PopoverBase(trigger, open, func(panel ui.Element) {
		panel.Key("set-external-editor-popover").Style(
			components.MenuSurface(pal),
			components.PopoverDownTransition,
			style.Width(264),
			style.Padding(6),
			style.Gap(4),
		).Children(func() {
			ui.Row().Style(
				style.Width(style.Fill),
				style.Padding(3, 8, 4, 8),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(8),
			).Children(func() {
				ui.Text(a.t("settings.general.editor")).Style(
					style.FontSize(11),
					style.FontWeight(components.WeightSemibold),
					style.TextColor(pal.TextMuted),
					style.SingleLine(true),
				)
				components.IconButton(pal, a.t("header.editorRefresh"), icons.refresh, false).
					Key("set-editor-picker-refresh").
					Tooltip(a.t("header.editorRefresh")).
					Style(style.Width(22), style.Height(22)).
					OnClick(func() {
						a.refreshInstalledEditors()
					})
			})

			ui.Box().Style(
				style.Width(style.Fill),
				style.Height(0.5),
				style.Background(pal.BorderSubtle),
				style.NoShrink(true),
			)

			ui.Dynamic(func() {
				if a.sig.settingsRev != nil {
					_ = a.sig.settingsRev.Get()
				}
				if a.sig.chatRev != nil {
					_ = a.sig.chatRev.Get()
				}
				a.installedEditorsMu.Lock()
				installed := make([]git.InstalledEditor, len(a.installedEditors))
				copy(installed, a.installedEditors)
				a.installedEditorsMu.Unlock()

				defID := a.settingsDefaultEditorID()

				ui.ScrollView().
					Key("set-editor-picker-list").
					Scrollbars(false).
					Style(style.Width(style.Fill), style.MaxHeight(300), style.Gap(2)).
					Children(func() {
						if len(installed) == 0 {
							ui.Box().Style(style.Width(style.Fill), style.Padding(10, 10)).Children(func() {
								ui.Text(a.t("header.editorEmpty")).Style(
									style.FontSize(12),
									style.TextColor(pal.TextMuted),
								)
							})
						}
						for _, ed := range installed {
							editor := ed
							isSelected := editor.ID == defID
							rowBg := style.Transparent
							if isSelected {
								rowBg = pal.SurfaceMuted
							}
							itemBtn := ui.ButtonBase().
								Key("set-editor-item-"+editor.ID).
								Label(editor.Name).
								Style(
									style.Width(style.Fill),
									style.Padding(6, 8),
									style.Gap(9),
									style.Radius(7),
									style.Align(style.Center),
									style.Background(rowBg),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover)),
									components.PressScale(0.99),
									components.HoverTransition,
								).
								OnClick(func() {
									open.Set(false)
									a.SetExternalEditorChoice(editor)
								})
							itemBtn.Children(func() {
								a.renderEditorIcon(pal, editor, 21, 4.5)
								ui.Text(editor.Name).Style(
									style.FontSize(12.5),
									style.FontWeight(components.WeightMedium),
									style.TextColor(pal.Text),
									style.SingleLine(true),
									style.Grow(1),
									style.MinWidth(0),
								)
								if isSelected {
									ui.Icon(icons.check).Style(
										style.FontSize(13),
										style.TextColor(pal.Link),
										style.NoShrink(true),
									)
								}
							})
						}

						// Divider + System Folder (Finder) + Custom Command at bottom.
						ui.Box().Style(
							style.Width(style.Fill),
							style.Height(0.5),
							style.Margin(3, 4),
							style.Background(pal.BorderSubtle),
							style.NoShrink(true),
						)
						fm := git.SystemFileManagerEditor()
						fmName := a.editorDisplayName(fm)
						fm.Name = fmName
						fmSelected := defID == "finder"
						fmBg := style.Transparent
						if fmSelected {
							fmBg = pal.SurfaceMuted
						}
						fmBtn := ui.ButtonBase().
							Key("set-editor-item-finder").
							Label(fmName).
							Style(
								style.Width(style.Fill),
								style.Padding(6, 8),
								style.Gap(9),
								style.Radius(7),
								style.Align(style.Center),
								style.Background(fmBg),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Background(pal.SurfaceHover)),
								components.PressScale(0.99),
								components.HoverTransition,
							).
							OnClick(func() {
								open.Set(false)
								a.SetExternalEditorChoice(fm)
							})
						fmBtn.Children(func() {
							a.renderEditorIcon(pal, fm, 21, 4.5)
							ui.Text(fmName).Style(
								style.FontSize(12.5),
								style.FontWeight(components.WeightMedium),
								style.TextColor(pal.Text),
								style.SingleLine(true),
								style.Grow(1),
								style.MinWidth(0),
							)
							if fmSelected {
								ui.Icon(icons.check).Style(
									style.FontSize(13),
									style.TextColor(pal.Link),
									style.NoShrink(true),
								)
							}
						})

						customSelected := defID == "custom"
						customBg := style.Transparent
						if customSelected {
							customBg = pal.SurfaceMuted
						}
						customLbl := a.t("settings.general.editorCustom")
						customBtn := ui.ButtonBase().
							Key("set-editor-item-custom").
							Label(customLbl).
							Style(
								style.Width(style.Fill),
								style.Padding(6, 8),
								style.Gap(9),
								style.Radius(7),
								style.Align(style.Center),
								style.Background(customBg),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Background(pal.SurfaceHover)),
								components.PressScale(0.99),
								components.HoverTransition,
							).
							OnClick(func() {
								open.Set(false)
								a.SetExternalEditorChoice(git.InstalledEditor{
									ID:        "custom",
									Name:      customLbl,
									PresetIdx: 3,
								})
							})
						customBtn.Children(func() {
							ui.Box().Style(
								style.Width(18),
								style.Height(18),
								style.Align(style.Center),
								style.Justify(style.Center),
								style.NoShrink(true),
							).Children(func() {
								ui.Icon(icons.terminal).Style(style.FontSize(14), style.TextColor(pal.IconMuted))
							})
							ui.Text(customLbl).Style(
								style.FontSize(12.5),
								style.FontWeight(components.WeightMedium),
								style.TextColor(pal.Text),
								style.SingleLine(true),
								style.Grow(1),
								style.MinWidth(0),
							)
							if customSelected {
								ui.Icon(icons.check).Style(
									style.FontSize(13),
									style.TextColor(pal.Link),
									style.NoShrink(true),
								)
							}
						})
					})
			})
		})
	}, ui.Placement{Side: ui.SideBottom, Align: style.End, Offset: 6, EdgeMargin: 12})
}

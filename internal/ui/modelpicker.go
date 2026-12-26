package mycodeui

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ModelPickerState tracks the floating Agent/Model selector popover and its
// cascading Thinking-effort submenu. In an active chat a provider change
// remains local to the composer until the next message is sent.
type ModelPickerState struct {
	Open        bool
	ForSettings bool
	PaneID      string
	TabID       string
	IsBlankTab  bool
	Provider    Provider
	Anchor      ui.Rect
	SubmenuIdx  int     // Index in choices whose Thinking-effort side card is open (-1 = none)
	SubmenuTopY float32 // Vertical alignment anchor for the floating Thinking-effort card
	UsageOpen   bool    // True while the cascading Quota Usage side card is open
	UsageTopY   float32 // Vertical alignment anchor for the floating Quota Usage card
	CustomDraft string
	workDir     string
	customSig   *ui.Signal[string]
	submenuRev  *ui.Signal[int]

	handoffSearch *ui.Signal[string] // Non-nil while browsing agents for a new chat.
}

func (m *ModelPickerState) ensureSubmenuRev() *ui.Signal[int] {
	if m.submenuRev == nil {
		m.submenuRev = ui.NewSignal(0)
	}
	return m.submenuRev
}

func (m *ModelPickerState) bumpSubmenu() {
	sig := m.ensureSubmenuRev()
	sig.Set(sig.Peek() + 1)
}

func (m *ModelPickerState) ensureCustomSig() *ui.Signal[string] {
	if m.customSig == nil {
		m.customSig = ui.NewSignal(m.CustomDraft)
	}
	return m.customSig
}

func (a *App) modelsForProvider(p Provider) []agent.ModelChoice {
	return a.modelsForWorkspace(p, "")
}

func (a *App) modelsForWorkspace(p Provider, workDir string) []agent.ModelChoice {
	if p == "" {
		return nil
	}
	status := a.CLIStatus[agent.Provider(p)]
	if catalog := a.modelCatalogs[modelCatalogKey{p, workDir}]; catalog != nil && catalog.status == status && len(catalog.models) > 0 {
		return catalog.models
	}
	if catalog := a.modelCatalogs[modelCatalogKey{p, ""}]; catalog != nil && catalog.status == status && len(catalog.models) > 0 {
		return catalog.models
	}
	if list := a.ProviderModels[p]; len(list) > 0 {
		return list
	}
	return a.providerRegistry().DefaultModels(agent.Provider(p))
}

func (a *App) canSelectAgent(p Provider) bool {
	_, installed := a.isCLIInstalled(p)
	return a.EnabledAgents[p] && installed
}

func (a *App) selectableAgents() []modelOption {
	var agents []modelOption
	for _, opt := range a.providerCatalog() {
		if a.canSelectAgent(opt.Provider) {
			agents = append(agents, opt)
		}
	}
	return agents
}

func (a *App) preferredAgent(agents []modelOption) modelOption {
	for _, opt := range agents {
		if opt.Provider == a.LastProvider {
			return opt
		}
	}
	if len(agents) > 0 {
		return agents[0]
	}
	return modelOption{}
}

func (a *App) syncBlankAgent(tab *ChatTab) modelOption {
	agents := a.selectableAgents()
	for _, opt := range agents {
		if opt.Provider == tab.NewProvider {
			return opt
		}
	}
	opt := a.preferredAgent(agents)
	if opt.Provider != tab.NewProvider {
		// Model IDs and permission modes belong to the selected provider.
		tab.NewServiceTier = ""
		tab.NewProvider = opt.Provider
		tab.NewModelID = a.defaultModelIDFor(opt.Provider)
		tab.NewEffort = a.defaultEffortFor(opt.Provider)
		tab.NewMode = a.defaultModeFor(opt.Provider)
	}
	return opt
}

func (a *App) agentUnavailableLabel(p Provider) string {
	if p == "" {
		return a.t("cli.noAvailableAgent")
	}
	if !a.providerRegistered(p) {
		return a.tf("chat.missingProviderTitle", map[string]any{"agent": a.providerDisplayName(p)})
	}
	return a.tf("cli.agentNotDetected", map[string]any{"agent": a.providerDisplayName(p)})
}

func (a *App) renderAgentUnavailable(pal components.Palette, p Provider) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
		ui.Text(a.agentUnavailableLabel(p)).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
		components.GhostButton(pal, a.t("cli.openAgentSettings"), icons.sliders, pal.Text, false).OnClick(func() {
			a.closeModelPicker()
			a.SettingsSearch = ""
			a.SettingsSection = settingsSecAgents
			a.OpenSettings()
			a.Sync()
		})
	})
}

func (a *App) defaultModelIDFor(p Provider) string {
	if a.DefaultModels == nil {
		return ""
	}
	return a.DefaultModels[p]
}

func (a *App) defaultEffortFor(p Provider) string {
	if a.DefaultEfforts == nil {
		return ""
	}
	return a.DefaultEfforts[p]
}

func (a *App) defaultModeFor(p Provider) agent.PermissionMode {
	var saved agent.PermissionMode
	if p != "" {
		saved = a.DefaultModes[p]
	}
	return a.agentService().Permission(agent.Provider(p), saved, "")
}

func providerDisplayName(p Provider) string {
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
	return string(p)
}

func (a *App) localizedEffortLabel(p Provider, level, fallback string) string {
	if p == "universal" && level == "default" {
		return a.t("universal.defaultEffort")
	}
	key := strings.ToLower(strings.TrimSpace(level))
	if p == ProviderCodex {
		// Keep the advanced Codex mode names consistent with ChatGPT across locales.
		switch key {
		case "max", "ultra", "persistent":
			return a.t("model.codex.effort." + key)
		}
	}
	switch key {
	case "low":
		return a.t("model.effort.low")
	case "medium":
		return a.t("model.effort.medium")
	case "high":
		return a.t("model.effort.high")
	case "xhigh", "extra_high", "extra-high":
		return a.t("model.effort.xhigh")
	case "max":
		return a.t("model.effort.max")
	case "ultra":
		return a.t("model.effort.ultra")
	default:
		if fallback != "" {
			return fallback
		}
		return level
	}
}

func (a *App) modelDisplayLabel(p Provider, modelID, effort string) (baseLabel, effortLabel string) {
	if strings.TrimSpace(modelID) == "" {
		if p == "universal" {
			return a.t("universal.name"), ""
		}
		return a.t("model.default"), ""
	}
	for _, m := range a.modelsForProvider(p) {
		if matched, activeLvl := m.MatchesModel(modelID, effort); matched {
			if p == "universal" {
				m.Label = strings.TrimPrefix(m.Label, "★ ")
			}
			if activeLvl != "" {
				return m.Label, a.localizedEffortLabel(p, activeLvl, activeLvl)
			}
			return m.Label, ""
		}
	}
	if p == "universal" {
		modelID = universalModelName(modelID)
	}
	if effort != "" {
		return modelID, a.localizedEffortLabel(p, effort, effort)
	}
	return modelID, ""
}

// composerModelLabel formats the concise pill label shown on the composer bar,
// e.g. "Claude", "Claude Opus · High", or "Gemini 4 Neon · High".
func (a *App) composerModelLabel(p Provider, modelID, effort string, compact bool) string {
	provName := a.providerDisplayName(p)
	if compact {
		if modelID != "" {
			if p == "universal" {
				modelID = universalModelName(modelID)
			}
			return truncateRunes(modelID, 12)
		}
		return provName
	}
	if strings.TrimSpace(modelID) == "" {
		return provName
	}
	baseLbl, effLbl := a.modelDisplayLabel(p, modelID, effort)
	name := baseLbl
	if !strings.HasPrefix(strings.ToLower(name), strings.ToLower(provName)) && p != ProviderAntigravity && p != ProviderOpenCode && p != ProviderHermes && p != ProviderZCode && p != ProviderPi && p != ProviderMiMoCode && p != ProviderKimi && p != ProviderDSH && p != ProviderDroid {
		name = provName + " · " + name
	}
	if effLbl != "" {
		return truncateRunes(name, 16) + " · " + effLbl
	}
	return truncateRunes(name, 20)
}

// SimplePickerState tracks the lightweight floating dropdown for selecting a
// repository, branch, permission mode, goal action, or composer context item.
type SimplePickerState struct {
	Open       bool
	Kind       string // "repo", "branch", "worktree", "goal", "mode", or "context"
	PaneID     string
	TabID      string
	Anchor     ui.Rect
	TargetArea *ui.TextAreaElement
}

// anchoredPopoverCard places a floating popover directly above anchor by
// pinning its bottom edge (never setting both Top and Bottom, which would
// stretch the card in absolute layout). Falling back below anchor only occurs
// when the trigger sits near the top of the window without enough vertical room.
func anchoredPopoverCard(pal components.Palette, key string, anchor ui.Rect, cardW, minAbove float32, zIndex int, winBounds ui.Rect) (ui.Element, float32, float32) {
	const pad float32 = 10
	const gap float32 = 6
	px := components.ClampX(anchor.X, cardW, pad, winBounds)
	if winBounds.H > 0 && anchor.Y >= minAbove {
		bottom := max(pad, winBounds.H-anchor.Y+gap)
		maxH := max(float32(120), anchor.Y-gap-pad)
		card := components.MenuCardBottom(pal, key, px, bottom, cardW, zIndex).Style(s.MaxHeight(maxH))
		approxTop := max(pad, anchor.Y-gap-minAbove)
		return card, px, approxTop
	}
	py := max(pad, anchor.Y+anchor.H+gap)
	if winBounds.H > 0 && py+120+pad > winBounds.H {
		py = max(pad, winBounds.H-120-pad)
	}
	return components.MenuCard(pal, key, px, py, cardW, zIndex), px, py
}

func (a *App) openSimplePicker(kind string, pane *ChatPane, tab *ChatTab, anchor ui.Rect) {
	a.closeTabContextMenu()
	a.closeModelPicker()
	a.SimplePicker = SimplePickerState{
		Open:   true,
		Kind:   kind,
		PaneID: pane.ID,
		TabID:  tab.ID,
		Anchor: anchor,
	}
	a.markOverlays()
}

func (a *App) renderSimplePickerPopover(pal components.Palette) {
	ui.Show(func() bool { return a.sig.simplePickerOpen.Get() }, func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			if !a.SimplePicker.Open {
				return
			}
			pane, _, tab := a.findPaneAndTab(a.SimplePicker.PaneID, a.SimplePicker.TabID)
			if tab == nil {
				return
			}
			winBounds := a.currentWinBounds()
			if a.SimplePicker.Kind == "context" {
				a.renderComposerContextMenu(pal, pane, tab, winBounds)
				return
			}
			if a.SimplePicker.Kind == "goal" {
				a.renderGoalMenu(pal, pane, tab, winBounds)
				return
			}
			if a.SimplePicker.Kind == "mode" {
				a.renderModePickerPopover(pal, tab, winBounds)
				return
			}
			if len(a.Repos) == 0 {
				return
			}

			const cardW float32 = 250

			components.MenuBackdrop("simple-picker-backdrop", 80, func() {
				a.SimplePicker.Open = false
				a.markOverlays()
			})

			titleKey := "picker.selectRepo"
			switch a.SimplePicker.Kind {
			case "branch":
				titleKey = "picker.selectBranch"
			case "worktree":
				titleKey = "picker.selectWorktree"
			}

			card, _, _ := anchoredPopoverCard(pal, "simple-picker-card", a.SimplePicker.Anchor, cardW, 180, 81, winBounds)
			card.Style(s.Padding(8), s.Gap(6)).Children(func() {
				ui.Text(a.t(titleKey)).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.Padding(0, 4))

				ui.ScrollView().Key("simple-picker-scroll").Style(s.MaxHeight(196), s.Width(s.Fill)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						if a.SimplePicker.Kind == "repo" {
							curIdx := tab.NewRepoIdx % len(a.Repos)
							for i, r := range a.Repos {
								idx := i
								repo := r
								selected := tab.NewSessionMode != NewSessionQuick && idx == curIdx
								rowAttrs := []s.Attr{
									s.Width(s.Fill),
									s.Padding(7, 9),
									s.Radius(8),
									s.Justify(s.SpaceBetween),
									s.Align(s.Center),
									s.Gap(8),
									s.Cursor(s.CursorPointer),
								}
								if selected {
									rowAttrs = append(rowAttrs, s.Background(pal.SurfaceMuted))
								} else {
									rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)))
								}
								row := ui.ButtonBase().Key("pick-repo-" + repo.ID).Label(repo.Name).Style(rowAttrs...).OnClick(func() {
									tab.NewRepoIdx = idx
									tab.NewSessionMode = NewSessionMainRepo
									tab.NewBranchIdx = 0
									tab.clearWorktreeTarget()
									a.SimplePicker.Open = false
									a.markChat()
									a.markOverlays()
								})
								row.Children(func() {
									ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
										ui.Icon(icons.folder).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
										ui.Text(repo.Name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
										if repo.isMultiRepo() {
											components.Badge(pal.SurfaceMuted, pal.TextMuted, a.tf("sidebar.multiRepoBadge", map[string]any{"count": len(repo.SubRepos)}))
										} else if repo.NonGit {
											components.Badge(pal.SurfaceMuted, pal.TextMuted, a.t("sidebar.folderBadge"))
										}
									})
									if selected {
										ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Success))
									}
								})
							}
							components.MenuDivider(pal)
							quickSelected := tab.NewSessionMode == NewSessionQuick
							quickAttrs := []s.Attr{
								s.Width(s.Fill),
								s.Padding(7, 9),
								s.Radius(8),
								s.Justify(s.SpaceBetween),
								s.Align(s.Center),
								s.Gap(8),
								s.Cursor(s.CursorPointer),
							}
							if quickSelected {
								quickAttrs = append(quickAttrs, s.Background(pal.SurfaceMuted))
							} else {
								quickAttrs = append(quickAttrs, s.Hover(s.Background(pal.SurfaceHover)))
							}
							quickRow := ui.ButtonBase().Key("pick-repo-quick").Label(a.t("blank.modeQuickChat")).Style(quickAttrs...).OnClick(func() {
								tab.NewSessionMode = NewSessionQuick
								tab.clearWorktreeTarget()
								a.SimplePicker.Open = false
								a.markChat()
								a.markOverlays()
							})
							quickRow.Children(func() {
								ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
									ui.Icon(icons.chatIcon).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
									ui.Text(a.t("blank.modeQuickChat")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
								})
								if quickSelected {
									ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Success))
								}
							})
							addRow := ui.ButtonBase().Key("pick-repo-add").Label(a.t("blank.addRepoCTA")).Style(
								s.Width(s.Fill),
								s.Padding(7, 9),
								s.Radius(8),
								s.Justify(s.Start),
								s.Align(s.Center),
								s.Gap(7),
								s.Cursor(s.CursorPointer),
								s.Hover(s.Background(pal.SurfaceHover)),
							).OnClick(func() {
								a.SimplePicker.Open = false
								a.openCreateProjectModal()
							})
							addRow.Children(func() {
								ui.Icon(icons.folderPlus).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
								ui.Text(a.t("blank.addRepoCTA")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.SingleLine(true))
							})
							return
						}

						repo := a.Repos[tab.NewRepoIdx%len(a.Repos)]

						branches := a.repoBranches(repo)
						curIdx := tab.NewBranchIdx % len(branches)
						for i, br := range branches {
							idx := i
							branch := br
							selected := idx == curIdx
							rowAttrs := []s.Attr{
								s.Width(s.Fill),
								s.Padding(7, 9),
								s.Radius(8),
								s.Justify(s.SpaceBetween),
								s.Align(s.Center),
								s.Gap(8),
								s.Cursor(s.CursorPointer),
							}
							if selected {
								rowAttrs = append(rowAttrs, s.Background(pal.SurfaceMuted))
							} else {
								rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)))
							}
							row := ui.ButtonBase().Key("pick-br-" + branch).Label(branch).Style(rowAttrs...).OnClick(func() {
								tab.NewBranchIdx = idx
								a.rememberRepoBranch(repo, branch)
								a.SimplePicker.Open = false
								a.markChat()
								a.markOverlays()
							})
							row.Children(func() {
								ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
									ui.Icon(icons.branch).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
									ui.Text(branch).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(12), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
								})
								if selected {
									ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Success))
								}
							})
						}
					})
				})
			})
		})
	})
}

func (a *App) renderModePickerPopover(pal components.Palette, tab *ChatTab, winBounds ui.Rect) {
	var prov Provider
	var curMode agent.PermissionMode
	var boundThread *Thread
	if tab.ThreadID != "" {
		boundThread = a.threadByID(tab.ThreadID)
	}
	if boundThread != nil {
		trackRev(&boundThread.sessionRev)
		prov, _, _, curMode = tab.composerAgent(boundThread)
		curMode = a.providerRegistry().NormalizePermissionMode(agent.Provider(prov), curMode)
	} else {
		prov = a.syncBlankAgent(tab).Provider
		if prov == "" {
			return
		}
		curMode = a.providerRegistry().NormalizePermissionMode(agent.Provider(prov), tab.NewMode)
	}

	choices := a.providerRegistry().PermissionChoices(agent.Provider(prov))
	const cardW float32 = 356

	components.MenuBackdrop("simple-picker-backdrop", 80, func() {
		a.SimplePicker.Open = false
		a.markOverlays()
	})

	card, _, _ := anchoredPopoverCard(pal, "mode-picker-card", a.SimplePicker.Anchor, cardW, 220, 81, winBounds)
	card.Style(s.Padding(10), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(2, 4), s.Gap(7), s.Align(s.Center)).Children(func() {
			renderBrandIcon(providerIconWithRegistry(a.providerRegistry(), prov), 14, providerColor(prov, pal))
			ui.Text(a.tf("picker.selectModeFor", map[string]any{"agent": a.providerDisplayName(prov)})).
				Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
		})
		if boundThread != nil && tab.pendingSwitch == nil && boundThread.SessionMode != "" {
			label := string(boundThread.SessionMode)
			for _, choice := range choices {
				if choice.ID == boundThread.SessionMode {
					label = a.permissionLabel(choice)
					break
				}
			}
			ui.Text(a.tf("picker.currentSessionMode", map[string]any{"mode": label})).
				Style(s.Padding(0, 4), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
		}

		ui.ScrollView().Key("mode-picker-scroll").Style(s.MaxHeight(320), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				for _, ch := range choices {
					opt := ch
					selected := opt.ID == curMode
					lbl := a.permissionLabel(opt)
					desc := a.permissionDesc(opt)

					rowAttrs := []s.Attr{
						s.Width(s.Fill),
						s.Padding(8, 10),
						s.Radius(9),
						s.Justify(s.SpaceBetween),
						s.Align(s.Center),
						s.Gap(8),
						s.Cursor(s.CursorPointer),
					}
					if selected {
						rowAttrs = append(rowAttrs, s.Background(pal.SurfaceMuted))
					} else {
						rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)))
					}
					row := ui.ButtonBase().Key("perm-" + string(prov) + "-" + string(opt.ID)).Label(lbl).Style(rowAttrs...).OnClick(func() {
						if tab.pendingSwitch != nil {
							tab.pendingSwitch.mode = opt.ID
						} else if boundThread != nil {
							boundThread.Mode = opt.ID
						} else {
							tab.NewMode = opt.ID
						}
						if tab.pendingSwitch == nil {
							a.rememberModeSelection(prov, opt.ID, false)
						}
						a.SaveSettings()
						a.SimplePicker.Open = false
						a.markChat()
						a.markOverlays()
					})
					row.Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
								titleCol := pal.Text
								if opt.Danger {
									titleCol = pal.Danger
								}
								ui.Text(lbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(titleCol), s.SingleLine(true), s.NoShrink(true))
								ui.Text(opt.FlagHint).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							})
							ui.Text(desc).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
						})
						if selected {
							checkCol := pal.Success
							if opt.Danger {
								checkCol = pal.Danger
							}
							ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(checkCol))
						}
					})
				}
			})
		})
	})
}

func (a *App) openModelPicker(pane *ChatPane, tab *ChatTab, isBlank bool, curProv Provider, workDir string, anchor ui.Rect) {
	a.closeTabContextMenu()
	a.SimplePicker.Open = false
	a.ModelPicker = ModelPickerState{
		Open:       true,
		PaneID:     pane.ID,
		TabID:      tab.ID,
		IsBlankTab: isBlank,
		Provider:   curProv,
		Anchor:     anchor,
		SubmenuIdx: -1,
		workDir:    workDir,
	}
	a.refreshWorkspaceModelsAsync(curProv, workDir)
	a.markOverlays()
}

func (a *App) closeModelPicker() {
	a.ModelPicker.Open = false
	a.ModelPicker.ForSettings = false
	a.ModelPicker.SubmenuIdx = -1
	a.ModelPicker.UsageOpen = false
	a.markOverlays()
}

func (a *App) openSettingsModelPicker(prov Provider, anchor ui.Rect) {
	a.LangPicker.Open = false
	a.closeFontPicker()
	if _, installed := a.isCLIInstalled(prov); !installed {
		a.closeModelPicker()
		return
	}
	if a.ModelPicker.Open && a.ModelPicker.ForSettings && a.ModelPicker.Provider == prov {
		a.closeModelPicker()
		return
	}
	a.ModelPicker = ModelPickerState{
		Open:        true,
		ForSettings: true,
		Provider:    prov,
		Anchor:      anchor,
		SubmenuIdx:  -1,
	}
	a.refreshWorkspaceModelsAsync(prov, "")
	a.markOverlays()
}

// setDefaultModelForProvider updates a single agent's persisted default model
// and thinking effort without disturbing LastProvider, and syncs open blank
// tabs that were still tracking the previous default for that agent.
func (a *App) setDefaultModelForProvider(prov Provider, modelID, effort string) {
	if prov == "" {
		return
	}
	modelID = strings.TrimSpace(modelID)
	effort = strings.TrimSpace(effort)
	if modelID == "" {
		effort = ""
	}
	if a.DefaultModels == nil {
		a.DefaultModels = map[Provider]string{}
	}
	if a.DefaultEfforts == nil {
		a.DefaultEfforts = map[Provider]string{}
	}
	prevModel := a.DefaultModels[prov]
	prevEffort := a.DefaultEfforts[prov]
	if modelID == "" {
		delete(a.DefaultModels, prov)
		delete(a.DefaultEfforts, prov)
	} else {
		a.DefaultModels[prov] = modelID
		if effort == "" {
			delete(a.DefaultEfforts, prov)
		} else {
			a.DefaultEfforts[prov] = effort
		}
	}

	// Propagate to untouched blank tabs bound to this provider so returning
	// from Settings immediately reflects the newly configured default.
	for _, pane := range a.Panes {
		for _, tab := range pane.Tabs {
			if tab.ThreadID != "" {
				continue
			}
			tabProv := a.syncBlankAgent(tab).Provider
			if tabProv != prov {
				continue
			}
			if (tab.NewModelID == prevModel && tab.NewEffort == prevEffort) || (tab.NewModelID == "" && tab.NewEffort == "") {
				if tab.NewModelID != modelID {
					tab.NewServiceTier = ""
				}
				tab.NewModelID = modelID
				tab.NewEffort = effort
			}
		}
	}

	a.SaveSettings()
	a.markSettings()
	a.markChat()
}

// settingsDefaultModelDisplay formats the current default model label and brand
// icon for an agent's dropdown trigger in Settings -> Agents.
func (a *App) settingsDefaultModelDisplay(pal components.Palette, prov Provider) (string, *ui.SVG, s.Color) {
	modelID := a.defaultModelIDFor(prov)
	effort := a.defaultEffortFor(prov)
	baseLbl, effLbl := a.modelDisplayLabel(prov, modelID, effort)
	label := baseLbl
	if effLbl != "" {
		label = baseLbl + " · " + effLbl
	}
	iconKind := string(prov)
	if strings.TrimSpace(modelID) != "" {
		for _, ch := range a.modelsForProvider(prov) {
			if matched, _ := ch.MatchesModel(modelID, effort); matched && ch.IconKind != "" {
				iconKind = ch.IconKind
				break
			}
		}
	}
	ic, col := a.modelIconAndColor(iconKind, pal)
	return label, ic, col
}

func (a *App) applyPickedModel(prov Provider, modelID, effort string) {
	modelID = strings.TrimSpace(modelID)
	effort = strings.TrimSpace(effort)
	if a.DefaultModels == nil {
		a.DefaultModels = map[Provider]string{}
	}
	if a.DefaultEfforts == nil {
		a.DefaultEfforts = map[Provider]string{}
	}

	_, _, tab := a.findPaneAndTab(a.ModelPicker.PaneID, a.ModelPicker.TabID)
	if tab != nil {
		if a.ModelPicker.IsBlankTab || tab.ThreadID == "" {
			prevProv := tab.NewProvider
			if prov != prevProv || tab.NewModelID != modelID {
				tab.NewServiceTier = ""
			}
			tab.NewProvider = prov
			tab.NewModelID = modelID
			tab.NewEffort = effort
			// Prefer the target provider's remembered mode when switching vendors;
			// fall back to normalizing the current tab mode when none is saved yet.
			if prov != prevProv && a.DefaultModes[prov] != "" {
				tab.NewMode = a.defaultModeFor(prov)
			} else {
				tab.NewMode = a.providerRegistry().NormalizePermissionMode(agent.Provider(prov), tab.NewMode)
			}
			a.rememberModelSelection(prov, modelID, effort, false)
		} else if th := a.threadByID(tab.ThreadID); th != nil {
			if prov != th.Provider {
				a.stageSwitch(tab, th, prov, modelID, effort)
				return
			}
			tab.pendingSwitch = nil
			if prov == ProviderCodeBuddy && th.ModelID != modelID {
				th.ContextWindowID = ""
				th.ContextOptions = nil
				th.ContextWindow = 0
				th.ContextUsed = 0
			}
			th.setModelID(modelID)
			th.Effort = effort
			th.ModelLabel = a.composerModelLabel(prov, modelID, effort, false)
			a.rememberModelSelection(prov, modelID, effort, false)
		}
	}
	a.SaveSettings()
	a.closeModelPicker()
	a.markChat()
	a.markTabs()
}

// handoffWorktreeToAgent opens a fresh agent session bound to targetProv in a
// new tab sharing src's exact Git worktree and branch (Orca-style handoff).
func (a *App) handoffWorktreeToAgent(pane *ChatPane, src *Thread, targetProv Provider) *Thread {
	if src == nil {
		return nil
	}
	modelID := a.defaultModelIDFor(targetProv)
	effort := a.defaultEffortFor(targetProv)
	displayLabel := a.composerModelLabel(targetProv, modelID, effort, false)

	th := &Thread{
		ID:           a.nextID("th"),
		RepoID:       src.RepoID,
		Title:        src.displayTitle(),
		Branch:       src.Branch,
		BaseBranch:   src.BaseBranch,
		WorktreePath: src.WorktreePath,
		Workspace:    src.workspaceMode(),
		Provider:     targetProv,
		ModelID:      modelID,
		Effort:       effort,
		ModelLabel:   displayLabel,
		Mode:         a.providerRegistry().NormalizePermissionMode(agent.Provider(targetProv), agent.ModeAsk),
		Status:       StatusReady,
		LastActiveAt: time.Now(),
		IsDemo:       src.IsDemo,
		Files:        cloneHandoffFiles(src),
	}
	a.Threads = append([]*Thread{th}, a.Threads...)
	if pane == nil {
		pane = a.focusedPane()
	}
	a.openThreadInPane(pane, th.ID)
	if !th.IsDemo {
		a.saveThreads(th)
		if a.threadHasGitDiffs(th) {
			a.refreshThreadDiffsAsync(th, nil, false)
		}
	}
	a.closeModelPicker()
	a.Sync()
	return th
}

func (t *Thread) canFork() bool {
	if t == nil {
		return false
	}
	// Only offer a fork when the integration can create an independent child session.
	switch t.Provider {
	case ProviderCursor, ProviderCopilot, ProviderQwen, ProviderKiro, ProviderCline:
		return false
	}
	return true
}

// forkThreadToNewTab creates a new sibling conversation tab in the same worktree
// with src's SessionID and ForkPending=true so the next turn forks the session
// (via Claude --fork-session, Codex thread/fork, or ACP session/fork).
func (a *App) forkThreadToNewTab(pane *ChatPane, src *Thread) *Thread {
	if !src.canFork() {
		return nil
	}
	var clonedMsgs []*Message
	for _, m := range src.Messages {
		if m == nil {
			continue
		}
		cp := &Message{
			ID:           a.nextID("msg-fk"),
			HandoffFrom:  m.HandoffFrom,
			HandoffTo:    m.HandoffTo,
			autoHandoff:  m.autoHandoff,
			outcome:      m.outcome,
			IsUser:       m.IsUser,
			Text:         m.Text,
			WorkDuration: m.WorkDuration,
		}
		if m.Usage != nil {
			u := *m.Usage
			cp.Usage = &u
		}
		if len(m.PlanSteps) > 0 {
			cp.PlanSteps = append([]PlanStep(nil), m.PlanSteps...)
		}
		clonedMsgs = append(clonedMsgs, cp)
	}
	title := strings.TrimSpace(src.displayTitle())
	if title == "" {
		title = src.shortBranch()
	}
	if title == "" {
		title = a.t("tab.newChat")
	}
	th := &Thread{
		ID:                a.nextID("th"),
		RepoID:            src.RepoID,
		Title:             truncateRunes(title+" · "+a.t("menu.forkShort"), 48),
		Branch:            src.Branch,
		BaseBranch:        src.BaseBranch,
		WorktreePath:      src.WorktreePath,
		Workspace:         src.workspaceMode(),
		Provider:          src.Provider,
		ModelID:           src.ModelID,
		Effort:            src.Effort,
		ServiceTier:       src.ServiceTier,
		ModelLabel:        src.ModelLabel,
		SessionID:         src.SessionID,
		ForkPending:       src.SessionID != "",
		Mode:              src.Mode,
		AvailableCommands: append([]agent.SlashCommand(nil), src.AvailableCommands...),
		ContextUsed:       src.ContextUsed,
		ContextWindow:     src.ContextWindow,
		ContextWindowID:   src.ContextWindowID,
		Status:            StatusReady,
		LastActiveAt:      time.Now(),
		IsDemo:            src.IsDemo,
		Files:             src.Files,
		Messages:          clonedMsgs,
	}
	a.Threads = append([]*Thread{th}, a.Threads...)
	if pane == nil {
		pane = a.focusedPane()
	}
	a.openThreadInPane(pane, th.ID)
	if !th.IsDemo {
		a.saveThreads(th)
		if a.threadHasGitDiffs(th) {
			a.refreshThreadDiffsAsync(th, nil, false)
		}
	}
	a.pendingToast = a.tf("toast.forked", map[string]any{"title": th.Title})
	a.Sync()
	return th
}

func (a *App) filterUniversalModels(models []agent.ModelChoice) []agent.ModelChoice {
	query := strings.ToLower(strings.TrimSpace(a.ModelPicker.ensureCustomSig().Get()))
	if query == "" {
		return models
	}
	return slices.DeleteFunc(slices.Clone(models), func(m agent.ModelChoice) bool { return !strings.Contains(strings.ToLower(m.Label), query) })
}

func (a *App) renderCustomModelRow(pal components.Palette, keyPrefix string, onApply func(modelID string)) {
	customSig := a.ModelPicker.ensureCustomSig()
	ui.Watch(customSig.Get, func(v, _ string) {
		a.ModelPicker.CustomDraft = v
	})
	submit := func() {
		id := strings.TrimSpace(customSig.Peek())
		if id == "" {
			return
		}
		if a.ModelPicker.Provider == "universal" {
			// Resolve an exact typed ID in the picker, so a match on a
			// secondary service keeps its endpoint when submitted with Enter.
			picked := ""
			for _, choice := range a.modelsForWorkspace("universal", a.ModelPicker.workDir) {
				if universalModelName(choice.ID) == id {
					if picked != "" && picked != choice.ID {
						a.toast(a.t("universal.ambiguous"))
						return
					}
					picked = choice.ID
				}
			}
			if picked != "" {
				id = picked
			}
		}
		a.ModelPicker.CustomDraft = ""
		customSig.Set("")
		onApply(id)
	}
	ui.Row().Key(keyPrefix+"custom-row").Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Padding(0, 2, 2, 2)).Children(func() {
		ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
			placeholder := a.t("model.customPlaceholder")
			if a.ModelPicker.Provider == "universal" {
				placeholder = a.t("universal.search")
			}
			components.TextField(pal, keyPrefix+"custom-input", customSig, placeholder).
				OnSubmit(submit)
		})
		components.SecondaryButton(pal, a.t("model.customApply"), nil).
			Key(keyPrefix + "custom-apply").
			OnClick(submit)
	})
	components.MenuDivider(pal)
}

func (a *App) renderModelPickerPopover(pal components.Palette) {
	ui.Show(func() bool { return a.sig.modelPickerOpen.Get() }, func() {
		// Rebuilding the card replays its entrance. Track changes to the available
		// agents here, but refresh the selected provider and its catalog inside it.
		available := ui.NewMemoFunc(func() []modelOption {
			a.sig.overlayRev.Get()
			return a.selectableAgents()
		}, slices.Equal[[]modelOption])
		ui.Dynamic(func() {
			if !a.ModelPicker.Open {
				return
			}
			winBounds := a.currentWinBounds()
			if a.ModelPicker.ForSettings {
				a.sig.overlayRev.Get()
				a.renderSettingsModelPickerPopoverContent(pal, winBounds)
				return
			}

			pane, _, tab := a.findPaneAndTab(a.ModelPicker.PaneID, a.ModelPicker.TabID)
			if tab == nil {
				return
			}

			isBlank := a.ModelPicker.IsBlankTab || tab.ThreadID == ""
			var boundThread *Thread
			var activeProv Provider
			var activeModelID, activeEffort string
			if isBlank {
				activeProv = a.syncBlankAgent(tab).Provider
				activeModelID = tab.NewModelID
				if activeModelID == "" {
					activeModelID = a.defaultModelIDFor(activeProv)
				}
				activeEffort = tab.NewEffort
				if activeEffort == "" {
					activeEffort = a.defaultEffortFor(activeProv)
				}
			} else {
				boundThread = a.threadByID(tab.ThreadID)
				if boundThread == nil {
					return
				}
				activeProv, activeModelID, activeEffort, _ = tab.composerAgent(boundThread)
			}

			agents := available.Get()
			cardW := float32(318)
			var alternatives []modelOption
			if boundThread != nil {
				for _, option := range agents {
					if option.Provider != boundThread.Provider {
						alternatives = append(alternatives, option)
					}
				}
			}
			// A chat's current agent may no longer be installed, making even a
			// single available agent a valid switch target.
			showAgents := len(agents) > 1 || len(alternatives) > 0
			if showAgents {
				cardW = 486
			}

			components.MenuBackdrop("model-picker-backdrop", 80, func() {
				a.closeModelPicker()
			})

			card, px, py := anchoredPopoverCard(pal, "model-picker-card", a.ModelPicker.Anchor, cardW, 240, 81, winBounds)
			card.Label(a.t("model.pickerTitle")).Style(s.Padding(10), s.Gap(8))
			agentScroll := ui.NewScrollState()
			currentModels := func() (Provider, bool, []agent.ModelChoice) {
				a.sig.overlayRev.Get()
				prov := activeProv
				if a.canSelectAgent(a.ModelPicker.Provider) {
					prov = a.ModelPicker.Provider
				}
				if _, installed := a.isCLIInstalled(prov); !installed {
					return prov, false, nil
				}
				models := a.modelsForWorkspace(prov, a.ModelPicker.workDir)
				if prov == "universal" {
					models = a.filterUniversalModels(models)
				}
				return prov, true, models
			}
			renderContent := func() {
				viewingProv, installed, choices := currentModels()
				if len(alternatives) > 0 && a.ModelPicker.handoffSearch != nil {
					a.renderHandoffPicker(pal, pane, boundThread, alternatives)
					return
				}
				if a.ModelPicker.SubmenuIdx >= len(choices) {
					a.ModelPicker.SubmenuIdx = -1
				}
				if viewingProv == "" {
					a.renderAgentUnavailable(pal, "")
					return
				}
				renderModels := func() {
					ui.Row().Style(s.Width(s.Fill), s.Padding(2, 4), s.Gap(7), s.Align(s.Center)).Children(func() {
						a.renderProviderIcon(viewingProv, 14, pal)
						if viewingProv == "universal" {
							ui.Text(a.t("universal.name")).Style(s.Grow(1), s.FontSize(12), s.TextColor(pal.Text), s.SingleLine(true))
							components.GhostButton(pal, a.t("plugins.configure"), icons.settings, pal.TextSecondary, false).Key("universal-settings-" + tab.ID).OnClick(func() {
								a.OpenSettings()
								a.selectPluginSettingsEntry(pluginConfigSettingsKey("mycode-agent-universal"))
							})
							return
						}
						ui.Text(a.tf("model.selectModelFor", map[string]any{"agent": a.providerDisplayName(viewingProv)})).
							Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					})

					if !installed {
						a.renderAgentUnavailable(pal, viewingProv)
					}
					if installed {
						a.renderCustomModelRow(pal, "mdl-", func(customID string) {
							a.applyPickedModel(viewingProv, customID, "")
						})
					}
					listHeight := s.MaxHeight(210)
					if showAgents {
						listHeight = s.Grow(1)
					}
					a.renderModelChoiceList(pal, "mdl-", viewingProv, choices, activeProv, activeModelID, activeEffort, py, listHeight, func(modelID, effort string) {
						a.applyPickedModel(viewingProv, modelID, effort)
					})
					if installed && viewingProv == activeProv {
						model := speedModel(choices, activeModelID)
						tiers, current := model.ServiceTiers, model.ConfiguredTier
						selected := tab.composerTier(boundThread)
						if viewingProv == ProviderHermes && boundThread != nil && tab.pendingSwitch == nil {
							tiers, current = boundThread.ServiceTiers, boundThread.CurrentTier
						}
						a.renderSpeedChoices(pal, "speed-"+pane.ID+"-"+tab.ID, tiers, current, *selected, func(value string) {
							*selected = value
							if boundThread != nil && tab.pendingSwitch == nil {
								a.SaveSettings()
							}
							a.closeModelPicker()
							a.markChat()
						})
					}
					if installed && boundThread != nil && viewingProv == ProviderCodeBuddy && boundThread.Provider == ProviderCodeBuddy {
						a.renderContextWindowChoices(pal, boundThread)
					}
					if installed && a.hasModelPickerQuotaUsage(viewingProv) {
						a.renderModelPickerUsageTrigger(pal, "mdl-usage-"+string(viewingProv), viewingProv, py)
					}
				}
				if !showAgents {
					renderModels()
					return
				}
				title := a.t("newWorktree.agentLabel")
				if boundThread != nil {
					title = a.t("handoff.switch")
				}
				// The card is anchored at the bottom. Keep the agent buttons under the
				// pointer even when the new catalog has only one row.
				ui.Row().Style(s.Width(s.Fill), s.Height(298), s.Gap(10), s.Align(s.Stretch)).Children(func() {
					ui.Column().Style(s.Width(150), s.Gap(6), s.Padding(2, 6, 2, 0), s.BorderWidth(0, 1, 0, 0), s.BorderColor(pal.BorderSubtle)).Children(func() {
						ui.Text(title).Style(s.Padding(0, 5), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
						ui.ScrollView().Key("switch-agents-"+tab.ID).TrackScroll(agentScroll).Style(s.Width(s.Fill), s.MaxHeight(246)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
								for _, o := range agents {
									a.brandGhostButton(pal, o.Name+" ›", o.Provider, o.Provider == viewingProv).Key("switch-"+tab.ID+"-"+string(o.Provider)).Style(s.Width(s.Fill), s.Justify(s.Start)).OnClick(func() {
										a.ModelPicker.CustomDraft = ""
										a.ModelPicker.ensureCustomSig().Set("")
										a.ModelPicker.Provider = o.Provider
										a.ModelPicker.SubmenuIdx = -1
										a.ModelPicker.UsageOpen = false
										a.refreshWorkspaceModelsAsync(o.Provider, a.ModelPicker.workDir)
										a.markOverlays()
									})
								}
							})
						})
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(8)).Children(renderModels)
				})
				if len(alternatives) > 0 {
					components.MenuDivider(pal)
					components.MenuItem(pal, "new-agent-chat-"+tab.ID, icons.plus, a.t("model.newAgentChat"), "›", nil).OnClick(func() {
						a.ModelPicker.SubmenuIdx = -1
						a.ModelPicker.UsageOpen = false
						a.ModelPicker.handoffSearch = ui.NewSignal("")
						a.markOverlays()
					})
				}
			}
			card.Children(func() { ui.Dynamic(renderContent) })

			// Floating Thinking-effort or Quota Usage cascading side card (isolated
			// reactive region so hovering rows never remounts primary buttons mid-click).
			ui.Dynamic(func() {
				_ = a.ModelPicker.ensureSubmenuRev().Get()
				viewingProv, installed, choices := currentModels()
				if a.ModelPicker.UsageOpen && installed && a.hasModelPickerQuotaUsage(viewingProv) {
					_ = a.sig.settingsRev.Get()
					a.renderModelUsageSubmenu(pal, "usage-", viewingProv, px, py, cardW, 82, winBounds)
					return
				}
				a.renderThinkingEffortSubmenu(pal, "eff-", viewingProv, choices, activeProv, activeModelID, activeEffort, px, py, cardW, 82, winBounds, func(modelID, effort string) {
					a.applyPickedModel(viewingProv, modelID, effort)
				})
			})
		})
	})
}

func (a *App) renderHandoffPicker(pal components.Palette, pane *ChatPane, thread *Thread, agents []modelOption) {
	key := "handoff-" + a.ModelPicker.TabID + "-"
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
		components.IconButton(pal, a.t("settings.back"), icons.arrowLeft, false).Key(key + "back").OnClick(func() {
			a.ModelPicker.handoffSearch = nil
			a.markOverlays()
		})
		ui.Text(a.t("model.handoffTitle")).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
	})
	search := a.ModelPicker.handoffSearch
	components.SearchInput(pal, search, a.t("model.searchAgents"), icons.search).Key(key + "search").AutoFocus()

	// Reserve the unfiltered grid height so typing can't move the bottom-anchored search field.
	const rowHeight, gap = 30, 4
	rows := min(7, (len(agents)+1)/2)
	ui.ScrollView().Key(key+"list").Style(s.Width(s.Fill), s.Height(float32(rows*(rowHeight+gap)-gap))).Children(func() {
		ui.Dynamic(func() {
			query := strings.ToLower(strings.TrimSpace(search.Get()))
			ui.Box().Style(s.Width(s.Fill), s.Columns(s.Repeat(2, s.Fr(1))), s.Gap(gap)).Children(func() {
				found := false
				for _, option := range agents {
					if !strings.Contains(strings.ToLower(option.Name), query) {
						continue
					}
					found = true
					a.brandGhostButton(pal, option.Name, option.Provider, false).
						Key(key+string(option.Provider)).
						Style(s.Width(s.Fill), s.Height(rowHeight), s.Justify(s.Start), s.Gap(8), s.TextColor(pal.Text)).
						OnClick(func() { a.handoffWorktreeToAgent(pane, thread, option.Provider) })
				}
				if !found {
					ui.Text(a.t("model.noAgentsFound")).Style(s.ColumnSpan(2), s.Padding(8), s.FontSize(12), s.TextColor(pal.TextMuted))
				}
			})
		})
	})
}

// renderSettingsModelPickerPopoverContent renders the floating default-model selector
// anchored to an agent's Default model dropdown inside Settings -> Agents.
func (a *App) renderSettingsModelPickerPopoverContent(pal components.Palette, winBounds ui.Rect) {
	prov := a.ModelPicker.Provider
	if _, installed := a.isCLIInstalled(prov); !installed {
		return
	}
	choices := a.modelsForProvider(prov)
	if prov == "universal" {
		choices = a.filterUniversalModels(choices)
	}
	if a.ModelPicker.SubmenuIdx >= len(choices) {
		a.ModelPicker.SubmenuIdx = -1
	}

	activeModelID := a.defaultModelIDFor(prov)
	activeEffort := a.defaultEffortFor(prov)

	const cardW float32 = 304
	const pad float32 = 12
	const gap float32 = 6
	anchor := a.ModelPicker.Anchor
	rawX := anchor.X
	if anchor.W > 0 {
		rawX = anchor.X + anchor.W - cardW
	}

	ui.Overlay(func() {
		components.MenuBackdrop("settings-model-picker-backdrop", 115, func() {
			a.closeModelPicker()
		})

		listH := min(float32(230), float32(len(choices)*35+max(0, len(choices)-1)*2))
		estH := float32(54) + listH
		rawY := anchor.Y + anchor.H + gap
		if winBounds.H > 0 && rawY+estH+pad > winBounds.H && anchor.Y >= estH+gap+pad {
			rawY = anchor.Y - gap - estH
		}
		px, py := components.ClampPosition(rawX, rawY, cardW, estH, pad, winBounds)
		card := components.MenuCard(pal, "settings-model-picker-card", px, py, cardW, 116)

		onSelect := func(modelID, effort string) {
			a.setDefaultModelForProvider(prov, modelID, effort)
			a.closeModelPicker()
		}

		card.Style(s.Padding(10), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(2, 4), s.Gap(7), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
					a.renderProviderIcon(prov, 14, pal)
					ui.Text(a.tf("model.selectModelFor", map[string]any{"agent": a.providerDisplayName(prov)})).
						Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				})
				if prov != "" {
					refBtn := ui.ButtonBase().Key("set-refresh-models-"+string(prov)).
						Label(a.t("newWorktree.refreshModels")).
						Style(
							s.Width(22),
							s.Height(22),
							s.Radius(6),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Cursor(s.CursorPointer),
							s.Hover(s.Background(pal.SurfaceHover)),
						).
						OnClick(func() {
							if prov == "universal" {
								a.refreshUniversalCompatibility()
							} else {
								a.refreshModelsAsync(prov, "")
							}
						})
					refBtn.Children(func() {
						ui.Icon(icons.refresh).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					})
				}
			})

			a.renderModelChoiceList(pal, "set-mdl-", prov, choices, prov, activeModelID, activeEffort, py, s.MaxHeight(230), onSelect)
			a.renderCustomModelRow(pal, "set-mdl-", func(customID string) {
				onSelect(customID, "")
			})
		})

		ui.Dynamic(func() {
			_ = a.ModelPicker.ensureSubmenuRev().Get()
			a.renderThinkingEffortSubmenu(pal, "set-eff-", prov, choices, prov, activeModelID, activeEffort, px, py, cardW, 117, winBounds, onSelect)
		})
	})
}

func (a *App) renderModelChoiceList(
	pal components.Palette,
	keyPrefix string,
	viewingProv Provider,
	choices []agent.ModelChoice,
	activeProv Provider,
	activeModelID, activeEffort string,
	fallbackY float32,
	listHeight s.Attr,
	onSelect func(modelID, effort string),
) {
	ui.ScrollView().Key(keyPrefix+"scroll").Style(listHeight, s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			lastGroup := ""
			for i, ch := range choices {
				if viewingProv == "universal" && len(choices) > 4 {
					group := universalGroup(ch.ID, ch.Label, a.t("universal.favorites"))
					if group != lastGroup {
						ui.Text(group).Key(keyPrefix+"group-"+ch.ID).Style(s.Padding(5, 10, 2, 10), s.TextColor(pal.TextMuted), s.FontSize(11), s.SingleLine(true))
						lastGroup = group
					}
				}
				idx := i
				choice := ch
				matched, matchedEffort := choice.MatchesModel(activeModelID, activeEffort)
				selected := viewingProv == activeProv && matched
				hasEfforts := len(choice.Efforts) > 0
				subOpen := a.ModelPicker.SubmenuIdx == idx

				label := choice.Label
				if viewingProv == "universal" {
					label = strings.TrimPrefix(label, "★ ")
					if len(choices) > 4 && lastGroup != a.t("universal.favorites") {
						if _, name, ok := strings.Cut(label, " · "); ok && strings.HasPrefix(name, universalModelName(ch.ID)) {
							label = name
						}
					}
				}
				if choice.ID == "" {
					label = a.t("model.default")
				}
				ic, icColor := a.modelIconAndColor(choice.IconKind, pal)
				multiplier := ""
				rowLabel := label
				if choice.TokenMultiplier > 0 {
					multiplier = strconv.FormatFloat(choice.TokenMultiplier, 'f', -1, 64) + "×"
					rowLabel += " " + multiplier
				}

				// Inline muted effort hint beside the model name (e.g. "Gemini 4 Neon  High").
				inlineEffort := ""
				if hasEfforts {
					lvl := choice.DefaultEffort
					if selected && matchedEffort != "" {
						lvl = matchedEffort
					}
					if lvl != "" {
						inlineEffort = a.localizedEffortLabel(viewingProv, lvl, lvl)
					}
				}

				rowAttrs := []s.Attr{
					s.Width(s.Fill),
					s.Padding(8, 10),
					s.Radius(9),
					s.Justify(s.SpaceBetween),
					s.Align(s.Center),
					s.Gap(8),
					s.Cursor(s.CursorPointer),
				}
				if subOpen || selected {
					rowAttrs = append(rowAttrs, s.Background(pal.SurfaceMuted))
				} else {
					rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)))
				}
				var row ui.Element
				row = ui.ButtonBase().Key(keyPrefix + string(viewingProv) + "-" + choice.ID).
					Label(rowLabel).
					Style(rowAttrs...).
					OnHover(func(in bool) {
						if !in {
							return
						}
						if hasEfforts {
							if a.ModelPicker.SubmenuIdx != idx || a.ModelPicker.UsageOpen {
								a.ModelPicker.SubmenuIdx = idx
								a.ModelPicker.UsageOpen = false
								if rb := row.Bounds(); rb.H > 0 {
									a.ModelPicker.SubmenuTopY = rb.Y
								} else {
									a.ModelPicker.SubmenuTopY = fallbackY + 44
								}
								// Bump only the isolated submenu signal so hovering a row never
								// remounts the row button between mouse-move and mouse-down.
								a.ModelPicker.bumpSubmenu()
							}
						} else if a.ModelPicker.SubmenuIdx != -1 || a.ModelPicker.UsageOpen {
							a.ModelPicker.SubmenuIdx = -1
							a.ModelPicker.UsageOpen = false
							a.ModelPicker.bumpSubmenu()
						}
					}).
					OnClick(func() {
						if hasEfforts && (choice.DefaultEffort != "" || viewingProv == "universal") {
							a.ModelPicker.SubmenuIdx = idx
							a.ModelPicker.UsageOpen = false
							if rb := row.Bounds(); rb.H > 0 {
								a.ModelPicker.SubmenuTopY = rb.Y
							} else {
								a.ModelPicker.SubmenuTopY = fallbackY + 44
							}
							a.ModelPicker.bumpSubmenu()
						} else {
							onSelect(choice.ID, "")
						}
					})
				row.Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
						renderBrandIcon(ic, 14, icColor)
						ui.Text(label).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
						if inlineEffort != "" {
							ui.Text(inlineEffort).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.SingleLine(true), s.NoShrink(true))
						}
					})
					if multiplier != "" {
						ui.Text(multiplier).Style(s.FontSize(12), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted), s.SingleLine(true), s.NoShrink(true))
					}
					if viewingProv == "universal" && choice.ID != "" {
						symbol := "☆"
						if strings.HasPrefix(choice.Label, "★ ") {
							symbol = "★"
						}
						components.GhostButton(pal, symbol, nil, pal.TextSecondary, false).Key(keyPrefix + "favorite-" + choice.ID).OnClick(func() { a.favoriteUniversalModel(choice.ID) })
					}
					if hasEfforts {
						ui.Icon(icons.chevronR).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					} else if selected {
						ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Success))
					} else if multiplier != "" {
						// Reserve the checkmark slot so multipliers stay aligned as selection changes.
						ui.Box().Style(s.Width(12), s.NoShrink(true))
					}
				})
			}
		})
	})
}

func (a *App) renderThinkingEffortSubmenu(
	pal components.Palette,
	keyPrefix string,
	viewingProv Provider,
	choices []agent.ModelChoice,
	activeProv Provider,
	activeModelID, activeEffort string,
	px, py, cardW float32,
	zIndex int,
	winBounds ui.Rect,
	onSelect func(modelID, effort string),
) {
	if a.ModelPicker.SubmenuIdx < 0 || a.ModelPicker.SubmenuIdx >= len(choices) {
		return
	}
	ch := choices[a.ModelPicker.SubmenuIdx]
	if len(ch.Efforts) == 0 {
		return
	}
	const subW float32 = 178
	subH := float32(46 + len(ch.Efforts)*34)
	subX := px + cardW + 6
	if winBounds.W > 0 && subX+subW+10 > winBounds.W {
		subX = max(10, px-subW-6)
	}
	subY := a.ModelPicker.SubmenuTopY - 8
	if subY < 10 {
		subY = py
	}
	subX, subY = components.ClampPosition(subX, subY, subW, subH, 10, winBounds)

	matched, matchedEffort := ch.MatchesModel(activeModelID, activeEffort)
	isActiveGroup := viewingProv == activeProv && matched

	components.MenuCard(pal, keyPrefix+"card", subX, subY, subW, zIndex).Style(s.Padding(8), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8, 6, 8), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text(a.t("model.thinkingEffort")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
			ui.Icon(icons.info).Style(s.FontSize(13), s.TextColor(pal.TextMuted))
		})

		for _, eff := range ch.Efforts {
			opt := eff
			optLabel := a.localizedEffortLabel(viewingProv, opt.Level, opt.Label)
			checked := isActiveGroup && strings.EqualFold(matchedEffort, opt.Level)

			row := ui.ButtonBase().Key(keyPrefix+ch.ID+"-"+opt.Level).
				Label(optLabel).
				Style(
					s.Width(s.Fill),
					s.Padding(7, 8),
					s.Radius(8),
					s.Justify(s.SpaceBetween),
					s.Align(s.Center),
					s.Gap(8),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover)),
				).
				OnClick(func() {
					targetID := ch.ID
					if opt.ModelID != "" {
						targetID = opt.ModelID
					}
					onSelect(targetID, opt.Level)
				})
			row.Children(func() {
				weight := components.WeightRegular
				if checked {
					weight = components.WeightMedium
				}
				ui.Text(optLabel).Style(s.FontSize(13), s.FontWeight(weight), s.TextColor(pal.Text), s.SingleLine(true))
				if checked {
					ui.Icon(icons.check).Style(s.FontSize(13), s.TextColor(pal.Text))
				}
			})
		}
	})
}

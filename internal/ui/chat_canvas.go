package mycodeui

import (
	"fmt"
	"slices"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func (a *App) renderNewThreadCanvas(pal components.Palette, pane *ChatPane, tab *ChatTab) {
	c := ui.Current()
	if tab == nil {
		return
	}
	promptSig := tab.ensureNewPromptSig()
	ui.Watch(promptSig.Get, func(v, _ string) {
		tab.NewPrompt = v
	})
	dragOverSig := ui.NewSignal(false)

	resolveMode := func() (hasRepos bool, effectiveMode NewSessionMode, repo Repo, base string) {
		hasRepos = len(a.Repos) > 0
		effectiveMode = tab.NewSessionMode
		if !hasRepos {
			effectiveMode = NewSessionQuick
		} else {
			repo = a.Repos[tab.NewRepoIdx%len(a.Repos)]
			if repo.NonGit {
				if effectiveMode != NewSessionQuick {
					effectiveMode = NewSessionMainRepo
				}
			} else {
				if tab.TargetWorktreePath != "" && effectiveMode == NewSessionWorktree {
					// Honor legacy callers that only populated TargetWorktreePath.
					effectiveMode = NewSessionExistingWorktree
					tab.NewSessionMode = NewSessionExistingWorktree
				}
				bases := a.repoBranches(repo)
				base = bases[tab.NewBranchIdx%len(bases)]
				if effectiveMode == NewSessionExistingWorktree {
					a.syncExistingWorktreeTarget(tab, repo)
				}
			}
		}
		return hasRepos, effectiveMode, repo, base
	}

	ui.Column().Key("blank-"+tab.ID).Style(style.Grow(1), style.Width(style.Fill)).Children(func() {
		ui.ScrollView().Style(style.Grow(1), style.Width(style.Fill), style.Padding(32, 24)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
				ui.Dynamic(func() {
					_ = a.sig.sidebarRev.Get()
					_ = a.sig.chatRev.Get()
					_ = a.sig.locale.Get()
					hasRepos, effectiveMode, repo, _ := resolveMode()

					if !hasRepos {
						ui.Column().Key("blank-empty-"+tab.ID).Style(style.MaxWidth(420), style.Gap(16), style.Padding(44, 0, 12, 0), style.Align(style.Center)).Children(func() {
							ui.Box().
								Style(style.Width(48), style.Height(48), style.Radius(14), style.Background(pal.SurfaceMuted), style.BorderWidth(1), style.BorderColor(pal.BorderSubtle), style.Align(style.Center), style.Justify(style.Center)).
								Children(func() {
									ui.Icon(icons.folder).Style(style.FontSize(20), style.TextColor(pal.IconMuted))
								})
							ui.Column().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
								ui.Text(a.t("blank.noRepoTitle")).Style(style.FontSize(16), style.FontWeight(components.WeightSemibold), style.LetterSpacing(components.TrackingHeading), style.TextColor(pal.Text))
								ui.Text(a.t("blank.noRepoSubtitle")).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.TextAlign(style.Center))
							})
							components.SecondaryButton(pal, a.t("blank.addRepoCTA"), icons.plus).
								Key("blank-add-repo-" + tab.ID).
								OnClick(func() {
									a.openCreateProjectModal()
								})
						})
						return
					}

					heroIcon := icons.chatIcon
					titleText := a.t("blank.title")
					subtitleText := a.t("blank.subtitle")
					switch effectiveMode {
					case NewSessionExistingWorktree:
						heroIcon = icons.branch
						titleText = a.t("blank.titleExistingWorktree")
						subtitleText = a.t("blank.subtitleExistingWorktree")
					case NewSessionMainRepo:
						heroIcon = icons.folder
						if repo.isMultiRepo() {
							titleText = a.t("blank.titleMultiRepo")
							subtitleText = a.tf("blank.subtitleMultiRepo", map[string]any{"count": len(repo.SubRepos)})
						} else if repo.NonGit {
							titleText = a.t("blank.titleFolder")
							subtitleText = a.t("blank.subtitleFolder")
						} else {
							titleText = a.t("blank.titleMainRepo")
							subtitleText = a.t("blank.subtitleMainRepo")
						}
					case NewSessionQuick:
						heroIcon = icons.chatIcon
						titleText = a.t("blank.titleQuickChat")
						subtitleText = a.t("blank.subtitleQuickChat")
					}

					ui.Column().Style(style.Width(style.Fill), style.MaxWidth(580), style.Gap(18), style.Padding(28, 0, 12, 0), style.Align(style.Center)).Children(func() {
						ui.Box().
							Style(style.Width(42), style.Height(42), style.Radius(12), style.Background(pal.SurfaceMuted), style.BorderWidth(1), style.BorderColor(pal.BorderSubtle), style.Align(style.Center), style.Justify(style.Center)).
							Children(func() {
								ui.Icon(heroIcon).Style(style.FontSize(18), style.TextColor(pal.IconMuted))
							})

						ui.Column().Style(style.Align(style.Center), style.Gap(5)).Children(func() {
							ui.Text(titleText).Style(style.FontSize(16), style.FontWeight(components.WeightSemibold), style.LetterSpacing(components.TrackingHeading), style.TextColor(pal.Text))
							ui.Text(subtitleText).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.TextAlign(style.Center))
						})

						if repo.NonGit {
							segIdx := 0
							if effectiveMode == NewSessionQuick {
								segIdx = 1
							}
							modeSig := ui.NewSignal(segIdx)
							ui.Watch(modeSig.Get, func(idx, _ int) {
								nextMode := NewSessionMainRepo
								if idx == 1 {
									nextMode = NewSessionQuick
								}
								if nextMode == tab.NewSessionMode {
									return
								}
								a.focusPane(pane)
								a.SimplePicker.Open = false
								tab.NewSessionMode = nextMode
								tab.clearWorktreeTarget()
								a.markChat()
								a.markOverlays()
							})
							ui.ScrollView().Key("blank-mode-folder-"+tab.ID).Scrollbars(false).
								Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.MaxWidth(style.Percent(100))).
								Children(func() {
									components.Segmented(pal, modeSig, false,
										a.t("blank.modeFolder"),
										a.t("blank.modeQuickChat"),
									)
								})
						} else {
							modeSig := ui.NewSignal(int(effectiveMode))
							ui.Watch(modeSig.Get, func(modeIdx, _ int) {
								nextMode := NewSessionMode(modeIdx)
								if nextMode == tab.NewSessionMode {
									return
								}
								a.focusPane(pane)
								a.SimplePicker.Open = false
								tab.NewSessionMode = nextMode
								if nextMode == NewSessionExistingWorktree {
									a.syncExistingWorktreeTarget(tab, repo)
								} else {
									tab.clearWorktreeTarget()
								}
								a.markChat()
								a.markOverlays()
							})
							ui.ScrollView().Key("blank-mode-"+tab.ID).Scrollbars(false).
								Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.MaxWidth(style.Percent(100))).
								Children(func() {
									components.Segmented(pal, modeSig, false,
										a.t("blank.modeNewWorktree"),
										a.t("blank.modeExistingWorktree"),
										a.t("blank.modeMainRepo"),
										a.t("blank.modeQuickChat"),
									)
								})
						}

						suggestions := []string{
							a.t("blank.suggestion1"),
							a.t("blank.suggestion2"),
							a.t("blank.suggestion3"),
							a.t("blank.suggestion4"),
						}
						ui.Column().Style(style.Width(style.Fill), style.Gap(8), style.Padding(4, 0, 0, 0)).Children(func() {
							for i := 0; i < len(suggestions); i += 2 {
								ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
									for j := i; j < i+2 && j < len(suggestions); j++ {
										sug := suggestions[j]
										btn := ui.ButtonBase().Key(fmt.Sprintf("%s-sug-%d", tab.ID, j)).
											Style(
												style.Grow(1),
												style.Padding(9, 13),
												style.Radius(12),
												style.Background(pal.Surface),
												style.BorderWidth(1),
												style.BorderColor(pal.Border),
												style.Justify(style.Start),
												style.Cursor(style.CursorPointer),
												style.Hover(style.Background(pal.SurfaceMuted), style.BorderColor(pal.BorderStrong)),
												components.HoverTransition,
												components.PressScale(0.985),
											).
											Label(sug)
										btn.Children(func() {
											ui.Text(sug).Style(style.FontSize(12), style.TextColor(pal.TextSecondary), style.SingleLine(true))
										})
										btn.OnClick(func() {
											a.focusPane(pane)
											tab.NewPrompt = sug
											promptSig.Set(sug)
										})
									}
								})
							}
						})
					})
				})
			})
		})

		ui.Column().Style(style.Width(style.Fill), style.Padding(8, 22, 16, 22), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			surface := components.ComposerSurface(pal).
				Style(
					style.MaxWidth(740),
					style.Dynamic(func() style.Attr {
						if dragOverSig.Get() {
							return style.Of(style.BorderWidth(1.5), style.BorderColor(pal.PrimaryBg))
						}
						return style.Attr{}
					}),
				).
				OnFileDrop(func(dropped []string) {
					dragOverSig.Set(false)
					if len(dropped) > 0 {
						a.addAttachmentPathsToTab(tab, dropped)
						a.markChat()
					}
				}).
				OnFileDragOver(func(over bool) {
					dragOverSig.Set(over)
				})

			surface.Children(func() {
				ui.Show(dragOverSig, func() {
					ui.Row().Style(style.Width(style.Fill), style.Padding(4, 6), style.Radius(8), style.Background(pal.SurfaceMuted), style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Icon(icons.paperclip).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
						ui.Text(func() string {
							_ = a.sig.locale.Get()
							return a.t("chat.dropToAttach")
						}).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
					})
				})

				ui.Dynamic(func() {
					_ = a.sig.chatRev.Get()
					a.renderAttachmentStrip(pal, "new-att-"+tab.ID, tab.Attachments, true, func(rmID string) {
						a.removeAttachmentFromTab(tab, rmID)
						a.markChat()
					})
				})

				var area *ui.TextAreaElement
				area = ui.TextAreaBase(a.goalEditorText(tab, nil, promptSig)).
					Placeholder(func() string {
						_ = a.sig.locale.Get()
						if agent.IsGoalCommand(agent.Provider(tab.NewProvider), promptSig.Get()) {
							return a.t("goal.placeholder")
						}
						_ = a.sig.chatRev.Get()
						_ = a.sig.sidebarRev.Get()
						_, effectiveMode, repo, _ := resolveMode()
						switch effectiveMode {
						case NewSessionExistingWorktree:
							if tab.TargetBranch != "" {
								return a.tf("blank.placeholderExisting", map[string]any{"branch": shortBranchName(tab.TargetBranch)})
							}
						case NewSessionMainRepo:
							if repo.NonGit {
								return a.tf("blank.placeholderFolder", map[string]any{"folder": repo.Name})
							}
							return a.tf("blank.placeholderMainRepo", map[string]any{"repo": repo.Name})
						case NewSessionQuick:
							return a.t("blank.placeholderQuick")
						}
						return a.t("blank.placeholder")
					}).
					Lines(2, 5).
					OnPaste(func(text string) bool {
						ok := a.handleComposerPaste(c, tab, text)
						if ok {
							a.markChat()
						}
						return ok
					}).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key != ui.KeyEnter {
							return false
						}
						if k.Mods == ui.Cmd {
							selStart, selEnd := area.TextSelection()
							area.ReplaceText(selStart, selEnd, "\n")
							return true
						}
						if k.Mods != 0 {
							return false
						}
						tab.NewPrompt = promptSig.Peek()
						a.createThreadInTab(pane, tab)
						a.Sync()
						return true
					})
				area.Key("new-ta-"+tab.ID).
					Label(a.t("blank.placeholder")).
					Style(style.PlaceholderColor(pal.TextMuted), style.FontSize(13), style.TextColor(pal.Text), style.Width(style.Fill))

				ui.Dynamic(func() {
					_ = a.sig.chatRev.Get()
					_ = a.sig.panesRev.Get()
					_ = a.sig.showDiff.Get()
					_ = a.sig.rightPanelVisible.Get()
					_ = a.sig.overlayRev.Get()
					_ = a.sig.sidebarRev.Get()
					_ = a.sig.locale.Get()
					_, effectiveMode, repo, base := resolveMode()
					model := a.syncBlankAgent(tab)

					if model.Provider == "" {
						a.renderAgentUnavailable(pal, "")
					}
					compact := len(a.Panes) > 1 || a.isRightPanelVisible()
					repoLabel := repo.Name
					selectedModelID := tab.NewModelID
					if selectedModelID == "" {
						selectedModelID = a.defaultModelIDFor(model.Provider)
					}
					selectedEffort := tab.NewEffort
					if selectedEffort == "" {
						selectedEffort = a.defaultEffortFor(model.Provider)
					}
					modelLabel := a.composerModelLabel(model.Provider, selectedModelID, selectedEffort, len(a.Panes) > 1) + a.speedSuffix(tab.NewServiceTier)
					startLabel := a.t("blank.startWorktree")
					switch effectiveMode {
					case NewSessionExistingWorktree:
						if tab.TargetBranch != "" {
							shortTarget := shortBranchName(tab.TargetBranch)
							startLabel = a.tf("blank.startSessionInWorktree", map[string]any{"branch": truncateRunes(shortTarget, 14)})
						} else {
							startLabel = a.t("blank.startShort")
						}
					case NewSessionMainRepo:
						if repo.NonGit {
							startLabel = a.t("blank.startFolder")
						} else {
							startLabel = a.t("blank.startMainRepo")
						}
					case NewSessionQuick:
						startLabel = a.t("blank.startQuickChat")
					}
					if compact {
						if parts := strings.Split(repo.Name, "/"); len(parts) > 1 {
							repoLabel = parts[len(parts)-1]
						}
						if len(a.Panes) > 1 {
							startLabel = a.t("blank.startShort")
						}
					}
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
						ui.Row().Style(style.Gap(2), style.Align(style.Center)).Children(func() {
							components.IconButton(pal, a.t("chat.attachFiles"), icons.paperclip, len(tab.Attachments) > 0).
								Key("blank-attach-" + tab.ID).
								OnClick(func() {
									a.focusPane(pane)
									a.openAttachmentPickerForTab(tab)
								})
							if model.Provider != "" {
								a.renderGoalToggle(pal, pane, tab, nil, model.Provider, promptSig, area, surface)
							}
							switch effectiveMode {
							case NewSessionQuick:
								ui.Row().
									Style(style.Padding(4, 9), style.Gap(5), style.Radius(components.RadiusControl), style.Background(pal.SurfaceMuted), style.Align(style.Center)).
									Children(func() {
										ui.Icon(icons.chatIcon).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
										ui.Text(a.t("blank.quickChatPill")).Style(style.FontSize(11), style.TextColor(pal.TextSecondary), style.SingleLine(true))
									})
							case NewSessionMainRepo:
								repoWrap := ui.Box().Key("blank-repo-" + tab.ID)
								repoWrap.Children(func() {
									active := a.SimplePicker.Open && a.SimplePicker.Kind == "repo" && a.SimplePicker.TabID == tab.ID
									components.GhostButton(pal, repoLabel+" ▾", icons.folder, pal.TextMuted, active).
										Key("blank-repo-btn-" + tab.ID).
										OnClick(func() {
											a.focusPane(pane)
											a.openSimplePicker("repo", pane, tab, repoWrap.Bounds())
										})
								})
								pillText := a.tf("blank.mainDirPill", map[string]any{"branch": repo.BaseBranch})
								if repo.isMultiRepo() {
									pillText = a.tf("sidebar.multiRepoBadge", map[string]any{"count": len(repo.SubRepos)})
								} else if repo.NonGit {
									pillText = a.t("blank.folderPill")
								}
								ui.Row().
									Style(style.Padding(4, 9), style.Gap(5), style.Radius(components.RadiusControl), style.Background(pal.SurfaceMuted), style.Align(style.Center)).
									Children(func() {
										ui.Icon(icons.folder).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
										ui.Text(pillText).
											Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.Text), style.SingleLine(true))
									})
							case NewSessionExistingWorktree:
								repoWrap := ui.Box().Key("blank-repo-" + tab.ID)
								repoWrap.Children(func() {
									active := a.SimplePicker.Open && a.SimplePicker.Kind == "repo" && a.SimplePicker.TabID == tab.ID
									components.GhostButton(pal, repoLabel+" ▾", icons.folder, pal.TextMuted, active).
										Key("blank-repo-btn-" + tab.ID).
										OnClick(func() {
											a.focusPane(pane)
											a.openSimplePicker("repo", pane, tab, repoWrap.Bounds())
										})
								})
								wtLabel := a.t("blank.noExistingWorktrees")
								if tab.TargetBranch != "" {
									wtLabel = truncateRunes(shortBranchName(tab.TargetBranch), 18)
								}
								wtWrap := ui.Box().Key("blank-wt-" + tab.ID)
								wtWrap.Children(func() {
									active := a.SimplePicker.Open && a.SimplePicker.Kind == "worktree" && a.SimplePicker.TabID == tab.ID
									components.GhostButton(pal, wtLabel+" ▾", icons.branch, pal.TextMuted, active).
										Key("blank-wt-btn-" + tab.ID).
										OnClick(func() {
											a.focusPane(pane)
											a.openSimplePicker("worktree", pane, tab, wtWrap.Bounds())
										})
								})
							default: // NewSessionWorktree
								repoWrap := ui.Box().Key("blank-repo-" + tab.ID)
								repoWrap.Children(func() {
									active := a.SimplePicker.Open && a.SimplePicker.Kind == "repo" && a.SimplePicker.TabID == tab.ID
									components.GhostButton(pal, repoLabel+" ▾", icons.folder, pal.TextMuted, active).
										Key("blank-repo-btn-" + tab.ID).
										OnClick(func() {
											a.focusPane(pane)
											a.openSimplePicker("repo", pane, tab, repoWrap.Bounds())
										})
								})
								brWrap := ui.Box().Key("blank-br-" + tab.ID)
								brWrap.Children(func() {
									active := a.SimplePicker.Open && a.SimplePicker.Kind == "branch" && a.SimplePicker.TabID == tab.ID
									components.GhostButton(pal, base+" ▾", icons.branch, pal.TextMuted, active).
										Key("blank-br-btn-" + tab.ID).
										OnClick(func() {
											a.focusPane(pane)
											a.openSimplePicker("branch", pane, tab, brWrap.Bounds())
										})
								})
							}
							if model.Provider == "" {
								return
							}
							modelWrap := ui.Box().Key("blank-mdl-" + tab.ID)
							modelWrap.Children(func() {
								active := a.ModelPicker.Open && a.ModelPicker.TabID == tab.ID
								a.brandGhostButton(pal, modelLabel+" ▾", model.Provider, active).
									Key("blank-mdl-btn-" + tab.ID).
									OnClick(func() {
										a.focusPane(pane)
										workDir := repo.Path
										switch effectiveMode {
										case NewSessionQuick:
											workDir = ""
										case NewSessionExistingWorktree:
											workDir = tab.TargetWorktreePath
										}
										a.openModelPicker(pane, tab, true, model.Provider, expandHome(workDir), modelWrap.Bounds())
									})
							})
							if !compact {
								modeOpt := a.permissionModeOption(model.Provider, tab.NewMode)
								modeLbl := a.permissionLabel(modeOpt)
								modeCol := pal.TextMuted
								if modeOpt.Danger {
									modeCol = pal.Danger
								}
								modeWrap := ui.Box().Key("blank-mode-perm-" + tab.ID)
								modeWrap.Children(func() {
									active := a.SimplePicker.Open && a.SimplePicker.Kind == "mode" && a.SimplePicker.TabID == tab.ID
									components.GhostButton(pal, modeLbl+" ▾", icons.shield, modeCol, active).
										Key("blank-mode-btn-" + tab.ID).
										OnClick(func() {
											a.focusPane(pane)
											a.openSimplePicker("mode", pane, tab, modeWrap.Bounds())
										})
								})
							}
						})

						ui.Row().Style(style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
							if model.Provider == "" {
								return
							}
							if !compact {
								components.Keycap(pal, "↵", false)
							}
							components.PrimaryButton(pal, startLabel, icons.send).
								Key("blank-start-" + tab.ID).
								OnClick(func() {
									a.createThreadInTab(pane, tab)
									a.Sync()
								})
						})
					})
				})
			})
		})
	})
}

func (a *App) renderEmptyThreadCanvas(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread) {
	agentName := strings.TrimSpace(t.ModelLabel)
	if agentName == "" {
		if t.Provider == "" {
			agentName = a.providerDisplayName(ProviderClaude)
		} else {
			agentName = a.providerDisplayName(t.Provider)
		}
	}
	repoName := ""
	if r := a.repoByID(t.RepoID); r != nil {
		repoName = r.Name
	}

	ui.ScrollView().Key("empty-thread-"+tab.ID).Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(24, 22)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
			ui.Column().
				Style(
					style.Width(style.Fill),
					style.MaxWidth(580),
					style.Gap(18),
					style.Padding(52, 0, 16, 0),
					style.Align(style.Center),
					components.DisclosureTransition,
				).
				Children(func() {
					// Focal rounded provider emblem.
					ui.Box().
						Style(
							style.Width(48),
							style.Height(48),
							style.Radius(14),
							style.Background(pal.SurfaceMuted),
							style.BorderWidth(1),
							style.BorderColor(pal.BorderSubtle),
							style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: pal.ShadowSoft}),
							style.Align(style.Center),
							style.Justify(style.Center),
						).
						Children(func() {
							a.renderProviderIcon(t.Provider, 22, pal)
						})

					// Title, workspace context badge, and subtitle.
					ui.Column().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
						emptyTitle := a.tf("chat.emptyTitle", map[string]any{"branch": t.shortBranch()})
						emptySubtitle := a.tf("chat.emptySubtitle", map[string]any{"agent": agentName})
						switch {
						case t.isQuickChat():
							emptyTitle = a.t("chat.emptyTitleQuick")
							emptySubtitle = a.tf("chat.emptySubtitleQuick", map[string]any{"agent": agentName})
						case t.isMainRepo():
							if r := a.repoByID(t.RepoID); r != nil && r.NonGit {
								emptyTitle = a.tf("chat.emptyTitleFolder", map[string]any{"folder": repoName})
								if r.isMultiRepo() {
									emptySubtitle = a.tf("chat.emptySubtitleMultiRepo", map[string]any{"agent": agentName, "count": len(r.SubRepos)})
								} else {
									emptySubtitle = a.tf("chat.emptySubtitleFolder", map[string]any{"agent": agentName})
								}
							} else {
								emptyTitle = a.tf("chat.emptyTitleMainRepo", map[string]any{"repo": repoName, "branch": t.shortBranch()})
								emptySubtitle = a.tf("chat.emptySubtitleMainRepo", map[string]any{"agent": agentName})
							}
						}
						ui.Text(emptyTitle).
							Style(style.FontSize(17), style.FontWeight(components.WeightMedium), style.LetterSpacing(components.TrackingHeading), style.TextColor(pal.Text))

						if repoName != "" {
							ui.Row().
								Style(style.Padding(3, 10), style.Gap(6), style.Radius(components.RadiusPill), style.Background(pal.SurfaceMuted), style.BorderWidth(1), style.BorderColor(pal.BorderSubtle), style.Align(style.Center)).
								Children(func() {
									ui.Icon(icons.folder).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
									ui.Text(repoName).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextSecondary), style.SingleLine(true))
									ui.Text("·").Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
									ui.Text(agentName).Style(style.FontSize(11), style.TextColor(pal.TextSecondary), style.SingleLine(true))
								})
						}

						if t.WorktreeCreating {
							ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Padding(2, 0, 0, 0)).Children(func() {
								ui.Spinner().Style(style.FontSize(11), style.TextColor(pal.TextMuted))
								ui.Text(a.tf("chat.emptyCreating", map[string]any{"branch": t.Branch})).
									Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.Opacity(components.LivePulseOpacity()))
							})
						} else {
							ui.Text(emptySubtitle).
								Style(style.FontSize(12), style.TextColor(pal.TextMuted))
						}
					})

					// 2x2 quick-start prompt cards tailored to a freshly opened worktree.
					type quickPrompt struct {
						icon *ui.SVG
						text string
					}
					prompts := []quickPrompt{
						{icons.search, a.t("chat.emptyPrompt1")},
						{icons.branch, a.t("chat.emptyPrompt2")},
						{icons.terminal, a.t("chat.emptyPrompt3")},
						{icons.edit, a.t("chat.emptyPrompt4")},
					}
					ui.Column().Style(style.Width(style.Fill), style.Gap(8), style.Padding(6, 0, 0, 0)).Children(func() {
						for i := 0; i < len(prompts); i += 2 {
							ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
								for j := i; j < i+2 && j < len(prompts); j++ {
									p := prompts[j]
									btn := ui.ButtonBase().Key(fmt.Sprintf("%s-empty-sug-%d", tab.ID, j)).
										Style(
											style.Grow(1),
											style.MinWidth(0),
											style.Padding(10, 12),
											style.Radius(12),
											style.Background(pal.Surface),
											style.BorderWidth(1),
											style.BorderColor(pal.Border),
											style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: pal.ShadowSoft}),
											style.Gap(8),
											style.Align(style.Center),
											style.Justify(style.Start),
											style.Cursor(style.CursorPointer),
											style.Hover(style.Background(pal.SurfaceMuted), style.BorderColor(pal.BorderStrong)),
											components.HoverTransition,
											components.PressScale(0.985),
										).
										Label(p.text)
									btn.Children(func() {
										ui.Icon(p.icon).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.NoShrink(true))
										ui.Text(p.text).
											Style(style.FontSize(12), style.TextColor(pal.TextSecondary), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
									})
									btn.OnClick(func() {
										a.focusPane(pane)
										tab.ComposerInput = p.text
										tab.ensureComposerSig().Set(p.text)
									})
								}
							})
						}
					})

					// Subtle keyboard-shortcut footer matching Arc UI keycap language.
					ui.Row().Style(style.Gap(14), style.Padding(4, 0, 0, 0), style.Align(style.Center)).Children(func() {
						hints := []struct {
							key string
							lbl string
						}{
							{"⌘K", a.t("chat.emptyHintCmdK")},
							{"⌃`", a.t("chat.emptyHintTerm")},
							{"⌘D", a.t("chat.emptyHintDiff")},
							{"⌘↵", a.t("chat.emptyHintNewline")},
						}
						for _, h := range hints {
							ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
								components.Keycap(pal, h.key, false)
								ui.Text(h.lbl).Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
							})
						}
					})
				})
		})
	})
}

func (a *App) renderMessage(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, m *Message) {
	c := ui.Current()
	defer a.bindRenderThread(t)()
	if m.HandoffFrom != "" && m.HandoffTo != "" {
		ui.Row().Key("switch-divider-"+pane.ID+"-"+tab.ID+"-"+m.ID).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Padding(8, 0, 14, 0)).Children(func() {
			ui.Box().Style(style.Grow(1), style.Height(1), style.Background(pal.Border))
			a.renderProviderIcon(m.HandoffFrom, 13, pal)
			ui.Text(a.providerDisplayName(m.HandoffFrom)).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
			ui.Icon(icons.arrowRight).Style(style.FontSize(12), style.TextColor(pal.TextMuted))
			a.renderProviderIcon(m.HandoffTo, 13, pal)
			ui.Text(a.providerDisplayName(m.HandoffTo)).Style(style.FontSize(12), style.TextColor(pal.Text))
			ui.Box().Style(style.Grow(1), style.Height(1), style.Background(pal.Border))
		})
	}
	if m.IsUser {
		ui.Column().Key(m.ID).Group().Style(style.Width(style.Fill), style.Align(style.End)).Children(func() {
			ui.Column().
				Style(
					style.MaxWidth(540),
					style.Padding(10, 15),
					style.Gap(8),
					style.Radius(18),
					style.Background(pal.SurfaceMuted),
					style.BorderWidth(1),
					style.BorderColor(pal.BorderSubtle),
				).
				Children(func() {
					if len(m.Attachments) > 0 {
						a.renderAttachmentStrip(pal, "msg-att-"+m.ID, m.Attachments, false, nil)
					}
					if strings.TrimSpace(m.Text) != "" {
						wt := ""
						if t != nil {
							wt = t.WorktreePath
						}
						if md, ok := formatUserMessageLinksAsMarkdown(m.Text, wt); ok {
							markdown.View(md, a.markdownLinkOptions(&a.UserMDOpts, pane, t))
						} else {
							ui.Text(m.Text).Selectable().Style(style.FontSize(13), style.TextColor(pal.Text))
						}
					}
				})
			a.renderUserActions(pal, pane, tab, t, m)
		})
		return
	}

	msgCol := ui.Column().Key(m.ID).Group().Style(style.Width(style.Fill), style.Gap(10))
	msgCol.Children(func() {
		textSig := m.ensureTextSig()
		doneSig := m.ensureDoneSig()
		prose := ui.NewMemo(func() replyProse {
			trackRev(&t.turnRev)
			_ = textSig.Get()
			_ = doneSig.Get()
			before, question, after := resolveMessageQuestions(t, m, displayMessageText(t, m))
			reply := replyProse{before: before, after: after}
			if question != nil {
				reply.questionEnd = question.SourceEnd
			}
			return reply
		})
		groups := ui.NewMemoFunc(func() []activityGroup {
			a.trackChat(&m.activityRev)
			return m.activityGroups(prose.Get(), a.HideHookOutput)
		}, func(a, b []activityGroup) bool {
			return slices.EqualFunc(a, b, func(a, b activityGroup) bool {
				return a.prose == b.prose && a.end == b.end && a.card == b.card && a.question == b.question &&
					a.afterQuestion == b.afterQuestion && slices.Equal(a.items, b.items)
			})
		})

		ui.Show(func() bool { return len(groups.Get()) > 0 }, func() {
			ui.Dynamic(func() {
				_ = a.sig.chatRev.Get()
				_ = doneSig.Get()
				_ = a.sig.locale.Get()
				a.renderWorkStatus(pal, pane, t, m, false, nil)
			})
		}, func() {
			ui.Show(func() bool {
				a.trackChat(&m.activityRev)
				return m.ThinkingLive || m.Reasoning != nil || m.Tools != nil
			}, func() {
				a.renderWorkLog(pal, pane, t, m)
			}, func() {
				// A manual push can belong to a reply without a work log.
				ui.Dynamic(func() {
					_ = a.sig.chatRev.Get()
					_ = a.sig.locale.Get()
					trackRev(&t.turnRev)
					a.renderCIResults(pal, pane, t, m)
				})
			})
		})

		steps := ui.NewMemoFunc(func() []PlanStep {
			a.trackChat(&m.activityRev)
			return m.PlanSteps
		}, slices.Equal[[]PlanStep])
		ui.Dynamic(func() {
			_ = a.sig.chatRev.Get()
			_ = doneSig.Get()
			_ = a.sig.locale.Get()
			if len(steps.Get()) > 0 {
				a.renderPlanCard(pal, pane, m)
			}
		})

		// Keep disclosure controls mounted as more tools join the same group.
		ui.ForStore(groups, func(g activityGroup) string {
			if g.card != nil {
				return "live-question-" + g.card.ID
			}
			if g.question {
				return "timeline-question"
			}
			return "activity-" + g.items[0].ID
		}, func(g *ui.Store[activityGroup]) {
			preceding := ui.NewMemo(func() string { return g.Get().prose })
			ui.Dynamic(func() {
				if text := preceding.Get(); text != "" {
					defer a.bindRenderThread(t)()
					markdown.View(formatMarkdownLinks(text, t.WorktreePath, false), a.markdownLinkOptions(&a.MarkdownOpts, pane, t)).
						Style(style.FontWeight(components.WeightRegular))
				}
			})
			if g.Peek().card != nil {
				ui.Dynamic(func() {
					a.trackChat(&t.turnRev)
					_ = a.sig.locale.Get()
					isLast := len(t.Messages) > 0 && t.Messages[len(t.Messages)-1] == m
					a.renderQuestionCard(pal, pane, tab, t, m, g.Get().card, isLast)
				})
				return
			}
			if g.Peek().question {
				ui.Dynamic(func() {
					a.trackChat(&t.turnRev)
					_ = textSig.Get()
					_ = a.sig.locale.Get()
					defer a.bindRenderThread(t)()
					if _, card, _ := resolveMessageQuestions(t, m, displayMessageText(t, m)); card != nil {
						isLast := len(t.Messages) > 0 && t.Messages[len(t.Messages)-1] == m
						a.renderQuestionCard(pal, pane, tab, t, m, card, isLast)
					}
				})
				return
			}
			ui.Show(func() bool {
				a.trackChat(&m.activityRev)
				return len(m.topLevelTools(g.Get().items)) != 0
			}, func() {
				a.renderActivityGroup(pal, pane, t, m, g, groups)
			})
		})

		// Keep the last Markdown stream mounted as tokens arrive. Once activity
		// follows a paragraph, the corresponding group renders it as finished prose.
		tail := ui.NewMemo(func() string {
			_ = a.sig.chatRev.Get()
			reply := prose.Get()
			text := reply.before
			if entries := groups.Get(); len(entries) > 0 {
				last := entries[len(entries)-1]
				if last.afterQuestion {
					return reply.after[min(len(reply.after), last.end):]
				}
				text = text[min(len(text), last.end):]
			}
			return m.withoutQuestionEcho(text, len(m.Text))
		})
		body := markdown.Stream(func() string {
			return m.formatDisplayMarkdown(tail.Get(), t.WorktreePath, !doneSig.Get())
		}, doneSig, a.markdownLinkOptions(&a.MarkdownOpts, pane, t))
		body.Style(style.FontWeight(components.WeightRegular)).Hidden(func() bool { return strings.TrimSpace(tail.Get()) == "" })

		inlineQuestion := ui.NewMemo(func() bool {
			entries := groups.Get()
			return len(entries) > 0 && entries[len(entries)-1].afterQuestion
		})
		ui.Dynamic(func() {
			a.trackChat(&t.turnRev)
			_ = a.sig.locale.Get()
			// During streaming, keep approvals and PR links mounted while the
			// prose and any linked images continue to grow.
			if doneSig.Get() || m.Questions != nil {
				_ = textSig.Get()
			}
			defer a.bindRenderThread(t)()

			displayText := displayMessageText(t, m)
			_, qCard, afterText := resolveMessageQuestions(t, m, displayText)
			isLast := len(t.Messages) > 0 && t.Messages[len(t.Messages)-1] == m
			questionInline := inlineQuestion.Get()
			if qCard != nil && !questionInline {
				a.renderQuestionCard(pal, pane, tab, t, m, qCard, isLast)
			}

			if afterText != "" && !questionInline {
				wt := ""
				if t != nil {
					wt = t.WorktreePath
				}
				markdown.View(formatMarkdownLinks(afterText, wt, false), a.markdownLinkOptions(&a.MarkdownOpts, pane, t)).Style(style.FontWeight(components.WeightRegular))
			}
			ui.Dynamic(func() {
				_ = textSig.Get()
				a.renderMessageImageGallery(pal, t, m, displayMessageText(t, m))
			})

			pending := m.pendingApproval()
			for _, ap := range m.Approvals {
				if ap.State == ApprovalPending && ap != pending {
					continue
				}
				tool := approvalTool(m, ap)
				if tool != nil && (ap.State == ApprovalApproved && tool.Approval == "approved" ||
					ap.State == ApprovalDenied && tool.Approval == "denied") {
					continue
				}
				a.renderApprovalCard(pal, pane, t, m, ap)
			}

			hasText := strings.TrimSpace(displayText) != "" || qCard != nil || len(m.LiveQuestions) > 0
			if !m.ThinkingLive && hasText {
				canRetry := tab.edit == nil && isLast && t.Status != StatusRunning && lastUserPrompt(t) != ""
				actions := ui.Row().Key("msg-act-"+m.ID).Style(
					style.Gap(4),
					style.Align(style.Center),
					style.Opacity(0.48),
					style.GroupHover(style.Opacity(1)),
					style.Hover(style.Opacity(1)),
					components.HoverTransition,
				)
				// The stream can keep revealing wrapped lines after the agent has finished.
				actions.Hidden(func() bool { return !body.Revealed().Get() })
				actions.Children(func() {
					copyKey := "msg-copy-" + m.ID
					msgCopied := a.isCopied(copyKey)
					copyAttrs := []style.Attr{
						style.Padding(3, 7),
						style.Radius(7),
						style.Gap(5),
						style.Align(style.Center),
						style.Cursor(style.CursorPointer),
						components.HoverTransition,
						components.PressScale(0.96),
					}
					if msgCopied {
						copyAttrs = append(copyAttrs, style.Background(pal.SuccessBg))
					} else {
						copyAttrs = append(copyAttrs, style.Hover(style.Background(pal.SurfaceHover)))
					}
					copyBtn := ui.ButtonBase().Key("copy-msg-" + m.ID).
						Style(copyAttrs...).
						Label(a.t("chat.copyResponse"))
					copyBtn.Children(func() {
						ic := icons.copyIcon
						fg := pal.TextMuted
						lbl := a.t("chat.copyResponse")
						if msgCopied {
							ic = icons.check
							fg = pal.Success
							lbl = a.t("common.copied")
						}
						ui.Icon(ic).Style(style.FontSize(11), style.TextColor(fg)).ContentTransition(ui.ContentTransition{})
						ui.Text(lbl).Style(style.FontSize(11), style.TextColor(fg), style.SingleLine(true))
					})
					copyBtn.OnClick(func() {
						c.WriteClipboard(displayText)
						a.markCopied(copyKey)
					})

					if canRetry {
						retryBtn := ui.ButtonBase().Key("retry-msg-"+m.ID).
							Style(
								style.Padding(3, 7),
								style.Radius(7),
								style.Gap(5),
								style.Align(style.Center),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Background(pal.SurfaceHover)),
								components.HoverTransition,
								components.PressScale(0.96),
							).
							Label(a.t("chat.retryResponse"))
						retryBtn.Children(func() {
							ui.Icon(icons.refresh).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
							ui.Text(a.t("chat.retryResponse")).Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
						})
						retryBtn.OnClick(func() {
							a.retryLastPrompt(pane, tab, t)
						})
					}

					if src := a.threadByID(t.HandoffSource); src != nil && !m.ThinkingLive {
						components.GhostButton(pal, a.tf("handoff.back", map[string]any{"agent": a.providerDisplayName(src.Provider)}), icons.arrowRight, pal.TextSecondary, false).Key("carry-" + pane.ID + "-" + tab.ID + "-" + m.ID).OnClick(func() { a.returnHandoff(pane, t, displayText) })
					}
					a.renderUsage(pal, m.Usage)
				})
			}
			if !m.ThinkingLive && !hasText {
				a.renderUsage(pal, m.Usage)
			}

			ui.Dynamic(func() {
				trackRev(&t.filesRev)
				if m.InlineDiff == nil {
					return
				}
				_ = a.sig.diffRev.Get()
				if files := inlineDiffFiles(t, m.InlineDiff); len(files) > 0 {
					a.renderChangedFilesCard(pal, pane, t, m, m.InlineDiff, files)
				}
			})

			ui.DynamicOn(func() *PRBadge {
				a.trackChat(&m.activityRev)
				return m.CreatedPR
			}, func(pr *PRBadge) {
				a.renderCreatedPRRow(pal, pr)
			})

			if tab.edit == nil && isLast && !m.ThinkingLive && len(m.Suggestions) > 0 && t != nil && t.Status != StatusRunning {
				a.renderPromptSuggestions(pal, pane, tab, t, m)
			}
		})
	})
}

func (a *App) renderPromptSuggestions(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, m *Message) {
	ui.Row().Key("sug-"+pane.ID+"-"+m.ID).Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true), style.Padding(4, 0, 0, 0)).Children(func() {
		for idx, raw := range m.Suggestions {
			sug := strings.TrimSpace(raw)
			if sug == "" {
				continue
			}
			btn := ui.ButtonBase().Key(fmt.Sprintf("sug-btn-%s-%s-%d", pane.ID, m.ID, idx)).
				Label(sug).
				Style(
					style.Padding(5, 11),
					style.Radius(components.RadiusPill),
					style.Background(pal.Surface),
					style.BorderWidth(1),
					style.BorderColor(pal.Border),
					style.Gap(5),
					style.Align(style.Center),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(pal.SurfaceHover), style.BorderColor(pal.BorderStrong)),
					components.HoverTransition,
					components.PressScale(0.98),
				).
				OnClick(func() {
					a.focusPane(pane)
					if tab != nil {
						tab.ComposerInput = sug
						a.sendMessageInTab(pane, tab)
						a.Sync()
					}
				})
			btn.Children(func() {
				ui.Icon(icons.sparkles).Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.NoShrink(true))
				ui.Text(truncateRunes(sug, 64)).Style(style.FontSize(12), style.TextColor(pal.TextSecondary), style.SingleLine(true))
			})
		}
	})
}

func displayMessageText(t *Thread, m *Message) string {
	if m == nil || m.IsUser || m.Text == "" {
		return ""
	}
	if t != nil && t.Provider == ProviderCodex && strings.Contains(m.Text, "::") {
		clean, _ := agent.ExtractCodexDirectives(m.Text)
		return clean
	}
	return m.Text
}

func lastUserPrompt(t *Thread) string {
	if t == nil {
		return ""
	}
	for i := len(t.Messages) - 1; i >= 0; i-- {
		if t.Messages[i].IsUser && strings.TrimSpace(t.Messages[i].Text) != "" {
			return strings.TrimSpace(t.Messages[i].Text)
		}
	}
	return ""
}

func (a *App) retryLastPrompt(pane *ChatPane, tab *ChatTab, t *Thread) {
	prompt := lastUserPrompt(t)
	if prompt == "" || t == nil {
		return
	}
	a.focusPane(pane)
	if last := t.Messages[len(t.Messages)-1]; last.handoff != nil && t.SessionID == "" && last.outcome == agent.TurnFailed && tab.pendingSwitch == nil {
		if busy, _ := threadActiveRun(t); !busy && a.checkAgentCLI(t.Provider) {
			for i := len(t.Messages) - 2; i >= 0; i-- {
				user := t.Messages[i]
				if user.IsUser {
					a.dispatchQueuedMessage(tab, t, QueuedMessage{Text: user.Text, Attachments: user.Attachments, handoff: last.handoff})
					break
				}
			}
			a.Sync()
		}
		return
	}
	tab.ComposerInput = prompt
	a.sendMessageInTab(pane, tab)
	a.Sync()
}

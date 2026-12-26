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

	resolveMode := func() (hasRepos bool, effectiveMode NewSessionMode, repo Repo) {
		hasRepos = len(a.Repos) > 0
		effectiveMode = tab.NewSessionMode
		if !hasRepos {
			effectiveMode = NewSessionQuick
		} else {
			repo = a.Repos[tab.NewRepoIdx%len(a.Repos)]
			if effectiveMode != NewSessionQuick {
				effectiveMode = NewSessionMainRepo
			}
		}
		return hasRepos, effectiveMode, repo
	}

	ui.Column().Key("blank-"+tab.ID).Style(style.Grow(1), style.Width(style.Fill)).Children(func() {
		scrollEl := ui.ScrollView().TrackScroll(tab.ensurePageScroll()).Style(style.Grow(1), style.Width(style.Fill), style.Padding(24, 24))
		scrollSz := scrollEl.Size()
		scrollEl.Children(func() {
			ui.Column().Style(
				style.Width(style.Fill),
				style.MinHeight(func() float32 {
					if h := scrollSz.Get().Height - 48; h > 0 {
						return h
					}
					return 0
				}),
				style.Align(style.Center),
				style.Justify(style.Center),
				style.Padding(0, 0, 24, 0),
			).Children(func() {
				ui.Dynamic(func() {
					_ = a.sig.sidebarRev.Get()
					_ = a.sig.chatRev.Get()
					_ = a.sig.locale.Get()
					hasRepos, effectiveMode, repo := resolveMode()
					persona := tab.NewSessionPersona

					if !hasRepos && persona == nil {
						ui.Column().Key("blank-empty-"+tab.ID).Style(style.MaxWidth(440), style.Gap(16), style.Padding(16, 0, 12, 0), style.Align(style.Center)).Children(func() {
							ui.Box().
								Style(
									style.Width(56),
									style.Height(56),
									style.Radius(16),
									style.Background(pal.Surface),
									style.BorderWidth(1),
									style.BorderColor(pal.Border),
									style.Shadow(
										style.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: -2, Color: pal.ShadowSoft},
										style.BoxShadow{X: 0, Y: 1, Blur: 2, Color: pal.ShadowSoft},
									),
									style.Align(style.Center),
									style.Justify(style.Center),
								).
								Children(func() {
									ui.Icon(icons.folder).Style(style.FontSize(22), style.TextColor(pal.TextSecondary))
								})
							ui.Column().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
								ui.Text(a.t("blank.noRepoTitle")).Style(style.FontSize(20), style.FontWeight(components.WeightSemibold), style.LetterSpacing(components.TrackingHeading), style.TextColor(pal.Text))
								ui.Text(a.t("blank.noRepoSubtitle")).Style(style.FontSize(12.5), style.TextColor(pal.TextMuted), style.TextAlign(style.Center))
							})
							components.SecondaryButton(pal, a.t("blank.addRepoCTA"), icons.plus).
								Key("blank-add-repo-" + tab.ID).
								OnClick(func() {
									a.openCreateProjectModal()
								})
						})
						return
					}

					heroIcon := icons.folder
					titleText := a.t("blank.titleMainRepo")
					subtitleText := a.t("blank.subtitleMainRepo")
					if persona != nil {
						heroIcon = icons.bot
						if a.lang() == "en" {
							titleText = "1-on-1 with " + persona.Title
						} else {
							titleText = "与 " + persona.Title + " 开始 1v1 对话"
						}
						if persona.Subtitle != "" {
							subtitleText = persona.Subtitle
						} else if a.lang() == "en" {
							subtitleText = "Persona instructions apply automatically on your first message — no warmup turn needed."
						} else {
							subtitleText = "发出你的第一条问题时自动应用该角色人设并归入左侧分组，无需多余预热问候。"
						}
					} else {
						switch effectiveMode {
						case NewSessionQuick:
							heroIcon = icons.chatIcon
							titleText = a.t("blank.titleQuickChat")
							subtitleText = a.t("blank.subtitleQuickChat")
						default:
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
						}
					}

					pe := a.pluginPatchEngine()
					lang := a.lang()
					if persona == nil {
						titleText = pe.Rename("v1:welcome:home", "title", lang, titleText)
						subtitleText = pe.Rename("v1:welcome:home", "subtitle", lang, subtitleText)
					}

					model := a.syncBlankAgent(tab)
					providerName := ""
					if model.Provider != "" {
						providerName = a.providerDisplayName(model.Provider)
					}

					ui.Column().Style(style.Width(style.Fill), style.MaxWidth(640), style.Gap(20), style.Padding(12, 0), style.Align(style.Center)).Children(func() {
						// Elevated hero emblem showcasing active project avatar or selected agent.
						ui.Box().
							Style(
								style.Width(56),
								style.Height(56),
								style.Radius(16),
								style.Background(pal.Surface),
								style.BorderWidth(1),
								style.BorderColor(pal.Border),
								style.Shadow(
									style.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: -2, Color: pal.ShadowSoft},
									style.BoxShadow{X: 0, Y: 1, Blur: 2, Color: pal.ShadowSoft},
								),
								style.Align(style.Center),
								style.Justify(style.Center),
							).
							Children(func() {
								if persona != nil {
									accentFg := components.MesoSettingsTokens().ActiveIcon
									if persona.Avatar != "" {
										ui.Text(persona.Avatar).Style(
											style.Font(pal.EffectiveMonoFont()),
											style.FontSize(15),
											style.FontWeight(components.WeightSemibold),
											style.TextColor(accentFg),
											style.SingleLine(true),
										)
										return
									}
									ui.Icon(icons.bot).Style(style.FontSize(24), style.TextColor(accentFg))
									return
								}
								if effectiveMode != NewSessionQuick {
									if src := a.repoAvatar(repo); src != nil {
										ui.Box().Style(style.Width(32), style.Height(32), style.Radius(8), style.Overflow(style.Clip)).Children(func() {
											ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(style.Width(style.Fill), style.Height(style.Fill))
										})
										return
									}
								}
								if model.Provider != "" {
									a.renderProviderIcon(model.Provider, 26, pal)
									return
								}
								ui.Icon(heroIcon).Style(style.FontSize(22), style.TextColor(pal.TextSecondary))
							})

						// Title, context capsule, and calm subtitle.
						ui.Column().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
							ui.Text(titleText).Style(
								style.FontSize(21),
								style.FontWeight(components.WeightSemibold),
								style.LetterSpacing(components.TrackingHeading),
								style.TextColor(pal.Text),
							)

							ui.Row().
								Style(
									style.Padding(4, 11),
									style.Gap(6),
									style.Radius(components.RadiusPill),
									style.Background(pal.SurfaceMuted),
									style.BorderWidth(1),
									style.BorderColor(pal.BorderSubtle),
									style.Align(style.Center),
								).
								Children(func() {
									if persona != nil {
										accentFg := components.MesoSettingsTokens().ActiveIcon
										ui.Icon(icons.bot).Style(style.FontSize(11.5), style.TextColor(accentFg))
										badgeLbl := persona.Title
										if persona.Badge != "" {
											badgeLbl = persona.Badge
										}
										ui.Text(badgeLbl).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11.5), style.FontWeight(components.WeightMedium), style.TextColor(accentFg), style.SingleLine(true))
										ui.Text("·").Style(style.FontSize(11.5), style.TextColor(pal.TextMuted), style.SingleLine(true))
									}
									if effectiveMode == NewSessionQuick {
										ui.Icon(icons.chatIcon).Style(style.FontSize(11.5), style.TextColor(pal.IconMuted))
										ui.Text(a.t("blank.quickChatPill")).Style(style.FontSize(11.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
									} else {
										ui.Icon(icons.folder).Style(style.FontSize(11.5), style.TextColor(pal.IconMuted))
										ui.Text(repo.Name).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
										if !repo.NonGit && strings.TrimSpace(repo.BaseBranch) != "" {
											ui.Text("·").Style(style.FontSize(11.5), style.TextColor(pal.TextMuted), style.SingleLine(true))
											ui.Icon(icons.branch).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
											ui.Text(repo.BaseBranch).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11.5), style.TextColor(pal.TextSecondary), style.SingleLine(true))
										}
									}
									if providerName != "" {
										ui.Text("·").Style(style.FontSize(11.5), style.TextColor(pal.TextMuted), style.SingleLine(true))
										a.renderProviderIcon(model.Provider, 12, pal)
										ui.Text(providerName).Style(style.FontSize(11.5), style.TextColor(pal.TextSecondary), style.SingleLine(true))
									}
								})

							ui.Text(subtitleText).Style(
								style.MaxWidth(480),
								style.FontSize(12.5),
								style.TextColor(pal.TextMuted),
								style.TextAlign(style.Center),
							)
						})

						// 2x2 quick-start prompt cards with soft category icon badges and hover arrow cues.
						type blankPromptCard struct {
							icon *ui.SVG
							bg   style.Color
							fg   style.Color
							text string
						}
						suggestions := []blankPromptCard{
							{
								icon: icons.shield,
								bg:   style.LightDark(style.RGBA(59, 130, 246, 0.10), style.RGBA(96, 165, 250, 0.16)),
								fg:   style.LightDark(style.Hex("#2563EB"), style.Hex("#60A5FA")),
								text: pe.Rename("v1:welcome:home", "prompt_1", lang, a.t("blank.suggestion1")),
							},
							{
								icon: icons.search,
								bg:   style.LightDark(style.RGBA(245, 158, 11, 0.11), style.RGBA(251, 191, 36, 0.16)),
								fg:   style.LightDark(style.Hex("#D97706"), style.Hex("#FBBF24")),
								text: pe.Rename("v1:welcome:home", "prompt_2", lang, a.t("blank.suggestion2")),
							},
							{
								icon: icons.wrench,
								bg:   style.LightDark(style.RGBA(16, 185, 129, 0.10), style.RGBA(52, 211, 153, 0.16)),
								fg:   style.LightDark(style.Hex("#059669"), style.Hex("#34D399")),
								text: pe.Rename("v1:welcome:home", "prompt_3", lang, a.t("blank.suggestion3")),
							},
							{
								icon: icons.sparkles,
								bg:   style.LightDark(style.RGBA(139, 92, 246, 0.10), style.RGBA(167, 139, 250, 0.16)),
								fg:   style.LightDark(style.Hex("#7C3AED"), style.Hex("#A78BFA")),
								text: pe.Rename("v1:welcome:home", "prompt_4", lang, a.t("blank.suggestion4")),
							},
						}
						if persona != nil && len(persona.Suggestions) > 0 {
							for idx := 0; idx < len(suggestions) && idx < len(persona.Suggestions); idx++ {
								if sg := strings.TrimSpace(persona.Suggestions[idx]); sg != "" {
									suggestions[idx].text = sg
								}
							}
							if len(persona.Suggestions) < len(suggestions) {
								suggestions = suggestions[:len(persona.Suggestions)]
							}
						}
						if !pe.IsHidden("v1:welcome:home", "prompts") {
							ui.Column().Style(style.Width(style.Fill), style.Gap(10), style.Padding(4, 0, 0, 0)).Children(func() {
								for i := 0; i < len(suggestions); i += 2 {
									ui.Row().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
										for j := i; j < i+2 && j < len(suggestions); j++ {
											card := suggestions[j]
											btn := ui.ButtonBase().Key(fmt.Sprintf("%s-sug-%d", tab.ID, j)).
												Group().
												Style(
													style.Grow(1),
													style.MinWidth(0),
													style.Padding(12, 14),
													style.Radius(14),
													style.Background(pal.Surface),
													style.BorderWidth(1),
													style.BorderColor(pal.BorderSubtle),
													style.Gap(11),
													style.Align(style.Center),
													style.Justify(style.Start),
													style.Cursor(style.CursorPointer),
													style.Hover(style.Background(pal.SurfaceMuted), style.BorderColor(pal.BorderStrong)),
													components.HoverTransition,
													components.PressScale(0.985),
												).
												Label(card.text)
											btn.Children(func() {
												ui.Box().Style(
													style.Width(30),
													style.Height(30),
													style.Radius(9),
													style.Background(card.bg),
													style.Align(style.Center),
													style.Justify(style.Center),
													style.NoShrink(true),
												).Children(func() {
													ui.Icon(card.icon).Style(style.FontSize(14), style.TextColor(card.fg))
												})
												ui.Text(card.text).Style(
													style.FontSize(12.5),
													style.FontWeight(components.WeightMedium),
													style.TextColor(pal.Text),
													style.Grow(1),
													style.MinWidth(0),
												)
												ui.Icon(icons.arrowRight).Style(
													style.FontSize(12),
													style.TextColor(pal.TextMuted),
													style.NoShrink(true),
													style.Opacity(0),
													style.GroupHover(style.Opacity(0.85)),
													components.HoverTransition,
												)
											})
											btn.OnClick(func() {
												a.focusPane(pane)
												tab.NewPrompt = card.text
												promptSig.Set(card.text)
											})
										}
									})
								}
							})
						}

						// Subtle shortcut keycap strip matching the empty-thread canvas.
						if !pe.IsHidden("v1:welcome:home", "shortcuts") {
							ui.Row().Style(style.Gap(14), style.Padding(4, 0, 0, 0), style.Align(style.Center), style.Justify(style.Center), style.Wrap(true)).Children(func() {
								newlineHint := "⇧↵"
								if !isMacOSKeys() {
									newlineHint = "Shift+↵"
								}
								hints := []struct {
									key string
									lbl string
								}{
									{a.shortcutHint(shortcutCommandPalette), a.t("chat.emptyHintCmdK")},
									{a.shortcutHint(shortcutToggleTerminal), a.t("chat.emptyHintTerm")},
									{a.shortcutHint(shortcutToggleDiff), a.t("chat.emptyHintDiff")},
									{newlineHint, a.t("chat.emptyHintNewline")},
								}
								for _, h := range hints {
									if h.key == "" || (effectiveMode == NewSessionQuick && h.lbl == a.t("chat.emptyHintDiff")) {
										continue
									}
									ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
										components.Keycap(pal, h.key, false)
										ui.Text(h.lbl).Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
									})
								}
							})
						}
					})
				})
			})
		})

		ui.Column().Style(style.Width(style.Fill), style.Padding(8, 22, 16, 22), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(740), style.Gap(8)).Children(func() {
				ui.Dynamic(func() {
					_ = a.sig.chatRev.Get()
					_ = a.sig.locale.Get()
					if len(tab.QuotedRefs) > 0 || len(tab.MentionChips) > 0 {
						ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
							for _, ref := range tab.QuotedRefs {
								r := ref
								components.RemovableChip(pal, "blank-quote-"+tab.ID+"-"+r, "@"+r, icons.closeX).
									OnClick(func() {
										a.removeQuoteRefFromTab(tab, r)
										a.markChat()
									})
							}
							a.renderMentionChips(pal, tab)
						})
					}
					a.renderSlashCommandMenu(pal, pane, tab, nil, promptSig)
					a.renderMentionMenu(pal, pane, tab, nil, promptSig)
				})

				surface := components.ComposerSurface(pal).
					Style(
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
						ui.Row().Key("blank-drag-strip-"+tab.ID).Style(style.Width(style.Fill), style.Padding(4, 6), style.Radius(8), style.Background(pal.SurfaceMuted), style.Gap(6), style.Align(style.Center), components.ExpandPanelTransition).Children(func() {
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

					a.renderVoiceRecordingStrip(pal, pane, tab, true)

					var area *ui.TextAreaElement
					area = ui.TextAreaBase(a.goalEditorText(tab, nil, promptSig)).
						Placeholder(func() string {
							_ = a.sig.locale.Get()
							if agent.IsGoalCommand(agent.Provider(tab.NewProvider), promptSig.Get()) {
								return a.t("goal.placeholder")
							}
							_ = a.sig.chatRev.Get()
							_ = a.sig.sidebarRev.Get()
							if tab.NewSessionPersona != nil {
								pTitle := tab.NewSessionPersona.Title
								if tab.NewSessionPersona.Badge != "" {
									pTitle += " (" + tab.NewSessionPersona.Badge + ")"
								}
								if a.lang() == "en" {
									return "Send your first message to " + pTitle + "…"
								}
								return "向 " + pTitle + " 发送第一个问题，自动应用角色人设…"
							}
							_, effectiveMode, repo := resolveMode()
							switch effectiveMode {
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
						hasRepos, effectiveMode, repo := resolveMode()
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
						startLabel := a.t("blank.startQuickChat")
						if effectiveMode == NewSessionMainRepo {
							if repo.NonGit {
								startLabel = a.t("blank.startFolder")
							} else {
								startLabel = a.t("blank.startMainRepo")
							}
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
							ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
								a.renderComposerAddContextButton(pal, pane, tab, "blank-attach-"+tab.ID, area)
								if model.Provider != "" {
									a.renderGoalToggle(pal, pane, tab, nil, model.Provider, promptSig, area, surface)
								}
								if hasRepos {
									pickerLabel := repoLabel
									pickerIcon := icons.folder
									if effectiveMode == NewSessionQuick {
										pickerLabel = a.t("blank.modeQuickChat")
										pickerIcon = icons.chatIcon
									}
									repoWrap := ui.Box().Key("blank-repo-" + tab.ID)
									repoWrap.Children(func() {
										active := a.SimplePicker.Open && a.SimplePicker.Kind == "repo" && a.SimplePicker.TabID == tab.ID
										components.GhostButton(pal, pickerLabel+" ▾", pickerIcon, pal.TextMuted, active).
											Key("blank-repo-btn-" + tab.ID).
											OnClick(func() {
												a.focusPane(pane)
												a.openSimplePicker("repo", pane, tab, repoWrap.Bounds())
											})
									})
									if effectiveMode == NewSessionMainRepo {
										if repo.isMultiRepo() {
											ui.Row().
												Style(style.Padding(4, 9), style.Gap(5), style.Radius(components.RadiusControl), style.Background(pal.SurfaceMuted), style.Align(style.Center)).
												Children(func() {
													ui.Icon(icons.folder).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
													ui.Text(a.tf("sidebar.multiRepoBadge", map[string]any{"count": len(repo.SubRepos)})).
														Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextSecondary), style.SingleLine(true))
												})
										} else if !repo.NonGit && strings.TrimSpace(repo.BaseBranch) != "" {
											ui.Row().
												Style(style.Padding(4, 9), style.Gap(5), style.Radius(components.RadiusControl), style.Background(pal.SurfaceMuted), style.Align(style.Center)).
												Children(func() {
													ui.Icon(icons.branch).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
													ui.Text(repo.BaseBranch).
														Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextSecondary), style.SingleLine(true))
												})
										}
									}
								} else {
									ui.Row().
										Style(style.Padding(4, 9), style.Gap(5), style.Radius(components.RadiusControl), style.Background(pal.SurfaceMuted), style.Align(style.Center)).
										Children(func() {
											ui.Icon(icons.chatIcon).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
											ui.Text(a.t("blank.quickChatPill")).Style(style.FontSize(11), style.TextColor(pal.TextSecondary), style.SingleLine(true))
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
											if effectiveMode == NewSessionQuick {
												workDir = ""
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

							ui.Dynamic(func() {
								if model.Provider == "" {
									return
								}
								hasDraft := strings.TrimSpace(promptSig.Get()) != "" || len(tab.Attachments) > 0 || len(tab.QuotedRefs) > 0 || len(tab.MentionChips) > 0
								ui.Row().Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
									a.renderComposerVoiceButton(pal, pane, tab, true, "blank-voice-"+tab.ID, area)
									components.CirclePrimaryIconButton(pal, startLabel, icons.send, !hasDraft).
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
								components.Spinner(11.5, pal.TextMuted)
								ui.Text(a.tf("chat.emptyCreating", map[string]any{"branch": t.Branch})).
									Style(style.FontSize(12), style.TextColor(pal.TextMuted), ui.LiveOpacity(components.LivePulseOpacity()))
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
						newlineHint := "⇧↵"
						if !isMacOSKeys() {
							newlineHint = "Shift+↵"
						}
						hints := []struct {
							key string
							lbl string
						}{
							{a.shortcutHint(shortcutCommandPalette), a.t("chat.emptyHintCmdK")},
							{a.shortcutHint(shortcutToggleTerminal), a.t("chat.emptyHintTerm")},
							{a.shortcutHint(shortcutToggleDiff), a.t("chat.emptyHintDiff")},
							{newlineHint, a.t("chat.emptyHintNewline")},
						}
						for _, h := range hints {
							if h.key == "" {
								continue
							}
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

func previousMessage(t *Thread, m *Message) *Message {
	if t == nil || m == nil {
		return nil
	}
	for i, cur := range t.Messages {
		if cur == m {
			if i > 0 {
				return t.Messages[i-1]
			}
			return nil
		}
	}
	return nil
}

func (a *App) renderMessage(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, m *Message) {
	c := ui.Current()
	defer a.bindRenderThread(t)()
	prev := previousMessage(t, m)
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
		imgAtts, fileAtts := splitAttachmentsByImage(m.Attachments)
		hasText := strings.TrimSpace(m.Text) != ""
		userAttrs := []style.Attr{
			style.Width(style.Fill),
			style.Align(style.End),
			style.Gap(2),
			components.ContentEnterTransition,
		}
		if prev != nil {
			if !prev.IsUser {
				// Clear breathing room above a new user turn separating it from the previous reply.
				userAttrs = append(userAttrs, style.Padding(34, 0, 0, 0))
			} else {
				userAttrs = append(userAttrs, style.Padding(10, 0, 0, 0))
			}
		}
		ui.Column().Key(m.ID).Group().Style(userAttrs...).Children(func() {
			if len(imgAtts) > 0 {
				a.renderUserMessageImageRow(pal, "msg-img-"+m.ID, imgAtts)
			}
			if len(fileAtts) > 0 || hasText {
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
						if len(fileAtts) > 0 {
							a.renderAttachmentStrip(pal, "msg-att-"+m.ID, fileAtts, false, nil)
						}
						if hasText {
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
			}
			a.renderUserActions(pal, pane, tab, t, m)
		})
		return
	}

	a.bindMessageRow(m)
	msgAttrs := []style.Attr{style.Width(style.Fill), style.Gap(10), components.ContentEnterTransition}
	if prev != nil && !prev.IsUser {
		msgAttrs = append(msgAttrs, style.Padding(16, 0, 0, 0))
	}
	msgCol := ui.Column().Key(m.ID).Group().Style(msgAttrs...)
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
				return a.prose == b.prose && a.end == b.end && a.card == b.card && a.compaction == b.compaction &&
					a.question == b.question && a.afterQuestion == b.afterQuestion && slices.Equal(a.items, b.items)
			})
		})

		liveFallbackStart := a.sidebarNow()
		ui.Show(func() bool { return len(groups.Get()) > 0 }, func() {
			ui.Dynamic(func() {
				_ = a.sig.chatRev.Get()
				_ = doneSig.Get()
				_ = a.sig.locale.Get()
				a.renderWorkStatus(pal, pane, t, m, liveFallbackStart, false, nil)
			})
		}, func() {
			ui.Show(func() bool {
				a.trackChat(&m.activityRev)
				_ = doneSig.Get()
				return m.ThinkingLive || m.Reasoning != nil || m.Tools != nil || strings.TrimSpace(m.WorkDuration) != ""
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
			if g.compaction != nil {
				return "compaction-" + g.compaction.ID
			}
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
					markdown.View(formatMarkdownLinks(text, t.WorktreePath, false), a.messageMarkdownOptions(&a.MarkdownOpts, pane, t, m.ID)).
						Style(style.FontWeight(components.WeightRegular))
				}
			})
			if g.Peek().compaction != nil {
				ui.Row().Role(ui.RoleStatus).Style(
					style.Width(style.Fill), style.Align(style.Center), style.Gap(7), style.Padding(3, 8, 3, 2),
				).Children(func() {
					ui.Icon(icons.workStatus).Style(style.FontSize(13.5), style.TextColor(pal.TextMuted), style.NoShrink(true))
					ui.Text(func() string {
						_ = a.sig.locale.Get()
						return a.t("chat.statusContextCompacted")
					}).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.SingleLine(true), style.MinWidth(0))
				})
				return
			}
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
				return g.Get().items[0].Browser != nil
			}, func() {
				ui.Dynamic(func() {
					a.trackChat(&m.activityRev)
					_ = a.sig.locale.Get()
					_ = doneSig.Get()
					gs := groups.Get()
					current := g.Get()
					live := m.ThinkingLive && !m.activityComplete && len(gs) > 0 && len(gs[len(gs)-1].items) > 0 && gs[len(gs)-1].items[0] == current.items[0] && len(strings.TrimSpace(m.Text[min(len(m.Text), current.end):])) == 0
					a.renderBrowserCard(pal, pane, tab, t, m, current.items, live)
				})
			}, func() {
				ui.Show(func() bool {
					a.trackChat(&m.activityRev)
					return len(m.topLevelTools(g.Get().items)) != 0
				}, func() {
					a.renderActivityGroup(pal, pane, t, m, g, groups)
				})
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
			return a.formatMessageDisplayMarkdown(m, tail.Get(), t.WorktreePath, !doneSig.Get())
		}, doneSig, a.messageMarkdownOptions(&a.MarkdownOpts, pane, t, m.ID))
		body.Style(style.FontWeight(components.WeightRegular)).Hidden(func() bool { return strings.TrimSpace(tail.Get()) == "" })

		inlineQuestion := ui.NewMemo(func() bool {
			entries := groups.Get()
			return len(entries) > 0 && entries[len(entries)-1].afterQuestion
		})
		ui.Dynamic(func() {
			a.trackChat(&t.turnRev)
			_ = a.sig.locale.Get()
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
				markdown.View(formatMarkdownLinks(afterText, wt, false), a.messageMarkdownOptions(&a.MarkdownOpts, pane, t, m.ID)).Style(style.FontWeight(components.WeightRegular))
			}
		})

		ui.Dynamic(func() {
			_ = textSig.Get()
			_ = a.sig.localImageRev.Get()
			_ = a.sig.locale.Get()
			defer a.bindRenderThread(t)()
			a.renderMessageImageGallery(pal, t, m, displayMessageText(t, m))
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
			_, qCard, _ := resolveMessageQuestions(t, m, displayText)
			isLast := len(t.Messages) > 0 && t.Messages[len(t.Messages)-1] == m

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
					style.Wrap(true),
					style.Align(style.Center),
					style.Opacity(0.62),
					style.GroupHover(style.Opacity(1)),
					style.Hover(style.Opacity(1)),
					components.HoverTransition,
				)
				// The stream can keep revealing wrapped lines after the agent has finished.
				actions.Hidden(func() bool { return !body.Revealed().Get() })
				actions.Children(func() {
					copyKey := "msg-copy-" + m.ID
					components.CopyButton(pal, "copy-msg-"+m.ID, a.t("chat.copyResponse"), a.t("common.copied"),
						icons.copyIcon, icons.check, a.isCopied(copyKey), components.CopyButtonSubtle).
						OnClick(func() {
							c.WriteClipboard(displayText)
							a.markCopied(copyKey)
						})

					if !t.IsDemo && t.RepoID != "" && !m.ThinkingLive && displayText != "" {
						label := a.t("rules.saveAs")
						components.IconButton(pal, label, icons.listChecks, false).Key("rule-from-" + pane.ID + "-" + m.ID).Tooltip(label).OnClick(func() { a.openRules(tab, t, m.ID, displayText) })
					}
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
					a.renderAssistantFooterMeta(pal, t, m, true)
				})
			}
			if !m.ThinkingLive && !hasText {
				a.renderAssistantFooterMeta(pal, t, m, false)
			}
			if !m.ThinkingLive && m.recovery != nil && !m.recovery.Pending {
				a.renderRecoveryCard(pal, pane, tab, t, m)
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

			if a.DisableNextPrompt && tab.edit == nil && isLast && !m.ThinkingLive && len(m.Suggestions) > 0 && t != nil && t.Status != StatusRunning {
				renderPromptChoices(pal, pane, tab, m.ID, m.Suggestions, func(sug string) {
					if !a.DisableNextPrompt || !a.emptyForPrompt(tab, t) || pane.currentTab() != tab {
						return
					}
					a.focusPane(pane)
					tab.ComposerInput = sug
					a.sendMessageInTab(pane, tab)
					a.Sync()
				})
			}
		})
		a.renderThinkingTail(pal, t, m, body.Revealed())
	})
}

func renderPromptChoices(pal components.Palette, pane *ChatPane, tab *ChatTab, messageID string, choices []string, onChoose func(string)) {
	ui.Row().Key("sug-"+pane.ID+"-"+tab.ID+"-"+messageID).Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true), style.Padding(4, 0, 0, 0)).Children(func() {
		for idx, raw := range choices {
			sug := strings.TrimSpace(raw)
			if sug == "" {
				continue
			}
			btn := ui.ButtonBase().Key(fmt.Sprintf("sug-btn-%s-%s-%s-%d", pane.ID, tab.ID, messageID, idx)).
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
				OnClick(func() { onChoose(sug) })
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
	if busy, _ := threadActiveRun(t); busy {
		return
	}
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
					a.dispatchQueuedMessage(tab, t, QueuedMessage{Text: user.Text, Attachments: user.Attachments, handoff: last.handoff, retryOf: executionID(t, last)})
					break
				}
			}
			a.Sync()
		}
		return
	}
	tab.ComposerInput = prompt
	a.sendMessageAttempt(pane, tab, executionID(t, t.Messages[len(t.Messages)-1]))
	a.Sync()
}

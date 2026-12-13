package mycodeui

import (
	"path/filepath"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/i18n"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// LangPickerState tracks the floating multi-language selector popover shared by
// the top-bar language trigger and Settings -> General -> Language.
type LangPickerState struct {
	Open   bool
	Anchor ui.Rect
}

type sessionMenuState struct {
	threadID string
	anchor   ui.Rect
}

func (a *App) openSessionMenu(threadID string, anchor ui.Rect) {
	a.closeTabContextMenu()
	a.closeRepoMenu()
	a.sessionMenu = sessionMenuState{threadID: threadID, anchor: anchor}
	a.markOverlays()
}

func (a *App) closeSessionMenu() {
	if a.sessionMenu.threadID != "" {
		a.sessionMenu = sessionMenuState{}
		a.markOverlays()
	}
}

func (a *App) renderSessionMenu(pal components.Palette) {
	ui.Dynamic(func() {
		a.sig.overlayRev.Get()
		menu := a.sessionMenu
		if menu.threadID == "" {
			return
		}
		th := a.threadByID(menu.threadID)
		if th == nil {
			return
		}
		const (
			width  float32 = 220
			height float32 = 84
		)
		x, y := components.ClampPosition(menu.anchor.X+12, menu.anchor.Y+menu.anchor.H+4, width, height, 12, a.currentWinBounds())
		components.MenuBackdrop("session-menu-backdrop", 90, a.closeSessionMenu)
		components.MenuCard(pal, "session-menu-card", x, y, width, 100).Children(func() {
			ui.DynamicOn(th.watchUnread, func(unread bool) {
				readKey := "menu.markUnread"
				readIcon := icons.unreadDot
				if unread {
					readKey = "menu.markRead"
					readIcon = icons.check
				}
				components.MenuItem(pal, "session-menu-read-"+th.ID, readIcon, a.t(readKey), "", nil).OnClick(func() {
					a.setThreadUnread(th, !unread)
					a.closeSessionMenu()
				})
			})
			components.MenuItem(pal, "session-menu-fork-"+th.ID, icons.branch, a.t("menu.fork"), "", nil).OnClick(func() {
				a.closeSessionMenu()
				a.forkThreadToNewTab(a.focusedPane(), th)
			})
		})
	})
}

const (
	tabMenuWidth    float32 = 268
	tabSubmenuWidth float32 = 148
	tabMenuEstH     float32 = 344
)

// renderTabContextMenu mounts the floating tab right-click menu, its optional
// 4-direction split submenu, and the workspace modals above the workspace.
func (a *App) renderTabContextMenu(pal components.Palette) {
	a.renderTabMenuOverlay(pal)
	a.renderRenameModal(pal)
	a.renderConfirmDeleteModal(pal)
	a.renderReviewModal(pal)
	a.renderHandoffDialog(pal)
	a.renderCommitModal(pal)
	a.renderNewWorktreeModal(pal)
	a.renderCreateProjectModal(pal)
	a.renderFolderImportModal(pal)
	a.renderMobileQRModal(pal)
}

func (a *App) renderTabMenuOverlay(pal components.Palette) {
	c := ui.Current()
	ui.Show(func() bool { return a.sig.tabMenuOpen.Get() }, func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			pane, tabIdx, tab := a.findPaneAndTab(a.TabMenu.PaneID, a.TabMenu.TabID)
			if pane == nil || tab == nil {
				return
			}
			winBounds := a.currentWinBounds()
			locale := a.lang()
			menuX, menuY := components.ClampPosition(a.TabMenu.X, a.TabMenu.Y, tabMenuWidth, tabMenuEstH, 12, winBounds)

			components.MenuBackdrop("tab-menu-backdrop", 90, func() {
				a.closeTabContextMenu()
				a.markOverlays()
			})

			hideSub := func() {
				a.TabMenu.ShowSplitSubmenu = false
				a.sig.tabMenuSubmenu.Set(false)
			}

			components.MenuCard(pal, "tab-menu-card", menuX, menuY, tabMenuWidth, 100).Children(func() {
				components.MenuSubmenuTrigger(pal, "menu-split", icons.split, icons.chevronR, a.t("menu.moveToSplit"), a.sig.tabMenuSubmenu)

				components.MenuDivider(pal)

				pinLabel := a.t("menu.pin")
				if tab.Pinned {
					pinLabel = a.t("menu.unpin")
				}
				components.MenuItem(pal, "menu-pin", icons.pin, pinLabel, "", hideSub).OnClick(func() {
					a.togglePinTab(pane, tabIdx)
					a.closeTabContextMenu()
					a.markTabs()
					a.markOverlays()
				})

				components.MenuItem(pal, "menu-copy-id", icons.copyIcon, a.t("menu.copyID"), "", hideSub).OnClick(func() {
					copyVal := tab.ID
					if tab.ThreadID != "" {
						copyVal = tab.ThreadID
					}
					c.WriteClipboard(copyVal)
					a.closeTabContextMenu()
					a.markOverlays()
					c.Toast(a.tf("toast.copiedID", map[string]any{"id": copyVal}))
				})

				components.MenuDivider(pal)

				components.MenuItem(pal, "menu-close", icons.closeX, a.t("menu.close"), "⌘W", hideSub).OnClick(func() {
					a.closeTab(pane, tabIdx)
					a.closeTabContextMenu()
					a.markPanes()
					a.markOverlays()
				})

				components.MenuItem(pal, "menu-close-others", icons.closeOthers, a.t("menu.closeOthers"), "", hideSub).OnClick(func() {
					a.closeOtherTabs(pane, tabIdx)
					a.closeTabContextMenu()
					a.markTabs()
					a.markOverlays()
				})

				components.MenuDivider(pal)

				components.MenuItem(pal, "menu-rename", icons.edit, a.t("menu.rename"), "⌘R", hideSub).OnClick(func() {
					a.startRenameTab(locale, pane, tab)
					a.markOverlays()
				})

				if tab.ThreadID != "" {
					if th := a.threadByID(tab.ThreadID); th != nil {
						ui.DynamicOn(th.watchUnread, func(unread bool) {
							key := "menu.markUnread"
							readIcon := icons.unreadDot
							if unread {
								key = "menu.markRead"
								readIcon = icons.check
							}
							components.MenuItem(pal, "menu-read-state", readIcon, a.t(key), "", hideSub).OnClick(func() {
								a.setThreadUnread(th, !unread)
								a.closeTabContextMenu()
								a.markOverlays()
							})
						})
						if th.canFork() {
							components.MenuItem(pal, "menu-fork", icons.branch, a.t("menu.fork"), "", hideSub).OnClick(func() {
								a.closeTabContextMenu()
								a.forkThreadToNewTab(pane, th)
								a.markOverlays()
							})
						}
					}
				}

				components.ColorSwatches(pal, a.t("menu.tabColor"), localizedTabColors(locale), func() int { return tab.ColorIdx }, icons.noColor, func(picked int) {
					tab.ColorIdx = picked
					a.closeTabContextMenu()
					a.markTabs()
					a.markOverlays()
				})
			})

			ui.Show(func() bool { return a.sig.tabMenuSubmenu.Get() }, func() {
				subX := menuX + tabMenuWidth + 4
				if winBounds.W > 0 && subX+tabSubmenuWidth+8 > winBounds.W {
					subX = max(8, menuX-tabSubmenuWidth-4)
				}
				components.MenuCard(pal, "tab-menu-submenu", subX, menuY, tabSubmenuWidth, 105).Children(func() {
					type dirItem struct {
						key   string
						label string
						icon  *ui.SVG
						dir   SplitDirection
					}
					dirs := []dirItem{
						{"split-right", a.t("menu.splitRight"), icons.arrowRight, SplitRight},
						{"split-left", a.t("menu.splitLeft"), icons.arrowLeft, SplitLeft},
						{"split-down", a.t("menu.splitDown"), icons.arrowDown, SplitDown},
						{"split-up", a.t("menu.splitUp"), icons.arrowUp, SplitUp},
					}
					for _, item := range dirs {
						d := item
						aria := a.tf("menu.splitAriaPrefix", map[string]any{"dir": d.label})
						row := ui.ButtonBase().Key(d.key).Label(aria).Style(
							s.Width(s.Fill),
							s.Padding(7, 10),
							s.Radius(9),
							s.Gap(10),
							s.Align(s.Center),
							s.Justify(s.Start),
							s.Cursor(s.CursorPointer),
							s.Hover(s.Background(pal.SurfaceHover)),
							components.HoverTransition,
						).OnClick(func() {
							a.moveTabToSplit(pane, tabIdx, d.dir)
							a.closeTabContextMenu()
							a.markPanes()
							a.markOverlays()
						})
						row.Children(func() {
							ui.Icon(d.icon).Style(s.FontSize(13), s.TextColor(pal.TextSecondary))
							ui.Text(d.label).Style(s.FontSize(13), s.TextColor(pal.Text), s.SingleLine(true))
						})
					}
				})
			})
		})
	})
}

func (a *App) renderRenameModal(pal components.Palette) {
	components.Modal(pal, a.sig.renameOpen, 360, a.t("rename.title"), func() {
		submitRename := func() {
			a.RenameTab.Draft = strings.TrimSpace(a.sig.renameDraft.Peek())
			a.commitRenameTab()
			a.markTabs()
			a.markOverlays()
		}
		components.TextField(pal, "rename-tab-input", a.sig.renameDraft, a.t("rename.placeholder")).
			OnSubmit(submitRename).
			AutoFocus()

		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
			components.SecondaryButton(pal, a.t("rename.cancel"), nil).OnClick(func() {
				a.RenameTab.Open = false
				a.markOverlays()
			})
			components.PrimaryButton(pal, a.t("rename.save"), nil).OnClick(submitRename)
		})
	})
}

func (a *App) renderConfirmDeleteModal(pal components.Palette) {
	components.Modal(pal, a.sig.confirmDeleteOpen, 400, a.t("confirm.deleteWorktreeTitle"), func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			state := a.ConfirmDelete
			branch := state.Branch
			if state.Inspection.Branch != "" {
				branch = state.Inspection.Branch
			}
			ui.Text(a.tf("confirm.deleteWorktreeBody", map[string]any{"branch": branch})).
				Style(s.FontSize(12), s.TextColor(pal.TextSecondary))

			if a.ConfirmDelete.WorktreePath != "" {
				components.Inset(pal).Style(s.Padding(8, 10)).Children(func() {
					ui.Text(a.ConfirmDelete.WorktreePath).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted))
				})
			}
			var detail string
			tone := pal.TextSecondary
			hasIgnored := state.Inspection.Ignored > 0
			switch {
			case state.Removing:
				detail = a.t("confirm.worktreeRemoving")
			case state.Checking:
				detail = a.t("confirm.worktreeChecking")
			case state.Err != nil:
				detail, tone = a.worktreeRemovalError(state.Err), pal.Danger
			case state.Inspection.DetachedAtRisk:
				detail, tone = a.t("confirm.worktreeDetached"), pal.Warning
			case state.Inspection.Uncommitted > 0:
				detail, tone = a.tf("confirm.worktreeDirty", map[string]any{"count": state.Inspection.Uncommitted}), pal.Warning
			case hasIgnored:
				detail, tone = a.tf("confirm.worktreeIgnored", map[string]any{"count": state.Inspection.Ignored}), pal.Warning
			case state.Inspection.Unmerged > 0:
				detail = a.tf("confirm.worktreeUnmerged", map[string]any{"count": state.Inspection.Unmerged})
			case state.Inspection.PreserveBranch:
				detail = a.t("confirm.worktreeUnknownBase")
			}
			if detail != "" {
				ui.Text(detail).Style(s.FontSize(12), s.TextColor(tone))
			}
			if state.Removing {
				return
			}

			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
				components.SecondaryButton(pal, a.t("rename.cancel"), nil).OnClick(func() {
					a.ConfirmDelete.Open = false
					a.markOverlays()
				})
				if state.Checking {
					return
				}
				blocked := state.Err != nil || state.Inspection.DetachedAtRisk || state.Inspection.Uncommitted > 0
				if blocked || hasIgnored {
					refreshButton := components.SecondaryButton
					if blocked {
						refreshButton = components.PrimaryButton
					}
					refreshButton(pal, a.t("confirm.worktreeRefresh"), nil).Key("refresh-del-wt").OnClick(func() {
						a.inspectWorktreeRemoval(a.threadByID(state.ThreadID))
						a.markOverlays()
					})
				}
				if blocked {
					return
				}
				label := a.t("confirm.deleteAction")
				if hasIgnored {
					label = a.t("confirm.worktreeDeleteAnyway")
				}
				delBtn := ui.ButtonBase().Key("confirm-del-wt").Label(label).Style(
					s.Padding(7, 14),
					s.Radius(components.RadiusControl),
					s.Background(pal.Danger),
					s.Cursor(s.CursorPointer),
				).OnClick(func() { a.confirmWorktreeRemoval(hasIgnored) })
				delBtn.Children(func() {
					ui.Text(label).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.DangerText), s.SingleLine(true))
				})
			})
		})
	})
}

func (a *App) renderMobileQRModal(pal components.Palette) {
	c := ui.Current()
	components.Modal(pal, a.sig.mobileQRModalOpen, 380, a.t("settings.general.mobileSyncQRTitle"), func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			a.sig.settingsRev.Get()

			hintKey := "settings.general.mobileSyncQRHint"
			if relay := a.RemoteRelayURL(); relay != "" && a.RemotePairingURL() == relay {
				hintKey = "settings.general.mobileSyncQRHintRelay"
			} else if custom := a.RemoteCustomURL(); custom != "" && a.RemotePairingURL() == custom {
				hintKey = "settings.remote.mobileSyncQRHintCustom"
			} else if ts := a.RemoteTailscaleURL(); ts != "" && a.RemotePairingURL() == ts {
				hintKey = "settings.general.mobileSyncQRHintTailscale"
			}
			ui.Text(a.t(hintKey)).
				Style(s.FontSize(12), s.TextColor(pal.TextSecondary))

			// Render the QR code on an explicit pure-white matte card so iOS camera
			// scanning stays reliable in both Light and Dark desktop themes.
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(6, 0)).Children(func() {
				ui.Box().Style(
					s.Padding(14),
					s.Radius(14),
					s.Background(s.Hex("#FFFFFF")),
					s.BorderWidth(1),
					s.BorderColor(pal.Border),
				).Children(func() {
					if qr := a.RemoteQRSVG(); qr != nil {
						ui.Image(qr).Style(s.Width(204), s.Height(204), s.NoShrink(true))
					}
				})
			})

			components.Inset(pal).Style(s.Width(s.Fill), s.Padding(10, 12)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(a.RemotePairingURL()).Style(
							s.Font(pal.EffectiveMonoFont()),
							s.FontSize(11),
							s.TextColor(pal.TextSecondary),
							s.SingleLine(true),
							s.Grow(1),
							s.MinWidth(0),
						)
						ui.Text(a.RemotePairingCode()).Style(
							s.Font(pal.EffectiveMonoFont()),
							s.FontSize(13),
							s.FontWeight(components.WeightMedium),
							s.TextColor(pal.Text),
							s.SingleLine(true),
						)
					})
					a.renderMobileSyncNetworkRow(pal, "mobile-qr-net", true)
				})
			})

			ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					components.SecondaryButton(pal, a.t("settings.general.mobileSyncNewCode"), icons.refresh).Key("mobile-qr-newcode").OnClick(func() {
						a.RegenerateRemotePairingCode()
					})
					components.SecondaryButton(pal, a.t("settings.general.mobileSyncCopy"), icons.copyIcon).Key("mobile-qr-copy").OnClick(func() {
						c.WriteClipboard(a.RemotePairingURL())
						c.Toast(a.RemotePairingURL())
					})
				})
				components.PrimaryButton(pal, a.t("settings.general.mobileSyncClose"), nil).Key("mobile-qr-close").OnClick(func() {
					a.MobileQRModalOpen = false
					a.markOverlays()
				})
			})
		})
	})
}

func (a *App) renderCommitModal(pal components.Palette) {
	components.Modal(pal, a.sig.commitOpen, 430, a.t("commit.title"), func() {
		submitCommit := func() {
			th := a.threadByID(a.CommitModal.ThreadID)
			msg := a.sig.commitMsg.Peek()
			push := a.CommitModal.Push
			a.CommitModal.Message = msg
			a.CommitModal.Open = false
			a.commitAndPushThread(th, msg, push)
			a.Sync()
		}

		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Icon(icons.branch).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					ui.Text(a.CommitModal.Branch).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
				})
				ui.Text(a.tf("commit.fileCount", map[string]any{"count": a.CommitModal.FileCount})).
					Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
			})
		})

		components.TextField(pal, "commit-msg-input", a.sig.commitMsg, a.t("commit.placeholder")).
			OnSubmit(submitCommit).
			AutoFocus()

		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			toggleRow := ui.ButtonBase().Key("commit-push-row").Label(a.t("commit.pushToggle")).Style(
				s.Width(s.Fill),
				s.Padding(6, 4),
				s.Radius(8),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(10),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).OnClick(func() {
				a.CommitModal.Push = !a.CommitModal.Push
				a.markOverlays()
			})
			toggleRow.Children(func() {
				ui.Text(a.t("commit.pushToggle")).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.SingleLine(true))
				trackBg := pal.ControlTrack
				justify := s.Start
				thumb := pal.ControlThumb
				if a.CommitModal.Push {
					trackBg = pal.PrimaryBg
					justify = s.End
					thumb = pal.ControlThumbOn
				}
				ui.Row().Style(
					s.Width(34),
					s.Height(20),
					s.Padding(2),
					s.Radius(components.RadiusPill),
					s.Background(trackBg),
					s.Align(s.Center),
					s.Justify(justify),
					s.NoShrink(true),
				).Children(func() {
					ui.Box().Style(s.Width(16), s.Height(16), s.Radius(components.RadiusPill), s.Background(thumb))
				})
			})

			ctaLabel := a.t("commit.onlyCommit")
			if a.CommitModal.Push {
				ctaLabel = a.t("commit.commitAndPush")
			}

			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
				components.SecondaryButton(pal, a.t("rename.cancel"), nil).OnClick(func() {
					a.CommitModal.Open = false
					a.markOverlays()
				})
				components.PrimaryButton(pal, ctaLabel, nil).OnClick(submitCommit)
			})
		})
	})
}

func (a *App) renderNewWorktreeModal(pal components.Palette) {
	components.Modal(pal, a.sig.newWorktreeOpen, 468, a.t("newWorktree.title"), func() {
		submitModal := func(openTUI bool) {
			repo := a.repoByID(a.NewWorktree.RepoID)
			if repo == nil {
				a.NewWorktree.Open = false
				a.markOverlays()
				return
			}
			a.NewWorktree.BranchName = a.sig.newWorktreeBranch.Peek()
			a.submitNewWorktreeModal(*repo, openTUI)
			a.Sync()
		}

		ui.Shortcut(ui.Cmd, ui.KeyEnter, func() {
			if a.NewWorktree.Provider != "" {
				submitModal(true)
			}
		})

		// Target repo badge + New Worktree / Main Directory mode switcher (Git repos only).
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			repo := a.repoByID(a.NewWorktree.RepoID)
			if repo == nil {
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Icon(icons.folder).Style(s.FontSize(13), s.TextColor(pal.TextMuted))
					ui.Text(repo.Name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				})
				if repo.NonGit {
					badgeLbl := a.t("sidebar.folderBadge")
					if repo.isMultiRepo() {
						badgeLbl = a.tf("sidebar.multiRepoBadge", map[string]any{"count": len(repo.SubRepos)})
					}
					components.Badge(pal.SurfaceMuted, pal.TextMuted, badgeLbl)
					return
				}
				modeSig := ui.NewSignal(a.NewWorktree.TargetMode)
				ui.Watch(modeSig.Get, func(mode, _ int) {
					if mode != a.NewWorktree.TargetMode {
						a.NewWorktree.TargetMode = mode
						if mode == 1 {
							a.NewWorktree.BranchDropOpen = false
						}
						a.markOverlays()
					}
				})
				ui.Box().Key("nw-target-mode").Children(func() {
					components.Segmented(pal, modeSig, false,
						a.t("newWorktree.modeWorktree"),
						a.t("newWorktree.modeMainRepo"),
					)
				})
			})
		})

		// Branch name input (retained while modal is open in worktree mode so typing never resets focus).
		ui.Show(func() bool {
			a.sig.overlayRev.Get()
			repo := a.repoByID(a.NewWorktree.RepoID)
			return repo != nil && !repo.NonGit && a.NewWorktree.TargetMode == 0
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				ui.Text(a.t("newWorktree.branchLabel")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
				components.TextField(pal, "new-wt-branch-input", a.sig.newWorktreeBranch, a.t("newWorktree.branchPlaceholder")).
					OnSubmit(func() { submitModal(false) }).
					AutoFocus()
			})
		})

		// Dynamic triggers & footer.
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			repo := a.repoByID(a.NewWorktree.RepoID)
			if repo == nil {
				return
			}
			if !repo.NonGit {
				branches := a.repoBranches(*repo)
				if a.NewWorktree.BaseBranch == "" && len(branches) > 0 {
					a.NewWorktree.BaseBranch = branches[0]
				}
			}
			agents := a.selectableAgents()
			if !a.canSelectAgent(a.NewWorktree.Provider) {
				prov := a.preferredAgent(agents).Provider
				a.NewWorktree.Provider = prov
				a.NewWorktree.ServiceTier = ""
				a.NewWorktree.ModelID = a.defaultModelIDFor(prov)
				a.NewWorktree.Effort = a.defaultEffortFor(prov)
				a.NewWorktree.ModelSearch = ""
				if prov == "" {
					a.NewWorktree.AgentDropOpen = false
				}
			}
			prov := a.NewWorktree.Provider

			if repo.NonGit || a.NewWorktree.TargetMode == 1 {
				components.Inset(pal).Style(s.Padding(10, 12), s.Gap(5)).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Icon(icons.folder).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						ui.Text(repo.Path).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
					})
					hintText := a.tf("newWorktree.mainDirHint", map[string]any{"branch": repo.BaseBranch})
					if repo.isMultiRepo() {
						hintText = a.tf("newWorktree.multiRepoHint", map[string]any{"count": len(repo.SubRepos)})
					} else if repo.NonGit {
						hintText = a.t("newWorktree.folderHint")
					}
					ui.Text(hintText).Style(s.FontSize(11.5), s.TextColor(pal.TextSecondary))
				})
			} else {
				// Base branch trigger.
				ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
					ui.Text(a.t("newWorktree.baseBranchLabel")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
					brAttrs := []s.Attr{
						s.Width(s.Fill),
						s.Padding(8, 11),
						s.Radius(components.RadiusControl),
						s.Background(pal.Surface),
						s.BorderWidth(1),
						s.Justify(s.SpaceBetween),
						s.Align(s.Center),
						s.Gap(8),
						s.Cursor(s.CursorPointer),
						components.HoverTransition,
					}
					if a.NewWorktree.BranchDropOpen {
						brAttrs = append(brAttrs, s.BorderColor(pal.BorderStrong))
					} else {
						brAttrs = append(brAttrs, s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover)))
					}
					var brTrig ui.Element
					brTrig = ui.ButtonBase().Key("nw-branch-trig").
						Label(a.t("newWorktree.baseBranchLabel") + " " + a.NewWorktree.BaseBranch).
						Style(brAttrs...).
						OnClick(func() {
							if b := brTrig.Bounds(); b.W > 0 {
								a.NewWorktree.BranchAnchor = b
							}
							a.NewWorktree.BranchDropOpen = !a.NewWorktree.BranchDropOpen
							if a.NewWorktree.BranchDropOpen {
								a.NewWorktree.AgentDropOpen = false
							}
							a.markOverlays()
						})
					brTrig.Children(func() {
						ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Icon(icons.branch).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
							ui.Text(a.NewWorktree.BaseBranch).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
						})
						ui.Icon(icons.chevronD).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					})
				})
			}

			// Agent & Model trigger.
			ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				ui.Text(a.t("newWorktree.agentLabel")).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted))
				if prov == "" {
					a.renderAgentUnavailable(pal, "")
					return
				}

				summaryModel := a.composerModelLabel(prov, a.NewWorktree.ModelID, a.NewWorktree.Effort, false) + a.speedSuffix(a.NewWorktree.ServiceTier)
				agAttrs := []s.Attr{
					s.Width(s.Fill),
					s.Padding(8, 11),
					s.Radius(components.RadiusControl),
					s.Background(pal.Surface),
					s.BorderWidth(1),
					s.Justify(s.SpaceBetween),
					s.Align(s.Center),
					s.Gap(8),
					s.Cursor(s.CursorPointer),
					components.HoverTransition,
				}
				if a.NewWorktree.AgentDropOpen {
					agAttrs = append(agAttrs, s.BorderColor(pal.BorderStrong))
				} else {
					agAttrs = append(agAttrs, s.BorderColor(pal.Border), s.Hover(s.Background(pal.SurfaceHover)))
				}
				var agentTrig ui.Element
				agentTrig = ui.ButtonBase().Key("nw-agent-trig").
					Label(a.t("newWorktree.agentLabel") + " " + summaryModel).
					Style(agAttrs...).
					OnClick(func() {
						if b := agentTrig.Bounds(); b.W > 0 {
							a.NewWorktree.AgentAnchor = b
						}
						a.NewWorktree.AgentDropOpen = !a.NewWorktree.AgentDropOpen
						if a.NewWorktree.AgentDropOpen {
							a.NewWorktree.BranchDropOpen = false
							a.refreshWorkspaceModelsAsync(prov, expandHome(repo.Path))
						}
						a.markOverlays()
					})
				agentTrig.Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
						a.renderProviderIcon(prov, 15, pal)
						ui.Text(a.providerDisplayName(prov)).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
						if detail := strings.TrimPrefix(summaryModel, a.providerDisplayName(prov)); strings.TrimSpace(detail) != "" {
							ui.Text(strings.TrimSpace(detail)).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
						}
					})
					ui.Icon(icons.chevronD).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				})
			})

			// Dual Orca-style action footer: "以终端方式打开" | "以聊天方式打开".
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
				tuiBtn := ui.ButtonBase().Key("nw-open-tui").
					Disabled(prov == "").
					Label(a.t("newWorktree.openTUI")).
					Style(
						s.Grow(1),
						s.Padding(8, 12),
						s.Radius(components.RadiusControl),
						s.Background(pal.Surface),
						s.BorderWidth(1),
						s.BorderColor(pal.Border),
						s.Justify(s.SpaceBetween),
						s.Align(s.Center),
						s.Gap(8),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.SurfaceMuted), s.BorderColor(pal.BorderStrong)),
						components.HoverTransition,
					).
					OnClick(func() { submitModal(true) })
				tuiBtn.Children(func() {
					ui.Row().Style(s.Gap(7), s.Align(s.Center)).Children(func() {
						ui.Icon(icons.terminal).Style(s.FontSize(13), s.TextColor(pal.TextSecondary))
						ui.Text(a.t("newWorktree.openTUI")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					})
					ui.Text("⌘↵").Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
				})

				chatBtn := ui.ButtonBase().Key("nw-open-chat").
					Label(a.t("newWorktree.openChat")).
					Style(
						s.Grow(1),
						s.Padding(8, 12),
						s.Radius(components.RadiusControl),
						s.Background(pal.PrimaryBg),
						s.Justify(s.SpaceBetween),
						s.Align(s.Center),
						s.Gap(8),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.PrimaryBg.Alpha(0.88))),
						components.HoverTransition,
					).
					OnClick(func() { submitModal(false) })
				chatBtn.Children(func() {
					ui.Row().Style(s.Gap(7), s.Align(s.Center)).Children(func() {
						ui.Icon(icons.chatIcon).Style(s.FontSize(13), s.TextColor(pal.PrimaryText))
						ui.Text(a.t("newWorktree.openChat")).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.PrimaryText), s.SingleLine(true))
					})
					ui.Text("↵").Style(s.FontSize(11), s.TextColor(pal.PrimaryText.Alpha(0.75)), s.SingleLine(true))
				})
			})
		})
	})

	// Floating Branch / Agent dropdown overlay above the modal's DialogBase focus scope.
	dropMode := func() string {
		a.sig.overlayRev.Get()
		if !a.sig.newWorktreeOpen.Get() {
			return ""
		}
		if a.NewWorktree.BranchDropOpen {
			return "branch"
		}
		if a.NewWorktree.AgentDropOpen {
			return "agent"
		}
		return ""
	}
	ui.DynamicOn(dropMode, func(mode string) {
		if mode == "" {
			return
		}
		repo := a.repoByID(a.NewWorktree.RepoID)
		if repo == nil {
			return
		}
		winBounds := a.currentWinBounds()
		dismissDrops := func() {
			a.NewWorktree.BranchDropOpen = false
			a.NewWorktree.AgentDropOpen = false
			a.markOverlays()
		}

		ui.Overlay(func() {
			popLayer := ui.Box().Key("nw-pop-modal").Modal().
				OverlayShortcut(0, ui.KeyEscape, dismissDrops).
				Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(110))
			popLayer.Children(func() {
				components.MenuBackdrop("nw-pop-backdrop", 110, dismissDrops).Label("Dismiss picker")

				if mode == "branch" {
					branches := a.repoBranches(*repo)
					anchor := a.NewWorktree.BranchAnchor
					cardW := max(anchor.W, float32(432))
					const estH float32 = 210
					px, py := components.ClampPosition(anchor.X, anchor.Y+anchor.H+6, cardW, estH, 12, winBounds)
					ui.Column().Key("nw-branch-drop").Style(
						s.Position(s.Absolute),
						s.Left(px),
						s.Top(py),
						s.Width(cardW),
						s.Radius(12),
						s.Background(pal.Surface),
						s.BorderWidth(1),
						s.BorderColor(pal.BorderStrong),
						s.Shadow(s.BoxShadow{X: 0, Y: 18, Blur: 44, Spread: 0, Color: pal.ShadowThumb}),
						s.ZIndex(111),
						s.Overflow(s.Clip),
					).Children(func() {
						ui.Row().Style(
							s.Width(s.Fill),
							s.Padding(8, 10),
							s.Gap(7),
							s.BorderColor(pal.BorderSubtle),
							s.Align(s.Center),
							s.BorderWidth(0, 0, 1, 0),
						).Children(func() {
							ui.Icon(icons.search).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
							searchLbl := a.t("newWorktree.searchBranch")
							ui.TextInputBase(a.sig.newWorktreeBranchSearch).
								Placeholder(searchLbl).
								OnSubmit(func() {
									q := strings.ToLower(strings.TrimSpace(a.sig.newWorktreeBranchSearch.Peek()))
									for _, br := range branches {
										if q == "" || strings.Contains(strings.ToLower(br), q) {
											a.NewWorktree.BaseBranch = br
											a.NewWorktree.BranchDropOpen = false
											a.NewWorktree.BranchSearch = ""
											a.rememberRepoBranch(*repo, br)
											a.markOverlays()
											return
										}
									}
								}).
								Key("nw-branch-search").
								Label(searchLbl).
								AutoFocus().
								Style(s.PlaceholderColor(pal.TextMuted), s.FontSize(12), s.TextColor(pal.Text), s.MinHeight(20), s.Grow(1))
						})
						ui.ScrollView().Key("nw-branch-scroll").Style(s.MaxHeight(168), s.Width(s.Fill), s.Padding(4)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
								ui.Dynamic(func() {
									q := strings.ToLower(strings.TrimSpace(a.sig.newWorktreeBranchSearch.Get()))
									a.sig.overlayRev.Get()
									for _, br := range branches {
										if q != "" && !strings.Contains(strings.ToLower(br), q) {
											continue
										}
										b := br
										sel := b == a.NewWorktree.BaseBranch
										rowAttrs := []s.Attr{
											s.Width(s.Fill),
											s.Padding(7, 9),
											s.Radius(8),
											s.Justify(s.SpaceBetween),
											s.Align(s.Center),
											s.Gap(8),
											s.Cursor(s.CursorPointer),
										}
										if sel {
											rowAttrs = append(rowAttrs, s.Background(pal.SurfaceMuted))
										} else {
											rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)))
										}
										row := ui.ButtonBase().Key("nw-br-" + b).Label(b).Style(rowAttrs...).OnClick(func() {
											a.NewWorktree.BaseBranch = b
											a.NewWorktree.BranchDropOpen = false
											a.NewWorktree.BranchSearch = ""
											a.rememberRepoBranch(*repo, b)
											a.markOverlays()
										})
										row.Children(func() {
											ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
												ui.Icon(icons.branch).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
												ui.Text(b).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(12), s.TextColor(pal.Text), s.SingleLine(true))
											})
											if sel {
												ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Success))
											}
										})
									}
								})
							})
						})
					})
					return
				}

				// Floating Orca-style Agent & Model selector card.
				anchor := a.NewWorktree.AgentAnchor
				cardW := max(anchor.W, float32(432))
				// The speed and effort controls can appear after model discovery.
				const estH float32 = 360
				px, py := components.ClampPosition(anchor.X, anchor.Y+anchor.H+6, cardW, estH, 12, winBounds)
				ui.Column().Key("nw-agent-card").Style(
					s.Position(s.Absolute),
					s.Left(px),
					s.Top(py),
					s.Width(cardW),
					s.Radius(12),
					s.Background(pal.Surface),
					s.BorderWidth(1),
					s.BorderColor(pal.BorderStrong),
					s.Shadow(s.BoxShadow{X: 0, Y: 20, Blur: 48, Spread: 0, Color: pal.ShadowThumb}),
					s.ZIndex(111),
					s.Overflow(s.Clip),
				).Children(func() {
					// Vendor brand icon tab bar.
					ui.Dynamic(func() {
						a.sig.overlayRev.Get()
						prov := a.NewWorktree.Provider
						agents := a.selectableAgents()
						ui.Row().Style(
							s.Width(s.Fill),
							s.Padding(6, 10, 0, 10),
							s.Gap(4),
							s.BorderColor(pal.BorderSubtle),
							s.Align(s.End),
							s.BorderWidth(0, 0, 1, 0),
						).Children(func() {
							for _, m := range agents {
								opt := m
								active := opt.Provider == prov
								tabAttrs := []s.Attr{
									s.Padding(6, 12, 8, 12),
									s.Align(s.Center),
									s.Justify(s.Center),
									s.Cursor(s.CursorPointer),
									s.Radius(8, 8, 0, 0),
									s.BorderWidth(0, 0, 2, 0),
								}
								if active {
									tabAttrs = append(tabAttrs, s.BorderColor(pal.Text))
								} else {
									tabAttrs = append(tabAttrs, s.BorderColor(s.Transparent), s.Hover(s.Background(pal.SurfaceHover)))
								}
								tab := ui.ButtonBase().Key("nw-prov-" + string(opt.Provider)).Label(opt.Name).Style(tabAttrs...).OnClick(func() {
									if !active {
										a.NewWorktree.Provider = opt.Provider
										a.NewWorktree.ServiceTier = ""
										a.NewWorktree.ModelID = a.defaultModelIDFor(opt.Provider)
										a.NewWorktree.Effort = a.defaultEffortFor(opt.Provider)
										a.NewWorktree.ModelSearch = ""
										a.rememberModelSelection(a.NewWorktree.Provider, a.NewWorktree.ModelID, a.NewWorktree.Effort, !repo.IsDemo)
										a.refreshWorkspaceModelsAsync(opt.Provider, expandHome(repo.Path))
										a.markOverlays()
									}
								})
								tab.Children(func() {
									a.renderProviderIcon(opt.Provider, 17, pal)
								})
							}
						})
					})

					// Search models + refresh row (retained so typing never resets focus).
					ui.Row().Style(
						s.Width(s.Fill),
						s.Padding(7, 10),
						s.Gap(7),
						s.BorderColor(pal.BorderSubtle),
						s.Align(s.Center),
						s.BorderWidth(0, 0, 1, 0),
					).Children(func() {
						ui.Icon(icons.search).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						searchLbl := func() string {
							_ = a.sig.overlayRev.Get()
							return a.tf("newWorktree.searchModels", map[string]any{"agent": a.providerDisplayName(a.NewWorktree.Provider)})
						}
						ui.TextInputBase(a.sig.newWorktreeModelSearch).
							Placeholder(searchLbl).
							Key("nw-model-search").
							Label(searchLbl).
							AutoFocus().
							Style(s.PlaceholderColor(pal.TextMuted), s.FontSize(12), s.TextColor(pal.Text), s.MinHeight(20), s.Grow(1))

						ui.Dynamic(func() {
							a.sig.overlayRev.Get()
							prov := a.NewWorktree.Provider
							if prov == ProviderClaude {
								return
							}
							refBtn := ui.ButtonBase().Key("nw-refresh-models").Label(a.t("newWorktree.refreshModels")).Style(
								s.Width(22),
								s.Height(22),
								s.Radius(6),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Cursor(s.CursorPointer),
								s.Hover(s.Background(pal.SurfaceHover)),
							).OnClick(func() {
								a.refreshModelsAsync(prov, expandHome(repo.Path))
							})
							refBtn.Children(func() {
								ui.Icon(icons.refresh).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
							})
						})
					})

					// Scrollable model list + effort bar.
					ui.Dynamic(func() {
						mq := strings.ToLower(strings.TrimSpace(a.sig.newWorktreeModelSearch.Get()))
						a.sig.overlayRev.Get()
						prov := a.NewWorktree.Provider
						choices := a.modelsForWorkspace(prov, expandHome(repo.Path))
						var activeChoice *agent.ModelChoice
						for i := range choices {
							if matched, _ := choices[i].MatchesModel(a.NewWorktree.ModelID, a.NewWorktree.Effort); matched {
								activeChoice = &choices[i]
								break
							}
						}

						ui.ScrollView().Key("nw-model-scroll").Style(s.MaxHeight(160), s.Width(s.Fill), s.Padding(4)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
								for _, ch := range choices {
									choice := ch
									lbl := choice.Label
									if choice.ID == "" {
										lbl = a.t("model.default")
									}
									if mq != "" && !strings.Contains(strings.ToLower(lbl), mq) && !strings.Contains(strings.ToLower(choice.ID), mq) {
										continue
									}
									matched, _ := choice.MatchesModel(a.NewWorktree.ModelID, a.NewWorktree.Effort)
									ic, icColor := a.modelIconAndColor(choice.IconKind, pal)

									rowAttrs := []s.Attr{
										s.Width(s.Fill),
										s.Padding(7, 10),
										s.Radius(8),
										s.Justify(s.SpaceBetween),
										s.Align(s.Center),
										s.Gap(8),
										s.Cursor(s.CursorPointer),
									}
									if matched {
										rowAttrs = append(rowAttrs, s.Background(pal.SurfaceMuted))
									} else {
										rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)))
									}
									row := ui.ButtonBase().Key("nw-mdl-" + string(prov) + "-" + choice.ID).Label(lbl).Style(rowAttrs...).OnClick(func() {
										if a.NewWorktree.ModelID != choice.ID {
											a.NewWorktree.ServiceTier = ""
										}
										a.NewWorktree.ModelID = choice.ID
										a.NewWorktree.Effort = choice.DefaultEffort
										a.rememberModelSelection(a.NewWorktree.Provider, a.NewWorktree.ModelID, a.NewWorktree.Effort, !repo.IsDemo)
										a.markOverlays()
									})
									row.Children(func() {
										ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
											renderBrandIcon(ic, 14, icColor)
											ui.Text(lbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
										})
										if matched {
											ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Text))
										}
									})
								}
							})
						})

						if activeChoice != nil {
							a.renderSpeedChoices(pal, "nw-speed", activeChoice.ServiceTiers, activeChoice.ConfiguredTier, a.NewWorktree.ServiceTier, func(value string) {
								a.NewWorktree.ServiceTier = value
								a.markOverlays()
							})
						}
						// Inline Thinking Effort bar (默认 | Low | Med | High | XHigh).
						if activeChoice != nil && len(activeChoice.Efforts) > 0 {
							ui.Row().Style(
								s.Width(s.Fill),
								s.Padding(7, 10),
								s.Gap(6),
								s.BorderColor(pal.BorderSubtle),
								s.Align(s.Center),
								s.BorderWidth(1, 0, 0, 0),
							).Children(func() {
								_, curEff := activeChoice.MatchesModel(a.NewWorktree.ModelID, a.NewWorktree.Effort)
								effBtn := func(key, label string, selected bool, onClick func()) {
									attrs := []s.Attr{
										s.Padding(3, 8),
										s.Radius(6),
										s.Cursor(s.CursorPointer),
									}
									fg := pal.TextMuted
									weight := components.WeightRegular
									if selected {
										attrs = append(attrs, s.Background(pal.SurfaceMuted))
										fg = pal.Text
										weight = components.WeightMedium
									} else {
										attrs = append(attrs, s.Hover(s.Background(pal.SurfaceHover), s.TextColor(pal.Text)))
									}
									b := ui.ButtonBase().Key("nw-eff-" + key).Label(label).Style(attrs...).OnClick(onClick)
									b.Children(func() {
										ui.Text(label).Style(s.FontSize(11), s.FontWeight(weight), s.TextColor(fg), s.SingleLine(true))
									})
								}

								isDefault := curEff == "" || strings.EqualFold(curEff, activeChoice.DefaultEffort)
								effBtn("default", a.t("newWorktree.effortDefault"), isDefault && a.NewWorktree.Effort == "", func() {
									a.NewWorktree.ModelID = activeChoice.ID
									a.NewWorktree.Effort = ""
									a.rememberModelSelection(a.NewWorktree.Provider, a.NewWorktree.ModelID, a.NewWorktree.Effort, !repo.IsDemo)
									a.markOverlays()
								})
								for _, eo := range activeChoice.Efforts {
									opt := eo
									shortLbl := shortEffortPillLabel(opt.Level, opt.Label)
									selected := a.NewWorktree.Effort != "" && strings.EqualFold(curEff, opt.Level)
									effBtn(opt.Level, shortLbl, selected, func() {
										if opt.ModelID != "" {
											a.NewWorktree.ModelID = opt.ModelID
										} else {
											a.NewWorktree.ModelID = activeChoice.ID
										}
										a.NewWorktree.Effort = opt.Level
										a.rememberModelSelection(a.NewWorktree.Provider, a.NewWorktree.ModelID, a.NewWorktree.Effort, !repo.IsDemo)
										a.markOverlays()
									})
								}
							})
						}
					})
				})
			})
		})
	})
}

func shortEffortPillLabel(level, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "low":
		return "Low"
	case "medium":
		return "Med"
	case "high":
		return "High"
	case "xhigh", "extra_high", "extra-high":
		return "XHigh"
	case "max":
		return "Max"
	case "ultra":
		return "Ultra"
	default:
		return fallback
	}
}

// renderLangPickerPopover draws the floating multi-language menu anchored below
// either the top-bar language button or Settings -> General -> Language.
func (a *App) renderLangPickerPopover(pal components.Palette) {
	c := ui.Current()
	ui.Show(func() bool { return a.sig.langPickerOpen.Get() }, func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			winBounds := a.currentWinBounds()
			const cardW float32 = 224
			const estH float32 = 348
			anchor := a.LangPicker.Anchor
			// Right-align to the trigger when near the right edge (top bar), otherwise left-align.
			rawX := anchor.X
			if anchor.W > 0 && winBounds.W > 0 && anchor.X+cardW+12 > winBounds.W {
				rawX = anchor.X + anchor.W - cardW
			}
			rawY := anchor.Y + anchor.H + 6
			if rawY < 12 {
				rawY = 46
			}
			px, py := components.ClampPosition(rawX, rawY, cardW, estH, 12, winBounds)

			ui.Overlay(func() {
				components.MenuBackdrop("lang-picker-backdrop", 115, func() {
					a.LangPicker.Open = false
					a.markOverlays()
				})

				components.MenuCard(pal, "lang-picker-card", px, py, cardW, 116).Children(func() {
					// Follow System option.
					sysSelected := a.LocaleOverride == ""
					sysLabel := a.t("settings.general.langAuto")
					sysAttrs := []s.Attr{
						s.Width(s.Fill),
						s.Padding(7, 10),
						s.Radius(8),
						s.Justify(s.SpaceBetween),
						s.Align(s.Center),
						s.Gap(8),
						s.Cursor(s.CursorPointer),
						components.HoverTransition,
					}
					if sysSelected {
						sysAttrs = append(sysAttrs, s.Background(pal.SurfaceMuted))
					} else {
						sysAttrs = append(sysAttrs, s.Hover(s.Background(pal.SurfaceHover)))
					}
					sysRow := ui.ButtonBase().Key("lang-opt-system").Label(sysLabel).Style(sysAttrs...).OnClick(func() {
						a.SetLocale("")
						a.savePreferences()
						a.LangPicker.Open = false
						a.Sync()
					})
					sysRow.Children(func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
							weight := components.WeightRegular
							if sysSelected {
								weight = components.WeightMedium
							}
							ui.Text(sysLabel).Style(s.FontSize(13), s.FontWeight(weight), s.TextColor(pal.Text), s.SingleLine(true))
							ui.Text(i18n.ShortLabel(c.Locale())).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
						})
						if sysSelected {
							ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Text))
						}
					})

					components.MenuDivider(pal)

					for _, loc := range i18n.AllLocales() {
						item := loc
						selected := a.LocaleOverride == item.Tag
						rowAttrs := []s.Attr{
							s.Width(s.Fill),
							s.Padding(7, 10),
							s.Radius(9),
							s.Justify(s.SpaceBetween),
							s.Align(s.Center),
							s.Gap(8),
							s.Cursor(s.CursorPointer),
							components.HoverTransition,
						}
						if selected {
							rowAttrs = append(rowAttrs, s.Background(pal.SurfaceMuted))
						} else {
							rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)))
						}
						row := ui.ButtonBase().Key("lang-opt-" + item.Tag).Label(item.NativeName).Style(rowAttrs...).OnClick(func() {
							a.SetLocale(item.Tag)
							a.savePreferences()
							a.LangPicker.Open = false
							a.Sync()
						})
						row.Children(func() {
							weight := components.WeightRegular
							if selected {
								weight = components.WeightMedium
							}
							ui.Text(item.NativeName).Style(s.FontSize(13), s.FontWeight(weight), s.TextColor(pal.Text), s.SingleLine(true))
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								ui.Text(item.Tag).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10), s.TextColor(pal.TextMuted), s.SingleLine(true))
								if selected {
									ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Text))
								}
							})
						})
					}
				})
			})
		})
	})
}

func (a *App) renderCreateProjectModal(pal components.Palette) {
	components.Modal(pal, a.sig.createProjectOpen, 448, "", func() {
		// Header row: title on left, subtle close button on right.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			ui.Text(a.t("createProject.title")).Style(
				s.FontSize(15),
				s.FontWeight(components.WeightSemibold),
				s.LetterSpacing(components.TrackingHeading),
				s.TextColor(pal.Text),
			)
			closeBtn := ui.ButtonBase().Key("create-project-close").
				Label("Close create project modal").
				Style(
					s.Width(26),
					s.Height(26),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.PressScale(0.92),
					components.HoverTransition,
				).OnClick(func() {
				a.closeCreateProjectModal()
			})
			closeBtn.Children(func() {
				ui.Icon(icons.closeX).Style(s.FontSize(14.5), s.TextColor(pal.IconMuted))
			})
		})

		// Field 1: Project name input (kept outside ui.Dynamic so folder selection preserves focus).
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Text(a.t("createProject.nameLabel")).Style(
				s.FontSize(12.5),
				s.FontWeight(components.WeightMedium),
				s.TextColor(pal.Text),
			)
			nameInput := components.TextField(pal, "create-project-name", a.sig.createProjectName, a.t("createProject.namePlaceholder"))
			nameInput.OnSubmit(func() {
				a.confirmCreateProject()
			}).AutoFocus()
			nameInput.Style(s.BorderWidth(1.5), s.Focused(s.BorderColor(pal.Link)))
		})

		// Field 2: Source folder picker card + Footer actions.
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			a.sig.locale.Get()
			state := a.CreateProject
			hasFolder := strings.TrimSpace(state.Folder) != ""

			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				ui.Text(a.t("createProject.sourceFolderLabel")).Style(
					s.FontSize(12.5),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.Text),
				)

				ui.Box().Key("create-project-folder-box").Style(
					s.Width(s.Fill),
					s.Padding(18, 16),
					s.Radius(10),
					s.Background(pal.SurfaceMuted.Alpha(0.35)),
					s.BorderWidth(1),
					s.BorderColor(pal.Border),
				).Children(func() {
					if !hasFolder {
						ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(8, 0)).Children(func() {
							addFolderBtn := ui.ButtonBase().Key("create-project-pick-folder").
								Label(a.t("createProject.addFolder")).
								Style(
									s.Height(30),
									s.Padding(0, 12),
									s.Radius(7),
									s.Gap(6),
									s.Align(s.Center),
									s.Justify(s.Center),
									s.Background(pal.Surface),
									s.BorderWidth(1),
									s.BorderColor(pal.Border),
									s.Cursor(s.CursorPointer),
									s.Hover(s.Background(pal.SurfaceHover), s.BorderColor(pal.BorderStrong)),
									components.PressScale(0.97),
									components.HoverTransition,
								).OnClick(func() {
								a.pickCreateProjectFolder()
							})
							addFolderBtn.Children(func() {
								ui.Icon(icons.folderPlus).Style(s.FontSize(15), s.TextColor(pal.IconMuted))
								ui.Text(a.t("createProject.addFolder")).Style(s.FontSize(12.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
							})
							ui.Text(a.t("createProject.folderHint")).Style(
								s.FontSize(12),
								s.TextColor(pal.TextMuted),
								s.TextAlign(s.Center),
							)
						})
					} else {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
							ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(10), s.Align(s.Center)).Children(func() {
								ui.Box().Style(s.Width(28), s.Height(28), s.Radius(7), s.Background(pal.Surface), s.BorderWidth(1), s.BorderColor(pal.BorderSubtle), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
									ui.Icon(icons.folder).Style(s.FontSize(15.5), s.TextColor(pal.IconMuted))
								})
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
									ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
										folderName := filepath.Base(state.Folder)
										if state.Info != nil && state.Info.Name != "" {
											folderName = state.Info.Name
										}
										ui.Text(folderName).Style(s.FontSize(12.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
										if state.Info != nil {
											switch {
											case !state.Info.IsGit && len(state.Info.SubRepos) > 0:
												components.Badge(pal.Surface, pal.TextSecondary, a.tf("sidebar.multiRepoBadge", map[string]any{"count": len(state.Info.SubRepos)}))
											case !state.Info.IsGit:
												components.Badge(pal.Surface, pal.TextMuted, a.t("sidebar.folderBadge"))
											case state.Info.BaseBranch != "":
												components.Badge(pal.Surface, pal.TextSecondary, state.Info.BaseBranch)
											}
										}
									})
									ui.Text(state.Folder).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
								})
							})
							ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								components.SecondaryButton(pal, a.t("createProject.changeFolder"), nil).
									Key("create-project-change-folder").
									OnClick(func() {
										a.pickCreateProjectFolder()
									})
								clearBtn := ui.ButtonBase().Key("create-project-clear-folder").
									Label("Clear source folder").
									Style(
										s.Width(26),
										s.Height(26),
										s.Radius(6),
										s.Align(s.Center),
										s.Justify(s.Center),
										s.Cursor(s.CursorPointer),
										s.Hover(s.Background(pal.SurfaceHover)),
										components.PressScale(0.92),
										components.HoverTransition,
									).OnClick(func() {
									a.CreateProject.Folder = ""
									a.CreateProject.Info = nil
									a.CreateProject.ErrorMsg = ""
									a.markOverlays()
								})
								clearBtn.Children(func() {
									ui.Icon(icons.closeX).Style(s.FontSize(13.5), s.TextColor(pal.IconMuted))
								})
							})
						})
					}
				})

				if state.ErrorMsg != "" {
					ui.Text(state.ErrorMsg).Style(s.FontSize(11.5), s.TextColor(pal.Danger))
				}
			})

			// Footer actions aligned bottom-right matching the reference layout.
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
				components.GhostButton(pal, a.t("rename.cancel"), nil, pal.TextSecondary, false).
					Key("create-project-cancel").
					OnClick(func() {
						a.closeCreateProjectModal()
					})
				components.PrimaryButton(pal, a.t("createProject.confirm"), nil).
					Key("create-project-confirm").
					Disabled(!hasFolder).
					OnClick(func() {
						a.confirmCreateProject()
					})
			})
		})
	})
}

func (a *App) renderFolderImportModal(pal components.Palette) {
	components.Modal(pal, a.sig.folderImportOpen, 500, a.t("folderImport.title"), func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			a.sig.locale.Get()
			state := a.FolderImport
			if !state.Open {
				return
			}

			// Target parent folder path summary.
			components.Inset(pal).Style(s.Padding(10, 12), s.Gap(4)).Children(func() {
				ui.Row().Style(s.Gap(7), s.Align(s.Center)).Children(func() {
					ui.Icon(icons.folder).Style(s.FontSize(13), s.TextColor(pal.TextMuted))
					ui.Text(state.Name).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					components.Badge(pal.Surface, pal.TextSecondary, a.tf("sidebar.multiRepoBadge", map[string]any{"count": len(state.SubRepos)}))
				})
				ui.Text(state.Root).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
			})

			// Option 1: Open the parent folder as a single multi-repo workspace.
			components.Card(pal).Style(s.Padding(12, 14), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(10)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
						ui.Text(a.t("folderImport.openAsWorkspace")).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
						ui.Text(a.t("folderImport.openAsWorkspaceDesc")).Style(s.FontSize(11.5), s.TextColor(pal.TextSecondary))
					})
					components.SecondaryButton(pal, a.t("folderImport.openWorkspaceBtn"), icons.folder).
						Key("fi-open-workspace").
						OnClick(func() {
							a.confirmFolderImportAsWorkspace()
						})
				})
			})

			// Option 2: Batch-import selected child Git repositories individually.
			selectedCount := a.folderImportSelectedCount()
			allSelected := selectedCount == len(state.SubRepos) && len(state.SubRepos) > 0
			components.Card(pal).Style(s.Padding(12, 14), s.Gap(10)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text(a.t("folderImport.importRepos")).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
						toggleLbl := a.t("folderImport.selectAll")
						if allSelected {
							toggleLbl = a.t("folderImport.deselectAll")
						}
						components.GhostButton(pal, toggleLbl, nil, pal.TextMuted, false).
							Key("fi-toggle-all").
							OnClick(func() {
								a.setAllFolderImportRepos(!allSelected)
							})
					})
					ui.Text(a.t("folderImport.importReposDesc")).Style(s.FontSize(11.5), s.TextColor(pal.TextSecondary))
				})

				ui.ScrollView().Key("fi-repo-list").Style(s.Width(s.Fill), s.MaxHeight(196)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
						for _, sub := range state.SubRepos {
							item := sub
							checked := state.Selected[item.Root]
							displayRel := item.RelPath
							if displayRel == "" {
								displayRel = item.Name
							}
							rowAttrs := []s.Attr{
								s.Width(s.Fill),
								s.Padding(7, 9),
								s.Radius(8),
								s.Justify(s.SpaceBetween),
								s.Align(s.Center),
								s.Gap(8),
								s.Cursor(s.CursorPointer),
								components.HoverTransition,
							}
							if checked {
								rowAttrs = append(rowAttrs, s.Background(pal.SurfaceMuted))
							} else {
								rowAttrs = append(rowAttrs, s.Hover(s.Background(pal.SurfaceHover)))
							}
							row := ui.ButtonBase().Key("fi-repo-" + displayRel).Label(displayRel).Style(rowAttrs...).OnClick(func() {
								a.toggleFolderImportRepo(item.Root)
							})
							row.Children(func() {
								ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
									boxAttrs := []s.Attr{
										s.Width(16),
										s.Height(16),
										s.Radius(5),
										s.Align(s.Center),
										s.Justify(s.Center),
										s.NoShrink(true),
										s.BorderWidth(1),
									}
									if checked {
										boxAttrs = append(boxAttrs, s.Background(pal.PrimaryBg), s.BorderColor(pal.PrimaryBg))
									} else {
										boxAttrs = append(boxAttrs, s.Background(pal.Surface), s.BorderColor(pal.BorderStrong))
									}
									ui.Box().Style(boxAttrs...).Children(func() {
										if checked {
											ui.Icon(icons.check).Style(s.FontSize(10), s.TextColor(pal.PrimaryText))
										}
									})
									ui.Text(displayRel).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
								})
								if item.BaseBranch != "" {
									ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
										ui.Icon(icons.branch).Style(s.FontSize(10), s.TextColor(pal.TextMuted))
										ui.Text(item.BaseBranch).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
									})
								}
							})
						}
					})
				})
			})

			// Footer actions.
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(8), s.Padding(2, 0, 0, 0)).Children(func() {
				components.SecondaryButton(pal, a.t("rename.cancel"), nil).
					Key("fi-cancel").
					OnClick(func() {
						a.FolderImport.Open = false
						a.markOverlays()
					})
				importLbl := a.tf("folderImport.importBtn", map[string]any{"count": selectedCount})
				components.PrimaryButton(pal, importLbl, icons.plus).
					Key("fi-import-selected").
					Disabled(selectedCount == 0).
					OnClick(func() {
						a.confirmFolderImportSubRepos()
					})
			})
		})
	})
}

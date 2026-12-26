package mycodeui

import (
	"path/filepath"
	"strings"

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
			height float32 = 124
		)
		x, y := components.ClampPosition(menu.anchor.X+12, menu.anchor.Y+menu.anchor.H+4, width, height, 12, a.currentWinBounds())
		components.MenuBackdrop("session-menu-backdrop", 90, a.closeSessionMenu)
		components.MenuCard(pal, "session-menu-card", x, y, width, 100).Children(func() {
			components.MenuItem(pal, "session-menu-edit-"+th.ID, icons.edit, a.t("sidebar.sessionEdit"), "", nil).OnClick(func() {
				a.closeSessionMenu()
				a.startRenameThread(th)
			})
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
	a.renderConfirmQuitModal(pal)
	a.renderReviewModal(pal)
	a.renderTurnReviewDialog(pal)
	a.renderRulesDialog(pal)
	a.renderInsights(pal)
	a.renderHandoffDialog(pal)
	a.renderCommitModal(pal)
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

				components.MenuItem(pal, "menu-close", icons.closeX, a.t("menu.close"), a.shortcutHint(shortcutCloseTab), hideSub).OnClick(func() {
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

				components.MenuItem(pal, "menu-rename", icons.edit, a.t("menu.rename"), a.shortcutHint(shortcutRenameTab), hideSub).OnClick(func() {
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

func (a *App) renderConfirmQuitModal(pal components.Palette) {
	components.Modal(pal, a.sig.confirmQuitOpen, 400, a.t("confirm.quitTitle"), func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			a.sig.locale.Get()
			count := a.runningAgentCount()
			ui.Text(a.tf("confirm.quitBody", map[string]any{"count": count})).
				Style(s.FontSize(12.5), s.TextColor(pal.TextSecondary))
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Align(s.Center), s.Gap(8), s.Padding(6, 0, 0, 0)).Children(func() {
				components.SecondaryButton(pal, a.t("confirm.quitCancel"), nil).
					Key("confirm-quit-cancel").
					OnClick(func() {
						a.CloseConfirmQuitModal()
					})
				quitLbl := a.t("confirm.quitAnyway")
				quitBtn := ui.ButtonBase().Key("confirm-quit-ok").Label(quitLbl).Style(
					s.Padding(7, 14),
					s.Radius(components.RadiusControl),
					s.Background(pal.Danger),
					s.Cursor(s.CursorPointer),
					components.PressScale(0.97),
					components.HoverTransition,
				).OnClick(func() {
					a.ConfirmQuitNow()
				})
				quitBtn.Children(func() {
					ui.Text(quitLbl).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.DangerText), s.SingleLine(true))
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
						a.SaveSettings()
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
							a.SaveSettings()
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
			ui.Dynamic(func() {
				a.sig.overlayRev.Get()
				a.sig.locale.Get()
				titleKey := "createProject.title"
				if a.CreateProject.EditRepoID != "" {
					titleKey = "editProject.title"
				}
				ui.Text(a.t(titleKey)).Style(
					s.FontSize(15),
					s.FontWeight(components.WeightSemibold),
					s.LetterSpacing(components.TrackingHeading),
					s.TextColor(pal.Text),
				)
			})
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
				confirmKey := "createProject.confirm"
				if state.EditRepoID != "" {
					confirmKey = "editProject.confirm"
				}
				components.PrimaryButton(pal, a.t(confirmKey), nil).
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

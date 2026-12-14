package mycodeui

import (
	"fmt"

	"mycode/internal/components"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderSettingsMessageNotifications(pal components.Palette, q string) bool {
	// Group 1: Dock & Badge
	badgeTitle, badgeDesc := a.t("settings.msgNotify.dockBadge"), a.t("settings.msgNotify.dockBadgeDesc")
	scopeTitle, scopeDesc := a.t("settings.msgNotify.dockBadgeScope"), a.t("settings.msgNotify.dockBadgeScopeDesc")
	bounceTitle, bounceDesc := a.t("settings.msgNotify.dockBounce"), a.t("settings.msgNotify.dockBounceDesc")

	// Group 2: Local Notification Events
	cpTitle, cpDesc := a.t("settings.notifications.complete"), a.t("settings.notifications.completeDesc")
	apTitle, apDesc := a.t("settings.notifications.approval"), a.t("settings.notifications.approvalDesc")
	errTitle, errDesc := a.t("settings.msgNotify.notifyError"), a.t("settings.msgNotify.notifyErrorDesc")
	bgOnlyTitle, bgOnlyDesc := a.t("settings.msgNotify.onlyBackground"), a.t("settings.msgNotify.onlyBackgroundDesc")

	// Group 3: Delivery Style & Privacy
	soundTitle, soundDesc := a.t("settings.msgNotify.sound"), a.t("settings.msgNotify.soundDesc")
	levelTitle, levelDesc := a.t("settings.msgNotify.deliveryStyle"), a.t("settings.msgNotify.deliveryStyleDesc")
	privacyTitle, privacyDesc := a.t("settings.msgNotify.hidePreview"), a.t("settings.msgNotify.hidePreviewDesc")

	// Group 4: Quiet Hours & Diagnostics
	quietTitle, quietDesc := a.t("settings.msgNotify.quietHours"), a.t("settings.msgNotify.quietHoursDesc")
	quietRangeTitle, quietRangeDesc := a.t("settings.msgNotify.quietWindow"), a.t("settings.msgNotify.quietWindowDesc")
	testTitle, testDesc := a.t("settings.msgNotify.testNotify"), a.t("settings.msgNotify.testNotifyDesc")

	showBadge := matchesQuery(q, badgeTitle, badgeDesc, scopeTitle, "dock", "badge", "unread", "未读", "角标", "红点")
	showBounce := matchesQuery(q, bounceTitle, bounceDesc, "dock", "bounce", "跳动")
	showCp := matchesQuery(q, cpTitle, cpDesc, "complete", "done", "finish", "完成", "本地通知", "提醒")
	showAp := matchesQuery(q, apTitle, apDesc, "approval", "question", "permission", "审批", "提问")
	showErr := matchesQuery(q, errTitle, errDesc, "error", "fail", "interrupt", "失败", "中断", "异常")
	showBgOnly := matchesQuery(q, bgOnlyTitle, bgOnlyDesc, "background", "inactive", "后台", "聚焦")
	showSound := matchesQuery(q, soundTitle, soundDesc, "sound", "mute", "silent", "提示音", "静音")
	showLevel := matchesQuery(q, levelTitle, levelDesc, "banner", "passive", "notification center", "横幅", "通知中心")
	showPrivacy := matchesQuery(q, privacyTitle, privacyDesc, "privacy", "preview", "hide", "隐藏", "隐私", "预览")
	showQuiet := matchesQuery(q, quietTitle, quietDesc, quietRangeTitle, "quiet", "dnd", "do not disturb", "免打扰", "静默")
	showTest := matchesQuery(q, testTitle, testDesc, "test", "preview", "unread", "测试", "通知", "清空")

	showGroupDock := showBadge || showBounce
	showGroupEvents := showCp || showAp || showErr || showBgOnly
	showGroupStyle := showSound || showLevel || showPrivacy
	showGroupQuiet := showQuiet || showTest
	if !showGroupDock && !showGroupEvents && !showGroupStyle && !showGroupQuiet {
		return false
	}

	tok := components.MesoSettingsTokens()

	ui.Column().Key("sec-msg-notify").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.messageNotifications"), a.t("settings.msgNotify.subtitle"))

		// 1. Group 1: Dock & Unread Badge
		if showGroupDock {
			dockSig := ui.NewSignal(a.DockBadgeEnabled)
			components.GroupedSettings(pal, "set-grp-noti-dock", a.t("settings.msgNotify.groupDock"), "", func(g *components.SettingGroup) {
				if showBadge {
					g.Row(badgeTitle, badgeDesc, func() {
						ui.Row().Style(s.Gap(10), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							// Live mini Dock badge preview chip.
							ui.Show(dockSig, func() {
								ui.Dynamic(func() {
									_ = a.sig.settingsRev.Get()
									_ = a.sig.chatRev.Get()
									badgePreview := a.effectiveDockBadgeText()
									previewText := badgePreview
									if previewText == "" {
										previewText = "0"
									}
									pillBg := pal.Danger
									pillFg := pal.DangerText
									if badgePreview == "" {
										pillBg = tok.ControlBg
										pillFg = pal.TextMuted
									}
									ui.Box().Key("noti-dock-preview").Style(
										s.MinWidth(22),
										s.Height(20),
										s.Padding(0, 6),
										s.Radius(components.RadiusPill),
										s.Background(pillBg),
										s.Align(s.Center),
										s.Justify(s.Center),
										components.ChipTransition,
									).Children(func() {
										ui.Text(previewText).ContentTransition(ui.ContentTransition{Numeric: true}).Style(
											s.FontSize(11),
											s.FontWeight(components.WeightSemibold),
											s.FontFeatures(components.TabularNums),
											s.TextColor(pillFg),
											s.SingleLine(true),
										)
									})
								})
							})
							components.Switch(pal, "sw-dock-badge", dockSig, badgeTitle, a.SetDockBadgeEnabled)
						})
					})

					ui.Show(dockSig, func() {
						scopeSig := ui.NewSignal(normalizeDockBadgeScope(a.DockBadgeScope))
						scopeDescFn := func() string {
							_ = a.sig.chatRev.Get()
							_ = a.sig.settingsRev.Get()
							unreadCnt, waitingCnt, _ := a.dockBadgeCounts()
							return fmt.Sprintf("%s（%s）", scopeDesc, a.tf("settings.msgNotify.liveCounts", map[string]any{
								"unread":  unreadCnt,
								"waiting": waitingCnt,
							}))
						}
						ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle), s.NoShrink(true))
						ui.Row().Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(20), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
								ui.Text(scopeTitle).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
								ui.Text(scopeDescFn).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted))
							})
							ui.Box().Style(s.NoShrink(true), s.Align(s.Center)).Children(func() {
								components.SegmentedOnChange(pal, scopeSig, false, a.SetDockBadgeScope,
									a.t("settings.msgNotify.scopeUnread"),
									a.t("settings.msgNotify.scopeWaiting"),
									a.t("settings.msgNotify.scopeAll"),
								)
							})
						})
					})
				}

				if showBounce {
					g.SwitchRow("sw-dock-bounce", bounceTitle, bounceDesc, a.DockBounce, a.SetDockBounce)
				}
			})
		}

		// 3. Group 2: Local Notification Events
		if showGroupEvents {
			components.GroupedSettings(pal, "set-grp-noti-events", a.t("settings.msgNotify.groupEvents"), "", func(g *components.SettingGroup) {
				if showCp {
					g.SwitchRowSignal("sw-msg-notify-cp", cpTitle, cpDesc, a.sig.notifyComplete, a.SetNotifyComplete)
				}
				if showAp {
					g.SwitchRowSignal("sw-msg-notify-ap", apTitle, apDesc, a.sig.notifyApproval, a.SetNotifyApproval)
				}
				if showErr {
					g.SwitchRow("sw-msg-notify-err", errTitle, errDesc, a.NotifyError, a.SetNotifyError)
				}
				if showBgOnly {
					g.SwitchRow("sw-msg-notify-bg", bgOnlyTitle, bgOnlyDesc, a.NotifyOnlyBackground, a.SetNotifyOnlyBackground)
				}
			})
		}

		// 4. Group 3: Delivery Style & Privacy
		if showGroupStyle {
			components.GroupedSettings(pal, "set-grp-noti-style", a.t("settings.msgNotify.groupStyle"), "", func(g *components.SettingGroup) {
				if showSound {
					g.SwitchRow("sw-msg-notify-sound", soundTitle, soundDesc, a.NotifySound, a.SetNotifySound)
				}
				if showLevel {
					g.SegmentedRow(levelTitle, levelDesc, normalizeNotifyLevel(a.NotifyLevel), a.SetNotifyLevel,
						a.t("settings.msgNotify.styleActive"),
						a.t("settings.msgNotify.stylePassive"),
					)
				}
				if showPrivacy {
					g.SwitchRow("sw-msg-notify-privacy", privacyTitle, privacyDesc, a.NotifyHidePreview, a.SetNotifyHidePreview)
				}
			})
		}

		// 5. Group 4: Quiet Hours & Testing
		if showGroupQuiet {
			components.GroupedSettings(pal, "set-grp-noti-dnd", a.t("settings.msgNotify.groupQuietTest"), "", func(g *components.SettingGroup) {
				if showQuiet {
					quietSig := ui.NewSignal(a.NotifyQuietEnabled)
					g.SwitchRowSignal("sw-msg-notify-quiet", quietTitle, quietDesc, quietSig, a.SetNotifyQuietEnabled)

					ui.Show(quietSig, func() {
						applyQuiet := func() {
							_ = a.SetNotifyQuietWindow(a.sig.notifyQuietStart.Peek(), a.sig.notifyQuietEnd.Peek())
						}
						components.InsetSettingRow(pal, true, quietRangeTitle, quietRangeDesc, func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								ui.Box().Style(s.Width(76)).Children(func() {
									components.ImmersiveTextField(pal, "set-quiet-start", a.sig.notifyQuietStart, "22:00").OnSubmit(applyQuiet)
								})
								ui.Text("–").Style(s.FontSize(12.5), s.TextColor(pal.TextMuted))
								ui.Box().Style(s.Width(76)).Children(func() {
									components.ImmersiveTextField(pal, "set-quiet-end", a.sig.notifyQuietEnd, "08:00").OnSubmit(applyQuiet)
								})
								components.SecondaryButton(pal, a.t("settings.general.apply"), nil).
									Key("set-quiet-apply").
									OnClick(applyQuiet)
							})
						})
					})
				}

				if showTest {
					supported := a.notifyFunc != nil
					if !supported && a.Win != nil {
						supported = mygo.NotificationsSupported()
					}
					supportBadge := a.t("settings.msgNotify.supported")
					supportBg, supportFg := pal.SuccessBg, pal.Success
					if !supported {
						supportBadge = a.t("settings.msgNotify.unsupported")
						supportBg, supportFg = tok.ControlBg, pal.TextMuted
					}
					g.Row(testTitle, testDesc, func() {
						ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							components.Badge(supportBg, supportFg, supportBadge)
							ui.Dynamic(func() {
								_ = a.sig.chatRev.Get()
								_ = a.sig.settingsRev.Get()
								unreadCnt, _, _ := a.dockBadgeCounts()
								if unreadCnt > 0 {
									components.SecondaryButton(pal, a.t("settings.msgNotify.markAllRead"), icons.check).
										Key("noti-mark-all-read").
										OnClick(func() {
											a.MarkAllThreadsRead()
										})
								}
							})
							components.PrimaryButton(pal, a.t("settings.msgNotify.sendTest"), icons.bell).
								Key("noti-send-test").
								OnClick(func() {
									a.SendTestNotification()
								})
						})
					})
				}
			})
		}
	})
	return true
}

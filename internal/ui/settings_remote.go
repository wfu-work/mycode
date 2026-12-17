package mycodeui

import (
	"fmt"
	"strings"

	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/remote"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderSettingsRemote(pal components.Palette, q string) bool {
	c := ui.Current()
	mobileTitle := a.t("settings.general.mobileSync")
	mobileDesc := a.t("settings.general.mobileSyncOffline")
	if a.RemoteRunning() {
		mobileDesc = a.tf("settings.general.mobileSyncDesc", map[string]any{
			"url":     a.RemotePairingURL(),
			"code":    a.RemotePairingCode(),
			"devices": fmt.Sprintf("%d", a.RemotePairedDeviceCount()),
		})
	} else if errMsg := a.RemoteError(); errMsg != "" {
		mobileDesc = mobileDesc + " (" + errMsg + ")"
	}
	tsURL := a.RemoteTailscaleURL()
	tsTitle := a.t("settings.remote.tailscaleTitle")
	tsDesc := a.t("settings.general.mobileSyncTailscaleMissing")
	if tsURL != "" {
		tsDesc = a.tf("settings.remote.tailscaleDetected", map[string]any{"url": tsURL})
	}
	customTitle := a.t("settings.remote.customTitle")
	customDesc := a.tf("settings.remote.customDesc", map[string]any{"port": a.remoteListenPort()})
	relayTitle, relayDesc := a.t("settings.general.relayTitle"), a.t("settings.general.relayDesc")

	showMobile := matchesQuery(q, mobileTitle, mobileDesc, "mobile", "iphone", "android", "lan", "sync", "pair", "remote", "qr", "手机", "同步", "局域网", "配对", "远程", "二维码")
	showTailscale := matchesQuery(q, tsTitle, tsDesc, tsURL, "tailscale", "tailnet", "vpn", "remote", "远程", "跨网")
	showCustom := matchesQuery(q, customTitle, customDesc, a.CustomSyncURL, "custom", "tcp", "frp", "ssh", "proxy", "forward", "port", "tunnel", "ddns", "自定义", "端口", "转发", "穿透", "反代")
	showRelay := matchesQuery(q, relayTitle, relayDesc, a.RelayURL, "relay", "tunnel", "remote", "vps", "vpn", "中转", "穿透", "远程", "服务器")
	// Both Mobile Sync and SSH Remote Dev now ship as official L2 Sidecar plugins.
	// Keep this legacy panel strictly for fallback mode (PluginHost unavailable or legacy embedded server running).
	if a.Plugins != nil && !a.RemoteRunning() {
		return false
	}

	if !showMobile && !showTailscale && !showCustom && !showRelay {
		return false
	}

	ui.Column().Key("sec-remote").Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.remote"), a.t("settings.remote.subtitle"))

		{
			if showMobile {
				mobileDescFn := func() string {
					_ = a.sig.settingsRev.Get()
					if a.RemoteRunning() {
						return a.tf("settings.general.mobileSyncDesc", map[string]any{
							"url":     a.RemotePairingURL(),
							"code":    a.RemotePairingCode(),
							"devices": fmt.Sprintf("%d", a.RemotePairedDeviceCount()),
						})
					}
					d := a.t("settings.general.mobileSyncOffline")
					if errMsg := a.RemoteError(); errMsg != "" {
						d = d + " (" + errMsg + ")"
					}
					return d
				}
				mobileSig := ui.NewSignal(a.MobileSyncEnabled && a.RemoteRunning())
				ui.Effect(func() {
					_ = a.sig.settingsRev.Get()
					cur := a.MobileSyncEnabled && a.RemoteRunning()
					if mobileSig.Peek() != cur {
						mobileSig.Set(cur)
					}
				})
				components.GroupedSection(pal, "set-grp-remote-lan", mobileTitle, "", func() {
					ui.Row().Style(s.Width(s.Fill), s.Padding(12, 0), s.Gap(20), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
							ui.Text(mobileTitle).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
							ui.Text(mobileDescFn).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted))
						})
						ui.Box().Style(s.NoShrink(true), s.Align(s.Center)).Children(func() {
							components.Switch(pal, "set-mobile-sync", mobileSig, "Toggle "+mobileTitle, func(on bool) {
								_ = a.SetMobileSyncEnabled(on)
							})
						})
					})
					ui.Dynamic(func() {
						_ = a.sig.settingsRev.Get()
						if a.RemoteRunning() {
							ui.Box().Style(
								s.Width(s.Fill),
								s.Padding(10, 12),
								s.Margin(0, 0, 10, 0),
								s.Radius(10),
								s.Background(pal.Background),
							).Children(func() {
								ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
									ui.Row().Style(
										s.Width(s.Fill),
										s.Align(s.Center),
										s.Justify(s.SpaceBetween),
										s.Gap(12),
									).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.Grow(1)).Children(func() {
											ui.Box().Style(
												s.Width(7),
												s.Height(7),
												s.Radius(components.RadiusPill),
												s.Background(pal.Success),
												s.NoShrink(true),
											)
											ui.Text(a.RemotePairingURL()).Style(
												s.Font(pal.EffectiveMonoFont()),
												s.FontSize(11),
												s.TextColor(pal.TextSecondary),
												s.SingleLine(true),
												s.Grow(1),
												s.MinWidth(0),
											)
											ui.Box().Style(
												s.Padding(2, 8),
												s.Radius(components.RadiusPill),
												s.Background(pal.SurfaceHover),
												s.NoShrink(true),
											).Children(func() {
												ui.Text(a.RemotePairingCode()).Style(
													s.Font(pal.EffectiveMonoFont()),
													s.FontSize(11),
													s.FontWeight(components.WeightMedium),
													s.TextColor(pal.Text),
													s.SingleLine(true),
												)
											})
										})
										ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
											components.SecondaryButton(pal, a.t("settings.general.mobileSyncShowQR"), icons.qrCode).Key("set-mobile-qr").OnClick(func() {
												a.MobileQRModalOpen = true
												a.markOverlays()
												a.refreshTailscaleAsync()
											})
											components.SecondaryButton(pal, a.t("settings.general.mobileSyncCopy"), icons.copyIcon).Key("set-mobile-copy").OnClick(func() {
												c.WriteClipboard(a.RemotePairingURL())
												c.Toast(a.RemotePairingURL())
											})
											components.SecondaryButton(pal, a.t("settings.general.mobileSyncNewCode"), icons.refresh).Key("set-mobile-newcode").OnClick(func() {
												a.RegenerateRemotePairingCode()
											})
										})
									})
									a.renderMobileSyncNetworkRow(pal, "set-mobile-net", false)
								})
							})
						} else if a.MobileSyncEnabled && a.RemoteError() != "" {
							ui.Box().Style(
								s.Width(s.Fill),
								s.Padding(10, 12),
								s.Margin(0, 0, 10, 0),
								s.Radius(10),
								s.Background(pal.Background),
							).Children(func() {
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
									ui.Text(a.RemoteError()).Style(s.FontSize(11), s.TextColor(pal.Danger), s.Grow(1), s.MinWidth(0))
									components.SecondaryButton(pal, a.t("settings.general.mobileSyncNewCode"), icons.refresh).Key("set-mobile-start").OnClick(func() {
										_ = a.SetMobileSyncEnabled(true)
									})
								})
							})
						}
					})
				})
			}

			if showTailscale || showCustom || showRelay {
				components.GroupedSection(pal, "set-grp-remote-wan", a.t("settings.group.connectivity"), "", func() {
					first := true
					if showTailscale {
						a.renderMobileSyncTailscaleRow(pal, !first)
						first = false
					}
					if showCustom {
						a.renderMobileSyncCustomRow(pal, !first)
						first = false
					}
					if showRelay {
						a.renderMobileSyncRelayRow(pal, !first)
					}
				})
			}
		}
	})
	return true
}

func (a *App) claudeHookSnippet() string {
	defaultHookURL := "http://127.0.0.1:" + a.HookPort + "/hook/default"
	if hs := a.hookServer(); hs != nil {
		defaultHookURL = hs.ThreadURL("default")
	}
	return `{
  "hooks": {
    "PreToolUse": [{
      "hooks": [{
        "type": "command",
        "command": "curl -sS -X POST \"${MYCODE_HOOK_URL:-` + defaultHookURL + `}?wait=1\" -H 'Content-Type: application/json' -d @-"
      }]
    }],
    "Stop": [{
      "hooks": [{
        "type": "command",
        "command": "curl -sS -X POST \"${MYCODE_HOOK_URL:-` + defaultHookURL + `}\" -H 'Content-Type: application/json' -d '{\"event\":\"Stop\"}'"
      }]
    }]
  }
}`
}

func (a *App) effectiveThinkingDisplayMode() string {
	if a.sig.thinkingDisplayMode != nil {
		return config.NormalizeThinkingDisplayMode(a.sig.thinkingDisplayMode.Get())
	}
	return config.NormalizeThinkingDisplayMode(a.ThinkingDisplayMode)
}

func (a *App) SetThinkingDisplayMode(mode string) {
	norm := config.NormalizeThinkingDisplayMode(mode)
	if config.NormalizeThinkingDisplayMode(a.ThinkingDisplayMode) == norm {
		return
	}
	a.ThinkingDisplayMode = norm
	if a.sig.thinkingDisplayMode != nil {
		a.sig.thinkingDisplayMode.Set(norm)
	}
	a.savePreferences()
	a.markChat()
}

func (a *App) renderSettingsChat(pal components.Palette, q string) bool {
	c := ui.Current()
	tdT, tdD := a.t("settings.chat.thinkingDisplay"), a.t("settings.chat.thinkingDisplayDesc")
	shT, shD := a.t("settings.chat.showHookOutput"), a.t("settings.chat.showHookOutputDesc")
	ptT, ptD := a.t("settings.notifications.hookPort"), a.t("settings.notifications.hookPortDesc")
	hkT, hkD := a.t("settings.notifications.hookSetup"), a.t("settings.notifications.hookSetupDesc")

	sTd := matchesQuery(q, tdT, tdD, "thinking", "reasoning", "concise", "detailed", "minimal", "思考", "推理", "简洁", "详细", "极简")
	sSh := matchesQuery(q, shT, shD, "hook", "output", "runs", "chat", "reply", "对话", "输出")
	sPt := matchesQuery(q, ptT, ptD, "port", "hook", "端口", "回调")
	sHk := matchesQuery(q, hkT, hkD, "hook", "claude", "json", "配置")
	if !sTd && !sSh && !sPt && !sHk {
		return false
	}

	ui.Column().Key("sec-chat").Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
		renderSettingsSectionHeader(pal, a.t("settings.nav.chat"), a.t("settings.chat.subtitle"))

		if sTd || sSh {
			modeToIdx := func(m string) int {
				switch config.NormalizeThinkingDisplayMode(m) {
				case config.ThinkingDisplayDetailed:
					return 1
				case config.ThinkingDisplayMinimal:
					return 2
				default:
					return 0
				}
			}
			tdSig := ui.NewSignal(modeToIdx(a.ThinkingDisplayMode))
			showSig := ui.NewSignal(!a.HideHookOutput)
			ui.Effect(func() {
				_ = a.sig.settingsRev.Get()
				_ = a.sig.chatRev.Get()
				if a.sig.thinkingDisplayMode != nil {
					if next := modeToIdx(a.sig.thinkingDisplayMode.Get()); tdSig.Peek() != next {
						tdSig.Set(next)
					}
				}
				if cur := !a.HideHookOutput; showSig.Peek() != cur {
					showSig.Set(cur)
				}
			})
			components.GroupedSettings(pal, "set-grp-chat", "", "", func(g *components.SettingGroup) {
				if sTd {
					g.SegmentedRowSignal(tdT, tdD, tdSig, func(v int) {
						switch v {
						case 1:
							a.SetThinkingDisplayMode(config.ThinkingDisplayDetailed)
						case 2:
							a.SetThinkingDisplayMode(config.ThinkingDisplayMinimal)
						default:
							a.SetThinkingDisplayMode(config.ThinkingDisplayConcise)
						}
					}, a.t("settings.chat.thinkingConcise"), a.t("settings.chat.thinkingDetailed"), a.t("settings.chat.thinkingMinimal"))
				}
				if sSh {
					g.Row(shT, shD, func() {
						components.Switch(pal, "sw-show-hook-output", showSig, "Toggle "+shT, func(on bool) {
							if a.HideHookOutput == !on {
								return
							}
							a.HideHookOutput = !on
							a.savePreferences()
							a.markChat()
						})
					})
				}
			})
			if sTd {
				ui.Dynamic(func() {
					_ = a.sig.locale.Get()
					var hint string
					switch tdSig.Get() {
					case 1:
						hint = a.t("settings.chat.thinkingDetailedDesc")
					case 2:
						hint = a.t("settings.chat.thinkingMinimalDesc")
					default:
						hint = a.t("settings.chat.thinkingConciseDesc")
					}
					ui.Text(hint).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.Padding(0, 4))
				})
			}
		}

		if sPt || sHk {
			components.GroupedSettings(pal, "set-grp-chat-hooks", a.t("settings.notifications.groupHooks"), "", func(g *components.SettingGroup) {
				if sPt {
					g.Row(ptT, ptD, func() {
						ui.Box().Style(s.Width(140)).Children(func() {
							components.ImmersiveTextField(pal, "set-hook-port", a.sig.hookPort, "54912").OnSubmit(func() {
								a.HookPort = a.sig.hookPort.Peek()
								a.savePreferences()
							})
						})
					})
				}
				if sHk {
					endpoint := "http://127.0.0.1:" + a.HookPort + "/hook/<thread-id>"
					if hs := a.hookServer(); hs != nil {
						endpoint = hs.BaseURL() + "/hook/<thread-id>"
					}
					g.Row(hkT, hkD+"\n"+endpoint, func() {
						ui.Dynamic(func() {
							_ = a.sig.settingsRev.Get()
							components.CopyButton(pal, "copy-hook-json", a.t("settings.notifications.copyHookConfig"), a.t("common.copied"),
								icons.copyIcon, icons.check, a.isCopied("copy-hook-json"), components.CopyButtonOutlined).
								OnClick(func() {
									c.WriteClipboard(a.claudeHookSnippet())
									a.markCopied("copy-hook-json")
								})
						})
					})
				}
			})
		}
	})
	return true
}

// renderMobileSyncNetworkRow shows the Relay / Tailscale / LAN pairing switch
// when remote routes are available, or (when showMissingHint is true, such as
// inside the QR modal) a Tailscale hint with a re-detect action otherwise.
// keyPrefix scopes widget keys because Settings and the QR modal render this
// row at the same time.
func (a *App) renderMobileSyncNetworkRow(pal components.Palette, keyPrefix string, showMissingHint bool) {
	tsURL := a.RemoteTailscaleURL()
	customURL := a.RemoteCustomURL()
	relayURL := a.RemoteRelayURL()
	if tsURL == "" && customURL == "" && relayURL == "" {
		if !showMissingHint {
			return
		}
		ui.Row().Key(keyPrefix+"-missing").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			ui.Text(a.t("settings.general.mobileSyncTailscaleMissing")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.Grow(1), s.MinWidth(0))
			components.GhostButton(pal, a.t("settings.general.mobileSyncDetect"), icons.refresh, pal.TextSecondary, false).Key(keyPrefix + "-detect").OnClick(func() {
				a.refreshTailscaleAsync()
			})
		})
		return
	}

	type netChoice struct {
		mode  string
		label string
	}
	var choices []netChoice
	if relayURL != "" {
		choices = append(choices, netChoice{mode: mobileSyncNetworkRelay, label: a.t("settings.general.mobileSyncViaRelay")})
	}
	if customURL != "" {
		choices = append(choices, netChoice{mode: mobileSyncNetworkCustom, label: a.t("settings.remote.mobileSyncViaCustom")})
	}
	if tsURL != "" {
		tsMode := ""
		if relayURL != "" || customURL != "" {
			tsMode = mobileSyncNetworkTailscale
		}
		choices = append(choices, netChoice{mode: tsMode, label: a.t("settings.general.mobileSyncViaTailscale")})
	}
	choices = append(choices, netChoice{mode: mobileSyncNetworkLAN, label: a.t("settings.general.mobileSyncViaLAN")})

	activeIdx := 0
	activeURL := a.RemotePairingURL()
	for i, ch := range choices {
		switch ch.mode {
		case mobileSyncNetworkRelay:
			if activeURL == relayURL {
				activeIdx = i
			}
		case mobileSyncNetworkCustom:
			if activeURL == customURL {
				activeIdx = i
			}
		case mobileSyncNetworkLAN:
			if activeURL == a.RemoteLANURL() {
				activeIdx = i
			}
		default:
			if activeURL == tsURL {
				activeIdx = i
			}
		}
	}

	labels := make([]string, len(choices))
	for i, ch := range choices {
		labels[i] = ch.label
	}

	ui.Column().Key(keyPrefix).Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			ui.Text(a.t("settings.general.mobileSyncVia")).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
			netSeg := ui.NewSignal(activeIdx)
			components.SegmentedOnChange(pal, netSeg, false, func(next int) {
				if next >= 0 && next < len(choices) {
					a.SetMobileSyncNetwork(choices[next].mode)
				}
			}, labels...)
		})
		// Plain-HTTP tailnet URLs work, but HTTPS via `tailscale serve` avoids
		// iOS ATS edge cases, so nudge users toward it until it is detected.
		if showMissingHint && tsURL != "" && activeURL == tsURL && strings.HasPrefix(tsURL, "http://") {
			ui.Text(a.tf("settings.general.mobileSyncServeTip", map[string]any{"port": a.remoteListenPort()})).
				Style(s.FontSize(11), s.TextColor(pal.TextMuted))
		}
	})
}

func (a *App) renderMobileSyncTailscaleRow(pal components.Palette, dividerAbove bool) {
	ui.Dynamic(func() {
		_ = a.sig.settingsRev.Get()
		tsURL := a.RemoteTailscaleURL()
		statusText := a.t("settings.remote.tailscaleStatusMissing")
		statusCol := pal.TextMuted
		desc := a.t("settings.general.mobileSyncTailscaleMissing")
		if tsURL != "" {
			statusText = a.t("settings.remote.tailscaleStatusReady")
			statusCol = pal.Success
			desc = a.tf("settings.remote.tailscaleDetected", map[string]any{"url": tsURL})
			if strings.HasPrefix(tsURL, "http://") {
				desc += "\n" + a.tf("settings.general.mobileSyncServeTip", map[string]any{"port": a.remoteListenPort()})
			}
		}

		ui.Column().Key("set-mobile-tailscale").Style(s.Width(s.Fill)).Children(func() {
			components.InsetSettingRow(pal, dividerAbove, a.t("settings.remote.tailscaleTitle"), desc, func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
						ui.Box().Style(
							s.Width(6),
							s.Height(6),
							s.Radius(components.RadiusPill),
							s.Background(statusCol),
							s.NoShrink(true),
						)
						ui.Text(statusText).Style(
							s.FontSize(11),
							s.TextColor(statusCol),
							s.SingleLine(true),
						)
					})
					components.SecondaryButton(pal, a.t("settings.general.mobileSyncDetect"), icons.refresh).Key("set-ts-detect").OnClick(func() {
						a.refreshTailscaleAsync()
					})
				})
			})
		})
	})
}

func (a *App) renderMobileSyncCustomRow(pal components.Palette, dividerAbove bool) {
	applyCustom := func() {
		_ = a.ConfigureCustomSyncURL(a.sig.customSyncURL.Peek())
	}

	ui.Column().Key("set-mobile-custom").Style(s.Width(s.Fill)).Children(func() {
		components.InsetSettingRow(pal, dividerAbove, a.t("settings.remote.customTitle"), a.tf("settings.remote.customDesc", map[string]any{"port": a.remoteListenPort()}), func() {
			ui.Dynamic(func() {
				_ = a.sig.settingsRev.Get()
				statusText := a.t("settings.remote.customStatusOff")
				statusCol := pal.TextMuted
				if a.RemoteCustomURL() != "" {
					statusText = a.t("settings.remote.customStatusReady")
					statusCol = pal.Success
				}
				ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
					ui.Box().Style(
						s.Width(6),
						s.Height(6),
						s.Radius(components.RadiusPill),
						s.Background(statusCol),
						s.NoShrink(true),
					)
					ui.Text(statusText).Style(
						s.FontSize(11),
						s.TextColor(statusCol),
						s.SingleLine(true),
					)
				})
			})
		})

		ui.Box().Key("set-custom-card").Style(
			s.Width(s.Fill),
			s.Padding(10, 12),
			s.Margin(0, 0, 10, 0),
			s.Radius(10),
			s.Background(pal.Background),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				ui.Row().Key("set-custom-form").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						components.ImmersiveTextField(pal, "set-custom-url", a.sig.customSyncURL, a.t("settings.remote.customURLPlaceholder")).OnSubmit(applyCustom)
					})
					components.SecondaryButton(pal, a.t("settings.remote.customApply"), icons.check).Key("set-custom-apply").OnClick(applyCustom)
					ui.Show(func() bool {
						_ = a.sig.settingsRev.Get()
						return a.RemoteCustomURL() != ""
					}, func() {
						components.GhostButton(pal, a.t("settings.remote.customClear"), icons.closeX, pal.TextMuted, false).Key("set-custom-clear").OnClick(func() {
							_ = a.ConfigureCustomSyncURL("")
						})
					})
				})
				ui.Dynamic(func() {
					_ = a.sig.settingsRev.Get()
					if errMsg := a.RemoteCustomError(); errMsg != "" {
						ui.Text(errMsg).Style(s.FontSize(11), s.TextColor(pal.Danger))
					}
				})
			})
		})
	})
}

func (a *App) renderMobileSyncRelayRow(pal components.Palette, dividerAbove bool) {
	relaySig := ui.NewSignal(a.RelayEnabled)
	ui.Effect(func() {
		_ = a.sig.settingsRev.Get()
		if relaySig.Peek() != a.RelayEnabled {
			relaySig.Set(a.RelayEnabled)
		}
	})

	ui.Column().Key("set-mobile-relay").Style(s.Width(s.Fill)).Children(func() {
		components.InsetSettingRow(pal, dividerAbove, a.t("settings.general.relayTitle"), a.t("settings.general.relayDesc"), func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
				ui.Dynamic(func() {
					_ = a.sig.settingsRev.Get()
					st := a.RemoteRelayStatus()
					statusText := a.t("settings.general.relayStatusOff")
					statusCol := pal.TextMuted
					if a.RelayEnabled {
						switch st.State {
						case remote.RelayConnected:
							statusText = a.t("settings.general.relayStatusConnected")
							statusCol = pal.Success
						case remote.RelayConnecting:
							statusText = a.t("settings.general.relayStatusConnecting")
							statusCol = pal.Warning
						case remote.RelayReconnecting:
							statusText = a.t("settings.general.relayStatusReconnecting")
							statusCol = pal.Warning
						case remote.RelayAuthError:
							statusText = a.t("settings.general.relayStatusAuthError")
							statusCol = pal.Danger
						}
					}
					ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
						ui.Box().Style(
							s.Width(6),
							s.Height(6),
							s.Radius(components.RadiusPill),
							s.Background(statusCol),
							s.NoShrink(true),
						)
						ui.Text(statusText).Style(
							s.FontSize(11),
							s.TextColor(statusCol),
							s.SingleLine(true),
						)
					})
				})
				components.Switch(pal, "set-relay-toggle", relaySig, a.t("settings.general.relayTitle"), func(on bool) {
					if on {
						a.RelayEnabled = true
						a.savePreferences()
						if strings.TrimSpace(a.RelayURL) != "" && strings.TrimSpace(a.RelaySecret) != "" {
							_ = a.ConfigureRelay(a.RelayURL, a.RelaySecret, true)
						} else {
							a.markSettings()
						}
					} else {
						_ = a.ConfigureRelay(a.RelayURL, a.RelaySecret, false)
					}
				})
			})
		})

		ui.Show(func() bool {
			_ = a.sig.settingsRev.Get()
			return a.RelayEnabled
		}, func() {
			applyRelay := func() {
				_ = a.ConfigureRelay(a.sig.relayURL.Peek(), a.sig.relaySecret.Peek(), true)
			}
			pairRelay := func() {
				_ = a.PairRelayWithCode(a.sig.relayURL.Peek(), a.sig.relayPairCode.Peek())
			}
			ui.Box().Key("set-relay-card").Style(
				s.Width(s.Fill),
				s.Padding(10, 12),
				s.Margin(0, 0, 10, 0),
				s.Radius(10),
				s.Background(pal.Background),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					ui.Row().Key("set-relay-form").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							components.ImmersiveTextField(pal, "set-relay-url", a.sig.relayURL, a.t("settings.general.relayURLPlaceholder")).OnSubmit(applyRelay)
						})
						ui.Box().Style(s.Width(180), s.NoShrink(true)).Children(func() {
							components.ImmersiveTextField(pal, "set-relay-secret", a.sig.relaySecret, a.t("settings.general.relaySecretPlaceholder")).OnSubmit(applyRelay)
						})
						ui.Dynamic(func() {
							_ = a.sig.settingsRev.Get()
							st := a.RemoteRelayStatus()
							btnLabel := a.t("settings.general.relayConnect")
							if st.State == remote.RelayConnected || st.State == remote.RelayReconnecting {
								btnLabel = a.t("settings.general.relayReconnect")
							}
							components.SecondaryButton(pal, btnLabel, icons.refresh).Key("set-relay-apply").OnClick(applyRelay)
						})
					})
					ui.Row().Key("set-relay-onboard").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							components.ImmersiveTextField(pal, "set-relay-pair-code", a.sig.relayPairCode, a.t("settings.general.relayPairPlaceholder")).OnSubmit(pairRelay)
						})
						components.SecondaryButton(pal, a.t("settings.general.relayPairBtn"), icons.qrCode).Key("set-relay-pair-apply").OnClick(pairRelay)
						ui.Dynamic(func() {
							_ = a.sig.settingsRev.Get()
							oauthLabel := a.t("settings.general.relayOAuthBtn")
							if a.RelayOAuthPending {
								oauthLabel = a.t("settings.general.relayOAuthCancel")
							}
							components.SecondaryButton(pal, oauthLabel, icons.globe).Key("set-relay-oauth").OnClick(func() {
								if a.RelayOAuthPending {
									a.CancelRelayOAuth()
								} else {
									_ = a.ConnectRelayViaOAuth(a.sig.relayURL.Peek())
								}
							})
						})
					})
					ui.Dynamic(func() {
						_ = a.sig.settingsRev.Get()
						st := a.RemoteRelayStatus()
						if a.RelayOAuthPending {
							ui.Text(a.t("settings.general.relayOAuthWaiting")).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
						}
						if st.PublicURL != "" && st.State == remote.RelayConnected {
							ui.Row().Key("set-relay-public").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
								ui.Text(st.PublicURL).Style(
									s.FontSize(11),
									s.Font(pal.EffectiveMonoFont()),
									s.TextColor(pal.TextSecondary),
									s.SingleLine(true),
								)
								components.SecondaryButton(pal, a.t("settings.general.mobileSyncCopy"), icons.copyIcon).Key("set-relay-copy-url").OnClick(func() {
									ui.Current().WriteClipboard(st.PublicURL)
								})
							})
						}
						if errMsg := a.RemoteRelayError(); errMsg != "" {
							ui.Text(errMsg).Style(s.FontSize(11), s.TextColor(pal.Danger))
						}
					})
				})
			})
		})
	})
}

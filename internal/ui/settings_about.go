package mycodeui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"mycode/internal/agent"
	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type mesoAboutTokens struct {
	heroBg       s.Color
	heroRim      s.Color
	heroDot      s.Color
	licHeroBg    s.Color
	licHeroRim   s.Color
	licHeroDot   s.Color
	pedestalBg   s.Color
	pedestalRim  s.Color
	pedestalShad s.Color
	indigoPedBg  s.Color
	indigoPedRim s.Color
	accentFg     s.Color
	accentBg     s.Color
	indigoFg     s.Color
	indigoBg     s.Color
	emeraldFg    s.Color
	emeraldBg    s.Color
	amberFg      s.Color
	amberBg      s.Color
}

var (
	aboutTokensOnce sync.Once
	aboutTokensVal  mesoAboutTokens
)

func mesoAboutPalette() mesoAboutTokens {
	aboutTokensOnce.Do(func() {
		aboutTokensVal = mesoAboutTokens{
			heroBg:       s.LightDark(s.Hex("#F6F8FC"), s.Oklch(0.228, 0.008, 255)),
			heroRim:      s.LightDark(s.RGBA(37, 99, 235, 0.16), s.RGBA(96, 165, 250, 0.22)),
			heroDot:      s.LightDark(s.RGBA(37, 99, 235, 0.09), s.RGBA(96, 165, 250, 0.12)),
			licHeroBg:    s.LightDark(s.Hex("#F7F6FC"), s.Oklch(0.228, 0.010, 275)),
			licHeroRim:   s.LightDark(s.RGBA(94, 92, 230, 0.17), s.RGBA(129, 140, 248, 0.24)),
			licHeroDot:   s.LightDark(s.RGBA(94, 92, 230, 0.09), s.RGBA(129, 140, 248, 0.12)),
			pedestalBg:   s.LightDark(s.Hex("#FFFFFF"), s.Hex("#FFFFFF")),
			pedestalRim:  s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(255, 255, 255, 0.16)),
			pedestalShad: s.LightDark(s.RGBA(0, 0, 0, 0.07), s.RGBA(0, 0, 0, 0.30)),
			indigoPedBg:  s.LightDark(s.Hex("#FFFFFF"), s.Oklch(0.255, 0.025, 275)),
			indigoPedRim: s.LightDark(s.RGBA(94, 92, 230, 0.24), s.RGBA(129, 140, 248, 0.32)),
			accentFg:     s.LightDark(s.Hex("#0066CC"), s.Hex("#60A5FA")),
			accentBg:     s.LightDark(s.RGBA(0, 102, 204, 0.10), s.RGBA(96, 165, 250, 0.17)),
			indigoFg:     s.LightDark(s.Hex("#5E5CE6"), s.Hex("#818CF8")),
			indigoBg:     s.LightDark(s.RGBA(94, 92, 230, 0.11), s.RGBA(129, 140, 248, 0.18)),
			emeraldFg:    s.LightDark(s.Hex("#059669"), s.Hex("#34D399")),
			emeraldBg:    s.LightDark(s.RGBA(16, 185, 129, 0.11), s.RGBA(52, 211, 153, 0.17)),
			amberFg:      s.LightDark(s.Hex("#B45309"), s.Hex("#FBBF24")),
			amberBg:      s.LightDark(s.RGBA(217, 119, 6, 0.11), s.RGBA(251, 191, 36, 0.17)),
		}
	})
	return aboutTokensVal
}

func (a *App) settingsBi(zh, en string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(a.lang())), "zh") {
		return zh
	}
	return en
}

func formatGoToolchainVersion(raw string) string {
	v := strings.TrimSpace(raw)
	if strings.HasPrefix(v, "go") && len(v) > 2 {
		return "Go " + v[2:]
	}
	if v == "" {
		return "Go"
	}
	return v
}

func formatRuntimeOSName(goos string) string {
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "darwin":
		return "macOS"
	case "linux":
		return "Linux"
	case "windows":
		return "Windows"
	default:
		return goos
	}
}

func compactDisplayPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if p == home {
			return "~"
		}
		if strings.HasPrefix(p, home+string(filepath.Separator)) {
			return "~" + p[len(home):]
		}
	}
	return p
}

func (a *App) installedCLICount() int {
	n := 0
	for _, st := range a.CLIStatus {
		if st.Installed {
			n++
		}
	}
	return n
}

func (a *App) buildAboutDiagnosticsSummary() string {
	ver := "v" + strings.TrimPrefix(a.currentAppVersion(), "v")
	goVer := formatGoToolchainVersion(runtime.Version())
	osLabel := fmt.Sprintf("%s/%s", formatRuntimeOSName(runtime.GOOS), runtime.GOARCH)
	installedPlugins := a.cachedInstalledPlugins()
	enabledPlugins := 0
	for _, pl := range installedPlugins {
		if pl.Enabled {
			enabledPlugins++
		}
	}
	wsName := strings.TrimSpace(a.WorkspaceName)
	if wsName == "" {
		wsName = "MyCode Workspace"
	}
	cfgDir := compactDisplayPath(filepath.Dir(a.PrefsPath))
	if strings.TrimSpace(a.PrefsPath) == "" {
		cfgDir = "—"
	}
	lines := []string{
		fmt.Sprintf("MyCode %s", ver),
		fmt.Sprintf("Toolchain: %s (CGO_ENABLED=0 · MyGo Native GPU)", goVer),
		fmt.Sprintf("Platform: %s", osLabel),
		fmt.Sprintf("Workspace: %s (%d repos · %d threads)", wsName, len(a.Repos), len(a.Threads)),
		fmt.Sprintf("Agents: %d enabled · %d CLI detected", a.enabledAgentCount(), a.installedCLICount()),
		fmt.Sprintf("Plugins: %d enabled / %d installed (safe_mode=%v)", enabledPlugins, len(installedPlugins), a.cachedPluginSafeMode()),
		fmt.Sprintf("Config Dir: %s", cfgDir),
	}
	return strings.Join(lines, "\n")
}

// renderSettingsAbout renders the Meso-styled About Software settings page,
// including the Brand Hero card, 4-column live runtime snapshot, the relocated
// Updates & Onboarding section, 2x2 Architecture Highlights, Build & Runtime
// specifications, and Quick Navigation cards.
func (a *App) renderSettingsAbout(pal components.Palette, q string) bool {
	updTitle := a.t("settings.general.updates")
	updDesc := a.tf("settings.general.updatesDesc", map[string]any{"version": a.currentAppVersion()})
	autoUpdTitle, autoUpdDesc := a.t("settings.general.autoUpdate"), a.t("settings.general.autoUpdateDesc")
	obTitle, obDesc := a.t("settings.general.setupGuide"), a.t("settings.general.setupGuideDesc")

	showUpd := matchesQuery(q, updTitle, updDesc, "update", "version", "release", "更新", "版本")
	showAutoUpd := matchesQuery(q, autoUpdTitle, autoUpdDesc, "update", "auto", "更新", "自动")
	showOb := matchesQuery(q, obTitle, obDesc, "onboarding", "wizard", "guide", "引导", "向导")
	showAboutMeta := matchesQuery(q, a.t("settings.nav.about"), a.t("settings.group.about"), a.t("settings.about.subtitle"),
		"mycode", "about", "version", "architecture", "worktree", "zero-cgo", "mygo", "ghostty", "关于", "软件", "架构", "版本", "诊断")

	if !showUpd && !showAutoUpd && !showOb && !showAboutMeta {
		return false
	}

	at := mesoAboutPalette()
	verTag := "v" + strings.TrimPrefix(a.currentAppVersion(), "v")
	goVer := formatGoToolchainVersion(runtime.Version())
	osName := formatRuntimeOSName(runtime.GOOS)
	platformShort := fmt.Sprintf("%s · %s", osName, runtime.GOARCH)

	installedPlugins := a.cachedInstalledPlugins()
	enabledPlugins := 0
	for _, pl := range installedPlugins {
		if pl.Enabled {
			enabledPlugins++
		}
	}
	cliDetected := a.installedCLICount()
	enabledAgents := a.enabledAgentCount()

	ui.Column().Key("sec-about").Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
		if q != "" {
			renderSettingsSectionHeader(pal, a.t("settings.nav.about"), a.t("settings.about.subtitle"))
		}

		// 1. Optical Brand Hero Card
		if q == "" || showAboutMeta {
			a.renderAboutHeroCard(pal, at, verTag, platformShort)
		}

		// 2. 4-Column Live Runtime Snapshot Strip
		if q == "" {
			pluginVal := a.settingsBi(fmt.Sprintf("%d 个已启用", enabledPlugins), fmt.Sprintf("%d Enabled", enabledPlugins))
			pluginSub := a.settingsBi(fmt.Sprintf("共 %d 个已安装", len(installedPlugins)), fmt.Sprintf("%d installed", len(installedPlugins)))
			if a.cachedPluginSafeMode() {
				pluginVal = a.settingsBi("安全模式", "Safe Mode")
				pluginSub = a.settingsBi("插件已暂停", "Plugins paused")
			}

			type aboutKPI struct {
				key   string
				icon  *ui.SVG
				bg    s.Color
				fg    s.Color
				label string
				value string
				sub   string
			}
			kpis := []aboutKPI{
				{
					key:   "about-kpi-ver",
					icon:  icons.cpu,
					bg:    at.accentBg,
					fg:    at.accentFg,
					label: a.settingsBi("当前版本", "App Version"),
					value: verTag,
					sub:   goVer + " · Zero-CGO",
				},
				{
					key:   "about-kpi-ws",
					icon:  icons.folder,
					bg:    at.indigoBg,
					fg:    at.indigoFg,
					label: a.settingsBi("工作区规模", "Workspace"),
					value: a.settingsBi(fmt.Sprintf("%d 个项目", len(a.Repos)), fmt.Sprintf("%d Projects", len(a.Repos))),
					sub:   a.settingsBi(fmt.Sprintf("%d 个活跃对话", len(a.Threads)), fmt.Sprintf("%d threads", len(a.Threads))),
				},
				{
					key:   "about-kpi-agents",
					icon:  icons.terminal,
					bg:    at.emeraldBg,
					fg:    at.emeraldFg,
					label: a.settingsBi("Agent 生态", "Coding Agents"),
					value: a.settingsBi(fmt.Sprintf("%d 个已启用", enabledAgents), fmt.Sprintf("%d Active", enabledAgents)),
					sub:   a.settingsBi(fmt.Sprintf("%d 个本地 CLI", cliDetected), fmt.Sprintf("%d local CLIs", cliDetected)),
				},
				{
					key:   "about-kpi-plugins",
					icon:  icons.plugin,
					bg:    at.amberBg,
					fg:    at.amberFg,
					label: a.settingsBi("插件扩展", "Extensions"),
					value: pluginVal,
					sub:   pluginSub,
				},
			}

			ui.Row().Key("about-kpi-strip").Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Stretch)).Children(func() {
				for _, it := range kpis {
					card := it
					ui.Column().Key(card.key).Style(
						s.Grow(1),
						s.MinWidth(0),
						s.Padding(11, 13),
						s.Radius(13),
						components.SettingsGroupSurface(pal),
						s.Gap(5),
					).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7)).Children(func() {
							components.AppIconTile(card.icon, card.bg, card.fg, 24)
							ui.Text(card.label).Style(
								s.FontSize(11),
								s.FontWeight(components.WeightMedium),
								s.TextColor(pal.TextMuted),
								s.SingleLine(true),
								s.MinWidth(0),
							)
						})
						ui.Text(card.value).Style(
							s.FontSize(15),
							s.FontWeight(components.WeightSemibold),
							s.FontFeatures(components.TabularNums),
							s.TextColor(pal.Text),
							s.SingleLine(true),
						)
						ui.Text(card.sub).Style(
							s.FontSize(10.5),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
						)
					})
				}
			})
		}

		// 3. Relocated Updates & Onboarding Section (moved from General)
		if showUpd || showAutoUpd || showOb {
			components.GroupedSection(pal, "set-grp-gen-upd", a.t("settings.general.groupUpdates"), "", func() {
				first := true
				if showUpd {
					components.InsetSettingRow(pal, !first, updTitle, updDesc, func() {
						ui.Dynamic(func() {
							_ = a.sig.settingsRev.Get()
							_ = a.sig.overlayRev.Get()
							ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								switch a.Update.Phase {
								case UpdateReady:
									components.PrimaryButton(pal, a.t("update.restartAndUpdate"), icons.refresh).
										Key("about-update-apply").
										OnClick(func() {
											a.ApplyStagedUpdate()
											a.markOverlays()
										})
								case UpdateAvailable:
									ver := ""
									if a.Update.Release != nil {
										ver = a.Update.Release.Version
									}
									components.PrimaryButton(pal, a.tf("update.sidebarPill", map[string]any{"version": ver}), icons.arrowDown).
										Key("about-update-avail").
										OnClick(func() {
											a.Update.ModalOpen = true
											a.markOverlays()
										})
								case UpdateDownloading, UpdateVerifying:
									components.SecondaryButton(pal, a.tf("update.sidebarDownloading", map[string]any{"pct": a.updateProgressPct()}), nil).
										Key("about-update-progress").
										OnClick(func() {
											a.Update.ModalOpen = true
											a.markOverlays()
										})
								case UpdateChecking, UpdateUpToDate, UpdateError, UpdateIdle:
									morphState := components.ActionIdle
									switch a.Update.Phase {
									case UpdateChecking:
										morphState = components.ActionPending
									case UpdateUpToDate:
										morphState = components.ActionSuccess
									case UpdateError:
										morphState = components.ActionError
									}
									if a.Update.Phase == UpdateUpToDate {
										components.Badge(at.emeraldBg, at.emeraldFg, a.settingsBi("已是最新", "Up to date"))
									}
									components.ActionMorphButton(pal, components.ActionMorphSpec{
										Key:          "about-update-check",
										State:        morphState,
										IdleIcon:     icons.refresh,
										SuccessIcon:  icons.check,
										ErrorIcon:    icons.alertCircle,
										IdleLabel:    a.t("update.checkNow"),
										PendingLabel: a.settingsBi("检查中…", "Checking…"),
										SuccessLabel: a.t("update.checkNow"),
										ErrorLabel:   a.t("update.checkNow"),
										OnClick: func() {
											a.CheckForUpdates(true)
											a.markOverlays()
										},
									})
								default:
									components.SecondaryButton(pal, a.t("update.checkNow"), icons.refresh).
										Key("about-update-check").
										OnClick(func() {
											a.CheckForUpdates(true)
											a.markOverlays()
										})
								}
							})
						})
					})
					first = false
				}

				if showAutoUpd {
					components.InsetSettingRow(pal, !first, autoUpdTitle, autoUpdDesc, func() {
						autoSig := ui.NewSignal(!a.DisableAutoUpdate)
						components.Switch(pal, "set-auto-update", autoSig, "Toggle "+autoUpdTitle, func(on bool) {
							a.DisableAutoUpdate = !on
							a.sig.disableAutoUpdate.Set(a.DisableAutoUpdate)
							a.savePreferences()
						})
					})
					first = false
				}

				if showOb {
					components.InsetSettingRow(pal, !first, obTitle, obDesc, func() {
						components.SecondaryButton(pal, a.t("settings.general.reopenGuide"), nil).
							Key("about-reopen-guide").
							OnClick(func() {
								a.ShowSettings = false
								a.OpenOnboarding()
								a.Sync()
							})
					})
				}
			})
		}

		// 4. 2x2 Core Architecture Highlights
		if q == "" || showAboutMeta {
			a.renderAboutArchitectureHighlights(pal, at)
		}

		// 5. Build & Runtime Environment Specification
		if q == "" || showAboutMeta {
			a.renderAboutEnvironmentSpecs(pal, at, goVer, osName)
		}

		// 6. 3-Column Quick Navigation Cards
		if q == "" {
			a.renderAboutQuickLinks(pal, at)
		}

		// 7. Quiet Attribution Footer
		if q == "" {
			ui.Row().Key("about-footer").Style(s.Width(s.Fill), s.Padding(4, 0, 2, 0), s.Justify(s.Center), s.Align(s.Center)).Children(func() {
				ui.Text(fmt.Sprintf("MyCode %s · MIT License · Copyright © 2026 MuRong · Crafted with Go & MyGo", verTag)).Style(
					s.FontSize(11),
					s.TextColor(pal.TextMuted.Alpha(0.8)),
					s.SingleLine(true),
				)
			})
		}
	})
	return true
}

func (a *App) renderAboutHeroCard(pal components.Palette, at mesoAboutTokens, verTag, platformShort string) {
	hero := ui.Column().Key("about-hero-card").Style(
		s.Width(s.Fill),
		s.Padding(18, 20),
		s.Radius(16),
		s.Background(at.heroBg),
		s.BorderWidth(1),
		s.BorderColor(at.heroRim),
		s.Gap(12),
		s.Overflow(s.Clip),
	)
	hero.Draw(func(p *ui.Painter, r ui.Rect) {
		// Delicate architectural dot-matrix accent in the right region.
		if r.W > 360 && r.H > 56 {
			dotStart := r.X + r.W*0.64
			dotEnd := r.X + r.W - 18
			for x := dotStart; x <= dotEnd; x += 14 {
				for y := r.Y + 14; y <= r.Y+r.H-14; y += 14 {
					p.Fill(ui.Rect{X: x - 1, Y: y - 1, W: 2, H: 2}, at.heroDot, 1)
				}
			}
		}
	})
	hero.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(16), s.Wrap(true)).Children(func() {
			// Elevated 64x64 MyCode Swirl Vortex Brand Pedestal
			ui.Box().Key("about-brand-pedestal").Style(
				s.Width(64),
				s.Height(64),
				s.Radius(16),
				s.Background(at.pedestalBg),
				s.BorderWidth(1),
				s.BorderColor(at.pedestalRim),
				s.Shadow(s.BoxShadow{Y: 4, Blur: 14, Color: at.pedestalShad}),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Overflow(s.Clip),
				s.NoShrink(true),
			).Children(func() {
				renderBrandIcon(icons.logo, 56, pal.Text)
			})

			// Brand Identity & Tagline
			ui.Column().Style(s.Grow(1), s.MinWidth(240), s.Gap(5)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(at.accentFg), s.NoShrink(true))
					ui.Text(a.settingsBi("关于 MyCode", "About MyCode")).Style(
						s.FontSize(11.5),
						s.FontWeight(components.WeightMedium),
						s.TextColor(at.accentFg),
						s.SingleLine(true),
					)
				})
				ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
					ui.Text("MyCode").Style(
						s.FontSize(22),
						s.FontWeight(components.WeightSemibold),
						s.LetterSpacing(components.TrackingHeading),
						s.TextColor(pal.Text),
						s.SingleLine(true),
					)
					components.Badge(at.accentBg, at.accentFg, verTag)
					components.Badge(pal.SurfaceActive, pal.TextSecondary, platformShort)
					components.Badge(at.emeraldBg, at.emeraldFg, "MIT")
				})
				ui.Text(a.settingsBi("原生多智能体并发编程工作台", "Native Multi-Agent Coding Workspace")).Style(
					s.FontSize(13),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.TextSecondary),
				)
				ui.Text(a.settingsBi(
					"Git Worktree 并行隔离 · Zero-CGO 原生 GPU 引擎 · L0/L1/L2 可信沙箱插件生态",
					"Git Worktree isolation · Zero-CGO native GPU engine · L0/L1/L2 sandboxed plugin ecosystem",
				)).Style(
					s.FontSize(11.5),
					s.TextColor(pal.TextMuted),
				)
			})

			// Right-aligned Copy Diagnostics CTA
			components.SecondaryButton(pal, a.settingsBi("复制诊断信息", "Copy Diagnostics"), icons.copyIcon).
				Key("about-copy-diagnostics").
				Style(s.NoShrink(true)).
				OnClick(func() {
					a.writeClipboardText(a.buildAboutDiagnosticsSummary())
					a.toast(a.settingsBi("已复制系统与运行环境信息", "System diagnostics copied"))
				})
		})
	})
}

func (a *App) renderAboutArchitectureHighlights(pal components.Palette, at mesoAboutTokens) {
	type pillar struct {
		key   string
		icon  *ui.SVG
		bg    s.Color
		fg    s.Color
		title string
		tag   string
		desc  string
	}
	pillars := []pillar{
		{
			key:   "about-pillar-wt",
			icon:  icons.branch,
			bg:    at.accentBg,
			fg:    at.accentFg,
			title: a.settingsBi("Worktree 并行隔离", "Worktree Isolation"),
			tag:   "Git Worktree",
			desc: a.settingsBi(
				"每个 Agent 会话运行在独立分支与工作树中，支持跨仓库聚合 Diff 审阅、分屏协作与一键创建 PR。",
				"Runs every agent session in its own Git branch and worktree with unified Diff review, split panes, and PR creation.",
			),
		},
		{
			key:   "about-pillar-gpu",
			icon:  icons.cpu,
			bg:    at.indigoBg,
			fg:    at.indigoFg,
			title: a.settingsBi("零 CGO 原生 GPU 内核", "Zero-CGO Native GPU"),
			tag:   "CGO=0",
			desc: a.settingsBi(
				"全栈纯 Go 编译构建，依托 MyGo 原生图形渲染与嵌入式 libghostty-vt 终端引擎，启动快、低内存占用。",
				"100% pure-Go build powered by MyGo native GPU rendering and embedded libghostty-vt for instant startup and low RAM.",
			),
		},
		{
			key:   "about-pillar-agents",
			icon:  icons.terminal,
			bg:    at.emeraldBg,
			fg:    at.emeraldFg,
			title: a.settingsBi("多智能体统一编排", "Multi-Agent Orchestration"),
			tag:   "ACP / CLI",
			desc: a.settingsBi(
				"原生调度 Claude Code、Codex、Antigravity 及丰富的社区扩展 Agent，统一工具审批门禁与成本分析。",
				"Orchestrates Claude Code, Codex, Antigravity, and extensible ACP agents with unified approvals and cost tracking.",
			),
		},
		{
			key:   "about-pillar-plugins",
			icon:  icons.shield,
			bg:    at.amberBg,
			fg:    at.amberFg,
			title: a.settingsBi("可信沙箱插件架构", "Sandboxed Plugin Host"),
			tag:   "WASM / Sidecar",
			desc: a.settingsBi(
				"支持 wazero Wasm 沙箱、L2 Sidecar 与声明式 UI 补丁，内置 Ed25519 签名校验与安全模式一键回退。",
				"Supports wazero Wasm sandboxes, supervised L2 sidecars, and declarative UI patches with Ed25519 signature verification.",
			),
		},
	}

	ui.Column().Key("about-highlights-section").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 4), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text(a.settingsBi("核心架构亮点", "Core Architecture Highlights")).Style(
				s.FontSize(12.5),
				s.FontWeight(components.WeightSemibold),
				s.TextColor(pal.Text),
			)
			ui.Text(a.settingsBi("4 项底层技术基座", "4 Core Pillars")).Style(
				s.FontSize(11),
				s.TextColor(pal.TextMuted),
			)
		})

		for row := 0; row < len(pillars); row += 2 {
			end := min(row+2, len(pillars))
			ui.Row().Key(fmt.Sprintf("about-pillars-r%d", row)).Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Stretch)).Children(func() {
				for _, p := range pillars[row:end] {
					item := p
					ui.Row().Key(item.key).Style(
						s.Grow(1),
						s.MinWidth(0),
						s.Padding(13, 14),
						s.Radius(13),
						components.SettingsGroupSurface(pal),
						s.Align(s.Start),
						s.Gap(11),
					).Children(func() {
						components.AppIconTile(item.icon, item.bg, item.fg, 32)
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
								ui.Text(item.title).Style(
									s.FontSize(12.5),
									s.FontWeight(components.WeightSemibold),
									s.TextColor(pal.Text),
									s.SingleLine(true),
								)
								components.Badge(pal.SurfaceActive, pal.TextMuted, item.tag)
							})
							ui.Text(item.desc).Style(
								s.FontSize(11.5),
								s.TextColor(pal.TextMuted),
							)
						})
					})
				}
			})
		}
	})
}

func (a *App) renderAboutEnvironmentSpecs(pal components.Palette, at mesoAboutTokens, goVer, osName string) {
	cfgDir := compactDisplayPath(filepath.Dir(a.PrefsPath))
	if strings.TrimSpace(a.PrefsPath) == "" {
		cfgDir = "~/.config/mycode"
	}
	components.GroupedSettings(pal, "about-env-specs", a.settingsBi("构建与运行环境", "Build & Runtime Environment"), "", func(g *components.SettingGroup) {
		g.Row(
			a.settingsBi("构建工具链", "Build Toolchain"),
			a.settingsBi("纯 Go 零 CGO 编译链路与原生图形引擎", "Pure-Go Zero-CGO build pipeline and native GPU renderer"),
			func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Text(goVer+" · MyGo GPU").Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true))
					components.Badge(at.accentBg, at.accentFg, "CGO=0")
				})
			},
		)
		g.Row(
			a.settingsBi("运行平台与架构", "Platform & Architecture"),
			a.settingsBi("当前桌面宿主操作系统与处理器指令集", "Active host operating system and CPU instruction set"),
			func() {
				ui.Text(fmt.Sprintf("%s (%s · %s)", a.settingsBi("原生 GPU 桌面端", "Native GPU Desktop"), osName, runtime.GOARCH)).Style(
					s.FontSize(12),
					s.TextColor(pal.TextSecondary),
					s.SingleLine(true),
				)
			},
		)
		g.Row(
			a.settingsBi("内嵌终端与沙箱内核", "Terminal & Sandbox Runtime"),
			a.settingsBi("用于交互式 TUI 与 L1 插件执行的底层引擎", "Underlying engines for interactive TUI and L1 plugin isolation"),
			func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					components.Badge(pal.SurfaceActive, pal.TextSecondary, "libghostty-vt")
					components.Badge(pal.SurfaceActive, pal.TextSecondary, "wazero")
				})
			},
		)
		g.Row(
			a.settingsBi("主力 Agent 适配", "Core Agent Support"),
			a.settingsBi("内置主力 Agent 与开放式 ACP / 插件扩展生态", "Built-in core agents plus extensible ACP plugin adapters"),
			func() {
				ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					for _, p := range []agent.Provider{agent.ProviderClaude, agent.ProviderCodex, agent.ProviderAntigravity} {
						name := string(p)
						switch p {
						case agent.ProviderClaude:
							name = "Claude"
						case agent.ProviderCodex:
							name = "Codex"
						case agent.ProviderAntigravity:
							name = "Antigravity"
						}
						components.Badge(pal.SurfaceActive, pal.TextSecondary, name)
					}
				})
			},
		)
		g.Row(
			a.settingsBi("本地数据与配置目录", "Local Config & Data Path"),
			a.settingsBi("偏好设置、插件数据库与本地工作区状态存储位置", "Storage location for preferences, plugin DB, and local state"),
			func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Text(cfgDir).Style(
						s.Font(pal.EffectiveMonoFont()),
						s.FontSize(11),
						s.TextColor(pal.TextMuted),
						s.SingleLine(true),
					)
					components.GhostButton(pal, a.settingsBi("复制", "Copy"), icons.copyIcon, pal.TextSecondary, false).
						Key("about-copy-cfgdir").
						OnClick(func() {
							raw := filepath.Dir(a.PrefsPath)
							if strings.TrimSpace(a.PrefsPath) == "" {
								raw = cfgDir
							}
							a.writeClipboardText(raw)
							a.toast(a.t("toast.copied"))
						})
				})
			},
		)
	})
}

func (a *App) renderAboutQuickLinks(pal components.Palette, at mesoAboutTokens) {
	type qLink struct {
		key     string
		icon    *ui.SVG
		bg      s.Color
		fg      s.Color
		title   string
		sub     string
		onClick func()
	}
	links := []qLink{
		{
			key:   "about-link-licenses",
			icon:  icons.scale,
			bg:    at.indigoBg,
			fg:    at.indigoFg,
			title: a.t("settings.nav.licenses"),
			sub:   a.settingsBi("查看 MyGo、Ghostty 与开源声明", "View MyGo, Ghostty & OSS notices"),
			onClick: func() {
				a.selectSettingsSection(settingsSecLicenses)
			},
		},
		{
			key:   "about-link-plugins",
			icon:  icons.plugin,
			bg:    at.accentBg,
			fg:    at.accentFg,
			title: a.t("plugins.centerTitle"),
			sub:   a.settingsBi("浏览官方签名插件与扩展市场", "Browse signed official extensions"),
			onClick: func() {
				a.OpenPluginCenter()
			},
		},
		{
			key:   "about-link-appearance",
			icon:  icons.paletteIcon,
			bg:    at.emeraldBg,
			fg:    at.emeraldFg,
			title: a.t("settings.nav.appearance"),
			sub:   a.settingsBi("切换明暗主题、字号与排版", "Switch theme, font size & layout"),
			onClick: func() {
				a.selectSettingsSection(settingsSecAppearance)
			},
		},
	}

	ui.Column().Key("about-quick-links").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, 4)).Children(func() {
			ui.Text(a.settingsBi("快捷入口", "Quick Access")).Style(
				s.FontSize(12.5),
				s.FontWeight(components.WeightSemibold),
				s.TextColor(pal.Text),
			)
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Stretch)).Children(func() {
			for _, lk := range links {
				item := lk
				btn := ui.ButtonBase().Key(item.key).Label(item.title).Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Padding(12, 13),
					s.Radius(13),
					components.SettingsGroupSurface(pal),
					s.Gap(10),
					s.Align(s.Center),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.PressScale(0.985),
					components.HoverTransition,
				).OnClick(item.onClick)
				btn.Children(func() {
					components.AppIconTile(item.icon, item.bg, item.fg, 32)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(item.title).Style(
							s.FontSize(12.5),
							s.FontWeight(components.WeightSemibold),
							s.TextColor(pal.Text),
							s.SingleLine(true),
						)
						ui.Text(item.sub).Style(
							s.FontSize(11),
							s.TextColor(pal.TextMuted),
							s.SingleLine(true),
						)
					})
					ui.Icon(icons.chevronR).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.NoShrink(true))
				})
			}
		})
	})
}

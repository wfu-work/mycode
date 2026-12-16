package mycodeui

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/pluginhost"
	"mycode/internal/pluginhost/signing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) openPluginInstallModal(defaultTab int) {
	st := a.ensurePluginCenterState()
	a.cancelPluginRemoteFetch()
	if defaultTab < 0 || defaultTab > 1 {
		defaultTab = 0
	}
	st.installTabSig.Set(defaultTab)
	st.installErrorSig.Set("")
	st.installStatusSig.Set("")
	st.installProgressSig.Set(-1)
	st.installBusySig.Set(false)
	st.installCandidates = nil
	st.installResolvedLabel = ""
	st.installModalOpen.Set(true)
	a.markOverlays()
}

func (a *App) closePluginInstallModal() {
	st := a.ensurePluginCenterState()
	a.cancelPluginRemoteFetch()
	st.installModalOpen.Set(false)
	st.installErrorSig.Set("")
	st.installStatusSig.Set("")
	st.installProgressSig.Set(-1)
	st.installBusySig.Set(false)
	st.installCandidates = nil
	st.installResolvedLabel = ""
	a.markOverlays()
}

func (a *App) cancelPluginRemoteFetch() {
	st := a.ensurePluginCenterState()
	st.installOpID++
	if st.installCancel != nil {
		st.installCancel()
		st.installCancel = nil
	}
	st.installBusySig.Set(false)
	st.installStatusSig.Set("")
	st.installProgressSig.Set(-1)
}

func (a *App) startPluginRemoteResolve() {
	st := a.ensurePluginCenterState()
	if a.Plugins == nil {
		st.installErrorSig.Set(a.t("plugins.hostUnavailable"))
		return
	}
	rawURL := strings.TrimSpace(st.installURLSig.Peek())
	if rawURL == "" {
		st.installErrorSig.Set(a.t("plugins.remoteURLEmpty"))
		return
	}

	a.cancelPluginRemoteFetch()
	opID := st.installOpID
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	st.installCancel = cancel
	st.installErrorSig.Set("")
	st.installCandidates = nil
	st.installResolvedLabel = ""
	st.installBusySig.Set(true)
	st.installProgressSig.Set(-1)
	st.installStatusSig.Set(a.t("plugins.remoteStageResolving"))
	a.markOverlays()

	opts := pluginhost.RemoteInstallOptions{
		GitHubToken:    strings.TrimSpace(st.installTokenSig.Peek()),
		ExpectedSHA256: strings.TrimSpace(st.installSHA256Sig.Peek()),
		OnProgress: func(p pluginhost.RemoteDownloadProgress) {
			a.reportRemoteInstallProgress(opID, p)
		},
	}

	execResolve := func() (*pluginhost.RemoteResolution, *pluginhost.StagedRemotePlugin, error) {
		res, err := a.Plugins.ResolveRemoteSource(ctx, rawURL, opts)
		if err != nil {
			return nil, nil, err
		}
		if len(res.Candidates) == 0 {
			return nil, nil, pluginhost.ErrNoPluginAssetsInRelease
		}
		if len(res.Candidates) > 1 {
			return res, nil, nil
		}
		staged, serr := a.Plugins.StageRemoteCandidate(ctx, res.Candidates[0], opts)
		if serr != nil {
			return res, nil, serr
		}
		return res, staged, nil
	}

	onDone := func(res *pluginhost.RemoteResolution, staged *pluginhost.StagedRemotePlugin, err error) {
		cancel()
		if st.installOpID != opID {
			if staged != nil {
				a.Plugins.CleanupStagedArchive(staged.StagedPath)
			}
			return
		}
		st.installCancel = nil
		st.installBusySig.Set(false)
		st.installStatusSig.Set("")
		st.installProgressSig.Set(-1)

		if err != nil {
			if errors.Is(err, context.Canceled) {
				a.markOverlays()
				return
			}
			st.installErrorSig.Set(a.formatRemoteInstallError(err))
			a.markOverlays()
			return
		}
		if staged != nil {
			a.openStagedRemotePermissionReview(staged)
			return
		}
		if res != nil && len(res.Candidates) > 1 {
			st.installCandidates = append([]pluginhost.RemoteCandidate(nil), res.Candidates...)
			st.installResolvedLabel = res.DisplayLabel
			a.markOverlays()
		}
	}

	if a.Win != nil {
		go func() {
			res, staged, err := execResolve()
			a.runOnUI(func() { onDone(res, staged, err) })
		}()
		return
	}
	res, staged, err := execResolve()
	onDone(res, staged, err)
}

func (a *App) stagePluginRemoteCandidate(cand pluginhost.RemoteCandidate) {
	st := a.ensurePluginCenterState()
	if a.Plugins == nil {
		st.installErrorSig.Set(a.t("plugins.hostUnavailable"))
		return
	}

	a.cancelPluginRemoteFetch()
	opID := st.installOpID
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	st.installCancel = cancel
	st.installErrorSig.Set("")
	st.installBusySig.Set(true)
	st.installProgressSig.Set(-1)
	st.installStatusSig.Set(a.t("plugins.remoteStageDownloading"))
	a.markOverlays()

	opts := pluginhost.RemoteInstallOptions{
		GitHubToken:    strings.TrimSpace(st.installTokenSig.Peek()),
		ExpectedSHA256: strings.TrimSpace(st.installSHA256Sig.Peek()),
		OnProgress: func(p pluginhost.RemoteDownloadProgress) {
			a.reportRemoteInstallProgress(opID, p)
		},
	}

	onDone := func(staged *pluginhost.StagedRemotePlugin, err error) {
		cancel()
		if st.installOpID != opID {
			if staged != nil {
				a.Plugins.CleanupStagedArchive(staged.StagedPath)
			}
			return
		}
		st.installCancel = nil
		st.installBusySig.Set(false)
		st.installStatusSig.Set("")
		st.installProgressSig.Set(-1)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				a.markOverlays()
				return
			}
			st.installErrorSig.Set(a.formatRemoteInstallError(err))
			a.markOverlays()
			return
		}
		a.openStagedRemotePermissionReview(staged)
	}

	if a.Win != nil {
		go func() {
			staged, err := a.Plugins.StageRemoteCandidate(ctx, cand, opts)
			a.runOnUI(func() { onDone(staged, err) })
		}()
		return
	}
	staged, err := a.Plugins.StageRemoteCandidate(ctx, cand, opts)
	onDone(staged, err)
}

func (a *App) openStagedRemotePermissionReview(staged *pluginhost.StagedRemotePlugin) {
	st := a.ensurePluginCenterState()
	if staged == nil {
		return
	}
	st.installModalOpen.Set(false)
	st.installCandidates = nil
	st.installResolvedLabel = ""
	st.installErrorSig.Set("")
	if st.permStagedPath != "" && st.permStagedPath != staged.StagedPath && a.Plugins != nil {
		a.Plugins.CleanupStagedArchive(st.permStagedPath)
	}
	st.permStagedPath = staged.StagedPath
	a.openPluginPermissionModal(staged.Entry)
}

func (a *App) reportRemoteInstallProgress(opID int64, p pluginhost.RemoteDownloadProgress) {
	update := func() {
		st := a.ensurePluginCenterState()
		if st.installOpID != opID || !st.installBusySig.Peek() {
			return
		}
		var msg string
		var frac float32 = -1
		switch p.Stage {
		case "resolving":
			msg = a.t("plugins.remoteStageResolving")
		case "building":
			msg = a.t("plugins.remoteStageBuilding")
		case "verifying":
			msg = a.t("plugins.remoteStageVerifying")
			frac = 1
		case "downloading":
			if p.Total > 0 {
				pct := min(100, int(float64(p.Downloaded)*100/float64(p.Total)))
				frac = float32(p.Downloaded) / float32(p.Total)
				if frac > 1 {
					frac = 1
				}
				msg = fmt.Sprintf("%s %s / %s (%d%%)",
					a.t("plugins.remoteStageDownloading"),
					formatPluginBytes(p.Downloaded),
					formatPluginBytes(p.Total),
					pct,
				)
			} else if p.Downloaded > 0 {
				msg = fmt.Sprintf("%s %s", a.t("plugins.remoteStageDownloading"), formatPluginBytes(p.Downloaded))
			} else {
				msg = a.t("plugins.remoteStageDownloading")
			}
		default:
			msg = a.t("plugins.remoteStageResolving")
		}
		st.installStatusSig.Set(msg)
		st.installProgressSig.Set(frac)
	}
	if a.Win != nil {
		a.runOnUI(update)
		return
	}
	update()
}

func (a *App) formatRemoteInstallError(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, pluginhost.ErrHTTPSRequired):
		return a.t("plugins.remoteErrHTTPS")
	case errors.Is(err, pluginhost.ErrGitHubRateLimited):
		return a.t("plugins.remoteErrRateLimit")
	case errors.Is(err, pluginhost.ErrNoMatchingPlatformAsset):
		return fmt.Sprintf("%s (%s)", a.t("plugins.remoteErrPlatform"), err.Error())
	case errors.Is(err, pluginhost.ErrNoPluginAssetsInRelease):
		return a.t("plugins.remoteErrNoAssets")
	case errors.Is(err, pluginhost.ErrSourceRepoNeedsRelease):
		return a.t("plugins.remoteErrSourceOnly")
	case errors.Is(err, pluginhost.ErrArchiveDigestMismatch):
		return a.t("plugins.remoteErrSHA256")
	case errors.Is(err, signing.ErrArchiveTooLarge):
		return a.t("plugins.remoteErrTooLarge")
	default:
		return err.Error()
	}
}

func (a *App) pluginSourceLabel(source string) string {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "official":
		return a.t("plugins.sourceOfficial")
	case "github":
		return "GitHub"
	case "remote_url":
		return a.t("plugins.sourceRemoteURL")
	case "local_file", "local":
		return a.t("plugins.sourceLocalFile")
	case "catalog", "custom_index":
		return a.t("plugins.sourceCatalog")
	case "builtin":
		return a.t("plugins.sourceBuiltin")
	case "dev":
		return "Dev"
	default:
		return source
	}
}

func (a *App) renderPluginInstallModal(pal components.Palette) {
	st := a.ensurePluginCenterState()
	tp := mesoPluginTilePalette()

	components.Modal(pal, st.installModalOpen, 520, a.t("plugins.installModalTitle"), func() {
		ui.Column().Key("plugin-install-modal").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
			// Mode switcher: Online (GitHub / URL) | Local file (.mcpkg)
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				components.Segmented(pal, st.installTabSig, false,
					a.t("plugins.installTabRemote"),
					a.t("plugins.installTabLocal"),
				)
				components.Badge(pal.SurfaceHover, pal.TextMuted, fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH))
			})

			ui.DynamicOn(st.installTabSig.Get, func(tab int) {
				if tab == 1 {
					// Tab 1: Local .mcpkg picker
					ui.Column().Key("plug-install-tab-local").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
						components.Inset(pal).Style(
							s.Width(s.Fill),
							s.Padding(22, 18),
							s.Radius(12),
							s.Align(s.Center),
							s.Gap(10),
						).Children(func() {
							components.AppIconTile(icons.archive, tp.blueBg, tp.blueFg, 42)
							ui.Text(a.t("plugins.installLocalTitle")).Style(
								s.FontSize(13.5),
								s.FontWeight(components.WeightSemibold),
								s.TextColor(pal.Text),
							)
							ui.Text(a.t("plugins.installLocalDesc")).Style(
								s.FontSize(12),
								s.LineHeight(1.45),
								s.TextColor(pal.TextSecondary),
							)
							ui.Box().Style(s.Padding(4, 0, 0, 0)).Children(func() {
								components.PrimaryButton(pal, a.t("plugins.installFile"), icons.folder).
									Key("plugins-install-file").
									OnClick(func() {
										a.closePluginInstallModal()
										a.pickPluginArchiveAndReview()
									})
							})
						})

						ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
							components.GhostButton(pal, a.t("rename.cancel"), nil, pal.TextSecondary, false).
								Key("plug-install-local-cancel").
								OnClick(func() { a.closePluginInstallModal() })
						})
					})
					return
				}

				// Tab 0: Remote URL / GitHub Release install
				ui.Column().Key("plug-install-tab-remote").Style(s.Width(s.Fill), s.Gap(11)).Children(func() {
					ui.Text(a.t("plugins.remoteInstallDesc")).Style(
						s.FontSize(12),
						s.LineHeight(1.45),
						s.TextColor(pal.TextSecondary),
					)

					// URL input field (kept outside Dynamic so focus & IME remain intact)
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						ui.Text(a.t("plugins.remoteURLLabel")).Style(
							s.FontSize(12),
							s.FontWeight(components.WeightMedium),
							s.TextColor(pal.Text),
						)
						ui.Row().Group().Style(
							s.Width(s.Fill),
							s.Height(36),
							s.Padding(0, 10),
							s.Gap(8),
							s.Radius(components.RadiusControl),
							components.SearchFieldSurface(pal),
							s.Align(s.Center),
						).Children(func() {
							ui.Icon(icons.github).Style(s.FontSize(14), s.TextColor(pal.IconMuted), s.NoShrink(true))
							ui.TextInputBase(st.installURLSig).
								Placeholder(a.t("plugins.remoteURLPlaceholder")).
								OnSubmit(func() {
									if !st.installBusySig.Peek() {
										a.startPluginRemoteResolve()
									}
								}).
								Key("plug-remote-url-input").
								Style(
									s.PlaceholderColor(pal.TextMuted),
									s.FontSize(12.5),
									s.TextColor(pal.Text),
									s.Grow(1),
									s.MinWidth(0),
								)
							ui.Show(func() bool { return st.installURLSig.Get() != "" && !st.installBusySig.Get() }, func() {
								clr := ui.ButtonBase().Key("plug-remote-url-clear").Label(a.t("plugins.clearSearch")).Style(
									s.Width(16),
									s.Height(16),
									s.Radius(components.RadiusPill),
									s.Align(s.Center),
									s.Justify(s.Center),
									s.Background(pal.SurfaceActive),
									s.Cursor(s.CursorPointer),
									s.NoShrink(true),
									components.PressScale(0.9),
									components.HoverTransition,
								).OnClick(func() {
									st.installURLSig.Set("")
									st.installErrorSig.Set("")
								})
								clr.Children(func() {
									ui.Text("×").Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
								})
							})
						})

						// Supported format hint badges
						ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(5), s.Align(s.Center)).Children(func() {
							ui.Text(a.t("plugins.remoteFormatsLabel")).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
							for _, hint := range []string{"github.com/owner/repo", "owner/repo@v1.0.0", "*.mcpkg", "catalog.json"} {
								ui.Box().Style(
									s.Padding(2, 6),
									s.Radius(5),
									s.Background(pal.SurfaceHover),
								).Children(func() {
									ui.Text(hint).Style(
										s.Font(pal.EffectiveMonoFont()),
										s.FontSize(10.5),
										s.TextColor(pal.TextMuted),
										s.SingleLine(true),
									)
								})
							}
						})
					})

					// Collapsible Advanced Options (GitHub Token + Expected SHA-256)
					ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						advToggle := ui.ButtonBase().Key("plug-remote-adv-toggle").Label(a.t("plugins.remoteAdvanced")).Style(
							s.Padding(2, 0),
							s.Gap(4),
							s.Align(s.Center),
							s.Cursor(s.CursorPointer),
							s.TextColor(pal.TextMuted),
							s.Hover(s.TextColor(pal.Text)),
							components.HoverTransition,
						).OnClick(func() {
							st.installAdvOpen.Set(!st.installAdvOpen.Peek())
						})
						advToggle.Children(func() {
							ui.DynamicOn(st.installAdvOpen.Get, func(open bool) {
								ic := icons.chevronR
								if open {
									ic = icons.chevronD
								}
								ui.Icon(ic).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
							})
							ui.Text(a.t("plugins.remoteAdvanced")).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.SingleLine(true))
						})

						ui.Show(st.installAdvOpen.Get, func() {
							components.Inset(pal).Key("plug-remote-adv-panel").Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(8)).Children(func() {
								ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
									ui.Text(a.t("plugins.remoteTokenLabel")).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
									ui.Text(a.t("plugins.remoteTokenHint")).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
									components.ImmersiveTextField(pal, "plug-remote-token-input", st.installTokenSig, "ghp_... / github_pat_...").Password(true)
								})
								ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
									ui.Text(a.t("plugins.remoteSHA256Label")).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
									components.ImmersiveTextField(pal, "plug-remote-sha256-input", st.installSHA256Sig, a.t("plugins.remoteSHA256Placeholder"))
								})
							})
						})
					})

					// Live download / resolution progress indicator
					ui.Show(st.installBusySig.Get, func() {
						components.Inset(pal).Key("plug-remote-progress").Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(7)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
								ui.Text(func() string {
									msg := st.installStatusSig.Get()
									if msg == "" {
										return a.t("plugins.remoteStageResolving")
									}
									return msg
								}).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0))
								components.GhostButton(pal, a.t("rename.cancel"), icons.closeX, pal.TextSecondary, false).
									Key("plug-remote-abort").
									OnClick(func() { a.cancelPluginRemoteFetch() })
							})
							ui.Box().Style(
								s.Width(s.Fill),
								s.Height(4),
								s.Radius(components.RadiusPill),
								s.Background(pal.SurfaceActive),
								s.Overflow(s.Clip),
							).Children(func() {
								ui.Box().Style(
									s.Height(4),
									s.Radius(components.RadiusPill),
									s.Background(components.MesoSettingsTokens().AccentSolid),
									s.Width(func() s.Length {
										frac := st.installProgressSig.Get()
										if frac < 0 {
											return s.Percent(35)
										}
										pct := frac * 100
										if pct < 4 {
											pct = 4
										}
										if pct > 100 {
											pct = 100
										}
										return s.Percent(pct)
									}),
									components.ProgressTransition,
								)
							})
						})
					})

					// Error banner
					ui.Show(func() bool { return st.installErrorSig.Get() != "" }, func() {
						components.Inset(pal).Key("plug-remote-error").Style(
							s.Width(s.Fill),
							s.Background(pal.DangerBg),
							s.Padding(9, 11),
						).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Start)).Children(func() {
								ui.Icon(icons.alertCircle).Style(s.FontSize(14), s.TextColor(pal.Danger), s.NoShrink(true), s.Padding(1, 0, 0, 0))
								ui.Text(func() string { return st.installErrorSig.Get() }).Style(
									s.FontSize(12),
									s.LineHeight(1.45),
									s.TextColor(pal.Danger),
									s.Grow(1),
									s.MinWidth(0),
								)
							})
						})
					})

					// Multi-plugin candidate picker (when a GitHub Release or catalog.json contains >1 plugin)
					ui.Dynamic(func() {
						a.sig.overlayRev.Get()
						if len(st.installCandidates) <= 1 {
							return
						}
						cands := st.installCandidates
						ui.Column().Key("plug-remote-candidates").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
								ui.Text(a.tf("plugins.remoteMultiHeader", map[string]any{"count": len(cands)})).Style(
									s.FontSize(12),
									s.FontWeight(components.WeightSemibold),
									s.TextColor(pal.Text),
								)
								if st.installResolvedLabel != "" {
									ui.Text(st.installResolvedLabel).Style(
										s.Font(pal.EffectiveMonoFont()),
										s.FontSize(11),
										s.TextColor(pal.TextMuted),
										s.SingleLine(true),
									)
								}
							})

							ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(210)).Children(func() {
								ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
									for i, item := range cands {
										cand := item
										title := cand.Name
										if title == "" {
											title = cand.PluginID
										}
										if title == "" {
											title = cand.ArchiveFilename
										}
										ui.Row().Key(fmt.Sprintf("plug-remote-cand-%d", i)).Style(
											s.Width(s.Fill),
											s.Padding(9, 11),
											s.Radius(10),
											s.BorderWidth(1),
											s.BorderColor(pal.BorderSubtle),
											s.Background(pal.SurfaceMuted),
											s.Align(s.Center),
											s.Justify(s.SpaceBetween),
											s.Gap(10),
										).Children(func() {
											ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
												ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
													ui.Text(title).Style(
														s.FontSize(12.5),
														s.FontWeight(components.WeightSemibold),
														s.TextColor(pal.Text),
														s.SingleLine(true),
													)
													if cand.Version != "" {
														components.Badge(pal.SurfaceHover, pal.TextMuted, "v"+strings.TrimPrefix(cand.Version, "v"))
													}
													if cand.Runtime != "" {
														components.Badge(pal.SurfaceHover, pal.TextSecondary, pluginRuntimeLabel(cand.Runtime))
													}
													if cand.SizeBytes > 0 {
														ui.Text(formatPluginBytes(cand.SizeBytes)).Style(s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true))
													}
												})
												sub := cand.Description
												if sub == "" {
													sub = cand.ArchiveFilename
												}
												if sub != "" {
													ui.Text(sub).Style(
														s.FontSize(11.5),
														s.TextColor(pal.TextMuted),
														s.SingleLine(true),
														s.MinWidth(0),
													)
												}
											})
											components.SecondaryButton(pal, a.t("plugins.remoteSelectInstall"), icons.arrowRight).
												Key(fmt.Sprintf("plug-remote-pick-%d", i)).
												OnClick(func() {
													a.stagePluginRemoteCandidate(cand)
												})
										})
									}
								})
							})
						})
					})

					// Footer actions
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
						components.GhostButton(pal, a.t("rename.cancel"), nil, pal.TextSecondary, false).
							Key("plug-install-cancel").
							OnClick(func() { a.closePluginInstallModal() })
						ui.Show(func() bool { return !st.installBusySig.Get() }, func() {
							components.PrimaryButton(pal, a.t("plugins.remoteFetchBtn"), icons.arrowDown).
								Key("plug-remote-fetch").
								OnClick(func() { a.startPluginRemoteResolve() })
						})
					})
				})
			})
		})
	})
}

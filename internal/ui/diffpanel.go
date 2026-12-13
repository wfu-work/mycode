package mycodeui

import (
	"fmt"

	"mycode/internal/components"
	"mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

func diffPath(file *DiffFile) string { return file.Path }

func (a *App) renderDiffPanel(pal components.Palette) {
	c := ui.Current()
	bar := c.TitleBar()

	ui.Column().Key("diff-drawer").Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(pal.Surface),
		components.SidePanelRightTransition,
	).Children(func() {
		// Header: Changes + stats + Unified/Split segmented control + close button.
		ui.Row().DragWindow().Style(
			s.Height(func() s.Length { return s.Px(max(float32(40), bar.Get().Height)) }),
			s.Padding(func() s.Edges { return s.Pad(0, max(float32(14), bar.Get().Right+10), 0, 14) }),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(pal.BorderSubtle),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(8),
			s.NoShrink(true),
		).Children(func() {
			ui.Dynamic(func() {
				a.sig.diffRev.Get()
				a.sig.locale.Get()
				if panel := a.findInspectorPanelByKey(a.pluginUI.activeInspectorKey); panel != nil {
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
						ui.Text(panel.Title.Resolve(a.lang(), panel.ID)).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
						components.Badge(pal.SurfaceMuted, pal.TextMuted, panel.PluginID)
					})
					return
				}
				t := a.activeThread()
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					hasDiffs := a.threadHasGitDiffs(t)
					title := "diff.changes"
					if !hasDiffs {
						title = "diff.preview"
					}
					ui.Text(a.t(title)).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text), s.SingleLine(true))
					if hasDiffs {
						add, del := t.diffStats()
						ui.Row().Style(s.Gap(4)).Children(func() {
							ui.Textf("+%d", add).ContentTransition(ui.ContentTransition{Numeric: true}).Style(
								s.Font(pal.EffectiveMonoFont()),
								s.FontSize(11),
								s.FontFeatures(components.TabularNums),
								s.TextColor(pal.Success),
								s.SingleLine(true),
							)
							if del > 0 {
								ui.Textf("-%d", del).ContentTransition(ui.ContentTransition{Numeric: true}).Style(
									s.Font(pal.EffectiveMonoFont()),
									s.FontSize(11),
									s.FontFeatures(components.TabularNums),
									s.TextColor(pal.Danger),
									s.SingleLine(true),
								)
							}
						})
					}
				})
			})

			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Dynamic(func() {
					a.sig.diffRev.Get()
					if panel := a.findInspectorPanelByKey(a.pluginUI.activeInspectorKey); panel != nil {
						scopeKey := "inspector:" + panel.PluginID + ":" + panel.ID + ":" + a.ActiveThreadID
						components.IconButton(pal, a.t("diff.refresh"), icons.refresh, false).
							Key("inspector-panel-refresh-" + panel.PluginID + "-" + panel.ID).
							OnClick(func() {
								a.reloadPluginView(scopeKey)
							})
						return
					}
					t := a.activeThread()
					if a.threadHasGitDiffs(t) && !t.IsDemo {
						components.IconButton(pal, a.t("diff.refresh"), icons.refresh, false).OnClick(func() {
							a.refreshThreadDiffsAsync(t, nil, true)
						})
					}
				})
				ui.Dynamic(func() {
					a.sig.diffRev.Get()
					a.sig.diffFileKey.Get()
					if a.findInspectorPanelByKey(a.pluginUI.activeInspectorKey) != nil {
						return
					}
					t := a.activeThread()
					cur := a.activeDiffPanelFile()
					hideLayoutSeg := cur != nil && (a.isShowingMarkdownPreview(t, cur) ||
						(cur.PanelDiff != nil && cur.PanelDiff.ExpandUnchanged))
					if !hideLayoutSeg {
						components.Segmented(pal, a.sig.diffLayout, false, a.t("diff.unified"), a.t("diff.split"))
					}
				})
				components.IconButton(pal, a.t("diff.closePanel"), icons.closeX, false).OnClick(func() {
					a.ShowDiff = false
					a.clearPreviewFile()
					a.markScreen()
				})
			})
		})

		// Optional plugin Inspector panel switcher (invisible when zero plugin panels exist).
		ui.Dynamic(func() {
			a.sig.diffRev.Get()
			a.sig.locale.Get()
			a.renderInspectorPanelTabs(pal)
		})

		// Body: plugin Inspector panel OR native file list + active diff viewer.
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
			ui.Dynamic(func() {
				a.sig.diffRev.Get()
				a.sig.locale.Get()
				if panel := a.findInspectorPanelByKey(a.pluginUI.activeInspectorKey); panel != nil {
					a.renderPluginInspectorBody(pal, panel)
					return
				}
				a.renderReviewPanel(pal)
				ui.Dynamic(func() {
					a.sig.diffRev.Get()
					a.sig.diffFileKey.Get()
					t := a.activeThread()
					preview := a.activePreviewFile()
					if preview == nil && t != nil && len(t.Files) > 0 && (a.ActiveFileIdx < 0 || a.ActiveFileIdx >= len(t.Files)) {
						a.ActiveFileIdx = 0
					}
					cur := a.activeDiffPanelFile()
					if t == nil || cur == nil {
						ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
							ui.Text(a.t("diff.emptyTitle")).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
							ui.Text(a.t("diff.emptySubtitle")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
						})
						return
					}

					rowPadV := float32(6)
					if a.CompactDensity {
						rowPadV = 4
					}

					// Changed Files List (shown whenever the working tree has live diffs).
					if len(t.Files) > 0 {
						if t.diffScroll == nil {
							t.diffScroll = ui.NewScrollState()
						}
						list := ui.List(t.Files, diffPath, func(file *DiffFile, r ui.ListRow) {
							idx := ui.Untrack(r.Index)
							active := preview == nil && idx == a.ActiveFileIdx
							kindColor := pal.Warning
							if file.ChangeKind == "A" {
								kindColor = pal.Success
							} else if file.ChangeKind == "D" {
								kindColor = pal.Danger
							}

							attrs := []s.Attr{
								s.Width(s.Fill),
								s.Padding(rowPadV, 9),
								s.Radius(8),
								s.Justify(s.SpaceBetween),
								s.Align(s.Center),
								s.Gap(8),
								s.Cursor(s.CursorPointer),
								s.BorderWidth(1),
								components.PressScale(0.985),
								components.HoverTransition,
							}
							if active {
								attrs = append(attrs, s.Background(pal.Surface), s.BorderColor(pal.Border))
							} else {
								attrs = append(attrs, s.BorderColor(s.Transparent), s.Hover(s.Background(pal.SurfaceHover)))
							}
							row := ui.ButtonBase().Key("panel-" + file.Path).Label(file.Path).Style(attrs...).OnClick(func() {
								a.clearPreviewFile()
								a.ActiveFileIdx = idx
								a.markDiff()
							})
							warning := a.watchOverlap(t, file.Path)
							row.Tooltip(warning.Get)
							row.Children(func() {
								ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
									ui.Text(file.ChangeKind).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(kindColor), s.SingleLine(true))
									ui.Show(func() bool { return warning.Get() != "" }, func() {
										ui.Icon(icons.alertCircle).Style(s.FontSize(12), s.TextColor(pal.Warning), s.NoShrink(true))
									})
									ui.Text(file.Path).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true), s.MinWidth(0))
								})
								ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
									ui.Textf("+%d", file.Added).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(pal.Success), s.SingleLine(true))
									if file.Deleted > 0 {
										ui.Textf("-%d", file.Deleted).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(pal.Danger), s.SingleLine(true))
									}
								})
							})
						}).EstimatedRowHeight(16 + 2*rowPadV)
						list.Key("diff-files-"+t.ID).TrackScroll(t.diffScroll).Style(
							s.MaxHeight(136), s.Width(s.Fill), s.Gap(3), s.Padding(8, 10),
							s.Background(pal.Stage), s.BorderWidth(0, 0, 1, 0),
							s.BorderColor(pal.BorderSubtle), s.NoShrink(true),
						)
					}

					// Active File Bar + Markdown Preview/Diff toggle + Quote into Chat button.
					ui.Row().Style(
						s.Padding(7, 12),
						s.BorderWidth(0, 0, 1, 0),
						s.BorderColor(pal.BorderSubtle),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Gap(8),
						s.NoShrink(true),
					).Children(func() {
						ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
							ui.Text(cur.Path).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							if preview != nil && (preview.Added > 0 || preview.Deleted > 0) {
								ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
									if preview.Added > 0 {
										ui.Textf("+%d", preview.Added).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Success), s.SingleLine(true))
									}
									if preview.Deleted > 0 {
										ui.Textf("-%d", preview.Deleted).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.Danger), s.SingleLine(true))
									}
								})
							}
						})
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							a.renderPluginSlotInline(pal, sdui.SlotDiffFileActions, "diff-file-"+cur.Path, cur.Path)
							if canPreviewMarkdown(cur) {
								showingMD := a.isShowingMarkdownPreview(t, cur)
								altLabel := a.t("diff.diffView")
								if cur.ChangeKind == "" {
									altLabel = a.t("diff.source")
								}
								renderModeBtn := func(key, label string, active bool, wantPreview bool) {
									btnAttrs := []s.Attr{
										s.Padding(2, 8),
										s.Radius(6),
										s.Align(s.Center),
										s.Justify(s.Center),
										s.Cursor(s.CursorPointer),
										s.BorderWidth(1),
										components.HoverTransition,
									}
									txtCol := pal.TextMuted
									txtWeight := components.WeightRegular
									if active {
										btnAttrs = append(btnAttrs, s.Background(pal.Surface), s.BorderColor(pal.BorderSubtle))
										txtCol = pal.Text
										txtWeight = components.WeightMedium
									} else {
										btnAttrs = append(btnAttrs, s.BorderColor(s.Transparent), s.Hover(s.Background(pal.SurfaceHover)))
									}
									btn := ui.ButtonBase().Key(key).Label(label).Style(btnAttrs...).OnClick(func() {
										a.setMarkdownPreview(t, cur, wantPreview)
									})
									btn.Children(func() {
										ui.Text(label).Style(s.FontSize(11), s.FontWeight(txtWeight), s.TextColor(txtCol), s.SingleLine(true))
									})
								}
								ui.Row().Key("diff-md-toggle").Style(
									s.Padding(2),
									s.Gap(2),
									s.Radius(8),
									s.Background(pal.SurfaceMuted),
									s.BorderWidth(1),
									s.BorderColor(pal.BorderSubtle),
									s.Align(s.Center),
									s.NoShrink(true),
								).Children(func() {
									renderModeBtn("diff-md-preview-btn", a.t("diff.preview"), showingMD, true)
									renderModeBtn("diff-md-alt-btn", altLabel, !showingMD, false)
								})
							}
							components.GhostButton(pal, a.t("diff.quoteInChat"), nil, pal.Text, false).OnClick(func() {
								a.addQuoteRefToTab(a.activeTab(), cur.Name)
								a.markChat()
							})
						})
					})
				})

				// Native GPU DiffView (supports Unified & Split layouts).
				// Mounted via DynamicOn(diffFileKey) with a fresh DiffState sharing Old/New
				// buffers because MyGo's Dynamic disposes the previous mount's OnCleanup
				// after building the replacement; reusing the same *editor.DiffState would
				// let the old cleanup nil out the newly mounted editor context.
				diffViewKey := func() string {
					base := a.sig.diffFileKey.Get()
					if base == "" {
						return ""
					}
					return fmt.Sprintf("%s:%d", base, a.sig.diffLayout.Get())
				}
				ui.DynamicOn(diffViewKey, func(key string) {
					if key == "" {
						return
					}
					t := a.activeThread()
					cur := a.activeDiffPanelFile()
					if t == nil || cur == nil || cur.PanelDiff == nil {
						return
					}
					if a.isShowingMarkdownPreview(t, cur) {
						rawMD := cur.PanelDiff.New.String()
						prevThread, prevWT := a.renderingThread, a.renderingWorktreePath
						a.renderingThread, a.renderingWorktreePath = t, t.WorktreePath
						defer func() {
							a.renderingThread, a.renderingWorktreePath = prevThread, prevWT
						}()
						ui.ScrollView().Key("diff-md-preview").Style(
							s.Grow(1),
							s.Width(s.Fill),
							s.MinHeight(0),
							s.Padding(16, 20),
							s.Background(pal.Surface),
						).Children(func() {
							markdown.View(formatMarkdownLinks(rawMD, t.WorktreePath, false), &a.MarkdownOpts).
								Style(s.Width(s.Fill), s.FontWeight(components.WeightRegular))
						})
						return
					}
					prev := cur.PanelDiff
					wantLayout := editor.DiffUnified
					if a.sig.diffLayout.Peek() == 1 && !prev.ExpandUnchanged {
						wantLayout = editor.DiffSplit
					}
					next := &editor.DiffState{
						Old:             prev.Old,
						New:             prev.New,
						Layout:          wantLayout,
						Inline:          prev.Inline,
						Indicators:      prev.Indicators,
						LineSelection:   prev.LineSelection,
						Wrap:            prev.Wrap,
						ExpandUnchanged: prev.ExpandUnchanged,
						Font:            prev.Font,
					}
					next.Font.Family = pal.EffectiveMonoFont()
					next.SetScrollY(prev.ScrollY())
					if selected, ok := prev.SelectedLines(); ok {
						next.SetSelectedLines(selected, true)
					} else if cur.previewLine > 0 && prev.ViewportHeight() == 0 {
						last := next.New.LineCount() - 1
						if last > 0 && next.New.Offset(editor.Pos{Line: last}) == next.New.Len() {
							last-- // DiffView omits the empty line after a final newline.
						}
						line := min(cur.previewLine-1, last)
						next.SetSelectedLines(editor.DiffLineRange{Side: editor.DiffNew, Start: line, End: line}, true)
						// Wrapped line positions are only available after the viewer lays out.
						next.OnView = func() {
							if next.ViewportHeight() > 0 {
								next.OnView = nil
								next.SetScrollY(next.LineTop(editor.DiffNew, line))
							}
						}
					}
					cur.PanelDiff = next
					a.bindReviewDiff(pal, t, cur, next)
					editor.DiffView(next).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
				})
			})
		})

		// Repository actions are available even when the worktree is clean.
		ui.Dynamic(func() {
			a.sig.diffRev.Get()
			a.sig.tabsRev.Get()
			if a.findInspectorPanelByKey(a.pluginUI.activeInspectorKey) != nil {
				return
			}
			t := a.activeThread()
			if !a.threadHasGitDiffs(t) {
				return
			}
			ui.Row().Style(
				s.Padding(10, 12),
				s.BorderWidth(1, 0, 0, 0),
				s.BorderColor(pal.BorderSubtle),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(8),
				s.NoShrink(true),
			).Children(func() {
				if t.isWorktree() {
					components.GhostButton(pal, a.t("diff.deleteWorktree"), nil, pal.Danger, false).OnClick(func() {
						if cur := a.activeThread(); cur != nil {
							a.requestDeleteWorktree(cur)
							a.markOverlays()
						}
					})
				} else {
					components.GhostButton(pal, a.t("diff.deleteSession"), nil, pal.Danger, false).OnClick(func() {
						if cur := a.activeThread(); cur != nil {
							a.deleteSessionOnly(cur.ID)
							a.Sync()
						}
					})
				}
				if a.threadCanCommit(t) {
					components.SecondaryButton(pal, a.t("diff.commitPush"), nil).OnClick(func() {
						if cur := a.activeThread(); cur != nil {
							a.openCommitModal(cur)
							a.markOverlays()
						}
					})
				}
			})
		})
	})
}

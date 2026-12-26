package mycodeui

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/contract/sdui"
	"mycode/internal/remote"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderPlanCard(pal components.Palette, pane *ChatPane, m *Message) {
	if len(m.PlanSteps) == 0 {
		return
	}
	doneCount := 0
	for _, st := range m.PlanSteps {
		if st.Status == "done" {
			doneCount++
		}
	}
	title := a.t("chat.planTitle")
	progress := fmt.Sprintf("%d/%d", doneCount, len(m.PlanSteps))

	components.Card(pal).Key("plan-"+m.ID).Style(style.Padding(8, 12), style.Gap(6)).Children(func() {
		hdr := ui.ButtonBase().Key("plan-hdr-"+m.ID).
			Style(
				style.Width(style.Fill),
				style.Padding(2, 4),
				style.Radius(6),
				style.Justify(style.SpaceBetween),
				style.Align(style.Center),
				style.Gap(8),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).
			Label(title + " " + progress)
		hdr.Children(func() {
			ui.Row().Style(style.Gap(7), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.listChecks).Style(style.FontSize(13), style.TextColor(pal.TextMuted), style.NoShrink(true))
				ui.Text(title).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextSecondary), style.SingleLine(true))
				ui.Text(progress).Style(style.FontSize(11), style.FontFeatures(components.TabularNums), style.TextColor(pal.TextMuted), style.SingleLine(true))
			})
			components.AnimatedChevron(icons.chevronR, m.PlanOpen, 11, pal.TextMuted)
		})
		hdr.OnClick(func() {
			m.PlanOpen = !m.PlanOpen
			a.markChatDisclosure(pane)
		})

		if !m.PlanOpen {
			return
		}

		ui.Column().Key("plan-body-"+m.ID).Style(style.Width(style.Fill), style.Padding(2, 4, 2, 4), style.Gap(5), components.ExpandPanelTransition).Children(func() {
			for i, st := range m.PlanSteps {
				ui.Row().Key(fmt.Sprintf("ps-%s-%d", m.ID, i)).Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
					switch st.Status {
					case "done":
						ui.Icon(icons.check).Style(style.FontSize(12), style.TextColor(pal.Success), style.NoShrink(true))
						ui.Text(st.Title).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
					case "in_progress":
						dotAttrs := []style.Attr{style.Width(7), style.Height(7), style.Margin(0, 2, 0, 3), style.Radius(4), style.Background(pal.PrimaryBg), style.NoShrink(true)}
						if m.ThinkingLive {
							dotAttrs = append(dotAttrs, ui.LiveOpacity(components.LivePulseOpacity()))
						}
						ui.Box().Style(dotAttrs...)
						if m.ThinkingLive {
							components.TextShimmer(pal, st.Title, false, 12, int(components.WeightMedium)).Style(style.Grow(1), style.MinWidth(0))
						} else {
							ui.Text(st.Title).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
						}
					case "failed":
						ui.Icon(icons.alertCircle).Style(style.FontSize(12), style.TextColor(pal.Danger), style.NoShrink(true))
						ui.Text(st.Title).Style(style.FontSize(12), style.TextColor(pal.Danger), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
					default: // pending / skipped
						ui.Box().Style(style.Width(7), style.Height(7), style.Margin(0, 2, 0, 3), style.Radius(4), style.BorderWidth(1.2), style.BorderColor(pal.BorderStrong), style.NoShrink(true))
						ui.Text(st.Title).Style(style.FontSize(12), style.TextColor(pal.TextSecondary), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
					}
				})
			}
		})
	})
}

func (a *App) renderCreatedPRRow(pal components.Palette, pr *PRBadge) {
	if pr == nil || pr.URL == "" {
		return
	}
	prRef := pr.Repo + "#" + pr.Number
	summary := a.tf("chat.createdPR", map[string]any{"pr": prRef})
	if pr.Title != "" {
		summary += " · " + pr.Title
	}

	row := ui.ButtonBase().Key("pr-"+prRef).
		Style(
			style.Width(style.Fill),
			style.Padding(6, 10),
			style.Radius(8),
			style.Justify(style.SpaceBetween),
			style.Align(style.Center),
			style.Gap(8),
			style.Cursor(style.CursorPointer),
			style.Hover(style.Background(pal.SurfaceHover)),
			components.HoverTransition,
			components.PressScale(0.995),
		).
		Label(summary)
	row.Children(func() {
		ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
			ui.Icon(icons.pullRequest).Style(style.FontSize(13), style.TextColor(pal.Success), style.NoShrink(true))
			ui.Text(summary).Style(style.FontSize(12.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.Link), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
		})
		ui.Icon(icons.external).Style(style.FontSize(11), style.TextColor(pal.Link), style.NoShrink(true))
	})
	row.OnClick(func() {
		a.openExternalURL(pr.URL)
	})
}

func inlineDiffFiles(t *Thread, block *InlineDiffBlock) []*DiffFile {
	if block == nil {
		return nil
	}
	if len(block.Files) > 0 {
		// Later edits at the same path must not rewrite the turn's summary.
		return block.Files
	}
	if t == nil || len(t.Files) == 0 {
		return nil
	}
	if len(block.Paths) == 0 {
		return t.Files
	}
	allowed := make(map[string]struct{}, len(block.Paths))
	for _, p := range block.Paths {
		allowed[p] = struct{}{}
	}
	scoped := make([]*DiffFile, 0, len(block.Paths))
	for _, f := range t.Files {
		if _, ok := allowed[f.Path]; ok {
			scoped = append(scoped, f)
		}
	}
	return scoped
}

// changedFileProjectRelPath returns the project-root-relative path split into
// (dirWithoutTrailingSlash, fileName, fullRelPath). Absolute prefixes matching the
// thread's worktree or repository root (or leading "./") are stripped so files render
// cleanly as "README.md" or "docs/plan.md".
func (a *App) changedFileProjectRelPath(t *Thread, file *DiffFile) (dir string, base string, fullRel string) {
	if file == nil {
		return "", "", ""
	}
	raw := strings.TrimSpace(file.Path)
	if raw == "" {
		raw = strings.TrimSpace(file.Name)
	}
	root := ""
	if t != nil {
		root = expandHome(t.WorktreePath)
		if root == "" {
			if repo := a.repoByID(t.RepoID); repo != nil {
				root = expandHome(repo.Path)
			}
		}
	}
	if root != "" && raw != "" {
		raw = agent.RelativizeToolTarget(raw, root, userHomeDir())
	}
	cleaned := cleanRelPath(raw)
	if cleaned == "" || cleaned == "." {
		base = strings.TrimSpace(file.Name)
		return "", base, base
	}
	base = path.Base(cleaned)
	if base == "" || base == "." || base == "/" {
		base = strings.TrimSpace(file.Name)
	}
	d := path.Dir(cleaned)
	if d != "." && d != "/" && d != "" {
		dir = d
	}
	return dir, base, cleaned
}

func changedFileDirAndExt(relPath string) (dir string, ext string, isCode bool) {
	cleaned := strings.TrimPrefix(strings.ReplaceAll(relPath, "\\", "/"), "./")
	d := path.Dir(cleaned)
	if d != "." && d != "/" && d != "" {
		dir = d + "/"
	}
	rawExt := strings.TrimPrefix(strings.ToLower(path.Ext(cleaned)), ".")
	if rawExt != "" {
		ext = strings.ToUpper(rawExt)
	}
	switch rawExt {
	case "go", "ts", "tsx", "js", "jsx", "mjs", "cjs", "py", "rs", "java", "kt", "swift", "c", "cc", "cpp", "h", "hpp", "rb", "php", "sh", "bash", "zsh", "sql", "css", "scss", "html", "vue", "svelte", "json", "yaml", "yml", "toml", "xml", "proto":
		isCode = true
	}
	return dir, ext, isCode
}

// changedFilesListMaxHeight bounds the inline changed-files list inside chat turns
// so large multi-file turns scroll inside the card instead of monopolizing the viewport.
const changedFilesListMaxHeight float32 = 208

func (a *App) renderChangedFilesCard(pal components.Palette, pane *ChatPane, t *Thread, m *Message, block *InlineDiffBlock, files []*DiffFile) {
	if len(files) == 0 {
		return
	}
	if block.Active >= len(files) {
		block.Active = 0
	}

	var totalAdd, totalDel int
	for _, f := range files {
		totalAdd += f.Added
		totalDel += f.Deleted
	}

	hdrText := a.tf("chat.changedFilesCount", map[string]any{"count": len(files)})
	if len(files) == 1 {
		hdrText = a.t("chat.changedFilesOne")
	}

	components.Card(pal).Key("cf-card-"+pane.ID+"-"+m.ID).Style(style.Padding(12, 14), style.Gap(6)).Children(func() {
		// Header: "3 个已更改的文件  +7 -18          [👁‍🗨 / ⌄]"
		hdr := ui.ButtonBase().Key("cf-hdr-"+hdrText).
			Style(
				style.Width(style.Fill),
				style.Padding(2, 6, 4, 6),
				style.Radius(6),
				style.Justify(style.SpaceBetween),
				style.Align(style.Center),
				style.Gap(8),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).
			Label(hdrText)
		hdr.Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Text(hdrText).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted), style.SingleLine(true))
				if totalAdd > 0 || totalDel > 0 {
					ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
						if totalAdd > 0 {
							ui.Textf("+%d", totalAdd).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11.5), style.FontFeatures(components.TabularNums), style.TextColor(pal.Success), style.SingleLine(true))
						}
						if totalDel > 0 {
							ui.Textf("-%d", totalDel).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11.5), style.FontFeatures(components.TabularNums), style.TextColor(pal.Danger), style.SingleLine(true))
						}
					})
				}
			})
			if block.Collapsed {
				ui.Icon(icons.chevronD).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.NoShrink(true))
			} else {
				ui.Icon(icons.eyeOff).Style(style.FontSize(13), style.TextColor(pal.TextMuted), style.NoShrink(true))
			}
		})
		hdr.OnClick(func() {
			block.Collapsed = !block.Collapsed
			a.markChatDisclosure(pane)
		})

		if block.Collapsed {
			return
		}
		if t != nil && !t.IsDemo && t.WorktreePath != "" && m.execution.ID != "" {
			components.GhostButton(pal, a.t("turnReview.preview"), icons.branch, pal.TextSecondary, false).
				Key("cf-checkpoint-" + pane.ID + "-" + m.ID).OnClick(func() { a.openTurnReviews(t, m.execution.ID) })
		}

		// Compact clickable file list; bounded height keeps large turns scrollable
		// without pushing the header or surrounding chat turns off-screen.
		// TrackScroll preserves the user's scroll position when clicking a row
		// opens the right Diff drawer (which reparents the chat tree into ui.SplitPercent).
		scrollSt := block.scrollState(pane.ID)
		list := ui.List(files, diffPath, func(file *DiffFile, r ui.ListRow) {
			idx := ui.Untrack(r.Index)
			dir, baseName, fullRel := a.changedFileProjectRelPath(t, file)
			_, ext, isCode := changedFileDirAndExt(fullRel)
			fileIcon := icons.file
			if isCode {
				fileIcon = icons.fileCode
			}

			threadIdx := -1
			for ti, tf := range t.Files {
				if tf.Path == file.Path {
					threadIdx = ti
					break
				}
			}
			preview := a.activePreviewFile()
			isFocusedInDiff := a.ShowDiff && a.ActiveThreadID == t.ID &&
				((preview == nil && threadIdx >= 0 && a.ActiveFileIdx == threadIdx) ||
					(preview != nil && cleanRelPath(preview.Path) == cleanRelPath(file.Path)))

			rowAttrs := []style.Attr{
				style.Width(style.Fill),
				style.Padding(7, 8),
				style.Radius(8),
				style.Justify(style.SpaceBetween),
				style.Align(style.Center),
				style.Gap(12),
				style.Cursor(style.CursorPointer),
				components.HoverTransition,
				components.PressScale(0.992),
			}
			if isFocusedInDiff {
				rowAttrs = append(rowAttrs, style.Background(pal.SurfaceMuted))
			} else {
				rowAttrs = append(rowAttrs, style.Hover(style.Background(pal.SurfaceHover)))
			}
			rowLabel := baseName
			if rowLabel == "" {
				rowLabel = file.Name
			}
			row := ui.ButtonBase().Key("cf-" + file.Path).
				Style(rowAttrs...).
				Label(rowLabel).
				Tooltip(fullRel)
			row.Children(func() {
				ui.Row().Style(style.Gap(9), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
					ui.Icon(fileIcon).Style(style.FontSize(14), style.TextColor(pal.TextMuted), style.NoShrink(true))
					ui.Row().Style(style.Gap(0), style.Align(style.Center), style.Grow(1), style.MinWidth(0), style.Overflow(style.Clip)).Children(func() {
						if dir != "" {
							ui.Text(dir).Style(
								style.FontSize(12.5),
								style.TextColor(pal.TextMuted),
								style.SingleLine(true),
								style.Shrink(1),
								style.MinWidth(0),
							)
							ui.Text("/").Style(
								style.FontSize(12.5),
								style.TextColor(pal.TextMuted),
								style.SingleLine(true),
								style.NoShrink(true),
							)
						}
						ui.Text(rowLabel).Style(
							style.FontSize(13),
							style.FontWeight(components.WeightMedium),
							style.TextColor(pal.Text),
							style.SingleLine(true),
							style.NoShrink(true),
						)
					})
				})
				ui.Row().Style(style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					if file.Added > 0 || file.Deleted > 0 {
						ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
							if file.Added > 0 {
								ui.Textf("+%d", file.Added).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11.5), style.TextColor(pal.Success), style.SingleLine(true))
							}
							if file.Deleted > 0 {
								ui.Textf("-%d", file.Deleted).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11.5), style.TextColor(pal.Danger), style.SingleLine(true))
							}
						})
					}
					if ext != "" {
						ui.Text("· "+ext).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
					}
					ui.Icon(icons.chevronR).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
				})
			})
			row.OnClick(func() {
				a.focusPane(pane)
				block.Active = idx
				a.ActiveThreadID = t.ID
				a.ShowDiff = true
				if threadIdx >= 0 {
					a.clearPreviewFile()
					a.ActiveFileIdx = threadIdx
				} else if file.PanelDiff != nil || file.snapshot != nil {
					a.openTurnDiff(t, file)
				}
				a.Sync()
			})
		}).EstimatedRowHeight(32)
		list.Key("cf-list-"+pane.ID+"-"+m.ID).TrackScroll(scrollSt).Style(
			style.MaxHeight(changedFilesListMaxHeight), style.Width(style.Fill), style.Gap(2),
			style.Dynamic(func() style.Attr {
				if scrollSt.MaxY() > 0.5 || len(files) > 6 {
					return style.Padding(0, 12, 0, 0)
				}
				return style.Padding(0, 0, 0, 0)
			}),
		)
	})
}

func (a *App) bindApprovalShortcuts(pane *ChatPane, t *Thread) {
	c := ui.Current()
	// The shortcut must stay mounted when its message scrolls out of the list.
	ui.Dynamic(func() {
		a.trackChat(&t.turnRev)
		m, ap := t.pendingApprovalMessage()
		if ap == nil || m.IsUser || (ap.Options != nil && !slices.Contains(ap.Options, agent.ApprovalAllowOnce)) {
			return
		}
		approve := func() {
			if ap.State != ApprovalPending || a.focusedPane() != pane || t.pendingApproval() != ap || a.CommandPalette.Open || c.FocusTakesText() {
				return
			}
			a.focusPane(pane)
			a.approveToolCall(t, m, ap, false)
			a.Sync()
		}
		ui.Shortcut(0, ui.KeyEnter, approve)
		ui.Shortcut(ui.Cmd, ui.KeyEnter, approve)
	})
}

func (a *App) renderApprovalCard(pal components.Palette, pane *ChatPane, t *Thread, m *Message, ap *ApprovalCard) {
	headline := a.localizedApprovalHeadline(ap)
	if ap.State != ApprovalPending {
		statusText := a.t("chat.approvedBadge")
		statusColor := pal.Success
		switch ap.State {
		case ApprovalDenied:
			statusText = a.t("chat.deniedBadge")
			statusColor = pal.Danger
		case ApprovalCancelled:
			statusText = a.t("chat.toolStopped")
			statusColor = pal.TextMuted
		}
		components.Inset(pal).Key(ap.ID).Style(style.Padding(9, 13), components.ExpandPanelTransition).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(12)).Children(func() {
				ui.Text(headline).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(12), style.TextColor(pal.TextMuted), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
				ui.Text(statusText).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(statusColor), style.SingleLine(true))
			})
		})
		return
	}

	riskLabel := a.t("chat.riskHigh")
	riskColor := pal.Danger
	if ap.Risk == "medium" {
		riskLabel = a.t("chat.riskMedium")
		riskColor = pal.Warning
	} else if ap.Risk == "low" {
		riskLabel = a.t("chat.riskLow")
		riskColor = pal.Success
	}

	canAllowOnce := ap.Options == nil || slices.Contains(ap.Options, agent.ApprovalAllowOnce)
	canAllowAlways := ap.Options == nil || slices.Contains(ap.Options, agent.ApprovalAllowAlways)

	components.Card(pal).Key(ap.ID).Style(style.Padding(16), style.Gap(12), components.ExpandPanelTransition).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.hand).Style(style.FontSize(13), style.TextColor(pal.Warning))
				ui.Text(a.t("chat.permissionRequired")).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
			})
			ui.Text(riskLabel).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(riskColor), style.SingleLine(true))
		})

		ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
			ui.Text(headline).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(12.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text))
			if strings.TrimSpace(ap.Note) != "" {
				ui.Text(ap.Note).Style(style.FontSize(12), style.TextColor(pal.TextMuted))
			}
		})

		if len(ap.Params) > 0 {
			components.Inset(pal).Style(style.Padding(11, 14), style.Gap(6)).Children(func() {
				for _, kv := range ap.Params {
					ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Center)).Children(func() {
						ui.Text(kv.Key).Style(style.Width(78), style.FontSize(12), style.TextColor(pal.TextMuted), style.SingleLine(true))
						ui.Text(kv.Value).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(12), style.TextColor(pal.Text), style.Grow(1), style.MinWidth(0))
					})
				}
			})
		}

		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
			components.GhostButton(pal, a.t("chat.deny"), nil, pal.Text, false).
				Key("ap-deny-" + ap.ID).
				OnClick(func() {
					a.focusPane(pane)
					a.denyToolCall(t, m, ap)
					a.Sync()
				})

			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				if canAllowAlways {
					components.GhostButton(pal, a.t("chat.alwaysAllow"), nil, pal.Text, false).
						Key("ap-always-" + ap.ID).
						OnClick(func() {
							a.focusPane(pane)
							a.approveToolCall(t, m, ap, true)
							a.Sync()
						})
				}
				if canAllowOnce {
					components.PrimaryKeycapButton(pal, a.t("chat.approve"), "↵", a.t("chat.approveToolLabel")).
						Key("ap-allow-" + ap.ID).
						OnClick(func() {
							a.focusPane(pane)
							a.approveToolCall(t, m, ap, false)
							a.Sync()
						})
				}
			})
		})
	})
}

func (m *Message) pendingApproval() *ApprovalCard {
	for _, ap := range m.Approvals {
		if ap.State == ApprovalPending {
			return ap
		}
	}
	return nil
}

func (t *Thread) pendingApproval() *ApprovalCard {
	_, ap := t.pendingApprovalMessage()
	return ap
}

func (t *Thread) pendingApprovalMessage() (*Message, *ApprovalCard) {
	for _, m := range t.Messages {
		if ap := m.pendingApproval(); ap != nil {
			return m, ap
		}
	}
	return nil, nil
}

func approvalTool(m *Message, ap *ApprovalCard) *ToolCallItem {
	if m.Tools != nil && ap.ToolID != "" {
		for _, it := range m.Tools.Items {
			if it.ID == ap.ToolID {
				return it
			}
		}
	}
	return nil
}

func (a *App) resolveApproval(t *Thread, m *Message, ap *ApprovalCard, decision agent.ApprovalDecision) bool {
	if ap.State != ApprovalPending {
		return false
	}
	if t.background != nil && ap.HookApprovalID != "" {
		return a.sendBackgroundAction(t, remote.DesktopAction{ApprovalID: ap.HookApprovalID, Decision: decision})
	}
	if ap.HookApprovalID != "" && !a.ensureEngine().DispatchApprovalDecision(t.RunHandle, ap.HookApprovalID, decision) {
		return false
	}
	a.applyApprovalDecision(t, m, ap, decision)
	return true
}

func (a *App) applyApprovalDecision(t *Thread, m *Message, ap *ApprovalCard, decision agent.ApprovalDecision) {
	t.dirtyMessage(m)
	outcome := "denied"
	ap.State = ApprovalDenied
	if decision != agent.ApprovalDeny {
		outcome = "approved"
		ap.State = ApprovalApproved
	}
	if tool := approvalTool(m, ap); tool != nil {
		tool.Approval = outcome
	}

	t.refreshRequestStatus()
	if decision == agent.ApprovalAllowAlways {
		outcome = "always_allowed"
	}
	a.events().Publish("approval.resolved", map[string]string{"thread_id": t.ID, "id": firstNonEmptyStr(ap.HookApprovalID, ap.ID), "decision": outcome})
}

func (a *App) denyToolCall(t *Thread, m *Message, ap *ApprovalCard) {
	a.resolveApproval(t, m, ap, agent.ApprovalDeny)
}

func (a *App) approveToolCall(t *Thread, m *Message, ap *ApprovalCard, always bool) {
	decision := agent.ApprovalAllowOnce
	if always {
		decision = agent.ApprovalAllowAlways
	}
	if !a.resolveApproval(t, m, ap, decision) || t.background != nil {
		return
	}
	cmd := strings.TrimPrefix(ap.Headline, "Run ")
	t.appendTerminalLogs("$ " + cmd)
	if t.IsDemo {
		t.appendTerminalLogs("✓ ok  " + t.Branch + " (0 data races, all tests passed)")
		t.Messages = append(t.Messages, &Message{
			ID:   a.nextID("msg-ok"),
			Text: a.t("reply.approvedDone"),
		})
	}
}

type queueDragPayload struct {
	ThreadID string
	FromIdx  int
}

func (a *App) renderQueueStrip(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, isRunning bool) {
	if t == nil || len(t.Queue) == 0 {
		return
	}

	hasResumablePaused := false
	for _, qm := range t.Queue {
		if qm.paused && !qm.needsContext {
			hasResumablePaused = true
			break
		}
	}

	components.Card(pal).Key("queue-strip-"+t.ID).Style(style.Padding(8, 12), style.Gap(5)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.SpaceBetween), style.Align(style.Center), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.listChecks).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.NoShrink(true))
				ui.Text(a.tf("chat.queueHeader", map[string]any{"count": len(t.Queue)})).
					Style(style.FontSize(11.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted), style.SingleLine(true))
			})
			if hasResumablePaused || len(t.Queue) > 1 {
				ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					if hasResumablePaused {
						components.GhostButton(pal, a.t("chat.queueResumeAll"), icons.resume, pal.Link, false).
							Key("qm-resume-all-" + t.ID).
							OnClick(func() {
								a.resumeQueue(pane, tab, t)
								a.Sync()
							})
					}
					if len(t.Queue) > 1 {
						components.GhostButton(pal, a.t("chat.queueClear"), nil, pal.TextMuted, false).
							Key("qm-clear-" + t.ID).
							OnClick(func() {
								t.Queue = nil
								a.publishQueue(t)
								a.markChat()
							})
					}
				})
			}
		})

		ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
			for i, qm := range t.Queue {
				idx := i
				preview := formatPromptDisplay(qm.Text, qm.QuotedRefs)
				if preview == "" && len(qm.Attachments) > 0 {
					preview = qm.Attachments[0].Name
				}
				if qm.needsContext {
					preview = a.t("chat.queueReview") + " · " + preview
				} else if qm.paused {
					preview = a.t("chat.queuePaused") + " · " + preview
				}
				preview = strings.ReplaceAll(preview, "\n", " ")

				overSig := ui.NewSignal(false)
				draggingSig := ui.NewSignal(false)

				row := ui.Row().Key("qm-row-"+qm.ID).
					Style(
						style.Width(style.Fill),
						style.Padding(4, 6),
						style.Radius(7),
						style.Background(pal.SurfaceMuted),
						style.BorderWidth(1),
						style.BorderColor(style.Transparent),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(8),
						style.Dynamic(func() style.Attr {
							if overSig.Get() {
								return style.Of(style.BorderColor(pal.PrimaryBg), style.Background(pal.SurfaceHover))
							}
							return style.Attr{}
						}),
					).
					OnDragOver(func(payload queueDragPayload, over bool) {
						overSig.Set(over && payload.ThreadID == t.ID && payload.FromIdx != idx)
					}).
					OnDrop(func(payload queueDragPayload, _ ui.Point) {
						overSig.Set(false)
						if payload.ThreadID == t.ID && payload.FromIdx != idx {
							a.moveQueuedMessage(t, payload.FromIdx, idx)
							a.markChat()
						}
					})

				row.Children(func() {
					dragZone := ui.Row().Key("qm-drag-"+qm.ID).
						Group().
						Style(
							style.Gap(7),
							style.Align(style.Center),
							style.Grow(1),
							style.MinWidth(0),
							style.Cursor(style.CursorGrab),
							style.Dynamic(func() style.Attr {
								if draggingSig.Get() {
									return style.Of(style.Cursor(style.CursorGrabbing), style.Opacity(0.45))
								}
								return style.Attr{}
							}),
						).
						Drag(queueDragPayload{ThreadID: t.ID, FromIdx: idx}).
						OnDragging(func(d bool) {
							draggingSig.Set(d)
						})

					dragZone.Children(func() {
						ui.Icon(icons.gripVertical).Style(
							style.FontSize(12),
							style.TextColor(pal.TextMuted),
							style.GroupHover(style.TextColor(pal.TextSecondary)),
							style.NoShrink(true),
						)
						ui.Textf("%d", idx+1).
							Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
						ui.Text(preview).
							Style(style.FontSize(12), style.TextColor(pal.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
						if len(qm.Attachments) > 0 {
							ui.Row().Style(style.Gap(3), style.Align(style.Center), style.NoShrink(true)).Children(func() {
								ui.Icon(icons.paperclip).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
								ui.Textf("%d", len(qm.Attachments)).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(10.5), style.TextColor(pal.TextMuted), style.SingleLine(true))
							})
						}
					})

					ui.Row().Style(style.Gap(3), style.Align(style.Center), style.NoShrink(true)).Children(func() {
						if qm.paused && !qm.needsContext {
							resumeBtn := ui.ButtonBase().Key("qm-resume-"+qm.ID).
								Style(
									style.Width(24),
									style.Height(24),
									style.Radius(6),
									style.Align(style.Center),
									style.Justify(style.Center),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover)),
									components.HoverTransition,
									components.PressScale(0.92),
								).
								Label(a.t("chat.queueResumeOne"))
							resumeBtn.Children(func() {
								ui.Icon(icons.resume).Style(style.FontSize(11), style.TextColor(pal.Link))
							})
							resumeBtn.OnClick(func() {
								a.resumeQueuedMessage(pane, tab, t, idx)
								a.Sync()
							})
						}
						if queueSendError(t, qm) == nil && (!isRunning || !agent.IsGoalCommand(agent.Provider(t.Provider), qm.Text)) {
							steerLbl := a.t("chat.queueSendNow")
							steerCol := pal.TextSecondary
							if isRunning {
								steerLbl = a.t("chat.queueSteerNow")
								steerCol = pal.Warning
							}
							steerBtn := ui.ButtonBase().Key("qm-steer-"+qm.ID).
								Style(
									style.Width(24),
									style.Height(24),
									style.Radius(6),
									style.Align(style.Center),
									style.Justify(style.Center),
									style.Cursor(style.CursorPointer),
									style.Hover(style.Background(pal.SurfaceHover)),
									components.HoverTransition,
									components.PressScale(0.92),
								).
								Label(steerLbl)
							steerBtn.Children(func() {
								ui.Icon(icons.arrowUp).Style(style.FontSize(12), style.TextColor(steerCol))
							})
							steerBtn.OnClick(func() {
								a.steerQueuedMessage(pane, tab, t, idx)
								a.Sync()
							})
						}
						components.IconButton(pal, a.t("chat.queueEdit"), icons.edit, false).
							Key("qm-edit-" + qm.ID).
							OnClick(func() {
								a.editQueuedMessage(tab, t, idx)
								a.Sync()
							})
						components.IconButton(pal, a.t("chat.queueRemove"), icons.closeX, false).
							Key("qm-rm-" + qm.ID).
							OnClick(func() {
								a.removeQueuedMessage(t, idx)
								a.markChat()
							})
					})
				})
			}
		})
	})
}

func (a *App) renderComposer(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread) {
	c := ui.Current()
	composerSig := tab.ensureComposerSig()
	ui.Watch(composerSig.Get, func(v, _ string) {
		tab.ComposerInput = v
		if v != "" {
			tab.clearNextPrompt()
		}
	})
	dragOverSig := ui.NewSignal(false)

	ui.Column().
		Style(style.Width(style.Fill), style.Padding(8, 22, 16, 22), style.Align(style.Center), style.NoShrink(true)).
		Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(740), style.Gap(8)).Children(func() {
				ui.Dynamic(func() {
					a.trackChat(&t.turnRev)
					_ = a.sig.locale.Get()
					isRunning, _ := threadActiveRun(t)
					ui.Dynamic(func() {
						a.trackThreadGoalRev(t)
						a.renderGoal(pal, pane, tab, t)
					})
					if len(t.tasks) > 0 {
						a.renderAgentTasks(pal, pane, tab, t)
					}
					if tab.edit != nil {
						ui.Row().Key("editing-"+pane.ID+"-"+tab.ID).Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
							ui.Icon(icons.edit).Style(style.FontSize(13), style.TextColor(pal.TextMuted))
							ui.Text(a.t("chat.editing")).Style(style.Grow(1), style.MinWidth(0), style.FontSize(12), style.TextColor(pal.TextSecondary))
							components.GhostButton(pal, a.t("rename.cancel"), icons.closeX, pal.TextMuted, false).Key("cancel-edit-" + pane.ID + "-" + tab.ID).OnClick(func() { a.finishMessageEdit(tab) })
						})
					}
					if h := tab.pendingSwitch; h != nil {
						ui.Row().Key("pending-switch-"+pane.ID+"-"+tab.ID).Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
							a.renderProviderIcon(h.target, 13, pal)
							ui.Text(a.tf("handoff.pending", map[string]any{"agent": a.providerDisplayName(h.target)})).Style(style.Grow(1), style.MinWidth(0), style.FontSize(12), style.SingleLine(true), style.TextColor(pal.TextSecondary))
							components.GhostButton(pal, a.t("handoff.preview"), nil, pal.TextSecondary, false).Key("peek-" + pane.ID + "-" + tab.ID).OnClick(func() { a.peekSwitch(h) })
							components.GhostButton(pal, a.t("handoff.cancelSwitch"), icons.closeX, pal.TextMuted, false).Key("cancel-" + pane.ID + "-" + tab.ID).OnClick(func() { tab.pendingSwitch = nil; a.markChat() })
						})
					}
					if card, _ := t.findQuestion(""); card != nil {
						components.GhostButton(pal, a.t("chat.goToQuestion"), icons.listChecks, pal.Warning, false).
							Key("jump-question-" + pane.ID + "-" + tab.ID).OnClick(func() { tab.revealQuestion(pane, t, "") })
					}
					if len(t.Queue) > 0 {
						a.renderQueueStrip(pal, pane, tab, t, isRunning)
					}
					if len(tab.QuotedRefs) > 0 || len(tab.MentionChips) > 0 {
						ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
							for _, ref := range tab.QuotedRefs {
								r := ref
								components.RemovableChip(pal, "quote-"+tab.ID+"-"+r, "@"+r, icons.closeX).
									OnClick(func() {
										a.removeQuoteRefFromTab(tab, r)
										a.markChat()
									})
							}
							a.renderMentionChips(pal, tab)
						})
					}
				})

				ui.Dynamic(func() {
					_ = a.sig.locale.Get()
					a.renderMissingProviderBanner(pal, pane, tab, t)
					a.renderPluginSlot(pal, sdui.SlotChatBanner, "chat-banner-"+pane.ID+"-"+tab.ID, t.ID)
					a.renderGoalFallback(pal, pane, tab, t)
					a.renderSlashCommandMenu(pal, pane, tab, t, composerSig)
					a.renderMentionMenu(pal, pane, tab, t, composerSig)
				})

				surface := components.ComposerSurface(pal).
					Style(style.Dynamic(func() style.Attr {
						if dragOverSig.Get() {
							return style.Of(style.BorderWidth(1.5), style.BorderColor(pal.PrimaryBg))
						}
						return style.Attr{}
					})).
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

				surfaceSize := surface.Size()
				// Read the width in the affected controls only. Rebuilding the entire toolbar
				// after layout can interrupt clicks on unrelated buttons.
				compactGoal := func() bool {
					return agent.IsGoalCommand(agent.Provider(t.Provider), composerSig.Get()) && surfaceSize.Get().Width < 560
				}
				surface.Children(func() {
					ui.Show(dragOverSig, func() {
						ui.Row().Key("comp-drag-strip-"+tab.ID).Style(style.Width(style.Fill), style.Padding(4, 6), style.Radius(8), style.Background(pal.SurfaceMuted), style.Gap(6), style.Align(style.Center), components.ExpandPanelTransition).Children(func() {
							ui.Icon(icons.paperclip).Style(style.FontSize(12), style.TextColor(pal.TextSecondary))
							ui.Text(func() string {
								_ = a.sig.locale.Get()
								return a.t("chat.dropToAttach")
							}).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
						})
					})

					ui.Dynamic(func() {
						_ = a.sig.chatRev.Get()
						a.renderAttachmentStrip(pal, "comp-att-"+tab.ID, tab.Attachments, true, func(rmID string) {
							a.removeAttachmentFromTab(tab, rmID)
							a.markChat()
						})
					})

					a.renderVoiceRecordingStrip(pal, pane, tab, false)

					var area *ui.TextAreaElement
					ui.Dynamic(func() {
						hint := a.currentPrompt(tab, t)
						if hint != nil && len(hint.Items) > 1 {
							renderPromptChoices(pal, pane, tab, hint.MessageID, hint.Items[1:], func(prompt string) {
								a.acceptNextPrompt(pane, tab, t, area, hint, prompt)
							})
						}
					})
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Start)).Children(func() {
						area = ui.TextAreaBase(a.goalEditorText(tab, t, composerSig)).
							Placeholder(func() string {
								a.trackChat(&t.turnRev)
								_ = a.sig.locale.Get()
								if agent.IsGoalCommand(agent.Provider(t.Provider), composerSig.Get()) {
									return a.t("goal.placeholder")
								}
								if hint := a.currentPrompt(tab, t); hint != nil {
									return hint.Items[0]
								}
								switch {
								case func() bool { r, _ := threadActiveRun(t); return r && !t.monitoringTasks() }():
									return a.t("chat.composerPlaceholderRunning")
								case t.isQuickChat():
									return a.t("chat.composerPlaceholderQuick")
								case t.isMainRepo():
									if r := a.repoByID(t.RepoID); r != nil && r.NonGit {
										return a.t("chat.composerPlaceholderFolder")
									}
									return a.t("chat.composerPlaceholderMainRepo")
								default:
									return a.t("chat.composerPlaceholder")
								}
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
								if a.handlePromptKey(k, pane, tab, t, area) {
									return true
								}
								if k.Key == ui.KeyUp && k.Mods == 0 && composerSig.Peek() == "" && len(tab.Attachments) == 0 && len(tab.QuotedRefs) == 0 {
									return a.beginMessageEdit(pane, tab, t, a.editableMessage(tab, t))
								}
								if k.Key != ui.KeyEnter {
									return false
								}
								if k.Mods == ui.Cmd {
									selStart, selEnd := area.TextSelection()
									area.ReplaceText(selStart, selEnd, "\n")
									return true
								}
								if k.Mods == ui.Cmd|ui.Shift {
									tab.ComposerInput = composerSig.Peek()
									if strings.TrimSpace(tab.ComposerInput) != "" || len(tab.Attachments) > 0 {
										a.steerMessageInTab(pane, tab)
										a.Sync()
									}
									return true
								}
								if k.Mods != 0 {
									return false
								}
								tab.ComposerInput = composerSig.Peek()
								if strings.TrimSpace(tab.ComposerInput) != "" || len(tab.Attachments) > 0 {
									a.sendMessageInTab(pane, tab)
									a.Sync()
								}
								return true
							})
						ui.Watch(func() *messageEdit {
							_ = a.sig.chatRev.Get()
							return tab.edit
						}, func(edit, prev *messageEdit) {
							if edit != nil && edit != prev {
								// The editor applies the replacement draft before it can place the caret.
								c.Post(func() {
									if tab.edit != edit || !area.Valid() {
										return
									}
									area.Focus()
									end := len([]rune(edit.target.Text))
									area.SetTextSelection(end, end)
								})
							}
						})
						area.Key("comp-"+tab.ID).
							Label(a.t("chat.composerPlaceholder")).
							Style(style.PlaceholderColor(pal.TextMuted), style.FontSize(13), style.TextColor(pal.Text), style.Grow(1), style.MinWidth(0))
						a.renderPromptKeycap(pal, pane, tab, t, area)
					})

					type composerToolbarKey struct {
						isRunning         bool
						liveMsgID         string
						prov              Provider
						model             string
						effort            string
						mode              agent.PermissionMode
						tier              string
						cliInstalled      bool
						providerReg       bool
						compact           bool
						showTray          bool
						canShowGoal       bool
						availCmdsKnown    bool
						supportsGoal      bool
						hasGoal           bool
						monitoringTasks   bool
						hasContext        bool
						contextPickerOpen bool
						modelPickerOpen   bool
						modePickerOpen    bool
						locale            string
					}
					ui.DynamicOn(func() composerToolbarKey {
						a.trackChat(&t.turnRev)
						trackRev(&t.sessionRev)
						_ = a.sig.panesRev.Get()
						_ = a.sig.overlayRev.Get()
						loc := a.sig.locale.Get()
						isRunning, liveMsg := threadActiveRun(t)
						liveMsgID := ""
						if liveMsg != nil {
							liveMsgID = liveMsg.ID
						}
						prov, model, effort, mode := tab.composerAgent(t)
						_, cliInstalled := a.isCLIInstalled(prov)
						tier := ""
						if tp := tab.composerTier(t); tp != nil {
							tier = *tp
						}
						return composerToolbarKey{
							isRunning:         isRunning,
							liveMsgID:         liveMsgID,
							prov:              prov,
							model:             model,
							effort:            effort,
							mode:              mode,
							tier:              tier,
							cliInstalled:      cliInstalled,
							providerReg:       a.providerRegistered(prov),
							compact:           len(a.Panes) > 1,
							showTray:          tab.ShowTray,
							canShowGoal:       a.canShowGoalToggle(tab, t),
							availCmdsKnown:    t.AvailableCommands != nil,
							supportsGoal:      t.supportsGoal(),
							hasGoal:           t.goal != nil,
							monitoringTasks:   t.monitoringTasks(),
							hasContext:        len(tab.Attachments) > 0 || len(tab.QuotedRefs) > 0 || len(tab.MentionChips) > 0,
							contextPickerOpen: a.SimplePicker.Open && a.SimplePicker.Kind == "context" && a.SimplePicker.TabID == tab.ID,
							modelPickerOpen:   a.ModelPicker.Open && a.ModelPicker.TabID == tab.ID,
							modePickerOpen:    a.SimplePicker.Open && a.SimplePicker.Kind == "mode" && a.SimplePicker.TabID == tab.ID,
							locale:            loc,
						}
					}, func(ck composerToolbarKey) {
						isRunning, liveMsg := threadActiveRun(t)
						prov, model, effort, mode := ck.prov, ck.model, ck.effort, ck.mode
						cliInstalled := ck.cliInstalled
						if !cliInstalled && ck.providerReg {
							a.renderAgentUnavailable(pal, prov)
						}

						compact := ck.compact
						ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
							ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
								a.renderComposerAddContextButton(pal, pane, tab, "comp-attach-"+tab.ID, area)
								if ck.canShowGoal {
									a.renderGoalToggle(pal, pane, tab, t, t.Provider, composerSig, area, surface)
								}
								ui.Dynamic(func() {
									label := a.t("chat.terminal")
									var button ui.Element
									if compactGoal() {
										button = components.IconButton(pal, label, icons.terminal, tab.ShowTray).Tooltip(label)
									} else {
										button = components.GhostButton(pal, label, icons.terminal, pal.TextMuted, tab.ShowTray)
									}
									button.Key("comp-term-" + tab.ID).OnClick(func() {
										a.focusPane(pane)
										a.toggleTerminalTrayForTab(tab)
										a.markChat()
									})
								})
								modelLbl := a.composerModelLabel(prov, model, effort, compact) + a.speedSuffix(ck.tier)
								modelWrap := ui.Box().Key("comp-mdl-" + tab.ID)
								modelWrap.Children(func() {
									active := ck.modelPickerOpen
									a.brandGhostButton(pal, modelLbl+" ▾", prov, active).
										Key("comp-mdl-btn-" + tab.ID).
										OnClick(func() {
											a.focusPane(pane)
											anchor := modelWrap.Bounds()
											if top := surface.Bounds().Y; top >= 240 {
												anchor.Y = top
											}
											a.openModelPicker(pane, tab, false, prov, expandHome(t.WorktreePath), anchor)
										})
								})
								if !compact {
									modeOpt := a.permissionModeOption(prov, mode)
									modeLbl := a.permissionLabel(modeOpt)
									modeCol := pal.TextMuted
									if modeOpt.Danger {
										modeCol = pal.Danger
									}
									modeWrap := ui.Box().Key("comp-mode-" + tab.ID)
									modeWrap.Children(func() {
										active := ck.modePickerOpen
										components.GhostButton(pal, modeLbl+" ▾", icons.shield, modeCol, active).
											Key("comp-mode-btn-" + tab.ID).
											OnClick(func() {
												a.focusPane(pane)
												a.openSimplePicker("mode", pane, tab, modeWrap.Bounds())
											})
									})
									a.renderPluginSlotInline(pal, sdui.SlotChatComposerToolbar, "comp-slot-"+pane.ID+"-"+tab.ID, t.ID)
								}
							})

							ui.Dynamic(func() {
								hasDraft := strings.TrimSpace(composerSig.Get()) != "" || len(tab.Attachments) > 0 || len(tab.QuotedRefs) > 0 || len(tab.MentionChips) > 0
								goalDraft := agent.IsGoalCommand(agent.Provider(t.Provider), composerSig.Peek())
								busy := isRunning && (goalDraft || !(hasDraft && t.monitoringTasks()))
								ui.Row().Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
									if busy && hasDraft && cliInstalled {
										submitLabel := a.t("chat.send")
										if !codexGoalCommand(t, composerSig.Peek()) {
											submitLabel = a.t("chat.queue")
										}
										if !goalDraft {
											components.GhostButton(pal, a.t("chat.steer"), icons.arrowUp, pal.Warning, false).
												Key("comp-steer-" + tab.ID).
												OnClick(func() {
													a.steerMessageInTab(pane, tab)
													a.Sync()
												})
										}
										components.CirclePrimaryIconButton(pal, submitLabel, icons.send, false).
											Key("comp-queue-" + tab.ID).
											OnClick(func() {
												a.sendMessageInTab(pane, tab)
												a.Sync()
											})
										components.CirclePrimaryIconButton(pal, a.t("chat.stop"), icons.stopSquare, false).
											Key("comp-stop-icon-" + tab.ID).
											OnClick(func() {
												a.focusPane(pane)
												a.stopThreadRun(t, liveMsg)
												a.Sync()
											})
										return
									}
									if busy {
										components.CirclePrimaryIconButton(pal, a.t("chat.stop"), icons.stopSquare, false).
											Key("comp-stop-" + tab.ID).
											OnClick(func() {
												a.focusPane(pane)
												a.stopThreadRun(t, liveMsg)
												a.Sync()
											})
										return
									}
									if !cliInstalled {
										return
									}
									a.renderComposerVoiceButton(pal, pane, tab, false, "comp-voice-"+tab.ID, area)
									components.CirclePrimaryIconButton(pal, a.t("chat.send"), icons.send, !hasDraft).
										Key("comp-send-" + tab.ID).
										OnClick(func() {
											a.sendMessageInTab(pane, tab)
											a.Sync()
										})
								})
							})
						})
					})
				})
			})
		})
}

// renderMissingProviderBanner shows a calm, read-only fallback notice above
// the composer when a historical thread belongs to an agent plugin that is
// currently not installed or disabled, while keeping all history & diffs visible.
func (a *App) renderMissingProviderBanner(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread) {
	if t == nil || t.Provider == "" || a.providerRegistered(t.Provider) {
		return
	}
	components.Card(pal).Key("missing-prov-"+pane.ID+"-"+tab.ID).Style(
		style.Width(style.Fill),
		style.Background(pal.WarningBg),
		style.BorderWidth(1),
		style.BorderColor(pal.Border),
		style.Padding(10, 12),
		style.Gap(8),
	).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10), style.Wrap(true)).Children(func() {
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(8), style.Align(style.Start)).Children(func() {
				ui.Icon(icons.alertCircle).Style(style.FontSize(14), style.TextColor(pal.Warning), style.NoShrink(true))
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Text(a.tf("chat.missingProviderTitle", map[string]any{"agent": a.providerDisplayName(t.Provider)})).
						Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text))
					ui.Text(a.t("chat.missingProviderBody")).
						Style(style.FontSize(11), style.TextColor(pal.TextSecondary))
				})
			})
			ui.Row().Style(style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				if _, isMigrated := agent.LookupOfficialMigratedAgent(agent.Provider(t.Provider)); isMigrated && a.Plugins != nil {
					components.PrimaryButton(pal, a.t("chat.missingProviderInstall"), icons.arrowDown).
						Key("missing-prov-install-" + pane.ID + "-" + tab.ID).
						OnClick(func() {
							a.focusPane(pane)
							a.openPluginInstallForProvider(t.Provider)
						})
				}
				if len(a.selectableAgents()) > 0 {
					components.SecondaryButton(pal, a.t("chat.missingProviderHandoff"), icons.arrowRight).
						Key("missing-prov-handoff-" + pane.ID + "-" + tab.ID).
						OnClick(func() {
							a.focusPane(pane)
							a.openHandoff(t, handoffContinue)
						})
				}
				components.GhostButton(pal, a.t("cli.openAgentSettings"), icons.sliders, pal.Text, false).
					Key("missing-prov-settings-" + pane.ID + "-" + tab.ID).
					OnClick(func() {
						a.focusPane(pane)
						a.OpenPluginCenter()
						a.Sync()
					})
			})
		})
	})
}

// insertNewlineAtCaret splices "\n" at the last known selection when the text
// length matches the previous frame, or appends "\n" at the end otherwise, and
// returns the new text plus the rune offset right after the inserted newline.
func insertNewlineAtCaret(text string, selStart, selEnd, lastLen int) (string, int) {
	runes := []rune(text)
	if len(runes) == lastLen && selStart >= 0 && selEnd >= selStart && selEnd <= len(runes) {
		out := make([]rune, 0, len(runes)-(selEnd-selStart)+1)
		out = append(out, runes[:selStart]...)
		out = append(out, '\n')
		out = append(out, runes[selEnd:]...)
		return string(out), selStart + 1
	}
	return text + "\n", len(runes) + 1
}

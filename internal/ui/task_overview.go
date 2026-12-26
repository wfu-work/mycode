package mycodeui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/core"
	"mycode/internal/htmlpreview"
	"mycode/internal/visualization"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

type taskOverviewState struct {
	Open             bool
	PluginsExpanded  bool
	ShowAllSkills    bool
	SubagentsOpen    bool
	ShowAllSubagents bool
	ShowAllTasks     bool
	ShowAllArtifacts bool
	memoryRepo       string
	memoryPrevious   string
	memoryDraft      *ui.Signal[string]
	lastSample       core.ProcessSample
}

// ToggleTaskOverview toggles the floating top-right Task Overview popover.
func (a *App) ToggleTaskOverview() {
	if a.ShowOnboarding || a.ShowSettings {
		return
	}
	a.TaskOverview.memoryRepo = ""
	a.TaskOverview.Open = !a.TaskOverview.Open
	if a.TaskOverview.Open {
		a.ClosePluginPopover()
		a.closeQuotaPopover()
		a.closeTopBarMenu()
		a.closeTabContextMenu()
		a.closeRightPanelMenus()
		a.closeRepoMenu()
		a.closeSessionMenu()
		a.closeModelPicker()
		a.closeFontPicker()
		a.LangPicker.Open = false
	}
	a.markOverlays()
	a.markTabs()
	a.markRightPanel()
}

// CloseTaskOverview dismisses the floating Task Overview popover.
func (a *App) CloseTaskOverview() {
	if !a.TaskOverview.Open {
		return
	}
	a.TaskOverview.Open = false
	a.markOverlays()
	a.markTabs()
	a.markRightPanel()
}

type overviewSubagentItem struct {
	key     string
	title   string
	meta    string
	running bool
	onClick func()
}

type overviewTaskItem struct {
	key     string
	title   string
	running bool
	onClick func()
	onStop  func()
}

type overviewArtifactItem struct {
	key     string
	title   string
	sub     string
	icon    *ui.SVG
	onClick func()
}

func (a *App) collectOverviewSubagents(th *Thread) []overviewSubagentItem {
	var runningItems []overviewSubagentItem
	var doneItems []overviewSubagentItem

	if th != nil {
		for mi := len(th.Messages) - 1; mi >= 0; mi-- {
			msg := th.Messages[mi]
			if msg == nil || msg.Tools == nil {
				continue
			}
			for ti := len(msg.Tools.Items) - 1; ti >= 0; ti-- {
				it := msg.Tools.Items[ti]
				if it == nil || it.Kind != "subagent" {
					continue
				}
				title := strings.TrimSpace(it.Summary)
				if title == "" {
					title = strings.TrimSpace(it.Target)
				}
				if title == "" {
					title = strings.TrimSpace(it.Label)
				}
				if title == "" {
					title = "Subagent"
				}
				m := msg
				entry := overviewSubagentItem{
					key:     fmt.Sprintf("ov-sub-%s-%d-%d", th.ID, mi, ti),
					title:   title,
					meta:    strings.TrimSpace(it.Meta),
					running: it.Running,
					onClick: func() {
						m.WorkOpen = true
						m.WorkLiveCollapsed = false
						if m.Tools != nil {
							m.Tools.Open = true
						}
						a.CloseTaskOverview()
						a.markChat()
					},
				}
				if it.Running {
					runningItems = append(runningItems, entry)
				} else {
					doneItems = append(doneItems, entry)
				}
			}
		}
	}

	// Include other running sibling threads in the same repository/worktree.
	activeID := ""
	activeRepo := ""
	if th != nil {
		activeID = th.ID
		activeRepo = th.RepoID
	}
	for _, other := range a.Threads {
		if other == nil || other.ID == activeID || other.Status != StatusRunning {
			continue
		}
		if activeRepo != "" && other.RepoID != activeRepo {
			continue
		}
		target := other
		label := target.displayTitle()
		runningItems = append(runningItems, overviewSubagentItem{
			key:     "ov-sub-thread-" + target.ID,
			title:   label,
			meta:    target.shortBranch(),
			running: true,
			onClick: func() {
				a.selectThread(target.ID)
				a.CloseTaskOverview()
				a.Sync()
			},
		})
	}

	return append(runningItems, doneItems...)
}

func (a *App) collectOverviewBackgroundTasks(th *Thread) (running []overviewTaskItem, history []overviewTaskItem) {
	seenIDs := map[string]bool{}

	// 1. Live provider-owned background tasks on the active thread.
	if th != nil {
		for _, task := range th.tasks {
			tk := task
			label := strings.TrimSpace(tk.Label)
			if label == "" {
				label = tk.ID
			}
			seenIDs[tk.ID] = true
			if tk.ToolID != "" {
				seenIDs[tk.ToolID] = true
			}
			var stopFn func()
			if th.RunHandle != nil {
				threadRef := th
				stopFn = func() {
					a.stopAgentTask(threadRef, tk.ID)
				}
			}
			running = append(running, overviewTaskItem{
				key:     "ov-bgtask-" + tk.ID,
				title:   label,
				running: true,
				onStop:  stopFn,
				onClick: func() {
					if m, _ := th.taskTool(tk, ""); m != nil {
						m.WorkOpen = true
						m.WorkLiveCollapsed = false
						if m.Tools != nil {
							m.Tools.Open = true
						}
					}
					a.CloseTaskOverview()
					a.markChat()
				},
			})
		}
	}

	// 2. Open native terminal tabs in the right panel host and bottom dock.
	for _, tab := range a.RightPanel.Tabs {
		if tab == nil || tab.Kind != RightPanelTerminal {
			continue
		}
		tabID := tab.ID
		title := a.rightPanelTabTitle(tab)
		running = append(running, overviewTaskItem{
			key:     "ov-term-" + tabID,
			title:   title,
			running: true,
			onClick: func() {
				a.RightPanel.Visible = true
				a.RightPanel.ShowLauncher = false
				a.activateRightPanelTab(tabID)
				a.CloseTaskOverview()
				a.markRightPanel()
			},
		})
	}
	for _, tab := range a.BottomTerminal.Tabs {
		if tab == nil {
			continue
		}
		tabID := tab.ID
		title := a.rightPanelTabTitle(tab)
		running = append(running, overviewTaskItem{
			key:     "ov-bterm-" + tabID,
			title:   title,
			running: true,
			onClick: func() {
				a.ActivateBottomTerminalTab(tabID)
				a.CloseTaskOverview()
			},
		})
	}

	// 3. Background-persisted running threads across the workspace.
	for _, other := range a.Threads {
		if other == nil || other.background == nil || other.Status != StatusRunning {
			continue
		}
		target := other
		running = append(running, overviewTaskItem{
			key:     "ov-bgthread-" + target.ID,
			title:   target.displayTitle(),
			running: true,
			onClick: func() {
				a.selectThread(target.ID)
				a.CloseTaskOverview()
				a.Sync()
			},
		})
	}

	// 4. Command tool calls on the active thread (running first, completed in history).
	if th != nil {
		for mi := len(th.Messages) - 1; mi >= 0; mi-- {
			msg := th.Messages[mi]
			if msg == nil || msg.Tools == nil {
				continue
			}
			for ti := len(msg.Tools.Items) - 1; ti >= 0; ti-- {
				it := msg.Tools.Items[ti]
				if it == nil || it.Kind != "command" {
					continue
				}
				if it.ID != "" && seenIDs[it.ID] {
					continue
				}
				label := strings.TrimSpace(it.Summary)
				if label == "" {
					label = strings.TrimSpace(it.Target)
				}
				if label == "" {
					label = strings.TrimSpace(it.Label)
				}
				if label == "" {
					continue
				}
				m := msg
				entry := overviewTaskItem{
					key:     fmt.Sprintf("ov-cmd-%s-%d-%d", th.ID, mi, ti),
					title:   label,
					running: it.Running,
					onClick: func() {
						m.WorkOpen = true
						m.WorkLiveCollapsed = false
						if m.Tools != nil {
							m.Tools.Open = true
						}
						a.CloseTaskOverview()
						a.markChat()
					},
				}
				if it.Running {
					running = append(running, entry)
				} else {
					history = append(history, entry)
				}
			}
		}
	}

	return running, history
}

func overviewArtifactTitle(relPath string) string {
	base := filepath.Base(strings.TrimSpace(relPath))
	ext := strings.ToLower(filepath.Ext(base))
	if ext == ".md" || ext == ".markdown" {
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		stem = strings.NewReplacer("_", " ", "-", " ").Replace(stem)
		words := strings.Fields(stem)
		for i, w := range words {
			if len(w) > 0 {
				words[i] = strings.ToUpper(w[:1]) + w[1:]
			}
		}
		if len(words) > 0 {
			return strings.Join(words, " ")
		}
	}
	return base
}

func (a *App) collectOverviewArtifacts(th *Thread) []overviewArtifactItem {
	if th == nil {
		return nil
	}
	var docs []overviewArtifactItem
	var code []overviewArtifactItem
	seen := map[string]bool{}

	worktree := strings.TrimSpace(th.WorktreePath)
	resolveAbs := func(p string) string {
		p = strings.TrimSpace(p)
		if p == "" {
			return ""
		}
		if filepath.IsAbs(p) {
			return filepath.Clean(p)
		}
		if worktree != "" {
			return filepath.Join(worktree, p)
		}
		return p
	}

	// 1. Created PRs and attachments (newest messages first).
	for mi := len(th.Messages) - 1; mi >= 0; mi-- {
		msg := th.Messages[mi]
		if msg == nil {
			continue
		}
		if msg.CreatedPR != nil && strings.TrimSpace(msg.CreatedPR.URL) != "" {
			pr := *msg.CreatedPR
			k := "pr:" + pr.URL
			if !seen[k] {
				seen[k] = true
				title := strings.TrimSpace(pr.Title)
				if title == "" {
					title = "PR #" + pr.Number
				}
				threadRef := th
				docs = append(docs, overviewArtifactItem{
					key:   "ov-art-pr-" + pr.Number,
					title: title,
					sub:   "#" + pr.Number,
					icon:  icons.pullRequest,
					onClick: func() {
						a.openRightPanelPR(threadRef, pr.URL)
						a.CloseTaskOverview()
						a.markRightPanel()
					},
				})
			}
		}
		if !msg.IsUser && !msg.ThinkingLive && strings.Contains(msg.Text, "visualize") {
			for _, block := range visualization.Blocks(msg.Text) {
				k := "ov-art-viz-" + msg.ID + "-" + block.ID()
				if seen[k] {
					continue
				}
				seen[k] = true
				title := block.Title
				if title == "" {
					title = a.t("chat.visualization")
				}
				docs = append(docs, overviewArtifactItem{key: k, title: title, sub: "HTML", icon: icons.globe, onClick: func() {
					a.CloseTaskOverview()
					a.openHTMLVisualization(th, msg.ID, block.Reference)
				}})
			}
		}
		// A linked deliverable may be ignored by Git and have no diff or attachment.
		if !msg.IsUser && !msg.ThinkingLive && strings.Contains(msg.Text, "](") && strings.Contains(strings.ToLower(msg.Text), ".htm") {
			md := parser.Parse(msg.Text)
			for i := 0; i < md.Len(); i++ {
				nodes := md.Inlines(i)
				for j, node := range nodes {
					if node.Pending || node.Kind != parser.Link {
						continue
					}
					path, line, _ := parseLocalFileRef(node.Dest, worktree)
					if line != 0 || !htmlpreview.IsHTML(path) || seen[path] {
						continue
					}
					seen[path] = true
					title := parser.PlainText(nodes[j+1 : node.Next])
					if strings.TrimSpace(title) == "" {
						title = overviewArtifactTitle(path)
					}
					docs = append(docs, overviewArtifactItem{key: fmt.Sprintf("ov-art-html-%d-%d-%d", mi, i, j), title: title, sub: "HTML", icon: icons.globe, onClick: func() {
						a.CloseTaskOverview()
						a.openHTMLFile(worktree, path)
					}})
				}
			}
		}
		for ai := len(msg.Attachments) - 1; ai >= 0; ai-- {
			att := msg.Attachments[ai]
			if att.IsDir || strings.TrimSpace(att.Path) == "" {
				continue
			}
			norm := filepath.Clean(att.Path)
			if seen[norm] {
				continue
			}
			seen[norm] = true
			attCopy := att
			name := strings.TrimSpace(attCopy.Name)
			if name == "" {
				name = filepath.Base(norm)
			}
			ic := icons.file
			docs = append(docs, overviewArtifactItem{
				key:   fmt.Sprintf("ov-art-att-%d-%d", mi, ai),
				title: overviewArtifactTitle(name),
				icon:  ic,
				onClick: func() {
					if strings.EqualFold(filepath.Ext(norm), ".pdf") {
						a.openOverviewPDF(norm)
					} else if attCopy.IsImage {
						a.openImageLightboxWithList(nil, norm)
					} else {
						a.OpenFileInPreviewPanel(norm, name)
					}
					a.CloseTaskOverview()
					a.markOverlays()
					a.markRightPanel()
				},
			})
		}
	}

	// 2. Changed & created files from thread working tree & inline turn diffs.
	addDiffFile := func(idx int, df *DiffFile, fromWorkingTree bool) {
		if df == nil {
			return
		}
		rel := strings.TrimSpace(df.Path)
		if rel == "" {
			rel = strings.TrimSpace(df.Name)
		}
		if rel == "" {
			return
		}
		abs := resolveAbs(rel)
		if seen[abs] {
			return
		}
		seen[abs] = true
		ext := strings.ToLower(filepath.Ext(rel))
		isDoc := ext == ".htm" || ext == ".html" || ext == ".pdf" || ext == ".md" || ext == ".markdown" || ext == ".mdx" || ext == ".txt" || ext == ".svg" || ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp"
		isImg := ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp"
		sub := ""
		if df.Added > 0 || df.Deleted > 0 {
			sub = fmt.Sprintf("+%d -%d", df.Added, df.Deleted)
		}
		fileIdx := idx
		item := overviewArtifactItem{
			key:   fmt.Sprintf("ov-art-file-%s", rel),
			title: overviewArtifactTitle(rel),
			sub:   sub,
			icon:  icons.file,
			onClick: func() {
				if ext == ".pdf" {
					a.openOverviewPDF(abs)
					a.CloseTaskOverview()
					return
				}
				if isImg {
					a.openImageLightboxWithList(nil, abs)
					a.CloseTaskOverview()
					a.markOverlays()
					return
				}
				if isDoc {
					a.OpenFileInPreviewPanel(abs, rel)
					a.CloseTaskOverview()
					a.markRightPanel()
					return
				}
				if fromWorkingTree && fileIdx >= 0 && fileIdx < len(th.Files) {
					a.ActiveFileIdx = fileIdx
					a.ShowDiff = true
					a.openRightPanelDiff()
				} else {
					a.OpenFileInPreviewPanel(abs, rel)
				}
				a.CloseTaskOverview()
				a.markDiff()
				a.markRightPanel()
			},
		}
		if isDoc {
			docs = append(docs, item)
		} else {
			item.icon = icons.fileCode
			code = append(code, item)
		}
	}

	for i, df := range th.Files {
		addDiffFile(i, df, true)
	}
	for mi := len(th.Messages) - 1; mi >= 0; mi-- {
		msg := th.Messages[mi]
		if msg == nil || msg.InlineDiff == nil {
			continue
		}
		for _, df := range msg.InlineDiff.Files {
			addDiffFile(-1, df, false)
		}
	}

	return append(docs, code...)
}

func (a *App) latestPlanSteps(th *Thread) []PlanStep {
	if th == nil {
		return nil
	}
	for i := len(th.Messages) - 1; i >= 0; i-- {
		if msg := th.Messages[i]; msg != nil && len(msg.PlanSteps) > 0 {
			return msg.PlanSteps
		}
	}
	return nil
}

func (a *App) overviewHasActiveWork() bool {
	th := a.activeThread()
	if th == nil {
		return false
	}
	if len(th.tasks) > 0 {
		return true
	}
	for i := len(th.Messages) - 1; i >= 0; i-- {
		msg := th.Messages[i]
		if msg == nil || msg.Tools == nil {
			continue
		}
		// Completed turns have already cleared Running flags in finishOutput.
		if !msg.ThinkingLive && msg.outcome != "" {
			continue
		}
		for _, it := range msg.Tools.Items {
			if it != nil && it.Running && (it.Kind == "subagent" || it.Kind == "command") {
				return true
			}
		}
	}
	return false
}

// renderTaskOverviewTrigger renders the compact top-right trigger button that
// toggles the floating Task Overview popover.
func (a *App) renderTaskOverviewTrigger(pal components.Palette, key string) {
	isOpen := func() bool {
		return a.sig.taskOverviewOpen != nil && a.sig.taskOverviewOpen.Get()
	}
	btn := ui.ButtonBase().Group().
		Key(key).
		Label(a.t("overview.title")).
		Tooltip(func() string {
			if isOpen() {
				return ""
			}
			return a.t("overview.toggleTooltip")
		}).
		Style(
			s.Width(28),
			s.Height(28),
			s.Radius(6),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			s.Background(func() s.Color {
				if isOpen() {
					return pal.SurfaceActive
				}
				return s.Transparent
			}),
			s.Hover(s.Background(pal.SurfaceHover), s.Scale(1.04)),
			components.PressScale(0.92),
			components.HoverTransition,
		).OnClick(func() {
		a.ToggleTaskOverview()
	})
	btn.Children(func() {
		ui.Icon(icons.overview).Style(
			s.FontSize(15.5),
			s.TextColor(func() s.Color {
				if isOpen() {
					return pal.Text
				}
				return pal.IconMuted
			}),
			s.GroupHover(s.TextColor(pal.Text)),
			components.IconHoverAttr(icons.overview),
		)
		ui.Show(func() bool {
			_ = a.sig.tabsRev.Get()
			if th := a.activeThread(); th != nil {
				a.trackChat(&th.turnRev)
				if n := len(th.Messages); n > 0 && th.Messages[n-1] != nil {
					a.trackChat(&th.Messages[n-1].activityRev)
				}
			} else {
				_ = a.sig.chatRev.Get()
			}
			return a.overviewHasActiveWork()
		}, func() {
			ui.Box().Key(key+"-dot").PassThrough(true).Style(
				s.Position(s.Absolute),
				s.Top(5),
				s.Right(5),
				s.Width(6),
				s.Height(6),
				s.Radius(components.RadiusPill),
				s.Background(pal.Success),
				ui.LiveOpacity(components.LivePulseOpacity()),
				components.ChipTransition,
			)
		})
	})
}

func appendOverviewExtsKey(sb *strings.Builder, label string, items []overviewAIExtension) {
	sb.WriteString(label)
	sb.WriteByte('[')
	for _, it := range items {
		sb.WriteString(it.Key)
		sb.WriteByte(':')
		sb.WriteString(it.Name)
		sb.WriteByte(':')
		sb.WriteString(it.Detail)
		sb.WriteByte(':')
		sb.WriteString(fmt.Sprintf("%d:%v|", it.CallCount, it.Running))
	}
	sb.WriteByte(']')
}

// renderTaskOverviewPopover mounts the floating top-right "Overview" card overlay
// above the workspace (modeled on compact floating task-overview panels).
func (a *App) renderTaskOverviewPopover(pal components.Palette) {
	ui.Show(a.sig.taskOverviewOpen, func() {
		components.MenuBackdrop("task-overview-backdrop", 59, func() {
			a.CloseTaskOverview()
		})

		ui.Column().Key("task-overview-popover").Style(
			components.MenuSurface(pal),
			components.PopoverDownTransition,
			s.Position(s.Absolute),
			s.Top(44),
			s.Right(12),
			s.Width(292),
			s.ZIndex(60),
			s.Radius(12),
			s.Padding(0),
			s.Overflow(s.Clip),
		).Children(func() {
			// 1. Header Row (`概览` + reactive live dot + close button) stays mounted across refreshes.
			ui.Row().Key("task-overview-header").Style(
				s.Width(s.Fill),
				s.Padding(10, 12, 6, 14),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(8),
				s.NoShrink(true),
			).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(func() string {
						_ = a.sig.locale.Get()
						return a.t("overview.title")
					}).Style(
						s.FontSize(12.5),
						s.FontWeight(components.WeightSemibold),
						s.TextColor(pal.Text),
						s.SingleLine(true),
					)
					ui.Show(func() bool {
						_ = a.sig.chatRev.Get()
						_ = a.sig.tabsRev.Get()
						th := a.activeThread()
						if th != nil {
							trackRev(&th.turnRev)
						}
						runningTasks, _ := a.collectOverviewBackgroundTasks(th)
						return len(runningTasks) > 0
					}, func() {
						ui.Box().Key("task-overview-live-dot").Style(
							s.Width(6),
							s.Height(6),
							s.Radius(components.RadiusPill),
							s.Background(pal.Success),
							s.NoShrink(true),
						)
					})
				})
				closeBtn := ui.ButtonBase().Key("task-overview-close").Label(a.t("rightPanel.hide")).Style(
					s.Width(22),
					s.Height(22),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.HoverTransition,
				).OnClick(func() {
					a.CloseTaskOverview()
				})
				closeBtn.Children(func() {
					ui.Icon(icons.closeX).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				})
			})

			// 2. Scrollable Overview Sections — keep the ScrollView, diagnostics timer,
			// and project note editor alive while only rebuilding changed sections.
			ui.ScrollView().Key("task-overview-scroll").Scrollbars(false).Style(
				s.Width(s.Fill),
				s.MaxHeight(540),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(2, 6, 10, 6), s.Gap(2)).Children(func() {
					// Section A: Quick Workspace Launchers (审阅 / 文件 / 终端 / 插件 ›)
					ui.DynamicOn(func() string {
						_ = a.sig.overlayRev.Get()
						_ = a.sig.chatRev.Get()
						_ = a.sig.tabsRev.Get()
						_ = a.sig.diffRev.Get()
						_ = a.sig.rightPanelRev.Get()
						loc := a.sig.locale.Get()
						th := a.activeThread()
						diffCount := 0
						threadID := ""
						if th != nil {
							threadID = th.ID
							trackRev(&th.filesRev)
							trackRev(&th.turnRev)
							diffCount = len(th.Files)
						}
						termCount := len(a.BottomTerminal.Tabs)
						for _, rt := range a.RightPanel.Tabs {
							if rt != nil && rt.Kind == RightPanelTerminal {
								termCount++
							}
						}
						exts := a.collectOverviewSessionExtensions(th)
						var sb strings.Builder
						sb.WriteString(fmt.Sprintf("%s|%s|%d|%d|%v|%v|%d|", loc, threadID, diffCount, termCount, a.TaskOverview.PluginsExpanded, a.TaskOverview.ShowAllSkills, exts.TotalCount()))
						if a.TaskOverview.PluginsExpanded {
							appendOverviewExtsKey(&sb, "u", exts.Used)
							appendOverviewExtsKey(&sb, "p", exts.Plugins)
							appendOverviewExtsKey(&sb, "s", exts.Skills)
							appendOverviewExtsKey(&sb, "m", exts.MCPServers)
						}
						return sb.String()
					}, func(_ string) {
						th := a.activeThread()
						diffCount := 0
						if th != nil {
							diffCount = len(th.Files)
						}
						termCount := len(a.BottomTerminal.Tabs)
						for _, rt := range a.RightPanel.Tabs {
							if rt != nil && rt.Kind == RightPanelTerminal {
								termCount++
							}
						}

						if th != nil && !th.IsDemo {
							renderOverviewActionRow(pal, "ov-insights", icons.chartLine, a.t("insight.title"), 0, nil, func() { a.CloseTaskOverview(); a.openInsights(th) })
						}
						if th != nil && !th.IsDemo && th.WorktreePath != "" {
							if th.RepoID != "" {
								renderOverviewActionRow(pal, "ov-project-rules", icons.fileCode, a.t("rules.title"), 0, nil, func() { a.CloseTaskOverview(); a.openRules(a.activeTab(), th, "", "") })
							}
							renderOverviewActionRow(pal, "ov-turn-reviews", icons.listChecks, a.t("turnReview.title"), 0, nil, func() { a.CloseTaskOverview(); a.openTurnReviews(th, "") })
						}
						renderOverviewActionRow(pal, "ov-act-review", icons.fileCode, a.t("overview.review"), diffCount, nil, func() {
							a.ShowDiff = true
							a.openRightPanelDiff()
							a.CloseTaskOverview()
							a.markDiff()
							a.markRightPanel()
						})
						renderOverviewActionRow(pal, "ov-act-files", icons.folderTree, a.t("overview.files"), 0, nil, func() {
							a.OpenRightPanel(RightPanelFiles)
							a.CloseTaskOverview()
							a.markRightPanel()
						})
						renderOverviewActionRow(pal, "ov-act-terminal", icons.terminalBox, a.t("overview.terminal"), termCount, nil, func() {
							a.OpenRightPanel(RightPanelTerminal)
							a.CloseTaskOverview()
							a.markRightPanel()
						})
						sessionExts := a.collectOverviewSessionExtensions(th)
						plugTrail := icons.chevronR
						if a.TaskOverview.PluginsExpanded {
							plugTrail = icons.chevronD
						}
						renderOverviewActionRow(pal, "ov-act-plugins", icons.sparkles, a.t("overview.plugins"), sessionExts.TotalCount(), plugTrail, func() {
							a.TaskOverview.PluginsExpanded = !a.TaskOverview.PluginsExpanded
							a.markOverlays()
						})

						if a.TaskOverview.PluginsExpanded {
							a.renderOverviewPluginsSubmenu(pal, sessionExts)
						}
					})

					// Hairline separator between quick actions and live session telemetry
					ui.Box().Style(s.Width(s.Fill), s.Padding(6, 6)).Children(func() {
						ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle))
					})

					a.renderProcessSample(pal)

					type projectNoteKey struct {
						repoID     string
						isDemo     bool
						memoryOpen bool
						locale     string
					}
					ui.DynamicOn(func() projectNoteKey {
						_ = a.sig.overlayRev.Get()
						_ = a.sig.tabsRev.Get()
						loc := a.sig.locale.Get()
						th := a.activeThread()
						if th == nil || th.isQuickChat() || th.RepoID == "" {
							return projectNoteKey{locale: loc}
						}
						repo := a.repoByID(th.RepoID)
						if repo == nil {
							return projectNoteKey{locale: loc}
						}
						return projectNoteKey{
							repoID:     th.RepoID,
							isDemo:     repo.IsDemo,
							memoryOpen: a.TaskOverview.memoryRepo == th.RepoID && a.TaskOverview.memoryDraft != nil,
							locale:     loc,
						}
					}, func(nk projectNoteKey) {
						if nk.repoID != "" && !nk.isDemo {
							a.renderProjectNote(pal, nk.repoID)
						}
					})

					ui.DynamicOn(func() string {
						_ = a.sig.overlayRev.Get()
						_ = a.sig.chatRev.Get()
						_ = a.sig.tabsRev.Get()
						_ = a.sig.diffRev.Get()
						loc := a.sig.locale.Get()
						th := a.activeThread()
						threadID := ""
						if th != nil {
							threadID = th.ID
							trackRev(&th.filesRev)
							trackRev(&th.outputRev)
							trackRev(&th.turnRev)
						}
						subagents := a.collectOverviewSubagents(th)
						runningTasks, historyTasks := a.collectOverviewBackgroundTasks(th)
						artifacts := a.collectOverviewArtifacts(th)
						planSteps := a.latestPlanSteps(th)
						var sb strings.Builder
						sb.WriteString(fmt.Sprintf("%s|%s|%v|%v|%v|%v|", loc, threadID, a.TaskOverview.SubagentsOpen, a.TaskOverview.ShowAllSubagents, a.TaskOverview.ShowAllTasks, a.TaskOverview.ShowAllArtifacts))
						sb.WriteString("pl[")
						for _, ps := range planSteps {
							sb.WriteString(ps.Status)
							sb.WriteByte(':')
							sb.WriteString(ps.Title)
							sb.WriteByte('|')
						}
						sb.WriteString("]sa[")
						for _, sa := range subagents {
							sb.WriteString(fmt.Sprintf("%s:%s:%s:%v|", sa.key, sa.title, sa.meta, sa.running))
						}
						sb.WriteString("]rt[")
						for _, tk := range runningTasks {
							sb.WriteString(fmt.Sprintf("%s:%s:%v|", tk.key, tk.title, tk.running))
						}
						sb.WriteString("]ht[")
						for _, tk := range historyTasks {
							sb.WriteString(fmt.Sprintf("%s:%s:%v|", tk.key, tk.title, tk.running))
						}
						sb.WriteString("]ar[")
						for _, ar := range artifacts {
							sb.WriteString(fmt.Sprintf("%s:%s:%s|", ar.key, ar.title, ar.sub))
						}
						sb.WriteByte(']')
						return sb.String()
					}, func(_ string) {
						th := a.activeThread()
						subagents := a.collectOverviewSubagents(th)
						runningTasks, historyTasks := a.collectOverviewBackgroundTasks(th)
						totalTasks := len(runningTasks) + len(historyTasks)
						artifacts := a.collectOverviewArtifacts(th)
						planSteps := a.latestPlanSteps(th)

						// Optional live Plan Steps summary when present on active thread
						if len(planSteps) > 0 {
							a.renderOverviewPlanSection(pal, planSteps)
						}

						// Section B: 子代理 (Subagents)
						a.renderOverviewSubagentsSection(pal, subagents)

						// Section C: 后台任务 (Background Tasks)
						a.renderOverviewTasksSection(pal, runningTasks, historyTasks, totalTasks)

						// Section D: 产物 (Artifacts)
						a.renderOverviewArtifactsSection(pal, artifacts)
					})
				})
			})
		})
	})
}

func renderOverviewActionRow(pal components.Palette, key string, icon *ui.SVG, label string, count int, trailingIcon *ui.SVG, onClick func()) {
	btn := ui.ButtonBase().Key(key).Label(label).Style(
		s.Width(s.Fill),
		s.Height(30),
		s.Padding(0, 8),
		s.Radius(7),
		s.Gap(8),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(pal.SurfaceHover)),
		components.PressScale(0.985),
		components.HoverTransition,
	).OnClick(onClick)
	btn.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(9), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Box().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				ui.Icon(icon).Style(s.FontSize(14.5), s.TextColor(pal.IconMuted))
			})
			ui.Text(label).Style(
				s.FontSize(12.5),
				s.FontWeight(components.WeightMedium),
				s.TextColor(pal.Text),
				s.SingleLine(true),
				s.MinWidth(0),
			)
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
			if count > 0 {
				ui.Text(fmt.Sprintf("%d", count)).Style(
					s.FontSize(11),
					s.FontFeatures(components.TabularNums),
					s.TextColor(pal.TextMuted),
					s.SingleLine(true),
				)
			}
			if trailingIcon != nil {
				ui.Icon(trailingIcon).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
			}
		})
	})
}

func (a *App) renderOverviewPluginsSubmenu(pal components.Palette, exts overviewSessionExtensions) {
	ui.Column().Key("ov-plugins-sub").Style(
		s.Width(s.Fill),
		s.Padding(2, 4, 6, 20),
		s.Gap(6),
	).Children(func() {
		if exts.TotalCount() == 0 {
			ui.Text(a.t("overview.noAIExtensions")).Style(
				s.Padding(4, 6),
				s.FontSize(11.5),
				s.TextColor(pal.TextMuted),
			)
			return
		}

		renderGroupHeader := func(title string, count int) {
			ui.Row().Style(s.Width(s.Fill), s.Padding(2, 6, 1, 6), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(title).Style(
					s.FontSize(10.5),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.TextMuted),
					s.SingleLine(true),
				)
				if count > 0 {
					ui.Text(fmt.Sprintf("%d", count)).Style(
						s.FontSize(10),
						s.FontFeatures(components.TabularNums),
						s.TextColor(pal.TextMuted),
						s.Opacity(0.8),
						s.SingleLine(true),
					)
				}
			})
		}

		renderExtRow := func(item overviewAIExtension, icon *ui.SVG, iconColor s.Color, trailing string, clickable bool, onClick func()) {
			rowStyle := []s.Attr{
				s.Width(s.Fill),
				s.Height(25),
				s.Padding(0, 6),
				s.Radius(6),
				s.Gap(6),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
			}
			renderBody := func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Grow(1), s.MinWidth(0)).Children(func() {
					if item.Running {
						components.Spinner(11, pal.TextMuted)
					} else if item.CallCount > 0 {
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Success), s.NoShrink(true))
					} else if icon != nil {
						ui.Icon(icon).Style(s.FontSize(11.5), s.TextColor(iconColor), s.NoShrink(true))
					}
					ui.Text(item.Name).Style(
						s.FontSize(12),
						s.TextColor(pal.TextSecondary),
						s.SingleLine(true),
						s.MinWidth(0),
					)
				})
				if trailing != "" {
					ui.Text(trailing).Style(
						s.Font(pal.EffectiveMonoFont()),
						s.FontSize(10.5),
						s.FontFeatures(components.TabularNums),
						s.TextColor(pal.TextMuted),
						s.Opacity(0.85),
						s.SingleLine(true),
						s.NoShrink(true),
					)
				}
			}
			if clickable && onClick != nil {
				rowStyle = append(rowStyle, s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition)
				btn := ui.ButtonBase().Key("ov-ext-" + item.Key).Label(item.Name).Style(rowStyle...).OnClick(onClick)
				if item.Detail != "" {
					btn.Tooltip(item.Detail)
				}
				btn.Children(renderBody)
				return
			}
			row := ui.Row().Key("ov-ext-" + item.Key).Style(rowStyle...)
			if item.Detail != "" {
				row.Tooltip(item.Detail)
			}
			row.Children(renderBody)
		}

		// 1. Invoked in this session (MCP tools, read skills, triggered hooks).
		if len(exts.Used) > 0 {
			ui.Column().Key("ov-ext-grp-used").Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
				renderGroupHeader(a.t("overview.aiUsed"), len(exts.Used))
				for _, item := range exts.Used {
					it := item
					trail := overviewCountLabel(it.CallCount)
					if trail == "" {
						trail = it.Detail
					} else if it.Detail != "" {
						trail = it.Detail + " " + trail
					}
					onClick := it.OnClick
					if onClick == nil && it.SkillPath != "" {
						p := it.SkillPath
						onClick = func() {
							a.CloseTaskOverview()
							a.openPluginPreviewPath(p)
						}
					}
					renderExtRow(it, icons.sparkles, pal.Success, trail, onClick != nil, onClick)
				}
			})
		}

		// 2. Active AI provider plugins (e.g. Antigravity / Claude / Codex plugins).
		if len(exts.Plugins) > 0 {
			ui.Column().Key("ov-ext-grp-plugins").Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
				hdr := a.t("overview.aiPlugins")
				if exts.ProviderName != "" {
					hdr = exts.ProviderName + " · " + hdr
				}
				renderGroupHeader(hdr, len(exts.Plugins))
				const maxPlugins = 5
				visible := exts.Plugins
				if !a.TaskOverview.ShowAllSkills && len(visible) > maxPlugins {
					visible = visible[:maxPlugins]
				}
				for _, item := range visible {
					renderExtRow(item, icons.plugin, pal.IconMuted, item.Detail, false, nil)
				}
			})
		}

		// 3. Available AI skills & session slash commands (collapsible when large).
		if len(exts.Skills) > 0 {
			ui.Column().Key("ov-ext-grp-skills").Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
				renderGroupHeader(a.t("overview.aiSkills"), len(exts.Skills))
				const maxSkills = 4
				visible := exts.Skills
				if !a.TaskOverview.ShowAllSkills && len(visible) > maxSkills {
					visible = visible[:maxSkills]
				}
				for _, item := range visible {
					it := item
					var onClick func()
					if it.SkillPath != "" {
						p := it.SkillPath
						onClick = func() {
							a.CloseTaskOverview()
							a.openPluginPreviewPath(p)
						}
					} else if it.SlashCmd != "" {
						cmd := it.SlashCmd
						onClick = func() {
							a.CloseTaskOverview()
							if tab := a.activeTab(); tab != nil && !tab.isPluginTab() {
								next := cmd + " "
								tab.ComposerInput = next
								tab.ensureComposerSig().Set(next)
								a.markChat()
							}
						}
					}
					trail := ""
					if it.SlashCmd != "" {
						trail = it.SlashCmd
					} else if it.Detail != "" {
						trail = it.Detail
					}
					renderExtRow(it, icons.sparkles, pal.IconMuted, trail, onClick != nil, onClick)
				}
			})
		}

		// 4. Configured AI MCP servers for this provider/project.
		if len(exts.MCPServers) > 0 {
			ui.Column().Key("ov-ext-grp-mcp").Style(s.Width(s.Fill), s.Gap(1)).Children(func() {
				renderGroupHeader(a.t("overview.aiMCP"), len(exts.MCPServers))
				const maxMCP = 4
				visible := exts.MCPServers
				if !a.TaskOverview.ShowAllSkills && len(visible) > maxMCP {
					visible = visible[:maxMCP]
				}
				for _, item := range visible {
					renderExtRow(item, icons.server, pal.IconMuted, item.Detail, false, nil)
				}
			})
		}

		if len(exts.Plugins) > 5 || len(exts.Skills) > 4 || len(exts.MCPServers) > 4 {
			toggleLbl := fmt.Sprintf("%s (%d)", a.t("overview.showAll"), exts.TotalCount())
			if a.TaskOverview.ShowAllSkills {
				toggleLbl = a.t("overview.showLess")
			}
			renderOverviewShowAllLink(pal, "ov-skills-more", toggleLbl, func() {
				a.TaskOverview.ShowAllSkills = !a.TaskOverview.ShowAllSkills
				a.markOverlays()
			})
		}
	})
}

func (a *App) renderOverviewPlanSection(pal components.Palette, steps []PlanStep) {
	doneCount := 0
	var activeStep *PlanStep
	for i := range steps {
		switch steps[i].Status {
		case "done", "skipped":
			doneCount++
		case "in_progress":
			if activeStep == nil {
				activeStep = &steps[i]
			}
		}
	}
	ui.Column().Key("ov-sec-plan").Style(s.Width(s.Fill), s.Padding(2, 8, 6, 8), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(a.t("overview.plan")).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
			ui.Text(fmt.Sprintf("%d/%d", doneCount, len(steps))).Style(s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted.Alpha(0.75)), s.SingleLine(true))
		})
		if activeStep != nil {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Padding(2, 0)).Children(func() {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Link), s.NoShrink(true))
				ui.Text(activeStep.Title).Style(s.FontSize(12), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			})
		}
	})
}

func (a *App) renderOverviewSubagentsSection(pal components.Palette, items []overviewSubagentItem) {
	runningCount := 0
	for _, it := range items {
		if it.running {
			runningCount++
		}
	}
	expanded := a.TaskOverview.SubagentsOpen || runningCount > 0

	ui.Column().Key("ov-sec-subagents").Style(s.Width(s.Fill), s.Padding(2, 0, 4, 0), s.Gap(1)).Children(func() {
		hdr := ui.ButtonBase().Key("overview-sec-subagents").Label(a.t("overview.subagents")).Style(
			s.Width(s.Fill),
			s.Height(26),
			s.Padding(0, 8),
			s.Radius(6),
			s.Gap(6),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(pal.SurfaceHover)),
			components.HoverTransition,
		).OnClick(func() {
			a.TaskOverview.SubagentsOpen = !expanded
			a.markOverlays()
		})
		hdr.Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text(a.t("overview.subagents")).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
				ui.Text(fmt.Sprintf("%d", len(items))).Style(s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted.Alpha(0.75)), s.SingleLine(true))
			})
			if runningCount > 0 {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(components.RadiusPill), s.Background(pal.Success), s.NoShrink(true))
			}
		})

		if !expanded {
			return
		}
		if len(items) == 0 {
			ui.Text(a.t("overview.noSubagents")).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted.Alpha(0.75)), s.Padding(2, 8, 4, 8))
			return
		}
		limit := 3
		if a.TaskOverview.ShowAllSubagents || len(items) <= limit {
			limit = len(items)
		}
		for i := 0; i < limit; i++ {
			it := items[i]
			row := ui.ButtonBase().Key(it.key).Label(it.title).Style(
				s.Width(s.Fill),
				s.Height(28),
				s.Padding(0, 8),
				s.Radius(6),
				s.Gap(8),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).OnClick(it.onClick)
			row.Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
					if it.running {
						components.Spinner(11.5, pal.Success)
					} else {
						ui.Icon(icons.check).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.NoShrink(true))
					}
					ui.Text(it.title).Style(s.FontSize(12), s.TextColor(pal.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				})
				if it.meta != "" {
					ui.Text(it.meta).Style(s.FontSize(10.5), s.TextColor(pal.TextMuted), s.SingleLine(true), s.NoShrink(true))
				}
			})
		}
		if len(items) > 3 {
			toggleLbl := a.t("overview.showAll")
			if a.TaskOverview.ShowAllSubagents {
				toggleLbl = a.t("overview.showLess")
			}
			renderOverviewShowAllLink(pal, "ov-sub-more", toggleLbl, func() {
				a.TaskOverview.ShowAllSubagents = !a.TaskOverview.ShowAllSubagents
				a.markOverlays()
			})
		}
	})
}

func (a *App) renderOverviewTasksSection(pal components.Palette, running, history []overviewTaskItem, total int) {
	ui.Column().Key("ov-sec-tasks").Style(s.Width(s.Fill), s.Padding(4, 0, 4, 0), s.Gap(1)).Children(func() {
		ui.Row().Key("overview-sec-tasks").Style(s.Width(s.Fill), s.Padding(2, 8, 3, 8), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(a.t("overview.backgroundTasks")).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
			ui.Text(fmt.Sprintf("%d", total)).Style(s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted.Alpha(0.75)), s.SingleLine(true))
		})

		shown := running
		if a.TaskOverview.ShowAllTasks {
			shown = append(append([]overviewTaskItem(nil), running...), history...)
		} else if len(shown) == 0 && len(history) > 0 {
			// Show the latest 1 command when nothing is actively running so the section stays informative.
			shown = history[:1]
		}
		if len(shown) == 0 {
			ui.Text(a.t("overview.noTasks")).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted.Alpha(0.75)), s.Padding(2, 8, 4, 8))
			return
		}
		limit := 3
		if a.TaskOverview.ShowAllTasks {
			limit = min(len(shown), 12)
		} else if len(shown) < limit {
			limit = len(shown)
		}
		for i := 0; i < limit; i++ {
			it := shown[i]
			ui.Row().Key(it.key+"-wrap").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(2)).Children(func() {
				row := ui.ButtonBase().Key(it.key).Label(it.title).Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Height(28),
					s.Padding(0, 8),
					s.Radius(6),
					s.Gap(8),
					s.Align(s.Center),
					s.Justify(s.Start),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(pal.SurfaceHover)),
					components.HoverTransition,
				).OnClick(it.onClick)
				row.Children(func() {
					icCol := pal.IconMuted
					if it.running {
						icCol = pal.Text
					}
					ui.Icon(icons.terminal).Style(s.FontSize(13), s.TextColor(icCol), s.NoShrink(true))
					ui.Text(it.title).Style(
						s.FontSize(12),
						s.TextColor(pal.Text),
						s.SingleLine(true),
						s.Grow(1),
						s.MinWidth(0),
					)
				})
				if it.onStop != nil {
					stopBtn := ui.ButtonBase().Key(it.key+"-stop").Label(a.t("chat.stopTask")).Tooltip(a.t("chat.stopTask")).Style(
						s.Width(22),
						s.Height(22),
						s.Radius(5),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
						s.Hover(s.Background(pal.DangerBg)),
						components.HoverTransition,
					).OnClick(it.onStop)
					stopBtn.Children(func() {
						ui.Icon(icons.stopSquare).Style(s.FontSize(9), s.TextColor(pal.Danger))
					})
				}
			})
		}

		if total > limit || a.TaskOverview.ShowAllTasks {
			toggleLbl := a.t("overview.showAll")
			if a.TaskOverview.ShowAllTasks {
				toggleLbl = a.t("overview.showLess")
			}
			renderOverviewShowAllLink(pal, "ov-tasks-more", toggleLbl, func() {
				a.TaskOverview.ShowAllTasks = !a.TaskOverview.ShowAllTasks
				a.markOverlays()
			})
		}
	})
}

func (a *App) renderOverviewArtifactsSection(pal components.Palette, items []overviewArtifactItem) {
	ui.Column().Key("ov-sec-artifacts").Style(s.Width(s.Fill), s.Padding(4, 0, 2, 0), s.Gap(1)).Children(func() {
		ui.Row().Key("overview-sec-artifacts").Style(s.Width(s.Fill), s.Padding(2, 8, 3, 8), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(a.t("overview.artifacts")).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
			ui.Text(fmt.Sprintf("%d", len(items))).Style(s.FontSize(11), s.FontFeatures(components.TabularNums), s.TextColor(pal.TextMuted.Alpha(0.75)), s.SingleLine(true))
		})

		if len(items) == 0 {
			ui.Text(a.t("overview.noArtifacts")).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted.Alpha(0.75)), s.Padding(2, 8, 4, 8))
			return
		}

		limit := 4
		if a.TaskOverview.ShowAllArtifacts {
			limit = min(len(items), 16)
		} else if len(items) < limit {
			limit = len(items)
		}
		for i := 0; i < limit; i++ {
			it := items[i]
			row := ui.ButtonBase().Key(it.key).Label(it.title).Style(
				s.Width(s.Fill),
				s.Height(28),
				s.Padding(0, 8),
				s.Radius(6),
				s.Gap(8),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).OnClick(it.onClick)
			row.Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Icon(it.icon).Style(s.FontSize(13.5), s.TextColor(pal.IconMuted), s.NoShrink(true))
					ui.Text(it.title).Style(
						s.FontSize(12),
						s.TextColor(pal.Text),
						s.SingleLine(true),
						s.Grow(1),
						s.MinWidth(0),
					)
				})
				if it.sub != "" {
					ui.Text(it.sub).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(10.5), s.TextColor(pal.TextMuted), s.SingleLine(true), s.NoShrink(true))
				}
			})
		}

		if len(items) > 4 {
			toggleLbl := a.t("overview.showAll")
			if a.TaskOverview.ShowAllArtifacts {
				toggleLbl = a.t("overview.showLess")
			}
			renderOverviewShowAllLink(pal, "ov-art-more", toggleLbl, func() {
				a.TaskOverview.ShowAllArtifacts = !a.TaskOverview.ShowAllArtifacts
				a.markOverlays()
			})
		}
	})
}

func renderOverviewShowAllLink(pal components.Palette, key, label string, onClick func()) {
	btn := ui.ButtonBase().Key(key).Label(label).Style(
		s.Width(s.Fill),
		s.Height(24),
		s.Padding(0, 8),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Start),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(pal.SurfaceHover)),
		components.HoverTransition,
	).OnClick(onClick)
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
	})
}

func (a *App) activityHeaders(p *core.ProcessSample, collectIDs bool) []string {
	var ids []string
	for _, th := range a.Threads {
		if th == nil || th.IsDemo {
			continue
		}
		if collectIDs {
			ids = append(ids, th.ID)
		}
		p.Count(th.Status == StatusRunning, th.Status == StatusWaiting, len(th.Queue))
	}
	return ids
}

func (d *desktopRemoteAdapter) SessionActivity(ctx context.Context) ([]string, core.ProcessSample, error) {
	p := core.SampleProcess()
	var ids []string
	if err := d.app.runOnUISync(ctx, false, func() { ids = d.app.activityHeaders(&p, true) }); err != nil {
		return nil, core.ProcessSample{}, err
	}
	return ids, p, nil
}

func (a *App) renderProcessSample(pal components.Palette) {
	metrics, counts := ui.NewSignal(""), ui.NewSignal("")
	prev := a.TaskOverview.lastSample
	var tick, cancel func()
	ctx := ui.Current()
	tick = func() {
		p := core.SampleProcess()
		a.activityHeaders(&p, false)
		cpu := "…"
		if p.CPU < 0 {
			cpu = "–"
		} else if prev.Elapsed > 0 && p.Elapsed > prev.Elapsed {
			cpu = fmt.Sprintf("%.1f%%", 100*float64(p.CPU-prev.CPU)/float64(p.Elapsed-prev.Elapsed))
		}
		prev = p
		a.TaskOverview.lastSample = p
		metrics.Set(fmt.Sprintf("CPU %s    %s %.1f MiB", cpu, a.t("overview.heap"), float64(p.Heap)/(1<<20)))
		counts.Set(fmt.Sprintf("%s %d    %s %d    %s %d", a.t("status.running"), p.Running, a.t("status.waiting"), p.Waiting, a.t("workflow.queued"), p.Queued))
		cancel = ctx.After(2*time.Second, tick)
	}
	tick()
	ui.OnCleanup(func() { cancel() })
	ui.Column().Key("overview-diagnostics").Style(s.Padding(6, 10), s.Gap(4), s.Width(s.Fill)).Children(func() {
		ui.Text(a.t("overview.diagnostics")).Style(s.FontSize(12), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text))
		for _, line := range []*ui.Signal[string]{metrics, counts} {
			ui.Text(line).Style(s.FontSize(11.5), s.TextColor(pal.TextSecondary), s.FontFeatures(components.TabularNums))
		}
	})
}

package mycodeui

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/htmlpreview"
	"mycode/internal/ui/chat"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func isCommandTool(item *ToolCallItem) bool {
	if item == nil {
		return false
	}
	if item.Action == agent.ToolActionCommand || item.Kind == "command" || item.ExitCode != nil || strings.TrimSpace(item.command) != "" {
		return true
	}
	return resolveToolSemantic(item).Action == agent.ToolActionCommand
}

func countRealTools(g *ToolCallGroup) int {
	if g == nil {
		return 0
	}
	n := 0
	for _, it := range g.Items {
		if it.Kind != "reasoning" && it.Kind != "status" {
			n++
		}
	}
	return n
}

// A GitHub call and local commands share a header, but unrelated tools must
// not be attributed to GitHub. Ignore non-tool entries when choosing the icon.
func toolGroupIcon(items []*ToolCallItem) *ui.SVG {
	icon := icons.workTools
	hasVisual := false
	hasNonCmdNonVisual := false
	hasGitHub := false
	hasCmd := false
	for _, it := range items {
		if it.Kind == "reasoning" || it.Kind == "status" {
			continue
		}
		if isCommandTool(it) {
			hasCmd = true
			if it.commandClassMask()&(1<<uint(cmdCatVisual)) != 0 {
				hasVisual = true
			}
			if icon != icons.github {
				icon = icons.workTerminal
			}
			continue
		}
		if isVisualizationTool(it) {
			hasVisual = true
			continue
		}
		sem := resolveToolSemantic(it)
		if sem.Action == agent.ToolActionMCP {
			if op, _ := agent.GitHubTool(sem.Target); op != "" {
				hasGitHub = true
				icon = icons.github
				continue
			}
		}
		hasNonCmdNonVisual = true
		icon = icons.workTools
	}
	if hasVisual && !hasGitHub && !hasNonCmdNonVisual {
		return icons.workVisual
	}
	if hasGitHub && !hasNonCmdNonVisual && !hasVisual {
		return icons.github
	}
	if hasCmd && !hasNonCmdNonVisual && !hasGitHub && !hasVisual {
		return icons.workTerminal
	}
	return icons.workTools
}

func activityChevron(pal components.Palette, open *ui.Memo[bool]) {
	ui.Box().Style(
		style.NoShrink(true),
		style.Opacity(func() float32 {
			if open.Get() {
				return 1
			}
			return 0
		}),
		style.GroupHover(style.Opacity(1)),
		style.GroupFocusWithin(style.Opacity(1)),
		components.HoverTransition,
	).Children(func() {
		components.AnimatedChevron(icons.chevronR, open, 11, pal.TextMuted)
	})
}

func (a *App) localizedToolGroupLabel(g *ToolCallGroup) string {
	n := countRealTools(g)
	for _, item := range g.Items {
		if item.Kind == "status" && item.Running && hookName(item) == "" {
			return item.Label
		}
	}
	if n == 0 {
		if len(g.Items) > 0 && g.Items[0].PublicSummary {
			return a.t("chat.reasoning")
		}
		return a.t("chat.workActivity")
	}
	var running, failed, interrupted int
	var otherCount, readCount, searchCount, editCount, cmdCount, visualCount int
	var workers, webCount, githubCount int
	var githubLabel string
	var singleCmd *ToolCallItem
	var cmdMask uint32
	for _, it := range g.Items {
		if it.Kind == "reasoning" || it.Kind == "status" {
			continue
		}
		switch {
		case it.Running:
			running++
		case it.Meta == "stopped":
			interrupted++
		case it.Failed || (it.ExitCode != nil && *it.ExitCode != 0):
			failed++
		}
		sem := resolveToolSemantic(it)
		switch {
		case it.Kind == "subagent" || sem.Action == agent.ToolActionSubagent:
			workers++
		case sem.Action == agent.ToolActionCommand || isCommandTool(it):
			cmdCount++
			singleCmd = it
			cmdMask |= it.commandClassMask()
		case isVisualizationTool(it):
			visualCount++
			cmdMask |= 1 << uint(cmdCatVisual)
		case sem.Action == agent.ToolActionEdit || sem.Action == agent.ToolActionWrite || sem.Action == agent.ToolActionDelete || it.Kind == "edit":
			editCount++
		case sem.Action == agent.ToolActionRead:
			readCount++
		case sem.Action == agent.ToolActionWebSearch:
			webCount++
		case sem.Action == agent.ToolActionSearch || sem.Action == agent.ToolActionFind:
			searchCount++
		case sem.Action == agent.ToolActionMCP:
			if op, _ := agent.GitHubTool(sem.Target); op != "" {
				githubCount++
				githubLabel = a.githubActivityLabel(op, it)
			} else {
				otherCount++
			}
		default:
			otherCount++
		}
	}
	// Single-command group: show "命令已在 {duration} 内运行完成" / status directly.
	if n == 1 && cmdCount == 1 && singleCmd != nil {
		return capitalizeLeadingASCII(a.singleCommandGroupLabel(singleCmd))
	}
	// Pure commands or visualization + commands: classify deterministically with zero LLM cost.
	pureCommandsOrVisual := workers == 0 && githubCount == 0 && otherCount == 0 && readCount == 0 && searchCount == 0 && webCount == 0 && editCount == 0
	var parts []string
	if pureCommandsOrVisual && running == 0 {
		if cmdCount == 0 && visualCount > 0 {
			parts = append(parts, a.t(cmdCategoryPhraseKey(cmdCatVisual)))
		} else if cmdCount > 0 {
			cats := pickCommandCategories(cmdMask)
			parts = append(parts, a.formatClassifiedCommands(cmdCount, cats))
		}
	} else {
		if workers > 0 {
			parts = append(parts, a.tf("chat.workerCount", map[string]any{"count": workers}))
		}
		if githubCount == 1 {
			parts = append(parts, githubLabel)
		} else if githubCount > 1 {
			parts = append(parts, a.tf("tool.github.calls", map[string]any{"count": githubCount}))
		}
		if visualCount > 0 {
			parts = append(parts, a.t(cmdCategoryPhraseKey(cmdCatVisual)))
		}
		if otherCount == 1 {
			parts = append(parts, a.t("chat.summaryUsedToolOne"))
		} else if otherCount > 1 {
			parts = append(parts, a.tf("chat.summaryUsedTools", map[string]any{"count": otherCount}))
		}
		if readCount == 1 {
			parts = append(parts, a.t("chat.summaryReadFileOne"))
		} else if readCount > 1 {
			parts = append(parts, a.tf("chat.summaryReadFiles", map[string]any{"count": readCount}))
		}
		if searchCount == 1 {
			parts = append(parts, a.t("chat.summarySearchedOne"))
		} else if searchCount > 1 {
			parts = append(parts, a.tf("chat.summarySearched", map[string]any{"count": searchCount}))
		}
		if webCount > 0 {
			parts = append(parts, a.tf("chat.stage.webCount", map[string]any{"count": webCount}))
		}
		if editCount == 1 {
			parts = append(parts, a.t("chat.summaryEditedFileOne"))
		} else if editCount > 1 {
			parts = append(parts, a.tf("chat.summaryEditedFiles", map[string]any{"count": editCount}))
		}
		if cmdCount == 1 {
			parts = append(parts, a.t("chat.summaryRanCmdOne"))
		} else if cmdCount > 1 {
			parts = append(parts, a.tf("chat.summaryRanCmds", map[string]any{"count": cmdCount}))
		}
	}
	if running > 0 {
		if running == 1 && n == 1 && githubCount == 1 {
			parts = []string{githubLabel}
		} else if running == 1 {
			parts = []string{a.t("chat.usingToolOne")}
		} else {
			parts = []string{a.tf("chat.usingTools", map[string]any{"count": running})}
		}
	}
	if failed > 0 {
		parts = append(parts, a.tf("chat.failedCount", map[string]any{"count": failed}))
	}
	if interrupted > 0 {
		parts = append(parts, a.tf("chat.interruptedCount", map[string]any{"count": interrupted}))
	}
	if len(parts) > 0 {
		if githubCount > 0 && githubCount+cmdCount == n {
			return capitalizeLeadingASCII(strings.Join(parts, " · "))
		}
		return capitalizeLeadingASCII(strings.Join(parts, a.t("chat.summarySep")))
	}
	if n == 1 {
		return a.t("chat.usedToolOne")
	}
	return a.tf("chat.usedTools", map[string]any{"count": n})
}

func (a *App) localizedToolMeta(meta string) string {
	switch meta {
	case "running":
		return a.t("chat.toolRunning")
	case "done":
		return a.t("chat.toolDone")
	case "stopped":
		return a.t("chat.toolStopped")
	case "denied":
		return a.t("chat.denyStatus")
	default:
		return meta
	}
}

func (a *App) activeWorkPreview(g *ToolCallGroup) string {
	if g == nil || len(g.Items) == 0 {
		return ""
	}
	// Prefer the most recently started still-running tool/command; otherwise fall
	// back to the latest completed tool/command while the turn is still working.
	var latest string
	for i := len(g.Items) - 1; i >= 0; i-- {
		it := g.Items[i]
		if it.Kind == "reasoning" {
			continue
		}
		lbl := strings.TrimSpace(a.resolveToolDisplay(it).AccessibleLabel)
		if lbl == "" {
			continue
		}
		if it.Running {
			return lbl
		}
		if latest == "" {
			latest = lbl
		}
	}
	return latest
}

func (a *App) workDurationFor(m *Message) string {
	if strings.TrimSpace(m.WorkDuration) != "" {
		return strings.TrimSpace(m.WorkDuration)
	}
	if !m.startedAt.IsZero() && !m.finishedAt.IsZero() && m.finishedAt.After(m.startedAt) {
		return formatElapsedDuration(m.finishedAt.Sub(m.startedAt))
	}
	if m.Reasoning != nil && strings.TrimSpace(m.Reasoning.Duration) != "" {
		return strings.TrimSpace(m.Reasoning.Duration)
	}
	return "1s"
}

func (a *App) workCompletedLabel(m *Message) string {
	dur := chat.FormatCompletedWorkDuration(a.currentLocaleTag(), a.workDurationFor(m))
	return a.tf("chat.workedFor", map[string]any{"duration": dur})
}

func (a *App) workStartTimeFor(t *Thread, m *Message, fallback time.Time) time.Time {
	if m != nil && !m.startedAt.IsZero() {
		return m.startedAt
	}
	if t != nil && !t.StartedAt.IsZero() {
		return t.StartedAt
	}
	return fallback
}

func (a *App) workThinkingLabel(start, now time.Time) string {
	var elapsed time.Duration
	if !start.IsZero() && now.After(start) {
		elapsed = now.Sub(start)
	}
	dur := chat.FormatCompletedWorkDuration(a.currentLocaleTag(), formatElapsedDuration(elapsed))
	return a.tf("chat.thinkingLive", map[string]any{"duration": dur})
}

// A brief pause between tokens or consecutive tools shouldn't shift the
// transcript. The delay belongs to the visible row, never to persisted history.
const thinkingPause = 800 * time.Millisecond

func (a *App) renderThinkingTail(pal components.Palette, t *Thread, m *Message, revealed ui.Reader[bool]) {
	done, text := m.ensureDoneSig(), m.ensureTextSig()
	ui.Show(func() bool {
		if done.Get() {
			return false
		}
		a.trackChat(&m.activityRev)
		trackRev(&t.turnRev)
		if m.activityComplete || t.watchStatus() != StatusRunning || len(t.Messages) == 0 || t.Messages[len(t.Messages)-1] != m ||
			m.pendingApproval() != nil || m.hasPendingQuestionRPC() || (t.background != nil && t.background.reconnecting.Load()) {
			return false
		}
		if m.Tools != nil {
			for _, item := range m.Tools.Items {
				if item.Running && (!a.HideHookOutput || hookName(item) == "") {
					return false
				}
			}
		}
		// Until the first activity the live header is already at the tail.
		return (m.Tools != nil && len(m.Tools.Items) > 0) || len(m.PlanSteps) > 0 || strings.TrimSpace(text.Get()) != ""
	}, func() {
		ctx := ui.Current()
		idle := ui.NewSignal(false)
		ui.Watch(text.Get, func(_, _ string) {
			idle.Set(false)
			ui.OnCleanup(ctx.After(thinkingPause, func() { idle.Set(true) }))
		})
		ui.Show(func() bool { return idle.Get() && revealed.Get() }, func() {
			ui.Row().Key("thinking-tail-"+m.ID).Role(ui.RoleStatus).Style(
				style.Width(style.Fill), style.Padding(3, 0, 3, 0), style.Align(style.Center),
			).Children(func() {
				components.TextShimmer(pal, a.t("chat.thinkingTail"), false, 13, int(components.WeightMedium))
			})
		})
	})
}

// Keep the clicked header under the pointer when details expand. Only a user
// disclosure should interrupt following, even if several updates share a frame.
func (a *App) markChatDisclosure(pane *ChatPane) {
	if pane.chatList != nil {
		pane.chatList.HoldPlace()
	}
	a.markChat()
}

// renderWorkLog renders the Orca-style collapsible turn work-log:
// Level 0: "Completed in Xs ⌄" / live "Thinking Xs" + full-width subtle hairline.
// Level 1: "🔧 Used X tools, edited Y files, ran Z commands ⌄"
// Level 2: Single vertical left guide rail containing interleaved "🧠 Reasoning"
// prose (inline Markdown) and tool/command items (scrollable monospace cards).
func (a *App) renderWorkLog(pal components.Palette, pane *ChatPane, t *Thread, m *Message) {
	liveFallbackStart := a.sidebarNow()
	items := func() []*ToolCallItem {
		if m.Tools == nil {
			return nil
		}
		return a.visibleToolItems(m.Tools.Items)
	}
	hasTools := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return slices.ContainsFunc(items(), func(item *ToolCallItem) bool { return item.Kind != "reasoning" })
	})
	hasInterleavedReasoning := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return slices.ContainsFunc(items(), func(item *ToolCallItem) bool { return item.Kind == "reasoning" })
	})
	legacyReasoning := func() *ReasoningBlock {
		if hasInterleavedReasoning.Get() {
			return nil
		}
		return m.Reasoning
	}
	expanded := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		mode := a.effectiveThinkingDisplayMode()
		if mode == config.ThinkingDisplayMinimal {
			return m.WorkOpen
		}
		return (m.ThinkingLive && !m.WorkLiveCollapsed) || (!m.ThinkingLive && m.WorkOpen)
	})
	canToggle := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return len(items()) > 0 || (m.Reasoning != nil && len(m.Reasoning.Steps) > 0)
	})

	ui.Column().Key("work-"+m.ID).Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
		ui.Dynamic(func() {
			_ = a.sig.chatRev.Get()
			_ = m.ensureDoneSig().Get()
			_ = a.sig.locale.Get()
			var toggle func()
			if canToggle.Get() {
				toggle = func() {
					if m.ThinkingLive && a.effectiveThinkingDisplayMode() != config.ThinkingDisplayMinimal {
						m.WorkLiveCollapsed = !m.WorkLiveCollapsed
					} else {
						m.WorkOpen = !m.WorkOpen
						if m.WorkOpen {
							switch {
							case hasTools.Peek():
								m.Tools.Open = true
							case hasInterleavedReasoning.Peek():
								for _, item := range items() {
									if item.Kind == "reasoning" {
										item.Open = true
									}
								}
							case m.Reasoning != nil:
								m.Reasoning.Open = true
							}
						}
					}
					a.markChatDisclosure(pane)
				}
			}
			a.renderWorkStatus(pal, pane, t, m, liveFallbackStart, expanded.Get(), toggle)
		})

		ui.Show(expanded, func() {
			ui.Show(hasTools, func() {
				a.renderToolGroup(pal, pane, t, m, m.Tools.ID, func() ToolCallGroup {
					g := *m.Tools
					g.Items = a.visibleToolItems(g.Items)
					return g
				}, func(expanded bool) {
					m.Tools.Open = expanded
					if visible := items(); len(visible) > 0 {
						visible[0].groupOpen = &expanded
					}
				}, legacyReasoning, func() bool { return m.ThinkingLive })
			}, func() {
				ui.Show(func() bool {
					a.trackChat(&m.activityRev)
					return hasInterleavedReasoning.Get() || (m.Reasoning != nil && len(m.Reasoning.Steps) > 0)
				}, func() {
					ui.Column().
						Style(style.Width(style.Fill), style.Margin(0, 0, 2, 6), style.Padding(1, 0, 1, 12), style.BorderColor(pal.BorderSubtle), style.Gap(4), style.BorderWidth(0, 0, 0, 1)).
						Children(func() {
							a.renderLegacyReasoning(pal, pane, t, m, legacyReasoning)
							a.renderToolRail(pal, pane, t, m, items)
						})
				})
			})
		})
	})
}

func (a *App) renderWorkStatus(pal components.Palette, pane *ChatPane, t *Thread, m *Message, fallbackStart time.Time, expanded bool, toggle func()) {
	ui.Row().Style(
		style.Width(style.Fill), style.Padding(0, 0, 6, 0),
		style.BorderColor(pal.BorderSubtle), style.Align(style.Center), style.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		trackRev(&t.turnRev)
		replyWaitingTasks := m.activityComplete && m.ThinkingLive && len(t.tasks) > 0
		var staticLabel string
		var liveLabel *ui.Signal[string]
		switch {
		case !m.ThinkingLive:
			staticLabel = a.workCompletedLabel(m)
		case replyWaitingTasks:
			staticLabel = a.t("chat.replyComplete")
		default:
			start := a.workStartTimeFor(t, m, fallbackStart)
			liveLabel = ui.NewSignal(a.workThinkingLabel(start, a.sidebarNow()))
			if a.uiCtx != nil {
				var cancel func()
				stopped := false
				var tick func()
				tick = func() {
					if stopped || !m.ThinkingLive {
						return
					}
					now := a.sidebarNow()
					liveLabel.Set(a.workThinkingLabel(start, now))
					nextDelay := time.Second
					if !start.IsZero() && now.After(start) {
						rem := now.Sub(start) % time.Second
						if rem > 0 {
							nextDelay = time.Second - rem
							if nextDelay < 50*time.Millisecond {
								nextDelay = time.Second
							}
						}
					}
					cancel = a.uiCtx.After(nextDelay, tick)
				}
				initialDelay := time.Second
				if now := a.sidebarNow(); !start.IsZero() && now.After(start) {
					if rem := now.Sub(start) % time.Second; rem > 0 {
						initialDelay = time.Second - rem
						if initialDelay < 50*time.Millisecond {
							initialDelay = time.Second
						}
					}
				}
				cancel = a.uiCtx.After(initialDelay, tick)
				ui.OnCleanup(func() {
					stopped = true
					if cancel != nil {
						cancel()
					}
				})
			}
		}

		content := func() {
			if m.ThinkingLive {
				if liveLabel != nil {
					components.TextShimmer(pal, liveLabel, false, 13, int(components.WeightMedium))
				} else {
					components.TextShimmer(pal, staticLabel, false, 13, 400)
				}
			} else {
				ui.Text(staticLabel).Style(style.FontSize(13), style.TextColor(pal.TextMuted), style.SingleLine(true), style.MinWidth(0))
			}
			if toggle != nil {
				ui.Box().Key("work-hdr-chevron-"+m.ID).Style(
					style.Align(style.Center),
					style.Justify(style.Center),
					style.NoShrink(true),
					style.Opacity(0),
					style.GroupHover(style.Opacity(1)),
					style.GroupFocusWithin(style.Opacity(1)),
					style.Hover(style.Opacity(1)),
					components.HoverTransition,
				).Children(func() {
					components.AnimatedChevron(icons.chevronR, expanded, 11.5, pal.TextMuted)
				})
			}
		}
		if toggle == nil {
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Padding(3, 6, 3, 2)).Children(content)
		} else {
			button := ui.ButtonBase().Group().Key("work-hdr-"+m.ID).Style(
				style.Grow(1), style.MinWidth(0), style.Justify(style.Start), style.Padding(3, 6, 3, 2),
				style.Radius(6), style.Gap(6), style.Align(style.Center), style.Cursor(style.CursorPointer),
				style.Hover(style.Background(pal.SurfaceHover)), components.HoverTransition,
			)
			if liveLabel != nil {
				button.Label(liveLabel)
			} else {
				button.Label(staticLabel)
			}
			button.Children(content)
			button.OnClick(toggle)
		}
		if !m.ThinkingLive {
			ui.Dynamic(func() {
				trackRev(&t.turnRev)
				a.renderCIResults(pal, pane, t, m)
			})
		}
	})
}

func (a *App) renderToolGroup(pal components.Palette, pane *ChatPane, t *Thread, m *Message, id string, group func() ToolCallGroup, setOpen func(bool), legacyReasoning func() *ReasoningBlock, livePreview func() bool) {
	groupLabel := ui.NewMemo(func() string {
		a.trackChat(&m.activityRev)
		_ = a.sig.locale.Get()
		g := group()
		g.Items = m.topLevelTools(g.Items)
		return a.localizedToolGroupLabel(&g)
	})
	preview := ui.NewMemo(func() string {
		a.trackChat(&m.activityRev)
		_ = a.sig.locale.Get()
		if !livePreview() {
			return ""
		}
		defer a.bindRenderThread(t)()
		g := group()
		g.Items = m.topLevelTools(g.Items)
		// A named integration already describes the live action. Only shimmer
		// the extra context (such as its query) when that title is repeated.
		return strings.TrimSpace(strings.TrimPrefix(a.activeWorkPreview(&g), groupLabel.Get()))
	})
	groupIcon := ui.NewMemo(func() *ui.SVG {
		a.trackChat(&m.activityRev)
		return toolGroupIcon(m.topLevelTools(group().Items))
	})
	directCmd := ui.NewMemo(func() *ToolCallItem {
		a.trackChat(&m.activityRev)
		hasLegacy := legacyReasoning != nil && legacyReasoning() != nil
		cmd := singleDirectCommand(m.topLevelTools(group().Items), hasLegacy)
		if cmd != nil && len(m.workerTools(cmd)) > 0 {
			return nil
		}
		return cmd
	})
	open := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		g := group()
		// The latest group opens automatically while streaming. Keep a completed
		// batch compact until the user asks to see it, even between commands.
		if !g.Open || !m.ThinkingLive || m.activityComplete || len(g.Items) < 2 || g.Items[0].groupOpen != nil {
			return g.Open
		}
		return a.effectiveThinkingDisplayMode() != config.ThinkingDisplayConcise || !singleToolCluster(m.topLevelTools(g.Items))
	})
	ui.Column().Key(id).Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
		hdr := ui.ButtonBase().Group().Key("group-hdr-"+id).
			Style(
				style.Width(style.Fill),
				style.Justify(style.Start),
				style.Padding(4, 8, 4, 2),
				style.Radius(7),
				style.Gap(8),
				style.Align(style.Center),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).
			Label(groupLabel).Expanded(open)
		hdr.Children(func() {
			ui.Row().Style(style.Gap(7), style.Align(style.Center), style.MinWidth(0)).Children(func() {
				ui.Icon(groupIcon).Style(style.FontSize(14.5), style.TextColor(pal.TextMuted), style.NoShrink(true))
				ui.Text(groupLabel).Style(style.FontSize(13), style.TextColor(pal.TextMuted), style.SingleLine(true), style.MinWidth(0))
				components.AnimatedChevron(icons.chevronR, open, 11.5, pal.TextMuted)
			})
			ui.Show(func() bool { return preview.Get() != "" }, func() {
				components.TextShimmer(pal, preview, true, 12.5, 400).Style(style.Grow(1), style.MinWidth(0))
			})
		})
		hdr.OnClick(func() {
			setOpen(!open.Peek())
			a.markChatDisclosure(pane)
		})

		// Mount the animated disclosure body only on open/close changes so streaming
		// output updates inside it without replaying the entrance transition.
		ui.Show(open, func() {
			ui.Show(func() bool { return directCmd.Get() != nil }, func() {
				ui.DynamicOn(directCmd.Get, func(cmd *ToolCallItem) {
					if cmd != nil {
						a.renderDirectCommandCard(pal, pane, t, m, cmd)
					}
				})
			}, func() {
				ui.Column().Key("rail-"+id).
					Style(
						style.Width(style.Fill), style.Margin(2, 0, 2, 6), style.Padding(1, 0, 1, 12),
						style.BorderColor(pal.BorderSubtle), style.Gap(2), style.BorderWidth(0, 0, 0, 1),
						components.DisclosureTransition,
					).
					Children(func() {
						if legacyReasoning != nil {
							a.renderLegacyReasoning(pal, pane, t, m, legacyReasoning)
						}
						a.renderToolRail(pal, pane, t, m, func() []*ToolCallItem { return group().Items })
					})
			})
		})
	})
}

func (a *App) renderToolApprovalBadge(pal components.Palette, approval string) {
	switch approval {
	case "approved":
		ui.Text(a.t("chat.approvedBadge")).
			Style(style.FontSize(11), style.TextColor(pal.Success), style.SingleLine(true))
	case "denied":
		ui.Text(a.t("chat.deniedBadge")).
			Style(style.FontSize(11), style.TextColor(pal.Danger), style.SingleLine(true))
	}
}

// renderDirectCommandCard renders a single-command group's expanded Shell box
// directly beneath the header (Shell header, $ command, scrollable output, and
// trailing status badge) with no redundant intermediate nesting layer.
func (a *App) renderDirectCommandCard(pal components.Palette, pane *ChatPane, t *Thread, m *Message, item *ToolCallItem) {
	showFull := ui.NewSignal(false)
	display := ui.NewMemo(func() resolvedToolDisplay {
		a.trackChat(&m.activityRev)
		_ = a.sig.locale.Get()
		defer a.bindRenderThread(t)()
		return a.resolveToolDisplay(item)
	})
	cmdLine := ui.NewMemo(func() string {
		a.trackChat(&m.activityRev)
		rawCmd := strings.TrimSpace(agent.UnwrapShellCommand(item.command))
		if rawCmd == "" {
			rawCmd = strings.TrimSpace(item.Target)
		}
		if rawCmd == "" {
			// Older events can carry the command only in the tool label.
			// Use the same semantic fallback as the multi-command rail.
			return display.Get().DetailHeader
		}
		return "$ " + rawCmd
	})
	detail := ui.NewMemo(func() string {
		a.trackChat(&m.activityRev)
		if showFull.Get() && item.fullOutput != "" {
			return item.fullOutput
		}
		out := strings.TrimSpace(display.Get().ExpandedDetail)
		rawCmd := strings.TrimSpace(item.command)
		if out != "" && rawCmd != "" && out == rawCmd {
			return ""
		}
		return out
	})
	sduiEntry := ui.NewMemo(func() *toolRenderEntry {
		_ = a.sig.chatRev.Get()
		det := detail.Get()
		if det == "" {
			return nil
		}
		entry := a.ensureToolRenderEntry(pane, t, item, det)
		if entry == nil || !entry.ready.Get() || !entry.handled || entry.vs == nil || entry.vs.Root.Get() == nil {
			return nil
		}
		return entry
	})
	sduiActive := ui.NewMemo(func() bool {
		entry := sduiEntry.Get()
		return entry != nil && !entry.rawMode.Get()
	})

	ui.Box().Key("direct-cmd-"+item.ID).Style(style.Padding(2, 0, 4, 0), style.Width(style.Fill), components.DisclosureTransition).Children(func() {
		ui.Column().
			Style(style.Width(style.Fill), style.Radius(10), style.Background(pal.Stage), style.BorderWidth(1), style.BorderColor(pal.BorderSubtle), style.Overflow(style.Clip)).
			Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Padding(8, 12, 4, 12), style.Justify(style.SpaceBetween), style.Align(style.Center)).Children(func() {
					ui.Text(func() string {
						_ = a.sig.locale.Get()
						return a.t("chat.cmdShellHeader")
					}).Style(style.FontSize(11.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted))
					ui.Dynamic(func() {
						a.trackChat(&m.activityRev)
						if item.fullOutput == "" {
							return
						}
						label := a.t("chat.fullOutput")
						if showFull.Get() {
							label = a.t("chat.previewOutput")
						}
						components.GhostButton(pal, label, nil, pal.TextSecondary, false).Key("direct-output-" + pane.ID + "-" + item.ID).
							OnClick(func() { showFull.Set(!showFull.Peek()) })
					})
				})
				ui.Show(func() bool { return sduiEntry.Get() != nil }, func() {
					ui.Dynamic(func() {
						_ = a.sig.locale.Get()
						a.renderPluginToolOutputHeader(pal, pane, item, sduiEntry.Get())
					})
				})
				ui.Show(sduiActive, func() {
					ui.ScrollView().Key("direct-cmd-sdui-"+item.ID).
						Style(style.MaxHeight(360), style.Width(style.Fill), style.Padding(6, 12)).
						Children(func() {
							ui.Dynamic(func() {
								_ = a.sig.chatRev.Get()
								_ = a.sig.locale.Get()
								a.renderPluginToolOutputBody(pal, pane, item, sduiEntry.Get())
							})
						})
				}, func() {
					ui.ScrollView().Key("direct-cmd-out-"+item.ID).
						Style(style.MaxHeight(240), style.Width(style.Fill), style.Padding(4, 12, 6, 12)).
						Children(func() {
							ui.Show(func() bool { return cmdLine.Get() != "" }, func() {
								ui.Text(cmdLine).
									Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11.5), style.LineHeight(1.5), style.TextColor(pal.Text), style.Margin(0, 0, 6, 0)).
									Selectable()
							})
							ui.Show(func() bool { return detail.Get() != "" }, func() {
								ui.Text(detail).
									Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.LineHeight(1.45), style.TextColor(pal.TextSecondary)).
									Selectable()
							})
							ui.Show(func() bool {
								a.trackChat(&m.activityRev)
								return len(item.Images) > 0
							}, func() {
								ui.Dynamic(func() {
									a.trackChat(&m.activityRev)
									a.renderToolImages(pal, item.Images)
								})
							})
						})
				})
				ui.Row().Style(style.Width(style.Fill), style.Padding(2, 12, 8, 12), style.Justify(style.End), style.Align(style.Center), style.Gap(5)).Children(func() {
					ui.Dynamic(func() {
						a.trackChat(&m.activityRev)
						_ = a.sig.locale.Get()
						a.renderToolApprovalBadge(pal, item.Approval)
						if item.Approval == "denied" {
							return
						}
						switch {
						case item.Running:
							components.Spinner(10, pal.TextMuted)
							ui.Text(a.t("chat.toolRunning")).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
						case item.Meta == "denied":
							ui.Text(a.t("chat.denyStatus")).Style(style.FontSize(11), style.TextColor(pal.Danger))
						case item.Meta == "stopped":
							ui.Text(a.t("chat.toolStopped")).Style(style.FontSize(11), style.TextColor(pal.Warning))
						case item.ExitCode != nil && *item.ExitCode != 0:
							ui.Text("✕ "+a.tf("chat.exitCode", map[string]any{"code": *item.ExitCode})).
								Style(style.FontSize(11), style.TextColor(pal.Danger))
						case item.Failed:
							ui.Text("✕ "+a.t("chat.toolFailed")).
								Style(style.FontSize(11), style.TextColor(pal.Danger))
						default:
							ui.Text("✓ "+a.t("chat.cmdSucceeded")).
								Style(style.FontSize(11), style.TextColor(pal.TextMuted))
						}
					})
				})
			})
	})
}

func hookName(item *ToolCallItem) string {
	if item.Kind != "status" {
		return ""
	}
	if item.HookName != "" {
		return item.HookName
	}
	// Older Codex records carry the hook name only in their display label.
	if strings.HasPrefix(item.ID, agent.CodexHookToolIDPrefix) {
		name, _, _ := strings.Cut(item.Label, " · ")
		return name
	}
	return ""
}

// visibleToolItems drops hook run rows from a render-time view of items when
// the user hides hook output. The rows stay in the model so toggling the
// setting back restores them without reloading the thread.
func (a *App) visibleToolItems(items []*ToolCallItem) []*ToolCallItem {
	if !a.HideHookOutput {
		return items
	}
	return slices.DeleteFunc(slices.Clone(items), func(item *ToolCallItem) bool {
		return hookName(item) != ""
	})
}

var (
	reReasoningMdLink  = regexp.MustCompile(`\[([^\]\n]+)\]\([^)\n]+\)`)
	reReasoningOrdered = regexp.MustCompile(`^\d+[.)]\s+`)
)

// extractReasoningPreview produces a crisp single-line summary snippet from a
// reasoning Markdown block so collapsed reasoning rows are immediately scannable.
func extractReasoningPreview(raw string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 44
	}
	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "```") || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "===") {
			continue
		}
		line = strings.TrimLeft(line, "#>*+- \t")
		line = reReasoningOrdered.ReplaceAllString(line, "")
		line = reReasoningMdLink.ReplaceAllString(line, "$1")
		line = strings.ReplaceAll(line, "**", "")
		line = strings.ReplaceAll(line, "__", "")
		line = strings.ReplaceAll(line, "`", "")
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			continue
		}
		if utf8.RuneCountInString(line) <= maxRunes {
			return line
		}
		runes := []rune(line)
		return strings.TrimSpace(string(runes[:maxRunes])) + "…"
	}
	return ""
}

type compactRailKind int

const (
	compactRailSingle compactRailKind = iota
	compactRailHookGroup
	compactRailReasoningSummary
	compactRailToolCluster
)

type compactRailEntry struct {
	key   string
	kind  compactRailKind
	items []*ToolCallItem
}

func compactToolClusterFamily(item *ToolCallItem) string {
	if item == nil || item.Running || item.Failed || item.Meta == "stopped" || item.Meta == "denied" ||
		item.Kind == "reasoning" || item.Kind == "status" || hookName(item) != "" {
		return ""
	}
	sem := resolveToolSemantic(item)
	switch sem.Action {
	case agent.ToolActionWebSearch, agent.ToolActionWebFetch:
		return "web"
	case agent.ToolActionRead, agent.ToolActionSearch, agent.ToolActionFind,
		agent.ToolActionCommand, agent.ToolActionMCP, agent.ToolActionPlan, agent.ToolActionTool:
		return "explore"
	default:
		return ""
	}
}

func singleToolCluster(items []*ToolCallItem) bool {
	if len(items) < 2 {
		return false
	}
	family := compactToolClusterFamily(items[0])
	return family != "" && !slices.ContainsFunc(items[1:], func(it *ToolCallItem) bool {
		return compactToolClusterFamily(it) != family
	})
}

// compactToolRailEntries transforms raw top-level tool & reasoning items into a
// display-mode-appropriate render list without mutating the underlying data:
//   - detailed: preserves chronological order (grouping consecutive same-hook runs only)
//   - concise / minimal: consolidates interleaved reasoning into 1 collapsible header
//     at the top of the rail (Option 1), and merges >=2 consecutive non-running,
//     non-failed read-only / exploratory tools within the same phase into compact
//     micro-groups while keeping edits, writes, deletes, subagents, failed, and
//     active running tools as standalone rows.
func compactToolRailEntries(all []*ToolCallItem, mode string) []compactRailEntry {
	if len(all) == 0 {
		return nil
	}
	norm := config.NormalizeThinkingDisplayMode(mode)
	// The parent header already discloses the whole group. Only introduce
	// a nested disclosure when the cluster has siblings.
	if norm == config.ThinkingDisplayDetailed || singleToolCluster(all) {
		rows := make([]compactRailEntry, 0, len(all))
		for i := 0; i < len(all); {
			name := hookName(all[i])
			end := i + 1
			for name != "" && end < len(all) && hookName(all[end]) == name {
				end++
			}
			if end-i > 1 {
				rows = append(rows, compactRailEntry{key: "hook-" + all[i].ID, kind: compactRailHookGroup, items: all[i:end]})
			} else {
				rows = append(rows, compactRailEntry{key: "item-" + all[i].ID, kind: compactRailSingle, items: all[i : i+1]})
			}
			i = end
		}
		return rows
	}

	var reasoningItems []*ToolCallItem
	out := make([]compactRailEntry, 0, len(all))
	var cluster []*ToolCallItem
	clusterFamily := ""

	flushCluster := func() {
		if len(cluster) == 0 {
			return
		}
		if len(cluster) == 1 {
			out = append(out, compactRailEntry{key: "item-" + cluster[0].ID, kind: compactRailSingle, items: []*ToolCallItem{cluster[0]}})
		} else {
			cp := slices.Clone(cluster)
			out = append(out, compactRailEntry{key: "cluster-" + cp[0].ID, kind: compactRailToolCluster, items: cp})
		}
		cluster = nil
		clusterFamily = ""
	}

	for i := 0; i < len(all); {
		it := all[i]
		if it.Kind == "reasoning" {
			flushCluster()
			reasoningItems = append(reasoningItems, it)
			i++
			continue
		}
		if name := hookName(it); name != "" {
			flushCluster()
			end := i + 1
			for end < len(all) && hookName(all[end]) == name {
				end++
			}
			if end-i > 1 {
				out = append(out, compactRailEntry{key: "hook-" + it.ID, kind: compactRailHookGroup, items: all[i:end]})
			} else {
				out = append(out, compactRailEntry{key: "item-" + it.ID, kind: compactRailSingle, items: all[i : i+1]})
			}
			i = end
			continue
		}
		if fam := compactToolClusterFamily(it); fam != "" {
			if clusterFamily != "" && clusterFamily != fam {
				flushCluster()
			}
			clusterFamily = fam
			cluster = append(cluster, it)
			i++
			continue
		}
		flushCluster()
		out = append(out, compactRailEntry{key: "item-" + it.ID, kind: compactRailSingle, items: []*ToolCallItem{it}})
		i++
	}
	flushCluster()

	if len(reasoningItems) > 0 {
		// If the rail only has reasoning items, render a single consolidated entry cleanly.
		summary := compactRailEntry{
			key:   "reasoning-sum-" + reasoningItems[0].ID,
			kind:  compactRailReasoningSummary,
			items: reasoningItems,
		}
		out = append([]compactRailEntry{summary}, out...)
	}
	return out
}

func (a *App) compactClusterLabelAndIcon(items []*ToolCallItem) (string, *ui.SVG) {
	if toolGroupIcon(items) == icons.github {
		return a.localizedToolGroupLabel(&ToolCallGroup{Items: items}), icons.github
	}
	hasRead, hasSearch, hasCmd, hasTool, hasWeb := false, false, false, false, false
	for _, it := range items {
		switch resolveToolSemantic(it).Action {
		case agent.ToolActionRead:
			hasRead = true
		case agent.ToolActionSearch, agent.ToolActionFind:
			hasSearch = true
		case agent.ToolActionCommand:
			hasCmd = true
		case agent.ToolActionWebSearch, agent.ToolActionWebFetch:
			hasWeb = true
		default:
			hasTool = true
		}
	}
	parts := make([]string, 0, 4)
	if hasWeb {
		parts = append(parts, a.t("chat.compactWeb"))
	}
	if hasRead {
		parts = append(parts, a.t("chat.compactReadFiles"))
	}
	if hasSearch {
		parts = append(parts, a.t("chat.compactSearched"))
	}
	if hasTool {
		parts = append(parts, a.t("chat.compactUsedTools"))
	}
	if hasCmd {
		parts = append(parts, a.t("chat.compactRanCmds"))
	}
	if len(parts) == 0 {
		parts = append(parts, a.t("chat.compactUsedTools"))
	}
	joined := capitalizeLeadingASCII(strings.Join(parts, a.t("chat.summarySep")))
	label := a.tf("chat.compactCount", map[string]any{"label": joined, "count": len(items)})

	var icon *ui.SVG
	switch {
	case hasWeb && !hasRead && !hasSearch && !hasCmd && !hasTool:
		icon = icons.workWeb
	case hasCmd && !hasRead && !hasSearch && !hasTool && !hasWeb:
		icon = icons.workTerminal
	case hasSearch && !hasRead && !hasCmd && !hasTool && !hasWeb:
		icon = icons.workSearch
	case hasTool && !hasRead && !hasSearch && !hasCmd && !hasWeb:
		icon = icons.workMcp
	default:
		icon = icons.workRead
	}
	return label, icon
}

func (a *App) renderToolRail(pal components.Palette, pane *ChatPane, t *Thread, m *Message, items func() []*ToolCallItem) {
	list := ui.NewMemoFunc(func() []compactRailEntry {
		a.trackChat(&m.activityRev)
		mode := a.effectiveThinkingDisplayMode()
		// Group at render time so streamed completions can still address each invocation by ID.
		all := m.topLevelTools(items())
		return compactToolRailEntries(all, mode)
	}, func(a, b []compactRailEntry) bool {
		return slices.EqualFunc(a, b, func(x, y compactRailEntry) bool {
			return x.key == y.key && x.kind == y.kind && slices.Equal(x.items, y.items)
		})
	})
	ui.ForStore(list, func(row compactRailEntry) string { return row.key }, func(row *ui.Store[compactRailEntry]) {
		kind := row.Peek().kind
		switch kind {
		case compactRailHookGroup:
			runs := ui.NewMemoFunc(func() []*ToolCallItem { return row.Get().items }, slices.Equal[[]*ToolCallItem])
			a.renderHookGroupItems(pal, pane, t, m, row.Peek().key, runs)
		case compactRailReasoningSummary:
			a.renderConsolidatedReasoningRow(pal, pane, t, m, row)
		case compactRailToolCluster:
			a.renderCompactToolCluster(pal, pane, t, m, row)
		default:
			item := row.Peek().items[0]
			ui.Show(func() bool {
				a.trackChat(&m.activityRev)
				return item.Kind == "reasoning"
			}, func() {
				a.renderReasoningTextRow(pal, pane, t, m, item.ID, func() string { return item.Detail }, func() bool { return item.Open }, func() { item.Open = !item.Open }, false)
			}, func() {
				a.renderToolRailItem(pal, pane, t, m, item, false)
			})
		}
	})
}

func (a *App) renderConsolidatedReasoningRow(pal components.Palette, pane *ChatPane, t *Thread, m *Message, entry *ui.Store[compactRailEntry]) {
	open := ui.NewSignal(false)
	key := entry.Peek().key
	title := ui.NewMemo(func() string {
		_ = a.sig.locale.Get()
		a.trackChat(&m.activityRev)
		n := len(entry.Get().items)
		if n <= 1 {
			return a.t("chat.reasoningSummaryOne")
		}
		return a.tf("chat.reasoningSummary", map[string]any{"count": n})
	})
	preview := ui.NewMemo(func() string {
		a.trackChat(&m.activityRev)
		for _, it := range entry.Get().items {
			if p := extractReasoningPreview(it.Detail, 46); p != "" {
				return p
			}
		}
		return ""
	})
	hasAnyBody := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		for _, it := range entry.Get().items {
			if strings.TrimSpace(it.Detail) != "" {
				return true
			}
		}
		return false
	})
	expanded := ui.NewMemo(func() bool { return hasAnyBody.Get() && open.Get() })

	ui.Column().Key(key).Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
		row := ui.ButtonBase().Style(
			style.Width(style.Fill),
			style.Justify(style.Start),
			style.Padding(4, 8),
			style.Radius(7),
			style.Gap(7),
			style.Align(style.Center),
			style.Cursor(style.CursorPointer),
			components.HoverTransition,
			style.Dynamic(func() style.Attr {
				if hasAnyBody.Get() {
					return style.Hover(style.Background(pal.SurfaceHover))
				}
				return style.Attr{}
			}),
		).Label(title)
		row.Children(func() {
			ui.Icon(icons.workThinking).Style(style.FontSize(14.5), style.TextColor(pal.TextMuted), style.NoShrink(true))
			ui.Text(title).Style(style.FontSize(13), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
			ui.Show(func() bool { return preview.Get() != "" && !expanded.Get() }, func() {
				ui.Text(func() string { return "· " + preview.Get() }).
					Style(style.FontSize(12.5), style.TextColor(pal.TextMuted.Alpha(0.75)), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
			})
			ui.Show(hasAnyBody, func() { components.AnimatedChevron(icons.chevronR, expanded, 11.5, pal.TextMuted) })
		})
		row.OnClick(func() {
			if hasAnyBody.Peek() {
				open.Set(!open.Peek())
				a.markChatDisclosure(pane)
			}
		})

		ui.Show(expanded, func() {
			ui.Column().Key("rs-cons-body-"+key).Style(style.Padding(4, 8, 8, 22), style.Width(style.Fill), style.Gap(10), components.DisclosureTransition).Children(func() {
				ui.Dynamic(func() {
					a.trackChat(&m.activityRev)
					_ = a.sig.locale.Get()
					defer a.bindRenderThread(t)()
					var bodies []string
					for _, it := range entry.Get().items {
						if txt := strings.TrimSpace(it.Detail); txt != "" {
							bodies = append(bodies, txt)
						}
					}
					for idx, txt := range bodies {
						if len(bodies) > 1 {
							ui.Text(a.tf("chat.reasoningStep", map[string]any{"index": idx + 1})).
								Style(style.FontSize(10.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted))
						}
						markdown.View(formatMarkdownLinks(txt, t.WorktreePath, false), a.markdownLinkOptions(&a.ReasoningMDOpts, pane, t))
					}
				})
			})
		})
	})
}

func (a *App) renderCompactToolCluster(pal components.Palette, pane *ChatPane, t *Thread, m *Message, entry *ui.Store[compactRailEntry]) {
	open := ui.NewSignal(false)
	key := entry.Peek().key
	label := ui.NewMemo(func() string {
		_ = a.sig.locale.Get()
		a.trackChat(&m.activityRev)
		lbl, _ := a.compactClusterLabelAndIcon(entry.Get().items)
		return lbl
	})
	icon := ui.NewMemo(func() *ui.SVG {
		a.trackChat(&m.activityRev)
		_, ic := a.compactClusterLabelAndIcon(entry.Get().items)
		return ic
	})

	ui.Column().Key(key).Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
		row := ui.ButtonBase().Style(
			style.Width(style.Fill),
			style.Justify(style.Start),
			style.Padding(4, 8),
			style.Radius(7),
			style.Gap(7),
			style.Align(style.Center),
			style.Cursor(style.CursorPointer),
			style.Hover(style.Background(pal.SurfaceHover)),
			components.HoverTransition,
		).Label(label)
		row.Children(func() {
			ui.Dynamic(func() {
				ui.Icon(icon.Get()).Style(style.FontSize(14), style.TextColor(pal.TextMuted), style.NoShrink(true))
			})
			ui.Text(label).Style(style.FontSize(12.5), style.TextColor(pal.TextSecondary), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
			components.AnimatedChevron(icons.chevronR, open, 11.5, pal.TextMuted)
		})
		row.OnClick(func() {
			open.Set(!open.Peek())
			a.markChatDisclosure(pane)
		})

		ui.Show(open, func() {
			clusterItems := ui.NewMemoFunc(func() []*ToolCallItem {
				a.trackChat(&m.activityRev)
				return entry.Get().items
			}, slices.Equal[[]*ToolCallItem])
			ui.Column().Key("cluster-body-"+key).Style(
				style.Width(style.Fill), style.Margin(1, 0, 3, 6), style.Padding(1, 0, 1, 10),
				style.BorderColor(pal.BorderSubtle), style.Gap(2), style.BorderWidth(0, 0, 0, 1),
				components.DisclosureTransition,
			).Children(func() {
				ui.ForStore(clusterItems, func(it *ToolCallItem) string { return it.ID }, func(it *ui.Store[*ToolCallItem]) {
					a.renderToolRailItem(pal, pane, t, m, it.Peek(), false)
				})
			})
		})
	})
}

func (a *App) renderLegacyReasoning(pal components.Palette, pane *ChatPane, t *Thread, m *Message, reasoning func() *ReasoningBlock) {
	ui.DynamicOn(func() *ReasoningBlock {
		a.trackChat(&m.activityRev)
		return reasoning()
	}, func(r *ReasoningBlock) {
		if r != nil {
			a.renderReasoningTextRow(pal, pane, t, m, r.ID, func() string { return strings.Join(r.Steps, "\n\n") }, func() bool { return r.Open }, func() { r.Open = !r.Open }, false)
		}
	})
}

// renderReasoningTextRow renders an expandable heading with a single-line preview and its Markdown.
// When topLevel is true (standalone in the message timeline), left padding matches
// renderToolGroup (2px) so its icon aligns flush with other top-level activity rows.
func (a *App) renderReasoningTextRow(pal components.Palette, pane *ChatPane, t *Thread, m *Message, key string, text func() string, open func() bool, toggle func(), topLevel bool) {
	label := ui.NewMemo(func() string {
		_ = a.sig.locale.Get()
		return a.t("chat.reasoning")
	})
	body := ui.NewMemo(func() string {
		a.trackChat(&m.activityRev)
		return strings.TrimSpace(text())
	})
	preview := ui.NewMemo(func() string {
		return extractReasoningPreview(body.Get(), 46)
	})
	hasBody := ui.NewMemo(func() bool { return body.Get() != "" })
	expanded := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return hasBody.Get() && open()
	})

	rowPad := style.Padding(4, 8)
	bodyPad := style.Padding(2, 8, 8, 22)
	if topLevel {
		rowPad = style.Padding(4, 8, 4, 2)
		bodyPad = style.Padding(2, 8, 8, 16)
	}

	ui.Column().Key(key).Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
		row := ui.ButtonBase().Style(
			style.Width(style.Fill),
			style.Justify(style.Start),
			rowPad,
			style.Radius(7),
			style.Gap(7),
			style.Align(style.Center),
			style.Cursor(style.CursorPointer),
			components.HoverTransition,
			style.Dynamic(func() style.Attr {
				if hasBody.Get() {
					return style.Hover(style.Background(pal.SurfaceHover))
				}
				return style.Attr{}
			}),
		).Label(label)
		row.Children(func() {
			ui.Icon(icons.workThinking).Style(style.FontSize(14.5), style.TextColor(pal.TextMuted), style.NoShrink(true))
			ui.Text(label).Style(style.FontSize(13), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
			ui.Show(func() bool { return preview.Get() != "" && !expanded.Get() }, func() {
				ui.Text(func() string { return "· " + preview.Get() }).
					Style(style.FontSize(12.5), style.TextColor(pal.TextMuted.Alpha(0.75)), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
			})
			ui.Show(hasBody, func() { components.AnimatedChevron(icons.chevronR, expanded, 11.5, pal.TextMuted) })
		})
		row.OnClick(func() {
			if hasBody.Peek() {
				toggle()
				a.markChatDisclosure(pane)
			}
		})

		ui.Show(expanded, func() {
			ui.Box().Key("rs-body-"+key).Style(bodyPad, style.Width(style.Fill), components.DisclosureTransition).Children(func() {
				ui.Dynamic(func() {
					defer a.bindRenderThread(t)()
					markdown.View(formatMarkdownLinks(body.Get(), t.WorktreePath, false), a.markdownLinkOptions(&a.ReasoningMDOpts, pane, t))
				})
			})
		})
	})
}

func (a *App) renderHookGroupItems(pal components.Palette, pane *ChatPane, t *Thread, m *Message, key string, runs *ui.Memo[[]*ToolCallItem]) {
	first := runs.Peek()[0]
	open := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return first.hookGroupOpen
	})
	type hookSummary struct {
		name, count, failureText string
		running, denied, stopped bool
	}
	summary := ui.NewMemo(func() hookSummary {
		a.trackChat(&m.activityRev)
		_ = a.sig.locale.Get()
		items := runs.Get()
		info := hookSummary{name: hookName(first), count: a.tf("chat.hookRunCount", map[string]any{"count": len(items)})}
		var failures int
		for _, run := range items {
			if run.Failed {
				failures++
			}
			info.running = info.running || run.Running
			info.denied = info.denied || run.Meta == "denied"
			info.stopped = info.stopped || run.Meta == "stopped"
		}
		if failures > 0 {
			info.failureText = a.tf("chat.hookFailures", map[string]any{"count": failures})
		}
		return info
	})
	ui.Column().Key(key).Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
		ui.DynamicOn(summary.Get, func(info hookSummary) {
			row := ui.ButtonBase().
				Style(style.Width(style.Fill), style.Padding(4, 8), style.Radius(7), style.Gap(7), style.Align(style.Center),
					style.Cursor(style.CursorPointer), style.Hover(style.Background(pal.SurfaceHover)), components.HoverTransition).
				Label(info.name + " " + info.count).Description(info.failureText).Expanded(open).Busy(info.running)
			row.Children(func() {
				ui.Icon(toolIconFor("status", "")).Style(style.FontSize(14), style.TextColor(pal.TextMuted), style.NoShrink(true))
				ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Grow(1), style.MinWidth(0)).Children(func() {
					ui.Text(info.name).Style(style.FontSize(12.5), style.TextColor(pal.TextSecondary), style.SingleLine(true), style.MinWidth(0))
					ui.Text(info.count).Style(style.FontSize(11.5), style.FontFeatures(components.TabularNums), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
				})
				if info.failureText != "" {
					ui.Text(info.failureText).Style(style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.Danger), style.SingleLine(true), style.NoShrink(true))
				}
				if info.denied {
					ui.Text(a.t("chat.denyStatus")).Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
				}
				if info.stopped {
					ui.Text(a.t("chat.toolStopped")).Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
				}
				if info.running {
					components.Spinner(11, pal.TextMuted)
				}
				components.AnimatedChevron(icons.chevronR, open, 11, pal.TextMuted)
			})
			row.OnClick(func() {
				first.hookGroupOpen = !first.hookGroupOpen
				a.markChatDisclosure(pane)
			})
		})
		ui.Show(open, func() {
			ui.Column().Style(style.AlignSelf(style.Stretch), style.Margin(0, 0, 2, 13), style.Padding(0, 0, 0, 8),
				style.BorderColor(pal.BorderSubtle), style.BorderWidth(0, 0, 0, 1), style.Gap(2), components.DisclosureTransition).
				Children(func() {
					ui.For(runs.Get, func(run *ToolCallItem) string { return run.ID }, func(run *ToolCallItem) {
						a.renderToolRailItem(pal, pane, t, m, run, true)
					})
				})
		})
	})
}

func (a *App) renderToolRailItem(pal components.Palette, pane *ChatPane, t *Thread, m *Message, item *ToolCallItem, hookSource bool) {
	display := ui.NewMemo(func() resolvedToolDisplay {
		a.trackChat(&m.activityRev)
		_ = a.sig.locale.Get()
		defer a.bindRenderThread(t)()
		disp := a.resolveToolDisplay(item)
		if hookSource {
			source := agent.RelativizeToolTarget(item.Target, expandHome(a.renderingWorktreePath), userHomeDir())
			if source == "" && strings.HasPrefix(item.ID, agent.CodexHookToolIDPrefix) {
				// Codex labels may carry a source even when its path is unavailable.
				_, source, _ = strings.Cut(item.Label, " · ")
			}
			if source != "" {
				disp.Target, disp.AccessibleLabel = source, source
				disp.TargetMono = item.Target != ""
			}
		}
		return disp
	})
	showFull := ui.NewSignal(false)
	detail := ui.NewMemo(func() string {
		a.trackChat(&m.activityRev)
		if showFull.Get() && item.fullOutput != "" {
			return item.fullOutput
		}
		return display.Get().ExpandedDetail
	})
	// A command can stream many chunks between press and release. Only
	// rebuild the button when its visible header or available actions change.
	type toolHeader struct {
		display         resolvedToolDisplay
		parentID, meta  string
		running, failed bool
		exitCode        *int
	}
	header := ui.NewMemoFunc(func() toolHeader {
		a.trackChat(&m.activityRev)
		disp := display.Get()
		disp.ExpandedDetail = ""
		disp.DetailHeader = ""
		return toolHeader{disp, item.ParentID, item.Meta, item.Running, item.Failed, item.ExitCode}
	}, func(x, y toolHeader) bool {
		// Resolving a file path allocates a new reference even for the same file.
		if a, b := x.display.FileRef, y.display.FileRef; a != nil && b != nil && *a == *b {
			x.display.FileRef = b
		}
		return x == y
	})
	hasDetail := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return detail.Get() != "" || display.Get().DetailHeader != "" || len(item.Images) > 0 || len(m.workerTools(item)) > 0
	})
	open := ui.NewMemo(func() bool {
		a.trackChat(&m.activityRev)
		return item.Open
	})

	ui.Column().Key(item.ID).Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
		ui.Dynamic(func() {
			_ = a.sig.chatRev.Get()
			_ = a.sig.locale.Get()
			defer a.bindRenderThread(t)()
			a.renderToolRailHeader(pal, pane, t, m, item, header.Get().display, hasDetail.Get(), open)
		})
		ui.Show(func() bool { return open.Get() && hasDetail.Get() }, func() {
			if item.ParentID == "" {
				children := ui.NewMemoFunc(func() []*ToolCallItem {
					a.trackChat(&m.activityRev)
					return m.workerTools(item)
				}, slices.Equal[[]*ToolCallItem])
				ui.ForStore(children, func(child *ToolCallItem) string { return child.ID }, func(child *ui.Store[*ToolCallItem]) {
					a.renderToolRailItem(pal, pane, t, m, child.Peek(), false)
				})
			}
			sduiEntry := ui.NewMemo(func() *toolRenderEntry {
				_ = a.sig.chatRev.Get()
				det := detail.Get()
				if det == "" {
					return nil
				}
				entry := a.ensureToolRenderEntry(pane, t, item, det)
				if entry == nil || !entry.ready.Get() || !entry.handled || entry.vs == nil || entry.vs.Root.Get() == nil {
					return nil
				}
				return entry
			})
			sduiActive := ui.NewMemo(func() bool {
				entry := sduiEntry.Get()
				return entry != nil && !entry.rawMode.Get()
			})
			ui.Box().Key("tool-card-"+item.ID).Style(style.Padding(4, 8, 8, 22), style.Width(style.Fill), components.DisclosureTransition).Children(func() {
				ui.Column().
					Style(style.Width(style.Fill), style.Radius(10), style.Background(pal.Stage), style.BorderWidth(1), style.BorderColor(pal.BorderSubtle), style.Overflow(style.Clip)).
					Children(func() {
						ui.Dynamic(func() {
							a.trackChat(&m.activityRev)
							if item.fullOutput == "" {
								return
							}
							label := a.t("chat.fullOutput")
							if showFull.Get() {
								label = a.t("chat.previewOutput")
							}
							components.GhostButton(pal, label, nil, pal.TextSecondary, false).Key("output-" + pane.ID + "-" + item.ID).
								OnClick(func() { showFull.Set(!showFull.Peek()) })
						})
						ui.Show(func() bool { return sduiEntry.Get() != nil }, func() {
							ui.Dynamic(func() {
								_ = a.sig.locale.Get()
								a.renderPluginToolOutputHeader(pal, pane, item, sduiEntry.Get())
							})
						})
						ui.Show(sduiActive, func() {
							ui.ScrollView().Key("tool-out-sdui-"+item.ID).
								Style(style.MaxHeight(360), style.Width(style.Fill), style.Padding(10, 12)).
								Children(func() {
									ui.Dynamic(func() {
										_ = a.sig.chatRev.Get()
										_ = a.sig.locale.Get()
										a.renderPluginToolOutputBody(pal, pane, item, sduiEntry.Get())
									})
								})
						}, func() {
							ui.ScrollView().Key("tool-out-"+item.ID).
								Style(style.MaxHeight(220), style.Width(style.Fill), style.Padding(10, 12)).
								Children(func() {
									ui.Show(func() bool { return display.Get().DetailHeader != "" }, func() {
										ui.Text(func() string { return display.Get().DetailHeader }).
											Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.LineHeight(1.45), style.TextColor(pal.TextSecondary), style.Margin(0, 0, 4, 0)).
											Selectable()
									})
									ui.Show(func() bool { return detail.Get() != "" }, func() {
										ui.Text(detail).
											Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.LineHeight(1.45), style.TextColor(pal.TextSecondary)).
											Selectable()
									})
									ui.Show(func() bool {
										a.trackChat(&m.activityRev)
										return len(item.Images) > 0
									}, func() {
										ui.Dynamic(func() {
											a.trackChat(&m.activityRev)
											a.renderToolImages(pal, item.Images)
										})
									})
								})
						})
					})
			})
		})
	})
}

func (a *App) renderToolRailHeader(pal components.Palette, pane *ChatPane, t *Thread, m *Message, item *ToolCallItem, disp resolvedToolDisplay, hasDetail bool, open *ui.Memo[bool]) {
	ic := disp.Icon
	if ic == nil {
		ic = toolIconFor(disp.Kind, disp.Action)
	}
	icColor := pal.TextMuted
	if item.Failed {
		icColor = pal.Danger
	}
	padLeft := float32(8)
	if item.ParentID != "" {
		padLeft = 24
	}

	var diffIdx = -1
	var diffFile *DiffFile
	if disp.FileRef != nil {
		_ = a.sig.diffRev.Get()
		if t != nil {
			trackRev(&t.filesRev)
		}
		diffIdx, diffFile = findToolDiffFile(t, m, disp.FileRef.RelPath)
	}
	isImageFile := disp.FileRef != nil && !item.Running && !item.Failed && isSupportedImageExt(disp.FileRef.Name)
	isExternalDoc := disp.FileRef != nil && !item.Running && !item.Failed && isExternalDocumentExt(disp.FileRef.Name)
	isCodeOrTextFile := disp.FileRef != nil && !item.Running && !item.Failed && !isImageFile && !isExternalDoc &&
		(disp.Action == agent.ToolActionRead || disp.Action == agent.ToolActionEdit ||
			disp.Action == agent.ToolActionWrite || disp.Action == agent.ToolActionDelete)
	canOpenDiffOnRow := isCodeOrTextFile && (diffFile != nil ||
		(t != nil && (!t.IsDemo || strings.TrimSpace(t.WorktreePath) != "" ||
			strings.HasPrefix(disp.FileRef.RelPath, "/") || strings.HasPrefix(disp.FileRef.RelPath, "~"))))
	canOpenFileDirect := disp.FileRef != nil && !item.Running && !item.Failed && (isImageFile || isExternalDoc)
	showExternalBtn := disp.FileRef != nil && !item.Running && !item.Failed && !isImageFile && !isExternalDoc && (hasDetail || canOpenDiffOnRow)
	previewFile := a.activePreviewFile()
	isFocusedInDiff := false
	if disp.FileRef != nil && t != nil && a.ShowDiff && a.ActiveThreadID == t.ID {
		if previewFile != nil {
			isFocusedInDiff = cleanRelPath(previewFile.Path) == cleanRelPath(disp.FileRef.RelPath)
		} else if diffIdx >= 0 && a.ActiveFileIdx == diffIdx {
			isFocusedInDiff = true
		}
	}

	renderDiffStats := func(df *DiffFile) {
		if df == nil || (df.Added == 0 && df.Deleted == 0) {
			return
		}
		ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			if df.Added > 0 {
				ui.Textf("+%d", df.Added).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.FontFeatures(components.TabularNums), style.TextColor(pal.Success), style.SingleLine(true))
			}
			if df.Deleted > 0 {
				ui.Textf("-%d", df.Deleted).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.FontFeatures(components.TabularNums), style.TextColor(pal.Danger), style.SingleLine(true))
			}
		})
	}

	renderMainContent := func() {
		ui.Row().Style(style.Gap(7), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
			ui.Icon(ic).Style(style.FontSize(14), style.TextColor(icColor), style.NoShrink(true))
			if item.Running {
				fs := float32(12.5)
				if disp.TargetMono && disp.Verb == "" {
					fs = 12
				}
				components.TextShimmer(pal, disp.AccessibleLabel, disp.TargetMono && disp.Verb == "", fs, 400).Style(style.Grow(1), style.MinWidth(0))
			} else if disp.FileRef != nil {
				ref := disp.FileRef
				if disp.Verb != "" {
					ui.Text(disp.Verb).Style(style.FontSize(12.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
				}
				ui.Row().Style(style.Gap(5), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
					renderFileTypeBadge(pal, ref.Name)
					nameAttrs := []style.Attr{style.FontSize(12.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true), style.MinWidth(0)}
					if ref.Dir != "" && len(ref.Name) <= 40 {
						nameAttrs = append(nameAttrs, style.NoShrink(true))
					}
					ui.Text(ref.Name).Style(nameAttrs...)
					if ref.LineAnchor != "" {
						ui.Text(ref.LineAnchor).Style(style.FontSize(12), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
					}
					if ref.Note != "" {
						ui.Text(ref.Note).Style(style.FontSize(11.5), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
					}
					if ref.Dir != "" {
						ui.Text(ref.Dir).Style(style.FontSize(11.5), style.TextColor(pal.TextMuted.Alpha(0.75)), style.SingleLine(true), style.MinWidth(0))
					}
				})
			} else if disp.Verb != "" && disp.Target != "" {
				ui.Text(disp.Verb).Style(style.FontSize(12.5), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
				targetCol := pal.TextSecondary
				if disp.TargetPrimary {
					targetCol = pal.Text
				}
				targetAttrs := []style.Attr{style.FontSize(12.5), style.TextColor(targetCol), style.SingleLine(true), style.Grow(1), style.MinWidth(0)}
				if disp.TargetMono {
					targetAttrs = append(targetAttrs, style.Font(pal.EffectiveMonoFont()), style.FontSize(12))
				}
				ui.Text(disp.Target).Style(targetAttrs...)
			} else {
				lbl := disp.Verb
				if lbl == "" {
					lbl = disp.Target
				}
				lblCol := pal.TextSecondary
				if disp.Kind == "status" {
					lblCol = pal.TextMuted
				} else if disp.TargetPrimary {
					lblCol = pal.Text
				}
				lblAttrs := []style.Attr{style.FontSize(12.5), style.TextColor(lblCol), style.SingleLine(true), style.Grow(1), style.MinWidth(0)}
				if disp.TargetMono && disp.Verb == "" {
					lblAttrs = append(lblAttrs, style.Font(pal.EffectiveMonoFont()), style.FontSize(12))
				}
				ui.Text(lbl).Style(lblAttrs...)
			}
		})
	}

	renderTrailingMeta := func(includeChevron bool) {
		ui.Row().Style(style.Gap(7), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			if canOpenDiffOnRow {
				renderDiffStats(diffFile)
			}
			a.renderToolApprovalBadge(pal, item.Approval)
			if item.Running {
				if meta := a.localizedToolMeta(item.Meta); meta != "" {
					ui.Text(meta).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
				}
				components.Spinner(11, pal.TextMuted)
			} else if item.ExitCode != nil && *item.ExitCode != 0 {
				code := *item.ExitCode
				ui.Text(a.tf("chat.exitCode", map[string]any{"code": code})).
					Style(style.FontSize(11), style.TextColor(pal.Danger), style.SingleLine(true))
			} else if item.Failed {
				ui.Text(a.t("chat.toolFailed")).
					Style(style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.Danger), style.SingleLine(true))
			} else if item.ExitCode != nil && item.Meta != "stopped" && item.Meta != "denied" {
				ui.Show(open, func() {
					ui.Text(a.tf("chat.exitCode", map[string]any{"code": 0})).
						Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
				})
			} else if meta := a.localizedToolMeta(item.Meta); meta != "" && meta != a.t("chat.toolDone") && !(isCommandTool(item) && slowCommandDurationText(item) != "") {
				ui.Text(meta).Style(style.Font(pal.EffectiveMonoFont()), style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
			}
			if includeChevron && hasDetail {
				activityChevron(pal, open)
			}
		})
	}

	toggleDetail := func() {
		if hasDetail {
			item.Open = !item.Open
			a.markChatDisclosure(pane)
		}
	}
	hasSplitActions := canOpenDiffOnRow || canOpenFileDirect || showExternalBtn

	if hasSplitActions {
		// Split clickable targets into sibling buttons (never nested buttons):
		// - Image & document rows open directly in Lightbox / OS default app
		// - Code/text file rows (Read, Edit, Write, Delete) open the right-hand
		//   Diff/Preview panel on click, while preserving hover-revealed "Open in
		//   Editor" (at #L) and a trailing chevron to expand inline tool details.
		wrapAttrs := []style.Attr{
			style.Width(style.Fill),
			style.Radius(7),
			style.Align(style.Center),
			style.Gap(2),
			components.HoverTransition,
		}
		if canOpenDiffOnRow && isFocusedInDiff {
			wrapAttrs = append(wrapAttrs, style.Background(pal.SurfaceMuted))
		}
		mainHandlesDetail := !canOpenDiffOnRow && !canOpenFileDirect
		ui.Row().Group().Style(wrapAttrs...).Children(func() {
			mainAttrs := []style.Attr{
				style.Grow(1),
				style.MinWidth(0),
				style.Padding(4, 6, 4, padLeft),
				style.Radius(7),
				style.Justify(style.SpaceBetween),
				style.Align(style.Center),
				style.Gap(10),
				style.Cursor(style.CursorPointer),
				components.HoverTransition,
			}
			if !(canOpenDiffOnRow && isFocusedInDiff) {
				mainAttrs = append(mainAttrs, style.Hover(style.Background(pal.SurfaceHover)))
			}
			mainBtn := ui.ButtonBase().Key("tool-main-" + item.ID).Style(mainAttrs...).Label(disp.AccessibleLabel)
			mainBtn.Children(func() {
				renderMainContent()
				renderTrailingMeta(mainHandlesDetail)
			})
			switch {
			case canOpenDiffOnRow:
				refCopy := *disp.FileRef
				mainBtn.OnClick(func() {
					if t != nil && diffFile == nil && disp.Action != agent.ToolActionDelete && htmlpreview.IsHTML(refCopy.RelPath) && parseFileStartLine(refCopy.LineAnchor) == 0 {
						a.openMarkdownLinkFrom(pane, t, refCopy.RelPath)
						return
					}
					if !a.openToolFileDiff(pane, t, m, &refCopy) {
						toggleDetail()
					}
				})
			case canOpenFileDirect:
				refCopy := *disp.FileRef
				mainBtn.OnClick(func() {
					if !a.openToolFile(t, &refCopy) {
						toggleDetail()
					}
				})
			default:
				mainBtn.OnClick(toggleDetail)
			}

			if showExternalBtn {
				refCopy := *disp.FileRef
				extLabel := a.t("link.openInEditor")
				if !isEditableCodeExt(refCopy.Name) && parseFileStartLine(refCopy.LineAnchor) == 0 {
					extLabel = a.t("link.openFile")
				}
				extBtn := ui.ButtonBase().Key("tool-ext-"+item.ID).
					Style(
						style.Width(style.Px(22)),
						style.Height(style.Px(22)),
						style.Radius(6),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Cursor(style.CursorPointer),
						style.NoShrink(true),
						style.Opacity(0),
						style.GroupHover(style.Opacity(1)),
						style.Hover(style.Opacity(1), style.Background(pal.SurfaceHover)),
						components.HoverTransition,
					).
					Label(extLabel + " " + refCopy.Name)
				extBtn.Children(func() {
					ui.Icon(icons.external).Style(style.FontSize(11), style.TextColor(pal.TextMuted))
				})
				extBtn.OnClick(func() {
					a.openToolFile(t, &refCopy)
				})
			}

			if !mainHandlesDetail && hasDetail {
				expBtn := ui.ButtonBase().Key("tool-exp-"+item.ID).
					Style(
						style.Width(style.Px(22)),
						style.Height(style.Px(22)),
						style.Radius(6),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.Cursor(style.CursorPointer),
						style.NoShrink(true),
						style.Hover(style.Background(pal.SurfaceHover)),
						components.HoverTransition,
					).
					Label(disp.AccessibleLabel + " detail")
				expBtn.Children(func() {
					components.AnimatedChevron(icons.chevronR, open, 11, pal.TextMuted)
				})
				expBtn.OnClick(toggleDetail)
			}
		})
	} else {
		row := ui.ButtonBase().Group().
			Style(
				style.Width(style.Fill),
				style.Padding(4, 8, 4, padLeft),
				style.Radius(7),
				style.Justify(style.SpaceBetween),
				style.Align(style.Center),
				style.Gap(10),
				style.Cursor(style.CursorPointer),
				style.Hover(style.Background(pal.SurfaceHover)),
				components.HoverTransition,
			).
			Label(disp.AccessibleLabel)
		row.Children(func() {
			renderMainContent()
			renderTrailingMeta(true)
		})
		row.OnClick(toggleDetail)
	}
}

func parseWorkDuration(s string) (time.Duration, bool) {
	compact := strings.ReplaceAll(strings.TrimSpace(s), " ", "")
	if compact == "" {
		return 0, false
	}
	d, err := time.ParseDuration(compact)
	if err != nil || d <= 0 {
		return 0, false
	}
	return d, true
}

// assistantMessageFinishedAt returns the best known completion timestamp for a
// completed assistant message, falling back to persisted step/turn timing for
// historical transcripts created before FinishedAt was persisted.
func assistantMessageFinishedAt(t *Thread, m *Message) time.Time {
	if m == nil || m.IsUser {
		return time.Time{}
	}
	if !m.finishedAt.IsZero() {
		return m.finishedAt
	}
	var latestEnd time.Time
	for _, st := range m.UsageSteps {
		if st.StartedAtUnix <= 0 {
			continue
		}
		end := time.Unix(st.StartedAtUnix, 0)
		if st.DurationMs > 0 {
			end = end.Add(time.Duration(st.DurationMs) * time.Millisecond)
		}
		if end.After(latestEnd) {
			latestEnd = end
		}
	}
	if !latestEnd.IsZero() {
		return latestEnd
	}
	addDuration := func(base time.Time) time.Time {
		if base.IsZero() {
			return time.Time{}
		}
		if m.Usage != nil && m.Usage.DurationMs > 0 {
			return base.Add(time.Duration(m.Usage.DurationMs) * time.Millisecond)
		}
		if d, ok := parseWorkDuration(m.WorkDuration); ok {
			return base.Add(d)
		}
		return base
	}
	if !m.startedAt.IsZero() {
		return addDuration(m.startedAt)
	}
	if m.recovery != nil && !m.recovery.InterruptedAt.IsZero() {
		return m.recovery.InterruptedAt
	}
	if m.backgroundRun != nil && !m.backgroundRun.StartedAt.IsZero() {
		return addDuration(m.backgroundRun.StartedAt)
	}
	if t != nil {
		if idx := slices.Index(t.Messages, m); idx > 0 {
			if prev := t.Messages[idx-1]; prev != nil && prev.IsUser && !prev.SentAt.IsZero() {
				return addDuration(prev.SentAt)
			}
		}
	}
	return time.Time{}
}

// effectiveMessageUsage returns m.Usage, synthesizing per-bucket token counts
// and output generation speed from UsageSteps or timing metadata when omitted.
func effectiveMessageUsage(m *Message) *MessageUsage {
	if m == nil {
		return nil
	}
	res := m.Usage
	if res == nil || (res.InputTokens <= 0 && res.OutputTokens <= 0 && res.CachedTokens <= 0) {
		if len(m.UsageSteps) > 0 {
			var agg MessageUsage
			if res != nil {
				agg = *res
			}
			var sumIn, sumOut, sumCached, sumThink, sumTotal int
			var sumCost float64
			for _, st := range m.UsageSteps {
				sumIn += max(0, st.InputTokens)
				sumOut += max(0, st.OutputTokens)
				sumCached += max(0, st.CachedTokens)
				sumThink += max(0, st.ThinkingTokens)
				sumTotal += max(0, st.TotalTokens)
				sumCost += max(0, st.CostUSD)
				if st.ContextUsed > agg.ContextUsed {
					agg.ContextUsed = st.ContextUsed
				}
				if st.ContextWindow > agg.ContextWindow {
					agg.ContextWindow = st.ContextWindow
				}
			}
			if sumIn > 0 || sumOut > 0 || sumCached > 0 {
				agg.InputTokens = sumIn
				agg.OutputTokens = sumOut
				agg.CachedTokens = sumCached
				if agg.ThinkingTokens == 0 {
					agg.ThinkingTokens = sumThink
				}
				if agg.TotalTokens == 0 {
					agg.TotalTokens = sumTotal
				}
				if agg.CostUSD == 0 {
					agg.CostUSD = sumCost
				}
				res = &agg
			}
		}
	}
	if res == nil {
		return nil
	}
	if res.TokensPerSec <= 0 {
		if tps := effectiveMessageTokensPerSec(m, res); tps > 0 {
			cp := *res
			cp.TokensPerSec = tps
			return &cp
		}
	}
	return res
}

func effectiveMessageTokensPerSec(m *Message, u *MessageUsage) float64 {
	if u != nil && u.TokensPerSec > 0 && !math.IsNaN(u.TokensPerSec) && !math.IsInf(u.TokensPerSec, 0) {
		return u.TokensPerSec
	}
	if m != nil && len(m.UsageSteps) > 0 {
		var sumTPS float64
		var cnt int
		var sumOut int
		var sumGenMs int64
		for _, st := range m.UsageSteps {
			if st.TokensPerSec > 0 && !math.IsNaN(st.TokensPerSec) && !math.IsInf(st.TokensPerSec, 0) {
				sumTPS += st.TokensPerSec
				cnt++
			}
			outTok := max(0, st.OutputTokens) + max(0, st.ThinkingTokens)
			if outTok > 0 && st.DurationMs > 0 {
				genMs := st.DurationMs
				if st.TTFTMs > 0 && st.DurationMs > st.TTFTMs {
					genMs = st.DurationMs - st.TTFTMs
				}
				if genMs >= 50 {
					sumOut += outTok
					sumGenMs += genMs
				}
			}
		}
		if sumOut > 0 && sumGenMs >= 50 {
			return float64(sumOut) / (float64(sumGenMs) / 1000.0)
		}
		if cnt > 0 {
			return sumTPS / float64(cnt)
		}
	}
	if u != nil {
		outTok := max(0, u.OutputTokens) + max(0, u.ThinkingTokens)
		if outTok > 0 {
			if u.DurationMs > 0 {
				genMs := u.DurationMs
				if u.TTFTMs > 0 && u.DurationMs > u.TTFTMs {
					genMs = u.DurationMs - u.TTFTMs
				}
				if genMs >= 50 {
					return float64(outTok) / (float64(genMs) / 1000.0)
				}
			}
			if m != nil {
				if d, ok := parseWorkDuration(m.WorkDuration); ok && d >= 50*time.Millisecond {
					return float64(outTok) / d.Seconds()
				}
			}
		}
	}
	return 0
}

func formatCompactTPS(tps float64) string {
	if tps <= 0 || math.IsNaN(tps) || math.IsInf(tps, 0) {
		return ""
	}
	if tps >= 10 {
		return fmt.Sprintf("%.0f", math.Round(tps))
	}
	return fmt.Sprintf("%.1f", tps)
}

type usageBreakdown struct {
	TotalInput    int
	UncachedInput int
	CachedInput   int
	Output        int
	Thinking      int
	Total         int
	CacheHitPct   int
	HasBreakdown  bool
	HasCacheRate  bool
}

func computeUsageBreakdown(u *MessageUsage) usageBreakdown {
	if u == nil {
		return usageBreakdown{}
	}
	inTok := max(0, u.InputTokens)
	outTok := max(0, u.OutputTokens)
	cachedTok := max(0, u.CachedTokens)
	thinkTok := max(0, u.ThinkingTokens)
	totalTok := max(0, u.TotalTokens)

	// OpenAI/Codex and Gemini/ACP report InputTokens inclusive of CachedTokens,
	// whereas Claude and some stream-json payloads report uncached input separately.
	inputIncludesCache := false
	if cachedTok > 0 && inTok >= cachedTok {
		switch {
		case totalTok > 0 && (inTok+outTok == totalTok || inTok+outTok+thinkTok == totalTok):
			inputIncludesCache = true
		case u.ContextUsed > 0 && inTok == u.ContextUsed:
			inputIncludesCache = true
		}
	}

	uncachedIn := inTok
	totalIn := inTok + cachedTok
	if inputIncludesCache {
		uncachedIn = inTok - cachedTok
		totalIn = inTok
	}

	if totalTok == 0 {
		totalTok = totalIn + outTok + thinkTok
	}

	b := usageBreakdown{
		TotalInput:    totalIn,
		UncachedInput: uncachedIn,
		CachedInput:   cachedTok,
		Output:        outTok,
		Thinking:      thinkTok,
		Total:         totalTok,
		HasBreakdown:  totalIn > 0 || outTok > 0 || cachedTok > 0,
		HasCacheRate:  totalIn > 0,
	}
	if totalIn > 0 && cachedTok > 0 {
		pct := (cachedTok*100 + totalIn/2) / totalIn
		b.CacheHitPct = min(100, max(0, pct))
	}
	return b
}

func (a *App) renderAssistantFooterMeta(pal components.Palette, t *Thread, m *Message, inline bool) {
	if m == nil {
		return
	}
	finishedAt := assistantMessageFinishedAt(t, m)
	doneShort, doneFull := a.formatUserMessageSentAt(finishedAt, a.sidebarNow())
	usage := effectiveMessageUsage(m)
	summary := a.formatUsageSummary(usage)
	if summary == "" && m.execution.Provider == "universal" && !m.ThinkingLive && m.lastError == "" && m.Text != "" {
		summary = a.t("universal.noUsage")
	}
	if doneShort == "" && summary == "" {
		return
	}
	usageTip := a.formatUsageTooltip(usage)

	rowAttrs := []style.Attr{
		style.Gap(3),
		style.Align(style.Center),
		style.Wrap(true),
	}
	if inline {
		rowAttrs = append(rowAttrs, style.Padding(0, 0, 0, 4))
	} else {
		rowAttrs = append(rowAttrs, style.Opacity(0.68))
	}
	ui.Row().Key("msg-meta-" + m.ID).Style(rowAttrs...).Children(func() {
		if doneShort != "" {
			timeTxt := ui.Text(doneShort).Key("msg-done-at-"+m.ID).Style(
				style.FontSize(11),
				style.FontFeatures(components.TabularNums),
				style.TextColor(pal.TextMuted),
				style.SingleLine(true),
				style.NoShrink(true),
			)
			if doneFull != "" {
				timeTxt.Tooltip(a.tf("chat.completedAt", map[string]any{"time": doneFull}))
			}
		}
		if doneShort != "" && summary != "" {
			ui.Text("·").Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true), style.NoShrink(true))
		}
		if summary != "" {
			txt := ui.Text(summary).Key("msg-usage-"+m.ID).Style(
				style.FontSize(11),
				style.FontFeatures(components.TabularNums),
				style.TextColor(pal.TextMuted),
				style.SingleLine(true),
			)
			if usageTip != "" {
				txt.Tooltip(usageTip)
			}
		}
	})
}

func (a *App) renderUsage(pal components.Palette, usage *MessageUsage) {
	if summary := a.formatUsageSummary(usage); summary != "" {
		txt := ui.Text(summary).Style(
			style.FontSize(11),
			style.FontFeatures(components.TabularNums),
			style.TextColor(pal.TextMuted),
			style.SingleLine(true),
		)
		if tip := a.formatUsageTooltip(usage); tip != "" {
			txt.Tooltip(tip)
		}
	}
}

func formatCompactTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func (a *App) formatUsageSummary(u *MessageUsage) string {
	if u == nil || (u.InputTokens <= 0 && u.OutputTokens <= 0 && u.CachedTokens <= 0 && u.ThinkingTokens <= 0 && u.TotalTokens <= 0 && u.CostUSD <= 0 && u.TokensPerSec <= 0) {
		return ""
	}
	b := computeUsageBreakdown(u)
	var parts []string
	if b.Total > 0 {
		parts = append(parts, a.tf("chat.usageTotal", map[string]any{"count": formatCompactTokens(b.Total)}))
	}
	if b.HasBreakdown {
		if b.TotalInput > 0 {
			parts = append(parts, a.tf("chat.usageInput", map[string]any{"count": formatCompactTokens(b.TotalInput)}))
		}
		if b.Output > 0 {
			parts = append(parts, a.tf("chat.usageOutput", map[string]any{"count": formatCompactTokens(b.Output)}))
		}
		if b.Thinking > 0 {
			parts = append(parts, a.tf("chat.usageThinking", map[string]any{"count": formatCompactTokens(b.Thinking)}))
		}
		if b.HasCacheRate {
			parts = append(parts, a.tf("chat.usageCacheWithRate", map[string]any{
				"count": formatCompactTokens(b.CachedInput),
				"pct":   b.CacheHitPct,
			}))
		} else if b.CachedInput > 0 {
			parts = append(parts, a.tf("chat.usageCacheOnly", map[string]any{"count": formatCompactTokens(b.CachedInput)}))
		}
	} else if b.Thinking > 0 {
		parts = append(parts, a.tf("chat.usageThinking", map[string]any{"count": formatCompactTokens(b.Thinking)}))
	}
	if u.CostUSD >= 0.005 {
		parts = append(parts, fmt.Sprintf("$%.2f", u.CostUSD))
	} else if u.CostUSD > 0 {
		parts = append(parts, fmt.Sprintf("$%.4f", u.CostUSD))
	}
	if tps := formatCompactTPS(u.TokensPerSec); tps != "" {
		parts = append(parts, a.tf("chat.usageSpeed", map[string]any{"tps": tps}))
	}
	return strings.Join(parts, " · ")
}

func (a *App) formatUsageTooltip(u *MessageUsage) string {
	if u == nil {
		return ""
	}
	b := computeUsageBreakdown(u)
	var parts []string
	if b.Total > 0 {
		parts = append(parts, a.tf("chat.usageTotal", map[string]any{"count": formatCompactTokens(b.Total)}))
	}
	if b.HasBreakdown && b.CachedInput > 0 {
		parts = append(parts, a.tf("chat.usageUncachedInput", map[string]any{"count": formatCompactTokens(b.UncachedInput)}))
	}
	if u.ContextWindow > 0 && u.ContextUsed > 0 {
		pct := min(100, (u.ContextUsed*100)/u.ContextWindow)
		parts = append(parts, a.tf("chat.usageContextWindow", map[string]any{
			"used":   formatCompactTokens(u.ContextUsed),
			"window": formatCompactTokens(u.ContextWindow),
			"pct":    pct,
		}))
	}
	if u.TokensPerSec > 0 && !math.IsNaN(u.TokensPerSec) && !math.IsInf(u.TokensPerSec, 0) {
		parts = append(parts, a.tf("chat.usageSpeed", map[string]any{"tps": fmt.Sprintf("%.1f", u.TokensPerSec)}))
	}
	return strings.Join(parts, " · ")
}

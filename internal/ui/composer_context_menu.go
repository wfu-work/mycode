package mycodeui

import (
	"slices"
	"strings"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	mcpHubPluginID        = "mycode-mcp-hub"
	promptLibraryPluginID = "mycode-prompt-library"
)

type composerContextPluginTarget struct {
	Label       string
	ActionLabel string
	OnOpen      func()
	OnManage    func()
}

func (a *App) tabCanAttachGitDiff(tab *ChatTab, t *Thread) bool {
	if tab == nil {
		return false
	}
	if t != nil {
		return a.threadHasGitDiffs(t)
	}
	if len(a.Repos) == 0 || tab.NewSessionMode != NewSessionMainRepo {
		return false
	}
	repo := a.Repos[tab.NewRepoIdx%len(a.Repos)]
	return !repo.NonGit
}

func (a *App) openComposerContextMenu(pane *ChatPane, tab *ChatTab, anchor ui.Rect, area *ui.TextAreaElement) {
	if pane == nil || tab == nil {
		return
	}
	if a.SimplePicker.Open && a.SimplePicker.Kind == "context" && a.SimplePicker.TabID == tab.ID {
		a.SimplePicker.Open = false
		a.SimplePicker.TargetArea = nil
		a.markOverlays()
		return
	}
	a.openSimplePicker("context", pane, tab, anchor)
	a.SimplePicker.TargetArea = area
}

func (a *App) closeComposerContextMenu() {
	a.SimplePicker.Open = false
	a.SimplePicker.TargetArea = nil
	a.markOverlays()
}

// renderComposerAddContextButton renders the circular "+" trigger on the left
// edge of both the blank-canvas and active-chat composers.
func (a *App) renderComposerAddContextButton(pal components.Palette, pane *ChatPane, tab *ChatTab, key string, area *ui.TextAreaElement) {
	if pane == nil || tab == nil {
		return
	}
	wrap := ui.Box().Key(key + "-wrap")
	wrap.Children(func() {
		isOpen := a.SimplePicker.Open && a.SimplePicker.Kind == "context" && a.SimplePicker.TabID == tab.ID
		hasContext := len(tab.Attachments) > 0 || len(tab.QuotedRefs) > 0 || len(tab.MentionChips) > 0
		label := a.t("chat.addContext")

		attrs := []s.Attr{
			s.Width(28),
			s.Height(28),
			s.Radius(components.RadiusPill),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.NoShrink(true),
			components.PressScale(0.94),
			components.HoverTransition,
		}
		switch {
		case isOpen:
			attrs = append(attrs, s.Background(pal.SurfaceActive), s.TextColor(pal.Text))
		case hasContext:
			attrs = append(attrs,
				s.Background(pal.SurfaceMuted),
				s.BorderWidth(1),
				s.BorderColor(pal.BorderStrong),
				s.TextColor(pal.Text),
				s.Hover(s.Background(pal.SurfaceHover), s.TextColor(pal.Text)),
			)
		default:
			attrs = append(attrs,
				s.Background(pal.SurfaceMuted),
				s.TextColor(pal.TextSecondary),
				s.Hover(s.Background(pal.SurfaceHover), s.TextColor(pal.Text)),
			)
		}

		btn := ui.ButtonBase().Group().Key(key).Label(label).Tooltip(label).Style(attrs...).OnClick(func() {
			a.focusPane(pane)
			a.openComposerContextMenu(pane, tab, wrap.Bounds(), area)
		})
		btn.Children(func() {
			icAttrs := []s.Attr{s.FontSize(14.5)}
			if isOpen {
				icAttrs = append(icAttrs, s.Rotate(45), s.GroupHover(s.Rotate(135), s.Scale(1.06)), components.IconHoverTransition)
			} else {
				icAttrs = append(icAttrs, s.Rotate(0), components.IconHoverAttr(icons.plus))
			}
			ui.Icon(icons.plus).Style(icAttrs...)
		})
	})
}

func (a *App) resolveComposerContextPluginTarget() composerContextPluginTarget {
	openCenter := func() {
		a.OpenPluginCenter()
		a.Sync()
	}
	fallback := composerContextPluginTarget{
		Label:       a.t("chat.contextExtensions"),
		ActionLabel: a.t("chat.contextPluginCenter"),
		OnOpen:      openCenter,
		OnManage:    openCenter,
	}
	if a.Plugins == nil || a.Plugins.SafeMode() {
		return fallback
	}

	installed := a.cachedInstalledPlugins()
	findEnabled := func(id string) *plugin.InstalledPlugin {
		for i := range installed {
			if installed[i].ID == id && installed[i].Enabled {
				cp := installed[i]
				return &cp
			}
		}
		return nil
	}

	var chosen *plugin.InstalledPlugin
	for _, candidateID := range []string{mcpHubPluginID, promptLibraryPluginID} {
		if pl := findEnabled(candidateID); pl != nil {
			chosen = pl
			break
		}
	}
	if chosen == nil {
		return fallback
	}

	pl := *chosen
	onOpen := openCenter
	if len(pl.Manifest.Pages) > 0 && strings.TrimSpace(pl.Manifest.Pages[0].Route) != "" {
		route := pl.Manifest.Pages[0].Route
		onOpen = func() {
			a.OpenPluginTab(pl.ID, route)
			a.Sync()
		}
	} else if len(pl.Manifest.InspectorPanels) > 0 && strings.TrimSpace(pl.Manifest.InspectorPanels[0].ID) != "" {
		panelID := pl.Manifest.InspectorPanels[0].ID
		onOpen = func() {
			a.openRightPanelPlugin(pl.ID, panelID)
			a.Sync()
		}
	}

	onManage := func() {
		a.OpenPluginCenter()
		a.openInstalledPluginDetail(pl.ID)
		a.Sync()
	}
	if len(pl.Manifest.SettingsTabs) > 0 && strings.TrimSpace(pl.Manifest.SettingsTabs[0].ID) != "" {
		settingsTabID := pl.Manifest.SettingsTabs[0].ID
		onManage = func() {
			a.pluginUI.activeSettingsKey = pluginSettingsTabKey(pl.ID, settingsTabID)
			a.OpenSettings()
			a.Sync()
		}
	}

	return composerContextPluginTarget{
		Label:       a.t("chat.contextMcpTools"),
		ActionLabel: a.t("chat.contextManage"),
		OnOpen:      onOpen,
		OnManage:    onManage,
	}
}

func (a *App) focusComposerAreaAtEnd(area *ui.TextAreaElement, text string) {
	if area == nil {
		return
	}
	end := len([]rune(text))
	apply := func() {
		if !area.Valid() {
			return
		}
		area.Focus()
		area.SetTextSelection(end, end)
	}
	if a.uiCtx != nil {
		a.uiCtx.Post(apply)
		return
	}
	apply()
}

func (a *App) triggerComposerMention(pane *ChatPane, tab *ChatTab, t *Thread, area *ui.TextAreaElement) {
	if pane == nil || tab == nil {
		return
	}
	a.focusPane(pane)
	var sig *ui.Signal[string]
	if t == nil {
		sig = tab.ensureNewPromptSig()
	} else {
		sig = tab.ensureComposerSig()
	}
	cur := sig.Peek()
	next := cur
	if !strings.HasSuffix(cur, "@") {
		if cur != "" && !strings.HasSuffix(cur, " ") && !strings.HasSuffix(cur, "\n") && !strings.HasSuffix(cur, "\t") {
			next = cur + " @"
		} else {
			next = cur + "@"
		}
	}
	if t == nil {
		tab.NewPrompt = next
	} else {
		tab.ComposerInput = next
	}
	tab.slashMenuForced = false
	sig.Set(next)
	a.markChat()
	a.focusComposerAreaAtEnd(area, next)
}

func (a *App) triggerComposerSlashAction(pane *ChatPane, tab *ChatTab, t *Thread, area *ui.TextAreaElement) {
	if pane == nil || tab == nil {
		return
	}
	a.focusPane(pane)
	var sig *ui.Signal[string]
	if t == nil {
		sig = tab.ensureNewPromptSig()
	} else {
		sig = tab.ensureComposerSig()
	}
	cur := sig.Peek()
	trimmed := strings.TrimLeft(cur, " \t")
	next := cur
	switch {
	case strings.TrimSpace(cur) == "":
		next = "/"
		if t == nil {
			tab.NewPrompt = next
		} else {
			tab.ComposerInput = next
		}
		tab.slashMenuForced = false
		sig.Set(next)
	case strings.HasPrefix(trimmed, "/"):
		tab.slashMenuForced = false
	default:
		tab.slashMenuForced = true
	}
	a.markChat()
	a.focusComposerAreaAtEnd(area, next)
}

func (a *App) renderComposerContextMenu(pal components.Palette, pane *ChatPane, tab *ChatTab, winBounds ui.Rect) {
	if pane == nil || tab == nil {
		return
	}
	const cardW float32 = 232
	t := a.threadByID(tab.ThreadID)
	targetArea := a.SimplePicker.TargetArea
	canGitDiff := a.tabCanAttachGitDiff(tab, t)
	pluginTarget := a.resolveComposerContextPluginTarget()

	components.MenuBackdrop("composer-context-backdrop", 80, func() {
		a.closeComposerContextMenu()
	})

	card, _, _ := anchoredPopoverCard(pal, "composer-context-card", a.SimplePicker.Anchor, cardW, 288, 81, winBounds)
	card.Style(s.Radius(13), s.Padding(6), s.Gap(2)).Children(func() {
		ui.Text(a.t("chat.addContext")).Style(
			s.FontSize(11.5),
			s.FontWeight(components.WeightMedium),
			s.TextColor(pal.TextMuted),
			s.Padding(5, 10, 4, 10),
			s.SingleLine(true),
		)

		menuRow := func(key string, icon *ui.SVG, label, hint string, active bool, onClick func()) {
			row := ui.ButtonBase().Key(key).Label(label).Style(
				s.Width(s.Fill),
				s.Padding(7, 10),
				s.Radius(8),
				s.Justify(s.SpaceBetween),
				s.Align(s.Center),
				s.Gap(8),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.PressScale(0.985),
				components.HoverTransition,
			).OnClick(onClick)
			row.Children(func() {
				ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
					iconCol := pal.TextSecondary
					if active {
						iconCol = pal.Text
					}
					ui.Icon(icon).Style(s.FontSize(15), s.TextColor(iconCol), s.NoShrink(true))
					ui.Text(label).Style(
						s.FontSize(13),
						s.FontWeight(components.WeightRegular),
						s.TextColor(pal.Text),
						s.SingleLine(true),
						s.Grow(1),
						s.MinWidth(0),
					)
				})
				if active {
					ui.Icon(icons.check).Style(s.FontSize(12), s.TextColor(pal.Success), s.NoShrink(true))
				} else if hint != "" {
					ui.Text(hint).Style(
						s.Font(pal.EffectiveMonoFont()),
						s.FontSize(11),
						s.TextColor(pal.TextMuted),
						s.SingleLine(true),
						s.NoShrink(true),
					)
				}
			})
		}

		if t != nil && !t.IsDemo && t.RepoID != "" {
			menuRow("ctx-rules-"+tab.ID, icons.listChecks, a.t("rules.title"), "", false, func() {
				a.closeComposerContextMenu()
				a.focusPane(pane)
				a.openRules(tab, t, "", "")
			})
		}
		// Group 1: Local context attachments
		menuRow("ctx-files-"+tab.ID, icons.paperclip, a.t("chat.contextFiles"), "", false, func() {
			a.closeComposerContextMenu()
			a.focusPane(pane)
			a.openAttachmentPickerForTab(tab)
		})
		menuRow("ctx-folders-"+tab.ID, icons.folder, a.t("chat.contextFolders"), "", false, func() {
			a.closeComposerContextMenu()
			a.focusPane(pane)
			a.openFolderAttachmentPickerForTab(tab)
		})
		if canGitDiff {
			quoted := slices.Contains(tab.QuotedRefs, "git-diff")
			menuRow("ctx-gitdiff-"+tab.ID, icons.branch, a.t("chat.contextGitDiff"), "@git-diff", quoted, func() {
				a.closeComposerContextMenu()
				a.focusPane(pane)
				a.addQuoteRefToTab(tab, "git-diff")
				a.markChat()
			})
		}

		components.MenuDivider(pal)

		// Group 2: Prompt directives
		menuRow("ctx-mention-"+tab.ID, icons.atSign, a.t("chat.contextMention"), "", false, func() {
			a.closeComposerContextMenu()
			a.triggerComposerMention(pane, tab, t, targetArea)
		})
		menuRow("ctx-actions-"+tab.ID, icons.slashSquare, a.t("chat.contextActions"), "", false, func() {
			a.closeComposerContextMenu()
			a.triggerComposerSlashAction(pane, tab, t, targetArea)
		})

		components.MenuDivider(pal)

		// Group 3: Built-in tools & plugin context
		menuRow("ctx-browser-"+tab.ID, icons.globe, a.t("chat.contextBrowser"), "", a.hasRightPanelKind(RightPanelBrowser), func() {
			a.closeComposerContextMenu()
			a.focusPane(pane)
			a.OpenRightPanel(RightPanelBrowser)
			a.Sync()
		})

		ui.Row().Key("ctx-mcp-row-"+tab.ID).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(2)).Children(func() {
			mainBtn := ui.ButtonBase().Key("ctx-mcp-"+tab.ID).Label(pluginTarget.Label).Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Padding(7, 8, 7, 10),
				s.Radius(8),
				s.Justify(s.Start),
				s.Align(s.Center),
				s.Gap(10),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.PressScale(0.985),
				components.HoverTransition,
			).OnClick(func() {
				a.closeComposerContextMenu()
				a.focusPane(pane)
				if pluginTarget.OnOpen != nil {
					pluginTarget.OnOpen()
				}
			})
			mainBtn.Children(func() {
				ui.Icon(icons.plugin).Style(s.FontSize(15), s.TextColor(pal.TextSecondary), s.NoShrink(true))
				ui.Text(pluginTarget.Label).Style(
					s.FontSize(13),
					s.FontWeight(components.WeightRegular),
					s.TextColor(pal.Text),
					s.SingleLine(true),
					s.Grow(1),
					s.MinWidth(0),
				)
			})

			actionBtn := ui.ButtonBase().Key("ctx-mcp-manage-"+tab.ID).Label(pluginTarget.ActionLabel).Style(
				s.Padding(5, 8),
				s.Radius(7),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(pal.SurfaceHover)),
				components.PressScale(0.97),
				components.HoverTransition,
			).OnClick(func() {
				a.closeComposerContextMenu()
				a.focusPane(pane)
				if pluginTarget.OnManage != nil {
					pluginTarget.OnManage()
				}
			})
			actionBtn.Children(func() {
				ui.Text(pluginTarget.ActionLabel).Style(
					s.FontSize(12.5),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.Link),
					s.SingleLine(true),
				)
			})
		})
	})
}

package mycodeui

import (
	"slices"

	"mycode/internal/agent"
	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type browserPreviewRef struct{ thread, message, first, scope string }

// Look back only inside this contiguous run. Navigation, switching tabs and
// privacy barriers invalidate the old page, even when no new image arrived.
func browserCardFrame(items []*ToolCallItem) string {
	for i := len(items) - 1; i >= 0; i-- {
		b := items[i].Browser
		if b == nil || b.Paused {
			break
		}
		if b.Frame != "" {
			return b.Frame
		}
		if b.Action == "open" || b.Action == "tabs" {
			break
		}
	}
	return ""
}

func (a *App) browserFramePreview(frame string) *rightPreviewState {
	ps := &rightPreviewState{Kind: PreviewKindImage, ShowPreview: true, LoadErr: a.t("browser.unavailable")}
	if path := agent.BrowserFramePath(frame); path != "" {
		e := a.loadCachedImage(path)
		trackRev(&e.previewRev)
		ps.ImageSrc, ps.ImageW, ps.ImageH = e.src, e.w, e.h
		if !e.done {
			ps.LoadErr = a.t("image.loading")
		}
	}
	return ps
}

func (a *App) renderBrowserCard(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, m *Message, items []*ToolCallItem, live bool) {
	first, last := items[0], items[len(items)-1]
	if first.Browser == nil || last.Browser == nil {
		return
	}
	key := "browser-op-" + pane.ID + "-" + tab.ID + "-" + m.ID + "-" + first.ID
	ref := browserPreviewRef{t.ID, m.ID, first.ID, first.Browser.Scope}
	running := slices.ContainsFunc(items, func(it *ToolCallItem) bool { return it.Running })
	status, tint := "browser.done", pal.TextSecondary
	switch {
	case last.Failed:
		status, tint = "browser.failed", pal.Danger
	case last.Browser.Paused:
		status = "browser.paused"
	case running:
		status, tint = "browser.live", pal.Success
	}
	expanded := live || running
	if first.groupOpen != nil {
		expanded = *first.groupOpen
	}
	frame := browserCardFrame(items)
	title := first.Browser.Title
	if title == "" || last.Browser.Paused {
		title = a.t("browser.title")
	}
	components.Card(pal).Key(key).Style(s.MaxWidth(440), s.Overflow(s.Clip), s.Radius(14)).Children(func() {
		ui.Row().Role(ui.RoleButton).Key(key+"-toggle").Label(a.t("browser.title")).
			Style(s.Width(s.Fill), s.Padding(11, 13), s.Align(s.Center), s.Gap(10), s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.SurfaceMuted))).
			OnClick(func() { open := !expanded; first.groupOpen = &open; a.markChatDisclosure(pane) }).Children(func() {
			ui.Icon(icons.globe).Style(s.FontSize(18), s.TextColor(tint), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Text(title).Style(s.TextColor(pal.Text), s.FontSize(13), s.FontWeight(components.WeightMedium), s.SingleLine(true))
				ui.Text(a.t(status)).Style(s.TextColor(tint), s.FontSize(12), s.SingleLine(true))
			})
			components.AnimatedChevron(icons.chevronR, expanded, 12, pal.TextMuted)
		})
		if !expanded {
			return
		}
		if frame != "" {
			ui.Dynamic(func() {
				ps := a.browserFramePreview(frame)
				if ps.ImageSrc != nil && ps.ImageH > 0 {
					ui.Box().Style(s.Width(s.Fill), s.Padding(0, 10, 9, 10)).Children(func() {
						ui.Box().Style(s.Width(s.Fill), s.Background(pal.SurfaceMuted), s.Radius(9), s.Overflow(s.Clip)).Children(func() {
							ui.Image(func() ui.ImageSource { return ps.ImageSrc }).Fit(ui.Contain).Key(key+"-image").Label(a.t("browser.enlarge")).
								Style(s.Width(s.Fill), s.Height(s.Auto), s.AspectRatio(ps.ImageW/ps.ImageH), s.MaxHeight(255), s.Cursor(s.CursorPointer)).
								OnClick(func() { a.openBrowserFramePanel(ref) })
						})
					})
				} else {
					ui.Text(ps.LoadErr).Style(s.Padding(0, 13, 10, 13), s.TextColor(pal.TextMuted), s.FontSize(12))
				}
			})
		}
		if frame == "" && !last.Browser.Paused && !running {
			ui.Text(a.t("browser.noFrame")).Style(s.Padding(0, 13, 10, 13), s.TextColor(pal.TextMuted), s.FontSize(12))
		}
		if !last.Browser.Paused {
			ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Padding(0, 13, 10, 13), s.Align(s.Center)).Children(func() {
				ui.Icon(icons.workStatus).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				ui.Text(a.t("browser."+last.Browser.Action)).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(pal.TextSecondary), s.FontSize(12))
				if len(items) > 1 {
					ui.Text(a.tf("browser.steps", map[string]any{"count": len(items)})).Style(s.TextColor(pal.TextMuted), s.FontSize(12))
				}
			})
		}
	})
}

func (a *App) openBrowserFramePanel(ref browserPreviewRef) {
	a.syncRightPanelSessionScope()
	for _, tab := range a.RightPanel.Tabs {
		if tab.Activity != nil && *tab.Activity == ref {
			a.activateRightPanelTab(tab.ID)
			return
		}
	}
	tab := &RightPanelTab{ID: a.nextRightPanelTabID(RightPanelPreview), Kind: RightPanelPreview, Activity: &ref}
	a.RightPanel.Tabs = append(a.RightPanel.Tabs, tab)
	a.activateRightPanelTab(tab.ID)
}

// Resolve by turn + first tool on every update so a live side preview follows
// new frames, but never jumps to another run or re-opens a visited URL.
func (a *App) renderBrowserFramePanel(pal components.Palette, tab *RightPanelTab) {
	ui.Dynamic(func() {
		_ = a.sig.chatRev.Get()
		_ = a.sig.locale.Get()
		ref := tab.Activity
		ps := a.browserFramePreview("")
		if th := a.activeThread(); th != nil && th.ID == ref.thread {
			a.trackChat(&th.turnRev)
			for _, m := range th.Messages {
				if m.ID != ref.message {
					continue
				}
				a.trackChat(&m.activityRev)
				for _, g := range m.activityGroups(replyProse{before: m.Text}, a.HideHookOutput) {
					if len(g.items) == 0 || g.items[0].ID != ref.first || g.items[0].Browser == nil || g.items[0].Browser.Scope != ref.scope {
						continue
					}
					ps = a.browserFramePreview(browserCardFrame(g.items))
					if g.items[len(g.items)-1].Browser.Paused {
						ps.LoadErr = a.t("browser.paused")
					}
					break
				}
				break
			}
		}
		a.renderRightPreviewMedia(pal, tab, ps)
	})
}

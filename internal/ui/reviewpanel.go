package mycodeui

import (
	"slices"
	"strings"

	"mycode/internal/components"
	"mycode/internal/config"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type reviewPanelState struct {
	expanded bool
	revision int
	open     *ui.Signal[bool]
	draft    *ui.Signal[string]
	threadID string
	anchor   config.SavedReviewAnchor
	jump     *reviewJump
}

type reviewJump struct {
	threadID string
	path     string
	lines    editor.DiffLineRange
}

func (a *App) renderReviewModal(pal components.Palette) {
	if a.review.open == nil {
		a.review.open = ui.NewSignal(false)
		a.review.draft = ui.NewSignal("")
	}
	components.Modal(pal, a.review.open, 420, a.t("review.add"), func() {
		anchor := a.review.anchor
		selected := editor.DiffLineRange{Start: anchor.Start, End: anchor.End}
		if anchor.Old {
			selected.Side = editor.DiffOld
		} else {
			selected.Side = editor.DiffNew
		}
		ui.Text(a.reviewLocationLabel(anchor.Path, selected)).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.Font(pal.EffectiveMonoFont()))
		ui.TextAreaBase(a.review.draft).Placeholder(a.t("review.placeholder")).Lines(3, 7).Key("review-input").Style(
			s.Width(s.Fill), s.Padding(10), s.FontSize(13), s.TextColor(pal.Text), s.PlaceholderColor(pal.TextMuted),
			s.Background(pal.Background), s.BorderWidth(1), s.BorderColor(pal.Border), s.Radius(components.RadiusControl),
		)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			components.SecondaryButton(pal, a.t("rename.cancel"), nil).OnClick(func() { a.review.open.Set(false) })
			components.PrimaryButton(pal, a.t("review.save"), nil).Key("review-save").
				Disabled(func() bool { return strings.TrimSpace(a.review.draft.Get()) == "" }).OnClick(a.saveReviewNote)
		})
	})
}

func (a *App) openReviewNote(t *Thread, f *DiffFile, lines editor.DiffLineRange) {
	anchor, ok := captureReviewAnchor(f, lines)
	if !ok || a.activeThread() != t {
		return
	}
	a.review.threadID, a.review.anchor = t.ID, anchor
	a.review.draft.Set("")
	a.review.open.Set(true)
}

func (a *App) saveReviewNote() {
	t := a.threadByID(a.review.threadID)
	text := strings.TrimSpace(a.review.draft.Peek())
	if t == nil || text == "" {
		return
	}
	t.ReviewNotes = append(t.ReviewNotes, config.SavedReviewNote{ID: a.nextID("review"), Anchor: a.review.anchor, Text: text})
	a.review.open.Set(false)
	a.review.expanded = true
	a.updateReviewNotes()
}

func (a *App) updateReviewNotes() {
	a.review.revision++
	a.savePreferences()
	a.markDiff()
}

func (a *App) bindReviewDiff(pal components.Palette, t *Thread, f *DiffFile, diff *editor.DiffState) {
	diff.OnGutterButton = func(line editor.DiffLineRange) {
		if picked, ok := diff.SelectedLines(); ok && picked.Side == line.Side && picked.Start <= line.Start && line.Start <= picked.End {
			line = picked
		}
		a.openReviewNote(t, f, line)
	}
	notes := make(map[string]config.SavedReviewNote)
	for _, note := range t.ReviewNotes {
		if note.Resolved {
			continue
		}
		if r, ok := reviewLocation(note.Anchor, f); ok {
			diff.Annotations = append(diff.Annotations, editor.DiffAnnotation{Side: r.Side, Line: r.End, Height: 28, Key: note.ID})
			notes[note.ID] = note
		}
	}
	diff.RenderAnnotation = func(annotation editor.DiffAnnotation) {
		note := notes[annotation.Key.(string)]
		ui.Row().Style(s.Height(28), s.Width(s.Fill), s.Gap(7), s.Padding(0, 8), s.Align(s.Center), s.Background(pal.SurfaceMuted)).Children(func() {
			ui.Icon(icons.chatIcon).Style(s.FontSize(12), s.TextColor(pal.TextMuted), s.NoShrink(true))
			ui.Text(note.Text).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true))
		})
	}
	if jump := a.review.jump; jump != nil && jump.threadID == t.ID && jump.path == cleanRelPath(f.Path) {
		c := ui.Current()
		diff.OnView = func() {
			if a.review.jump != jump {
				return
			}
			a.review.jump = nil
			c.Post(func() {
				if a.activeDiffPanelFile() == f && f.PanelDiff == diff {
					diff.SetSelectedLines(jump.lines, true)
					diff.SetScrollY(diff.LineTop(jump.lines.Side, jump.lines.Start) - 24)
				}
			})
		}
	}
}

func (a *App) reviewFiles(t *Thread) []*DiffFile {
	if preview := a.activePreviewFile(); preview != nil && findDiffFileIndex(t.Files, preview.Path) < 0 {
		return append(slices.Clone(t.Files), preview)
	}
	return t.Files
}

func (a *App) renderReviewPanel(pal components.Palette) {
	ui.Dynamic(func() {
		a.sig.diffRev.Get()
		a.sig.diffFileKey.Get()
		a.sig.tabsRev.Get()
		t, f := a.activeThread(), a.activeDiffPanelFile()
		if t == nil {
			return
		}
		canSelect := f != nil && f.PanelDiff != nil && !a.isShowingMarkdownPreview(t, f)
		collaborate := a.threadHasGitDiffs(t) && a.activeTab() != nil && a.activeTab().ViewMode == 0
		if !canSelect && len(t.ReviewNotes) == 0 && !collaborate {
			return
		}
		unresolved := 0
		for _, note := range t.ReviewNotes {
			if !note.Resolved {
				unresolved++
			}
		}
		ui.Row().Key("review-toolbar").Style(s.Align(s.Center), s.Gap(4), s.Padding(4, 8), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle)).Children(func() {
			if canSelect {
				components.GhostButton(pal, a.t("review.add"), icons.chatIcon, pal.Text, false).Key("review-add").OnClick(func() {
					if r, ok := f.PanelDiff.SelectedLines(); ok {
						a.openReviewNote(t, f, r)
					} else {
						a.toast(a.t("review.selectLines"))
					}
				})
			}
			if len(t.ReviewNotes) > 0 {
				components.GhostButton(pal, a.tf("review.notes", map[string]any{"count": len(t.ReviewNotes)}), nil, pal.Text, a.review.expanded).
					Key("review-toggle").OnClick(func() { a.review.expanded = !a.review.expanded; a.markDiff() })
			}
			if collaborate && len(t.ReviewNotes) == 0 {
				ui.Spacer()
				a.renderHandoffActions(pal, t)
			}
			if unresolved > 0 {
				ui.Box().Style(s.Grow(1))
				tab := a.activeTab()
				copyOnly := tab == nil || tab.ViewMode == 1
				label := a.t("review.send")
				icon := icons.send
				if copyOnly {
					label, icon = a.t("review.copy"), icons.copyIcon
				}
				components.GhostButton(pal, label, icon, pal.Text, false).Key("review-send").OnClick(func() { a.sendReviewNotes(t, tab, copyOnly) })
			}
		})
		if collaborate {
			if len(t.ReviewNotes) > 0 {
				ui.Row().Style(s.Gap(4), s.Padding(4, 8), s.Align(s.Center)).Children(func() { a.renderHandoffActions(pal, t) })
			}
			if f := a.handoff; f != nil && f.kind != handoffContinue && f.src == t {
				a.renderHandoffPanel(pal, f)
			}
		}
		if a.review.expanded && len(t.ReviewNotes) > 0 {
			a.renderReviewNotes(pal, t, f)
		}
	})
}

func (a *App) reviewLocationLabel(path string, r editor.DiffLineRange) string {
	side := a.t("review.new")
	if r.Side == editor.DiffOld {
		side = a.t("review.old")
	}
	return reviewLineLabel(path, r) + " · " + side
}

func (a *App) renderReviewNotes(pal components.Palette, t *Thread, f *DiffFile) {
	files := a.reviewFiles(t)
	ui.ScrollView().Key("review-notes").Style(s.Width(s.Fill), s.MaxHeight(130), s.NoShrink(true), s.Background(pal.Stage)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(6, 8), s.Gap(5)).Children(func() {
			for index, note := range t.ReviewNotes {
				r, anchored := locateReviewNote(note, files)
				label := note.Anchor.Path
				if anchored {
					label = a.reviewLocationLabel(note.Anchor.Path, r)
				}
				components.Inset(pal).Key("review-note-"+note.ID).Style(s.Padding(5, 8), s.Gap(3)).Children(func() {
					ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
						components.GhostButton(pal, label, nil, pal.TextSecondary, false).Style(s.Grow(1), s.MinWidth(0), s.Justify(s.Start)).OnClick(func() {
							a.openReviewLocation(t, note.Anchor.Path, r, anchored)
						})
						resolve := a.t("review.resolve")
						var icon = icons.check
						if note.Resolved {
							resolve, icon = a.t("review.reopen"), icons.refresh
						}
						components.IconButton(pal, resolve, icon, false).Key("review-resolve-" + note.ID).OnClick(func() {
							t.ReviewNotes[index].Resolved = !note.Resolved
							a.updateReviewNotes()
						})
						components.IconButton(pal, a.t("review.remove"), icons.closeX, false).Key("review-remove-" + note.ID).OnClick(func() {
							t.ReviewNotes = slices.Delete(t.ReviewNotes, index, index+1)
							a.updateReviewNotes()
						})
					})
					ui.Text(note.Text).Style(s.FontSize(12), s.TextColor(pal.TextSecondary))
					if note.Resolved {
						ui.Text(a.t("review.resolved")).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
					} else if !anchored {
						ui.Text(a.t("review.stale")).Style(s.FontSize(11), s.TextColor(pal.Warning))
						if f != nil && cleanRelPath(f.Path) == note.Anchor.Path && !a.isShowingMarkdownPreview(t, f) {
							components.GhostButton(pal, a.t("review.reattach"), nil, pal.Text, false).Key("review-reattach-" + note.ID).OnClick(func() {
								a.reattachReviewNote(t, f, index)
							})
						}
					}
				})
			}
		})
	})
}

func (a *App) openReviewLocation(t *Thread, path string, r editor.DiffLineRange, anchored bool) {
	if anchored {
		a.review.jump = &reviewJump{threadID: t.ID, path: path, lines: r}
		a.review.revision++
	} else {
		a.review.jump = nil
	}
	if idx := findDiffFileIndex(t.Files, path); idx >= 0 {
		a.clearPreviewFile()
		a.ActiveFileIdx = idx
	} else if current := a.activeDiffPanelFile(); current == nil || cleanRelPath(current.Path) != path {
		a.openToolFileInRightPanelAsync(t, toolFileRef{RelPath: path})
		return
	}
	a.setMarkdownPreview(t, a.activeDiffPanelFile(), false)
	a.markDiff()
}

func (a *App) reattachReviewNote(t *Thread, f *DiffFile, index int) {
	if f.PanelDiff == nil {
		return
	}
	if r, ok := f.PanelDiff.SelectedLines(); ok {
		if anchor, ok := captureReviewAnchor(f, r); ok {
			t.ReviewNotes[index].Anchor = anchor
			a.updateReviewNotes()
			return
		}
	}
	a.toast(a.t("review.selectLines"))
}

func (a *App) sendReviewNotes(t *Thread, tab *ChatTab, copyOnly bool) {
	prompt, stale := buildReviewPrompt(a.t("review.prompt"), t.ReviewNotes, a.reviewFiles(t))
	if stale > 0 {
		a.review.expanded = true
		a.toast(a.t("review.staleBatch"))
		a.markDiff()
		return
	}
	if prompt == "" {
		return
	}
	if copyOnly {
		a.writeClipboardText(prompt)
		a.toast(a.t("review.copied"))
		return
	}
	if a.isRemovingWorktree(t) || !a.checkAgentCLI(t.Provider) {
		return
	}
	if t.Status == StatusWaiting {
		a.toast(a.t("review.agentWaiting"))
		return
	}
	a.sendOrQueuePrompt(tab, t, prompt, nil, nil)
	a.Sync()
}

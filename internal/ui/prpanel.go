package mycodeui

import (
	"fmt"
	"slices"

	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/git"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func prStatusKey(entry *prEntry) string {
	switch {
	case entry == nil:
		return "pr.details"
	case entry.err != nil:
		return "pr.unavailable"
	case entry.pr.State == "":
		return "pr.loading"
	case entry.pr.State == "MERGED":
		return "pr.merged"
	case entry.pr.State == "CLOSED":
		return "pr.closed"
	case entry.pr.CI == git.CheckFailed:
		return "pr.failed"
	case entry.pr.ReviewDecision == "CHANGES_REQUESTED":
		return "pr.changesRequested"
	case entry.pr.CI == git.CheckPending:
		return "pr.pending"
	case entry.pr.IsDraft:
		return "pr.draft"
	case entry.pr.ReviewDecision == "REVIEW_REQUIRED":
		return "pr.reviewRequired"
	case entry.pr.CI == git.CheckPassed:
		return "pr.passed"
	case entry.pr.ReviewDecision == "APPROVED":
		return "pr.approved"
	default:
		return "pr.open"
	}
}

func prStyle(pal components.Palette, key string) (*ui.SVG, s.Color) {
	switch key {
	case "pr.failed":
		return icons.alertCircle, pal.Danger
	case "pr.changesRequested":
		return icons.chatIcon, pal.Warning
	case "pr.unavailable":
		return icons.info, pal.TextMuted
	case "pr.pending", "pr.loading":
		return icons.ellipsis, pal.Warning
	case "pr.reviewRequired":
		return icons.listChecks, pal.Warning
	case "pr.passed", "pr.approved":
		return icons.check, pal.Success
	case "pr.merged":
		return icons.branch, pal.Success
	case "pr.closed":
		return icons.closeX, pal.TextMuted
	case "pr.skipped":
		return icons.minus, pal.TextMuted
	case "pr.draft":
		return icons.edit, pal.TextMuted
	default:
		return icons.pullRequest, pal.Link
	}
}

func (a *App) renderPRStatus(pal components.Palette, prefix string, t *Thread, pr *PRBadge, key string) {
	if _, _, ok := git.ParseGitHubPR(pr.URL); !ok {
		return
	}
	icon, fg := prStyle(pal, key)
	label := a.t(key)
	ui.ButtonBase().Key(prefix+"pr-status-"+t.ID).Label(label).Tooltip("#"+pr.Number+" · "+label).
		Style(s.Width(18), s.Height(18), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
			s.Background(fg.Alpha(.10)), s.Hover(s.Background(fg.Alpha(.18))), components.HoverTransition).
		OnClick(func() { a.openPRPanel(t, pr.URL) }).Children(func() {
		ui.Icon(icon).Style(s.FontSize(12), s.TextColor(fg))
	})
}

func (a *App) renderPRPanel(pal components.Palette) {
	bar := ui.Current().TitleBar()
	ui.Column().Key("pr-panel").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Surface), components.SidePanelRightTransition).Children(func() {
		ui.Dynamic(func() {
			a.sig.diffRev.Get()
			p := a.prs.panel
			if p == nil {
				return
			}
			t := a.threadByID(p.threadID)
			if t == nil {
				return
			}
			slug, num, _ := git.ParseGitHubPR(p.url)
			entry := a.prs.entries[p.url]
			ui.Row().DragWindow().Style(s.Height(func() s.Length { return s.Px(max(float32(40), bar.Get().Height)) }),
				s.Padding(func() s.Edges { return s.Pad(0, max(float32(12), bar.Get().Right+8), 0, 14) }), s.Gap(4), s.Align(s.Center), s.NoShrink(true),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.BorderSubtle)).Children(func() {
				ui.Icon(icons.github).Style(s.FontSize(15), s.TextColor(pal.Text))
				ui.Text(slug).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				components.GhostButton(pal, "#"+num, icons.external, pal.Link, false).Key("pr-open").OnClick(func() { a.openExternalURL(p.url) })
				if entry != nil && entry.cancel != nil {
					ui.Spinner().Style(s.FontSize(14), s.TextColor(pal.TextMuted))
				} else {
					components.IconButton(pal, a.t("pr.refresh"), icons.refresh, false).Key("pr-refresh").OnClick(func() { a.refreshPR(p.url); a.markDiff() })
				}
				components.IconButton(pal, a.t("pr.close"), icons.closeX, false).Key("pr-close").OnClick(func() { a.ShowDiff = false; a.clearPreviewFile(); a.markDiff() })
			})
			if entry == nil || entry.err != nil || entry.pr.State == "" {
				key := "pr.loading"
				if entry != nil && entry.err != nil {
					key = "pr.loadError"
				}
				ui.Text(a.t(key)).Style(s.Width(s.Fill), s.Padding(16), s.FontSize(13), s.TextColor(pal.TextSecondary))
				return
			}
			pr := entry.pr
			ui.ScrollView().Key("pr-scroll-"+p.url).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(12)).Children(func() {
					a.renderPRSummary(pal, pr)
					a.renderPRChecks(pal, p, pr)
					a.renderPRComments(pal, pr)
					if pr.Partial {
						ui.Text(a.t("pr.partial")).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(pal.TextMuted))
					}
				})
			})
			a.renderPRActions(pal, p, t, pr)
		})
	})
}

func (a *App) renderPRSummary(pal components.Palette, pr git.PullRequest) {
	ui.Text(pr.Title).Style(s.Width(s.Fill), s.FontSize(15), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
	ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
		key := "pr.open"
		switch {
		case pr.State == "MERGED":
			key = "pr.merged"
		case pr.State == "CLOSED":
			key = "pr.closed"
		case pr.IsDraft:
			key = "pr.draft"
		}
		icon, fg := prStyle(pal, key)
		components.StatusPill(fg.Alpha(.1), fg, icon, false, a.t(key))
		review := map[string]string{"APPROVED": "pr.approved", "REVIEW_REQUIRED": "pr.reviewRequired", "CHANGES_REQUESTED": "pr.changesRequested"}[pr.ReviewDecision]
		if review != "" && pr.State == "OPEN" {
			_, color := prStyle(pal, review)
			ui.Text(a.t(review)).Style(s.FontSize(12), s.TextColor(color))
		}
	})
	if pr.HeadRefName != "" {
		ui.Text(pr.HeadRefName+" · "+pr.HeadRefOID[:min(7, len(pr.HeadRefOID))]).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.MinWidth(0))
	}
}

func (a *App) renderPRComments(pal components.Palette, pr git.PullRequest) {
	ui.Text(a.tf("pr.comments", map[string]any{"count": len(pr.Comments)})).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
	for i, c := range pr.Comments {
		components.Card(pal).Key(fmt.Sprintf("pr-comment-%s-%d", c.URL, i)).Style(s.Padding(12), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text(prLocation(c)).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				if c.Outdated {
					components.Badge(pal.SurfaceMuted, pal.TextMuted, a.t("pr.outdated"))
				}
				if c.URL != "" {
					components.IconButton(pal, a.t("pr.openLink"), icons.external, false).OnClick(func() { a.openExternalURL(c.URL) })
				}
			})
			ui.Text(truncateRunes(c.Body, 1200)).Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(pal.Text))
		})
	}
}

func (a *App) renderPRActions(pal components.Palette, p *prPanel, t *Thread, pr git.PullRequest) {
	if !a.prMatchesWorkspace(t, p.url, pr) {
		return
	}
	canFix := pr.CI == git.CheckFailed || slices.ContainsFunc(pr.Comments, func(c git.PRComment) bool { return !c.Outdated })
	if (pr.State == "OPEN" && canFix) || (pr.State == "MERGED" && t.isWorktree()) {
		ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.Justify(s.End), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.BorderSubtle)).Children(func() {
			if pr.State == "MERGED" {
				components.SecondaryButton(pal, a.t("pr.cleanup"), icons.trash).Key("pr-cleanup").OnClick(func() { a.requestDeleteWorktree(t); a.markOverlays() })
				return
			}
			label, icon := a.t("pr.fix"), icons.wrench
			if tab := a.activeTab(); tab != nil && tab.ViewMode == 1 {
				label, icon = a.t("review.copy"), icons.copyIcon
			}
			components.PrimaryButton(pal, label, icon).Key("pr-fix").OnClick(func() { a.fixPR(p) })
		})
	}
}

func (a *App) renderPRChecks(pal components.Palette, p *prPanel, pr git.PullRequest) {
	ui.Text(a.tf("pr.checks", map[string]any{"count": len(pr.Checks)})).Style(s.FontSize(13), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
	if len(pr.Checks) == 0 {
		ui.Text(a.t("pr.noChecks")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
		return
	}
	seen := make(map[string]bool)
	components.Card(pal).Style(s.Padding(4, 12)).Children(func() {
		for i, c := range pr.Checks {
			ui.Column().Key(fmt.Sprintf("pr-check-%s-%s-%d", c.RunID, c.Name, i)).Style(s.Width(s.Fill), s.Gap(4), s.Padding(6, 0)).Children(func() {
				key := "pr." + string(c.State)
				icon, fg := prStyle(pal, key)
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.MinHeight(28)).Children(func() {
					ui.Icon(icon).Style(s.FontSize(14), s.TextColor(fg))
					ui.Text(c.Name).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(12), s.TextColor(pal.Text)).Tooltip(c.Name)
					ui.Text(a.t(key)).Style(s.FontSize(11), s.TextColor(fg), s.SingleLine(true))
					if c.URL != "" {
						components.IconButton(pal, a.t("pr.openLink"), icons.external, false).OnClick(func() { a.openExternalURL(c.URL) })
					}
				})
				if c.State != git.CheckFailed || c.RunID == "" || seen[c.RunID] {
					return
				}
				seen[c.RunID] = true
				a.renderPRWorkflow(pal, p, c.RunID, pr.State == "OPEN")
			})
		}
	})
}

func (a *App) renderPRWorkflow(pal components.Palette, p *prPanel, id string, open bool) {
	ui.Row().Style(s.Align(s.Center), s.Wrap(true), s.Gap(4)).Children(func() {
		components.GhostButton(pal, a.t("pr.logs"), icons.listChecks, pal.TextSecondary, false).Key("pr-log-" + id).Disabled(p.cancel != nil).OnClick(func() {
			if p.runID == id && p.log != "" {
				p.resetRun()
				a.markDiff()
				return
			}
			a.prWorkflow(p, id, false)
		})
		if open {
			label := a.t("pr.rerun")
			if p.confirmRun == id {
				label = a.t("pr.confirmRerun")
			}
			components.GhostButton(pal, label, icons.refresh, pal.TextSecondary, false).Key("pr-rerun-" + id).Disabled(p.cancel != nil).OnClick(func() { a.prWorkflow(p, id, true) })
		}
	})
	if p.runID != id {
		return
	}
	switch {
	case p.cancel != nil:
		ui.Spinner().Style(s.FontSize(13), s.TextColor(pal.TextMuted))
	case p.notice != "":
		ui.Text(a.t(p.notice)).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(pal.TextSecondary))
	case p.log != "":
		components.Inset(pal).Style(s.Padding(10)).Children(func() {
			ui.ScrollView().Key("pr-log-view-"+id).Style(s.Width(s.Fill), s.MaxHeight(180)).Children(func() {
				ui.Text(p.log).Style(s.Width(s.Fill), s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextSecondary))
			})
		})
	}
}

func (a *App) ciStatus(check config.SavedCI) string {
	if check.Result == string(git.CheckFailed) {
		return a.t("pr.ciFailed")
	}
	return a.t("pr.ciPassed")
}

func (a *App) ciLabel(check config.SavedCI) string {
	_, number, _ := git.ParseGitHubPR(check.URL)
	return a.ciStatus(check) + " · #" + number + " · " + check.Head[:min(7, len(check.Head))]
}

func (a *App) renderCIResults(pal components.Palette, pane *ChatPane, th *Thread, m *Message) {
	if !slices.ContainsFunc(m.CI, func(check config.SavedCI) bool { return check.Result != "" }) {
		return
	}
	// Reserve space for the duration and disclosure arrow when several pushes
	// share a turn in a narrow split pane.
	ui.Row().Style(s.Wrap(true), s.MaxWidth(s.Percent(62)), s.MinWidth(0), s.Justify(s.End), s.Gap(4)).Children(func() {
		for _, check := range m.CI {
			_, number, ok := git.ParseGitHubPR(check.URL)
			if !ok || check.Result == "" {
				continue
			}
			label := a.ciLabel(check)
			icon, fg := prStyle(pal, "pr."+check.Result)
			ui.ButtonBase().Key("ci-"+pane.ID+"-"+m.ID+"-"+check.URL+"-"+check.Head).
				Label(label).Tooltip(label).
				Style(s.MinWidth(0), s.Gap(6), s.Align(s.Center), s.Padding(3, 6), s.Radius(6),
					s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.SurfaceHover)), components.HoverTransition).
				OnClick(func() {
					entry := a.prs.entries[check.URL]
					if badge := a.currentPR(th); badge != nil && badge.URL == check.URL && entry != nil && entry.pr.HeadRefOID == check.Head {
						a.openPRPanel(th, check.URL)
					} else {
						a.openExternalURL(check.URL + "/checks?sha=" + check.Head)
					}
				}).Children(func() {
				ui.Icon(icon).Style(s.FontSize(12), s.TextColor(fg), s.NoShrink(true))
				ui.Text(a.ciStatus(check)).Style(s.FontSize(11), s.TextColor(pal.TextSecondary), s.SingleLine(true), s.NoShrink(true))
				ref := "#" + number + " · " + check.Head[:min(7, len(check.Head))]
				ui.Text(ref).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(11), s.TextColor(pal.TextMuted), s.SingleLine(true), s.MinWidth(0))
			})
		}
	})
}

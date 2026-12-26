package mycodeui

import (
	"context"
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"mycode/internal/components"
	"mycode/internal/core"
	"mycode/internal/turnreview"
)

type turnReviewDialog struct {
	open                  *ui.Signal[bool]
	check                 *ui.Signal[string]
	source                *Thread
	page                  core.ReviewPage
	index                 int
	seq                   uint64
	preview, busy, failed bool
}

func (f *turnReviewDialog) row() *turnreview.Review {
	if f.index < 0 || f.index >= len(f.page.Turns) {
		return nil
	}
	return &f.page.Turns[f.index]
}
func (a *App) openTurnReviews(t *Thread, run string) {
	f := &a.turnReview
	if f.open == nil {
		f.open = ui.NewSignal(false)
	}
	*f = turnReviewDialog{source: t, open: f.open, check: ui.NewSignal(""), seq: f.seq}
	f.open.Set(true)
	a.fetchTurnReview(core.ReviewCommand{Action: "list", RunID: run})
}

func (a *App) fetchTurnReview(command core.ReviewCommand) {
	f := &a.turnReview
	if f.busy || f.source == nil {
		return
	}
	f.busy = true
	f.failed = false
	f.seq++
	seq, sourceID, profile := f.seq, f.source.ID, a.PrefsPath
	a.markOverlays()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		host := &desktopRemoteAdapter{app: a}
		page, err := core.ReviewTurn(ctx, host, sourceID, command)
		a.runOnUI(func() {
			if f.seq != seq || a.PrefsPath != profile || !f.open.Peek() {
				return
			}
			f.busy = false
			defer a.markOverlays()
			if err != nil {
				f.failed = true
				f.preview = false
				return
			}
			if page.NewThread != "" {
				f.open.Set(false)
				a.selectThread(page.NewThread)
				if tab := a.activeTab(); tab != nil && tab.ThreadID == page.NewThread && tab.ensureComposerSig().Peek() == "" {
					tab.ComposerInput = page.Summary
					tab.ensureComposerSig().Set(page.Summary)
				}
				a.Sync()
				return
			}
			f.page = page
			f.check.Set(page.Tracking.Check)
			f.index = 0
			f.preview = command.Action == "preview"
			if command.RunID != "" {
				for i, row := range page.Turns {
					if row.RunID == command.RunID {
						f.index = i
						if command.Action == "list" && row.Available {
							a.fetchTurnReview(core.ReviewCommand{Action: "preview", RunID: row.RunID, Version: row.Before})
						}
						return
					}
				}
				f.index = -1
			}
		})
	}()
}

func (a *App) renderTurnReviewDialog(p components.Palette) {
	f := &a.turnReview
	if f.open == nil {
		f.open = ui.NewSignal(false)
	}
	components.Modal(p, f.open, 540, "", func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			if f.source == nil {
				return
			}
			label := func(k string) string { return a.t("turnReview." + k) }
			text := func(value string) {
				ui.Text(value).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(p.TextSecondary))
			}
			action := func(key string, fn func()) {
				components.GhostButton(p, label(key), nil, p.Link, false).Key("turn-review-" + key).Disabled(func() bool { return f.busy }).OnClick(fn)
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(label("title")).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.TextColor(p.Text))
				ui.Text(f.source.displayTitle()).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(p.TextMuted), s.FontSize(12))
				action("refresh", func() { a.fetchTurnReview(core.ReviewCommand{Action: "list"}) })
			})
			components.Divider(p)
			if f.failed {
				text(label("error"))
			}
			if f.busy {
				text("…")
				return
			}
			row := f.row()
			if f.preview && row != nil {
				text(row.Branch + "  ·  " + row.Head)
				ui.ScrollView().Key("review-before-"+row.RunID).Style(s.Width(s.Fill), s.MaxHeight(300), s.Padding(10), s.Radius(9), s.Background(p.SurfaceMuted)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						for _, file := range row.Files {
							text(file.Kind + "  " + file.Path)
						}
						if len(row.Skipped) > 0 {
							text(label("skip"))
						}
						for _, file := range row.Skipped {
							text(file.Kind + "  " + file.Path)
						}
						if f.page.Code != "" {
							ui.Text(f.page.Code).Style(s.Width(s.Fill), s.Font(p.EffectiveMonoFont()), s.FontSize(12), s.TextColor(p.Text))
						}
						text(f.page.Summary)
					})
				})
				text(label("summary"))
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					components.SecondaryButton(p, a.t("rename.cancel"), nil).Key("turn-review-back").OnClick(func() { f.preview = false; a.markOverlays() })
					ui.Spacer()
					components.PrimaryButton(p, label("fork"), icons.branch).Key("turn-review-fork").OnClick(func() { a.fetchTurnReview(core.ReviewCommand{Action: "fork", RunID: row.RunID, Version: row.Before}) })
				})
				return
			}
			if len(f.page.Inbox) > 0 {
				ui.ScrollView().Key("review-inbox").Style(s.Width(s.Fill), s.MaxHeight(96)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
						for _, item := range f.page.Inbox {
							components.GhostButton(p, label(item.State)+" · "+item.Repo+" / "+item.Title, nil, p.Text, false).Key("inbox-" + item.ThreadID).OnClick(func() {
								if target := a.threadByID(item.ThreadID); target != nil {
									a.selectThread(item.ThreadID)
									a.openTurnReviews(target, "")
									if item.State == "waiting" {
										f.open.Set(false)
									}
								}
							})
						}
					})
				})
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.TextAreaBase(f.check).Placeholder("go test ./...").Lines(1, 1).Key("turn-review-check").Style(s.Grow(1), s.MinWidth(0), s.Padding(8), s.FontSize(12), s.TextColor(p.Text), s.Background(p.SurfaceMuted), s.Radius(8))
				track := func() {
					a.fetchTurnReview(core.ReviewCommand{Action: "track", Enabled: true, Check: strings.TrimSpace(f.check.Peek())})
				}
				if f.page.Tracking.Enabled {
					action("update", track)
					action("stop", func() { a.fetchTurnReview(core.ReviewCommand{Action: "track"}) })
				} else {
					action("track", track)
				}
			})
			text(label("check"))
			components.Divider(p)
			if row == nil {
				if f.index < 0 {
					text(label("unavailable"))
				} else if !f.failed {
					text(label("idle"))
				}
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				if f.index+1 < len(f.page.Turns) {
					action("previous", func() { f.index++; a.markOverlays() })
				}
				status := row.State
				if status == "finishing" {
					status = "running"
				}
				stateLabel := label(status)
				if !row.Tracked && status == "review" {
					stateLabel = a.t("workflow.succeeded")
				}
				ui.Text(time.Unix(0, row.Created).Format("01-02 15:04")+"  ·  "+stateLabel+"  "+row.Head[:min(8, len(row.Head))]).Style(s.FontSize(12), s.TextColor(p.Text))
				ui.Spacer()
				if f.index > 0 {
					action("next", func() { f.index--; a.markOverlays() })
				}
			})
			verification := "unverified"
			if row.ExitCode != nil {
				verification = "verified"
				if *row.ExitCode != 0 {
					verification = "failed"
				}
			}
			if row.Stale || row.ExitCode != nil && (row.Verified == "" || row.Verified != row.Version) {
				verification = "stale"
			}
			detail := label(verification)
			if row.ExitCode != nil {
				detail += fmt.Sprintf(" (%d)", *row.ExitCode)
			}
			text(strings.TrimSpace(detail + "   " + row.Check + "   " + row.Outcome))
			if n := len(row.Changed); n > 0 {
				text(fmt.Sprintf("%s (%d)   %s", label("changes"), n, strings.Join(row.Changed[:min(n, 3)], " · ")))
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
				if row.Available {
					action("preview", func() {
						a.fetchTurnReview(core.ReviewCommand{Action: "preview", RunID: row.RunID, Version: row.Before})
					})
				} else {
					ui.Text(label("unavailable")).Style(s.FontSize(12), s.TextColor(p.TextMuted))
				}
				ui.Spacer()
				if f.index == 0 {
					action("feedback", func() { f.open.Set(false); a.selectThread(f.source.ID); a.markChat() })
					if row.Tracked && row.State == "review" && !row.Stale && !f.failed && row.Version != "" && (row.Check == "" || verification == "verified") {
						components.PrimaryButton(p, label("accept"), nil).Key("turn-review-accept").OnClick(func() {
							a.fetchTurnReview(core.ReviewCommand{Action: "accept", RunID: row.RunID, Version: row.Version})
						})
					}
				}
			})
		})
	})
}

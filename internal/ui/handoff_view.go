package mycodeui

import (
	"strings"

	"mycode/internal/agent"
	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderHandoffDialog(p components.Palette) {
	if a.handoffOpen == nil {
		a.handoffOpen = ui.NewSignal(false)
	}
	components.Modal(p, a.handoffOpen, 496, "", func() {
		ui.Dynamic(func() {
			a.sig.overlayRev.Get()
			f := a.handoff
			if f == nil || f.kind != handoffContinue {
				return
			}
			title := a.t("handoff.title")
			if f.preview != "" {
				title = a.t("handoff.preview")
			}
			ui.Text(title).Style(s.FontSize(15), s.FontWeight(components.WeightMedium), s.TextColor(p.Text))
			if !f.peek {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
					a.renderProviderIcon(f.src.Provider, 14, p)
					ui.Text(a.providerDisplayName(f.src.Provider)+" · "+f.src.displayTitle()).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(p.TextSecondary), s.SingleLine(true))
					ui.Text(f.src.shortBranch()).Style(s.Font(p.EffectiveMonoFont()), s.FontSize(11), s.TextColor(p.TextMuted), s.SingleLine(true))
				})
			}
			components.Divider(p)
			a.renderHandoffFields(p, f)
		})
	})
}

func (a *App) renderHandoffActions(p components.Palette, t *Thread) {
	active := func(k handoffKind) bool { return a.handoff != nil && a.handoff.src == t && a.handoff.kind == k }
	components.GhostButton(p, a.t("handoff.review"), icons.search, p.TextSecondary, active(handoffReview)).Key("handoff-review-" + t.ID).OnClick(func() { a.openHandoff(t, handoffReview) })
	components.GhostButton(p, a.t("handoff.verify"), icons.listChecks, p.TextSecondary, active(handoffVerify)).Key("handoff-verify-" + t.ID).OnClick(func() { a.openHandoff(t, handoffVerify) })
}

func (a *App) renderHandoffPanel(p components.Palette, f *handoffForm) {
	ui.Column().Key("handoff-form-"+f.src.ID).Style(s.Width(s.Fill), s.Padding(10, 14), s.Gap(8), s.BorderWidth(0, 0, 1, 0), s.BorderColor(p.Border), s.NoShrink(true)).Children(func() {
		a.renderHandoffFields(p, f)
	})
}

func (a *App) renderHandoffFields(p components.Palette, f *handoffForm) {
	update := func() { a.markOverlays(); a.markDiff() }
	hint := func(text string) {
		ui.Text(text).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(p.TextSecondary))
	}
	toggle := func(key string, value *ui.Signal[bool], action ...func(bool)) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(a.t(key)).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(p.TextSecondary))
			components.Switch(p, key, value, a.t(key), action...)
		})
	}
	field := func(key string, value *ui.Signal[string], lines int) {
		ui.TextAreaBase(value).Placeholder(a.t(key)).Lines(lines, lines).Key(key).Style(
			s.Width(s.Fill), s.Padding(9), s.FontSize(13), s.TextColor(p.Text), s.PlaceholderColor(p.TextMuted),
			s.Background(p.Background), s.BorderWidth(1), s.BorderColor(p.Border), s.Radius(components.RadiusControl))
	}
	if f.preview != "" {
		preview := f.preview
		if f.previewSnapshot != "" {
			preview += "\n\n" + a.t("handoff.history") + "\n" + f.previewSnapshot
		}
		height := float32(220)
		if f.kind == handoffContinue {
			height = 310
		}
		ui.ScrollView().Key("handoff-preview").Style(s.Width(s.Fill), s.MaxHeight(height), s.Padding(10), s.Radius(10), s.Background(p.SurfaceMuted)).Children(func() {
			ui.Text(preview).Style(s.Width(s.Fill), s.FontSize(12), s.TextColor(p.Text), s.Font(p.EffectiveMonoFont()))
		})
	} else {
		ui.ScrollView().Key("handoff-agents-"+f.src.ID).Style(s.Width(s.Fill), s.MaxHeight(74)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Wrap(true)).Children(func() {
				for _, opt := range a.selectableAgents() {
					if opt.Provider == f.src.Provider {
						continue
					}
					a.brandGhostButton(p, opt.Name, opt.Provider, f.target == opt.Provider).Key("receiver-" + string(opt.Provider)).OnClick(func() { f.target = opt.Provider; update() })
				}
			})
		})
		mode := a.handoffMode(f.kind, f.target)
		model := a.defaultModelIDFor(f.target)
		if model == "" {
			model = a.t("model.default")
		}
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(model).Style(s.FontSize(12), s.TextColor(p.TextSecondary), s.MinWidth(0), s.SingleLine(true), s.Grow(1))
			ui.Icon(icons.shield).Style(s.FontSize(12), s.TextColor(p.TextMuted))
			ui.Text(a.permissionLabel(a.permissionModeOption(f.target, mode))).Style(s.FontSize(12), s.TextColor(p.TextSecondary), s.SingleLine(true))
		})
		if f.kind == handoffContinue {
			toggle("handoff.history", f.extended)
			field("handoff.instructions", f.note, 3)
			hint(a.t("handoff.help"))
		} else {
			hint(a.t("handoff.goal"))
			field("handoff.goal", f.goal, 2)
			if f.kind == handoffReview {
				toggle("handoff.added", f.added, func(bool) { a.prepareReview(f, false) })
				field("handoff.focus", f.note, 2)
				if !f.loading && !strings.Contains(f.patch, "@@ ") {
					hint(a.t("handoff.empty"))
				} else if strings.Contains(f.patch, omitted) {
					hint(a.t("handoff.partial"))
				}
			} else {
				field("handoff.criteria", f.note, 2)
			}
			if mode != agent.ModeCodexReadOnly {
				hint(a.t("handoff.writable"))
			}
		}
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
		if !f.peek {
			key := "handoff.preview"
			if f.preview != "" {
				key = "handoff.edit"
			}
			components.GhostButton(p, a.t(key), nil, p.TextSecondary, false).Key("handoff-preview-toggle").Disabled(f.loading).OnClick(func() {
				if f.preview == "" {
					h, note := a.handoffRequest(f)
					f.preview, f.previewSnapshot = h.prompt(note), h.snapshot
				} else {
					f.preview, f.previewSnapshot = "", ""
				}
				update()
			})
		}
		ui.Spacer()
		components.SecondaryButton(p, a.t("rename.cancel"), nil).Key("handoff-cancel").OnClick(func() { a.handoffOpen.Set(false); a.handoff = nil; update() })
		if !f.peek {
			components.PrimaryButton(p, a.t(f.submitKey()), nil).Key("handoff-submit").Disabled(func() bool {
				return f.loading || f.kind == handoffReview && !strings.Contains(f.patch, "@@ ") || f.kind != handoffContinue && strings.TrimSpace(f.goal.Get()) == ""
			}).OnClick(func() { a.submitHandoff(f) })
		}
	})
}

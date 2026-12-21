package mycodeui

import (
	"context"

	"mycode/internal/components"
	"mycode/internal/core"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) setProjectNote(id string, edit core.MemoryEdit, done func(error)) (string, error) {
	repo := a.repoByID(id)
	if repo == nil || repo.IsDemo || id == "" {
		return "", core.ErrRepoNotFound
	}
	note, err := edit.Apply(repo.ProjectMemory)
	if err != nil {
		return "", err
	}
	if note == repo.ProjectMemory {
		done(nil)
		return note, nil
	}
	repo.ProjectMemory = note
	a.saveWorkspace(nil, false, func(err error) {
		if err != nil {
			rollback := func() {
				if r := a.repoByID(id); r != nil && r.ProjectMemory == note {
					r.ProjectMemory = edit.Previous
					a.markOverlays()
				}
			}
			if a.Win == nil {
				rollback()
			} else {
				a.postOnUI(rollback)
			}
		}
		done(err)
	})
	return note, nil
}

func (d *desktopRemoteAdapter) ProjectNote(ctx context.Context, id string, edit *core.MemoryEdit) (string, error) {
	var note string
	var err error
	saved := make(chan error, 1)
	if callErr := d.app.runOnUISync(ctx, false, func() {
		if err = ctx.Err(); err != nil {
			return
		}
		repo := d.app.repoByID(id)
		if id == "" || repo == nil || repo.IsDemo {
			err = core.ErrRepoNotFound
			return
		}
		if edit == nil {
			note = repo.ProjectMemory
			return
		}
		note, err = d.app.setProjectNote(id, *edit, func(saveErr error) { saved <- saveErr })
	}); callErr != nil {
		return "", callErr
	}
	if err != nil || edit == nil {
		return note, err
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case err = <-saved:
		return note, err
	}
}

func (a *App) renderProjectNote(p components.Palette, id string) {
	repo := a.repoByID(id)
	if repo == nil || id == "" || repo.IsDemo {
		return
	}
	state := &a.TaskOverview
	chevron := icons.chevronR
	if state.memoryRepo == id {
		chevron = icons.chevronD
	}
	renderOverviewActionRow(p, "overview-memory", icons.fileCode, a.t("overview.memory"), 0, chevron, func() {
		if state.memoryRepo == id {
			state.memoryRepo = ""
		} else {
			state.memoryRepo = id
			state.memoryPrevious = repo.ProjectMemory
			state.memoryDraft = ui.NewSignal(repo.ProjectMemory)
		}
		a.markOverlays()
	})
	if state.memoryRepo != id || state.memoryDraft == nil {
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(6)).Children(func() {
		ui.Text(a.t("overview.memoryHint")).Style(s.Width(s.Fill), s.FontSize(11.5), s.TextColor(p.TextSecondary))
		ui.TextAreaBase(state.memoryDraft).Lines(3, 5).Key("overview-memory-input").Style(s.Width(s.Fill), s.Padding(7), s.FontSize(12), s.TextColor(p.Text), s.Background(p.Background), s.BorderWidth(1), s.BorderColor(p.Border), s.Radius(6))
		components.SecondaryButton(p, a.t("rename.save"), nil).Key("overview-memory-save").OnClick(func() {
			_, err := a.setProjectNote(id, core.MemoryEdit{Previous: state.memoryPrevious, Text: state.memoryDraft.Peek()}, func(err error) {
				if err != nil {
					a.postOnUI(func() { a.toast(a.t("overview.memoryError")) })
				}
			})
			if err != nil {
				a.toast(a.t("overview.memoryError"))
				return
			}
			state.memoryRepo = ""
			a.markOverlays()
		})
	})
}

package mycodeui

import (
	"regexp"
	"strings"

	"mycode/internal/components"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type repoMenuState struct {
	id     string
	anchor ui.Rect
}

var githubAvatarOwner = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)

func (a *App) repoAvatar(repo Repo) ui.ImageSource {
	localPending := false
	if repo.AvatarPath != "" {
		entry := a.loadLocalLogo(repo.AvatarPath)
		trackRev(&entry.previewRev)
		entry.mu.Lock()
		src, done := entry.src, entry.done
		entry.mu.Unlock()
		if src != nil {
			return src
		}
		localPending = localPending || !done
	}
	if repo.Path != "" && !repo.IsDemo {
		discovered, scanPending := a.discoverRepoLogo(expandHome(repo.Path))
		localPending = localPending || scanPending
		if discovered != "" {
			entry := a.loadLocalLogo(discovered)
			trackRev(&entry.previewRev)
			entry.mu.Lock()
			src, done := entry.src, entry.done
			entry.mu.Unlock()
			if src != nil {
				return src
			}
			localPending = localPending || !done
		}
	}
	// Wait for disk results before sending an owner lookup for a repo with a local icon.
	if localPending || (a.Win == nil && a.remoteImageClient == nil) {
		return nil
	}
	avatarURL := githubAvatarURL(repo)
	if avatarURL == "" {
		return nil
	}
	entry := a.loadRemoteImage(avatarURL, true)
	trackRev(&entry.previewRev)
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return entry.src
}

func githubAvatarURL(repo Repo) string {
	if repo.IsDemo || repo.RemoteHost != "github.com" {
		return ""
	}
	owner, name, ok := strings.Cut(repo.RemoteSlug, "/")
	if !ok || name == "" || strings.Contains(name, "/") || !githubAvatarOwner.MatchString(owner) {
		return ""
	}
	return "https://github.com/" + strings.ToLower(owner) + ".png?size=64"
}

func (a *App) renderRepoAvatar(repo Repo, folderColor s.Color) {
	ui.Dynamic(func() {
		renderRepoAvatarSource(repo.ID, a.repoAvatar(repo), folderColor)
	})
}

func renderRepoAvatarSource(id string, src ui.ImageSource, folderColor s.Color) {
	const size = 18
	ui.Box().Key("repo-avatar-"+id).Style(
		s.Width(size), s.Height(size), s.Radius(4), s.Overflow(s.Clip),
		s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
	).Children(func() {
		if src != nil {
			ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill))
			return
		}
		ui.Icon(icons.folder).Style(s.FontSize(15.5), s.TextColor(folderColor))
	})
}

func (a *App) renderRepoMenuButton(pal components.Palette, repo Repo, header ui.Element) {
	btn := ui.ButtonBase().Key("repo-options-"+repo.ID).
		Label(a.tf("sidebar.repoOptions", map[string]any{"name": repo.Name})).
		Style(s.Width(22), s.Height(22), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
			s.Cursor(s.CursorPointer), s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Focused(s.Opacity(1)),
			s.Hover(s.Opacity(1), s.Background(pal.SurfaceActive)), components.PressScale(0.92), components.HoverTransition).
		OnClick(func() { a.openRepoMenu(repo.ID, header.Bounds()) })
	btn.Children(func() { ui.Icon(icons.ellipsis).Style(s.FontSize(14), s.TextColor(pal.IconMuted)) })
}

func (a *App) openRepoMenu(id string, anchor ui.Rect) {
	a.closeTabContextMenu()
	a.closeSessionMenu()
	if prev := a.repoMenu.id; prev != "" && prev != id {
		a.clearConfirm("rm-repo-" + prev)
	}
	a.repoMenu = repoMenuState{id: id, anchor: anchor}
	a.markOverlays()
}

func (a *App) closeRepoMenu() {
	if prev := a.repoMenu.id; prev != "" {
		a.repoMenu = repoMenuState{}
		a.clearConfirm("rm-repo-" + prev)
	}
}

func (a *App) renderRepoMenu(pal components.Palette) {
	ui.Dynamic(func() {
		a.sig.overlayRev.Get()
		menu := a.repoMenu
		if menu.id == "" {
			return
		}
		repo := a.repoByID(menu.id)
		if repo == nil {
			return
		}
		repoCopy := *repo
		const width = 224
		height := float32(180)
		if repo.AvatarPath != "" {
			height = 214
		}
		x, y := components.ClampPosition(menu.anchor.X, menu.anchor.Y+menu.anchor.H+4, width, height, 12, a.currentWinBounds())
		components.MenuBackdrop("repo-menu-backdrop", 90, a.closeRepoMenu)
		components.MenuCard(pal, "repo-menu-card", x, y, width, 100).Children(func() {
			components.MenuItem(pal, "repo-edit-"+menu.id, icons.edit, a.t("sidebar.repoEdit"), "", nil).
				OnClick(func() {
					a.closeRepoMenu()
					a.openEditProjectModal(repoCopy)
				})
			components.MenuItem(pal, "repo-refresh-"+menu.id, icons.refresh, a.t("sidebar.repoRefresh"), "", nil).
				OnClick(func() {
					a.closeRepoMenu()
					a.refreshRepoWorktrees(repoCopy)
					a.markSidebar()
				})
			components.MenuDivider(pal)
			components.MenuItem(pal, "repo-avatar-change-"+menu.id, icons.paletteIcon, a.t("sidebar.repoAvatarChange"), "", nil).
				OnClick(func() {
					a.closeRepoMenu()
					a.chooseRepoAvatar(menu.id)
				})
			if repo.AvatarPath != "" {
				components.MenuItem(pal, "repo-avatar-reset-"+menu.id, icons.noColor, a.t("sidebar.repoAvatarReset"), "", nil).
					OnClick(func() {
						a.closeRepoMenu()
						a.setRepoAvatar(menu.id, "")
					})
			}
			components.MenuDivider(pal)
			rmKey := "rm-repo-" + menu.id
			rmArmed := a.isConfirmArmed(rmKey)
			rmLabel := a.t("sidebar.repoRemove")
			if rmArmed {
				rmLabel = a.t("sidebar.repoRemoveConfirm")
			}
			components.MenuDangerItem(pal, rmKey, icons.trash, rmLabel, rmArmed, nil).
				OnClick(func() {
					if rmArmed {
						a.clearConfirm(rmKey)
						a.closeRepoMenu()
						a.removeRepo(menu.id)
						a.Sync()
					} else {
						a.armConfirm(rmKey)
					}
				})
		})
	})
}

func (a *App) chooseRepoAvatar(id string) {
	win := a.Win
	pick := a.pickFilesFunc
	if pick == nil {
		if win == nil {
			return
		}
		title := a.t("sidebar.repoAvatarChange")
		pick = func() ([]string, error) {
			return mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:  win,
				Title:   title,
				Filters: []mygo.FileFilter{{Name: title, Extensions: []string{"png", "jpg", "jpeg", "gif", "webp", "ico", "svg"}}},
			})
		}
	}
	choose := func() {
		paths, err := pick()
		if err == nil && len(paths) == 0 {
			return
		}
		var path string
		if err == nil {
			path = paths[0]
			_, _, err = DecodeAndTrimLogo(path)
		}
		apply := func() {
			if err != nil {
				a.toast(a.t("sidebar.repoAvatarInvalid"))
				return
			}
			a.setRepoAvatar(id, path)
		}
		if win == nil {
			apply()
			return
		}
		a.runOnUI(apply)
	}
	if win == nil {
		choose()
		return
	}
	go choose()
}

func (a *App) setRepoAvatar(id, path string) {
	if repo := a.repoByID(id); repo != nil && repo.AvatarPath != path {
		repo.AvatarPath = path
		a.SaveSettings()
		a.markSidebar()
	}
}

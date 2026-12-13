//go:build !js

package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mycode/internal/components"
	"mycode/internal/remote"
	"mycode/internal/ui"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type desktopTray struct {
	app      *mycodeui.App
	tray     *mygo.Tray
	panel    *mygo.Window
	rev      *ui.Signal[int]
	quitting *atomic.Bool

	mu       sync.Mutex
	snap     mycodeui.TraySnapshot
	closed   bool
	stopTick chan struct{}
}

func setupDesktopTray(app *mycodeui.App, quitting *atomic.Bool) *desktopTray {
	dt := &desktopTray{
		app:      app,
		rev:      ui.NewSignal(0),
		quitting: quitting,
		stopTick: make(chan struct{}),
	}
	dt.refreshSnapshotFromUI()

	opts := mygo.TrayOptions{
		ID:             "com.xiaoxi.mycode.tray",
		Icon:           renderMyCodeTrayIcon(),
		IconIsTemplate: true,
		ToolTip:        "MyCode",
	}
	if runtime.GOOS == "linux" {
		opts.Menu = dt.buildContextMenu()
	}

	tray, err := mygo.NewTray(opts)
	if err != nil {
		return dt
	}
	dt.tray = tray
	if !app.KeepInMenuBar {
		tray.SetVisible(false)
	}

	if runtime.GOOS != "linux" {
		tray.OnAppearanceChange(func() {
			dt.bumpPanel()
		})
		tray.OnClick(func() {
			dt.togglePanel()
		})
		tray.OnRightClick(func() {
			dt.hidePanel()
			dt.refreshSnapshot()
			tray.SetMenu(dt.buildContextMenu())
			tray.PopUpMenu()
			tray.SetMenu(nil)
		})
	}

	go dt.tickerLoop()
	return dt
}

func (dt *desktopTray) SetVisible(visible bool) {
	if dt == nil || dt.tray == nil {
		return
	}
	if !visible {
		dt.hidePanel()
	}
	dt.tray.SetVisible(visible)
}

func (dt *desktopTray) RefreshLocale() {
	if dt == nil || dt.tray == nil {
		return
	}
	dt.refreshSnapshotFromUI()
	if runtime.GOOS == "linux" {
		dt.tray.SetMenu(dt.buildContextMenu())
	}
	dt.bumpPanel()
}

func (dt *desktopTray) Destroy() {
	if dt == nil {
		return
	}
	dt.mu.Lock()
	if dt.closed {
		dt.mu.Unlock()
		return
	}
	dt.closed = true
	close(dt.stopTick)
	panel := dt.panel
	dt.panel = nil
	tray := dt.tray
	dt.tray = nil
	dt.mu.Unlock()

	if panel != nil {
		panel.Close()
	}
	if tray != nil {
		tray.Destroy()
	}
}

func (dt *desktopTray) tickerLoop() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-dt.stopTick:
			return
		case <-ticker.C:
			dt.mu.Lock()
			panel := dt.panel
			dt.mu.Unlock()
			if panel != nil && panel.IsVisible() {
				dt.refreshSnapshot()
				dt.bumpPanel()
			}
		}
	}
}

func (dt *desktopTray) ensurePanel() *mygo.Window {
	dt.mu.Lock()
	if dt.panel != nil {
		p := dt.panel
		dt.mu.Unlock()
		return p
	}
	tray := dt.tray
	dt.mu.Unlock()
	if tray == nil {
		return nil
	}

	panel := mygo.NewFlyout(mygo.FlyoutOptions{
		Tray:         tray,
		Placement:    mygo.PlacementBottom,
		Gap:          6,
		Width:        300,
		Height:       320,
		FitContent:   true,
		MinWidth:     300,
		MaxWidth:     300,
		MinHeight:    180,
		MaxHeight:    520,
		Focusable:    true,
		Hidden:       true,
		Shadow:       true,
		Vibrancy:     mygo.VibrancyPopover,
		CornerRadius: 13,
		Content:      ui.View(dt.renderPanel),
	})
	panel.OnClose(func(e *mygo.CloseEvent) {
		if dt.quitting == nil || !dt.quitting.Load() {
			e.PreventDefault()
			panel.Hide()
		}
	})

	dt.mu.Lock()
	dt.panel = panel
	dt.mu.Unlock()
	return panel
}

func (dt *desktopTray) togglePanel() {
	panel := dt.ensurePanel()
	if panel == nil {
		dt.showMainWindow()
		return
	}
	if panel.IsVisible() {
		panel.Hide()
		return
	}
	dt.refreshSnapshot()
	dt.bumpPanel()
	panel.Show()
	panel.Focus()
}

func (dt *desktopTray) hidePanel() {
	dt.mu.Lock()
	panel := dt.panel
	dt.mu.Unlock()
	if panel != nil && panel.IsVisible() {
		panel.Hide()
	}
}

func (dt *desktopTray) bumpPanel() {
	dt.mu.Lock()
	panel := dt.panel
	dt.mu.Unlock()
	if panel == nil {
		return
	}
	panel.Update(func() {
		dt.rev.Set(dt.rev.Peek() + 1)
	})
}

func (dt *desktopTray) refreshSnapshotFromUI() {
	snap := dt.app.TrayStats()
	dt.mu.Lock()
	dt.snap = snap
	dt.mu.Unlock()
}

func (dt *desktopTray) refreshSnapshot() {
	if dt.app.Win == nil {
		dt.refreshSnapshotFromUI()
		return
	}
	done := make(chan struct{})
	dt.app.Win.Update(func() {
		dt.refreshSnapshotFromUI()
		close(done)
	})
	select {
	case <-done:
	case <-time.After(150 * time.Millisecond):
	}
}

func (dt *desktopTray) snapshot() mycodeui.TraySnapshot {
	dt.mu.Lock()
	defer dt.mu.Unlock()
	return dt.snap
}

func (dt *desktopTray) showMainWindow() {
	dt.hidePanel()
	if dt.app.Win != nil {
		dt.app.Win.Show()
		dt.app.Win.Focus()
	}
	mygo.App.Focus()
}

func (dt *desktopTray) openSettings() {
	dt.showMainWindow()
	if dt.app.Win != nil {
		dt.app.Win.Update(func() {
			dt.app.OpenSettings()
			dt.app.Sync()
		})
	}
}

func (dt *desktopTray) quitApp() {
	if dt.quitting != nil {
		dt.quitting.Store(true)
	}
	dt.hidePanel()
	mygo.App.Quit()
}

func (dt *desktopTray) isZH(locale string) bool {
	loc := strings.ToLower(strings.TrimSpace(locale))
	if loc == "" {
		loc = strings.ToLower(strings.TrimSpace(mygo.App.Locale()))
	}
	return strings.HasPrefix(loc, "zh")
}

func (dt *desktopTray) buildContextMenu() *mygo.Menu {
	snap := dt.snapshot()
	zh := dt.isZH(snap.Locale)
	bi := func(z, e string) string {
		if zh {
			return z
		}
		return e
	}

	items := []*mygo.MenuItem{}
	if runtime.GOOS == "linux" {
		items = append(items, &mygo.MenuItem{
			Label: bi("状态面板", "Status Panel"),
			Click: func(*mygo.MenuItem, *mygo.Window) { dt.togglePanel() },
		})
	}
	items = append(items,
		&mygo.MenuItem{
			Label: bi("打开 MyCode 主窗口", "Open MyCode"),
			Click: func(*mygo.MenuItem, *mygo.Window) { dt.showMainWindow() },
		},
		&mygo.MenuItem{
			Label: bi("偏好设置…", "Settings…"),
			Click: func(*mygo.MenuItem, *mygo.Window) { dt.openSettings() },
		},
		mygo.Separator(),
		&mygo.MenuItem{
			Label:       bi("退出 MyCode", "Quit MyCode"),
			Accelerator: "CmdOrCtrl+Q",
			Click:       func(*mygo.MenuItem, *mygo.Window) { dt.quitApp() },
		},
	)
	return mygo.NewMenu(items)
}

func (dt *desktopTray) renderPanel() {
	ui.Dynamic(func() {
		_ = dt.rev.Get()
		c := ui.Current()
		snap := dt.snapshot()

		dark := false
		if dt.tray != nil {
			dark = dt.tray.Dark()
		}
		switch snap.ThemeMode {
		case 1:
			dark = false
		case 2:
			dark = true
		}
		pal := components.NewPalette(dark)
		zh := dt.isZH(snap.Locale)
		bi := func(z, e string) string {
			if zh {
				return z
			}
			return e
		}

		rootBg := pal.Background
		cardBg := pal.SurfaceMuted
		if c.Vibrancy().Get() {
			rootBg = s.Transparent
			if dark {
				cardBg = s.RGBA(1, 1, 1, 0.065)
			} else {
				cardBg = s.RGBA(0, 0, 0, 0.04)
			}
		}

		syncLabel, syncColor := dt.syncStatus(snap, bi, pal)

		ui.Column().Key("tray-root").Style(
			s.Width(300),
			s.Padding(12, 12, 10, 12),
			s.Gap(10),
			s.Background(rootBg),
			s.Font(pal.EffectiveUIFont()),
		).Children(func() {
			// Header: brand identity + live sync badge
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text("MyCode").Style(
						s.FontSize(13.5),
						s.FontWeight(components.WeightMedium),
						s.TextColor(pal.Text),
						s.SingleLine(true),
					)
					ui.Text(snap.WorkspaceName).Style(
						s.FontSize(11),
						s.TextColor(pal.TextMuted),
						s.SingleLine(true),
					)
				})
				ui.Row().Style(
					s.Align(s.Center),
					s.Gap(5),
					s.Padding(3, 8),
					s.Radius(components.RadiusPill),
					s.Background(cardBg),
					s.NoShrink(true),
				).Children(func() {
					ui.Box().Style(
						s.Width(6),
						s.Height(6),
						s.Radius(components.RadiusPill),
						s.Background(syncColor),
						s.NoShrink(true),
					)
					ui.Text(syncLabel).Style(
						s.FontSize(10.5),
						s.TextColor(syncColor),
						s.SingleLine(true),
					)
				})
			})

			// Compact 3-stat metric grid
			ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				renderTrayStat(pal, cardBg, bi("运行中", "Running"), fmt.Sprintf("%d", snap.RunningThreads), snap.RunningThreads > 0, pal.Success)
				renderTrayStat(pal, cardBg, bi("待审批", "Pending"), fmt.Sprintf("%d", snap.WaitingApprovals), snap.WaitingApprovals > 0, pal.Warning)
				renderTrayStat(pal, cardBg, bi("已配对", "Devices"), fmt.Sprintf("%d", snap.PairedDevices), snap.PairedDevices > 0, pal.Link)
			})

			// Active sync / relay address card
			if snap.RemoteRunning && strings.TrimSpace(snap.PairingURL) != "" {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.SpaceBetween),
					s.Gap(8),
					s.Padding(8, 10),
					s.Radius(components.RadiusControl),
					s.Background(cardBg),
				).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						addrTitle := bi("同步地址", "Sync Endpoint")
						if snap.RelayEnabled && snap.RelayStatus.State == remote.RelayConnected {
							addrTitle = bi("中继已接入", "Relay Connected")
						}
						ui.Text(addrTitle).Style(s.FontSize(10.5), s.TextColor(pal.TextMuted), s.SingleLine(true))
						ui.Text(snap.PairingURL).Style(
							s.FontSize(11),
							s.Font(pal.EffectiveMonoFont()),
							s.TextColor(pal.TextSecondary),
							s.SingleLine(true),
						)
					})
					ui.ButtonBase().Key("tray-copy-url").Style(
						s.Padding(4, 8),
						s.Radius(7),
						s.Background(pal.SurfaceHover),
						s.Hover(s.Background(pal.SurfaceActive)),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
					).OnClick(func() {
						ui.Current().WriteClipboard(snap.PairingURL)
					}).Children(func() {
						ui.Text(bi("复制", "Copy")).Style(s.FontSize(11), s.TextColor(pal.Text), s.SingleLine(true))
					})
				})
			}

			// Hairline divider
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle))

			// Quick actions
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				renderTrayMenuItem(pal, "tray-open", bi("打开 MyCode 主窗口", "Open MyCode"), false, dt.showMainWindow)
				renderTrayMenuItem(pal, "tray-settings", bi("设置与远程同步…", "Settings & Remote Sync…"), false, dt.openSettings)
				renderTrayMenuItem(pal, "tray-quit", bi("退出 MyCode", "Quit MyCode"), true, dt.quitApp)
			})
		})
	})
}

func (dt *desktopTray) syncStatus(snap mycodeui.TraySnapshot, bi func(string, string) string, pal components.Palette) (string, s.Color) {
	if snap.RelayEnabled {
		switch snap.RelayStatus.State {
		case remote.RelayConnected:
			return bi("中继在线", "Relay Online"), pal.Success
		case remote.RelayConnecting, remote.RelayReconnecting:
			return bi("中继连接中", "Connecting"), pal.Warning
		case remote.RelayAuthError:
			return bi("中继鉴权失败", "Auth Error"), pal.Danger
		}
	}
	if snap.RemoteRunning {
		return bi("局域网在线", "LAN Ready"), pal.Success
	}
	return bi("仅本机", "Local Only"), pal.TextMuted
}

func renderTrayStat(pal components.Palette, bg s.Color, label, val string, highlight bool, accent s.Color) {
	valColor := pal.Text
	if highlight {
		valColor = accent
	}
	ui.Column().Style(
		s.Grow(1),
		s.MinWidth(0),
		s.Padding(8, 8),
		s.Radius(components.RadiusControl),
		s.Background(bg),
		s.Gap(2),
	).Children(func() {
		ui.Text(val).Style(
			s.FontSize(16),
			s.FontWeight(components.WeightMedium),
			s.TextColor(valColor),
			s.SingleLine(true),
		)
		ui.Text(label).Style(
			s.FontSize(10.5),
			s.TextColor(pal.TextMuted),
			s.SingleLine(true),
		)
	})
}

func renderTrayMenuItem(pal components.Palette, key, label string, danger bool, onClick func()) {
	textCol := pal.Text
	if danger {
		textCol = pal.Danger
	}
	ui.ButtonBase().Key(key).Style(
		s.Width(s.Fill),
		s.Padding(7, 8),
		s.Radius(8),
		s.Align(s.Center),
		s.Justify(s.Start),
		s.Hover(s.Background(pal.SurfaceHover)),
		s.Cursor(s.CursorPointer),
	).OnClick(onClick).Children(func() {
		ui.Text(label).Style(
			s.FontSize(12.5),
			s.FontWeight(components.WeightRegular),
			s.TextColor(textCol),
			s.SingleLine(true),
		)
	})
}

// renderMyCodeTrayIcon draws a crisp 36x36 Retina monochrome template PNG
// matching MyCode's folded-M monogram and bottom terminal cursor bar.
func renderMyCodeTrayIcon() []byte {
	const size = 36
	img := image.NewNRGBA(image.Rect(0, 0, size, size))

	setAlpha := func(x, y int, a float64) {
		if x < 0 || y < 0 || x >= size || y >= size || a <= 0 {
			return
		}
		if a > 1 {
			a = 1
		}
		cur := img.NRGBAAt(x, y)
		na := uint8(math.Round(a * 255))
		if na > cur.A {
			img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: na})
		}
	}

	distSeg := func(px, py, ax, ay, bx, by float64) float64 {
		vx, vy := bx-ax, by-ay
		wx, wy := px-ax, py-ay
		c1 := wx*vx + wy*vy
		if c1 <= 0 {
			return math.Hypot(px-ax, py-ay)
		}
		c2 := vx*vx + vy*vy
		if c2 <= c1 {
			return math.Hypot(px-bx, py-by)
		}
		t := c1 / c2
		return math.Hypot(px-(ax+t*vx), py-(ay+t*vy))
	}

	const stroke = 1.65
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px, py := float64(x), float64(y)
			// Folded M monogram strokes
			d1 := distSeg(px, py, 6.5, 28.0, 6.5, 9.0) - stroke
			d2 := distSeg(px, py, 6.5, 9.0, 17.5, 19.5) - stroke
			d3 := distSeg(px, py, 17.5, 19.5, 28.5, 9.0) - stroke
			d4 := distSeg(px, py, 28.5, 9.0, 28.5, 28.0) - stroke
			// Bottom emerald-inspired cursor accent bar
			d5 := distSeg(px, py, 14.0, 28.0, 21.0, 28.0) - 1.55
			d := math.Min(math.Min(d1, d2), math.Min(math.Min(d3, d4), d5))
			if d < 1.0 {
				setAlpha(x, y, 0.5-d)
			}
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

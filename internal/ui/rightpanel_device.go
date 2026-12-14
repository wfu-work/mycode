package mycodeui

import (
	"context"
	"encoding/json"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
	"mycode/internal/process"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	deviceMirrorPluginID = "mycode-device-mirror"
	deviceMirrorPanelID  = "device"
)

func (a *App) isDeviceMirrorPluginTab(tab *RightPanelTab) bool {
	return tab != nil &&
		tab.Kind == RightPanelPlugin &&
		tab.PluginID == deviceMirrorPluginID &&
		tab.PluginPanelID == deviceMirrorPanelID
}

func (a *App) hasActiveDeviceMirrorPlugin() bool {
	return a.findInspectorPanelByKey(inspectorPanelKey(deviceMirrorPluginID, deviceMirrorPanelID)) != nil
}

func (a *App) deviceMirrorInstallState() (safeMode, installed, enabled bool) {
	if a.Plugins == nil {
		return false, false, false
	}
	if a.Plugins.SafeMode() {
		return true, false, false
	}
	for _, pl := range a.cachedInstalledPlugins() {
		if pl.ID == deviceMirrorPluginID {
			return false, true, pl.Enabled
		}
	}
	return false, false, false
}

func (a *App) enableOrInstallDeviceMirrorPlugin() {
	mgr := a.Plugins
	if mgr == nil || mgr.SafeMode() {
		return
	}
	run := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if inst, err := mgr.Get(ctx, deviceMirrorPluginID); err == nil {
			if !inst.Enabled {
				return mgr.SetEnabled(ctx, deviceMirrorPluginID, true)
			}
			return nil
		}
		_, err := mgr.InstallFromCatalog(ctx, deviceMirrorPluginID, pluginhost.InstallOptions{
			Source: "official",
			GrantedPermissions: []plugin.Permission{
				plugin.PermUISlot,
				plugin.PermDeviceBridge,
				plugin.PermKVStorage,
				plugin.PermComposerExt,
				plugin.PermCommandPalette,
			},
			HasGrantedOverride: true,
			Enable:             true,
		})
		return err
	}
	finish := func(err error) {
		if err != nil {
			a.toast(err.Error())
			return
		}
		a.RefreshPluginUI()
		if a.hasActiveDeviceMirrorPlugin() {
			for i := len(a.RightPanel.Tabs) - 1; i >= 0; i-- {
				if a.RightPanel.Tabs[i].Kind == RightPanelDevice {
					a.RightPanel.Tabs = append(a.RightPanel.Tabs[:i], a.RightPanel.Tabs[i+1:]...)
				}
			}
			a.openRightPanelPlugin(deviceMirrorPluginID, deviceMirrorPanelID)
		}
	}
	if a.Win != nil {
		go func() {
			err := run()
			a.runOnUI(func() { finish(err) })
		}()
		return
	}
	finish(run())
}

// syncDeviceMirrorVisibility notifies mycode-device-mirror whenever the live
// mirror panel transitions between visible and hidden so background capture
// pauses automatically when the user switches tabs or collapses the sidebar.
func (a *App) syncDeviceMirrorVisibility() {
	if a == nil || a.Plugins == nil || a.Plugins.SafeMode() {
		return
	}
	nowVisible := a.RightPanel.Visible &&
		!a.RightPanel.ShowLauncher &&
		!a.ShowSettings &&
		!a.ShowPluginCenter &&
		a.isDeviceMirrorPluginTab(a.activeRightPanelTab())
	if nowVisible == a.RightPanel.deviceMirrorVisible {
		return
	}
	a.RightPanel.deviceMirrorVisible = nowVisible
	if !a.hasActiveDeviceMirrorPlugin() {
		return
	}
	ev := sdui.UIEvent{
		PluginID:   deviceMirrorPluginID,
		ViewID:     "inspector:" + deviceMirrorPanelID,
		ActionID:   "__host.visibility",
		FormValues: map[string]any{"visible": nowVisible},
	}
	mgr := a.Plugins
	if a.Win != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, _ = mgr.DispatchUIEvent(ctx, ev)
		}()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = mgr.DispatchUIEvent(ctx, ev)
}

type detectedDevice struct {
	ID       string
	Name     string
	Platform string // "android" | "ios"
	State    string
}

type rightDeviceTabState struct {
	Devices  []detectedDevice
	Scanned  bool
	Scanning bool
	Error    string
}

func detectLocalDevices() []detectedDevice {
	var out []detectedDevice
	out = append(out, detectAndroidDevices()...)
	if runtime.GOOS == "darwin" {
		out = append(out, detectBootedIOSSimulators()...)
	}
	return out
}

func detectAndroidDevices() []detectedDevice {
	adbPath, err := exec.LookPath("adb")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, adbPath, "devices", "-l")
	process.HideConsoleWindow(cmd)
	raw, err := cmd.Output()
	if err != nil {
		return nil
	}
	var out []detectedDevice
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		id, state := fields[0], fields[1]
		name := id
		for _, f := range fields[2:] {
			if strings.HasPrefix(f, "model:") {
				name = strings.ReplaceAll(strings.TrimPrefix(f, "model:"), "_", " ")
				break
			}
		}
		out = append(out, detectedDevice{
			ID:       id,
			Name:     name,
			Platform: "android",
			State:    state,
		})
	}
	return out
}

func detectBootedIOSSimulators() []detectedDevice {
	xcrunPath, err := exec.LookPath("xcrun")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, xcrunPath, "simctl", "list", "devices", "booted", "-j")
	process.HideConsoleWindow(cmd)
	raw, err := cmd.Output()
	if err != nil {
		return nil
	}
	var parsed struct {
		Devices map[string][]struct {
			UDID  string `json:"udid"`
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	var out []detectedDevice
	for _, list := range parsed.Devices {
		for _, d := range list {
			if !strings.EqualFold(d.State, "Booted") {
				continue
			}
			out = append(out, detectedDevice{
				ID:       d.UDID,
				Name:     d.Name,
				Platform: "ios",
				State:    "booted",
			})
		}
	}
	return out
}

func (a *App) refreshRightDeviceTab(tab *RightPanelTab, force bool) {
	if tab == nil {
		return
	}
	if tab.Device == nil {
		tab.Device = &rightDeviceTabState{}
	}
	ds := tab.Device
	if ds.Scanning {
		return
	}
	if !force && ds.Scanned {
		return
	}

	if a.detectDevicesFunc != nil {
		ds.Devices = a.detectDevicesFunc()
		ds.Scanned = true
		ds.Scanning = false
		ds.Error = ""
		return
	}
	if a.Win == nil {
		// In headless tests without a custom hook, avoid spawning adb/xcrun subprocesses.
		ds.Scanned = true
		ds.Scanning = false
		return
	}

	ds.Scanning = true
	go func() {
		devices := detectLocalDevices()
		a.runOnUI(func() {
			if tab.Device != ds {
				return
			}
			ds.Devices = devices
			ds.Scanned = true
			ds.Scanning = false
			a.markRightPanel()
		})
	}()
}

func (a *App) renderRightDevicePanel(pal components.Palette, tab *RightPanelTab) {
	if tab.Device == nil {
		tab.Device = &rightDeviceTabState{}
	}
	ds := tab.Device

	ui.Column().Key("rp-device-"+tab.ID).Style(
		s.Grow(1),
		s.Width(s.Fill),
		s.MinHeight(0),
		s.Background(pal.Surface),
	).Children(func() {
		ui.Row().Style(
			s.Height(36),
			s.Width(s.Fill),
			s.Padding(0, 12),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(8),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(pal.BorderSubtle),
			s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Icon(icons.smartphone).Style(s.FontSize(13), s.TextColor(pal.TextSecondary))
				ui.Text(a.t("rightPanel.deviceTitle")).Style(
					s.FontSize(12),
					s.FontWeight(components.WeightMedium),
					s.TextColor(pal.Text),
					s.SingleLine(true),
				)
			})
			if ds.Scanning {
				ui.Spinner().Style(s.FontSize(13), s.TextColor(pal.TextMuted))
			} else {
				components.IconButton(pal, a.t("diff.refresh"), icons.refresh, false).
					Key("rp-dev-refresh-" + tab.ID).
					OnClick(func() {
						a.refreshRightDeviceTab(tab, true)
						a.markRightPanel()
					})
			}
		})

		ui.ScrollView().Key("rp-dev-scroll-"+tab.ID).Style(
			s.Grow(1),
			s.Width(s.Fill),
			s.MinHeight(0),
			s.Padding(14, 14),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				if len(ds.Devices) == 0 {
					ui.Column().Style(
						s.Width(s.Fill),
						s.Padding(24, 16),
						s.Radius(10),
						s.Background(pal.SurfaceMuted),
						s.BorderWidth(1),
						s.BorderColor(pal.BorderSubtle),
						s.Align(s.Center),
						s.Gap(6),
					).Children(func() {
						ui.Icon(icons.smartphone).Style(s.FontSize(22), s.TextColor(pal.TextMuted))
						ui.Text(a.t("rightPanel.deviceEmptyTitle")).Style(
							s.FontSize(13),
							s.FontWeight(components.WeightMedium),
							s.TextColor(pal.Text),
						)
						ui.Text(a.t("rightPanel.deviceEmptySubtitle")).Style(
							s.FontSize(11),
							s.TextColor(pal.TextMuted),
						)
					})
				} else {
					for _, dev := range ds.Devices {
						d := dev
						platLabel := "Android"
						if d.Platform == "ios" {
							platLabel = "iOS Simulator"
						}
						online := d.State == "device" || d.State == "booted"
						dotCol := pal.Warning
						if online {
							dotCol = pal.Success
						}
						components.Card(pal).Key("rp-dev-card-"+d.ID).Style(s.Padding(10, 12), s.Gap(4)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
								ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
									ui.Box().Style(s.Width(7), s.Height(7), s.Radius(components.RadiusPill), s.Background(dotCol), s.NoShrink(true))
									ui.Text(d.Name).Style(
										s.FontSize(13),
										s.FontWeight(components.WeightMedium),
										s.TextColor(pal.Text),
										s.SingleLine(true),
										s.MinWidth(0),
									)
								})
								components.Badge(pal.SurfaceMuted, pal.TextSecondary, platLabel)
							})
							ui.Row().Style(s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
								ui.Text(d.ID).Style(
									s.Font(pal.EffectiveMonoFont()),
									s.FontSize(11),
									s.TextColor(pal.TextMuted),
									s.SingleLine(true),
									s.MinWidth(0),
								)
								ui.Text(d.State).Style(
									s.Font(pal.EffectiveMonoFont()),
									s.FontSize(10),
									s.TextColor(dotCol),
									s.SingleLine(true),
								)
							})
						})
					}
				}

				safeMode, installed, _ := a.deviceMirrorInstallState()
				ui.Column().Style(
					s.Width(s.Fill),
					s.Padding(10, 12),
					s.Radius(8),
					s.Background(pal.Stage),
					s.BorderWidth(1),
					s.BorderColor(pal.BorderSubtle),
					s.Gap(8),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start)).Children(func() {
						ui.Icon(icons.info).Style(s.FontSize(13), s.TextColor(pal.TextMuted), s.Margin(2, 0, 0, 0), s.NoShrink(true))
						ui.Text(a.t("rightPanel.deviceMirrorHint")).Style(
							s.FontSize(11),
							s.TextColor(pal.TextMuted),
							s.Grow(1),
							s.MinWidth(0),
						)
					})
					if !safeMode && a.Plugins != nil {
						btnKey := "rightPanel.devicePluginInstall"
						if installed {
							btnKey = "rightPanel.devicePluginEnable"
						}
						components.PrimaryButton(pal, a.t(btnKey), nil).
							Key("rp-device-install-btn-" + tab.ID).
							OnClick(func() {
								a.enableOrInstallDeviceMirrorPlugin()
							})
					}
				})
			})
		})
	})
}

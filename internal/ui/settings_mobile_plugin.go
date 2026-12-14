package mycodeui

import (
	"context"
	"time"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"
)

const (
	mobileSyncPluginID    = "mycode-mobile-sync"
	mobileSyncSettingsTab = "mobile"
)

func (a *App) mobileSyncPluginInstallState() (safeMode, installed, enabled bool) {
	mgr := a.Plugins
	if mgr == nil {
		return false, false, false
	}
	if mgr.SafeMode() {
		return true, false, false
	}
	inst, err := mgr.Get(context.Background(), mobileSyncPluginID)
	if err != nil || inst == nil {
		return false, false, false
	}
	return false, true, inst.Enabled
}

func (a *App) hasActiveMobileSyncPlugin() bool {
	safe, installed, enabled := a.mobileSyncPluginInstallState()
	return !safe && installed && enabled
}

func (a *App) openMobileSyncPluginSettings() {
	a.pluginUI.activeSettingsKey = pluginSettingsTabKey(mobileSyncPluginID, mobileSyncSettingsTab)
	a.SettingsSearch = ""
	a.markSettings()
}

func (a *App) enableOrInstallMobileSyncPlugin() {
	mgr := a.Plugins
	if mgr == nil || mgr.SafeMode() {
		return
	}
	run := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if inst, err := mgr.Get(ctx, mobileSyncPluginID); err == nil && inst != nil {
			if !inst.Enabled {
				return mgr.SetEnabled(ctx, mobileSyncPluginID, true)
			}
			return nil
		}
		_, err := mgr.InstallFromCatalog(ctx, mobileSyncPluginID, pluginhost.InstallOptions{
			Source: "official",
			GrantedPermissions: []plugin.Permission{
				plugin.PermRemoteBridge,
				plugin.PermUISlot,
				plugin.PermKVStorage,
				plugin.PermHTTPOutbound,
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
		if a.hasActiveMobileSyncPlugin() {
			a.openMobileSyncPluginSettings()
		}
		a.markSettings()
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

func (a *App) renderMobileSyncPluginCard(pal components.Palette) {
	safeMode, installed, enabled := a.mobileSyncPluginInstallState()
	title := a.t("settings.remote.mobilePluginTitle")
	desc := a.t("settings.remote.mobilePluginMissingDesc")
	btnLabel := a.t("settings.remote.mobilePluginInstall")
	switch {
	case safeMode:
		desc = a.t("settings.remote.mobilePluginSafeModeDesc")
	case installed && enabled:
		desc = a.t("settings.remote.mobilePluginActiveDesc")
		btnLabel = a.t("settings.remote.mobilePluginOpen")
	case installed && !enabled:
		desc = a.t("settings.remote.mobilePluginDisabledDesc")
		btnLabel = a.t("settings.remote.mobilePluginEnable")
	}

	components.GroupedSection(pal, "set-grp-remote-mobile-plugin", title, "", func() {
		components.InsetSettingRow(pal, false, title, desc, func() {
			if safeMode || a.Plugins == nil {
				return
			}
			if installed && enabled {
				components.PrimaryButton(pal, btnLabel, icons.globe).
					Key("set-mobile-plugin-open").
					OnClick(func() { a.openMobileSyncPluginSettings() })
				return
			}
			components.PrimaryButton(pal, btnLabel, icons.plus).
				Key("set-mobile-plugin-install").
				OnClick(func() { a.enableOrInstallMobileSyncPlugin() })
		})
	})
}

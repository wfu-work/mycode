package mycodeui

import (
	"context"
	"strconv"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Keep each service's draft while switching tabs. Only the selected service
// occupies the form, so adding an endpoint doesn't grow the settings page.
func (a *App) universalServiceFields(pal components.Palette, st *pluginCenterState, pl plugin.InstalledPlugin) ([]plugin.ConfigField, []plugin.ConfigField) {
	n := 1
	for k, v := range pl.ConfigPlain {
		if suffix, ok := strings.CutPrefix(k, "base_url_"); ok && v != "" {
			if i, err := strconv.Atoi(suffix); err == nil && i > n && i <= 64 {
				n = i
			}
		}
	}
	if st.serviceCount == nil {
		st.serviceCount = ui.NewSignal(n)
		st.serviceIndex = ui.NewSignal(0)
	}
	n = max(n, st.serviceCount.Get())
	current := st.serviceIndex.Get()
	var all, visible []plugin.ConfigField
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.Padding(0, 0, 8, 0)).Children(func() {
		for i := 0; i < n; i++ {
			suffix := ""
			if i != 0 {
				suffix = "_" + strconv.Itoa(i+1)
			}
			for _, f := range pl.Manifest.ConfigSchema {
				f.Key += suffix
				all = append(all, f)
				if i == current {
					visible = append(visible, f)
				}
			}
			label, _ := pl.ConfigPlain["name"+suffix].(string)
			if label == "" {
				label = a.t("universal.service") + " " + strconv.Itoa(i+1)
			}
			components.GhostButton(pal, label, nil, pal.Text, i == current).Key("universal-tab" + suffix).OnClick(func() { st.serviceIndex.Set(i); a.markSettings(); a.markChat() })
		}
		components.GhostButton(pal, a.t("universal.compatibility"), nil, pal.TextSecondary, false).
			Key("universal-compatibility").OnClick(func() { a.showUniversalCompatibility(current) })
		if n < 64 {
			components.GhostButton(pal, a.t("universal.add"), icons.plus, pal.Link, false).Key("universal-add").OnClick(func() {
				st.serviceCount.Set(n + 1)
				st.serviceIndex.Set(n)
				a.markSettings()
				a.markChat()
			})
		}
	})
	return all, visible
}

// Read the sidecar's verified fallback history without sending a test prompt.
func (a *App) showUniversalCompatibility(index int) {
	if a.Plugins == nil {
		return
	}
	proc, ok := a.Plugins.SidecarProcess(pluginhost.UniversalPluginID)
	if !ok {
		a.toast(a.t("universal.unavailable"))
		return
	}
	slot := ""
	if index > 0 {
		slot = "_" + strconv.Itoa(index+1)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var rows []struct {
			Model    string
			Verified time.Time
		}
		err := proc.Call(ctx, "agent.usage_status", map[string]string{"slot": slot}, &rows)
		a.runOnUI(func() {
			if err != nil {
				a.toast(a.t("universal.unavailable"))
				return
			}
			if len(rows) == 0 {
				a.toast(a.t("universal.noFallback"))
				return
			}
			var models []string
			for _, row := range rows {
				models = append(models, row.Model+" ("+row.Verified.Local().Format("15:04")+")")
			}
			a.toast(a.tf("universal.fallback", map[string]any{"models": strings.Join(models, ", ")}))
		})
	}()
}

// Only explicit refresh resets the learned capabilities. Background catalog
// checks and toggling a favorite must not reintroduce a rejected parameter.
func (a *App) refreshUniversalCompatibility() {
	refresh := func() { a.refreshModelsAsync("universal", "") }
	if a.Plugins == nil {
		refresh()
		return
	}
	proc, ok := a.Plugins.SidecarProcess(pluginhost.UniversalPluginID)
	if !ok {
		refresh()
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = proc.Call(ctx, "agent.usage_status", map[string]bool{"reset": true}, nil)
		a.runOnUI(refresh)
	}()
}

func (a *App) reloadUniversalModels() {
	for k := range a.modelCatalogs {
		if k.provider == "universal" {
			delete(a.modelCatalogs, k)
		}
	}
	a.ProviderModels["universal"] = nil
	a.toast(a.t("plugins.configSaved"))
	probe := a.startModelProbe("universal", "", true)
	if probe == nil {
		return
	}
	go func() {
		<-probe.done
		a.runOnUI(func() {
			if len(probe.models) == 0 {
				a.toast(a.t("universal.noModels"))
				return
			}
			a.toast(a.tf("universal.loaded", map[string]any{"count": len(probe.models)}))
		})
	}()
}

func (a *App) favoriteUniversalModel(id string) {
	if a.Plugins == nil {
		return
	}
	proc, ok := a.Plugins.SidecarProcess(pluginhost.UniversalPluginID)
	if !ok {
		return
	}
	dir := a.ModelPicker.workDir
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := proc.Call(ctx, "agent.favorite", map[string]string{"id": id}, nil)
		a.runOnUI(func() {
			if err != nil {
				a.toast(err.Error())
				return
			}
			for k := range a.modelCatalogs {
				if k.provider == "universal" {
					delete(a.modelCatalogs, k)
				}
			}
			a.refreshModelsAsync("universal", dir)
		})
	}()
}

func universalModelName(id string) string {
	if rest, ok := strings.CutPrefix(id, "u:"); ok {
		if _, name, ok := strings.Cut(rest, ":"); ok {
			return name
		}
	}
	return id
}
func universalGroup(id, label, favorites string) string {
	if strings.HasPrefix(label, "★ ") {
		return favorites
	}
	name := universalModelName(id)
	if service, rest, ok := strings.Cut(label, " · "); ok && strings.HasPrefix(rest, name) {
		return service
	}
	for _, sep := range []string{"/", "-", ":"} {
		if family, _, ok := strings.Cut(name, sep); ok {
			return family
		}
	}
	return "API"
}

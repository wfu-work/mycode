package mycodeui

import (
	"context"
	"slices"
	"testing"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
)

func TestComputePluginUpdates(t *testing.T) {
	installed := []plugin.InstalledPlugin{
		{
			ID:                 "mycode-workspace-insights",
			CurrentVersion:     "1.0.1",
			Enabled:            true,
			Verified:           true,
			State:              plugin.StateRunning,
			GrantedPermissions: []plugin.Permission{plugin.PermUISlot, plugin.PermWorkspaceRead},
			Manifest: plugin.Manifest{
				ID:      "mycode-workspace-insights",
				Name:    sdui.LocalizedText{"zh-Hans": "工作区洞察", "en": "Workspace Insights"},
				Version: "1.0.1",
				Runtime: plugin.RuntimeSidecar,
			},
		},
		{
			ID:                 "mycode-safe-bump",
			CurrentVersion:     "1.0.0",
			Enabled:            true,
			Verified:           true,
			State:              plugin.StateRunning,
			GrantedPermissions: []plugin.Permission{plugin.PermUISlot},
			Manifest: plugin.Manifest{
				ID:      "mycode-safe-bump",
				Name:    sdui.LocalizedText{"zh-Hans": "安全小更新", "en": "Safe Bump"},
				Version: "1.0.0",
				Runtime: plugin.RuntimeSidecar,
			},
		},
		{
			ID:                 "mycode-up-to-date",
			CurrentVersion:     "2.0.0",
			Enabled:            true,
			Verified:           true,
			State:              plugin.StateRunning,
			GrantedPermissions: []plugin.Permission{plugin.PermUISlot},
			Manifest: plugin.Manifest{
				ID:      "mycode-up-to-date",
				Name:    sdui.LocalizedText{"zh-Hans": "已最新", "en": "Up To Date"},
				Version: "2.0.0",
				Runtime: plugin.RuntimeWasm,
			},
		},
		{
			ID:             "mycode-newer-local",
			CurrentVersion: "2.1.0",
			Enabled:        true,
			Manifest: plugin.Manifest{
				ID:      "mycode-newer-local",
				Name:    sdui.LocalizedText{"en": "Newer Local"},
				Version: "2.1.0",
				Runtime: plugin.RuntimeWasm,
			},
		},
	}

	catalog := []plugin.CatalogEntry{
		{
			Verified:  true,
			LocalPath: "/tmp/insights-1.5.0.mcpkg",
			Manifest: plugin.Manifest{
				ID:          "mycode-workspace-insights",
				Name:        sdui.LocalizedText{"zh-Hans": "工作区洞察", "en": "Workspace Insights"},
				Version:     "1.5.0",
				Runtime:     plugin.RuntimeSidecar,
				Permissions: []plugin.Permission{plugin.PermUISlot, plugin.PermWorkspaceRead},
			},
		},
		{
			Verified:  true,
			LocalPath: "/tmp/insights-2.0.0.mcpkg",
			Manifest: plugin.Manifest{
				ID:          "mycode-workspace-insights",
				Name:        sdui.LocalizedText{"zh-Hans": "工作区洞察", "en": "Workspace Insights"},
				Version:     "2.0.0",
				Runtime:     plugin.RuntimeSidecar,
				Permissions: []plugin.Permission{plugin.PermUISlot, plugin.PermWorkspaceRead, plugin.PermWorkspaceWrite},
			},
		},
		{
			Verified:  true,
			LocalPath: "/tmp/safe-1.1.0.mcpkg",
			Manifest: plugin.Manifest{
				ID:          "mycode-safe-bump",
				Name:        sdui.LocalizedText{"zh-Hans": "安全小更新", "en": "Safe Bump"},
				Version:     "1.1.0",
				Runtime:     plugin.RuntimeSidecar,
				Permissions: []plugin.Permission{plugin.PermUISlot, plugin.PermKVStorage},
			},
		},
		{
			Verified: true,
			Manifest: plugin.Manifest{
				ID:      "mycode-up-to-date",
				Version: "2.0.0",
				Runtime: plugin.RuntimeWasm,
			},
		},
		{
			Verified: true,
			Manifest: plugin.Manifest{
				ID:      "mycode-newer-local",
				Version: "2.0.0",
				Runtime: plugin.RuntimeWasm,
			},
		},
	}

	updates := computePluginUpdates(installed, catalog)
	if len(updates) != 2 {
		t.Fatalf("expected 2 available updates, got %d: %+v", len(updates), updates)
	}

	insUpd, ok := updates["mycode-workspace-insights"]
	if !ok {
		t.Fatal("missing update entry for mycode-workspace-insights")
	}
	if insUpd.Catalog.Manifest.Version != "2.0.0" {
		t.Fatalf("expected highest catalog version 2.0.0, got %s", insUpd.Catalog.Manifest.Version)
	}
	if !insUpd.HasNewHighRiskPerm {
		t.Fatal("expected HasNewHighRiskPerm=true when workspace.write is newly requested")
	}
	if !slices.Equal(insUpd.NewPermissions, []plugin.Permission{plugin.PermWorkspaceWrite}) {
		t.Fatalf("expected NewPermissions=[workspace.write], got %v", insUpd.NewPermissions)
	}

	safeUpd, ok := updates["mycode-safe-bump"]
	if !ok {
		t.Fatal("missing update entry for mycode-safe-bump")
	}
	if safeUpd.HasNewHighRiskPerm {
		t.Fatal("expected HasNewHighRiskPerm=false when only kv.storage is added")
	}
	if !slices.Equal(safeUpd.NewPermissions, []plugin.Permission{plugin.PermKVStorage}) {
		t.Fatalf("expected NewPermissions=[kv.storage], got %v", safeUpd.NewPermissions)
	}
}

func TestPluginCenterUpdateFlowDetailAndSidebarIndicator(t *testing.T) {
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close(ctx)
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()
	app.Plugins = mgr
	app.RefreshPluginUI()

	app.pluginUI.installed = []plugin.InstalledPlugin{
		{
			ID:                 "mycode-workspace-insights",
			CurrentVersion:     "1.0.1",
			Enabled:            true,
			Verified:           true,
			State:              plugin.StateRunning,
			GrantedPermissions: []plugin.Permission{plugin.PermUISlot, plugin.PermWorkspaceRead},
			Manifest: plugin.Manifest{
				ID:          "mycode-workspace-insights",
				Name:        sdui.LocalizedText{"zh-Hans": "工作区洞察", "en": "Workspace Insights"},
				Description: sdui.LocalizedText{"zh-Hans": "多仓库健康与工作区治理中心"},
				Version:     "1.0.1",
				Author:      "MyCode Official",
				Runtime:     plugin.RuntimeSidecar,
				Permissions: []plugin.Permission{plugin.PermUISlot, plugin.PermWorkspaceRead},
			},
		},
		{
			ID:                 "mycode-up-to-date",
			CurrentVersion:     "1.2.0",
			Enabled:            true,
			Verified:           true,
			State:              plugin.StateRunning,
			GrantedPermissions: []plugin.Permission{plugin.PermUISlot},
			Manifest: plugin.Manifest{
				ID:          "mycode-up-to-date",
				Name:        sdui.LocalizedText{"zh-Hans": "已最新插件", "en": "Up To Date Plugin"},
				Description: sdui.LocalizedText{"zh-Hans": "已是最新版本"},
				Version:     "1.2.0",
				Author:      "MyCode Official",
				Runtime:     plugin.RuntimeWasm,
				Permissions: []plugin.Permission{plugin.PermUISlot},
			},
		},
	}
	app.pluginUI.catalog = []plugin.CatalogEntry{
		{
			Verified:     true,
			Installed:    true,
			InstalledVer: "1.0.1",
			Source:       "catalog",
			LocalPath:    "/tmp/mycode-workspace-insights-2.0.0.mcpkg",
			Manifest: plugin.Manifest{
				ID:          "mycode-workspace-insights",
				Name:        sdui.LocalizedText{"zh-Hans": "工作区洞察", "en": "Workspace Insights"},
				Description: sdui.LocalizedText{"zh-Hans": "多仓库健康与工作区治理中心 v2"},
				Version:     "2.0.0",
				Author:      "MyCode Official",
				Runtime:     plugin.RuntimeSidecar,
				Permissions: []plugin.Permission{plugin.PermUISlot, plugin.PermWorkspaceRead, plugin.PermWorkspaceWrite},
			},
		},
		{
			Verified:     true,
			Installed:    true,
			InstalledVer: "1.2.0",
			Source:       "catalog",
			Manifest: plugin.Manifest{
				ID:          "mycode-up-to-date",
				Name:        sdui.LocalizedText{"zh-Hans": "已最新插件", "en": "Up To Date Plugin"},
				Version:     "1.2.0",
				Author:      "MyCode Official",
				Runtime:     plugin.RuntimeWasm,
				Permissions: []plugin.Permission{plugin.PermUISlot},
			},
		},
	}
	app.pluginUI.snapshotLoaded = true
	app.markPluginUIAll()
	app.OpenPluginCenter()
	app.Sync()
	tester.Resize(1360, 860)
	tester.Frame()

	// 1. Sidebar update indicator count is active.
	if got := app.pluginUpdateCount(); got != 1 {
		t.Fatalf("expected pluginUpdateCount()=1, got %d", got)
	}

	// 2. Installed tab renders available-updates banner, badge, and upgrade CTA.
	for _, want := range []string{
		"发现 1 个插件可更新：工作区洞察 v1.0.1 → v2.0.0",
		"含新增权限，升级前需确认授权",
		"仅看可更新 (1)",
		"可更新 v2.0.0",
		"更新至 v2.0.0",
		"已最新插件",
	} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("missing %q on Installed tab; texts=%v", want, tester.Texts())
		}
	}

	// 3. Clicking "仅看可更新 (1)" hides up-to-date plugins and switches button to "显示全部".
	if err := tester.Click("仅看可更新 (1)"); err != nil {
		t.Fatalf("click filter toggle: %v", err)
	}
	tester.Frame()
	if _, ok := tester.Find("已最新插件"); ok {
		t.Fatal("expected up-to-date plugin to be hidden when updates-only filter is active")
	}
	if _, ok := tester.Find("显示全部"); !ok {
		t.Fatalf("expected filter toggle to switch to 显示全部; texts=%v", tester.Texts())
	}

	// 4. Clicking upgrade CTA on a high-risk update opens Permission Review modal with 新增 diff badge.
	if err := tester.Click("更新至 v2.0.0"); err != nil {
		t.Fatalf("click upgrade CTA: %v", err)
	}
	tester.Frame()
	st := app.ensurePluginCenterState()
	if !st.permModalOpen.Peek() || !st.permIsUpgrade {
		t.Fatalf("expected permModalOpen=true and permIsUpgrade=true, got open=%v upgrade=%v", st.permModalOpen.Peek(), st.permIsUpgrade)
	}
	if !st.permPrevGranted[plugin.PermWorkspaceRead] || st.permPrevGranted[plugin.PermWorkspaceWrite] {
		t.Fatalf("unexpected permPrevGranted map: %+v", st.permPrevGranted)
	}
	for _, want := range []string{
		"本次升级新增了 1 项权限，确认后即可完成更新并热重载插件。",
		"新增",
		"确认授权并更新",
	} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("missing %q in permission review modal; texts=%v", want, tester.Texts())
		}
	}

	// Close modal and open Plugin Detail page to verify detail upgrade strip.
	st.permModalOpen.Set(false)
	app.openInstalledPluginDetail("mycode-workspace-insights")
	app.Sync()
	tester.Frame()
	for _, want := range []string{
		"可更新 v2.0.0",
		"发现新版本 v2.0.0（当前 v1.0.1）",
		"本次升级新增权限：workspace.write",
		"更新至 v2.0.0",
	} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("missing %q on Plugin Detail page; texts=%v", want, tester.Texts())
		}
	}
}

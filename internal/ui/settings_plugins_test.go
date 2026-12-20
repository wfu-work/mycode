package mycodeui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestPluginSettingsGroupHybridAndAutoSchema(t *testing.T) {
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	// 1. Hybrid plugin: declares both settings_tabs (Arc SDUI) and config_schema.
	hybridManifest := plugin.Manifest{
		ID:          "demo-hybrid-sync",
		Version:     "1.2.0",
		Runtime:     plugin.RuntimeInProcess,
		Name:        sdui.LocalizedText{"en": "Hybrid Sync", "zh-Hans": "混合同步"},
		Description: sdui.LocalizedText{"en": "LAN & Relay mobile sync", "zh-Hans": "局域网与中转远程同步"},
		Permissions: []plugin.Permission{plugin.PermUISlot},
		SettingsTabs: []sdui.SettingsTabDeclaration{
			{
				ID:       "mobile",
				Title:    sdui.LocalizedText{"en": "Mobile Sync", "zh-Hans": "手机远程同步"},
				Icon:     "smartphone",
				Keywords: "lan qr relay pair",
				Priority: 10,
			},
		},
		ConfigSchema: []plugin.ConfigField{
			{
				Key:        "relay_mode",
				Label:      sdui.LocalizedText{"en": "Relay Mode", "zh-Hans": "中转模式"},
				Type:       "select",
				Options:    []string{"lan", "relay"},
				DefaultVal: "lan",
			},
			{
				Key:    "relay_token",
				Label:  sdui.LocalizedText{"en": "Relay Token", "zh-Hans": "中转令牌"},
				Type:   "string",
				Secret: true,
			},
		},
	}
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 hybridManifest.ID,
		CurrentVersion:     hybridManifest.Version,
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateRunning,
		Source:             "builtin",
		Manifest:           hybridManifest,
		GrantedPermissions: hybridManifest.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			if req.Kind == "settings" {
				return &sdui.UIResponse{
					Root: &sdui.UINode{
						ID:   "hybrid-sdui-card",
						Kind: sdui.NodeCard,
						Props: map[string]any{
							"title":    "Live Sync Card",
							"subtitle": "Custom SDUI surface",
						},
					},
				}, nil
			}
			return &sdui.UIResponse{}, nil
		},
	}); err != nil {
		t.Fatalf("register hybrid plugin: %v", err)
	}

	// 2. Config-schema-only plugin: no settings_tabs; must auto-inject into Plugin Settings group.
	quotaManifest := plugin.Manifest{
		ID:          "demo-quota-cfg",
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeInProcess,
		Name:        sdui.LocalizedText{"en": "Quota Monitor", "zh-Hans": "配额监控"},
		Description: sdui.LocalizedText{"en": "Track CLI usage quotas", "zh-Hans": "实时追踪模型配额"},
		ConfigSchema: []plugin.ConfigField{
			{
				Key:        "enabled_alerts",
				Label:      sdui.LocalizedText{"en": "Threshold Alerts", "zh-Hans": "阈值提醒"},
				Type:       "bool",
				DefaultVal: true,
			},
			{
				Key:         "poll_mode",
				Label:       sdui.LocalizedText{"en": "Polling Mode", "zh-Hans": "轮询策略"},
				Description: sdui.LocalizedText{"en": "Control polling interval", "zh-Hans": "控制配额拉取频率"},
				Type:        "select",
				Options:     []string{"fast", "balanced", "eco"},
				DefaultVal:  "balanced",
			},
			{
				Key:    "api_secret",
				Label:  sdui.LocalizedText{"en": "API Secret", "zh-Hans": "接口密钥"},
				Type:   "string",
				Secret: true,
			},
		},
	}
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:             quotaManifest.ID,
		CurrentVersion: quotaManifest.Version,
		Enabled:        true,
		Verified:       true,
		State:          plugin.StateRunning,
		Source:         "builtin",
		Manifest:       quotaManifest,
	}, &pluginhost.InProcessHandler{}); err != nil {
		t.Fatalf("register quota plugin: %v", err)
	}

	// 3. Disabled plugin: must stay hidden from Plugin Settings nav group.
	disabledManifest := plugin.Manifest{
		ID:      "demo-disabled-cfg",
		Version: "0.9.0",
		Runtime: plugin.RuntimeInProcess,
		Name:    sdui.LocalizedText{"en": "Disabled Tool", "zh-Hans": "已停用插件"},
		ConfigSchema: []plugin.ConfigField{
			{Key: "token", Label: sdui.LocalizedText{"en": "Token", "zh-Hans": "令牌"}, Type: "string"},
		},
	}
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:             disabledManifest.ID,
		CurrentVersion: disabledManifest.Version,
		Enabled:        false,
		State:          plugin.StateDisabled,
		Source:         "builtin",
		Manifest:       disabledManifest,
	}, &pluginhost.InProcessHandler{}); err != nil {
		t.Fatalf("register disabled plugin: %v", err)
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.AttachPluginManager(mgr)
	app.ShowSettings = true
	app.Sync()
	tester.Frame()

	// Verify entries & icon mapping.
	entries := app.allPluginSettingsEntries()
	if len(entries) != 2 {
		t.Fatalf("expected 2 enabled plugin settings entries, got %d: %+v", len(entries), entries)
	}
	if entries[0].PluginID != "demo-hybrid-sync" || !entries[0].HasSDUI || !entries[0].HasConfig {
		t.Fatalf("expected hybrid entry first with HasSDUI+HasConfig, got %+v", entries[0])
	}
	if resolvePluginSettingsIcon(entries[0]) != icons.smartphone {
		t.Fatalf("expected explicit smartphone icon for hybrid plugin")
	}
	if entries[1].PluginID != "demo-quota-cfg" || entries[1].HasSDUI || !entries[1].HasConfig {
		t.Fatalf("expected auto-schema entry second with HasConfig only, got %+v", entries[1])
	}
	if resolvePluginSettingsIcon(entries[1]) != icons.gauge {
		t.Fatalf("expected inferred gauge icon for quota plugin")
	}

	// Verify dedicated "插件设置" group visible without redundant "Manage plugins…" shortcut; disabled plugin hidden.
	if !tester.HasText(app.t("settings.group.pluginSettings")) {
		t.Fatalf("expected Plugin Settings group header, got %v", tester.Texts())
	}
	if !tester.HasText("手机远程同步") || !tester.HasText("配额监控") {
		t.Fatalf("expected both enabled plugin entries in Settings nav rail, got %v", tester.Texts())
	}
	if tester.HasText("已停用插件") {
		t.Fatalf("disabled plugin must not appear in Plugin Settings nav rail")
	}
	if tester.HasText(app.t("settings.pluginSettings.manageMore")) {
		t.Fatalf("did not expect Manage plugins shortcut inside Plugin Settings group")
	}

	// Click Hybrid plugin -> verify custom SDUI + native Configuration & Secrets + AES-256-GCM badge!
	if err := tester.Click("手机远程同步"); err != nil {
		t.Fatalf("click hybrid plugin nav item: %v", err)
	}
	tester.Frame()
	if app.pluginUI.activeSettingsKey != pluginSettingsTabKey("demo-hybrid-sync", "mobile") {
		t.Fatalf("unexpected activeSettingsKey: %q", app.pluginUI.activeSettingsKey)
	}
	if !tester.HasText("Live Sync Card") {
		t.Fatalf("expected hybrid custom SDUI card rendered, got %v", tester.Texts())
	}
	if !tester.HasText(app.t("settings.pluginSettings.configSection")) || !tester.HasText("AES-256-GCM") {
		t.Fatalf("expected hybrid host config section & AES-256-GCM badge, got %v", tester.Texts())
	}

	// Click Config-Schema-only plugin -> select "eco" option -> save config -> verify persisted!
	if err := tester.Click("配额监控"); err != nil {
		t.Fatalf("click quota plugin nav item: %v", err)
	}
	tester.Frame()
	if app.pluginUI.activeSettingsKey != pluginConfigSettingsKey("demo-quota-cfg") {
		t.Fatalf("unexpected activeSettingsKey for auto-schema plugin: %q", app.pluginUI.activeSettingsKey)
	}
	if !tester.HasText("轮询策略") || !tester.HasText("eco") {
		t.Fatalf("expected auto-generated select field for poll_mode, got %v", tester.Texts())
	}
	if err := tester.Click("eco"); err != nil {
		t.Fatalf("click select option eco: %v", err)
	}
	tester.Frame()
	if err := tester.Click(app.t("plugins.saveConfig")); err != nil {
		t.Fatalf("click save config: %v", err)
	}
	tester.Frame()
	savedPl, err := mgr.Get(ctx, "demo-quota-cfg")
	if err != nil || savedPl == nil {
		t.Fatalf("mgr.Get demo-quota-cfg: pl=%v err=%v", savedPl, err)
	}
	if got := savedPl.ConfigPlain["poll_mode"]; got != "eco" {
		t.Fatalf("expected persisted poll_mode=eco, got %#v", got)
	}

	// Test Settings search matching config_schema field key ("poll_mode") -> clicking jumps straight to page.
	app.pluginUI.activeSettingsKey = ""
	app.SettingsSection = settingsSecGeneral
	app.SettingsSearch = "poll_mode"
	app.Sync()
	tester.Frame()
	if !tester.HasText("配额监控") || !tester.HasText("轮询策略") {
		t.Fatalf("expected Settings search to match plugin config_schema field, got %v", tester.Texts())
	}
	if err := tester.Click(app.t("settings.group.pluginSettings") + " 配额监控"); err != nil {
		t.Fatalf("click matched plugin search row: %v", err)
	}
	tester.Frame()
	if app.SettingsSearch != "" || app.pluginUI.activeSettingsKey != pluginConfigSettingsKey("demo-quota-cfg") {
		t.Fatalf("expected search cleared and activeSettingsKey set, got search=%q key=%q", app.SettingsSearch, app.pluginUI.activeSettingsKey)
	}

	// Test Settings search matching settings_tabs keywords ("qr").
	app.SettingsSearch = "qr"
	app.Sync()
	tester.Frame()
	if !tester.HasText("手机远程同步") {
		t.Fatalf("expected keyword 'qr' to match hybrid sync settings tab, got %v", tester.Texts())
	}
	app.SettingsSearch = ""
	app.Sync()
	tester.Frame()

	// Test hot lifecycle sync: disabling the currently open auto-schema plugin resets activeSettingsKey safely.
	if err := mgr.SetEnabled(ctx, "demo-quota-cfg", false); err != nil {
		t.Fatalf("disable demo-quota-cfg: %v", err)
	}
	app.RefreshPluginUI()
	tester.Frame()
	if app.pluginUI.activeSettingsKey != "" {
		t.Fatalf("expected activeSettingsKey reset after disabling active plugin, got %q", app.pluginUI.activeSettingsKey)
	}
	if got := len(app.allPluginSettingsEntries()); got != 1 {
		t.Fatalf("expected 1 plugin settings entry remaining after disable, got %d", got)
	}

	// Test collapsible header toggle when viewing a system tab.
	if err := tester.Click(app.t("settings.group.pluginSettings")); err != nil {
		t.Fatalf("collapse plugin settings group: %v", err)
	}
	tester.Frame()
	if !app.pluginUI.settingsGroupCollapsed {
		t.Fatalf("expected settingsGroupCollapsed=true after toggle")
	}
	if err := tester.Click(app.t("settings.group.pluginSettings")); err != nil {
		t.Fatalf("re-expand plugin settings group: %v", err)
	}
	tester.Frame()
	if app.pluginUI.settingsGroupCollapsed {
		t.Fatalf("expected settingsGroupCollapsed=false after second toggle")
	}

	// Test "Plugin Details" button jumps cleanly from Settings into Plugin Center detail page.
	if err := tester.Click("手机远程同步"); err != nil {
		t.Fatalf("open hybrid plugin settings: %v", err)
	}
	tester.Frame()
	if err := tester.Click(app.t("settings.pluginSettings.openDetails")); err != nil {
		t.Fatalf("click Plugin Details button: %v", err)
	}
	tester.Frame()
	if app.ShowSettings || !app.ShowPluginCenter {
		t.Fatalf("expected transition from Settings to Plugin Center, got ShowSettings=%v ShowPluginCenter=%v", app.ShowSettings, app.ShowPluginCenter)
	}
	if got := app.ensurePluginCenterState().detailModeSig.Peek(); got != "installed:demo-hybrid-sync" {
		t.Fatalf("expected Plugin Center detail mode installed:demo-hybrid-sync, got %q", got)
	}
}

func TestPluginSettingsGroupSafeModeNotice(t *testing.T) {
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:  t.TempDir(),
		Role:     plugin.RoleDesktop,
		SafeMode: true,
	})
	if err != nil {
		t.Fatalf("NewManager safe mode: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.AttachPluginManager(mgr)
	app.ShowSettings = true
	app.Sync()
	tester.Frame()

	if entries := app.allPluginSettingsEntries(); len(entries) != 0 {
		t.Fatalf("expected 0 plugin settings entries in safe mode, got %d", len(entries))
	}
	if !tester.HasText(app.t("settings.group.pluginSettings")) || !tester.HasText(app.t("settings.pluginSettings.safeMode")) {
		t.Fatalf("expected Safe Mode notice inside Plugin Settings group, got %v", tester.Texts())
	}
}

func TestScheduledTasksAndIMMenuIcons(t *testing.T) {
	if icons.calendarClock == nil || icons.paperPlane == nil {
		t.Fatal("expected calendarClock and paperPlane icons to be initialized")
	}
	if got := resolvePluginSettingsIcon(pluginSettingsEntry{PluginID: "mycode-scheduled-tasks", IconName: "clock"}); got != icons.calendarClock {
		t.Fatal("expected mycode-scheduled-tasks settings entry to use calendarClock icon")
	}
	if got := resolvePluginSettingsIcon(pluginSettingsEntry{PluginID: "mycode-im-channels", IconName: "chat"}); got != icons.paperPlane {
		t.Fatal("expected mycode-im-channels settings entry to use paperPlane icon")
	}
	if got := resolveNamedPluginIcon("calendar-clock"); got != icons.calendarClock {
		t.Fatal("expected calendar-clock named icon to resolve to calendarClock")
	}
	if got := resolveNamedPluginIcon("paper-plane"); got != icons.paperPlane {
		t.Fatal("expected paper-plane named icon to resolve to paperPlane")
	}
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	if got := app.pluginPageIcon(&sdui.PageDeclaration{PluginID: "mycode-scheduled-tasks", Icon: "clock"}); got != icons.calendarClock {
		t.Fatal("expected mycode-scheduled-tasks page icon to resolve to calendarClock")
	}
	if got := app.pluginPageIcon(&sdui.PageDeclaration{PluginID: "mycode-im-channels", Icon: "chat"}); got != icons.paperPlane {
		t.Fatal("expected mycode-im-channels page icon to resolve to paperPlane")
	}
}

func TestSettingsAndOfficialPluginIconsAreDistinct(t *testing.T) {
	// Built-in Settings sidebar icons.
	seen := map[*ui.SVG]string{
		icons.sliders:     "settings:general",
		icons.paletteIcon: "settings:appearance",
		icons.keyboard:    "settings:shortcuts",
		icons.bell:        "settings:messageNotifications",
		icons.bot:         "settings:agents",
		icons.chatIcon:    "settings:chat",
		icons.info:        "settings:about",
		icons.scale:       "settings:licenses",
	}

	// Official plugins appearing in Settings -> Plugin Settings.
	pluginSettingsCases := []struct {
		entry pluginSettingsEntry
		want  *ui.SVG
	}{
		{pluginSettingsEntry{PluginID: "mycode-mobile-sync", IconName: "sync"}, icons.radioSync},
		{pluginSettingsEntry{PluginID: "mycode-prompt-library", IconName: "file"}, icons.file},
		{pluginSettingsEntry{PluginID: "mycode-workflow-templates", IconName: "workflow"}, icons.workflow},
		{pluginSettingsEntry{PluginID: "mycode-tool-guard", IconName: "shield"}, icons.shield},
		{pluginSettingsEntry{PluginID: "mycode-quota-monitor", IconName: "gauge"}, icons.gauge},
		{pluginSettingsEntry{PluginID: "mycode-ssh-remote", IconName: "server"}, icons.server},
		{pluginSettingsEntry{PluginID: "mycode-ui-customize", IconName: "palette"}, icons.paintbrush},
		{pluginSettingsEntry{PluginID: "mycode-model-catalog", IconName: "sparkles"}, icons.sparkles},
		{pluginSettingsEntry{PluginID: "mycode-browser-use", IconName: "globe"}, icons.globe},
		{pluginSettingsEntry{PluginID: "mycode-computer-use-macos", IconName: "monitor"}, icons.monitor},
		{pluginSettingsEntry{PluginID: "mycode-remote-view", IconName: "screen-cast"}, icons.screenCast},
		{pluginSettingsEntry{PluginID: "mycode-notify-bots", IconName: "bell"}, icons.megaphone},
		{pluginSettingsEntry{PluginID: "mycode-im-channels", IconName: "paper-plane"}, icons.paperPlane},
		{pluginSettingsEntry{PluginID: "mycode-scheduled-tasks", IconName: "calendar-clock"}, icons.calendarClock},
		{pluginSettingsEntry{PluginID: "mycode-live-tasks"}, icons.activity},
		{pluginSettingsEntry{PluginID: "mycode-linear-tracker"}, icons.kanban},
		{pluginSettingsEntry{PluginID: "mycode-device-mirror"}, icons.smartphone},
		{pluginSettingsEntry{PluginID: "mycode-agent-bots"}, icons.users},
	}
	for _, tc := range pluginSettingsCases {
		got := resolvePluginSettingsIcon(tc.entry)
		if got == nil {
			t.Fatalf("nil icon for %s", tc.entry.PluginID)
		}
		if got != tc.want {
			t.Fatalf("%s resolved to unexpected icon", tc.entry.PluginID)
		}
		if prev, dup := seen[got]; dup {
			t.Fatalf("duplicate Settings sidebar icon: %s shares icon with %s", tc.entry.PluginID, prev)
		}
		seen[got] = tc.entry.PluginID
	}

	// Hosts may still have the previous manifest's generic monitor hint.
	if resolvePluginSettingsIcon(pluginSettingsEntry{PluginID: "mycode-remote-view", IconName: "monitor"}) != icons.screenCast ||
		resolveNamedPluginIcon("screen-cast") != icons.screenCast {
		t.Fatal("remote desktop icon must remain distinct across versions")
	}

	// Verify all non-ACP official plugins also have distinct icons in Plugin Center.
	centerSeen := map[*ui.SVG]string{}
	nonACPPlugins := []struct {
		id   string
		rt   plugin.RuntimeKind
		want *ui.SVG
	}{
		{"mycode-mobile-sync", plugin.RuntimeSidecar, icons.radioSync},
		{"mycode-prompt-library", plugin.RuntimeSidecar, icons.file},
		{"mycode-workflow-templates", plugin.RuntimeSidecar, icons.workflow},
		{"mycode-tool-guard", plugin.RuntimeWasm, icons.shield},
		{"mycode-quota-monitor", plugin.RuntimeSidecar, icons.gauge},
		{"mycode-ssh-remote", plugin.RuntimeSidecar, icons.server},
		{"mycode-model-catalog", plugin.RuntimeSidecar, icons.sparkles},
		{"mycode-browser-use", plugin.RuntimeSidecar, icons.globe},
		{"mycode-computer-use-macos", plugin.RuntimeSidecar, icons.monitor},
		{"mycode-remote-view", plugin.RuntimeSidecar, icons.screenCast},
		{"mycode-notify-bots", plugin.RuntimeSidecar, icons.megaphone},
		{"mycode-im-channels", plugin.RuntimeSidecar, icons.paperPlane},
		{"mycode-scheduled-tasks", plugin.RuntimeSidecar, icons.calendarClock},
		{"mycode-live-tasks", plugin.RuntimeSidecar, icons.activity},
		{"mycode-linear-tracker", plugin.RuntimeSidecar, icons.kanban},
		{"mycode-device-mirror", plugin.RuntimeSidecar, icons.smartphone},
		{"mycode-agent-bots", plugin.RuntimeSidecar, icons.users},
		{"mycode-file-explorer", plugin.RuntimeSidecar, icons.folderTree},
		{"mycode-context-window", plugin.RuntimeSidecar, icons.layers},
		{"mycode-step-usage", plugin.RuntimeSidecar, icons.chartLine},
		{"mycode-mcp-hub", plugin.RuntimeSidecar, icons.plug},
		{"mycode-workspace-insights", plugin.RuntimeSidecar, icons.brain},
		{"mycode-ui-customize", plugin.RuntimeSidecar, icons.paintbrush},
	}
	for _, tc := range nonACPPlugins {
		got, _, _ := pluginVisualStyle(tc.id, tc.rt)
		if got == nil {
			t.Fatalf("nil pluginVisualStyle icon for %s", tc.id)
		}
		if got != tc.want {
			t.Fatalf("pluginVisualStyle(%q) returned unexpected icon", tc.id)
		}
		if prev, dup := centerSeen[got]; dup {
			t.Fatalf("duplicate Plugin Center icon: %s shares icon with %s", tc.id, prev)
		}
		centerSeen[got] = tc.id
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		// Render a visual contact sheet of the newly designed plugin icons at
		// both Settings sidebar size (14px) and Plugin Center tile size (38px).
		for _, tc := range []struct {
			name string
			dark bool
		}{{"light", false}, {"dark", true}} {
			pal := components.NewPalette(tc.dark)
			view := func() {
				ui.Current().SetTheme(components.UITheme(pal))
				ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(pal.SurfaceMuted), style.Padding(24), style.Gap(14)).Children(func() {
					ui.Text("Plugin Icon Visual Sheet").Style(style.FontSize(15), style.TextColor(pal.Text))
					for _, row := range []struct {
						id    string
						label string
						rt    plugin.RuntimeKind
					}{
						{"mycode-computer-use-macos", "电脑控制", plugin.RuntimeSidecar},
						{"mycode-remote-view", "远程桌面", plugin.RuntimeSidecar},
						{"mycode-notify-bots", "通知机器人 (megaphone)", plugin.RuntimeSidecar},
						{"mycode-live-tasks", "实时任务监控 (activity)", plugin.RuntimeSidecar},
						{"mycode-linear-tracker", "工单追踪 (kanban)", plugin.RuntimeSidecar},
						{"mycode-agent-bots", "角色协作 (users)", plugin.RuntimeSidecar},
						{"mycode-context-window", "上下文窗口 (layers)", plugin.RuntimeSidecar},
						{"mycode-mcp-hub", "MCP 市场 (plug)", plugin.RuntimeSidecar},
						{"mycode-step-usage", "调用明细 (chartLine)", plugin.RuntimeSidecar},
						{"mycode-prompt-library", "提示词模板 (file)", plugin.RuntimeSidecar},
					} {
						ic, bg, fg := pluginVisualStyle(row.id, row.rt)
						ui.Row().Style(style.Align(style.Center), style.Gap(16)).Children(func() {
							// 14px sidebar style
							ui.Row().Style(style.Width(210), style.Padding(6, 10), style.Radius(8), style.Background(pal.Surface), style.Align(style.Center), style.Gap(8)).Children(func() {
								ui.Icon(ic).Style(style.FontSize(14), style.TextColor(pal.IconMuted))
								ui.Text(row.label).Style(style.FontSize(13), style.TextColor(pal.Text))
							})
							// 38px tile style (Plugin Center / Settings header)
							ui.Box().Style(style.Width(38), style.Height(38), style.Radius(10), style.Background(bg), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
								ui.Icon(ic).Style(style.FontSize(18), style.TextColor(fg))
							})
						})
					}
				})
			}
			tester := ui.NewTester(view, 420, 600)
			tester.Frame()
			savePNG(t, filepath.Join(dir, "plugin-icons-sheet-"+tc.name+".png"), tester.Image())
		}
	}
}

func TestComputerUseSettingsTabManifestAndRender(t *testing.T) {
	rawManifest, err := os.ReadFile(filepath.Join("..", "..", "plugins", "computer-use-macos", "manifest.json"))
	if err != nil {
		t.Fatalf("read computer-use-macos manifest: %v", err)
	}
	var mf plugin.Manifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		t.Fatalf("unmarshal computer-use-macos manifest: %v", err)
	}
	if got := mf.Name.Resolve("zh-Hans", ""); got != "电脑控制" {
		t.Fatalf("expected zh-Hans plugin name 电脑控制, got %q", got)
	}
	if len(mf.SettingsTabs) != 1 || mf.SettingsTabs[0].ID != "computer_settings" || mf.SettingsTabs[0].Title.Resolve("zh-Hans", "") != "电脑控制" {
		t.Fatalf("expected computer_settings tab titled 电脑控制, got %+v", mf.SettingsTabs)
	}
	if len(mf.ConfigSchema) != 0 {
		t.Fatalf("expected custom SDUI settings without duplicate raw config_schema form, got %d fields", len(mf.ConfigSchema))
	}

	var sduiResp sdui.UIResponse
	if dumpPath := os.Getenv("MYCODE_LOAD_CU_SDUI"); dumpPath != "" {
		if b, rerr := os.ReadFile(dumpPath); rerr == nil {
			if uerr := json.Unmarshal(b, &sduiResp); uerr != nil {
				t.Fatalf("unmarshal dumped SDUI: %v", uerr)
			}
		}
	}
	if sduiResp.Root == nil {
		sduiResp.Root = &sdui.UINode{
			ID:    "cu-settings-root",
			Kind:  sdui.NodeColumn,
			Props: map[string]any{"gap": 14},
			Children: []sdui.UINode{
				{
					ID:   "cu-core-card",
					Kind: sdui.NodeCard,
					Props: map[string]any{
						"title":          sdui.LocalizedText{"zh-Hans": "电脑控制（macOS）", "en": "Computer Use (macOS)"},
						"badge":          sdui.LocalizedText{"zh-Hans": "需要授予权限", "en": "Permissions required"},
						"badge_tone":     "warning",
						"variant":        "tonal",
						"header_divider": true,
					},
					Children: []sdui.UINode{
						{
							ID:       "cu-sw-enabled",
							Kind:     sdui.NodeSwitch,
							BindKey:  "enabled",
							ActionID: "toggle_enabled",
							Props: map[string]any{
								"label":    sdui.LocalizedText{"zh-Hans": "启用电脑控制", "en": "Enable Computer Use"},
								"subtitle": sdui.LocalizedText{"zh-Hans": "需要先在下方开启 macOS 辅助功能与录屏权限，关闭后立即全局急停。", "en": "Requires macOS permissions."},
								"checked":  true,
							},
						},
						{
							ID:       "cu-sw-auto-allow",
							Kind:     sdui.NodeSwitch,
							BindKey:  "auto_allow_apps",
							ActionID: "toggle_auto_allow",
							Props: map[string]any{
								"label":    sdui.LocalizedText{"zh-Hans": "自动允许桌面应用", "en": "Auto-allow desktop apps"},
								"subtitle": sdui.LocalizedText{"zh-Hans": "跳过逐应用授权提示（终端、密码管理器和系统设置仍会被拦截）。", "en": "Skip prompts for standard apps."},
								"checked":  false,
							},
						},
					},
				},
			},
		}
	}

	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	inProcManifest := mf
	inProcManifest.Runtime = plugin.RuntimeInProcess
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 inProcManifest.ID,
		CurrentVersion:     inProcManifest.Version,
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateRunning,
		Source:             "official",
		Manifest:           inProcManifest,
		GrantedPermissions: inProcManifest.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			return &sduiResp, nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.AttachPluginManager(mgr)
	app.ShowSettings = true
	app.Sync()
	tester.Frame()

	entryKey := pluginSettingsTabKey(mf.ID, "computer_settings")
	app.selectPluginSettingsEntry(entryKey)
	app.Sync()
	tester.Frame()
	for range 15 {
		time.Sleep(15 * time.Millisecond)
		app.Sync()
		tester.Frame()
		if tester.HasText("电脑控制（macOS）") {
			break
		}
	}

	for _, want := range []string{"电脑控制", "电脑控制（macOS）", "启用电脑控制", "自动允许桌面应用"} {
		if !tester.HasText(want) {
			t.Fatalf("expected text %q in Computer Use settings page, got %v", want, tester.Texts())
		}
	}
	if tester.HasText("桌面控制") {
		t.Fatalf("unexpected legacy title 桌面控制 still present in Settings UI: %v", tester.Texts())
	}
	if tester.HasText("参数配置与加密凭证") {
		t.Fatalf("expected raw config_schema card removed in favor of pure Meso SDUI")
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(dir, "computer-use-settings-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(dir, "computer-use-settings-dark-zh.png"), tester.Image())
	}
}

func TestBrowserUseSettingsTabManifestAndRender(t *testing.T) {
	rawManifest, err := os.ReadFile(filepath.Join("..", "..", "plugins", "browser-use", "manifest.json"))
	if err != nil {
		t.Fatalf("read browser-use manifest: %v", err)
	}
	var mf plugin.Manifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		t.Fatalf("unmarshal browser-use manifest: %v", err)
	}
	if got := mf.Name.Resolve("zh-Hans", ""); got != "浏览器操作" {
		t.Fatalf("expected zh-Hans plugin name 浏览器操作, got %q", got)
	}
	if len(mf.SettingsTabs) != 1 || mf.SettingsTabs[0].ID != "browser_settings" || mf.SettingsTabs[0].Title.Resolve("zh-Hans", "") != "浏览器操作" {
		t.Fatalf("expected browser_settings tab titled 浏览器操作, got %+v", mf.SettingsTabs)
	}
	if len(mf.ConfigSchema) != 0 {
		t.Fatalf("expected custom SDUI settings without duplicate raw config_schema form, got %d fields", len(mf.ConfigSchema))
	}

	var sduiResp sdui.UIResponse
	if dumpPath := os.Getenv("MYCODE_LOAD_BU_SDUI"); dumpPath != "" {
		if b, rerr := os.ReadFile(dumpPath); rerr == nil {
			if uerr := json.Unmarshal(b, &sduiResp); uerr != nil {
				t.Fatalf("unmarshal dumped Browser Use SDUI: %v", uerr)
			}
		}
	}
	if sduiResp.Root == nil {
		sduiResp.Root = &sdui.UINode{
			ID:    "browser-settings-root",
			Kind:  sdui.NodeColumn,
			Props: map[string]any{"gap": 14},
			Children: []sdui.UINode{
				{
					ID:   "b-core-card",
					Kind: sdui.NodeCard,
					Props: map[string]any{
						"title":          sdui.LocalizedText{"zh-Hans": "浏览器操作", "en": "Browser Use"},
						"badge":          sdui.LocalizedText{"zh-Hans": "未安装扩展", "en": "Extension not installed"},
						"badge_tone":     "neutral",
						"variant":        "tonal",
						"header_divider": true,
					},
					Children: []sdui.UINode{
						{
							ID:       "b-sw-user-browser",
							Kind:     sdui.NodeSwitch,
							BindKey:  "user_browser_enabled",
							ActionID: "toggle_user_browser",
							Props: map[string]any{
								"label":    sdui.LocalizedText{"zh-Hans": "操作你的浏览器（Chrome 扩展）", "en": "Operate your browser"},
								"subtitle": sdui.LocalizedText{"zh-Hans": "请先在下方加载 MyCode 浏览器扩展并注册原生主机。", "en": "Install extension below."},
								"checked":  false,
							},
						},
						{
							ID:       "b-sw-headless",
							Kind:     sdui.NodeSwitch,
							BindKey:  "headless_browser_enabled",
							ActionID: "toggle_headless_browser",
							Props: map[string]any{
								"label":    sdui.LocalizedText{"zh-Hans": "无头浏览器（Chromium）", "en": "Headless Browser (Chromium)"},
								"subtitle": sdui.LocalizedText{"zh-Hans": "在后台运行独立的无头 Chromium，无需浏览器扩展。（Chrome 已就绪）", "en": "Isolated headless Chromium."},
								"checked":  true,
							},
						},
					},
				},
			},
		}
	}

	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	inProcManifest := mf
	inProcManifest.Runtime = plugin.RuntimeInProcess
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 inProcManifest.ID,
		CurrentVersion:     inProcManifest.Version,
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateRunning,
		Source:             "official",
		Manifest:           inProcManifest,
		GrantedPermissions: inProcManifest.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			return &sduiResp, nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.AttachPluginManager(mgr)
	app.ShowSettings = true
	app.Sync()
	tester.Frame()

	entryKey := pluginSettingsTabKey(mf.ID, "browser_settings")
	app.selectPluginSettingsEntry(entryKey)
	app.Sync()
	tester.Frame()
	for range 15 {
		time.Sleep(15 * time.Millisecond)
		app.Sync()
		tester.Frame()
		if tester.HasText("操作你的浏览器（Chrome 扩展）") {
			break
		}
	}

	for _, want := range []string{"浏览器操作", "操作你的浏览器（Chrome 扩展）", "无头浏览器（Chromium）"} {
		if !tester.HasText(want) {
			t.Fatalf("expected text %q in Browser Use settings page, got %v", want, tester.Texts())
		}
	}
	if tester.HasText("浏览器自动化") {
		t.Fatalf("unexpected legacy title 浏览器自动化 still present in Settings UI: %v", tester.Texts())
	}
	if tester.HasText("参数配置与加密凭证") {
		t.Fatalf("expected raw config_schema card removed in favor of pure Meso SDUI")
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(dir, "browser-use-settings-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(dir, "browser-use-settings-dark-zh.png"), tester.Image())
	}
}

func TestSSHRemoteSettingsTabManifestAndRender(t *testing.T) {
	rawManifest, err := os.ReadFile(filepath.Join("..", "..", "plugins", "ssh-remote", "manifest.json"))
	if err != nil {
		t.Fatalf("read ssh-remote manifest: %v", err)
	}
	var mf plugin.Manifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		t.Fatalf("unmarshal ssh-remote manifest: %v", err)
	}
	if err := plugin.ValidateManifest(mf); err != nil {
		t.Fatalf("ValidateManifest(ssh-remote): %v", err)
	}
	if got := mf.Name.Resolve("zh-Hans", ""); got != "SSH 远程开发" {
		t.Fatalf("expected zh-Hans plugin name SSH 远程开发, got %q", got)
	}
	if len(mf.SettingsTabs) != 1 || mf.SettingsTabs[0].ID != "ssh_settings" || mf.SettingsTabs[0].Title.Resolve("zh-Hans", "") != "SSH 远程开发" {
		t.Fatalf("expected ssh_settings tab titled SSH 远程开发, got %+v", mf.SettingsTabs)
	}
	if len(mf.ConfigSchema) != 0 {
		t.Fatalf("expected pure Meso SDUI settings without duplicate raw config_schema form, got %d fields", len(mf.ConfigSchema))
	}

	var sduiResp sdui.UIResponse
	if dumpPath := os.Getenv("MYCODE_LOAD_SSH_SDUI"); dumpPath != "" {
		if b, rerr := os.ReadFile(dumpPath); rerr == nil {
			if uerr := json.Unmarshal(b, &sduiResp); uerr != nil {
				t.Fatalf("unmarshal dumped SSH Remote SDUI: %v", uerr)
			}
		}
	}
	if sduiResp.Root == nil {
		sduiResp.Root = &sdui.UINode{
			ID:    "ssh-settings-root",
			Kind:  sdui.NodeColumn,
			Props: map[string]any{"gap": 14},
			Children: []sdui.UINode{
				{
					ID:   "ssh-overview-card",
					Kind: sdui.NodeCard,
					Props: map[string]any{
						"title":          sdui.LocalizedText{"zh-Hans": "SSH 远程开发", "en": "SSH Remote Dev"},
						"badge":          sdui.LocalizedText{"zh-Hans": "在线 1 / 1 台主机", "en": "1 / 1 Online"},
						"badge_tone":     "success",
						"variant":        "tonal",
						"header_divider": true,
					},
					Children: []sdui.UINode{
						{
							ID:   "ssh-demo-row",
							Kind: sdui.NodeText,
							Props: map[string]any{
								"text": sdui.LocalizedText{"zh-Hans": "本机 SSH Agent 与私钥", "en": "Local SSH Agent & Keys"},
								"size": 13,
							},
						},
					},
				},
			},
		}
	}

	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	inProcManifest := mf
	inProcManifest.Runtime = plugin.RuntimeInProcess
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 inProcManifest.ID,
		CurrentVersion:     inProcManifest.Version,
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateRunning,
		Source:             "official",
		Manifest:           inProcManifest,
		GrantedPermissions: inProcManifest.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			return &sduiResp, nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.AttachPluginManager(mgr)
	app.ShowSettings = true
	app.Sync()
	tester.Frame()

	// Verify Connectivity group is gone and Chat moved under Workspace & Agents.
	if tester.HasText(app.t("settings.group.connectivity")) {
		t.Fatalf("expected removed Connectivity group to stay hidden, got %v", tester.Texts())
	}
	if !tester.HasText(app.t("settings.group.workspace")) || !tester.HasText(app.t("settings.nav.chat")) {
		t.Fatalf("expected Workspace & Agents group to contain Chat, got %v", tester.Texts())
	}

	entryKey := pluginSettingsTabKey(mf.ID, "ssh_settings")
	app.selectPluginSettingsEntry(entryKey)
	app.Sync()
	tester.Frame()
	for range 15 {
		time.Sleep(15 * time.Millisecond)
		app.Sync()
		tester.Frame()
		if tester.HasText("本机 SSH Agent 与私钥") {
			break
		}
	}

	for _, want := range []string{"SSH 远程开发", "本机 SSH Agent 与私钥"} {
		if !tester.HasText(want) {
			t.Fatalf("expected text %q in SSH Remote settings page, got %v", want, tester.Texts())
		}
	}
	if tester.HasText("参数配置与加密凭证") {
		t.Fatalf("expected raw config_schema card removed in favor of pure Meso SDUI")
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(dir, "ssh-remote-settings-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(dir, "ssh-remote-settings-dark-zh.png"), tester.Image())
	}
}

func TestAgentBotsSettingsTabAndWorkbenchRender(t *testing.T) {
	rawManifest, err := os.ReadFile(filepath.Join("..", "..", "plugins", "agent-bots", "manifest.json"))
	if err != nil {
		t.Fatalf("read agent-bots manifest: %v", err)
	}
	var mf plugin.Manifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		t.Fatalf("unmarshal agent-bots manifest: %v", err)
	}
	if err := plugin.ValidateManifest(mf); err != nil {
		t.Fatalf("ValidateManifest(agent-bots): %v", err)
	}
	if !mf.LazyActivation {
		t.Fatal("expected mycode-agent-bots to keep lazy_activation=true")
	}
	if len(mf.SettingsTabs) != 1 || mf.SettingsTabs[0].ID != "bots" {
		t.Fatalf("expected dedicated settings_tabs[0].id=bots, got %+v", mf.SettingsTabs)
	}
	if len(mf.ConfigSchema) != 0 {
		t.Fatalf("expected pure Meso SDUI settings without duplicate raw config_schema form, got %d fields", len(mf.ConfigSchema))
	}

	loadDump := func(name string) *sdui.UIResponse {
		dir := os.Getenv("MYCODE_LOAD_BOTS_SDUI_DIR")
		if dir == "" {
			return nil
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil
		}
		var out sdui.UIResponse
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
		return &out
	}

	settingsResp := loadDump("settings.json")
	if settingsResp == nil {
		settingsResp = &sdui.UIResponse{Root: &sdui.UINode{
			ID: "bots-settings-root", Kind: sdui.NodeColumn, Props: map[string]any{"gap": 14},
			Children: []sdui.UINode{
				{ID: "bots-set-kpis", Kind: sdui.NodeCard, Props: map[string]any{
					"title": sdui.LocalizedText{"zh-Hans": "群聊协作默认策略与防环护栏"},
					"badge": sdui.LocalizedText{"zh-Hans": "本机桌面直连"},
				}},
			},
		}}
	}
	roomsResp := loadDump("workbench_rooms.json")
	if roomsResp == nil {
		roomsResp = &sdui.UIResponse{Root: &sdui.UINode{
			ID: "bots-page-root", Kind: sdui.NodeColumn, Props: map[string]any{"gap": 14},
			Children: []sdui.UINode{
				{ID: "bots-hdr", Kind: sdui.NodeText, Props: map[string]any{"text": sdui.LocalizedText{"zh-Hans": "角色协作工作台"}}},
			},
		}}
	}
	personasResp := loadDump("workbench_personas.json")
	editBotResp := loadDump("workbench_edit_bot.json")
	settingsTabs := []*sdui.UIResponse{
		settingsResp,
		loadDump("settings_tab1.json"),
		loadDump("settings_tab2.json"),
		loadDump("settings_tab3.json"),
	}
	curSettingsResp := settingsResp

	curPageResp := roomsResp
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	inProcManifest := mf
	inProcManifest.Runtime = plugin.RuntimeInProcess
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 inProcManifest.ID,
		CurrentVersion:     inProcManifest.Version,
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateRunning,
		Source:             "official",
		Manifest:           inProcManifest,
		GrantedPermissions: inProcManifest.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			if req.Kind == "settings" {
				return curSettingsResp, nil
			}
			return curPageResp, nil
		},
		HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "settings_switch_tab" {
				tabIdx := -1
				switch v := ev.FormValues["bots_settings_tab"].(type) {
				case int:
					tabIdx = v
				case float64:
					tabIdx = int(v)
				}
				if tabIdx >= 0 && tabIdx < len(settingsTabs) && settingsTabs[tabIdx] != nil {
					curSettingsResp = settingsTabs[tabIdx]
				}
				return curSettingsResp, nil
			}
			if ev.ActionID == "switch_tab" && personasResp != nil {
				curPageResp = personasResp
				return personasResp, nil
			}
			if ev.ActionID == "edit_bot_open" && editBotResp != nil {
				curPageResp = editBotResp
				return editBotResp, nil
			}
			return curPageResp, nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()
	app.AttachPluginManager(mgr)
	app.ShowSettings = true
	app.Sync()
	tester.Frame()

	entryKey := pluginSettingsTabKey(mf.ID, "bots")
	app.selectPluginSettingsEntry(entryKey)
	for range 15 {
		time.Sleep(15 * time.Millisecond)
		app.Sync()
		tester.Frame()
		if tester.HasText("群聊协作默认策略与防环护栏") {
			break
		}
	}
	if !tester.HasText("群聊协作默认策略与防环护栏") {
		t.Fatalf("expected Agent Bots settings SDUI rendered, got %v", tester.Texts())
	}
	if tester.HasText("参数配置与加密凭证") {
		t.Fatal("expected raw config_schema card absent in pure Meso SDUI settings")
	}

	shotDir := os.Getenv("MYCODE_SCREENSHOT_DIR")
	if shotDir != "" {
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(shotDir, "agent-bots-settings-tab0-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(shotDir, "agent-bots-settings-tab0-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()

		tabChecks := []struct {
			label  string
			expect string
		}{
			{"轮换与存储", "历史保留上限与存储维护"},
			{"批量管理", "一键批量切换底层 Agent"},
			{"备份与连接", "角色配置备份与 JSON 导入"},
		}
		for idx, tc := range tabChecks {
			if settingsTabs[idx+1] == nil {
				continue
			}
			if err := tester.Click(tc.label); err != nil {
				t.Fatalf("click settings tab %s: %v", tc.label, err)
			}
			app.Sync()
			tester.Frame()
			if !tester.HasText(tc.expect) {
				t.Fatalf("expected tab %s to render %q, got %v", tc.label, tc.expect, tester.Texts())
			}
			settleTesterSpring(tester)
			savePNG(t, filepath.Join(shotDir, fmt.Sprintf("agent-bots-settings-tab%d-light.png", idx+1)), tester.Image())
			app.ThemeMode = 2
			app.Sync()
			tester.Frame()
			settleTesterSpring(tester)
			savePNG(t, filepath.Join(shotDir, fmt.Sprintf("agent-bots-settings-tab%d-dark.png", idx+1)), tester.Image())
			app.ThemeMode = 1
			app.Sync()
			tester.Frame()
		}
	}

	// Open Workbench Page (Group Rooms tab) and verify render.
	app.ShowSettings = false
	app.OpenPluginTab(mf.ID, "bots")
	for range 15 {
		time.Sleep(15 * time.Millisecond)
		app.Sync()
		tester.Frame()
		if tester.HasText("角色协作工作台") {
			break
		}
	}
	if !tester.HasText("角色协作工作台") {
		t.Fatalf("expected Role Collaboration workbench rendered, got %v", tester.Texts())
	}
	if shotDir != "" {
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(shotDir, "agent-bots-rooms-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(shotDir, "agent-bots-rooms-dark.png"), tester.Image())
		app.ThemeMode = 1

		if personasResp != nil {
			if err := tester.Click("角色目录 (7)"); err != nil {
				t.Fatalf("click personas tab: %v", err)
			}
			for range 20 {
				time.Sleep(15 * time.Millisecond)
				app.Sync()
				tester.Frame()
				if tester.HasText("发起 1v1 对话") {
					break
				}
			}
			if !tester.HasText("发起 1v1 对话") {
				t.Fatalf("expected Personas tab rendered after click, got %v", tester.Texts())
			}
			settleTesterSpring(tester)
			savePNG(t, filepath.Join(shotDir, "agent-bots-personas-light.png"), tester.Image())
			app.ThemeMode = 2
			app.Sync()
			tester.Frame()
			settleTesterSpring(tester)
			savePNG(t, filepath.Join(shotDir, "agent-bots-personas-dark.png"), tester.Image())
			app.ThemeMode = 1
			app.Sync()
			tester.Frame()

			if editBotResp != nil {
				if err := tester.Click("编辑人设"); err != nil {
					t.Fatalf("click 编辑人设: %v", err)
				}
				app.Sync()
				tester.Frame()
				if !tester.HasText("底层编码 Agent（本机已启用）") || !tester.HasText("Gemini 4 Neon") {
					t.Fatalf("expected enabled Agent & linked Model dropdown in edit form, got %v", tester.Texts())
				}
				settleTesterSpring(tester)
				savePNG(t, filepath.Join(shotDir, "agent-bots-edit-form-light.png"), tester.Image())
				// Click the model dropdown to verify floating dropdown menu opens cleanly!
				if err := tester.Click("Gemini 4 Neon"); err != nil {
					t.Fatalf("click model dropdown trigger: %v", err)
				}
				app.Sync()
				tester.Frame()
				if !tester.HasText("Claude Opus 4.6") {
					t.Fatalf("expected model dropdown popover listing Claude Opus 4.6, got %v", tester.Texts())
				}
				settleTesterSpring(tester)
				savePNG(t, filepath.Join(shotDir, "agent-bots-edit-dropdown-light.png"), tester.Image())
				app.ThemeMode = 2
				app.Sync()
				tester.Frame()
				settleTesterSpring(tester)
				savePNG(t, filepath.Join(shotDir, "agent-bots-edit-dropdown-dark.png"), tester.Image())
			}
		}
	}
}

func TestScheduledTasksSettingsTabsVisualQA(t *testing.T) {
	rawManifest, err := os.ReadFile(filepath.Join("..", "..", "plugins", "scheduled-tasks", "manifest.json"))
	if err != nil {
		t.Fatalf("read scheduled-tasks manifest: %v", err)
	}
	var mf plugin.Manifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		t.Fatalf("unmarshal scheduled-tasks manifest: %v", err)
	}
	if err := plugin.ValidateManifest(mf); err != nil {
		t.Fatalf("ValidateManifest(scheduled-tasks): %v", err)
	}
	if len(mf.SettingsTabs) != 1 || mf.SettingsTabs[0].ID != "tasks" {
		t.Fatalf("expected dedicated settings_tabs[0].id=tasks, got %+v", mf.SettingsTabs)
	}

	loadDump := func(name string) *sdui.UIResponse {
		dir := os.Getenv("MYCODE_LOAD_SCHED_SETTINGS_DIR")
		if dir == "" {
			return nil
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil
		}
		var out sdui.UIResponse
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
		return &out
	}

	settingsTabs := [4]*sdui.UIResponse{
		loadDump("settings_tab0.json"),
		loadDump("settings_tab1.json"),
		loadDump("settings_tab2.json"),
		loadDump("settings_tab3.json"),
	}
	if settingsTabs[0] == nil {
		settingsTabs[0] = &sdui.UIResponse{Root: &sdui.UINode{
			ID: "sched-settings-root", Kind: sdui.NodeColumn,
			Children: []sdui.UINode{
				{ID: "sched-set-gen-card", Kind: sdui.NodeCard, Props: map[string]any{"title": sdui.LocalizedText{"zh-Hans": "全局调度控制与默认执行配置"}}},
			},
		}}
	}

	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	inProc := mf
	inProc.Runtime = plugin.RuntimeInProcess
	curTab := 0
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 inProc.ID,
		CurrentVersion:     inProc.Version,
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateRunning,
		Source:             "official",
		Manifest:           inProc,
		GrantedPermissions: inProc.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			return settingsTabs[curTab], nil
		},
		HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "settings_switch_tab" {
				if rawIdx, ok := ev.FormValues["sched_settings_tab"]; ok {
					idx := -1
					switch n := rawIdx.(type) {
					case int:
						idx = n
					case float64:
						idx = int(n)
					}
					if idx >= 0 && idx < len(settingsTabs) && settingsTabs[idx] != nil {
						curTab = idx
					}
				}
			}
			return settingsTabs[curTab], nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()
	app.AttachPluginManager(mgr)
	app.ShowSettings = true
	app.Sync()
	tester.Frame()

	entryKey := pluginSettingsTabKey(mf.ID, "tasks")
	app.selectPluginSettingsEntry(entryKey)
	for range 15 {
		time.Sleep(15 * time.Millisecond)
		app.Sync()
		tester.Frame()
		if tester.HasText("全局调度控制与默认执行配置") {
			break
		}
	}
	if !tester.HasText("全局调度控制与默认执行配置") {
		t.Fatalf("expected Scheduled Tasks custom settings rendered, got %v", tester.Texts())
	}
	if tester.HasText("参数配置与加密凭证") {
		t.Fatal("expected generic config_schema card absent in custom 4-tab settings")
	}

	shotDir := os.Getenv("MYCODE_SCREENSHOT_DIR")
	if shotDir != "" {
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(shotDir, "sched-settings-tab0-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(shotDir, "sched-settings-tab0-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()

		tabChecks := []struct {
			label  string
			expect string
		}{
			{"容错与通知", "休眠漏跑宽限与容错熔断"},
			{"历史与维护", "批量任务运维"},
			{"连接与诊断", "调度器实时巡检诊断"},
		}
		for idx, tc := range tabChecks {
			if settingsTabs[idx+1] == nil {
				continue
			}
			if err := tester.Click(tc.label); err != nil {
				t.Fatalf("click settings tab %s: %v", tc.label, err)
			}
			app.Sync()
			tester.Frame()
			if !tester.HasText(tc.expect) {
				t.Fatalf("expected tab %s to render %q, got %v", tc.label, tc.expect, tester.Texts())
			}
			settleTesterSpring(tester)
			savePNG(t, filepath.Join(shotDir, fmt.Sprintf("sched-settings-tab%d-light.png", idx+1)), tester.Image())
			app.ThemeMode = 2
			app.Sync()
			tester.Frame()
			settleTesterSpring(tester)
			savePNG(t, filepath.Join(shotDir, fmt.Sprintf("sched-settings-tab%d-dark.png", idx+1)), tester.Image())
			app.ThemeMode = 1
			app.Sync()
			tester.Frame()
		}
	}
}

func TestLiveTasksSettingsTabsVisualQA(t *testing.T) {
	rawManifest, err := os.ReadFile(filepath.Join("..", "..", "plugins", "live-tasks", "manifest.json"))
	if err != nil {
		t.Fatalf("read live-tasks manifest: %v", err)
	}
	var mf plugin.Manifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		t.Fatalf("unmarshal live-tasks manifest: %v", err)
	}
	if err := plugin.ValidateManifest(mf); err != nil {
		t.Fatalf("ValidateManifest(live-tasks): %v", err)
	}
	if len(mf.SettingsTabs) != 1 || mf.SettingsTabs[0].ID != "live_tasks" {
		t.Fatalf("expected dedicated settings_tabs[0].id=live_tasks, got %+v", mf.SettingsTabs)
	}

	loadDump := func(name string) *sdui.UIResponse {
		dir := os.Getenv("MYCODE_LOAD_LIVE_TASKS_SETTINGS_DIR")
		if dir == "" {
			return nil
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil
		}
		var out sdui.UIResponse
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
		return &out
	}

	settingsTabs := [3]*sdui.UIResponse{
		loadDump("settings_tab0.json"),
		loadDump("settings_tab1.json"),
		loadDump("settings_tab2.json"),
	}
	if settingsTabs[0] == nil {
		settingsTabs[0] = &sdui.UIResponse{Root: &sdui.UINode{
			ID: "lt-settings-root", Kind: sdui.NodeColumn,
			Children: []sdui.UINode{
				{ID: "lt-set-cap-card", Kind: sdui.NodeCard, Props: map[string]any{"title": sdui.LocalizedText{"zh-Hans": "顶部状态栏胶囊外观"}}},
			},
		}}
	}

	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	inProc := mf
	inProc.Runtime = plugin.RuntimeInProcess
	curTab := 0
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 inProc.ID,
		CurrentVersion:     inProc.Version,
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateRunning,
		Source:             "official",
		Manifest:           inProc,
		GrantedPermissions: inProc.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, _ pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			return settingsTabs[curTab], nil
		},
		HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "settings_switch_tab" {
				if rawIdx, ok := ev.FormValues["lt_settings_tab"]; ok {
					idx := -1
					switch n := rawIdx.(type) {
					case int:
						idx = n
					case float64:
						idx = int(n)
					}
					if idx >= 0 && idx < len(settingsTabs) && settingsTabs[idx] != nil {
						curTab = idx
					}
				}
			}
			return settingsTabs[curTab], nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()
	app.AttachPluginManager(mgr)
	app.ShowSettings = true
	app.Sync()
	tester.Frame()

	entryKey := pluginSettingsTabKey(mf.ID, "live_tasks")
	app.selectPluginSettingsEntry(entryKey)
	for range 15 {
		time.Sleep(15 * time.Millisecond)
		app.Sync()
		tester.Frame()
		if tester.HasText("顶部状态栏胶囊外观") {
			break
		}
	}
	if !tester.HasText("顶部状态栏胶囊外观") {
		t.Fatalf("expected Live Tasks custom settings rendered, got %v", tester.Texts())
	}
	if tester.HasText("参数配置与加密凭证") {
		t.Fatal("expected legacy config_schema card absent in custom 3-tab Live Tasks settings")
	}

	shotDir := os.Getenv("MYCODE_SCREENSHOT_DIR")
	if shotDir != "" {
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(shotDir, "lt-settings-tab0-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(shotDir, "lt-settings-tab0-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()

		tabChecks := []struct {
			label  string
			expect string
		}{
			{"卡片信息与排序", "会话排序与展示上限"},
			{"预警阈值与诊断", "异常预警与高亮阈值"},
		}
		for idx, tc := range tabChecks {
			if settingsTabs[idx+1] == nil {
				continue
			}
			if err := tester.Click(tc.label); err != nil {
				t.Fatalf("click settings tab %s: %v", tc.label, err)
			}
			app.Sync()
			tester.Frame()
			if !tester.HasText(tc.expect) {
				t.Fatalf("expected tab %s to render %q, got %v", tc.label, tc.expect, tester.Texts())
			}
			settleTesterSpring(tester)
			savePNG(t, filepath.Join(shotDir, fmt.Sprintf("lt-settings-tab%d-light.png", idx+1)), tester.Image())
			app.ThemeMode = 2
			app.Sync()
			tester.Frame()
			settleTesterSpring(tester)
			savePNG(t, filepath.Join(shotDir, fmt.Sprintf("lt-settings-tab%d-dark.png", idx+1)), tester.Image())
			app.ThemeMode = 1
			app.Sync()
			tester.Frame()
		}
	}
}

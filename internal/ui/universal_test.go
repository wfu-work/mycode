package mycodeui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"
)

func TestUniversalPicker(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		t.Run(locale, func(t *testing.T) {
			ctx := context.Background()
			mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{DataDir: t.TempDir(), Role: plugin.RoleDesktop})
			if err != nil {
				t.Fatal(err)
			}
			defer mgr.Close(ctx)
			raw, err := os.ReadFile("../../plugins/agent-universal/manifest.json")
			if err != nil {
				t.Fatal(err)
			}
			var mf plugin.Manifest
			if err = json.Unmarshal(raw, &mf); err != nil {
				t.Fatal(err)
			}
			mf.Runtime = plugin.RuntimeInProcess
			if err = mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{ID: mf.ID, CurrentVersion: mf.Version, Enabled: true, Verified: true, State: plugin.StateRunning, Manifest: mf}, &pluginhost.InProcessHandler{}); err != nil {
				t.Fatal(err)
			}
			app, tester := newHeadlessApp(locale == "en", locale)
			defer app.Close()
			app.AttachPluginManager(mgr)
			registerOfficialTestAgentPlugins(t, app, "universal")
			app.EnabledAgents = map[Provider]bool{ProviderClaude: true, ProviderCodex: true, "universal": true}
			app.ProviderModels["universal"] = []agent.ModelChoice{
				{ID: "u:one:alpha", Label: "★ Alpha", IconKind: "universal"},
				{ID: "u:one:beta", Label: "Beta", IconKind: "universal"},
				{ID: "u:one:gamma", Label: "Gamma", IconKind: "universal"},
				{ID: "u:two:delta", Label: "Lab · delta", IconKind: "universal"},
				{ID: "u:two:echo", Label: "Lab · echo", IconKind: "universal"},
			}
			app.activeThread().Provider = ProviderCodex
			app.activeThread().ModelID = ""
			app.Sync()
			tester.Frame()
			click := func(label string) {
				t.Helper()
				if err := tester.Click(label); err != nil {
					t.Fatalf("%q: %v, controls %v", label, err, tester.Texts())
				}
				tester.Advance(250 * time.Millisecond)
			}
			click("Codex ▾")
			click(app.t("universal.name") + " ›")
			if !tester.HasExactText("Beta") || !tester.HasExactText(app.t("universal.favorites")) {
				t.Fatal("models missing")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "universal-"+locale+".png"), tester.Image())
			}
			click("☆")
			if !app.ModelPicker.Open || app.activeThread().Provider != ProviderCodex {
				t.Fatal("starring a model must not select it")
			}
			if err := tester.Focus(app.t("universal.search")); err != nil {
				t.Fatal(err)
			}
			for _, r := range "Bet" {
				tester.Type(string(r))
				tester.Frame()
			}
			if typed := app.ModelPicker.customSig.Peek(); typed != "Bet" {
				t.Fatalf("lost input focus after %q", typed)
			}
			if tester.HasExactText("Gamma") || !tester.HasExactText("Beta") {
				t.Fatal("model filter failed")
			}
			click(app.t("plugins.configure"))
			if !tester.HasExactText(app.t("universal.add")) {
				t.Fatalf("config not visible: %v", tester.Texts())
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "services-"+locale+".png"), tester.Image())
			}
			click(app.t("universal.add"))
			if !tester.HasExactText(app.t("universal.service") + " 2") {
				t.Fatalf("cannot add a second endpoint. count %d, %v", app.ensurePluginCenterState().serviceCount.Peek(), tester.Texts())
			}
			drafts := app.ensurePluginCenterState().configDrafts[mf.ID]
			drafts["base_url"].Set("https://one.example/v1")
			drafts["base_url_2"].Set("https://two.example/v1")
			drafts["api_key_2"].Set("test-only")
			tester.Frame()
			click(app.t("plugins.saveConfig"))
			saved, err := mgr.Get(ctx, mf.ID)
			if err != nil || saved.ConfigPlain["base_url"] != "https://one.example/v1" || saved.ConfigPlain["base_url_2"] != "https://two.example/v1" || saved.ConfigPlain["api_key_2"] != nil || saved.EncryptedSecrets == "" || drafts["api_key_2"].Peek() != "" {
				t.Fatalf("saving service drafts failed: %v", err)
			}
		})
	}
}

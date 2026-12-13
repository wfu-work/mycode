package mycodeui

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
	"mycode/internal/pluginhost/signing"

	"github.com/egoist/mygo/ui"
)

func buildTestACPAgentArchive(t *testing.T, priv ed25519.PrivateKey, pluginID, providerID, name, svg string) []byte {
	t.Helper()
	mf := plugin.Manifest{
		ID:          pluginID,
		Name:        sdui.LocalizedText{"en": name},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeACPSpec,
		Permissions: []plugin.Permission{plugin.PermAgentProvider},
		Agent: &plugin.AgentManifestSpec{
			ProviderID:  providerID,
			DisplayName: name,
			Label:       name,
			Description: sdui.LocalizedText{"en": "Custom plugin coding agent", "zh-Hans": "自定义插件编程助手"},
			Binary:      providerID + "-cli",
			BrandSVG:    svg,
			SortOrder:   350,
			ACP:         &plugin.ACPSpec{Args: []string{"--acp"}},
			DefaultModels: []plugin.ModelChoiceSpec{
				{ID: providerID + "-pro", Label: name + " Pro"},
			},
			Permissions: []plugin.PermissionChoiceSpec{
				{ID: "ask", Label: sdui.LocalizedText{"en": "Ask First", "zh-Hans": "先询问"}},
			},
		},
	}
	if err := signing.SignManifest(&mf, priv); err != nil {
		t.Fatalf("SignManifest: %v", err)
	}
	raw, _, err := signing.BuildArchiveBytes(mf, nil)
	if err != nil {
		t.Fatalf("BuildArchiveBytes: %v", err)
	}
	return raw
}

func TestPluginAgentAppearsInSettingsAndCustomBrandSVG(t *testing.T) {
	ctx := context.Background()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	reg := agent.NewDefaultRegistry()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:          t.TempDir(),
		Role:             plugin.RoleDesktop,
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	app := NewApp()
	app.DisableLiveTerminal()
	app.Registry = reg
	app.ThemeMode = 1
	app.AttachPluginManager(mgr)
	defer app.Close()

	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("en")

	svg := `<svg viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg"><circle cx="12" cy="12" r="9" fill="#0EA5E9"/></svg>`
	raw := buildTestACPAgentArchive(t, priv, "official-nova-acp", "nova-acp", "Nova Agent", svg)
	if _, err := mgr.InstallFromArchive(ctx, bytes.NewReader(raw), pluginhost.InstallOptions{Enable: true}); err != nil {
		t.Fatalf("InstallFromArchive: %v", err)
	}

	// Drain UI callback posted by registry subscriber.
	tester.Frame()

	// Verify providerCatalog includes Nova Agent and its custom SVG parses and caches cleanly.
	found := false
	for _, opt := range app.providerCatalog() {
		if opt.Provider == "nova-acp" && opt.PluginID == "official-nova-acp" && opt.Name == "Nova Agent" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected nova-acp in app.providerCatalog()")
	}
	icon := providerIconWithRegistry(reg, "nova-acp")
	if icon == nil || icon == icons.terminal || icon == icons.claude {
		t.Fatalf("expected parsed custom brand SVG for nova-acp, got fallback icon")
	}

	// Open Settings -> Agents and verify the plugin agent row renders in both Light and Dark themes.
	app.ShowSettings = true
	app.SettingsSection = settingsSecAgents
	app.SettingsSearch = "Nova Agent"
	app.Sync()
	tester.Frame()

	if _, ok := tester.Find("Nova Agent"); !ok {
		t.Fatalf("expected Nova Agent to render in Settings -> Agents")
	}

	app.ThemeMode = 2
	app.Sync()
	tester.Frame()
	if _, ok := tester.Find("Nova Agent"); !ok {
		t.Fatalf("expected Nova Agent to render in Dark theme")
	}

	// Uninstall -> disappears from Settings -> Agents.
	if err := mgr.Uninstall(ctx, "official-nova-acp", true); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	tester.Frame()
	if _, ok := tester.Find("Nova Agent"); ok {
		t.Fatalf("expected Nova Agent to be removed after Uninstall")
	}
}

func TestMissingProviderFallbackBannerLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{name: "light-en", dark: false, locale: "en"},
		{name: "dark-zh", dark: true, locale: "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			app.Registry = agent.NewDefaultRegistry()

			// Point active thread to an uninstalled plugin provider while preserving its history.
			th := app.activeThread()
			if th == nil {
				t.Fatal("expected seeded active thread")
			}
			th.Provider = Provider("uninstalled-agent")
			th.ModelLabel = "Uninstalled Agent"
			th.Messages = []*Message{
				{ID: "m-hist-1", IsUser: true, Text: "Previous user question"},
				{ID: "m-hist-2", IsUser: false, Text: "Preserved historical assistant reply"},
			}
			app.Sync()
			tester.Frame()

			// Missing-provider banner must render cleanly alongside historical messages.
			wantTitle := app.tf("chat.missingProviderTitle", map[string]any{"agent": "uninstalled-agent"})
			if !strings.Contains(wantTitle, "uninstalled-agent") {
				t.Fatalf("unexpected localized missing-provider title: %q", wantTitle)
			}
			if _, ok := tester.Find(wantTitle); !ok {
				t.Fatalf("expected missing-provider banner title %q to render", wantTitle)
			}
			if _, ok := tester.Find("Preserved historical assistant reply"); !ok {
				t.Fatalf("expected historical assistant message to remain readable")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "missing-provider-"+tc.name+".png"), tester.Image())
			}

			// Send must be blocked cleanly without panicking.
			if app.checkAgentCLI(th.Provider) {
				t.Fatalf("expected checkAgentCLI to return false for uninstalled provider")
			}
			if _, ok := tester.Find(app.t("chat.send")); ok {
				t.Fatalf("expected composer send button to be hidden for uninstalled provider")
			}

			// Clicking Handoff button on the banner opens the handoff sheet.
			handoffLabel := app.t("chat.missingProviderHandoff")
			if err := tester.Click(handoffLabel); err != nil {
				t.Fatalf("click handoff CTA %q: %v", handoffLabel, err)
			}
			tester.Frame()
			if app.handoff == nil {
				t.Fatalf("expected clicking handoff CTA to open handoff form")
			}

			// Fallback icon for unknown provider must be neutral terminal icon (never Claude).
			if icon := providerIconWithRegistry(app.Registry, th.Provider); icon != icons.terminal {
				t.Fatalf("expected neutral terminal icon fallback for unknown provider")
			}
		})
	}
}

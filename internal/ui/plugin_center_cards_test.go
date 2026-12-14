package mycodeui

import (
	"math"
	"testing"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestPluginCatalogCardsFixedDescriptionHeightAndAlignedTags(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	app.LocaleOverride = "zh-Hans"
	defer app.Close()

	pal := components.NewPalette(false)
	longCard := plugin.CatalogEntry{
		Manifest: plugin.Manifest{
			ID:      "card-long",
			Name:    sdui.LocalizedText{"zh-Hans": "SSH 远程开发", "en": "SSH Remote Dev"},
			Version: "1.0.0",
			Runtime: plugin.RuntimeSidecar,
			Author:  "MyCode Official",
			Description: sdui.LocalizedText{
				"zh-Hans": "官方纯 Go SSH 远程开发插件：管理远程 Linux/macOS 开发机、智能导入 ~/.ssh/config（支持 Include 与 ProxyJump 跳板机）、一键探测远端资源与开发工具链、多端口加密转发隧道、mycode-serve 一键部署与托管、本机终端直连及 /ssh、@ssh 对话联动，超过三行时应自动截断并保持统一高度。",
				"en":      "Official pure-Go SSH remote development plugin with full jump host support, multi-port forwarding tunnels, remote toolchain discovery, managed mycode-serve daemon deployment, direct terminal attach, and slash command integration that spans well beyond three lines.",
			},
			Permissions: []plugin.Permission{"ui.slot", "kv.storage", "composer.ext"},
		},
		SizeBytes: 1_600_000,
		Verified:  true,
	}
	shortCard := plugin.CatalogEntry{
		Manifest: plugin.Manifest{
			ID:      "card-short",
			Name:    sdui.LocalizedText{"zh-Hans": "工具安全守卫", "en": "Tool Guard"},
			Version: "0.1.2",
			Runtime: plugin.RuntimeWasm,
			Author:  "MyCode Official",
			Description: sdui.LocalizedText{
				"zh-Hans": "纯 Go Wasm 安全守卫：拦截破坏性命令与密钥泄露。",
				"en":      "Pure-Go Wasm guard.",
			},
			Permissions: []plugin.Permission{"workspace.hook", "ui.slot", "kv.storage"},
		},
		SizeBytes: 1_400_000,
		Verified:  true,
	}

	tester := ui.NewTester(func() {
		ui.Current().SetTheme(components.UITheme(pal))
		ui.Row().Style(s.Width(s.Fill), s.Padding(16), s.Gap(12), s.Align(s.Stretch)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				app.renderCatalogPluginCard(pal, longCard, false)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				app.renderCatalogPluginCard(pal, shortCard, false)
			})
		})
	}, 960, 420)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	tagLong, ok := tester.Find("composer.ext")
	if !ok {
		t.Fatalf("missing tag composer.ext; texts=%v", tester.Texts())
	}
	tagShort, ok := tester.Find("workspace.hook")
	if !ok {
		t.Fatalf("missing tag workspace.hook; texts=%v", tester.Texts())
	}
	if math.Abs(float64(tagLong.Y-tagShort.Y)) > 0.5 {
		t.Fatalf("expected tag rows to share identical Y position across 5-line and 1-line descriptions, got long.Y=%.1f short.Y=%.1f", tagLong.Y, tagShort.Y)
	}

	footLong, ok := tester.Find("v1.0.0 · MyCode Official")
	if !ok {
		t.Fatal("missing footer for long card")
	}
	footShort, ok := tester.Find("v0.1.2 · MyCode Official")
	if !ok {
		t.Fatal("missing footer for short card")
	}
	if math.Abs(float64(footLong.Y-footShort.Y)) > 0.5 {
		t.Fatalf("expected aligned card footers, got long.Y=%.1f short.Y=%.1f", footLong.Y, footShort.Y)
	}

	// Ensure the long description was clamped to the fixed 3-line slot (54px) rather than pushing tags down.
	hdrLong, ok := tester.Find("SSH 远程开发")
	if !ok {
		t.Fatal("missing header for long card")
	}
	descSpan := float64(tagLong.Y - hdrLong.Y)
	if descSpan > 115 {
		t.Fatalf("expected clamped 3-line description span between header and tags, got %.1fpx", descSpan)
	}

	// Verify installed plugin cards also align footers across 5-line vs 1-line descriptions.
	st := app.ensurePluginCenterState()
	instLong := plugin.InstalledPlugin{
		ID:             longCard.Manifest.ID,
		CurrentVersion: longCard.Manifest.Version,
		Enabled:        true,
		Verified:       true,
		State:          plugin.StateRunning,
		Manifest:       longCard.Manifest,
	}
	instShort := plugin.InstalledPlugin{
		ID:             shortCard.Manifest.ID,
		CurrentVersion: shortCard.Manifest.Version,
		Enabled:        true,
		Verified:       true,
		State:          plugin.StateRunning,
		Manifest:       shortCard.Manifest,
	}
	instTester := ui.NewTester(func() {
		ui.Current().SetTheme(components.UITheme(pal))
		ui.Row().Style(s.Width(s.Fill), s.Padding(16), s.Gap(12), s.Align(s.Stretch)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				app.renderInstalledPluginCard(pal, st, instLong)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				app.renderInstalledPluginCard(pal, st, instShort)
			})
		})
	}, 960, 420)
	instTester.SetLocale("zh-Hans")
	instTester.Frame()

	ihLong, ok := instTester.Find("SSH 远程开发")
	if !ok {
		t.Fatal("missing installed long card header")
	}
	ihShort, ok := instTester.Find("工具安全守卫")
	if !ok {
		t.Fatal("missing installed short card header")
	}
	if math.Abs(float64(ihLong.Y-ihShort.Y)) > 0.5 {
		t.Fatalf("expected aligned installed card headers, got long.Y=%.1f short.Y=%.1f", ihLong.Y, ihShort.Y)
	}
}

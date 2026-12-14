package mycodeui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSettingsAboutAndLicensesPagesAndSnapshots(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	app.AppVersion = "0.1.0"
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")

	var openedURL string
	app.openURLFunc = func(u string) { openedURL = u }

	app.ShowSettings = true
	app.SettingsSection = settingsSecGeneral
	app.Sync()
	tester.Frame()

	// 1. General must NO LONGER render Updates & Onboarding (relocated to About Software)
	// nor duplicate Appearance (which has its own dedicated sidebar section).
	if tester.HasText(app.t("settings.general.groupUpdates")) {
		t.Fatalf("expected Updates & Onboarding removed from General settings")
	}
	if tester.HasText(app.t("settings.appearance.subtitle")) {
		t.Fatalf("expected Appearance section not duplicated inside General settings")
	}
	// Left nav rail must show the new About & Software group + both submenus.
	if !tester.HasText(app.t("settings.group.about")) || !tester.HasText(app.t("settings.nav.about")) || !tester.HasText(app.t("settings.nav.licenses")) {
		t.Fatalf("expected About & Software nav group and submenus, got: %v", tester.Texts())
	}

	snapDir := os.Getenv("MYCODE_SCREENSHOT_DIR")
	snapPair := func(prefix string) {
		if snapDir == "" {
			return
		}
		tester.Advance(300 * time.Millisecond)
		tester.Frame()
		savePNG(t, filepath.Join(snapDir, prefix+"-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
		tester.Frame()
		savePNG(t, filepath.Join(snapDir, prefix+"-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
		tester.Frame()
	}

	snapPair("settings-general-clean")

	// 2. Navigate to About Software via left sidebar menu.
	if err := tester.Click(app.t("settings.nav.about")); err != nil {
		t.Fatalf("click About Software nav item: %v", err)
	}
	tester.Frame()
	if app.SettingsSection != settingsSecAbout {
		t.Fatalf("expected SettingsSection=settingsSecAbout, got %d", app.SettingsSection)
	}
	for _, want := range []string{
		"MyCode",
		"v0.1.0",
		app.t("settings.general.groupUpdates"),
		app.t("settings.general.updates"),
		app.t("settings.general.autoUpdate"),
		app.t("settings.general.setupGuide"),
		"核心架构亮点",
		"构建与运行环境",
	} {
		if !tester.HasText(want) {
			t.Fatalf("About page missing %q; texts=%v", want, tester.Texts())
		}
	}

	// Copy diagnostics action works and summary contains expected telemetry.
	if err := tester.Click("复制诊断信息"); err != nil {
		t.Fatalf("click Copy Diagnostics: %v", err)
	}
	tester.Frame()
	diagText := app.buildAboutDiagnosticsSummary()
	if !strings.Contains(diagText, "MyCode v0.1.0") || !strings.Contains(diagText, "CGO_ENABLED=0") {
		t.Fatalf("unexpected diagnostics text: %q", diagText)
	}
	if !tester.HasText("已复制系统与运行环境信息") {
		t.Fatalf("expected copy diagnostics toast, texts=%v", tester.Texts())
	}
	// Advance past toast before clean About screenshots.
	tester.Advance(5 * time.Second)
	tester.Frame()
	snapPair("settings-about")

	// 3. Navigate to Third-Party Licenses via left sidebar menu.
	if err := tester.Click(app.t("settings.nav.licenses")); err != nil {
		t.Fatalf("click Third-Party Licenses nav item: %v", err)
	}
	tester.Frame()
	if app.SettingsSection != settingsSecLicenses {
		t.Fatalf("expected SettingsSection=settingsSecLicenses, got %d", app.SettingsSection)
	}
	for _, want := range []string{
		"第三方开源许可声明",
		"MyGo",
		"wazero",
		"libghostty-vt (Ghostty)",
		"Inter Font Family",
	} {
		if !tester.HasText(want) {
			t.Fatalf("Licenses page missing %q; texts=%v", want, tester.Texts())
		}
	}
	snapPair("settings-licenses")

	// Copy all notices bundle works.
	if err := tester.Click("复制完整声明"); err != nil {
		t.Fatalf("click Copy All Notices: %v", err)
	}
	tester.Frame()
	notices := app.buildMyCodeThirdPartyNotices(mycodeOSSCatalog())
	if !strings.Contains(notices, "Third-Party Open Source Notices") || !strings.Contains(notices, "github.com/egoist/mygo") {
		t.Fatalf("unexpected notices bundle: %q", notices)
	}
	if !tester.HasText("已复制完整第三方开源许可声明") {
		t.Fatalf("expected copy notices toast, texts=%v", tester.Texts())
	}

	// Expand first component's compliance clause drawer and click Homepage.
	tester.Advance(5 * time.Second)
	tester.Frame()
	if err := tester.Click("协议详情"); err != nil {
		t.Fatalf("click Details on first license row: %v", err)
	}
	tester.Frame()
	if !tester.HasText("允许权限") || !tester.HasText("合规条件") || !tester.HasText("责任限制") {
		t.Fatalf("expected expanded 3-column SPDX clause matrix, got: %v", tester.Texts())
	}
	snapPair("settings-licenses-expanded")

	if err := tester.Click("项目主页"); err != nil {
		t.Fatalf("click Homepage inside expanded drawer: %v", err)
	}
	if !strings.HasPrefix(openedURL, "https://") {
		t.Fatalf("expected homepage URL opened, got %q", openedURL)
	}

	// Filter by Apache SPDX segment -> shows wazero & purego, hides MyGo.
	if err := tester.Click("Apache (2)"); err != nil {
		t.Fatalf("click Apache SPDX filter: %v", err)
	}
	tester.Frame()
	if !tester.HasText("wazero") || !tester.HasText("ebitengine/purego") || tester.HasText("HashiCorp yamux") {
		t.Fatalf("unexpected Apache filter result: %v", tester.Texts())
	}

	// Reset filter to All and verify live keyword search.
	app.licFilterSig.Set(0)
	app.licSearchSig.Set("ghostty")
	tester.Frame()
	if !tester.HasText("libghostty-vt (Ghostty)") || tester.HasText("wazero") {
		t.Fatalf("unexpected ghostty search filter result: %v", tester.Texts())
	}

	// Global Settings search locates relocated Updates section.
	app.licSearchSig.Set("")
	app.sig.settingsSearch.Set("更新")
	tester.Frame()
	if !tester.HasText(app.t("settings.general.updates")) {
		t.Fatalf("expected global Settings search for 更新 to match relocated About Updates row")
	}
}

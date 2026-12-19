package mycodeui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"mycode/internal/components"
	"mycode/internal/contract/plugin"
)

func TestMyPushSettings(t *testing.T) {
	raw, err := os.ReadFile("../../plugins/mobile-sync/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var mf plugin.Manifest
	if err = json.Unmarshal(raw, &mf); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		locale string
		dark   bool
	}{{"zh-Hans", false}, {"en", true}} {
		t.Run(tc.locale, func(t *testing.T) {
			app, _ := newHeadlessApp(tc.dark, tc.locale)
			st := app.ensurePluginCenterState()
			pal := components.NewPalette(tc.dark)
			tester := ui.NewTester(func() {
				ui.Current().SetTheme(components.UITheme(pal))
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(pal.Background), s.Padding(16)).Children(func() {
					app.renderPluginConfigFormBody(pal, st, plugin.InstalledPlugin{ID: mf.ID, Manifest: mf})
				})
			}, 640, 446)
			tester.SetLocale(tc.locale)
			tester.Frame()
			label := mf.ConfigSchema[0].Label.Resolve(tc.locale, "")
			enabled := st.configBools[mf.ID]["mypush_enabled"]
			if enabled == nil || enabled.Peek() || !tester.HasText(label) || !tester.HasText("AES-256-GCM") {
				t.Fatalf("unexpected settings: %v", tester.Texts())
			}
			if err := tester.Click(label); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if !enabled.Peek() {
				t.Fatal("switch did not turn on")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "mypush-"+tc.locale+".png"), tester.Image())
			}
		})
	}
}

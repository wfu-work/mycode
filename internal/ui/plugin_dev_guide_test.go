package mycodeui

import (
	"strings"
	"testing"
)

func TestPluginDevGuideEntryNavigationTabsCopyAndBack(t *testing.T) {
	for _, tc := range []struct {
		name, locale string
		dark         bool
		entryLbl     string
		title        string
		backLbl      string
	}{
		{"zh-light", "zh-Hans", false, "开发指南", "插件开发指南", "返回插件中心"},
		{"en-dark", "en", true, "Dev Guide", "Plugin Development Guide", "Back to Plugin Center"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			defer app.Close()

			app.OpenPluginCenter()
			app.Sync()
			tester.Resize(1280, 820)
			tester.Frame()

			// 1. Entry button is visible in Plugin Center header.
			if _, ok := tester.Find(tc.entryLbl); !ok {
				t.Fatalf("expected %q button in Plugin Center header", tc.entryLbl)
			}

			// 2. Clicking entry navigates to the dedicated Dev Guide page.
			if err := tester.Click(tc.entryLbl); err != nil {
				t.Fatalf("click %q: %v", tc.entryLbl, err)
			}
			tester.Frame()
			st := app.ensurePluginCenterState()
			if st.detailModeSig.Peek() != pluginCenterModeDevGuide {
				t.Fatalf("expected detailModeSig=%q, got %q", pluginCenterModeDevGuide, st.detailModeSig.Peek())
			}
			if !tester.HasText(tc.title) {
				t.Fatalf("expected dev guide title %q visible", tc.title)
			}

			// 3. Scroll down to Starter Templates, switch template, and verify code snippet + clipboard copy.
			if st.devGuideScroll == nil {
				t.Fatalf("expected devGuideScroll initialized")
			}
			st.devGuideScroll.ScrollTo(0, 320)
			tester.Frame()
			if err := tester.Click(app.t("plugins.devGuideTplACP")); err != nil {
				t.Fatalf("click ACP template: %v", err)
			}
			tester.Frame()
			if !tester.HasText("acp_spec") {
				t.Fatalf("expected acp_spec snippet visible")
			}

			copyTarget := app.t("plugins.devGuideCopy") + " manifest.json (acp_spec)"
			if err := tester.Click(copyTarget); err != nil {
				t.Fatalf("click copy button %q: %v", copyTarget, err)
			}
			if !strings.Contains(tester.Clipboard(), `"runtime": "acp_spec"`) {
				t.Fatalf("expected ACP manifest copied to clipboard, got %q", tester.Clipboard())
			}

			// Scroll back to top so the segmented section tabs are in view.
			st.devGuideScroll.ScrollTo(0, 0)
			tester.Frame()

			// 4. Switch across all remaining tabs: Runtimes, UI & Slots, Permissions, Pack & CLI.
			tabChecks := []struct {
				tabKey   string
				expected string
			}{
				{"plugins.devGuideTabRuntimes", "JSON-RPC 2.0"},
				{"plugins.devGuideTabSDUI", "topbar.right.actions"},
				{"plugins.devGuideTabPermissions", "net.http_outbound"},
				{"plugins.devGuideTabPackaging", "tools/pluginpack"},
			}
			for _, check := range tabChecks {
				if err := tester.Click(app.t(check.tabKey)); err != nil {
					t.Fatalf("click tab %q: %v", check.tabKey, err)
				}
				tester.Frame()
				if !tester.HasText(check.expected) {
					t.Fatalf("tab %s missing expected text %q", check.tabKey, check.expected)
				}
			}

			// 5. Clicking Back returns cleanly to the Plugin Center directory.
			if err := tester.Click(tc.backLbl); err != nil {
				t.Fatalf("click back %q: %v", tc.backLbl, err)
			}
			tester.Frame()
			if st.detailModeSig.Peek() != "" {
				t.Fatalf("expected detailModeSig cleared after Back, got %q", st.detailModeSig.Peek())
			}
			if _, ok := tester.Find(tc.entryLbl); !ok {
				t.Fatalf("expected Plugin Center directory restored with %q button", tc.entryLbl)
			}
		})
	}
}

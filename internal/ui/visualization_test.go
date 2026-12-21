package mycodeui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVisualizationInAssistantMarkdown(t *testing.T) {
	for _, tc := range []struct {
		dark   bool
		locale string
	}{
		{true, "zh-Hans"}, {false, "en"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			app.ShowDiff = false
			th := app.activeThread()
			th.WorktreePath = t.TempDir()
			source := "Before\n\ue200visualize\ue202{\"path\":\"private/chart.html\",\"title\":\"Device access\"}\ue201\nAfter\n\n```text\nvisualize {\"path\":\"sample.html\"}\n```"
			th.Messages = []*Message{{ID: "user", IsUser: true, Text: "Show permissions"}, {ID: "reply", Text: source}}
			app.Sync()
			tester.Frame()
			if !tester.HasText("Device access") || !tester.HasText("Before") || !tester.HasText("After") || tester.HasText("private/chart.html") || !tester.HasText(app.t("chat.visualizationUnavailable")) {
				t.Fatalf("unexpected fallback %q", tester.Texts())
			}
			if err := os.Mkdir(filepath.Join(th.WorktreePath, "private"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(th.WorktreePath, "private", "chart.html"), []byte("<b>device chart</b>"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click(app.t("image.retry")); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			var opened string
			app.openURLFunc = func(path string) {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Error(err)
				}
				opened = string(data)
			}
			if err := tester.Click(app.t("chat.openVisualization")); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(opened, "device chart") || !strings.Contains(opened, `sandbox="allow-scripts"`) {
				t.Fatal("wrong document opened")
			}
			if th.Messages[1].Text != source {
				t.Fatal("changed transcript")
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "visualization-"+tc.locale+".png"), tester.Image())
			}
		})
	}
}

func TestStreamingVisualizationHidesPartialPath(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	th.WorktreePath = t.TempDir()
	msg := &Message{ID: "reply", ThinkingLive: true, Text: "Before\n\ue200visualize\ue202{\"path\":\"/private/partial"}
	th.Messages = []*Message{msg}
	app.Sync()
	tester.Frame()
	for range 40 {
		tester.Frame()
	}
	if strings.Contains(strings.Join(tester.Texts(), " "), "/private/partial") {
		t.Errorf("partial path displayed: %q", tester.Texts())
	}
	msg.Text += ".html\"}\ue201\n\nAfter"
	msg.ThinkingLive = false
	msg.syncSignals()
	app.Sync()
	for range 40 {
		tester.Frame()
		if strings.Contains(strings.Join(tester.Texts(), " "), "/private/partial") {
			t.Fatal("path exposed while revealing final message")
		}
	}
	if !tester.HasText(app.t("chat.visualization")) || !tester.HasText("Before") || !tester.HasText("After") {
		t.Fatalf("lost visualization on completion: %q", tester.Texts())
	}
}

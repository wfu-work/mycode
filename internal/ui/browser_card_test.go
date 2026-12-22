package mycodeui

import (
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"mycode/internal/agent"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowserActivityCard(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			t.Setenv("MYCODE_HOME", t.TempDir())
			a, tester := newHeadlessApp(lang == "zh-Hans", lang)
			a.ShowDiff = false
			th := a.activeThread()
			id := "br-" + strings.Repeat("c", 64)
			path := agent.BrowserFramePath(id)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			img := image.NewRGBA(image.Rect(0, 0, 768, 432))
			draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{241, 245, 249, 255}), image.Point{}, draw.Src)
			draw.Draw(img, image.Rect(0, 0, 768, 44), image.NewUniform(color.RGBA{30, 44, 59, 255}), image.Point{}, draw.Src)
			for i, c := range []color.RGBA{{42, 101, 92, 255}, {233, 137, 68, 255}, {71, 74, 115, 255}, {215, 157, 172, 255}, {189, 82, 64, 255}, {133, 160, 177, 255}, {37, 99, 144, 255}, {174, 190, 96, 255}} {
				x, y := 26+182*(i%4), 74+174*(i/4)
				draw.Draw(img, image.Rect(x, y, x+168, y+148), image.NewUniform(c), image.Point{}, draw.Src)
			}
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := jpeg.Encode(f, img, nil); err != nil {
				t.Fatal(err)
			}
			f.Close()
			first := &ToolCallItem{ID: "first", Kind: "mcp", Browser: &agent.BrowserActivity{Scope: "tab-1", Action: "open", Title: "Check responsive layout", Frame: id}}
			last := &ToolCallItem{ID: "next", Kind: "mcp", Running: true, Browser: &agent.BrowserActivity{Scope: "tab-1", Action: "scroll"}}
			m := &Message{ID: "answer", ThinkingLive: true, Tools: &ToolCallGroup{Items: []*ToolCallItem{first, last}}}
			th.Messages = []*Message{m}
			a.Sync()
			tester.Frame()
			if !tester.HasText(a.t("browser.live")) || !tester.HasText(a.t("browser.scroll")) || tester.HasText(a.t("browser.open")) {
				t.Fatalf("not merged: %v", tester.Texts())
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				savePNG(t, filepath.Join(dir, "browser-"+lang+".png"), tester.Image())
			}
			initialSplit := a.diffPctFromWidth()
			if err := tester.Click(a.t("browser.enlarge")); err != nil {
				t.Fatalf("%v: %v", err, tester.Texts())
			}
			tester.Frame()
			tab := a.activeRightPanelTab()
			if tab == nil || tab.Activity == nil || tab.Activity.first != "first" {
				t.Fatal("side preview not bound to browser run")
			}
			if a.sig.diffChatPct.Peek() >= initialSplit {
				t.Fatal("did not widen screenshot preview")
			}
			last.Browser = &agent.BrowserActivity{Scope: "tab-1", Action: "input", Paused: true}
			a.syncAgentEvent(th, m, agent.EventToolUpdate)
			a.markChat()
			tester.Frame()
			if browserCardFrame(m.Tools.Items) != "" || !tester.HasText(a.t("browser.paused")) {
				t.Fatal("still showing prior frame")
			}
			if err := tester.Click(a.t("browser.title")); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if first.groupOpen == nil || *first.groupOpen {
				t.Fatal("did not collapse")
			}
			last.Running = false
			last.Failed = true
			a.syncAgentEvent(th, m, agent.EventToolEnd)
			tester.Frame()
			if !tester.HasText(a.t("browser.failed")) {
				t.Fatal("missing failure")
			}
			a.CloseRightPanelTab(tab.ID)
			tester.Frame()
			if a.diffPctFromWidth() != initialSplit {
				t.Fatal("opening a browser preview changed other panel widths")
			}
		})
	}
}

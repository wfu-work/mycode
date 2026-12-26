package mycodeui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"mycode/internal/core"
	"mycode/internal/turnreview"
)

func TestTurnReviewDialog(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			a := NewApp()
			a.DisableLiveTerminal()
			defer a.Close()
			a.LocaleOverride = locale
			a.ThemeMode = 1
			if locale == "zh-Hans" {
				a.ThemeMode = 2
			}
			th := a.activeThread()
			th.Title = "Limit HTTP retries"
			tester := ui.NewTester(a.View, 1320, 840)
			tester.SetLocale(locale)
			f := &a.turnReview
			zero := 0
			f.source = th
			f.page = core.ReviewPage{
				Tracking: turnreview.Tracking{Enabled: true, Check: "go test ./..."},
				Inbox:    []core.ReviewItem{{ThreadID: th.ID, State: "review", Repo: "http-client", Title: th.Title}},
				Turns: []turnreview.Review{
					{RunID: "latest", Created: time.Now().UnixNano(), Available: true, Tracked: true, State: "review", Changed: []string{"client/http.go", "client/http_test.go"}, Head: "123456789abc", Branch: "fix/retry", Check: "go test ./...", ExitCode: &zero, Verified: "a", Version: "a", Skipped: []turnreview.File{{Path: "build/", Kind: "ignored"}}},
					{RunID: "previous", State: "failed", Created: time.Now().Add(-time.Hour).UnixNano()},
				},
				Code:    "── client/http.go ──\nfunc fetch() error {\n    return send()\n}",
				Summary: "Retry 5xx responses up to three total attempts.",
			}
			f.check = ui.NewSignal(f.page.Tracking.Check)
			f.open.Set(true)
			a.markOverlays()
			tester.Advance(300 * time.Millisecond)
			shot := func(name string) {
				if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
					savePNG(t, filepath.Join(dir, "turn-review-"+name+"-"+locale+".png"), tester.Image())
				}
			}
			click := func(label string) {
				t.Helper()
				if err := tester.Click(a.t(label)); err != nil {
					t.Fatal(err)
				}
				tester.Advance(300 * time.Millisecond)
			}
			shot("list")
			if _, ok := tester.Find(a.t("turnReview.accept")); !ok {
				t.Fatal("missing acceptance")
			}
			click("turnReview.previous")
			if _, ok := tester.Find(a.t("turnReview.accept")); ok {
				t.Fatal("can accept an earlier turn")
			}
			click("turnReview.next")
			f.preview = true
			a.markOverlays()
			tester.Advance(300 * time.Millisecond)
			shot("preview")
			if _, ok := tester.Find(a.t("turnReview.fork")); !ok {
				t.Fatal("missing fork")
			}
			click("rename.cancel")
			if f.preview || f.index != 0 {
				t.Fatal("wrong turn on return")
			}
		})
	}
}

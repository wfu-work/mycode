package mycodeui

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"mycode/internal/config"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

func TestRepoAvatarUsesGitHubOwnerAsFallback(t *testing.T) {
	root := t.TempDir()
	teamColor := color.RGBA{R: 55, G: 100, B: 183, A: 255}
	localColor := color.RGBA{R: 15, G: 130, B: 120, A: 255}
	customColor := color.RGBA{R: 102, G: 72, B: 168, A: 255}
	writeAvatarFixture(t, filepath.Join(root, "owner.png"), teamColor)
	writeAvatarFixture(t, filepath.Join(root, "Aurora", ".mycode", "icon.png"), localColor)
	writeAvatarFixture(t, filepath.Join(root, "custom.png"), customColor)
	avatar, err := os.ReadFile(filepath.Join(root, "owner.png"))
	if err != nil {
		t.Fatal(err)
	}
	var teamRequests, missingRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case "/fixture-team.png?size=64":
			teamRequests.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(avatar)
		case "/fixture-missing.png?size=64":
			if missingRequests.Add(1) == 1 {
				http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(avatar)
		default:
			t.Errorf("unexpected avatar request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp()
	app.DisableLiveTerminal()
	app.remoteImageClient = &http.Client{Transport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != "github.com" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected avatar target or credentials: %s", r.URL)
			return nil, fmt.Errorf("unexpected avatar target")
		}
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = serverURL.Scheme, serverURL.Host
		return server.Client().Transport.RoundTrip(r)
	})}
	app.ApplyPreferences("", config.Preferences{Onboarded: true, Locale: "zh-Hans", ThemeMode: 2, Repos: []config.SavedRepo{
		{ID: "repo-1", Name: "Aurora", Path: filepath.Join(root, "Aurora"), RemoteHost: "github.com", RemoteSlug: "fixture-local/aurora"},
		{ID: "repo-2", Name: "Signal", Path: filepath.Join(root, "Signal"), RemoteHost: "github.com", RemoteSlug: "Fixture-Team/signal"},
		{ID: "repo-3", Name: "Beacon", Path: filepath.Join(root, "Beacon"), RemoteHost: "github.com", RemoteSlug: "fixture-team/beacon"},
		{ID: "repo-4", Name: "Notebook", Path: filepath.Join(root, "Notebook"), RemoteHost: "github.com", RemoteSlug: "fixture-missing/notebook"},
		{ID: "repo-5", Name: "Archive", Path: filepath.Join(root, "Archive"), RemoteHost: "git.example.test", RemoteSlug: "fixture-team/archive"},
		{ID: "repo-6", Name: "Journal", Path: filepath.Join(root, "Journal"), RemoteHost: "github.com", RemoteSlug: "fixture-manual/journal", AvatarPath: filepath.Join(root, "custom.png")},
	}})
	app.RepoCollapsed = map[string]bool{"repo-1": true, "repo-2": true, "repo-3": true, "repo-4": true, "repo-5": true, "repo-6": true}
	tester := ui.NewTester(app.View, 1100, 680)
	assertAvatarColor(t, tester, "Aurora", localColor)
	assertAvatarColor(t, tester, "Signal", teamColor)
	assertAvatarColor(t, tester, "Beacon", teamColor)
	assertAvatarColor(t, tester, "Journal", customColor)
	if n := teamRequests.Load(); n != 1 {
		t.Fatalf("GitHub requests for shared owner = %d, want 1", n)
	}
	if n := missingRequests.Load(); n != 1 {
		t.Fatalf("GitHub requests for missing avatar = %d, want 1", n)
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		saveAvatarSidebar(t, tester, filepath.Join(dir, "mycode-github-avatars-dark.png"))
	}
	failed, ok := app.remoteImageCache.Load("https://github.com/fixture-missing.png?size=64")
	if !ok {
		t.Fatal("failed avatar request was not cached")
	}
	entry := failed.(*cachedImage)
	entry.mu.Lock()
	entry.lastChecked = time.Now().Add(-time.Hour)
	entry.mu.Unlock()
	if err := tester.Click("Notebook"); err != nil {
		t.Fatal(err)
	}
	assertAvatarColor(t, tester, "Notebook", teamColor)
	if n := missingRequests.Load(); n != 2 {
		t.Fatalf("GitHub requests after retry = %d, want 2", n)
	}
}

func TestRepoAvatarMenu(t *testing.T) {
	for _, tc := range []struct {
		name, locale, menu, change, reset string
		theme                             int
	}{
		{"light", "en", "Aurora project options", "Change project avatar", "Reset project avatar", 1},
		{"dark", "zh-Hans", "Aurora 的项目选项", "更换项目头像", "重置项目头像", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			prefsPath := filepath.Join(root, "preferences.json")
			managed := filepath.Join(root, "Aurora", ".mycode", "icon.png")
			custom := filepath.Join(root, "custom.png")
			teal := color.RGBA{R: 15, G: 130, B: 120, A: 255}
			purple := color.RGBA{R: 102, G: 72, B: 168, A: 255}
			writeAvatarFixture(t, managed, teal)
			writeAvatarFixture(t, custom, purple)
			writeAvatarFixture(t, filepath.Join(root, "Signal", ".mycode", "icon.png"), color.RGBA{R: 55, G: 100, B: 183, A: 255})
			prefs := config.Preferences{Onboarded: true, Locale: tc.locale, ThemeMode: tc.theme, Repos: []config.SavedRepo{
				{ID: "repo-1", Name: "Aurora", Path: filepath.Join(root, "Aurora"), BaseBranch: "main"},
				{ID: "repo-2", Name: "Signal", Path: filepath.Join(root, "Signal"), BaseBranch: "main"},
				{ID: "repo-3", Name: "Notebook", Path: filepath.Join(root, "Notebook"), BaseBranch: "main"},
			}}
			app, tester := newAvatarTester(prefsPath, prefs)
			assertAvatarColor(t, tester, "Aurora", teal)
			assertAvatarColor(t, tester, "Signal", color.RGBA{R: 55, G: 100, B: 183, A: 255})

			app.pickFilesFunc = func() ([]string, error) { return []string{custom}, nil }
			if err := tester.RightClick("Aurora"); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click(tc.change); err != nil {
				t.Fatal(err)
			}
			assertAvatarColor(t, tester, "Aurora", purple)

			prefs, err := storage.Load(prefsPath)
			if err != nil {
				t.Fatal(err)
			}
			_, tester = newAvatarTester(prefsPath, prefs)
			assertAvatarColor(t, tester, "Aurora", purple)
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				saveAvatarSidebar(t, tester, filepath.Join(dir, "mycode-project-avatars-"+tc.name+".png"))
			}

			if err := tester.Click(tc.menu); err != nil {
				t.Fatal(err)
			}
			if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
				saveAvatarSidebar(t, tester, filepath.Join(dir, "mycode-project-avatar-menu-"+tc.name+".png"))
			}
			tester.Key(0, ui.KeyEscape)
			if _, open := tester.Find(tc.reset); open {
				t.Fatal("Escape left the project options open")
			}
			if err := os.WriteFile(custom, []byte("invalid image"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click("Aurora"); err != nil {
				t.Fatal(err)
			}
			assertAvatarColor(t, tester, "Aurora", teal)
			if err := tester.RightClick("Aurora"); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click(tc.reset); err != nil {
				t.Fatal(err)
			}
			writeAvatarFixture(t, custom, purple)
			prefs, err = storage.Load(prefsPath)
			if err != nil {
				t.Fatal(err)
			}
			_, tester = newAvatarTester(prefsPath, prefs)
			assertAvatarColor(t, tester, "Aurora", teal)
		})
	}
}

func newAvatarTester(path string, prefs config.Preferences) (*App, *ui.Tester) {
	app := NewApp()
	app.DisableLiveTerminal()
	app.ApplyPreferences(path, prefs)
	return app, ui.NewTester(app.View, 1100, 680)
}

func writeAvatarFixture(t *testing.T, path string, bg color.RGBA) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	for i, bar := range []image.Rectangle{
		image.Rect(16, 31, 24, 46), image.Rect(28, 18, 36, 46), image.Rect(40, 25, 48, 46),
	} {
		ink := color.RGBA{R: 246, G: 248, B: 250, A: uint8(155 + 50*i)}
		draw.Draw(img, bar, image.NewUniform(ink), image.Point{}, draw.Over)
	}
	savePNG(t, path, img)
}

func assertAvatarColor(t *testing.T, tester *ui.Tester, repo string, want color.RGBA) {
	t.Helper()
	row, ok := tester.Find(repo)
	if !ok {
		t.Fatalf("project row %q is missing", repo)
	}
	img := tester.Image()
	for y := int(row.Y); y < int(row.Y+row.H); y++ {
		for x := int(row.X); x < int(row.X+row.W); x++ {
			if img.RGBAAt(x, y) == want {
				return
			}
		}
	}
	t.Fatalf("project %q did not render avatar color %v", repo, want)
}

func saveAvatarSidebar(t *testing.T, tester *ui.Tester, path string) {
	t.Helper()
	tester.Advance(260 * time.Millisecond)
	img := tester.Image()
	savePNG(t, path, img.SubImage(image.Rect(0, 0, 261, 484)))
}

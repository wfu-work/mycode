package mycodeui

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/storage"
	"mycode/internal/updater"

	"github.com/egoist/mygo/ui"
)

func buildTestReleaseServer(t *testing.T, version, notes string) (*httptest.Server, *updater.Client) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"MyCode.app/Contents/Info.plist":   "<plist/>",
		"MyCode.app/Contents/MacOS/MyCode": "#!/bin/sh\necho " + version + "\n",
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	zipBytes := buf.Bytes()
	sumBytes := sha256.Sum256(zipBytes)
	sumHex := hex.EncodeToString(sumBytes[:])
	assetName := updater.ExpectedAssetName(version, "darwin", "arm64")

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/xiaoxi/mycode/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": version,
				"name":     "MyCode " + version,
				"body":     notes,
				"html_url": srv.URL + "/releases/tag/" + version,
				"assets": []map[string]any{
					{
						"name":                 assetName,
						"size":                 len(zipBytes),
						"browser_download_url": srv.URL + "/download/" + assetName,
					},
					{
						"name":                 updater.ChecksumAssetName,
						"browser_download_url": srv.URL + "/download/" + updater.ChecksumAssetName,
					},
				},
			})
		case "/download/" + assetName:
			_, _ = w.Write(zipBytes)
		case "/download/" + updater.ChecksumAssetName:
			_, _ = fmt.Fprintf(w, "%s  %s\n", sumHex, assetName)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	client := &updater.Client{
		Repo:       "xiaoxi/mycode",
		APIBase:    srv.URL,
		HTTPClient: srv.Client(),
		GOOS:       "darwin",
		GOARCH:     "arm64",
	}
	return srv, client
}

func waitForUpdatePhase(t *testing.T, app *App, tester *ui.Tester, want UpdatePhase) {
	t.Helper()
	frameUntil(t, tester, fmt.Sprintf("software update phase %v", want), func() bool {
		if app.Update.Phase == UpdateError && want != UpdateError {
			t.Fatalf("unexpected UpdateError while waiting for %v: %s", want, app.Update.ErrorMsg)
		}
		return app.Update.Phase == want
	})
}

func TestInAppUpdateCheckDownloadStageAndRestartFlow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Setenv("LOCALAPPDATA", t.TempDir())
	}
	_, client := buildTestReleaseServer(t, "v0.2.0", "### What's New\n- In-app auto updater with SHA-256 verification\n- 8 bundled display languages\n- Empty worktree starter canvas")

	prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
	app, tester := newHeadlessApp(false, "zh-Hans")
	app.PrefsPath = prefsPath
	app.AppVersion = "v0.1.0"
	app.Updater = client

	var applied *updater.StagedUpdate
	quitCalled := false
	app.stageUpdateFunc = func(archivePath, version, _ string) (*updater.StagedUpdate, error) {
		fakeExec := filepath.Join(t.TempDir(), "MyCode.app", "Contents", "MacOS", "MyCode")
		return updater.StageUpdate(archivePath, version, fakeExec)
	}
	app.applyUpdateFunc = func(staged *updater.StagedUpdate) error {
		applied = staged
		return nil
	}
	app.quitAppFunc = func() {
		quitCalled = true
	}

	// Open Settings -> About Software and toggle auto-updates off/on to verify preference persistence.
	app.OpenSettings()
	tester.Frame()
	if err := tester.Click(app.t("settings.nav.about")); err != nil {
		t.Fatalf("navigate to About Software: %v", err)
	}
	tester.Frame()
	if err := tester.Click("Toggle 自动检查更新"); err != nil {
		t.Fatalf("toggle auto-update switch off: %v", err)
	}
	if !app.DisableAutoUpdate {
		t.Fatalf("expected DisableAutoUpdate=true after toggle")
	}
	saved, err := storage.Load(prefsPath)
	if err != nil || !saved.DisableAutoUpdate {
		t.Fatalf("expected DisableAutoUpdate persisted, got %+v err=%v", saved, err)
	}
	if err := tester.Click("Toggle 自动检查更新"); err != nil {
		t.Fatalf("toggle auto-update switch back on: %v", err)
	}

	// Trigger "检查更新" from Settings -> About Software.
	if err := tester.Click("检查更新"); err != nil {
		t.Fatalf("click 检查更新 in Settings: %v", err)
	}
	waitForUpdatePhase(t, app, tester, UpdateAvailable)
	tester.Frame()
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-update-available-zh.png"), tester.Image())
	}

	// Dismiss modal with "稍后" and return to workspace -> sidebar pill appears.
	if err := tester.Click("稍后"); err != nil {
		t.Fatalf("click 稍后: %v", err)
	}
	app.closeSettings()
	tester.Frame()
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-update-sidebar-pill-zh.png"), tester.Image())
	}

	// Open local service popover and click update pill to reopen the modal, then download & verify.
	if err := tester.Click("本地服务"); err != nil {
		t.Fatalf("open local service popover: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if err := tester.Click("更新 v0.2.0"); err != nil {
		t.Fatalf("click sidebar update pill: %v", err)
	}
	tester.Advance(260 * time.Millisecond)
	if err := tester.Click("下载并安装"); err != nil {
		t.Fatalf("click 下载并安装: %v", err)
	}
	waitForUpdatePhase(t, app, tester, UpdateReady)
	tester.Frame()
	tester.Advance(260 * time.Millisecond)
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "mycode-update-ready-zh.png"), tester.Image())
	}

	// Click "重启并更新" -> calls applyUpdateFunc + quitAppFunc.
	if err := tester.Click("重启并更新"); err != nil {
		t.Fatalf("click 重启并更新: %v", err)
	}
	if applied == nil || applied.Version != "v0.2.0" || !applied.IsBundle {
		t.Fatalf("expected staged v0.2.0 bundle passed to applyUpdateFunc, got %+v", applied)
	}
	if !quitCalled {
		t.Fatalf("expected quitAppFunc to be called after applying update")
	}
	_ = os.RemoveAll(applied.StageDir)
}

func TestInAppUpdateSkipVersionAndUpToDate(t *testing.T) {
	_, client := buildTestReleaseServer(t, "v0.2.0", "- Bug fixes")

	prefsPath := filepath.Join(t.TempDir(), "mycode", "preferences.json")
	app, tester := newHeadlessApp(false, "en")
	app.PrefsPath = prefsPath
	app.AppVersion = "v0.1.0"
	app.Updater = client

	app.CheckForUpdates(true)
	waitForUpdatePhase(t, app, tester, UpdateAvailable)
	tester.Frame()
	tester.Advance(260 * time.Millisecond)

	if err := tester.Click("Skip Version"); err != nil {
		t.Fatalf("click Skip Version: %v", err)
	}
	if app.SkippedVersion != "v0.2.0" || app.Update.ModalOpen {
		t.Fatalf("expected SkippedVersion=v0.2.0 and modal closed, got skip=%q open=%v", app.SkippedVersion, app.Update.ModalOpen)
	}
	if app.shouldShowSidebarUpdatePill() {
		t.Fatalf("expected sidebar update pill hidden for skipped version")
	}

	// When already running v0.2.0, checking transitions cleanly to UpdateUpToDate.
	app.AppVersion = "v0.2.0"
	app.Update.Phase = UpdateIdle
	app.CheckForUpdates(true)
	waitForUpdatePhase(t, app, tester, UpdateUpToDate)
	tester.Frame()
	tester.Advance(260 * time.Millisecond)
	if !tester.HasText("MyCode is up to date") {
		t.Fatalf("expected 'MyCode is up to date' text in modal")
	}
}

func TestSidebarSettingsTooltipReflectsUpdates(t *testing.T) {
	app, _ := newHeadlessApp(false, "zh-Hans")
	app.Update.Phase = UpdateIdle
	app.AgentUpdates = nil

	if got := app.sidebarSettingsTooltip(); got != "设置" {
		t.Fatalf("idle tooltip = %q, want %q", got, "设置")
	}

	// 1. Single agent update available.
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderCodex:  {Installed: true},
		agent.ProviderClaude: {Installed: true},
	}
	app.EnabledAgents[ProviderCodex] = true
	app.AgentUpdates = map[Provider]*AgentUpdateEntry{
		ProviderCodex: {
			Phase:         AgentUpdateAvailable,
			LatestVersion: "0.21.0",
		},
	}
	if got := app.sidebarSettingsTooltip(); !strings.Contains(got, "设置 · ") || !strings.Contains(got, "Codex") || !strings.Contains(got, "0.21.0") {
		t.Fatalf("single agent update tooltip = %q", got)
	}

	// 2. Multiple agent updates list concrete agent names.
	app.EnabledAgents[ProviderClaude] = true
	app.AgentUpdates[ProviderClaude] = &AgentUpdateEntry{
		Phase:         AgentUpdateAvailable,
		LatestVersion: "2.1.0",
	}
	if got := app.sidebarSettingsTooltip(); !strings.Contains(got, "Claude") || !strings.Contains(got, "Codex") {
		t.Fatalf("multi agent update tooltip should include both agent names, got %q", got)
	}

	// 3. App update + agent updates combined cleanly.
	app.Update.Phase = UpdateAvailable
	app.Update.Release = &updater.Release{Version: "v0.9.0"}
	if got := app.sidebarSettingsTooltip(); !strings.Contains(got, "MyCode") || !strings.Contains(got, "v0.9.0") || !strings.Contains(got, " / ") {
		t.Fatalf("combined app+agent update tooltip = %q", got)
	}
}

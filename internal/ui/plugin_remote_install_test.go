package mycodeui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
	"mycode/internal/pluginhost/signing"
)

type testRemoteRoundTripper func(*http.Request) (*http.Response, error)

func (f testRemoteRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func makeRemoteTestPluginArchive(t *testing.T, id, name, version string) ([]byte, string) {
	t.Helper()
	mf := plugin.Manifest{
		ID:      id,
		Name:    sdui.LocalizedText{"en": name, "zh-Hans": name},
		Version: version,
		Runtime: plugin.RuntimeUIPatch,
		Permissions: []plugin.Permission{
			plugin.PermUIPatch,
		},
		Patches: []sdui.UIPatch{{
			ID:       "rename-proj",
			Target:   "v1:sidebar:sections",
			Op:       sdui.PatchRenameItem,
			Priority: 10,
			Enabled:  true,
			ItemID:   "projects",
			Label:    sdui.LocalizedText{"en": "Projects", "zh-Hans": "项目"},
		}},
	}
	raw, digest, err := signing.BuildArchiveBytes(mf, nil)
	if err != nil {
		t.Fatalf("BuildArchiveBytes(%s): %v", id, err)
	}
	return raw, digest
}

func TestPluginRemoteInstallModalGitHubMultiAndLocalFlows(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	helloRaw, helloSHA := makeRemoteTestPluginArchive(t, "gh-hello-plugin", "GH Hello Plugin", "1.0.0")
	suiteARaw, suiteASHA := makeRemoteTestPluginArchive(t, "gh-suite-a", "Suite Alpha", "2.0.0")
	suiteBRaw, suiteBSHA := makeRemoteTestPluginArchive(t, "gh-suite-b", "Suite Beta", "2.0.0")
	localRaw, _ := makeRemoteTestPluginArchive(t, "local-picked-plugin", "Local Picked Plugin", "0.9.0")
	localPath := dataDir + "/local-picked-plugin-0.9.0.mcpkg"
	if err := os.WriteFile(localPath, localRaw, 0o600); err != nil {
		t.Fatalf("write local archive: %v", err)
	}

	platAssetName := fmt.Sprintf("gh-hello-plugin-1.0.0-%s-%s.mcpkg", runtime.GOOS, runtime.GOARCH)
	sums := fmt.Sprintf("%s  %s\n", helloSHA, platAssetName)
	suiteCatalog, _ := json.Marshal(pluginhost.CatalogIndex{
		SchemaVersion: 1,
		Plugins: []plugin.CatalogEntry{
			{
				Manifest:        plugin.Manifest{ID: "gh-suite-a", Name: sdui.LocalizedText{"en": "Suite Alpha"}, Version: "2.0.0", Runtime: plugin.RuntimeUIPatch},
				ArchiveFilename: "gh-suite-a-2.0.0.mcpkg",
				ArchiveSHA256:   suiteASHA,
			},
			{
				Manifest:        plugin.Manifest{ID: "gh-suite-b", Name: sdui.LocalizedText{"en": "Suite Beta"}, Version: "2.0.0", Runtime: plugin.RuntimeUIPatch},
				ArchiveFilename: "gh-suite-b-2.0.0.mcpkg",
				ArchiveSHA256:   suiteBSHA,
			},
		},
	})

	jsonResp := func(v any) *http.Response {
		b, _ := json.Marshal(v)
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        http.Header{"Content-Type": []string{"application/json"}},
			Body:          io.NopCloser(bytes.NewReader(b)),
			ContentLength: int64(len(b)),
		}
	}
	binResp := func(b []byte) *http.Response {
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        http.Header{"Content-Type": []string{"application/octet-stream"}},
			Body:          io.NopCloser(bytes.NewReader(b)),
			ContentLength: int64(len(b)),
		}
	}

	mockHTTP := &http.Client{
		Transport: testRemoteRoundTripper(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case "https://api.github.com/repos/acme/hello-plugin/releases/tags/v1.0.0":
				return jsonResp(map[string]any{
					"tag_name": "v1.0.0",
					"assets": []map[string]any{
						{"name": platAssetName, "size": len(helloRaw), "browser_download_url": "https://objects.githubusercontent.com/acme/" + platAssetName},
						{"name": "SHA256SUMS.txt", "size": len(sums), "browser_download_url": "https://objects.githubusercontent.com/acme/SHA256SUMS.txt"},
					},
				}), nil
			case "https://objects.githubusercontent.com/acme/SHA256SUMS.txt":
				return binResp([]byte(sums)), nil
			case "https://objects.githubusercontent.com/acme/" + platAssetName:
				return binResp(helloRaw), nil
			case "https://api.github.com/repos/acme/suite/releases/latest":
				return jsonResp(map[string]any{
					"tag_name": "v2.0.0",
					"assets": []map[string]any{
						{"name": "catalog.json", "size": len(suiteCatalog), "browser_download_url": "https://objects.githubusercontent.com/acme/catalog.json"},
						{"name": "gh-suite-a-2.0.0.mcpkg", "size": len(suiteARaw), "browser_download_url": "https://objects.githubusercontent.com/acme/gh-suite-a-2.0.0.mcpkg"},
						{"name": "gh-suite-b-2.0.0.mcpkg", "size": len(suiteBRaw), "browser_download_url": "https://objects.githubusercontent.com/acme/gh-suite-b-2.0.0.mcpkg"},
					},
				}), nil
			case "https://objects.githubusercontent.com/acme/catalog.json":
				return binResp(suiteCatalog), nil
			case "https://objects.githubusercontent.com/acme/gh-suite-a-2.0.0.mcpkg":
				return binResp(suiteARaw), nil
			case "https://objects.githubusercontent.com/acme/gh-suite-b-2.0.0.mcpkg":
				return binResp(suiteBRaw), nil
			default:
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("404"))}, nil
			}
		}),
	}

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:    dataDir,
		Role:       plugin.RoleDesktop,
		HTTPClient: mockHTTP,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close(ctx)
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()
	app.Plugins = mgr
	app.RefreshPluginUI()
	app.OpenPluginCenter()
	app.Sync()
	tester.Resize(1280, 820)
	tester.Frame()

	st := app.ensurePluginCenterState()

	// 1. Open unified Install Plugin modal (defaults to Online tab).
	if err := tester.Click(app.t("plugins.installPlugin")); err != nil {
		t.Fatalf("click Install Plugin: %v", err)
	}
	tester.Frame()
	if !st.installModalOpen.Peek() || st.installTabSig.Peek() != 0 {
		t.Fatalf("expected install modal open on Online tab, open=%v tab=%d", st.installModalOpen.Peek(), st.installTabSig.Peek())
	}

	// 2. HTTP URL must show localized error without closing modal.
	st.installURLSig.Set("http://example.com/bad.mcpkg")
	if err := tester.Click(app.t("plugins.remoteFetchBtn")); err != nil {
		t.Fatalf("click fetch with http url: %v", err)
	}
	tester.Frame()
	if !strings.Contains(st.installErrorSig.Peek(), "HTTPS") {
		t.Fatalf("expected HTTPS error message, got %q", st.installErrorSig.Peek())
	}

	// 3. Valid GitHub shorthand resolves, stages, closes install modal, and opens permission review.
	st.installURLSig.Set("acme/hello-plugin@v1.0.0")
	if err := tester.Click(app.t("plugins.remoteFetchBtn")); err != nil {
		t.Fatalf("click fetch for GitHub repo: %v", err)
	}
	tester.Frame()
	if st.installModalOpen.Peek() {
		t.Fatalf("expected install modal to close after staging single candidate (err=%q)", st.installErrorSig.Peek())
	}
	if !st.permModalOpen.Peek() || st.permEntry == nil || st.permEntry.Manifest.ID != "gh-hello-plugin" {
		t.Fatalf("expected permission review modal for gh-hello-plugin, open=%v entry=%+v", st.permModalOpen.Peek(), st.permEntry)
	}
	stagedPath := st.permStagedPath
	if stagedPath == "" {
		t.Fatal("expected staged temp file path recorded for cleanup")
	}

	// Approve & Install inside immutable permission review modal.
	if err := tester.Click(app.t("plugins.approveInstall")); err != nil {
		t.Fatalf("click approve install: %v", err)
	}
	tester.Frame()

	inst, err := mgr.Get(ctx, "gh-hello-plugin")
	if err != nil {
		t.Fatalf("expected gh-hello-plugin installed: %v", err)
	}
	if inst.Source != "github" || inst.SourceURL != "https://github.com/acme/hello-plugin/releases/tag/v1.0.0" {
		t.Fatalf("expected persisted github SourceURL, got source=%q url=%q", inst.Source, inst.SourceURL)
	}
	if _, err := os.Stat(stagedPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp staged archive cleaned up after install, stat err=%v", err)
	}

	// 4. Multi-plugin GitHub Release shows candidate picker; picking one stages & opens permission review.
	app.openPluginInstallModal(0)
	tester.Frame()
	st.installURLSig.Set("https://github.com/acme/suite")
	if err := tester.Click(app.t("plugins.remoteFetchBtn")); err != nil {
		t.Fatalf("click fetch multi-plugin suite: %v", err)
	}
	tester.Frame()
	if len(st.installCandidates) != 2 {
		t.Fatalf("expected 2 selectable candidates, got %d (err=%q)", len(st.installCandidates), st.installErrorSig.Peek())
	}
	if err := tester.Click(app.t("plugins.remoteSelectInstall")); err != nil {
		t.Fatalf("click select candidate: %v", err)
	}
	tester.Frame()
	if !st.permModalOpen.Peek() || st.permEntry == nil || st.permEntry.Manifest.ID != "gh-suite-a" {
		t.Fatalf("expected permission review modal for gh-suite-a, open=%v entry=%+v", st.permModalOpen.Peek(), st.permEntry)
	}
	cancelStagedPath := st.permStagedPath
	if err := tester.Click(app.t("rename.cancel")); err != nil {
		t.Fatalf("cancel permission review: %v", err)
	}
	tester.Frame()
	if _, err := os.Stat(cancelStagedPath); !os.IsNotExist(err) {
		t.Fatalf("expected staged archive removed on permission review cancel, stat err=%v", err)
	}

	// 5. Local file tab triggers pickPluginArchiveFunc and opens permission review.
	app.pickPluginArchiveFunc = func() (string, error) { return localPath, nil }
	app.openPluginInstallModal(0)
	tester.Frame()
	if err := tester.Click(app.t("plugins.installTabLocal")); err != nil {
		t.Fatalf("switch to local tab: %v", err)
	}
	tester.Frame()
	if err := tester.Click(app.t("plugins.installFile")); err != nil {
		t.Fatalf("click local install button: %v", err)
	}
	tester.Frame()
	if !st.permModalOpen.Peek() || st.permEntry == nil || st.permEntry.Manifest.ID != "local-picked-plugin" {
		t.Fatalf("expected permission review modal for local-picked-plugin, open=%v entry=%+v", st.permModalOpen.Peek(), st.permEntry)
	}
}

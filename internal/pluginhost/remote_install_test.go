package pluginhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost/signing"
	"mycode/internal/pluginhost/wasm"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func httpJSONResp(status int, body any, hdrs ...string) *http.Response {
	raw, _ := json.Marshal(body)
	h := make(http.Header)
	h.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(hdrs); i += 2 {
		h.Set(hdrs[i], hdrs[i+1])
	}
	return &http.Response{
		StatusCode:    status,
		Header:        h,
		Body:          io.NopCloser(bytes.NewReader(raw)),
		ContentLength: int64(len(raw)),
	}
}

func httpBytesResp(status int, raw []byte, contentType string) *http.Response {
	h := make(http.Header)
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	return &http.Response{
		StatusCode:    status,
		Header:        h,
		Body:          io.NopCloser(bytes.NewReader(raw)),
		ContentLength: int64(len(raw)),
	}
}

func buildTestUIPatchArchive(t *testing.T, id, name, version string) ([]byte, string) {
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
			ID:       "patch-1",
			Target:   "v1:sidebar:sections",
			Op:       sdui.PatchRenameItem,
			Priority: 10,
			Enabled:  true,
			ItemID:   "projects",
			Label:    sdui.LocalizedText{"en": "Workspaces"},
		}},
	}
	raw, digest, err := signing.BuildArchiveBytes(mf, nil)
	if err != nil {
		t.Fatalf("BuildArchiveBytes(%s): %v", id, err)
	}
	return raw, digest
}

func TestParseRemoteInputAndSecurity(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw       string
		wantKind  string
		wantOwner string
		wantRepo  string
		wantTag   string
		wantSrc   string
	}{
		{"acme/my-plugin", "github_release", "acme", "my-plugin", "", "github"},
		{"acme/my-plugin@v1.2.3", "github_release", "acme", "my-plugin", "v1.2.3", "github"},
		{"github.com/acme/my-plugin", "github_release", "acme", "my-plugin", "", "github"},
		{"https://github.com/acme/my-plugin.git", "github_release", "acme", "my-plugin", "", "github"},
		{"https://github.com/acme/my-plugin/releases/tag/v2.0.0", "github_release", "acme", "my-plugin", "v2.0.0", "github"},
		{"https://github.com/acme/my-plugin/releases/download/v2.0.0/foo-2.0.0-darwin-arm64.mcpkg", "direct_mcpkg", "acme", "my-plugin", "v2.0.0", "github"},
		{"https://github.com/acme/my-plugin/releases/latest/download/catalog.json", "catalog", "acme", "my-plugin", "", "github"},
		{"https://github.com/acme/my-plugin/tree/main/plugins/hello", "github_tree", "acme", "my-plugin", "", "github"},
		{"https://cdn.example.com/plugins/hello-1.0.0.mcpkg", "direct_mcpkg", "", "", "", "remote_url"},
		{"https://cdn.example.com/plugins/catalog.json", "catalog", "", "", "", "remote_url"},
	}

	for _, tc := range cases {
		got, err := parseRemoteInput(tc.raw, false)
		if err != nil {
			t.Fatalf("parseRemoteInput(%q) unexpected error: %v", tc.raw, err)
		}
		if got.kind != tc.wantKind || got.owner != tc.wantOwner || got.repo != tc.wantRepo || got.tag != tc.wantTag || got.source != tc.wantSrc {
			t.Fatalf("parseRemoteInput(%q) = %+v; want kind=%s owner=%s repo=%s tag=%s src=%s",
				tc.raw, got, tc.wantKind, tc.wantOwner, tc.wantRepo, tc.wantTag, tc.wantSrc)
		}
	}

	if !LooksLikeRemotePluginSource("acme/my-plugin@v1.0.0") {
		t.Fatal("expected owner/repo@tag to look like remote source")
	}
	if LooksLikeRemotePluginSource("./dist/my-plugin.mcpkg") {
		t.Fatal("expected local .mcpkg path not to look like remote source")
	}

	// Security rejections
	if _, err := parseRemoteInput("http://github.com/acme/my-plugin", false); !errors.Is(err, ErrHTTPSRequired) {
		t.Fatalf("expected ErrHTTPSRequired for http://, got %v", err)
	}
	if _, err := parseRemoteInput("https://user:pass@example.com/foo.mcpkg", false); !errors.Is(err, ErrInvalidRemoteSource) {
		t.Fatalf("expected ErrInvalidRemoteSource for embedded creds, got %v", err)
	}
	if _, err := parseRemoteInput("https://169.254.169.254/latest/meta-data", false); !errors.Is(err, wasm.ErrPrivateIPDenied) {
		t.Fatalf("expected ErrPrivateIPDenied for cloud metadata IP, got %v", err)
	}
	if _, err := parseRemoteInput("https://127.0.0.1/foo.mcpkg", false); !errors.Is(err, wasm.ErrPrivateIPDenied) {
		t.Fatalf("expected ErrPrivateIPDenied for loopback IP, got %v", err)
	}
	if _, err := parseRemoteInput("https://localhost/foo.mcpkg", false); !errors.Is(err, wasm.ErrPrivateIPDenied) {
		t.Fatalf("expected ErrPrivateIPDenied for localhost, got %v", err)
	}
}

func TestResolveAndStageGitHubReleaseWithSHA256AndSQLiteSourceURL(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	darwinArchive, darwinSHA := buildTestUIPatchArchive(t, "acme-remote-hello", "Acme Remote Hello", "1.2.0")
	linuxArchive, linuxSHA := buildTestUIPatchArchive(t, "acme-remote-hello", "Acme Remote Hello", "1.2.0")
	sumsText := fmt.Sprintf("%s  acme-remote-hello-1.2.0-darwin-arm64.mcpkg\n%s  acme-remote-hello-1.2.0-linux-amd64.mcpkg\n", darwinSHA, linuxSHA)

	var seenAPIAuth, seenCDNAuth string
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case "https://api.github.com/repos/acme/hello/releases/tags/v1.2.0":
				seenAPIAuth = req.Header.Get("Authorization")
				return httpJSONResp(http.StatusOK, githubReleaseDTO{
					TagName: "v1.2.0",
					Assets: []githubAssetDTO{
						{
							Name:               "acme-remote-hello-1.2.0-darwin-arm64.mcpkg",
							Size:               int64(len(darwinArchive)),
							URL:                "https://api.github.com/repos/acme/hello/releases/assets/101",
							BrowserDownloadURL: "https://objects.githubusercontent.com/acme/acme-remote-hello-1.2.0-darwin-arm64.mcpkg",
						},
						{
							Name:               "acme-remote-hello-1.2.0-linux-amd64.mcpkg",
							Size:               int64(len(linuxArchive)),
							URL:                "https://api.github.com/repos/acme/hello/releases/assets/102",
							BrowserDownloadURL: "https://objects.githubusercontent.com/acme/acme-remote-hello-1.2.0-linux-amd64.mcpkg",
						},
						{
							Name:               "SHA256SUMS.txt",
							Size:               int64(len(sumsText)),
							URL:                "https://api.github.com/repos/acme/hello/releases/assets/103",
							BrowserDownloadURL: "https://objects.githubusercontent.com/acme/SHA256SUMS.txt",
						},
					},
				}), nil
			case "https://api.github.com/repos/acme/hello/releases/assets/103":
				return httpBytesResp(http.StatusOK, []byte(sumsText), "text/plain"), nil
			case "https://api.github.com/repos/acme/hello/releases/assets/101":
				h := make(http.Header)
				h.Set("Location", "https://objects.githubusercontent.com/acme/acme-remote-hello-1.2.0-darwin-arm64.mcpkg")
				return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
			case "https://objects.githubusercontent.com/acme/acme-remote-hello-1.2.0-darwin-arm64.mcpkg":
				seenCDNAuth = req.Header.Get("Authorization")
				return httpBytesResp(http.StatusOK, darwinArchive, "application/octet-stream"), nil
			case "https://api.github.com/repos/acme/ratelimited/releases/latest":
				return httpJSONResp(http.StatusForbidden, map[string]string{"message": "rate limit"}, "X-RateLimit-Remaining", "0"), nil
			default:
				return httpBytesResp(http.StatusNotFound, []byte("not found"), "text/plain"), nil
			}
		}),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if !isGitHubAuthHost(req.URL.Hostname()) {
				req.Header.Del("Authorization")
			}
			return nil
		},
	}

	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir:    dataDir,
		Role:       plugin.RoleDesktop,
		HTTPClient: client,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// 1. Platform mismatch reports available platforms clearly.
	_, err = mgr.ResolveRemoteSource(ctx, "acme/hello@v1.2.0", RemoteInstallOptions{
		GitHubToken: "secret-tok",
		TargetOS:    "windows",
		TargetArch:  "amd64",
	})
	if !errors.Is(err, ErrNoMatchingPlatformAsset) || !strings.Contains(err.Error(), "darwin/arm64") {
		t.Fatalf("expected ErrNoMatchingPlatformAsset mentioning darwin/arm64, got %v", err)
	}

	// 2. Rate limit error detection.
	_, err = mgr.ResolveRemoteSource(ctx, "acme/ratelimited", RemoteInstallOptions{})
	if !errors.Is(err, ErrGitHubRateLimited) {
		t.Fatalf("expected ErrGitHubRateLimited, got %v", err)
	}

	// 3. Matching darwin/arm64 resolves with SHA256SUMS.txt digest, stages cleanly, strips token on CDN redirect, and persists SourceURL in SQLite.
	var progressStages []string
	res, err := mgr.ResolveRemoteSource(ctx, "acme/hello@v1.2.0", RemoteInstallOptions{
		GitHubToken: "secret-tok",
		TargetOS:    "darwin",
		TargetArch:  "arm64",
		OnProgress:  func(p RemoteDownloadProgress) { progressStages = append(progressStages, p.Stage) },
	})
	if err != nil {
		t.Fatalf("ResolveRemoteSource: %v", err)
	}
	if len(res.Candidates) != 1 || res.Candidates[0].ExpectedSHA256 != darwinSHA {
		t.Fatalf("unexpected candidates: %+v", res.Candidates)
	}
	if seenAPIAuth != "Bearer secret-tok" {
		t.Fatalf("expected Bearer token on api.github.com, got %q", seenAPIAuth)
	}

	// 4. Tampered expected SHA-256 must fail and clean up staged file.
	_, err = mgr.StageRemoteCandidate(ctx, res.Candidates[0], RemoteInstallOptions{
		GitHubToken:    "secret-tok",
		ExpectedSHA256: strings.Repeat("0", 64),
	})
	if !errors.Is(err, ErrArchiveDigestMismatch) {
		t.Fatalf("expected ErrArchiveDigestMismatch, got %v", err)
	}

	// 5. Valid staging succeeds and strips Authorization header on CDN redirect.
	staged, err := mgr.StageRemoteCandidate(ctx, res.Candidates[0], RemoteInstallOptions{
		GitHubToken: "secret-tok",
		OnProgress:  func(p RemoteDownloadProgress) { progressStages = append(progressStages, p.Stage) },
	})
	if err != nil {
		t.Fatalf("StageRemoteCandidate: %v", err)
	}
	if seenCDNAuth != "" {
		t.Fatalf("expected Authorization header stripped on CDN redirect, got %q", seenCDNAuth)
	}
	if staged.Entry.Source != "github" || staged.Entry.SourceURL != "https://github.com/acme/hello/releases/tag/v1.2.0" {
		t.Fatalf("unexpected staged entry origin: source=%q sourceURL=%q", staged.Entry.Source, staged.Entry.SourceURL)
	}

	// 6. Install staged archive and verify SourceURL persists across manager restart.
	inst, err := mgr.InstallFromFile(ctx, staged.StagedPath, InstallOptions{
		Source:             staged.Entry.Source,
		SourceURL:          staged.Entry.SourceURL,
		GrantedPermissions: staged.Entry.Manifest.Permissions,
		HasGrantedOverride: true,
		Enable:             true,
	})
	if err != nil {
		t.Fatalf("InstallFromFile: %v", err)
	}
	if inst.Source != "github" || inst.SourceURL != "https://github.com/acme/hello/releases/tag/v1.2.0" {
		t.Fatalf("expected github SourceURL persisted, got source=%q url=%q", inst.Source, inst.SourceURL)
	}

	// CleanupStagedArchive removes staged file and refuses paths outside staging/.
	unrelated := filepath.Join(dataDir, "keep-me.mcpkg")
	_ = os.WriteFile(unrelated, []byte("keep"), 0o600)
	mgr.CleanupStagedArchive(unrelated)
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatalf("CleanupStagedArchive deleted file outside staging/: %v", err)
	}
	mgr.CleanupStagedArchive(staged.StagedPath)
	if _, err := os.Stat(staged.StagedPath); !os.IsNotExist(err) {
		t.Fatalf("expected staged archive removed, stat err=%v", err)
	}
	_ = mgr.Close(ctx)

	// Reopen manager on the same SQLite DB to verify source_url round-trip.
	mgr2, err := NewManager(ctx, ManagerConfig{DataDir: dataDir, Role: plugin.RoleDesktop})
	if err != nil {
		t.Fatalf("reopen NewManager: %v", err)
	}
	defer mgr2.Close(ctx)
	if err := mgr2.Start(ctx); err != nil {
		t.Fatalf("reopen Start: %v", err)
	}
	reloaded, err := mgr2.Get(ctx, "acme-remote-hello")
	if err != nil {
		t.Fatalf("Get reloaded: %v", err)
	}
	if reloaded.Source != "github" || reloaded.SourceURL != "https://github.com/acme/hello/releases/tag/v1.2.0" {
		t.Fatalf("reloaded plugin lost SourceURL: source=%q url=%q", reloaded.Source, reloaded.SourceURL)
	}
}

func TestResolveGitHubMultiPluginCatalogAndDeclarativeFallback(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	p1Raw, p1SHA := buildTestUIPatchArchive(t, "suite-alpha", "Suite Alpha", "1.0.0")
	p2Raw, p2SHA := buildTestUIPatchArchive(t, "suite-beta", "Suite Beta", "1.0.0")
	catalogIdx := CatalogIndex{
		SchemaVersion: 1,
		Plugins: []plugin.CatalogEntry{
			{
				Manifest:        plugin.Manifest{ID: "suite-alpha", Name: sdui.LocalizedText{"en": "Suite Alpha"}, Version: "1.0.0", Runtime: plugin.RuntimeUIPatch},
				ArchiveFilename: "suite-alpha-1.0.0.mcpkg",
				ArchiveSHA256:   p1SHA,
			},
			{
				Manifest:        plugin.Manifest{ID: "suite-beta", Name: sdui.LocalizedText{"en": "Suite Beta"}, Version: "1.0.0", Runtime: plugin.RuntimeUIPatch},
				ArchiveFilename: "suite-beta-1.0.0.mcpkg",
				ArchiveSHA256:   p2SHA,
			},
		},
	}
	catalogBytes, _ := json.Marshal(catalogIdx)

	declManifest := plugin.Manifest{
		ID:          "decl-theme-pack",
		Name:        sdui.LocalizedText{"en": "Declarative Theme"},
		Version:     "0.3.0",
		Runtime:     plugin.RuntimeUIPatch,
		Permissions: []plugin.Permission{plugin.PermUIPatch},
		Patches: []sdui.UIPatch{{
			ID:       "rename-1",
			Target:   "v1:sidebar:sections",
			Op:       sdui.PatchRenameItem,
			Priority: 10,
			Enabled:  true,
			ItemID:   "projects",
			Label:    sdui.LocalizedText{"en": "Repos"},
		}},
	}
	sidecarManifest := plugin.Manifest{
		ID:         "compiled-only",
		Name:       sdui.LocalizedText{"en": "Compiled Only"},
		Version:    "0.1.0",
		Runtime:    plugin.RuntimeSidecar,
		Entrypoint: "bin/plugin",
	}

	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case "https://api.github.com/repos/acme/suite/releases/latest":
				return httpJSONResp(http.StatusOK, githubReleaseDTO{
					TagName: "v1.0.0",
					Assets: []githubAssetDTO{
						{Name: "catalog.json", BrowserDownloadURL: "https://objects.githubusercontent.com/suite/catalog.json"},
						{Name: "suite-alpha-1.0.0.mcpkg", Size: int64(len(p1Raw)), BrowserDownloadURL: "https://objects.githubusercontent.com/suite/suite-alpha-1.0.0.mcpkg"},
						{Name: "suite-beta-1.0.0.mcpkg", Size: int64(len(p2Raw)), BrowserDownloadURL: "https://objects.githubusercontent.com/suite/suite-beta-1.0.0.mcpkg"},
					},
				}), nil
			case "https://objects.githubusercontent.com/suite/catalog.json":
				return httpBytesResp(http.StatusOK, catalogBytes, "application/json"), nil
			case "https://objects.githubusercontent.com/suite/suite-alpha-1.0.0.mcpkg":
				return httpBytesResp(http.StatusOK, p1Raw, "application/octet-stream"), nil
			case "https://objects.githubusercontent.com/suite/suite-beta-1.0.0.mcpkg":
				return httpBytesResp(http.StatusOK, p2Raw, "application/octet-stream"), nil

			// Declarative repo without releases
			case "https://api.github.com/repos/acme/decl-only/releases/latest",
				"https://api.github.com/repos/acme/decl-only/releases?per_page=5":
				return httpBytesResp(http.StatusNotFound, []byte("{}"), "application/json"), nil
			case "https://api.github.com/repos/acme/decl-only":
				return httpJSONResp(http.StatusOK, map[string]string{"default_branch": "main"}), nil
			case "https://raw.githubusercontent.com/acme/decl-only/main/manifest.json":
				return httpJSONResp(http.StatusOK, declManifest), nil

			// Compiled sidecar repo without releases
			case "https://api.github.com/repos/acme/sidecar-src/releases/latest",
				"https://api.github.com/repos/acme/sidecar-src/releases?per_page=5":
				return httpBytesResp(http.StatusNotFound, []byte("{}"), "application/json"), nil
			case "https://api.github.com/repos/acme/sidecar-src":
				return httpJSONResp(http.StatusOK, map[string]string{"default_branch": "main"}), nil
			case "https://raw.githubusercontent.com/acme/sidecar-src/main/manifest.json":
				return httpJSONResp(http.StatusOK, sidecarManifest), nil

			default:
				return httpBytesResp(http.StatusNotFound, []byte("not found"), "text/plain"), nil
			}
		}),
	}

	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir:    dataDir,
		Role:       plugin.RoleDesktop,
		HTTPClient: client,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close(ctx)

	// 1. Multi-plugin catalog release
	res, err := mgr.ResolveRemoteSource(ctx, "https://github.com/acme/suite", RemoteInstallOptions{})
	if err != nil {
		t.Fatalf("resolve multi-plugin suite: %v", err)
	}
	if len(res.Candidates) != 2 {
		t.Fatalf("expected 2 candidates from catalog.json release, got %d", len(res.Candidates))
	}

	// 2. Zero-binary declarative fallback builds a valid inspectable .mcpkg
	declRes, err := mgr.ResolveRemoteSource(ctx, "acme/decl-only", RemoteInstallOptions{})
	if err != nil {
		t.Fatalf("resolve declarative fallback: %v", err)
	}
	if declRes.Kind != "github_declarative" || len(declRes.Candidates) != 1 {
		t.Fatalf("unexpected declarative resolution: %+v", declRes)
	}
	staged, err := mgr.StageRemoteCandidate(ctx, declRes.Candidates[0], RemoteInstallOptions{})
	if err != nil {
		t.Fatalf("stage declarative repo: %v", err)
	}
	defer mgr.CleanupStagedArchive(staged.StagedPath)
	if staged.Entry.Manifest.ID != "decl-theme-pack" || staged.Entry.Source != "github" {
		t.Fatalf("unexpected staged declarative plugin: %+v", staged.Entry)
	}

	// 3. Compiled sidecar repo without release returns clear ErrSourceRepoNeedsRelease
	_, err = mgr.ResolveRemoteSource(ctx, "acme/sidecar-src", RemoteInstallOptions{})
	if !errors.Is(err, ErrSourceRepoNeedsRelease) {
		t.Fatalf("expected ErrSourceRepoNeedsRelease, got %v", err)
	}
}

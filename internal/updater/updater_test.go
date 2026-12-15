package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareVersionsAndIsNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v0.1.0", "v0.1.0", 0},
		{"0.1.0", "v0.1.0", 0},
		{"v0.1.0", "v0.2.0", -1},
		{"v0.10.0", "v0.2.0", 1},
		{"v1.0.0-beta.1", "v1.0.0", -1},
		{"v1.0.0-alpha.2", "v1.0.0-beta.1", -1},
		{"v1.0.0-rc.2", "v1.0.0-rc.10", -1},
		{"dev", "v0.1.0", -1},
		{"", "v0.1.0", -1},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}

	if !IsNewer("v0.1.0", "v0.1.1") {
		t.Fatalf("expected v0.1.1 newer than v0.1.0")
	}
	if IsNewer("v0.2.0", "v0.1.9") {
		t.Fatalf("expected v0.1.9 not newer than v0.2.0")
	}
	if !IsDevVersion("dev") || IsDevVersion("v0.2.0") {
		t.Fatalf("unexpected IsDevVersion results")
	}
}

func TestExpectedAssetNameAndParseSHA256Sums(t *testing.T) {
	if got := ExpectedAssetName("v0.3.0", "darwin", "arm64"); got != "MyCode-v0.3.0-macos-arm64.zip" {
		t.Fatalf("unexpected darwin asset name: %q", got)
	}
	if got := ExpectedAssetName("v0.3.0", "linux", "amd64"); got != "MyCode-v0.3.0-linux-amd64.tar.gz" {
		t.Fatalf("unexpected linux asset name: %q", got)
	}
	if got := ExpectedAssetName("v0.3.0", "windows", "amd64"); got != "MyCode-v0.3.0-windows-amd64.zip" {
		t.Fatalf("unexpected windows asset name: %q", got)
	}

	sumA := strings.Repeat("a", 64)
	sumB := strings.Repeat("b", 64)
	content := fmt.Sprintf("%s  MyCode-v0.3.0-macos-arm64.zip\n%s *MyCode-v0.3.0-linux-amd64.tar.gz\n", sumA, sumB)

	got, ok := ParseSHA256Sums(content, "MyCode-v0.3.0-macos-arm64.zip")
	if !ok || got != sumA {
		t.Fatalf("ParseSHA256Sums macos = (%q, %v), want (%q, true)", got, ok, sumA)
	}
	got, ok = ParseSHA256Sums(content, "MyCode-v0.3.0-linux-amd64.tar.gz")
	if !ok || got != sumB {
		t.Fatalf("ParseSHA256Sums linux = (%q, %v), want (%q, true)", got, ok, sumB)
	}
	if _, ok := ParseSHA256Sums(content, "missing.zip"); ok {
		t.Fatalf("expected missing.zip not found")
	}
}

func TestCheckDownloadVerifyAndStageMacOSBundle(t *testing.T) {
	// Create a synthetic zip containing MyCode.app/Contents/MacOS/MyCode.
	zipBytes := buildSyntheticZip(t, map[string]string{
		"MyCode.app/Contents/Info.plist":   "<plist/>",
		"MyCode.app/Contents/MacOS/MyCode": "#!/bin/sh\necho updated\n",
	})
	sumBytes := sha256.Sum256(zipBytes)
	sumHex := hex.EncodeToString(sumBytes[:])
	assetName := "MyCode-v0.2.0-macos-arm64.zip"

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/example/mycode/releases/latest":
			_ = json.NewEncoder(w).Encode(ghRelease{
				TagName: "v0.2.0",
				Name:    "MyCode v0.2.0",
				Body:    "## Highlights\n- In-app auto updater",
				HTMLURL: srv.URL + "/releases/tag/v0.2.0",
				Assets: []ghAsset{
					{
						Name:               assetName,
						Size:               int64(len(zipBytes)),
						BrowserDownloadURL: srv.URL + "/download/" + assetName,
					},
					{
						Name:               ChecksumAssetName,
						BrowserDownloadURL: srv.URL + "/download/" + ChecksumAssetName,
					},
				},
			})
		case "/download/" + assetName:
			_, _ = w.Write(zipBytes)
		case "/download/" + ChecksumAssetName:
			_, _ = fmt.Fprintf(w, "%s  %s\n", sumHex, assetName)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &Client{
		Repo:       "example/mycode",
		APIBase:    srv.URL,
		HTTPClient: srv.Client(),
		GOOS:       "darwin",
		GOARCH:     "arm64",
	}

	res, err := client.Check(context.Background(), "v0.1.0")
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !res.UpdateAvailable || res.Release == nil || res.Release.Version != "v0.2.0" {
		t.Fatalf("unexpected CheckResult: %+v", res)
	}
	if res.Release.AssetName != assetName || res.Release.ChecksumURL == "" {
		t.Fatalf("expected matched macOS asset and checksum URL, got %+v", res.Release)
	}

	var maxDownloaded int64
	destDir := t.TempDir()
	archivePath, err := client.DownloadAndVerify(context.Background(), res.Release, destDir, func(downloaded, total int64) {
		if downloaded > maxDownloaded {
			maxDownloaded = downloaded
		}
	})
	if err != nil {
		t.Fatalf("DownloadAndVerify: %v", err)
	}
	if maxDownloaded != int64(len(zipBytes)) {
		t.Fatalf("expected progress=%d, got %d", len(zipBytes), maxDownloaded)
	}

	// Stage for a simulated running .app bundle.
	fakeExec := filepath.Join(t.TempDir(), "MyCode.app", "Contents", "MacOS", "MyCode")
	staged, err := StageUpdate(archivePath, res.Release.Version, fakeExec)
	if err != nil {
		t.Fatalf("StageUpdate: %v", err)
	}
	defer os.RemoveAll(staged.StageDir)

	if !staged.IsBundle || filepath.Base(staged.NewPath) != "MyCode.app" {
		t.Fatalf("expected staged macOS .app bundle, got %+v", staged)
	}
	if filepath.Base(staged.TargetPath) != "MyCode.app" {
		t.Fatalf("expected target MyCode.app, got %q", staged.TargetPath)
	}
}

func TestDownloadAndVerifyRejectsChecksumMismatch(t *testing.T) {
	payload := []byte("corrupted archive bytes")
	wrongSum := strings.Repeat("0", 64)
	assetName := "MyCode-v0.2.0-linux-amd64.tar.gz"

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/download/" + assetName:
			_, _ = w.Write(payload)
		case "/download/" + ChecksumAssetName:
			_, _ = fmt.Fprintf(w, "%s  %s\n", wrongSum, assetName)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &Client{
		HTTPClient: srv.Client(),
		GOOS:       "linux",
		GOARCH:     "amd64",
	}
	rel := &Release{
		Version:     "v0.2.0",
		AssetName:   assetName,
		AssetURL:    srv.URL + "/download/" + assetName,
		ChecksumURL: srv.URL + "/download/" + ChecksumAssetName,
	}
	if _, err := client.DownloadAndVerify(context.Background(), rel, t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "SHA-256 verification failed") {
		t.Fatalf("expected SHA-256 verification error, got %v", err)
	}
}

func TestDownloadAndVerifyRejectsMissingChecksumManifest(t *testing.T) {
	if DefaultRepo != "wfu-work/mycode" {
		t.Fatalf("expected DefaultRepo=wfu-work/mycode, got %q", DefaultRepo)
	}
	client := &Client{GOOS: "linux", GOARCH: "amd64"}
	rel := &Release{
		Version:   "v0.2.0",
		AssetName: "MyCode-v0.2.0-linux-amd64.tar.gz",
		AssetURL:  "https://example.invalid/MyCode-v0.2.0-linux-amd64.tar.gz",
	}
	if _, err := client.DownloadAndVerify(context.Background(), rel, t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), ChecksumAssetName) {
		t.Fatalf("expected fail-closed missing checksum manifest error, got %v", err)
	}
}

func TestCheckHandles404NoReleaseYet(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	client := &Client{
		Repo:       "example/mycode",
		APIBase:    srv.URL,
		HTTPClient: srv.Client(),
	}
	res, err := client.Check(context.Background(), "v0.1.0")
	if err != nil {
		t.Fatalf("expected nil error on 404, got %v", err)
	}
	if !res.NoReleaseYet || res.UpdateAvailable {
		t.Fatalf("expected NoReleaseYet=true and UpdateAvailable=false, got %+v", res)
	}
}

func TestStageUpdateTarGzAndDetectAppBundle(t *testing.T) {
	bundle, ok := DetectAppBundle("/Applications/MyCode.app/Contents/MacOS/MyCode")
	if want := filepath.FromSlash("/Applications/MyCode.app"); !ok || bundle != want {
		t.Fatalf("DetectAppBundle = (%q, %v), want (%q, true)", bundle, ok, want)
	}
	if _, ok := DetectAppBundle("/usr/local/bin/mycode"); ok {
		t.Fatalf("expected /usr/local/bin/mycode not to be detected as .app bundle")
	}

	tarPath := filepath.Join(t.TempDir(), "MyCode-v0.2.0-linux-amd64.tar.gz")
	writeSyntheticTarGz(t, tarPath, "mycode", "#!/bin/sh\necho ok\n")

	fakeBin := filepath.Join(t.TempDir(), "mycode")
	staged, err := StageUpdate(tarPath, "v0.2.0", fakeBin)
	if err != nil {
		t.Fatalf("StageUpdate tar.gz: %v", err)
	}
	defer os.RemoveAll(staged.StageDir)

	if staged.IsBundle || filepath.Base(staged.NewPath) != "mycode" {
		t.Fatalf("expected standalone binary stage, got %+v", staged)
	}
}

func buildSyntheticZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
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
	return buf.Bytes()
}

func writeSyntheticTarGz(t *testing.T, path, name, body string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create tar.gz: %v", err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name: name,
		Mode: 0o755,
		Size: int64(len(body)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write([]byte(body)); err != nil {
		t.Fatalf("tar body: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
}

func TestStableChannelFiltersCandidates(t *testing.T) {
	for _, release := range []ghRelease{
		{TagName: "v2.0.0", Draft: true},
		{TagName: "v2.0.0", Prerelease: true},
		{TagName: "v2.0.0-rc.1"}, {TagName: "v2.0.0-"},
		{TagName: "v02.0.0"}, {TagName: "v2.0"}, {TagName: "plugins-v2.0.0"},
	} {
		t.Run(release.TagName, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(release)
			}))
			defer s.Close()
			res, err := (&Client{APIBase: s.URL}).Check(context.Background(), "v1.0.0")
			if err != nil || !res.NoReleaseYet || res.Release != nil || res.UpdateAvailable {
				t.Fatalf("unexpected stable update: %+v, %v", res, err)
			}
		})
	}
}

func TestCheckRejectsDuplicateAssets(t *testing.T) {
	for _, name := range []string{ChecksumAssetName, ExpectedAssetName("v2.0.0", "linux", "amd64")} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(ghRelease{TagName: "v2.0.0", Assets: []ghAsset{{Name: name}, {Name: name}}})
		}))
		client := &Client{APIBase: s.URL, GOOS: "linux", GOARCH: "amd64"}
		_, err := client.Check(context.Background(), "v1.0.0")
		s.Close()
		if err == nil {
			t.Fatalf("accepted duplicate %s", name)
		}
	}
}

func TestManifestRequiresOneExactEntry(t *testing.T) {
	sum := strings.Repeat("a", 64)
	line := sum + "  app.zip\n"
	for _, body := range []string{
		line + line, line + "bad *app.zip", sum + "  dir/app.zip",
		sum + "  app.zip other", line + strings.Repeat("x", 1<<17),
	} {
		if _, ok := ParseSHA256Sums(body, "app.zip"); ok {
			t.Fatal("accepted ambiguous or unreadable checksum manifest")
		}
	}
}

func TestDownloadFailureKeepsPreviousArchive(t *testing.T) {
	const data = "test archive"
	name := ExpectedAssetName("v2.0.0", "linux", "amd64")
	for _, tc := range []struct {
		name             string
		size             int64
		oversizeManifest bool
	}{
		{"short", int64(len(data) + 1), false},
		{"long", int64(len(data) - 1), false},
		{"oversize", maxArchiveSize + 1, false},
		{"truncated manifest", int64(len(data)), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/sums" {
					fmt.Fprintf(w, "%x  %s\n", sha256.Sum256([]byte(data)), name)
					if tc.oversizeManifest {
						fmt.Fprint(w, strings.Repeat("\n", 1<<20))
					}
					return
				}
				w.(http.Flusher).Flush() // chunked response with no Content-Length
				fmt.Fprint(w, data)
			}))
			defer s.Close()
			dir := t.TempDir()
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			rel := &Release{AssetName: name, Version: "v2.0.0", AssetSize: tc.size, AssetURL: s.URL + "/zip", ChecksumURL: s.URL + "/sums"}
			c := &Client{GOOS: "linux", GOARCH: "amd64"}
			if _, err := c.DownloadAndVerify(context.Background(), rel, dir, nil); err == nil {
				t.Fatal("accepted inconsistent download")
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Fatalf("unexpected temporary files: %v %v", entries, err)
			}
			if b, err := os.ReadFile(path); err != nil || string(b) != "original" {
				t.Fatal("previous archive lost")
			}
		})
	}
}

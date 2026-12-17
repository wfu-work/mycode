package remote

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/core"
)

func TestMessageFilesExtractionDownloadRangeAndSecurity(t *testing.T) {
	root := t.TempDir()
	distDir := filepath.Join(root, "dist")
	if err := os.MkdirAll(distDir, 0o755); err != nil {
		t.Fatal(err)
	}
	apkPath := filepath.Join(distDir, "MyCode-android-v0.1.0-android.apk")
	apkBytes := bytes.Repeat([]byte("PK\x03\x04mycode-apk-payload"), 256)
	if err := os.WriteFile(apkPath, apkBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	pdfPath := filepath.Join(distDir, "architecture-report.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.7\nmycode-report\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	videoPath := filepath.Join(distDir, "demo-walkthrough.mp4")
	if err := os.WriteFile(videoPath, []byte("ftypmp42mock-video-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	swiftPath := filepath.Join(root, "HostSettingsSubPages.swift")
	if err := os.WriteFile(swiftPath, []byte("struct HostSettingsSubPages {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	kotlinPath := filepath.Join(root, "HostSettingsScreen.kt")
	if err := os.WriteFile(kotlinPath, []byte("class HostSettingsScreen\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sumsPath := filepath.Join(distDir, "SHA256SUMS.txt")
	if err := os.WriteFile(sumsPath, []byte("deadbeef  MyCode-android-v0.1.0-android.apk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	secretPath := filepath.Join(root, "signing.env")
	if err := os.WriteFile(secretPath, []byte("ANDROID_KEYSTORE_PASSWORD=secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "outside.apk")
	if err := os.WriteFile(outsideFile, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlinkPath := filepath.Join(distDir, "escape.apk")
	_ = os.Symlink(outsideFile, symlinkPath)

	auth, err := NewAuthStore(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Test Phone")
	if err != nil {
		t.Fatal(err)
	}

	msgText := "Artifacts:\n" +
		"- [MyCode-android-v0.1.0-android.apk](file://" + filepath.ToSlash(apkPath) + ")\n" +
		"- [architecture-report.pdf](file://" + filepath.ToSlash(pdfPath) + ")\n" +
		"- [demo-walkthrough.mp4](file://" + filepath.ToSlash(videoPath) + ")\n" +
		"- [HostSettingsSubPages.swift](file://" + filepath.ToSlash(swiftPath) + "#L10)\n" +
		"- [HostSettingsScreen.kt](file://" + filepath.ToSlash(kotlinPath) + "#L20)\n" +
		"- [SHA256SUMS.txt](file://" + filepath.ToSlash(sumsPath) + "#L1)\n" +
		"- [signing.env](file://" + filepath.ToSlash(secretPath) + ")\n" +
		"- [outside.apk](file://" + filepath.ToSlash(outsideFile) + ")\n" +
		"- [escape.apk](file://" + filepath.ToSlash(symlinkPath) + ")\n"

	srv := NewServer(imageThreadBackend{thread: core.Thread{
		ID:           "th-apk",
		WorktreePath: root,
		Messages: []core.Message{
			{ID: "m-apk-1", Role: "assistant", Text: msgText},
		},
	}}, auth)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// 1. Thread detail extracts ONLY valuable in-root downloadable artifacts
	// (skips .swift/.kt/.txt source/text files, signing.env, outside.apk, and symlink escape).
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/threads/th-apk", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET thread status=%d", resp.StatusCode)
	}
	var gotThread core.Thread
	if err := json.NewDecoder(resp.Body).Decode(&gotThread); err != nil {
		t.Fatal(err)
	}
	if len(gotThread.Messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(gotThread.Messages))
	}
	files := gotThread.Messages[0].Files
	if len(files) != 3 {
		t.Fatalf("expected exactly 3 valuable downloadable artifacts (apk, pdf, mp4), got %d: %+v", len(files), files)
	}
	apkMeta := files[0]
	pdfMeta := files[1]
	videoMeta := files[2]
	if apkMeta.Name != "MyCode-android-v0.1.0-android.apk" || apkMeta.Size != int64(len(apkBytes)) || !apkMeta.Featured || apkMeta.Ext != "apk" {
		t.Fatalf("unexpected apk metadata: %+v", apkMeta)
	}
	if pdfMeta.Name != "architecture-report.pdf" || !pdfMeta.Featured || pdfMeta.Ext != "pdf" || pdfMeta.MimeType != "application/pdf" {
		t.Fatalf("unexpected pdf metadata: %+v", pdfMeta)
	}
	if videoMeta.Name != "demo-walkthrough.mp4" || !videoMeta.Featured || videoMeta.Ext != "mp4" || videoMeta.MimeType != "video/mp4" {
		t.Fatalf("unexpected video metadata: %+v", videoMeta)
	}

	// 2. Full download via message artifact endpoint returns exact bytes + APK MIME + attachment header.
	dlReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/threads/th-apk/messages/m-apk-1/files/"+apkMeta.ID, nil)
	dlReq.Header.Set("Authorization", "Bearer "+token)
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil {
		t.Fatal(err)
	}
	gotBytes, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK {
		t.Fatalf("download status=%d", dlResp.StatusCode)
	}
	if !bytes.Equal(gotBytes, apkBytes) {
		t.Fatalf("downloaded bytes mismatch: got %d want %d", len(gotBytes), len(apkBytes))
	}
	if ct := dlResp.Header.Get("Content-Type"); ct != "application/vnd.android.package-archive" {
		t.Fatalf("unexpected content-type: %q", ct)
	}
	if cd := dlResp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Fatalf("expected attachment disposition, got %q", cd)
	}

	// 3. HTTP Range resume works cleanly (206 Partial Content).
	rangeReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/threads/th-apk/messages/m-apk-1/files/"+apkMeta.ID, nil)
	rangeReq.Header.Set("Authorization", "Bearer "+token)
	rangeReq.Header.Set("Range", "bytes=10-29")
	rangeResp, err := http.DefaultClient.Do(rangeReq)
	if err != nil {
		t.Fatal(err)
	}
	partBytes, _ := io.ReadAll(rangeResp.Body)
	rangeResp.Body.Close()
	if rangeResp.StatusCode != http.StatusPartialContent || !bytes.Equal(partBytes, apkBytes[10:30]) {
		t.Fatalf("range response status=%d len=%d", rangeResp.StatusCode, len(partBytes))
	}

	// 4. Workspace file download endpoint serves valid workspace files, blocks sensitive files (403), and blocks out-of-root files (404).
	wsURL := ts.URL + "/api/v1/fs/file?thread_id=th-apk&path=" + url.QueryEscape(apkPath)
	wsReq, _ := http.NewRequest(http.MethodGet, wsURL, nil)
	wsReq.Header.Set("Authorization", "Bearer "+token)
	wsResp, err := http.DefaultClient.Do(wsReq)
	if err != nil {
		t.Fatal(err)
	}
	wsBody, _ := io.ReadAll(wsResp.Body)
	wsResp.Body.Close()
	if wsResp.StatusCode != http.StatusOK || !bytes.Equal(wsBody, apkBytes) {
		t.Fatalf("workspace download failed: status=%d len=%d", wsResp.StatusCode, len(wsBody))
	}

	secretURL := ts.URL + "/api/v1/fs/file?thread_id=th-apk&path=" + url.QueryEscape(secretPath)
	secReq, _ := http.NewRequest(http.MethodGet, secretURL, nil)
	secReq.Header.Set("Authorization", "Bearer "+token)
	secResp, err := http.DefaultClient.Do(secReq)
	if err != nil {
		t.Fatal(err)
	}
	secResp.Body.Close()
	if secResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for signing.env, got %d", secResp.StatusCode)
	}

	outURL := ts.URL + "/api/v1/fs/file?thread_id=th-apk&path=" + url.QueryEscape(outsideFile)
	outReq, _ := http.NewRequest(http.MethodGet, outURL, nil)
	outReq.Header.Set("Authorization", "Bearer "+token)
	outResp, err := http.DefaultClient.Do(outReq)
	if err != nil {
		t.Fatal(err)
	}
	outResp.Body.Close()
	if outResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for outside file, got %d", outResp.StatusCode)
	}
}

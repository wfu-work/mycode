package remote

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"mycode/internal/core"
)

func TestLocalArtifactLinkDestinations(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"<dist/测试 (1).apk>", "dist/测试 (1).apk"},
		{"dist/测试%20(1).apk?build=1#download", "dist/测试 (1).apk"},
		{"dist/a%2520b.apk", "dist/a%20b.apk"},
		{"FILE://localhost/dist/a%20b.apk", "/dist/a b.apk"},
		{"file://other-host/dist/a.apk", ""},
		{"file://user@localhost/dist/a.apk", ""},
		{"https://example.test/dist/a.apk", ""},
		{"//localhost/dist/a.apk", ""},
		{"%2F%2Fhost/dist/a.apk", ""},
		{`\\host\dist\a.apk`, ""},
		{"data:text/plain,a.apk", ""},
		{"#dist/a.apk", ""},
		{"dist/%zz.apk", ""},
	} {
		if got, ok := parseLocalArtifactPath(tc.raw); got != filepath.FromSlash(tc.want) || ok != (tc.want != "") {
			t.Errorf("parseLocalArtifactPath(%q) = %q, %v, want %q", tc.raw, got, ok, tc.want)
		}
	}
	if runtime.GOOS == "windows" {
		for _, raw := range []string{`C:\dist\a.apk`, "C:/dist/a.apk", "file:///C:/dist/a.apk"} {
			if got, ok := parseLocalArtifactPath(raw); !ok || got != `C:\dist\a.apk` {
				t.Errorf("parseLocalArtifactPath(%q) = %q, %v", raw, got, ok)
			}
		}
	}
}

func TestMessageFileDownloadsForLocalMarkdownLinks(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	dist := filepath.Join(root, "dist")
	if err := os.MkdirAll(filepath.Join(dist, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	const payload = "PK\x03\x04mycode-apk"
	const apkMIME = "application/vnd.android.package-archive"
	apk := filepath.Join(dist, "MyCode.apk")
	for _, path := range []string{
		apk,
		filepath.Join(dist, "notes.txt"),
		filepath.Join(dist, ".git", "private.apk"),
		filepath.Join(parent, "outside.apk"),
	} {
		if err := os.WriteFile(path, []byte(payload), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Keep each format in its own reply so another link cannot trigger extraction.
	absolute := "**[点击打开 MyCode Release APK（46.9 MB）](<" + filepath.ToSlash(apk) + ">)**"
	// Drive-letter file URLs also need a leading slash (file:///C:/...).
	apkURL := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(apk), "/")}).String()
	dot := "[APK](./dist/MyCode.apk)"
	relative := "[APK](dist/MyCode.apk)"
	thread := core.Thread{
		ID:           "th-apk",
		Provider:     "codex",
		WorktreePath: root,
		Messages: []core.Message{
			{ID: "codex", Role: "assistant", Text: absolute},
			{ID: "absolute", Role: "assistant", Text: "[APK](" + strings.TrimPrefix(apkURL, "file://") + ")"},
			{ID: "dot", Role: "assistant", Text: dot},
			{ID: "relative", Role: "assistant", Text: relative},
			{ID: "file", Role: "assistant", Text: apkURL},
			{ID: "aliases", Role: "assistant", Text: absolute + "\n" + dot + "\n" + relative + "\n" + apkURL},
			{ID: "excluded", Role: "assistant", Text: "[remote](https://example.test/dist/MyCode.apk) [notes](dist/notes.txt) " +
				"[outside](%2E%2E/outside.apk) [private](dist/.git/private.apk) [missing](dist/missing.apk)"},
		},
	}
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	token := auth.MintEphemeralToken("artifact-test")
	// A relative link must stay in the current worktree even when its parent is registered.
	srv := NewServer(&cliStubBackend{
		threads:  map[string]core.Thread{thread.ID: thread},
		snapshot: core.Snapshot{Repos: []core.Repo{{Path: parent}}},
	}, auth)
	get := func(path string, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != wantStatus {
			t.Fatalf("GET %s: got %d, want %d", path, rec.Code, wantStatus)
		}
		return rec
	}

	path := "/api/v1/threads/" + thread.ID
	var got core.Thread
	if err := json.NewDecoder(get(path, http.StatusOK).Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != len(thread.Messages) {
		t.Fatalf("got %d messages, want %d", len(got.Messages), len(thread.Messages))
	}
	var apkID string
	for _, msg := range got.Messages {
		if msg.ID == "excluded" {
			if len(msg.Files) != 0 {
				t.Errorf("unexpected artifacts: %+v", msg.Files)
			}
			continue
		}
		if len(msg.Files) != 1 {
			t.Errorf("%s: want exactly one APK, got %+v", msg.ID, msg.Files)
			continue
		}
		file := msg.Files[0]
		if file.ID == "" || file.Name != "MyCode.apk" || file.Ext != "apk" || file.MimeType != apkMIME ||
			file.Size != int64(len(payload)) || !file.Featured || file.ModTimeMs <= 0 ||
			file.Markdown == "" || !strings.Contains(msg.Text, file.Markdown) {
			t.Errorf("%s: unexpected APK metadata: %+v", msg.ID, file)
		}
		if apkID == "" {
			apkID = file.ID
		} else if apkID != file.ID {
			t.Errorf("%s: inconsistent APK ID %q, want %q", msg.ID, file.ID, apkID)
		}
		rec := get(path+"/messages/"+msg.ID+"/files/"+file.ID, http.StatusOK)
		if rec.Body.String() != payload || rec.Header().Get("Content-Type") != apkMIME {
			t.Errorf("%s: incorrect APK bytes or MIME type", msg.ID)
		}
	}
	if apkID != "" {
		get(path+"/messages/excluded/files/"+apkID, http.StatusNotFound)
	}
}

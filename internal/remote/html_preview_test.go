package remote

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/core"
	"mycode/internal/htmlpreview"
)

func TestHTMLPreviewEndpoints(t *testing.T) {
	root := t.TempDir()
	for file, data := range map[string]string{"site.htm": `<script src="app.js"></script>`, "app.js": "document.body.textContent=1", "secret.txt": "hidden"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	th := core.Thread{ID: "th", WorktreePath: root, Messages: []core.Message{{ID: "msg", Role: "assistant", Text: "[Site](site.htm) [Code](site.htm:12) [Other](https://example.org/abc.html)"}}}
	files := messageFiles(th, th.Messages[0], nil)
	if len(files) != 1 || files[0].Name != "site.htm" {
		t.Fatalf("unexpected files: %+v", files)
	}
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	token := auth.MintEphemeralToken("preview")
	server := NewServer(&cliStubBackend{threads: map[string]core.Thread{"th": th}}, auth)
	get := func(path string, authorized bool, want int) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/v1/"+path, nil)
		if authorized {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d (%s)", path, w.Code, w.Body.String())
		}
		return w
	}
	link := "threads/th/messages/msg/files/" + files[0].ID
	for _, path := range []string{link + "?preview=html", "fs/file?thread_id=th&path=site.htm&preview=html"} {
		get(path, false, 401)
		w := get(path, true, 200)
		var doc htmlpreview.Document
		if json.Unmarshal(w.Body.Bytes(), &doc) != nil || !strings.Contains(doc.Document, "data:text/javascript") || !strings.Contains(doc.Source, "app.js") || strings.Contains(doc.Document, token) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("invalid preview")
		}
	}
	get("fs/file?thread_id=th&path=secret.txt&preview=html", true, 404)
	get("threads/th/messages/unknown/files/"+files[0].ID+"?preview=html", true, 404)
	if !strings.HasPrefix(get(link, true, 200).Header().Get("Content-Disposition"), "attachment") {
		t.Fatal("download replaced")
	}
}

package remote

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/visualization"
)

func TestMessageVisualization(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "chart.html"), []byte("<b>chart body</b>"), 0600); err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthStore(filepath.Join(dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "Phone")
	if err != nil {
		t.Fatal(err)
	}
	line := "\ue200visualize\ue202{\"path\":\"chart.html\"}\ue201"
	server := NewServer(imageThreadBackend{thread: core.Thread{ID: "th", WorktreePath: dir, Messages: []core.Message{
		{ID: "a", Role: "assistant", Text: "intro\n" + line + "\nend"},
		{ID: "b", Role: "assistant", Text: "```text\n" + line + "\n```"},
		{ID: "c", Role: "user", Text: line},
	}}}, auth)
	id := visualization.Reference{Path: "chart.html"}.ID()
	for _, tc := range []struct {
		msg, id, token string
		status         int
	}{
		{"a", id, token, 200}, {"a", id, "", 401}, {"b", id, token, 404}, {"c", id, token, 404}, {"a", "other", token, 404}, {"other", id, token, 404},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/threads/th/messages/"+tc.msg+"/visualizations/"+tc.id+"?theme=dark", nil)
		req.Header.Set("Authorization", "Bearer "+tc.token)
		response := httptest.NewRecorder()
		server.ServeHTTP(response, req)
		if response.Code != tc.status {
			t.Errorf("message %s: got %d, want %d", tc.msg, response.Code, tc.status)
		}
		if tc.status == 200 {
			body := response.Body.String()
			if response.Header().Get("Content-Type") != "text/plain; charset=utf-8" || !strings.Contains(body, "chart body") || !strings.Contains(body, "class=&#34;dark&#34;") || strings.Contains(body, dir) || strings.Contains(body, token) {
				t.Fatal("unexpected preview response")
			}
		}
	}
}

func TestArchivedResourceThroughAuthenticatedRoutes(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "chart.html")
	path := filepath.Join(t.TempDir(), "prefs.json")
	if err := os.WriteFile(file, []byte("frozen chart"), 0600); err != nil {
		t.Fatal(err)
	}
	m := config.SavedMessage{ID: "chart", Text: `visualize {"path":"chart.html","title":"Demo"}`, FinishedAt: time.Now()}
	th := config.SavedThread{ID: "thread", Workspace: "quick", WorktreePath: root, Messages: []config.SavedMessage{m}}
	for n := 0; n < 20; n++ {
		th.Messages = append(th.Messages, config.SavedMessage{ID: fmt.Sprint("row-", n), Text: "ordinary"})
	}
	p := config.DefaultPreferences()
	p.Threads = []config.SavedThread{th}
	writer := core.NewWorkspaceWriter(path, 0)
	if err := writer.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	eng, err := core.NewEngine(core.Options{PrefsPath: path, DisableHookServer: true, DisablePersist: true, DisableRegistryWatch: true, Runner: &submissionFailRunner{}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	token := auth.MintEphemeralToken("mobile")
	server := NewServer(eng, auth)
	get := func(url string, code int) string {
		req := httptest.NewRequest("GET", "/api/v1/threads/thread"+url, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != code || strings.Contains(rec.Body.String(), path) {
			t.Fatalf("%s: %d %s", url, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	var detail core.Thread
	if err := json.Unmarshal([]byte(get("?tail=1&before=row-0", 200)), &detail); err != nil || len(detail.Messages) != 1 || len(detail.Messages[0].Assets) != 1 {
		t.Fatalf("metadata missing: %v %+v", err, detail)
	}
	asset := detail.Messages[0].Assets[0]
	if asset.Title != "Demo" || asset.Version == "" || asset.Bytes != len("frozen chart") || asset.Markup != m.Text {
		t.Fatalf("bad metadata %+v", asset)
	}
	if !strings.Contains(get("/messages/chart/visualizations/"+asset.ID, 200), "frozen chart") {
		t.Fatal("missing archived report")
	}
	get("/messages/row-0/visualizations/"+asset.ID, 404)
	get("/messages/chart/visualizations/"+asset.Version, 404)
}

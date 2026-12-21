package remote

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

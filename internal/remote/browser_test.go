package remote

import (
	"bytes"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/core"
)

func TestBrowserFrameRequiresMatchingMessage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MYCODE_HOME", dir)
	id := "br-" + strings.Repeat("a", 64)
	path := agent.BrowserFramePath(id)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 10, 8)), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	auth, err := NewAuthStore(filepath.Join(dir, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), "test")
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(imageThreadBackend{thread: core.Thread{ID: "th", Messages: []core.Message{
		{ID: "allowed", Role: "assistant", Tools: []core.ToolCall{{Browser: &agent.BrowserActivity{Frame: id}}}},
		{ID: "other", Role: "assistant"},
		{ID: "paused", Role: "assistant", Tools: []core.ToolCall{{Browser: &agent.BrowserActivity{Frame: id, Paused: true}}}},
	}}}, auth)
	for _, x := range []struct {
		msg, auth string
		want      int
	}{{"allowed", "", 401}, {"other", token, 404}, {"paused", token, 404}, {"allowed", token, 200}} {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/threads/th/messages/"+x.msg+"/images/"+id, nil)
		r.Header.Set("Authorization", "Bearer "+x.auth)
		res := httptest.NewRecorder()
		server.ServeHTTP(res, r)
		if res.Code != x.want || (x.want == 200 && (res.Header().Get("Cache-Control") != "no-store" || !bytes.Equal(res.Body.Bytes(), buf.Bytes()))) {
			t.Fatalf("%s: %d", x.msg, res.Code)
		}
	}
}

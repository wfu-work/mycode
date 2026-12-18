package remote

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/storage"
)

func TestDesktopPendingRunRejectsStandaloneMutations(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "preferences.json")
	wt := filepath.Join(root, "shared")
	prefs := config.DefaultPreferences()
	prefs.Threads = []config.SavedThread{
		{ID: "owned", Workspace: "worktree", Provider: "codex", WorktreePath: wt, Messages: []config.SavedMessage{
			{ID: "one", IsUser: true, Text: "pending"},
			{ID: "two", BackgroundRun: &config.SavedAgentRun{ID: "desktop"}},
			{ID: "three", IsUser: true, Text: "later"},
			{ID: "four", Text: "complete", Queue: []config.SavedQueuedPrompt{{ID: "draft", Text: "next"}}},
		}},
		{ID: "sibling", Workspace: "worktree", WorktreePath: wt},
		{ID: "other", Workspace: "quick", Provider: "codex"},
	}
	if err := storage.SaveSettings(path, prefs); err != nil {
		t.Fatal(err)
	}
	requests := make(chan agent.RunRequest, 10)
	e, err := core.NewEngine(core.Options{PrefsPath: path, Runner: stubRunner{requests: requests}, DisableHookServer: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	auth, err := NewAuthStore(filepath.Join(root, "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	token := auth.MintEphemeralToken("test")
	h := NewServer(e, auth)
	for _, tc := range []struct{ method, route, body string }{
		{"POST", "owned/messages", `{"text":"new"}`},
		{"POST", "owned/messages/attachments", `{"attachments":[{"name":"file.txt","data":"aGk="}]}`},
		{"POST", "owned/queue/draft/send", ""},
		{"POST", "owned/questions/four-text", "{}"},
		{"POST", "sibling/git/commit", `{"message":"conflict"}`},
		{"POST", "owned/cancel", ""},
		{"POST", "owned/git/commit", `{"message":"new"}`},
		{"POST", "owned/git/pr", `{"title":"review"}`},
		{"PATCH", "owned", `{"model_id":"new-model"}`},
		{"DELETE", "owned", ""},
		{"DELETE", "sibling?remove_worktree=1", ""},
	} {
		req := httptest.NewRequest(tc.method, "/api/v1/threads/"+tc.route, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var payload struct {
			Code  string `json:"code"`
			Error string `json:"error"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &payload)
		if w.Code != http.StatusConflict || payload.Code != "desktop_run_pending" || !strings.Contains(payload.Error, core.ErrDesktopRunPending.Error()) {
			t.Errorf("%s %s: %d code=%q %s", tc.method, tc.route, w.Code, payload.Code, w.Body.String())
		}
	}
	for _, tc := range []struct{ route, body string }{
		{"missing/git/commit", `{"message":"new"}`},
		{"missing/git/pr", `{"title":"review"}`},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/threads/"+tc.route, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var payload struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &payload)
		if w.Code != http.StatusNotFound || payload.Code != "thread_not_found" {
			t.Errorf("POST %s: %d code=%q %s", tc.route, w.Code, payload.Code, w.Body.String())
		}
	}
	th, err := e.ThreadByID("owned")
	if err != nil || len(th.Messages) != 4 || th.Messages[1].BackgroundRun == nil || len(th.QueuedMessages) != 1 || len(requests) != 0 {
		t.Fatalf("pending transcript changed or dispatched: %+v %v", th, err)
	}
	title := "safe rename"
	if _, err := e.UpdateThread(t.Context(), "owned", core.UpdateThreadInput{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SendMessage(t.Context(), "other", core.SendMessageInput{Text: "independent"}); err != nil {
		t.Fatal(err)
	}
}

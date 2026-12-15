package mycodeui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"mycode/internal/contract/task"
	"mycode/internal/core"
	"mycode/internal/remote"
)

func TestExecutionDesktopSnapshot(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.Threads = []*Thread{{ID: "t", Provider: ProviderCodex, Status: StatusRunning, Messages: []*Message{{ID: "prompt", IsUser: true, Text: "secret"}, {ID: "assistant", ThinkingLive: true, execution: core.NewExecution("prompt", "codex", "model", "", "")}}, Queue: []QueuedMessage{{ID: "next", Text: "secret"}}}}
	auth, err := remote.NewAuthStore(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	h := a.RemoteHandler(auth)
	req := httptest.NewRequest("GET", "/api/v1/threads/t/task", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous request: %d", w.Code)
	}
	req.Header.Set("Authorization", "Bearer "+auth.MintEphemeralToken("test"))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var v task.Task
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &v) != nil || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("task: %d, %s", w.Code, w.Body.String())
	}
	if v.Status != task.Running || len(v.Runs) != 2 || v.Runs[1].DependsOn != "prompt" || !reflect.DeepEqual(a.buildSessionSnapshot("t").Task, &v) {
		t.Fatalf("inconsistent task: %+v", v)
	}
}

func TestExecutionDesktopRecovery(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	th := &Thread{ID: "t", Provider: ProviderCodex, Workspace: WorkspaceQuick, Messages: []*Message{{ID: "p", IsUser: true}, {ID: "a", execution: core.NewExecution("p", "codex", "model", "", "")}}, Queue: []QueuedMessage{
		{ID: "qm-443", Text: "pending", PermissionMode: "auto_edit"},
		{ID: "qm-444", Text: "files", Attachments: []Attachment{{Path: "secret-attachment"}}},
	}}
	ct := a.projectUIThreadToCore(th, threadProjectOptions{includeMessages: true, forPersist: true})
	st := core.ExportSavedThread(&ct, nil)
	st.Messages = core.ExportSavedMessages(&ct)
	if b, err := json.Marshal(st.Messages); err != nil || strings.Contains(string(b), "secret-attachment") || strings.Contains(string(b), "auto_edit") {
		t.Fatalf("unsafe checkpoint %s %v", b, err)
	}
	restored := core.HydrateSavedThread(st, "", "", nil)
	var repaired bool
	got := a.hydrateUIThreadFromCore(restored, st, "", map[string]bool{}, &repaired)
	if got == nil || len(got.Queue) != 2 || !got.Queue[0].paused || got.Queue[0].PermissionMode != "" || got.Queue[1].ID != "qm-444" || queueSendError(got, got.Queue[1]) != core.ErrQueueContextLost {
		t.Fatalf("recovered: %+v", got)
	}
}

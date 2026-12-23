package mycodeui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"time"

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
	got := a.hydrateUIThreadFromCore(restored, st, map[string]bool{}, &repaired)
	if got == nil || len(got.Queue) != 2 || !got.Queue[0].paused || got.Queue[0].PermissionMode != "" || got.Queue[1].ID != "qm-444" || queueSendError(got, got.Queue[1]) != core.ErrQueueContextLost {
		t.Fatalf("recovered: %+v", got)
	}
}

func TestResumeQueueWhileRunningAndIdle(t *testing.T) {
	t.Run("while-running-unpauses-and-enables-auto-advance", func(t *testing.T) {
		a, tester := newHeadlessApp(false, "zh-Hans")
		defer a.Close()
		a.ShowDiff = false
		th := a.activeThread()
		th.IsDemo = true
		th.Status = StatusRunning
		th.Messages = []*Message{
			{ID: "u-0", IsUser: true, Text: "延迟测试点界面"},
			{ID: "a-0", ThinkingLive: true},
		}
		th.Queue = []QueuedMessage{
			{ID: "qm-1", Text: "通知界面好好规划与美化", paused: true},
			{ID: "qm-2", Text: "邮件界面好好规划与美化", paused: true},
			{ID: "qm-3", Text: "带丢失附件的草稿", paused: true, needsContext: true},
			{ID: "qm-4", Text: "系统与状态界面好好规划与美化", paused: false},
		}
		a.Sync()
		tester.Advance(200 * time.Millisecond)

		if !tester.HasExactText("继续队列") {
			t.Fatalf("expected header button '继续队列' when paused items exist: %v", tester.Texts())
		}
		if !th.taskState().Paused || th.taskState().Advance() {
			t.Fatalf("expected queue head to block auto-advance while paused: %+v", th.taskState())
		}

		// Click per-row resume button (hits first paused row qm-1) while running:
		// unpauses only qm-1 without interrupting the active run, while qm-2 stays paused.
		if err := tester.Click("恢复排队"); err != nil {
			t.Fatalf("click 恢复排队: %v", err)
		}
		tester.Advance(200 * time.Millisecond)
		if th.Queue[0].paused || !th.Queue[1].paused || !th.Queue[2].paused {
			t.Fatalf("unexpected pause flags after single resume click: %+v", th.Queue)
		}
		// Still shows "继续队列" because qm-2 is still paused.
		if !tester.HasExactText("继续队列") {
			t.Fatalf("expected '继续队列' to remain visible while qm-2 is paused: %v", tester.Texts())
		}

		// Click "继续队列" in UI: unpauses all remaining non-needsContext items while preserving needsContext.
		if err := tester.Click("继续队列"); err != nil {
			r1, ok1 := tester.Find("继续队列")
			r2, ok2 := tester.Find("清空")
			r3, ok3 := tester.Find("待发送队列 (4)")
			t.Fatalf("click 继续队列: %v (resume=%+v/%v clear=%+v/%v hdr=%+v/%v)", err, r1, ok1, r2, ok2, r3, ok3)
		}
		tester.Advance(200 * time.Millisecond)
		if th.Queue[0].paused || th.Queue[1].paused || th.Queue[3].paused {
			t.Fatalf("expected resumable items to be unpaused: %+v", th.Queue)
		}
		if !th.Queue[2].paused || !th.Queue[2].needsContext {
			t.Fatalf("expected needsContext item to stay paused for review: %+v", th.Queue[2])
		}
		if !th.taskState().Advance() {
			t.Fatalf("expected resumed queue head to allow auto-advance on turn completion: %+v", th.taskState())
		}
		if tester.HasExactText("继续队列") {
			t.Fatalf("expected '继续队列' button to hide once no resumable paused items remain: %v", tester.Texts())
		}
	})

	t.Run("when-idle-dispatches-head-immediately", func(t *testing.T) {
		a, _ := newHeadlessApp(false, "zh-Hans")
		defer a.Close()
		th := a.activeThread()
		th.IsDemo = true
		th.Status = StatusReady
		th.Messages = []*Message{{ID: "u-0", IsUser: true, Text: "初始对话"}, {ID: "a-0", Text: "已完成"}}
		th.Queue = []QueuedMessage{
			{ID: "qm-10", Text: "通知界面好好规划与美化", paused: true},
			{ID: "qm-11", Text: "邮件界面好好规划与美化", paused: true},
		}

		resumed := a.resumeQueue(nil, nil, th)
		if resumed != 2 {
			t.Fatalf("expected resumed=2, got %d", resumed)
		}
		if got := th.Messages[len(th.Messages)-1]; !got.IsUser && len(th.Messages) >= 2 && th.Messages[len(th.Messages)-2].Text != "通知界面好好规划与美化" {
			t.Fatalf("expected idle resumeQueue to immediately dispatch head into messages, got %+v", th.Messages)
		} else if got.IsUser && got.Text != "通知界面好好规划与美化" {
			t.Fatalf("expected idle resumeQueue to immediately dispatch head, got %q", got.Text)
		}
		if len(th.Queue) != 1 || th.Queue[0].ID != "qm-11" || th.Queue[0].paused {
			t.Fatalf("expected remaining item qm-11 to be unpaused for auto-advance, got %+v", th.Queue)
		}
	})
}

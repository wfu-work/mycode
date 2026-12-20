package mycodeui

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"

	"mycode/internal/agent"
	"mycode/internal/core"
	"mycode/internal/core/workflow"
	"mycode/internal/remote"
)

func TestNextPromptBothHosts(t *testing.T) {
	for _, host := range []string{"desktop", "headless"} {
		t.Run(host, func(t *testing.T) {
			r := make(scriptedTaskRunner, 2)
			w := taskTestWorkspace(t, host, r)
			auth, err := remote.NewAuthStore("")
			if err != nil {
				t.Fatal(err)
			}
			token := auth.MintEphemeralToken("test")
			srv := remote.NewServer(w, auth)
			th, err := w.CreateThread(t.Context(), core.CreateThreadInput{Provider: taskTestProvider, WorkspaceMode: "quick"})
			if err != nil {
				t.Fatal(err)
			}
			_, _, events, unsub := w.Bus().Subscribe(0)
			defer unsub()
			get := func(query string) *core.NextPrompt {
				t.Helper()
				req := httptest.NewRequest("GET", "/api/v1/threads/"+th.ID+"?tail=20&include_diff_lines=0"+query, nil)
				req.Header.Set("Authorization", "Bearer "+token)
				rec := httptest.NewRecorder()
				srv.ServeHTTP(rec, req)
				var detail struct {
					Messages []core.Message   `json:"messages"`
					Prompt   *core.NextPrompt `json:"next_prompt"`
				}
				if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &detail) != nil || len(detail.Messages) == 0 {
					t.Fatalf("bad response %d %s", rec.Code, rec.Body)
				}
				if p := detail.Prompt; p != nil && p.MessageID != detail.Messages[len(detail.Messages)-1].ID {
					t.Fatal("stale prompt")
				}
				return detail.Prompt
			}
			const optIn = "&include_next_prompt=1"
			for i, prompt := range []string{"检查数据库迁移", "查看建议", "检查失败"} {
				msg, err := w.SendMessage(t.Context(), th.ID, core.SendMessageInput{Text: prompt})
				if err != nil {
					t.Fatal(err)
				}
				turn := r.next(t, prompt)
				turn.emit(agent.Event{Kind: agent.EventText, Text: "PostgreSQL 迁移 0011 尚未验证。"})
				want := []string{"帮我列出「PostgreSQL 迁移 0011」的验证步骤和注意事项。"}
				if i > 0 {
					turn.emit(agent.Event{Kind: agent.EventSuggestions, Suggestions: []string{"/deploy", "检查用例", "检查用例", "补充测试"}})
					want = []string{"检查用例", "补充测试"}
				}
				if get(optIn) != nil {
					t.Fatal("preview during streaming")
				}
				var outcome agent.TurnOutcome
				if i == 2 {
					outcome = agent.TurnFailed
				}
				turn.emit(agent.Event{Kind: agent.EventDone, Outcome: outcome})
				turn.close()
				awaitTaskCompletion(t, events, th.ID, msg.ID, outcome)
				p := get(optIn)
				if i == 2 {
					if p != nil {
						t.Fatal("preview after failure")
					}
					continue
				}
				if p == nil || p.RunID != msg.ID || !slices.Equal(p.Items, want) {
					t.Fatalf("on completion got %+v, want %v", p, want)
				}
				if get("") != nil || get(optIn+"&before="+p.MessageID) != nil {
					t.Fatal("preview on non-opted-in or historical page")
				}
			}
		})
	}
}

func TestNextPromptWorkflowTab(t *testing.T) {
	r := make(scriptedTaskRunner, 1)
	w := taskTestWorkspace(t, "desktop", r)
	a := w.(*desktopRemoteAdapter).app
	s := w.(core.WorkflowBackend).Workflows()
	g, err := s.Start(t.Context(), workflow.Spec{Title: "review", Parallelism: 1, Nodes: []workflow.Node{{ID: "a", Provider: taskTestProvider, Prompt: "review migration"}}})
	if err != nil {
		t.Fatal(err)
	}
	turn := receiveWorkflowTask(t, r)
	running := awaitWorkflowState(t, w, g.ID, func(g workflow.Snapshot) bool { return len(g.Nodes) == 1 && g.Nodes[0].ThreadID != "" })
	id := running.Nodes[0].ThreadID
	if err := a.runOnUISync(t.Context(), false, func() { a.selectThread(id) }); err != nil {
		t.Fatal(err)
	}
	turn.emit(agent.Event{Kind: agent.EventText, Text: "Migration remains untested."})
	turn.emit(agent.Event{Kind: agent.EventSuggestions, Suggestions: []string{"List the test steps"}})
	turn.emit(agent.Event{Kind: agent.EventDone})
	turn.close()
	awaitWorkflowState(t, w, g.ID, workflowFinished)
	if err := a.runOnUISync(t.Context(), false, func() {
		if a.threadByID(id).nextPrompt != nil || a.activeTab().promptSignal().Peek() != nil {
			t.Error("workflow offered a prompt")
		}
	}); err != nil {
		t.Fatal(err)
	}
}

package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	mp "github.com/wfu/mycode/sdk/mobilepush"
	"github.com/wfu/mycode/sdk/mobilepush/dispatch/contract"
	"mycode/internal/agent"
	"mycode/internal/contract/task"
	"mycode/internal/core"
	"mycode/internal/core/workflow"
)

// Ordinary desktop turns wait for the provider process to exit, even if it
// already emitted a terminal event. Model both signals.
type detachedRunner struct{ workflowRunner }

func (r detachedRunner) Start(ctx context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	done := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(done) }) }
	context.AfterFunc(ctx, finish)
	r.workflowRunner <- workflowRequest{ctx, req, func(ev agent.Event) {
		emit(ev)
		if ev.Kind == agent.EventDone {
			finish()
		}
	}}
	return agent.NewRunHandle(nil, done), nil
}

// Use real pairing storage and an isolated synthetic center. The gateway
// worker is stopped before either the ordinary run or the workflow finishes.
func TestDetachedDesktopPushAfterDisconnect(t *testing.T) {
	dir := t.TempDir()
	s, _, _ := workflowServer(t, stubRunner{})
	s.auth.path = filepath.Join(dir, "remote-devices.json")
	_, ta := pairedWorkflowDevice(t, s, "phone")
	_, tb := pairedWorkflowDevice(t, s, "other")
	center := contract.New(t)
	if err := s.enableMobilePush(center.Config); err != nil {
		t.Fatal(err)
	}
	id := center.Subscribe(t, s, ta, tb)
	prefs, _ := json.Marshal(map[string]any{"binding_id": id, "preferences": mp.Preferences{Detached: true, Finished: true, Workflows: true, Questions: true}})
	contract.Request(t, s, ta, "bindings/preferences", string(prefs), 200)
	s.push.worker.Close()
	config := func(context.Context) (mp.Config, error) { return center.Config, nil }
	runner := detachedRunner{make(workflowRunner, 3)}
	daemon := newDesktopRuns(filepath.Join(dir, "background", "runs"), runner)
	if err := daemon.startPush(dir, config); err != nil {
		t.Fatal(err)
	}
	defer daemon.close()
	ctx, disconnect := context.WithCancel(t.Context())
	req := DesktopRunRequest{ExecutionID: "execution-1", RunRequest: agent.RunRequest{ThreadID: "synthetic", Provider: agent.ProviderCodex, Prompt: "private prompt"}}
	raw, _ := json.Marshal(req)
	w := httptest.NewRecorder()
	daemon.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "PUT", "/runs/"+NewDesktopRunID(), bytes.NewReader(raw)))
	if w.Code != 202 {
		t.Fatal(w.Code)
	}
	disconnect()
	turn := runner.next(t)
	turn.emit(agent.Event{Kind: agent.EventDone})
	ref := mp.Reference{Kind: mp.Finished, Thread: req.ThreadID, Object: req.ExecutionID}
	if msg := center.Next(t, mp.Finished); msg.Data["notice_id"] != ref.ID(id) || msg.Data["outcome"] != "succeeded" {
		t.Fatal("turn identity")
	}
	engine, err := daemon.workflowEngine()
	if err != nil {
		t.Fatal(err)
	}
	spec := workflow.Spec{Nodes: []workflow.Node{{ID: "node", Provider: "codex", Prompt: "private"}}}
	wf, err := handleDesktopWorkflow(t.Context(), engine, DesktopWorkflowRequest{Action: "start", Spec: &spec, Settings: core.WorkflowDesktopSettings{Modes: map[string]string{"codex": "read-only"}}})
	if err != nil {
		t.Fatal(err)
	}
	runner.next(t).emit(agent.Event{Kind: agent.EventDone})
	msg := center.Next(t, mp.Workflow)
	row, err := engine.Workflows().Get(wf.Run.ID)
	if err != nil || row.Status != task.Succeeded {
		t.Fatal(err)
	}
	ref = mp.Reference{Kind: mp.Workflow, WorkflowID: row.ID, Object: row.FinishedAt.UTC().Format(mp.WorkflowTime)}
	if msg.Data["notice_id"] != ref.ID(id) {
		t.Fatal("workflow identity")
	}
}

type artifactFixture struct {
	*pushFixture
	thread    core.Thread
	questions []core.PendingQuestion
}

func (p *artifactFixture) ThreadPage(context.Context, string, int, string) (core.Thread, error) {
	return p.thread, nil
}
func (p *artifactFixture) Snapshot() core.Snapshot { return core.Snapshot{Questions: p.questions} }

func TestQuestionAndArtifactReferences(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "PRIVATE.apk")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	p := &artifactFixture{pushFixture: &pushFixture{bus: core.NewEventBus(10), runs: []task.Run{{ID: "run", AssistantID: "m", FinishedAt: at, Status: task.Succeeded}}},
		thread:    core.Thread{ID: "t", WorktreePath: dir, Messages: []core.Message{{ID: "m", Role: "assistant", Text: "[download](file://" + path + ")"}}},
		questions: []core.PendingQuestion{{ID: "q", MessageID: "m", ThreadID: "t", CreatedAt: at}}}
	auth, _ := NewAuthStore("")
	src := pushSource{NewServer(p, auth)}
	q := mp.Reference{Kind: mp.Question, Thread: "t", Object: "q"}
	got, err := src.Check(t.Context(), q)
	if err != nil || got.Message != "m" || got.At != at {
		t.Fatal("missing question", err)
	}
	p.questions = nil
	if _, err := src.Check(t.Context(), q); err == nil {
		t.Fatal("answered request remains live")
	}
	ref := mp.Reference{Kind: mp.Finished, Thread: "t", Object: "run"}
	got, err = src.Check(t.Context(), ref)
	raw, _ := json.Marshal(got)
	if err != nil || !got.Artifact || strings.Contains(string(raw), "PRIVATE") {
		t.Fatal("artifact projection", err)
	}
	p.runs[0].AssistantID = "another"
	if got, _ := src.Check(t.Context(), ref); got.Artifact {
		t.Fatal("another run")
	}
	p.runs[0].AssistantID = "m"
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got, _ := src.Check(t.Context(), ref); got.Artifact {
		t.Fatal("deleted artifact")
	}
}

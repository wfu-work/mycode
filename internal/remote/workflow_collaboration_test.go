package remote

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/task"
	"mycode/internal/core"
	"mycode/internal/core/workflow"
)

func pairedWorkflowDevice(t *testing.T, server *Server, name string) (PairedDevice, string) {
	t.Helper()
	auth := server.auth
	dev, token, err := auth.ExchangePairingCode(auth.CreatePairingCode(time.Minute), name)
	if err != nil {
		t.Fatal(err)
	}
	return dev, token
}

func TestWorkflowPairedDevices(t *testing.T) {
	runner := make(workflowRunner, 2)
	server, engine, _ := workflowServer(t, runner)
	_, desktop := pairedWorkflowDevice(t, server, "desktop")
	phone, mobile := pairedWorkflowDevice(t, server, "phone")
	started := workflowCall(server, desktop, "POST", "", workflowInput)
	var initial workflow.Snapshot
	if started.Code != 202 || json.Unmarshal(started.Body.Bytes(), &initial) != nil {
		t.Fatalf("start: %d %s", started.Code, started.Body)
	}
	turn := runner.next(t)
	turn.emit(agent.Event{Kind: agent.EventApproval, ApprovalID: "gate", ApprovalHeadline: "inspect"})
	path := "/" + initial.ID
	checkErrorCode(t, workflowCall(server, mobile, "POST", path+"/pause", workflowInput), 400, "invalid_request")
	checkErrorCode(t, workflowCall(server, mobile, "POST", "/missing/pause", ""), 404, "workflow_not_found")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cursor := engine.Bus().Watch(nil)
	defer cursor.Close()
	for {
		run, err := engine.Workflows().Get(initial.ID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Nodes[0].Status == task.Waiting {
			break
		}
		select {
		case <-cursor.Ready():
			cursor.Read()
		case <-ctx.Done():
			t.Fatal("approval never reached workflow")
		}
	}
	for _, token := range []string{mobile, desktop} {
		res := workflowCall(server, token, "POST", path+"/pause", "{}")
		var run workflow.Snapshot
		if res.Code != 202 || json.Unmarshal(res.Body.Bytes(), &run) != nil || !run.Paused ||
			run.Nodes[0].ThreadID != turn.request.ThreadID || turn.ctx.Err() != nil {
			t.Fatalf("pause: %d %s", res.Code, res.Body)
		}
	}
	resolve := func(token string) int {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/gate", strings.NewReader(`{"decision":"approved"}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		return w.Code
	}
	if resolve(mobile) != 200 || resolve(desktop) != 404 {
		t.Fatal("a pending approval must be resolved exactly once")
	}
	res := workflowCall(server, desktop, "POST", path+"/resume", "")
	if res.Code != 202 || strings.Contains(res.Body.String(), `"paused":true`) {
		t.Fatalf("resume: %d %s", res.Code, res.Body)
	}
	_, _, events, unsub := engine.Bus().Subscribe(0)
	defer unsub()
	turn.emit(agent.Event{Kind: agent.EventDone})
	var end core.Event
	var nodeFinished bool
	for end.Kind != "workflow.finished" || !nodeFinished {
		select {
		case event := <-events:
			switch event.Kind {
			case "thread.finished":
				payload := event.Payload.(map[string]string)
				if payload["source"] != "workflow" || payload["thread_id"] != turn.request.ThreadID || payload["run_id"] == "" {
					t.Fatalf("unmarked node: %+v", payload)
				}
				nodeFinished = true
			case "workflow.finished":
				end = event
			}
		case <-ctx.Done():
			t.Fatal("no completion event")
		}
	}
	checkErrorCode(t, workflowCall(server, mobile, "POST", path+"/pause", ""), 409, "workflow_not_pausable")
	// Reconnect on a different device at the last acknowledged cursor.
	req := httptest.NewRequestWithContext(ctx, "GET", fmt.Sprintf("/api/v1/events?since=%d", end.Seq-1), nil)
	req.Header.Set("Authorization", "Bearer "+mobile)
	rec := &eventRecorder{httptest.NewRecorder(), cancel}
	server.ServeHTTP(rec, req)
	body := rec.Body.String()
	if strings.Count(body, "event: workflow.finished") != 1 || !strings.Contains(body, initial.ID) ||
		!strings.Contains(body, `"status":"succeeded"`) || strings.Contains(body, "private") || strings.Contains(body, "Review") {
		t.Fatalf("unexpected replay: %s", body)
	}
	server.auth.RevokeDevice(phone.ID)
	checkErrorCode(t, workflowCall(server, mobile, "GET", path, ""), 401, "unauthorized")
}

func TestWorkflowPushAndSSEShareTerminalIdentity(t *testing.T) {
	runner := make(workflowRunner, 2)
	server, engine, _ := workflowServer(t, runner)
	phone, mobile := pairedWorkflowDevice(t, server, "phone")
	_, other := pairedWorkflowDevice(t, server, "no push")
	if err := server.auth.UpdatePushTokens(phone.ID, "test-device", ""); err != nil {
		t.Fatal(err)
	}
	supportsPush := func(token string) bool {
		r := httptest.NewRequest("GET", "/api/v1/capabilities", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, r)
		var view struct{ Capabilities map[string]bool }
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &view) != nil {
			t.Fatal("capability request failed")
		}
		return view.Capabilities["workflow_apns"]
	}
	if supportsPush(mobile) {
		t.Fatal("unconfigured host advertised push")
	}
	received := make(chan []byte, 5)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/3/device/test-device" || r.Header.Get("apns-push-type") != "alert" {
			t.Errorf("unexpected delivery: %s", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		received <- body
	}))
	defer mock.Close()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	engine.SetNotifier(&APNSClient{key: key, auth: server.auth, httpCli: mock.Client(), baseURL: mock.URL, bundleID: "test"})
	update := func(body string) {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/v1/devices/push-tokens", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+mobile)
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, r)
		if rec.Code != 200 {
			t.Fatal(rec.Body.String())
		}
	}
	if supportsPush(mobile) {
		t.Fatal("legacy token opted into workflow alerts")
	}
	update(`{"workflow_notifications":true}`)
	update(`{"apns_device_token":"test-device"}`)
	if !supportsPush(mobile) || supportsPush(other) {
		t.Fatal("push availability must be per device")
	}
	_, _, events, unsubscribe := engine.Bus().Subscribe(0)
	defer unsubscribe()
	started := workflowCall(server, other, "POST", "", workflowInput)
	var run workflow.Snapshot
	if started.Code != 202 || json.Unmarshal(started.Body.Bytes(), &run) != nil {
		t.Fatal("start failed")
	}
	for _, status := range []task.Status{task.Failed, task.Succeeded} {
		if status == task.Succeeded {
			if res := workflowCall(server, mobile, "POST", "/"+run.ID+"/resume", ""); res.Code != 202 {
				t.Fatal(res.Body.String())
			}
		}
		turn := runner.next(t)
		if status == task.Failed {
			turn.emit(agent.Event{Kind: agent.EventError, Err: "private diagnostic"})
		}
		turn.emit(agent.Event{Kind: agent.EventDone})
		timer := time.After(5 * time.Second)
		var ev core.Event
		for ev.Kind != "workflow.finished" {
			select {
			case ev = <-events:
			case <-timer:
				t.Fatal("no terminal event")
			}
		}
		select {
		case body := <-received:
			var push struct {
				core.WorkflowFinished
				DeviceID string `json:"device_id"`
				APS      struct {
					Category string
					Alert    struct {
						Title  string `json:"title"`
						LocKey string `json:"loc-key"`
						Body   string `json:"body"`
					} `json:"alert"`
				}
			}
			wantLocKey := map[task.Status]string{
				task.Succeeded: "MYCODE_WORKFLOW_SUCCEEDED",
				task.Cancelled: "MYCODE_WORKFLOW_CANCELLED",
				task.Failed:    "MYCODE_WORKFLOW_FAILED",
			}[status]
			if json.Unmarshal(body, &push) != nil || push.DeviceID != phone.ID || push.APS.Category != "MYCODE_WORKFLOW" ||
				push.APS.Alert.LocKey != wantLocKey || push.APS.Alert.Body == "" ||
				push.WorkflowFinished != ev.Payload || push.Status != status || push.WorkflowID != run.ID || push.FinishedAt.IsZero() ||
				strings.Contains(string(body), "private") || strings.Contains(string(body), "Review") {
				t.Fatalf("invalid push %s for %+v", body, ev)
			}
		case <-timer:
			t.Fatalf("no push for %s", status)
		}
	}
	update(`{"workflow_notifications":false}`)
	device, err := server.auth.Authenticate(mobile)
	if err != nil || supportsPush(mobile) || device.APNSDeviceToken != "test-device" {
		t.Fatal("disabling workflow notifications affected approval push settings")
	}
	update(`{"workflow_notifications":true}`)
	repaired, token := pairedWorkflowDevice(t, server, "reinstalled")
	if err := server.auth.UpdatePushTokens(repaired.ID, "test-device", ""); err != nil {
		t.Fatal(err)
	}
	if supportsPush(mobile) || supportsPush(token) || len(server.auth.workflowPushTargets()) != 0 {
		t.Fatal("old pairing overrode the new device preference")
	}
}

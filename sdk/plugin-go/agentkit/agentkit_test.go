package agentkit

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type stubAgent struct {
	BaseAgent
	approvalCh chan string
	steerCh    chan string
}

func (a *stubAgent) Run(ctx context.Context, req RunRequest, emit func(Event), registerControl func(*RunControl)) error {
	registerControl(&RunControl{
		ResolveApproval: func(id, decision string) bool {
			a.approvalCh <- id + ":" + decision
			return true
		},
		Steer: func(prompt string, _ []string) bool {
			a.steerCh <- prompt
			return true
		},
	})
	emit(Event{Kind: "text", Text: "echo:" + req.Prompt})
	select {
	case dec := <-a.approvalCh:
		emit(Event{Kind: "status", Text: dec})
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case st := <-a.steerCh:
		emit(Event{Kind: "text", Text: "steered:" + st})
	case <-ctx.Done():
		return ctx.Err()
	}
	emit(Event{Kind: "done"})
	return nil
}

func TestBaseAgentDefaults(t *testing.T) {
	b := &BaseAgent{Desc: Descriptor{ProviderID: "demo", DisplayName: "Demo", Binary: "go"}}
	ctx := context.Background()
	if d, err := b.Describe(ctx); err != nil || d.ProviderID != "demo" {
		t.Fatalf("Describe = %+v, %v", d, err)
	}
	if det, err := b.Detect(ctx, ""); err != nil || !det.Installed || det.Path == "" {
		t.Fatalf("Detect(go) = %+v, %v", det, err)
	}
	if auth, err := b.ProbeAuth(ctx); err != nil || auth.State != "unknown" {
		t.Fatalf("ProbeAuth = %+v, %v", auth, err)
	}
	if spec, err := b.InteractiveSpec(ctx, InteractiveRequest{}); err != nil || len(spec.Command) != 1 || spec.Command[0] != "go" {
		t.Fatalf("InteractiveSpec = %+v, %v", spec, err)
	}
	if _, err := b.ProbeQuota(ctx, ""); err == nil {
		t.Fatal("expected ProbeQuota default MethodNotFound error")
	}
}

func TestMountAgentRunApprovalAndSteer(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := sidecar.NewServer(inR, outW)
	ag := &stubAgent{
		BaseAgent:  BaseAgent{Desc: Descriptor{ProviderID: "stub-agent", DisplayName: "Stub"}},
		approvalCh: make(chan string, 1),
		steerCh:    make(chan string, 1),
	}
	MountAgent(srv, ag)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx)
		_ = outW.Close()
	}()
	defer func() {
		cancel()
		_ = inW.Close()
		_ = outR.Close()
		<-done
	}()

	enc := json.NewEncoder(inW)
	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 64*1024), 2<<20)

	send := func(id, method, params string) {
		t.Helper()
		if err := enc.Encode(sidecar.RPCMessage{
			JSONRPC: "2.0",
			ID:      json.RawMessage(id),
			Method:  method,
			Params:  json.RawMessage(params),
		}); err != nil {
			t.Fatal(err)
		}
	}
	recv := func() sidecar.RPCMessage {
		t.Helper()
		if !sc.Scan() {
			t.Fatalf("unexpected EOF (err=%v)", sc.Err())
		}
		var m sidecar.RPCMessage
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	// Describe
	send("1", "agent.describe", `{}`)
	r := recv()
	if r.Error != nil {
		t.Fatalf("agent.describe failed: %+v", r.Error)
	}

	// Start run_start stream, then send approval + steer while run is active.
	send("2", "agent.run_start", `{"run_id":"run-1","prompt":"hello"}`)
	// Wait for first emitted text frame before sending controls.
	first := recv()
	if first.Method != "agent.event" {
		t.Fatalf("expected agent.event first, got %+v", first)
	}
	send("3", "agent.resolve_approval", `{"run_id":"run-1","approval_id":"ap-1","decision":"allow_once"}`)
	send("4", "agent.steer", `{"run_id":"run-1","prompt":"keep going"}`)

	deadline := time.After(3 * time.Second)
	var sawRunDone, sawApOK, sawSteerOK bool
	var events []Event
	for !(sawRunDone && sawApOK && sawSteerOK) {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for responses: runDone=%v ap=%v steer=%v events=%+v", sawRunDone, sawApOK, sawSteerOK, events)
		default:
		}
		m := recv()
		if m.Method == "agent.event" {
			var ev Event
			if json.Unmarshal(m.Params, &ev) == nil {
				events = append(events, ev)
			}
			continue
		}
		switch string(m.ID) {
		case "2":
			sawRunDone = m.Error == nil
		case "3":
			sawApOK = m.Error == nil
		case "4":
			sawSteerOK = m.Error == nil
		}
	}
	if len(events) < 3 {
		t.Fatalf("expected >=3 follow-up stream events, got %+v", events)
	}
}

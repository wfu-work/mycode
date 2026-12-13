package remote

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"mycode/internal/core"
)

func TestDesktopSubscribeAndRPCEndToEnd(t *testing.T) {
	auth, err := NewAuthStore("")
	if err != nil {
		t.Fatal(err)
	}
	code := auth.CreatePairingCode(0)
	_, token, err := auth.ExchangePairingCode(code, "DesktopClient")
	if err != nil {
		t.Fatal(err)
	}

	stub := newCLIStubBackend()
	srv := NewServer(stub, auth)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	client := NewDesktopStreamClient(ts.URL, token)

	// 1. Subscribe receives initial snapshot + subsequent incremental delta.
	subCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	snapCh := make(chan core.Snapshot, 1)
	deltaCh := make(chan core.Event, 4)

	go func() {
		_ = client.Subscribe(subCtx, 0, func(snap core.Snapshot) {
			snapCh <- snap
		}, func(ev core.Event) {
			deltaCh <- ev
		})
	}()

	select {
	case snap := <-snapCh:
		if snap.Host.Name != "TestHost" || len(snap.Threads) != 1 {
			t.Fatalf("unexpected initial snapshot: %+v", snap)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial SSE snapshot")
	}

	// Publish a live delta on the bus and verify incremental arrival.
	stub.Bus().Publish("thread.updated", map[string]any{"id": "th-1", "status": "running"})

	select {
	case ev := <-deltaCh:
		if ev.Kind != "thread.updated" || ev.Seq == 0 {
			t.Fatalf("unexpected delta event: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for incremental SSE delta")
	}
	cancel()

	// 2. Multiplexed JSON-RPC calls: thread.create and thread.send.
	var created core.Thread
	if err := client.Call(context.Background(), "thread.create", core.CreateThreadInput{
		RepoName:      "mycode",
		WorkspaceMode: "quick",
		Provider:      "codex",
		Prompt:        "RPC task",
	}, &created); err != nil {
		t.Fatalf("desktop rpc thread.create: %v", err)
	}
	if created.ID != "th-created" || created.Provider != "codex" {
		t.Fatalf("unexpected RPC created thread: %+v", created)
	}

	var reply core.Message
	if err := client.Call(context.Background(), "thread.send", map[string]any{
		"thread_id": "th-1",
		"text":      "rpc follow-up",
	}, &reply); err != nil {
		t.Fatalf("desktop rpc thread.send: %v", err)
	}
	if reply.Text != "Follow-up ack: rpc follow-up" {
		t.Fatalf("unexpected RPC reply: %+v", reply)
	}
}

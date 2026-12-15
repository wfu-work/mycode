package plugin

import (
	"encoding/json"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestSDKHookStreamWire(t *testing.T) {
	stage := "pre_tool_use"
	// Older plugins assign strings directly to Stage.
	req := sidecar.HookRequest{Stage: stage, ThreadID: "t1", ToolName: "read"}
	if !sidecar.ValidHookStage(req.Stage) || req.Stage != sidecar.HookPreToolUse {
		t.Fatal("unknown hook stage")
	}
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if string(payload) != `{"stage":"pre_tool_use","thread_id":"t1","tool_name":"read"}` {
		t.Fatalf("hook JSON changed: %s", payload)
	}
	raw, err := json.Marshal(sidecar.StreamFrame{StreamID: "s1", Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	var frame StreamFrame
	if err := json.Unmarshal(raw, &frame); err != nil || frame.StreamID != "s1" {
		t.Fatalf("stream frame: %+v, %v", frame, err)
	}
	var hook HookRequest
	if err := json.Unmarshal(frame.Payload, &hook); err != nil || hook.Stage != HookPreToolUse || hook.ThreadID != "t1" || hook.ToolName != "read" {
		t.Fatalf("hook: %+v, %v", hook, err)
	}
}

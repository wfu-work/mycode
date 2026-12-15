package agentkit

//go:generate go run ../sdkgen

import (
	"encoding/json"
	"testing"

	sdk "github.com/wfu/mycode/sdk/plugin-go/agentkit"
)

func TestAgentEventWire(t *testing.T) {
	ev := sdk.Event{Kind: "text", Text: "done", TextID: "t1", BlockID: "b1", ReplaceBlock: true}
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"kind":"text","text":"done","text_id":"t1","block_id":"b1","replace_block":true}` {
		t.Fatalf("old clients expect stable keys: %s", raw)
	}
	var decoded Event
	if err = json.Unmarshal(raw, &decoded); err != nil || decoded.Text != "done" || !decoded.ReplaceBlock || decoded.BlockID != "b1" {
		t.Fatalf("decode: %+v, %v", decoded, err)
	}
}

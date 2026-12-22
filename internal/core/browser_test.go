package core

import (
	"encoding/json"
	"mycode/internal/agent"
	"testing"
)

func TestBrowserTimelineSurvivesHistory(t *testing.T) {
	m := Message{ID: "reply", Role: "assistant", Text: "Intro\n\nAfter"}
	for i, id := range []string{"x", "y", "z", "w", "file"} {
		tool := ToolCall{ID: id, Kind: "mcp", Action: agent.ToolActionMCP, TextOffset: 5}
		if i < 4 {
			scope := "a"
			if i >= 2 {
				scope = "b"
			}
			if i == 3 {
				tool.ParentID = "worker"
			}
			tool.Browser = &agent.BrowserActivity{Scope: scope, Action: "click", Frame: "br-example"}
		}
		m.Tools = append(m.Tools, tool)
	}
	m = HydrateSavedMessage(ExportWorkspaceRow(&m))
	presentMessage(&m)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var wire Message
	if err = json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	got := wire.Timeline
	if len(got) != 6 || got[0].Text != "Intro" || got[5].Text != "\n\nAfter" || got[1].ID != "activity-x" || len(got[1].Tools) != 2 || got[1].Tools[1].Browser.Frame != "br-example" || got[2].Tools[0].Browser.Scope != "b" || got[3].ID != "activity-w" || got[4].Tools[0].Browser != nil {
		t.Fatalf("wrong browser groups: %s", raw)
	}
}

package agent

import (
	"bufio"
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func TestCodexGoal(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		prompt string
		want   []string
		live   string
	}{
		{"/goal Check mock data\nand verify", []string{"active", "complete"}, ""},
		{"/goal blocked example", []string{"blocked"}, ""},
		{"/goal resume", []string{"active", "complete"}, ""},
		{"/goal", []string{"paused"}, ""},
		{"/goal pause", []string{"paused"}, ""},
		{"/goal clear", []string{"cleared"}, ""},
		{"/goal Check mock data\nand verify", []string{"active", "paused"}, "/goal pause"},
	} {
		t.Run(tc.prompt+tc.live, func(t *testing.T) {
			t.Setenv("MYCODE_GOAL_HELPER", "1")
			t.Setenv("MYCODE_GOAL_LIVE", tc.live)
			events := make(chan Event, 64)
			h, err := startCodexAppServerWithArgs(t.Context(), exe, []string{"-test.run=^TestHelperCodexGoal$"}, RunRequest{Provider: ProviderCodex, SessionID: "mock-thread", Prompt: tc.prompt, WorktreePath: t.TempDir()}, func(ev Event) { events <- ev })
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				select {
				case <-h.Done():
				default:
					h.Cancel()
				}
			})
			var states []string
			var turns int
			for ev := range events {
				switch ev.Kind {
				case EventGoal:
					if ev.SessionID != "mock-thread" {
						t.Fatalf("wrong thread %s", ev.SessionID)
					}
					status := "cleared"
					if ev.Goal != nil {
						status = ev.Goal.Status
					}
					states = append(states, status)
				case EventText:
					if tc.live != "" && ev.Text == "working" && !h.Steer(tc.live, nil) {
						t.Fatal("live pause rejected")
					}
				case EventTurnCompleted:
					turns++
				case EventError:
					t.Fatal(ev.Err)
				case EventDone:
					<-h.Done()
					if !slices.Equal(states, tc.want) || turns != 1 {
						t.Fatalf("states %v turns %d, want %v and one completion", states, turns, tc.want)
					}
					return
				}
			}
		})
	}
}

func TestHelperCodexGoal(t *testing.T) {
	if os.Getenv("MYCODE_GOAL_HELPER") == "" {
		return
	}
	scan := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	notify := func(method string, params any) { _ = enc.Encode(map[string]any{"method": method, "params": params}) }
	complete := func() { notify("turn/completed", json.RawMessage(`{"turn":{"status":"completed"}}`)) }
	goal := func(status string) any {
		return map[string]any{"goal": map[string]string{"threadId": "mock-thread", "status": status, "objective": "Check mock data\nand verify"}}
	}
	for scan.Scan() {
		var m codexRPCMessage
		_ = json.Unmarshal(scan.Bytes(), &m)
		reply := func(result any) { _ = enc.Encode(map[string]any{"id": m.ID, "result": result}) }
		var p map[string]any
		_ = json.Unmarshal(m.Params, &p)
		switch m.Method {
		case "initialize", "skills/list":
			reply(map[string]any{})
		case "initialized":
			continue
		case "thread/resume":
			reply(json.RawMessage(`{"thread":{"id":"mock-thread"}}`))
		case "thread/goal/get":
			if os.Getenv("MYCODE_GOAL_LIMITED") == "1" {
				reply(goal("usageLimited"))
			} else {
				reply(goal("paused"))
			}
		case "thread/goal/clear":
			if p["threadId"] != "mock-thread" || p["origin"] != "user" {
				os.Exit(1)
			}
			notify("thread/goal/cleared", map[string]string{"threadId": "mock-thread"})
			reply(map[string]bool{"cleared": true})
		case "thread/goal/set":
			if p["objective"] == "blocked example" {
				reply(goal("blocked"))
				return
			}
			if p["threadId"] != "mock-thread" || p["origin"] != "user" || p["objective"] != nil && p["objective"] != "Check mock data\nand verify" {
				os.Exit(1)
			}
			if p["status"] == "paused" {
				reply(goal("paused"))
				if os.Getenv("MYCODE_GOAL_LIVE") != "" {
					complete()
				}
				continue
			}
			if p["status"] != "active" {
				os.Exit(1)
			}
			reply(goal("active"))
			notify("turn/started", json.RawMessage(`{"turn":{"id":"mock-turn"}}`))
			notify("item/agentMessage/delta", json.RawMessage(`{"itemId":"example","delta":"working"}`))
			if os.Getenv("MYCODE_GOAL_LIVE") != "" {
				continue
			}
			notify("thread/goal/cleared", map[string]string{"threadId": "child"})
			complete()
			notify("turn/started", json.RawMessage(`{"turn":{"id":"next-turn"}}`))
			notify("thread/goal/updated", map[string]any{"threadId": "mock-thread", "goal": map[string]string{"status": "complete", "objective": "Check mock data\nand verify"}})
			complete()
		default:
			os.Exit(1)
		}
	}
}

func TestClaudeGoalReports(t *testing.T) {
	parse := newClaudeParser()
	var got []string
	line := func(raw string) {
		parse(raw, func(e Event) {
			if e.Kind == EventGoal {
				if e.Goal != nil && e.Goal.Checks != 0 && e.Goal.LastCheck != "still pending" {
					t.Fatal("incorrect check")
				}
				if e.SessionID != "mock" {
					t.Fatal(e.SessionID)
				}
				if e.Goal == nil {
					got = append(got, "clear")
				} else {
					got = append(got, e.Goal.Status+" "+e.Goal.Objective)
				}
			}
		})
	}
	line(`{"type":"assistant","session_id":"mock","message":{"model":"example","content":[{"type":"text","text":"Goal set: fake"}]}}`)
	line(`{"type":"assistant","parent_tool_use_id":"child","session_id":"mock","message":{"model":"<synthetic>","content":[{"type":"text","text":"Goal set: child"}]}}`)
	line(`{"type":"assistant","session_id":"mock","message":{"model":"<synthetic>","content":[{"type":"text","text":"Goal active: mock task (2 turns)"}]}}`)
	done := `{"type":"result","session_id":"mock","subtype":"success","num_turns":1}`
	line(done)
	line(`{"type":"assistant","session_id":"mock","message":{"model":"<synthetic>","content":[{"type":"text","text":"Goal set: mock work"}]}}`)
	work := `{"type":"assistant","session_id":"mock","message":{"model":"mock-model","content":[{"type":"text","text":"Goal cleared"}]}}`
	line(work)
	line(`{"type":"result","session_id":"mock","subtype":"success","terminal_reason":"cancelled"}`)
	line(work)
	line(done)
	line(`{"type":"user","session_id":"mock","isSynthetic":true,"message":{"content":[{"type":"text","text":"Stop hook feedback:\n[mock work]: still pending"}]}}`)
	line(`{"type":"assistant","session_id":"mock","message":{"model":"<synthetic>","content":[{"type":"text","text":"Goal cleared."}]}}`)
	if !slices.Equal(got, []string{"active mock task", "active mock work", "complete mock work", "active mock work", "clear"}) {
		t.Fatalf("reports %v", got)
	}
}

func TestGoalControlChecksServer(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MYCODE_GOAL_HELPER", "1")
	for _, tc := range []struct {
		command, status, objective string
		want                       []string
	}{
		{"clear", "paused", "different task", []string{"paused"}},
		{"pause", "active", "Check mock data\nand verify", []string{"paused"}},
		{"resume", "paused", "different task", []string{"paused"}},
		{"resume", "paused", "Check mock data\nand verify", []string{"paused", "active", "complete"}},
		{"resume", "usageLimited", "changed task", []string{"paused"}},
		{"resume", "usageLimited", "different task", []string{"usageLimited"}},
		{"resume", "usageLimited", "Check mock data\nand verify", []string{"usageLimited", "active", "complete"}},
	} {
		if tc.want[0] == "usageLimited" {
			t.Setenv("MYCODE_GOAL_LIMITED", "1")
		} else {
			t.Setenv("MYCODE_GOAL_LIMITED", "0")
		}
		req := RunRequest{Provider: ProviderCodex, SessionID: "mock-thread", Prompt: "/goal " + tc.command, WorktreePath: t.TempDir(), SessionGoal: &Goal{Objective: tc.objective, Status: tc.status}}
		var statuses []string
		h, err := startCodexAppServerWithArgs(t.Context(), exe, []string{"-test.run=^TestHelperCodexGoal$"}, req, func(e Event) {
			if e.Kind == EventGoal && e.Goal != nil {
				statuses = append(statuses, e.Goal.Status)
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		<-h.Done()
		if !slices.Equal(statuses, tc.want) {
			t.Errorf("%s transitions %v, want %v", tc.command, statuses, tc.want)
		}
	}
}

func TestClaudeGoalResumeCheck(t *testing.T) {
	req := RunRequest{Provider: ProviderClaude, SessionID: "mock", SessionGoal: &Goal{Objective: "mock task", Checks: 2, Status: "complete"}}
	parse := claudeParserForSession(req)
	var found *Goal
	parse(`{"type":"user","session_id":"mock","isSynthetic":true,"message":{"content":[{"type":"text","text":"Stop hook feedback:\n[mock task]: mock feedback"}]}}`, func(e Event) {
		if e.Kind == EventGoal {
			found = e.Goal
		}
	})
	if found == nil || found.Status != "active" || found.Checks != 3 || found.LastCheck != "mock feedback" || req.SessionGoal.Checks != 2 {
		t.Fatal(found)
	}
}

func TestClaudeGoalRequiresFinalAnswer(t *testing.T) {
	for _, reason := range []string{"tool_use", "max_tokens", "refusal", "pause_turn", "end_turn"} {
		t.Run(reason, func(t *testing.T) {
			parse := claudeParserForSession(RunRequest{Provider: ProviderClaude, SessionID: "mock", SessionGoal: &Goal{Objective: "Example", Status: "active"}})
			completed := false
			emit := func(e Event) {
				if e.Kind == EventGoal && e.Goal != nil && e.Goal.Status == "complete" {
					completed = true
				}
			}
			parse(`{"type":"assistant","session_id":"mock","message":{"model":"mock","stop_reason":"`+reason+`","content":[{"type":"text","text":"Synthetic example"}]}}`, emit)
			parse(`{"type":"result","session_id":"mock","subtype":"success"}`, emit)
			if completed != (reason == "end_turn") {
				t.Errorf("inferred completion %t", completed)
			}
		})
	}
}

package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestGoalControls(t *testing.T) {
	for _, tc := range []struct {
		providers []Provider
		want      string
	}{
		{[]Provider{ProviderClaude, ProviderCodeBuddy}, "/goal,/goal clear"},
		{[]Provider{ProviderCodex, ProviderOpenCode, ProviderHermes, ProviderQwen, ProviderDSH, ProviderOhMyPi, ProviderPi}, "/goal,/goal pause,/goal resume,/goal clear"},
		{[]Provider{ProviderGrok}, "/goal,/goal pause,/goal resume"},
		{[]Provider{ProviderKimi}, "/goal,/goal pause,/goal resume,/goal cancel"},
		{[]Provider{ProviderKiro, ProviderMiMoCode}, "/goal clear"},
		{[]Provider{ProviderCline}, "/goal status,/goal off"},
		{[]Provider{ProviderZCode}, "/goal resume"},
		{[]Provider{ProviderCopilot}, "/goal off"},
		{[]Provider{ProviderAntigravity, ProviderCursor, ProviderDroid}, ""},
	} {
		for _, provider := range tc.providers {
			var prompts []string
			for _, control := range GoalControls(provider) {
				prompts = append(prompts, control.Prompt)
			}
			if strings.Join(prompts, ",") != tc.want {
				t.Errorf("%s controls %v", provider, prompts)
			}
		}
	}
}

func TestACPGoalRouting(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const args = "Verify mock files  --example\nand build"
	for _, tc := range []struct {
		provider         Provider
		advertised, want string
	}{
		{ProviderCopilot, "autopilot", "/autopilot " + args},
		{ProviderKiro, "kiro", "goal=" + args},
		{ProviderOpenCode, "goal", "/goal " + args},
		{ProviderGrok, "goal", "/goal " + args},
		{ProviderKimi, "none", ""},
		{ProviderCline, "none", ""},
		{ProviderHermes, "none", ""},
		{ProviderDroid, "missions", ""},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			t.Setenv("MYCODE_TEST_GOALS", tc.advertised)
			pool := newACPSessionPool()
			if tc.provider == ProviderGrok {
				pool = nil
			}
			defer pool.CloseAll()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			req := RunRequest{Provider: tc.provider, WorktreePath: t.TempDir(), ThreadID: "mock-thread", Prompt: "/goal " + args}
			for i := 0; i < 2; i++ {
				if i == 1 {
					req.SessionID = "mock-session"
					pool.CloseThread(req.ThreadID)
				}
				ch := make(chan Event, 32)
				h, err := startACPWithPool(ctx, pool, exe, acpConfig{Args: []string{"-test.run=^TestHelperGoalACP$"}}, req, func(e Event) { ch <- e })
				if err != nil {
					t.Fatal(err)
				}
				<-h.Done()
				close(ch)
				var text string
				var commands, goals []string
				fallback := false
				for e := range ch {
					switch e.Kind {
					case EventGoal:
						if e.SessionID != "mock-session" {
							t.Fatal("foreign goal")
						}
						if e.Goal == nil {
							goals = append(goals, "clear")
						} else {
							if tc.provider == ProviderGrok && (e.Goal.TimeUsedSeconds != 4 || e.Goal.TokensUsed != 12 || e.Goal.TokenBudget != 200) {
								t.Fatalf("missing counters: %+v", e.Goal)
							}
							goals = append(goals, e.Goal.Status+" "+e.Goal.Objective)
						}
					case EventCommands:
						for _, c := range e.Commands {
							commands = append(commands, c.Name)
						}
					case EventText:
						text += e.Text
					case EventGoalFallback:
						if e.Text == req.Prompt {
							fallback = true
						}
					case EventError:
						t.Fatal(e.Err)
					}
				}
				if tc.advertised == "goal" && !slices.Equal(goals, []string{"active mock", "paused mock", "clear"}) {
					t.Errorf("goal transitions %v", goals)
				}
				if text != tc.want || fallback != (tc.want == "") || slices.Contains(commands, "child-command") {
					t.Fatalf("got text %q commands %v fallback %t", text, commands, fallback)
				}
			}
		})
	}
}

func TestHelperGoalACP(t *testing.T) {
	cmd := os.Getenv("MYCODE_TEST_GOALS")
	if cmd == "" {
		return
	}
	const sid = "mock-session"
	enc := json.NewEncoder(os.Stdout)
	send := func(method string, params any) { _ = enc.Encode(map[string]any{"method": method, "params": params}) }
	update := func(id string, u any) { send("session/update", map[string]any{"sessionId": id, "update": u}) }
	advertise := func(id string, names ...string) {
		entries := []map[string]string{}
		for _, name := range names {
			entries = append(entries, map[string]string{"name": name})
		}
		update(id, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": entries})
	}
	notifyGoal := func(id, status string) {
		val := any(map[string]string{"id": "mock-id", "objective": "mock", "status": status})
		if status == "cleared" {
			val = nil
		}
		update(id, map[string]any{"sessionUpdate": "session_info_update", "_meta": map[string]any{"opencode/goal": val}})
		if status == "paused" {
			status = "no_progress_paused"
		}
		update(id, map[string]any{"sessionUpdate": "goal_updated", "status": status, "objective": "mock", "goal_id": "test-id", "elapsed_ms": 4500, "tokens_used": 12, "token_budget": 200})
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var m acpMessage
		_ = json.Unmarshal(sc.Bytes(), &m)
		reply := func(v any) { _ = enc.Encode(map[string]any{"id": m.ID, "result": v}) }
		switch m.Method {
		case "initialize":
			reply(map[string]int{"protocolVersion": 1})
		case "session/resume", "session/new", "session/load":
			advertise("child", "goal", "child-command")
			if cmd == "goal" {
				notifyGoal(sid, "active")
				notifyGoal("child", "cleared")
			}
			if m.Method == "session/new" {
				reply(map[string]string{"sessionId": sid})
			}
			switch cmd {
			case "kiro":
				send("_kiro.dev/commands/available", map[string]any{"sessionId": sid, "commands": []map[string]string{{"name": "/goal"}}})
			case "none":
				advertise(sid)
			default:
				advertise(sid, cmd)
			}
			if m.Method != "session/new" {
				reply(map[string]string{"sessionId": sid})
			}
		case "_kiro.dev/commands/execute":
			var p struct {
				Command struct {
					Command string
					Args    struct{ Value string }
				}
			}
			_ = json.Unmarshal(m.Params, &p)
			reply(map[string]string{"message": p.Command.Command + "=" + p.Command.Args.Value})
		case "session/prompt":
			if cmd == "goal" {
				notifyGoal("child", "complete")
				notifyGoal(sid, "paused")
				notifyGoal(sid, "unknown")
				update(sid, map[string]any{"sessionUpdate": "session_info_update", "title": "mock"})
				notifyGoal(sid, "cleared")
			}
			var p struct{ Prompt []struct{ Text string } }
			_ = json.Unmarshal(m.Params, &p)
			update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "text": p.Prompt[0].Text})
			reply(map[string]string{"stopReason": "end_turn"})
		default:
			reply(map[string]any{})
		}
	}
}

func TestGoalPluginDiscovery(t *testing.T) {
	for _, p := range []Provider{ProviderPi, ProviderZCode} {
		req := RunRequest{Provider: p, Prompt: "/goal Check mock data"}
		if unsupportedGoal(req, []SlashCommand{{Name: "goal"}}, nil) != nil {
			t.Fatalf("%s blocked an advertised command", p)
		}
		var events []Event
		h := unsupportedGoal(req, []SlashCommand{{Name: "other"}}, func(e Event) { events = append(events, e) })
		if h == nil || len(events) != 2 || events[0].Text != req.Prompt || events[1].Kind != EventDone {
			t.Fatalf("%s invalid fallback %+v", p, events)
		}
		<-h.Done()
	}
}

func TestExplicitGoalAlias(t *testing.T) {
	var c acpCommandSet
	c.current.commands = []acpAvailableCommand{{Name: "goal"}, {Name: "autopilot"}}
	req := RunRequest{Provider: ProviderCopilot, Prompt: "/autopilot off"}
	if !c.prepareGoal(t.Context(), &req, nil) || req.Prompt != "/autopilot off" {
		t.Fatalf("explicit command changed to %q", req.Prompt)
	}
}

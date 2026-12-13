package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestClaudeSlashCommands(t *testing.T) {
	const init = `{"type":"system","subtype":"init","slash_commands":["compact","/Check-Example","quit","two words"],"terminal_slash_commands":["/quit"]}`
	var commands []SlashCommand
	newClaudeParser()(init, func(ev Event) {
		if ev.Kind == EventCommands {
			commands = ev.Commands
		}
	})
	want := []SlashCommand{{Name: "compact"}, {Name: "Check-Example"}}
	if !slices.Equal(commands, want) {
		t.Fatalf("Claude command list = %+v, want %+v", commands, want)
	}
}

func TestZCodeSlashCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix shell fixture")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "zcode")
	script := `#!/bin/sh
set -eu
if [ "$*" = 'commands list --json' ]; then
  printf '%s\n' '{"commands":[{"name":"mock:check","description":"Check example","argumentHint":"[example]"},{"name":"terminal-only","disableNonInteractive":true}]}'
  exit 0
fi
while IFS= read -r request; do
  case "$request" in
    *session/create*) printf '%s\n' '{"id":1,"result":{"sessionId":"test-session"}}' ;;
    *session/subscribe*) printf '%s\n' '{"id":2,"result":{}}' ;;
    *session/send*\/mock:check*)
      printf '%s\n' '{"id":3,"result":{"turnId":"test-turn"}}'
      printf '%s\n' '{"method":"session/event","params":{"sessionId":"test-session","event":{"type":"turn.completed"}}}' ;;
    *) exit 1 ;;
  esac
done
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root)
	events := make(chan Event, 24)
	h, err := NewExecRunner().Start(t.Context(), RunRequest{Provider: ProviderZCode, WorktreePath: root, Prompt: "/mock:check"}, func(ev Event) { events <- ev })
	if err != nil {
		t.Fatal(err)
	}
	<-h.Done()
	close(events)
	var commands []SlashCommand
	for ev := range events {
		switch ev.Kind {
		case EventCommands:
			commands = ev.Commands
		case EventError:
			t.Fatal(ev.Err)
		}
	}
	want := []SlashCommand{{Name: "mock:check", Description: "Check example", InputHint: "[example]"}}
	if !slices.Equal(commands, want) {
		t.Fatalf("ZCode command list = %+v, want %+v", commands, want)
	}
}

func TestCodexSlashCommands(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MYCODE_TEST_CODEX_SLASH", "1")
	for _, tc := range []struct {
		prompt string
		want   string
	}{
		{"/compact", "compacted"},
		{"/review Check example", "reviewed example"},
		{"/review Duplicate example", "reviewed example"},
		{"/skill:check-example sample", "ran example skill"},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			events := make(chan Event, 32)
			h, err := startCodexAppServerWithArgs(t.Context(), exe, []string{"-test.run=^TestHelperCodexSlashCommands$"}, RunRequest{
				Provider: ProviderCodex, WorktreePath: t.TempDir(), SessionID: "test-thread", Prompt: tc.prompt,
			}, func(ev Event) { events <- ev })
			if err != nil {
				t.Fatal(err)
			}
			<-h.Done()
			close(events)
			var commands []SlashCommand
			var result string
			for ev := range events {
				switch ev.Kind {
				case EventCommands:
					commands = ev.Commands
				case EventText:
					result += ev.Text
				case EventError:
					t.Fatalf("Codex turn failed: %s", ev.Err)
				}
			}
			wantCommands := []SlashCommand{{Name: "skill:check-example", Description: "Check example"}}
			if !slices.Equal(commands, wantCommands) || result != tc.want {
				t.Fatalf("Codex command list = %+v, result = %q, want %+v and %q", commands, result, wantCommands, tc.want)
			}
		})
	}
}

func TestHelperCodexSlashCommands(t *testing.T) {
	if os.Getenv("MYCODE_TEST_CODEX_SLASH") != "1" {
		return
	}
	scan := bufio.NewScanner(os.Stdin)
	write := func(v any) { _ = json.NewEncoder(os.Stdout).Encode(v) }
	for scan.Scan() {
		var msg codexRPCMessage
		if json.Unmarshal(scan.Bytes(), &msg) != nil {
			continue
		}
		respond := func(result string) {
			write(map[string]any{"id": msg.ID, "result": json.RawMessage(result)})
		}
		var output string
		var review string
		switch msg.Method {
		case "initialize":
			respond(`{}`)
			continue
		case "thread/resume":
			respond(`{"thread":{"id":"test-thread"}}`)
			continue
		case "skills/list":
			respond(`{"data":[{"skills":[{"name":"check-example","path":"/mock/check-example/SKILL.md","description":"Check example","enabled":true},{"name":"disabled-example","path":"/mock/disabled/SKILL.md","enabled":false}]}]}`)
			continue
		case "thread/compact/start":
			respond(`{}`)
			output = "compacted"
		case "review/start":
			var p struct {
				Target map[string]string `json:"target"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if p.Target["type"] == "custom" {
				switch p.Target["instructions"] {
				case "Check example":
					review = "reviewed example"
				case "Duplicate example":
					review = "reviewed example"
					output = review
				}
			}
			respond(`{"turn":{"id":"test-turn"}}`)
		case "turn/start":
			var p struct {
				Input []map[string]string `json:"input"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if len(p.Input) == 2 && p.Input[0]["text"] == "$check-example sample" &&
				p.Input[1]["type"] == "skill" && p.Input[1]["path"] == "/mock/check-example/SKILL.md" {
				output = "ran example skill"
			}
			respond(`{"turn":{"id":"test-turn"}}`)
		default:
			continue
		}
		if review != "" {
			write(map[string]any{"method": "item/completed", "params": map[string]any{"item": map[string]string{"id": "test-review", "type": "exitedReviewMode", "review": review}}})
		}
		if output != "" {
			write(map[string]any{"method": "item/agentMessage/delta", "params": map[string]string{"itemId": "test-item", "delta": output}})
		}
		write(map[string]any{"method": "turn/completed", "params": json.RawMessage(`{"turn":{"id":"test-turn","status":"completed"}}`)})
	}
	if err := scan.Err(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
	}
}

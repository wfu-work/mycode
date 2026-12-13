package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPiRunner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix shell fixture")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "pi")
	script := `#!/bin/sh
set -eu
[ "$PWD" = "$TEST_PI_WORKTREE" ]
[ "$*" = "--mode rpc --session test-session" ]
IFS= read -r request
case "$request" in
  *get_commands*) printf '%s\n' '{"type":"response","command":"get_commands","success":true,"data":{"commands":[{"name":"check-example","description":"Check example"}]}}'; exit 0 ;;
  *notes*compact*) printf '%s\n' '{"type":"response","command":"compact","success":true,"data":{}}'; exit 0 ;;
  *get_state*) printf '%s\n' '{"type":"response","command":"get_state","success":true,"data":{"sessionId":"test-session"}}' ;;
  *) exit 1 ;;
esac
IFS= read -r prompt
case "$prompt" in *'"message":"@test-prompt\n"'*) ;; *) exit 2 ;; esac
case "$prompt" in *'"data":"bW9jaw=="'*'"mimeType":"image/png"'*) ;; *) exit 3 ;; esac
printf '%s\n' '{"type":"response","command":"prompt","success":true,"data":{"disposition":"started"}}'
printf '%s\n' '{"type":"agent_end","willRetry":true}'
printf '%s\n' '{"type":"extension_ui_request","id":"ignored","method":"notify","message":"Mock"}'
printf '%s\n' '{"type":"extension_ui_request","id":"choice","method":"select","title":"Color?","options":["Amber","Blue (Recommended)"]}'
IFS= read -r response
case "$response" in *'"id":"choice"'*'"type":"extension_ui_response"'*'"value":"Blue (Recommended)"'*) ;; *) exit 4 ;; esac
printf '%s\n' '{"type":"extension_ui_request","id":42,"method":"confirm","title":"Include labels?","message":"Mock detail"}'
IFS= read -r response
case "$response" in *'"confirmed":false'*'"id":42'*) ;; *) exit 5 ;; esac
printf '%s\n' '{"type":"extension_ui_request","id":"note","method":"input","title":"Note?"}'
IFS= read -r response
case "$response" in *'"id":"note"'*'"value":"example"'*) ;; *) exit 6 ;; esac
printf '%s\n' '{"type":"extension_ui_request","id":"edit","method":"editor","title":"Edit","prefill":"old"}'
IFS= read -r response
case "$response" in *'"id":"edit"'*'"value":"  new\nline\n"'*) ;; *) exit 7 ;; esac
printf '%s\n' '{"type":"extension_ui_request","id":"skip","method":"input","title":"Skip?"}'
IFS= read -r response
case "$response" in *'"cancelled":true'*'"id":"skip"'*) ;; *) exit 8 ;; esac
printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"Mock reply"}}'
printf '%s\n' '{"type":"message_end","message":{"role":"assistant","stopReason":"stop"}}'
printf '%s\n' '{"type":"agent_end"}' '{"type":"agent_settled","aborted":false}'
if IFS= read -r extra; then exit 9; fi
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	// Use the canonical path as the shell can resolve a symlink in the temp directory.
	worktree, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root)
	t.Setenv("TEST_PI_WORKTREE", worktree)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	image := filepath.Join(root, "mock.png")
	if err := os.WriteFile(image, []byte("mock"), 0600); err != nil {
		t.Fatal(err)
	}
	events := make(chan Event, 16)
	h, err := NewExecRunner().Start(ctx, RunRequest{Provider: ProviderPi, WorktreePath: worktree, SessionID: "test-session", Prompt: "@test-prompt\n", Images: []string{image}}, func(e Event) {
		events <- e
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cancel()
	var kinds []EventKind
	var replies int
	for {
		var e Event
		select {
		case e = <-events:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if e.Kind == EventQuestions {
			if len(e.Questions) != 1 || e.QuestionRequest == nil {
				t.Fatalf("bad question %+v", e)
			}
			q := e.Questions[0]
			var answer []QuestionAnswer
			switch q.Prompt {
			case "Color?", "Include labels?\nMock detail":
				if !q.HasOther || len(q.Options) != 2 || e.QuestionRequest.Reply([]QuestionAnswer{{Other: "invalid"}}) {
					t.Fatalf("invalid choice handling: %+v", q)
				}
				answer = []QuestionAnswer{{Selected: []int{1}}}
			case "Note?":
				answer = []QuestionAnswer{{Other: "example"}}
			case "Edit":
				answer = []QuestionAnswer{{Other: "  new\nline\n"}}
			case "Skip?":
			default:
				t.Fatalf("unexpected question %+v", q)
			}
			if !e.QuestionRequest.Reply(answer) || e.QuestionRequest.Reply(answer) {
				t.Fatal("expected exactly one reply")
			}
			replies++
			continue
		}
		kinds = append(kinds, e.Kind)
		if e.Kind == EventDone {
			break
		}
		if e.Kind == EventSession && e.SessionID != "test-session" {
			t.Fatalf("session: %q", e.SessionID)
		}
		if e.Kind == EventCommands && (len(e.Commands) != 1 || e.Commands[0].Name != "check-example") {
			t.Fatalf("Pi command list = %+v", e.Commands)
		}
		if e.Kind == EventError {
			t.Fatalf("Pi runner failed: %s", e.Err)
		}
	}
	<-h.Done()
	if replies != 5 {
		t.Fatalf("got %d dialogs", replies)
	}
	if !slices.Equal(kinds, []EventKind{EventCommands, EventText, EventSession, EventDone}) {
		t.Fatalf("Pi runner event kinds = %v", kinds)
	}

	events = make(chan Event, 16)
	h, err = NewExecRunner().Start(ctx, RunRequest{Provider: ProviderPi, WorktreePath: worktree, SessionID: "test-session", Prompt: "/compact notes"}, func(ev Event) {
		events <- ev
	})
	if err != nil {
		t.Fatal(err)
	}
	<-h.Done()
	close(events)
	kinds = nil
	for ev := range events {
		kinds = append(kinds, ev.Kind)
	}
	if !slices.Equal(kinds, []EventKind{EventStatus, EventDone}) {
		t.Fatalf("Pi compaction event kinds = %v", kinds)
	}
}

func TestPiCommands(t *testing.T) {
	req := RunRequest{Provider: ProviderPi, SessionID: "test-session", Model: "example/test-model", Effort: "high", Images: []string{"/test/example.png"}}
	want := []string{"--session", "test-session", "--model", "example/test-model", "--thinking", "high"}
	spec, err := BuildInteractiveCommand(req, false)
	if err != nil || !slices.Equal(spec.Command, append([]string{"pi"}, want...)) {
		t.Fatalf("interactive command = %+v, %v", spec, err)
	}
	wantRPC := append([]string{"--mode", "rpc"}, want...)
	if got := buildPiArgs(req, true); !slices.Equal(got, wantRPC) {
		t.Fatalf("RPC args = %q, want %q", got, wantRPC)
	}
}

func TestPiStream(t *testing.T) {
	stream := []string{
		`{"type":"session","id":"test-session"}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","delta":"Check notes"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"Results "}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":" "}}`,
		`{"type":"message_end","message":{"role":"assistant","stopReason":"toolUse","usage":{"input":3,"output":2,"totalTokens":5}}}`,
		`{"type":"tool_execution_start","toolCallId":"test-call","toolName":"bash","args":{"command":"echo example"}}`,
		`{"type":"tool_execution_update","toolCallId":"test-call","partialResult":{"content":[{"type":"text","text":"exam"}]}}`,
		`{"type":"tool_execution_end","toolCallId":"test-call","result":{"content":[{"type":"text","text":"example"}]},"isError":true}`,
		`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"temporary error"}}`,
		`{"type":"agent_start"}`,
		`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","usage":{"input":4,"output":3,"cacheRead":2,"totalTokens":9}}}`,
	}
	var got []Event
	emit := func(e Event) { got = append(got, e) }
	p := piStream{}
	for _, line := range stream {
		p.parse(line, emit)
	}
	p.finish(Event{Kind: EventDone}, emit)
	want := []EventKind{EventThinking, EventText, EventText, EventSession, EventUsage, EventToolStart, EventLog, EventToolUpdate, EventToolEnd, EventUsage, EventDone}
	if len(got) != len(want) {
		t.Fatalf("events = %+v", got)
	}
	for i, kind := range want {
		if got[i].Kind != kind {
			t.Fatalf("event %d = %+v, want kind %v", i, got[i], kind)
		}
	}
	if got[2].Text != " " || got[3].SessionID != "test-session" || got[5].ToolCommand != "echo example" ||
		got[7].ToolDetail != "exam" || !got[8].ToolError || got[8].ToolID != got[5].ToolID || got[8].ToolDetail != "example" ||
		got[9].Usage.TotalTokens != 14 || got[9].Usage.CachedTokens != 2 {
		t.Fatalf("unexpected stream payloads: %+v", got)
	}

	got = nil
	p.parse(`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"mock provider failure"}}`, emit)
	p.finish(Event{Kind: EventDone}, emit)
	if len(got) != 2 || got[0].Kind != EventError || got[0].Err != "mock provider failure" || got[1].Kind != EventDone {
		t.Fatalf("failure events = %+v", got)
	}
}

func TestPiModelList(t *testing.T) {
	models := parsePiModels("diagnostic line\nprovider  model            context  max-out  thinking\nexample   vendor/test      32K      4K       yes\nexample   simple           8K       1K       no\n")
	if len(models) != 3 || models[0].ID != "" || models[1].ID != "example/vendor/test" || len(models[1].Efforts) == 0 || len(models[2].Efforts) != 0 {
		t.Fatalf("model choices = %+v", models)
	}
}

func TestPiSessionNames(t *testing.T) {
	p := piStream{}
	var titles, statuses []string
	for _, line := range []string{
		`{"type":"session_info_changed","name":"  mock session  "}`,
		`{"type":"session_info_changed","name":"   "}`,
		`{"type":"session_info_changed","name":"new name"}`,
		`{"type":"session_info_changed"}`,
	} {
		p.parse(line, func(e Event) {
			switch e.Kind {
			case EventSessionInfo:
				titles = append(titles, e.SessionTitle)
			case EventStatus:
				statuses = append(statuses, e.StatusKey)
			}
		})
	}
	if !slices.Equal(titles, []string{"mock session", "new name"}) {
		t.Fatalf("session titles = %q", titles)
	}
	if !slices.Equal(statuses, []string{"pi.status.name", "pi.status.nameCleared", "pi.status.name", "pi.status.nameCleared"}) {
		t.Fatalf("session statuses = %q", statuses)
	}
}

func TestPiRichStream(t *testing.T) {
	mediaDirOverride = t.TempDir()
	t.Cleanup(func() { mediaDirOverride = "" })
	var events []Event
	emit := func(e Event) { events = append(events, e) }
	p := piStream{}
	for _, line := range []string{
		`{"type":"message_start","message":{"role":"assistant"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"draft"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_end","contentIndex":0,"content":"edited"}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"final"},{"type":"thinking","thinking":"final thought"}]}}`,
		`{"type":"tool_execution_end","toolCallId":"test-tool","parentToolCallId":"test-parent","toolName":"read","durationMs":750,"result":{"content":[{"type":"text","text":"result"},{"type":"image","mimeType":"image/png","data":"YWJj"}],"details":{"exitCode":0}}}`,
		`{"type":"auto_retry_start","attempt":1,"maxAttempts":3,"delayMs":2000}`,
		`{"type":"compaction_end","result":{"summary":"kept context"}}`,
		`{"type":"queue_update","steering":["a"],"followUp":[]}`,
		`{"type":"session_info_changed"}`,
		`{"type":"thinking_level_changed","level":"high"}`,
		`{"type":"agent_settled","aborted":true}`,
	} {
		p.parse(line, emit)
	}
	p.finish(Event{Kind: EventDone}, emit)
	if len(events) != 11 {
		t.Fatalf("events = %+v", events)
	}
	if !events[1].ReplaceBlock || events[1].Text != "edited" || events[2].BlockID != events[0].BlockID || events[2].Text != "final" || events[3].Kind != EventThinking {
		t.Fatalf("uncorrected content: %+v", events[:4])
	}
	tool := events[4]
	if tool.ToolMeta != "750ms" || tool.ToolParentID != "test-parent" || len(tool.ToolImages) != 1 || tool.ToolDetail != "result\n\n{\n  \"exitCode\": 0\n}" {
		t.Fatalf("tool = %+v", tool)
	}
	for i, key := range []string{"pi.status.retry", "chat.statusContextCompacted", "pi.status.queue", "pi.status.nameCleared", "pi.status.thinking"} {
		if e := events[i+5]; e.Kind != EventStatus || e.StatusKey != key {
			t.Fatalf("status = %+v, want %q", e, key)
		}
	}
	if events[10].Outcome != TurnCancelled {
		t.Fatalf("settled outcome = %+v", events[10])
	}
}

func TestPiStreamUsageAndBlockBoundaries(t *testing.T) {
	p := piStream{}
	var blocks []Event
	var totals []int
	for _, line := range []string{
		`{"type":"message_start","message":{"role":"assistant"}}`,
		`{"type":"message_update","usage":{"totalTokens":4},"assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"draft"}}`,
		`{"type":"message_update","usage":{"totalTokens":6},"assistantMessageEvent":{"type":"thinking_delta","contentIndex":1,"delta":"keep"}}`,
		`{"type":"message_end","message":{"role":"assistant","usage":{"totalTokens":8},"content":[{"type":"toolCall"},{"type":"thinking","thinking":"keep"}]}}`,
		`{"type":"message_start","message":{"role":"assistant"}}`,
		`{"type":"message_update","usage":{"totalTokens":3},"assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"second"}}`,
		`{"type":"message_end","message":{"role":"assistant","usage":{"totalTokens":5},"content":[{"type":"text","text":"second"}]}}`,
	} {
		p.parse(line, func(e Event) {
			if e.BlockID != "" {
				blocks = append(blocks, e)
			}
			if e.Usage != nil {
				totals = append(totals, e.Usage.TotalTokens)
			}
		})
	}
	if !slices.Equal(totals, []int{4, 6, 8, 11, 13}) {
		t.Fatalf("usage totals = %v", totals)
	}
	if len(blocks) != 4 || blocks[2].BlockID != blocks[0].BlockID || !blocks[2].ReplaceBlock || blocks[2].Text != "" || blocks[3].BlockID == blocks[0].BlockID {
		t.Fatalf("incorrect block boundaries: %+v", blocks)
	}
}

func TestPiPreparingToolAndRetriedReply(t *testing.T) {
	p := piStream{}
	var events []Event
	for _, line := range []string{
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"failed draft"}}`,
		`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"temporary failure"}}`,
		`{"type":"auto_retry_start","attempt":1,"maxAttempts":3}`,
		`{"type":"message_start","message":{"role":"assistant"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_start","id":"test-call","toolName":"read","contentIndex":0}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_delta","contentIndex":0,"delta":"{\"path\":"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_end","contentIndex":0,"toolCall":{"id":"test-call","name":"read","arguments":{"path":"example.txt"}}}}`,
		`{"type":"tool_execution_start","toolCallId":"test-call","toolName":"read","args":{"path":"example.txt"}}`,
	} {
		p.parse(line, func(e Event) { events = append(events, e) })
	}
	if len(events) != 8 || events[2].BlockID != events[0].BlockID || !events[2].ReplaceBlock || events[2].Text != "" {
		t.Fatalf("failed retry output was not replaced: %+v", events)
	}
	for _, e := range events[3:7] {
		if e.ToolID != "test-call" {
			t.Fatalf("tool call identity was lost: %+v", events[3:7])
		}
	}
	if events[4].ToolDetail != `{"path":` || events[5].ToolTarget != "example.txt" || events[6].Kind != EventToolStart {
		t.Fatalf("missing tool call progress: %+v", events[3:7])
	}
}

func TestPiRPCCompletion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix shell fixture")
	}
	for _, tc := range []struct{ name, reply, fail string }{
		{"handled", `{"type":"response","command":"prompt","success":true,"data":{"disposition":"handled"}}`, ""},
		{"failed", `{"type":"response","command":"prompt","success":false,"error":"mock rejection"}`, "mock rejection"},
		{"premature-exit", `{"type":"response","command":"prompt","success":true,"data":{"disposition":"started"}}`, "before"},
		{"legacy", `{"type":"response","command":"prompt","success":true}
{"type":"agent_end"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			bin := filepath.Join(root, "pi")
			script := `#!/bin/sh
set -eu
IFS= read -r req
case "$req" in *get_commands*) exit 0 ;; esac
echo '{"type":"response","command":"get_state","success":true,"data":{"sessionId":"new-session"}}'
IFS= read -r req
printf '%s\n' '` + tc.reply + `'
`
			if tc.name != "premature-exit" {
				script += "IFS= read -r extra || :\n"
			}
			if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var failure string
			h, err := startPi(ctx, bin, RunRequest{Provider: ProviderPi, WorktreePath: root, Prompt: "mock"}, func(e Event) {
				if e.Kind == EventError {
					failure = e.Err
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			<-h.Done()
			if ctx.Err() != nil || (tc.fail == "" && failure != "") || !strings.Contains(failure, tc.fail) {
				t.Fatalf("failure=%q ctx=%v", failure, ctx.Err())
			}
		})
	}
}

func TestPiCompactQuestion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix shell fixture")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "pi")
	script := `#!/bin/sh
set -eu
IFS= read -r command
printf '%s\n' '{"type":"extension_ui_request","method":"confirm","id":"mock-compact","title":"Keep labels?"}'
IFS= read -r reply
case "$reply" in *'"confirmed":true'*'"id":"mock-compact"'*) ;; *) exit 2 ;; esac
printf '%s\n' '{"type":"response","command":"compact","success":true,"data":{}}'
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var asked, completed bool
	h := startPiCompact(ctx, bin, RunRequest{Provider: ProviderPi, WorktreePath: root}, "", func(e Event) {
		if e.Kind == EventQuestions {
			asked = e.QuestionRequest.Reply([]QuestionAnswer{{Selected: []int{0}}})
		}
		if e.Kind == EventStatus && e.StatusKey == "chat.statusContextCompacted" {
			completed = true
		}
	})
	<-h.Done()
	if !asked || !completed {
		t.Fatalf("asked %t completed %t", asked, completed)
	}
}

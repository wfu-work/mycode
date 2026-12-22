package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestUnwrapShellCommand(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`/bin/zsh -lc "git status --short"`, `git status --short`},
		{`/bin/bash -lc 'CGO_ENABLED=0 go test ./internal/ui'`, `CGO_ENABLED=0 go test ./internal/ui`},
		{`bash -c "echo \"hello\""`, `echo "hello"`},
		{`sh -l -c 'ls -la'`, `ls -la`},
		{`go test ./...`, `go test ./...`},
		{`/bin/zsh -lc "a" extra`, `/bin/zsh -lc "a" extra`},
	}
	for _, tc := range cases {
		if got := UnwrapShellCommand(tc.in); got != tc.want {
			t.Errorf("UnwrapShellCommand(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSemanticizeToolCallProviders(t *testing.T) {
	cases := []struct {
		name       string
		toolName   string
		rawTitle   string
		rawKind    string
		rawInput   string
		locations  []string
		wantAction ToolAction
		wantKind   string
		wantTarget string
		wantSum    string
	}{
		{
			name:       "antigravity read_file with line range",
			toolName:   "read_file",
			rawInput:   `{"Path":"/repo/internal/ui/chat.go","StartLine":1,"EndLine":200}`,
			wantAction: ToolActionRead,
			wantKind:   "file",
			wantTarget: "/repo/internal/ui/chat.go:1-200",
		},
		{
			name:       "claude Read with offset and limit",
			toolName:   "Read",
			rawInput:   `{"file_path":"internal/agent/types.go","offset":10,"limit":40}`,
			wantAction: ToolActionRead,
			wantKind:   "file",
			wantTarget: "internal/agent/types.go:10-49",
		},
		{
			name:       "antigravity edit_file",
			toolName:   "edit_file",
			rawInput:   `{"Path":"internal/ui/chat.go"}`,
			wantAction: ToolActionEdit,
			wantKind:   "edit",
			wantTarget: "internal/ui/chat.go",
		},
		{
			name:       "claude Write",
			toolName:   "Write",
			rawInput:   `{"file_path":"internal/agent/tool_semantic.go"}`,
			wantAction: ToolActionWrite,
			wantKind:   "edit",
			wantTarget: "internal/agent/tool_semantic.go",
		},
		{
			name:       "antigravity run_command with toolSummary",
			toolName:   "run_command",
			rawInput:   `{"CommandLine":"CGO_ENABLED=0 go test ./...","toolSummary":"Run unit test suite"}`,
			wantAction: ToolActionCommand,
			wantKind:   "command",
			wantTarget: "CGO_ENABLED=0 go test ./...",
			wantSum:    "Run unit test suite",
		},
		{
			name:       "claude Bash with description and shell wrapper",
			toolName:   "Bash",
			rawInput:   `{"command":"/bin/zsh -lc \"git status --short\"","description":"Check git status"}`,
			wantAction: ToolActionCommand,
			wantKind:   "command",
			wantTarget: "git status --short",
			wantSum:    "Check git status",
		},
		{
			name:       "opencode bare shell title before args arrive",
			rawTitle:   "shell",
			rawKind:    "execute",
			wantAction: ToolActionCommand,
			wantKind:   "command",
			wantTarget: "",
		},
		{
			name:       "opencode grep with pattern and scope",
			rawTitle:   "grep",
			rawKind:    "search",
			rawInput:   `{"pattern":"TODO|FIXME","path":"internal/ui"}`,
			wantAction: ToolActionSearch,
			wantKind:   "search",
			wantTarget: "TODO|FIXME · internal/ui",
		},
		{
			name:       "claude Glob",
			toolName:   "Glob",
			rawInput:   `{"pattern":"**/*.go","path":"internal/agent"}`,
			wantAction: ToolActionFind,
			wantKind:   "find",
			wantTarget: "**/*.go · internal/agent",
		},
		{
			name:       "antigravity search_web",
			toolName:   "search_web",
			rawInput:   `{"query":"golang singleflight"}`,
			wantAction: ToolActionWebSearch,
			wantKind:   "web",
			wantTarget: "golang singleflight",
		},
		{
			name:       "claude WebFetch strips scheme",
			toolName:   "WebFetch",
			rawInput:   `{"url":"https://docs.example.com/guide"}`,
			wantAction: ToolActionWebFetch,
			wantKind:   "web",
			wantTarget: "docs.example.com/guide",
		},
		{
			name:       "claude MCP tool",
			toolName:   "mcp__github__list_issues",
			rawInput:   `{"repo":"acme/demo"}`,
			wantAction: ToolActionMCP,
			wantKind:   "mcp",
			wantTarget: "github / list_issues",
		},
		{
			name:       "claude Agent subagent",
			toolName:   "Agent",
			rawInput:   `{"description":"Audit parser","subagent_type":"Explore"}`,
			wantAction: ToolActionSubagent,
			wantKind:   "subagent",
			wantTarget: "Audit parser",
		},
		{
			name:       "antigravity invoke_subagent",
			toolName:   "invoke_subagent",
			rawInput:   `{"Role":"Codebase Researcher","TypeName":"research"}`,
			wantAction: ToolActionSubagent,
			wantKind:   "subagent",
			wantTarget: "Codebase Researcher",
		},
		{
			name:       "antigravity update_steps picks active step",
			toolName:   "update_steps",
			rawInput:   `{"steps":[{"title":"Inspect","status":"done"},{"title":"Implement semantic layer","status":"in_progress"}]}`,
			wantAction: ToolActionPlan,
			wantKind:   "plan",
			wantTarget: "Implement semantic layer",
		},
		{
			name:       "antigravity update_steps all done ignores redundant Run update_steps title",
			toolName:   "update_steps",
			rawTitle:   "Run update_steps",
			rawInput:   `{"steps":[{"title":"Inspect","status":"done"}]}`,
			wantAction: ToolActionPlan,
			wantKind:   "plan",
			wantTarget: "",
		},
		{
			name:       "opencode descriptive title Edit main.go",
			rawTitle:   "Edit main.go",
			rawKind:    "edit",
			wantAction: ToolActionEdit,
			wantKind:   "edit",
			wantTarget: "main.go",
		},
		{
			name:       "opencode read with locations fallback",
			rawTitle:   "read",
			rawKind:    "read",
			locations:  []string{"internal/ui/app.go"},
			wantAction: ToolActionRead,
			wantKind:   "file",
			wantTarget: "internal/ui/app.go",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SemanticizeToolCall(tc.toolName, tc.rawTitle, tc.rawKind, json.RawMessage(tc.rawInput), tc.locations...)
			if got.Action != tc.wantAction || got.Kind != tc.wantKind || got.Target != tc.wantTarget || got.Summary != tc.wantSum {
				t.Fatalf("got %+v, want action=%q kind=%q target=%q summary=%q",
					got, tc.wantAction, tc.wantKind, tc.wantTarget, tc.wantSum)
			}
		})
	}
}

func TestGitHubIssueSearchPreview(t *testing.T) {
	const query = "repo:demo/app repo:demo/app 活动标题"
	const target = "codex_apps / github.search_issues"
	item := &codexItem{ID: "issues", Type: "mcp_tool_call", Server: "codex_apps", Tool: "github.search_issues",
		Arguments: []byte(`{"query":"` + query + `","page":2}`),
		Result:    &codexToolResult{Content: []byte(`[{"type":"text","text":"issue result"}]`)}}
	ev, ok := codexRichTool(item, EventToolEnd)
	if !ok || ev.ToolLabel != "MCP "+target || ev.ToolTarget != target+" · repo:demo/app 活动标题" ||
		!strings.Contains(ev.ToolDetail, query) || !strings.Contains(ev.ToolDetail, "issue result") {
		t.Fatalf("lost original arguments, output, or display target: %+v", ev)
	}
	item.Arguments = nil
	item.Result.Structured = []byte(`{"query":"do not promote output"}`)
	ev, _ = codexRichTool(item, EventToolEnd)
	if ev.ToolTarget != target {
		t.Fatalf("used a result as the query: %q", ev.ToolTarget)
	}
	item.Result.IsError = true
	if ev, _ := codexRichTool(item, EventToolEnd); !ev.ToolError {
		t.Fatal("an MCP error must not appear as a completed search")
	}
	item.Result, item.Status = nil, "cancelled"
	if ev, _ := codexRichTool(item, EventToolEnd); ev.ToolMeta != "stopped" {
		t.Fatal("missing cancelled search status")
	}
	for _, name := range []string{"github / search_issues", "mcp__github__search_issues", "codex_apps / github__search_issues", target} {
		if op, _ := GitHubTool(name); op != "search_issues" {
			t.Errorf("did not recognize %q", name)
		}
	}
	for _, name := range []string{"other / github.search_issues", "github-backup / search_issues", "codex_apps / other.search_issues", "search_issues"} {
		if op, _ := GitHubTool(name); op != "" {
			t.Errorf("incorrectly attributed %q to GitHub", name)
		}
	}
}

func TestParseSemanticToolLegacyLabels(t *testing.T) {
	cases := []struct {
		kind       string
		label      string
		command    string
		wantAction ToolAction
		wantTarget string
	}{
		{"file", "read_file README.md", "", ToolActionRead, "README.md"},
		{"file", "Read internal/api/routes.go", "", ToolActionRead, "internal/api/routes.go"},
		{"edit", "edit_file readonly.go", "", ToolActionEdit, "readonly.go"},
		{"edit", "Created internal/middleware/rate_limit.go", "", ToolActionWrite, "internal/middleware/rate_limit.go"},
		{"edit", "Applying patch", "", ToolActionEdit, ""},
		{"command", "run_command gh issue view 810", "", ToolActionCommand, "gh issue view 810"},
		{"search", "Run /bin/zsh -lc \"git status --short\"", `/bin/zsh -lc "git status --short"`, ToolActionCommand, "git status --short"},
		{"command", "shell", "", ToolActionCommand, ""},
		{"search", "grep TODO · internal/ui", "", ToolActionSearch, "TODO · internal/ui"},
		{"search", "Searched for rate limit middleware", "", ToolActionSearch, "rate limit middleware"},
		{"subagent", "subagent · Codebase Researcher", "", ToolActionSubagent, "Codebase Researcher"},
		{"MCP github/list_issues", "MCP github/list_issues", "", ToolActionMCP, "github / list_issues"},
		{"plan", "update_steps Run update_steps", "", ToolActionPlan, ""},
		{"file", "Inspect example.json", "", ToolActionTool, "Inspect example.json"},
		{"file", "Synthetic command", "", ToolActionTool, "Synthetic command"},
	}

	for _, tc := range cases {
		got := ParseSemanticTool(tc.kind, tc.label, tc.command)
		if got.Action != tc.wantAction || got.Target != tc.wantTarget {
			t.Errorf("ParseSemanticTool(%q, %q, %q) = action=%q target=%q, want action=%q target=%q",
				tc.kind, tc.label, tc.command, got.Action, got.Target, tc.wantAction, tc.wantTarget)
		}
	}
}

func TestRelativizeToolTarget(t *testing.T) {
	wt := "/Users/example/code/mycode"
	home := "/Users/example"
	cases := []struct {
		target string
		want   string
	}{
		{"/Users/example/code/mycode/internal/ui/chat.go", "internal/ui/chat.go"},
		{"/Users/example/code/mycode/internal/ui/chat.go:1-200", "internal/ui/chat.go:1-200"},
		{"/Users/example/code/mycode", "."},
		{"TODO · /Users/example/code/mycode/internal/ui", "TODO · internal/ui"},
		{"/Users/example/notes/spec.md", "~/notes/spec.md"},
		{"internal/ui/chat.go", "internal/ui/chat.go"},
	}
	for _, tc := range cases {
		if got := RelativizeToolTarget(tc.target, wt, home); got != tc.want {
			t.Errorf("RelativizeToolTarget(%q) = %q, want %q", tc.target, got, tc.want)
		}
	}
}

func TestRecoverTruncatedPathFromDetail(t *testing.T) {
	trunc := "/Users/example/.worktrees/mycode/clear-inlet/internal/ui/…"
	detail := "Made 1 replacement in /Users/example/.worktrees/mycode/clear-inlet/internal/ui/chat.go starting at line 190 (+1/-1 lines)."
	want := "/Users/example/.worktrees/mycode/clear-inlet/internal/ui/chat.go"
	if got := RecoverTruncatedPath(trunc, detail); got != want {
		t.Fatalf("RecoverTruncatedPath = %q, want %q", got, want)
	}

	truncMid := "/Users/example/.worktrees/mycode/clear-inlet/internal/age…"
	detailMid := "Applied 3 edits (3 replacements) in /Users/example/.worktrees/mycode/clear-inlet/internal/agent/acp.go (+13/-43 lines)."
	wantMid := "/Users/example/.worktrees/mycode/clear-inlet/internal/agent/acp.go"
	if got := RecoverTruncatedPath(truncMid, detailMid); got != wantMid {
		t.Fatalf("RecoverTruncatedPath mid = %q, want %q", got, wantMid)
	}

	if got := RecoverTruncatedPath(trunc, "Showing lines 1-20 of 20\npackage mycodeui"); got != trunc {
		t.Fatalf("expected unrecoverable path to stay unchanged, got %q", got)
	}
}

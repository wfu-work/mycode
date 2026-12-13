package main

import (
	"io"
	"strings"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestLinearTrackerMentionsInspectorAndToolOutputRenderers(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	h := plugintest.StartPipeHarness(t, "mycode-linear-tracker", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, newTrackerPlugin())
	})

	// 1. @issue mention search & resolve.
	var searchResp sidecar.MentionSearchResponse
	if err := h.Call("composer.mention_search", sidecar.MentionSearchRequest{Prefix: "issue", Query: "JWT"}, &searchResp); err != nil {
		t.Fatalf("composer.mention_search: %v", err)
	}
	if len(searchResp.Items) != 1 || searchResp.Items[0].Token != "issue:ENG-142" {
		t.Fatalf("expected ENG-142 mention match, got %+v", searchResp.Items)
	}
	var resolveResp sidecar.MentionResolveResponse
	if err := h.Call("composer.mention_resolve", sidecar.MentionResolveRequest{Prefix: "issue", ID: "ENG-142"}, &resolveResp); err != nil {
		t.Fatalf("composer.mention_resolve: %v", err)
	}
	if !strings.Contains(resolveResp.ContextMarkdown, "single-flight mutex") {
		t.Fatalf("unexpected resolved context: %q", resolveResp.ContextMarkdown)
	}

	// 2. Right-hand Inspector UI compliance + InsertPrompt event.
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "inspector:issues", Kind: "inspector", PanelID: "issues"})
	var evResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{PluginID: "mycode-linear-tracker", ViewID: "inspector:issues", ActionID: "insert_issue:ENG-142"}, &evResp); err != nil {
		t.Fatalf("ui.handle_event: %v", err)
	}
	if !strings.Contains(evResp.InsertPrompt, "@issue:ENG-142") {
		t.Fatalf("expected InsertPrompt referencing ENG-142, got %+v", evResp)
	}

	// 3. Structured chat.tool_output.renderer: Go test report.
	goTestOut := `=== RUN   TestJWTPass
--- PASS: TestJWTPass (0.01s)
=== RUN   TestJWTRace
--- FAIL: TestJWTRace (0.03s)
FAIL`
	var testCard sidecar.ToolOutputRenderResponse
	if err := h.Call("chat.render_tool_output", sidecar.ToolOutputRenderRequest{
		ToolID: "t1", ToolName: "bash", Command: "go test ./...", Output: goTestOut,
	}, &testCard); err != nil {
		t.Fatalf("chat.render_tool_output go test: %v", err)
	}
	if !testCard.Handled || testCard.Title != "Test Report" || sdui.ValidateTree(testCard.Root) != nil {
		t.Fatalf("expected valid Test Report SDUI card, got %+v", testCard)
	}

	// 4. Structured chat.tool_output.renderer: SQL pipe table & JSON array.
	sqlOut := "id | email | role\n---+---+---\n1 | alice@acme.dev | admin\n2 | bob@acme.dev | dev\n(2 rows)"
	var sqlCard sidecar.ToolOutputRenderResponse
	if err := h.Call("chat.render_tool_output", sidecar.ToolOutputRenderRequest{
		ToolID: "t2", ToolName: "psql", Output: sqlOut,
	}, &sqlCard); err != nil {
		t.Fatalf("chat.render_tool_output sql: %v", err)
	}
	if !sqlCard.Handled || sqlCard.Title != "SQL Result Table" || sdui.ValidateTree(sqlCard.Root) != nil {
		t.Fatalf("expected valid SQL Result Table SDUI card, got %+v", sqlCard)
	}

	// Ordinary plain text must remain Handled=false (falls back to raw monospace).
	var rawCard sidecar.ToolOutputRenderResponse
	if err := h.Call("chat.render_tool_output", sidecar.ToolOutputRenderRequest{
		ToolID: "t3", ToolName: "bash", Output: "hello world",
	}, &rawCard); err != nil {
		t.Fatalf("chat.render_tool_output plain: %v", err)
	}
	if rawCard.Handled {
		t.Fatalf("expected plain stdout to return Handled=false")
	}
}

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type memKV struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemKV() *memKV { return &memKV{data: map[string][]byte{}} }

func (m *memKV) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[col+"|"+key]
	return v, 1, ok, nil
}

func (m *memKV) KVPut(_ context.Context, col, key string, val []byte, _ *int64, _ int64) (int64, error) {
	m.mu.Lock()
	m.data[col+"|"+key] = append([]byte(nil), val...)
	m.mu.Unlock()
	return 1, nil
}

func newTestTracker() *trackerPlugin {
	tp := newTrackerPlugin()
	tp.kv = newMemKV()
	return tp
}

func TestLinearTrackerMentionsInspectorAndToolOutputRenderers(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	h := plugintest.StartPipeHarness(t, "mycode-linear-tracker", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, newTestTracker())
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

	// 3. Structured chat.tool_output.renderer: Go test report & pytest report.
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

	pytestOut := "tests/test_auth.py::test_refresh PASSED\ntests/test_auth.py::test_expired FAILED\n"
	var pyCard sidecar.ToolOutputRenderResponse
	if err := h.Call("chat.render_tool_output", sidecar.ToolOutputRenderRequest{
		ToolID: "t1b", ToolName: "pytest", Output: pytestOut,
	}, &pyCard); err != nil {
		t.Fatalf("chat.render_tool_output pytest: %v", err)
	}
	if !pyCard.Handled || pyCard.Title != "Test Report" || sdui.ValidateTree(pyCard.Root) != nil {
		t.Fatalf("expected valid pytest Test Report card, got %+v", pyCard)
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

func TestLinearTrackerSettingsStudioTabsAndLocalCRUD(t *testing.T) {
	h := plugintest.StartPipeHarness(t, "mycode-linear-tracker", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, newTestTracker())
	})

	// Verify all 4 Settings tabs pass Arc SDUI compliance.
	for tabIdx := 0; tabIdx <= 3; tabIdx++ {
		var sw sdui.UIResponse
		if err := h.Call("ui.handle_event", sdui.UIEvent{
			PluginID:   "mycode-linear-tracker",
			ViewID:     "settings:tracker",
			ActionID:   "switch_tab",
			FormValues: map[string]any{"tr_active_tab": tabIdx},
		}, &sw); err != nil {
			t.Fatalf("switch_tab %d: %v", tabIdx, err)
		}
		if sw.Root == nil || sdui.ValidateTree(sw.Root) != nil {
			t.Fatalf("tab %d produced invalid SDUI tree: %+v", tabIdx, sw.Root)
		}
		plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:tracker", Kind: "settings"})
	}

	// Create a local issue and verify it immediately becomes quotable via @issue.
	var createResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-linear-tracker",
		ViewID:   "settings:tracker",
		ActionID: "create_local_ticket",
		FormValues: map[string]any{
			"tr_new_kind":  0,
			"tr_new_prio":  0,
			"tr_new_title": "Add OAuth PKCE verifier check",
			"tr_new_desc":  "Ensure S256 code_challenge is verified on token exchange.",
		},
	}, &createResp); err != nil {
		t.Fatalf("create_local_ticket: %v", err)
	}

	var searchResp sidecar.MentionSearchResponse
	if err := h.Call("composer.mention_search", sidecar.MentionSearchRequest{Prefix: "issue", Query: "PKCE"}, &searchResp); err != nil {
		t.Fatalf("mention_search local: %v", err)
	}
	if len(searchResp.Items) != 1 || searchResp.Items[0].Token != "issue:LOCAL-1" {
		t.Fatalf("expected LOCAL-1 local ticket in mention search, got %+v", searchResp.Items)
	}

	// Cycle status Todo -> In Progress and verify copy_mention returns @issue:LOCAL-1.
	var cycResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-linear-tracker",
		ViewID:   "settings:tracker",
		ActionID: "cycle_status:LOCAL-1",
	}, &cycResp); err != nil {
		t.Fatalf("cycle_status: %v", err)
	}
	var copyResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-linear-tracker",
		ViewID:   "settings:tracker",
		ActionID: "copy_mention:issue:LOCAL-1",
	}, &copyResp); err != nil {
		t.Fatalf("copy_mention: %v", err)
	}
	if copyResp.CopyText != "@issue:LOCAL-1" {
		t.Fatalf("expected CopyText=@issue:LOCAL-1, got %q", copyResp.CopyText)
	}

	// Delete local ticket and verify it disappears.
	var delResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-linear-tracker",
		ViewID:   "settings:tracker",
		ActionID: "delete_local:LOCAL-1",
	}, &delResp); err != nil {
		t.Fatalf("delete_local: %v", err)
	}
	searchResp = sidecar.MentionSearchResponse{}
	if err := h.Call("composer.mention_search", sidecar.MentionSearchRequest{Prefix: "issue", Query: "PKCE"}, &searchResp); err != nil {
		t.Fatalf("mention_search after delete: %v", err)
	}
	if len(searchResp.Items) != 0 {
		t.Fatalf("expected LOCAL-1 deleted, got %+v", searchResp.Items)
	}
}

func TestLinearTrackerRemoteSyncAndFeatureToggles(t *testing.T) {
	// Mock Linear GraphQL, GitHub REST, and GitLab REST v4 servers.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/graphql":
			if r.Header.Get("Authorization") != "lin_api_secret" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"viewer": map[string]any{"name": "Ada", "email": "ada@acme.dev"},
					"teams":  map[string]any{"nodes": []map[string]any{{"key": "CORE", "name": "Core"}}},
					"issues": map[string]any{
						"nodes": []map[string]any{
							{
								"identifier":    "CORE-77",
								"title":         "Optimize vector index compaction",
								"description":   "Reduce write amplification during background merges.",
								"url":           "https://linear.app/acme/issue/CORE-77",
								"priorityLabel": "High",
								"state":         map[string]any{"name": "In Progress"},
								"assignee":      map[string]any{"name": "ada"},
							},
						},
					},
				},
			})
		case r.URL.Path == "/repos/acme/mycode/issues":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"number":   201,
					"title":    "Support dark mode high-contrast palette",
					"state":    "open",
					"body":     "Add high-contrast border tokens.",
					"html_url": "https://github.com/acme/mycode/issues/201",
					"user":     map[string]any{"login": "grace"},
				},
				{
					"number":       205,
					"title":        "feat: streaming diff preview",
					"state":        "open",
					"body":         "Streams file patches incrementally.",
					"html_url":     "https://github.com/acme/mycode/pull/205",
					"user":         map[string]any{"login": "linus"},
					"pull_request": map[string]any{"url": "https://api.github.com/repos/acme/mycode/pulls/205"},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/api/v4/projects/") && strings.HasSuffix(r.URL.Path, "/issues"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"iid": 9, "title": "Fix GitLab webhook timeout", "state": "opened", "description": "Retry on 502."},
			})
		case strings.HasPrefix(r.URL.Path, "/api/v4/projects/") && strings.HasSuffix(r.URL.Path, "/merge_requests"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"iid": 14, "title": "chore: upgrade go 1.27", "state": "opened", "description": "Bump toolchain."},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tp := newTestTracker()
	tp.client = srv.Client()
	tp.endpoints = apiEndpoints{
		linearURL:     srv.URL + "/graphql",
		githubBaseURL: srv.URL,
		gitlabBaseURL: srv.URL + "/api/v4",
	}

	h := plugintest.StartPipeHarness(t, "mycode-linear-tracker", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, tp)
	})

	// 1. Sync Linear + GitHub + GitLab via UI save_and_sync events.
	for _, ev := range []sdui.UIEvent{
		{
			PluginID: "mycode-linear-tracker", ViewID: "settings:tracker", ActionID: "save_and_sync:linear",
			FormValues: map[string]any{"tr_token_linear": "lin_api_secret", "tr_target_linear": "CORE", "tr_en_linear": true},
		},
		{
			PluginID: "mycode-linear-tracker", ViewID: "settings:tracker", ActionID: "save_and_sync:github",
			FormValues: map[string]any{"tr_target_github": "acme/mycode", "tr_en_github": true},
		},
		{
			PluginID: "mycode-linear-tracker", ViewID: "settings:tracker", ActionID: "save_and_sync:gitlab",
			FormValues: map[string]any{"tr_target_gitlab": "acme/core", "tr_en_gitlab": true},
		},
	} {
		var resp sdui.UIResponse
		if err := h.Call("ui.handle_event", ev, &resp); err != nil {
			t.Fatalf("%s failed: %v", ev.ActionID, err)
		}
		if resp.Root == nil || sdui.ValidateTree(resp.Root) != nil {
			t.Fatalf("%s returned invalid SDUI tree", ev.ActionID)
		}
	}

	// Verify synced issues & PRs are searchable across all 3 platforms.
	var issuesResp sidecar.MentionSearchResponse
	if err := h.Call("composer.mention_search", sidecar.MentionSearchRequest{Prefix: "issue", Limit: 10}, &issuesResp); err != nil {
		t.Fatalf("search synced issues: %v", err)
	}
	if len(issuesResp.Items) != 3 {
		t.Fatalf("expected 3 synced issues (CORE-77, GH-201, GL-9), got %+v", issuesResp.Items)
	}

	var prsResp sidecar.MentionSearchResponse
	if err := h.Call("composer.mention_search", sidecar.MentionSearchRequest{Prefix: "pr", Limit: 10}, &prsResp); err != nil {
		t.Fatalf("search synced prs: %v", err)
	}
	if len(prsResp.Items) != 2 {
		t.Fatalf("expected 2 synced PR/MRs (205, !14), got %+v", prsResp.Items)
	}

	// 2. Toggle off RenderTestReports and EnablePRMention -> verify both take effect immediately.
	var featResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-linear-tracker",
		ViewID:   "settings:tracker",
		ActionID: "save_features",
		FormValues: map[string]any{
			"tr_feat_issue":   true,
			"tr_feat_pr":      false,
			"tr_prompt_style": 1,
			"tr_feat_tests":   false,
			"tr_feat_sql":     true,
			"tr_feat_json":    true,
		},
	}, &featResp); err != nil {
		t.Fatalf("save_features: %v", err)
	}

	prsResp = sidecar.MentionSearchResponse{}
	if err := h.Call("composer.mention_search", sidecar.MentionSearchRequest{Prefix: "pr", Limit: 10}, &prsResp); err != nil {
		t.Fatalf("search prs while disabled: %v", err)
	}
	if len(prsResp.Items) != 0 {
		t.Fatalf("expected 0 PR mentions when disabled, got %+v", prsResp.Items)
	}

	var disabledCard sidecar.ToolOutputRenderResponse
	if err := h.Call("chat.render_tool_output", sidecar.ToolOutputRenderRequest{
		ToolID: "t-dis", ToolName: "bash", Output: "--- PASS: TestOne (0.01s)\n",
	}, &disabledCard); err != nil {
		t.Fatalf("render_tool_output when disabled: %v", err)
	}
	if disabledCard.Handled {
		t.Fatalf("expected test report card disabled when RenderTestReports=false")
	}
}


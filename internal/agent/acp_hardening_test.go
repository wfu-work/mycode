package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCursorEffortOptionSkipsBooleanToggle(t *testing.T) {
	opts := []acpConfigOptionEntry{
		{ID: "thinking", Category: "thought_level", Type: "boolean"},
		{
			ID:       "effort",
			Category: "thought_level",
			Type:     "select",
			Options: []acpConfigSelectOption{
				{Value: "low", Name: "Low"},
				{Value: "high", Name: "High"},
			},
		},
	}
	if got := cursorEffortOption(opts); got.ID != "effort" {
		t.Fatalf("cursorEffortOption = %+v, want effort", got)
	}
	// A model with only a boolean thinking toggle must not be selected as a string effort option.
	onlyToggle := []acpConfigOptionEntry{
		{ID: "thinking", Category: "thought_level", Type: "boolean"},
	}
	if got := cursorEffortOption(onlyToggle); got.ID != "" {
		t.Fatalf("expected boolean toggle to be skipped, got %+v", got)
	}
}

func TestACPHasModelScansConfigOptions(t *testing.T) {
	res := acpSessionResult{
		ConfigOptions: []acpConfigOptionEntry{
			{
				ID:       "model",
				Category: "model",
				Options: []acpConfigSelectOption{
					{Value: "openai/gpt-5#high"},
					{ID: "gemini-4-neon-high"},
				},
			},
		},
	}
	if !acpHasModel(res, "openai/gpt-5#high") {
		t.Fatal("expected acpHasModel to match ConfigOptions value")
	}
	if !acpHasModel(res, "gemini-4-neon-high") {
		t.Fatal("expected acpHasModel to match ConfigOptions id")
	}
	if acpHasModel(res, "nonexistent") {
		t.Fatal("unexpected match for nonexistent model")
	}
}

func TestACPFileLinkWindowsDriveURI(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(tmp, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := acpFileLink(tmp, "C:/Users/demo/notes.txt")
	if link == nil {
		t.Fatal("expected non-nil resource_link")
	}
	uri, _ := link["uri"].(string)
	if uri != "file:///C:/Users/demo/notes.txt" {
		t.Fatalf("uri = %q, want file:///C:/Users/demo/notes.txt", uri)
	}
}

func TestACPStrictFallbacksAndCursorResumeEffort(t *testing.T) {
	workDir := t.TempDir()
	extraDir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	t.Run("initialize_elicitation_and_add_dirs_fallback", func(t *testing.T) {
		t.Setenv("MYCODE_TEST_ACP_HARDENING_HELPER", "1")
		t.Setenv("MYCODE_TEST_ACP_HARDENING_SCENARIO", "strict_fallbacks")

		var text strings.Builder
		h, err := startACP(
			context.Background(),
			exe,
			acpConfig{
				Label:        "strict-acp",
				ProviderName: "StrictACP",
				Args:         []string{"-test.run=^TestHelperACPHardeningServer$"},
				SendAddDirs:  true,
			},
			RunRequest{
				Provider:     ProviderKimi,
				WorktreePath: workDir,
				AddDirs:      []string{extraDir},
				Prompt:       "Run strict check",
			},
			func(ev Event) {
				if ev.Kind == EventError {
					t.Errorf("unexpected error: %s", ev.Err)
				}
				if ev.Kind == EventText {
					text.WriteString(ev.Text)
				}
			},
		)
		if err != nil {
			t.Fatalf("startACP: %v", err)
		}
		select {
		case <-h.Done():
		case <-time.After(10 * time.Second):
			h.Cancel()
			t.Fatal("timed out waiting for strict fallback turn")
		}
		if !strings.Contains(text.String(), "strict_fallback_ok") {
			t.Fatalf("expected strict_fallback_ok, got %q", text.String())
		}
	})

	t.Run("cursor_resume_falls_back_to_effort_config_id", func(t *testing.T) {
		t.Setenv("MYCODE_TEST_ACP_HARDENING_HELPER", "1")
		t.Setenv("MYCODE_TEST_ACP_HARDENING_SCENARIO", "cursor_resume_effort")

		var text strings.Builder
		h, err := startACP(
			context.Background(),
			exe,
			acpConfig{
				Label:        "cursor-acp",
				ProviderName: "Cursor",
				Args:         []string{"-test.run=^TestHelperACPHardeningServer$"},
			},
			RunRequest{
				Provider:     ProviderCursor,
				WorktreePath: workDir,
				SessionID:    "cursor-sess-1",
				Effort:       "high",
				Prompt:       "Continue",
			},
			func(ev Event) {
				if ev.Kind == EventError {
					t.Errorf("unexpected error: %s", ev.Err)
				}
				if ev.Kind == EventText {
					text.WriteString(ev.Text)
				}
			},
		)
		if err != nil {
			t.Fatalf("startACP: %v", err)
		}
		select {
		case <-h.Done():
		case <-time.After(10 * time.Second):
			h.Cancel()
			t.Fatal("timed out waiting for cursor resume effort turn")
		}
		if !strings.Contains(text.String(), "cursor_effort=high") {
			t.Fatalf("expected cursor_effort=high, got %q", text.String())
		}
	})

	t.Run("model_change_refreshes_config_options_for_all_providers", func(t *testing.T) {
		t.Setenv("MYCODE_TEST_ACP_HARDENING_HELPER", "1")
		t.Setenv("MYCODE_TEST_ACP_HARDENING_SCENARIO", "refresh_config_options")

		var text strings.Builder
		h, err := startACP(
			context.Background(),
			exe,
			acpConfig{
				Label:        "dsh-acp",
				ProviderName: "DSH",
				Args:         []string{"-test.run=^TestHelperACPHardeningServer$"},
			},
			RunRequest{
				Provider:     ProviderDSH,
				WorktreePath: workDir,
				Model:        "deepseek-v4-pro",
				Effort:       "max",
				Prompt:       "Think hard",
			},
			func(ev Event) {
				if ev.Kind == EventError {
					t.Errorf("unexpected error: %s", ev.Err)
				}
				if ev.Kind == EventText {
					text.WriteString(ev.Text)
				}
			},
		)
		if err != nil {
			t.Fatalf("startACP: %v", err)
		}
		select {
		case <-h.Done():
		case <-time.After(10 * time.Second):
			h.Cancel()
			t.Fatal("timed out waiting for refreshed config options turn")
		}
		if !strings.Contains(text.String(), "custom_effort_id=max") {
			t.Fatalf("expected custom_effort_id=max, got %q", text.String())
		}
	})
}

func TestHelperACPHardeningServer(t *testing.T) {
	if os.Getenv("MYCODE_TEST_ACP_HARDENING_HELPER") != "1" {
		return
	}
	scenario := os.Getenv("MYCODE_TEST_ACP_HARDENING_SCENARIO")
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	writeLine := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintln(os.Stdout, string(b))
	}

	var appliedEffort string
	var appliedCustomEffort string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var msg acpMessage
		if json.Unmarshal([]byte(line), &msg) != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			if scenario == "strict_fallbacks" {
				var p struct {
					ClientCapabilities map[string]any `json:"clientCapabilities"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				if _, hasElicit := p.ClientCapabilities["elicitation"]; hasElicit {
					writeLine(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"error":   map[string]any{"code": -32602, "message": "Unrecognized capability: elicitation"},
					})
					continue
				}
			}
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"protocolVersion": 1}})

		case "session/new":
			if scenario == "strict_fallbacks" {
				var p map[string]any
				_ = json.Unmarshal(msg.Params, &p)
				if _, hasAdd := p["additionalDirectories"]; hasAdd {
					writeLine(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"error":   map[string]any{"code": -32602, "message": "Unrecognized key: additionalDirectories"},
					})
					continue
				}
			}
			res := map[string]any{"sessionId": "hardening-sess-1"}
			if scenario == "refresh_config_options" {
				res["configOptions"] = []map[string]any{
					{
						"id":       "model",
						"category": "model",
						"options":  []map[string]any{{"value": "deepseek-v4-pro"}},
					},
				}
			}
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": res})

		case "session/resume":
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"error":   map[string]any{"code": -32601, "message": "method not found"},
			})

		case "session/load":
			// Standard ACP session/load returns empty object without configOptions.
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})

		case "session/set_config_option":
			var p struct {
				ConfigID string `json:"configId"`
				Value    string `json:"value"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if scenario == "cursor_resume_effort" {
				if p.ConfigID != "effort" {
					writeLine(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"error":   map[string]any{"code": -32602, "message": "unknown configId: " + p.ConfigID},
					})
					continue
				}
				appliedEffort = p.Value
				writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
				continue
			}
			if scenario == "refresh_config_options" {
				if p.ConfigID == "model" {
					writeLine(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result": map[string]any{
							"configOptions": []map[string]any{
								{
									"id":       "model",
									"category": "model",
									"options":  []map[string]any{{"value": "deepseek-v4-pro"}},
								},
								{
									"id":       "thinking_budget",
									"category": "thought_level",
									"options":  []map[string]any{{"value": "low"}, {"value": "max"}},
								},
							},
						},
					})
					continue
				}
				if p.ConfigID == "thinking_budget" {
					appliedCustomEffort = p.Value
					writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
					continue
				}
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"error":   map[string]any{"code": -32602, "message": "unexpected configId: " + p.ConfigID},
				})
				continue
			}
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})

		case "session/prompt":
			reply := "strict_fallback_ok"
			if scenario == "cursor_resume_effort" {
				reply = "cursor_effort=" + appliedEffort
			} else if scenario == "refresh_config_options" {
				reply = "custom_effort_id=" + appliedCustomEffort
			}
			writeLine(map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": "hardening-sess-1",
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": reply},
					},
				},
			})
			writeLine(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
		}
	}
	os.Exit(0)
}

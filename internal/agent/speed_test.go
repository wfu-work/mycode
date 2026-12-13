package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestClaudeSpeed(t *testing.T) {
	for tier, want := range map[string]string{"": "", "default": "false", "fast": "true"} {
		req := RunRequest{Provider: ProviderClaude, ServiceTier: tier, SessionID: "mock-session"}
		for _, args := range [][]string{buildClaudeStreamArgs(req), buildClaudeArgs(req)} {
			i := slices.Index(args, "--settings")
			if want == "" && i != -1 || want != "" && (i < 0 || args[i+1] != `{"fastMode":`+want+"}") {
				t.Fatalf("tier %q: %v", tier, args)
			}
		}
		req.HookURL = "http://example.test/hook"
		spec, err := BuildInteractiveCommand(req, false)
		if err != nil || strings.Count(strings.Join(spec.Command, " "), "--settings") != 1 {
			t.Fatalf("interactive: %v %v", spec, err)
		}
		var settings map[string]json.RawMessage
		if json.Unmarshal([]byte(spec.Command[len(spec.Command)-1]), &settings) != nil || settings["hooks"] == nil || string(settings["fastMode"]) != want {
			t.Fatalf("settings: %v", spec.Command)
		}
	}
}

func TestClaudeSpeedDiscovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test executable")
	}
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	bin := filepath.Join(dir, "mock-cli")
	script := `#!/bin/sh
read -r line
case "$line" in *list_models*) ;; *) exit 1 ;; esac
echo '{"type":"control_response","response":{"subtype":"success","response":{"models":[{"value":"default","resolvedModel":"mock-a"},{"value":"mock-alias","resolvedModel":"mock-a","supportsFastMode":true},{"value":"mock-b","supportsFastMode":false}]}}}'
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"availableModels":["mock-a","mock-b"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	models, err := FetchWorkspaceModels(t.Context(), ProviderClaude, bin, dir)
	if err != nil || len(models) != 3 || len(models[0].ServiceTiers) != 2 || len(models[1].ServiceTiers) != 2 || len(models[2].ServiceTiers) != 0 {
		t.Fatalf("models: %+v %v", models, err)
	}
}

func TestCodexSpeed(t *testing.T) {
	for _, tier := range []string{"", "default", "priority", "fast", "ultrafast"} {
		req := RunRequest{Provider: ProviderCodex, ServiceTier: tier, Prompt: "mock"}
		_, params := codexSlashTurn(req, "mock", nil, map[string]any{})
		if v, ok := params["serviceTier"]; ok != (tier != "") || ok && v != tier {
			t.Fatalf("tier %q: %v", tier, params)
		}
		spec, err := BuildInteractiveCommand(req, false)
		if err != nil || strings.Contains(spec.Display, "service_tier=") != (tier != "") {
			t.Fatalf("command %q: %v %v", tier, spec, err)
		}
	}
	legacy := codexServiceTiers(nil, []string{"fast", "fast"})
	if len(legacy) != 2 || legacy[0].ID != "default" || legacy[1].ID != "fast" || len(codexServiceTiers(nil, nil)) != 0 {
		t.Fatalf("legacy tiers: %+v", legacy)
	}
}

func TestHermesSpeed(t *testing.T) {
	session := acpSessionResult{SessionID: "mock"}
	var calls []string
	rpc := func(_ context.Context, method string, raw any) (acpMessage, error) {
		params := raw.(map[string]any)
		if method != "session/set_config_option" {
			t.Fatal(method)
		}
		calls = append(calls, params["configId"].(string)+"="+params["value"].(string))
		return acpMessage{Result: json.RawMessage(`{"configOptions":[{"id":"service_tier","currentValue":"normal","options":[{"value":"normal"},{"value":"fast"},{"value":"fast"}]}]}`)}, nil
	}
	session.ConfigOptions = []acpConfigOptionEntry{{ID: "model", Category: "model"}}
	req := RunRequest{Provider: ProviderHermes, Model: "mock-a", ServiceTier: "fast"}
	if err := configureACPSession(t.Context(), rpc, &session, "mock", "", req); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []string{"model=mock-a", "service_tier=fast"}) {
		t.Fatal(calls)
	}
	cfg := session.configEvent(ProviderHermes).SessionConfig
	if len(cfg.ServiceTiers) != 2 || cfg.CurrentTier != "normal" {
		t.Fatalf("%+v", cfg)
	}
	req.Model = ""
	req.ServiceTier = "stale"
	if err := configureACPSession(t.Context(), rpc, &session, "mock", "", req); err != nil || len(calls) != 2 {
		t.Fatalf("unsupported speed %v %v", calls, err)
	}
}

package main

import (
	"strings"
	"testing"
)

func TestEvaluateHookDestructiveAndSecrets(t *testing.T) {
	cfg := defaultGuardConfig()

	t.Run("blocks destructive shell commands", func(t *testing.T) {
		for _, cmd := range []string{
			"rm -rf /",
			"rm -fr /*",
			"git push origin main --force",
			"mkfs.ext4 /dev/sda1",
			"psql -c 'DROP TABLE users;'",
		} {
			dec := EvaluateHook(HookRequest{
				Stage:       "pre_tool_use",
				ToolName:    "bash",
				ToolCommand: cmd,
			}, cfg)
			if dec.Allow {
				t.Fatalf("expected %q to be blocked", cmd)
			}
			if !strings.HasPrefix(dec.BlockCode, "destructive_command:") {
				t.Fatalf("unexpected block code %q for %q", dec.BlockCode, cmd)
			}
		}
	})

	t.Run("allows safe scoped rm command", func(t *testing.T) {
		dec := EvaluateHook(HookRequest{
			Stage:       "pre_tool_use",
			ToolName:    "bash",
			ToolCommand: "rm -rf ./dist/cache",
		}, cfg)
		if !dec.Allow {
			t.Fatalf("expected scoped rm to be allowed, got blocked: %s", dec.BlockReason)
		}
	})

	t.Run("blocks secrets in commands and prompts", func(t *testing.T) {
		awsKey := "AKIA1234567890ABCDEF"
		decCmd := EvaluateHook(HookRequest{
			Stage:       "pre_tool_use",
			ToolName:    "bash",
			ToolCommand: "export AWS_ACCESS_KEY_ID=" + awsKey,
		}, cfg)
		if decCmd.Allow || !strings.HasPrefix(decCmd.BlockCode, "secret_leak:") {
			t.Fatalf("expected secret command block, got %+v", decCmd)
		}

		decPrompt := EvaluateHook(HookRequest{
			Stage:  "pre_prompt",
			Prompt: "Please inspect this key:\n-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA",
		}, cfg)
		if decPrompt.Allow || !strings.HasPrefix(decPrompt.BlockCode, "prompt_secret_leak:") {
			t.Fatalf("expected secret prompt block, got %+v", decPrompt)
		}
	})

	t.Run("annotates elevated risk without blocking", func(t *testing.T) {
		dec := EvaluateHook(HookRequest{
			Stage:       "pre_tool_use",
			ToolName:    "bash",
			ToolCommand: "git reset --hard HEAD~1",
		}, cfg)
		if !dec.Allow {
			t.Fatalf("expected annotation-only decision, got blocked: %s", dec.BlockReason)
		}
		if len(dec.Annotations) == 0 || !strings.Contains(dec.Annotations[0], "git reset --hard") {
			t.Fatalf("expected risk annotation, got %+v", dec.Annotations)
		}
	})

	t.Run("applies custom deny patterns from config", func(t *testing.T) {
		customCfg := parseGuardConfig(map[string]any{
			"block_destructive":    false,
			"block_secrets":        true,
			"custom_deny_patterns": "prod-cluster, delete-all",
		})
		dec := EvaluateHook(HookRequest{
			Stage:       "pre_tool_use",
			ToolCommand: "kubectl apply -f deploy.yaml --context PROD-CLUSTER",
		}, customCfg)
		if dec.Allow || dec.BlockCode != "custom_policy" {
			t.Fatalf("expected custom_policy block, got %+v", dec)
		}
	})
}

func TestRenderUIViewAndDryRunEvent(t *testing.T) {
	cfg := defaultGuardConfig()

	slot := RenderUIView(ViewRequest{Kind: "slot", SlotID: "sidebar.footer.widgets"}, cfg)
	if slot.Root == nil || slot.Root.Kind != "row" {
		t.Fatalf("expected sidebar slot row, got %+v", slot.Root)
	}

	page := RenderUIView(ViewRequest{Kind: "page", Route: "guard"}, cfg)
	if page.Root == nil || page.Root.ID != "tool-guard-root" {
		t.Fatalf("expected guard page root, got %+v", page.Root)
	}

	evResp := HandleUIEvent(UIEvent{
		PluginID:   "mycode-tool-guard",
		ViewID:     "page:guard",
		ActionID:   "evaluate_sample",
		FormValues: map[string]any{"test_command": "rm -rf /"},
	}, cfg)
	if len(evResp.Deltas) != 1 || evResp.Deltas[0].TargetNodeID != "test-result-box" {
		t.Fatalf("expected test-result-box delta, got %+v", evResp)
	}
	if evResp.Toast == nil || evResp.Toast.Tone != "danger" {
		t.Fatalf("expected danger toast, got %+v", evResp.Toast)
	}
}

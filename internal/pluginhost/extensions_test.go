package pluginhost

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost/signing"
)

func TestPhase5EcosystemSidecarsMentionsToolRenderersAndCommands(t *testing.T) {
	ctx := context.Background()
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}

	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir:          t.TempDir(),
		Role:             plugin.RoleDesktop,
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
		ReadinessTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Compile & install all 3 real Phase 5 ecosystem sidecar plugins!
	for _, dir := range []string{"notify-bots", "linear-tracker", "mcp-hub"} {
		raw, _, _ := packOfficialPluginDir(t, dir, priv)
		pl, err := mgr.InstallFromArchive(ctx, bytes.NewReader(raw), InstallOptions{Source: "official", Enable: true})
		if err != nil {
			t.Fatalf("install %s: %v", dir, err)
		}
		if !pl.Verified {
			t.Fatalf("expected %s verified=true", dir)
		}
	}

	// 1. MentionProviders: doc, issue, pr.
	mp := mgr.MentionProviders()
	if len(mp) != 3 {
		t.Fatalf("expected 3 mention providers (doc, issue, pr), got %+v", mp)
	}

	// SearchMentions -> linear-tracker returns ENG-142.
	items, err := mgr.SearchMentions(ctx, plugin.MentionSearchRequest{Prefix: "issue", Query: "JWT"})
	if err != nil {
		t.Fatalf("SearchMentions: %v", err)
	}
	if len(items) != 1 || items[0].Token != "issue:ENG-142" || items[0].PluginID != "mycode-linear-tracker" {
		t.Fatalf("expected ENG-142 mention from mycode-linear-tracker, got %+v", items)
	}

	// ResolveMention -> full Markdown context.
	resolved, err := mgr.ResolveMention(ctx, "mycode-linear-tracker", plugin.MentionResolveRequest{Prefix: "issue", ID: "ENG-142"})
	if err != nil || !strings.Contains(resolved.ContextMarkdown, "single-flight mutex") {
		t.Fatalf("unexpected ResolveMention: (%+v, %v)", resolved, err)
	}

	// 2. RenderToolOutput -> Go test report & SQL table rendered natively via Arc SDUI.
	goTestOut := "=== RUN   TestPass\n--- PASS: TestPass (0.01s)\n=== RUN   TestFail\n--- FAIL: TestFail (0.02s)\nFAIL"
	pid, card, ok := mgr.RenderToolOutput(ctx, plugin.ToolOutputRenderRequest{
		ToolID: "tool-1", ToolName: "bash", Command: "go test ./...", Output: goTestOut,
	})
	if !ok || pid != "mycode-linear-tracker" || card == nil || card.Title != "Test Report" || card.Root == nil {
		t.Fatalf("expected Test Report SDUI card, got pid=%q ok=%v card=%+v", pid, ok, card)
	}

	sqlOut := "id | name\n---+---\n1 | alice\n2 | bob"
	pidSQL, sqlCard, okSQL := mgr.RenderToolOutput(ctx, plugin.ToolOutputRenderRequest{
		ToolID: "tool-2", ToolName: "psql", Output: sqlOut,
	})
	if !okSQL || pidSQL != "mycode-linear-tracker" || sqlCard == nil || sqlCard.Title != "SQL Result Table" {
		t.Fatalf("expected SQL Result Table SDUI card, got pid=%q ok=%v card=%+v", pidSQL, okSQL, sqlCard)
	}

	// 3. ComposerCommands & InvokeComposerCommand (/mcp -> OpenPluginTab).
	cmds := mgr.ComposerCommands()
	if len(cmds) != 1 || cmds[0].Spec.Name != "mcp" {
		t.Fatalf("expected 1 composer command /mcp, got %+v", cmds)
	}
	cmdResp, err := mgr.InvokeComposerCommand(ctx, "mycode-mcp-hub", plugin.ComposerCommandInvokeRequest{Name: "mcp"})
	if err != nil || !cmdResp.Handled || cmdResp.OpenPluginTab == nil || cmdResp.OpenPluginTab.Route != "hub" {
		t.Fatalf("unexpected /mcp command response: (%+v, %v)", cmdResp, err)
	}

	// 4. SafeMode bypasses all mention providers, tool renderers, and composer commands.
	if err := mgr.SetSafeMode(ctx, true); err != nil {
		t.Fatalf("SetSafeMode: %v", err)
	}
	if len(mgr.MentionProviders()) != 0 || len(mgr.ToolOutputRenderers()) != 0 || len(mgr.ComposerCommands()) != 0 {
		t.Fatal("expected SafeMode to bypass all Phase 5 extension points")
	}
}

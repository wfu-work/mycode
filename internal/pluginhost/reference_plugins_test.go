package pluginhost

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost/signing"
)

func buildToolGuardWasmArchive(t *testing.T, priv ed25519.PrivateKey) []byte {
	t.Helper()
	pluginDir := filepath.Join("..", "..", "plugins", "tool-guard-wasm")
	rawManifest, err := os.ReadFile(filepath.Join(pluginDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read tool-guard manifest.json: %v", err)
	}
	var mf plugin.Manifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		t.Fatalf("unmarshal tool-guard manifest: %v", err)
	}

	outPath := filepath.Join(t.TempDir(), "tool-guard.wasm")
	cmd := exec.Command("go", "build", "-buildmode=c-shared", "-ldflags=-s -w", "-o", outPath, ".")
	cmd.Dir = pluginDir
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build tool-guard.wasm: %v\n%s", err, string(out))
	}
	wasmBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read built tool-guard.wasm: %v", err)
	}
	files := []signing.PackageFile{
		{Name: mf.Entrypoint, Data: wasmBytes, Mode: 0o644},
	}
	if len(priv) > 0 {
		if err := signing.SignPackage(&mf, files, priv); err != nil {
			t.Fatalf("sign tool-guard package: %v", err)
		}
	}
	archiveBytes, _, err := signing.BuildArchiveBytes(mf, files)
	if err != nil {
		t.Fatalf("build tool-guard .mcpkg: %v", err)
	}
	return archiveBytes
}

func buildUICustomizeArchive(t *testing.T, priv ed25519.PrivateKey) []byte {
	t.Helper()
	mf := plugin.Manifest{
		ID:          "mycode-ui-customize",
		Name:        sdui.LocalizedText{"en": "UI Customize", "zh-Hans": "界面定制"},
		Version:     "0.1.0",
		Description: sdui.LocalizedText{"en": "Declarative ui_patch reference fixture"},
		Author:      "MyCode Official",
		Runtime:     plugin.RuntimeUIPatch,
		Permissions: []plugin.Permission{plugin.PermUIPatch, plugin.PermUITheme},
		Patches: []sdui.UIPatch{
			{
				ID:       "rename-projects",
				Target:   "v1:sidebar:sections",
				Op:       sdui.PatchRenameItem,
				Priority: 10,
				Enabled:  true,
				ItemID:   "projects",
				Label:    sdui.LocalizedText{"en": "Workspaces", "zh-Hans": "工作空间"},
			},
			{
				ID:       "hide-chats",
				Target:   "v1:sidebar:sections",
				Op:       sdui.PatchHideItem,
				Priority: 20,
				Enabled:  true,
				ItemID:   "chats",
			},
			{
				ID:       "brand-theme",
				Target:   "v1:theme:brand",
				Op:       sdui.PatchOverrideTheme,
				Priority: 30,
				Enabled:  true,
				Theme: &sdui.ThemeOverride{
					AppName:     "MyCode Studio",
					AccentLight: "#0066CC",
					AccentDark:  "#58A6FF",
					FooterText:  "MyCode Studio",
				},
			},
		},
	}
	if len(priv) > 0 {
		if err := signing.SignManifest(&mf, priv); err != nil {
			t.Fatalf("sign ui-customize manifest: %v", err)
		}
	}
	archiveBytes, _, err := signing.BuildArchiveBytes(mf, nil)
	if err != nil {
		t.Fatalf("build ui-customize .mcpkg: %v", err)
	}
	return archiveBytes
}

func TestReferencePluginsToolGuardWasmAndUICustomize(t *testing.T) {
	ctx := context.Background()
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}

	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir:          t.TempDir(),
		Role:             plugin.RoleDesktop,
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// 1. Install real compiled L1 Wasm Tool Guard plugin inside 32 MiB wazero sandbox.
	guardPkg := buildToolGuardWasmArchive(t, priv)
	guardPl, err := mgr.InstallFromArchive(ctx, bytes.NewReader(guardPkg), InstallOptions{Source: "official", Enable: true})
	if err != nil {
		t.Fatalf("install tool-guard-wasm: %v", err)
	}
	if !guardPl.Verified || guardPl.State != plugin.StateRunning {
		t.Fatalf("expected verified running tool-guard, got verified=%v state=%s", guardPl.Verified, guardPl.State)
	}

	// Verify pre_tool_use blocks destructive command via real Wasm execution.
	dec, err := mgr.EvaluateHooks(ctx, plugin.HookRequest{
		Stage:       plugin.HookPreToolUse,
		ToolName:    "bash",
		ToolCommand: "rm -rf /",
	})
	if err != nil {
		t.Fatalf("EvaluateHooks destructive: %v", err)
	}
	if dec.Allow || !strings.HasPrefix(dec.BlockCode, "destructive_command:") {
		t.Fatalf("expected Wasm Tool Guard to block rm -rf /, got %+v", dec)
	}

	// Verify pre_tool_use annotates elevated risk while returning Allow=true.
	decRisk, err := mgr.EvaluateHooks(ctx, plugin.HookRequest{
		Stage:       plugin.HookPreToolUse,
		ToolName:    "bash",
		ToolCommand: "git reset --hard HEAD~1",
	})
	if err != nil {
		t.Fatalf("EvaluateHooks risk: %v", err)
	}
	if !decRisk.Allow || len(decRisk.Annotations) == 0 {
		t.Fatalf("expected Wasm Tool Guard risk annotation, got %+v", decRisk)
	}

	// Verify host_config_get works live inside Wasm guest.
	if err := mgr.UpdateConfig(ctx, "mycode-tool-guard", map[string]any{
		"block_destructive":    true,
		"block_secrets":        true,
		"custom_deny_patterns": "deploy-prod-db",
	}); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	decCustom, err := mgr.EvaluateHooks(ctx, plugin.HookRequest{
		Stage:  plugin.HookPrePrompt,
		Prompt: "Run deploy-prod-db migration now",
	})
	if err != nil {
		t.Fatalf("EvaluateHooks custom prompt: %v", err)
	}
	if decCustom.Allow || decCustom.BlockCode != "custom_policy" {
		t.Fatalf("expected custom_policy block from Wasm host_config_get, got %+v", decCustom)
	}

	// Verify Wasm Arc SDUI rendering (page + slot) and interactive dry-run event delta.
	pageResp, err := mgr.RenderPage(ctx, "mycode-tool-guard", "guard")
	if err != nil {
		t.Fatalf("RenderPage tool-guard: %v", err)
	}
	if pageResp.Root == nil || pageResp.Root.ID != "tool-guard-root" {
		t.Fatalf("unexpected tool-guard page root: %+v", pageResp.Root)
	}
	evResp, err := mgr.DispatchUIEvent(ctx, sdui.UIEvent{
		PluginID:   "mycode-tool-guard",
		ViewID:     "page:guard",
		ActionID:   "evaluate_sample",
		FormValues: map[string]any{"test_command": "git push origin main --force"},
	})
	if err != nil {
		t.Fatalf("DispatchUIEvent tool-guard: %v", err)
	}
	if len(evResp.Deltas) != 1 || evResp.Toast == nil || evResp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger delta+toast from Wasm guest, got %+v", evResp)
	}

	// 2. Install declarative zero-binary ui-customize plugin.
	uiPkg := buildUICustomizeArchive(t, priv)
	uiPl, err := mgr.InstallFromArchive(ctx, bytes.NewReader(uiPkg), InstallOptions{Source: "official", Enable: true})
	if err != nil {
		t.Fatalf("install ui-customize: %v", err)
	}
	if !uiPl.Verified || uiPl.Manifest.Runtime != plugin.RuntimeUIPatch {
		t.Fatalf("unexpected ui-customize state: %+v", uiPl)
	}

	bundle, err := mgr.BuildUIManifest(ctx, true)
	if err != nil {
		t.Fatalf("BuildUIManifest: %v", err)
	}
	if len(bundle.Pages) != 1 || bundle.Pages[0].PluginID != "mycode-tool-guard" {
		t.Fatalf("expected 1 tool-guard page, got %+v", bundle.Pages)
	}
	if len(bundle.Settings) != 1 || bundle.Settings[0].PluginID != "mycode-tool-guard" {
		t.Fatalf("expected 1 tool-guard settings tab, got %+v", bundle.Settings)
	}
	if len(bundle.Slots) != 1 || bundle.Slots[0].SlotID != sdui.SlotSidebarFooterWidgets {
		t.Fatalf("expected 1 sidebar footer slot from tool-guard, got %+v", bundle.Slots)
	}
	if len(bundle.Patches) != 3 {
		t.Fatalf("expected 3 patches from ui-customize, got %d", len(bundle.Patches))
	}
	if bundle.Theme == nil || bundle.Theme.AppName != "MyCode Studio" {
		t.Fatalf("expected merged ThemeOverride MyCode Studio, got %+v", bundle.Theme)
	}

	// Verify SafeMode immediately zeroes UI slots/patches/theme.
	if err := mgr.SetSafeMode(ctx, true); err != nil {
		t.Fatalf("SetSafeMode: %v", err)
	}
	safeBundle, err := mgr.BuildUIManifest(ctx, true)
	if err != nil {
		t.Fatalf("BuildUIManifest safe mode: %v", err)
	}
	if len(safeBundle.Patches) != 0 || len(safeBundle.Slots) != 0 || safeBundle.Theme != nil {
		t.Fatalf("expected SafeMode to clear UI extensions, got %+v", safeBundle)
	}
}

package pluginhost

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost/sidecar"
	"mycode/internal/pluginhost/signing"
)

// TestManagerSidecarHelper provides a deterministic in-binary sidecar executable for Manager tests.
func TestManagerSidecarHelper(t *testing.T) {
	if os.Getenv("MYCODE_MGR_HELPER") != "1" {
		return
	}
	if os.Getenv("MYCODE_MGR_FAIL_HEALTH") == "1" {
		os.Exit(42)
	}
	sc := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for sc.Scan() {
		var msg sidecar.RPCMessage
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		switch msg.Method {
		case "plugin.init", "plugin.health":
			_ = enc.Encode(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"ok":true}`)})
		case "plugin.shutdown":
			os.Exit(0)
		case "workspace.hook":
			var req plugin.HookRequest
			_ = json.Unmarshal(msg.Params, &req)
			dec := plugin.HookDecision{Allow: true, Annotations: []string{"sidecar-ok"}}
			if strings.Contains(req.ToolCommand, "rm -rf /") {
				dec = plugin.HookDecision{Allow: false, BlockCode: "DANGER", BlockReason: "blocked dangerous rm"}
			}
			b, _ := json.Marshal(dec)
			_ = enc.Encode(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: b})
		case "ui.render_view":
			resp := sdui.UIResponse{
				Root: &sdui.UINode{
					ID:    "sidecar-root",
					Kind:  sdui.NodeCard,
					Props: map[string]any{"title": "From Sidecar"},
				},
			}
			b, _ := json.Marshal(resp)
			_ = enc.Encode(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: b})
		default:
			_ = enc.Encode(sidecar.RPCMessage{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Error:   &sidecar.RPCError{Code: sidecar.CodeMethodNotFound, Message: "unknown"},
			})
		}
	}
	os.Exit(0)
}

func makeSignedSidecarArchive(t *testing.T, version string, priv []byte) []byte {
	t.Helper()
	mf := plugin.Manifest{
		ID:          "demo-guard",
		Name:        sdui.LocalizedText{"en": "Demo Guard"},
		Version:     version,
		Runtime:     plugin.RuntimeSidecar,
		Entrypoint:  "demo-guard-bin",
		Permissions: []plugin.Permission{plugin.PermWorkspaceHook, plugin.PermUISlot, plugin.PermKVStorage},
		Hooks:       []plugin.HookStage{plugin.HookPreToolUse},
		Pages:       []sdui.PageDeclaration{{ID: "main", Route: "main", Title: sdui.LocalizedText{"en": "Guard"}}},
		Slots:       []sdui.SlotDeclaration{{SlotID: sdui.SlotSidebarFooterWidgets, Priority: 10}},
	}
	files := []signing.PackageFile{
		{Name: "demo-guard-bin", Data: []byte("#!/bin/sh\n"), Mode: 0o755},
	}
	if len(priv) > 0 {
		if err := signing.SignPackage(&mf, files, priv); err != nil {
			t.Fatalf("sign package: %v", err)
		}
	}
	raw, _, err := signing.BuildArchiveBytes(mf, files)
	if err != nil {
		t.Fatalf("build archive: %v", err)
	}
	return raw
}

func TestManagerInstallUpgradeAutoRollbackAndSafeMode(t *testing.T) {
	ctx := context.Background()
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}

	var failV2 atomic.Bool
	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir:          t.TempDir(),
		Role:             plugin.RoleDesktop,
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
		ReadinessTimeout: 2 * time.Second,
		SidecarCmdOverride: func(pl plugin.InstalledPlugin, _ string) (string, []string, []string) {
			env := []string{"MYCODE_MGR_HELPER=1"}
			if pl.CurrentVersion == "2.0.0" && failV2.Load() {
				env = append(env, "MYCODE_MGR_FAIL_HEALTH=1")
			}
			return os.Args[0], []string{"-test.run=^TestManagerSidecarHelper$"}, env
		},
	})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	defer mgr.Close(ctx)
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("start manager: %v", err)
	}

	// Unsigned archive rejected when RequireSignature=true.
	unsigned := makeSignedSidecarArchive(t, "1.0.0", nil)
	if _, err := mgr.InstallFromArchive(ctx, bytes.NewReader(unsigned), InstallOptions{Enable: true}); !errors.Is(err, ErrSignatureRequired) {
		t.Fatalf("expected ErrSignatureRequired, got %v", err)
	}

	// Install signed v1.0.0.
	v1 := makeSignedSidecarArchive(t, "1.0.0", priv)
	inst, err := mgr.InstallFromArchive(ctx, bytes.NewReader(v1), InstallOptions{Enable: true})
	if err != nil {
		t.Fatalf("install v1: %v", err)
	}
	if !inst.Verified || inst.State != plugin.StateRunning {
		t.Fatalf("expected verified running v1, got %+v", inst)
	}

	// Evaluate hook -> blocks dangerous command.
	dec, err := mgr.EvaluateHooks(ctx, plugin.HookRequest{Stage: plugin.HookPreToolUse, ToolCommand: "rm -rf /"})
	if err != nil || dec.Allow || dec.BlockCode != "DANGER" {
		t.Fatalf("expected DANGER block, got (%+v, %v)", dec, err)
	}

	// SDUI Manifest renders slot & page, and blocks protected surfaces.
	bundle, err := mgr.BuildUIManifest(ctx, true)
	if err != nil || len(bundle.Pages) != 1 || len(bundle.Slots) != 1 {
		t.Fatalf("unexpected UI bundle: (%+v, %v)", bundle, err)
	}
	if _, err := mgr.RenderPage(ctx, "demo-guard", "security:approval_gate"); !errors.Is(err, plugin.ErrPermissionDenied) {
		t.Fatalf("expected protected surface denied, got %v", err)
	}

	// Upgrade to failing v2.0.0 -> must automatically roll back to v1.0.0 and stay running!
	failV2.Store(true)
	v2 := makeSignedSidecarArchive(t, "2.0.0", priv)
	if _, err := mgr.Upgrade(ctx, "demo-guard", bytes.NewReader(v2), InstallOptions{}); !errors.Is(err, ErrUpgradeRolledBack) {
		t.Fatalf("expected ErrUpgradeRolledBack, got %v", err)
	}
	cur, err := mgr.Get(ctx, "demo-guard")
	if err != nil || cur.CurrentVersion != "1.0.0" || cur.State != plugin.StateRunning {
		t.Fatalf("expected automatic rollback to running 1.0.0, got (%+v, %v)", cur, err)
	}

	// Safe Mode bypasses hooks and empties UI manifest.
	if err := mgr.SetSafeMode(ctx, true); err != nil {
		t.Fatalf("enable safe mode: %v", err)
	}
	dec, err = mgr.EvaluateHooks(ctx, plugin.HookRequest{Stage: plugin.HookPreToolUse, ToolCommand: "rm -rf /"})
	if err != nil || !dec.Allow {
		t.Fatalf("safe mode should bypass hook, got (%+v, %v)", dec, err)
	}
	bundle, err = mgr.BuildUIManifest(ctx, true)
	if err != nil || len(bundle.Pages) != 0 || len(bundle.Slots) != 0 {
		t.Fatalf("safe mode should return empty UI bundle, got (%+v, %v)", bundle, err)
	}
}

func TestManagerWorkspaceFileConfinementAndHostRoles(t *testing.T) {
	ctx := context.Background()
	parent := t.TempDir()
	repoDir := filepath.Join(parent, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello repo"), 0o644); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(parent, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(secretFile, filepath.Join(repoDir, "leak.txt"))

	// RoleBackgroundWorker: lazy sidecars & no cron!
	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleBackgroundWorker,
		WorkspaceProvider: func(context.Context) (*plugin.WorkspaceSnapshot, error) {
			return &plugin.WorkspaceSnapshot{
				Repos: []plugin.RepoSummary{{ID: "r1", Name: "repo", Path: repoDir}},
			}, nil
		},
		SidecarCmdOverride: func(plugin.InstalledPlugin, string) (string, []string, []string) {
			return os.Args[0], []string{"-test.run=^TestManagerSidecarHelper$"}, []string{"MYCODE_MGR_HELPER=1"}
		},
	})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	defer mgr.Close(ctx)

	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 "reader",
		Enabled:            true,
		GrantedPermissions: []plugin.Permission{plugin.PermWorkspaceRead, plugin.PermWorkspaceHook},
		Manifest: plugin.Manifest{
			ID:          "reader",
			Name:        sdui.LocalizedText{"en": "Reader"},
			Version:     "1.0.0",
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermWorkspaceRead, plugin.PermWorkspaceHook},
			FailClosed:  true,
		},
	}, &InProcessHandler{
		HookStages: []plugin.HookStage{plugin.HookPrePrompt},
		EvaluateHook: func(context.Context, plugin.HookRequest) (*plugin.HookDecision, error) {
			return nil, errors.New("boom")
		},
	}); err != nil {
		t.Fatalf("register in-process: %v", err)
	}

	cb := mgr.HostCallbacks()
	// Reading inside registered repo succeeds.
	got, err := cb.ReadWorkspaceFile(ctx, "reader", repoDir, "README.md", 1024)
	if err != nil || string(got) != "hello repo" {
		t.Fatalf("expected README content, got (%q, %v)", string(got), err)
	}
	// Traversal outside repo denied.
	if _, err := cb.ReadWorkspaceFile(ctx, "reader", repoDir, "../secret.txt", 1024); !errors.Is(err, plugin.ErrPermissionDenied) {
		t.Fatalf("expected traversal denied, got %v", err)
	}
	// Symlink escape outside repo denied.
	if _, err := cb.ReadWorkspaceFile(ctx, "reader", repoDir, "leak.txt", 1024); !errors.Is(err, plugin.ErrPermissionDenied) {
		t.Fatalf("expected symlink escape denied, got %v", err)
	}
	// Directory listing inside registered repo succeeds and traversal outside repo is denied.
	entries, err := cb.ListWorkspaceDir(ctx, "reader", repoDir, "")
	if err != nil || len(entries) == 0 {
		t.Fatalf("expected ListWorkspaceDir entries, got (%+v, %v)", entries, err)
	}
	if _, err := cb.ListWorkspaceDir(ctx, "reader", repoDir, ".."); !errors.Is(err, plugin.ErrPermissionDenied) {
		t.Fatalf("expected directory traversal denied, got %v", err)
	}
	// FailClosed hook error blocks instead of allowing.
	dec, err := mgr.EvaluateHooks(ctx, plugin.HookRequest{Stage: plugin.HookPrePrompt, Prompt: "hi"})
	if err != nil || dec.Allow || dec.BlockCode != "HOOK_FAIL_CLOSED" {
		t.Fatalf("expected HOOK_FAIL_CLOSED, got (%+v, %v)", dec, err)
	}

	// Installing a sidecar under RoleBackgroundWorker keeps it in StateSleeping (lazy).
	raw := makeSignedSidecarArchive(t, "1.0.0", nil)
	inst, err := mgr.InstallFromArchive(ctx, bytes.NewReader(raw), InstallOptions{Enable: true})
	if err != nil {
		t.Fatalf("install lazy sidecar: %v", err)
	}
	if inst.State != plugin.StateSleeping {
		t.Fatalf("expected StateSleeping under RoleBackgroundWorker, got %s", inst.State)
	}
}

func TestInspectArchiveFileCachesByMtimeAndOverlaysInstalled(t *testing.T) {
	ctx := context.Background()
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}
	catDir := t.TempDir()
	pkgPath := filepath.Join(catDir, "demo.mcpkg")
	rawV1 := makeSignedSidecarArchive(t, "1.0.0", priv)
	if err := os.WriteFile(pkgPath, rawV1, 0o600); err != nil {
		t.Fatalf("write v1 archive: %v", err)
	}

	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir:     t.TempDir(),
		Role:        plugin.RoleBackgroundWorker,
		TrustedKeys: []ed25519.PublicKey{pub},
		CatalogDirs: []string{catDir},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	// First scan populates archiveCache; second scan hits cache and reflects live install status.
	first, err := mgr.ListCatalog(ctx)
	if err != nil || len(first) != 1 || first[0].Manifest.Version != "1.0.0" || !first[0].Verified || first[0].Installed {
		t.Fatalf("unexpected initial catalog: %+v (err=%v)", first, err)
	}
	if _, err := mgr.InstallFromFile(ctx, pkgPath, InstallOptions{Enable: true}); err != nil {
		t.Fatalf("InstallFromFile: %v", err)
	}
	second, err := mgr.ListCatalog(ctx)
	if err != nil || len(second) != 1 || !second[0].Installed || second[0].InstalledVer != "1.0.0" {
		t.Fatalf("expected cached catalog entry to overlay Installed=true v1.0.0, got %+v (err=%v)", second, err)
	}

	// Updating archive on disk with a newer mtime invalidates the cache immediately.
	rawV2 := makeSignedSidecarArchive(t, "2.0.0", priv)
	if err := os.WriteFile(pkgPath, rawV2, 0o600); err != nil {
		t.Fatalf("write v2 archive: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(pkgPath, future, future)
	third, err := mgr.ListCatalog(ctx)
	if err != nil || len(third) != 1 || third[0].Manifest.Version != "2.0.0" || third[0].InstalledVer != "1.0.0" {
		t.Fatalf("expected cache invalidation on modified archive, got %+v (err=%v)", third, err)
	}
}

func TestBuildUIManifestRendersSlotsConcurrently(t *testing.T) {
	ctx := context.Background()
	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	const numPlugins = 4
	for i := range numPlugins {
		id := fmt.Sprintf("slot-worker-%d", i)
		prio := numPlugins - i
		mf := plugin.Manifest{
			ID:          id,
			Name:        sdui.LocalizedText{"en": id},
			Version:     "1.0.0",
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermUISlot},
			Slots: []sdui.SlotDeclaration{
				{
					SlotID:   sdui.SlotSidebarFooterWidgets,
					Title:    sdui.LocalizedText{"en": id},
					Priority: prio,
				},
			},
		}
		if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
			ID:                 mf.ID,
			Enabled:            true,
			Verified:           true,
			Source:             "builtin",
			Manifest:           mf,
			GrantedPermissions: mf.Permissions,
		}, &InProcessHandler{
			RenderView: func(_ context.Context, _ ViewRequest) (*sdui.UIResponse, error) {
				time.Sleep(120 * time.Millisecond)
				root := sdui.UINode{
					ID:   "pill-" + id,
					Kind: sdui.NodeStatusPill,
					Props: map[string]any{
						"label": id,
					},
				}
				return &sdui.UIResponse{Root: &root}, nil
			},
		}); err != nil {
			t.Fatalf("RegisterInProcessPlugin(%s): %v", id, err)
		}
	}

	start := time.Now()
	bundle, err := mgr.BuildUIManifest(ctx, false)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("BuildUIManifest: %v", err)
	}
	if len(bundle.Slots) != numPlugins {
		t.Fatalf("expected %d rendered slots, got %d", numPlugins, len(bundle.Slots))
	}
	// Serial execution would take >= 480ms; concurrent pool should finish well under 360ms.
	if elapsed >= 360*time.Millisecond {
		t.Fatalf("expected concurrent slot rendering (<360ms), took %v", elapsed)
	}
	// Verify deterministic Priority sorting is preserved.
	for i := 1; i < len(bundle.Slots); i++ {
		if bundle.Slots[i-1].Priority > bundle.Slots[i].Priority {
			t.Fatalf("slots not sorted by priority: %+v", bundle.Slots)
		}
	}
}

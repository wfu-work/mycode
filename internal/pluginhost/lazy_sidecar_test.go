package pluginhost

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost/sidecar"
	"mycode/internal/pluginhost/signing"
)

// TestLazySidecarPatchHelper is an in-binary sidecar executable for lazy activation,
// hook/cron wake-on-demand, and persisted dynamic UI patch caching tests.
func TestLazySidecarPatchHelper(t *testing.T) {
	if os.Getenv("MYCODE_LAZY_HELPER") != "1" {
		return
	}
	if logPath := os.Getenv("MYCODE_LAZY_SPAWN_LOG"); logPath != "" {
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.WriteString("spawn\n")
			_ = f.Close()
		}
	}
	statePath := os.Getenv("MYCODE_LAZY_STATE_PATH")
	readMode := func() string {
		if statePath == "" {
			return "default"
		}
		b, err := os.ReadFile(statePath)
		if err != nil {
			return "default"
		}
		return strings.TrimSpace(string(b))
	}
	writeMode := func(mode string) {
		if statePath != "" {
			_ = os.WriteFile(statePath, []byte(mode), 0o600)
		}
	}
	patchesForMode := func(mode string) []sdui.UIPatch {
		switch mode {
		case "studio":
			return []sdui.UIPatch{
				{
					ID:      "uc-theme",
					Target:  "v1:theme:brand",
					Op:      sdui.PatchOverrideTheme,
					Enabled: true,
					Theme: &sdui.ThemeOverride{
						AppName:     "MyCode Studio",
						AccentLight: "#6D28D9",
						AccentDark:  "#A78BFA",
						FooterText:  "Studio",
					},
				},
				{
					ID:      "uc-rename-projects",
					Target:  "v1:sidebar:sections",
					Op:      sdui.PatchRenameItem,
					ItemID:  "projects",
					Enabled: true,
					Label:   sdui.LocalizedText{"en": "Workspaces"},
				},
			}
		case "zen":
			return []sdui.UIPatch{
				{
					ID:      "uc-theme",
					Target:  "v1:theme:brand",
					Op:      sdui.PatchOverrideTheme,
					Enabled: true,
					Theme: &sdui.ThemeOverride{
						AccentLight: "#3F3F46",
						AccentDark:  "#A1A1AA",
					},
				},
			}
		default:
			return nil
		}
	}

	sc := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for sc.Scan() {
		var msg sidecar.RPCMessage
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		switch msg.Method {
		case "plugin.init":
			if delayStr := os.Getenv("MYCODE_LAZY_INIT_DELAY_MS"); delayStr != "" {
				if ms, err := strconv.Atoi(delayStr); err == nil && ms > 0 {
					time.Sleep(time.Duration(ms) * time.Millisecond)
				}
			}
			_ = enc.Encode(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"ok":true}`)})
		case "plugin.health":
			_ = enc.Encode(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"ok":true}`)})
		case "ui.render_view":
			resp := sdui.UIResponse{
				Root: &sdui.UINode{
					ID:    "lazy-footer-pill",
					Kind:  sdui.NodeStatusPill,
					Tone:  sdui.ToneAccent,
					Props: map[string]any{"label": "3 Repos"},
				},
			}
			b, _ := json.Marshal(resp)
			_ = enc.Encode(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: b})
		case "plugin.shutdown":
			os.Exit(0)
		case "workspace.hook":
			dec := plugin.HookDecision{Allow: true, Annotations: []string{"lazy-hook-woke"}}
			b, _ := json.Marshal(dec)
			_ = enc.Encode(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: b})
		case "task.cron":
			if cronLog := os.Getenv("MYCODE_LAZY_CRON_LOG"); cronLog != "" {
				var p struct {
					Name string `json:"name"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				_ = os.WriteFile(cronLog, []byte(p.Name), 0o600)
			}
			_ = enc.Encode(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"ok":true}`)})
		case "ui.get_patches":
			b, _ := json.Marshal(map[string]any{"patches": patchesForMode(readMode())})
			_ = enc.Encode(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: b})
		case "ui.handle_event":
			var ev sdui.UIEvent
			_ = json.Unmarshal(msg.Params, &ev)
			var refresh []string
			switch ev.ActionID {
			case "apply_studio":
				writeMode("studio")
				refresh = []string{"patches", "theme"}
			case "apply_zen":
				writeMode("zen")
				refresh = []string{"patches", "theme"}
			case "reset_all":
				writeMode("default")
				refresh = []string{"patches", "theme"}
			}
			resp := sdui.UIResponse{
				Root:        &sdui.UINode{ID: "uc-root", Kind: sdui.NodeCard},
				RefreshHost: refresh,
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

func makeLazySidecarArchive(t *testing.T, id, version string) []byte {
	t.Helper()
	mf := plugin.Manifest{
		ID:             id,
		Name:           sdui.LocalizedText{"en": "Lazy Test Plugin"},
		Version:        version,
		Runtime:        plugin.RuntimeSidecar,
		Entrypoint:     "lazy-bin",
		LazyActivation: true,
		Permissions: []plugin.Permission{
			plugin.PermUISlot,
			plugin.PermUIPatch,
			plugin.PermUITheme,
			plugin.PermWorkspaceHook,
			plugin.PermCronTask,
			plugin.PermKVStorage,
		},
		Hooks: []plugin.HookStage{plugin.HookOnTurnCompleted},
		CronTasks: []plugin.CronDeclaration{
			{Name: "tick", Schedule: "@every 1h", TimeoutSeconds: 10},
		},
		SettingsTabs: []sdui.SettingsTabDeclaration{
			{ID: "customize", Title: sdui.LocalizedText{"en": "Customize"}},
		},
	}
	files := []signing.PackageFile{
		{Name: "lazy-bin", Data: []byte("#!/bin/sh\n"), Mode: 0o755},
	}
	raw, _, err := signing.BuildArchiveBytes(mf, files)
	if err != nil {
		t.Fatalf("build archive: %v", err)
	}
	return raw
}

func countSpawnLines(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "" {
		return 0
	}
	return len(strings.Split(trimmed, "\n"))
}

func TestLazySidecarDynamicPatchCacheAndInvalidation(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	spawnLog := filepath.Join(t.TempDir(), "spawns.log")
	statePath := filepath.Join(t.TempDir(), "mode.txt")

	newMgr := func() *Manager {
		t.Helper()
		mgr, err := NewManager(ctx, ManagerConfig{
			DataDir:          dataDir,
			Role:             plugin.RoleDesktop,
			DisableOSKeyring: true,
			ReadinessTimeout: 5 * time.Second,
			SidecarCmdOverride: func(plugin.InstalledPlugin, string) (string, []string, []string) {
				return os.Args[0],
					[]string{"-test.run=^TestLazySidecarPatchHelper$"},
					[]string{
						"MYCODE_LAZY_HELPER=1",
						"MYCODE_LAZY_SPAWN_LOG=" + spawnLog,
						"MYCODE_LAZY_STATE_PATH=" + statePath,
					}
			},
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		if err := mgr.Start(ctx); err != nil {
			_ = mgr.Close(ctx)
			t.Fatalf("Start: %v", err)
		}
		return mgr
	}

	// Session 1: install lazy sidecar -> starts sleeping with 0 spawns and 0 patches.
	mgr1 := newMgr()
	rawV1 := makeLazySidecarArchive(t, "lazy-customize", "1.0.0")
	inst, err := mgr1.InstallFromArchive(ctx, bytes.NewReader(rawV1), InstallOptions{Enable: true})
	if err != nil {
		_ = mgr1.Close(ctx)
		t.Fatalf("InstallFromArchive: %v", err)
	}
	if inst.State != plugin.StateSleeping {
		_ = mgr1.Close(ctx)
		t.Fatalf("expected initial StateSleeping, got %s", inst.State)
	}
	if got := countSpawnLines(spawnLog); got != 0 {
		_ = mgr1.Close(ctx)
		t.Fatalf("expected 0 spawns on lazy install, got %d", got)
	}

	// BuildUIManifest before customization should not wake sidecar.
	bundle, err := mgr1.BuildUIManifest(ctx, true)
	if err != nil {
		_ = mgr1.Close(ctx)
		t.Fatalf("BuildUIManifest initial: %v", err)
	}
	if len(bundle.Patches) != 0 || countSpawnLines(spawnLog) != 0 {
		_ = mgr1.Close(ctx)
		t.Fatalf("expected 0 patches & 0 spawns before customization, got patches=%d spawns=%d", len(bundle.Patches), countSpawnLines(spawnLog))
	}

	// User triggers HandleUIEvent (wakes sidecar, applies Studio preset -> 2 patches persisted).
	if _, err := mgr1.DispatchUIEvent(ctx, sdui.UIEvent{
		PluginID: "lazy-customize",
		ViewID:   "settings:customize",
		ActionID: "apply_studio",
	}); err != nil {
		_ = mgr1.Close(ctx)
		t.Fatalf("DispatchUIEvent apply_studio: %v", err)
	}
	if got := countSpawnLines(spawnLog); got != 1 {
		_ = mgr1.Close(ctx)
		t.Fatalf("expected 1 spawn after HandleUIEvent, got %d", got)
	}
	if err := mgr1.Close(ctx); err != nil {
		t.Fatalf("Close mgr1: %v", err)
	}

	// Session 2: cold restart -> sidecar is StateSleeping, BuildUIManifest serves cached
	// Studio patches & theme WITHOUT waking the sidecar (spawns MUST remain 1)!
	mgr2 := newMgr()
	defer func() { _ = mgr2.Close(ctx) }()

	proc2, ok := mgr2.SidecarProcess("lazy-customize")
	if !ok || proc2.State() != plugin.StateSleeping {
		t.Fatalf("expected StateSleeping after cold restart, ok=%v state=%v", ok, proc2.State())
	}
	bundle2, err := mgr2.BuildUIManifest(ctx, true)
	if err != nil {
		t.Fatalf("BuildUIManifest on cold restart: %v", err)
	}
	if proc2.State() != plugin.StateSleeping {
		t.Fatalf("BuildUIManifest must not wake sleeping sidecar; got state=%s", proc2.State())
	}
	if got := countSpawnLines(spawnLog); got != 1 {
		t.Fatalf("expected 0 new spawns on cold restart BuildUIManifest (total=1), got %d", got)
	}
	if len(bundle2.Patches) != 2 {
		t.Fatalf("expected 2 cached patches served while sleeping, got %d: %+v", len(bundle2.Patches), bundle2.Patches)
	}
	if bundle2.Theme == nil || bundle2.Theme.AppName != "MyCode Studio" || bundle2.Theme.AccentLight != "#6D28D9" {
		t.Fatalf("expected cached Studio theme override, got %+v", bundle2.Theme)
	}

	// DispatchUIEvent updates preset to Zen -> wakes sidecar & refreshes persisted cache.
	if _, err := mgr2.DispatchUIEvent(ctx, sdui.UIEvent{
		PluginID: "lazy-customize",
		ViewID:   "settings:customize",
		ActionID: "apply_zen",
	}); err != nil {
		t.Fatalf("DispatchUIEvent apply_zen: %v", err)
	}
	if err := mgr2.Close(ctx); err != nil {
		t.Fatalf("Close mgr2: %v", err)
	}

	// Session 3: cold restart serves updated Zen patch without waking!
	mgr3 := newMgr()
	defer func() { _ = mgr3.Close(ctx) }()
	spawnsBefore3 := countSpawnLines(spawnLog)
	bundle3, err := mgr3.BuildUIManifest(ctx, true)
	if err != nil {
		t.Fatalf("BuildUIManifest session 3: %v", err)
	}
	if countSpawnLines(spawnLog) != spawnsBefore3 {
		t.Fatalf("session 3 BuildUIManifest unexpectedly woke sidecar")
	}
	if len(bundle3.Patches) != 1 || bundle3.Theme == nil || bundle3.Theme.AccentLight != "#3F3F46" {
		t.Fatalf("expected 1 updated Zen patch cached, got patches=%+v theme=%+v", bundle3.Patches, bundle3.Theme)
	}

	// Invalidation 1: UpdateConfig invalidates cached patches while sleeping.
	if err := mgr3.UpdateConfig(ctx, "lazy-customize", map[string]any{"mode": "changed"}); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	bAfterCfg, err := mgr3.BuildUIManifest(ctx, true)
	if err != nil {
		t.Fatalf("BuildUIManifest after UpdateConfig: %v", err)
	}
	if len(bAfterCfg.Patches) != 0 {
		t.Fatalf("expected cached patches invalidated on UpdateConfig, got %+v", bAfterCfg.Patches)
	}

	// Repopulate cache via HandleUIEvent (studio), then test disable invalidation.
	if _, err := mgr3.DispatchUIEvent(ctx, sdui.UIEvent{
		PluginID: "lazy-customize",
		ViewID:   "settings:customize",
		ActionID: "apply_studio",
	}); err != nil {
		t.Fatalf("DispatchUIEvent repopulate: %v", err)
	}
	if err := mgr3.SetEnabled(ctx, "lazy-customize", false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	if err := mgr3.SetEnabled(ctx, "lazy-customize", true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	bAfterDisable, err := mgr3.BuildUIManifest(ctx, true)
	if err != nil {
		t.Fatalf("BuildUIManifest after disable/re-enable: %v", err)
	}
	if len(bAfterDisable.Patches) != 0 {
		t.Fatalf("expected cached patches invalidated on disable, got %+v", bAfterDisable.Patches)
	}

	// Repopulate cache, then test reset_all clears cache cleanly.
	if _, err := mgr3.DispatchUIEvent(ctx, sdui.UIEvent{
		PluginID: "lazy-customize",
		ViewID:   "settings:customize",
		ActionID: "apply_studio",
	}); err != nil {
		t.Fatalf("DispatchUIEvent studio before reset: %v", err)
	}
	if _, err := mgr3.DispatchUIEvent(ctx, sdui.UIEvent{
		PluginID: "lazy-customize",
		ViewID:   "settings:customize",
		ActionID: "reset_all",
	}); err != nil {
		t.Fatalf("DispatchUIEvent reset_all: %v", err)
	}
	if err := mgr3.Close(ctx); err != nil {
		t.Fatalf("Close mgr3: %v", err)
	}

	mgr4 := newMgr()
	defer func() { _ = mgr4.Close(ctx) }()
	bAfterReset, err := mgr4.BuildUIManifest(ctx, true)
	if err != nil {
		t.Fatalf("BuildUIManifest after reset_all restart: %v", err)
	}
	if len(bAfterReset.Patches) != 0 {
		t.Fatalf("expected 0 cached patches after reset_all, got %+v", bAfterReset.Patches)
	}

	// Repopulate cache, then test Upgrade invalidation & Uninstall (purgeKV=false) invalidation.
	if _, err := mgr4.DispatchUIEvent(ctx, sdui.UIEvent{
		PluginID: "lazy-customize",
		ViewID:   "settings:customize",
		ActionID: "apply_studio",
	}); err != nil {
		t.Fatalf("DispatchUIEvent studio before upgrade: %v", err)
	}
	rawV2 := makeLazySidecarArchive(t, "lazy-customize", "2.0.0")
	if _, err := mgr4.Upgrade(ctx, "lazy-customize", bytes.NewReader(rawV2), InstallOptions{}); err != nil {
		t.Fatalf("Upgrade v2: %v", err)
	}
	if err := mgr4.Close(ctx); err != nil {
		t.Fatalf("Close mgr4: %v", err)
	}

	// Cold restart after Upgrade (before any v2 BuildUIManifest): old v1 cached patches must be invalidated.
	mgr5 := newMgr()
	defer func() { _ = mgr5.Close(ctx) }()
	bAfterUpgrade, err := mgr5.BuildUIManifest(ctx, true)
	if err != nil {
		t.Fatalf("BuildUIManifest after upgrade restart: %v", err)
	}
	if len(bAfterUpgrade.Patches) != 0 {
		t.Fatalf("expected cached patches invalidated on upgrade, got %+v", bAfterUpgrade.Patches)
	}

	// Populate cache on v2, uninstall with purgeKV=false, reinstall sleeping -> cache must be invalidated!
	if _, err := mgr5.DispatchUIEvent(ctx, sdui.UIEvent{
		PluginID: "lazy-customize",
		ViewID:   "settings:customize",
		ActionID: "apply_studio",
	}); err != nil {
		t.Fatalf("DispatchUIEvent studio on v2: %v", err)
	}
	if err := mgr5.Uninstall(ctx, "lazy-customize", false); err != nil {
		t.Fatalf("Uninstall(purgeKV=false): %v", err)
	}
	if _, err := mgr5.InstallFromArchive(ctx, bytes.NewReader(rawV2), InstallOptions{Enable: true}); err != nil {
		t.Fatalf("reinstall v2: %v", err)
	}
	bAfterUninstall, err := mgr5.BuildUIManifest(ctx, true)
	if err != nil {
		t.Fatalf("BuildUIManifest after uninstall+reinstall: %v", err)
	}
	if len(bAfterUninstall.Patches) != 0 {
		t.Fatalf("expected cached patches invalidated on Uninstall(purgeKV=false), got %+v", bAfterUninstall.Patches)
	}
}

func TestLazySidecarWakesOnHookAndCron(t *testing.T) {
	ctx := context.Background()
	cronLog := filepath.Join(t.TempDir(), "cron.log")
	spawnLog := filepath.Join(t.TempDir(), "spawns.log")

	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir:          t.TempDir(),
		Role:             plugin.RoleDesktop,
		DisableOSKeyring: true,
		ReadinessTimeout: 5 * time.Second,
		SidecarCmdOverride: func(plugin.InstalledPlugin, string) (string, []string, []string) {
			return os.Args[0],
				[]string{"-test.run=^TestLazySidecarPatchHelper$"},
				[]string{
					"MYCODE_LAZY_HELPER=1",
					"MYCODE_LAZY_SPAWN_LOG=" + spawnLog,
					"MYCODE_LAZY_CRON_LOG=" + cronLog,
				}
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// 1. Hook plugin starts sleeping, wakes cleanly on EvaluateHooks.
	hookPkg := makeLazySidecarArchive(t, "lazy-hook", "1.0.0")
	instHook, err := mgr.InstallFromArchive(ctx, bytes.NewReader(hookPkg), InstallOptions{Enable: true})
	if err != nil || instHook.State != plugin.StateSleeping {
		t.Fatalf("install lazy-hook: inst=%+v err=%v", instHook, err)
	}
	dec, err := mgr.EvaluateHooks(ctx, plugin.HookRequest{Stage: plugin.HookOnTurnCompleted})
	if err != nil || !dec.Allow || len(dec.Annotations) != 1 || dec.Annotations[0] != "lazy-hook-woke" {
		t.Fatalf("EvaluateHooks on sleeping sidecar = (%+v, %v)", dec, err)
	}
	if p, ok := mgr.SidecarProcess("lazy-hook"); !ok || p.State() != plugin.StateRunning {
		t.Fatalf("expected lazy-hook awake after EvaluateHooks, ok=%v state=%v", ok, p.State())
	}

	// 2. Cron plugin starts sleeping, wakes cleanly on runPluginCron.
	cronPkg := makeLazySidecarArchive(t, "lazy-cron", "1.0.0")
	instCron, err := mgr.InstallFromArchive(ctx, bytes.NewReader(cronPkg), InstallOptions{Enable: true})
	if err != nil || instCron.State != plugin.StateSleeping {
		t.Fatalf("install lazy-cron: inst=%+v err=%v", instCron, err)
	}
	if err := mgr.runPluginCron(ctx, "lazy-cron", "tick"); err != nil {
		t.Fatalf("runPluginCron on sleeping sidecar: %v", err)
	}
	rawCron, err := os.ReadFile(cronLog)
	if err != nil || strings.TrimSpace(string(rawCron)) != "tick" {
		t.Fatalf("expected cron task 'tick' executed, got (%q, %v)", string(rawCron), err)
	}
	if p, ok := mgr.SidecarProcess("lazy-cron"); !ok || p.State() != plugin.StateRunning {
		t.Fatalf("expected lazy-cron awake after runPluginCron, ok=%v state=%v", ok, p.State())
	}
}

func TestLazySidecarConcurrentBuildUIManifestAndRenderSlot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	spawnLog := filepath.Join(t.TempDir(), "spawns.log")
	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir:          t.TempDir(),
		Role:             plugin.RoleDesktop,
		DisableOSKeyring: true,
		ReadinessTimeout: 5 * time.Second,
		SidecarCmdOverride: func(plugin.InstalledPlugin, string) (string, []string, []string) {
			return os.Args[0],
				[]string{"-test.run=^TestLazySidecarPatchHelper$"},
				[]string{
					"MYCODE_LAZY_HELPER=1",
					"MYCODE_LAZY_SPAWN_LOG=" + spawnLog,
					"MYCODE_LAZY_INIT_DELAY_MS=150",
				}
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	mf := plugin.Manifest{
		ID:             "lazy-footer-insights",
		Name:           sdui.LocalizedText{"en": "Lazy Footer Insights"},
		Version:        "1.0.0",
		Runtime:        plugin.RuntimeSidecar,
		Entrypoint:     "lazy-bin",
		LazyActivation: true,
		Permissions:    []plugin.Permission{plugin.PermUISlot},
		Slots: []sdui.SlotDeclaration{
			{SlotID: sdui.SlotSidebarFooterWidgets, Priority: 25},
		},
	}
	raw, _, err := signing.BuildArchiveBytes(mf, []signing.PackageFile{
		{Name: "lazy-bin", Data: []byte("#!/bin/sh\n"), Mode: 0o755},
	})
	if err != nil {
		t.Fatalf("BuildArchiveBytes: %v", err)
	}
	inst, err := mgr.InstallFromArchive(ctx, bytes.NewReader(raw), InstallOptions{Enable: true})
	if err != nil || inst.State != plugin.StateSleeping {
		t.Fatalf("InstallFromArchive: inst=%+v err=%v", inst, err)
	}

	// Trigger concurrent BuildUIManifest and RenderSlot calls while the lazy sidecar
	// transitions through StateSleeping -> StateStarting -> StateRunning.
	const callers = 6
	gate := make(chan struct{})
	errCh := make(chan error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			if idx%2 == 0 {
				bundle, bErr := mgr.BuildUIManifest(ctx, true)
				if bErr != nil {
					errCh <- fmt.Errorf("BuildUIManifest[%d]: %w", idx, bErr)
					return
				}
				if len(bundle.Slots) != 1 {
					errCh <- fmt.Errorf("BuildUIManifest[%d]: expected 1 slot, got %d", idx, len(bundle.Slots))
					return
				}
				if strings.HasPrefix(bundle.Slots[0].Root.ID, "err-boundary-") {
					errCh <- fmt.Errorf("BuildUIManifest[%d]: got isolated error card: %+v", idx, bundle.Slots[0].Root)
					return
				}
				return
			}
			contrib, rErr := mgr.RenderSlot(ctx, mf.ID, sdui.SlotSidebarFooterWidgets, "")
			if rErr != nil {
				errCh <- fmt.Errorf("RenderSlot[%d]: %w", idx, rErr)
				return
			}
			if contrib == nil || strings.HasPrefix(contrib.Root.ID, "err-boundary-") {
				errCh <- fmt.Errorf("RenderSlot[%d]: got isolated error card: %+v", idx, contrib)
				return
			}
		}()
	}
	close(gate)
	wg.Wait()
	close(errCh)

	for callErr := range errCh {
		t.Fatalf("concurrent lazy UI render failed: %v", callErr)
	}
	if spawns := countSpawnLines(spawnLog); spawns != 1 {
		t.Fatalf("expected exactly 1 sidecar spawn across %d concurrent callers, got %d", callers, spawns)
	}
}

package pluginhost

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost/signing"
)

func packOfficialPluginDir(t *testing.T, dirName string, priv ed25519.PrivateKey) ([]byte, string, plugin.Manifest) {
	t.Helper()
	pDir := filepath.Join("..", "..", "plugins", dirName)
	rawMf, err := os.ReadFile(filepath.Join(pDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read %s/manifest.json: %v", dirName, err)
	}
	var mf plugin.Manifest
	if err := json.Unmarshal(rawMf, &mf); err != nil {
		t.Fatalf("parse %s/manifest.json: %v", dirName, err)
	}
	var files []signing.PackageFile
	if mf.Agent != nil && mf.Agent.BrandSVGFile != "" {
		svgData, err := os.ReadFile(filepath.Join(pDir, filepath.FromSlash(mf.Agent.BrandSVGFile)))
		if err != nil {
			t.Fatalf("read %s/%s: %v", dirName, mf.Agent.BrandSVGFile, err)
		}
		files = append(files, signing.PackageFile{Name: mf.Agent.BrandSVGFile, Data: svgData, Mode: 0o644})
	}
	if mf.Runtime == plugin.RuntimeSidecar {
		entry := mf.Entrypoint
		if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(entry), ".exe") {
			entry += ".exe"
			mf.Entrypoint = entry
		}
		outBin := filepath.Join(t.TempDir(), entry)
		cmd := exec.Command("go", "build", "-ldflags=-s -w", "-o", outBin, ".")
		cmd.Dir = pDir
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build sidecar %s: %v\n%s", dirName, err, string(out))
		}
		binBytes, err := os.ReadFile(outBin)
		if err != nil {
			t.Fatalf("read sidecar bin %s: %v", outBin, err)
		}
		files = append(files, signing.PackageFile{Name: entry, Data: binBytes, Mode: 0o755})
	}
	if len(priv) > 0 {
		if err := signing.SignPackage(&mf, files, priv); err != nil {
			t.Fatalf("sign %s: %v", dirName, err)
		}
	}
	raw, digest, err := signing.BuildArchiveBytes(mf, files)
	if err != nil {
		t.Fatalf("pack %s: %v", dirName, err)
	}
	return raw, digest, mf
}

func TestRemoteCatalogIndexDownloadVerifyAndTamperReject(t *testing.T) {
	ctx := context.Background()
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}

	clinePkg, clineDigest, clineMf := packOfficialPluginDir(t, "agent-cline", priv)
	tamperedPkg, _, tamperedMf := packOfficialPluginDir(t, "agent-copilot", priv)

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			idx := CatalogIndex{
				SchemaVersion: 1,
				GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
				Plugins: []plugin.CatalogEntry{
					{
						Manifest:      clineMf,
						Source:        "official",
						DownloadURL:   srvURL + "/cline.mcpkg",
						ArchiveSHA256: clineDigest,
						SizeBytes:     int64(len(clinePkg)),
						Verified:      true,
					},
					{
						Manifest:      tamperedMf,
						Source:        "official",
						DownloadURL:   srvURL + "/tampered.mcpkg",
						ArchiveSHA256: "0000000000000000000000000000000000000000000000000000000000000000",
						SizeBytes:     int64(len(tamperedPkg)),
						Verified:      true,
					},
				},
			}
			_ = json.NewEncoder(w).Encode(idx)
		case "/cline.mcpkg":
			_, _ = w.Write(clinePkg)
		case "/tampered.mcpkg":
			_, _ = w.Write(tamperedPkg)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	reg := agent.NewCoreRegistry()
	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir:          t.TempDir(),
		Role:             plugin.RoleDesktop,
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
		CatalogIndexURL:  srv.URL + "/catalog.json",
		HTTPClient:       srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	mgr.BindProviderRegistry(reg)
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	entries, err := mgr.ListCatalog(ctx)
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected 2 remote catalog entries, got %d (err=%v)", len(entries), err)
	}
	if !entries[0].Verified {
		t.Fatalf("expected catalog entry verified=true")
	}

	// Valid download installs & registers Cline into CoreRegistry.
	inst, err := mgr.InstallFromCatalog(ctx, "mycode-agent-cline", InstallOptions{Enable: true})
	if err != nil {
		t.Fatalf("InstallFromCatalog cline: %v", err)
	}
	if !inst.Verified || inst.ID != "mycode-agent-cline" {
		t.Fatalf("unexpected installed cline: %+v", inst)
	}
	if _, ok := reg.Get(agent.ProviderCline); !ok {
		t.Fatalf("expected cline registered in CoreRegistry after InstallFromCatalog")
	}

	// Tampered SHA-256 must be rejected before extraction.
	if _, err := mgr.InstallFromCatalog(ctx, "mycode-agent-copilot", InstallOptions{Enable: true}); !errors.Is(err, ErrArchiveDigestMismatch) {
		t.Fatalf("expected ErrArchiveDigestMismatch, got %v", err)
	}
}

func TestCoreRegistryLoadsAll16OfficialAgentPluginsAndQuotaMonitor(t *testing.T) {
	ctx := context.Background()
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}

	reg := agent.NewCoreRegistry()
	if got := len(reg.Descriptors()); got != 3 {
		t.Fatalf("expected NewCoreRegistry to contain strictly 3 Core providers, got %d", got)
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
	mgr.BindProviderRegistry(reg)
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Install all 16 official agent plugins (Waves A, B, C) + quota-monitor.
	officialDirs := []string{
		// Wave A (8 zero-binary acp_spec)
		"agent-copilot", "agent-qwen", "agent-kiro", "agent-cline",
		"agent-cursor", "agent-ohmypi", "agent-codebuddy", "agent-mimocode",
		// Wave B (6 enhanced acp_spec + quota-monitor sidecar)
		"agent-opencode", "agent-hermes", "agent-grok", "agent-kimi", "agent-dsh", "agent-droid",
		"quota-monitor",
		// Wave C (2 custom-protocol L2 sidecars)
		"agent-zcode", "agent-pi",
	}

	for _, dir := range officialDirs {
		raw, _, _ := packOfficialPluginDir(t, dir, priv)
		pl, err := mgr.InstallFromArchive(ctx, bytes.NewReader(raw), InstallOptions{Source: "official", Enable: true})
		if err != nil {
			t.Fatalf("install %s: %v", dir, err)
		}
		if !pl.Verified {
			t.Fatalf("expected %s verified=true", dir)
		}
	}

	// All 19 agents (3 Core + 16 official plugins) must now be active in CoreRegistry!
	descs := reg.Descriptors()
	if len(descs) != 19 {
		t.Fatalf("expected 19 total providers (3 Core + 16 migrated plugins), got %d", len(descs))
	}

	for _, mig := range agent.OfficialMigratedAgents() {
		prov, ok := reg.Get(mig.Provider)
		if !ok {
			t.Fatalf("migrated provider %s not registered from plugin %s", mig.Provider, mig.PluginID)
		}
		d := prov.Descriptor()
		if d.BuiltIn || d.PluginID != mig.PluginID {
			t.Fatalf("provider %s expected plugin %s (BuiltIn=false), got %+v", mig.Provider, mig.PluginID, d)
		}
		if !strings.Contains(d.BrandSVG, "<svg") {
			t.Fatalf("provider %s missing brand SVG", mig.Provider)
		}
	}

	// Spot-check enhanced interactive specs for Wave B & C plugins.
	kimiProv, _ := reg.Get(agent.ProviderKimi)
	kimiSpec, err := kimiProv.BuildInteractiveCommand(agent.RunRequest{
		Provider:  agent.ProviderKimi,
		SessionID: "k-1",
		Mode:      agent.ModeKimiYolo,
		AddDirs:   []string{"/tmp/extra"},
	}, agent.CLIStatus{}, false)
	if err != nil || !strings.Contains(kimiSpec.Display, "--add-dir /tmp/extra") || !strings.Contains(kimiSpec.Display, "--yolo") {
		t.Fatalf("unexpected kimi interactive spec: %+v (err=%v)", kimiSpec, err)
	}

	opencodeProv, _ := reg.Get(agent.ProviderOpenCode)
	ocSpec, err := opencodeProv.BuildInteractiveCommand(agent.RunRequest{
		Provider: agent.ProviderOpenCode,
		Mode:     agent.ModeOpenCodeAllowAll,
	}, agent.CLIStatus{}, false)
	if err != nil || !strings.Contains(ocSpec.Display, "--auto") || len(ocSpec.Env) == 0 {
		t.Fatalf("unexpected opencode interactive spec: %+v (err=%v)", ocSpec, err)
	}

	// Verify live L2 Sidecar quota-monitor renders Page + Inspector + Sidebar Footer Slot!
	qPage, err := mgr.RenderPage(ctx, "mycode-quota-monitor", "quota")
	if err != nil || qPage.Root == nil || qPage.Root.ID != "quota-page-root" {
		t.Fatalf("quota-monitor RenderPage failed: resp=%+v err=%v", qPage, err)
	}
	bundle, err := mgr.BuildUIManifest(ctx, true)
	if err != nil {
		t.Fatalf("BuildUIManifest: %v", err)
	}
	if len(bundle.Pages) != 1 || len(bundle.InspectorPanels) != 1 || len(bundle.Slots) != 1 {
		t.Fatalf("expected quota-monitor page+inspector+slot, got pages=%d panels=%d slots=%d", len(bundle.Pages), len(bundle.InspectorPanels), len(bundle.Slots))
	}
}

func TestOfficialContextWindowPluginInstallAndRender(t *testing.T) {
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
		SessionProvider: func(_ context.Context, _ string) (*plugin.SessionSnapshot, error) {
			return &plugin.SessionSnapshot{
				ThreadID:      "th-official-cw",
				Title:         "Official CW Test",
				Provider:      "antigravity",
				ModelID:       "gemini-4-neon-xhigh",
				Status:        "ready",
				ContextUsed:   153700,
				ContextWindow: 512000,
				Steps: []plugin.SessionUsageStep{
					{
						Index:          1,
						Role:           "assistant",
						Model:          "gemini-4-neon-xhigh",
						TTFTMs:         6100,
						TokensPerSec:   47.9,
						InputTokens:    4500,
						CachedTokens:   149200,
						ThinkingTokens: 133,
						OutputTokens:   217,
						ContextUsed:    153700,
						ContextWindow:  512000,
						CostUSD:        0.041,
					},
				},
			}, nil
		},
		LiveSessionsProvider: func(_ context.Context) (*plugin.LiveSessionsSnapshot, error) {
			return &plugin.LiveSessionsSnapshot{
				ActiveThreadID:   "th-official-cw",
				RunningThreads:   2,
				RunningSubagents: 1,
				TotalSubagents:   1,
				Sessions: []plugin.LiveSessionSummary{
					{
						ThreadID:        "th-official-cw",
						RepoName:        "mycode",
						Title:           "Official CW Test",
						IsActive:        true,
						Status:          "running",
						ElapsedSec:      42,
						ActivityKind:    "command",
						ActivitySummary: "go test ./...",
						TokensPerSec:    47.9,
						ContextPct:      30,
						Subagents: []plugin.LiveSubagentSummary{
							{ID: "sub-1", Index: 1, Label: "Researcher", Status: "running", ElapsedSec: 12},
						},
					},
				},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	raw, _, _ := packOfficialPluginDir(t, "context-window", priv)
	pl, err := mgr.InstallFromArchive(ctx, bytes.NewReader(raw), InstallOptions{Source: "official", Enable: true})
	if err != nil || !pl.Verified {
		t.Fatalf("install context-window failed: pl=%+v err=%v", pl, err)
	}

	slot, err := mgr.RenderSlot(ctx, "mycode-context-window", "topbar.right.actions", "th-official-cw")
	if err != nil || slot == nil || !slot.Enabled {
		t.Fatalf("RenderSlot topbar.right.actions failed: slot=%+v err=%v", slot, err)
	}
	pop, err := mgr.RenderPopover(ctx, "mycode-context-window", "popover:context", "th-official-cw")
	if err != nil || pop == nil || pop.Root == nil {
		t.Fatalf("RenderPopover failed: pop=%+v err=%v", pop, err)
	}

	// Verify standalone official step-usage plugin mounts side-by-side in topbar.right.actions.
	rawStep, _, _ := packOfficialPluginDir(t, "step-usage", priv)
	plStep, err := mgr.InstallFromArchive(ctx, bytes.NewReader(rawStep), InstallOptions{Source: "official", Enable: true})
	if err != nil || !plStep.Verified {
		t.Fatalf("install step-usage failed: pl=%+v err=%v", plStep, err)
	}
	stepSlot, err := mgr.RenderSlot(ctx, "mycode-step-usage", "topbar.right.actions", "th-official-cw")
	if err != nil || stepSlot == nil || !stepSlot.Enabled {
		t.Fatalf("RenderSlot step-usage failed: slot=%+v err=%v", stepSlot, err)
	}
	stepPop, err := mgr.RenderPopover(ctx, "mycode-step-usage", "popover:steps", "th-official-cw")
	if err != nil || stepPop == nil || stepPop.Root == nil {
		t.Fatalf("RenderPopover step-usage failed: pop=%+v err=%v", stepPop, err)
	}

	// Verify official mycode-live-tasks plugin mounts alongside step-usage and context-window.
	rawLive, _, _ := packOfficialPluginDir(t, "live-tasks", priv)
	plLive, err := mgr.InstallFromArchive(ctx, bytes.NewReader(rawLive), InstallOptions{Source: "official", Enable: true})
	if err != nil || !plLive.Verified {
		t.Fatalf("install live-tasks failed: pl=%+v err=%v", plLive, err)
	}
	liveSlot, err := mgr.RenderSlot(ctx, "mycode-live-tasks", "topbar.right.actions", "th-official-cw")
	if err != nil || liveSlot == nil || !liveSlot.Enabled {
		t.Fatalf("RenderSlot live-tasks failed: slot=%+v err=%v", liveSlot, err)
	}
	livePop, err := mgr.RenderPopover(ctx, "mycode-live-tasks", "popover:live_tasks", "th-official-cw")
	if err != nil || livePop == nil || livePop.Root == nil {
		t.Fatalf("RenderPopover live-tasks failed: pop=%+v err=%v", livePop, err)
	}
}

func TestRemoteCatalogMultiOSSelectsCurrentPlatform(t *testing.T) {
	ctx := context.Background()
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}

	clinePkg, clineDigest, clineMf := packOfficialPluginDir(t, "agent-cline", priv)
	makeSidecarMf := func(osName string) plugin.Manifest {
		entry := "demo-sidecar"
		if osName == "windows" {
			entry += ".exe"
		}
		mf := plugin.Manifest{
			ID:          "demo-multi-os-sidecar",
			Name:        map[string]string{"en": "Multi-OS Sidecar"},
			Version:     "1.0.0",
			Runtime:     plugin.RuntimeSidecar,
			Entrypoint:  entry,
			Permissions: []plugin.Permission{plugin.PermKVStorage},
		}
		if err := signing.SignManifest(&mf, priv); err != nil {
			t.Fatalf("SignManifest: %v", err)
		}
		return mf
	}

	otherOS := "linux"
	if runtime.GOOS == "linux" {
		otherOS = "windows"
	}
	otherArch := "amd64"
	if runtime.GOARCH == "amd64" {
		otherArch = "arm64"
	}

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog.json":
			idx := CatalogIndex{
				SchemaVersion: 1,
				GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
				Plugins: []plugin.CatalogEntry{
					{
						Manifest:        makeSidecarMf(otherOS),
						Source:          "official",
						ArchiveFilename: "demo-multi-os-sidecar-1.0.0-" + otherOS + "-" + otherArch + ".mcpkg",
						OS:              otherOS,
						Arch:            otherArch,
						DownloadURL:     srvURL + "/demo-multi-os-sidecar-1.0.0-" + otherOS + "-" + otherArch + ".mcpkg",
						ArchiveSHA256:   "wrong-platform-sha",
						Verified:        true,
					},
					{
						Manifest:        makeSidecarMf(runtime.GOOS),
						Source:          "official",
						ArchiveFilename: "demo-multi-os-sidecar-1.0.0-" + runtime.GOOS + "-" + runtime.GOARCH + ".mcpkg",
						OS:              runtime.GOOS,
						Arch:            runtime.GOARCH,
						DownloadURL:     srvURL + "/demo-multi-os-sidecar-1.0.0-" + runtime.GOOS + "-" + runtime.GOARCH + ".mcpkg",
						ArchiveSHA256:   "current-platform-sha",
						Verified:        true,
					},
					{
						Manifest:        clineMf,
						Source:          "official",
						ArchiveFilename: "mycode-agent-cline-1.0.0.mcpkg",
						DownloadURL:     srvURL + "/mycode-agent-cline-1.0.0.mcpkg",
						ArchiveSHA256:   clineDigest,
						SizeBytes:       int64(len(clinePkg)),
						Verified:        true,
					},
				},
			}
			_ = json.NewEncoder(w).Encode(idx)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir:          t.TempDir(),
		Role:             plugin.RoleDesktop,
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
		CatalogIndexURL:  srv.URL + "/catalog.json",
		HTTPClient:       srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	entries, err := mgr.ListCatalog(ctx)
	if err != nil {
		t.Fatalf("ListCatalog: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries (matching sidecar + universal acp_spec), got %d: %+v", len(entries), entries)
	}
	var gotSidecar *plugin.CatalogEntry
	for i := range entries {
		if entries[i].Manifest.ID == "demo-multi-os-sidecar" {
			gotSidecar = &entries[i]
		}
	}
	if gotSidecar == nil {
		t.Fatalf("missing sidecar entry in ListCatalog")
	}
	if gotSidecar.ArchiveSHA256 != "current-platform-sha" {
		t.Fatalf("ListCatalog picked wrong platform entry: %+v", gotSidecar)
	}
}

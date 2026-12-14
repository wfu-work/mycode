package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestEngine(t *testing.T) (*sshEngine, *memKV) {
	t.Helper()
	tmp := t.TempDir()
	kv := &memKV{}
	eng := newSSHEngine()
	eng.AttachKV(kv)
	eng.legacyPrefsPath = filepath.Join(tmp, "no-legacy-prefs.json")
	eng.sshConfigPath = filepath.Join(tmp, "no-ssh-config")
	eng.discoverEnvFn = func(_ context.Context) LocalSSHEnv {
		return LocalSSHEnv{
			SSHBinaryFound:     true,
			AgentAvailable:     true,
			AgentKeyCount:      1,
			LocalKeys:          []string{"~/.ssh/id_ed25519"},
			AvailableTerminals: []string{"auto", "terminal"},
		}
	}
	eng.tunnels.startProcess = func(ctx context.Context, _ []string) (func() error, error) {
		return func() error {
			<-ctx.Done()
			return nil
		}, nil
	}
	eng.terminalLaunch = func(host HostEntry, preferred string) (string, error) {
		return "Terminal", nil
	}
	t.Cleanup(eng.Close)
	return eng, kv
}

func TestEngineLoadPersistedRefreshAndAuditCap(t *testing.T) {
	ctx := context.Background()
	kv := &memKV{}

	// Seed KV with one valid host, one invalid host (should be filtered out), terminal & bin path.
	seed := persistedState{
		Hosts: []HostEntry{
			{ID: "h1", Name: "alpha", Host: "10.0.0.1", User: "dev"},
			{ID: "h-bad", Name: "evil", Host: "-oProxyCommand=id"},
		},
		PreferredTerminal: "ghostty",
		LocalServeBin:     "/opt/mycode-serve",
		LegacyMigrated:    true,
	}
	raw, _ := json.Marshal(seed)
	_, _ = kv.KVPut(ctx, kvCollection, kvStateKey, raw, nil, 0)

	envCalls := 0
	eng := newSSHEngine()
	eng.AttachKV(kv)
	eng.legacyPrefsPath = filepath.Join(t.TempDir(), "missing.json")
	eng.discoverEnvFn = func(_ context.Context) LocalSSHEnv {
		envCalls++
		return LocalSSHEnv{SSHBinaryFound: true, AgentAvailable: true, AgentKeyCount: envCalls}
	}
	defer eng.Close()

	eng.LoadPersisted(ctx)
	// Second LoadPersisted must be a no-op.
	eng.LoadPersisted(ctx)

	snap := eng.Snapshot(ctx)
	if len(snap.Hosts) != 1 || snap.Hosts[0].ID != "h1" || snap.SelectedHostID != "h1" {
		t.Fatalf("unexpected loaded hosts: %+v (selected=%q)", snap.Hosts, snap.SelectedHostID)
	}
	if snap.PreferredTerminal != "ghostty" || snap.LocalServeBin != "/opt/mycode-serve" {
		t.Fatalf("unexpected persisted settings: term=%q bin=%q", snap.PreferredTerminal, snap.LocalServeBin)
	}

	// RefreshLocalEnv caching vs force.
	if envCalls != 1 {
		t.Fatalf("expected 1 env discovery call after Snapshot, got %d", envCalls)
	}
	_ = eng.RefreshLocalEnv(ctx, false)
	if envCalls != 1 {
		t.Fatalf("expected cached env on non-force refresh, got %d calls", envCalls)
	}
	_ = eng.RefreshLocalEnv(ctx, true)
	if envCalls != 2 {
		t.Fatalf("expected 2 env calls after force refresh, got %d", envCalls)
	}

	// Stale selectedHostID in Snapshot falls back to first host.
	eng.mu.Lock()
	eng.selectedHostID = "deleted-id"
	eng.mu.Unlock()
	if snap2 := eng.Snapshot(ctx); snap2.SelectedHostID != "h1" {
		t.Fatalf("expected stale selectedHostID fallback to h1, got %q", snap2.SelectedHostID)
	}

	// Audit log: empty host normalized to "-", newest first, capped at maxAuditItems.
	eng.mu.Lock()
	for i := 0; i < maxAuditItems+10; i++ {
		hostName := ""
		if i > 0 {
			hostName = fmt.Sprintf("host-%d", i)
		}
		eng.recordAuditLocked(hostName, "act", fmt.Sprintf("detail-%d", i), "ok")
	}
	eng.mu.Unlock()
	snap3 := eng.Snapshot(ctx)
	if len(snap3.Audit) != maxAuditItems {
		t.Fatalf("expected audit capped at %d, got %d", maxAuditItems, len(snap3.Audit))
	}
	if snap3.Audit[0].Detail != fmt.Sprintf("detail-%d", maxAuditItems+9) {
		t.Fatalf("expected newest audit entry first, got %+v", snap3.Audit[0])
	}

	eng.ClearAudit()
	if len(eng.Snapshot(ctx).Audit) != 0 {
		t.Fatal("expected empty audit after ClearAudit")
	}
	eng.mu.Lock()
	eng.recordAuditLocked("", "test", "empty-host", "ok")
	eng.mu.Unlock()
	if got := eng.Snapshot(ctx).Audit[0].Host; got != "-" {
		t.Fatalf("expected empty audit host to become '-', got %q", got)
	}

	// Malformed KV JSON + nil KV savePersisted does not panic or fail.
	badKV := &memKV{}
	_, _ = badKV.KVPut(ctx, kvCollection, kvStateKey, []byte("{bad-json"), nil, 0)
	eng2 := newSSHEngine()
	eng2.AttachKV(badKV)
	eng2.legacyPrefsPath = filepath.Join(t.TempDir(), "missing.json")
	eng2.discoverEnvFn = func(_ context.Context) LocalSSHEnv { return LocalSSHEnv{} }
	eng2.LoadPersisted(ctx)
	eng2.AttachKV(nil)
	if err := eng2.savePersisted(ctx); err != nil {
		t.Fatalf("savePersisted with nil KV returned error: %v", err)
	}
}

func TestEngineHostCRUDQueryMergeAndImport(t *testing.T) {
	ctx := context.Background()
	eng, _ := newTestEngine(t)

	// QuickAddHost: invalid, valid, duplicate.
	if _, _, err := eng.QuickAddHost(ctx, "-oProxyCommand=id"); err == nil {
		t.Fatal("expected QuickAddHost error for injection spec")
	}
	h1, added, err := eng.QuickAddHost(ctx, "dev@10.0.0.10:2222")
	if err != nil || !added || h1.Host != "10.0.0.10" || h1.User != "dev" || h1.Port != 2222 {
		t.Fatalf("QuickAddHost valid = (%+v, %v, %v)", h1, added, err)
	}
	_, addedDup, err := eng.QuickAddHost(ctx, "dev@10.0.0.10:2222")
	if err != nil || addedDup {
		t.Fatalf("QuickAddHost duplicate expected (added=false, err=nil), got (%v, %v)", addedDup, err)
	}

	// UpsertHost: invalid, add new, edit preserving tunnels, edit replacing tunnels.
	if _, err := eng.UpsertHost(ctx, HostEntry{Host: "-bad"}); err == nil {
		t.Fatal("expected UpsertHost validation error")
	}
	h2, err := eng.UpsertHost(ctx, HostEntry{
		ID:      "ssh-gpu",
		Name:    "gpu-box",
		Host:    "10.0.0.20",
		User:    "ml",
		Tunnels: []PortForwardRule{{ID: "pf-1", Label: "Jupyter", RemotePort: 8888}},
	})
	if err != nil || h2.ID != "ssh-gpu" {
		t.Fatalf("UpsertHost add = (%+v, %v)", h2, err)
	}
	// Update without Tunnels preserves existing Tunnels.
	h2Updated, err := eng.UpsertHost(ctx, HostEntry{
		ID:    "ssh-gpu",
		Name:  "gpu-box-v2",
		Host:  "10.0.0.20",
		User:  "ml",
		Notes: "A100",
	})
	if err != nil || len(h2Updated.Tunnels) != 1 || h2Updated.Tunnels[0].ID != "pf-1" || h2Updated.Notes != "A100" {
		t.Fatalf("UpsertHost update should preserve tunnels: %+v err=%v", h2Updated, err)
	}

	// findHostByQueryLocked: empty, exact ID/Name/Host, substring Name/Host, miss.
	eng.mu.RLock()
	if eng.findHostByQueryLocked("") != nil {
		t.Fatal("expected nil for empty query")
	}
	if h := eng.findHostByQueryLocked("SSH-GPU"); h == nil || h.ID != "ssh-gpu" {
		t.Fatalf("expected exact ID match, got %+v", h)
	}
	if h := eng.findHostByQueryLocked("GPU-BOX-V2"); h == nil || h.ID != "ssh-gpu" {
		t.Fatalf("expected exact Name match, got %+v", h)
	}
	if h := eng.findHostByQueryLocked("10.0.0.10"); h == nil || h.ID != h1.ID {
		t.Fatalf("expected exact Host match, got %+v", h)
	}
	if h := eng.findHostByQueryLocked("box-v2"); h == nil || h.ID != "ssh-gpu" {
		t.Fatalf("expected substring Name match, got %+v", h)
	}
	if h := eng.findHostByQueryLocked("0.0.20"); h == nil || h.ID != "ssh-gpu" {
		t.Fatalf("expected substring Host match, got %+v", h)
	}
	if eng.findHostByQueryLocked("nonexistent-xyz") != nil {
		t.Fatal("expected nil for unmatched query")
	}
	eng.mu.RUnlock()

	// mergeHostsLocked: skips invalid, deduplicates endpoint, disambiguates colliding ID.
	eng.mu.Lock()
	addedMerge := eng.mergeHostsLocked([]HostEntry{
		{Host: "-oEvil"},
		{ID: "ssh-gpu", Name: "other-name", Host: "10.0.0.30", User: "ops"}, // colliding ID, distinct host
	})
	eng.mu.Unlock()
	if addedMerge != 1 {
		t.Fatalf("expected 1 merged host with disambiguated ID, got %d", addedMerge)
	}

	// ImportSSHConfig: missing file errors; custom valid file imports & deduplicates on re-import.
	if _, _, err := eng.ImportSSHConfig(ctx); err == nil {
		t.Fatal("expected ImportSSHConfig error on missing file")
	}
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	sshDir := filepath.Join(tmpHome, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sshDir, "config"), []byte("Host cfg-box\n  HostName 10.10.0.5\n  User ubuntu\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Empty sshConfigPath falls back to DefaultSSHConfigPath().
	eng.mu.Lock()
	eng.sshConfigPath = ""
	eng.selectedHostID = ""
	eng.mu.Unlock()

	addedCfg, totalCfg, err := eng.ImportSSHConfig(ctx)
	if err != nil || addedCfg != 1 || totalCfg != 1 {
		t.Fatalf("ImportSSHConfig first = (%d, %d, %v)", addedCfg, totalCfg, err)
	}
	addedCfg2, totalCfg2, err := eng.ImportSSHConfig(ctx)
	if err != nil || addedCfg2 != 0 || totalCfg2 != 1 {
		t.Fatalf("ImportSSHConfig second = (%d, %d, %v)", addedCfg2, totalCfg2, err)
	}

	// SetPreferredTerminal & SetLocalServeBin.
	eng.SetPreferredTerminal(ctx, "  Ghostty ")
	eng.SetLocalServeBin(ctx, "  /usr/local/bin/mycode-serve  ")
	snap := eng.Snapshot(ctx)
	if snap.PreferredTerminal != "ghostty" || snap.LocalServeBin != "/usr/local/bin/mycode-serve" {
		t.Fatalf("unexpected prefs: term=%q bin=%q", snap.PreferredTerminal, snap.LocalServeBin)
	}
	eng.SetPreferredTerminal(ctx, "   ")
	if eng.Snapshot(ctx).PreferredTerminal != "auto" {
		t.Fatal("expected blank preferred terminal to reset to 'auto'")
	}

	// RemoveHost: missing -> false; existing resets editingHostID & selectedHostID.
	if eng.RemoveHost(ctx, "does-not-exist") {
		t.Fatal("expected false removing unknown host")
	}
	eng.mu.Lock()
	eng.selectedHostID = "ssh-gpu"
	eng.editingHostID = "ssh-gpu"
	eng.showHostForm = true
	eng.mu.Unlock()
	if !eng.RemoveHost(ctx, "ssh-gpu") {
		t.Fatal("expected true removing ssh-gpu")
	}
	afterRm := eng.Snapshot(ctx)
	if afterRm.EditingHostID != "" || afterRm.ShowHostForm || afterRm.SelectedHostID == "ssh-gpu" {
		t.Fatalf("unexpected state after RemoveHost: %+v", afterRm)
	}
}

func TestEngineTunnelsProbeServeTerminalAndMentions(t *testing.T) {
	ctx := context.Background()
	eng, _ := newTestEngine(t)

	tmp := t.TempDir()
	localBin := filepath.Join(tmp, "mycode-serve")
	if err := os.WriteFile(localBin, []byte("mock-serve-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	localSHA, err := fileSHA256(localBin)
	if err != nil {
		t.Fatal(err)
	}
	eng.SetLocalServeBin(ctx, localBin)

	host, err := eng.UpsertHost(ctx, HostEntry{
		ID:              "h-dev",
		Name:            "dev-cluster",
		Host:            "10.20.30.40",
		User:            "ubuntu",
		ProxyJump:       "ops@bastion:22",
		RemoteWorkDir:   "~/workspace/app",
		RemoteServePort: 9420,
		Notes:           "primary training node",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Missing host errors across engine operations.
	if _, err := eng.ProbeHost(ctx, "missing"); err == nil {
		t.Fatal("expected ProbeHost missing host error")
	}
	if _, err := eng.AddPortForward(ctx, "missing", PortForwardRule{RemotePort: 3000}); err == nil {
		t.Fatal("expected AddPortForward missing host error")
	}
	if eng.RemovePortForward(ctx, "missing", "pf-1") {
		t.Fatal("expected false RemovePortForward on missing host")
	}
	if _, _, err := eng.TogglePortForward(ctx, "missing", "pf-1"); err == nil {
		t.Fatal("expected TogglePortForward missing host error")
	}
	if _, err := eng.EnsureAndStartServeTunnel(ctx, "missing"); err == nil {
		t.Fatal("expected EnsureAndStartServeTunnel missing host error")
	}
	if _, err := eng.DeployServe(ctx, "missing", ""); err == nil {
		t.Fatal("expected DeployServe missing host error")
	}
	if _, err := eng.StartServe(ctx, "missing"); err == nil {
		t.Fatal("expected StartServe missing host error")
	}
	if err := eng.StopServe(ctx, "missing"); err == nil {
		t.Fatal("expected StopServe missing host error")
	}
	if _, err := eng.FetchServeLog(ctx, "missing"); err == nil {
		t.Fatal("expected FetchServeLog missing host error")
	}
	if _, _, err := eng.OpenTerminal("missing"); err == nil {
		t.Fatal("expected OpenTerminal missing host error")
	}
	if _, err := eng.ResolveMention("missing"); err == nil {
		t.Fatal("expected ResolveMention missing host error")
	}

	// Port forward add/dup/remove/toggle lifecycle.
	if _, err := eng.AddPortForward(ctx, host.ID, PortForwardRule{RemotePort: 0}); err == nil {
		t.Fatal("expected AddPortForward validation error")
	}
	r1, err := eng.AddPortForward(ctx, host.ID, PortForwardRule{ID: "pf-web", Label: "Web", RemotePort: 3000})
	if err != nil || r1.ID != "pf-web" {
		t.Fatalf("AddPortForward r1 = (%+v, %v)", r1, err)
	}
	// Duplicate ID is disambiguated automatically.
	r2, err := eng.AddPortForward(ctx, host.ID, PortForwardRule{ID: "pf-web", Label: "Web2", RemotePort: 3001})
	if err != nil || r2.ID == "pf-web" {
		t.Fatalf("expected disambiguated duplicate rule ID, got (%+v, %v)", r2, err)
	}
	if _, _, err := eng.TogglePortForward(ctx, host.ID, "no-such-rule"); err == nil {
		t.Fatal("expected TogglePortForward missing rule error")
	}
	// Start, then stop, then start-error.
	st, running, err := eng.TogglePortForward(ctx, host.ID, r1.ID)
	if err != nil || !running || !st.Running {
		t.Fatalf("TogglePortForward start = (%+v, %v, %v)", st, running, err)
	}
	stOff, runningOff, err := eng.TogglePortForward(ctx, host.ID, r1.ID)
	if err != nil || runningOff || stOff.Running {
		t.Fatalf("TogglePortForward stop = (%+v, %v, %v)", stOff, runningOff, err)
	}
	eng.tunnels.startProcess = func(_ context.Context, _ []string) (func() error, error) {
		return nil, errors.New("boom")
	}
	if _, runningErr, err := eng.TogglePortForward(ctx, host.ID, r1.ID); err == nil || runningErr {
		t.Fatalf("expected TogglePortForward start error, got (running=%v, err=%v)", runningErr, err)
	}
	eng.tunnels.startProcess = func(ctx context.Context, _ []string) (func() error, error) {
		return func() error { <-ctx.Done(); return nil }, nil
	}

	// RemovePortForward: missing rule -> false; existing rule -> true.
	if eng.RemovePortForward(ctx, host.ID, "no-rule") {
		t.Fatal("expected false removing missing rule")
	}
	if !eng.RemovePortForward(ctx, host.ID, r2.ID) {
		t.Fatal("expected true removing r2")
	}

	// EnsureAndStartServeTunnel: creates pf-serve, starts it, subsequent call returns active without error,
	// and after stop reuses existing rule.
	serveTun, err := eng.EnsureAndStartServeTunnel(ctx, host.ID)
	if err != nil || !serveTun.Running || serveTun.RuleID != "pf-serve" || serveTun.RemotePort != 9420 {
		t.Fatalf("EnsureAndStartServeTunnel create = (%+v, %v)", serveTun, err)
	}
	serveTun2, err := eng.EnsureAndStartServeTunnel(ctx, host.ID)
	if err != nil || !serveTun2.Running || serveTun2.LocalPort != serveTun.LocalPort {
		t.Fatalf("EnsureAndStartServeTunnel idempotent = (%+v, %v)", serveTun2, err)
	}
	eng.tunnels.Stop(host.ID, "pf-serve")
	serveTun3, err := eng.EnsureAndStartServeTunnel(ctx, host.ID)
	if err != nil || !serveTun3.Running || serveTun3.RuleID != "pf-serve" {
		t.Fatalf("EnsureAndStartServeTunnel restart existing = (%+v, %v)", serveTun3, err)
	}

	// ProbeHost unreachable -> reachable, DeployServe (upload + up-to-date + fail), StartServe, StopServe, FetchServeLog.
	uploaded := false
	failOps := false
	eng.runner = func(_ context.Context, name string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		if failOps {
			return []byte("ssh failed"), errors.New("exit 255")
		}
		if name == "scp" {
			uploaded = true
			return []byte("ok"), nil
		}
		switch {
		case strings.Contains(joined, "SERVE_SHA="):
			sha := "NONE"
			if uploaded {
				sha = localSHA
			}
			return []byte(strings.Join([]string{
				"OS=Linux",
				"ARCH=x86_64",
				"HOST=dev-cluster",
				"KERNEL=6.8.0",
				"CORES=8",
				"MEM=4096/32768",
				"LOAD=0.25 0.20 0.15",
				"DISK=100G free (20% used)",
				"SERVE_SHA=" + sha,
				"SERVE_PID=0",
				"TOOL:git=git version 2.45.0",
				"TOOL:docker=ok",
				"TOOL:mycode-serve=NONE",
			}, "\n")), nil
		case strings.Contains(joined, "nohup"):
			return []byte("PID=5511\n"), nil
		case strings.Contains(joined, "tail -n 25"):
			return []byte("serving on 127.0.0.1:9420\n"), nil
		default:
			return []byte("OK\n"), nil
		}
	}

	failOps = true
	pFail, err := eng.ProbeHost(ctx, host.ID)
	if err != nil || pFail.Reachable {
		t.Fatalf("expected unreachable probe result, got (%+v, %v)", pFail, err)
	}
	if _, err := eng.DeployServe(ctx, host.ID, ""); err == nil {
		t.Fatal("expected DeployServe error when host unreachable")
	}
	if _, err := eng.StartServe(ctx, host.ID); err == nil {
		t.Fatal("expected StartServe error")
	}
	if err := eng.StopServe(ctx, host.ID); err == nil {
		t.Fatal("expected StopServe error")
	}
	if _, err := eng.FetchServeLog(ctx, host.ID); err == nil {
		t.Fatal("expected FetchServeLog error")
	}

	failOps = false
	pOK, err := eng.ProbeHost(ctx, host.ID)
	if err != nil || !pOK.Reachable {
		t.Fatalf("expected reachable probe, got (%+v, %v)", pOK, err)
	}
	dep1, err := eng.DeployServe(ctx, host.ID, "")
	if err != nil || !dep1.Uploaded {
		t.Fatalf("DeployServe upload = (%+v, %v)", dep1, err)
	}
	dep2, err := eng.DeployServe(ctx, host.ID, localBin)
	if err != nil || dep2.Uploaded {
		t.Fatalf("DeployServe up-to-date = (%+v, %v)", dep2, err)
	}
	pid, err := eng.StartServe(ctx, host.ID)
	if err != nil || pid != 5511 {
		t.Fatalf("StartServe = (%d, %v)", pid, err)
	}
	if !eng.Snapshot(ctx).Probes[host.ID].ServeRunning || eng.Snapshot(ctx).Probes[host.ID].ServePID != 5511 {
		t.Fatal("expected probe state updated with ServeRunning=true and ServePID=5511")
	}
	logOut, err := eng.FetchServeLog(ctx, host.ID)
	if err != nil || logOut != "serving on 127.0.0.1:9420" {
		t.Fatalf("FetchServeLog = (%q, %v)", logOut, err)
	}
	if eng.Snapshot(ctx).ServeLogs[host.ID] != logOut {
		t.Fatal("expected ServeLogs cached in engine")
	}
	if err := eng.StopServe(ctx, host.ID); err != nil {
		t.Fatalf("StopServe: %v", err)
	}
	if eng.Snapshot(ctx).Probes[host.ID].ServeRunning {
		t.Fatal("expected ServeRunning=false after StopServe")
	}

	// OpenTerminal success & launcher failure.
	appName, sshCmd, err := eng.OpenTerminal(host.ID)
	if err != nil || appName != "Terminal" || !strings.Contains(sshCmd, "ubuntu@10.20.30.40") {
		t.Fatalf("OpenTerminal ok = (%q, %q, %v)", appName, sshCmd, err)
	}
	eng.terminalLaunch = func(_ HostEntry, _ string) (string, error) {
		return "", errors.New("osascript unavailable")
	}
	_, sshCmdFail, err := eng.OpenTerminal(host.ID)
	if err == nil || !strings.Contains(sshCmdFail, "ubuntu@10.20.30.40") {
		t.Fatalf("OpenTerminal err = (%q, %v)", sshCmdFail, err)
	}

	// SearchMentions & ResolveMention (by ID and by query/name) + rich markdown coverage.
	// Set one tool with empty version to exercise the no-version branch in buildMentionMarkdown.
	eng.mu.Lock()
	p := eng.probes[host.ID]
	p.Tools["docker"] = ToolInfo{Name: "docker", Installed: true, Version: ""}
	eng.probes[host.ID] = p
	eng.mu.Unlock()

	items := eng.SearchMentions("training", 0) // matches Notes, limit defaults to 10
	if len(items) != 1 || items[0].ID != host.ID || items[0].Badge != "linux/amd64" || !strings.Contains(items[0].Subtitle, "~/workspace/app") {
		t.Fatalf("unexpected SearchMentions by notes: %+v", items)
	}
	if none := eng.SearchMentions("no-such-host-query", 5); len(none) != 0 {
		t.Fatalf("expected 0 mentions for unmatched query, got %+v", none)
	}
	// Limit truncation test.
	_, _ = eng.UpsertHost(ctx, HostEntry{ID: "h-dev-2", Name: "dev-2", Host: "10.20.30.41"})
	if limited := eng.SearchMentions("", 1); len(limited) != 1 {
		t.Fatalf("expected limit=1 to return 1 item, got %d", len(limited))
	}

	resolvedByID, err := eng.ResolveMention(host.ID)
	if err != nil || resolvedByID.Item.Label != "dev-cluster" {
		t.Fatalf("ResolveMention by ID = (%+v, %v)", resolvedByID, err)
	}
	resolvedByName, err := eng.ResolveMention("dev-cluster")
	if err != nil || resolvedByName.Item.ID != host.ID {
		t.Fatalf("ResolveMention by name = (%+v, %v)", resolvedByName, err)
	}
	md := resolvedByName.ContextMarkdown
	for _, want := range []string{
		"### SSH Remote Host: dev-cluster",
		"**ProxyJump**: `ops@bastion:22`",
		"**WorkDir**: `~/workspace/app`",
		"**SSH Command**:",
		"**Platform**: `linux/amd64`",
		"**Memory**: 4096 / 32768 MB",
		"**Toolchain**: git 2.45.0, docker",
		"**Active Port Forwards**:",
		"**Notes**: primary training node",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("ResolveMention markdown missing %q:\n%s", want, md)
		}
	}
}

func TestEngineHelpersAndValidateFormHost(t *testing.T) {
	if got := shortSHA("abcdef0123456789"); got != "abcdef012345" {
		t.Fatalf("shortSHA long = %q", got)
	}
	if got := shortSHA("short"); got != "short" {
		t.Fatalf("shortSHA short = %q", got)
	}

	// sortedToolInfos includes defaults + sorted extras.
	tools := sortedToolInfos(map[string]ToolInfo{
		"git":  {Name: "git", Installed: true, Version: "2.45"},
		"zeta": {Name: "zeta", Installed: true, Version: "1.0"},
		"beta": {Name: "beta", Installed: true, Version: "2.0"},
	})
	if len(tools) != len(probedToolNames)+2 {
		t.Fatalf("expected %d sorted tools, got %d", len(probedToolNames)+2, len(tools))
	}
	if tools[0].Name != "git" || !tools[0].Installed || tools[len(tools)-2].Name != "beta" || tools[len(tools)-1].Name != "zeta" {
		t.Fatalf("unexpected sortedToolInfos order: %+v", tools)
	}

	// parseIntDefault, strParam, boolParam
	if parseIntDefault(float64(42), 1) != 42 || parseIntDefault(7, 1) != 7 || parseIntDefault(" 99 ", 1) != 99 || parseIntDefault("abc", 5) != 5 || parseIntDefault(nil, 5) != 5 {
		t.Fatal("parseIntDefault failed")
	}
	if strParam(nil, "k") != "" || strParam(map[string]any{"k": 123}, "k") != "" || strParam(map[string]any{"k": " hi "}, "k") != "hi" {
		t.Fatal("strParam failed")
	}
	if boolParam(nil, "k") || boolParam(map[string]any{"k": "true"}, "k") || !boolParam(map[string]any{"k": true}, "k") {
		t.Fatal("boolParam failed")
	}

	// validateFormHost error cases & valid cases.
	badForms := []map[string]any{
		{},
		{"host_addr": "10.0.0.1", "host_port": "0"},
		{"host_addr": "10.0.0.1", "host_port": 70000},
		{"host_addr": "10.0.0.1", "host_serve_port": "0"},
		{"host_addr": "10.0.0.1", "host_serve_port": 70000},
		{"host_addr": "10.0.0.1", "host_proxyjump": "-oEvil"},
	}
	for i, form := range badForms {
		if _, err := validateFormHost(form, ""); err == nil {
			t.Errorf("badForm %d: expected error for %+v", i, form)
		}
	}

	entryNew, err := validateFormHost(map[string]any{
		"host_addr":          "10.0.0.99",
		"host_user":          "ubuntu",
		"host_port":          "2222",
		"host_auth_idx":      float64(1),
		"host_identity":      "~/.ssh/id_ed25519",
		"host_proxyjump":     "ops@jump:22",
		"host_forward_agent": true,
		"host_workdir":       "~/code",
		"host_servedir":      "~/.mycode/remote",
		"host_serve_port":    float64(9450),
		"host_notes":         "gpu box",
	}, "")
	if err != nil {
		t.Fatalf("validateFormHost new failed: %v", err)
	}
	if entryNew.Name != "10.0.0.99" || entryNew.Auth != "key" || !entryNew.ForwardAgent || entryNew.Port != 2222 || entryNew.RemoteServePort != 9450 || !strings.HasPrefix(entryNew.ID, "ssh-10-0-0-99-") {
		t.Fatalf("unexpected entryNew: %+v", entryNew)
	}

	entryEdit, err := validateFormHost(map[string]any{
		"host_name": "renamed-box",
		"host_addr": "10.0.0.99",
	}, "existing-id")
	if err != nil || entryEdit.ID != "existing-id" || entryEdit.Name != "renamed-box" || entryEdit.Auth != "agent" {
		t.Fatalf("unexpected entryEdit: %+v err=%v", entryEdit, err)
	}
}

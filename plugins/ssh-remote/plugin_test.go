package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type memKV struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (m *memKV) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[col+":"+key]
	return v, 1, ok, nil
}

func (m *memKV) KVPut(_ context.Context, col, key string, value []byte, _ *int64, _ int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		m.data = map[string][]byte{}
	}
	m.data[col+":"+key] = append([]byte(nil), value...)
	return 1, nil
}

func TestSSHValidationAndArgumentInjectionDefense(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	badCases := []HostEntry{
		{Host: "-oProxyCommand=id"},
		{Host: "10.0.0.1;rm -rf /"},
		{Host: "dev@10.0.0.1"},
		{Host: "10.0.0.1", User: "-oUserKnownHostsFile=/dev/null"},
		{Host: "10.0.0.1", ProxyJump: "-oProxyCommand=id"},
		{Host: "10.0.0.1", ProxyJump: "bastion;id"},
		{Host: "10.0.0.1", IdentityFile: "-i/tmp/evil"},
		{Host: "10.0.0.1", RemoteServeDir: "~/.mycode;id"},
		{Host: "10.0.0.1", Port: 70000},
		{Host: "10.0.0.1", Tunnels: []PortForwardRule{{RemotePort: 0}}},
	}
	for i, tc := range badCases {
		if err := tc.Validate(); err == nil {
			t.Fatalf("case %d: expected validation error for %+v", i, tc)
		}
	}

	valid := HostEntry{
		ID:            "ssh-gpu",
		Name:          "gpu-dev",
		Host:          "100.64.0.12",
		User:          "ubuntu",
		Port:          2222,
		IdentityFile:  "~/.ssh/id_ed25519",
		ProxyJump:     "ops@bastion.internal:22",
		ForwardAgent:  true,
		RemoteWorkDir: "~/projects/my app",
	}.Normalized()
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid host failed validation: %v", err)
	}
	args, err := valid.BuildSSHArgs("uname -a")
	if err != nil {
		t.Fatalf("BuildSSHArgs: %v", err)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "-J ops@bastion.internal:22") || !strings.Contains(joined, "-A") || !strings.Contains(joined, "-- ubuntu@100.64.0.12 uname -a") {
		t.Fatalf("unexpected SSH args: %v", args)
	}
	cmdStr, err := valid.BuildInteractiveSSHCommand()
	if err != nil {
		t.Fatalf("BuildInteractiveSSHCommand: %v", err)
	}
	if !strings.Contains(cmdStr, "$HOME") || !strings.Contains(cmdStr, "projects/my app") {
		t.Fatalf("expected safely quoted workdir in interactive ssh cmd, got %q", cmdStr)
	}
}

func TestParseSSHConfigIncludeCycleAndProxyJump(t *testing.T) {
	dir := t.TempDir()
	confD := filepath.Join(dir, "config.d")
	if err := os.MkdirAll(confD, 0o700); err != nil {
		t.Fatal(err)
	}
	// Self-referencing include to ensure cycle guard terminates cleanly.
	incFile := filepath.Join(confD, "01-prod.conf")
	incContent := `
Include ../config
Host gpu-box
  HostName 10.20.0.8
  User ml
  Port 2200
  ProxyJump ops@jump.internal:22
  IdentityFile ~/.ssh/id_ml
  ForwardAgent yes
`
	if err := os.WriteFile(incFile, []byte(incContent), 0o600); err != nil {
		t.Fatal(err)
	}
	mainCfg := filepath.Join(dir, "config")
	mainContent := `
Include config.d/*.conf
Host *
  ServerAliveInterval 30
Host dev-api
  HostName 192.168.1.50
  User ubuntu
`
	if err := os.WriteFile(mainCfg, []byte(mainContent), 0o600); err != nil {
		t.Fatal(err)
	}

	hosts, err := ParseSSHConfig(mainCfg)
	if err != nil {
		t.Fatalf("ParseSSHConfig: %v", err)
	}
	if len(hosts) != 2 {
		t.Fatalf("expected 2 concrete hosts (wildcard skipped), got %d: %+v", len(hosts), hosts)
	}
	byName := map[string]HostEntry{}
	for _, h := range hosts {
		byName[h.Name] = h
	}
	gpu := byName["gpu-box"]
	if gpu.Host != "10.20.0.8" || gpu.User != "ml" || gpu.Port != 2200 || gpu.ProxyJump != "ops@jump.internal:22" || !gpu.ForwardAgent {
		t.Fatalf("unexpected gpu-box entry: %+v", gpu)
	}
	if byName["dev-api"].Host != "192.168.1.50" || byName["dev-api"].Port != 22 {
		t.Fatalf("unexpected dev-api entry: %+v", byName["dev-api"])
	}
}

func TestProbeDeployAndMultiPortTunnels(t *testing.T) {
	tmp := t.TempDir()
	localBin := filepath.Join(tmp, "mycode-serve-linux-arm64")
	if err := os.WriteFile(localBin, []byte("fake-mycode-serve-binary-v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	localSHA, err := fileSHA256(localBin)
	if err != nil {
		t.Fatal(err)
	}

	uploaded := false
	runner := func(_ context.Context, name string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch name {
		case "ssh":
			if strings.Contains(joined, "SERVE_SHA=") {
				sha := "NONE"
				if uploaded {
					sha = localSHA
				}
				return []byte(strings.Join([]string{
					"OS=Linux",
					"ARCH=aarch64",
					"HOST=gpu-dev-01",
					"KERNEL=6.8.0-generic",
					"CORES=16",
					"MEM=12288/65536",
					"LOAD=0.42 0.38 0.31",
					"DISK=180G free (35% used)",
					"SERVE_SHA=" + sha,
					"SERVE_PID=4242",
					"TOOL:git=git version 2.43.0",
					"TOOL:docker=Docker version 27.1.1, build abc",
					"TOOL:go=go version go1.24.2 linux/arm64",
					"TOOL:node=v22.11.0",
					"TOOL:python3=Python 3.12.3",
					"TOOL:claude=1.0.21 (Claude Code)",
					"TOOL:codex=NONE",
					"TOOL:mycode-serve=mycode-serve 0.1.0",
				}, "\n")), nil
			}
			if strings.Contains(joined, "mkdir -p") || strings.Contains(joined, "chmod 0700") {
				return []byte("OK"), nil
			}
			if strings.Contains(joined, "nohup") {
				return []byte("PID=9001\n"), nil
			}
			if strings.Contains(joined, "tail -n 25") {
				return []byte("2026-12-14 listening on 127.0.0.1:9420\n"), nil
			}
			return []byte("STOPPED\n"), nil
		case "scp":
			uploaded = true
			return []byte("uploaded"), nil
		default:
			return nil, errors.New("unexpected command: " + name)
		}
	}

	host := HostEntry{
		ID:              "ssh-gpu",
		Name:            "gpu-dev-01",
		Host:            "100.64.0.12",
		User:            "ubuntu",
		RemoteServePort: 9420,
	}.Normalized()

	// 1. Rich single-round-trip probe.
	probe := ProbeRemoteHost(context.Background(), host, runner)
	if !probe.Reachable || probe.OS != "linux" || probe.Arch != "arm64" || probe.CPUCores != 16 || probe.MemTotalMB != 65536 || !probe.ServeRunning || probe.ServePID != 4242 {
		t.Fatalf("unexpected probe result: %+v", probe)
	}
	if !probe.Tools["git"].Installed || probe.Tools["git"].Version != "2.43.0" || probe.Tools["codex"].Installed {
		t.Fatalf("unexpected probed tools: %+v", probe.Tools)
	}

	// 2. First deploy uploads via scp; second deploy detects matching SHA-256 and skips upload.
	dep1, err := DeployMyCodeServe(context.Background(), host, localBin, runner)
	if err != nil || !dep1.Uploaded || dep1.LocalSHA256 != localSHA {
		t.Fatalf("first deploy failed: res=%+v err=%v", dep1, err)
	}
	dep2, err := DeployMyCodeServe(context.Background(), host, localBin, runner)
	if err != nil || dep2.Uploaded {
		t.Fatalf("second deploy should skip upload when SHA matches: res=%+v err=%v", dep2, err)
	}

	// 3. Multi-port TunnelManager concurrently supervises multiple rules per host.
	tm := NewTunnelManager()
	defer tm.StopAll()
	tm.startProcess = func(ctx context.Context, _ []string) (func() error, error) {
		return func() error {
			<-ctx.Done()
			return nil
		}, nil
	}
	st1, err := tm.Start(context.Background(), host, PortForwardRule{ID: "pf-web", Label: "Web", RemotePort: 3000})
	if err != nil || !st1.Running || st1.LocalPort <= 0 {
		t.Fatalf("start tunnel 1: %+v err=%v", st1, err)
	}
	st2, err := tm.Start(context.Background(), host, PortForwardRule{ID: "pf-api", Label: "API", RemotePort: 8080})
	if err != nil || !st2.Running || st2.LocalPort == st1.LocalPort {
		t.Fatalf("start tunnel 2: %+v err=%v", st2, err)
	}
	if tm.ActiveCount() != 2 || tm.HostActiveCount(host.ID) != 2 {
		t.Fatalf("expected 2 active tunnels, got total=%d host=%d", tm.ActiveCount(), tm.HostActiveCount(host.ID))
	}
	tm.StopHost(host.ID)
	if tm.ActiveCount() != 0 {
		t.Fatalf("expected 0 active tunnels after StopHost, got %d", tm.ActiveCount())
	}
}

func TestLegacyMigrationSidecarRPCMentionsAndSDUI(t *testing.T) {
	tmp := t.TempDir()
	prefsPath := filepath.Join(tmp, "preferences.json")
	legacyJSON := `{"ssh_servers":[{"id":"ssh-legacy-1","name":"legacy-box","host":"10.0.1.9","user":"dev","port":2222,"remote_port":9420}]}`
	if err := os.WriteFile(prefsPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	sshCfgPath := filepath.Join(tmp, "ssh_config")
	if err := os.WriteFile(sshCfgPath, []byte("Host ml-node\n  HostName 100.64.0.88\n  User ubuntu\n  ProxyJump ops@bastion:22\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	kv := &memKV{}
	eng := newSSHEngine()
	eng.AttachKV(kv)
	eng.legacyPrefsPath = prefsPath
	eng.sshConfigPath = sshCfgPath
	eng.discoverEnvFn = func(_ context.Context) LocalSSHEnv {
		return LocalSSHEnv{
			SSHBinaryFound:     true,
			AgentAvailable:     true,
			AgentKeyCount:      2,
			ConfigPath:         sshCfgPath,
			ConfigExists:       true,
			ConfigHostCount:    1,
			LocalKeys:          []string{"~/.ssh/id_ed25519"},
			AvailableTerminals: []string{"auto", "ghostty", "terminal"},
		}
	}
	eng.runner = func(_ context.Context, name string, args ...string) ([]byte, error) {
		return []byte(strings.Join([]string{
			"OS=Linux",
			"ARCH=x86_64",
			"HOST=ml-node",
			"KERNEL=6.6.12",
			"CORES=32",
			"MEM=16384/131072",
			"LOAD=0.85 0.70 0.55",
			"DISK=420G free (28% used)",
			"SERVE_SHA=NONE",
			"SERVE_PID=0",
			"TOOL:git=git version 2.45.1",
			"TOOL:docker=Docker version 27.0.3",
			"TOOL:go=go version go1.24.0 linux/amd64",
			"TOOL:node=v22.9.0",
			"TOOL:python3=Python 3.12.2",
			"TOOL:claude=1.0.19",
			"TOOL:codex=NONE",
			"TOOL:mycode-serve=NONE",
		}, "\n")), nil
	}
	eng.tunnels.startProcess = func(ctx context.Context, _ []string) (func() error, error) {
		return func() error {
			<-ctx.Done()
			return nil
		}, nil
	}
	launchedTerm := ""
	eng.terminalLaunch = func(host HostEntry, preferred string) (string, error) {
		launchedTerm = host.Name + ":" + preferred
		return "Ghostty", nil
	}
	defer eng.Close()

	h := plugintest.StartPipeHarness(t, pluginID, func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, eng)
	})

	callOK := func(method string, params any, out any) {
		t.Helper()
		if err := h.Call(method, params, out); err != nil {
			t.Fatalf("RPC %s failed: %v", method, err)
		}
	}

	// 1. Legacy preferences.json ssh_servers auto-migrated once.
	snap := eng.Snapshot(context.Background())
	if len(snap.Hosts) != 1 || snap.Hosts[0].Name != "legacy-box" || snap.Hosts[0].Source != "migrated" {
		t.Fatalf("expected 1 migrated legacy host, got %+v", snap.Hosts)
	}

	// 2. Import ~/.ssh/config + probe + start tunnel via UI events.
	var resp sdui.UIResponse
	callOK("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "settings:ssh_settings",
		ActionID: "import_ssh_config",
	}, &resp)
	if err := sdui.ValidateTree(resp.Root); err != nil {
		t.Fatalf("invalid SDUI tree after import: %v", err)
	}

	snap = eng.Snapshot(context.Background())
	if len(snap.Hosts) != 2 {
		t.Fatalf("expected 2 hosts after import, got %d", len(snap.Hosts))
	}
	mlID := snap.Hosts[1].ID

	callOK("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "settings:ssh_settings",
		ActionID: "probe_host:" + mlID,
	}, &resp)

	callOK("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "settings:ssh_settings",
		ActionID: "preset_tunnel:" + mlID + ":Web:3000",
	}, &resp)

	snap = eng.Snapshot(context.Background())
	if len(snap.Hosts[1].Tunnels) != 1 {
		t.Fatalf("expected 1 port forward rule on ml-node, got %+v", snap.Hosts[1].Tunnels)
	}
	ruleID := snap.Hosts[1].Tunnels[0].ID
	callOK("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "settings:ssh_settings",
		ActionID: "toggle_tunnel:" + mlID + ":" + ruleID,
	}, &resp)
	if eng.tunnels.ActiveCount() != 1 {
		t.Fatalf("expected 1 active tunnel after toggle, got %d", eng.tunnels.ActiveCount())
	}

	// Launch terminal via UI event.
	callOK("ui.handle_event", sdui.UIEvent{
		PluginID: pluginID,
		ViewID:   "settings:ssh_settings",
		ActionID: "open_terminal:" + mlID,
	}, &resp)
	if launchedTerm != "ml-node:auto" {
		t.Fatalf("expected terminal launcher called for ml-node:auto, got %q", launchedTerm)
	}

	// 3. Test /ssh composer command and @ssh mention provider.
	var cmdResp sidecar.ComposerCommandInvokeResponse
	callOK("composer.invoke_command", sidecar.ComposerCommandInvokeRequest{Name: "ssh"}, &cmdResp)
	if !cmdResp.Handled || cmdResp.OpenPluginTab == nil || cmdResp.OpenPluginTab.Route != "ssh-remote" {
		t.Fatalf("unexpected /ssh command response: %+v", cmdResp)
	}

	var mSearch sidecar.MentionSearchResponse
	callOK("composer.mention_search", sidecar.MentionSearchRequest{Prefix: "ssh", Query: "ml"}, &mSearch)
	if len(mSearch.Items) != 1 || mSearch.Items[0].Label != "ml-node" {
		t.Fatalf("unexpected @ssh mention search: %+v", mSearch)
	}
	if !strings.Contains(mSearch.Items[0].ContextMarkdown, "linux/amd64") || !strings.Contains(mSearch.Items[0].ContextMarkdown, "Active Port Forwards") {
		t.Fatalf("expected rich mention markdown with platform and active tunnel, got:\n%s", mSearch.Items[0].ContextMarkdown)
	}

	// 4. Validate all three SDUI surfaces (Settings + detail tabs, Page Workbench, Right Sidebar Inspector).
	for _, tabIdx := range []int{0, 1, 2} {
		var tabResp sdui.UIResponse
		callOK("ui.handle_event", sdui.UIEvent{
			PluginID:   pluginID,
			ViewID:     "settings:ssh_settings",
			ActionID:   "set_detail_tab",
			FormValues: map[string]any{"detail_tab_idx": tabIdx},
		}, &tabResp)
		if err := sdui.ValidateTree(tabResp.Root); err != nil {
			t.Fatalf("invalid SDUI tree for detail tab %d: %v", tabIdx, err)
		}
	}
	// Reset to tab 0 (Environment Checkup) for screenshot dump.
	callOK("ui.handle_event", sdui.UIEvent{
		PluginID:   pluginID,
		ViewID:     "settings:ssh_settings",
		ActionID:   "set_detail_tab",
		FormValues: map[string]any{"detail_tab_idx": 0},
	}, &resp)

	for _, vr := range []sdui.ViewRequest{
		{ViewID: "settings:ssh_settings", Kind: "settings"},
		{ViewID: "page:ssh-remote", Kind: "page", Route: "ssh-remote"},
		{ViewID: "inspector:ssh_panel", Kind: "inspector", PanelID: "ssh_panel"},
	} {
		var viewResp sdui.UIResponse
		callOK("ui.render_view", vr, &viewResp)
		if err := sdui.ValidateTree(viewResp.Root); err != nil {
			t.Fatalf("invalid SDUI tree for %s: %v", vr.ViewID, err)
		}
		if vr.Kind == "settings" {
			if dumpPath := os.Getenv("MYCODE_DUMP_SSH_SDUI"); dumpPath != "" {
				b, _ := json.MarshalIndent(viewResp, "", "  ")
				_ = os.WriteFile(dumpPath, b, 0o600)
			}
		}
	}

	// 5. Idempotency check: reloading with same KV must not re-migrate deleted legacy host.
	eng.RemoveHost(context.Background(), "ssh-legacy-1")
	eng2 := newSSHEngine()
	eng2.AttachKV(kv)
	eng2.legacyPrefsPath = prefsPath
	eng2.LoadPersisted(context.Background())
	if len(eng2.Snapshot(context.Background()).Hosts) != 1 {
		t.Fatalf("expected deleted legacy host not to be re-migrated, got %+v", eng2.Snapshot(context.Background()).Hosts)
	}
	_ = time.Second
}

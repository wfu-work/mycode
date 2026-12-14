package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestBuildServerAllRPCHandlersAndComposer(t *testing.T) {
	tmp := t.TempDir()
	sshCfgPath := filepath.Join(tmp, "ssh_config")
	if err := os.WriteFile(sshCfgPath, []byte("Host rpc-box\n  HostName 10.50.0.1\n  User ubuntu\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	localBin := filepath.Join(tmp, "mycode-serve")
	if err := os.WriteFile(localBin, []byte("rpc-serve-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	localSHA, err := fileSHA256(localBin)
	if err != nil {
		t.Fatal(err)
	}

	eng, _ := newTestEngine(t)
	eng.sshConfigPath = sshCfgPath
	eng.localServeBin = localBin

	uploaded := false
	failRunner := false
	eng.runner = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if failRunner {
			return []byte("rpc ssh failure"), errors.New("exit 255")
		}
		joined := strings.Join(args, " ")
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
			return []byte("OS=Linux\nARCH=amd64\nHOST=rpc-box\nCORES=4\nMEM=1024/8192\nSERVE_SHA=" + sha + "\nSERVE_PID=0\nTOOL:git=git version 2.44.0\n"), nil
		case strings.Contains(joined, "nohup"):
			return []byte("PID=8088\n"), nil
		default:
			return []byte("STOPPED\n"), nil
		}
	}

	h := plugintest.StartPipeHarness(t, pluginID, func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, eng)
	})

	// 1. Invalid JSON params must return CodeInvalidParams on every parameterized RPC method.
	for _, method := range []string{
		"ssh.hosts.upsert",
		"ssh.hosts.remove",
		"ssh.probe",
		"ssh.tunnel.add",
		"ssh.tunnel.toggle",
		"ssh.serve.deploy",
		"ssh.serve.start",
		"ssh.serve.stop",
	} {
		err := h.Call(method, "not-an-object", nil)
		var rpcErr *sidecar.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != sidecar.CodeInvalidParams {
			t.Errorf("%s with invalid params: expected CodeInvalidParams, got %v", method, err)
		}
	}

	// 2. ssh.status & ssh.hosts.list
	var statusSnap EngineSnapshot
	if err := h.Call("ssh.status", map[string]any{}, &statusSnap); err != nil {
		t.Fatalf("ssh.status: %v", err)
	}
	var listResp struct {
		Hosts         []HostEntry    `json:"hosts"`
		ActiveTunnels []TunnelStatus `json:"active_tunnels"`
	}
	if err := h.Call("ssh.hosts.list", map[string]any{}, &listResp); err != nil || len(listResp.Hosts) != 0 {
		t.Fatalf("ssh.hosts.list initial = (%+v, %v)", listResp, err)
	}

	// 3. ssh.config.import (missing file error, then success)
	eng.mu.Lock()
	eng.sshConfigPath = filepath.Join(tmp, "missing-cfg")
	eng.mu.Unlock()
	if err := h.Call("ssh.config.import", map[string]any{}, nil); err == nil {
		t.Fatal("expected ssh.config.import error for missing file")
	}
	eng.mu.Lock()
	eng.sshConfigPath = sshCfgPath
	eng.mu.Unlock()
	var impResp struct {
		Added int `json:"added"`
		Total int `json:"total"`
	}
	if err := h.Call("ssh.config.import", map[string]any{}, &impResp); err != nil || impResp.Added != 1 || impResp.Total != 1 {
		t.Fatalf("ssh.config.import = (%+v, %v)", impResp, err)
	}

	// 4. ssh.hosts.upsert
	var upserted HostEntry
	if err := h.Call("ssh.hosts.upsert", HostEntry{ID: "h-rpc", Name: "api-node", Host: "10.50.0.2", User: "dev"}, &upserted); err != nil || upserted.ID != "h-rpc" {
		t.Fatalf("ssh.hosts.upsert = (%+v, %v)", upserted, err)
	}

	// 5. ssh.probe
	var probeRes ProbeResult
	if err := h.Call("ssh.probe", map[string]any{"id": "h-rpc"}, &probeRes); err != nil || !probeRes.Reachable || probeRes.OS != "linux" {
		t.Fatalf("ssh.probe = (%+v, %v)", probeRes, err)
	}

	// 6. ssh.tunnel.add & ssh.tunnel.toggle (start, stop, error on missing rule)
	var addedRule PortForwardRule
	if err := h.Call("ssh.tunnel.add", map[string]any{
		"host_id": "h-rpc",
		"rule":    PortForwardRule{ID: "pf-api", Label: "API", RemotePort: 8080},
	}, &addedRule); err != nil || addedRule.ID != "pf-api" {
		t.Fatalf("ssh.tunnel.add = (%+v, %v)", addedRule, err)
	}
	var togResp struct {
		Running bool         `json:"running"`
		Status  TunnelStatus `json:"status"`
	}
	if err := h.Call("ssh.tunnel.toggle", map[string]any{"host_id": "h-rpc", "rule_id": "pf-api"}, &togResp); err != nil || !togResp.Running {
		t.Fatalf("ssh.tunnel.toggle start = (%+v, %v)", togResp, err)
	}
	if err := h.Call("ssh.tunnel.toggle", map[string]any{"host_id": "h-rpc", "rule_id": "pf-api"}, &togResp); err != nil || togResp.Running {
		t.Fatalf("ssh.tunnel.toggle stop = (%+v, %v)", togResp, err)
	}
	if err := h.Call("ssh.tunnel.toggle", map[string]any{"host_id": "h-rpc", "rule_id": "missing"}, nil); err == nil {
		t.Fatal("expected error toggling missing tunnel rule")
	}

	// 7. ssh.serve.deploy, ssh.serve.start, ssh.serve.stop (success & error paths)
	var depRes DeployResult
	if err := h.Call("ssh.serve.deploy", map[string]any{"host_id": "h-rpc", "local_binary": localBin}, &depRes); err != nil || !depRes.Uploaded {
		t.Fatalf("ssh.serve.deploy = (%+v, %v)", depRes, err)
	}
	var startResp struct {
		PID int `json:"pid"`
	}
	if err := h.Call("ssh.serve.start", map[string]any{"host_id": "h-rpc"}, &startResp); err != nil || startResp.PID != 8088 {
		t.Fatalf("ssh.serve.start = (%+v, %v)", startResp, err)
	}
	var stopResp struct {
		Stopped bool `json:"stopped"`
	}
	if err := h.Call("ssh.serve.stop", map[string]any{"host_id": "h-rpc"}, &stopResp); err != nil || !stopResp.Stopped {
		t.Fatalf("ssh.serve.stop = (%+v, %v)", stopResp, err)
	}
	if err := h.Call("ssh.serve.start", map[string]any{"host_id": "missing"}, nil); err == nil {
		t.Fatal("expected ssh.serve.start error on missing host")
	}
	if err := h.Call("ssh.serve.stop", map[string]any{"host_id": "missing"}, nil); err == nil {
		t.Fatal("expected ssh.serve.stop error on missing host")
	}

	// 8. Composer /ssh command variants (other command, probe ok, probe fail, probe unknown)
	var cmdResp sidecar.ComposerCommandInvokeResponse
	if err := h.Call("composer.invoke_command", sidecar.ComposerCommandInvokeRequest{Name: "other"}, &cmdResp); err != nil || cmdResp.Handled {
		t.Fatalf("other command expected Handled=false, got (%+v, %v)", cmdResp, err)
	}
	if err := h.Call("composer.invoke_command", sidecar.ComposerCommandInvokeRequest{Name: "ssh", Args: "probe api-node"}, &cmdResp); err != nil || !cmdResp.Handled || cmdResp.Toast == nil || cmdResp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("/ssh probe ok = (%+v, %v)", cmdResp, err)
	}
	failRunner = true
	if err := h.Call("composer.invoke_command", sidecar.ComposerCommandInvokeRequest{Name: "ssh", Args: "probe api-node"}, &cmdResp); err != nil || !cmdResp.Handled || cmdResp.Toast == nil || cmdResp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("/ssh probe fail = (%+v, %v)", cmdResp, err)
	}
	failRunner = false
	if err := h.Call("composer.invoke_command", sidecar.ComposerCommandInvokeRequest{Name: "ssh", Args: "probe unknown-host"}, &cmdResp); err != nil || !cmdResp.Handled || cmdResp.Toast == nil || cmdResp.Toast.Tone != sdui.ToneAccent {
		t.Fatalf("/ssh probe unknown = (%+v, %v)", cmdResp, err)
	}

	// 9. Composer @ssh mention resolve by ID, by @ssh:<name> token, and missing error.
	var resResp sidecar.MentionResolveResponse
	if err := h.Call("composer.mention_resolve", sidecar.MentionResolveRequest{ID: "h-rpc"}, &resResp); err != nil || resResp.Item.ID != "h-rpc" {
		t.Fatalf("mention_resolve by ID = (%+v, %v)", resResp, err)
	}
	if err := h.Call("composer.mention_resolve", sidecar.MentionResolveRequest{Token: "@ssh:api-node"}, &resResp); err != nil || resResp.Item.ID != "h-rpc" {
		t.Fatalf("mention_resolve by Token = (%+v, %v)", resResp, err)
	}
	if err := h.Call("composer.mention_resolve", sidecar.MentionResolveRequest{Token: "@ssh:nobody"}, &resResp); err == nil {
		t.Fatal("expected mention_resolve error for unknown host")
	}

	// 10. ssh.hosts.remove
	var rmResp struct {
		Removed bool `json:"removed"`
	}
	if err := h.Call("ssh.hosts.remove", map[string]any{"id": "h-rpc"}, &rmResp); err != nil || !rmResp.Removed {
		t.Fatalf("ssh.hosts.remove = (%+v, %v)", rmResp, err)
	}
}

func TestUIEventsAndSDUICoverageAllStates(t *testing.T) {
	tmp := t.TempDir()
	sshCfgPath := filepath.Join(tmp, "ssh_config")
	if err := os.WriteFile(sshCfgPath, []byte("Host cfg-node\n  HostName 10.60.0.1\n  User ubuntu\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	localBin := filepath.Join(tmp, "mycode-serve")
	if err := os.WriteFile(localBin, []byte("ui-serve-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	localSHA, err := fileSHA256(localBin)
	if err != nil {
		t.Fatal(err)
	}

	eng, _ := newTestEngine(t)
	eng.sshConfigPath = sshCfgPath

	agentOn := false
	agentKeys := 0
	cfgExists := false
	eng.discoverEnvFn = func(_ context.Context) LocalSSHEnv {
		keys := []string{"~/.ssh/id_ed25519"}
		if !agentOn {
			keys = nil
		}
		return LocalSSHEnv{
			SSHBinaryFound:     true,
			AgentAvailable:     agentOn,
			AgentKeyCount:      agentKeys,
			ConfigPath:         sshCfgPath,
			ConfigExists:       cfgExists,
			ConfigHostCount:    1,
			LocalKeys:          keys,
			AvailableTerminals: []string{"auto", "ghostty", "terminal"},
		}
	}

	uploaded := false
	failSSH := false
	eng.runner = func(_ context.Context, name string, args ...string) ([]byte, error) {
		if failSSH {
			return []byte("connection timed out"), errors.New("exit 255")
		}
		joined := strings.Join(args, " ")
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
				"ARCH=arm64",
				"HOST=cfg-node",
				"KERNEL=6.8.0",
				"CORES=0",
				"MEM=0/16384",
				"LOAD=0.10 0.12 0.14",
				"DISK=90G free (10% used)",
				"SERVE_SHA=" + sha,
				"SERVE_PID=0",
				"TOOL:git=git version 2.45.0",
				"TOOL:docker=NONE",
			}, "\n")), nil
		case strings.Contains(joined, "nohup"):
			return []byte("PID=31337\n"), nil
		case strings.Contains(joined, "tail -n 25"):
			return []byte("2026-12-14 mycode-serve ready\n"), nil
		default:
			return []byte("STOPPED\n"), nil
		}
	}

	h := plugintest.StartPipeHarness(t, pluginID, func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, eng)
	})

	sendEvent := func(viewID, actionID string, form map[string]any) sdui.UIResponse {
		t.Helper()
		var resp sdui.UIResponse
		if err := h.Call("ui.handle_event", sdui.UIEvent{
			PluginID:   pluginID,
			ViewID:     viewID,
			ActionID:   actionID,
			FormValues: form,
		}, &resp); err != nil {
			t.Fatalf("ui.handle_event(%s, %s) failed: %v", viewID, actionID, err)
		}
		if err := sdui.ValidateTree(resp.Root); err != nil {
			t.Fatalf("invalid SDUI tree for (%s, %s): %v", viewID, actionID, err)
		}
		return resp
	}

	// 1. Empty state across all three surfaces (0 hosts, agent unavailable, config missing).
	for _, vr := range []sdui.ViewRequest{
		{ViewID: "settings:ssh_settings", Kind: "settings"},
		{ViewID: "page:ssh-remote", Kind: "page", Route: "ssh-remote"},
		{ViewID: "inspector:ssh_panel", Kind: "inspector", PanelID: "ssh_panel"},
	} {
		plugintest.RunUICompliance(t, h, vr)
	}

	// 2. refresh_env: agent unavailable -> agent live with 0 keys -> agent live with 2 keys.
	resp := sendEvent("inspector:ssh_panel", "refresh_env", nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneNeutral {
		t.Fatalf("expected neutral toast when agent unavailable, got %+v", resp.Toast)
	}
	agentOn = true
	agentKeys = 0
	cfgExists = true
	_ = sendEvent("settings:ssh_settings", "refresh_env", nil)
	agentKeys = 2
	resp = sendEvent("page:ssh-remote", "refresh_env", nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast when agent available, got %+v", resp.Toast)
	}

	// 3. set_preferred_terminal: valid index and out-of-range clamp.
	_ = sendEvent("settings:ssh_settings", "set_preferred_terminal", map[string]any{"preferred_terminal_idx": 1})
	if eng.Snapshot(context.Background()).PreferredTerminal != "ghostty" {
		t.Fatalf("expected ghostty preferred terminal")
	}
	_ = sendEvent("settings:ssh_settings", "set_preferred_terminal", map[string]any{"preferred_terminal_idx": 99})
	if eng.Snapshot(context.Background()).PreferredTerminal != "auto" {
		t.Fatalf("expected out-of-range terminal idx to clamp to auto")
	}

	// 4. quick_add_host: error, added, duplicate.
	resp = sendEvent("settings:ssh_settings", "quick_add_host", map[string]any{"quick_spec": "-oEvil"})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast for invalid quick_spec, got %+v", resp.Toast)
	}
	resp = sendEvent("settings:ssh_settings", "quick_add_host", map[string]any{"quick_spec": "dev@10.60.0.2:22"})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast for quick add, got %+v", resp.Toast)
	}
	resp = sendEvent("settings:ssh_settings", "quick_add_host", map[string]any{"quick_spec": "dev@10.60.0.2:22"})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneNeutral {
		t.Fatalf("expected neutral toast for duplicate quick add, got %+v", resp.Toast)
	}

	// 5. import_ssh_config: missing file error, added > 0, already imported.
	eng.mu.Lock()
	eng.sshConfigPath = filepath.Join(tmp, "missing-cfg")
	eng.mu.Unlock()
	resp = sendEvent("settings:ssh_settings", "import_ssh_config", nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast on missing ssh config, got %+v", resp.Toast)
	}
	eng.mu.Lock()
	eng.sshConfigPath = sshCfgPath
	eng.mu.Unlock()
	resp = sendEvent("settings:ssh_settings", "import_ssh_config", nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast on config import, got %+v", resp.Toast)
	}
	resp = sendEvent("settings:ssh_settings", "import_ssh_config", nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneNeutral {
		t.Fatalf("expected neutral toast on duplicate config import, got %+v", resp.Toast)
	}

	// 6. Host editor form events: toggle open/close, open_new_host_form, cancel_host_form, save_host_form (invalid & valid), edit_host.
	_ = sendEvent("settings:ssh_settings", "toggle_host_form", nil) // open (renders buildHostEditorForm in add mode + switchRow)
	_ = sendEvent("settings:ssh_settings", "toggle_host_form", nil) // close
	_ = sendEvent("page:ssh-remote", "open_new_host_form", nil)     // open
	resp = sendEvent("page:ssh-remote", "save_host_form", map[string]any{"host_addr": ""})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast for invalid form host, got %+v", resp.Toast)
	}
	resp = sendEvent("page:ssh-remote", "save_host_form", map[string]any{
		"host_name":          "gpu-form",
		"host_addr":          "10.60.0.9",
		"host_user":          "ubuntu",
		"host_port":          "2222",
		"host_auth_idx":      1,
		"host_identity":      "~/.ssh/id_ed25519",
		"host_proxyjump":     "ops@bastion:22",
		"host_workdir":       "~/src",
		"host_notes":         "from form",
		"host_forward_agent": true,
	})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast saving form host, got %+v", resp.Toast)
	}
	formHostID := eng.Snapshot(context.Background()).SelectedHostID

	// Edit mode renders buildHostEditorForm with Auth == "key" and existing fields, then cancel.
	_ = sendEvent("settings:ssh_settings", "edit_host:"+formHostID, nil)
	_ = sendEvent("settings:ssh_settings", "cancel_host_form", nil)

	// Select host & render unprobed panel + copy_ssh_cmd.
	_ = sendEvent("settings:ssh_settings", "select_host:"+formHostID, nil)
	resp = sendEvent("settings:ssh_settings", "copy_ssh_cmd:"+formHostID, nil)
	if !strings.Contains(resp.CopyText, "ubuntu@10.60.0.9") {
		t.Fatalf("expected CopyText with ssh command, got %q", resp.CopyText)
	}

	// 7. probe_host: missing, unreachable (renders unreachable env panel + inspector danger tone), reachable (renders MemTotalMB>0 & CPUCores==0 & tool with empty version).
	resp = sendEvent("settings:ssh_settings", "probe_host:nonexistent", nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast for missing probe host, got %+v", resp.Toast)
	}
	failSSH = true
	resp = sendEvent("settings:ssh_settings", "probe_host:"+formHostID, nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast for unreachable probe, got %+v", resp.Toast)
	}
	// Render inspector while host is unreachable (exercises danger tone branch in renderSSHInspector).
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "inspector:ssh_panel", Kind: "inspector", PanelID: "ssh_panel"})

	failSSH = false
	resp = sendEvent("settings:ssh_settings", "probe_host:"+formHostID, nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast for reachable probe, got %+v", resp.Toast)
	}
	// Set an installed tool with empty version to exercise the "installed" fallback in buildHostEnvPanel.
	eng.mu.Lock()
	p := eng.probes[formHostID]
	p.Tools["node"] = ToolInfo{Name: "node", Installed: true, Version: ""}
	eng.probes[formHostID] = p
	eng.mu.Unlock()
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:ssh_settings", Kind: "settings"})

	// 8. open_terminal: success & failure (sets CopyText + warning toast + warn audit tone).
	resp = sendEvent("settings:ssh_settings", "open_terminal:"+formHostID, nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast on open_terminal, got %+v", resp.Toast)
	}
	eng.terminalLaunch = func(_ HostEntry, _ string) (string, error) {
		return "", errors.New("terminal blocked")
	}
	resp = sendEvent("settings:ssh_settings", "open_terminal:"+formHostID, nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneWarning || resp.CopyText == "" {
		t.Fatalf("expected warning toast & CopyText on terminal launch failure, got %+v", resp)
	}

	// 9. Detail tabs (including out-of-range clamp) and Tunnels tab events.
	_ = sendEvent("settings:ssh_settings", "set_detail_tab", map[string]any{"detail_tab_idx": 9}) // clamps to 0
	_ = sendEvent("settings:ssh_settings", "set_detail_tab", map[string]any{"detail_tab_idx": 1}) // Tunnels tab (empty state)

	// preset_tunnel: malformed, invalid port, valid.
	_ = sendEvent("settings:ssh_settings", "preset_tunnel:malformed", nil)
	resp = sendEvent("settings:ssh_settings", "preset_tunnel:"+formHostID+":Bad:0", nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast for invalid preset_tunnel port, got %+v", resp.Toast)
	}
	_ = sendEvent("settings:ssh_settings", "preset_tunnel:"+formHostID+":Web:3000", nil)

	// add_tunnel: invalid & valid (with explicit LocalPort > 0 to exercise fixed local port rendering).
	resp = sendEvent("settings:ssh_settings", "add_tunnel:"+formHostID, map[string]any{"pf_label": "Bad", "pf_remote_port": "0"})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast for invalid add_tunnel, got %+v", resp.Toast)
	}
	resp = sendEvent("settings:ssh_settings", "add_tunnel:"+formHostID, map[string]any{
		"pf_label":       "FixedPort",
		"pf_local_port":  "18080",
		"pf_remote_port": "8080",
	})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast for add_tunnel, got %+v", resp.Toast)
	}

	// Grab rule IDs.
	var webRuleID, fixedRuleID string
	for _, hItem := range eng.Snapshot(context.Background()).Hosts {
		if hItem.ID == formHostID {
			webRuleID = hItem.Tunnels[0].ID
			fixedRuleID = hItem.Tunnels[1].ID
		}
	}

	// toggle_tunnel: malformed, error, start, open_tunnel_url, copy_tunnel_url, stop, remove_tunnel.
	_ = sendEvent("settings:ssh_settings", "toggle_tunnel:malformed", nil)
	resp = sendEvent("settings:ssh_settings", "toggle_tunnel:"+formHostID+":no-rule", nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast for missing toggle_tunnel rule, got %+v", resp.Toast)
	}
	resp = sendEvent("settings:ssh_settings", "toggle_tunnel:"+formHostID+":"+webRuleID, nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast starting tunnel, got %+v", resp.Toast)
	}
	resp = sendEvent("settings:ssh_settings", "open_tunnel_url:"+formHostID+":"+webRuleID, nil)
	if !strings.HasPrefix(resp.OpenExternalURL, "http://127.0.0.1:") {
		t.Fatalf("expected OpenExternalURL set, got %q", resp.OpenExternalURL)
	}
	resp = sendEvent("settings:ssh_settings", "copy_tunnel_url:"+formHostID+":"+webRuleID, nil)
	if !strings.HasPrefix(resp.CopyText, "http://127.0.0.1:") {
		t.Fatalf("expected CopyText set for tunnel URL, got %q", resp.CopyText)
	}

	// Render a crashed tunnel badge on tab 1 deterministically by recording LastError in TunnelManager.
	eng.tunnels.mu.Lock()
	eng.tunnels.tunnels[tunnelKey(formHostID, fixedRuleID)] = &activeTunnel{
		status: TunnelStatus{HostID: formHostID, RuleID: fixedRuleID, Running: false, LastError: "bind failed"},
		cancel: func() {},
		done:   make(chan struct{}),
	}
	close(eng.tunnels.tunnels[tunnelKey(formHostID, fixedRuleID)].done)
	eng.tunnels.mu.Unlock()
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:ssh_settings", Kind: "settings"})

	resp = sendEvent("settings:ssh_settings", "toggle_tunnel:"+formHostID+":"+webRuleID, nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneNeutral {
		t.Fatalf("expected neutral toast stopping tunnel, got %+v", resp.Toast)
	}
	_ = sendEvent("settings:ssh_settings", "remove_tunnel:"+formHostID+":"+fixedRuleID, nil)

	// 10. Tab 2 (mycode-serve) events: save_local_serve_bin, deploy_serve (err, upload, up-to-date),
	// start_serve (err, ok), forward_serve (err, ok), fetch_serve_log (err, ok), stop_serve (err, ok).
	_ = sendEvent("settings:ssh_settings", "set_detail_tab", map[string]any{"detail_tab_idx": 2})
	_ = sendEvent("settings:ssh_settings", "save_local_serve_bin", map[string]any{"local_serve_bin": localBin})

	failSSH = true
	for _, act := range []string{"deploy_serve:", "start_serve:", "stop_serve:", "fetch_serve_log:"} {
		resp = sendEvent("settings:ssh_settings", act+formHostID, nil)
		if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger {
			t.Errorf("expected danger toast for failed %s, got %+v", act, resp.Toast)
		}
	}
	resp = sendEvent("settings:ssh_settings", "forward_serve:missing-host", nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast for missing forward_serve host, got %+v", resp.Toast)
	}

	failSSH = false
	resp = sendEvent("settings:ssh_settings", "deploy_serve:"+formHostID, nil) // upload
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("deploy_serve upload toast = %+v", resp.Toast)
	}
	resp = sendEvent("settings:ssh_settings", "deploy_serve:"+formHostID, nil) // up-to-date
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("deploy_serve up-to-date toast = %+v", resp.Toast)
	}
	resp = sendEvent("settings:ssh_settings", "start_serve:"+formHostID, nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("start_serve toast = %+v", resp.Toast)
	}
	resp = sendEvent("settings:ssh_settings", "forward_serve:"+formHostID, nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess || !strings.HasPrefix(resp.CopyText, "http://127.0.0.1:") {
		t.Fatalf("forward_serve resp = %+v", resp)
	}
	resp = sendEvent("settings:ssh_settings", "fetch_serve_log:"+formHostID, nil) // renders NodeCodeBlock on serve panel!
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneAccent {
		t.Fatalf("fetch_serve_log toast = %+v", resp.Toast)
	}
	resp = sendEvent("settings:ssh_settings", "stop_serve:"+formHostID, nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneNeutral {
		t.Fatalf("stop_serve toast = %+v", resp.Toast)
	}

	// 11. open_workbench, remove_host, clear_audit, unknown action.
	resp = sendEvent("settings:ssh_settings", "open_workbench", nil)
	if resp.OpenPluginTab == nil || resp.OpenPluginTab.Route != "ssh-remote" {
		t.Fatalf("expected OpenPluginTab for open_workbench, got %+v", resp.OpenPluginTab)
	}
	resp = sendEvent("settings:ssh_settings", "remove_host:"+formHostID, nil)
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneNeutral {
		t.Fatalf("expected neutral toast removing host, got %+v", resp.Toast)
	}
	resp = sendEvent("settings:ssh_settings", "clear_audit", nil)
	if resp.Toast == nil || len(eng.Snapshot(context.Background()).Audit) != 0 {
		t.Fatalf("clear_audit failed: toast=%+v", resp.Toast)
	}
	_ = sendEvent("settings:ssh_settings", "unknown_noop_action", nil)

	// 12. Direct UI helper coverage: firstNonEmpty & switchRow.
	if got := firstNonEmpty("", "   ", "  val  ", "later"); got != "val" {
		t.Fatalf("firstNonEmpty = %q, want 'val'", got)
	}
	if got := firstNonEmpty("", "   "); got != "" {
		t.Fatalf("firstNonEmpty blank = %q, want ''", got)
	}
	sw := switchRow("sw-1", "bind_k", "Label", "Sub", true, "act_1")
	if sw.Kind != sdui.NodeSwitch || sw.BindKey != "bind_k" || sw.ActionID != "act_1" {
		t.Fatalf("unexpected switchRow node: %+v", sw)
	}
}

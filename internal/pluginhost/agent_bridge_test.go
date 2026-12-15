package pluginhost

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/wfu/mycode/sdk/plugin-go/agentkit"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost/sidecar"
	"mycode/internal/pluginhost/signing"
)

// TestAgentBridgeSidecarHelper provides a deterministic in-binary L2 Sidecar
// coding agent speaking MyCode's agent.* JSON-RPC 2.0 streaming protocol.
func TestAgentBridgeSidecarHelper(t *testing.T) {
	if os.Getenv("MYCODE_AGENT_SIDECAR_HELPER") != "1" {
		return
	}

	var writeMu sync.Mutex
	enc := json.NewEncoder(os.Stdout)
	send := func(msg sidecar.RPCMessage) {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = enc.Encode(msg)
	}
	sendEvent := func(streamID string, payload any) {
		raw, _ := json.Marshal(payload)
		params, _ := json.Marshal(map[string]any{
			"stream_id": streamID,
			"payload":   json.RawMessage(raw),
		})
		send(sidecar.RPCMessage{
			JSONRPC: "2.0",
			Method:  "agent.event",
			Params:  params,
		})
	}

	var runsMu sync.Mutex
	approvalChs := map[string]chan string{}
	cancelChs := map[string]chan struct{}{}

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		var msg sidecar.RPCMessage
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		switch msg.Method {
		case "plugin.init", "plugin.health":
			send(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"ok":true}`)})
		case "plugin.shutdown":
			os.Exit(0)
		case "agent.detect":
			send(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"installed":true,"binary":"acme-bot","path":"/opt/acme/acme-bot"}`)})
		case "agent.probe_auth":
			send(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"state":"authenticated","source":"sidecar-keychain"}`)})
		case "agent.list_models":
			res, _ := json.Marshal(map[string]any{
				"models": []plugin.ModelChoiceSpec{
					{ID: "acme-1", Label: "Acme 1.0", DefaultEffort: "high"},
					{ID: "acme-fast", Label: "Acme Fast"},
				},
			})
			send(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: res})
		case "agent.list_commands":
			res, _ := json.Marshal(map[string]any{
				"commands": []map[string]string{
					{"name": "audit", "description": "Audit current diff", "input_hint": "[path]"},
				},
			})
			send(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: res})
		case "agent.probe_quota":
			res, _ := json.Marshal(plugin.QuotaSnapshot{
				ProviderID:  "acme-sidecar",
				Plan:        "Pro",
				BalanceText: "420 credits left",
				Windows:     []plugin.QuotaWindow{{Label: "5h", UsedPercent: 25}},
			})
			send(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: res})
		case "agent.resolve_approval":
			var p struct {
				RunID      string `json:"run_id"`
				ApprovalID string `json:"approval_id"`
				Decision   string `json:"decision"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			runsMu.Lock()
			ch := approvalChs[p.RunID+":"+p.ApprovalID]
			runsMu.Unlock()
			ok := false
			if ch != nil {
				select {
				case ch <- p.Decision:
					ok = true
				default:
				}
			}
			res, _ := json.Marshal(map[string]any{"ok": ok})
			send(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: res})
		case "agent.cancel":
			var p struct {
				RunID string `json:"run_id"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			runsMu.Lock()
			if ch := cancelChs[p.RunID]; ch != nil {
				select {
				case <-ch:
				default:
					close(ch)
				}
			}
			runsMu.Unlock()
			send(sidecar.RPCMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"ok":true}`)})
		case "agent.run_start":
			var p struct {
				StreamID string `json:"stream_id"`
				RunID    string `json:"run_id"`
				Prompt   string `json:"prompt"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			reqID := msg.ID

			appCh := make(chan string, 1)
			canCh := make(chan struct{})
			runsMu.Lock()
			approvalChs[p.RunID+":apr-1"] = appCh
			cancelChs[p.RunID] = canCh
			runsMu.Unlock()

			go func() {
				defer func() {
					runsMu.Lock()
					delete(approvalChs, p.RunID+":apr-1")
					delete(cancelChs, p.RunID)
					runsMu.Unlock()
				}()

				sendEvent(p.StreamID, map[string]any{
					"kind": "commands",
					"commands": []map[string]string{
						{"name": "audit", "description": "Audit current diff"},
					},
				})
				sendEvent(p.StreamID, map[string]any{
					"kind": "text",
					"text": "thinking on: " + p.Prompt,
				})

				if strings.Contains(p.Prompt, "hang") {
					<-canCh
					sendEvent(p.StreamID, map[string]any{"kind": "done", "outcome": "cancelled"})
					send(sidecar.RPCMessage{JSONRPC: "2.0", ID: reqID, Result: json.RawMessage(`{"ok":true}`)})
					return
				}

				sendEvent(p.StreamID, map[string]any{
					"kind":              "approval",
					"approval_id":       "apr-1",
					"approval_headline": "Run go test",
					"approval_risk":     "low",
				})

				select {
				case dec := <-appCh:
					sendEvent(p.StreamID, map[string]any{
						"kind": "text",
						"text": " | approved=" + dec,
					})
					sendEvent(p.StreamID, map[string]any{
						"kind":  "usage",
						"usage": map[string]any{"input_tokens": 12, "output_tokens": 34, "total_tokens": 46},
					})
					sendEvent(p.StreamID, map[string]any{"kind": "done"})
				case <-canCh:
					sendEvent(p.StreamID, map[string]any{"kind": "done", "outcome": "cancelled"})
				}
				send(sidecar.RPCMessage{JSONRPC: "2.0", ID: reqID, Result: json.RawMessage(`{"ok":true}`)})
			}()
		default:
			send(sidecar.RPCMessage{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Error:   &sidecar.RPCError{Code: sidecar.CodeMethodNotFound, Message: "unknown method: " + msg.Method},
			})
		}
	}
	os.Exit(0)
}

func TestAgentBridgeACPSpecLifecycle(t *testing.T) {
	ctx := context.Background()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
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
	defer mgr.Close(ctx)

	reg := agent.NewProviderRegistry()
	mgr.BindProviderRegistry(reg)

	svg := `<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="10"/></svg>`
	mf := plugin.Manifest{
		ID:          "official-acme-acp",
		Name:        sdui.LocalizedText{"en": "Acme ACP"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeACPSpec,
		Permissions: []plugin.Permission{plugin.PermAgentProvider},
		Agent: &plugin.AgentManifestSpec{
			ProviderID:   "acme-acp",
			DisplayName:  "Acme ACP",
			Binary:       "acme-cli",
			BrandSVGFile: "assets/brand.svg",
			SortOrder:    210,
			Capabilities: plugin.AgentCapabilities{SupportsResume: true, SupportsInteractive: true, SupportsSlashCmds: true},
			ACP: &plugin.ACPSpec{
				Args:  []string{"--acp"},
				Label: "acme-cli --acp",
			},
			DefaultModels: []plugin.ModelChoiceSpec{
				{ID: "acme-v2", Label: "Acme v2"},
			},
		},
	}
	files := []signing.PackageFile{
		{Name: "assets/brand.svg", Data: []byte(svg), Mode: 0o644},
	}
	if err := signing.SignPackage(&mf, files, priv); err != nil {
		t.Fatalf("SignPackage: %v", err)
	}
	raw, _, err := signing.BuildArchiveBytes(mf, files)
	if err != nil {
		t.Fatalf("BuildArchiveBytes: %v", err)
	}

	if _, err := mgr.InstallFromArchive(ctx, bytes.NewReader(raw), InstallOptions{Enable: true}); err != nil {
		t.Fatalf("InstallFromArchive: %v", err)
	}

	prov, ok := reg.Get("acme-acp")
	if !ok {
		t.Fatalf("expected acme-acp to be registered automatically after install")
	}
	desc := prov.Descriptor()
	if desc.PluginID != "official-acme-acp" || desc.BrandSVG != svg || desc.BuiltIn {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}

	// Disable -> immediately removed from ProviderRegistry.
	if err := mgr.SetEnabled(ctx, "official-acme-acp", false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	if _, ok := reg.Get("acme-acp"); ok {
		t.Fatalf("expected acme-acp to be unregistered when plugin disabled")
	}

	// Re-enable -> restored.
	if err := mgr.SetEnabled(ctx, "official-acme-acp", true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	if _, ok := reg.Get("acme-acp"); !ok {
		t.Fatalf("expected acme-acp to be re-registered on re-enable")
	}

	// SafeMode -> suppressed; turning SafeMode off -> restored.
	if err := mgr.SetSafeMode(ctx, true); err != nil {
		t.Fatalf("SetSafeMode(true): %v", err)
	}
	if _, ok := reg.Get("acme-acp"); ok {
		t.Fatalf("expected acme-acp to be unregistered in SafeMode")
	}
	if err := mgr.SetSafeMode(ctx, false); err != nil {
		t.Fatalf("SetSafeMode(false): %v", err)
	}
	if _, ok := reg.Get("acme-acp"); !ok {
		t.Fatalf("expected acme-acp to return after exiting SafeMode")
	}

	// Uninstall -> removed permanently.
	if err := mgr.Uninstall(ctx, "official-acme-acp", true); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if _, ok := reg.Get("acme-acp"); ok {
		t.Fatalf("expected acme-acp to be unregistered after Uninstall")
	}
}

func TestAgentBridgeSidecarStreamingApprovalAndCancel(t *testing.T) {
	ctx := context.Background()
	testBin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	mgr, err := NewManager(ctx, ManagerConfig{
		DataDir:          t.TempDir(),
		Role:             plugin.RoleDesktop,
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
		SidecarCmdOverride: func(pl plugin.InstalledPlugin, _ string) (string, []string, []string) {
			return testBin, []string{"-test.run=TestAgentBridgeSidecarHelper"}, []string{"MYCODE_AGENT_SIDECAR_HELPER=1"}
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Close(ctx)

	reg := agent.NewProviderRegistry()
	mgr.BindProviderRegistry(reg)

	mf := plugin.Manifest{
		ID:          "official-acme-sidecar",
		Name:        sdui.LocalizedText{"en": "Acme Sidecar"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeSidecar,
		Entrypoint:  "acme-sidecar-bin",
		Permissions: []plugin.Permission{plugin.PermAgentProvider},
		Agent: &plugin.AgentManifestSpec{
			ProviderID:  "acme-sidecar",
			DisplayName: "Acme Sidecar",
			Binary:      "acme-bot",
			BrandSVG:    `<svg viewBox="0 0 16 16"><rect width="16" height="16"/></svg>`,
			Capabilities: plugin.AgentCapabilities{
				SupportsResume:    true,
				SupportsQuota:     true,
				SupportsSlashCmds: true,
			},
		},
	}
	sidecarFiles := []signing.PackageFile{
		{Name: "acme-sidecar-bin", Data: []byte("#!/bin/sh\n"), Mode: 0o755},
	}
	if err := signing.SignPackage(&mf, sidecarFiles, priv); err != nil {
		t.Fatalf("SignPackage: %v", err)
	}
	raw, _, err := signing.BuildArchiveBytes(mf, sidecarFiles)
	if err != nil {
		t.Fatalf("BuildArchiveBytes: %v", err)
	}

	if _, err := mgr.InstallFromArchive(ctx, bytes.NewReader(raw), InstallOptions{Enable: true}); err != nil {
		t.Fatalf("InstallFromArchive: %v", err)
	}

	prov, ok := reg.Get("acme-sidecar")
	if !ok {
		t.Fatalf("expected acme-sidecar to be registered")
	}

	// Verify metadata RPCs: DetectCLI, ProbeAuth, FetchModels, ListSlashCommands, ProbeQuota.
	cli, err := prov.DetectCLI(ctx, nil)
	if err != nil || !cli.Installed || cli.Path != "/opt/acme/acme-bot" {
		t.Fatalf("DetectCLI = %+v, %v", cli, err)
	}
	auth, err := prov.ProbeAuth(ctx)
	if err != nil || auth.State != agent.AuthStateAuthenticated {
		t.Fatalf("ProbeAuth = %+v, %v", auth, err)
	}
	models, err := prov.FetchModels(ctx, cli, t.TempDir())
	if err != nil || len(models) != 2 || models[0].ID != "acme-1" {
		t.Fatalf("FetchModels = %+v, %v", models, err)
	}
	cmds, err := prov.ListSlashCommands(ctx, cli, t.TempDir(), "s1")
	if err != nil || len(cmds) != 1 || cmds[0].Name != "audit" {
		t.Fatalf("ListSlashCommands = %+v, %v", cmds, err)
	}
	quota, err := prov.ProbeQuota(ctx, cli)
	if err != nil || quota.Plan != "Pro" || len(quota.Windows) != 1 {
		t.Fatalf("ProbeQuota = %+v, %v", quota, err)
	}

	// Run end-to-end streaming turn through ExecRunner with interactive approval!
	runner := agent.NewExecRunnerWithRegistry(reg)
	defer runner.Close()

	var (
		mu       sync.Mutex
		textBuf  strings.Builder
		gotCmds  int
		gotUsage int
		doneSeen bool
		aprReady = make(chan string, 1)
	)
	handle, err := runner.Start(ctx, agent.RunRequest{
		Provider: "acme-sidecar",
		Prompt:   "check code",
		ThreadID: "thr-sidecar-1",
	}, func(ev agent.Event) {
		mu.Lock()
		defer mu.Unlock()
		switch ev.Kind {
		case agent.EventCommands:
			gotCmds = len(ev.Commands)
		case agent.EventText:
			textBuf.WriteString(ev.Text)
		case agent.EventApproval:
			select {
			case aprReady <- ev.ApprovalID:
			default:
			}
		case agent.EventUsage:
			if ev.Usage != nil {
				gotUsage = ev.Usage.TotalTokens
			}
		case agent.EventDone:
			doneSeen = true
		}
	})
	if err != nil {
		t.Fatalf("ExecRunner.Start: %v", err)
	}

	select {
	case aprID := <-aprReady:
		if !handle.ResolveApproval(aprID, agent.ApprovalAllowOnce) {
			t.Fatalf("ResolveApproval(%q) returned false", aprID)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for EventApproval from sidecar agent")
	}

	select {
	case <-handle.Done():
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for sidecar run completion")
	}

	mu.Lock()
	gotText := textBuf.String()
	mu.Unlock()
	if !doneSeen || gotCmds != 1 || gotUsage != 46 || gotText != "thinking on: check code | approved=allow_once" {
		t.Fatalf("unexpected run output: done=%v cmds=%d usage=%d text=%q", doneSeen, gotCmds, gotUsage, gotText)
	}

	// Test cancellation mid-stream.
	var cancelOutcome agent.TurnOutcome
	startedCh := make(chan struct{}, 1)
	h2, err := runner.Start(ctx, agent.RunRequest{
		Provider: "acme-sidecar",
		Prompt:   "hang forever",
		ThreadID: "thr-sidecar-2",
	}, func(ev agent.Event) {
		if ev.Kind == agent.EventText {
			select {
			case startedCh <- struct{}{}:
			default:
			}
		}
		if ev.Kind == agent.EventDone {
			cancelOutcome = ev.Outcome
		}
	})
	if err != nil {
		t.Fatalf("Start(hang): %v", err)
	}
	select {
	case <-startedCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for first text event")
	}
	h2.Cancel()
	select {
	case <-h2.Done():
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for cancelled run to finish")
	}
	if cancelOutcome != agent.TurnCancelled {
		t.Fatalf("expected TurnCancelled outcome, got %q", cancelOutcome)
	}
}

func TestSDKAndLegacyAgentQuestions(t *testing.T) {
	ev := sdk.Event{Kind: "questions", QuestionID: "q1", Questions: []sdk.QuestionItem{{
		Header: "Tool", Question: "Choose tools", MultiSelect: true, Options: []sdk.QuestionOption{{Label: "A"}, {Label: "B", Description: "Second tool"}},
	}}}
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := decodeWireAgentEvent(raw)
	if !ok || got.Kind != agent.EventQuestions || got.QuestionID != "q1" || len(got.Questions) != 1 {
		t.Fatalf("SDK event: %+v", got)
	}
	q := got.Questions[0]
	if q.Prompt != "Choose tools" || !q.MultiSelect || len(q.Options) != 2 || q.Options[1].Number != 2 || q.Options[1].Description != "Second tool" {
		t.Fatalf("SDK prompt: %+v", q)
	}
	legacy := json.RawMessage(`{"kind":"questions","questions":[{"prompt":"Existing prompt","required":true,"options":[{"number":4,"label":"keep","recommended":true}]},{"prompt":"Date","text_input":{"placeholder":"Tomorrow"}}]}`)
	got, ok = decodeWireAgentEvent(legacy)
	if !ok || len(got.Questions) != 2 {
		t.Fatalf("legacy event: %+v", got)
	}
	q = got.Questions[0]
	if q.Prompt != "Existing prompt" || !q.Required || len(q.Options) != 1 || q.Options[0].Number != 4 || !q.Options[0].Recommended || got.Questions[1].TextInput == nil || got.Questions[1].TextInput.Placeholder != "Tomorrow" {
		t.Fatalf("legacy metadata: %+v", got.Questions)
	}
}

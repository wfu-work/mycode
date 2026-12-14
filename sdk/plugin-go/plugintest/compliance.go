// Package plugintest provides deterministic contract compliance validators for
// MyCode plugin manifests, L2 Sidecar lifecycles, agent.provider bridges, and Arc SDUI views.
package plugintest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/agentkit"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

// ManifestDoc is a lightweight compliance mirror of MyCode's plugin.Manifest JSON schema.
type ManifestDoc struct {
	ID          string             `json:"id"`
	Name        sdui.LocalizedText `json:"name"`
	Version     string             `json:"version"`
	Runtime     string             `json:"runtime"`
	Entrypoint  string             `json:"entrypoint,omitempty"`
	Permissions []string           `json:"permissions"`
	Hooks       []string           `json:"hooks,omitempty"`
	Agent       *struct {
		ProviderID   string `json:"provider_id"`
		DisplayName  string `json:"display_name"`
		Binary       string `json:"binary"`
		BrandSVGFile string `json:"brand_svg_file,omitempty"`
		BrandSVG     string `json:"brand_svg,omitempty"`
		ACP          *struct {
			Args []string `json:"args"`
		} `json:"acp,omitempty"`
	} `json:"agent,omitempty"`
	Patches []sdui.UIPatch `json:"patches,omitempty"`
	Pages   []struct {
		ID    string `json:"id"`
		Route string `json:"route"`
	} `json:"pages,omitempty"`
	Slots []struct {
		SlotID string `json:"slot_id"`
	} `json:"slots,omitempty"`
}

var validRuntimes = map[string]bool{
	"in_process": true, "wasm": true, "sidecar": true, "acp_spec": true, "ui_patch": true,
}

var validPermissions = map[string]bool{
	"agent.provider": true, "workspace.hook": true, "composer.ext": true, "command.palette": true,
	"workspace.read": true, "workspace.write": true, "session.read": true,
	"kv.storage": true, "net.http_outbound": true, "task.cron": true, "notify.send": true, "device.bridge": true, "remote.bridge": true, "ssh.remote": true,
	"ui.slot": true, "ui.patch": true, "ui.theme": true,
}

// ValidateManifestFile parses and validates manifest.json plus any referenced brand SVG file.
func ValidateManifestFile(t *testing.T, manifestPath string) ManifestDoc {
	t.Helper()
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("plugintest: read %s: %v", manifestPath, err)
	}
	var doc ManifestDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("plugintest: parse %s: %v", manifestPath, err)
	}
	if err := ValidateManifest(doc, filepath.Dir(manifestPath)); err != nil {
		t.Fatalf("plugintest: invalid manifest %s: %v", manifestPath, err)
	}
	return doc
}

// ValidateManifest checks required fields, runtime invariants, permissions, and security guardrails.
func ValidateManifest(m ManifestDoc, baseDir string) error {
	if strings.TrimSpace(m.ID) == "" || strings.ContainsAny(m.ID, `/\ `) || strings.Contains(m.ID, "..") {
		return fmt.Errorf("invalid manifest id %q", m.ID)
	}
	if strings.TrimSpace(m.Version) == "" {
		return fmt.Errorf("manifest %q missing version", m.ID)
	}
	if !validRuntimes[m.Runtime] {
		return fmt.Errorf("manifest %q unsupported runtime %q", m.ID, m.Runtime)
	}
	if (m.Runtime == "wasm" || m.Runtime == "sidecar") && strings.TrimSpace(m.Entrypoint) == "" {
		return fmt.Errorf("manifest %q requires entrypoint for runtime %q", m.ID, m.Runtime)
	}
	permSet := map[string]bool{}
	for _, p := range m.Permissions {
		if !validPermissions[p] {
			return fmt.Errorf("manifest %q unknown permission %q", m.ID, p)
		}
		permSet[p] = true
	}
	if m.Runtime == "acp_spec" {
		if m.Agent == nil || m.Agent.ACP == nil || len(m.Agent.ACP.Args) == 0 {
			return fmt.Errorf("acp_spec manifest %q requires agent.acp.args", m.ID)
		}
		if !permSet["agent.provider"] {
			return fmt.Errorf("acp_spec manifest %q requires agent.provider permission", m.ID)
		}
	}
	if m.Agent != nil {
		if strings.TrimSpace(m.Agent.ProviderID) == "" || strings.TrimSpace(m.Agent.Binary) == "" {
			return fmt.Errorf("manifest %q agent requires provider_id and binary", m.ID)
		}
		if m.Agent.BrandSVGFile != "" && baseDir != "" {
			svgPath := filepath.Join(baseDir, filepath.FromSlash(m.Agent.BrandSVGFile))
			svgBytes, err := os.ReadFile(svgPath)
			if err != nil {
				return fmt.Errorf("manifest %q brand_svg_file %q missing: %w", m.ID, m.Agent.BrandSVGFile, err)
			}
			if !strings.Contains(string(svgBytes), "<svg") {
				return fmt.Errorf("manifest %q brand_svg_file %q is not valid SVG", m.ID, m.Agent.BrandSVGFile)
			}
		}
	}
	for _, p := range m.Patches {
		if err := sdui.ValidatePatch(p); err != nil {
			return fmt.Errorf("manifest %q patch %q: %w", m.ID, p.ID, err)
		}
	}
	for _, pg := range m.Pages {
		if sdui.IsProtectedSurface(pg.ID) || sdui.IsProtectedSurface(pg.Route) {
			return fmt.Errorf("manifest %q page %q targets protected surface", m.ID, pg.ID)
		}
	}
	for _, sl := range m.Slots {
		if sdui.IsProtectedSurface(sl.SlotID) {
			return fmt.Errorf("manifest %q slot %q targets protected surface", m.ID, sl.SlotID)
		}
	}
	return nil
}

// PipeHarness drives a live sidecar.Server over in-memory io.Pipe pairs for
// deterministic, zero-process compliance testing.
type PipeHarness struct {
	t      *testing.T
	cancel context.CancelFunc
	done   chan error
	toSrv  *io.PipeWriter
	fromBr *bufio.Reader
	nextID int
}

// StartPipeHarness launches buildSrv(in, out) in a background goroutine and
// completes the standard plugin.init + plugin.health handshake.
func StartPipeHarness(t *testing.T, pluginID string, buildSrv func(in io.Reader, out io.Writer) *sidecar.Server) *PipeHarness {
	t.Helper()
	srvIn, toSrv := io.Pipe()
	fromSrv, srvOut := io.Pipe()

	ctx, cancel := context.WithCancel(context.Background())
	srv := buildSrv(srvIn, srvOut)
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx)
		_ = srvOut.Close()
	}()

	h := &PipeHarness{
		t:      t,
		cancel: cancel,
		done:   done,
		toSrv:  toSrv,
		fromBr: bufio.NewReader(fromSrv),
	}
	t.Cleanup(h.Close)

	// Mandatory handshake: plugin.init + plugin.health.
	var okResp map[string]any
	if err := h.Call("plugin.init", map[string]any{"plugin_id": pluginID}, &okResp); err != nil {
		t.Fatalf("plugintest: plugin.init failed: %v", err)
	}
	if err := h.Call("plugin.health", map[string]any{}, &okResp); err != nil {
		t.Fatalf("plugintest: plugin.health failed: %v", err)
	}
	return h
}

func (h *PipeHarness) Close() {
	_ = h.Notify("plugin.shutdown", map[string]any{})
	_ = h.toSrv.Close()
	h.cancel()
	select {
	case <-h.done:
	case <-time.After(2 * time.Second):
	}
}

func (h *PipeHarness) Notify(method string, params any) error {
	var raw json.RawMessage
	if params != nil {
		b, _ := json.Marshal(params)
		raw = b
	}
	b, _ := json.Marshal(sidecar.RPCMessage{JSONRPC: "2.0", Method: method, Params: raw})
	_, err := h.toSrv.Write(append(b, '\n'))
	return err
}

func (h *PipeHarness) Call(method string, params any, out any) error {
	h.nextID++
	idRaw := json.RawMessage(fmt.Sprintf("%d", h.nextID))
	var raw json.RawMessage
	if params != nil {
		b, _ := json.Marshal(params)
		raw = b
	}
	b, _ := json.Marshal(sidecar.RPCMessage{JSONRPC: "2.0", ID: idRaw, Method: method, Params: raw})
	if _, err := h.toSrv.Write(append(b, '\n')); err != nil {
		return err
	}
	for {
		line, err := h.fromBr.ReadBytes('\n')
		if err != nil {
			return err
		}
		var msg sidecar.RPCMessage
		if err := json.Unmarshal(bytes.TrimSpace(line), &msg); err != nil {
			continue
		}
		if len(msg.ID) == 0 || msg.Method != "" {
			continue // skip notifications during simple Call
		}
		if msg.Error != nil {
			return msg.Error
		}
		if out != nil && len(msg.Result) > 0 {
			return json.Unmarshal(msg.Result, out)
		}
		return nil
	}
}

// CallStream executes a streaming RPC and collects all emitted stream_event / agent.event frames.
func (h *PipeHarness) CallStream(method string, params map[string]any) ([]json.RawMessage, error) {
	h.nextID++
	idRaw := json.RawMessage(fmt.Sprintf("%d", h.nextID))
	streamID := fmt.Sprintf("test-stream-%d", h.nextID)
	p := make(map[string]any, len(params)+1)
	for k, v := range params {
		p[k] = v
	}
	p["stream_id"] = streamID
	raw, _ := json.Marshal(p)
	b, _ := json.Marshal(sidecar.RPCMessage{JSONRPC: "2.0", ID: idRaw, Method: method, Params: raw})
	if _, err := h.toSrv.Write(append(b, '\n')); err != nil {
		return nil, err
	}

	var frames []json.RawMessage
	for {
		line, err := h.fromBr.ReadBytes('\n')
		if err != nil {
			return frames, err
		}
		var msg sidecar.RPCMessage
		if err := json.Unmarshal(bytes.TrimSpace(line), &msg); err != nil {
			continue
		}
		if len(msg.ID) == 0 && (msg.Method == "agent.event" || msg.Method == "stream_event") {
			var env struct {
				StreamID string          `json:"stream_id"`
				Payload  json.RawMessage `json:"payload"`
			}
			if json.Unmarshal(msg.Params, &env) == nil && env.StreamID == streamID {
				frames = append(frames, env.Payload)
			}
			continue
		}
		if len(msg.ID) > 0 && msg.Method == "" {
			if msg.Error != nil {
				return frames, msg.Error
			}
			return frames, nil
		}
	}
}

// RunAgentCompliance verifies standard agent.describe, detect, probe_auth, list_models,
// interactive_spec, and close_thread methods on a mounted sidecar agent plugin.
func RunAgentCompliance(t *testing.T, h *PipeHarness) agentkit.Descriptor {
	t.Helper()
	var desc agentkit.Descriptor
	if err := h.Call("agent.describe", map[string]any{}, &desc); err != nil {
		t.Fatalf("plugintest: agent.describe failed: %v", err)
	}
	if desc.ProviderID == "" || desc.Binary == "" {
		t.Fatalf("plugintest: incomplete descriptor: %+v", desc)
	}
	var det agentkit.DetectResult
	if err := h.Call("agent.detect", map[string]any{"binary": desc.Binary}, &det); err != nil {
		t.Fatalf("plugintest: agent.detect failed: %v", err)
	}
	var auth agentkit.AuthResult
	if err := h.Call("agent.probe_auth", map[string]any{}, &auth); err != nil {
		t.Fatalf("plugintest: agent.probe_auth failed: %v", err)
	}
	var models struct {
		Models []agentkit.ModelChoice `json:"models"`
	}
	if err := h.Call("agent.list_models", map[string]any{}, &models); err != nil {
		t.Fatalf("plugintest: agent.list_models failed: %v", err)
	}
	var spec agentkit.InteractiveSpec
	if err := h.Call("agent.interactive_spec", map[string]any{"session_id": "s-1"}, &spec); err != nil {
		t.Fatalf("plugintest: agent.interactive_spec failed: %v", err)
	}
	if len(spec.Command) == 0 {
		t.Fatalf("plugintest: agent.interactive_spec returned empty command")
	}
	if err := h.Call("agent.close_thread", map[string]any{"thread_id": "t-1"}, nil); err != nil {
		t.Fatalf("plugintest: agent.close_thread failed: %v", err)
	}
	return desc
}

// RunUICompliance renders viewReq via ui.render_view and validates the Arc SDUI tree contract.
func RunUICompliance(t *testing.T, h *PipeHarness, viewReq sdui.ViewRequest) *sdui.UIResponse {
	t.Helper()
	var resp sdui.UIResponse
	if err := h.Call("ui.render_view", viewReq, &resp); err != nil {
		t.Fatalf("plugintest: ui.render_view(%s) failed: %v", viewReq.ViewID, err)
	}
	if err := sdui.ValidateTree(resp.Root); err != nil {
		t.Fatalf("plugintest: invalid Arc SDUI tree from %s: %v", viewReq.ViewID, err)
	}
	return &resp
}

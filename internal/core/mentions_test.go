package core

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
)

type capturePromptRunner struct {
	mu       sync.Mutex
	requests []agent.RunRequest
	doneCh   chan struct{}
}

func (r *capturePromptRunner) Start(_ context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	r.mu.Unlock()
	done := make(chan struct{})
	go func() {
		if onEvent != nil {
			onEvent(agent.Event{Kind: agent.EventText, Text: "ack"})
			onEvent(agent.Event{Kind: agent.EventDone})
		}
		close(done)
		select {
		case r.doneCh <- struct{}{}:
		default:
		}
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

func (r *capturePromptRunner) lastRequest() (agent.RunRequest, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) == 0 {
		return agent.RunRequest{}, false
	}
	return r.requests[len(r.requests)-1], true
}

func TestParseActiveAndInlineMentionTokens(t *testing.T) {
	prefix, query, startIdx, ok := ParseActiveMentionToken("check @issue:auth")
	if !ok || prefix != "issue" || query != "auth" || startIdx != 6 {
		t.Fatalf("unexpected parse result: prefix=%q query=%q start=%d ok=%v", prefix, query, startIdx, ok)
	}
	if _, _, _, ok := ParseActiveMentionToken("check @issue:auth "); ok {
		t.Fatalf("expected trailing space to disable active mention")
	}

	refs := ExtractInlineMentionTokens("Inspect @issue:42, (@doc:mcp-guide) and duplicate @issue:42 plus @unknown:9.", []string{"issue", "doc"})
	if len(refs) != 2 {
		t.Fatalf("expected 2 inline refs, got %+v", refs)
	}
	if refs[0].Token != "issue:42" || refs[0].Prefix != "issue" || refs[0].ID != "42" {
		t.Fatalf("unexpected first ref: %+v", refs[0])
	}
	if refs[1].Token != "doc:mcp-guide" || refs[1].Prefix != "doc" || refs[1].ID != "mcp-guide" {
		t.Fatalf("unexpected second ref: %+v", refs[1])
	}
}

func TestEngineHeadlessMentionsAndComposerCommandsAndCatalog(t *testing.T) {
	ctx := context.Background()
	pm, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleHeadlessServe,
	})
	if err != nil {
		t.Fatalf("new plugin manager: %v", err)
	}
	defer pm.Close(ctx)
	if err := pm.Start(ctx); err != nil {
		t.Fatalf("start plugin manager: %v", err)
	}

	// Register a dynamic plugin providing @issue mentions and /review composer command.
	if err := pm.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 "acme-workflow",
		Enabled:            true,
		GrantedPermissions: []plugin.Permission{plugin.PermComposerExt},
		Manifest: plugin.Manifest{
			ID:          "acme-workflow",
			Name:        sdui.LocalizedText{"en": "Acme Workflow"},
			Version:     "1.0.0",
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermComposerExt},
			MentionSources: []plugin.MentionProviderSpec{
				{Prefix: "issue", Title: sdui.LocalizedText{"en": "Issues"}},
			},
			ComposerCmds: []plugin.ComposerCommandSpec{
				{Name: "review", Description: sdui.LocalizedText{"en": "Review diff"}},
			},
		},
	}, &pluginhost.InProcessHandler{
		ResolveMention: func(_ context.Context, req plugin.MentionResolveRequest) (*plugin.MentionResolveResponse, error) {
			return &plugin.MentionResolveResponse{
				ContextMarkdown: "## Issue #" + req.ID + "\nFix OAuth token refresh race.",
			}, nil
		},
		InvokeComposerCmd: func(_ context.Context, req plugin.ComposerCommandInvokeRequest) (*plugin.ComposerCommandInvokeResponse, error) {
			if req.Name == "review" {
				return &plugin.ComposerCommandInvokeResponse{
					Handled: true,
					Prompt:  "Review @issue:42 " + req.Args,
				}, nil
			}
			return &plugin.ComposerCommandInvokeResponse{Handled: false}, nil
		},
	}); err != nil {
		t.Fatalf("register acme-workflow: %v", err)
	}

	reg := agent.NewCoreRegistry()
	customProv, err := agent.NewACPSpecProvider("acme-workflow", plugin.AgentManifestSpec{
		ProviderID:  "acme-coder",
		DisplayName: "Acme Coder",
		Description: sdui.LocalizedText{"en": "Custom third-party plugin coder"},
		Binary:      "acme-coder",
		ACP:         &plugin.ACPSpec{Args: []string{"--acp"}},
	}, "")
	if err != nil {
		t.Fatalf("new acp spec provider: %v", err)
	}
	if err := reg.Register(customProv); err != nil {
		t.Fatalf("register acme-coder: %v", err)
	}

	runner := &capturePromptRunner{doneCh: make(chan struct{}, 4)}
	eng, err := NewEngine(Options{
		PrefsPath:            filepath.Join(t.TempDir(), "prefs.json"),
		PluginManager:        pm,
		Registry:             reg,
		Runner:               runner,
		DisableHookServer:    true,
		DisableRegistryWatch: true,
	})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer eng.Close()

	// 1. Snapshot agents catalog includes custom plugin metadata.
	snap := eng.Snapshot()
	var foundCustom *AgentInfo
	for i := range snap.Agents {
		if snap.Agents[i].ID == "acme-coder" {
			foundCustom = &snap.Agents[i]
			break
		}
	}
	if foundCustom == nil {
		t.Fatalf("expected acme-coder in snapshot agents, got %+v", snap.Agents)
	}
	if foundCustom.PluginID != "acme-workflow" || foundCustom.BuiltIn || foundCustom.Core || foundCustom.Name != "Acme Coder" {
		t.Fatalf("unexpected custom agent metadata: %+v", *foundCustom)
	}

	// 2. Headless SendMessage expands /review command AND resolves both explicit and inline @issue mentions.
	th, err := eng.CreateThread(ctx, CreateThreadInput{
		WorkspaceMode: "quick",
		Provider:      "acme-coder",
	})
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	if _, err := eng.SendMessage(ctx, th.ID, SendMessageInput{
		Text: "/review carefully",
		Mentions: []MentionRef{
			{Prefix: "issue", ID: "7", Token: "issue:7"},
		},
	}); err != nil {
		t.Fatalf("send message: %v", err)
	}

	select {
	case <-runner.doneCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for runner start")
	}
	req, ok := runner.lastRequest()
	if !ok {
		t.Fatalf("expected captured run request")
	}
	if !strings.Contains(req.Prompt, `<context ref="@issue:7">`) || !strings.Contains(req.Prompt, "Issue #7") {
		t.Fatalf("expected explicit @issue:7 context block in prompt, got:\n%s", req.Prompt)
	}
	if !strings.Contains(req.Prompt, `<context ref="@issue:42">`) || !strings.Contains(req.Prompt, "Issue #42") {
		t.Fatalf("expected inline @issue:42 (from /review expansion) context block in prompt, got:\n%s", req.Prompt)
	}
	if !strings.Contains(req.Prompt, "Review @issue:42 carefully") {
		t.Fatalf("expected expanded /review prompt, got:\n%s", req.Prompt)
	}

	// 3. SafeMode bypasses plugin mention resolution and composer command rewriting.
	_ = pm.SetSafeMode(ctx, true)
	refs := eng.ResolveMentions(ctx, th.ID, "", "Check @issue:99", nil)
	if len(refs) != 0 {
		t.Fatalf("expected SafeMode to skip plugin mention resolution, got %+v", refs)
	}
	rewritten, handledOnly, err := eng.ApplyPluginComposerCommand(ctx, th.ID, "", "/review strict")
	if err != nil || handledOnly || rewritten != "/review strict" {
		t.Fatalf("expected SafeMode to skip composer command, got rewritten=%q handledOnly=%v err=%v", rewritten, handledOnly, err)
	}
}

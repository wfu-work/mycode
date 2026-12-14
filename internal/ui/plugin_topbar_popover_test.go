package mycodeui

import (
	"context"
	"errors"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
)

func TestTopBarRightSlotPopoverAndSessionReadCallback(t *testing.T) {
	ctx := context.Background()
	app, tester := newHeadlessApp(false, "zh-Hans")

	// Seed active thread with rich message usage, TTFT/TPS, and a subagent tool call.
	th := app.activeThread()
	if th == nil {
		t.Fatalf("expected active thread in headless fixture")
	}
	th.Provider = ProviderAntigravity
	th.ModelID = "gemini-4-neon-xhigh"
	th.ModelLabel = "Gemini 4 Neon"
	th.SessionID = "sess-topbar-test"
	th.ContextUsed = 153700
	th.ContextWindow = 512000
	th.Messages = append(th.Messages,
		&Message{ID: "u-1", IsUser: true, Text: "Explain plugin architecture"},
		&Message{
			ID:        "a-1",
			IsUser:    false,
			Text:      "Here is the summary...",
			startedAt: time.Now().Add(-10 * time.Second),
			Usage: &MessageUsage{
				InputTokens:    4500,
				OutputTokens:   217,
				CachedTokens:   149200,
				ThinkingTokens: 133,
				TotalTokens:    154050,
				ContextUsed:    153700,
				ContextWindow:  512000,
				CostUSD:        0.041,
				DurationMs:     10000,
				TTFTMs:         6100,
				TokensPerSec:   47.9,
			},
			Tools: &ToolCallGroup{
				ID: "tg-1",
				Items: []*ToolCallItem{
					{ID: "sub-1", Kind: "subagent", Target: "Researcher", Detail: "found 12 files", Meta: "3.2s"},
				},
			},
		},
	)

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:           t.TempDir(),
		Role:              plugin.RoleDesktop,
		WorkspaceProvider: app.WorkspaceSnapshot,
		SessionProvider:   app.SessionSnapshot,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	// Register an in-process plugin with ui.slot + session.read targeting SlotTopBarRightActions.
	var seenSnap *plugin.SessionSnapshot
	ctxManifest := plugin.Manifest{
		ID:          "test-ctx-topbar",
		Name:        sdui.LocalizedText{"en": "Test Context Topbar"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeInProcess,
		Permissions: []plugin.Permission{plugin.PermUISlot, plugin.PermSessionRead},
		Slots: []sdui.SlotDeclaration{
			{SlotID: sdui.SlotTopBarRightActions, Priority: 10},
		},
	}
	err = mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 ctxManifest.ID,
		Enabled:            true,
		Verified:           true,
		Source:             "builtin",
		Manifest:           ctxManifest,
		GrantedPermissions: ctxManifest.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(rctx context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			snap, sErr := mgr.HostCallbacks().SessionInfo(rctx, "test-ctx-topbar", req.ContextID)
			if sErr != nil {
				return nil, sErr
			}
			seenSnap = snap
			if req.Kind == "popover" {
				return &sdui.UIResponse{
					Root: &sdui.UINode{
						ID:   "pop-root",
						Kind: sdui.NodeColumn,
						Children: []sdui.UINode{
							{ID: "pop-txt", Kind: sdui.NodeText, Props: map[string]any{"text": "上下文窗口详情 30%"}},
						},
					},
				}, nil
			}
			return &sdui.UIResponse{
				Root: &sdui.UINode{
					ID:       "topbar-cap",
					Kind:     sdui.NodeButton,
					ActionID: "open_ctx_popover",
					Tone:     sdui.ToneAccent,
					Props:    map[string]any{"label": "◎ 30%", "variant": "capsule"},
				},
			}, nil
		},
		HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "open_ctx_popover" {
				return &sdui.UIResponse{
					OpenPopover: &sdui.PopoverTarget{
						ViewID: "popover:ctx",
						Title:  "上下文窗口",
						Width:  480,
					},
				}, nil
			}
			return &sdui.UIResponse{}, nil
		},
	})
	if err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	// Register a second plugin WITHOUT session.read to verify permission denial.
	noPermManifest := plugin.Manifest{
		ID:          "test-no-session-perm",
		Name:        sdui.LocalizedText{"en": "No Session Perm"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeInProcess,
		Permissions: []plugin.Permission{plugin.PermUISlot},
	}
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 noPermManifest.ID,
		Enabled:            true,
		Verified:           true,
		Source:             "builtin",
		Manifest:           noPermManifest,
		GrantedPermissions: noPermManifest.Permissions,
	}, &pluginhost.InProcessHandler{}); err != nil {
		t.Fatalf("RegisterInProcessPlugin(no-perm): %v", err)
	}
	if _, permErr := mgr.HostCallbacks().SessionInfo(ctx, "test-no-session-perm", ""); !errors.Is(permErr, plugin.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied without session.read, got %v", permErr)
	}

	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	app.AttachPluginManager(mgr)
	app.Sync()
	tester.Frame()

	// 1. Top-right capsule renders in the top bar (right panel hidden) and SessionInfo was populated.
	if seenSnap == nil || seenSnap.ContextUsed != 153700 || seenSnap.ContextWindow != 512000 || len(seenSnap.Subagents) != 1 {
		t.Fatalf("unexpected SessionSnapshot received by plugin: %+v", seenSnap)
	}
	if len(seenSnap.Steps) < 2 || seenSnap.Steps[len(seenSnap.Steps)-1].TTFTMs != 6100 || seenSnap.Steps[len(seenSnap.Steps)-1].TokensPerSec != 47.9 {
		t.Fatalf("unexpected Steps in SessionSnapshot: %+v", seenSnap.Steps)
	}
	if _, ok := tester.Find("◎ 30%"); !ok {
		t.Fatalf("expected top-right capsule button ◎ 30%% rendered in top bar")
	}

	// 2. Clicking capsule opens floating PluginPopover.
	if err := tester.Click("◎ 30%"); err != nil {
		t.Fatalf("click top-right capsule: %v", err)
	}
	tester.Frame()
	if !app.pluginUI.popover.Open {
		t.Fatalf("expected PluginPopover open after clicking top-right capsule")
	}
	if _, ok := tester.Find("上下文窗口详情 30%"); !ok {
		t.Fatalf("expected popover content rendered")
	}

	// 3. Clicking the popover close button dismisses it cleanly.
	if err := tester.Click(app.t("rightPanel.hide")); err != nil {
		t.Fatalf("click popover close button: %v", err)
	}
	tester.Frame()
	if app.pluginUI.popover.Open {
		t.Fatalf("expected PluginPopover closed after clicking close button")
	}

	// 3b. Opening popover then toggling TaskOverview closes the plugin popover so they never overlap.
	if err := tester.Click("◎ 30%"); err != nil {
		t.Fatalf("re-open top-right capsule: %v", err)
	}
	tester.Frame()
	if !app.pluginUI.popover.Open {
		t.Fatalf("expected PluginPopover re-opened")
	}
	app.ToggleTaskOverview()
	tester.Frame()
	if app.pluginUI.popover.Open {
		t.Fatalf("expected PluginPopover closed when TaskOverview opens")
	}
	app.CloseTaskOverview()
	tester.Frame()

	// 4. Right panel open still renders the top-right capsule in the right panel header.
	app.ToggleRightPanel()
	app.Sync()
	tester.Frame()
	if _, ok := tester.Find("◎ 30%"); !ok {
		t.Fatalf("expected top-right capsule rendered when right panel is visible")
	}

	// 5. Verify populateUsageTiming computes TTFT and TPS from streaming timestamps.
	now := time.Now()
	liveMsg := &Message{
		startedAt:    now.Add(-4 * time.Second),
		firstTokenAt: now.Add(-2 * time.Second),
		Usage: &MessageUsage{
			OutputTokens:   100,
			ThinkingTokens: 20,
		},
	}
	populateUsageTiming(liveMsg, &Thread{Provider: ProviderClaude}, now)
	if liveMsg.Usage.TTFTMs < 1900 || liveMsg.Usage.TTFTMs > 2100 {
		t.Fatalf("expected TTFTMs ~2000, got %d", liveMsg.Usage.TTFTMs)
	}
	if liveMsg.Usage.TokensPerSec < 55 || liveMsg.Usage.TokensPerSec > 65 {
		t.Fatalf("expected TokensPerSec ~60, got %.2f", liveMsg.Usage.TokensPerSec)
	}
	_ = agent.EventUsage
}

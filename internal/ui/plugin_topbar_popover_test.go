package mycodeui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"

	"github.com/egoist/mygo/ui"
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

	// 4. Right panel open keeps the top-bar plugin strip in the chat header (left of the "⋮" menu button),
	// never moving it into the right panel header, and the standalone split button is gone.
	app.ToggleRightPanel()
	app.Sync()
	tester.Frame()
	capBounds, ok := tester.Find("◎ 30%")
	if !ok {
		t.Fatalf("expected top-bar capsule still rendered in chat header when right panel is visible")
	}
	if _, hasSplit := tester.Find(app.t("tab.splitChatLabel")); hasSplit {
		t.Fatalf("expected standalone split button removed from top bar")
	}
	moreBounds, hasMore := tester.Find(app.t("topbar.moreActions"))
	if !hasMore {
		t.Fatalf("expected top-bar more actions button (⋮) rendered in chat header")
	}
	if capBounds.X >= moreBounds.X {
		t.Fatalf("expected top-bar plugin strip left of more menu button (capX=%.1f, moreX=%.1f)", capBounds.X, moreBounds.X)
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

func TestPerStepUsageRecordingAndSnapshotExpansion(t *testing.T) {
	app, _ := newHeadlessApp(false, "zh-Hans")
	th := app.activeThread()
	if th == nil {
		t.Fatalf("expected active thread")
	}
	th.Provider = ProviderClaude
	th.ModelID = "claude-sonnet-4"
	th.ContextWindow = 200000

	msg := &Message{
		ID:        "a-multi",
		IsUser:    false,
		Text:      "Final answer text",
		startedAt: time.Now().Add(-8 * time.Second),
	}
	th.Messages = append(th.Messages, &Message{ID: "u-multi", IsUser: true, Text: "Do work"}, msg)

	// Record 2 distinct steps + 1 upsert on step-1 inside the same assistant message.
	now := time.Now()
	recordMessageUsageStep(msg, th, &agent.StepUsage{
		StepID: "msg_1", Model: "claude-sonnet-4",
		InputTokens: 2000, CachedTokens: 18000, OutputTokens: 150, ContextUsed: 20000,
		TTFTMs: 1200, DurationMs: 4000, TokensPerSec: 53.5,
	}, now.Add(-4*time.Second))
	recordMessageUsageStep(msg, th, &agent.StepUsage{
		StepID: "msg_1", Model: "claude-sonnet-4",
		InputTokens: 2000, CachedTokens: 18000, OutputTokens: 180, ContextUsed: 20000,
		CostUSD: 0.015,
	}, now.Add(-3*time.Second))
	recordMessageUsageStep(msg, th, &agent.StepUsage{
		StepID: "msg_2", Model: "claude-sonnet-4",
		InputTokens: 1200, CachedTokens: 24800, OutputTokens: 210, ContextUsed: 26000,
		TTFTMs: 1850, DurationMs: 5200, TokensPerSec: 62.7, CostUSD: 0.019,
	}, now)

	if len(msg.UsageSteps) != 2 {
		t.Fatalf("expected 2 deduplicated UsageSteps, got %d: %+v", len(msg.UsageSteps), msg.UsageSteps)
	}
	if msg.UsageSteps[0].TTFTMs != 1200 || msg.UsageSteps[0].OutputTokens != 180 || msg.UsageSteps[0].CostUSD != 0.015 {
		t.Fatalf("expected step-1 upsert to preserve TTFT while updating tokens/cost, got %+v", msg.UsageSteps[0])
	}

	snap := app.buildSessionSnapshot(th.ID)
	var assistantSteps []plugin.SessionUsageStep
	for _, st := range snap.Steps {
		if st.MessageID == "a-multi" {
			assistantSteps = append(assistantSteps, st)
		}
	}
	if len(assistantSteps) != 2 {
		t.Fatalf("expected 2 expanded SessionUsageStep entries for a-multi, got %d: %+v", len(assistantSteps), assistantSteps)
	}
	if !assistantSteps[0].IsSubStep || assistantSteps[0].StepID != "msg_1" || assistantSteps[0].TextBytes != 0 {
		t.Fatalf("expected first sub-step without duplicated TextBytes, got %+v", assistantSteps[0])
	}
	if !assistantSteps[1].IsSubStep || assistantSteps[1].StepID != "msg_2" || assistantSteps[1].TextBytes != len(msg.Text) {
		t.Fatalf("expected final sub-step carrying message TextBytes, got %+v", assistantSteps[1])
	}
}

func TestPluginTelemetryFooterStates(t *testing.T) {
	app, _ := newHeadlessApp(false, "zh-Hans")

	zeroTxt, zeroTip := app.pluginTelemetryFooter(plugin.InstalledPlugin{
		Enabled:  true,
		State:    plugin.StateRunning,
		Manifest: plugin.Manifest{Runtime: plugin.RuntimeACPSpec},
	})
	if zeroTxt != "无常驻进程" || zeroTip != "" {
		t.Fatalf("unexpected acp_spec footer: text=%q tip=%q", zeroTxt, zeroTip)
	}

	sleepTxt, _ := app.pluginTelemetryFooter(plugin.InstalledPlugin{
		Enabled:  true,
		State:    plugin.StateSleeping,
		Manifest: plugin.Manifest{Runtime: plugin.RuntimeSidecar},
	})
	if sleepTxt != "按需休眠 · 0 B" {
		t.Fatalf("unexpected sleeping footer: %q", sleepTxt)
	}

	liveTxt, liveTip := app.pluginTelemetryFooter(plugin.InstalledPlugin{
		Enabled:  true,
		State:    plugin.StateRunning,
		Manifest: plugin.Manifest{Runtime: plugin.RuntimeSidecar},
		Metrics:  plugin.PluginMetrics{RSSBytes: 14 * 1024 * 1024, AvgLatencyMs: 6.4},
	})
	if liveTxt != "RSS 14.0 MB · 6.4 ms" || liveTip == "" {
		t.Fatalf("unexpected running footer: text=%q tip=%q", liveTxt, liveTip)
	}
}

func TestPluginPopoverRefreshDoesNotRemountOrFlicker(t *testing.T) {
	ctx := context.Background()
	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()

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

	popText := "步骤 #1 · 198.9 t/s"
	manifest := plugin.Manifest{
		ID:          "test-steady-popover",
		Name:        sdui.LocalizedText{"en": "Steady Popover"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeInProcess,
		Permissions: []plugin.Permission{plugin.PermUISlot},
		Slots:       []sdui.SlotDeclaration{{SlotID: sdui.SlotTopBarRightActions, Priority: 10}},
	}
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 manifest.ID,
		Enabled:            true,
		Verified:           true,
		Source:             "builtin",
		Manifest:           manifest,
		GrantedPermissions: manifest.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			if req.Kind == "popover" {
				return &sdui.UIResponse{
					Root: &sdui.UINode{
						ID:   "steady-pop-root",
						Kind: sdui.NodeColumn,
						Children: []sdui.UINode{
							{ID: "steady-pop-txt", Kind: sdui.NodeText, Props: map[string]any{"text": popText}},
						},
					},
				}, nil
			}
			return &sdui.UIResponse{
				Root: &sdui.UINode{
					ID:       "steady-cap",
					Kind:     sdui.NodeButton,
					ActionID: "open_steady",
					Props:    map[string]any{"label": "198.9 t/s", "variant": "capsule"},
				},
			}, nil
		},
		HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "open_steady" {
				return &sdui.UIResponse{
					OpenPopover: &sdui.PopoverTarget{
						ViewID: "popover:steady",
						Title:  "当前窗口",
						Width:  460,
					},
				}, nil
			}
			return &sdui.UIResponse{}, nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	app.AttachPluginManager(mgr)
	app.Sync()
	tester.Frame()

	if err := tester.Click("198.9 t/s"); err != nil {
		t.Fatalf("open steady popover: %v", err)
	}
	tester.Advance(900 * time.Millisecond)
	if !tester.HasText("步骤 #1 · 198.9 t/s") {
		t.Fatalf("expected initial popover content rendered")
	}
	if tester.Animating() {
		t.Fatalf("expected opening popover spring to settle before refresh assertions")
	}

	popVS := app.pluginViewState("popover:test-steady-popover:popover:steady", "test-steady-popover", "popover:steady")
	slotVS := app.pluginViewState("topbar-right:test-steady-popover:topbar.right.actions", "test-steady-popover", "slot:topbar.right.actions")
	initialPopRoot := popVS.Root.Peek()
	initialSlotRoot := slotVS.Root.Peek()
	beforeRemakes := len(tester.Remakes())

	// Repeated background refreshes with identical payloads and unrelated overlay updates
	// must NOT replace Root pointers, remount popover Dynamics, or replay PopoverDownTransition.
	for i := 0; i < 4; i++ {
		app.scheduleTopBarPluginRefresh()
		app.markOverlays()
		tester.Frame()
	}
	if popVS.Root.Peek() != initialPopRoot {
		t.Fatalf("expected unchanged popover refresh to preserve Root pointer without triggering rebuild")
	}
	if slotVS.Root.Peek() != initialSlotRoot {
		t.Fatalf("expected unchanged topbar slot refresh to preserve Root pointer")
	}
	if tester.Animating() {
		t.Fatalf("expected no transition animation replayed on unchanged popover refresh")
	}
	for _, r := range tester.Remakes()[beforeRemakes:] {
		if strings.Contains(r.At, "plugin_host_ui.go") {
			t.Fatalf("unexpected plugin_host_ui Dynamic remake during unchanged refresh: %+v", r)
		}
	}

	// When data actually changes, content updates in place while the outer popover shell still never remounts.
	popText = "步骤 #2 · 210.4 t/s"
	app.scheduleTopBarPluginRefresh()
	tester.Frame()
	if !tester.HasText("步骤 #2 · 210.4 t/s") {
		t.Fatalf("expected updated popover content after data change")
	}
	if tester.Animating() {
		t.Fatalf("expected outer popover card not to replay open transition on in-place content update")
	}
}

func TestTopBarCapsulesHoverPreviewClickPinAndToggle(t *testing.T) {
	ctx := context.Background()
	app, tester := newHeadlessApp(false, "zh-Hans")
	app.ShowDiff = false
	app.RightPanel.Visible = false

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	registerCapsulePlugin := func(id, capLabel, viewID, popTitle, popBody string, prio int) {
		t.Helper()
		mf := plugin.Manifest{
			ID:          id,
			Name:        sdui.LocalizedText{"en": id, "zh-Hans": popTitle},
			Version:     "1.0.0",
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermUISlot},
			Slots: []sdui.SlotDeclaration{
				{SlotID: sdui.SlotTopBarRightActions, Title: sdui.LocalizedText{"en": popTitle}, Priority: prio},
			},
		}
		if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
			ID:                 id,
			Enabled:            true,
			Verified:           true,
			Source:             "official",
			Manifest:           mf,
			GrantedPermissions: mf.Permissions,
		}, &pluginhost.InProcessHandler{
			RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
				if req.Kind == "slot" {
					return &sdui.UIResponse{
						Root: &sdui.UINode{
							ID:       id + "-cap",
							Kind:     sdui.NodeButton,
							ActionID: "open_" + id,
							Props:    map[string]any{"label": capLabel, "variant": "capsule", "dot_tone": "warning", "tooltip": "REDUNDANT_TIP_" + id},
						},
					}, nil
				}
				return &sdui.UIResponse{
					Root: &sdui.UINode{
						ID:    id + "-pop-body",
						Kind:  sdui.NodeText,
						Props: map[string]any{"text": popBody},
					},
				}, nil
			},
			HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
				if ev.ActionID == "open_"+id {
					return &sdui.UIResponse{
						OpenPopover: &sdui.PopoverTarget{
							ViewID: viewID,
							Title:  popTitle,
							Width:  380,
						},
					}, nil
				}
				return &sdui.UIResponse{}, nil
			},
		}); err != nil {
			t.Fatalf("RegisterInProcessPlugin(%s): %v", id, err)
		}
	}

	registerCapsulePlugin("plug-live", "0 运行", "popover:live", "实时运行会话", "LIVE_POP_BODY", 10)
	registerCapsulePlugin("plug-steps", "198.9 t/s", "popover:steps", "调用明细", "STEPS_POP_BODY", 15)
	registerCapsulePlugin("plug-ctx", "1.7%", "popover:ctx", "上下文窗口", "CTX_POP_BODY", 20)

	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	app.AttachPluginManager(mgr)
	app.Sync()
	tester.Frame()

	capLive, ok := tester.Find("0 运行")
	if !ok {
		t.Fatalf("missing 0 运行 capsule")
	}
	capSteps, ok := tester.Find("198.9 t/s")
	if !ok {
		t.Fatalf("missing 198.9 t/s capsule")
	}
	outside := ui.Point{X: 400, Y: 400}

	// 1. Hover onto 0 运行 -> hover-preview opens (unpinned).
	tester.MoveTo(capLive.Center())
	tester.Frame()
	if !app.pluginUI.popover.Open || app.pluginUI.popover.PluginID != "plug-live" {
		t.Fatalf("expected hover preview for plug-live, got %+v", app.pluginUI.popover)
	}
	if app.isPluginPopoverPinned() || app.ensurePluginPopoverPinnedSig().Peek() != "" {
		t.Fatalf("expected hover preview unpinned, got pinned=%q", app.ensurePluginPopoverPinnedSig().Peek())
	}
	if !tester.HasText("LIVE_POP_BODY") {
		t.Fatalf("expected LIVE_POP_BODY rendered during hover preview")
	}

	// 2. Glide hover from 0 运行 onto 198.9 t/s -> preview switches immediately.
	tester.MoveTo(capSteps.Center())
	tester.Frame()
	if !app.pluginUI.popover.Open || app.pluginUI.popover.PluginID != "plug-steps" || app.isPluginPopoverPinned() {
		t.Fatalf("expected unpinned preview switched to plug-steps, got %+v pinned=%v", app.pluginUI.popover, app.isPluginPopoverPinned())
	}
	if !tester.HasText("STEPS_POP_BODY") {
		t.Fatalf("expected STEPS_POP_BODY rendered during hover switch")
	}

	// 3. Move pointer away -> hover preview closes cleanly.
	tester.MoveTo(outside)
	tester.Frame()
	if app.pluginUI.popover.Open {
		t.Fatalf("expected hover preview closed after moving pointer away, got %+v", app.pluginUI.popover)
	}

	// 4. Hover onto 0 运行 -> move pointer inside popover card -> stays open; move out -> closes.
	tester.MoveTo(capLive.Center())
	tester.Frame()
	popBody, ok := tester.Find("LIVE_POP_BODY")
	if !ok {
		t.Fatalf("expected LIVE_POP_BODY bounds for card hover check")
	}
	tester.MoveTo(popBody.Center())
	tester.Frame()
	if !app.pluginUI.popover.Open || !app.pluginUI.popoverHoverCard {
		t.Fatalf("expected popover kept open while hovering card, open=%v hoverCard=%v", app.pluginUI.popover.Open, app.pluginUI.popoverHoverCard)
	}
	tester.MoveTo(outside)
	tester.Frame()
	if app.pluginUI.popover.Open {
		t.Fatalf("expected unpinned popover closed after leaving card")
	}

	// 5. Click 0 运行 -> pins popover open & activates selected capsule pill.
	if err := tester.Click("0 运行"); err != nil {
		t.Fatalf("click 0 运行 to pin: %v", err)
	}
	tester.Frame()
	if !app.pluginUI.popover.Open || !app.isPluginPopoverPinned() || app.ensurePluginPopoverPinnedSig().Peek() != "plug-live" {
		t.Fatalf("expected plug-live pinned after click, open=%v pinned=%q", app.pluginUI.popover.Open, app.ensurePluginPopoverPinnedSig().Peek())
	}
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "topbar-pinned-capsule-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "topbar-pinned-capsule-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
	}

	// Moving mouse away keeps pinned popover open.
	tester.MoveTo(outside)
	tester.Frame()
	if !app.pluginUI.popover.Open || !app.isPluginPopoverPinned() {
		t.Fatalf("expected pinned popover to remain open after pointer leaves")
	}

	// Hovering sibling capsule does NOT hijack pinned popover.
	tester.MoveTo(capSteps.Center())
	tester.Frame()
	if app.pluginUI.popover.PluginID != "plug-live" || !app.isPluginPopoverPinned() {
		t.Fatalf("expected sibling hover not to hijack pinned plug-live, got %+v", app.pluginUI.popover)
	}

	// Clicking sibling capsule switches pin directly to plug-steps.
	if err := tester.Click("198.9 t/s"); err != nil {
		t.Fatalf("click 198.9 t/s to switch pin: %v", err)
	}
	tester.Frame()
	if !app.pluginUI.popover.Open || app.pluginUI.popover.PluginID != "plug-steps" || app.ensurePluginPopoverPinnedSig().Peek() != "plug-steps" {
		t.Fatalf("expected pin switched to plug-steps, got %+v pinned=%q", app.pluginUI.popover, app.ensurePluginPopoverPinnedSig().Peek())
	}

	// Clicking pinned capsule again dismisses popover & clears selected pill (without hover re-opening).
	if err := tester.Click("198.9 t/s"); err != nil {
		t.Fatalf("second click 198.9 t/s to dismiss: %v", err)
	}
	tester.Frame()
	if app.pluginUI.popover.Open || app.ensurePluginPopoverPinnedSig().Peek() != "" {
		t.Fatalf("expected second click to close pinned popover, open=%v pinned=%q", app.pluginUI.popover.Open, app.ensurePluginPopoverPinnedSig().Peek())
	}

	// Moving away and back onto 198.9 t/s re-enables hover preview cleanly and
	// must NOT pop up a redundant overlapping tooltip over the open popover.
	tester.MoveTo(outside)
	tester.Frame()
	tester.MoveTo(capSteps.Center())
	tester.Frame()
	tester.Advance(900 * time.Millisecond)
	tester.Frame()
	if !app.pluginUI.popover.Open || app.pluginUI.popover.PluginID != "plug-steps" || app.isPluginPopoverPinned() {
		t.Fatalf("expected hover preview re-enabled after leaving & re-entering, got %+v", app.pluginUI.popover)
	}
	if tester.HasText("REDUNDANT_TIP_plug-steps") {
		t.Fatalf("expected top-bar hover-popover capsule to suppress redundant overlapping tooltip")
	}
}

func TestTopBarSlotMetricKeyDeduplication(t *testing.T) {
	ctx := context.Background()
	app, tester := newHeadlessApp(false, "zh-Hans")
	app.ShowDiff = false
	app.RightPanel.Visible = false

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	liveHidden := false
	stepOnlyRunning := false
	legacyMode := false

	registerPlugin := func(id, title string, prio int, renderSlot func() *sdui.UINode) {
		t.Helper()
		mf := plugin.Manifest{
			ID:          id,
			Name:        sdui.LocalizedText{"en": id, "zh-Hans": title},
			Version:     "1.0.0",
			Runtime:     plugin.RuntimeInProcess,
			Permissions: []plugin.Permission{plugin.PermUISlot},
			Slots: []sdui.SlotDeclaration{
				{SlotID: sdui.SlotTopBarRightActions, Title: sdui.LocalizedText{"en": title}, Priority: prio},
			},
		}
		if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
			ID:                 id,
			Enabled:            true,
			Verified:           true,
			Source:             "official",
			Manifest:           mf,
			GrantedPermissions: mf.Permissions,
		}, &pluginhost.InProcessHandler{
			RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
				if req.Kind == "slot" {
					return &sdui.UIResponse{Root: renderSlot()}, nil
				}
				return &sdui.UIResponse{
					Root: &sdui.UINode{
						ID:    id + "-pop",
						Kind:  sdui.NodeText,
						Props: map[string]any{"text": "POP_" + id},
					},
				}, nil
			},
			HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
				return &sdui.UIResponse{
					OpenPopover: &sdui.PopoverTarget{
						ViewID: "popover:" + id,
						Title:  title,
						Width:  360,
					},
				}, nil
			},
		}); err != nil {
			t.Fatalf("RegisterInProcessPlugin(%s): %v", id, err)
		}
	}

	registerPlugin("mycode-live-tasks", "实时任务监控", 10, func() *sdui.UINode {
		if liveHidden {
			return &sdui.UINode{
				ID:    "lt-topbar-hidden",
				Kind:  sdui.NodeSpacer,
				Props: map[string]any{"size": 0, "hidden": true},
			}
		}
		props := map[string]any{
			"label":    "1 运行",
			"variant":  "capsule",
			"dot_tone": "warning",
		}
		if !legacyMode {
			props["metric_key"] = sdui.MetricKeyRunningCount
		}
		return &sdui.UINode{
			ID:       "lt-topbar-cap",
			Kind:     sdui.NodeButton,
			ActionID: "toggle_live",
			Tone:     sdui.ToneWarning,
			Props:    props,
		}
	})

	registerPlugin("mycode-step-usage", "每步用量", 15, func() *sdui.UINode {
		runSeg := map[string]any{
			"text":      "1 运行",
			"dot_color": "#F59E0B",
			"primary":   true,
		}
		if !legacyMode {
			runSeg["metric_key"] = sdui.MetricKeyRunningCount
		}
		segs := []any{runSeg}
		label := "1 运行"
		if !stepOnlyRunning {
			tpsSeg := map[string]any{
				"text":    "238.0 t/s",
				"tone":    "success",
				"divider": false,
			}
			ttftSeg := map[string]any{
				"text":    "3.9s",
				"muted":   true,
				"divider": true,
			}
			if !legacyMode {
				tpsSeg["metric_key"] = sdui.MetricKeyStepSpeed
				ttftSeg["metric_key"] = sdui.MetricKeyStepTTFT
			}
			segs = append(segs, tpsSeg, ttftSeg)
			label = "1 运行 · 238.0 t/s · 3.9s"
		}
		props := map[string]any{
			"label":          label,
			"variant":        "capsule",
			"segments":       segs,
			"fallback_label": "调用明细",
		}
		return &sdui.UINode{
			ID:       "su-topbar-cap",
			Kind:     sdui.NodeButton,
			ActionID: "toggle_steps",
			Props:    props,
		}
	})

	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	app.AttachPluginManager(mgr)
	app.Sync()
	tester.Frame()

	countText := func(target string) int {
		n := 0
		for _, txt := range tester.Texts() {
			if txt == target {
				n++
			}
		}
		return n
	}

	// 1. Both plugins visible: "1 运行" appears ONLY once, while "238.0 t/s" and "3.9s" remain visible.
	if got := countText("1 运行"); got != 1 {
		t.Fatalf("expected exactly 1 \"1 运行\" pill when both plugins enabled, got %d (texts=%v)", got, tester.Texts())
	}
	if !tester.HasText("238.0 t/s") || !tester.HasText("3.9s") {
		t.Fatalf("expected step-usage speed & ttft preserved after dedup, texts=%v", tester.Texts())
	}
	// Clicking the deduplicated step-usage capsule still opens its popover.
	if err := tester.Click("238.0 t/s · 3.9s"); err != nil {
		t.Fatalf("click deduplicated step-usage capsule: %v", err)
	}
	tester.Frame()
	if !app.pluginUI.popover.Open || app.pluginUI.popover.PluginID != "mycode-step-usage" {
		t.Fatalf("expected step-usage popover opened on click, got %+v", app.pluginUI.popover)
	}
	app.ClosePluginPopover()

	// 2. When step-usage only has the deduplicated running segment, it falls back cleanly to "调用明细".
	stepOnlyRunning = true
	app.scheduleTopBarPluginRefresh()
	app.Sync()
	tester.Frame()
	if got := countText("1 运行"); got != 1 {
		t.Fatalf("expected still 1 \"1 运行\" when step-usage has only running segment, got %d (texts=%v)", got, tester.Texts())
	}
	if !tester.HasText("调用明细") {
		t.Fatalf("expected fallback_label \"调用明细\" when all segments deduplicated, texts=%v", tester.Texts())
	}

	// 3. When live-tasks hides itself (or is disabled), step-usage automatically shows its own "1 运行" again.
	stepOnlyRunning = false
	liveHidden = true
	app.scheduleTopBarPluginRefresh()
	app.Sync()
	tester.Frame()
	if got := countText("1 运行"); got != 1 {
		t.Fatalf("expected step-usage to restore \"1 运行\" when live-tasks is hidden, got %d (texts=%v)", got, tester.Texts())
	}
	if !tester.HasText("238.0 t/s") || !tester.HasText("3.9s") {
		t.Fatalf("expected step-usage speed & ttft alongside standalone running pill, texts=%v", tester.Texts())
	}

	// 4. Legacy compatibility: even without explicit metric_key, live-tasks + step-usage still deduplicate.
	liveHidden = false
	legacyMode = true
	app.scheduleTopBarPluginRefresh()
	app.Sync()
	tester.Frame()
	if got := countText("1 运行"); got != 1 {
		t.Fatalf("expected legacy fallback dedup to keep exactly 1 \"1 运行\", got %d (texts=%v)", got, tester.Texts())
	}
	if !tester.HasText("238.0 t/s") || !tester.HasText("3.9s") {
		t.Fatalf("expected speed & ttft preserved in legacy dedup mode, texts=%v", tester.Texts())
	}
}

func TestTopBarPluginPopoverOutsideClickStaleHoverAndThreadSwitchDismissal(t *testing.T) {
	ctx := context.Background()
	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()
	app.ShowDiff = false
	app.RightPanel.Visible = false

	th1 := app.activeThread()
	if th1 == nil {
		t.Fatalf("expected initial active thread")
	}
	th2 := &Thread{
		ID:       "th-second-switch",
		RepoID:   th1.RepoID,
		Title:    "Second Workspace Thread",
		Provider: ProviderAntigravity,
		Status:   StatusReady,
	}
	app.Threads = append(app.Threads, th2)

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	capLabel := "12.0%"
	mf := plugin.Manifest{
		ID:          "plug-ctx-dismiss",
		Name:        sdui.LocalizedText{"en": "Ctx Dismiss", "zh-Hans": "上下文窗口"},
		Version:     "1.0.0",
		Runtime:     plugin.RuntimeInProcess,
		Permissions: []plugin.Permission{plugin.PermUISlot},
		Slots:       []sdui.SlotDeclaration{{SlotID: sdui.SlotTopBarRightActions, Priority: 20}},
	}
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 mf.ID,
		Enabled:            true,
		Verified:           true,
		Source:             "official",
		Manifest:           mf,
		GrantedPermissions: mf.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			if req.Kind == "slot" {
				return &sdui.UIResponse{
					Root: &sdui.UINode{
						ID:       "ctx-cap",
						Kind:     sdui.NodeButton,
						ActionID: "open_ctx",
						Props:    map[string]any{"label": capLabel, "variant": "capsule"},
					},
				}, nil
			}
			return &sdui.UIResponse{
				Root: &sdui.UINode{
					ID:    "ctx-pop-body",
					Kind:  sdui.NodeText,
					Props: map[string]any{"text": "CTX_DETAIL_" + capLabel},
				},
			}, nil
		},
		HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "open_ctx" {
				return &sdui.UIResponse{
					OpenPopover: &sdui.PopoverTarget{
						ViewID: "popover:ctx",
						Title:  "当前窗口 (" + th1.Title + ")",
						Width:  380,
					},
				}, nil
			}
			return &sdui.UIResponse{}, nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	app.AttachPluginManager(mgr)
	app.Sync()
	tester.Frame()

	capRect, ok := tester.Find("12.0%")
	if !ok {
		t.Fatalf("missing 12.0%% capsule")
	}
	chatOutside := ui.Point{X: 420, Y: 420}
	topBarOutside := ui.Point{X: 320, Y: 20}

	// 1. Hover-preview stays open when the capsule text refreshes in place under the pointer.
	tester.MoveTo(capRect.Center())
	tester.Frame()
	if !app.pluginUI.popover.Open || app.isPluginPopoverPinned() {
		t.Fatalf("expected unpinned hover preview open, got open=%v pinned=%v", app.pluginUI.popover.Open, app.isPluginPopoverPinned())
	}
	capLabel = "12.1%"
	app.scheduleTopBarPluginRefresh()
	tester.Frame()
	tester.Frame()
	if !app.pluginUI.popover.Open || !tester.HasText("CTX_DETAIL_12.1%") {
		t.Fatalf("expected hover preview to stay open and update in place after capsule refresh, open=%v", app.pluginUI.popover.Open)
	}

	// 2. Clicking outside in chat dismisses even an unpinned hover-preview with stuck hover flags.
	app.pluginUI.popoverHoverTriggerID = mf.ID
	app.pluginUI.popoverHoverCard = true
	tester.ClickAt(chatOutside)
	tester.Frame()
	if app.pluginUI.popover.Open || app.pluginUI.popoverHoverTriggerID != "" || app.pluginUI.popoverHoverCard {
		t.Fatalf("expected outside click to dismiss unpinned hover preview and clear hover flags, open=%v trigger=%q card=%v",
			app.pluginUI.popover.Open, app.pluginUI.popoverHoverTriggerID, app.pluginUI.popoverHoverCard)
	}

	// 3. Pinned popover stays open on inside click, and dismisses when clicking inside the 42px top bar outside the capsule strip.
	if err := tester.Click("12.1%"); err != nil {
		t.Fatalf("click 12.1%% to pin: %v", err)
	}
	tester.Frame()
	if !app.pluginUI.popover.Open || !app.isPluginPopoverPinned() {
		t.Fatalf("expected pinned popover open")
	}
	popBody, ok := tester.Find("CTX_DETAIL_12.1%")
	if !ok {
		t.Fatalf("missing popover body text")
	}
	tester.ClickAt(popBody.Center())
	tester.Frame()
	if !app.pluginUI.popover.Open {
		t.Fatalf("expected click inside popover card to keep it open")
	}
	tester.ClickAt(topBarOutside)
	tester.Frame()
	if app.pluginUI.popover.Open {
		t.Fatalf("expected click in 42px top bar outside capsule strip to dismiss pinned popover")
	}

	// 4. Switching active thread immediately dismisses an open top-bar plugin popover so stale titles never linger.
	if err := tester.Click("12.1%"); err != nil {
		t.Fatalf("re-pin 12.1%%: %v", err)
	}
	tester.Frame()
	if !app.pluginUI.popover.Open {
		t.Fatalf("expected popover re-opened before thread switch")
	}
	app.selectThread(th2.ID)
	tester.Frame()
	if app.pluginUI.popover.Open {
		t.Fatalf("expected switching thread to close open top-bar plugin popover")
	}
}

func TestDesktopIndicatorFollowsRemoteViewOnly(t *testing.T) {
	for _, dark := range []bool{false, true} {
		app, tester := newHeadlessApp(dark, "zh-Hans")
		label := app.t("remoteDesktop.stop")
		for _, tc := range []struct {
			plugin, peer string
			shown        bool
		}{
			{"other", "Demo", false}, {"mycode-remote-view", "Demo", true},
			{"mycode-remote-view", "Demo", true}, {"other", "", true}, {"mycode-remote-view", "", false},
		} {
			app.HandleDesktopNotice(tc.plugin, "remote-desktop", tc.peer, sdui.ToneAccent)
			tester.Frame()
			if _, ok := tester.Find(label); ok != tc.shown {
				t.Fatalf("dark=%v notice=%+v shown=%v", dark, tc, ok)
			}
		}
	}
}

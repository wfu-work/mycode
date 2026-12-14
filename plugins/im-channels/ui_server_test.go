package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestUIRenderingAllPlatformsDrawersStatesAndHelpers(t *testing.T) {
	ctx := context.Background()

	// 1. platformUsageTip for all 9 platforms + default fallback
	seenZH := make(map[string]bool)
	for _, meta := range allPlatforms {
		zh, en := platformUsageTip(meta.ID)
		if zh == "" || en == "" {
			t.Fatalf("empty usage tip for %s", meta.ID)
		}
		if seenZH[zh] {
			t.Fatalf("duplicate ZH tip for %s: %q", meta.ID, zh)
		}
		seenZH[zh] = true
	}
	if zh, en := platformUsageTip("unknown"); zh == "" || en == "" {
		t.Fatal("expected non-empty default platformUsageTip")
	}

	// 2. indexOfStr & splitCSV
	if idx := indexOfStr(agentOptions, "  CODEX "); idx != 1 {
		t.Fatalf("indexOfStr codex = %d, want 1", idx)
	}
	if idx := indexOfStr(agentOptions, "nonexistent"); idx != 0 {
		t.Fatalf("indexOfStr fallback = %d, want 0", idx)
	}
	if got := splitCSV("   "); got != nil {
		t.Fatalf("splitCSV blank = %v, want nil", got)
	}
	gotCSV := splitCSV("ou_1, ou_2，ou_3;ou_4\nou_5 , ")
	if strings.Join(gotCSV, "|") != "ou_1|ou_2|ou_3|ou_4|ou_5" {
		t.Fatalf("splitCSV mismatch: %v", gotCSV)
	}

	br := newIMBridge()
	br.kv = newMemKV()

	// 3. Slot view with 0 bots (neutral), 1 stopped bot (warning), 1 running bot (success)
	for _, tc := range []struct {
		name     string
		setup    func()
		wantTone sdui.Tone
	}{
		{name: "zero bots", setup: func() {}, wantTone: sdui.ToneNeutral},
		{
			name: "total>0 none online",
			setup: func() {
				b1 := br.upsertBot(ctx, BotConfig{ID: "b-stop", Platform: platformWeChat, Name: "WX", Enabled: false, AppID: "https://ilinkai.weixin.qq.com", Secret: "s1"})
				br.setBotStatus(b1.ID, "stopped", "", "")
			},
			wantTone: sdui.ToneWarning,
		},
		{
			name: "some online",
			setup: func() {
				b2 := br.upsertBot(ctx, BotConfig{ID: "b-run", Platform: platformWeChat, Name: "WX2", Enabled: true, AppID: "", Secret: "secret-only-tok"})
				br.setBotStatus(b2.ID, "running", "", "@wx_bot")
			},
			wantTone: sdui.ToneSuccess,
		},
	} {
		tc.setup()
		resp := br.renderView(sdui.ViewRequest{Kind: "slot", SlotID: sdui.SlotSidebarFooterWidgets})
		if err := sdui.ValidateTree(resp.Root); err != nil {
			t.Fatalf("slot %s ValidateTree: %v", tc.name, err)
		}
		if resp.Root.Tone != tc.wantTone {
			t.Fatalf("slot %s tone=%q, want %q", tc.name, resp.Root.Tone, tc.wantTone)
		}
	}

	// 4. Invalid SelectedPlatform and empty ActiveTab auto-recover cleanly on Page view
	br.mu.Lock()
	br.ui.SelectedPlatform = "not-a-platform"
	br.ui.ActiveTab = ""
	br.mu.Unlock()
	pageResp := br.renderView(sdui.ViewRequest{Kind: "page", Route: "im-channels"})
	if err := sdui.ValidateTree(pageResp.Root); err != nil {
		t.Fatalf("page ValidateTree: %v", err)
	}

	// 5. Render WeChat platform (special -14 tip) with bots in all 4 states: running, connecting, error (with LastError), stopped
	// plus ConfirmRemoveID and ExpandedBotID (triggers renderBotSettingsPanel)
	bErr := br.upsertBot(ctx, BotConfig{
		ID: "b-err", Platform: platformWeChat, Name: "WXErr", Enabled: true,
		AppID: "https://ilinkai.weixin.qq.com", Secret: "s", WorkspaceDir: "/tmp/ws",
		Access: BotAccessPolicy{DMMode: "allowlist", DMAllowlist: []string{"u1"}, GroupMode: "disabled"},
	})
	br.setBotStatus(bErr.ID, "error", "token expired (-14)", "")
	bConn := br.upsertBot(ctx, BotConfig{ID: "b-conn", Platform: platformWeChat, Name: "WXConn", Enabled: true, Secret: "s"})
	br.setBotStatus(bConn.ID, "connecting", "", "")

	br.mu.Lock()
	br.ui.SelectedPlatform = platformWeChat
	br.ui.ExpandedBotID = bErr.ID
	br.ui.ConfirmRemoveID = bConn.ID
	br.mu.Unlock()
	wxResp := br.renderView(sdui.ViewRequest{Kind: "settings", Route: "channels"})
	if err := sdui.ValidateTree(wxResp.Root); err != nil {
		t.Fatalf("wechat bots ValidateTree: %v", err)
	}
	rawWX, _ := json.Marshal(wxResp.Root)
	for _, needle := range []string{"-14", "im-bot-cfg-" + bErr.ID, "im-bot-rm-ok-" + bConn.ID, "token expired"} {
		if !strings.Contains(string(rawWX), needle) {
			t.Fatalf("expected rendered WeChat view to contain %q", needle)
		}
	}

	// 6. renderQRDrawer across every QRSession state + nil + Slack manifest + empty QRDataURI
	metaSlack := platformMetaByID(platformSlack)
	qrStates := []*QRSession{
		nil,
		{Platform: platformWeChat, State: "qr_ready", QRURL: "https://ilinkai.weixin.qq.com/qr", QRDataURI: "data:image/png;base64,AA==", StatusMessage: "scan"},
		{Platform: platformWeChat, State: "scanned", QRURL: "https://ilinkai.weixin.qq.com/qr", QRDataURI: "data:image/png;base64,AA==", StatusMessage: "confirm"},
		{Platform: platformWeChat, State: "confirmed", QRURL: "https://ilinkai.weixin.qq.com/qr", QRDataURI: "data:image/png;base64,AA==", StatusMessage: "done"},
		{Platform: platformWeChat, State: "expired", QRURL: "https://ilinkai.weixin.qq.com/qr", QRDataURI: "data:image/png;base64,AA==", StatusMessage: "expired"},
		{Platform: platformWeChat, State: "error", StatusMessage: "failed without image"},
		{Platform: platformSlack, State: "qr_ready", ManualMode: true, QRURL: metaSlack.GuideURL, QRDataURI: "data:image/png;base64,AA==", ManifestJSON: slackAppManifestJSON},
	}
	for i, qr := range qrStates {
		node := br.renderQRDrawer(metaSlack, qr)
		if err := sdui.ValidateTree(&node); err != nil {
			t.Fatalf("renderQRDrawer case %d ValidateTree: %v", i, err)
		}
	}

	// 7. renderRoutesTab with > 6 routes (caps unbind buttons at 6)
	for i := range 8 {
		br.bindRoute(platformFeishu, fmt.Sprintf("oc_%d", i), fmt.Sprintf("th-rt-%d", i))
	}
	rtNode := br.renderRoutesTab(br.listActiveRoutes(), br.stats)
	if err := sdui.ValidateTree(&rtNode); err != nil {
		t.Fatalf("renderRoutesTab ValidateTree: %v", err)
	}

	// 8. renderHistoryAndDeferredTab with > 20 group messages & all deferred states (pending, delivered, failed)
	now := time.Now().UTC()
	br.mu.Lock()
	for i := range 25 {
		name := ""
		if i%2 == 0 {
			name = "User"
		}
		br.groupHistory = append(br.groupHistory, GroupMessageRecord{
			ID: fmt.Sprintf("g-%d", i), Platform: platformFeishu, GroupID: "oc_grp", SenderID: "ou_x", SenderName: name, Text: "hello", Timestamp: now,
		})
	}
	br.deferred["d1"] = &DeferredDelivery{ID: "d1", Platform: platformTelegram, ChatID: "c1", State: "pending", Attempts: 1, MaxAttempts: 3, CreatedAt: now}
	br.deferred["d2"] = &DeferredDelivery{ID: "d2", Platform: platformFeishu, ChatID: "c2", State: "delivered", Attempts: 1, MaxAttempts: 3, CreatedAt: now}
	br.deferred["d3"] = &DeferredDelivery{ID: "d3", Platform: platformSlack, ChatID: "c3", State: "failed", Attempts: 3, MaxAttempts: 3, LastError: "timeout", CreatedAt: now}
	br.mu.Unlock()
	histNode := br.renderHistoryAndDeferredTab()
	if err := sdui.ValidateTree(&histNode); err != nil {
		t.Fatalf("renderHistoryAndDeferredTab ValidateTree: %v", err)
	}

	// 9. Online pill tones: all bots stopped (danger), all bots online (success)
	brOnlyStopped := newIMBridge()
	bs := brOnlyStopped.upsertBot(ctx, BotConfig{Platform: platformQQ, Enabled: false})
	brOnlyStopped.setBotStatus(bs.ID, "stopped", "", "")
	if resp := brOnlyStopped.renderView(sdui.ViewRequest{Kind: "settings"}); resp == nil || sdui.ValidateTree(resp.Root) != nil {
		t.Fatal("all-stopped settings render failed")
	}
	brOnlyStopped.setBotStatus(bs.ID, "running", "", "qq")
	if resp := brOnlyStopped.renderView(sdui.ViewRequest{Kind: "settings"}); resp == nil || sdui.ValidateTree(resp.Root) != nil {
		t.Fatal("all-online settings render failed")
	}
}

func TestHandleUIEventAllActions(t *testing.T) {
	ctx := context.Background()
	var (
		mu       sync.Mutex
		checkErr bool
	)
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fail := checkErr
		mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("bad creds"))
			return
		}
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "tok"})
		case "/open-apis/bot/v3/info/":
			_ = json.NewEncoder(w).Encode(map[string]any{"bot": map[string]any{"app_name": "TestFeishu"}})
		case "/callback/ws/endpoint":
			// Keep runtime cleanly backed off on closed/unavailable endpoint
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	defer mockSrv.Close()

	br := newIMBridge()
	br.kv = newMemKV()
	br.client = mockSrv.Client()
	br.allowCustomHosts = true
	br.baseURLs[platformFeishu] = mockSrv.URL
	defer br.stopAllRuntimes()

	wsDir := t.TempDir()

	// 1. Page view routing + switch_tab (int, string, nil FormValues)
	resp := br.handleUIEvent(ctx, sdui.UIEvent{ViewID: "page:im-channels", ActionID: "switch_tab", FormValues: map[string]any{"im_active_tab": 1}})
	if err := sdui.ValidateTree(resp.Root); err != nil {
		t.Fatalf("switch_tab int: %v", err)
	}
	resp = br.handleUIEvent(ctx, sdui.UIEvent{ViewID: "settings:channels", ActionID: "switch_tab", FormValues: map[string]any{"im_active_tab": "0"}})
	if err := sdui.ValidateTree(resp.Root); err != nil {
		t.Fatalf("switch_tab string: %v", err)
	}
	_ = br.handleUIEvent(ctx, sdui.UIEvent{ViewID: "settings:channels", ActionID: "switch_tab"})

	// 2. select_platform invalid (ignored) & valid
	_ = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "select_platform:invalid"})
	_ = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "select_platform:feishu"})

	// 3. open_qr, refresh_qr, close_drawer
	_ = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "open_qr"})
	_ = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "refresh_qr"})
	_ = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "close_drawer"})

	// 4. open_manual + submit_manual validation error (empty credentials)
	_ = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "open_manual"})
	resp = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "submit_manual", FormValues: map[string]any{}})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneWarning {
		t.Fatalf("expected warning toast for empty credentials, got %+v", resp.Toast)
	}

	// 5. submit_manual Feishu webhook (empty alias -> default name, transport -> Webhook)
	resp = br.handleUIEvent(ctx, sdui.UIEvent{
		ActionID: "submit_manual",
		FormValues: map[string]any{
			"m_appid": mockSrv.URL + "/hook",
		},
	})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast for webhook bot, got %+v", resp.Toast)
	}

	// 6. submit_manual with failing connection check -> warning toast (bot still saved)
	mu.Lock()
	checkErr = true
	mu.Unlock()
	resp = br.handleUIEvent(ctx, sdui.UIEvent{
		ActionID: "submit_manual",
		FormValues: map[string]any{
			"m_alias":  "FailingFeishu",
			"m_appid":  "cli_fail",
			"m_secret": "sec_fail",
		},
	})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneWarning {
		t.Fatalf("expected warning toast when connection check fails, got %+v", resp.Toast)
	}

	bots := br.listBotsByPlatform(platformFeishu)
	if len(bots) != 2 {
		t.Fatalf("expected 2 feishu bots, got %d", len(bots))
	}
	targetID := bots[1].ID

	// 7. set_ws
	resp = br.handleUIEvent(ctx, sdui.UIEvent{
		ActionID:   "set_ws:" + targetID,
		FormValues: map[string]any{"ws_pick_" + targetID: wsDir},
	})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("set_ws toast: %+v", resp.Toast)
	}

	// 8. check_bot failure then success
	resp = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "check_bot:" + targetID})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger toast for failing check_bot, got %+v", resp.Toast)
	}
	mu.Lock()
	checkErr = false
	mu.Unlock()
	resp = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "check_bot:" + targetID})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("expected success toast for healthy check_bot, got %+v", resp.Toast)
	}

	// 9. toggle_bot_run: pause then start
	resp = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "toggle_bot_run:" + targetID})
	if b, _ := br.getBot(targetID); b.Enabled {
		t.Fatal("expected bot paused")
	}
	resp = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "toggle_bot_run:" + targetID})
	if b, _ := br.getBot(targetID); !b.Enabled {
		t.Fatal("expected bot re-enabled")
	}

	// 10. toggle_bot_cfg expand, collapse, expand again + save_bot_cfg
	_ = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "toggle_bot_cfg:" + targetID})
	_ = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "toggle_bot_cfg:" + targetID})
	resp = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "toggle_bot_cfg:" + targetID})
	if err := sdui.ValidateTree(resp.Root); err != nil {
		t.Fatalf("expanded settings panel ValidateTree: %v", err)
	}
	p := "bcfg_" + targetID + "_"
	resp = br.handleUIEvent(ctx, sdui.UIEvent{
		ActionID: "save_bot_cfg:" + targetID,
		FormValues: map[string]any{
			p + "name":              "RenamedBot",
			p + "agent":             2.0, // antigravity
			p + "reply_format":      1.0, // card
			p + "dm_mode":           1.0, // allowlist
			p + "group_mode":        2.0, // disabled
			p + "dm_allow":          "ou_1, ou_2",
			p + "grp_allow":         "oc_1",
			p + "cmd_allow":         "help, status",
			p + "forward_approvals": false,
		},
	})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("save_bot_cfg toast: %+v", resp.Toast)
	}
	updated, _ := br.getBot(targetID)
	if updated.Name != "RenamedBot" || updated.Agent != "antigravity" || updated.ReplyFormat != "card" ||
		updated.Access.DMMode != "allowlist" || updated.Access.GroupMode != "disabled" ||
		len(updated.Access.DMAllowlist) != 2 || updated.ForwardApprovals {
		t.Fatalf("save_bot_cfg did not persist fields: %+v", updated)
	}

	// 11. ask_remove -> cancel_remove -> ask_remove -> confirm_remove (with ExpandedBotID matching)
	br.mu.Lock()
	br.ui.ExpandedBotID = targetID
	br.mu.Unlock()
	_ = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "ask_remove:" + targetID})
	_ = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "cancel_remove"})
	_ = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "ask_remove:" + targetID})
	resp = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "confirm_remove:" + targetID})
	if _, exists := br.getBot(targetID); exists {
		t.Fatal("expected bot removed after confirm_remove")
	}

	// 12. unbind route + sweep_deferred + save_global with server override
	br.bindRoute(platformFeishu, "oc_u", "th-u1")
	_ = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "unbind:th-u1"})
	if _, ok := br.routeForThread("th-u1"); ok {
		t.Fatal("expected th-u1 unbound")
	}
	resp = br.handleUIEvent(ctx, sdui.UIEvent{ActionID: "sweep_deferred"})
	if resp.Toast == nil || resp.Toast.Tone != sdui.ToneSuccess {
		t.Fatalf("sweep_deferred toast: %+v", resp.Toast)
	}
	resp = br.handleUIEvent(ctx, sdui.UIEvent{
		ActionID: "save_global",
		FormValues: map[string]any{
			"g_default_agent":     3.0,
			"g_default_workspace": wsDir,
			"g_max_bubble":        "3000",
			"g_hist_days":         "7",
			"g_hide_tools":        false,
			"g_hist_on":           false,
			"g_forward_appr":      false,
			"g_server_url":        "http://127.0.0.1:9555/",
			"g_server_token":      "my-tok",
		},
	})
	if br.global.DefaultAgent != "gemini" || br.global.MyCodeServerURL != "http://127.0.0.1:9555" || br.global.MyCodeToken != "my-tok" {
		t.Fatalf("save_global mismatch: %+v", br.global)
	}
}

func TestBuildServerFullRPCLifecycleAndHostDispatch(t *testing.T) {
	var (
		mu             sync.Mutex
		dispatchedReqs []sidecar.TaskDispatchRequest
		sentPayloads   []string
	)
	imSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		if txt, ok := body["text"].(string); ok {
			sentPayloads = append(sentPayloads, txt)
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer imSrv.Close()

	// Seed persisted enabled bot in KV so OnInit loads & auto-starts it!
	kv := newMemKV()
	seedBots, _ := json.Marshal([]BotConfig{
		{
			ID:               "seed-wa",
			Platform:         platformWhatsApp,
			Name:             "SeedWA",
			Enabled:          true,
			AppID:            "+8613800001111", // non-HTTP JID: starts cleanly without network calls
			ForwardApprovals: true,
			Access:           BotAccessPolicy{DMMode: "open", GroupMode: "mention"},
		},
	})
	_, _ = kv.KVPut(context.Background(), kvCollectionState, kvKeyBots, seedBots, nil, 0)

	br := newIMBridge()
	br.client = imSrv.Client()
	br.allowCustomHosts = true
	br.typingInterval = time.Hour

	h := startMockHostHarness(t, br, kv, func(method string, params json.RawMessage) (any, *sidecar.RPCError) {
		switch method {
		case "host.task.dispatch":
			var req sidecar.TaskDispatchRequest
			_ = json.Unmarshal(params, &req)
			mu.Lock()
			dispatchedReqs = append(dispatchedReqs, req)
			mu.Unlock()
			tid := req.ThreadID
			if tid == "" {
				tid = "th-host-created-1"
			}
			return sidecar.TaskDispatchResult{ThreadID: tid}, nil
		default:
			return map[string]any{"ok": true}, nil
		}
	})

	// 1. plugin.init runs real OnInit (attaches Host, loads KV, applies config, starts enabled bots, wires notifyUIDelta)
	var okMap map[string]any
	if err := h.Call("plugin.init", sidecar.InitParams{
		PluginID: "mycode-im-channels",
		Config: map[string]any{
			"mycode_server_url": imSrv.URL,
			"wechat_bridge_url": imSrv.URL,
		},
	}, &okMap); err != nil {
		t.Fatalf("plugin.init failed: %v", err)
	}
	if br.host == nil || br.notifyUIDelta == nil {
		t.Fatal("expected OnInit to attach host and wire notifyUIDelta")
	}

	// Verify notifyUIDelta pushes a ui_delta notification to the host
	br.notifyUIDelta()
	select {
	case notif := <-h.notifs:
		if notif.Method != "ui_delta" {
			t.Fatalf("expected ui_delta notification, got %q", notif.Method)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ui_delta notification")
	}

	// 2. im.bots.list returns the seeded bot + migrated legacy wechat bot
	var listRes struct {
		Bots []BotConfig `json:"bots"`
	}
	if err := h.Call("im.bots.list", map[string]any{}, &listRes); err != nil || len(listRes.Bots) < 1 {
		t.Fatalf("im.bots.list = (%+v, %v)", listRes, err)
	}

	// 3. im.bots.upsert: invalid platform error, enabled bot, disabled bot
	if err := h.Call("im.bots.upsert", BotConfig{Platform: "bad_platform"}, nil); err == nil {
		t.Fatal("expected invalid params error for bad platform")
	}
	var upserted BotConfig
	if err := h.Call("im.bots.upsert", BotConfig{
		ID:       "rpc-wa-off",
		Platform: platformWhatsApp,
		Name:     "RPCDisabled",
		Enabled:  false,
		AppID:    "+8613900002222",
	}, &upserted); err != nil || upserted.ID != "rpc-wa-off" {
		t.Fatalf("im.bots.upsert disabled failed: %+v %v", upserted, err)
	}
	if err := h.Call("im.bots.upsert", BotConfig{
		ID:               "rpc-wa-on",
		Platform:         platformWhatsApp,
		Name:             "RPCEnabled",
		Enabled:          true,
		AppID:            imSrv.URL,
		ForwardApprovals: true,
		Access:           BotAccessPolicy{DMMode: "open"},
	}, &upserted); err != nil {
		t.Fatalf("im.bots.upsert enabled failed: %v", err)
	}

	// 4. im.bots.check: missing bot_id, unknown bot -> ok:false, healthy bot -> ok:true
	if err := h.Call("im.bots.check", map[string]any{}, nil); err == nil {
		t.Fatal("expected error for missing bot_id")
	}
	var chkRes map[string]any
	if err := h.Call("im.bots.check", map[string]any{"bot_id": "missing"}, &chkRes); err != nil || chkRes["ok"] != false {
		t.Fatalf("expected ok:false for missing bot, got %+v err=%v", chkRes, err)
	}
	if err := h.Call("im.bots.check", map[string]any{"bot_id": "seed-wa"}, &chkRes); err != nil || chkRes["ok"] != true {
		t.Fatalf("expected ok:true for seed-wa, got %+v err=%v", chkRes, err)
	}

	// 5. im.route_inbound: invalid params JSON + valid createThread & follow-up dispatchToThread via HostClient.TaskDispatch!
	if err := h.Call("im.route_inbound", "not-an-object", nil); err == nil {
		t.Fatal("expected invalid params error for malformed route_inbound")
	}
	var route ActiveRoute
	if err := h.Call("im.route_inbound", InboundMessage{
		BotID:   "rpc-wa-on",
		Channel: platformWhatsApp,
		ChatID:  "chat-host-1",
		Text:    "first prompt via host",
	}, &route); err != nil || route.ThreadID != "th-host-created-1" {
		t.Fatalf("first im.route_inbound via host = (%+v, %v)", route, err)
	}
	if err := h.Call("im.route_inbound", InboundMessage{
		BotID:   "rpc-wa-on",
		Channel: platformWhatsApp,
		ChatID:  "chat-host-1",
		Text:    "second prompt via host",
	}, &route); err != nil || route.ThreadID != "th-host-created-1" {
		t.Fatalf("second im.route_inbound via host = (%+v, %v)", route, err)
	}
	mu.Lock()
	if len(dispatchedReqs) != 2 || dispatchedReqs[0].ThreadID != "" || dispatchedReqs[1].ThreadID != "th-host-created-1" {
		t.Fatalf("expected host.task.dispatch create + follow-up, got %+v", dispatchedReqs)
	}
	mu.Unlock()

	// 6. workspace.hook: pre_tool_use with approval_id + on_turn_completed with ToolOutput fallback and Outcome fallback
	var dec sidecar.HookDecision
	if err := h.Call("workspace.hook", sidecar.HookRequest{
		Stage:       "pre_tool_use",
		ThreadID:    "th-host-created-1",
		ToolName:    "bash",
		ToolCommand: "go test",
		Meta:        map[string]any{"approval_id": "ap-hook-1"},
	}, &dec); err != nil || !dec.Allow {
		t.Fatalf("pre_tool_use hook failed: %+v %v", dec, err)
	}
	if err := h.Call("workspace.hook", sidecar.HookRequest{
		Stage:      "on_turn_completed",
		ThreadID:   "th-host-created-1",
		ToolOutput: "tool output fallback reply",
	}, &dec); err != nil {
		t.Fatalf("on_turn_completed ToolOutput fallback failed: %v", err)
	}
	if err := h.Call("workspace.hook", sidecar.HookRequest{
		Stage:    "on_turn_completed",
		ThreadID: "th-host-created-1",
		Outcome:  "success",
	}, &dec); err != nil {
		t.Fatalf("on_turn_completed Outcome fallback failed: %v", err)
	}
	mu.Lock()
	joinedSent := strings.Join(sentPayloads, "\n---\n")
	mu.Unlock()
	if !strings.Contains(joinedSent, "tool output fallback reply") || !strings.Contains(joinedSent, "Task completed (success)") || !strings.Contains(joinedSent, "ap-hook-1") && !strings.Contains(joinedSent, "待确认工具审批") {
		t.Fatalf("expected hook replies delivered, got:\n%s", joinedSent)
	}

	// 7. im.active_routes & im.unbind_route
	var routesRes struct {
		Routes []ActiveRoute `json:"routes"`
	}
	if err := h.Call("im.active_routes", map[string]any{}, &routesRes); err != nil || len(routesRes.Routes) != 1 {
		t.Fatalf("im.active_routes = (%+v, %v)", routesRes, err)
	}
	if err := h.Call("im.unbind_route", map[string]any{}, nil); err == nil {
		t.Fatal("expected error for missing thread_id in im.unbind_route")
	}
	var unbindRes map[string]any
	if err := h.Call("im.unbind_route", map[string]any{"thread_id": "th-host-created-1"}, &unbindRes); err != nil || unbindRes["removed"] != true {
		t.Fatalf("im.unbind_route = (%+v, %v)", unbindRes, err)
	}

	// 8. im.bots.remove
	if err := h.Call("im.bots.remove", map[string]any{}, nil); err == nil {
		t.Fatal("expected error for missing bot_id in im.bots.remove")
	}
	var rmRes map[string]any
	if err := h.Call("im.bots.remove", map[string]any{"bot_id": "rpc-wa-off"}, &rmRes); err != nil || rmRes["removed"] != true {
		t.Fatalf("im.bots.remove = (%+v, %v)", rmRes, err)
	}

	// 9. ui.handle_event via JSON-RPC
	var uiResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{ViewID: "settings:channels", ActionID: "select_platform:qq"}, &uiResp); err != nil || uiResp.Root == nil {
		t.Fatalf("ui.handle_event RPC failed: %v", err)
	}
}

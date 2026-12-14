package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestIMChannelsActiveRoutesIsolationTypingAndBubbleSplit(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	var (
		mu             sync.Mutex
		rpcMethods     []string
		telegramCalls  []string
		sentTexts      []string
		feishuPayloads int
		wechatPayloads int
	)

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()

		switch {
		case r.URL.Path == "/api/v1/desktop/rpc":
			method, _ := body["method"].(string)
			rpcMethods = append(rpcMethods, method)
			switch method {
			case "thread.create":
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "result": map[string]any{"id": "th-im-1"}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "result": map[string]any{"ok": true}})
			}
		case strings.HasSuffix(r.URL.Path, "/sendChatAction"):
			telegramCalls = append(telegramCalls, "typing")
			w.WriteHeader(http.StatusOK)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			telegramCalls = append(telegramCalls, "sendMessage")
			if txt, ok := body["text"].(string); ok {
				sentTexts = append(sentTexts, txt)
			}
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/feishu":
			feishuPayloads++
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/wechat/send":
			wechatPayloads++
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer mockSrv.Close()

	br := newIMBridge()
	br.client = mockSrv.Client()
	br.allowCustomHosts = true
	br.typingInterval = 50 * time.Millisecond
	br.cfg.TelegramBaseURL = mockSrv.URL
	br.applyConfig(map[string]any{
		"mycode_server_url":     mockSrv.URL,
		"telegram_bot_token":    "test-tg-token",
		"feishu_webhook_or_api": mockSrv.URL + "/feishu",
		"wechat_bridge_url":     mockSrv.URL + "/wechat",
		"max_bubble_chars":      float64(220),
		"forward_approvals":     true,
	})

	h := plugintest.StartPipeHarness(t, "mycode-im-channels", func(in io.Reader, out io.Writer) *sidecar.Server {
		s := buildServer(in, out, br)
		s.OnInit(nil)
		return s
	})

	// 1. Desktop-originated thread (not in ACTIVE_ROUTES) must NOT spam IM.
	var dec sidecar.HookDecision
	if err := h.Call("workspace.hook", sidecar.HookRequest{
		Stage:    "on_turn_completed",
		ThreadID: "th-desktop-only",
		Meta:     map[string]any{"reply": "secret local reply"},
	}, &dec); err != nil {
		t.Fatalf("desktop hook: %v", err)
	}
	mu.Lock()
	if len(sentTexts) != 0 {
		t.Fatalf("desktop-only thread leaked to IM: %v", sentTexts)
	}
	mu.Unlock()

	// 2. Inbound Telegram message binds ACTIVE_ROUTES, starts typing heartbeat, and creates thread.
	var route ActiveRoute
	if err := h.Call("im.route_inbound", InboundMessage{
		Channel: platformTelegram,
		ChatID:  "chat-99",
		Text:    "Fix unit tests",
	}, &route); err != nil {
		t.Fatalf("im.route_inbound: %v", err)
	}
	if route.ThreadID != "th-im-1" {
		t.Fatalf("expected thread th-im-1, got %+v", route)
	}
	time.Sleep(80 * time.Millisecond)

	// 3. Turn completion on bound thread splits long reply into multiple bubbles & stops typing.
	longReply := strings.Repeat("Paragraph line.\n\n", 25)
	if err := h.Call("workspace.hook", sidecar.HookRequest{
		Stage:    "on_turn_completed",
		ThreadID: "th-im-1",
		Meta:     map[string]any{"reply": longReply, "attachments": []string{"https://example.com/chart.png"}},
	}, &dec); err != nil {
		t.Fatalf("bound thread hook: %v", err)
	}

	mu.Lock()
	if len(sentTexts) < 2 {
		t.Fatalf("expected multi-bubble split, got %d bubble(s)", len(sentTexts))
	}
	if !strings.Contains(sentTexts[len(sentTexts)-1], "chart.png") {
		t.Fatalf("expected attachment URL in last bubble, got %q", sentTexts[len(sentTexts)-1])
	}
	mu.Unlock()

	// 4. Approval forwarding + inline `approve` reply via SSE stream.
	_, err := br.HandleApprovalPrompt(context.Background(), "th-im-1", "ap-7", "bash", "go test ./...")
	if err != nil {
		t.Fatalf("HandleApprovalPrompt: %v", err)
	}
	ssePayload := "event: message\ndata: {\"channel\":\"telegram\",\"chat_id\":\"chat-99\",\"text\":\"approve\"}\n\n"
	n, err := br.ConsumeSSE(context.Background(), strings.NewReader(ssePayload))
	if err != nil || n != 1 {
		t.Fatalf("ConsumeSSE = %d, %v; want 1, nil", n, err)
	}

	// 5. Verify Feishu and WeChat outbound formatters.
	br.bindRoute(platformFeishu, "oc_123", "th-fs")
	if ok, err := br.HandleTurnCompleted(context.Background(), "th-fs", "Feishu done", nil); !ok || err != nil {
		t.Fatalf("Feishu outbound failed: ok=%v err=%v", ok, err)
	}
	br.bindRoute(platformWeChat, "wx_456", "th-wx")
	if ok, err := br.HandleTurnCompleted(context.Background(), "th-wx", "WeChat done", nil); !ok || err != nil {
		t.Fatalf("WeChat outbound failed: ok=%v err=%v", ok, err)
	}

	mu.Lock()
	if feishuPayloads != 1 || wechatPayloads != 1 {
		t.Fatalf("expected feishu=1 wechat=1, got %d / %d", feishuPayloads, wechatPayloads)
	}
	mu.Unlock()

	// 6. Arc SDUI compliance across page, settings, and footer slot.
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:im-channels", Kind: "page", Route: "im-channels"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:channels", Kind: "settings", Route: "channels"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "slot:sidebar.footer.widgets", Kind: "slot", SlotID: sdui.SlotSidebarFooterWidgets})
}

type memKV struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemKV() *memKV { return &memKV{data: make(map[string][]byte)} }

func (m *memKV) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[col+"/"+key]
	if !ok {
		return nil, 0, false, nil
	}
	return append([]byte(nil), v...), 1, true, nil
}

func (m *memKV) KVPut(_ context.Context, col, key string, val []byte, _ *int64, _ int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[col+"/"+key] = append([]byte(nil), val...)
	return 1, nil
}

func TestQREncoderAndOnboardingFlows(t *testing.T) {
	shortURI, err := encodeQRPNGDataURI("https://open.feishu.cn/app")
	if err != nil || !strings.HasPrefix(shortURI, "data:image/png;base64,") {
		t.Fatalf("short QR failed: %v", err)
	}
	longURL := "https://accounts.feishu.cn/oauth/v1/authorize?client_id=cli_demo&redirect_uri=" + strings.Repeat("a", 240)
	longURI, err := encodeQRPNGDataURI(longURL)
	if err != nil || !strings.HasPrefix(longURI, "data:image/png;base64,") {
		t.Fatalf("long QR failed: %v", err)
	}

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/ilink/bot/get_bot_qrcode":
			_ = json.NewEncoder(w).Encode(map[string]any{"qrcode": "wx-tok-1", "qrcode_img_content": "https://ilinkai.weixin.qq.com/qr/1"})
		case r.URL.Path == "/ilink/bot/get_qrcode_status":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "confirmed", "bot_token": "wx-bot-sec", "bot_name": "微信小助手", "ilink_user_id": "u-wx-1"})
		case r.URL.Path == "/oauth/v1/app/registration":
			_ = r.ParseForm()
			if r.FormValue("action") == "init" {
				_ = json.NewEncoder(w).Encode(map[string]any{"device_code": "dev-1", "verification_uri_complete": "https://accounts.feishu.cn/verify?code=1", "expires_in": 300})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "cli_feishu_qr", "client_secret": "sec_feishu_qr", "app_name": "飞书扫码助手"})
			}
		case r.URL.Path == "/ai/qc/generate":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"scode": "wc-1", "url": "https://work.weixin.qq.com/ai/qc/scan?scode=wc-1"}})
		case r.URL.Path == "/ai/qc/query_result":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"status": "confirmed", "bot_info": map[string]any{"botid": "wc-bot-1", "secret": "wc-sec-1", "name": "企微智能助手"}}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockSrv.Close()

	br := newIMBridge()
	br.client = mockSrv.Client()
	br.allowCustomHosts = true
	br.baseURLs[platformWeChat] = mockSrv.URL
	br.baseURLs[platformFeishu] = mockSrv.URL
	br.baseURLs[platformWeCom] = mockSrv.URL

	// WeChat QR generate + poll
	wxSess := &QRSession{Platform: platformWeChat}
	if err := br.startWeChatQR(context.Background(), wxSess); err != nil || wxSess.QRDataURI == "" {
		t.Fatalf("startWeChatQR: %v", err)
	}
	if done, bot, err := br.pollWeChatQRStep(context.Background(), wxSess); err != nil || !done || bot == nil || bot.Secret != "wx-bot-sec" {
		t.Fatalf("pollWeChatQRStep = (%v, %+v, %v)", done, bot, err)
	}

	// Feishu QR generate + poll
	fsSess := &QRSession{Platform: platformFeishu}
	if err := br.startFeishuQR(context.Background(), fsSess); err != nil || fsSess.QRDataURI == "" {
		t.Fatalf("startFeishuQR: %v", err)
	}
	if done, bot, err := br.pollFeishuQRStep(context.Background(), fsSess); err != nil || !done || bot == nil || bot.AppID != "cli_feishu_qr" {
		t.Fatalf("pollFeishuQRStep = (%v, %+v, %v)", done, bot, err)
	}

	// WeCom QR generate + poll
	wcSess := &QRSession{Platform: platformWeCom}
	if err := br.startWeComQR(context.Background(), wcSess); err != nil || wcSess.QRDataURI == "" {
		t.Fatalf("startWeComQR: %v", err)
	}
	if done, bot, err := br.pollWeComQRStep(context.Background(), wcSess); err != nil || !done || bot == nil || bot.AppID != "wc-bot-1" {
		t.Fatalf("pollWeComQRStep = (%v, %+v, %v)", done, bot, err)
	}
}

func TestMultiBotPersistenceAllNinePlatformsAndCommands(t *testing.T) {
	var (
		mu           sync.Mutex
		sentPaths    []string
		uploadCount  int
		failNextSend bool
	)
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sentPaths = append(sentPaths, r.URL.Path)
		shouldFail := false
		if failNextSend && strings.HasSuffix(r.URL.Path, "/sendMessage") {
			shouldFail = true
			failNextSend = false
		}
		mu.Unlock()

		if shouldFail {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("transient failure"))
			return
		}
		if strings.Contains(r.Header.Get("Content-Type"), "multipart/form-data") {
			mu.Lock()
			uploadCount++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"id": 1, "first_name": "MyCodeBot", "username": "mycode_bot"}})
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "t-feishu"})
		case r.URL.Path == "/open-apis/bot/v3/info/":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "bot": map[string]any{"app_name": "飞书助手"}})
		case r.URL.Path == "/v1.0/oauth2/accessToken":
			_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "t-ding"})
		case r.URL.Path == "/cgi-bin/gettoken":
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "t-wecom"})
		case r.URL.Path == "/app/getAppAccessToken":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "t-qq"})
		case r.URL.Path == "/gateway":
			_ = json.NewEncoder(w).Encode(map[string]any{"url": "wss://example.invalid/ws"})
		case r.URL.Path == "/api/auth.test":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "team": "Acme", "user": "mycode"})
		case r.URL.Path == "/api/v10/users/@me":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "disc-1", "username": "MyCodeDiscord"})
		case r.URL.Path == "/api/v1/desktop/rpc":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "result": map[string]any{"id": "th-multi-1"}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	defer mockSrv.Close()

	kv := newMemKV()
	br := newIMBridge()
	br.kv = kv
	br.client = mockSrv.Client()
	br.allowCustomHosts = true
	br.cfg.MyCodeServerURL = mockSrv.URL
	for _, meta := range allPlatforms {
		br.baseURLs[meta.ID] = mockSrv.URL
	}

	// Register one bot on each of the 9 platforms and verify connection checks & sends.
	ctx := context.Background()
	wsDir := t.TempDir()
	for _, meta := range allPlatforms {
		appID := "app-" + string(meta.ID)
		if meta.ID == platformWeChat || meta.ID == platformWhatsApp {
			appID = mockSrv.URL
		}
		bot := br.upsertBot(ctx, BotConfig{
			Platform:         meta.ID,
			Name:             meta.NameZH + "测试号",
			Enabled:          true,
			AppID:            appID,
			Secret:           "sec-" + string(meta.ID),
			WorkspaceDir:     wsDir,
			ReplyFormat:      "text",
			ForwardApprovals: true,
			Access:           BotAccessPolicy{DMMode: "open", GroupMode: "mention"},
		})
		if _, err := br.checkBotConnection(ctx, bot.ID); err != nil {
			t.Fatalf("checkBotConnection(%s): %v", meta.ID, err)
		}
		if err := br.sendPlatformText(ctx, &bot, meta.ID, "chat-1", "hello "+string(meta.ID)); err != nil {
			t.Fatalf("sendPlatformText(%s): %v", meta.ID, err)
		}
	}

	// Verify KV persistence reloads all 9 bots cleanly in a fresh bridge.
	br2 := newIMBridge()
	br2.kv = kv
	br2.loadPersistedState(ctx)
	if len(br2.listAllBots()) != 9 {
		t.Fatalf("expected 9 persisted bots after reload, got %d", len(br2.listAllBots()))
	}

	// Verify DM allowlist enforcement + group history capture on unmentioned group message.
	tgBots := br.listBotsByPlatform(platformTelegram)
	tgBot := tgBots[0]
	tgBot.Access = BotAccessPolicy{DMMode: "allowlist", DMAllowlist: []string{"owner-1"}, GroupMode: "mention"}
	br.upsertBot(ctx, tgBot)

	// Unmentioned group message is captured in group history but does NOT start a thread.
	if r, err := br.HandleInbound(ctx, InboundMessage{
		BotID: tgBot.ID, Channel: platformTelegram, ChatID: "grp-1", SenderID: "u-9", SenderName: "Alice",
		IsGroup: true, IsMentioned: false, Text: "We should refactor auth middleware",
	}); err != nil || r.ThreadID != "" {
		t.Fatalf("unmentioned group message should not open thread: route=%+v err=%v", r, err)
	}
	if hist := br.queryGroupHistory(platformTelegram, "grp-1", 10); len(hist) != 1 {
		t.Fatalf("expected 1 captured group history record, got %d", len(hist))
	}

	// Unauthorized DM receives User ID guidance and does not create a thread.
	if r, err := br.HandleInbound(ctx, InboundMessage{
		BotID: tgBot.ID, Channel: platformTelegram, ChatID: "stranger-99", SenderID: "stranger-99", Text: "hi",
	}); err != nil || r.ThreadID != "" {
		t.Fatalf("unauthorized DM should be rejected without thread: route=%+v err=%v", r, err)
	}

	// Authorized DM slash commands (both Chinese and English aliases, plus full-width `／`) work cleanly.
	for _, cmd := range []string{"/帮助", "／状态", "/项目", "/智能体 codex", "/模型 claude", "/新建", "/会话", "/历史", "/群消息", "/解绑", "/版本", "/help", "/status", "/ws", "/agent codex", "/version"} {
		if _, err := br.HandleInbound(ctx, InboundMessage{
			BotID: tgBot.ID, Channel: platformTelegram, ChatID: "owner-1", SenderID: "owner-1", Text: cmd,
		}); err != nil {
			t.Fatalf("slash command %q failed: %v", cmd, err)
		}
	}

	// Outgoing tool-call XML tag sanitizer hides raw tags.
	cleaned := sanitizeOutgoingReply("完成修改<function_calls><invoke name=\"bash\"/></function_calls>请查收", true)
	if strings.Contains(cleaned, "<function_calls>") || !strings.Contains(cleaned, "已隐藏内部工具调用片段") {
		t.Fatalf("unexpected sanitized reply: %q", cleaned)
	}

	// Native local file upload + deferred delivery retry on transient send error.
	route, err := br.HandleInbound(ctx, InboundMessage{
		BotID: tgBot.ID, Channel: platformTelegram, ChatID: "owner-1", SenderID: "owner-1", Text: "generate report",
	})
	if err != nil || route.ThreadID == "" {
		t.Fatalf("authorized inbound failed: %+v, %v", route, err)
	}
	attFile := t.TempDir() + "/summary.txt"
	if err := writeTestFile(attFile, "hello attachment"); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	failNextSend = true
	mu.Unlock()
	if _, err := br.HandleTurnCompleted(ctx, route.ThreadID, "Done!", []string{attFile}); err == nil {
		t.Fatal("expected initial transient outbound error to enqueue deferred delivery")
	}
	if defs := br.listDeferred(); len(defs) != 1 || defs[0].State != "pending" {
		t.Fatalf("expected 1 pending deferred delivery, got %+v", defs)
	}
	br.mu.Lock()
	for _, d := range br.deferred {
		d.NextRetryAt = time.Now().UTC().Add(-time.Second)
	}
	br.mu.Unlock()
	if delivered := br.sweepDeferredRetries(ctx); delivered != 1 {
		t.Fatalf("expected sweepDeferredRetries to deliver 1 item, got %d", delivered)
	}
	mu.Lock()
	gotUploads := uploadCount
	mu.Unlock()
	if gotUploads < 1 {
		t.Fatalf("expected multipart attachment upload during retry, got %d", gotUploads)
	}

	// Full UI interactive flow + SDUI tree validation across all tabs and drawers.
	for _, ev := range []sdui.UIEvent{
		{ViewID: "settings:channels", ActionID: "select_platform:feishu"},
		{ViewID: "settings:channels", ActionID: "open_qr"},
		{ViewID: "settings:channels", ActionID: "open_manual"},
		{ViewID: "settings:channels", ActionID: "submit_manual", FormValues: map[string]any{"m_alias": "飞书测试2", "m_appid": "cli_test2", "m_secret": "sec2", "m_workspace": wsDir}},
		{ViewID: "settings:channels", ActionID: "switch_tab", FormValues: map[string]any{"im_active_tab": 1.0}},
		{ViewID: "settings:channels", ActionID: "switch_tab", FormValues: map[string]any{"im_active_tab": 2.0}},
		{ViewID: "settings:channels", ActionID: "switch_tab", FormValues: map[string]any{"im_active_tab": 3.0}},
		{ViewID: "settings:channels", ActionID: "save_global", FormValues: map[string]any{"g_default_agent": 1.0, "g_max_bubble": "3600", "g_hist_days": "14", "g_hide_tools": true, "g_hist_on": true, "g_forward_appr": true}},
		{ViewID: "settings:channels", ActionID: "switch_tab", FormValues: map[string]any{"im_active_tab": 0.0}},
	} {
		resp := br.handleUIEvent(ctx, ev)
		if resp == nil || resp.Root == nil {
			t.Fatalf("nil UI response for action %q", ev.ActionID)
		}
		if err := sdui.ValidateTree(resp.Root); err != nil {
			t.Fatalf("ValidateTree failed after action %q: %v", ev.ActionID, err)
		}
		if ev.ActionID == "select_platform:feishu" || (ev.ActionID == "switch_tab" && ev.FormValues["im_active_tab"] == 0.0) {
			rawTree, _ := json.Marshal(resp.Root)
			for _, needle := range []string{"im-guide-card", "im-guide-cmd-table", "/状态", "/智能体", "同意 / 拒绝", "/status", "/agent", "approve / deny"} {
				if !strings.Contains(string(rawTree), needle) {
					t.Fatalf("expected bots view to contain usage guide element %q", needle)
				}
			}
		}
	}
}

func writeTestFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

func TestPureGoWebSocketClientRoundTrip(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	srvDone := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			srvDone <- err
			return
		}
		defer func() { _ = conn.Close() }()
		br := bufio.NewReader(conn)
		req, err := http.ReadRequest(br)
		if err != nil {
			srvDone <- err
			return
		}
		accept := computeWSAccept(req.Header.Get("Sec-WebSocket-Key"))
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept)

		// Read masked text frame from client and echo back unmasked.
		var hdr [2]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			srvDone <- err
			return
		}
		n := int(hdr[1] & 0x7F)
		var mask [4]byte
		_, _ = io.ReadFull(br, mask[:])
		buf := make([]byte, n)
		_, _ = io.ReadFull(br, buf)
		for i := range buf {
			buf[i] ^= mask[i%4]
		}
		// Send unmasked Ping first, then unmasked Text echo.
		_, _ = conn.Write([]byte{0x89, 0x02, 'h', 'i'})
		reply := append([]byte("echo:"), buf...)
		_, _ = conn.Write(append([]byte{0x81, byte(len(reply))}, reply...))
		srvDone <- nil
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, err := dialWebSocket(ctx, "ws://"+ln.Addr().String()+"/ws", nil)
	if err != nil {
		t.Fatalf("dialWebSocket: %v", err)
	}
	defer func() { _ = ws.Close() }()

	if err := ws.WriteText([]byte("ping-im")); err != nil {
		t.Fatalf("WriteText: %v", err)
	}
	op, data, err := ws.ReadMessage(ctx)
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	if op != wsOpText || string(data) != "echo:ping-im" {
		t.Fatalf("got op=%d data=%q, want text echo:ping-im", op, string(data))
	}
	if err := <-srvDone; err != nil {
		t.Fatalf("mock ws server error: %v", err)
	}
}

func TestWeChatILinkProtocolFullRoundTrip(t *testing.T) {
	var (
		mu             sync.Mutex
		sawNotifyStart bool
		sawGetUpdates  bool
		sawSendMessage bool
		sentCtxToken   string
		sentMsgType    float64
		sentClientID   string
		pollCount      int
	)
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("AuthorizationType") != "ilink_bot_token" ||
			r.Header.Get("iLink-App-Id") != "bot" ||
			r.Header.Get("X-WECHAT-UIN") == "" ||
			r.Header.Get("Authorization") != "Bearer wx-live-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/ilink/bot/msg/notifystart":
			sawNotifyStart = true
			_ = json.NewEncoder(w).Encode(map[string]any{"ret": 0})
		case "/ilink/bot/getupdates":
			sawGetUpdates = true
			pollCount++
			if pollCount == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ret":             0,
					"get_updates_buf": "buf-2",
					"msgs": []map[string]any{
						{
							"message_id":    "msg-1001",
							"from_user_id":  "user-wx-1@im.wechat",
							"message_type":  1,
							"context_token": "ctx-tok-abc",
							"item_list": []map[string]any{
								{"type": 1, "text_item": map[string]any{"text": "/status"}},
							},
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ret": 0, "get_updates_buf": "buf-2", "msgs": []any{}})
		case "/ilink/bot/sendmessage":
			sawSendMessage = true
			if msgObj, ok := body["msg"].(map[string]any); ok {
				sentCtxToken, _ = msgObj["context_token"].(string)
				sentMsgType, _ = msgObj["message_type"].(float64)
				sentClientID, _ = msgObj["client_id"].(string)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ret": 0})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ret": 0})
		}
	}))
	defer mockSrv.Close()

	br := newIMBridge()
	br.kv = newMemKV()
	br.client = mockSrv.Client()
	br.longPollClient = mockSrv.Client()
	br.allowCustomHosts = true

	bot := br.upsertBot(context.Background(), BotConfig{
		Platform:  platformWeChat,
		Name:      "微信测试号",
		Enabled:   true,
		AppID:     mockSrv.URL,
		Secret:    "wx-live-tok",
		BotUserID: "bot-1@im.bot",
		Transport: "iLink 长轮询",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go br.runWeChatLoop(ctx, bot)

	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := sawSendMessage
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancel()

	mu.Lock()
	defer mu.Unlock()
	if !sawNotifyStart || !sawGetUpdates || !sawSendMessage {
		t.Fatalf("expected notifystart=%v getupdates=%v sendmessage=%v all true", sawNotifyStart, sawGetUpdates, sawSendMessage)
	}
	if sentCtxToken != "ctx-tok-abc" || sentMsgType != 2 || !strings.HasPrefix(sentClientID, "mycode-wx-") {
		t.Fatalf("invalid iLink sendmessage fields: ctxToken=%q msgType=%v clientID=%q", sentCtxToken, sentMsgType, sentClientID)
	}
	if err := checkWeChatILinkRejection([]byte(`{"ret":-14,"errmsg":"session timeout"}`)); err == nil {
		t.Fatal("expected ret=-14 to return stale-token error")
	}
}

func TestChineseSlashCommandsAndApprovals(t *testing.T) {
	ctx := context.Background()
	br := newIMBridge()
	br.kv = newMemKV()

	bot := br.upsertBot(ctx, BotConfig{
		Platform: platformWeChat,
		Name:     "微信助手",
		Enabled:  true,
		Agent:    "antigravity",
		Access:   BotAccessPolicy{DMMode: "open"},
	})

	// 1. /帮助 & full-width ／帮助 return Chinese command guide.
	for _, raw := range []string{"/帮助", "／帮助", "/help"} {
		handled, reply := br.handleSlashCommand(ctx, &bot, InboundMessage{Channel: platformWeChat, ChatID: "u1", Text: raw}, nil)
		if !handled {
			t.Fatalf("expected %q handled as slash command", raw)
		}
		for _, want := range []string{"/帮助", "/状态", "/新建", "/停止", "/项目", "/智能体", "/会话", "/续接", "/历史", "/群消息", "/诊断", "/解绑", "同意 / 拒绝"} {
			if !strings.Contains(reply, want) {
				t.Fatalf("expected %q reply to include %q, got:\n%s", raw, want, reply)
			}
		}
	}

	// 2. Full-width space + Chinese alias `/智能体　codex` switches default agent.
	handled, reply := br.handleSlashCommand(ctx, &bot, InboundMessage{Channel: platformWeChat, ChatID: "u1", Text: "／智能体\u3000codex"}, nil)
	if !handled || !strings.Contains(reply, "codex") {
		t.Fatalf("expected ／智能体 codex handled, got handled=%v reply=%q", handled, reply)
	}
	if got := br.effectiveDefaultAgent(&bot); got != "codex" {
		// Re-fetch updated bot from store.
		if updated := br.resolveBotForMessage(bot.ID, platformWeChat); updated == nil || updated.Agent != "codex" {
			t.Fatalf("expected updated bot agent=codex, got %+v (effective=%q)", updated, got)
		}
	}

	// 3. `/会话 th-cn-1` and `/续接 th-cn-2` bind sessions cleanly; `/解绑` clears binding.
	handled, reply = br.handleSlashCommand(ctx, &bot, InboundMessage{Channel: platformWeChat, ChatID: "u1", Text: "/会话 th-cn-1"}, nil)
	if !handled || !strings.Contains(reply, "th-cn-1") {
		t.Fatalf("expected /会话 th-cn-1 to bind, got handled=%v reply=%q", handled, reply)
	}
	handled, reply = br.handleSlashCommand(ctx, &bot, InboundMessage{Channel: platformWeChat, ChatID: "u1", Text: "/续接 th-cn-2"}, nil)
	if !handled || !strings.Contains(reply, "th-cn-2") {
		t.Fatalf("expected /续接 th-cn-2 to bind, got handled=%v reply=%q", handled, reply)
	}
	handled, reply = br.handleSlashCommand(ctx, &bot, InboundMessage{Channel: platformWeChat, ChatID: "u1", Text: "/解绑"}, &ActiveRoute{ThreadID: "th-cn-2"})
	if !handled || !strings.Contains(reply, "已解除会话 th-cn-2") {
		t.Fatalf("expected /解绑 to unbind th-cn-2, got handled=%v reply=%q", handled, reply)
	}

	// 4. Cross-language CommandAllowlist: allowing Chinese `状态` permits both `/状态` and `/status` while denying `/新建`.
	restricted := bot
	restricted.Access.CommandAllowlist = []string{"状态", "/项目"}
	for _, allowed := range []string{"/状态", "/status", "／项目", "/ws"} {
		cmd, _, ok := parseSlashCommand(allowed)
		if !ok || !br.isCommandAllowed(&restricted, cmd) {
			t.Fatalf("expected %q permitted by Chinese allowlist", allowed)
		}
	}
	for _, blocked := range []string{"/新建", "/new", "/解绑"} {
		cmd, _, ok := parseSlashCommand(blocked)
		if !ok || br.isCommandAllowed(&restricted, cmd) {
			t.Fatalf("expected %q blocked by allowlist", blocked)
		}
	}

	// 5. Chinese and English inline tool approval replies parse cleanly.
	for _, txt := range []string{"同意", "放行", "批准", "/同意", "approve"} {
		if dec, ok := parseApprovalReply(txt); !ok || dec != "approved" {
			t.Fatalf("parseApprovalReply(%q) = (%q, %v), want (approved, true)", txt, dec, ok)
		}
	}
	for _, txt := range []string{"拒绝", "取消", "/拒绝", "deny"} {
		if dec, ok := parseApprovalReply(txt); !ok || dec != "denied" {
			t.Fatalf("parseApprovalReply(%q) = (%q, %v), want (denied, true)", txt, dec, ok)
		}
	}
}

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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

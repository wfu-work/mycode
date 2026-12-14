package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTelegramDiscordSlackWhatsAppGlobalFlows(t *testing.T) {
	ctx := context.Background()

	// ---- 1. Telegram ----
	var (
		mu          sync.Mutex
		tgGetMeMode string
		tgPollCount int
		tgSentCh    = make(chan string, 4)
		tgStop      = make(chan struct{})
		tgUploadURL []string
	)
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		mode := tgGetMeMode
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			switch mode {
			case "http_err":
				w.WriteHeader(http.StatusUnauthorized)
			case "ok_false_desc":
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "description": "bad token"})
			case "ok_false_nodesc":
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false})
			case "no_username":
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"id": 1, "first_name": "FirstOnly"}})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"id": 1, "first_name": "TG", "username": "tg_bot"}})
			}
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			mu.Lock()
			tgPollCount++
			n := tgPollCount
			mu.Unlock()
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"result": []map[string]any{
						{"update_id": 10}, // nil message
						{"update_id": 11, "message": map[string]any{"chat": map[string]any{"id": 100, "type": "private"}, "from": map[string]any{"id": 100, "first_name": "Ann"}, "text": "  "}},
						{"update_id": 12, "message": map[string]any{"chat": map[string]any{"id": 200, "type": "private"}, "from": map[string]any{"id": 200, "username": "alice"}, "text": "/version"}},
						{"update_id": 13, "message": map[string]any{"chat": map[string]any{"id": -300, "type": "supergroup"}, "from": map[string]any{"id": 201, "first_name": "Bob"}, "caption": "/version"}},
					},
				})
				return
			}
			select {
			case <-r.Context().Done():
			case <-tgStop:
			}
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			txt, _ := body["text"].(string)
			tgSentCh <- txt
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 501}})
		case strings.HasSuffix(r.URL.Path, "/sendPhoto"), strings.HasSuffix(r.URL.Path, "/sendDocument"):
			mu.Lock()
			tgUploadURL = append(tgUploadURL, r.URL.Path)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	defer tgSrv.Close()

	br := newIMBridge()
	br.client = tgSrv.Client()
	br.allowCustomHosts = true
	br.baseURLs[platformTelegram] = tgSrv.URL

	// Missing token errors
	if _, err := br.checkTelegramConnection(ctx, BotConfig{}); err == nil {
		t.Fatal("expected missing telegram token error")
	}
	if err := br.sendTelegramText(ctx, nil, "1", "hi"); err == nil {
		t.Fatal("expected missing telegram token error on sendText")
	}
	if err := br.sendTelegramAttachment(ctx, nil, "1", "a.png"); err == nil {
		t.Fatal("expected missing telegram token error on sendAttachment")
	}

	// checkTelegramConnection branches
	for _, m := range []string{"http_err", "ok_false_desc", "ok_false_nodesc"} {
		mu.Lock()
		tgGetMeMode = m
		mu.Unlock()
		if _, err := br.checkTelegramConnection(ctx, BotConfig{Secret: "tok"}); err == nil {
			t.Fatalf("checkTelegramConnection mode=%s expected error", m)
		}
	}
	mu.Lock()
	tgGetMeMode = "no_username"
	mu.Unlock()
	if res, err := br.checkTelegramConnection(ctx, BotConfig{Secret: "tok"}); err != nil || !strings.Contains(res, "FirstOnly") {
		t.Fatalf("checkTelegramConnection no_username = (%q, %v)", res, err)
	}

	// sendTelegramAttachment photo vs document
	tmpDir := t.TempDir()
	imgFile := filepath.Join(tmpDir, "shot.png")
	docFile := filepath.Join(tmpDir, "spec.txt")
	_ = os.WriteFile(imgFile, []byte("PNG"), 0o644)
	_ = os.WriteFile(docFile, []byte("TXT"), 0o644)
	tgBot := br.upsertBot(ctx, BotConfig{
		Platform: platformTelegram,
		Name:     "TGPoller",
		Enabled:  true,
		Secret:   "tg-tok",
		Access:   BotAccessPolicy{DMMode: "open", GroupMode: "mention"},
	})
	if err := br.sendTelegramAttachment(ctx, &tgBot, "1", imgFile); err != nil {
		t.Fatalf("sendTelegramAttachment photo failed: %v", err)
	}
	if err := br.sendTelegramAttachment(ctx, &tgBot, "1", docFile); err != nil {
		t.Fatalf("sendTelegramAttachment doc failed: %v", err)
	}
	mu.Lock()
	if len(tgUploadURL) != 2 || !strings.HasSuffix(tgUploadURL[0], "/sendPhoto") || !strings.HasSuffix(tgUploadURL[1], "/sendDocument") {
		t.Fatalf("unexpected telegram upload paths: %v", tgUploadURL)
	}
	mu.Unlock()

	// runTelegramLoop missing token exits immediately with error status
	br.runTelegramLoop(ctx, BotConfig{ID: "tg-notok", Platform: platformTelegram})
	if st := br.getBotStatus("tg-notok"); st.State != "error" {
		t.Fatalf("expected error state for missing telegram token, got %+v", st)
	}

	// runTelegramLoop processes private + group caption updates
	mu.Lock()
	tgGetMeMode = "ok"
	mu.Unlock()
	tgCtx, tgCancel := context.WithCancel(ctx)
	tgDone := make(chan struct{})
	go func() {
		defer close(tgDone)
		br.runTelegramLoop(tgCtx, tgBot)
	}()
	for range 2 {
		select {
		case got := <-tgSentCh:
			if !strings.Contains(got, "MyCode IM") {
				t.Fatalf("unexpected telegram reply: %q", got)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for telegram loop replies")
		}
	}
	tgCancel()
	close(tgStop)
	<-tgDone

	// ---- 2. Discord ----
	dcIdentifyCh := make(chan string, 2)
	dcWSURL, closeDCWS := startMockWSServer(t, func(conn net.Conn, br *bufio.Reader, _ *http.Request) {
		_ = writeServerWSFrame(conn, true, wsOpText, false, []byte(`{"op":10,"d":{"heartbeat_interval":60000}}`))
		if _, data, err := readClientWSFrame(br); err == nil {
			dcIdentifyCh <- string(data)
		}
		// Bot message ignored; human message dispatched
		_ = writeServerWSFrame(conn, true, wsOpText, false, []byte(`{"op":0,"s":1,"t":"MESSAGE_CREATE","d":{"id":"m0","channel_id":"ch-1","content":"/version","author":{"id":"b1","username":"Bot","bot":true}}}`))
		_ = writeServerWSFrame(conn, true, wsOpText, false, []byte(`{"op":0,"s":2,"t":"MESSAGE_CREATE","d":{"id":"m1","channel_id":"ch-1","guild_id":"g-1","content":"/version","author":{"id":"u1","username":"Human","bot":false},"mentions":[{"id":"me"}]}}`))
		_, _ = io.Copy(io.Discard, br)
	})
	defer closeDCWS()

	var (
		dcMeMode      string
		dcReplyCh     = make(chan string, 2)
		dcPatchCalled bool
		dcUploadHit   bool
	)
	dcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v10/users/@me":
			switch dcMeMode {
			case "http_err":
				w.WriteHeader(http.StatusUnauthorized)
			case "empty_id":
				_ = json.NewEncoder(w).Encode(map[string]any{"username": "no-id"})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "123", "username": "MyBot"})
			}
		case r.URL.Path == "/api/v10/gateway/bot":
			_ = json.NewEncoder(w).Encode(map[string]any{"url": dcWSURL})
		case strings.HasPrefix(r.URL.Path, "/api/v10/channels/") && r.Method == http.MethodPatch:
			dcPatchCalled = true
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "msg-edit"})
		case strings.HasPrefix(r.URL.Path, "/api/v10/channels/"):
			if strings.Contains(r.Header.Get("Content-Type"), "multipart/form-data") {
				dcUploadHit = true
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "att-1"})
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			c, _ := body["content"].(string)
			select {
			case dcReplyCh <- c:
			default:
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "dc-msg-99"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer dcSrv.Close()

	br.client = dcSrv.Client()
	br.baseURLs[platformDiscord] = dcSrv.URL

	if _, err := br.checkDiscordConnection(ctx, BotConfig{}); err == nil {
		t.Fatal("expected missing discord token error")
	}
	dcMeMode = "http_err"
	if _, err := br.checkDiscordConnection(ctx, BotConfig{Secret: "s"}); err == nil {
		t.Fatal("expected discord http error")
	}
	dcMeMode = "empty_id"
	if _, err := br.checkDiscordConnection(ctx, BotConfig{Secret: "s"}); err == nil {
		t.Fatal("expected discord empty_id error")
	}
	dcMeMode = "ok"
	if err := br.sendDiscordText(ctx, nil, "ch", "hi"); err == nil {
		t.Fatal("expected nil discord bot error")
	}
	if err := br.sendDiscordAttachment(ctx, nil, "ch", docFile); err == nil {
		t.Fatal("expected nil discord bot attachment error")
	}
	dcBot := br.upsertBot(ctx, BotConfig{
		Platform: platformDiscord,
		Name:     "DiscordWS",
		Enabled:  true,
		Secret:   "dc-tok",
		Access:   BotAccessPolicy{DMMode: "open", GroupMode: "mention"},
	})
	if err := br.sendDiscordAttachment(ctx, &dcBot, "ch-1", docFile); err != nil || !dcUploadHit {
		t.Fatalf("sendDiscordAttachment failed: err=%v hit=%v", err, dcUploadHit)
	}

	// Streaming placeholder + edit on Discord & Telegram
	if msgID, err := br.sendStreamingPlaceholder(ctx, &dcBot, "ch-1"); err != nil || msgID != "dc-msg-99" {
		t.Fatalf("discord sendStreamingPlaceholder = (%q, %v)", msgID, err)
	}
	if err := br.editStreamingMessage(ctx, &dcBot, "ch-1", "dc-msg-99", "updated"); err != nil || !dcPatchCalled {
		t.Fatalf("discord editStreamingMessage failed: err=%v patch=%v", err, dcPatchCalled)
	}
	// Drain placeholder content from dcReplyCh before starting WS loop
	<-dcReplyCh

	dcCtx, dcCancel := context.WithCancel(ctx)
	dcDone := make(chan struct{})
	go func() {
		defer close(dcDone)
		br.runDiscordLoop(dcCtx, dcBot)
	}()
	select {
	case idMsg := <-dcIdentifyCh:
		if !strings.Contains(idMsg, `"op":2`) {
			t.Fatalf("expected Discord op 2 identify, got %q", idMsg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Discord Identify")
	}
	select {
	case rep := <-dcReplyCh:
		if !strings.Contains(rep, "MyCode IM") {
			t.Fatalf("unexpected Discord reply: %q", rep)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Discord reply")
	}
	dcCancel()
	<-dcDone

	// ---- 3. Slack ----
	slAckCh := make(chan string, 2)
	slWSURL, closeSLWS := startMockWSServer(t, func(conn net.Conn, br *bufio.Reader, _ *http.Request) {
		env := `{"envelope_id":"env-42","type":"events_api","payload":{"event":{"type":"app_mention","channel":"C1","channel_type":"channel","user":"U1","text":"/version"}}}`
		_ = writeServerWSFrame(conn, true, wsOpText, false, []byte(env))
		if _, data, err := readClientWSFrame(br); err == nil {
			slAckCh <- string(data)
		}
		_, _ = io.Copy(io.Discard, br)
	})
	defer closeSLWS()

	var (
		slAuthMode string
		slPostCh   = make(chan string, 2)
	)
	slSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth.test":
			switch slAuthMode {
			case "http_err":
				w.WriteHeader(http.StatusInternalServerError)
			case "err_msg":
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_auth"})
			case "err_empty":
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "team": "T", "user": "mycode"})
			}
		case "/api/apps.connections.open":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": slWSURL})
		case "/api/chat.postMessage":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			txt, _ := body["text"].(string)
			slPostCh <- txt
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer slSrv.Close()

	br.client = slSrv.Client()
	br.baseURLs[platformSlack] = slSrv.URL

	if _, err := br.checkSlackConnection(ctx, BotConfig{}); err == nil {
		t.Fatal("expected missing slack token error")
	}
	for _, m := range []string{"http_err", "err_msg", "err_empty"} {
		slAuthMode = m
		if _, err := br.checkSlackConnection(ctx, BotConfig{Secret: "xoxb-1"}); err == nil {
			t.Fatalf("checkSlackConnection mode=%s expected error", m)
		}
	}
	if err := br.sendSlackText(ctx, nil, "C1", "hi"); err == nil {
		t.Fatal("expected nil slack bot error")
	}
	br.runSlackLoop(ctx, BotConfig{ID: "sl-missing", Platform: platformSlack})
	if st := br.getBotStatus("sl-missing"); st.State != "error" {
		t.Fatalf("expected error status for slack missing tokens, got %+v", st)
	}

	slBot := br.upsertBot(ctx, BotConfig{
		Platform: platformSlack,
		Name:     "SlackWS",
		Enabled:  true,
		AppID:    "xapp-1",
		Secret:   "xoxb-1",
		Access:   BotAccessPolicy{DMMode: "open", GroupMode: "mention"},
	})
	slCtx, slCancel := context.WithCancel(ctx)
	slDone := make(chan struct{})
	go func() {
		defer close(slDone)
		br.runSlackLoop(slCtx, slBot)
	}()
	select {
	case ack := <-slAckCh:
		if !strings.Contains(ack, "env-42") {
			t.Fatalf("unexpected slack ack: %q", ack)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for slack ACK")
	}
	select {
	case rep := <-slPostCh:
		if !strings.Contains(rep, "MyCode IM") {
			t.Fatalf("unexpected slack reply: %q", rep)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for slack reply")
	}
	slCancel()
	<-slDone

	// ---- 4. WhatsApp ----
	waSendCh := make(chan string, 2)
	waStop := make(chan struct{})
	waSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			if r.Header.Get("Authorization") != "Bearer wa-sec" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/events":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: message\ndata: {\"channel\":\"whatsapp\",\"chat_id\":\"+86138\",\"is_self_chat\":true,\"text\":\"/version\"}\n\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-waStop:
			}
		case "/send":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			txt, _ := body["text"].(string)
			waSendCh <- txt
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer waSrv.Close()

	br.client = waSrv.Client()
	if _, err := br.checkWhatsAppConnection(ctx, BotConfig{}); err == nil {
		t.Fatal("expected missing whatsapp app_id error")
	}
	if _, err := br.checkWhatsAppConnection(ctx, BotConfig{AppID: waSrv.URL, Secret: "wrong"}); err == nil {
		t.Fatal("expected whatsapp 401 health error")
	}
	if res, err := br.checkWhatsAppConnection(ctx, BotConfig{AppID: "+8613800138000"}); err != nil || !strings.Contains(res, "+8613800138000") {
		t.Fatalf("whatsapp JID check = (%q, %v)", res, err)
	}
	if err := br.sendWhatsAppText(ctx, nil, "c1", "hi"); err == nil {
		t.Fatal("expected nil whatsapp bot error")
	}
	if err := br.sendWhatsAppText(ctx, &BotConfig{AppID: "+86138"}, "c1", "hi"); err == nil {
		t.Fatal("expected bridge URL required error for JID send")
	}

	// Non-HTTP WhatsApp loop exits immediately on canceled ctx
	jidCtx, jidCancel := context.WithCancel(ctx)
	jidCancel()
	br.runWhatsAppLoop(jidCtx, BotConfig{ID: "wa-jid", AppID: "+86138"})

	waBot := br.upsertBot(ctx, BotConfig{
		Platform: platformWhatsApp,
		Name:     "WABridge",
		Enabled:  true,
		AppID:    waSrv.URL,
		Secret:   "wa-sec",
		Access:   BotAccessPolicy{DMMode: "self_only", GroupMode: "mention"},
	})
	waCtx, waCancel := context.WithCancel(ctx)
	waDone := make(chan struct{})
	go func() {
		defer close(waDone)
		br.runWhatsAppLoop(waCtx, waBot)
	}()
	select {
	case rep := <-waSendCh:
		if !strings.Contains(rep, "MyCode IM") {
			t.Fatalf("unexpected whatsapp reply: %q", rep)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for whatsapp reply")
	}
	waCancel()
	close(waStop)
	<-waDone
}

func TestUnifiedDispatchStreamingLifecycleAndQRSessions(t *testing.T) {
	ctx := context.Background()
	br := newIMBridge()
	br.allowCustomHosts = true

	// Unsupported channel errors
	if err := br.sendPlatformText(ctx, nil, imPlatform("carrier_pigeon"), "c1", "hi"); err == nil {
		t.Fatal("expected unsupported channel error")
	}
	if err := br.sendPlatformAttachment(ctx, nil, platformWeChat, "c1", "a.txt"); err == nil {
		t.Fatal("expected fallback text-link error for unsupported attachment channel")
	}
	if err := br.sendPlatformAttachment(ctx, nil, platformFeishu, "c1", "a.txt"); err == nil {
		t.Fatal("expected error for nil feishu attachment bot")
	}
	if err := br.sendPlatformAttachment(ctx, nil, platformDiscord, "c1", "a.txt"); err == nil {
		t.Fatal("expected error for nil discord attachment bot")
	}

	// sendStreamingPlaceholder & editStreamingMessage edge cases
	if id, err := br.sendStreamingPlaceholder(ctx, &BotConfig{Platform: platformTelegram}, "c1"); err != nil || id != "" {
		t.Fatalf("missing tg token placeholder = (%q, %v)", id, err)
	}
	if id, err := br.sendStreamingPlaceholder(ctx, &BotConfig{Platform: platformDiscord}, "c1"); err != nil || id != "" {
		t.Fatalf("missing dc token placeholder = (%q, %v)", id, err)
	}
	if id, err := br.sendStreamingPlaceholder(ctx, &BotConfig{Platform: platformSlack}, "c1"); err != nil || id != "" {
		t.Fatalf("unsupported placeholder = (%q, %v)", id, err)
	}
	if err := br.editStreamingMessage(ctx, &BotConfig{Platform: platformTelegram}, "c1", "1", "hi"); err == nil {
		t.Fatal("expected missing token error on tg edit")
	}
	if err := br.editStreamingMessage(ctx, &BotConfig{Platform: platformDiscord}, "c1", "1", "hi"); err == nil {
		t.Fatal("expected missing token error on dc edit")
	}
	if err := br.editStreamingMessage(ctx, &BotConfig{Platform: platformSlack}, "c1", "1", "hi"); err == nil {
		t.Fatal("expected unsupported edit error")
	}

	// checkBotConnection error branches + disabled bot state preservation
	if _, err := br.checkBotConnection(ctx, "nonexistent"); err == nil {
		t.Fatal("expected not found error")
	}
	badPlat := br.upsertBot(ctx, BotConfig{Platform: imPlatform("invalid"), Enabled: true})
	if _, err := br.checkBotConnection(ctx, badPlat.ID); err == nil {
		t.Fatal("expected unsupported platform error")
	}
	disabledWA := br.upsertBot(ctx, BotConfig{Platform: platformWhatsApp, Enabled: false, AppID: "+15551234567"})
	if _, err := br.checkBotConnection(ctx, disabledWA.ID); err != nil {
		t.Fatalf("disabled whatsapp JID check failed: %v", err)
	}
	if st := br.getBotStatus(disabledWA.ID); st.State != "stopped" {
		t.Fatalf("disabled bot should remain stopped after check, got %q", st.State)
	}

	// startBotRuntime no-op for missing or disabled bot; WeCom runtime start + stopAllRuntimes
	br.startBotRuntime("missing-id")
	br.startBotRuntime(disabledWA.ID)

	wcChecked := make(chan struct{}, 1)
	wcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "tok"})
		select {
		case wcChecked <- struct{}{}:
		default:
		}
	}))
	defer wcSrv.Close()
	br.client = wcSrv.Client()
	br.baseURLs[platformWeCom] = wcSrv.URL
	wcBot := br.upsertBot(ctx, BotConfig{Platform: platformWeCom, Enabled: true, AppID: "ww1", Secret: "sec"})
	br.startBotRuntime(wcBot.ID)
	select {
	case <-wcChecked:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WeCom runtime check")
	}

	// QR Sessions: Slack manifest, Telegram portal, WeChat failure fallback, WeChat live + cancel
	slQR := br.startQRSession(ctx, platformSlack)
	if !slQR.ManualMode || slQR.ManifestJSON == "" || slQR.State != "qr_ready" || slQR.QRDataURI == "" {
		t.Fatalf("unexpected Slack QR session: %+v", slQR)
	}
	tgQR := br.startQRSession(ctx, platformTelegram)
	if !tgQR.ManualMode || tgQR.State != "qr_ready" {
		t.Fatalf("unexpected Telegram QR session: %+v", tgQR)
	}

	// Failing live QR server falls back gracefully with portal QRDataURI
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failSrv.Close()
	br.client = failSrv.Client()
	br.baseURLs[platformWeChat] = failSrv.URL
	br.baseURLs[platformWeCom] = failSrv.URL
	errQR := br.startQRSession(ctx, platformWeChat)
	if errQR.State != "error" || errQR.QRDataURI == "" {
		t.Fatalf("expected graceful fallback error QR with portal image, got %+v", errQR)
	}
	errWCQR := br.startQRSession(ctx, platformWeCom)
	if errWCQR.State != "error" {
		t.Fatalf("expected error state for failing WeCom QR, got %+v", errWCQR)
	}

	// Live WeChat QR starts poll loop; stopAllRuntimes cancels both bot and QR loops cleanly
	okQRSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"qrcode": "q1", "qrcode_img_content": "https://ilinkai.weixin.qq.com/q1"})
	}))
	defer okQRSrv.Close()
	br.client = okQRSrv.Client()
	br.baseURLs[platformWeChat] = okQRSrv.URL
	liveQR := br.startQRSession(ctx, platformWeChat)
	if liveQR.State != "qr_ready" || liveQR.ManualMode {
		t.Fatalf("expected live WeChat qr_ready, got %+v", liveQR)
	}
	// Immediately verify runQRPollLoop exits cleanly when ctx is already canceled
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	br.runQRPollLoop(canceled, liveQR.ID)

	br.stopAllRuntimes()
	br.cancelActiveQR()
}

func TestWebSocketClientComprehensive(t *testing.T) {
	ctx := context.Background()

	// 1. Handshake error paths: bad URL, unsupported scheme, non-101 status, bad Sec-WebSocket-Accept
	if _, err := dialWebSocket(ctx, "://bad-url", nil); err == nil {
		t.Fatal("expected invalid url error")
	}
	if _, err := dialWebSocket(ctx, "ftp://127.0.0.1:1234/ws", nil); err == nil {
		t.Fatal("expected unsupported scheme error")
	}

	httpRejectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer httpRejectSrv.Close()
	wsRejectURL := "ws" + strings.TrimPrefix(httpRejectSrv.URL, "http")
	if _, err := dialWebSocket(ctx, wsRejectURL, nil); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("expected HTTP 403 handshake error, got %v", err)
	}

	// Server returning 101 with wrong Sec-WebSocket-Accept
	badAcceptLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = badAcceptLn.Close() }()
	go func() {
		c, err := badAcceptLn.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		br := bufio.NewReader(c)
		_, _ = http.ReadRequest(br)
		_, _ = fmt.Fprint(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: wrong-accept\r\n\r\n")
	}()
	if _, err := dialWebSocket(ctx, "ws://"+badAcceptLn.Addr().String(), nil); err == nil || !strings.Contains(err.Error(), "accept mismatch") {
		t.Fatalf("expected accept mismatch error, got %v", err)
	}

	// 2. Full frame matrix: custom headers, WriteBinary, WritePing, 16-bit & 64-bit extended writes,
	//    fragmented message reassembly, masked server frames, Pong skip, 16-bit & 64-bit reads, Close frame, Close idempotency.
	gotCustomHdr := make(chan string, 1)
	receivedFromClient := make(chan []byte, 4)

	wsURL, closeWS := startMockWSServer(t, func(conn net.Conn, br *bufio.Reader, req *http.Request) {
		gotCustomHdr <- req.Header.Get("X-Custom-Token")

		// Expect 3 client frames: WriteBinary (small), WriteText (300B -> 16-bit), WriteBinary (70000B -> 64-bit), WritePing
		for range 4 {
			op, data, err := readClientWSFrame(br)
			if err != nil {
				return
			}
			receivedFromClient <- append([]byte{op}, data...)
		}

		// Send Pong (ignored by ReadMessage), then fragmented 3-part masked/unmasked message
		_ = writeServerWSFrame(conn, true, wsOpPong, false, []byte("ignore-pong"))
		_ = writeServerWSFrame(conn, false, wsOpText, true, []byte("part1-"))
		_ = writeServerWSFrame(conn, false, wsOpContinuation, false, []byte("part2-"))
		_ = writeServerWSFrame(conn, true, wsOpContinuation, true, []byte("part3"))

		// Send 16-bit extended payload (300 bytes)
		_ = writeServerWSFrame(conn, true, wsOpBinary, false, bytes.Repeat([]byte("B"), 300))

		// Send 64-bit extended payload (70000 bytes)
		_ = writeServerWSFrame(conn, true, wsOpBinary, false, bytes.Repeat([]byte("L"), 70000))

		// Send Close frame
		_ = writeServerWSFrame(conn, true, wsOpClose, false, []byte{0x03, 0xE8})
	})
	defer closeWS()

	hdr := http.Header{"X-Custom-Token": []string{"secret-ws-hdr"}}
	ws, err := dialWebSocket(ctx, wsURL, hdr)
	if err != nil {
		t.Fatalf("dialWebSocket failed: %v", err)
	}

	if h := <-gotCustomHdr; h != "secret-ws-hdr" {
		t.Fatalf("expected custom header secret-ws-hdr, got %q", h)
	}

	// Client writes: small binary, 16-bit text, 64-bit binary, ping
	if err := ws.WriteBinary([]byte{0x01, 0x02, 0x03}); err != nil {
		t.Fatalf("WriteBinary small: %v", err)
	}
	medText := bytes.Repeat([]byte("M"), 300)
	if err := ws.WriteText(medText); err != nil {
		t.Fatalf("WriteText 300B: %v", err)
	}
	bigBin := bytes.Repeat([]byte("X"), 70000)
	if err := ws.WriteBinary(bigBin); err != nil {
		t.Fatalf("WriteBinary 70000B: %v", err)
	}
	if err := ws.WritePing([]byte("keepalive")); err != nil {
		t.Fatalf("WritePing: %v", err)
	}

	// Verify server received all 4 frames intact
	f1 := <-receivedFromClient
	if f1[0] != wsOpBinary || !bytes.Equal(f1[1:], []byte{0x01, 0x02, 0x03}) {
		t.Fatalf("small binary mismatch: op=%d len=%d", f1[0], len(f1)-1)
	}
	f2 := <-receivedFromClient
	if f2[0] != wsOpText || !bytes.Equal(f2[1:], medText) {
		t.Fatalf("300B text mismatch: op=%d len=%d", f2[0], len(f2)-1)
	}
	f3 := <-receivedFromClient
	if f3[0] != wsOpBinary || !bytes.Equal(f3[1:], bigBin) {
		t.Fatalf("70000B binary mismatch: op=%d len=%d", f3[0], len(f3)-1)
	}
	f4 := <-receivedFromClient
	if f4[0] != wsOpPing || string(f4[1:]) != "keepalive" {
		t.Fatalf("ping mismatch: op=%d data=%q", f4[0], string(f4[1:]))
	}

	// Read fragmented message
	op, data, err := ws.ReadMessage(ctx)
	if err != nil || op != wsOpText || string(data) != "part1-part2-part3" {
		t.Fatalf("fragmented read = (op=%d, data=%q, err=%v)", op, string(data), err)
	}

	// Read 16-bit binary
	op, data, err = ws.ReadMessage(ctx)
	if err != nil || op != wsOpBinary || len(data) != 300 {
		t.Fatalf("300B read = (op=%d, len=%d, err=%v)", op, len(data), err)
	}

	// Read 64-bit binary
	op, data, err = ws.ReadMessage(ctx)
	if err != nil || op != wsOpBinary || len(data) != 70000 {
		t.Fatalf("70000B read = (op=%d, len=%d, err=%v)", op, len(data), err)
	}

	// Read Close frame returns wsOpClose + io.EOF
	op, _, err = ws.ReadMessage(ctx)
	if op != wsOpClose || err != io.EOF {
		t.Fatalf("close frame read = (op=%d, err=%v), want (wsOpClose, io.EOF)", op, err)
	}

	// Close idempotency + Write after Close fails
	if err := ws.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := ws.Close(); err != nil {
		t.Fatalf("second Close should be no-op: %v", err)
	}
	if err := ws.WriteText([]byte("after-close")); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("expected websocket closed error, got %v", err)
	}

	// 3. Oversized frame rejection & context cancellation on ReadMessage
	oversizeURL, closeOver := startMockWSServer(t, func(conn net.Conn, br *bufio.Reader, _ *http.Request) {
		var hdr [10]byte
		hdr[0] = 0x82
		hdr[1] = 127
		binary.BigEndian.PutUint64(hdr[2:10], wsMaxFrameBytes+100)
		_, _ = conn.Write(hdr[:])
		_, _ = io.Copy(io.Discard, br)
	})
	defer closeOver()
	wsOver, err := dialWebSocket(ctx, oversizeURL, nil)
	if err != nil {
		t.Fatalf("dial oversize: %v", err)
	}
	defer func() { _ = wsOver.Close() }()
	if _, _, err := wsOver.ReadMessage(ctx); err == nil || !strings.Contains(err.Error(), "exceeds limit") {
		t.Fatalf("expected frame exceeds limit error, got %v", err)
	}

	// Context cancel unblocks ReadMessage
	idleURL, closeIdle := startMockWSServer(t, func(conn net.Conn, br *bufio.Reader, _ *http.Request) {
		_, _ = io.Copy(io.Discard, br)
	})
	defer closeIdle()
	wsIdle, err := dialWebSocket(ctx, idleURL, nil)
	if err != nil {
		t.Fatalf("dial idle: %v", err)
	}
	defer func() { _ = wsIdle.Close() }()
	cCtx, cCancel := context.WithCancel(ctx)
	cCancel()
	if _, _, err := wsIdle.ReadMessage(cCtx); err != context.Canceled {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

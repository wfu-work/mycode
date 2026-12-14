package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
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

// startMockWSServer starts a deterministic local RFC 6455 WebSocket server on 127.0.0.1:0.
// Each accepted connection completes the HTTP 101 handshake and invokes handler.
func startMockWSServer(t *testing.T, handler func(conn net.Conn, br *bufio.Reader, req *http.Request)) (wsURL string, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock ws: %v", err)
	}
	var (
		wg      sync.WaitGroup
		connsMu sync.Mutex
		conns   = make(map[net.Conn]struct{})
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			connsMu.Lock()
			conns[conn] = struct{}{}
			connsMu.Unlock()
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer func() {
					connsMu.Lock()
					delete(conns, c)
					connsMu.Unlock()
					_ = c.Close()
				}()
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				accept := computeWSAccept(req.Header.Get("Sec-WebSocket-Key"))
				_, _ = fmt.Fprintf(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept)
				handler(c, br, req)
			}(conn)
		}
	}()
	return "ws://" + ln.Addr().String() + "/ws", func() {
		_ = ln.Close()
		connsMu.Lock()
		for c := range conns {
			_ = c.Close()
		}
		connsMu.Unlock()
		wg.Wait()
	}
}

func writeServerWSFrame(w io.Writer, fin bool, op byte, masked bool, payload []byte) error {
	var hdr [14]byte
	if fin {
		hdr[0] = 0x80 | (op & 0x0F)
	} else {
		hdr[0] = op & 0x0F
	}
	maskBit := byte(0)
	if masked {
		maskBit = 0x80
	}
	n := len(payload)
	idx := 2
	switch {
	case n <= 125:
		hdr[1] = maskBit | byte(n)
	case n <= 65535:
		hdr[1] = maskBit | 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		idx = 4
	default:
		hdr[1] = maskBit | 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		idx = 10
	}
	var mask [4]byte
	if masked {
		mask = [4]byte{0x12, 0x34, 0x56, 0x78}
		copy(hdr[idx:idx+4], mask[:])
		idx += 4
	}
	if _, err := w.Write(hdr[:idx]); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	if masked {
		out := make([]byte, n)
		for i := range payload {
			out[i] = payload[i] ^ mask[i%4]
		}
		_, err := w.Write(out)
		return err
	}
	_, err := w.Write(payload)
	return err
}

func readClientWSFrame(br *bufio.Reader) (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return 0, nil, err
	}
	op := hdr[0] & 0x0F
	masked := (hdr[1] & 0x80) != 0
	length := uint64(hdr[1] & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(br, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	data := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(br, data); err != nil {
			return 0, nil, err
		}
	}
	if masked {
		for i := range data {
			data[i] ^= mask[i%4]
		}
	}
	return op, data, nil
}

type fakeTimeoutNetErr struct{ timeout bool }

func (e fakeTimeoutNetErr) Error() string   { return "net err" }
func (e fakeTimeoutNetErr) Timeout() bool   { return e.timeout }
func (e fakeTimeoutNetErr) Temporary() bool { return e.timeout }

func TestWeChatILinkHelpersAndDedup(t *testing.T) {
	// isWeChatILinkEndpoint
	if !isWeChatILinkEndpoint("https://ilinkai.weixin.qq.com", nil) {
		t.Fatal("expected ilinkai URL to be detected as iLink")
	}
	if !isWeChatILinkEndpoint("http://127.0.0.1:9999", &BotConfig{Transport: "iLink 长轮询"}) {
		t.Fatal("expected iLink transport to be detected as iLink")
	}
	if !isWeChatILinkEndpoint("http://127.0.0.1:9999", &BotConfig{BotUserID: "foo@im.bot"}) {
		t.Fatal("expected @im.bot user id to be detected as iLink")
	}
	if isWeChatILinkEndpoint("http://127.0.0.1:9999", &BotConfig{Transport: "SSE 桥接"}) {
		t.Fatal("custom SSE bridge should not be detected as iLink")
	}

	// checkWeChatILinkRejection
	for _, okRaw := range []string{"", "  ", "not-json", `{"ret":0,"errcode":0}`, `{"ret":null}`} {
		if err := checkWeChatILinkRejection([]byte(okRaw)); err != nil {
			t.Errorf("checkWeChatILinkRejection(%q) unexpected err: %v", okRaw, err)
		}
	}
	if err := checkWeChatILinkRejection([]byte(`{"errcode":-14}`)); err == nil || !strings.Contains(err.Error(), "-14") {
		t.Fatalf("expected -14 stale token error, got %v", err)
	}
	if err := checkWeChatILinkRejection([]byte(`{"errcode":40001,"errmsg":"invalid token"}`)); err == nil || !strings.Contains(err.Error(), "invalid token") {
		t.Fatalf("expected errmsg included, got %v", err)
	}
	if err := checkWeChatILinkRejection([]byte(`{"ret":5001}`)); err == nil || !strings.Contains(err.Error(), "ret=5001") {
		t.Fatalf("expected ret=5001 error, got %v", err)
	}

	// isTimeoutErr
	if isTimeoutErr(nil) {
		t.Fatal("nil error should not be timeout")
	}
	if !isTimeoutErr(context.DeadlineExceeded) {
		t.Fatal("DeadlineExceeded should be timeout")
	}
	if !isTimeoutErr(fakeTimeoutNetErr{timeout: true}) {
		t.Fatal("net.Error Timeout()=true should be timeout")
	}
	if !isTimeoutErr(errors.New("Client.Timeout exceeded")) {
		t.Fatal("string containing timeout should be timeout")
	}
	if isTimeoutErr(errors.New("connection refused")) {
		t.Fatal("connection refused should not be timeout")
	}

	// Context tokens & dedup cap eviction
	br := newIMBridge()
	br.kv = newMemKV()
	br.setWeChatContextToken(context.Background(), "b1", "", "tok") // ignored
	br.setWeChatContextToken(context.Background(), "b1", "u1", "")  // ignored
	br.setWeChatContextToken(context.Background(), "b1", "u1", "ctx-1")
	if got := br.getWeChatContextToken("b1", "u1"); got != "ctx-1" {
		t.Fatalf("expected ctx-1, got %q", got)
	}
	if got := br.getWeChatContextToken("other-bot", "u1"); got != "ctx-1" {
		t.Fatalf("expected empty-bot fallback ctx-1, got %q", got)
	}

	if br.markWeChatMsgSeen("   ") {
		t.Fatal("blank msgID should return false")
	}
	if br.markWeChatMsgSeen("m-1") {
		t.Fatal("first sight of m-1 should return false")
	}
	if !br.markWeChatMsgSeen("m-1") {
		t.Fatal("second sight of m-1 should return true")
	}

	// Fill > 1000 stale entries (>15m old) and trigger eviction on next insert
	staleTs := time.Now().UTC().Add(-20 * time.Minute)
	br.mu.Lock()
	for i := range 1005 {
		br.wxSeenMsgIDs[fmt.Sprintf("stale-%d", i)] = staleTs
	}
	br.mu.Unlock()
	if br.markWeChatMsgSeen("fresh-after-cap") {
		t.Fatal("fresh-after-cap should not be seen yet")
	}
	br.mu.RLock()
	remaining := len(br.wxSeenMsgIDs)
	br.mu.RUnlock()
	if remaining > 10 {
		t.Fatalf("expected stale seen IDs pruned, remaining=%d", remaining)
	}

	// doJSONWithClient edge cases (blocked host, nil client, marshal error, HTTP 500)
	if _, err := br.doJSONWithClient(context.Background(), nil, http.MethodGet, "https://evil.example.com/x", nil, nil); err == nil {
		t.Fatal("expected blocked host error")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("server err"))
	}))
	defer srv.Close()
	br.allowCustomHosts = true
	br.client = srv.Client()
	if _, err := br.doJSONWithClient(context.Background(), nil, http.MethodPost, srv.URL, nil, make(chan int)); err == nil {
		t.Fatal("expected marshal error")
	}
	if _, err := br.doJSONWithClient(context.Background(), nil, http.MethodGet, srv.URL, nil, nil); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected HTTP 500 error, got %v", err)
	}
}

func TestWeChatQRConnectionTypingSendAndLoops(t *testing.T) {
	ctx := context.Background()
	var (
		mu         sync.Mutex
		qrMode     string
		pollMode   string
		notifyMode string
		cfgMode    string
		getCfgHits int
		sendType   int
		sseSent    = make(chan string, 4)
		ilinkDone  = make(chan struct{}, 2)
		sseStop    = make(chan struct{})
		ilinkStop  = make(chan struct{})
		pollRound  int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		qm, pm, nm, cm := qrMode, pollMode, notifyMode, cfgMode
		mu.Unlock()

		switch r.URL.Path {
		case "/ilink/bot/get_bot_qrcode":
			switch qm {
			case "http_err":
				w.WriteHeader(http.StatusBadGateway)
			case "reject":
				_ = json.NewEncoder(w).Encode(map[string]any{"ret": -14})
			case "bad_json":
				_, _ = w.Write([]byte("not-json"))
			case "empty_errmsg":
				_ = json.NewEncoder(w).Encode(map[string]any{"errmsg": "rate limited"})
			case "empty_noerr":
				_ = json.NewEncoder(w).Encode(map[string]any{})
			case "fallback_code":
				_ = json.NewEncoder(w).Encode(map[string]any{"qrcode": "raw-code-content"})
			}
		case "/ilink/bot/get_qrcode_status":
			switch pm {
			case "http_err":
				w.WriteHeader(http.StatusInternalServerError)
			case "bad_json":
				_, _ = w.Write([]byte("{"))
			case "scanned":
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "scaned"})
			case "confirmed_defaults":
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "confirmed", "bot_token": "tok-1"})
			case "expired":
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "expired"})
			case "wait":
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "wait"})
			}
		case "/ilink/bot/msg/notifystart":
			switch nm {
			case "http_err":
				w.WriteHeader(http.StatusServiceUnavailable)
			case "reject":
				_ = json.NewEncoder(w).Encode(map[string]any{"ret": -14})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"ret": 0})
			}
		case "/ilink/bot/msg/notifystop":
			_ = json.NewEncoder(w).Encode(map[string]any{"ret": 0})
		case "/ilink/bot/getconfig":
			mu.Lock()
			getCfgHits++
			mu.Unlock()
			switch cm {
			case "http_err":
				w.WriteHeader(http.StatusInternalServerError)
			case "empty_ticket":
				_ = json.NewEncoder(w).Encode(map[string]any{})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"typing_ticket": "tk-wx-9"})
			}
		case "/ilink/bot/sendtyping":
			mu.Lock()
			sendType++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ret": 0})
		case "/ilink/bot/getupdates":
			mu.Lock()
			pollRound++
			round := pollRound
			mu.Unlock()
			if round == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ret":             0,
					"get_updates_buf": "cur-1",
					"msgs": []map[string]any{
						{"message_id": "echo", "from_user_id": "u1", "message_type": 2, "item_list": []map[string]any{{"text_item": map[string]any{"text": "skip"}}}},
						{"message_id": "nofrom", "from_user_id": "", "message_type": 1},
						{"message_id": "emptyitems", "from_user_id": "u1", "message_type": 1},
						{
							"client_id":     "cid-voice-1",
							"from_user_id":  "u-voice@im.wechat",
							"message_type":  1,
							"context_token": "ctx-v1",
							"item_list": []map[string]any{
								{"type": 3, "voice_item": map[string]any{"text": "/version"}},
							},
						},
						// Duplicate client_id must be skipped
						{
							"client_id":    "cid-voice-1",
							"from_user_id": "u-voice@im.wechat",
							"message_type": 1,
							"item_list": []map[string]any{
								{"type": 3, "voice_item": map[string]any{"text": "/version"}},
							},
						},
					},
				})
				return
			}
			// Block until request context canceled or test stops loop
			select {
			case <-r.Context().Done():
			case <-ilinkStop:
			}
		case "/ilink/bot/sendmessage":
			_ = json.NewEncoder(w).Encode(map[string]any{"ret": 0})
			select {
			case ilinkDone <- struct{}{}:
			default:
			}
		case "/health":
			if r.Header.Get("Authorization") != "Bearer sse-sec" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "/events":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: message\ndata: {\"channel\":\"wechat\",\"chat_id\":\"u-sse\",\"text\":\"/version\"}\n\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-sseStop:
			}
		case "/send":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			txt, _ := body["text"].(string)
			sseSent <- txt
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	br := newIMBridge()
	br.kv = newMemKV()
	br.client = srv.Client()
	br.longPollClient = srv.Client()
	br.allowCustomHosts = true
	br.baseURLs[platformWeChat] = srv.URL

	// startWeChatQR error branches + fallback_code
	for _, mode := range []string{"http_err", "reject", "bad_json", "empty_errmsg", "empty_noerr"} {
		mu.Lock()
		qrMode = mode
		mu.Unlock()
		if err := br.startWeChatQR(ctx, &QRSession{Platform: platformWeChat}); err == nil {
			t.Fatalf("startWeChatQR mode=%s expected error", mode)
		}
	}
	mu.Lock()
	qrMode = "fallback_code"
	mu.Unlock()
	sess := &QRSession{Platform: platformWeChat}
	if err := br.startWeChatQR(ctx, sess); err != nil || sess.QRURL != "raw-code-content" {
		t.Fatalf("startWeChatQR fallback_code failed: %v url=%q", err, sess.QRURL)
	}

	// pollWeChatQRStep branches
	for _, mode := range []string{"http_err", "bad_json"} {
		mu.Lock()
		pollMode = mode
		mu.Unlock()
		if _, _, err := br.pollWeChatQRStep(ctx, sess); err == nil {
			t.Fatalf("pollWeChatQRStep mode=%s expected error", mode)
		}
	}
	mu.Lock()
	pollMode = "scanned"
	mu.Unlock()
	if done, bot, err := br.pollWeChatQRStep(ctx, sess); err != nil || done || bot != nil || sess.State != "scanned" {
		t.Fatalf("scanned branch failed: done=%v bot=%v err=%v state=%q", done, bot, err, sess.State)
	}
	mu.Lock()
	pollMode = "wait"
	mu.Unlock()
	if done, bot, err := br.pollWeChatQRStep(ctx, sess); err != nil || done || bot != nil {
		t.Fatalf("wait branch failed: %v %v %v", done, bot, err)
	}
	mu.Lock()
	pollMode = "expired"
	mu.Unlock()
	if done, _, err := br.pollWeChatQRStep(ctx, sess); !done || err == nil || sess.State != "expired" {
		t.Fatalf("expired branch failed: done=%v err=%v state=%q", done, err, sess.State)
	}
	mu.Lock()
	pollMode = "confirmed_defaults"
	mu.Unlock()
	if done, bot, err := br.pollWeChatQRStep(ctx, sess); err != nil || !done || bot == nil || bot.Name != "微信机器人" || bot.AppID != defaultWeChatILinkBase {
		t.Fatalf("confirmed defaults branch failed: done=%v bot=%+v err=%v", done, bot, err)
	}

	// checkWeChatConnection branches
	if _, err := br.checkWeChatConnection(ctx, BotConfig{Platform: platformWeChat, Transport: "iLink 长轮询"}); err == nil {
		t.Fatal("expected error for missing iLink secret")
	}
	mu.Lock()
	notifyMode = "http_err"
	mu.Unlock()
	if _, err := br.checkWeChatConnection(ctx, BotConfig{Platform: platformWeChat, AppID: srv.URL, Secret: "s", Transport: "iLink 长轮询"}); err == nil {
		t.Fatal("expected notifystart http error")
	}
	mu.Lock()
	notifyMode = "reject"
	mu.Unlock()
	if _, err := br.checkWeChatConnection(ctx, BotConfig{Platform: platformWeChat, AppID: srv.URL, Secret: "s", Transport: "iLink 长轮询"}); err == nil {
		t.Fatal("expected notifystart rejection error")
	}
	mu.Lock()
	notifyMode = "ok"
	mu.Unlock()
	if res, err := br.checkWeChatConnection(ctx, BotConfig{Platform: platformWeChat, AppID: srv.URL, Secret: "s", Transport: "iLink 长轮询", BotUserID: "wx@im.bot"}); err != nil || !strings.Contains(res, "wx@im.bot") {
		t.Fatalf("iLink check with BotUserID failed: res=%q err=%v", res, err)
	}
	if res, err := br.checkWeChatConnection(ctx, BotConfig{Platform: platformWeChat, AppID: srv.URL, Secret: "s", Transport: "iLink 长轮询"}); err != nil || res != "微信 iLink 长轮询正常" {
		t.Fatalf("iLink check without BotUserID failed: res=%q err=%v", res, err)
	}
	if _, err := br.checkWeChatConnection(ctx, BotConfig{Platform: platformWeChat, AppID: srv.URL, Secret: "wrong", Transport: "SSE 桥接"}); err == nil {
		t.Fatal("expected 401 on SSE bridge health")
	}
	if res, err := br.checkWeChatConnection(ctx, BotConfig{Platform: platformWeChat, AppID: srv.URL, Secret: "sse-sec", Transport: "SSE 桥接"}); err != nil || !strings.Contains(res, "桥接") {
		t.Fatalf("SSE bridge health failed: res=%q err=%v", res, err)
	}

	// sendWeChatTyping branches
	if err := br.sendWeChatTyping(ctx, nil, "u1", 1); err != nil {
		t.Fatalf("nil bot typing should be nil: %v", err)
	}
	if err := br.sendWeChatTyping(ctx, &BotConfig{AppID: srv.URL, Transport: "SSE 桥接"}, "u1", 1); err != nil {
		t.Fatalf("non-iLink typing should be nil: %v", err)
	}
	wxBot := &BotConfig{ID: "wx-t", Platform: platformWeChat, AppID: srv.URL, Secret: "s", Transport: "iLink 长轮询"}
	br.setWeChatContextToken(ctx, wxBot.ID, "u1", "ct-99")
	mu.Lock()
	cfgMode = "http_err"
	mu.Unlock()
	if err := br.sendWeChatTyping(ctx, wxBot, "u1", 1); err == nil {
		t.Fatal("expected getconfig error")
	}
	mu.Lock()
	cfgMode = "empty_ticket"
	mu.Unlock()
	if err := br.sendWeChatTyping(ctx, wxBot, "u1", 1); err != nil {
		t.Fatalf("empty ticket should return nil: %v", err)
	}
	mu.Lock()
	cfgMode = "ok"
	getCfgHits = 0
	sendType = 0
	mu.Unlock()
	if err := br.sendWeChatTyping(ctx, wxBot, "u1", 1); err != nil {
		t.Fatalf("first sendWeChatTyping failed: %v", err)
	}
	if err := br.sendWeChatTyping(ctx, wxBot, "u1", 2); err != nil {
		t.Fatalf("cached sendWeChatTyping failed: %v", err)
	}
	mu.Lock()
	if getCfgHits != 1 || sendType != 2 {
		t.Fatalf("expected ticket cached (getCfg=1, sendType=2), got %d / %d", getCfgHits, sendType)
	}
	mu.Unlock()

	// sendWeChatText unconfigured error & legacy config fallback
	emptyBr := newIMBridge()
	if err := emptyBr.sendWeChatText(ctx, nil, "u1", "hi"); err == nil {
		t.Fatal("expected unconfigured wechat error")
	}
	br.mu.Lock()
	br.cfg.WeChatBridgeURL = srv.URL
	br.cfg.WeChatToken = "legacy-tok"
	br.mu.Unlock()
	if err := br.sendWeChatText(ctx, nil, "u-leg", "legacy hello"); err != nil {
		t.Fatalf("legacy sendWeChatText failed: %v", err)
	}
	select {
	case got := <-sseSent:
		if got != "legacy hello" {
			t.Fatalf("unexpected legacy send text: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for legacy send")
	}

	// runWeChatLoop custom SSE bridge mode (event-driven sync, no sleep)
	sseBot := br.upsertBot(ctx, BotConfig{
		Platform:  platformWeChat,
		Name:      "SSEBridge",
		Enabled:   true,
		AppID:     srv.URL,
		Secret:    "sse-sec",
		Transport: "SSE 桥接",
		Access:    BotAccessPolicy{DMMode: "open"},
	})
	sseCtx, sseCancel := context.WithCancel(ctx)
	sseDone := make(chan struct{})
	go func() {
		defer close(sseDone)
		br.runWeChatLoop(sseCtx, sseBot)
	}()
	select {
	case reply := <-sseSent:
		if !strings.Contains(reply, "MyCode IM") {
			t.Fatalf("unexpected SSE /version reply: %q", reply)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SSE bridge reply")
	}
	sseCancel()
	close(sseStop)
	<-sseDone

	// runWeChatILinkLoop with voice_item, echo skip, dedup skip, and clean notifystop
	ilinkBot := br.upsertBot(ctx, BotConfig{
		Platform:  platformWeChat,
		Name:      "iLinkVoice",
		Enabled:   true,
		AppID:     srv.URL,
		Secret:    "ilink-sec",
		BotUserID: "bot@im.bot",
		Transport: "iLink 长轮询",
		Access:    BotAccessPolicy{DMMode: "open"},
	})
	ilCtx, ilCancel := context.WithCancel(ctx)
	ilLoopDone := make(chan struct{})
	go func() {
		defer close(ilLoopDone)
		br.runWeChatLoop(ilCtx, ilinkBot)
	}()
	select {
	case <-ilinkDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for iLink voice reply")
	}
	ilCancel()
	close(ilinkStop)
	<-ilLoopDone
}

func TestFeishuDomesticFlowsAndWSLoop(t *testing.T) {
	ctx := context.Background()

	// Domain helpers
	brDom := newIMBridge()
	if got := brDom.feishuDomain(&BotConfig{Extra: "https://open.larksuite.com/"}); got != "https://open.larksuite.com" {
		t.Fatalf("feishuDomain = %q", got)
	}
	if got := brDom.feishuAccountsDomain(&BotConfig{Extra: "https://open.larksuite.com"}); got != "https://accounts.larksuite.com" {
		t.Fatalf("feishuAccountsDomain lark = %q", got)
	}
	if got := brDom.feishuAccountsDomain(nil); got != "https://accounts.feishu.cn" {
		t.Fatalf("feishuAccountsDomain default = %q", got)
	}

	// extractJSONFromProtobufFrame
	pbFrame := append([]byte{0x08, 0x01, 0x12, 0x20}, []byte(`{"header":{"event_type":"im.message.receive_v1"}}`)...)
	pbFrame = append(pbFrame, 0x18, 0x00)
	if got := extractJSONFromProtobufFrame(pbFrame); string(got) != `{"header":{"event_type":"im.message.receive_v1"}}` {
		t.Fatalf("extractJSONFromProtobufFrame = %q", string(got))
	}
	if got := extractJSONFromProtobufFrame([]byte("no braces here")); got != nil {
		t.Fatalf("expected nil when no braces, got %q", string(got))
	}
	if got := extractJSONFromProtobufFrame([]byte("prefix {bad json} suffix")); got != nil {
		t.Fatalf("expected nil for invalid json, got %q", string(got))
	}

	// Local WS server for runFeishuLoop binary protobuf event
	wsURL, closeWS := startMockWSServer(t, func(conn net.Conn, br *bufio.Reader, _ *http.Request) {
		ev := `{"header":{"event_type":"im.message.receive_v1"},"event":{"sender":{"sender_id":{"open_id":"ou_1"},"sender_type":"user"},"message":{"chat_id":"oc_ws_1","chat_type":"group","message_type":"text","content":"{\"text\":\"@_user_1 /version\"}","mentions":[{"key":"@_user_1"}]}}}`
		pb := append([]byte{0x08, 0x02}, []byte(ev)...)
		_ = writeServerWSFrame(conn, true, wsOpBinary, false, pb)
		// Wait until client closes
		_, _ = io.Copy(io.Discard, br)
	})
	defer closeWS()

	var (
		mu          sync.Mutex
		regMode     string
		tokMode     string
		infoFails   bool
		uploadedTo  []string
		wsReplySent = make(chan string, 2)
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		rm, tm, infFail := regMode, tokMode, infoFails
		mu.Unlock()

		switch r.URL.Path {
		case "/oauth/v1/app/registration":
			_ = r.ParseForm()
			if r.FormValue("action") == "init" {
				switch rm {
				case "http_err":
					w.WriteHeader(http.StatusInternalServerError)
				case "bad_json":
					_, _ = w.Write([]byte("{"))
				case "missing_fields":
					_ = json.NewEncoder(w).Encode(map[string]any{"device_code": ""})
				case "fallback_uri":
					_ = json.NewEncoder(w).Encode(map[string]any{"device_code": "d2", "verification_uri": "https://accounts.feishu.cn/v"})
				}
				return
			}
			// action == poll
			switch rm {
			case "bad_json":
				_, _ = w.Write([]byte("{"))
			case "pending":
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "authorization_pending"})
			case "expired":
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "expired_token"})
			case "denied":
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "access_denied"})
			case "other_err":
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "server_busy"})
			case "confirmed_default":
				_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "cli_1", "client_secret": "sec_1"})
			}
		case "/open-apis/auth/v3/tenant_access_token/internal":
			switch tm {
			case "http_err":
				w.WriteHeader(http.StatusBadGateway)
			case "bad_code":
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 10003, "msg": "invalid secret"})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "t-ok"})
			}
		case "/open-apis/bot/v3/info/":
			if infFail {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"bot": map[string]any{"app_name": "FeishuBot"}})
		case "/open-apis/im/v1/images", "/open-apis/im/v1/files":
			mu.Lock()
			uploadedTo = append(uploadedTo, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case "/open-apis/im/v1/messages":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			c, _ := body["content"].(string)
			wsReplySent <- c
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0})
		case "/callback/ws/endpoint":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"URL": wsURL}})
		case "/webhook":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	br := newIMBridge()
	br.client = srv.Client()
	br.allowCustomHosts = true
	br.baseURLs[platformFeishu] = srv.URL

	// startFeishuQR branches
	for _, mode := range []string{"http_err", "bad_json", "missing_fields"} {
		mu.Lock()
		regMode = mode
		mu.Unlock()
		if err := br.startFeishuQR(ctx, &QRSession{Platform: platformFeishu}); err == nil {
			t.Fatalf("startFeishuQR mode=%s expected error", mode)
		}
	}
	mu.Lock()
	regMode = "fallback_uri"
	mu.Unlock()
	fsSess := &QRSession{Platform: platformFeishu}
	if err := br.startFeishuQR(ctx, fsSess); err != nil || fsSess.QRURL != "https://accounts.feishu.cn/v" {
		t.Fatalf("startFeishuQR fallback_uri failed: %v url=%q", err, fsSess.QRURL)
	}

	// pollFeishuQRStep branches
	mu.Lock()
	regMode = "bad_json"
	mu.Unlock()
	if _, _, err := br.pollFeishuQRStep(ctx, fsSess); err == nil {
		t.Fatal("expected bad_json error")
	}
	mu.Lock()
	regMode = "pending"
	mu.Unlock()
	if done, bot, err := br.pollFeishuQRStep(ctx, fsSess); done || bot != nil || err != nil {
		t.Fatalf("pending failed: %v %v %v", done, bot, err)
	}
	mu.Lock()
	regMode = "expired"
	mu.Unlock()
	if done, _, err := br.pollFeishuQRStep(ctx, fsSess); !done || err == nil || fsSess.State != "expired" {
		t.Fatalf("expired failed: %v %v %q", done, err, fsSess.State)
	}
	mu.Lock()
	regMode = "denied"
	mu.Unlock()
	if done, _, err := br.pollFeishuQRStep(ctx, fsSess); !done || err == nil || fsSess.State != "error" {
		t.Fatalf("denied failed: %v %v %q", done, err, fsSess.State)
	}
	mu.Lock()
	regMode = "other_err"
	mu.Unlock()
	if done, _, err := br.pollFeishuQRStep(ctx, fsSess); done || err == nil {
		t.Fatalf("other_err failed: done=%v err=%v", done, err)
	}
	mu.Lock()
	regMode = "confirmed_default"
	mu.Unlock()
	if done, bot, err := br.pollFeishuQRStep(ctx, fsSess); !done || err != nil || bot == nil || bot.Name != "飞书机器人" {
		t.Fatalf("confirmed_default failed: %v %+v %v", done, bot, err)
	}

	// feishuTenantToken & checkFeishuConnection branches
	if _, err := br.feishuTenantToken(ctx, nil); err == nil {
		t.Fatal("expected error for nil feishu bot")
	}
	mu.Lock()
	tokMode = "http_err"
	mu.Unlock()
	if _, err := br.checkFeishuConnection(ctx, BotConfig{AppID: "cli_a", Secret: "sec"}); err == nil {
		t.Fatal("expected tenant token http error")
	}
	mu.Lock()
	tokMode = "bad_code"
	mu.Unlock()
	if _, err := br.feishuTenantToken(ctx, &BotConfig{AppID: "cli_a", Secret: "sec"}); err == nil || !strings.Contains(err.Error(), "invalid secret") {
		t.Fatalf("expected bad_code error, got %v", err)
	}
	mu.Lock()
	tokMode = "ok"
	infoFails = true
	mu.Unlock()
	if res, err := br.checkFeishuConnection(ctx, BotConfig{AppID: "cli_a", Secret: "sec"}); err != nil || res != "飞书应用凭据校验通过" {
		t.Fatalf("expected fallback check pass when bot/v3/info fails: res=%q err=%v", res, err)
	}
	if res, err := br.checkFeishuConnection(ctx, BotConfig{AppID: srv.URL + "/webhook"}); err != nil || !strings.Contains(res, "Webhook") {
		t.Fatalf("webhook check failed: res=%q err=%v", res, err)
	}
	br.allowCustomHosts = false
	if _, err := br.checkFeishuConnection(ctx, BotConfig{AppID: "https://evil.example.com/hook"}); err == nil {
		t.Fatal("expected SSRF error for blocked feishu webhook")
	}
	br.allowCustomHosts = true

	// sendFeishuText & sendFeishuAttachment
	emptyBr := newIMBridge()
	if err := emptyBr.sendFeishuText(ctx, nil, "c1", "hi"); err == nil {
		t.Fatal("expected unconfigured feishu error")
	}
	if err := br.sendFeishuAttachment(ctx, nil, "c1", "a.png"); err == nil {
		t.Fatal("expected nil bot attachment error")
	}
	if err := br.sendFeishuAttachment(ctx, &BotConfig{AppID: "https://hook"}, "c1", "a.png"); err == nil {
		t.Fatal("expected webhook attachment error")
	}
	tmpDir := t.TempDir()
	imgPath := filepath.Join(tmpDir, "pic.png")
	docPath := filepath.Join(tmpDir, "doc.txt")
	_ = os.WriteFile(imgPath, []byte("PNG"), 0o644)
	_ = os.WriteFile(docPath, []byte("TXT"), 0o644)
	fsBot := &BotConfig{ID: "fs-1", Platform: platformFeishu, AppID: "cli_a", Secret: "sec"}
	if err := br.sendFeishuAttachment(ctx, fsBot, "oc_1", imgPath); err != nil {
		t.Fatalf("feishu image upload failed: %v", err)
	}
	if err := br.sendFeishuAttachment(ctx, fsBot, "oc_1", docPath); err != nil {
		t.Fatalf("feishu file upload failed: %v", err)
	}
	mu.Lock()
	if len(uploadedTo) != 2 || uploadedTo[0] != "/open-apis/im/v1/images" || uploadedTo[1] != "/open-apis/im/v1/files" {
		t.Fatalf("unexpected feishu upload paths: %v", uploadedTo)
	}
	mu.Unlock()

	// handleFeishuEventPayload edge cases: invalid JSON, empty text, plain content
	br.handleFeishuEventPayload(ctx, *fsBot, []byte("not-json"))
	br.handleFeishuEventPayload(ctx, *fsBot, []byte(`{"event":{"message":{"chat_id":"oc_x","content":"{\"text\":\"  \"}"}}}`))

	// runFeishuLoop webhook mode exits immediately on cancel
	whCtx, whCancel := context.WithCancel(ctx)
	whCancel()
	br.runFeishuLoop(whCtx, BotConfig{ID: "fs-wh", AppID: srv.URL + "/webhook"})

	// runFeishuLoop WS mode processes binary protobuf event and sends reply
	savedFs := br.upsertBot(ctx, BotConfig{
		Platform: platformFeishu,
		Name:     "FeishuWS",
		Enabled:  true,
		AppID:    "cli_ws",
		Secret:   "sec_ws",
		Access:   BotAccessPolicy{DMMode: "open", GroupMode: "mention"},
	})
	wsCtx, wsCancel := context.WithCancel(ctx)
	wsLoopDone := make(chan struct{})
	go func() {
		defer close(wsLoopDone)
		br.runFeishuLoop(wsCtx, savedFs)
	}()
	select {
	case content := <-wsReplySent:
		if !strings.Contains(content, "MyCode IM") {
			t.Fatalf("unexpected Feishu WS reply content: %q", content)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Feishu WS reply")
	}
	wsCancel()
	<-wsLoopDone
}

func TestDingTalkWeComAndQQDomesticFlows(t *testing.T) {
	ctx := context.Background()

	// sleepCtx tests: canceled returns false; tiny 1ms returns true
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if sleepCtx(canceled, time.Hour) {
		t.Fatal("sleepCtx with canceled context must return false")
	}
	if !sleepCtx(ctx, time.Millisecond) {
		t.Fatal("sleepCtx with 1ms duration must return true")
	}

	// ---- DingTalk ----
	dingAckCh := make(chan string, 2)
	dingWSURL, closeDingWS := startMockWSServer(t, func(conn net.Conn, br *bufio.Reader, _ *http.Request) {
		cb := map[string]any{
			"type":    "CALLBACK",
			"headers": map[string]any{"messageId": "mid-1", "topic": "/v1.0/im/bot/messages/get"},
			"data":    `{"conversationId":"conv-1","conversationType":"2","senderStaffId":"st-1","senderNick":"Bob","text":{"content":"/version"}}`,
		}
		raw, _ := json.Marshal(cb)
		_ = writeServerWSFrame(conn, true, wsOpText, false, raw)
		_, ack, err := readClientWSFrame(br)
		if err == nil {
			dingAckCh <- string(ack)
		}
		_, _ = io.Copy(io.Discard, br)
	})
	defer closeDingWS()

	dingReplyCh := make(chan string, 2)
	var dingTokFail bool
	dingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			if dingTokFail {
				_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": ""})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "dt-tok"})
		case "/v1.0/gateway/connections/open":
			_ = json.NewEncoder(w).Encode(map[string]any{"endpoint": dingWSURL, "ticket": "tkt-1"})
		case "/v1.0/robot/groupMessages/send":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			rc, _ := body["robotCode"].(string)
			dingReplyCh <- rc
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer dingSrv.Close()

	br := newIMBridge()
	br.client = dingSrv.Client()
	br.allowCustomHosts = true
	br.baseURLs[platformDingTalk] = dingSrv.URL

	if _, err := br.dingTalkToken(ctx, nil); err == nil {
		t.Fatal("expected error for nil dingtalk bot")
	}
	dingTokFail = true
	if _, err := br.checkDingTalkConnection(ctx, BotConfig{AppID: "k", Secret: "s"}); err == nil {
		t.Fatal("expected empty dingtalk accessToken error")
	}
	dingTokFail = false
	dtBot := br.upsertBot(ctx, BotConfig{
		Platform: platformDingTalk,
		Name:     "DingWS",
		Enabled:  true,
		AppID:    "ding-key",
		Secret:   "ding-sec",
		Extra:    "custom-robot-code",
		Access:   BotAccessPolicy{DMMode: "open", GroupMode: "mention"},
	})
	dtCtx, dtCancel := context.WithCancel(ctx)
	dtDone := make(chan struct{})
	go func() {
		defer close(dtDone)
		br.runDingTalkLoop(dtCtx, dtBot)
	}()
	select {
	case ack := <-dingAckCh:
		if !strings.Contains(ack, "mid-1") {
			t.Fatalf("unexpected dingtalk ack: %q", ack)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for dingtalk stream ACK")
	}
	select {
	case rc := <-dingReplyCh:
		if rc != "custom-robot-code" {
			t.Fatalf("expected robotCode=custom-robot-code, got %q", rc)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for dingtalk reply")
	}
	dtCancel()
	<-dtDone

	// ---- WeCom ----
	var (
		wcMode      string
		wcTokenMode string
	)
	wcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ai/qc/generate":
			switch wcMode {
			case "http_err":
				w.WriteHeader(http.StatusBadGateway)
			case "bad_json":
				_, _ = w.Write([]byte("{"))
			case "missing":
				_ = json.NewEncoder(w).Encode(map[string]any{})
			case "flat":
				_ = json.NewEncoder(w).Encode(map[string]any{"scode": "sc-flat", "url": "https://work.weixin.qq.com/qr"})
			}
		case "/ai/qc/query_result":
			switch wcMode {
			case "http_err":
				w.WriteHeader(http.StatusInternalServerError)
			case "bad_json":
				_, _ = w.Write([]byte("{"))
			case "scanned":
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"status": "scanned"}})
			case "success_default":
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"status": "success", "bot_info": map[string]any{"botid": "b1", "secret": "s1"}}})
			case "expired":
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"status": "expired"}})
			case "wait":
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"status": "pending"}})
			}
		case "/cgi-bin/gettoken":
			switch wcTokenMode {
			case "errmsg":
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 40013, "errmsg": "invalid corpid"})
			case "empty":
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": ""})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "wc-tok"})
			}
		case "/webhook":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer wcSrv.Close()
	br.client = wcSrv.Client()
	br.baseURLs[platformWeCom] = wcSrv.URL

	for _, m := range []string{"http_err", "bad_json", "missing"} {
		wcMode = m
		if err := br.startWeComQR(ctx, &QRSession{Platform: platformWeCom}); err == nil {
			t.Fatalf("startWeComQR mode=%s expected error", m)
		}
	}
	wcMode = "flat"
	wcSess := &QRSession{Platform: platformWeCom}
	if err := br.startWeComQR(ctx, wcSess); err != nil || wcSess.SessionToken != "sc-flat" {
		t.Fatalf("startWeComQR flat failed: %v tok=%q", err, wcSess.SessionToken)
	}
	for _, m := range []string{"http_err", "bad_json"} {
		wcMode = m
		if _, _, err := br.pollWeComQRStep(ctx, wcSess); err == nil {
			t.Fatalf("pollWeComQRStep mode=%s expected error", m)
		}
	}
	wcMode = "scanned"
	if done, _, err := br.pollWeComQRStep(ctx, wcSess); done || err != nil || wcSess.State != "scanned" {
		t.Fatalf("wecom scanned failed: %v %v %q", done, err, wcSess.State)
	}
	wcMode = "wait"
	if done, _, err := br.pollWeComQRStep(ctx, wcSess); done || err != nil {
		t.Fatalf("wecom wait failed: %v %v", done, err)
	}
	wcMode = "expired"
	if done, _, err := br.pollWeComQRStep(ctx, wcSess); !done || err == nil || wcSess.State != "expired" {
		t.Fatalf("wecom expired failed: %v %v %q", done, err, wcSess.State)
	}
	wcMode = "success_default"
	if done, bot, err := br.pollWeComQRStep(ctx, wcSess); !done || err != nil || bot == nil || bot.Name != "企业微信智能机器人" {
		t.Fatalf("wecom success_default failed: %v %+v %v", done, bot, err)
	}

	if _, err := br.checkWeComConnection(ctx, BotConfig{}); err == nil {
		t.Fatal("expected missing wecom creds error")
	}
	if res, err := br.checkWeComConnection(ctx, BotConfig{AppID: "a", Secret: "s", Extra: wcSrv.URL + "/webhook"}); err != nil || !strings.Contains(res, "Webhook") {
		t.Fatalf("wecom webhook check failed: %q %v", res, err)
	}
	wcTokenMode = "errmsg"
	if _, err := br.checkWeComConnection(ctx, BotConfig{AppID: "a", Secret: "s"}); err == nil || !strings.Contains(err.Error(), "invalid corpid") {
		t.Fatalf("expected wecom errmsg error, got %v", err)
	}
	wcTokenMode = "empty"
	if res, err := br.checkWeComConnection(ctx, BotConfig{AppID: "a", Secret: "s"}); err != nil || !strings.Contains(res, "智能机器人") {
		t.Fatalf("wecom empty token fallback failed: %q %v", res, err)
	}
	if err := br.sendWeComText(ctx, nil, "u1", "hi"); err == nil {
		t.Fatal("expected nil wecom bot error")
	}
	if err := br.sendWeComText(ctx, &BotConfig{Extra: wcSrv.URL + "/webhook"}, "u1", "hi"); err != nil {
		t.Fatalf("wecom webhook send failed: %v", err)
	}
	if err := br.sendWeComText(ctx, &BotConfig{AppID: "a", Secret: "s"}, "u1", "hi"); err == nil {
		t.Fatal("expected empty access_token error in sendWeComText")
	}

	// ---- QQ ----
	qqIDCh := make(chan string, 4)
	qqWSURL, closeQQWS := startMockWSServer(t, func(conn net.Conn, br *bufio.Reader, _ *http.Request) {
		// 1. Hello (Op 10) -> expect Identify (Op 2)
		_ = writeServerWSFrame(conn, true, wsOpText, false, []byte(`{"op":10,"d":{}}`))
		if _, data, err := readClientWSFrame(br); err == nil {
			qqIDCh <- string(data)
		}
		// 2. Heartbeat request (Op 1) -> expect Heartbeat (Op 1)
		_ = writeServerWSFrame(conn, true, wsOpText, false, []byte(`{"op":1,"s":7}`))
		if _, data, err := readClientWSFrame(br); err == nil {
			qqIDCh <- string(data)
		}
		// 3. C2C_MESSAGE_CREATE & GROUP_AT_MESSAGE_CREATE
		_ = writeServerWSFrame(conn, true, wsOpText, false, []byte(`{"op":0,"s":8,"t":"C2C_MESSAGE_CREATE","d":{"author":{"user_openid":"u-qq-1"},"content":"/version"}}`))
		_ = writeServerWSFrame(conn, true, wsOpText, false, []byte(`{"op":0,"s":9,"t":"GROUP_AT_MESSAGE_CREATE","d":{"group_openid":"g-qq-1","author":{"member_openid":"m-qq-1"},"content":"/version"}}`))
		_, _ = io.Copy(io.Discard, br)
	})
	defer closeQQWS()

	qqSendPaths := make(chan string, 4)
	var qqTokFail bool
	qqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/app/getAppAccessToken":
			if qqTokFail {
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": ""})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "qq-tok"})
		case r.URL.Path == "/gateway":
			_ = json.NewEncoder(w).Encode(map[string]any{"url": qqWSURL})
		case strings.HasPrefix(r.URL.Path, "/v2/"):
			qqSendPaths <- r.URL.Path
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer qqSrv.Close()

	br.client = qqSrv.Client()
	br.baseURLs[platformQQ] = qqSrv.URL

	if _, err := br.qqAccessToken(ctx, nil); err == nil {
		t.Fatal("expected nil qq bot error")
	}
	qqTokFail = true
	if _, err := br.checkQQConnection(ctx, BotConfig{AppID: "102", Secret: "sec"}); err == nil {
		t.Fatal("expected qq empty token error")
	}
	qqTokFail = false

	qqBot := br.upsertBot(ctx, BotConfig{
		Platform: platformQQ,
		Name:     "QQWS",
		Enabled:  true,
		AppID:    "102001",
		Secret:   "qq-sec",
		Access:   BotAccessPolicy{DMMode: "open", GroupMode: "mention"},
	})
	qqCtx, qqCancel := context.WithCancel(ctx)
	qqDone := make(chan struct{})
	go func() {
		defer close(qqDone)
		br.runQQLoop(qqCtx, qqBot)
	}()

	var gotPaths []string
	for len(gotPaths) < 2 {
		select {
		case p := <-qqSendPaths:
			gotPaths = append(gotPaths, p)
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for QQ C2C and Group replies, got %v", gotPaths)
		}
	}
	qqCancel()
	<-qqDone

	joined := strings.Join(gotPaths, ",")
	if !strings.Contains(joined, "/v2/users/u-qq-1/messages") || !strings.Contains(joined, "/v2/groups/g-qq-1/messages") {
		t.Fatalf("expected both C2C and group QQ send paths, got %v", gotPaths)
	}
	if len(qqIDCh) < 2 {
		t.Fatalf("expected QQ identify + heartbeat replies, got %d", len(qqIDCh))
	}
}

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTypesAndMetadataHelpers(t *testing.T) {
	for _, meta := range allPlatforms {
		if !isValidPlatform(meta.ID) {
			t.Fatalf("expected platform %q valid", meta.ID)
		}
		got := platformMetaByID(meta.ID)
		if got.ID != meta.ID {
			t.Fatalf("platformMetaByID(%q) = %q", meta.ID, got.ID)
		}
	}
	if isValidPlatform("") || isValidPlatform("unknown") || isValidPlatform("TELEGRAM") {
		t.Fatal("expected invalid platforms to return false")
	}
	if fallback := platformMetaByID("unknown"); fallback.ID != platformFeishu {
		t.Fatalf("expected Feishu fallback for unknown platform, got %q", fallback.ID)
	}

	// Default access policy per platform
	if p := defaultAccessPolicy(platformTelegram); p.DMMode != "allowlist" || p.GroupMode != "mention" {
		t.Fatalf("unexpected telegram default access: %+v", p)
	}
	if p := defaultAccessPolicy(platformWhatsApp); p.DMMode != "self_only" || p.GroupMode != "mention" {
		t.Fatalf("unexpected whatsapp default access: %+v", p)
	}
	if p := defaultAccessPolicy(platformFeishu); p.DMMode != "open" || !p.AllowBotMentions {
		t.Fatalf("unexpected feishu default access: %+v", p)
	}
	if p := defaultAccessPolicy(platformDiscord); p.DMMode != "open" || p.AllowBotMentions {
		t.Fatalf("unexpected default access for discord: %+v", p)
	}

	// Credential masking
	cases := []struct {
		in   string
		want string
	}{
		{"   ", "—"},
		{"http://127.0.0.1:8787", "http://127.0.0.1:8787"},
		{"https://very-long-internal-bridge.example.com/v1/events/stream", "https://very-long-inte••••stream"},
		{"abc123", "••••23"},
		{"a", "••••a"},
		{"cli_12345678", "cli_••••5678"},
		{"cli_a81234567890abcd", "cli_a812••••abcd"},
	}
	for _, tc := range cases {
		if got := maskCredential(tc.in); got != tc.want {
			t.Errorf("maskCredential(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestEvaluateAccessPolicyMatrix(t *testing.T) {
	br := newIMBridge()

	// nil bot allows everything
	if ok, msg := br.evaluateAccess(nil, InboundMessage{ChatID: "c1", Text: "hi"}); !ok || msg != "" {
		t.Fatalf("nil bot should allow: ok=%v msg=%q", ok, msg)
	}

	tests := []struct {
		name         string
		policy       BotAccessPolicy
		msg          InboundMessage
		wantAllowed  bool
		wantRejectIn string
	}{
		{
			name:        "group bot sender blocked when AllowBotMentions false",
			policy:      BotAccessPolicy{GroupMode: "all", AllowBotMentions: false},
			msg:         InboundMessage{IsGroup: true, IsFromBot: true, IsMentioned: true, ChatID: "g1"},
			wantAllowed: false,
		},
		{
			name:        "group bot sender blocked when not mentioned even if AllowBotMentions true",
			policy:      BotAccessPolicy{GroupMode: "all", AllowBotMentions: true},
			msg:         InboundMessage{IsGroup: true, IsFromBot: true, IsMentioned: false, ChatID: "g1"},
			wantAllowed: false,
		},
		{
			name:        "group bot sender allowed when AllowBotMentions and mentioned",
			policy:      BotAccessPolicy{GroupMode: "mention", AllowBotMentions: true},
			msg:         InboundMessage{IsGroup: true, IsFromBot: true, IsMentioned: true, ChatID: "g1"},
			wantAllowed: true,
		},
		{
			name:        "group disabled rejects even when mentioned",
			policy:      BotAccessPolicy{GroupMode: "disabled"},
			msg:         InboundMessage{IsGroup: true, IsMentioned: true, ChatID: "g1"},
			wantAllowed: false,
		},
		{
			name:        "group all mode allows unmentioned",
			policy:      BotAccessPolicy{GroupMode: "all"},
			msg:         InboundMessage{IsGroup: true, IsMentioned: false, ChatID: "g1"},
			wantAllowed: true,
		},
		{
			name:        "group mention mode blocks unmentioned",
			policy:      BotAccessPolicy{GroupMode: "mention"},
			msg:         InboundMessage{IsGroup: true, IsMentioned: false, ChatID: "g1"},
			wantAllowed: false,
		},
		{
			name:        "group allowlist rejects unlisted group",
			policy:      BotAccessPolicy{GroupMode: "mention", GroupAllowlist: []string{"grp-allowed"}},
			msg:         InboundMessage{IsGroup: true, IsMentioned: true, ChatID: "grp-other"},
			wantAllowed: false,
		},
		{
			name:        "group allowlist matches case-insensitively",
			policy:      BotAccessPolicy{GroupMode: "mention", GroupAllowlist: []string{"  GRP-Allowed  "}},
			msg:         InboundMessage{IsGroup: true, IsMentioned: true, ChatID: "grp-allowed"},
			wantAllowed: true,
		},
		{
			name:        "dm from bot always ignored",
			policy:      BotAccessPolicy{DMMode: "open"},
			msg:         InboundMessage{IsGroup: false, IsFromBot: true, ChatID: "u1", SenderID: "bot1"},
			wantAllowed: false,
		},
		{
			name:        "dm open allows anyone",
			policy:      BotAccessPolicy{DMMode: "open"},
			msg:         InboundMessage{IsGroup: false, ChatID: "u1", SenderID: "u1"},
			wantAllowed: true,
		},
		{
			name:        "dm self_only allows IsSelfChat",
			policy:      BotAccessPolicy{DMMode: "self_only"},
			msg:         InboundMessage{IsGroup: false, IsSelfChat: true, ChatID: "me"},
			wantAllowed: true,
		},
		{
			name:        "dm self_only allows listed sender",
			policy:      BotAccessPolicy{DMMode: "self_only", DMAllowlist: []string{"owner-id"}},
			msg:         InboundMessage{IsGroup: false, IsSelfChat: false, ChatID: "c1", SenderID: "OWNER-ID"},
			wantAllowed: true,
		},
		{
			name:        "dm self_only silently ignores stranger",
			policy:      BotAccessPolicy{DMMode: "self_only", DMAllowlist: []string{"owner-id"}},
			msg:         InboundMessage{IsGroup: false, IsSelfChat: false, ChatID: "stranger", SenderID: "stranger"},
			wantAllowed: false,
		},
		{
			name:        "dm allowlist allows matching sender",
			policy:      BotAccessPolicy{DMMode: "allowlist", DMAllowlist: []string{"alice"}},
			msg:         InboundMessage{IsGroup: false, ChatID: "chat-1", SenderID: "ALICE"},
			wantAllowed: true,
		},
		{
			name:        "dm allowlist falls back to ChatID when SenderID empty",
			policy:      BotAccessPolicy{DMMode: "allowlist", DMAllowlist: []string{"chat-only"}},
			msg:         InboundMessage{IsGroup: false, ChatID: "chat-only", SenderID: ""},
			wantAllowed: true,
		},
		{
			name:         "dm allowlist rejects stranger with user id guidance",
			policy:       BotAccessPolicy{DMMode: "allowlist", DMAllowlist: []string{"alice"}},
			msg:          InboundMessage{IsGroup: false, ChatID: "c-bob", SenderID: "bob-42"},
			wantAllowed:  false,
			wantRejectIn: "bob-42",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			bot := &BotConfig{Access: tc.policy}
			gotAllowed, gotReject := br.evaluateAccess(bot, tc.msg)
			if gotAllowed != tc.wantAllowed {
				t.Fatalf("evaluateAccess allowed=%v, want %v (reject=%q)", gotAllowed, tc.wantAllowed, gotReject)
			}
			if tc.wantRejectIn != "" {
				if !strings.Contains(gotReject, tc.wantRejectIn) {
					t.Fatalf("expected reject reply containing %q, got %q", tc.wantRejectIn, gotReject)
				}
			} else if gotReject != "" {
				t.Fatalf("expected silent reject, got %q", gotReject)
			}
		})
	}

	if containsIgnoreCase([]string{"a", "b"}, "   ") {
		t.Fatal("containsIgnoreCase should return false for blank target")
	}
}

func TestBotResolutionConfigAndURLHelpers(t *testing.T) {
	ctx := context.Background()
	br := newIMBridge()

	// Empty bridge resolution
	if got := br.resolveBotForMessage("missing", platformTelegram); got != nil {
		t.Fatalf("expected nil bot, got %+v", got)
	}

	// Disabled bot fallback vs enabled bot preference
	disabled := br.upsertBot(ctx, BotConfig{
		ID:       "tg-disabled",
		Platform: platformTelegram,
		Enabled:  false,
		Secret:   "tok-disabled",
		Agent:    "gemini",
	})
	if got := br.resolveBotForMessage("", platformTelegram); got == nil || got.ID != disabled.ID {
		t.Fatalf("expected disabled fallback bot, got %+v", got)
	}
	enabled := br.upsertBot(ctx, BotConfig{
		ID:       "tg-enabled",
		Platform: platformTelegram,
		Enabled:  true,
		Secret:   "tok-enabled",
	})
	if got := br.resolveBotForMessage("", platformTelegram); got == nil || got.ID != enabled.ID {
		t.Fatalf("expected enabled bot preference, got %+v", got)
	}
	if got := br.resolveBotForMessage(disabled.ID, platformTelegram); got == nil || got.ID != disabled.ID {
		t.Fatalf("expected explicit botID match, got %+v", got)
	}

	// effectiveDefaultAgent fallback chain
	if got := br.effectiveDefaultAgent(&BotConfig{Agent: "  codex  "}); got != "codex" {
		t.Fatalf("expected bot agent codex, got %q", got)
	}
	br.mu.Lock()
	br.global.DefaultAgent = "antigravity"
	br.mu.Unlock()
	if got := br.effectiveDefaultAgent(&BotConfig{}); got != "antigravity" {
		t.Fatalf("expected global agent antigravity, got %q", got)
	}
	br.mu.Lock()
	br.global.DefaultAgent = ""
	br.mu.Unlock()
	if got := br.effectiveDefaultAgent(nil); got != "claude" {
		t.Fatalf("expected default claude, got %q", got)
	}

	// currentServerURL fallback
	br.mu.Lock()
	br.cfg.MyCodeServerURL = ""
	br.global.MyCodeServerURL = "http://127.0.0.1:9555"
	br.mu.Unlock()
	if got := br.currentServerURL(); got != "http://127.0.0.1:9555" {
		t.Fatalf("expected global server URL, got %q", got)
	}

	// telegramToken fallback
	br.mu.Lock()
	br.cfg.TelegramToken = "legacy-tg-tok"
	br.mu.Unlock()
	if got := br.telegramToken(&BotConfig{Secret: "bot-tok"}); got != "bot-tok" {
		t.Fatalf("expected bot secret, got %q", got)
	}
	if got := br.telegramToken(&BotConfig{}); got != "legacy-tg-tok" {
		t.Fatalf("expected legacy telegram token, got %q", got)
	}
	if got := br.telegramToken(nil); got != "legacy-tg-tok" {
		t.Fatalf("expected legacy telegram token for nil bot, got %q", got)
	}

	// platformBaseURL fallback chain
	br.mu.Lock()
	br.cfg.TelegramBaseURL = "http://127.0.0.1:8111/"
	br.mu.Unlock()
	if got := br.platformBaseURL(platformTelegram, "https://api.telegram.org"); got != "http://127.0.0.1:8111" {
		t.Fatalf("expected TelegramBaseURL override, got %q", got)
	}
	if got := br.platformBaseURL(platformDiscord, "https://discord.com/"); got != "https://discord.com" {
		t.Fatalf("expected fallback discord URL, got %q", got)
	}
	br.baseURLs[platformDiscord] = "http://127.0.0.1:8222/"
	if got := br.platformBaseURL(platformDiscord, "https://discord.com"); got != "http://127.0.0.1:8222" {
		t.Fatalf("expected baseURLs override, got %q", got)
	}

	// applyConfig with nil, token/agent overrides, and skip duplicate legacy migration
	br.applyConfig(nil)
	br.applyConfig(map[string]any{
		"mycode_token":        "secret-api-tok",
		"default_agent":       "gemini",
		"wechat_bridge_token": "wx-sec-tok",
		"telegram_bot_token":  "ignored-dup-migration",
		"max_bubble_chars":    float64(100), // below 200, ignored
		"forward_approvals":   false,
	})
	br.mu.RLock()
	if br.cfg.MyCodeToken != "secret-api-tok" || br.cfg.DefaultAgent != "gemini" || br.cfg.WeChatToken != "wx-sec-tok" {
		t.Fatalf("applyConfig did not apply fields: %+v", br.cfg)
	}
	if br.cfg.ForwardApprovals {
		t.Fatal("expected forward_approvals=false")
	}
	if _, dup := br.bots["legacy-telegram"]; dup {
		t.Fatal("should not migrate legacy-telegram when telegram bots already exist")
	}
	br.mu.RUnlock()
}

func TestValidateOutboundURLSecurityGuardrails(t *testing.T) {
	br := newIMBridge()
	br.allowCustomHosts = false

	allowedURLs := []string{
		"https://ilinkai.weixin.qq.com/ilink/bot/getupdates",
		"https://novac2c.cdn.weixin.qq.com/file",
		"https://open.feishu.cn/open-apis/im/v1/messages",
		"https://accounts.feishu.cn/oauth/v1/app/registration",
		"https://open.larksuite.com/open-apis/bot/v3/info/",
		"https://accounts.larksuite.com/oauth/v1/app/registration",
		"https://api.dingtalk.com/v1.0/oauth2/accessToken",
		"https://oapi.dingtalk.com/robot/send",
		"https://work.weixin.qq.com/ai/qc/generate",
		"https://qyapi.weixin.qq.com/cgi-bin/gettoken",
		"https://bots.qq.com/app/getAppAccessToken",
		"https://api.sgroup.qq.com/gateway",
		"https://api.q.qq.com/v2",
		"https://slack.com/api/auth.test",
		"https://API.TELEGRAM.ORG/bot123/getMe",
		"https://discord.com/api/v10/users/@me",
		"https://gateway.discord.gg/?v=10",
		"https://web.whatsapp.com",
		"http://127.0.0.1:8787/health",
		"http://localhost:9420/api",
		"http://[::1]:8080/events",
	}
	for _, u := range allowedURLs {
		if err := br.validateOutboundURL(u); err != nil {
			t.Errorf("validateOutboundURL(%q) unexpectedly failed: %v", u, err)
		}
	}

	blockedURLs := []string{
		"https://evil.example.com/steal",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.5/internal",
		"http://192.168.1.10/admin",
		"https://api.telegram.org.evil.com/bot/getMe",
		"https://sub.discord.com/api",
		"://malformed-url",
		"file:///etc/passwd",
	}
	for _, u := range blockedURLs {
		if err := br.validateOutboundURL(u); err == nil {
			t.Errorf("validateOutboundURL(%q) should have been rejected", u)
		}
	}

	br.allowCustomHosts = true
	if err := br.validateOutboundURL("https://custom.internal.corp/hook"); err != nil {
		t.Fatalf("allowCustomHosts=true should permit custom host: %v", err)
	}
}

func TestSplitSmartBubblesAndIsImageFile(t *testing.T) {
	if got := splitSmartBubbles("   \n\t  ", 300); got != nil {
		t.Fatalf("expected nil for blank input, got %v", got)
	}
	if got := splitSmartBubbles("hello world", 50); len(got) != 1 || got[0] != "hello world" {
		t.Fatalf("maxChars<200 should fallback to default and keep short text intact: %v", got)
	}

	// Split on paragraph (\n\n) boundary
	p1 := strings.Repeat("a", 140)
	p2 := strings.Repeat("b", 140)
	chunks := splitSmartBubbles(p1+"\n\n"+p2, 200)
	if len(chunks) != 2 || chunks[0] != p1 || chunks[1] != p2 {
		t.Fatalf("paragraph split mismatch: %v", chunks)
	}

	// Split on single newline (\n) boundary
	l1 := strings.Repeat("x", 150)
	l2 := strings.Repeat("y", 120)
	chunks = splitSmartBubbles(l1+"\n"+l2, 200)
	if len(chunks) != 2 || chunks[0] != l1 || chunks[1] != l2 {
		t.Fatalf("newline split mismatch: %v", chunks)
	}

	// Split on space boundary
	w1 := strings.Repeat("w", 150)
	w2 := strings.Repeat("z", 120)
	chunks = splitSmartBubbles(w1+" "+w2, 200)
	if len(chunks) != 2 || chunks[0] != w1 || chunks[1] != w2 {
		t.Fatalf("space split mismatch: %v", chunks)
	}

	// Hard cut on continuous CJK runes without whitespace
	cjk := strings.Repeat("汉", 450)
	chunks = splitSmartBubbles(cjk, 200)
	if len(chunks) != 3 || len([]rune(chunks[0])) != 200 || len([]rune(chunks[1])) != 200 || len([]rune(chunks[2])) != 50 {
		t.Fatalf("CJK rune split mismatch: lens=%d,%d,%d", len([]rune(chunks[0])), len([]rune(chunks[1])), len([]rune(chunks[2])))
	}

	// isImageFile
	for _, img := range []string{"a.png", "B.JPG", "c.jpeg", "d.webp", "e.GIF"} {
		if !isImageFile(img) {
			t.Errorf("expected isImageFile(%q) true", img)
		}
	}
	for _, nonImg := range []string{"a.txt", "doc.pdf", "main.go", "noext", ""} {
		if isImageFile(nonImg) {
			t.Errorf("expected isImageFile(%q) false", nonImg)
		}
	}
}

func TestCallMyCodeRPCEdgeCases(t *testing.T) {
	ctx := context.Background()

	// Unconfigured URL
	br := newIMBridge()
	br.cfg.MyCodeServerURL = ""
	if err := br.callMyCodeRPC(ctx, "thread.create", nil, nil); err == nil {
		t.Fatal("expected error when mycode_server_url is empty")
	}

	var (
		mu       sync.Mutex
		gotAuth  string
		nextMode string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		mode := nextMode
		mu.Unlock()
		switch mode {
		case "http500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
		case "rpc_err":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "error": map[string]any{"message": "thread not found"}})
		case "bad_json":
			_, _ = w.Write([]byte("{not-json"))
		case "empty_result":
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "result": map[string]any{"id": "th-ok"}})
		}
	}))
	defer srv.Close()

	br.client = srv.Client()
	br.cfg.MyCodeServerURL = srv.URL
	br.cfg.MyCodeToken = "tok-xyz"

	var out struct {
		ID string `json:"id"`
	}
	if err := br.callMyCodeRPC(ctx, "thread.create", map[string]any{"a": 1}, &out); err != nil || out.ID != "th-ok" {
		t.Fatalf("success call failed: out=%+v err=%v", out, err)
	}
	mu.Lock()
	if gotAuth != "Bearer tok-xyz" {
		t.Fatalf("expected Bearer auth header, got %q", gotAuth)
	}
	nextMode = "rpc_err"
	mu.Unlock()

	if err := br.callMyCodeRPC(ctx, "thread.send", nil, &out); err == nil || !strings.Contains(err.Error(), "thread not found") {
		t.Fatalf("expected rpc error, got %v", err)
	}

	mu.Lock()
	nextMode = "http500"
	mu.Unlock()
	if err := br.callMyCodeRPC(ctx, "thread.send", nil, &out); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected HTTP 500 error, got %v", err)
	}

	mu.Lock()
	nextMode = "bad_json"
	mu.Unlock()
	if err := br.callMyCodeRPC(ctx, "thread.send", nil, &out); err == nil {
		t.Fatal("expected JSON decode error")
	}

	mu.Lock()
	nextMode = "empty_result"
	mu.Unlock()
	if err := br.callMyCodeRPC(ctx, "thread.send", nil, &out); err != nil {
		t.Fatalf("expected nil on empty result, got %v", err)
	}
}

func TestPostMultipartFileAndDoJSONErrors(t *testing.T) {
	ctx := context.Background()
	var (
		gotHeader string
		gotField  string
		gotFile   string
		failNext  bool
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failNext {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("bad upload"))
			return
		}
		gotHeader = r.Header.Get("X-Test-Auth")
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		gotField = r.FormValue("chat_id")
		f, _, err := r.FormFile("document")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer func() { _ = f.Close() }()
		b, _ := io.ReadAll(f)
		gotFile = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	br := newIMBridge()
	br.client = srv.Client()

	// SSRF host check when allowCustomHosts=false
	if err := br.postMultipartFile(ctx, "https://evil.example.com/upload", nil, nil, "file", "unused"); err == nil {
		t.Fatal("expected SSRF host error in postMultipartFile")
	}
	if _, err := br.doJSON(ctx, http.MethodGet, "https://evil.example.com/api", nil, nil); err == nil {
		t.Fatal("expected SSRF host error in doJSON")
	}

	br.allowCustomHosts = true

	// Non-existent file
	if err := br.postMultipartFile(ctx, srv.URL+"/upload", nil, nil, "document", filepath.Join(t.TempDir(), "missing.txt")); err == nil {
		t.Fatal("expected error for missing file")
	}

	// Unmarshalable JSON payload
	if _, err := br.doJSON(ctx, http.MethodPost, srv.URL+"/json", nil, make(chan int)); err == nil {
		t.Fatal("expected marshal error in doJSON")
	}

	// Valid multipart upload
	fPath := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(fPath, []byte("hello multipart"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := br.postMultipartFile(ctx, srv.URL+"/upload", map[string]string{"X-Test-Auth": "ok"}, map[string]string{"chat_id": "c-7"}, "document", fPath); err != nil {
		t.Fatalf("postMultipartFile failed: %v", err)
	}
	if gotHeader != "ok" || gotField != "c-7" || gotFile != "hello multipart" {
		t.Fatalf("unexpected multipart payload: header=%q field=%q file=%q", gotHeader, gotField, gotFile)
	}

	// HTTP 400 error from server
	failNext = true
	if err := br.postMultipartFile(ctx, srv.URL+"/upload", nil, nil, "document", fPath); err == nil || !strings.Contains(err.Error(), "HTTP 400") {
		t.Fatalf("expected HTTP 400 error, got %v", err)
	}
}

func TestHandleInboundEdgeCasesStreamingAndSSE(t *testing.T) {
	ctx := context.Background()
	var (
		mu             sync.Mutex
		sendFails      bool
		createFails    bool
		createEmptyID  bool
		approveFails   bool
		editFails      bool
		createdCount   int
		lastCreateArgs map[string]any
		sentMsgs       []string
		editedMsgs     []string
		resolvedDecs   []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/api/v1/desktop/rpc":
			method, _ := body["method"].(string)
			switch method {
			case "thread.create":
				lastCreateArgs, _ = body["params"].(map[string]any)
				if createFails {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				if createEmptyID {
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "result": map[string]any{"id": ""}})
					return
				}
				createdCount++
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "result": map[string]any{"id": "th-gen-" + string(rune('0'+createdCount))}})
			case "thread.send":
				if sendFails {
					w.WriteHeader(http.StatusGone)
					_, _ = w.Write([]byte("thread closed"))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "result": map[string]any{"ok": true}})
			case "approval.resolve":
				if approveFails {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				if p, ok := body["params"].(map[string]any); ok {
					dec, _ := p["decision"].(string)
					resolvedDecs = append(resolvedDecs, dec)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "result": map[string]any{"ok": true}})
			}
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			txt, _ := body["text"].(string)
			sentMsgs = append(sentMsgs, txt)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 777}})
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			if editFails {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			txt, _ := body["text"].(string)
			editedMsgs = append(editedMsgs, txt)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	br := newIMBridge()
	br.client = srv.Client()
	br.allowCustomHosts = true
	br.cfg.MyCodeServerURL = srv.URL
	br.baseURLs[platformTelegram] = srv.URL
	br.typingInterval = time.Hour // prevent background ticks during test
	defer br.stopAllRuntimes()

	bot := br.upsertBot(ctx, BotConfig{
		Platform:         platformTelegram,
		Name:             "StreamTG",
		Enabled:          true,
		Secret:           "tg-sec",
		ReplyFormat:      "stream",
		ForwardApprovals: true,
		Access:           BotAccessPolicy{DMMode: "open", GroupMode: "mention"},
	})

	// 1. Validation error for missing required fields
	if _, err := br.HandleInbound(ctx, InboundMessage{Channel: "", ChatID: "c1", Text: "hi"}); err == nil {
		t.Fatal("expected error for missing channel")
	}
	if _, err := br.HandleInbound(ctx, InboundMessage{Channel: platformTelegram, ChatID: "c1"}); err == nil {
		t.Fatal("expected error when both text and attachments are empty")
	}

	// 2. Attachment-only message + global default workspace fallback + streaming placeholder
	br.mu.Lock()
	br.global.DefaultWorkspace = "/tmp/default-ws"
	br.mu.Unlock()
	route, err := br.HandleInbound(ctx, InboundMessage{
		BotID:       bot.ID,
		Channel:     platformTelegram,
		ChatID:      "chat-stream",
		Attachments: []string{"https://example.com/a.png"},
	})
	if err != nil || route.ThreadID == "" {
		t.Fatalf("attachment-only inbound failed: route=%+v err=%v", route, err)
	}
	defer br.stopTyping(route.ThreadID)

	mu.Lock()
	if lastCreateArgs["workspace_mode"] != "main" || lastCreateArgs["repo_name"] != "/tmp/default-ws" {
		t.Fatalf("expected workspace_mode=main and repo_name=/tmp/default-ws, got %+v", lastCreateArgs)
	}
	mu.Unlock()

	savedRoute, ok := br.routeForThread(route.ThreadID)
	if !ok || savedRoute.PlaceholderMsg != "777" {
		t.Fatalf("expected placeholder msg 777 stored on route, got %+v", savedRoute)
	}

	// 3. HandleTurnCompleted edits placeholder in-place
	if delivered, err := br.HandleTurnCompleted(ctx, route.ThreadID, "Final streamed answer", nil); !delivered || err != nil {
		t.Fatalf("HandleTurnCompleted failed: delivered=%v err=%v", delivered, err)
	}
	mu.Lock()
	if len(editedMsgs) != 1 || editedMsgs[0] != "Final streamed answer" {
		t.Fatalf("expected placeholder edit with final answer, got %v", editedMsgs)
	}
	mu.Unlock()

	// 4. Subsequent message on existing route dispatches via thread.send
	route2, err := br.HandleInbound(ctx, InboundMessage{
		BotID:   bot.ID,
		Channel: platformTelegram,
		ChatID:  "chat-stream",
		Text:    "follow-up turn",
	})
	if err != nil || route2.ThreadID != route.ThreadID {
		t.Fatalf("expected reuse of thread %s, got %+v err=%v", route.ThreadID, route2, err)
	}
	br.stopTyping(route2.ThreadID)

	// 5. Edit-in-place failure gracefully falls back to sendPlatformText
	mu.Lock()
	editFails = true
	sentBefore := len(sentMsgs)
	mu.Unlock()
	if delivered, err := br.HandleTurnCompleted(ctx, route2.ThreadID, "Fallback text", []string{"/nonexistent/file.txt"}); !delivered || err != nil {
		t.Fatalf("expected fallback send on edit error: delivered=%v err=%v", delivered, err)
	}
	mu.Lock()
	if len(sentMsgs) <= sentBefore || !strings.Contains(sentMsgs[len(sentMsgs)-1], "Fallback text") {
		t.Fatalf("expected fallback sendPlatformText, sentMsgs=%v", sentMsgs)
	}
	editFails = false
	mu.Unlock()

	// 6. Stale thread recovery: thread.send fails -> transparently creates a fresh thread
	mu.Lock()
	sendFails = true
	mu.Unlock()
	recovered, err := br.HandleInbound(ctx, InboundMessage{
		BotID:   bot.ID,
		Channel: platformTelegram,
		ChatID:  "chat-stream",
		Text:    "recover stale thread",
	})
	if err != nil || recovered.ThreadID == route.ThreadID {
		t.Fatalf("expected new thread on stale recovery, got %+v err=%v", recovered, err)
	}
	br.stopTyping(recovered.ThreadID)

	// 7. Stale thread where recreate ALSO fails -> error returned & notified
	mu.Lock()
	createFails = true
	mu.Unlock()
	if _, err := br.HandleInbound(ctx, InboundMessage{
		BotID:   bot.ID,
		Channel: platformTelegram,
		ChatID:  "chat-stream",
		Text:    "double failure",
	}); err == nil {
		t.Fatal("expected error when both thread.send and thread.create fail")
	}

	// 8. Fresh chat where createThread returns empty ID
	mu.Lock()
	sendFails = false
	createFails = false
	createEmptyID = true
	mu.Unlock()
	if _, err := br.HandleInbound(ctx, InboundMessage{
		BotID:   bot.ID,
		Channel: platformTelegram,
		ChatID:  "chat-empty-id",
		Text:    "hello",
	}); err == nil || !strings.Contains(err.Error(), "empty thread id") {
		t.Fatalf("expected empty thread id error, got %v", err)
	}
	mu.Lock()
	createEmptyID = false
	mu.Unlock()

	// 9. Approval prompt: unbound thread, disabled ForwardApprovals, denied reply, and RPC failure
	if sent, err := br.HandleApprovalPrompt(ctx, "th-unbound", "ap-1", "bash", "ls"); sent || err != nil {
		t.Fatalf("unbound approval should return (false, nil), got (%v, %v)", sent, err)
	}
	noApprBot := br.upsertBot(ctx, BotConfig{
		Platform:         platformTelegram,
		Enabled:          true,
		Secret:           "tg-sec",
		ForwardApprovals: false,
	})
	br.bindRouteForBot(noApprBot.ID, platformTelegram, "c-noappr", "th-noappr")
	if sent, err := br.HandleApprovalPrompt(ctx, "th-noappr", "ap-2", "bash", "ls"); sent || err != nil {
		t.Fatalf("disabled ForwardApprovals should return (false, nil), got (%v, %v)", sent, err)
	}

	br.bindRouteForBot(bot.ID, platformTelegram, "c-appr", "th-appr")
	if sent, err := br.HandleApprovalPrompt(ctx, "th-appr", "ap-deny", "bash", "rm -rf /tmp/x"); !sent || err != nil {
		t.Fatalf("HandleApprovalPrompt failed: %v %v", sent, err)
	}
	// First simulate approval.resolve RPC error
	mu.Lock()
	approveFails = true
	mu.Unlock()
	if _, err := br.HandleInbound(ctx, InboundMessage{BotID: bot.ID, Channel: platformTelegram, ChatID: "c-appr", Text: "拒绝"}); err == nil {
		t.Fatal("expected approval.resolve error")
	}
	mu.Lock()
	approveFails = false
	mu.Unlock()
	if _, err := br.HandleInbound(ctx, InboundMessage{BotID: bot.ID, Channel: platformTelegram, ChatID: "c-appr", Text: "拒绝"}); err != nil {
		t.Fatalf("deny approval failed: %v", err)
	}
	mu.Lock()
	if len(resolvedDecs) != 1 || resolvedDecs[0] != "denied" {
		t.Fatalf("expected denied decision recorded, got %v", resolvedDecs)
	}
	mu.Unlock()

	// 10. ConsumeSSE edge cases: comments, non-message events, malformed JSON, EOF flush, canceled context
	sseStream := strings.Join([]string{
		": keepalive comment",
		"",
		"event: ping",
		"data: {\"ignored\":true}",
		"",
		"event: message",
		"data: {not-valid-json",
		"",
		"data: {\"channel\":\"telegram\",\"chat_id\":\"sse-1\",\"text\":\"/version\"}",
	}, "\n") // intentionally no trailing newline to test EOF flush
	n, err := br.ConsumeSSE(ctx, strings.NewReader(sseStream))
	if err != nil || n != 1 {
		t.Fatalf("ConsumeSSE = (%d, %v), want (1, nil)", n, err)
	}

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := br.ConsumeSSE(canceledCtx, strings.NewReader("data: {\"channel\":\"telegram\",\"chat_id\":\"c\",\"text\":\"hi\"}\n\n")); err == nil {
		t.Fatal("expected canceled context error from ConsumeSSE")
	}

	// ConsumeSSE propagating HandleInbound error (missing chat_id)
	badInboundSSE := "data: {\"channel\":\"telegram\",\"chat_id\":\"\",\"text\":\"hi\"}\n\n"
	if _, err := br.ConsumeSSE(ctx, strings.NewReader(badInboundSSE)); err == nil {
		t.Fatal("expected HandleInbound validation error to propagate from ConsumeSSE")
	}
}

func TestSweepDeferredRetriesAndTypingAndOutboundFallbacks(t *testing.T) {
	ctx := context.Background()
	var (
		mu          sync.Mutex
		failSend    bool
		discordType int
		tgType      int
		wxConfig    int
		wxType      int
		sentTexts   []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			if failSend {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte("upstream down"))
				return
			}
			if txt, ok := body["text"].(string); ok {
				sentTexts = append(sentTexts, txt)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case strings.HasSuffix(r.URL.Path, "/sendChatAction"):
			tgType++
			w.WriteHeader(http.StatusOK)
		case strings.HasSuffix(r.URL.Path, "/typing"):
			discordType++
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/ilink/bot/getconfig":
			wxConfig++
			_ = json.NewEncoder(w).Encode(map[string]any{"typing_ticket": "tkt-1"})
		case r.URL.Path == "/ilink/bot/sendtyping":
			wxType++
			_ = json.NewEncoder(w).Encode(map[string]any{"ret": 0})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	br := newIMBridge()
	br.kv = newMemKV()
	br.client = srv.Client()
	br.allowCustomHosts = true
	br.baseURLs[platformTelegram] = srv.URL
	br.baseURLs[platformDiscord] = srv.URL
	br.baseURLs[platformWeChat] = srv.URL

	tgBot := br.upsertBot(ctx, BotConfig{Platform: platformTelegram, Enabled: true, Secret: "tg-tok"})
	dcBot := br.upsertBot(ctx, BotConfig{Platform: platformDiscord, Enabled: true, Secret: "dc-tok"})
	wxBot := br.upsertBot(ctx, BotConfig{Platform: platformWeChat, Enabled: true, AppID: srv.URL, Secret: "wx-tok", Transport: "iLink 长轮询"})

	// sendTypingOnce across platforms
	if err := br.sendTypingOnce(ctx, ActiveRoute{BotID: tgBot.ID, Channel: platformTelegram, ChatID: "c1"}); err != nil {
		t.Fatalf("telegram typing failed: %v", err)
	}
	if err := br.sendTypingOnce(ctx, ActiveRoute{BotID: dcBot.ID, Channel: platformDiscord, ChatID: "ch1"}); err != nil {
		t.Fatalf("discord typing failed: %v", err)
	}
	if err := br.sendTypingOnce(ctx, ActiveRoute{BotID: wxBot.ID, Channel: platformWeChat, ChatID: "u1"}); err != nil {
		t.Fatalf("wechat typing failed: %v", err)
	}
	if err := br.sendTypingOnce(ctx, ActiveRoute{Channel: platformSlack, ChatID: "s1"}); err != nil {
		t.Fatalf("unsupported typing should return nil: %v", err)
	}
	// Missing tokens -> silent nil
	noTokBr := newIMBridge()
	if err := noTokBr.sendTypingOnce(ctx, ActiveRoute{Channel: platformTelegram, ChatID: "c1"}); err != nil {
		t.Fatalf("telegram missing token should return nil: %v", err)
	}
	if err := noTokBr.sendTypingOnce(ctx, ActiveRoute{Channel: platformDiscord, ChatID: "c1"}); err != nil {
		t.Fatalf("discord missing token should return nil: %v", err)
	}

	mu.Lock()
	if tgType != 1 || discordType != 1 || wxConfig != 1 || wxType != 1 {
		t.Fatalf("typing counts mismatch: tg=%d dc=%d wxCfg=%d wxType=%d", tgType, discordType, wxConfig, wxType)
	}
	mu.Unlock()

	// sendOutbound with empty text & empty attachments is a no-op
	if err := br.sendOutbound(ctx, ActiveRoute{BotID: tgBot.ID, Channel: platformTelegram, ChatID: "c1"}, "   ", []string{"  "}); err != nil {
		t.Fatalf("empty outbound should succeed: %v", err)
	}

	// sendOutbound with unsupported attachment platform falls back to text notice
	slBot := br.upsertBot(ctx, BotConfig{Platform: platformSlack, Enabled: true, Secret: "xoxb-1"})
	br.baseURLs[platformSlack] = srv.URL
	attFile := filepath.Join(t.TempDir(), "report.log")
	if err := os.WriteFile(attFile, []byte("log data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := br.sendOutbound(ctx, ActiveRoute{BotID: slBot.ID, Channel: platformSlack, ChatID: "C1"}, "Done", []string{attFile}); err != nil {
		t.Fatalf("outbound attachment fallback failed: %v", err)
	}

	// sweepDeferredRetries full state machine:
	// 1. Future item -> skipped
	// 2. Stale route item -> marked failed
	// 3. Failing item -> backoff retry -> then max attempts -> marked failed
	// 4. Succeeding item -> marked delivered
	br.bindRouteForBot(tgBot.ID, platformTelegram, "chat-live", "th-live")
	br.bindRouteForBot(tgBot.ID, platformTelegram, "chat-retry", "th-retry")

	past := time.Now().UTC().Add(-time.Minute)
	future := time.Now().UTC().Add(time.Hour)

	dFuture := br.enqueueDeferred(ctx, DeferredDelivery{
		BotID: tgBot.ID, Platform: platformTelegram, ChatID: "chat-live", ThreadID: "th-live",
		Text: "later", State: "pending", Attempts: 1, MaxAttempts: 3, NextRetryAt: future,
	})
	dStale := br.enqueueDeferred(ctx, DeferredDelivery{
		BotID: tgBot.ID, Platform: platformTelegram, ChatID: "chat-old", ThreadID: "th-gone",
		Text: "stale", State: "pending", Attempts: 1, MaxAttempts: 3, NextRetryAt: past,
	})
	dRetry := br.enqueueDeferred(ctx, DeferredDelivery{
		BotID: tgBot.ID, Platform: platformTelegram, ChatID: "chat-retry", ThreadID: "th-retry",
		Text: "flaky", State: "pending", Attempts: 1, MaxAttempts: 3, NextRetryAt: past,
	})

	// First sweep while sends fail: dStale -> failed, dRetry -> attempts=2 still pending, dFuture untouched
	mu.Lock()
	failSend = true
	mu.Unlock()
	if n := br.sweepDeferredRetries(ctx); n != 0 {
		t.Fatalf("expected 0 delivered while failing, got %d", n)
	}
	br.mu.RLock()
	if br.deferred[dStale.ID].State != "failed" || !strings.Contains(br.deferred[dStale.ID].LastError, "chat switched session") {
		t.Fatalf("expected stale deferred marked failed, got %+v", br.deferred[dStale.ID])
	}
	if br.deferred[dRetry.ID].State != "pending" || br.deferred[dRetry.ID].Attempts != 2 {
		t.Fatalf("expected dRetry pending with attempts=2, got %+v", br.deferred[dRetry.ID])
	}
	if br.deferred[dFuture.ID].Attempts != 1 {
		t.Fatalf("expected dFuture skipped, got %+v", br.deferred[dFuture.ID])
	}
	br.mu.RUnlock()

	// Second sweep while sends STILL fail (force NextRetryAt into past): hits MaxAttempts=3 -> failed
	br.mu.Lock()
	br.deferred[dRetry.ID].NextRetryAt = past
	br.mu.Unlock()
	if n := br.sweepDeferredRetries(ctx); n != 0 {
		t.Fatalf("expected 0 delivered, got %d", n)
	}
	br.mu.RLock()
	if br.deferred[dRetry.ID].State != "failed" || br.deferred[dRetry.ID].Attempts != 3 {
		t.Fatalf("expected dRetry dead-lettered failed at max attempts, got %+v", br.deferred[dRetry.ID])
	}
	br.mu.RUnlock()

	// Third sweep with healthy server & dFuture due -> delivered
	mu.Lock()
	failSend = false
	mu.Unlock()
	br.mu.Lock()
	br.deferred[dFuture.ID].NextRetryAt = past
	br.mu.Unlock()
	if n := br.sweepDeferredRetries(ctx); n != 1 {
		t.Fatalf("expected 1 delivered on recovery sweep, got %d", n)
	}
	br.mu.RLock()
	if br.deferred[dFuture.ID].State != "delivered" {
		t.Fatalf("expected dFuture delivered, got %+v", br.deferred[dFuture.ID])
	}
	br.mu.RUnlock()
}

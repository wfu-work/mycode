package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

// mockHostHarness runs a real sidecar.Server over in-memory io.Pipe pairs while
// concurrently answering reverse HostClient RPC calls (KV, Workspace, Session, TaskDispatch)
// and recording unsolicited notifications (e.g., ui_delta).
type mockHostHarness struct {
	t       *testing.T
	cancel  context.CancelFunc
	done    chan error
	writeMu sync.Mutex
	toSrv   *io.PipeWriter

	pendMu  sync.Mutex
	nextID  int
	pending map[string]chan sidecar.RPCMessage

	notifs chan sidecar.RPCMessage
	kv     *memKV

	hostMu   sync.Mutex
	hostFunc func(method string, params json.RawMessage) (any, *sidecar.RPCError)
}

func startMockHostHarness(t *testing.T, br *imBridge, kv *memKV, hostFn func(method string, params json.RawMessage) (any, *sidecar.RPCError)) *mockHostHarness {
	t.Helper()
	if kv == nil {
		kv = newMemKV()
	}
	srvIn, toSrv := io.Pipe()
	fromSrv, srvOut := io.Pipe()

	ctx, cancel := context.WithCancel(context.Background())
	srv := buildServer(srvIn, srvOut, br)
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx)
		_ = srvOut.Close()
	}()

	h := &mockHostHarness{
		t:        t,
		cancel:   cancel,
		done:     done,
		toSrv:    toSrv,
		pending:  make(map[string]chan sidecar.RPCMessage),
		notifs:   make(chan sidecar.RPCMessage, 32),
		kv:       kv,
		hostFunc: hostFn,
	}

	// Background demultiplexer: routes reverse RPCs, notifications, and call responses.
	go func() {
		reader := bufio.NewReader(fromSrv)
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				h.pendMu.Lock()
				for k, ch := range h.pending {
					close(ch)
					delete(h.pending, k)
				}
				h.pendMu.Unlock()
				return
			}
			var msg sidecar.RPCMessage
			if err := json.Unmarshal(bytes.TrimSpace(line), &msg); err != nil {
				continue
			}
			hasID := len(bytes.TrimSpace(msg.ID)) > 0 && !bytes.Equal(bytes.TrimSpace(msg.ID), []byte("null"))
			switch {
			case hasID && msg.Method != "":
				// Reverse RPC from plugin HostClient -> host
				go h.handleReverseRPC(msg)
			case !hasID && msg.Method != "":
				select {
				case h.notifs <- msg:
				default:
				}
			case hasID && msg.Method == "":
				key := strings.Trim(string(bytes.TrimSpace(msg.ID)), `"`)
				h.pendMu.Lock()
				ch, ok := h.pending[key]
				if ok {
					delete(h.pending, key)
				}
				h.pendMu.Unlock()
				if ok {
					ch <- msg
				}
			}
		}
	}()

	t.Cleanup(h.Close)
	return h
}

func (h *mockHostHarness) writeJSON(msg sidecar.RPCMessage) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	_, err = h.toSrv.Write(append(b, '\n'))
	return err
}

func (h *mockHostHarness) handleReverseRPC(req sidecar.RPCMessage) {
	var (
		res    any
		rpcErr *sidecar.RPCError
	)
	switch req.Method {
	case "host.kv.get":
		var p struct {
			Collection string `json:"collection"`
			Key        string `json:"key"`
		}
		_ = json.Unmarshal(req.Params, &p)
		val, ver, found, _ := h.kv.KVGet(context.Background(), p.Collection, p.Key)
		res = map[string]any{"value": val, "version": ver, "found": found}
	case "host.kv.put":
		var p struct {
			Collection string `json:"collection"`
			Key        string `json:"key"`
			Value      []byte `json:"value"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ver, _ := h.kv.KVPut(context.Background(), p.Collection, p.Key, p.Value, nil, 0)
		res = map[string]any{"version": ver}
	default:
		h.hostMu.Lock()
		fn := h.hostFunc
		h.hostMu.Unlock()
		if fn != nil {
			res, rpcErr = fn(req.Method, req.Params)
		} else {
			rpcErr = &sidecar.RPCError{Code: sidecar.CodeMethodNotFound, Message: "unhandled host method: " + req.Method}
		}
	}
	resp := sidecar.RPCMessage{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}
	if rpcErr == nil {
		b, _ := json.Marshal(res)
		resp.Result = b
	}
	_ = h.writeJSON(resp)
}

func (h *mockHostHarness) Call(method string, params any, out any) error {
	h.pendMu.Lock()
	h.nextID++
	idKey := fmt.Sprintf("%d", h.nextID)
	ch := make(chan sidecar.RPCMessage, 1)
	h.pending[idKey] = ch
	h.pendMu.Unlock()

	var raw json.RawMessage
	if params != nil {
		b, _ := json.Marshal(params)
		raw = b
	}
	if err := h.writeJSON(sidecar.RPCMessage{
		JSONRPC: "2.0",
		ID:      json.RawMessage(idKey),
		Method:  method,
		Params:  raw,
	}); err != nil {
		return err
	}
	select {
	case msg, ok := <-ch:
		if !ok {
			return io.EOF
		}
		if msg.Error != nil {
			return msg.Error
		}
		if out != nil && len(msg.Result) > 0 {
			return json.Unmarshal(msg.Result, out)
		}
		return nil
	case <-time.After(3 * time.Second):
		return fmt.Errorf("rpc call %q timed out", method)
	}
}

func (h *mockHostHarness) Close() {
	_ = h.writeJSON(sidecar.RPCMessage{JSONRPC: "2.0", Method: "plugin.shutdown", Params: json.RawMessage(`{}`)})
	_ = h.toSrv.Close()
	h.cancel()
	select {
	case <-h.done:
	case <-time.After(2 * time.Second):
	}
}

func TestSlashCommandParserHelpersAndNoHostCommands(t *testing.T) {
	ctx := context.Background()

	// parseSlashCommand edge cases
	if _, _, ok := parseSlashCommand("hello"); ok {
		t.Fatal("plain text should not parse as slash command")
	}
	if _, _, ok := parseSlashCommand("/"); ok {
		t.Fatal("bare / should not parse")
	}
	if _, _, ok := parseSlashCommand("／"); ok {
		t.Fatal("bare full-width slash should not parse")
	}
	if _, _, ok := parseSlashCommand("/   hello"); ok {
		t.Fatal("slash followed by space should not parse as command")
	}
	if cmd, _, ok := parseSlashCommand("/@MyBot"); !ok || cmd != "@mybot" {
		t.Fatalf("leading @ after slash = (%q, %v), want (@mybot, true)", cmd, ok)
	}
	if cmd, arg, ok := parseSlashCommand("  /STATUS@MyCodeBot  arg1  "); !ok || cmd != "status" || arg != "arg1" {
		t.Fatalf("parseSlashCommand with @bot = (%q, %q, %v)", cmd, arg, ok)
	}

	// canonicalCommandName across all aliases
	aliasChecks := map[string]string{
		"/m": "help", "菜单": "help", "版本": "version", "状态": "status",
		"新对话": "new", "清空": "clear", "中止": "stop", "工作区": "ws",
		"models": "agent", "会话列表": "sessions", "bind": "session",
		"记录": "history", "群记录": "group", "诊断": "repair", "unknown_cmd": "unknown_cmd",
	}
	for in, want := range aliasChecks {
		if got := canonicalCommandName(in); got != want {
			t.Errorf("canonicalCommandName(%q) = %q, want %q", in, got, want)
		}
	}

	// containsString & truncateText
	if !containsString([]string{"a", "b"}, "b") || containsString([]string{"a", "b"}, "c") {
		t.Fatal("containsString mismatch")
	}
	if got := truncateText("你好世界", 4); got != "你好世界" {
		t.Fatalf("truncateText exact = %q", got)
	}
	if got := truncateText("你好世界啊", 4); got != "你好世界…" {
		t.Fatalf("truncateText over = %q", got)
	}

	// Commands without host
	var stoppedThread string
	rpcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if p, ok := body["params"].(map[string]any); ok {
			stoppedThread, _ = p["thread_id"].(string)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "result": map[string]any{"ok": true}})
	}))
	defer rpcSrv.Close()

	br := newIMBridge()
	br.kv = newMemKV()
	br.client = rpcSrv.Client()
	br.allowCustomHosts = true
	br.cfg.MyCodeServerURL = rpcSrv.URL

	// Unknown command returns (false, "")
	if handled, _ := br.handleSlashCommand(ctx, nil, InboundMessage{Channel: platformTelegram, ChatID: "c1", Text: "/unknownxyz"}, nil); handled {
		t.Fatal("unknown command should not be handled")
	}

	// /new with arg and existing route unbinds old thread
	br.bindRoute(platformTelegram, "c1", "th-old")
	handled, rep := br.handleSlashCommand(ctx, nil, InboundMessage{Channel: platformTelegram, ChatID: "c1", Text: "/new Sprint Review"}, &ActiveRoute{ThreadID: "th-old"})
	if !handled || !strings.Contains(rep, "Sprint Review") {
		t.Fatalf("/new with arg = (%v, %q)", handled, rep)
	}
	if _, stillBound := br.routeForThread("th-old"); stillBound {
		t.Fatal("/new should have unbound th-old")
	}

	// /clear when unbound
	if handled, rep := br.handleSlashCommand(ctx, nil, InboundMessage{Channel: platformTelegram, ChatID: "c1", Text: "/clear"}, nil); !handled || !strings.Contains(rep, "尚未绑定") {
		t.Fatalf("/clear unbound = (%v, %q)", handled, rep)
	}

	// /stop when unbound vs bound
	if handled, rep := br.handleSlashCommand(ctx, nil, InboundMessage{Channel: platformTelegram, ChatID: "c1", Text: "/stop"}, nil); !handled || !strings.Contains(rep, "没有正在运行") {
		t.Fatalf("/stop unbound = (%v, %q)", handled, rep)
	}
	if handled, rep := br.handleSlashCommand(ctx, nil, InboundMessage{Channel: platformTelegram, ChatID: "c1", Text: "/stop"}, &ActiveRoute{ThreadID: "th-run"}); !handled || !strings.Contains(rep, "th-run") || stoppedThread != "th-run" {
		t.Fatalf("/stop bound = (%v, %q, rpc=%q)", handled, rep, stoppedThread)
	}

	// /ws without workspace, relative path, nonexistent path, and valid path
	bot := br.upsertBot(ctx, BotConfig{Platform: platformTelegram, Name: "CmdBot", Enabled: true, Secret: "s"})
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/ws"}, nil); !strings.Contains(rep, "当前未绑定工作区目录") {
		t.Fatalf("/ws empty = %q", rep)
	}
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/ws relative/path"}, nil); !strings.Contains(rep, "绝对目录路径") {
		t.Fatalf("/ws relative = %q", rep)
	}
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/ws /nonexistent_dir_xyz_999"}, nil); !strings.Contains(rep, "目录不存在") {
		t.Fatalf("/ws missing = %q", rep)
	}
	wsDir := t.TempDir()
	br.bindRouteForBot(bot.ID, platformTelegram, "c1", "th-ws-old")
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/ws " + wsDir}, &ActiveRoute{ThreadID: "th-ws-old"}); !strings.Contains(rep, wsDir) {
		t.Fatalf("/ws valid = %q", rep)
	}
	if _, still := br.routeForThread("th-ws-old"); still {
		t.Fatal("/ws switch should unbind existing thread")
	}

	// /agent: list, switch by index, switch with nil bot (updates global)
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/agent"}, nil); !strings.Contains(rep, "1. claude") {
		t.Fatalf("/agent list = %q", rep)
	}
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/agent 2"}, &ActiveRoute{}); !strings.Contains(rep, "codex") {
		t.Fatalf("/agent 2 = %q", rep)
	}
	if _, rep := br.handleSlashCommand(ctx, nil, InboundMessage{Text: "/agent gemini"}, nil); !strings.Contains(rep, "gemini") {
		t.Fatalf("/agent nil bot = %q", rep)
	}
	if br.effectiveDefaultAgent(nil) != "gemini" {
		t.Fatalf("expected global agent updated to gemini, got %q", br.effectiveDefaultAgent(nil))
	}

	// /sessions without host: empty vs populated
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/sessions"}, nil); !strings.Contains(rep, "暂无活跃会话") {
		t.Fatalf("/sessions empty = %q", rep)
	}
	br.bindRoute(platformTelegram, "c-s1", "th-s1")
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/sessions"}, nil); !strings.Contains(rep, "th-s1") {
		t.Fatalf("/sessions populated = %q", rep)
	}

	// /session empty arg
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/session"}, nil); !strings.Contains(rep, "用法") {
		t.Fatalf("/session empty = %q", rep)
	}

	// /history: invalid arg, unbound, bound without host
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/history abc"}, nil); !strings.Contains(rep, "用法") {
		t.Fatalf("/history bad arg = %q", rep)
	}
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/history 2"}, nil); !strings.Contains(rep, "尚未绑定") {
		t.Fatalf("/history unbound = %q", rep)
	}
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/history 2"}, &ActiveRoute{ThreadID: "th-s1"}); !strings.Contains(rep, "session.read") {
		t.Fatalf("/history no host = %q", rep)
	}

	// /group with messages (both SenderName and SenderID fallback) and custom count
	br.recordGroupMessage(ctx, GroupMessageRecord{Platform: platformTelegram, GroupID: "grp-x", SenderID: "uid-1", SenderName: "", Text: "msg 1"})
	br.recordGroupMessage(ctx, GroupMessageRecord{Platform: platformTelegram, GroupID: "grp-x", SenderID: "uid-2", SenderName: "Carol", Text: "msg 2"})
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Channel: platformTelegram, ChatID: "grp-x", Text: "/group 2"}, nil); !strings.Contains(rep, "uid-1") || !strings.Contains(rep, "Carol") {
		t.Fatalf("/group populated = %q", rep)
	}

	// /repair: nil bot, failing check, passing check
	if _, rep := br.handleSlashCommand(ctx, nil, InboundMessage{Text: "/repair"}, nil); !strings.Contains(rep, "先在") {
		t.Fatalf("/repair nil bot = %q", rep)
	}
	waOk := br.upsertBot(ctx, BotConfig{Platform: platformWhatsApp, Enabled: true, AppID: "+86138"})
	if _, rep := br.handleSlashCommand(ctx, &waOk, InboundMessage{Text: "/repair"}, nil); !strings.Contains(rep, "检查正常") {
		t.Fatalf("/repair ok = %q", rep)
	}
	waBad := br.upsertBot(ctx, BotConfig{Platform: platformWhatsApp, Enabled: true, AppID: ""})
	if _, rep := br.handleSlashCommand(ctx, &waBad, InboundMessage{Text: "/repair"}, nil); !strings.Contains(rep, "诊断未通过") {
		t.Fatalf("/repair fail = %q", rep)
	}

	// Blocked command via CommandAllowlist
	restricted := bot
	restricted.Access.CommandAllowlist = []string{"help"}
	if handled, rep := br.handleSlashCommand(ctx, &restricted, InboundMessage{Text: "/status"}, nil); !handled || !strings.Contains(rep, "未开放命令") {
		t.Fatalf("blocked command = (%v, %q)", handled, rep)
	}
}

func TestSlashCommandsWithAttachedHostClient(t *testing.T) {
	ctx := context.Background()
	repo1 := t.TempDir()
	repo2 := t.TempDir()

	var (
		mu             sync.Mutex
		sessionInfoErr bool
		sessionsList   []sidecar.LiveSessionSummary
	)
	for i := 1; i <= 14; i++ {
		title := fmt.Sprintf("Task %d", i)
		if i == 2 {
			title = "" // exercise empty title -> "未命名对话"
		}
		sessionsList = append(sessionsList, sidecar.LiveSessionSummary{
			ThreadID: fmt.Sprintf("th-live-%d", i),
			Title:    title,
			Provider: "claude",
			Status:   "ready",
		})
	}

	br := newIMBridge()
	h := startMockHostHarness(t, br, newMemKV(), func(method string, params json.RawMessage) (any, *sidecar.RPCError) {
		switch method {
		case "host.workspace.info":
			return sidecar.WorkspaceSnapshot{
				Repos: []sidecar.RepoSummary{
					{ID: "r1", Name: "repo1", Path: repo1},
					{ID: "r2", Name: "repo2", Path: repo2},
				},
			}, nil
		case "host.sessions.list":
			mu.Lock()
			list := append([]sidecar.LiveSessionSummary(nil), sessionsList...)
			mu.Unlock()
			return sidecar.LiveSessionsSnapshot{Sessions: list}, nil
		case "host.session.info":
			mu.Lock()
			fail := sessionInfoErr
			mu.Unlock()
			if fail {
				return nil, &sidecar.RPCError{Code: sidecar.CodeNotFound, Message: "missing"}
			}
			return sidecar.SessionSnapshot{
				ThreadID:      "th-live-1",
				Title:         "Refactor Auth",
				Provider:      "codex",
				Status:        "running",
				WorktreePath:  repo1,
				ContextUsed:   1200,
				ContextWindow: 200000,
				Steps:         make([]sidecar.SessionUsageStep, 4),
			}, nil
		default:
			return map[string]any{"ok": true}, nil
		}
	})

	// Run plugin.init so br.attachHost(srv.Host()) runs!
	var initResp map[string]any
	if err := h.Call("plugin.init", sidecar.InitParams{PluginID: "mycode-im-channels"}, &initResp); err != nil {
		t.Fatalf("plugin.init: %v", err)
	}

	bot := br.upsertBot(ctx, BotConfig{
		Platform:     platformFeishu,
		Name:         "HostBot",
		Enabled:      false,
		WorkspaceDir: repo1,
	})

	// /status reflects attached desktop host
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Channel: platformFeishu, ChatID: "oc_1", Text: "/status"}, &ActiveRoute{ThreadID: "th-live-1"}); !strings.Contains(rep, "已直连本机 MyCode 桌面端") {
		t.Fatalf("/status with host = %q", rep)
	}

	// /ws lists deduplicated repos (repo1 once with 当前 + repo2) and switches by index 2
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/ws"}, nil); !strings.Contains(rep, repo1+"（当前）") || !strings.Contains(rep, "2. "+repo2) {
		t.Fatalf("/ws host list = %q", rep)
	}
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/ws 2"}, nil); !strings.Contains(rep, repo2) {
		t.Fatalf("/ws 2 = %q", rep)
	}

	// /sessions with >12 sessions truncates and marks current binding + unnamed fallback
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/sessions"}, &ActiveRoute{ThreadID: "th-live-1"}); !strings.Contains(rep, "（当前绑定）") || !strings.Contains(rep, "未命名对话") || !strings.Contains(rep, "共 14 个会话") {
		t.Fatalf("/sessions host list = %q", rep)
	}

	// /session by index 2 resolves to th-live-2 via host
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Channel: platformFeishu, ChatID: "oc_bind", Text: "/session 2"}, nil); !strings.Contains(rep, "th-live-2") {
		t.Fatalf("/session 2 = %q", rep)
	}
	if _, ok := br.routeForThread("th-live-2"); !ok {
		t.Fatal("expected th-live-2 bound after /session 2")
	}

	// /history with host success & failure
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/history 5"}, &ActiveRoute{ThreadID: "th-live-1"}); !strings.Contains(rep, "Refactor Auth") || !strings.Contains(rep, "总计 4 步") {
		t.Fatalf("/history host ok = %q", rep)
	}
	mu.Lock()
	sessionInfoErr = true
	sessionsList = nil
	mu.Unlock()
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/history"}, &ActiveRoute{ThreadID: "th-live-1"}); !strings.Contains(rep, "无法读取会话") {
		t.Fatalf("/history host err = %q", rep)
	}
	if _, rep := br.handleSlashCommand(ctx, &bot, InboundMessage{Text: "/sessions"}, nil); !strings.Contains(rep, "没有可续接") {
		t.Fatalf("/sessions empty host list = %q", rep)
	}
}

func TestStorePersistenceCorruptRecoveryMutationsAndQREdgeCases(t *testing.T) {
	ctx := context.Background()

	// 1. nil KV save/load calls are safe no-ops
	nilBr := newIMBridge()
	nilBr.loadPersistedState(ctx)
	nilBr.saveWeChatState(ctx)
	nilBr.saveBots(ctx)
	nilBr.saveGlobal(ctx)
	nilBr.saveRoutes(ctx)
	nilBr.saveGroupHistory(ctx)
	nilBr.saveDeferred(ctx)

	// 2. Corrupt JSON in every KV key does not panic or break defaults
	corruptKV := newMemKV()
	for _, k := range []string{kvKeyGlobal, kvKeyBots, kvKeyRoutes, kvKeyGroupHistory, kvKeyDeferredOutbox, kvKeyWeChatState} {
		_, _ = corruptKV.KVPut(ctx, kvCollectionState, k, []byte("{corrupt-json"), nil, 0)
	}
	resilientBr := newIMBridge()
	resilientBr.kv = corruptKV
	resilientBr.loadPersistedState(ctx)
	if resilientBr.global.DefaultAgent != "claude" {
		t.Fatalf("expected defaults preserved on corrupt KV, got %+v", resilientBr.global)
	}

	// 3. Full valid persistence round-trip with normalization & pruning
	kv := newMemKV()
	// Global with zero/invalid fields -> normalized on load
	rawGlobal, _ := json.Marshal(GlobalSettings{
		DefaultAgent:        "",
		MaxBubbleChars:      50,
		GroupHistoryEnabled: true,
		GroupHistoryDays:    0,
		DeferredRetryMax:    0,
		MyCodeServerURL:     "http://127.0.0.1:9999/",
	})
	_, _ = kv.KVPut(ctx, kvCollectionState, kvKeyGlobal, rawGlobal, nil, 0)

	// Bots with missing ID & missing Access.DMMode (one enabled, one disabled)
	rawBots, _ := json.Marshal([]BotConfig{
		{ID: "", Platform: platformTelegram, Name: "AutoID", Enabled: true},
		{ID: "bot-off", Platform: platformSlack, Name: "Disabled", Enabled: false},
	})
	_, _ = kv.KVPut(ctx, kvCollectionState, kvKeyBots, rawBots, nil, 0)

	// Routes with BotID set
	rawRoutes, _ := json.Marshal([]ActiveRoute{
		{BotID: "bot-off", Channel: platformSlack, ChatID: "C1", ThreadID: "th-1", LastActivity: time.Now().UTC()},
	})
	_, _ = kv.KVPut(ctx, kvCollectionState, kvKeyRoutes, rawRoutes, nil, 0)

	// Group history: 1 expired record (30 days old) + 1505 fresh records -> pruned to maxGroupHistoryRecords (1500)
	now := time.Now().UTC()
	hist := make([]GroupMessageRecord, 0, 1506)
	hist = append(hist, GroupMessageRecord{ID: "old", Platform: platformFeishu, GroupID: "g1", Text: "ancient", Timestamp: now.Add(-30 * 24 * time.Hour)})
	for i := range 1505 {
		hist = append(hist, GroupMessageRecord{ID: fmt.Sprintf("m-%d", i), Platform: platformFeishu, GroupID: "g1", Text: "msg", Timestamp: now})
	}
	rawHist, _ := json.Marshal(hist)
	_, _ = kv.KVPut(ctx, kvCollectionState, kvKeyGroupHistory, rawHist, nil, 0)

	// Deferred outbox (> 200 items tests listDeferred cap)
	defs := make([]DeferredDelivery, 0, 205)
	for i := range 205 {
		defs = append(defs, DeferredDelivery{ID: fmt.Sprintf("def-%d", i), State: "pending", CreatedAt: now.Add(time.Duration(i) * time.Second)})
	}
	rawDefs, _ := json.Marshal(defs)
	_, _ = kv.KVPut(ctx, kvCollectionState, kvKeyDeferredOutbox, rawDefs, nil, 0)

	// WeChat state
	rawWX, _ := json.Marshal(map[string]any{
		"cursors":        map[string]string{"wx-1": "cur-99"},
		"context_tokens": map[string]string{"wx-1|u1": "ct-99"},
	})
	_, _ = kv.KVPut(ctx, kvCollectionState, kvKeyWeChatState, rawWX, nil, 0)

	br := newIMBridge()
	br.kv = kv
	br.loadPersistedState(ctx)

	if br.global.DefaultAgent != "claude" || br.global.MaxBubbleChars != defaultMaxBubbleChars || br.global.GroupHistoryDays != 14 || br.global.DeferredRetryMax != 3 {
		t.Fatalf("global normalization failed: %+v", br.global)
	}
	allBots := br.listAllBots()
	if len(allBots) != 2 {
		t.Fatalf("expected 2 loaded bots, got %d", len(allBots))
	}
	for _, b := range allBots {
		if b.ID == "" || b.Access.DMMode == "" {
			t.Fatalf("bot normalization failed: %+v", b)
		}
		st := br.getBotStatus(b.ID)
		if b.Enabled && st.State != "connecting" {
			t.Fatalf("enabled bot expected connecting, got %q", st.State)
		}
		if !b.Enabled && st.State != "stopped" {
			t.Fatalf("disabled bot expected stopped, got %q", st.State)
		}
	}
	if _, ok := br.routeForThread("th-1"); !ok {
		t.Fatal("expected th-1 restored")
	}
	if got := br.queryGroupHistory(platformFeishu, "", 0); len(got) != 20 {
		t.Fatalf("queryGroupHistory default limit=20 failed, got %d", len(got))
	}
	br.mu.RLock()
	if len(br.groupHistory) != maxGroupHistoryRecords {
		t.Fatalf("expected group history capped at %d, got %d", maxGroupHistoryRecords, len(br.groupHistory))
	}
	if br.wxCursors["wx-1"] != "cur-99" || br.wxContextTokens["wx-1|u1"] != "ct-99" {
		t.Fatalf("wechat state not restored: cursors=%v tokens=%v", br.wxCursors, br.wxContextTokens)
	}
	br.mu.RUnlock()
	if gotDefs := br.listDeferred(); len(gotDefs) != maxDeferredRecords {
		t.Fatalf("expected listDeferred capped at %d, got %d", maxDeferredRecords, len(gotDefs))
	}

	// 4. recordGroupMessage respects GroupHistoryEnabled=false
	br.mu.Lock()
	br.global.GroupHistoryEnabled = false
	br.groupHistory = nil
	br.mu.Unlock()
	br.recordGroupMessage(ctx, GroupMessageRecord{Platform: platformFeishu, GroupID: "g2", Text: "ignored"})
	if len(br.queryGroupHistory(platformFeishu, "g2", 10)) != 0 {
		t.Fatal("group history should not record when disabled")
	}

	// 5. getBot missing, getBotStatus missing, setBotStatus creating new entry with bot transport, removeBot
	if _, ok := br.getBot("does-not-exist"); ok {
		t.Fatal("expected missing bot false")
	}
	if st := br.getBotStatus("does-not-exist"); st.State != "stopped" {
		t.Fatalf("expected stopped for missing bot status, got %+v", st)
	}
	br.mu.Lock()
	delete(br.botStatuses, "bot-off")
	br.mu.Unlock()
	br.setBotStatus("bot-off", "running", "", "SlackBot")
	if st := br.getBotStatus("bot-off"); st.State != "running" || st.BotIdentity != "SlackBot" {
		t.Fatalf("setBotStatus failed: %+v", st)
	}
	if br.removeBot(ctx, "does-not-exist") {
		t.Fatal("removeBot on missing ID should return false")
	}
	if !br.removeBot(ctx, "bot-off") {
		t.Fatal("removeBot on existing bot-off should return true")
	}
	if _, ok := br.routeForThread("th-1"); ok {
		t.Fatal("removeBot should have cleaned up routes owned by bot-off")
	}

	// 6. QR encoder edge cases: payload > 412 bytes rejected; default modulePx & quietModules
	oversized := strings.Repeat("A", 500)
	if _, err := encodeQRPNGDataURI(oversized); err == nil {
		t.Fatal("expected error for QR payload > 412 bytes")
	}
	if raw, err := encodeQRPNG("https://mycode.dev", 0, -1); err != nil || len(raw) < 50 {
		t.Fatalf("encodeQRPNG default sizing failed: len=%d err=%v", len(raw), err)
	}
	// Version 10+ (16-bit byte count indicator)
	if raw, err := encodeQRPNG(strings.Repeat("x", 300), 2, 1); err != nil || len(raw) < 100 {
		t.Fatalf("encodeQRPNG version 10+ failed: len=%d err=%v", len(raw), err)
	}

	_ = os.DevNull
	_ = filepath.Clean(".")
}
